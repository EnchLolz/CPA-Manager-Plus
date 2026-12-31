package legacypreflight

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/setting"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/legacyartifact"
)

type Report struct {
	// Internal binding witness, never inventory or authentication authority.
	AdminCredentialRevision string                  `json:"-"`
	SourceKind              string                  `json:"sourceKind"`
	Observed                sqlite.LegacyInspection `json:"observed"`
	Unknown                 []string                `json:"unknown"`
	Blocked                 []string                `json:"blocked"`
	UpgradeAuthorized       bool                    `json:"upgradeAuthorized"`
	CompatibilityProfile    *CompatibilityProfile   `json:"compatibilityProfile,omitempty"`
	ExactSourceRelease      *ProfileObservation     `json:"exactSourceRelease,omitempty"`
	BridgeReadiness         *BridgeReadiness        `json:"bridgeReadiness,omitempty"`
	PlannedBridgeCandidate  *PlannedBridgeCandidate `json:"plannedBridgeCandidate,omitempty"`
	ForwardHopEvidence      *ForwardHopEvidence     `json:"forwardHopEvidence,omitempty"`
	UpgradePreconditions    *UpgradePreconditions   `json:"upgradePreconditions,omitempty"`
}

type Options struct {
	SourceStopped bool
	Initialize    bool
	// FreshAdmission enables Phase4-03 durable real-store admission receipts.
	FreshAdmission bool
	// DataKey supplies an optional inline/env-resolved Manager data key for
	// Fresh startup verification when the key is not stored in paths.DataKey.
	DataKey          string
	ValidatedHop     *legacyartifact.ValidatedHopEvidence
	readOnlySnapshot bool
	// ObserveOnly replaces the ownership fence with a shared, non-blocking probe
	// of the same marker. The authentication leaf and the public discovery
	// observation set it: proving a credential or describing a source must work
	// on media mounted read-only, where the marker cannot be opened for writing at
	// all, and it must not rewrite a marker the process is not yet admitted on.
	// It is never set on a path that admits a writer.
	ObserveOnly bool
	adminKey    string
	// UpgradeAdmission is the injected, read-only Upgrade operation reader. Nil
	// keeps the pre-seam behavior: no source is admitted on an Upgrade record.
	UpgradeAdmission UpgradeAdmission
}

type Admission struct {
	*processlock.Lock
	ConnectionStorage sqlite.PersistedCPAConnectionStorageInspection
	fresh             bool
	paths             sqlite.InspectionPaths
	options           Options
	initial           sqlite.LegacyInspection
	closeOnce         sync.Once
	closeErr          error
	markerPermanent   atomic.Bool
	PendingFresh      *processlock.FreshReceipt
	// UpgradeStage is the recorded Upgrade position this admission was granted
	// on; UpgradeStageNone when no record was read.
	UpgradeStage UpgradeStage
	// UpgradeReason explains a surface restriction; empty when the admission
	// restricts nothing or has no more specific explanation.
	UpgradeReason UpgradeReason
	// Report is the inspection this admission was granted on: the source was
	// fenced, classified and read under the process lock, and the caller may
	// project public discovery from it instead of re-inspecting a store this
	// process is already the owner of. It is the evidence, never a grant.
	Report     Report
	walWitness atomic.Pointer[sqlite.ValidatedWALWitness]
}

// ValidatedWALWitness returns the opaque WAL witness verified under this
// admission's held process lock, or nil when none was established or after the
// admission has been closed. Callers must still re-verify live file identity
// and change stamps via MatchesPaths before skipping a redundant WAL scan.
func (a *Admission) ValidatedWALWitness() *sqlite.ValidatedWALWitness {
	if a == nil {
		return nil
	}
	return a.walWitness.Load()
}

// RetainMarker makes the ownership marker permanent after writable DB open.
// Later loss of source assets must never turn that marker back into Fresh data.
func (a *Admission) RetainMarker() {
	a.markerPermanent.Store(true)
}

