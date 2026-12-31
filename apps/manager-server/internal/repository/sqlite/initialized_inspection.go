package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
)

// ErrInitializedInspectionFallback signals that a source did not qualify for
// the bounded initialized-v2 startup check and must continue through the full
// source classification path.
var ErrInitializedInspectionFallback = errors.New("initialized v2 inspection fallback required")

// ErrSourceVersionChanged signals that the source files observed by an earlier
// verified read (such as recorded Upgrade completion evidence) changed before
// or during bounded initialized-v2 inspection.
var ErrSourceVersionChanged = errors.New("source changed since prior verification")

// Unexported test seams. Production leaves them at their platform defaults or nil.
var (
	beforeInitializedWALHeaderValidation func()
	onWALHeaderValidation                atomic.Pointer[func()]
	beforeMatchesPathsWALSnapshot        atomic.Pointer[func(string)]
	beforeLegacyInPlaceCloseCheck        atomic.Pointer[func(string)]
	resolveFileChangeStampForPath        = fileChangeStampForPath
	resolveFileChangeStampForFile        = fileChangeStampForFile
)

// SetWALHeaderValidationObserverForTest registers a callback invoked whenever
// ValidateWALHeader or ValidateWALHeaderWithWitness runs a full WAL header and
// frame validation scan, and returns a restore callback. It panics outside go test.
func SetWALHeaderValidationObserverForTest(fn func()) func() {
	if !testing.Testing() {
		panic("sqlite: SetWALHeaderValidationObserverForTest called outside go test")
	}
	var next *func()
	if fn != nil {
		f := fn
		next = &f
	}
	prev := onWALHeaderValidation.Swap(next)
	return func() {
		onWALHeaderValidation.Store(prev)
	}
}

func invokeWALHeaderValidationObserver() {
	if fn := onWALHeaderValidation.Load(); fn != nil && *fn != nil {
		(*fn)()
	}
}

// SetFileChangeStampResolverForTest overrides the path and file change-stamp
// resolvers during tests and returns a restore callback. It panics outside
// go test.
func SetFileChangeStampResolverForTest(
	pathFn func(string, os.FileInfo) (string, bool),
	fileFn func(*os.File, os.FileInfo) (string, bool),
) func() {
	if !testing.Testing() {
		panic("sqlite: SetFileChangeStampResolverForTest called outside go test")
	}
	prevPath := resolveFileChangeStampForPath
	prevFile := resolveFileChangeStampForFile
	if pathFn != nil {
		resolveFileChangeStampForPath = pathFn
	} else {
		resolveFileChangeStampForPath = fileChangeStampForPath
	}
	if fileFn != nil {
		resolveFileChangeStampForFile = fileFn
	} else {
		resolveFileChangeStampForFile = fileChangeStampForFile
	}
	return func() {
		resolveFileChangeStampForPath = prevPath
		resolveFileChangeStampForFile = prevFile
	}
}

// ValidatedWALWitness records the database and WAL file identities and change
// stamps observed directly from the open descriptors validated by
// ValidateWALHeaderWithWitness. Its fields are unexported so only
// ValidateWALHeaderWithWitness can mint one.
type ValidatedWALWitness struct {
	databasePath  string
	databaseInfo  os.FileInfo
	databaseStamp string
	walInfo       os.FileInfo
	walStamp      string
}

func (w *ValidatedWALWitness) matches(databasePath string, dbFile, walFile InspectionFile) bool {
	if w == nil || w.databasePath != databasePath {
		return false
	}
	return sameWitnessMember(w.databaseInfo, w.databaseStamp, dbFile) &&
		sameWitnessMember(w.walInfo, w.walStamp, walFile)
}

