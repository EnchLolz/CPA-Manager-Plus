package processlock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

var (
	ErrLocked         = errors.New("manager database process lock is already held")
	ErrHardLinked     = errors.New("manager database has multiple hard links")
	ErrNoExistingLock = errors.New("manager database process lock does not exist")
	// ErrInvalidLockFile reports that the process lock path is not a valid
	// regular ownership marker (for example a symbolic link, FIFO, directory,
	// socket, or replaced lock inode).
	ErrInvalidLockFile = errors.New("manager database process lock file is invalid")
	// ErrSymlinkedDatabase reports that the configured database path is a
	// symbolic link. Every read-only path refuses it: the file that is inspected
	// and the file that is read have to be the same one, and a link can be
	// repointed between the two.
	ErrSymlinkedDatabase = errors.New("database inspection does not accept a symbolic link")
)

// Only acquisition retries an inode replaced during its open/lock window.
// Validation of an already-published ownership fence still fails closed.
var errReplacedLockInode = errors.New("process lock inode changed during acquisition")

// errDanglingDatabaseSymlink keeps the historical, actionable wording: the
// database path itself is a link, and an absent target cannot be inspected.
var errDanglingDatabaseSymlink = fmt.Errorf("%w: manager database path is a dangling symbolic link; point the command at the database itself", ErrSymlinkedDatabase)

// LockErrorKind classifies errors returned by processlock operations while
// callers retain full access to the wrapped error chain via errors.Is/errors.As.
type LockErrorKind string

const (
	LockErrorLocked           LockErrorKind = "locked"
	LockErrorPermissionDenied LockErrorKind = "permission_denied"
	LockErrorInvalid          LockErrorKind = "invalid"
	LockErrorReadOnly         LockErrorKind = "read_only"
	LockErrorNotFound         LockErrorKind = "not_found"
	LockErrorUnsupported      LockErrorKind = "unsupported"
	LockErrorOther            LockErrorKind = "other"
)

// ClassifyError maps a processlock error to its LockErrorKind without obscuring
// the underlying error chain. A nil error returns the empty LockErrorKind.
func ClassifyError(err error) LockErrorKind {
	if err == nil {
		return ""
	}
	switch {
	case errors.Is(err, ErrLocked):
		return LockErrorLocked
	case errors.Is(err, ErrSymlinkedDatabase),
		errors.Is(err, ErrHardLinked),
		errors.Is(err, ErrInvalidLockFile),
		isSymlinkLoopError(err),
		isNonRegularOpenError(err):
		return LockErrorInvalid
	case isReadOnlyFSError(err):
		return LockErrorReadOnly
	case isPermissionDeniedError(err):
		return LockErrorPermissionDenied
	case errors.Is(err, os.ErrNotExist), errors.Is(err, ErrNoExistingLock):
		return LockErrorNotFound
	case isUnsupportedLockError(err):
		return LockErrorUnsupported
	default:
		return LockErrorOther
	}
}

type Lock struct {
	file         *os.File
	databasePath string
	lockPath     string
	mode         lockMode
	closeOnce    sync.Once
	closeErr     error
	createdNew   bool
}

// AcquireExisting takes the normal Manager ownership lock without creating a
// directory or file. The returned lock can be retained for normal startup;
// releasing it between inspection and startup would lose the ownership fence.
//
// It never changes the marker. A source this process has not been admitted on is
// somebody else's volume, so proving exclusivity must not rewrite the marker's
// mode or its POSIX change stamp; a caller that is about to own the store
// tightens the marker explicitly with Tighten after admission.
func AcquireExisting(databasePath string) (*Lock, error) {
	return acquireExisting(databasePath, os.O_RDWR, lockExclusive)
}

// AcquireExistingShared holds the same validated marker with a shared,
// non-blocking lock for as long as the caller keeps it. It excludes every
// exclusive holder — a running 1.x or v2 Manager — while two observers of the
// same stopped source hold it together, which is what a public read-only
// observation of a preserved volume needs: an exclusive hold would make two
// concurrent observations refuse each other's fence and report a quiet source as
// unavailable. It never creates, modifies or replaces the marker.
func AcquireExistingShared(databasePath string) (*Lock, error) {
	return acquireExisting(databasePath, os.O_RDONLY, lockShared)
}

