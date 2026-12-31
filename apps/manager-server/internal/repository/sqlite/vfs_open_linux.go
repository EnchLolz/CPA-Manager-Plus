//go:build linux

package sqlite

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
	"modernc.org/libc"
	sqlite3 "modernc.org/sqlite/lib"
)

type sqliteOpenFunc func(*libc.TLS, uintptr, int32, int32) int32
type sqliteOpenDirectoryFunc func(*libc.TLS, uintptr, uintptr) int32
type sqliteGetSystemCallFunc func(*libc.TLS, uintptr, uintptr) sqlite3.Tsqlite3_syscall_ptr
type sqliteSetSystemCallFunc func(*libc.TLS, uintptr, uintptr, sqlite3.Tsqlite3_syscall_ptr) int32

var (
	vfsOpenHookOnce          sync.Once
	vfsOpenHookErr           error
	origSQLiteOpen           sqliteOpenFunc
	installedOpenFP          sqlite3.Tsqlite3_syscall_ptr
	installedOpenDirectoryFP sqlite3.Tsqlite3_syscall_ptr
	noCreatePathsMu          sync.RWMutex
	noCreatePaths            = make(map[string]int)
)

// DisallowCreateForDatabase fences canonicalDBPath and its SQLite sidecars
// (-wal, -shm, -journal) so safeSQLiteUnixOpen never passes O_CREAT for them
// until release is called. It fails closed with enforced=false for empty or
// non-absolute paths, and otherwise returns whether the Linux VFS open hook is
// active and enforcing the fence.
func DisallowCreateForDatabase(canonicalDBPath string) (release func(), enforced bool) {
	if canonicalDBPath == "" || !filepath.IsAbs(canonicalDBPath) {
		return func() {}, false
	}
	canon := filepath.Clean(canonicalDBPath)
	paths := [4]string{canon, canon + "-wal", canon + "-shm", canon + "-journal"}
	noCreatePathsMu.Lock()
	for _, p := range paths {
		noCreatePaths[p]++
	}
	noCreatePathsMu.Unlock()

	var once sync.Once
	release = func() {
		once.Do(func() {
			noCreatePathsMu.Lock()
			for _, p := range paths {
				if n := noCreatePaths[p]; n <= 1 {
					delete(noCreatePaths, p)
				} else {
					noCreatePaths[p] = n - 1
				}
			}
			noCreatePathsMu.Unlock()
		})
	}
	return release, vfsOpenHookErr == nil
}

func isCreateDisallowed(path uintptr) bool {
	if path == 0 {
		return false
	}
	noCreatePathsMu.RLock()
	empty := len(noCreatePaths) == 0
	noCreatePathsMu.RUnlock()
	if empty {
		return false
	}
	raw := libc.GoString(path)
	noCreatePathsMu.RLock()
	_, blocked := noCreatePaths[raw]
	if !blocked {
		cleaned := filepath.Clean(raw)
		if cleaned != raw {
			_, blocked = noCreatePaths[cleaned]
		}
	}
	noCreatePathsMu.RUnlock()
	return blocked
}

func init() {
	installProtectedRegularSafeOpen()
}

// installProtectedRegularSafeOpen overrides SQLite's "unix" VFS "open" syscall
// once per process so O_CREAT is never passed when opening an existing file.
//
// Under Linux fs.protected_regular=2, opening an existing file in a sticky
// group/world-writable directory owned by another UID with O_CREAT fails with
// EACCES even for UID 0, causing SQLite to downgrade the database to read-only.
func installProtectedRegularSafeOpen() {
	vfsOpenHookOnce.Do(func() {
		vfsOpenHookErr = installProtectedRegularSafeOpenOnce()
	})
}