// snapshotWitnessMemberFromPath opens a single audited, non-following,
// single-link descriptor for path and derives FileInfo and platform change
// stamp from that exact open descriptor, then verifies os.Lstat still refers to
// the same file before closing. Callers must invoke this only when no live
// SQLite connection holds POSIX fcntl locks on path.
func snapshotWitnessMemberFromPath(path string, role string) (InspectionFile, error) {
	file, err := openRegularSingleLinkReadOnly(path)
	if err != nil {
		return InspectionFile{}, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return InspectionFile{}, errors.New("witness member unavailable")
	}
	stamp, stampOK := resolveFileChangeStampForFile(file, info)
	lstatInfo, err := os.Lstat(path)
	if err != nil || lstatInfo.Mode()&os.ModeSymlink != 0 || !lstatInfo.Mode().IsRegular() || !os.SameFile(info, lstatInfo) {
		return InspectionFile{}, errors.New("witness member changed during check")
	}
	return InspectionFile{
		Role:           role,
		State:          "present",
		Size:           info.Size(),
		Mode:           info.Mode().String(),
		info:           info,
		changeStamp:    stamp,
		hasChangeStamp: stampOK,
	}, nil
}

// MatchesPaths reports whether the live database and WAL files at databasePath
// still match this witness in canonical path, single-descriptor file identity,
// size, mode, modification time, and non-empty platform change stamp, while
// enforcing the regular single-link source-file policy on both members. It
// holds the database descriptor open across the WAL snapshot and re-verifies
// the database descriptor afterward so main-file replacement or rewrite during
// the pair check cannot pass with a stale database snapshot. Any error,
// missing member, drift, or unavailable change stamp fails closed (false).
// Callers must invoke MatchesPaths only when no live SQLite connection holds
// POSIX fcntl locks on databasePath.
func (w *ValidatedWALWitness) MatchesPaths(databasePath string) bool {
	if w == nil {
		return false
	}
	canonicalDB, err := canonicalInspectionDatabasePath(databasePath)
	if err != nil || w.databasePath != canonicalDB {
		return false
	}
	db, err := openRegularSingleLinkReadOnly(canonicalDB)
	if err != nil {
		return false
	}
	defer func() { _ = db.Close() }()
	dbBeforeInfo, err := db.Stat()
	if err != nil || !dbBeforeInfo.Mode().IsRegular() {
		return false
	}
	dbBeforeStamp, dbBeforeOK := resolveFileChangeStampForFile(db, dbBeforeInfo)
	if !dbBeforeOK || dbBeforeStamp == "" {
		return false
	}
	if fn := beforeMatchesPathsWALSnapshot.Load(); fn != nil && *fn != nil {
		(*fn)(canonicalDB)
	}
	walFile, err := snapshotWitnessMemberFromPath(canonicalDB+"-wal", "wal")
	if err != nil || walFile.Size == 0 {
		return false
	}
	dbAfterInfo, err := db.Stat()
	if err != nil || !dbAfterInfo.Mode().IsRegular() {
		return false
	}
	dbAfterStamp, dbAfterOK := resolveFileChangeStampForFile(db, dbAfterInfo)
	if !sameOpenFileSnapshot(dbBeforeInfo, dbBeforeStamp, dbBeforeOK, dbAfterInfo, dbAfterStamp, dbAfterOK) {
		return false
	}
	dbLstatInfo, err := os.Lstat(canonicalDB)
	if err != nil || dbLstatInfo.Mode()&os.ModeSymlink != 0 || !dbLstatInfo.Mode().IsRegular() || !os.SameFile(dbAfterInfo, dbLstatInfo) {
		return false
	}
	dbFile := InspectionFile{
		Role:           "database",
		State:          "present",
		Size:           dbAfterInfo.Size(),
		Mode:           dbAfterInfo.Mode().String(),
		info:           dbAfterInfo,
		changeStamp:    dbAfterStamp,
		hasChangeStamp: dbAfterOK,
	}
	return w.matches(canonicalDB, dbFile, walFile)
}

func sameWitnessMember(expectedInfo os.FileInfo, expectedStamp string, actual InspectionFile) bool {
	if expectedInfo == nil || actual.State != "present" || actual.info == nil {
		return false
	}
	if !os.SameFile(expectedInfo, actual.info) ||
		expectedInfo.Size() != actual.info.Size() ||
		expectedInfo.Mode() != actual.info.Mode() ||
		!expectedInfo.ModTime().Equal(actual.info.ModTime()) {
		return false
	}
	return sameRequiredChangeStamp(expectedStamp, expectedStamp != "", actual.changeStamp, actual.hasChangeStamp)
}

// sameRequiredChangeStamp enforces fail-closed change-stamp comparison: when
// either side cannot provide a reliable non-empty metadata change stamp, the
// files are never treated as unchanged.
func sameRequiredChangeStamp(stampA string, okA bool, stampB string, okB bool) bool {
	if !okA || !okB || stampA == "" || stampB == "" {
		return false
	}
	return stampA == stampB
}