// AcquireExistingReadOnly takes the same exclusive ownership lock through a
// read-only descriptor, so a stopped source that is preserved on a read-only
// mount still proves exclusivity. It never creates or modifies the marker, and
// it excludes exactly the same writers as AcquireExisting: the same validated
// target and the same identity check on the opened marker, so all three
// ownership paths agree on which file they are talking about.
func AcquireExistingReadOnly(databasePath string) (*Lock, error) {
	return acquireExisting(databasePath, os.O_RDONLY, lockExclusive)
}

// lockMode selects the fence a caller holds on the validated marker.
type lockMode int

const (
	lockUnknown lockMode = iota
	lockExclusive
	lockShared
)

// acquireExisting takes the ownership fence named by flags and mode. Only the
// descriptor flags and the lock mode differ between the acquire paths; sharing
// the body keeps the validation they gate on from drifting apart. No path here
// changes the marker: Tighten is the one explicit owner action.
func acquireExisting(databasePath string, flags int, mode lockMode) (*Lock, error) {
	absolutePath, lockPath, marker, err := existingLockTarget(databasePath)
	if err != nil {
		return nil, err
	}
	file, err := openExistingLockFile(lockPath, flags, marker)
	if err != nil {
		return nil, err
	}
	fence := lockFile
	if mode == lockShared {
		fence = lockFileShared
	}
	if err := fence(file); err != nil {
		_ = file.Close()
		return nil, err
	}
	lock := &Lock{file: file, databasePath: absolutePath, lockPath: lockPath, mode: mode}
	if err := lock.Validate(); err != nil {
		_ = errors.Join(unlockFile(file), file.Close())
		return nil, err
	}
	return lock, nil
}

// ProbeExisting observes the source ownership marker without taking the fence:
// a shared, non-blocking lock proves that no writer holds it and is released
// before returning. A read-only caller must not use AcquireExisting, which needs
// write access to the marker and would exclude the 1.x writer it only observes.
// ErrLocked means a live writer holds the source; ErrNoExistingLock means there
// is no ownership marker to inspect.
func ProbeExisting(databasePath string) error {
	_, lockPath, marker, err := existingLockTarget(databasePath)
	if err != nil {
		return err
	}
	file, err := openExistingLockFile(lockPath, os.O_RDONLY, marker)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	return probeLockFile(file)
}

// existingLockTarget validates the source database and its persistent ownership
// marker without opening the marker. It is the shared guard of the callers that
// open it: AcquireExisting takes the fence, ProbeExisting only observes it.
func existingLockTarget(databasePath string) (string, string, os.FileInfo, error) {
	absolutePath, err := filepath.Abs(databasePath)
	if err != nil {
		return "", "", nil, err
	}
	// Resolve an existing parent without using resolveDatabasePath, which mkdirs.
	directory, err := filepath.EvalSymlinks(filepath.Dir(absolutePath))
	if os.IsNotExist(err) {
		return "", "", nil, ErrNoExistingLock
	}
	if err != nil {
		return "", "", nil, err
	}
	absolutePath = filepath.Join(directory, filepath.Base(absolutePath))
	if _, err := InspectDatabaseFile(absolutePath); err != nil && !os.IsNotExist(err) {
		return "", "", nil, err
	}
	lockPath := absolutePath + ".manager.lock"
	marker, err := os.Lstat(lockPath)
	if os.IsNotExist(err) {
		return "", "", nil, ErrNoExistingLock
	}
	if err != nil {
		return "", "", nil, err
	}
	if !marker.Mode().IsRegular() {
		return "", "", nil, fmt.Errorf("%w: existing process lock is not a regular file: %s", ErrInvalidLockFile, lockPath)
	}
	return absolutePath, lockPath, marker, nil
}

// InspectDatabaseFile applies the shared source-database file policy: the path
// must name the database itself (never a symbolic link), a regular file, and a
// file reachable by exactly one link. It returns the inspected identity, which a
// reader compares its own descriptor against. A missing database is reported as
// os.IsNotExist, so a caller that tolerates an absent file can say so.
func InspectDatabaseFile(databasePath string) (os.FileInfo, error) {
	info, err := os.Lstat(databasePath)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: %s", ErrSymlinkedDatabase, databasePath)
	}
	if err := rejectHardLinkedDatabase(databasePath); err != nil {
		return nil, err
	}
	return info, nil
}

