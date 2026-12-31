//go:build linux

package sqlite

import (
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
	"modernc.org/libc"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
)

func TestProtectedRegularSafeOpenHookInstalled(t *testing.T) {
	if vfsOpenHookErr != nil {
		t.Fatalf("installProtectedRegularSafeOpen() failed: %v", vfsOpenHookErr)
	}
	if origSQLiteOpen == nil {
		t.Fatal("origSQLiteOpen is nil")
	}
	if installedOpenFP == 0 {
		t.Fatal("installedOpenFP is 0")
	}

	tls := libc.NewTLS()
	defer tls.Close()

	cUnix, err := libc.CString("unix")
	if err != nil {
		t.Fatalf("allocate CString(unix): %v", err)
	}
	defer libc.Xfree(tls, cUnix)

	cOpen, err := libc.CString("open")
	if err != nil {
		t.Fatalf("allocate CString(open): %v", err)
	}
	defer libc.Xfree(tls, cOpen)

	pVfs := sqlite3.Xsqlite3_vfs_find(tls, cUnix)
	if pVfs == 0 {
		t.Fatal("sqlite3_vfs_find(unix) returned nil")
	}
	vfs := (*sqlite3.Tsqlite3_vfs)(cPtr(pVfs))
	getSyscall := fpToFunc[sqliteGetSystemCallFunc](vfs.FxGetSystemCall)
	currentFP := getSyscall(tls, pVfs, cOpen)
	if currentFP != installedOpenFP {
		t.Fatalf("unix VFS open syscall pointer = %#x, want installed hook %#x", currentFP, installedOpenFP)
	}

	// Verify direct open behavior for create, reopen, O_EXCL conflict, and ENOENT.
	filePath := filepath.Join(t.TempDir(), "probe.dat")
	cPath, err := libc.CString(filePath)
	if err != nil {
		t.Fatalf("allocate CString(path): %v", err)
	}
	defer libc.Xfree(tls, cPath)

	if fd := safeSQLiteUnixOpen(tls, cPath, unix.O_RDWR, 0o600); fd >= 0 {
		_ = unix.Close(int(fd))
		t.Fatal("opening non-existent file without O_CREAT succeeded")
	} else if got := readErrno(tls); got != int32(unix.ENOENT) {
		t.Fatalf("errno for missing file without O_CREAT = %d, want ENOENT (%d)", got, unix.ENOENT)
	}

	fd := safeSQLiteUnixOpen(tls, cPath, unix.O_RDWR|unix.O_CREAT, 0o600)
	if fd < 0 {
		t.Fatalf("creating new file with O_RDWR|O_CREAT failed: errno=%d", readErrno(tls))
	}
	_ = unix.Close(int(fd))

	fd = safeSQLiteUnixOpen(tls, cPath, unix.O_RDWR|unix.O_CREAT, 0o600)
	if fd < 0 {
		t.Fatalf("reopening existing file with O_RDWR|O_CREAT failed: errno=%d", readErrno(tls))
	}
	_ = unix.Close(int(fd))

	if exclFD := safeSQLiteUnixOpen(tls, cPath, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL, 0o600); exclFD >= 0 {
		_ = unix.Close(int(exclFD))
		t.Fatal("O_CREAT|O_EXCL succeeded on existing file")
	} else if got := readErrno(tls); got != int32(unix.EEXIST) {
		t.Fatalf("errno for existing file with O_CREAT|O_EXCL = %d, want EEXIST (%d)", got, unix.EEXIST)
	}
}