func sameInspectionFileStrict(a, b InspectionFile) bool {
	if !sameInspectionFile(a, b) {
		return false
	}
	if a.State == "present" {
		return sameRequiredChangeStamp(a.changeStamp, a.hasChangeStamp, b.changeStamp, b.hasChangeStamp)
	}
	return true
}

func sameInspectionFilesStrict(before, after []InspectionFile) bool {
	if len(before) != len(after) {
		return false
	}
	for i, a := range before {
		b := after[i]
		if a.Role != b.Role || !sameInspectionFileStrict(a, b) {
			return false
		}
	}
	return true
}

// sameInspectionFilesStrictAllowingSHM verifies that every source asset other
// than SQLite's transient -shm WAL index (and the parent directory entry
// timestamp updated when -shm is created) stayed unchanged in identity,
// metadata, and change stamp across an authorized in-place read-only WAL open.
func sameInspectionFilesStrictAllowingSHM(before, after []InspectionFile) bool {
	if len(before) != len(after) {
		return false
	}
	for i, a := range before {
		b := after[i]
		if a.Role != b.Role {
			return false
		}
		switch a.Role {
		case "shm":
			if b.State != "missing" && b.State != "present" {
				return false
			}
			continue
		case "source-directory":
			if a.State != b.State || a.Mode != b.Mode {
				return false
			}
			if a.info != nil && (b.info == nil || !os.SameFile(a.info, b.info)) {
				return false
			}
			continue
		default:
			if !sameInspectionFileStrict(a, b) {
				return false
			}
		}
	}
	return true
}

func hasRequiredChangeStamps(files []InspectionFile, allowSHM bool) bool {
	for _, file := range files {
		if file.State != "present" {
			continue
		}
		if allowSHM && (file.Role == "shm" || file.Role == "source-directory") {
			continue
		}
		if !file.hasChangeStamp || file.changeStamp == "" {
			return false
		}
	}
	return true
}

// ObservedSourceVersion binds an earlier verified read (such as recorded
// Upgrade completion evidence) to the exact database, WAL, rollback journal,
// and optional data-key file identities and change stamps that produced it.
// Its fields are unexported so only CaptureObservedSourceVersion can mint one.
type ObservedSourceVersion struct {
	databasePath string
	dataKeyPath  string
	database     InspectionFile
	wal          InspectionFile
	journal      InspectionFile
	dataKey      InspectionFile
}

// CaptureObservedSourceVersion snapshots the file identity and metadata change
// stamp of the database, WAL, rollback journal, and optional data key file. It
// fails closed whenever any present asset cannot provide a reliable change
// stamp or is an unsupported file kind.
func CaptureObservedSourceVersion(databasePath, dataKeyPath string) (*ObservedSourceVersion, error) {
	canonicalDB, err := canonicalInspectionDatabasePath(databasePath)
	if err != nil {
		return nil, err
	}
	cleanDataKey := strings.TrimSpace(dataKeyPath)
	if cleanDataKey != "" {
		if resolved, resolveErr := canonicalInspectionDatabasePath(cleanDataKey); resolveErr == nil {
			cleanDataKey = resolved
		} else {
			cleanDataKey = filepath.Clean(cleanDataKey)
		}
	}
	files, err := inspectFiles(InspectionPaths{
		Database: canonicalDB,
		DataKey:  cleanDataKey,
	})
	if err != nil {
		return nil, err
	}
	if len(files) < 6 {
		return nil, errors.New("source inventory incomplete")
	}
	if files[0].State != "present" || !files[0].hasChangeStamp || files[0].changeStamp == "" {
		return nil, errors.New("database version witness unavailable")
	}
	for _, idx := range []int{1, 3} {
		if files[idx].State == "unsupported" {
			return nil, errors.New("source sidecar unsupported")
		}
		if files[idx].State == "present" && (!files[idx].hasChangeStamp || files[idx].changeStamp == "") {
			return nil, errors.New("source sidecar version witness unavailable")
		}
	}
	if cleanDataKey != "" {
		if files[5].State == "unsupported" {
			return nil, errors.New("data key version witness unsupported")
		}
		if files[5].State == "present" && (!files[5].hasChangeStamp || files[5].changeStamp == "") {
			return nil, errors.New("data key version witness unavailable")
		}
	}
	return &ObservedSourceVersion{
		databasePath: canonicalDB,
		dataKeyPath:  cleanDataKey,
		database:     files[0],
		wal:          files[1],
		journal:      files[3],
		dataKey:      files[5],
	}, nil
}