// InspectSourceFile applies the same policy to one file that sits beside a
// database — a journal, a WAL index, a WAL header — so every reader and every
// classifier of a source audits the members it reads and the members it must not
// read alike: a sidecar that is a link, a FIFO or a second name for another file
// is a source state no read may describe. A missing file is reported as
// os.IsNotExist, which is the normal shape of a cleanly stopped writer's tree.
func InspectSourceFile(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: %s", ErrSymlinkedDatabase, filepath.Base(path))
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: database file %s is not a regular file", ErrInvalidLockFile, filepath.Base(path))
	}
	if _, err := InspectDatabaseFile(path); err != nil {
		return nil, err
	}
	return info, nil
}

// InspectRegularSingleLink verifies via path metadata (without opening file
// contents) that path names a regular, non-symlink file with link count 1. It
// enforces the same non-symlink, regular-file, and single-link rules as
// InspectSourceFile while succeeding on a 0600 file owned by another user when
// the parent directory is searchable.
func InspectRegularSingleLink(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: %s", ErrSymlinkedDatabase, filepath.Base(path))
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: database file %s is not a regular file", ErrInvalidLockFile, filepath.Base(path))
	}
	multiple, err := hasMultipleLinksPath(path)
	if err != nil {
		return nil, err
	}
	if multiple {
		return nil, fmt.Errorf("%w for %s; replace hard-link aliases with one canonical database path", ErrHardLinked, path)
	}
	return info, nil
}

