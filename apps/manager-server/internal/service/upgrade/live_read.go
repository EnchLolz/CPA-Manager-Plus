package upgrade

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	managersqlite "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/sqliteutil"
	modernsqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// ErrLiveReadIneligible reports that a database did not satisfy the strict
// gates required for a controlled live read-only direct open, so the caller
// must fall back to the snapshot path.
var ErrLiveReadIneligible = errors.New("live read-only direct open is not eligible")

// liveReadEUID is a package-private test seam for verifying same-UID ownership
// checks without switching process credentials. Production never overrides it.
var liveReadEUID = os.Geteuid

// OpenLiveReadOnly opens an actively held WAL Manager database directly in
// read-only mode when every ownership, sidecar, lock, and writability gate
// passes. The returned Snapshot has an empty Dir so Close only closes db, runs
// cleanup, and never removes any path on disk.
//
// OpenLiveReadOnly is intended for separate CLI processes (never co-located
// with an active in-process SQLite handle on the same database, because
// closing any descriptor on the same inode drops SQLite's internal POSIX fcntl
// advisory locks for the entire process, distinct from processlock's flock).
// Same-process callers that may run concurrently should use
// WithLiveReadOrSnapshotRetry, which serializes live-read open, use, and close
// per canonical database path.
func OpenLiveReadOnly(ctx context.Context, databasePath string) (*Snapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	canonPath, err := canonicalizeLiveReadPath(databasePath)
	if err != nil {
		return nil, ErrLiveReadIneligible
	}
	return openLiveReadOnlyCanonical(ctx, canonPath)
}

func canonicalizeLiveReadPath(databasePath string) (string, error) {
	if strings.TrimSpace(databasePath) == "" {
		return "", ErrLiveReadIneligible
	}
	absPath, err := filepath.Abs(databasePath)
	if err != nil {
		return "", ErrLiveReadIneligible
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(absPath))
	if err != nil {
		return "", ErrLiveReadIneligible
	}
	return filepath.Join(dir, filepath.Base(absPath)), nil
}

type liveReadMutexEntry struct {
	mu   sync.Mutex
	refs int
}

var (
	liveReadPathMutexesMu sync.Mutex
	liveReadPathMutexes   = make(map[string]*liveReadMutexEntry)
)

func lockLiveReadPath(canonPath string) func() {
	liveReadPathMutexesMu.Lock()
	entry := liveReadPathMutexes[canonPath]
	if entry == nil {
		entry = &liveReadMutexEntry{}
		liveReadPathMutexes[canonPath] = entry
	}
	entry.refs++
	liveReadPathMutexesMu.Unlock()

	entry.mu.Lock()
	var once sync.Once
	return func() {
		once.Do(func() {
			entry.mu.Unlock()
			liveReadPathMutexesMu.Lock()
			entry.refs--
			if entry.refs == 0 {
				delete(liveReadPathMutexes, canonPath)
			}
			liveReadPathMutexesMu.Unlock()
		})
	}
}