func installProtectedRegularSafeOpenOnce() error {
	tls := libc.NewTLS()
	defer tls.Close()

	cUnix, err := libc.CString("unix")
	if err != nil {
		return fmt.Errorf("allocate SQLite VFS name: %w", err)
	}
	defer libc.Xfree(tls, cUnix)

	cOpen, err := libc.CString("open")
	if err != nil {
		return fmt.Errorf("allocate SQLite syscall name: %w", err)
	}
	defer libc.Xfree(tls, cOpen)

	cOpenDir, err := libc.CString("openDirectory")
	if err != nil {
		return fmt.Errorf("allocate SQLite openDirectory syscall name: %w", err)
	}
	defer libc.Xfree(tls, cOpenDir)

	pVfs := sqlite3.Xsqlite3_vfs_find(tls, cUnix)
	if pVfs == 0 {
		return fmt.Errorf("SQLite unix VFS not found")
	}
	vfs := (*sqlite3.Tsqlite3_vfs)(cPtr(pVfs))
	if vfs.FiVersion < 3 {
		return fmt.Errorf("SQLite unix VFS version %d does not support syscall overrides", vfs.FiVersion)
	}
	if vfs.FxGetSystemCall == 0 || vfs.FxSetSystemCall == 0 {
		return fmt.Errorf("SQLite unix VFS syscall override hooks are unavailable")
	}

	getSyscall := fpToFunc[sqliteGetSystemCallFunc](vfs.FxGetSystemCall)
	setSyscall := fpToFunc[sqliteSetSystemCallFunc](vfs.FxSetSystemCall)

	origOpenFP := getSyscall(tls, pVfs, cOpen)
	if origOpenFP == 0 {
		return fmt.Errorf("SQLite unix VFS open syscall pointer is nil")
	}
	hookFP := funcToFP[sqliteOpenFunc](safeSQLiteUnixOpen)
	if origOpenFP == hookFP {
		return fmt.Errorf("SQLite unix VFS open syscall hook already installed without original target")
	}
	origSQLiteOpen = fpToFunc[sqliteOpenFunc](origOpenFP)
	rc := setSyscall(tls, pVfs, cOpen, hookFP)
	if rc != sqlite3.SQLITE_OK {
		origSQLiteOpen = nil
		return fmt.Errorf("install SQLite unix VFS open syscall hook: rc=%d", rc)
	}
	openDirHookFP := funcToFP[sqliteOpenDirectoryFunc](safeSQLiteOpenDirectory)
	if dirRC := setSyscall(tls, pVfs, cOpenDir, openDirHookFP); dirRC != sqlite3.SQLITE_OK {
		_ = setSyscall(tls, pVfs, cOpen, origOpenFP)
		origSQLiteOpen = nil
		return fmt.Errorf("install SQLite unix VFS openDirectory syscall hook: rc=%d", dirRC)
	}
	installedOpenFP = hookFP
	installedOpenDirectoryFP = openDirHookFP
	return nil
}

// safeSQLiteOpenDirectory opens a parent directory strictly with O_RDONLY |
// O_DIRECTORY | O_NOFOLLOW for journal directory fsync so safeSQLiteUnixOpen
// can reject every non-regular file descriptor without exception for S_IFDIR.
func safeSQLiteOpenDirectory(tls *libc.TLS, zFilename uintptr, pFd uintptr) int32 {
	if pFd == 0 {
		return sqlite3.SQLITE_CANTOPEN
	}
	*(*int32)(cPtr(pFd)) = -1
	if zFilename == 0 {
		return sqlite3.SQLITE_CANTOPEN
	}
	dir := filepath.Dir(libc.GoString(zFilename))
	cDir, err := libc.CString(dir)
	if err != nil {
		return sqlite3.SQLITE_NOMEM
	}
	defer libc.Xfree(tls, cDir)

	var fd int32
	for {
		fd = origSQLiteOpen(tls, cDir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if fd < 0 && readErrno(tls) == int32(unix.EINTR) {
			continue
		}
		break
	}
	if fd < 0 {
		return sqlite3.SQLITE_CANTOPEN
	}
	if fd < 3 {
		dupFD, dupErr := unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, 3)
		_ = unix.Close(int(fd))
		if dupErr != nil {
			return sqlite3.SQLITE_CANTOPEN
		}
		fd = int32(dupFD)
	}
	var st unix.Stat_t
	if err := unix.Fstat(int(fd), &st); err != nil || (st.Mode&unix.S_IFMT) != unix.S_IFDIR {
		_ = unix.Close(int(fd))
		return sqlite3.SQLITE_CANTOPEN
	}
	*(*int32)(cPtr(pFd)) = fd
	return sqlite3.SQLITE_OK
}