// openExistingLockFile opens an inspected existing marker without following
// symlinks or blocking on non-regular files, then confirms via fstat that the
// opened descriptor is still the same single-link regular file.
func openExistingLockFile(lockPath string, flags int, marker os.FileInfo) (*os.File, error) {
	file, err := openLockFile(lockPath, flags)
	if err != nil {
		if isSymlinkLoopError(err) || isNonRegularOpenError(err) || isNonRegularPathOnOpenError(lockPath, err) {
			return nil, fmt.Errorf("%w: %s: %w", ErrInvalidLockFile, lockPath, err)
		}
		return nil, err
	}
	if err := openedMarker(file, marker); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

// openedMarker re-checks that the opened descriptor is a regular file, is still
// the marker the target named, and that no second hard link reaches it.
func openedMarker(file *os.File, marker os.FileInfo) error {
	opened, err := file.Stat()
	if err != nil {
		return err
	}
	if !opened.Mode().IsRegular() {
		return fmt.Errorf("%w: existing process lock is not a regular file", ErrInvalidLockFile)
	}
	if !os.SameFile(marker, opened) {
		return fmt.Errorf("%w: %w", ErrInvalidLockFile, errReplacedLockInode)
	}
	if multiple, linkErr := hasMultipleLinks(file); linkErr != nil {
		return linkErr
	} else if multiple {
		return ErrHardLinked
	}
	return nil
}

// OpenedDatabase is the reader's openedMarker: it proves the descriptor a
// read-only reader opened is still the file that was inspected, and that no
// second hard link reaches it. A file swapped between the inspection and the
// open is refused instead of read.
func OpenedDatabase(file *os.File, inspected os.FileInfo) error {
	return openedIdentity(file, inspected, errors.New("source database changed during inspection"))
}

// openedIdentity proves an opened descriptor is the file that was inspected and
// that it is reachable by exactly one link.
func openedIdentity(file *os.File, inspected os.FileInfo, replaced error) error {
	opened, err := file.Stat()
	if err == nil && !os.SameFile(inspected, opened) {
		err = replaced
	}
	if err != nil {
		return err
	}
	if multiple, linkErr := hasMultipleLinks(file); linkErr != nil {
		return linkErr
	} else if multiple {
		return ErrHardLinked
	}
	return nil
}

func Acquire(databasePath string) (*Lock, error) {
	return acquire(databasePath, false)
}

// AcquireNew proves that this caller created the persistent ownership marker.
// An existing marker is rejected atomically, even when its owner released it.
func AcquireNew(databasePath string) (*Lock, error) {
	return acquire(databasePath, true)
}

const maxAcquireOpenAttempts = 8

func acquire(databasePath string, exclusive bool) (*Lock, error) {
	absolutePath, err := resolveDatabasePath(databasePath)
	if err != nil {
		return nil, err
	}
	lockPath := absolutePath + ".manager.lock"
	if exclusive {
		file, err := openLockFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_RDWR)
		if err != nil {
			if isSymlinkLoopError(err) || isNonRegularOpenError(err) {
				return nil, fmt.Errorf("%w: %s: %w", ErrInvalidLockFile, lockPath, err)
			}
			return nil, fmt.Errorf("open manager database process lock %s: %w", lockPath, err)
		}
		return finalizeCreatedLock(file, absolutePath, lockPath, true)
	}

	// Never pass O_CREAT when opening an existing lock file so kernels enforcing
	// fs.protected_regular=2 in sticky directories do not reject cross-UID opens.
	var lastErr error
	for attempt := range maxAcquireOpenAttempts {
		file, err := openLockFile(lockPath, os.O_RDWR)
		if err == nil {
			info, statErr := file.Stat()
			if statErr != nil {
				_ = file.Close()
				return nil, fmt.Errorf("inspect manager database process lock %s: %w", lockPath, statErr)
			}
			if !info.Mode().IsRegular() {
				_ = file.Close()
				return nil, fmt.Errorf("%w: %s is not a regular file", ErrInvalidLockFile, lockPath)
			}
			if lockErr := lockFile(file); lockErr != nil {
				_ = file.Close()
				if errors.Is(lockErr, ErrLocked) {
					return nil, fmt.Errorf("%w for %s", ErrLocked, absolutePath)
				}
				return nil, fmt.Errorf("acquire manager database process lock %s: %w", lockPath, lockErr)
			}
			lock := &Lock{file: file, databasePath: absolutePath, lockPath: lockPath, mode: lockExclusive}
			if valErr := lock.Validate(); valErr != nil {
				_ = errors.Join(unlockFile(file), file.Close())
				if (errors.Is(valErr, os.ErrNotExist) || errors.Is(valErr, errReplacedLockInode)) && attempt < maxAcquireOpenAttempts-1 {
					lastErr = valErr
					continue
				}
				return nil, valErr
			}
			if tightenErr := tightenLockFile(file); tightenErr != nil {
				_ = errors.Join(unlockFile(file), file.Close())
				return nil, fmt.Errorf("chmod manager database process lock %s: %w", lockPath, tightenErr)
			}
			return lock, nil
		}

		if errors.Is(err, os.ErrNotExist) {
			created, createErr := openLockFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_RDWR)
			if createErr != nil {
				if errors.Is(createErr, os.ErrExist) {
					lastErr = createErr
					continue
				}
				if isSymlinkLoopError(createErr) || isNonRegularOpenError(createErr) {
					return nil, fmt.Errorf("%w: %s: %w", ErrInvalidLockFile, lockPath, createErr)
				}
				return nil, fmt.Errorf("create manager database process lock %s: %w", lockPath, createErr)
			}
			return finalizeCreatedLock(created, absolutePath, lockPath, false)
		}

		if isSymlinkLoopError(err) || isNonRegularOpenError(err) || isNonRegularPathOnOpenError(lockPath, err) {
			return nil, fmt.Errorf("%w: %s: %w", ErrInvalidLockFile, lockPath, err)
		}
		return nil, fmt.Errorf("open manager database process lock %s: %w", lockPath, err)
	}
	return nil, fmt.Errorf("open manager database process lock %s: %w", lockPath, lastErr)
}