func TestOpenAndWriteWALAndRollbackJournalThroughSafeOpenHook(t *testing.T) {
	t.Run("wal_with_sidecars", func(t *testing.T) {
		stageDir := t.TempDir()
		stageDBPath := filepath.Join(stageDir, "usage.sqlite")
		stageDB, err := Open(stageDBPath)
		if err != nil {
			t.Fatalf("open staging WAL db: %v", err)
		}
		if _, err := stageDB.Exec(`PRAGMA wal_autocheckpoint = 0;`); err != nil {
			_ = stageDB.Close()
			t.Fatalf("disable wal_autocheckpoint: %v", err)
		}
		if _, err := stageDB.Exec(`CREATE TABLE IF NOT EXISTS safe_open_probe (id INTEGER PRIMARY KEY, note TEXT NOT NULL);`); err != nil {
			_ = stageDB.Close()
			t.Fatalf("create probe table: %v", err)
		}
		if _, err := stageDB.Exec(`INSERT INTO safe_open_probe (note) VALUES ('from-wal');`); err != nil {
			_ = stageDB.Close()
			t.Fatalf("insert staging row: %v", err)
		}

		// Copy db + -wal + -shm while staging connection keeps sidecars live.
		targetDir := t.TempDir()
		targetDBPath := filepath.Join(targetDir, "usage.sqlite")
		for _, suffix := range []string{"", "-wal", "-shm"} {
			copyFileExact(t, stageDBPath+suffix, targetDBPath+suffix, 0o600)
		}
		if err := stageDB.Close(); err != nil {
			t.Fatalf("close staging db: %v", err)
		}

		reopened, err := Open(targetDBPath)
		if err != nil {
			t.Fatalf("reopen WAL db with existing sidecars: %v", err)
		}
		defer func() { _ = reopened.Close() }()

		if _, err := reopened.Exec(`INSERT INTO safe_open_probe (note) VALUES ('after-reopen');`); err != nil {
			t.Fatalf("write to reopened WAL db: %v", err)
		}
		var count int
		if err := reopened.QueryRow(`SELECT COUNT(*) FROM safe_open_probe;`).Scan(&count); err != nil {
			t.Fatalf("count probe rows: %v", err)
		}
		if count != 2 {
			t.Fatalf("probe row count = %d, want 2", count)
		}
	})

	t.Run("rollback_journal", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "rollback.sqlite")
		db, err := sql.Open("sqlite", dataSourceName(dbPath))
		if err != nil {
			t.Fatalf("sql.Open rollback db: %v", err)
		}
		defer func() { _ = db.Close() }()

		var mode string
		if err := db.QueryRow(`PRAGMA journal_mode = DELETE;`).Scan(&mode); err != nil {
			t.Fatalf("set journal_mode=DELETE: %v", err)
		}
		if !strings.EqualFold(mode, "delete") {
			t.Fatalf("journal_mode = %q, want delete", mode)
		}
		if _, err := db.Exec(`CREATE TABLE journal_probe (id INTEGER PRIMARY KEY, val TEXT NOT NULL);`); err != nil {
			t.Fatalf("create table in DELETE mode: %v", err)
		}
		tx, err := db.Begin()
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		if _, err := tx.Exec(`INSERT INTO journal_probe (val) VALUES ('committed');`); err != nil {
			_ = tx.Rollback()
			t.Fatalf("insert in tx: %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit tx: %v", err)
		}
		if err := db.Close(); err != nil {
			t.Fatalf("close rollback db: %v", err)
		}

		reopened, err := sql.Open("sqlite", dataSourceName(dbPath))
		if err != nil {
			t.Fatalf("reopen rollback db: %v", err)
		}
		defer func() { _ = reopened.Close() }()

		if _, err := reopened.Exec(`INSERT INTO journal_probe (val) VALUES ('second');`); err != nil {
			t.Fatalf("write reopened rollback db: %v", err)
		}
		var count int
		if err := reopened.QueryRow(`SELECT COUNT(*) FROM journal_probe;`).Scan(&count); err != nil {
			t.Fatalf("query reopened rollback db: %v", err)
		}
		if count != 2 {
			t.Fatalf("rollback row count = %d, want 2", count)
		}
	})
}