// Close rolls back only an unchanged Fresh admission's own marker. Source
// evidence written after admission is retained for explicit recovery.
func (a *Admission) Close() error {
	if a == nil || a.Lock == nil {
		return nil
	}
	a.closeOnce.Do(func() {
		a.walWitness.Store(nil)
		if a.fresh && !a.markerPermanent.Load() {
			if _, err := os.Lstat(a.paths.Database); os.IsNotExist(err) {
				// Use an independent, bounded context after caller cancellation.
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				report, err := inspect(ctx, a.paths, a.options, a.Lock, true)
				if err == nil && report.SourceKind == SourceKindFresh && startupAllowed(report, a.UpgradeStage) &&
					sqlite.SameInspectionSource(a.initial, report.Observed) {
					a.closeErr = a.Lock.DiscardNew()
					return
				}
				a.closeErr = err
			}
		}
		a.closeErr = errors.Join(a.closeErr, a.Lock.Close())
	})
	return a.closeErr
}

const DiscoveryInspectionTimeout = 2 * time.Second

// WithFencedInspection provides the narrow public discovery observation used by
// Phase4-01. Missing-database states are inventory-only. Existing databases use
// only the bounded rollback-mode SQLite read snapshot; WAL/recovery sources
// fail closed for a later qualified owner. A pre-existing Manager marker may be
// retained as coordination evidence, but public discovery never enters the
// general recovery-copy inspection path and never creates a marker.
//
// The marker is taken as a fence, except when Options.ObserveOnly asks only for
// its state: that mode reads a source mounted read-only and must not need write
// access to the marker.
func WithFencedInspection(ctx context.Context, paths sqlite.InspectionPaths, options Options, consume func(Report, error)) {
	ctx, cancel := context.WithTimeout(ctx, DiscoveryInspectionTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		consume(Report{}, err)
		return
	}
	databaseInfo, err := os.Lstat(paths.Database)
	if os.IsNotExist(err) {
		report, inspectErr := inspect(ctx, paths, options, nil, false)
		consume(report, errors.Join(inspectErr, ctx.Err()))
		return
	}
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			consume(Report{}, errors.Join(errors.New("source inventory unavailable"), err))
			return
		}
		consume(Report{}, errors.New("source inventory unavailable"))
		return
	}
	if databaseInfo.Size() == 0 {
		consume(Report{}, errors.New("empty database requires host intervention"))
		return
	}

	lock, err := fenceSource(paths.Database, options.ObserveOnly)
	if err != nil && !errors.Is(err, processlock.ErrNoExistingLock) {
		if errors.Is(err, os.ErrPermission) {
			consume(Report{}, errors.Join(errors.New("source ownership unavailable"), err))
			return
		}
		consume(Report{}, errors.New("source ownership unavailable"))
		return
	}
	if lock != nil {
		defer lock.Close()
	}

	// Public discovery has one existing-database path: a bounded rollback-mode
	// SQLite read transaction. Do not inherit operator assertions or pass the
	// Manager fence into the broader diagnostic/recovery implementation.
	options.SourceStopped = false
	options.readOnlySnapshot = true
	report, inspectErr := inspect(ctx, paths, options, nil, false)
	if lock != nil {
		inspectErr = errors.Join(inspectErr, lock.Validate())
	}
	consume(report, errors.Join(inspectErr, ctx.Err()))
}

// fenceSource takes the source's ownership fence, or only observes it when the
// caller must stay readable on media mounted read-only. The probe is shared and
// non-blocking and is released before it returns, so it proves no writer holds
// the marker without ever opening it for writing.
func fenceSource(databasePath string, observeOnly bool) (*processlock.Lock, error) {
	if observeOnly {
		return nil, processlock.ProbeExisting(databasePath)
	}
	return processlock.AcquireExisting(databasePath)
}

func Inspect(ctx context.Context, paths sqlite.InspectionPaths, options Options) (report Report, err error) {
	// Diagnostic projection only. Startup admission uses inspect directly and
	// never consumes the planned target as source identity or authority.
	defer func() { addPlannedBridgeCandidate(ctx, &report, paths, options.ValidatedHop) }()
	lock, err := processlock.AcquireExisting(paths.Database)
	if err != nil && !errors.Is(err, processlock.ErrNoExistingLock) {
		report := Report{SourceKind: SourceKindUnknown, Unknown: []string{"source-consistency", "compatibility-profile", "exact-source-release"}, Blocked: []string{"source-ownership-unavailable"}}
		addCompatibilityObservations(&report)
		return report, errors.New("source ownership unavailable")
	}
	if lock != nil {
		defer lock.Close()
	}
	return inspect(ctx, paths, options, lock, false)
}