// Matches reports whether two captured versions describe the exact same
// database, WAL, rollback journal, and optional data-key files.
func (v *ObservedSourceVersion) Matches(other *ObservedSourceVersion) bool {
	if v == nil || other == nil || v.databasePath != other.databasePath || v.dataKeyPath != other.dataKeyPath {
		return false
	}
	if !sameInspectionFileStrict(v.database, other.database) ||
		!sameInspectionFileStrict(v.wal, other.wal) ||
		!sameInspectionFileStrict(v.journal, other.journal) {
		return false
	}
	if v.dataKeyPath != "" && !sameInspectionFileStrict(v.dataKey, other.dataKey) {
		return false
	}
	return true
}

// MatchesInspection reports whether a completed LegacyInspection observed the
// exact same database, WAL, rollback journal, and optional data-key files as
// this captured version.
func (v *ObservedSourceVersion) MatchesInspection(databasePath, dataKeyPath string, observed LegacyInspection) bool {
	canonicalDB, err := canonicalInspectionDatabasePath(databasePath)
	if err != nil {
		return false
	}
	return v.matchesCurrent(canonicalDB, dataKeyPath, observed.Files)
}

func (v *ObservedSourceVersion) matchesCurrent(databasePath, dataKeyPath string, files []InspectionFile) bool {
	if v == nil || v.databasePath != databasePath || len(files) < 6 {
		return false
	}
	if !sameInspectionFileStrict(v.database, files[0]) ||
		!sameInspectionFileStrict(v.wal, files[1]) ||
		!sameInspectionFileStrict(v.journal, files[3]) {
		return false
	}
	if v.dataKeyPath == "" {
		return true
	}
	cleanDataKey := strings.TrimSpace(dataKeyPath)
	if cleanDataKey != "" {
		if resolved, err := canonicalInspectionDatabasePath(cleanDataKey); err == nil {
			cleanDataKey = resolved
		} else {
			cleanDataKey = filepath.Clean(cleanDataKey)
		}
	}
	if cleanDataKey == v.dataKeyPath && files[5].State != "not-inspected" {
		return sameInspectionFileStrict(v.dataKey, files[5])
	}
	currentKey, err := inspectOptionalDataKeyFile(v.dataKeyPath)
	if err != nil {
		return false
	}
	return sameInspectionFileStrict(v.dataKey, currentKey)
}

func inspectOptionalDataKeyFile(path string) (InspectionFile, error) {
	file := InspectionFile{Role: "data-key", State: "not-inspected"}
	if strings.TrimSpace(path) == "" {
		return file, nil
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		file.State = "missing"
		return file, nil
	}
	if err != nil {
		return file, err
	}
	file.info, file.Size, file.Mode = info, info.Size(), info.Mode().String()
	file.State = "present"
	if !info.Mode().IsRegular() {
		file.State = "unsupported"
		return file, nil
	}
	file.changeStamp, file.hasChangeStamp = resolveFileChangeStampForPath(path, info)
	return file, nil
}

// InitializedInspectionOptions configures one bounded, WAL-consistent read of
// an already-owned v2 store without legacy history or profile scans.
type InitializedInspectionOptions struct {
	ManagerLock         *processlock.Lock
	AllowInPlaceWALRead bool
	RequiredTables      []string
	ValidatedWALWitness *ValidatedWALWitness
	ExpectedVersion     *ObservedSourceVersion
}

func canonicalInspectionDatabasePath(databasePath string) (string, error) {
	if strings.TrimSpace(databasePath) == "" {
		return "", errors.New("explicit database path is required")
	}
	abs, err := filepath.Abs(databasePath)
	if err != nil {
		return "", errors.New("invalid source path")
	}
	clean := filepath.Clean(abs)
	if parent, resolveErr := filepath.EvalSymlinks(filepath.Dir(clean)); resolveErr == nil {
		clean = filepath.Join(parent, filepath.Base(clean))
	} else if !os.IsNotExist(resolveErr) {
		return "", errors.New("source directory cannot be resolved")
	}
	return clean, nil
}

