//go:build linux

package processlock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestClassifyErrorLinuxErrnos(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want LockErrorKind
	}{
		{name: "eacces", err: fmt.Errorf("open: %w", unix.EACCES), want: LockErrorPermissionDenied},
		{name: "eperm", err: fmt.Errorf("chmod: %w", unix.EPERM), want: LockErrorPermissionDenied},
		{name: "eloop", err: fmt.Errorf("open: %w", unix.ELOOP), want: LockErrorInvalid},
		{name: "eisdir", err: fmt.Errorf("open: %w", unix.EISDIR), want: LockErrorInvalid},
		{name: "enxio", err: fmt.Errorf("open: %w", unix.ENXIO), want: LockErrorInvalid},
		{name: "erofs", err: fmt.Errorf("open: %w", unix.EROFS), want: LockErrorReadOnly},
		{name: "enosys", err: fmt.Errorf("flock: %w", unix.ENOSYS), want: LockErrorUnsupported},
		{name: "eopnotsupp", err: fmt.Errorf("flock: %w", unix.EOPNOTSUPP), want: LockErrorUnsupported},
		{name: "enolck", err: fmt.Errorf("flock: %w", unix.ENOLCK), want: LockErrorUnsupported},
		{name: "eio", err: fmt.Errorf("open: %w", unix.EIO), want: LockErrorOther},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyError(tc.err); got != tc.want {
				t.Fatalf("ClassifyError(%v) = %q, want %q", tc.err, got, tc.want)
			}
		})
	}
}

func TestAcquireAndExistingRejectFIFOLockWithoutBlocking(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "usage.sqlite")
	lockPath := dbPath + ".manager.lock"
	if err := unix.Mkfifo(lockPath, 0o600); err != nil {
		t.Fatalf("mkfifo %s: %v", lockPath, err)
	}

	if lock, err := Acquire(dbPath); lock != nil || !errors.Is(err, ErrInvalidLockFile) || ClassifyError(err) != LockErrorInvalid {
		if lock != nil {
			_ = lock.Close()
		}
		t.Fatalf("Acquire on FIFO lock = (%v, %v), want ErrInvalidLockFile/LockErrorInvalid", lock, err)
	}
	if lock, err := AcquireExisting(dbPath); lock != nil || !errors.Is(err, ErrInvalidLockFile) || ClassifyError(err) != LockErrorInvalid {
		if lock != nil {
			_ = lock.Close()
		}
		t.Fatalf("AcquireExisting on FIFO lock = (%v, %v), want ErrInvalidLockFile/LockErrorInvalid", lock, err)
	}
	if err := ProbeExisting(dbPath); !errors.Is(err, ErrInvalidLockFile) || ClassifyError(err) != LockErrorInvalid {
		t.Fatalf("ProbeExisting on FIFO lock = %v, want ErrInvalidLockFile/LockErrorInvalid", err)
	}
	if receipt, err := ObserveFreshReceipt(dbPath); receipt != nil || !errors.Is(err, ErrInvalidLockFile) || ClassifyError(err) != LockErrorInvalid {
		t.Fatalf("ObserveFreshReceipt on FIFO lock = (%v, %v), want ErrInvalidLockFile/LockErrorInvalid", receipt, err)
	}

	info, err := os.Lstat(lockPath)
	if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("FIFO at lock path was altered or removed: info=%v err=%v", info, err)
	}
}