// createdLock is only set for the fenced recheck after an initially admitted
// source had no ownership marker. Diagnostic callers never ignore an old lock.
func inspect(ctx context.Context, paths sqlite.InspectionPaths, options Options, lock *processlock.Lock, createdLock bool) (report Report, err error) {
	return inspectWithInPlaceWAL(ctx, paths, options, lock, createdLock, false)
}

// Unexported test seams for verifying startup admission path selection and
// single-pass behavior. Production leaves them nil.
var (
	beforeFullSourceInspection         func()
	beforeInitializedV2Admission       func()
	afterInitializedV2FastAdmission    func(kind string)
	beforeUnlockedSourceVerify         func()
	afterUnlockedInventoryVerification func()
)

func inspectWithInPlaceWAL(ctx context.Context, paths sqlite.InspectionPaths, options Options, lock *processlock.Lock, createdLock bool, allowInPlaceWALRead bool) (report Report, err error) {
	return inspectWithInPlaceWALAndWitness(ctx, paths, options, lock, createdLock, allowInPlaceWALRead, nil, nil)
}

func inspectWithInPlaceWALAndWitness(ctx context.Context, paths sqlite.InspectionPaths, options Options, lock *processlock.Lock, createdLock bool, allowInPlaceWALRead bool, walWitness *sqlite.ValidatedWALWitness, expectedVersion *sqlite.ObservedSourceVersion) (report Report, err error) {
	if beforeFullSourceInspection != nil {
		beforeFullSourceInspection()
	}
	inPlaceAllowed := allowInPlaceWALRead && lock != nil && !options.readOnlySnapshot && !options.ObserveOnly
	var witness *sqlite.ValidatedWALWitness
	var boundVersion *sqlite.ObservedSourceVersion
	if inPlaceAllowed {
		witness = walWitness
		boundVersion = expectedVersion
	}
	inspectionOptions := sqlite.InspectionOptions{
		SourceStopped:       options.SourceStopped,
		ManagerLock:         lock,
		ReadOnlySnapshot:    options.readOnlySnapshot,
		AllowInPlaceWALRead: inPlaceAllowed,
		ValidatedWALWitness: witness,
		ExpectedVersion:     boundVersion,
	}
	var observed sqlite.LegacyInspection
	var credentialRevision string
	if options.adminKey != "" {
		observed, err = sqlite.InspectLegacySourceForAdmin(ctx, paths, inspectionOptions, func(db *sql.DB) error {
			credential, found, err := setting.New(db).LoadAdminCredential(ctx)
			if err != nil || !found || !security.VerifyAdminKey(credential, options.adminKey) {
				return sqlite.ErrLegacyAdminUnauthorized
			}
			raw, err := json.Marshal(credential)
			if err != nil {
				return sqlite.ErrLegacyAdminUnauthorized
			}
			digest := sha256.Sum256(raw)
			credentialRevision = hex.EncodeToString(digest[:])
			return nil
		})
	} else {
		observed, err = sqlite.InspectLegacySource(ctx, paths, inspectionOptions)
	}
	report = Report{SourceKind: SourceKindUnknown, Observed: observed, Unknown: []string{
		"exact-source-release", "compatibility-profile", "verified-backup", "full-database-integrity", "archive-content",
	}, Blocked: append([]string{}, observed.Issues...)}
	report.AdminCredentialRevision = credentialRevision
	defer func() { addCompatibilityObservations(&report) }()
	if err != nil {
		report.Blocked = append(report.Blocked, "inspection-failed")
		return report, err
	}
	if len(observed.Files) == 0 {
		return report, errors.New("source inventory unavailable")
	}
	if observed.Files[0].State == "missing" {
		report.SourceKind = SourceKindFresh
		for _, file := range observed.Files[1:] {
			if file.Role == "source-directory" || (file.Role == "process-lock" && createdLock && file.State == "present") {
				continue
			}
			if file.Role == "config" && options.Initialize && file.State == "present" {
				continue
			}
			if file.State == "not-inspected" {
				report.SourceKind = SourceKindMissingDatabase
				report.Unknown = append(report.Unknown, "source-inventory-incomplete")
			}
			if file.State != "missing" && file.State != "not-inspected" {
				report.SourceKind = SourceKindPartialSource
				report.Blocked = append(report.Blocked, "database-missing-with-source-artifacts")
			}
		}
		if report.SourceKind == SourceKindFresh {
			// A Fresh projection carries an explicit no-v1-product witness. The
			// discovery layer must not infer Fresh from a missing SQLite file
			// without this bounded administrator-state observation.
			observed.BootstrapState = sqlite.BootstrapStateInspection{Valid: true, AdminCredential: "uninitialized"}
			report.Observed = observed
		}
		return report, nil
	}
	if observed.Files[0].Size == 0 {
		report.SourceKind = SourceKindEmptyDatabase
		return report, nil
	}
	if observed.SQLite != "observed" {
		return report, nil
	}
	if nativeV2Schema(observed) {
		report.SourceKind = SourceKindNativeV2
	} else if hasColumns(observed, "settings", "key:text", "value:text") && hasColumns(observed, "usage_events", "id:integer") {
		report.SourceKind = SourceKindLegacyManager
	}
	return report, nil
}