func TestProtectedRegularCrossUIDStickyDirLockAndSQLiteWAL(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skipf("requires euid 0 (current euid=%d) to verify cross-UID fs.protected_regular >= 2 open behavior", os.Geteuid())
	}
	raw, err := os.ReadFile("/proc/sys/fs/protected_regular")
	if err != nil {
		t.Skipf("cannot read /proc/sys/fs/protected_regular: %v", err)
	}
	level, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Skipf("unexpected /proc/sys/fs/protected_regular value %q: %v", strings.TrimSpace(string(raw)), err)
	}
	if level < 2 {
		t.Skipf("requires /proc/sys/fs/protected_regular >= 2 (current=%d)", level)
	}

	const managerUID = 10002
	const managerGID = 10002

	// Stage a valid WAL database with live -wal and -shm files.
	stageDir := t.TempDir()
	stageDBPath := filepath.Join(stageDir, "usage.sqlite")
	stageDB, err := Open(stageDBPath)
	if err != nil {
		t.Fatalf("create staging database: %v", err)
	}
	if _, err := stageDB.Exec(`PRAGMA wal_autocheckpoint = 0;`); err != nil {
		_ = stageDB.Close()
		t.Fatalf("disable wal_autocheckpoint: %v", err)
	}
	if _, err := stageDB.Exec(`CREATE TABLE IF NOT EXISTS protected_regular_probe (id INTEGER PRIMARY KEY, label TEXT NOT NULL);`); err != nil {
		_ = stageDB.Close()
		t.Fatalf("create probe table: %v", err)
	}
	if _, err := stageDB.Exec(`INSERT INTO protected_regular_probe (label) VALUES ('before-root-open');`); err != nil {
		_ = stageDB.Close()
		t.Fatalf("insert staging row: %v", err)
	}

	dataDir := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		_ = stageDB.Close()
		t.Fatalf("mkdir data dir: %v", err)
	}
	dbPath := filepath.Join(dataDir, "usage.sqlite")
	for _, suffix := range []string{"", "-wal", "-shm"} {
		copyFileExact(t, stageDBPath+suffix, dbPath+suffix, 0o600)
	}
	if err := stageDB.Close(); err != nil {
		t.Fatalf("close staging database: %v", err)
	}

	lockPath := dbPath + ".manager.lock"
	if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
		t.Fatalf("create manager lock file: %v", err)
	}
	for _, path := range []string{dbPath, dbPath + "-wal", dbPath + "-shm", lockPath} {
		if err := os.Chown(path, managerUID, managerGID); err != nil {
			t.Fatalf("chown %s to %d:%d: %v", path, managerUID, managerGID, err)
		}
		if err := os.Chmod(path, 0o600); err != nil {
			t.Fatalf("chmod %s to 0600: %v", path, err)
		}
	}
	if err := os.Chown(dataDir, 0, managerGID); err != nil {
		t.Fatalf("chown data dir to 0:%d: %v", managerGID, err)
	}
	if err := unix.Chmod(dataDir, 0o1771); err != nil {
		t.Fatalf("chmod data dir to 01771: %v", err)
	}
	var dirStat unix.Stat_t
	if err := unix.Stat(dataDir, &dirStat); err != nil {
		t.Fatalf("stat data dir: %v", err)
	}
	if gotMode := dirStat.Mode & 0o7777; gotMode != 0o1771 {
		t.Fatalf("data dir mode = %#04o, want 01771", gotMode)
	}

	// Prove the kernel rejects raw O_RDWR|O_CREAT opens on all four files as UID 0.
	for _, path := range []string{dbPath, dbPath + "-wal", dbPath + "-shm", lockPath} {
		f, openErr := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
		if openErr == nil {
			_ = f.Close()
			t.Fatalf("raw O_RDWR|O_CREAT unexpectedly succeeded on %s under fs.protected_regular=%d", path, level)
		}
		if !errors.Is(openErr, unix.EACCES) {
			t.Fatalf("raw O_RDWR|O_CREAT on %s error = %v, want EACCES", path, openErr)
		}
	}

	// Prove processlock.Acquire succeeds as UID 0 without replacing/re-owning the lock file.
	lock, err := processlock.Acquire(dbPath)
	if err != nil {
		t.Fatalf("processlock.Acquire failed under fs.protected_regular=%d: %v", level, err)
	}
	defer func() { _ = lock.Close() }()

	var lockStat unix.Stat_t
	if err := unix.Lstat(lockPath, &lockStat); err != nil {
		t.Fatalf("lstat lock file: %v", err)
	}
	if lockStat.Uid != managerUID || lockStat.Gid != managerGID || lockStat.Mode&0o777 != 0o600 {
		t.Fatalf("lock ownership/mode changed to %d:%d %#04o, want %d:%d 0600",
			lockStat.Uid, lockStat.Gid, lockStat.Mode&0o777, managerUID, managerGID)
	}

	// Prove sqlite.Open + WAL reads and writes succeed as UID 0.
	db, err := Open(dbPath)
	if err != nil {
		t.Fatalf("sqlite.Open failed under fs.protected_regular=%d: %v", level, err)
	}
	if _, err := db.Exec(`INSERT INTO protected_regular_probe (label) VALUES ('from-root-wal-write');`); err != nil {
		_ = db.Close()
		t.Fatalf("WAL write as UID 0 failed under fs.protected_regular=%d: %v", level, err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close db after WAL write: %v", err)
	}

	// Reopen and verify both rows persisted cleanly.
	verifyDB, err := Open(dbPath)
	if err != nil {
		t.Fatalf("reopen db for verification: %v", err)
	}
	defer func() { _ = verifyDB.Close() }()

	var count int
	if err := verifyDB.QueryRow(`SELECT COUNT(*) FROM protected_regular_probe;`).Scan(&count); err != nil {
		t.Fatalf("count rows after reopen: %v", err)
	}
	if count != 2 {
		t.Fatalf("persisted row count = %d, want 2", count)
	}
}

