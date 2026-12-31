package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
)

func TestDataSourceNameEncodesWindowsDrivePath(t *testing.T) {
	dsn := dataSourceName("C:/CPA Manager/data/usage ? #.sqlite")
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse data source name: %v", err)
	}
	if parsed.Scheme != "file" {
		t.Fatalf("scheme = %q, want file", parsed.Scheme)
	}
	if parsed.Host != "" {
		t.Fatalf("host = %q, want empty", parsed.Host)
	}
	if want := "/C:/CPA Manager/data/usage ? #.sqlite"; parsed.Path != want {
		t.Fatalf("path = %q, want %q", parsed.Path, want)
	}
	wantPragmas := []string{
		"busy_timeout(5000)",
		"foreign_keys(1)",
		"synchronous(FULL)",
	}
	if pragmas := parsed.Query()["_pragma"]; !slices.Equal(pragmas, wantPragmas) {
		t.Fatalf("pragmas = %q, want %q", pragmas, wantPragmas)
	}
	if txLock := parsed.Query().Get("_txlock"); txLock != "immediate" {
		t.Fatalf("txlock = %q, want immediate", txLock)
	}
}

func TestOpenWithOptionsSupportsRelativePath(t *testing.T) {
	t.Chdir(t.TempDir())
	dbPath := filepath.Join("data", "usage.sqlite")
	db, err := OpenWithOptions(Options{Path: dbPath})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close sqlite: %v", err)
	}
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("stat sqlite database: %v", err)
	}
}

func TestOpenWithOptionsAppliesConnectionDefaults(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "usage #.sqlite")
	db, err := OpenWithOptions(Options{Path: dbPath})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Close()
	})

	connections := make([]*sql.Conn, 0, defaultMaxOpenConns)
	for i := 0; i < defaultMaxOpenConns; i++ {
		conn, err := db.Conn(context.Background())
		if err != nil {
			t.Fatalf("open connection %d: %v", i, err)
		}
		connections = append(connections, conn)
		assertConnectionPragmas(t, conn)
	}

	stats := db.Stats()
	if stats.MaxOpenConnections != defaultMaxOpenConns {
		t.Fatalf("MaxOpenConnections = %d, want %d", stats.MaxOpenConnections, defaultMaxOpenConns)
	}
	if stats.OpenConnections != defaultMaxOpenConns || stats.InUse != defaultMaxOpenConns {
		t.Fatalf("open/in-use connections = %d/%d, want %d/%d", stats.OpenConnections, stats.InUse, defaultMaxOpenConns, defaultMaxOpenConns)
	}

	for i, conn := range connections {
		if err := conn.Close(); err != nil {
			t.Fatalf("close connection %d: %v", i, err)
		}
	}
	stats = db.Stats()
	if stats.Idle != defaultMaxIdleConns {
		t.Fatalf("idle connections = %d, want %d", stats.Idle, defaultMaxIdleConns)
	}
	if stats.MaxIdleClosed != int64(defaultMaxOpenConns-defaultMaxIdleConns) {
		t.Fatalf("MaxIdleClosed = %d, want %d", stats.MaxIdleClosed, defaultMaxOpenConns-defaultMaxIdleConns)
	}
}