// InspectInitializedSource performs a bounded, WAL-consistent read-only check
// of a store whose exclusive Manager ownership lock is already held. Unlike
// InspectLegacySource it skips the legacy table catalog and history scans,
// reading only the required native v2 tables, persisted connection storage,
// bootstrap state, and caller-supplied identity check. It never copies the
// database, never deletes live WAL/SHM sidecars, and never uses immutable=1
// when a non-empty WAL or rollback journal exists.
func InspectInitializedSource(
	ctx context.Context,
	paths InspectionPaths,
	options InitializedInspectionOptions,
	verify func(context.Context, *sql.DB, *LegacyInspection) error,
) (result LegacyInspection, err error) {
	result = LegacyInspection{
		SQLite:      "not-inspected",
		Consistency: "unknown",
		History: map[string]string{
			"rawDeleted":  "not-inspected",
			"archives":    "not-inspected",
			"migrations":  "not-inspected",
			"maintenance": "not-inspected",
		},
		CacheAccountingV2:        "not-inspected",
		QuotaSnapshotLifecycleV1: "not-inspected",
		Issues:                   []string{},
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	canonicalDB, err := canonicalInspectionDatabasePath(paths.Database)
	if err != nil {
		return result, err
	}
	paths.Database = canonicalDB
	if options.ManagerLock == nil || options.ManagerLock.DatabasePath() != paths.Database {
		return result, errors.New("manager ownership fence unavailable")
	}
	if err := options.ManagerLock.Validate(); err != nil {
		return result, errors.New("manager ownership fence unavailable")
	}
	result.Files, err = inspectFiles(paths)
	if err != nil {
		result.Issues = append(result.Issues, "inventory-failed")
		return result, errors.New("source inventory failed")
	}
	if options.ExpectedVersion != nil && !options.ExpectedVersion.matchesCurrent(paths.Database, paths.DataKey, result.Files) {
		result.Consistency = "changed"
		result.Issues = append(result.Issues, "source-changed")
		return result, ErrSourceVersionChanged
	}
	for _, file := range result.Files {
		if file.State == "unsupported" {
			return result, ErrInitializedInspectionFallback
		}
	}
	if result.Files[0].State == "missing" || result.Files[0].Size == 0 {
		return result, ErrInitializedInspectionFallback
	}
	wal, journal := result.Files[1], result.Files[3]
	if journal.State != "missing" && journal.Size > 0 {
		return result, ErrInitializedInspectionFallback
	}

	immutable := true
	inPlaceWAL := false
	if wal.State != "missing" && wal.Size > 0 {
		if !options.AllowInPlaceWALRead {
			return result, ErrInitializedInspectionFallback
		}
		if !hasRequiredChangeStamps(result.Files, true) {
			return result, ErrInitializedInspectionFallback
		}
		if err := auditInspectionSidecars(paths.Database); err != nil {
			return result, err
		}
		if _, err := processlock.InspectDatabaseFile(paths.Database); err != nil {
			return result, errors.New("inspection source unavailable")
		}
		var activeWitness *ValidatedWALWitness
		if options.ValidatedWALWitness.matches(paths.Database, result.Files[0], result.Files[1]) &&
			options.ValidatedWALWitness.MatchesPaths(paths.Database) {
			activeWitness = options.ValidatedWALWitness
		} else {
			if beforeInitializedWALHeaderValidation != nil {
				beforeInitializedWALHeaderValidation()
			}
			minted, walErr := ValidateWALHeaderWithWitness(paths.Database)
			if walErr != nil {
				return result, ErrInitializedInspectionFallback
			}
			if minted != nil && !minted.matches(paths.Database, result.Files[0], result.Files[1]) {
				return result, errors.New("source changed during WAL validation")
			}
			activeWitness = minted
		}
		if err := platformVFSReady(); err != nil {
			return result, err
		}
		immutable = false
		inPlaceWAL = true
		result.validatedWALWitness = activeWitness
		result.Consistency = "manager-fenced-wal-inplace"
	} else {
		if !hasRequiredChangeStamps(result.Files, false) {
			return result, ErrInitializedInspectionFallback
		}
		result.Consistency = "manager-fenced-cold"
	}

	defer func() {
		after, checkErr := inspectFiles(paths)
		var stable bool
		if inPlaceWAL {
			stable = checkErr == nil && sameInPlaceWALInspectionFiles(result.Files, after, paths.Database, result.validatedWALWitness)
		} else {
			stable = checkErr == nil && sameInspectionFilesStrict(result.Files, after)
		}
		if stable && options.ExpectedVersion != nil {
			stable = options.ExpectedVersion.matchesCurrent(paths.Database, paths.DataKey, after)
		}
		if !stable {
			result.validatedWALWitness = nil
			result.Consistency = "changed"
			result.Issues = append(result.Issues, "source-changed")
			changeErr := ErrInspectionSourceChanged
			if err == ErrInitializedInspectionFallback {
				err = changeErr
			} else {
				err = errors.Join(err, changeErr)
			}
		} else if err != nil && err != ErrInitializedInspectionFallback {
			result.validatedWALWitness = nil
		}
	}()

	db, openErr := sql.Open("sqlite", inspectionDataSourceName(paths.Database, immutable))
	if openErr != nil {
		return result, errors.New("SQLite inspection unavailable")
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	dbClosed := false
	closeDB := func() error {
		if dbClosed {
			return nil
		}
		dbClosed = true
		return db.Close()
	}
	defer func() {
		if closeErr := closeDB(); closeErr != nil {
			result.validatedWALWitness = nil
			if err == ErrInitializedInspectionFallback {
				err = errors.New("SQLite inspection close failed")
			} else {
				err = errors.Join(err, errors.New("SQLite inspection close failed"))
			}
		}
	}()

	if readErr := inspectRequiredSchemaTables(ctx, db, options.RequiredTables, &result); readErr != nil {
		if errors.Is(readErr, ErrInitializedInspectionFallback) {
			return result, ErrInitializedInspectionFallback
		}
		result.SQLite = "failed"
		result.Issues = append(result.Issues, "sqlite-inspection-failed")
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		return result, errors.New("SQLite source could not be inspected")
	}
	result.SQLite = "observed"

	storage, storageErr := inspectConnectionStorage(ctx, db, paths.Database)
	if storageErr != nil {
		result.Issues = append(result.Issues, "connection-storage-inspection-failed")
		return result, errors.New("persisted connection storage could not be inspected")
	}
	result.ConnectionStorage = storage

	if bootstrapErr := inspectBootstrapState(ctx, db, &result); bootstrapErr != nil {
		result.Issues = append(result.Issues, "history-inspection-failed")
		return result, errors.New("source history could not be inspected")
	}

	if verify != nil {
		if verifyErr := verify(ctx, db, &result); verifyErr != nil {
			return result, verifyErr
		}
	}

	// Close the SQLite handle before re-inspecting the source files or
	// validating the process lock: inspectFiles and lock.Validate open and
	// close descriptors to paths.Database and sidecars, which drops POSIX fcntl
	// record locks held by any still-open SQLite connection on those inodes.
	if closeErr := closeDB(); closeErr != nil {
		result.validatedWALWitness = nil
		return result, errors.New("SQLite inspection close failed")
	}
	during, checkErr := inspectFiles(paths)
	var duringStable bool
	if inPlaceWAL {
		duringStable = checkErr == nil && sameInPlaceWALInspectionFiles(result.Files, during, paths.Database, result.validatedWALWitness)
	} else {
		duringStable = checkErr == nil && sameInspectionFilesStrict(result.Files, during)
	}
	if duringStable && options.ExpectedVersion != nil {
		duringStable = options.ExpectedVersion.matchesCurrent(paths.Database, paths.DataKey, during)
	}
	if !duringStable {
		result.validatedWALWitness = nil
		return result, errors.New("source changed while SQLite was open")
	}
	if err := options.ManagerLock.Validate(); err != nil {
		result.validatedWALWitness = nil
		return result, errors.New("manager ownership fence changed")
	}
	return result, nil
}

// inspectRequiredSchemaTables checks that every required table exists in a
// single sqlite_schema query before reading pragma table_info for those tables.
// Missing any required table immediately returns ErrInitializedInspectionFallback.
func inspectRequiredSchemaTables(ctx context.Context, db inspectionQueryer, requiredTables []string, result *LegacyInspection) error {
	if len(requiredTables) == 0 {
		return ErrInitializedInspectionFallback
	}
	uniqueSet := make(map[string]struct{}, len(requiredTables))
	unique := make([]string, 0, len(requiredTables))
	for _, name := range requiredTables {
		if name == "" {
			return ErrInitializedInspectionFallback
		}
		if _, seen := uniqueSet[name]; seen {
			continue
		}
		uniqueSet[name] = struct{}{}
		unique = append(unique, name)
	}
	sort.Strings(unique)

	placeholders := make([]string, len(unique))
	args := make([]any, len(unique))
	for i, name := range unique {
		placeholders[i] = "?"
		args[i] = name
	}
	rows, err := db.QueryContext(ctx, `select name from sqlite_schema where type = 'table' and name in (`+strings.Join(placeholders, ", ")+`)`, args...)
	if err != nil {
		return err
	}
	present := make(map[string]struct{}, len(unique))
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			_ = rows.Close()
			return err
		}
		present[name] = struct{}{}
	}
	err = rows.Err()
	closeErr := rows.Close()
	if err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	if len(present) != len(unique) {
		return ErrInitializedInspectionFallback
	}

	tables := make([]InspectionTable, 0, len(unique))
	for _, name := range unique {
		quoted := strings.ReplaceAll(name, `"`, `""`)
		colRows, err := db.QueryContext(ctx, `pragma table_info("`+quoted+`")`)
		if err != nil {
			return err
		}
		table := InspectionTable{Name: name}
		for colRows.Next() {
			var cid, notNull int
			var defaultValue any
			var column InspectionColumn
			if err := colRows.Scan(&cid, &column.Name, &column.Type, &notNull, &defaultValue, &column.PrimaryKey); err != nil {
				_ = colRows.Close()
				return err
			}
			table.Columns = append(table.Columns, column)
			if len(table.Columns) > 256 {
				_ = colRows.Close()
				return errors.New("schema inspection limit exceeded")
			}
		}
		err = colRows.Err()
		closeErr := colRows.Close()
		if err != nil || closeErr != nil {
			return errors.Join(err, closeErr)
		}
		tables = append(tables, table)
	}
	result.Tables = tables
	encoded, _ := json.Marshal(result.Tables)
	digest := sha256.Sum256(encoded)
	result.SchemaFingerprint = hex.EncodeToString(digest[:])
	return nil
}