func finalizeCreatedLock(file *os.File, absolutePath, lockPath string, exclusive bool) (*Lock, error) {
	info, err := file.Stat()
	if err != nil {
		cleanupCreatedLockFile(file, lockPath, false)
		return nil, fmt.Errorf("inspect manager database process lock %s: %w", lockPath, err)
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrInvalidLockFile, lockPath)
	}
	if err := lockFile(file); err != nil {
		if errors.Is(err, ErrLocked) {
			// Another process locked the file before we could; never unlink it.
			_ = file.Close()
			return nil, fmt.Errorf("%w for %s", ErrLocked, absolutePath)
		}
		cleanupCreatedLockFile(file, lockPath, false)
		return nil, fmt.Errorf("acquire manager database process lock %s: %w", lockPath, err)
	}
	lock := &Lock{file: file, databasePath: absolutePath, lockPath: lockPath, mode: lockExclusive, createdNew: exclusive}
	if err := lock.Validate(); err != nil {
		cleanupCreatedLockFile(file, lockPath, true)
		return nil, err
	}
	if err := tightenLockFile(file); err != nil {
		cleanupCreatedLockFile(file, lockPath, true)
		return nil, fmt.Errorf("chmod manager database process lock %s: %w", lockPath, err)
	}
	return lock, nil
}

func cleanupCreatedLockFile(file *os.File, lockPath string, locked bool) {
	if file == nil {
		return
	}
	if info, err := file.Stat(); err == nil && info.Mode().IsRegular() {
		if current, lstatErr := os.Lstat(lockPath); lstatErr == nil && current.Mode().IsRegular() && os.SameFile(info, current) {
			if multiple, linkErr := hasMultipleLinks(file); linkErr == nil && !multiple {
				_ = os.Remove(lockPath)
			}
		}
	}
	if locked {
		_ = unlockFile(file)
	}
	_ = file.Close()
}

func rejectHardLinkedDatabaseNoOpen(databasePath string) error {
	info, err := os.Lstat(databasePath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect manager database type: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return ErrSymlinkedDatabase
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: manager database is not a regular file", ErrInvalidLockFile)
	}
	if multiple, err := hasMultipleLinksPath(databasePath); err != nil {
		return err
	} else if multiple {
		return ErrHardLinked
	}
	return nil
}

func rejectHardLinkedDatabase(databasePath string) error {
	info, err := os.Lstat(databasePath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect manager database type: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return ErrSymlinkedDatabase
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: manager database is not a regular file", ErrInvalidLockFile)
	}
	if multiple, err := hasMultipleLinksPath(databasePath); err != nil {
		return err
	} else if multiple {
		return ErrHardLinked
	}
	// Re-check through a non-following, non-blocking descriptor. A FIFO swapped
	// into the name after lstat must not hang a worker holding the ownership fence.
	file, err := openLockFile(databasePath, os.O_RDONLY)
	if err != nil {
		if isSymlinkLoopError(err) || isNonRegularOpenError(err) {
			return fmt.Errorf("%w: %w", ErrInvalidLockFile, err)
		}
		return fmt.Errorf("inspect manager database links: %w", err)
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil {
		return err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return fmt.Errorf("%w: manager database changed during inspection", ErrInvalidLockFile)
	}
	if multiple, err := hasMultipleLinks(file); err != nil {
		return err
	} else if multiple {
		return ErrHardLinked
	}
	return nil
}

func resolveDatabasePath(databasePath string) (string, error) {
	absolutePath, err := filepath.Abs(databasePath)
	if err != nil {
		return "", fmt.Errorf("resolve manager database path: %w", err)
	}
	absolutePath = filepath.Clean(absolutePath)
	directory := filepath.Dir(absolutePath)
	_, dirStatErr := os.Lstat(directory)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return "", fmt.Errorf("create manager database directory: %w", err)
	}
	if errors.Is(dirStatErr, os.ErrNotExist) {
		_ = os.Chmod(directory, 0o700)
	}
	resolvedDirectory, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return "", fmt.Errorf("resolve manager database directory: %w", err)
	}
	resolvedPath := filepath.Join(resolvedDirectory, filepath.Base(absolutePath))
	if info, err := os.Lstat(resolvedPath); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			if _, statErr := os.Stat(resolvedPath); errors.Is(statErr, os.ErrNotExist) {
				return "", errDanglingDatabaseSymlink
			}
			return "", fmt.Errorf("%w: manager database path is a symbolic link; point the command at the database itself: %s", ErrSymlinkedDatabase, resolvedPath)
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("%w: manager database is not a regular file", ErrInvalidLockFile)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("inspect manager database file: %w", err)
	}
	return filepath.Clean(resolvedPath), nil
}