func copyFileExact(t *testing.T, src, dst string, mode os.FileMode) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatalf("open source %s: %v", src, err)
	}
	defer func() { _ = in.Close() }()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		t.Fatalf("create destination %s: %v", dst, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		t.Fatalf("copy %s -> %s: %v", src, dst, err)
	}
	if err := out.Close(); err != nil {
		t.Fatalf("close destination %s: %v", dst, err)
	}
}

func TestSafeSQLiteUnixOpenRefusesHardlinkedAndNonRegularFilesWithoutMutatingTargets(t *testing.T) {
	if vfsOpenHookErr != nil {
		t.Fatalf("VFS safe open hook failed to install: %v", vfsOpenHookErr)
	}

	tls := libc.NewTLS()
	defer tls.Close()

	t.Run("direct_hardlink_with_trunc_preserves_size_and_contents", func(t *testing.T) {
		dir := t.TempDir()
		peer := filepath.Join(dir, "peer.bin")
		linked := filepath.Join(dir, "usage.sqlite-shm")
		sentinel := []byte("untouched-hardlink-content")
		if err := os.WriteFile(peer, sentinel, 0o600); err != nil {
			t.Fatalf("write peer: %v", err)
		}
		if err := os.Link(peer, linked); err != nil {
			t.Fatalf("link sidecar: %v", err)
		}
		cPath, err := libc.CString(linked)
		if err != nil {
			t.Fatalf("cstring: %v", err)
		}
		defer libc.Xfree(tls, cPath)

		fd := safeSQLiteUnixOpen(tls, cPath, unix.O_RDWR|unix.O_CREAT|unix.O_TRUNC, 0o600)
		if fd >= 0 {
			_ = unix.Close(int(fd))
			t.Fatalf("expected safeSQLiteUnixOpen to reject hard-linked file, got fd=%d", fd)
		}
		if gotErrno := unix.Errno(readErrno(tls)); gotErrno != unix.EACCES {
			t.Fatalf("errno = %v, want EACCES", gotErrno)
		}
		for _, p := range []string{peer, linked} {
			got, err := os.ReadFile(p)
			if err != nil {
				t.Fatalf("read %s: %v", p, err)
			}
			if string(got) != string(sentinel) {
				t.Fatalf("%s mutated: got %q, want %q", p, string(got), string(sentinel))
			}
		}
	})

	t.Run("direct_fifo_refused_without_blocking", func(t *testing.T) {
		dir := t.TempDir()
		fifoPath := filepath.Join(dir, "fifo-member")
		if err := unix.Mkfifo(fifoPath, 0o600); err != nil {
			t.Fatalf("mkfifo: %v", err)
		}
		cPath, err := libc.CString(fifoPath)
		if err != nil {
			t.Fatalf("cstring: %v", err)
		}
		defer libc.Xfree(tls, cPath)

		fd := safeSQLiteUnixOpen(tls, cPath, unix.O_RDONLY, 0)
		if fd >= 0 {
			_ = unix.Close(int(fd))
			t.Fatalf("expected FIFO open to fail closed, got fd=%d", fd)
		}
		if gotErrno := unix.Errno(readErrno(tls)); gotErrno != unix.EACCES {
			t.Fatalf("FIFO errno = %v, want EACCES", gotErrno)
		}
	})

	t.Run("direct_directory_refused_with_eisdir", func(t *testing.T) {
		dir := t.TempDir()
		cPath, err := libc.CString(dir)
		if err != nil {
			t.Fatalf("cstring: %v", err)
		}
		defer libc.Xfree(tls, cPath)

		fd := safeSQLiteUnixOpen(tls, cPath, unix.O_RDONLY, 0)
		if fd >= 0 {
			_ = unix.Close(int(fd))
			t.Fatalf("expected directory open via safeSQLiteUnixOpen to fail closed, got fd=%d", fd)
		}
		if gotErrno := unix.Errno(readErrno(tls)); gotErrno != unix.EISDIR {
			t.Fatalf("directory errno = %v, want EISDIR", gotErrno)
		}
	})

	t.Run("raw_sql_open_with_absent_main_and_hardlinked_shm_preserves_both_links", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "usage.sqlite")
		shmPath := dbPath + "-shm"
		peerPath := filepath.Join(dir, "peer-shm")
		sentinel := []byte("raw-vfs-preserve-shm-bytes")
		if err := os.WriteFile(peerPath, sentinel, 0o600); err != nil {
			t.Fatalf("write peer shm: %v", err)
		}
		if err := os.Link(peerPath, shmPath); err != nil {
			t.Fatalf("link shm: %v", err)
		}

		rawDB, err := sql.Open("sqlite", dataSourceName(dbPath))
		if err == nil {
			defer func() { _ = rawDB.Close() }()
			if _, err = rawDB.Exec(`PRAGMA journal_mode = WAL;`); err == nil {
				_, err = rawDB.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY);`)
			}
		}
		if err == nil {
			t.Fatalf("expected raw WAL SQLite open/write to fail when -shm has multiple hard links")
		}
		for _, p := range []string{peerPath, shmPath} {
			got, readErr := os.ReadFile(p)
			if readErr != nil {
				t.Fatalf("read %s: %v", p, readErr)
			}
			if string(got) != string(sentinel) {
				t.Fatalf("%s modified by raw SQLite open: got %q (%d bytes), want %q (%d bytes)",
					p, string(got), len(got), string(sentinel), len(sentinel))
			}
		}
	})
}

func TestDisallowCreateForDatabasePreventsSidecarCreationOnStoppedWAL(t *testing.T) {
	if vfsOpenHookErr != nil {
		t.Fatalf("VFS safe open hook failed to install: %v", vfsOpenHookErr)
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("eval temp dir: %v", err)
	}
	dbPath := filepath.Join(dir, "stopped.sqlite")

	writer, err := sql.Open("sqlite", dataSourceName(dbPath))
	if err != nil {
		t.Fatalf("open writer: %v", err)
	}
	writer.SetMaxOpenConns(1)
	if _, err := writer.Exec(`PRAGMA journal_mode=WAL; CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT); INSERT INTO t (v) VALUES ('one');`); err != nil {
		_ = writer.Close()
		t.Fatalf("seed WAL database: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(dbPath + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected stopped DB sidecar %s to be absent, err=%v", suffix, err)
		}
	}

	release1, enforced1 := DisallowCreateForDatabase(dbPath)
	if !enforced1 {
		t.Fatal("expected DisallowCreateForDatabase to report enforced=true on Linux")
	}
	release2, enforced2 := DisallowCreateForDatabase(dbPath)
	if !enforced2 {
		t.Fatal("expected overlapping DisallowCreateForDatabase to report enforced=true on Linux")
	}
	// Calling release1 twice must be idempotent and leave release2 active.
	release1()
	release1()

	roDB, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath)+"?mode=ro")
	if err != nil {
		release2()
		t.Fatalf("sql.Open mode=ro: %v", err)
	}
	roDB.SetMaxOpenConns(1)
	var count int
	queryErr := roDB.QueryRow(`SELECT COUNT(*) FROM t`).Scan(&count)
	_ = roDB.Close()
	if queryErr == nil {
		release2()
		t.Fatalf("expected mode=ro query on stopped WAL DB under DisallowCreateForDatabase to fail, got count=%d", count)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(dbPath + suffix); !errors.Is(err, os.ErrNotExist) {
			release2()
			t.Fatalf("sidecar %s was created despite DisallowCreateForDatabase: err=%v", suffix, err)
		}
	}

	tls := libc.NewTLS()
	defer tls.Close()
	cWal, err := libc.CString(dbPath + "-wal")
	if err != nil {
		release2()
		t.Fatalf("allocate CString: %v", err)
	}
	defer libc.Xfree(tls, cWal)
	if fd := safeSQLiteUnixOpen(tls, cWal, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL, 0o600); fd >= 0 {
		_ = unix.Close(int(fd))
		release2()
		t.Fatalf("expected O_CREAT|O_EXCL on fenced sidecar to fail, got fd=%d", fd)
	}
	if _, err := os.Lstat(dbPath + "-wal"); !errors.Is(err, os.ErrNotExist) {
		release2()
		t.Fatalf("expected -wal to remain absent after O_CREAT|O_EXCL refusal, err=%v", err)
	}

	release2()
	// After all releases, normal creation works again.
	fd := safeSQLiteUnixOpen(tls, cWal, unix.O_RDWR|unix.O_CREAT, 0o600)
	if fd < 0 {
		t.Fatalf("expected open with O_CREAT to succeed after fence release, errno=%d", readErrno(tls))
	}
	_ = unix.Close(int(fd))
}

func TestDisallowCreateForDatabaseRejectsEmptyAndRelativePaths(t *testing.T) {
	for _, tc := range []struct {
		name string
		path string
	}{
		{name: "empty", path: ""},
		{name: "relative", path: "relative/usage.sqlite"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			release, enforced := DisallowCreateForDatabase(tc.path)
			if enforced {
				release()
				t.Fatalf("DisallowCreateForDatabase(%q) enforced = true, want false", tc.path)
			}
			release()
			release()
		})
	}
	noCreatePathsMu.RLock()
	leaked := len(noCreatePaths)
	noCreatePathsMu.RUnlock()
	if leaked != 0 {
		t.Fatalf("noCreatePaths count = %d after rejected calls, want 0", leaked)
	}
}