// VerifyInspectionSourceUnchanged confirms under an acquired ManagerLock that
// the source files (database, WAL, SHM, rollback journal, config, data key,
// and usage archives) have not changed since an earlier provisional inspection,
// without re-opening SQLite or repeating full legacy classification.
func VerifyInspectionSourceUnchanged(ctx context.Context, paths InspectionPaths, before LegacyInspection, lock *processlock.Lock) ([]InspectionFile, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	canonicalDB, err := canonicalInspectionDatabasePath(paths.Database)
	if err != nil {
		return nil, false, err
	}
	paths.Database = canonicalDB
	if lock == nil || lock.DatabasePath() != paths.Database {
		return nil, false, errors.New("manager ownership fence unavailable")
	}
	if err := lock.Validate(); err != nil {
		return nil, false, errors.New("manager ownership fence unavailable")
	}
	after, err := inspectFiles(paths)
	if err != nil {
		return nil, false, errors.New("source inventory failed")
	}
	for _, file := range after {
		if file.State == "unsupported" {
			return after, false, nil
		}
	}
	if len(before.Files) != len(after) || len(after) < 8 {
		return after, false, nil
	}
	if !sameInspectionFilesStrict(before.Files[:7], after[:7]) {
		return after, false, nil
	}
	if before.Files[7].State != after[7].State || before.Files[7].Mode != after[7].Mode {
		return after, false, nil
	}
	if before.Files[7].info != nil && (after[7].info == nil || !os.SameFile(before.Files[7].info, after[7].info)) {
		return after, false, nil
	}
	if err := lock.Validate(); err != nil {
		return nil, false, errors.New("manager ownership fence changed")
	}
	return after, true, nil
}