func (l *Lock) DatabasePath() string {
	if l == nil {
		return ""
	}
	return l.databasePath
}

func (l *Lock) Path() string {
	if l == nil {
		return ""
	}
	return l.lockPath
}

// Tighten applies the owner-only mode to a marker this process is about to own.
// It is the explicit half of acquisition: the fence itself never changes the
// file, because a source the admission then refuses must be left exactly as it
// was found. A refused admission that had already chmodded a root-owned 1.x
// marker would have written to the volume the read-only surface promises to
// preserve and would have refreshed the change stamp the observation cache is
// keyed on. Callers invoke it only after the source has been admitted for
// writable startup, and it only ever acts on the marker the held fence names.
func (l *Lock) Tighten() error {
	if l == nil || l.file == nil {
		return errors.New("manager ownership lock is unavailable")
	}
	if err := l.Validate(); err != nil {
		return err
	}
	if err := tightenLockFile(l.file); err != nil {
		return fmt.Errorf("chmod manager database process lock %s: %w", l.lockPath, err)
	}
	return nil
}

// validateHeldMarker checks the held lock file descriptor and pathname without
// opening or closing l.databasePath. Callers that finalize receipts while a
// live SQLite pool holds POSIX fcntl record locks on l.databasePath must use
// this plus rejectHardLinkedDatabaseNoOpen so closing a probe descriptor on the
// database inode cannot drop SQLite's process-scoped POSIX record locks.
func (l *Lock) validateHeldMarker() error {
	if l == nil || l.file == nil {
		return errors.New("manager ownership lock is unavailable")
	}
	held, err := l.file.Stat()
	if err != nil {
		return err
	}
	if !held.Mode().IsRegular() {
		return fmt.Errorf("%w: manager ownership lock is not a regular file", ErrInvalidLockFile)
	}
	current, err := os.Lstat(l.lockPath)
	if err != nil {
		return err
	}
	if !current.Mode().IsRegular() {
		return fmt.Errorf("%w: manager ownership lock is not a regular file", ErrInvalidLockFile)
	}
	if !os.SameFile(held, current) {
		return fmt.Errorf("%w: %w", ErrInvalidLockFile, errReplacedLockInode)
	}
	if multiple, err := hasMultipleLinks(l.file); err != nil {
		return err
	} else if multiple {
		return ErrHardLinked
	}
	return nil
}

// IsExclusive reports whether the lock was acquired exclusively. Use Validate
// to check that the fence is still held and its marker has not been replaced.
func (l *Lock) IsExclusive() bool { return l != nil && l.file != nil && l.mode == lockExclusive }

// Validate detects a closed fence or replacement of its persistent lock file.
func (l *Lock) Validate() error {
	if err := l.validateHeldMarker(); err != nil {
		return err
	}
	return rejectHardLinkedDatabase(l.databasePath)
}

func (l *Lock) Close() error {
	return l.close(false)
}

// DiscardNew removes only this caller's exclusively created marker, while its
// ownership fence is still held. Callers must first prove that no source assets
// were written. Closing an ordinary or already closed lock never removes it.
func (l *Lock) DiscardNew() error {
	return l.close(true)
}

func (l *Lock) close(discard bool) error {
	if l == nil || l.file == nil {
		return nil
	}
	l.closeOnce.Do(func() {
		if discard {
			if !l.createdNew {
				l.closeErr = errors.New("cannot discard a pre-existing ownership marker")
			} else if err := l.Validate(); err != nil {
				l.closeErr = err
			} else if _, err := os.Lstat(l.databasePath); !os.IsNotExist(err) {
				l.closeErr = errors.New("cannot discard ownership marker with database evidence")
			} else if multiple, err := hasMultipleLinks(l.file); err != nil || multiple {
				l.closeErr = errors.Join(err, ErrHardLinked)
			} else {
				l.closeErr = os.Remove(l.lockPath)
			}
		}
		l.closeErr = errors.Join(l.closeErr, unlockFile(l.file), l.file.Close())
	})
	return l.closeErr
}