// Recognize the carried-forward Phase1–3 structure, never an exact release or
// legacy support profile. One Gateway table is insufficient for admission.
func nativeV2Schema(source sqlite.LegacyInspection) bool {
	for table, columns := range nativeV2RequiredColumns {
		if !hasColumns(source, table, columns...) {
			return false
		}
	}
	return true
}

func hasColumns(source sqlite.LegacyInspection, name string, columns ...string) bool {
	for _, table := range source.Tables {
		if table.Name != name {
			continue
		}
		for _, wanted := range columns {
			parts := strings.SplitN(wanted, ":", 3)
			found := false
			for _, column := range table.Columns {
				if column.Name == parts[0] && strings.EqualFold(column.Type, parts[1]) {
					if len(parts) == 3 {
						primary, err := strconv.Atoi(parts[2])
						if err != nil || column.PrimaryKey != primary {
							continue
						}
					}
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
		return true
	}
	return false
}

// Initial cold classification is provisional until repeated under the normal
// ownership lock. The lock is retained through native startup, never reacquired.
func AdmitStartup(ctx context.Context, paths sqlite.InspectionPaths, options Options) (admission *Admission, err error) {
	lock, err := processlock.AcquireExisting(paths.Database)
	if err != nil && !errors.Is(err, processlock.ErrNoExistingLock) {
		return nil, err
	}
	if lock != nil {
		paths.Database = lock.DatabasePath()
	}
	owned := false
	var freshAdmission *Admission
	defer func() {
		if !owned && lock != nil {
			if freshAdmission != nil {
				err = errors.Join(err, freshAdmission.Close())
			} else {
				err = errors.Join(err, lock.Close())
			}
			admission = nil
		}
	}()
	options.SourceStopped = true // provisional cold read; WAL still requires a fence
	// The Upgrade operation is read once, before any classification, so an
	// unreadable record blocks startup instead of being mistaken for "none".
	upgradeReader, bindErr := bindUpgradeAdmissionPaths(options.UpgradeAdmission, paths)
	if bindErr != nil {
		return nil, bindErr
	}
	upgradeStage, upgradeReason, upgradeEvidence, upgradeErr := upgradeAdmissionStageAndReasonWithLock(ctx, upgradeReader, lock)
	if upgradeErr != nil {
		return nil, upgradeErr
	}
	if options.FreshAdmission && lock != nil {
		receipt, receiptErr := lock.PendingFreshAdmission()
		if receiptErr != nil {
			return nil, receiptErr
		}
		if receipt != nil {
			if err := validatePendingSource(ctx, paths, options, lock); err != nil {
				return nil, err
			}
			if err := lock.Tighten(); err != nil {
				return nil, err
			}
			owned = true
			return &Admission{Lock: lock, PendingFresh: receipt}, nil
		}
	}
	var freshProvenanceVersion *sqlite.ObservedSourceVersion
	var freshInPlaceOwned bool
	if options.FreshAdmission && lock != nil && lockMatchesDatabasePath(lock, paths.Database) {
		freshProvenanceVersion, freshInPlaceOwned = hasDurableFreshOwnershipProvenance(ctx, paths.Database, lock)
	}
	allowInPlaceWALRead := lock != nil &&
		lockMatchesDatabasePath(lock, paths.Database) &&
		(upgradeEvidence.inPlaceOwned || freshInPlaceOwned)
	if beforeInitializedV2Admission != nil {
		beforeInitializedV2Admission()
	}
	fastReport, fastAdmitted, fastWitness, fastErr := admitInitializedV2(ctx, paths, options, lock, upgradeStage, allowInPlaceWALRead, upgradeEvidence, freshProvenanceVersion)
	if fastErr != nil {
		return nil, fastErr
	}
	if fastAdmitted {
		if err := lock.Validate(); err != nil {
			return nil, err
		}
		if err := lock.Tighten(); err != nil {
			return nil, err
		}
		owned = true
		fastReport.Observed.ClearValidatedWALWitness()
		admitted := &Admission{
			Lock:              lock,
			ConnectionStorage: fastReport.Observed.ConnectionStorage,
			UpgradeStage:      upgradeStage,
			UpgradeReason:     upgradeReason,
			Report:            fastReport,
		}
		admitted.walWitness.Store(fastWitness)
		return admitted, nil
	}
	fallbackWitness := fastWitness
	if fallbackWitness == nil {
		fallbackWitness = upgradeEvidence.walWitness
	}
	fallbackExpectedVersion := freshProvenanceVersion
	if fallbackExpectedVersion == nil {
		fallbackExpectedVersion = upgradeEvidence.sourceVersion
	}
	before, err := inspectWithInPlaceWALAndWitness(ctx, paths, options, lock, false, allowInPlaceWALRead, fallbackWitness, fallbackExpectedVersion)
	if err != nil {
		if errors.Is(err, sqlite.ErrSourceVersionChanged) {
			if freshProvenanceVersion != nil {
				return nil, errors.New("Manager source changed after Fresh ownership verification")
			}
			return nil, errors.New("Manager source changed after Upgrade operation verification")
		}
		return nil, err
	}
	if _, isDBUpgrade, _ := unwrapDatabaseUpgradeAdmission(upgradeReader); isDBUpgrade && upgradeStage == UpgradeStageComplete {
		if upgradeEvidence.sourceVersion == nil {
			return nil, errors.New("Manager source version witness unavailable after Upgrade operation verification")
		}
		if !upgradeEvidence.sourceVersion.MatchesInspection(paths.Database, paths.DataKey, before.Observed) {
			return nil, errors.New("Manager source changed after Upgrade operation verification")
		}
	} else if upgradeEvidence.sourceVersion != nil && !upgradeEvidence.sourceVersion.MatchesInspection(paths.Database, paths.DataKey, before.Observed) {
		return nil, errors.New("Manager source changed after Upgrade operation verification")
	} else if freshProvenanceVersion != nil && !freshProvenanceVersion.MatchesInspection(paths.Database, paths.DataKey, before.Observed) {
		return nil, errors.New("Manager source changed after Fresh ownership verification")
	}
	if !options.FreshAdmission && before.Observed.FreshOwnershipCheckpointPresent {
		return nil, errors.New("Fresh store requires its product-owned admission path")
	}
	if !startupAllowed(before, upgradeStage) {
		return nil, errors.New("Manager source is not proven fresh, native v2 or a recorded Upgrade; run legacy-preflight and restore missing source assets; use initialize only for a deliberate config-only new installation")
	}
	if lock == nil {
		fresh := before.SourceKind == SourceKindFresh
		lock, err = acquireStartupLock(paths.Database, fresh)
		if err != nil {
			return nil, err
		}
		paths.Database = lock.DatabasePath()
		if fresh {
			freshAdmission = &Admission{Lock: lock, fresh: true, paths: paths, options: options, initial: before.Observed}
			if options.FreshAdmission {
				receipt, receiptErr := lock.BeginFreshAdmission()
				if receiptErr != nil {
					return nil, receiptErr
				}
				freshAdmission.PendingFresh = &receipt
				freshAdmission.RetainMarker()
			}
		}
		if beforeUnlockedSourceVerify != nil {
			beforeUnlockedSourceVerify()
		}
		afterFiles, unchanged, verifyErr := sqlite.VerifyInspectionSourceUnchanged(ctx, paths, before.Observed, lock)
		if verifyErr != nil {
			return nil, verifyErr
		}
		if !unchanged {
			return nil, errors.New("Manager source changed before startup admission")
		}
		before.Observed.Files = afterFiles
		if !fresh {
			if err := verifyUnlockedDatabaseContent(ctx, paths, options, lock, &before, upgradeStage, upgradeReason, upgradeReader); err != nil {
				return nil, err
			}
		}
		if afterUnlockedInventoryVerification != nil {
			afterUnlockedInventoryVerification()
		}
	}
	if err := lock.Validate(); err != nil {
		return nil, err
	}
	if !options.FreshAdmission && before.Observed.FreshOwnershipCheckpointPresent {
		return nil, errors.New("Fresh store requires its product-owned admission path")
	}
	// The marker is tightened here, not when it was opened: an admission that is
	// refused must leave the source exactly as found, and the refusal cases above
	// (a 1.x volume, an unfinished operation, an unreadable record) are reached
	// through the fence every start. Applying the owner-only mode is the first
	// write this process makes to a source it now owns.
	if err := lock.Tighten(); err != nil {
		return nil, err
	}
	owned = true
	if freshAdmission != nil {
		freshAdmission.ConnectionStorage = before.Observed.ConnectionStorage
		return freshAdmission, nil
	}
	var admittedWitness *sqlite.ValidatedWALWitness
	if allowInPlaceWALRead {
		admittedWitness = before.Observed.ValidatedWALWitness()
	}
	before.Observed.ClearValidatedWALWitness()
	admitted := &Admission{Lock: lock, ConnectionStorage: before.Observed.ConnectionStorage,
		UpgradeStage: upgradeStage, UpgradeReason: upgradeReason, Report: before}
	admitted.walWitness.Store(admittedWitness)
	return admitted, nil
}

func acquireStartupLock(databasePath string, fresh bool) (*processlock.Lock, error) {
	if fresh {
		return processlock.AcquireNew(databasePath)
	}
	return processlock.Acquire(databasePath)
}

func DefaultPaths(database string) sqlite.InspectionPaths {
	return sqlite.InspectionPaths{Database: database, DataKey: filepath.Join(filepath.Dir(database), "data.key"), Archives: filepath.Join(filepath.Dir(database), "usage-archives")}
}

// bindUpgradeAdmissionPaths validates that a concrete DatabaseUpgradeAdmission
// targets the same canonical database as paths.Database, fails closed on a
// typed-nil pointer, and supplies the inspection's DataKey path when omitted.
func bindUpgradeAdmissionPaths(reader UpgradeAdmission, paths sqlite.InspectionPaths) (UpgradeAdmission, error) {
	dbAdmission, ok, err := unwrapDatabaseUpgradeAdmission(reader)
	if err != nil {
		return nil, fmt.Errorf("read the Upgrade operation: %w", err)
	}
	if !ok {
		return reader, nil
	}
	if strings.TrimSpace(dbAdmission.DatabasePath) != "" {
		readerPath, err := canonicalAdmissionDatabasePath(dbAdmission.DatabasePath)
		if err != nil {
			return nil, fmt.Errorf("read the Upgrade operation: %w", err)
		}
		targetPath, err := canonicalAdmissionDatabasePath(paths.Database)
		if err != nil {
			return nil, fmt.Errorf("read the Upgrade operation: %w", err)
		}
		if readerPath != targetPath {
			return nil, errors.New("read the Upgrade operation: Upgrade admission targets another database")
		}
	}
	if strings.TrimSpace(dbAdmission.DataKey) == "" && strings.TrimSpace(dbAdmission.DataKeyPath) == "" && strings.TrimSpace(paths.DataKey) != "" {
		dbAdmission.DataKeyPath = paths.DataKey
	}
	return dbAdmission, nil
}