func openLiveReadOnlyCanonical(ctx context.Context, canonPath string) (*Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	mainInfo, err := inspectSnapshotSourceFile(canonPath)
	if err != nil || mainInfo.Size() == 0 {
		return nil, ErrLiveReadIneligible
	}
	walInfo, err := inspectSnapshotSourceFile(canonPath + "-wal")
	if err != nil {
		return nil, ErrLiveReadIneligible
	}
	shmInfo, err := inspectSnapshotSourceFile(canonPath + "-shm")
	if err != nil || shmInfo.Size() == 0 {
		return nil, ErrLiveReadIneligible
	}
	if journalInfo, sideErr := inspectSnapshotSourceFile(canonPath + "-journal"); sideErr == nil {
		if journalInfo.Size() > 0 {
			return nil, ErrLiveReadIneligible
		}
	} else if !os.IsNotExist(sideErr) {
		return nil, ErrLiveReadIneligible
	}
	if probeErr := processlock.ProbeExisting(canonPath); !errors.Is(probeErr, processlock.ErrLocked) {
		return nil, ErrLiveReadIneligible
	}
	releaseNoCreate, noCreateEnforced := managersqlite.DisallowCreateForDatabase(canonPath)
	transferred := false
	defer func() {
		if !transferred {
			releaseNoCreate()
		}
	}()
	identity, ok := liveReadEligiblePlatform(canonPath, mainInfo, walInfo, shmInfo, noCreateEnforced)
	if !ok {
		return nil, ErrLiveReadIneligible
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", liveReadDataSourceName(canonPath))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if !liveReadIdentityMatches(canonPath, identity) {
		_ = db.Close()
		return nil, ErrLiveReadIneligible
	}
	if probeErr := processlock.ProbeExisting(canonPath); !errors.Is(probeErr, processlock.ErrLocked) {
		_ = db.Close()
		return nil, ErrLiveReadIneligible
	}
	transferred = true
	return &Snapshot{
		path:    canonPath,
		db:      db,
		cleanup: releaseNoCreate,
	}, nil
}

// WithLiveReadOrSnapshotRetry attempts a controlled read-only direct open when
// an active Manager holds processlock LOCK_EX over a writable WAL database, so
// large active databases can be queried without copying gigabytes into scratch.
// When the live path is ineligible or hits a transient open/ping/SQLite error,
// it falls back to WithSnapshotRetry with openSnapshot. Deterministic
// application, schema, and context errors from fn are returned directly.
func WithLiveReadOrSnapshotRetry(
	ctx context.Context,
	openSnapshot func(context.Context, string, string) (*Snapshot, error),
	databasePath string,
	scratchBase string,
	fn func(*Snapshot) error,
) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var (
		liveErr  error
		fnErr    error
		closeErr error
	)
	canonPath, canonErr := canonicalizeLiveReadPath(databasePath)
	if canonErr != nil {
		liveErr = ErrLiveReadIneligible
	} else {
		func() {
			unlock := lockLiveReadPath(canonPath)
			defer unlock()
			var liveSnap *Snapshot
			liveSnap, liveErr = openLiveReadOnlyCanonical(ctx, canonPath)
			if liveErr != nil {
				return
			}
			defer func() {
				closeErr = liveSnap.Close()
			}()
			fnErr = fn(liveSnap)
		}()
	}
	if liveErr == nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			if fnErr != nil && !isTransientLiveReadError(fnErr) {
				return fnErr
			}
			return ctxErr
		}
		if fnErr != nil {
			if !isTransientLiveReadError(fnErr) {
				return fnErr
			}
		} else if closeErr != nil {
			if !isTransientLiveReadError(closeErr) {
				return closeErr
			}
		} else {
			return nil
		}
	} else if errors.Is(liveErr, context.Canceled) || errors.Is(liveErr, context.DeadlineExceeded) || ctx.Err() != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return liveErr
	}
	return WithSnapshotRetry(ctx, openSnapshot, databasePath, scratchBase, fn)
}

func liveReadDataSourceName(path string) string {
	uriPath := filepath.ToSlash(path)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	dsn := &url.URL{Scheme: "file", Path: uriPath}
	query := dsn.Query()
	query.Set("mode", "ro")
	query.Add("_pragma", "query_only(1)")
	query.Add("_pragma", "busy_timeout(5000)")
	dsn.RawQuery = query.Encode()
	return dsn.String()
}

func isTransientLiveReadError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if sqliteutil.IsBusyError(err) {
		return true
	}
	var sqliteErr *modernsqlite.Error
	if errors.As(err, &sqliteErr) {
		switch sqliteErr.Code() & 0xff {
		case sqlite3.SQLITE_BUSY,
			sqlite3.SQLITE_LOCKED,
			sqlite3.SQLITE_IOERR,
			sqlite3.SQLITE_READONLY,
			sqlite3.SQLITE_CANTOPEN,
			sqlite3.SQLITE_PROTOCOL:
			return true
		}
	}
	return false
}