func TestOpenWithOptionsBeginsWriteTransactionsImmediately(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Close()
	})
	if _, err := db.Exec(`create table write_lock_test (id integer primary key)`); err != nil {
		t.Fatalf("create write lock fixture: %v", err)
	}

	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin write transaction: %v", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	started := make(chan struct{})
	writeResult := make(chan error, 1)
	go func() {
		close(started)
		_, err := db.Exec(`insert into write_lock_test (id) values (1)`)
		writeResult <- err
	}()
	<-started

	select {
	case err := <-writeResult:
		t.Fatalf("competing write completed before transaction release: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	if err := tx.Rollback(); err != nil {
		t.Fatalf("rollback write transaction: %v", err)
	}
	select {
	case err := <-writeResult:
		if err != nil {
			t.Fatalf("competing write after transaction release: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("competing write did not resume after transaction release")
	}
}

func TestRequireExistingDataKeyRejectsMissingKeyForEncryptedCPAConnection(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "usage.sqlite")
	protector, err := security.NewProtector([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("create protector: %v", err)
	}
	db, err := sql.Open("sqlite", dataSourceName(dbPath))
	if err != nil {
		t.Fatalf("open fixture sqlite: %v", err)
	}
	if err := Migrate(db); err != nil {
		_ = db.Close()
		t.Fatalf("migrate fixture sqlite: %v", err)
	}
	// Keep this fixture at the raw storage boundary: the guard must recognize
	// the encrypted envelope without opening the normal protected Store.
	protected, err := protector.ProtectString("cpa-management-key")
	if err != nil {
		_ = db.Close()
		t.Fatalf("protect fixture key: %v", err)
	}
	if _, err := db.Exec(`insert into settings(key, value, updated_at_ms) values(?, ?, 1)`,
		"manager_config_v1",
		`{"cpaConnection":{"cpaBaseUrl":"http://cpa.local:8317","managementKey":"`+protected+`"}}`,
	); err != nil {
		_ = db.Close()
		t.Fatalf("write encrypted fixture setting: %v", err)
	}
	if _, err := db.Exec(`insert into settings(key, value, updated_at_ms) values(?, ?, 1)`,
		"bootstrap_state_v1",
		`{"connectionStorageMigrationVersion":2}`,
	); err != nil {
		_ = db.Close()
		t.Fatalf("write migrated bootstrap state: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close fixture sqlite: %v", err)
	}

	dataKeyPath := filepath.Join(t.TempDir(), "missing-data.key")
	err = RequireExistingDataKeyForEncryptedCPAConnection(
		context.Background(),
		dbPath,
		"",
		dataKeyPath,
	)
	if err == nil || !strings.Contains(err.Error(), "data key is missing") {
		t.Fatalf("missing data key guard error = %v", err)
	}
	if _, statErr := os.Stat(dataKeyPath); !os.IsNotExist(statErr) {
		t.Fatalf("guard unexpectedly created data key: %v", statErr)
	}
}

func TestRequireExistingDataKeyAllowsLegacyPrefixPlaintext(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "usage.sqlite")
	db, err := sql.Open("sqlite", dataSourceName(dbPath))
	if err != nil {
		t.Fatalf("open fixture sqlite: %v", err)
	}
	if err := Migrate(db); err != nil {
		_ = db.Close()
		t.Fatalf("migrate fixture sqlite: %v", err)
	}
	if _, err := db.Exec(`insert into settings(key, value, updated_at_ms) values(?, ?, 1)`,
		"manager_config_v1",
		`{"cpaConnection":{"cpaBaseUrl":"http://cpa.local:8317","managementKey":"enc:v1:legacy-real-key"}}`,
	); err != nil {
		_ = db.Close()
		t.Fatalf("write legacy fixture setting: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close fixture sqlite: %v", err)
	}

	if err := RequireExistingDataKeyForEncryptedCPAConnection(
		context.Background(),
		dbPath,
		"",
		filepath.Join(t.TempDir(), "new-data.key"),
	); err != nil {
		t.Fatalf("legacy prefix plaintext incorrectly rejected: %v", err)
	}
}

func TestInspectPersistedCPAConnectionStorageRejectsInvalidPostV2ManagementKey(t *testing.T) {
	tests := []struct {
		name  string
		key   string
		value string
	}{
		{
			name:  "setup malformed envelope",
			key:   "setup",
			value: `{"cpaBaseUrl":"http://cpa.local:8317","managementKey":"enc:v1:broken"}`,
		},
		{
			name:  "manager config malformed envelope",
			key:   "manager_config_v1",
			value: `{"cpaConnection":{"cpaBaseUrl":"http://cpa.local:8317","managementKey":"enc:v1:broken"}}`,
		},
		{
			name:  "setup plaintext",
			key:   "setup",
			value: `{"cpaBaseUrl":"http://cpa.local:8317","managementKey":"plain-old-key"}`,
		},
		{
			name:  "manager config plaintext",
			key:   "manager_config_v1",
			value: `{"cpaConnection":{"cpaBaseUrl":"http://cpa.local:8317","managementKey":"plain-old-key"}}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "usage.sqlite")
			db, err := sql.Open("sqlite", dataSourceName(dbPath))
			if err != nil {
				t.Fatalf("open fixture sqlite: %v", err)
			}
			if err := Migrate(db); err != nil {
				_ = db.Close()
				t.Fatalf("migrate fixture sqlite: %v", err)
			}
			for _, setting := range []struct {
				key   string
				value string
			}{
				{key: "bootstrap_state_v1", value: `{"connectionStorageMigrationVersion":2}`},
				{key: tt.key, value: tt.value},
			} {
				if _, err := db.Exec(`insert into settings(key, value, updated_at_ms) values(?, ?, 1)`, setting.key, setting.value); err != nil {
					_ = db.Close()
					t.Fatalf("write fixture setting %s: %v", setting.key, err)
				}
			}
			if err := db.Close(); err != nil {
				t.Fatalf("close fixture sqlite: %v", err)
			}

			_, err = InspectPersistedCPAConnectionStorage(context.Background(), dbPath)
			if err == nil || !strings.Contains(err.Error(), "corrupted persisted CPA connection") {
				t.Fatalf("inspection error = %v, want corrupted persisted CPA connection", err)
			}
		})
	}
}

func assertConnectionPragmas(t *testing.T, conn *sql.Conn) {
	t.Helper()
	for _, test := range []struct {
		name  string
		query string
		want  int
	}{
		{name: "busy timeout", query: "pragma busy_timeout", want: 5000},
		{name: "foreign keys", query: "pragma foreign_keys", want: 1},
		{name: "synchronous", query: "pragma synchronous", want: 2},
	} {
		var got int
		if err := conn.QueryRowContext(context.Background(), test.query).Scan(&got); err != nil {
			t.Fatalf("query %s: %v", test.name, err)
		}
		if got != test.want {
			t.Fatalf("%s = %d, want %d", test.name, got, test.want)
		}
	}
}

func TestOpenDiagnosticForGetTempPath(t *testing.T) {
	message := openDiagnostic(sqlite3.SQLITE_IOERR_GETTEMPPATH, "/data/usage.sqlite")
	for _, want := range []string{"temporary directory", "writable"} {
		if !strings.Contains(message, want) {
			t.Fatalf("diagnostic %q does not mention %q", message, want)
		}
	}
	for _, platformSpecific := range []string{"/tmp", "SQLITE_TMPDIR"} {
		if strings.Contains(message, platformSpecific) {
			t.Fatalf("diagnostic %q must not hard-code platform-specific guidance %q", message, platformSpecific)
		}
	}
}

func TestOpenDiagnosticForReadonly(t *testing.T) {
	message := openDiagnostic(sqlite3.SQLITE_READONLY, "/data/usage.sqlite")
	for _, want := range []string{"not writable", "/data/usage.sqlite", "ownership", "permissions"} {
		if !strings.Contains(message, want) {
			t.Fatalf("diagnostic %q does not mention %q", message, want)
		}
	}
}

func TestOpenDiagnosticForUnrecognizedCodes(t *testing.T) {
	for _, code := range []int{
		sqlite3.SQLITE_CANTOPEN,
		sqlite3.SQLITE_BUSY,
		sqlite3.SQLITE_IOERR,
		sqlite3.SQLITE_NOTADB,
		sqlite3.SQLITE_READONLY_DIRECTORY,
		sqlite3.SQLITE_READONLY_DBMOVED,
	} {
		if message := openDiagnostic(code, "/data/usage.sqlite"); message != "" {
			t.Fatalf("diagnostic %q returned for code %d, want no diagnostic", message, code)
		}
	}
}

func TestEnrichOpenErrorPassesUnknownErrorsThrough(t *testing.T) {
	plainErr := errors.New("boom")
	err := enrichOpenError("/data/usage.sqlite", plainErr)
	if err != plainErr || !errors.Is(err, plainErr) {
		t.Fatalf("enrichOpenError(plain error) = %v (%T), want the original error", err, err)
	}
}

func TestOpenWithOptionsPreservesUnrecognizedSQLiteError(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "usage.sqlite")
	if err := os.WriteFile(dbPath, []byte("this is not a sqlite database"), 0o644); err != nil {
		t.Fatalf("write fixture sqlite: %v", err)
	}
	db, err := OpenWithOptions(Options{Path: dbPath})
	if err == nil {
		_ = db.Close()
		t.Fatal("open garbage sqlite: expected error")
	}
	var sqliteErr *sqlite.Error
	if !errors.As(err, &sqliteErr) {
		t.Fatalf("error %q (%T) does not carry a *sqlite.Error", err, err)
	}
	if code := sqliteErr.Code(); code != sqlite3.SQLITE_NOTADB {
		t.Fatalf("fixture error code = %d, want SQLITE_NOTADB (%d)", code, sqlite3.SQLITE_NOTADB)
	}
	if message := err.Error(); strings.Contains(message, "temporary directory") || strings.Contains(message, "not writable") {
		t.Fatalf("unrecognized SQLite error was misclassified: %q", message)
	}
}

// databaseMemberModeInfo pins the mode bits databaseMemberPermissionsTight
// reads without touching the filesystem.
type databaseMemberModeInfo struct {
	os.FileInfo
	mode os.FileMode
}

func (i databaseMemberModeInfo) Mode() os.FileMode { return i.mode }

func TestDatabaseMemberPermissionsTight(t *testing.T) {
	if runtime.GOOS == "windows" {
		// Windows has no POSIX mode bits: Chmod(0o600) only clears the
		// read-only attribute, and Lstat reports a synthetic 0666/0444.
		for _, tc := range []struct {
			name string
			mode os.FileMode
			want bool
		}{
			{name: "writable_synthetic_0666", mode: 0o666, want: true},
			{name: "writable_owner_only", mode: 0o600, want: true},
			{name: "read_only_0444", mode: 0o444, want: false},
			{name: "read_only_0400", mode: 0o400, want: false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if got := databaseMemberPermissionsTight(databaseMemberModeInfo{mode: tc.mode}); got != tc.want {
					t.Fatalf("databaseMemberPermissionsTight(%#o) = %v, want %v", tc.mode, got, tc.want)
				}
			})
		}
		return
	}
	for _, tc := range []struct {
		name string
		mode os.FileMode
		want bool
	}{
		{name: "private_0600", mode: 0o600, want: true},
		{name: "group_or_world_readable_0644", mode: 0o644, want: false},
		{name: "writable_by_others_0666", mode: 0o666, want: false},
		{name: "setuid_4600", mode: os.ModeSetuid | 0o600, want: false},
		{name: "setgid_2600", mode: os.ModeSetgid | 0o600, want: false},
		{name: "sticky_1600", mode: os.ModeSticky | 0o600, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := databaseMemberPermissionsTight(databaseMemberModeInfo{mode: tc.mode}); got != tc.want {
				t.Fatalf("databaseMemberPermissionsTight(%#o) = %v, want %v", tc.mode, got, tc.want)
			}
		})
	}
}

func TestOpenCreatesPrivateDatabaseSidecarsAndDataKeyModes(t *testing.T) {
	baseDir := filepath.Join(t.TempDir(), "private-data")
	dbPath := filepath.Join(baseDir, "usage.sqlite")
	keyPath := filepath.Join(baseDir, "data.key")

	if _, created, err := security.LoadOrCreateDataKey("", keyPath); err != nil || !created {
		t.Fatalf("LoadOrCreateDataKey: created=%v err=%v", created, err)
	}

	db, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open(%s): %v", dbPath, err)
	}
	defer func() {
		_ = db.Close()
	}()

	if _, err := db.Exec(`insert into settings(key, value, updated_at_ms) values('mode_probe', '{}', 1)`); err != nil {
		t.Fatalf("write sqlite row to materialize WAL/SHM: %v", err)
	}

	dirInfo, err := os.Lstat(baseDir)
	if err != nil {
		t.Fatalf("stat baseDir: %v", err)
	}
	if !dirInfo.IsDir() {
		t.Fatalf("expected baseDir to be a directory")
	}
	if runtime.GOOS != "windows" {
		if got := dirInfo.Mode().Perm(); got != 0o700 {
			t.Fatalf("baseDir mode = %#04o, want 0700", got)
		}
	}

	for _, filePath := range []string{keyPath, dbPath, dbPath + "-wal", dbPath + "-shm"} {
		info, statErr := os.Lstat(filePath)
		if statErr != nil {
			t.Fatalf("stat %s: %v", filePath, statErr)
		}
		if !info.Mode().IsRegular() {
			t.Fatalf("expected %s to be a regular file", filePath)
		}
		if runtime.GOOS != "windows" {
			if got := info.Mode().Perm(); got != 0o600 {
				t.Fatalf("%s mode = %#04o, want 0600", filePath, got)
			}
		}
	}
}

func TestOpenRefusesPreexistingHardlinkedSidecarsWhenMainDatabaseAbsent(t *testing.T) {
	sentinel := []byte("preserve-preexisting-sidecar-bytes")
	for _, suffix := range []string{"-shm", "-wal", "-journal"} {
		t.Run("sidecar"+suffix, func(t *testing.T) {
			dir := t.TempDir()
			dbPath := filepath.Join(dir, "usage.sqlite")
			sidecarPath := dbPath + suffix
			peerLinkPath := filepath.Join(dir, "external-hardlink"+suffix)

			if err := os.WriteFile(peerLinkPath, sentinel, 0o600); err != nil {
				t.Fatalf("write peer file: %v", err)
			}
			if err := os.Link(peerLinkPath, sidecarPath); err != nil {
				t.Skipf("create sidecar hard link: %v", err)
			}

			db, err := Open(dbPath)
			if err == nil {
				_ = db.Close()
				t.Fatalf("Open(%s) unexpectedly succeeded with hard-linked %s", dbPath, suffix)
			}
			if !errors.Is(err, processlock.ErrHardLinked) {
				t.Fatalf("Open(%s) error = %v, want ErrHardLinked", dbPath, err)
			}

			upgradeDB, err := OpenUpgradeOperations(dbPath)
			if err == nil {
				_ = upgradeDB.Close()
				t.Fatalf("OpenUpgradeOperations(%s) unexpectedly succeeded with hard-linked %s", dbPath, suffix)
			}
			if !errors.Is(err, processlock.ErrHardLinked) {
				t.Fatalf("OpenUpgradeOperations(%s) error = %v, want ErrHardLinked", dbPath, err)
			}

			if _, statErr := os.Lstat(dbPath); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("main database file should not exist after refused preflight, stat err = %v", statErr)
			}
			for _, checkPath := range []string{sidecarPath, peerLinkPath} {
				got, readErr := os.ReadFile(checkPath)
				if readErr != nil {
					t.Fatalf("read %s: %v", checkPath, readErr)
				}
				if string(got) != string(sentinel) {
					t.Fatalf("%s contents modified: got %q (%d bytes), want %q (%d bytes)",
						checkPath, string(got), len(got), string(sentinel), len(sentinel))
				}
			}
		})
	}
}

func databaseMigrationLockRefs(t *testing.T, dbPath string) (int, bool) {
	t.Helper()
	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		t.Fatalf("resolve abs path %q: %v", dbPath, err)
	}
	key := filepath.Clean(absPath)
	databaseMigrationLocks.Lock()
	defer databaseMigrationLocks.Unlock()
	lock, ok := databaseMigrationLocks.byPath[key]
	if !ok {
		return 0, false
	}
	return lock.refs, true
}

func waitForDatabaseMigrationLockRefs(t *testing.T, dbPath string, wantRefs int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		refs, exists := databaseMigrationLockRefs(t, dbPath)
		if exists && refs == wantRefs {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for lock refs=%d on %s (got exists=%v refs=%d)", wantRefs, dbPath, exists, refs)
		}
		time.Sleep(1 * time.Millisecond)
	}
}

func TestOpenTrackedWithMigratorSerializesSameDBAndParallelizesDifferentDBs(t *testing.T) {
	t.Run("same database path serializes concurrent migrations including uncleaned alias", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "same.sqlite")
		alias := filepath.Join(dir, ".", "same.sqlite")

		var active atomic.Int32
		var maxActive atomic.Int32
		var eventsMu sync.Mutex
		var events []string
		recordEvent := func(ev string) {
			eventsMu.Lock()
			events = append(events, ev)
			eventsMu.Unlock()
		}

		firstEntered := make(chan struct{})
		releaseFirst := make(chan struct{})
		secondEntered := make(chan struct{})

		type openResult struct {
			db         *sql.DB
			waitClosed func()
			err        error
		}
		res1Ch := make(chan openResult, 1)
		res2Ch := make(chan openResult, 1)

		go func() {
			db, waitClosed, err := openTrackedWithMigrator(Options{Path: path}, func(db *sql.DB) error {
				cur := active.Add(1)
				for {
					prev := maxActive.Load()
					if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
						break
					}
				}
				recordEvent("enter1")
				close(firstEntered)
				<-releaseFirst
				recordEvent("exit1")
				active.Add(-1)
				return Migrate(db)
			})
			res1Ch <- openResult{db: db, waitClosed: waitClosed, err: err}
		}()

		select {
		case <-firstEntered:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for first migration to start")
		}

		go func() {
			db, waitClosed, err := openTrackedWithMigrator(Options{Path: alias}, func(db *sql.DB) error {
				cur := active.Add(1)
				for {
					prev := maxActive.Load()
					if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
						break
					}
				}
				recordEvent("enter2")
				close(secondEntered)
				recordEvent("exit2")
				active.Add(-1)
				return Migrate(db)
			})
			res2Ch <- openResult{db: db, waitClosed: waitClosed, err: err}
		}()

		waitForDatabaseMigrationLockRefs(t, path, 2)

		select {
		case <-secondEntered:
			close(releaseFirst)
			t.Fatal("second migration entered while first migration held the same-DB lock")
		case <-time.After(30 * time.Millisecond):
		}

		close(releaseFirst)

		var res1, res2 openResult
		select {
		case res1 = <-res1Ch:
		case <-time.After(10 * time.Second):
			t.Fatal("timed out waiting for first open to complete")
		}
		select {
		case res2 = <-res2Ch:
		case <-time.After(10 * time.Second):
			t.Fatal("timed out waiting for second open to complete")
		}
		if res1.db != nil {
			defer func() {
				_ = res1.db.Close()
				res1.waitClosed()
			}()
		}
		if res2.db != nil {
			defer func() {
				_ = res2.db.Close()
				res2.waitClosed()
			}()
		}
		if res1.err != nil {
			t.Fatalf("first open failed: %v", res1.err)
		}
		if res2.err != nil {
			t.Fatalf("second open failed: %v", res2.err)
		}

		if got := maxActive.Load(); got != 1 {
			t.Fatalf("max concurrent migrations on same DB = %d, want 1", got)
		}
		wantEvents := []string{"enter1", "exit1", "enter2", "exit2"}
		eventsMu.Lock()
		gotEvents := slices.Clone(events)
		eventsMu.Unlock()
		if !slices.Equal(gotEvents, wantEvents) {
			t.Fatalf("migration execution order = %v, want %v", gotEvents, wantEvents)
		}
		if refs, exists := databaseMigrationLockRefs(t, path); exists || refs != 0 {
			t.Fatalf("leaked migration lock entry: exists=%v refs=%d", exists, refs)
		}
	})

	t.Run("burst of concurrent openers never overlaps inside migrate", func(t *testing.T) {
		const workers = 8
		path := filepath.Join(t.TempDir(), "burst.sqlite")
		var active atomic.Int32
		var overlap atomic.Bool
		var calls atomic.Int32
		start := make(chan struct{})
		errs := make(chan error, workers)
		var wg sync.WaitGroup

		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				db, waitClosed, err := openTrackedWithMigrator(Options{Path: path}, func(db *sql.DB) error {
					if active.Add(1) != 1 {
						overlap.Store(true)
					}
					calls.Add(1)
					runtime.Gosched()
					active.Add(-1)
					return Migrate(db)
				})
				if err == nil {
					_ = db.Close()
					waitClosed()
				}
				errs <- err
			}()
		}
		close(start)
		wg.Wait()
		close(errs)

		for err := range errs {
			if err != nil {
				t.Fatalf("concurrent open failed: %v", err)
			}
		}
		if overlap.Load() {
			t.Fatal("detected overlapping migrations for the same database path")
		}
		if got := calls.Load(); got != workers {
			t.Fatalf("migration calls = %d, want %d", got, workers)
		}
		if refs, exists := databaseMigrationLockRefs(t, path); exists || refs != 0 {
			t.Fatalf("leaked migration lock entry: exists=%v refs=%d", exists, refs)
		}
	})

	t.Run("different database paths migrate concurrently", func(t *testing.T) {
		dir := t.TempDir()
		pathA := filepath.Join(dir, "db-a.sqlite")
		pathB := filepath.Join(dir, "db-b.sqlite")

		enteredA := make(chan struct{})
		enteredB := make(chan struct{})
		errs := make(chan error, 2)
		var wg sync.WaitGroup

		runSide := func(path string, ownEntered, peerEntered chan struct{}, name string) {
			defer wg.Done()
			db, waitClosed, err := openTrackedWithMigrator(Options{Path: path}, func(db *sql.DB) error {
				close(ownEntered)
				select {
				case <-peerEntered:
				case <-time.After(5 * time.Second):
					return errors.New("timed out waiting for concurrent migration on " + name)
				}
				return Migrate(db)
			})
			if err == nil {
				_ = db.Close()
				waitClosed()
			}
			errs <- err
		}

		wg.Add(2)
		go runSide(pathA, enteredA, enteredB, "db-b")
		go runSide(pathB, enteredB, enteredA, "db-a")
		wg.Wait()
		close(errs)

		for err := range errs {
			if err != nil {
				t.Fatalf("concurrent open on distinct databases failed: %v", err)
			}
		}
		for _, path := range []string{pathA, pathB} {
			if refs, exists := databaseMigrationLockRefs(t, path); exists || refs != 0 {
				t.Fatalf("leaked migration lock entry for %s: exists=%v refs=%d", path, exists, refs)
			}
		}
	})
}

func TestOpenTrackedWithMigratorReleasesLockOnErrorAndAllowsRetry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "error-release.sqlite")
	sentinel := errors.New("simulated migration error")

	db, waitClosed, err := openTrackedWithMigrator(Options{Path: path}, func(*sql.DB) error {
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("first open error = %v, want %v", err, sentinel)
	}
	if db != nil || waitClosed != nil {
		t.Fatalf("expected nil db and waitClosed on failed open, got dbNil=%v waitClosedNil=%v", db == nil, waitClosed == nil)
	}
	if _, statErr := os.Lstat(path); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected failed first-time open to remove empty file, stat err = %v", statErr)
	}
	if refs, exists := databaseMigrationLockRefs(t, path); exists || refs != 0 {
		t.Fatalf("leaked migration lock entry after error: exists=%v refs=%d", exists, refs)
	}

	recoveredDB, recoveredWaitClosed, err := OpenTracked(path)
	if err != nil {
		t.Fatalf("subsequent OpenTracked failed: %v", err)
	}
	if _, err := recoveredDB.Exec(`insert into settings(key, value, updated_at_ms) values('after_error', 'ok', 1)`); err != nil {
		_ = recoveredDB.Close()
		recoveredWaitClosed()
		t.Fatalf("write after recovery open: %v", err)
	}
	_ = recoveredDB.Close()
	recoveredWaitClosed()
	if refs, exists := databaseMigrationLockRefs(t, path); exists || refs != 0 {
		t.Fatalf("leaked migration lock entry after recovery: exists=%v refs=%d", exists, refs)
	}
}

func TestConcurrentFirstTimeOpenAndFailureCleanup(t *testing.T) {
	t.Run("first opener failure cleans up without unlinking active second opener", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "first-fail-second-succeed.sqlite")
		firstEntered := make(chan struct{})
		releaseFirst := make(chan struct{})
		sentinel := errors.New("first opener failed")

		type openResult struct {
			db         *sql.DB
			waitClosed func()
			err        error
		}
		res1Ch := make(chan openResult, 1)
		res2Ch := make(chan openResult, 1)

		go func() {
			db, waitClosed, err := openTrackedWithMigrator(Options{Path: path}, func(db *sql.DB) error {
				if _, err := db.Exec(`select 1`); err != nil {
					return err
				}
				close(firstEntered)
				<-releaseFirst
				return sentinel
			})
			res1Ch <- openResult{db: db, waitClosed: waitClosed, err: err}
		}()

		select {
		case <-firstEntered:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for first opener to enter migrator")
		}
		info, statErr := os.Lstat(path)
		if statErr != nil || info.Size() != 0 {
			close(releaseFirst)
			t.Fatalf("expected precreated 0-byte database during first open, info=%v err=%v", info, statErr)
		}

		go func() {
			db, waitClosed, err := OpenTracked(path)
			res2Ch <- openResult{db: db, waitClosed: waitClosed, err: err}
		}()

		waitForDatabaseMigrationLockRefs(t, path, 2)
		close(releaseFirst)

		res1 := <-res1Ch
		if !errors.Is(res1.err, sentinel) {
			t.Fatalf("first opener err = %v, want %v", res1.err, sentinel)
		}
		res2 := <-res2Ch
		if res2.err != nil {
			t.Fatalf("second opener failed: %v", res2.err)
		}

		if _, err := res2.db.Exec(`insert into settings(key, value, updated_at_ms) values('active_second', 'persisted', 1)`); err != nil {
			_ = res2.db.Close()
			res2.waitClosed()
			t.Fatalf("write via second opener failed: %v", err)
		}
		_ = res2.db.Close()
		res2.waitClosed()

		postInfo, postStatErr := os.Lstat(path)
		if postStatErr != nil || postInfo.Size() == 0 {
			t.Fatalf("expected non-empty database file on disk after second opener succeeded, info=%v err=%v", postInfo, postStatErr)
		}

		reopened, reopenWaitClosed, err := OpenTracked(path)
		if err != nil {
			t.Fatalf("reopen persisted database: %v", err)
		}
		var gotValue string
		if err := reopened.QueryRow(`select value from settings where key = 'active_second'`).Scan(&gotValue); err != nil {
			_ = reopened.Close()
			reopenWaitClosed()
			t.Fatalf("query persisted row after reopen: %v", err)
		}
		_ = reopened.Close()
		reopenWaitClosed()
		if gotValue != "persisted" {
			t.Fatalf("persisted value = %q, want persisted", gotValue)
		}
		if refs, exists := databaseMigrationLockRefs(t, path); exists || refs != 0 {
			t.Fatalf("leaked migration lock entry: exists=%v refs=%d", exists, refs)
		}
	})

	t.Run("all failing first-time openers leave no zero-byte orphan and recover on Open", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "both-fail.sqlite")
		firstEntered := make(chan struct{})
		releaseFirst := make(chan struct{})
		sentinel1 := errors.New("first open failure")
		sentinel2 := errors.New("second open failure")

		err1Ch := make(chan error, 1)
		err2Ch := make(chan error, 1)
		go func() {
			_, _, err := openTrackedWithMigrator(Options{Path: path}, func(*sql.DB) error {
				close(firstEntered)
				<-releaseFirst
				return sentinel1
			})
			err1Ch <- err
		}()

		select {
		case <-firstEntered:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for first opener")
		}

		go func() {
			_, _, err := openTrackedWithMigrator(Options{Path: path}, func(*sql.DB) error {
				return sentinel2
			})
			err2Ch <- err
		}()

		waitForDatabaseMigrationLockRefs(t, path, 2)
		close(releaseFirst)

		if err := <-err1Ch; !errors.Is(err, sentinel1) {
			t.Fatalf("first opener err = %v, want %v", err, sentinel1)
		}
		if err := <-err2Ch; !errors.Is(err, sentinel2) {
			t.Fatalf("second opener err = %v, want %v", err, sentinel2)
		}
		if _, statErr := os.Lstat(path); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("expected no orphan zero-byte file after failing opens, stat err = %v", statErr)
		}
		if refs, exists := databaseMigrationLockRefs(t, path); exists || refs != 0 {
			t.Fatalf("leaked migration lock entry: exists=%v refs=%d", exists, refs)
		}

		recovered, waitClosed, err := OpenTracked(path)
		if err != nil {
			t.Fatalf("recovery OpenTracked failed: %v", err)
		}
		_ = recovered.Close()
		waitClosed()
		if refs, exists := databaseMigrationLockRefs(t, path); exists || refs != 0 {
			t.Fatalf("leaked migration lock entry after recovery: exists=%v refs=%d", exists, refs)
		}
	})

	t.Run("first opener success prevents failing second opener from removing database", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "first-succeed-second-fail.sqlite")
		firstMigrated := make(chan struct{})
		releaseFirst := make(chan struct{})
		sentinel2 := errors.New("second open failure")

		type openResult struct {
			db         *sql.DB
			waitClosed func()
			err        error
		}
		res1Ch := make(chan openResult, 1)
		err2Ch := make(chan error, 1)

		go func() {
			db, waitClosed, err := openTrackedWithMigrator(Options{Path: path}, func(db *sql.DB) error {
				if err := Migrate(db); err != nil {
					return err
				}
				if _, err := db.Exec(`insert into settings(key, value, updated_at_ms) values('owner', 'first', 1)`); err != nil {
					return err
				}
				close(firstMigrated)
				<-releaseFirst
				return nil
			})
			res1Ch <- openResult{db: db, waitClosed: waitClosed, err: err}
		}()

		select {
		case <-firstMigrated:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for first opener migration")
		}

		go func() {
			_, _, err := openTrackedWithMigrator(Options{Path: path}, func(*sql.DB) error {
				return sentinel2
			})
			err2Ch <- err
		}()

		waitForDatabaseMigrationLockRefs(t, path, 2)
		close(releaseFirst)

		res1 := <-res1Ch
		if res1.err != nil {
			t.Fatalf("first opener failed: %v", res1.err)
		}
		if err := <-err2Ch; !errors.Is(err, sentinel2) {
			_ = res1.db.Close()
			res1.waitClosed()
			t.Fatalf("second opener err = %v, want %v", err, sentinel2)
		}

		var owner string
		if err := res1.db.QueryRow(`select value from settings where key = 'owner'`).Scan(&owner); err != nil {
			_ = res1.db.Close()
			res1.waitClosed()
			t.Fatalf("first opener db query failed after second opener failure: %v", err)
		}
		if owner != "first" {
			_ = res1.db.Close()
			res1.waitClosed()
			t.Fatalf("owner = %q, want first", owner)
		}
		_ = res1.db.Close()
		res1.waitClosed()

		if info, err := os.Lstat(path); err != nil || info.Size() == 0 {
			t.Fatalf("expected active database file preserved on disk, info=%v err=%v", info, err)
		}
		if refs, exists := databaseMigrationLockRefs(t, path); exists || refs != 0 {
			t.Fatalf("leaked migration lock entry: exists=%v refs=%d", exists, refs)
		}
	})
}

func TestOpenTrackedWithMigratorCleansLockRegistryOnPanicAndWakesWaiter(t *testing.T) {
	t.Run("standalone panic cleans up lock registry and precreated file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "panic-standalone.sqlite")
		var panicVal any
		func() {
			defer func() {
				panicVal = recover()
			}()
			_, _, _ = openTrackedWithMigrator(Options{Path: path}, func(db *sql.DB) error {
				if _, err := db.Exec(`select 1`); err != nil {
					return err
				}
				panic("simulated standalone migrator panic")
			})
		}()
		if panicVal != "simulated standalone migrator panic" {
			t.Fatalf("panic = %v, want simulated standalone migrator panic", panicVal)
		}
		if refs, exists := databaseMigrationLockRefs(t, path); exists || refs != 0 {
			t.Fatalf("leaked migration lock entry after panic: exists=%v refs=%d", exists, refs)
		}
		if _, statErr := os.Lstat(path); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("expected panicking first-time open to remove empty file, stat err = %v", statErr)
		}

		recovered, waitClosed, err := OpenTracked(path)
		if err != nil {
			t.Fatalf("OpenTracked after panic failed: %v", err)
		}
		_ = recovered.Close()
		waitClosed()
		if refs, exists := databaseMigrationLockRefs(t, path); exists || refs != 0 {
			t.Fatalf("leaked migration lock entry after recovery: exists=%v refs=%d", exists, refs)
		}
	})

	t.Run("concurrent panic releases lock for waiting opener and cleans up registry", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "panic-concurrent.sqlite")
		entered1 := make(chan struct{})
		release1 := make(chan struct{})
		panicCh := make(chan any, 1)

		type openResult struct {
			db         *sql.DB
			waitClosed func()
			err        error
		}
		res2Ch := make(chan openResult, 1)

		go func() {
			defer func() {
				panicCh <- recover()
			}()
			_, _, _ = openTrackedWithMigrator(Options{Path: path}, func(db *sql.DB) error {
				if _, err := db.Exec(`select 1`); err != nil {
					return err
				}
				close(entered1)
				<-release1
				panic("simulated concurrent migrator panic")
			})
		}()

		select {
		case <-entered1:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for panicking opener to enter migrator")
		}
		if refs, exists := databaseMigrationLockRefs(t, path); !exists || refs != 1 {
			close(release1)
			t.Fatalf("expected active migration lock refs=1, got exists=%v refs=%d", exists, refs)
		}

		go func() {
			db, waitClosed, err := OpenTracked(path)
			res2Ch <- openResult{db: db, waitClosed: waitClosed, err: err}
		}()

		waitForDatabaseMigrationLockRefs(t, path, 2)
		close(release1)

		select {
		case panicVal := <-panicCh:
			if panicVal != "simulated concurrent migrator panic" {
				t.Fatalf("panic = %v, want simulated concurrent migrator panic", panicVal)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for panicking opener")
		}

		var res2 openResult
		select {
		case res2 = <-res2Ch:
		case <-time.After(10 * time.Second):
			t.Fatal("waiting opener deadlocked after concurrent panic")
		}
		if res2.err != nil {
			t.Fatalf("waiting opener failed after panic: %v", res2.err)
		}
		if _, err := res2.db.Exec(`insert into settings(key, value, updated_at_ms) values('after_panic', 'ok', 1)`); err != nil {
			_ = res2.db.Close()
			res2.waitClosed()
			t.Fatalf("write after waiting opener succeeded: %v", err)
		}
		_ = res2.db.Close()
		res2.waitClosed()

		if refs, exists := databaseMigrationLockRefs(t, path); exists || refs != 0 {
			t.Fatalf("leaked migration lock entry after concurrent panic recovery: exists=%v refs=%d", exists, refs)
		}
	})
}