func TestAcquireProtectedRegularCrossUIDStickyDir(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skipf("requires euid 0 (current euid=%d) to verify fs.protected_regular >= 2", os.Geteuid())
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

	dataDir := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("mkdir data dir: %v", err)
	}
	dbPath := filepath.Join(dataDir, "usage.sqlite")
	lockPath := dbPath + ".manager.lock"
	if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
		t.Fatalf("create lock file: %v", err)
	}
	if err := os.Chown(lockPath, managerUID, managerGID); err != nil {
		t.Fatalf("chown lock file: %v", err)
	}
	if err := os.Chmod(lockPath, 0o600); err != nil {
		t.Fatalf("chmod lock file: %v", err)
	}
	if err := os.Chown(dataDir, 0, managerGID); err != nil {
		t.Fatalf("chown data dir: %v", err)
	}
	if err := unix.Chmod(dataDir, 0o1771); err != nil {
		t.Fatalf("chmod data dir 01771: %v", err)
	}

	// Confirm the kernel rejects O_RDWR|O_CREAT under fs.protected_regular >= 2.
	if rawFile, openErr := os.OpenFile(lockPath, os.O_RDWR|os.O_CREATE, 0o600); openErr == nil {
		_ = rawFile.Close()
		t.Fatalf("raw O_RDWR|O_CREAT unexpectedly succeeded under fs.protected_regular=%d", level)
	} else if !errors.Is(openErr, unix.EACCES) {
		t.Fatalf("raw O_RDWR|O_CREAT error = %v, want EACCES", openErr)
	}

	var before unix.Stat_t
	if err := unix.Lstat(lockPath, &before); err != nil {
		t.Fatalf("lstat lock before acquire: %v", err)
	}

	lock, err := Acquire(dbPath)
	if err != nil {
		t.Fatalf("Acquire failed under fs.protected_regular=%d: %v", level, err)
	}
	defer func() { _ = lock.Close() }()

	if err := lock.Validate(); err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	var after unix.Stat_t
	if err := unix.Lstat(lockPath, &after); err != nil {
		t.Fatalf("lstat lock after acquire: %v", err)
	}
	if after.Ino != before.Ino || after.Uid != managerUID || after.Gid != managerGID || after.Mode&0o777 != 0o600 {
		t.Fatalf("lock inode/owner/mode changed: before=(ino=%d uid=%d gid=%d mode=%#04o) after=(ino=%d uid=%d gid=%d mode=%#04o)",
			before.Ino, before.Uid, before.Gid, before.Mode&0o777,
			after.Ino, after.Uid, after.Gid, after.Mode&0o777)
	}
}

func TestFinalizeFreshAdmissionPreservesLivePOSIXRecordLocksOnDatabase(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "usage.sqlite")
	lock, err := AcquireNew(dbPath)
	if err != nil {
		t.Fatalf("AcquireNew: %v", err)
	}
	defer func() { _ = lock.Close() }()
	receipt, err := lock.BeginFreshAdmission()
	if err != nil {
		t.Fatalf("BeginFreshAdmission: %v", err)
	}
	if err := os.WriteFile(dbPath, []byte("SQLite format 3\x00"), 0o600); err != nil {
		t.Fatalf("seed database file: %v", err)
	}
	// Simulate a live SQLite connection holding a POSIX fcntl SHARED record lock
	// on the database inode while FinalizeFreshAdmission runs.
	dbFD, err := unix.Open(dbPath, unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("open database for fcntl lock: %v", err)
	}
	defer func() { _ = unix.Close(dbFD) }()
	rdLock := unix.Flock_t{
		Type:   unix.F_RDLCK,
		Whence: 0,
		Start:  0,
		Len:    1,
	}
	if err := unix.FcntlFlock(uintptr(dbFD), unix.F_SETLK, &rdLock); err != nil {
		t.Fatalf("acquire POSIX F_RDLCK: %v", err)
	}

	if err := lock.FinalizeFreshAdmission(receipt.Identity); err != nil {
		t.Fatalf("FinalizeFreshAdmission: %v", err)
	}

	// Verify from a separate child process (or F_OFD_GETLK against this PID)
	// that this process's POSIX F_RDLCK on dbPath was NOT dropped by an
	// incidental open()/close() of dbPath inside FinalizeFreshAdmission.
	probeFD, err := unix.Open(dbPath, unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("open probe fd: %v", err)
	}
	// Note: closing probeFD happens ONLY after our F_OFD_GETLK probe completes!
	probe := unix.Flock_t{
		Type:   unix.F_WRLCK,
		Whence: 0,
		Start:  0,
		Len:    1,
	}
	ofdErr := unix.FcntlFlock(uintptr(probeFD), unix.F_OFD_GETLK, &probe)
	_ = unix.Close(probeFD)
	if ofdErr != nil {
		t.Skipf("F_OFD_GETLK unsupported on this kernel: %v", ofdErr)
	}
	if probe.Type != unix.F_RDLCK || int(probe.Pid) != os.Getpid() {
		t.Fatalf("FinalizeFreshAdmission dropped live POSIX fcntl F_RDLCK on database (probe=%+v, want F_RDLCK pid=%d)", probe, os.Getpid())
	}
}
