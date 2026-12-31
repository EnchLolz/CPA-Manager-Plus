package sqlite

import (
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func Open(path string) (*sql.DB, error) {
	db, _, err := OpenTracked(path)
	return db, err
}

// OpenTracked opens and migrates the SQLite database at path and returns a
// waitClosed function that blocks without polling or giving up until every
// underlying driver.Conn opened by the pool has completed Close().
func OpenTracked(path string) (*sql.DB, func(), error) {
	return OpenTrackedWithOptions(Options{Path: path})
}

func OpenWithOptions(options Options) (*sql.DB, error) {
	db, _, err := OpenTrackedWithOptions(options)
	return db, err
}

// OpenUpgradeOperations opens the SQLite database at path and ensures only the
// upgrade operation state tables and columns exist without inspecting,
// recreating, or rebuilding usage monitoring or pricing derivations. Callers
// that record reconciliation refusal/invalidation or rollback state on a
// potentially damaged v2 target database must use this entrypoint rather than
// Open so missing derived tables neither block recovery nor get rebuilt as a
// side effect.
func OpenUpgradeOperations(path string) (*sql.DB, error) {
	db, _, err := openTrackedWithMigrator(Options{Path: path}, MigrateUpgradeOperations)
	return db, err
}

func OpenTrackedWithOptions(options Options) (*sql.DB, func(), error) {
	return openTrackedWithMigrator(options, Migrate)
}

// PlatformVFSReady verifies that the platform SQLite VFS safety guard is active
// before any direct SQLite open that can create or map local sidecar files.
func PlatformVFSReady() error {
	return platformVFSReady()
}

func openTrackedWithMigrator(options Options, migrate func(*sql.DB) error) (*sql.DB, func(), error) {
	if err := platformVFSReady(); err != nil {
		return nil, nil, err
	}
	dbPath, err := filepath.Abs(options.Path)
	if err != nil {
		return nil, nil, err
	}
	dbPath = filepath.Clean(dbPath)

	unlock := lockDatabaseMigration(dbPath)
	defer unlock()

	if err := ensureDatabaseParentDirectory(filepath.Dir(dbPath)); err != nil {
		return nil, nil, err
	}
	precreated, err := preparePrivateDatabaseFile(dbPath)
	if err != nil {
		if precreated {
			removeEmptyPrecreatedFile(dbPath)
		}
		return nil, nil, enrichOpenError(dbPath, err)
	}
	baseConnector, err := NewConnector(dbPath)
	if err != nil {
		if precreated {
			removeEmptyPrecreatedFile(dbPath)
		}
		return nil, nil, enrichOpenError(dbPath, err)
	}
	tracked, waitClosed := WrapConnectorWithCloseWaiter(baseConnector)
	db := sql.OpenDB(tracked)
	db.SetMaxOpenConns(options.maxOpenConns())
	db.SetMaxIdleConns(options.maxIdleConns())
	db.SetConnMaxIdleTime(options.connMaxIdleTime())
	completed := false
	defer func() {
		if !completed {
			_ = db.Close()
			waitClosed()
			if precreated {
				removeEmptyPrecreatedFile(dbPath)
			}
		}
	}()
	if err := runMigrateWithBusyRetry(db, migrate); err != nil {
		return nil, nil, enrichOpenError(dbPath, err)
	}
	if err := enforcePrivateDatabaseFiles(dbPath); err != nil {
		return nil, nil, err
	}
	completed = true
	return db, waitClosed, nil
}

// databaseMigrationLocks serializes opens and schema migrations per cleaned
// absolute database path within the current process.
//
// Why this spans file preparation through post-migration enforcement:
//   - Migrate plans derived-table rebuilds from schema inspections taken before
//     its write transactions, so concurrent migrations of one database must
//     not interleave.
//   - Concurrent first-time opens on a missing database would otherwise race on
//     preparePrivateDatabaseFile and removeEmptyPrecreatedFile (for example, a
//     failing opener unlinking a zero-byte file underneath an active opener).
//
// Limitations of path-based locking:
//   - Keys are normalized with filepath.Abs + filepath.Clean only; path-based
//     locking does not unify filesystem aliases (symlinks, bind mounts, hard
//     links, or Windows short/UNC path variants) or case differences on
//     case-insensitive filesystems such as Windows or macOS. (Private open
//     enforcement already refuses symlinked and hard-linked database members.)
//   - Serialization applies within this process only; cross-process contention
//     and external SQLite handles continue to rely on SQLite file locking,
//     busy_timeout, and runMigrateWithBusyRetry.
var databaseMigrationLocks = struct {
	sync.Mutex
	byPath map[string]*databaseMigrationLock
}{byPath: make(map[string]*databaseMigrationLock)}

type databaseMigrationLock struct {
	sync.Mutex
	refs int
}

func lockDatabaseMigration(dbPath string) func() {
	key := filepath.Clean(dbPath)
	databaseMigrationLocks.Lock()
	lock := databaseMigrationLocks.byPath[key]
	if lock == nil {
		lock = &databaseMigrationLock{}
		databaseMigrationLocks.byPath[key] = lock
	}
	lock.refs++
	databaseMigrationLocks.Unlock()

	lock.Lock()
	return func() {
		lock.Unlock()
		databaseMigrationLocks.Lock()
		lock.refs--
		if lock.refs == 0 {
			delete(databaseMigrationLocks.byPath, key)
		}
		databaseMigrationLocks.Unlock()
	}
}

func ensureDatabaseParentDirectory(dir string) error {
	if _, err := os.Lstat(dir); err == nil {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}

func preparePrivateDatabaseFile(dbPath string) (bool, error) {
	if _, err := os.Lstat(dbPath); err == nil {
		return false, enforcePrivateDatabaseFiles(dbPath)
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	// Inspect any pre-existing -wal, -shm, or -journal sidecars before creating
	// a fresh main database file or allowing SQLite to open/truncate sidecars.
	if err := enforcePrivateDatabaseFiles(dbPath); err != nil {
		return false, err
	}
	file, err := os.OpenFile(dbPath, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		if closeErr := file.Close(); closeErr != nil {
			return true, closeErr
		}
		return true, enforcePrivateDatabaseFiles(dbPath)
	}
	if !errors.Is(err, os.ErrExist) {
		return false, err
	}
	return false, enforcePrivateDatabaseFiles(dbPath)
}

func removeEmptyPrecreatedFile(dbPath string) {
	if info, err := processlock.InspectRegularSingleLink(dbPath); err == nil && info.Size() == 0 {
		_ = os.Remove(dbPath)
	}
}

// errRefusedDatabaseMember marks a database or sidecar refused by the private
// open path: the file was a symlink or otherwise not the regular, single-link
// file this store owns. It wraps the syscall-level cause for diagnostics.
var errRefusedDatabaseMember = errors.New("manager database member refused")

// Tighten through a validated descriptor, not a second path lookup that could
// follow a swapped-in symlink or change another name of a hard-linked inode.
func tightenPrivateDatabaseMember(path string) error {
	info, err := processlock.InspectRegularSingleLink(path)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", errRefusedDatabaseMember, filepath.Base(path), err)
	}
	// Never open and close a descriptor when the member already carries the
	// tight permissions enforceable on this platform: closing any descriptor to
	// an open SQLite database or -shm inode in the same process drops POSIX fcntl
	// record locks held by active connections.
	if databaseMemberPermissionsTight(info) {
		return nil
	}
	file, err := openDatabaseFileNoFollow(path)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", errRefusedDatabaseMember, filepath.Base(path), err)
	}
	defer func() { _ = file.Close() }()
	if err := processlock.OpenedDatabase(file, info); err != nil {
		return err
	}
	opened, err := file.Stat()
	if err != nil {
		return err
	}
	if !opened.Mode().IsRegular() {
		return processlock.ErrInvalidLockFile
	}
	if databaseMemberPermissionsTight(opened) {
		return nil
	}
	return file.Chmod(0o600)
}

func enforcePrivateDatabaseFiles(dbPath string) error {
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		if err := tightenPrivateDatabaseMember(dbPath + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// enrichOpenError adds actionable context to the few SQLite result codes known
// to fail startup in hardened containers. Other errors pass through unchanged
// and the original error always stays in the chain.
func enrichOpenError(dbPath string, err error) error {
	if err == nil {
		return nil
	}
	var sqliteErr *sqlite.Error
	if !errors.As(err, &sqliteErr) {
		return err
	}
	if message := openDiagnostic(sqliteErr.Code(), dbPath); message != "" {
		return fmt.Errorf("%s: %w", message, err)
	}
	return err
}

const (
	migrateBusyRetryBudget = 12 * time.Second
	migrateBusyBackoffMin  = 25 * time.Millisecond
	migrateBusyBackoffMax  = 250 * time.Millisecond
)

func runMigrateWithBusyRetry(db *sql.DB, migrate func(*sql.DB) error) error {
	deadline := time.Now().Add(migrateBusyRetryBudget)
	backoff := migrateBusyBackoffMin
	for {
		err := migrate(db)
		if err == nil || !isSQLiteBusyOrLocked(err) {
			return err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return err
		}
		delay := jitteredBackoff(backoff)
		if delay > remaining {
			delay = remaining
		}
		time.Sleep(delay)
		backoff = min(backoff*2, migrateBusyBackoffMax)
	}
}

func jitteredBackoff(base time.Duration) time.Duration {
	half := base / 2
	if half <= 0 {
		return base
	}
	return half + time.Duration(rand.Int64N(int64(half)+1))
}

func isSQLiteBusyOrLocked(err error) bool {
	if err == nil {
		return false
	}
	var sqliteErr *sqlite.Error
	if !errors.As(err, &sqliteErr) {
		return false
	}
	switch sqliteErr.Code() {
	case sqlite3.SQLITE_BUSY,
		sqlite3.SQLITE_BUSY_RECOVERY,
		sqlite3.SQLITE_BUSY_SNAPSHOT,
		sqlite3.SQLITE_LOCKED,
		sqlite3.SQLITE_LOCKED_SHAREDCACHE:
		return true
	default:
		return false
	}
}

// openDiagnostic maps a SQLite result code to startup context, or returns an
// empty string when the code needs no extra context.
func openDiagnostic(code int, dbPath string) string {
	switch {
	case code == sqlite3.SQLITE_IOERR_GETTEMPPATH:
		return "SQLite temporary directory is unavailable; configure a writable operating-system temporary directory"
	case code == sqlite3.SQLITE_READONLY:
		return fmt.Sprintf("SQLite database is not writable at %q; check file ownership, permissions, and whether the database volume is writable", dbPath)
	default:
		return ""
	}
}

func dataSourceName(path string) string {
	uriPath := filepath.ToSlash(path)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	dsn := &url.URL{Scheme: "file", Path: uriPath}
	query := dsn.Query()
	query.Add("_txlock", "immediate")
	query.Add("_pragma", "busy_timeout(5000)")
	query.Add("_pragma", "foreign_keys(1)")
	query.Add("_pragma", "synchronous(FULL)")
	dsn.RawQuery = query.Encode()
	return dsn.String()
}