// safeSQLiteUnixOpen splits O_CREAT (without O_EXCL) into an existing-file open
// without O_CREAT followed by atomic O_CREAT|O_EXCL only on ENOENT, enforces
// nonblocking O_NOFOLLOW|O_NONBLOCK refusal of symlinks/FIFOs/devices, and
// verifies via fstat that every returned file descriptor is a single-link
// regular file before allowing truncation or returning to SQLite.
func safeSQLiteUnixOpen(tls *libc.TLS, path uintptr, flags int32, mode int32) int32 {
	callerFlags := flags
	openFlags := (flags &^ unix.O_TRUNC) | unix.O_NOFOLLOW | unix.O_NONBLOCK
	if openFlags&unix.O_CREAT != 0 && isCreateDisallowed(path) {
		if openFlags&unix.O_EXCL != 0 {
			setErrno(tls, unix.EACCES)
			return -1
		}
		noCreateFlags := openFlags &^ unix.O_CREAT
		if fd := origSQLiteOpen(tls, path, noCreateFlags, mode); fd >= 0 {
			return validateOpenedSQLiteFD(tls, fd, callerFlags, path)
		}
		return -1
	}
	if openFlags&unix.O_CREAT != 0 && openFlags&unix.O_EXCL == 0 {
		noCreateFlags := openFlags &^ unix.O_CREAT
		const maxCreateRetries = 8
		for range maxCreateRetries {
			if fd := origSQLiteOpen(tls, path, noCreateFlags, mode); fd >= 0 {
				return validateOpenedSQLiteFD(tls, fd, callerFlags, path)
			}
			if readErrno(tls) != int32(unix.ENOENT) {
				return -1
			}
			if fd := origSQLiteOpen(tls, path, openFlags|unix.O_EXCL, mode); fd >= 0 {
				return validateOpenedSQLiteFD(tls, fd, callerFlags, path)
			}
			if readErrno(tls) != int32(unix.EEXIST) {
				return -1
			}
		}
		if fd := origSQLiteOpen(tls, path, noCreateFlags, mode); fd >= 0 {
			return validateOpenedSQLiteFD(tls, fd, callerFlags, path)
		}
		return -1
	}
	if fd := origSQLiteOpen(tls, path, openFlags, mode); fd >= 0 {
		return validateOpenedSQLiteFD(tls, fd, callerFlags, path)
	}
	return -1
}

func validateOpenedSQLiteFD(tls *libc.TLS, fd int32, callerFlags int32, path uintptr) int32 {
	var st unix.Stat_t
	if err := unix.Fstat(int(fd), &st); err != nil {
		_ = unix.Close(int(fd))
		setErrnoFromErr(tls, err)
		return -1
	}
	fileType := st.Mode & unix.S_IFMT
	if isAllowedInternalSQLiteCharDevice(callerFlags, path, &st) {
		return fd
	}
	if fileType == unix.S_IFDIR {
		_ = unix.Close(int(fd))
		setErrno(tls, unix.EISDIR)
		return -1
	}
	if fileType != unix.S_IFREG || uint64(st.Nlink) != 1 {
		_ = unix.Close(int(fd))
		setErrno(tls, unix.EACCES)
		return -1
	}
	if callerFlags&unix.O_NONBLOCK == 0 {
		if curFlags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0); err == nil && curFlags&unix.O_NONBLOCK != 0 {
			_, _ = unix.FcntlInt(uintptr(fd), unix.F_SETFL, curFlags&^unix.O_NONBLOCK)
		}
	}
	if callerFlags&unix.O_TRUNC != 0 && (callerFlags&unix.O_ACCMODE) != unix.O_RDONLY {
		if err := unix.Ftruncate(int(fd), 0); err != nil {
			_ = unix.Close(int(fd))
			setErrnoFromErr(tls, err)
			return -1
		}
	}
	return fd
}

// isAllowedInternalSQLiteCharDevice permits only SQLite's internal read-only
// opens of /dev/urandom (PRNG seeding) and /dev/null (low-fd < 3 reservation),
// verified by both exact path and Linux device major/minor numbers.
func isAllowedInternalSQLiteCharDevice(callerFlags int32, path uintptr, st *unix.Stat_t) bool {
	if path == 0 || st == nil || (st.Mode&unix.S_IFMT) != unix.S_IFCHR {
		return false
	}
	if callerFlags&^unix.O_CLOEXEC != unix.O_RDONLY {
		return false
	}
	switch libc.GoString(path) {
	case "/dev/urandom":
		return uint64(st.Rdev) == unix.Mkdev(1, 9)
	case "/dev/null":
		return uint64(st.Rdev) == unix.Mkdev(1, 3)
	default:
		return false
	}
}

func readErrno(tls *libc.TLS) int32 {
	return *(*int32)(cPtr(libc.X__errno_location(tls)))
}

func setErrno(tls *libc.TLS, errno unix.Errno) {
	*(*int32)(cPtr(libc.X__errno_location(tls))) = int32(errno)
}

func setErrnoFromErr(tls *libc.TLS, err error) {
	var errno unix.Errno
	if errors.As(err, &errno) && errno != 0 && errno != unix.EINTR {
		setErrno(tls, errno)
		return
	}
	setErrno(tls, unix.EACCES)
}

func cPtr(p uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&p))
}

func funcToFP[T any](f T) uintptr {
	return *(*uintptr)(unsafe.Pointer(&struct{ f T }{f}))
}

func fpToFunc[T any](fp uintptr) T {
	return *(*T)(unsafe.Pointer(&struct{ uintptr }{fp}))
}
