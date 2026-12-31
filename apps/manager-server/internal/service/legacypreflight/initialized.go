package legacypreflight

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/bootstrap"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/freshstore"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
)

// startupLifecycleState distinguishes the three startup admission states:
// completed initialized normal v2, unfinished Fresh/Upgrade, and unknown or
// legacy/historical sources that require full classification.
type startupLifecycleState string

const (
	startupLifecycleInitializedV2   startupLifecycleState = "initialized-v2"
	startupLifecycleUnfinished      startupLifecycleState = "unfinished"
	startupLifecycleUnknownOrLegacy startupLifecycleState = "unknown-or-legacy"
)

// nativeV2RequiredColumns defines the carried-forward Phase 1–3 schema
// contract shared by full classification and bounded initialized-v2 startup
// verification.
var nativeV2RequiredColumns = map[string][]string{
	"settings":                                {"key:text:1", "value:text"},
	"usage_events":                            {"id:integer:1", "event_hash:text", "timestamp_ms:integer"},
	"gateway_api_key_identities":              {"id:text:1", "revision:integer", "lifecycle:text", "created_at_ms:integer", "updated_at_ms:integer"},
	"gateway_credential_identities":           {"id:text:1", "revision:integer", "lifecycle:text", "created_at_ms:integer", "updated_at_ms:integer"},
	"gateway_api_key_mutation_intents":        strings.Fields("id:text:1 kind:text runtime_identity:text observed_runtime_generation:text api_key_id:text expected_revision:integer old_api_key_hash:text new_api_key_hash:text created_at_ms:integer owner_instance:text forward_completed_at_ms:integer"),
	"gateway_api_key_source_bindings":         strings.Fields("binding_id:integer:1 api_key_id:text runtime_identity:text api_key_hash:text observed_runtime_generation:text first_seen_at_ms:integer last_seen_at_ms:integer retired_at_ms:integer"),
	"gateway_credential_source_bindings":      strings.Fields("binding_id:integer:1 credential_id:text runtime_identity:text source_auth_id:text auth_index:text provider:text physical_name:text account_snapshot:text account_id_snapshot:text observed_runtime_generation:text first_seen_at_ms:integer last_seen_at_ms:integer retired_at_ms:integer"),
	"gateway_credential_delete_intents":       strings.Fields("id:text:1 runtime_identity:text observed_runtime_generation:text physical_name:text owner_instance:text created_at_ms:integer forward_completed_at_ms:integer revoked_ownership_json:text"),
	"gateway_credential_delete_intent_items":  {"intent_id:text:1", "credential_id:text", "source_auth_id:text:2", "expected_revision:integer"},
	"gateway_usage_identity_projection_v1":    strings.Fields("usage_event_id:integer:1 event_hash:text request_id:text evidence_timestamp_ms:integer api_key_state:text api_key_id:text api_key_source_hash:text credential_state:text credential_id:text credential_source_auth_id:text schema_version:integer projected_at_ms:integer"),
	"gateway_usage_identity_projection_state": strings.Fields("state_name:text:1 schema_version:integer status:text last_processed_event_id:integer target_event_id:integer processed_events:integer binding_revision:integer last_run_started_at_ms:integer updated_at_ms:integer finished_at_ms:integer last_error:text"),
	"gateway_quota_policies":                  strings.Fields("id:text:1 revision:integer state:text enforcement:text action:text created_at_ms:integer updated_at_ms:integer"),
	"gateway_quota_policy_rules":              strings.Fields("policy_id:text:1 metric:text:2 limit_value:integer window_kind:text duration_ms:integer calendar_months:integer anchor_at_ms:integer timezone:text"),
	"gateway_api_key_policy_bindings":         strings.Fields("api_key_id:text:1 policy_id:text revision:integer enabled:integer created_at_ms:integer updated_at_ms:integer"),
	"gateway_quota_decision_events_v1":        strings.Fields("decision_id:text:1 schema_version:integer dedupe_key:text api_key_id:text policy_id:text policy_revision:integer binding_revision:integer metric:text enforcement:text action:text outcome:text reason_code:text limit_value:integer observed_value:integer window_start_ms:integer window_end_ms:integer source_usage_event_id:integer source_event_fingerprint:text evidence_timestamp_ms:integer evaluated_at_ms:integer"),
	"gateway_source_binding_revision":         {"id:integer:1", "revision:integer"},
}

var nativeV2RequiredTableNames = func() []string {
	names := make([]string, 0, len(nativeV2RequiredColumns))
	for name := range nativeV2RequiredColumns {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}()

type initializedV2Candidate struct {
	state         startupLifecycleState
	kind          string
	freshIdentity *bootstrap.FreshIdentity
}

// classifyInitializedV2Candidate separates stores that carry exclusive
// ownership and persisted completion evidence (finalized Fresh receipt or
// completed Upgrade record) from unfinished migrations and unknown/legacy
// sources before any full legacy classification runs.
func classifyInitializedV2Candidate(paths sqlite.InspectionPaths, options Options, lock *processlock.Lock, upgradeStage UpgradeStage, upgradeVersion *sqlite.ObservedSourceVersion) initializedV2Candidate {
	if upgradeStage.normalized() == UpgradeStageInProgress {
		return initializedV2Candidate{state: startupLifecycleUnfinished}
	}
	if lock == nil || !lockMatchesDatabasePath(lock, paths.Database) {
		return initializedV2Candidate{state: startupLifecycleUnknownOrLegacy}
	}
	if options.FreshAdmission && upgradeStage.normalized() == UpgradeStageNone {
		pending, pendingErr := lock.PendingFreshAdmission()
		if pendingErr != nil {
			return initializedV2Candidate{state: startupLifecycleUnknownOrLegacy}
		}
		if pending != nil {
			return initializedV2Candidate{state: startupLifecycleUnfinished}
		}
		identity, err := lock.FreshIdentity()
		if err == nil && identity != nil && identity.Valid() && identity.DatabasePath == lock.DatabasePath() {
			return initializedV2Candidate{
				state:         startupLifecycleInitializedV2,
				kind:          "fresh-completed",
				freshIdentity: identity,
			}
		}
		return initializedV2Candidate{state: startupLifecycleUnknownOrLegacy}
	}
	if !options.FreshAdmission && upgradeStage.normalized() == UpgradeStageComplete {
		if upgradeVersion == nil {
			return initializedV2Candidate{state: startupLifecycleUnknownOrLegacy}
		}
		identity, err := lock.FreshIdentity()
		if err != nil || identity != nil {
			return initializedV2Candidate{state: startupLifecycleUnknownOrLegacy}
		}
		return initializedV2Candidate{
			state: startupLifecycleInitializedV2,
			kind:  "upgrade-completed",
		}
	}
	return initializedV2Candidate{state: startupLifecycleUnknownOrLegacy}
}

// admitInitializedV2 runs the bounded, WAL-consistent startup check for a
// store that already holds exclusive ownership and persisted completion
// evidence. It skips full legacy classification and history scans when
// verified, and declines via (Report{}, false, fallbackWitness, nil) whenever
// the store must continue through the conservative full classification path.
func admitInitializedV2(
	ctx context.Context,
	paths sqlite.InspectionPaths,
	options Options,
	lock *processlock.Lock,
	upgradeStage UpgradeStage,
	allowInPlaceWALRead bool,
	upgradeEvidence upgradeReadEvidence,
	freshProvenanceVersion *sqlite.ObservedSourceVersion,
) (Report, bool, *sqlite.ValidatedWALWitness, error) {
	candidate := classifyInitializedV2Candidate(paths, options, lock, upgradeStage, upgradeEvidence.sourceVersion)
	if candidate.state != startupLifecycleInitializedV2 {
		return Report{}, false, nil, nil
	}
	var freshProtector *security.Protector
	if candidate.freshIdentity != nil {
		rawKey, keyErr := security.LoadExistingDataKey(options.DataKey, paths.DataKey)
		if keyErr != nil {
			return Report{}, false, nil, nil
		}
		protector, protErr := security.NewProtector(rawKey)
		if protErr != nil {
			return Report{}, false, nil, nil
		}
		freshProtector = protector
	}
	var expectedVersion *sqlite.ObservedSourceVersion
	if candidate.kind == "upgrade-completed" {
		expectedVersion = upgradeEvidence.sourceVersion
	} else if candidate.kind == "fresh-completed" {
		expectedVersion = freshProvenanceVersion
	}
	observed, err := sqlite.InspectInitializedSource(ctx, paths, sqlite.InitializedInspectionOptions{
		ManagerLock:         lock,
		AllowInPlaceWALRead: allowInPlaceWALRead && !options.readOnlySnapshot && !options.ObserveOnly,
		RequiredTables:      nativeV2RequiredTableNames,
		ValidatedWALWitness: upgradeEvidence.walWitness,
		ExpectedVersion:     expectedVersion,
	}, func(ctx context.Context, db *sql.DB, inspected *sqlite.LegacyInspection) error {
		if !options.FreshAdmission && inspected.FreshOwnershipCheckpointPresent {
			return errors.New("Fresh store requires its product-owned admission path")
		}
		if !nativeV2Schema(*inspected) {
			return sqlite.ErrInitializedInspectionFallback
		}
		if candidate.freshIdentity != nil {
			return verifyCompletedFreshCheckpoint(ctx, db, freshProtector, *candidate.freshIdentity, lock.DatabasePath())
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, sqlite.ErrSourceVersionChanged) {
			if candidate.kind == "fresh-completed" {
				return Report{}, false, nil, errors.New("Manager source changed after Fresh ownership verification")
			}
			return Report{}, false, nil, errors.New("Manager source changed after Upgrade operation verification")
		}
		if err == sqlite.ErrInitializedInspectionFallback {
			return Report{}, false, observed.ValidatedWALWitness(), nil
		}
		return Report{}, false, nil, err
	}
	report := Report{
		SourceKind: SourceKindNativeV2,
		Observed:   observed,
		Unknown: []string{
			"exact-source-release", "compatibility-profile", "verified-backup", "full-database-integrity", "archive-content",
		},
		Blocked:           []string{},
		UpgradeAuthorized: false,
		CompatibilityProfile: &CompatibilityProfile{
			Status:  "not-applicable",
			Reasons: []string{"native-v2-source"},
		},
		ExactSourceRelease: &ProfileObservation{
			Status: "unknown",
			Reason: "trusted-release-evidence-unavailable",
		},
	}
	bridge := legacyBridgeObservations(&report)
	report.BridgeReadiness = &bridge
	if afterInitializedV2FastAdmission != nil {
		afterInitializedV2FastAdmission(candidate.kind)
	}
	return report, true, observed.ValidatedWALWitness(), nil
}

// verifyUnlockedDatabaseContent performs a bounded post-lock SQLite read when
// startup acquired a new exclusive lock over an already-existing database. It
// re-verifies the required native v2 schema, persisted connection storage,
// bootstrap/Fresh checkpoint state, and any DatabaseUpgradeAdmission stage
// under the held lock so same-size, same-timestamp in-place page rewrites
// between provisional inspection and lock acquisition cannot pass unnoticed.
func verifyUnlockedDatabaseContent(
	ctx context.Context,
	paths sqlite.InspectionPaths,
	options Options,
	lock *processlock.Lock,
	before *Report,
	upgradeStage UpgradeStage,
	upgradeReason UpgradeReason,
	upgradeReader UpgradeAdmission,
) error {
	fencedObserved, err := sqlite.InspectInitializedSource(ctx, paths, sqlite.InitializedInspectionOptions{
		ManagerLock:         lock,
		AllowInPlaceWALRead: false,
		RequiredTables:      nativeV2RequiredTableNames,
	}, func(ctx context.Context, db *sql.DB, inspected *sqlite.LegacyInspection) error {
		if !options.FreshAdmission && inspected.FreshOwnershipCheckpointPresent {
			return errors.New("Fresh store requires its product-owned admission path")
		}
		if !nativeV2Schema(*inspected) {
			return errors.New("Manager source changed before startup admission")
		}
		if !sameRequiredTables(before.Observed.Tables, inspected.Tables) {
			return errors.New("Manager source changed before startup admission")
		}
		if inspected.ConnectionStorage != before.Observed.ConnectionStorage {
			return errors.New("Manager source changed before startup admission")
		}
		if inspected.BootstrapState != before.Observed.BootstrapState ||
			inspected.FreshOwnershipCheckpointPresent != before.Observed.FreshOwnershipCheckpointPresent {
			return errors.New("Manager source changed before startup admission")
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, sqlite.ErrInitializedInspectionFallback) {
			return errors.New("Manager source changed before startup admission")
		}
		return err
	}
	if dbAdmission, isDB, unwrapErr := unwrapDatabaseUpgradeAdmission(upgradeReader); unwrapErr != nil {
		return fmt.Errorf("read the Upgrade operation: %w", unwrapErr)
	} else if isDB {
		afterStage, afterReason, _, afterErr := dbAdmission.admittedReasonWithLock(ctx, lock)
		if afterErr != nil {
			return fmt.Errorf("read the Upgrade operation: %w", afterErr)
		}
		if afterStage.normalized() != upgradeStage.normalized() || afterReason != upgradeReason {
			return errors.New("Manager source changed before startup admission")
		}
	}
	before.Observed.Files = fencedObserved.Files
	before.Observed.Consistency = fencedObserved.Consistency
	before.Observed.ConnectionStorage = fencedObserved.ConnectionStorage
	before.Observed.BootstrapState = fencedObserved.BootstrapState
	before.Observed.FreshOwnershipCheckpointPresent = fencedObserved.FreshOwnershipCheckpointPresent
	return nil
}

func sameRequiredTables(beforeTables, fencedTables []sqlite.InspectionTable) bool {
	if len(fencedTables) == 0 {
		return false
	}
	byName := make(map[string]sqlite.InspectionTable, len(beforeTables))
	for _, table := range beforeTables {
		byName[table.Name] = table
	}
	for _, fenced := range fencedTables {
		before, ok := byName[fenced.Name]
		if !ok || len(before.Columns) != len(fenced.Columns) {
			return false
		}
		for i, col := range fenced.Columns {
			if before.Columns[i] != col {
				return false
			}
		}
	}
	return true
}

func verifyCompletedFreshCheckpoint(
	ctx context.Context,
	db *sql.DB,
	protector *security.Protector,
	expectedIdentity bootstrap.FreshIdentity,
	canonicalDBPath string,
) error {
	record, err := freshstore.New(db).Load(ctx)
	if err != nil {
		if errors.Is(err, freshstore.ErrNotFresh) || errors.Is(err, freshstore.ErrConflict) {
			return sqlite.ErrInitializedInspectionFallback
		}
		return err
	}
	if record.ConfigGroupsInvalid {
		return sqlite.ErrInitializedInspectionFallback
	}
	op := record.Operation
	if op.Identity != expectedIdentity || op.Identity.DatabasePath != canonicalDBPath {
		return sqlite.ErrInitializedInspectionFallback
	}
	if !op.ProductComplete || op.MissingInferenceCompletionRequired() {
		return sqlite.ErrInitializedInspectionFallback
	}
	if !record.Authority.ClaimClosed || record.Admin == nil {
		return sqlite.ErrInitializedInspectionFallback
	}
	if record.Connection != nil {
		if _, err := protector.UnprotectString(record.Connection.ManagementKey); err != nil {
			return sqlite.ErrInitializedInspectionFallback
		}
	}
	if record.AdoptionCiphertext != "" {
		if _, err := protector.UnprotectString(record.AdoptionCiphertext); err != nil {
			return sqlite.ErrInitializedInspectionFallback
		}
	}
	return nil
}

// Unexported test seam invoked inside hasDurableFreshOwnershipProvenance after
// the immutable main-DB check and before post-probe version verification.
var afterFreshProvenanceProbe func()

// hasDurableFreshOwnershipProvenance verifies that a non-empty WAL store beside
// a finalized Fresh receipt actually carries a matching durable Fresh ownership
// checkpoint in its main database file (read via immutable=1 without touching
// WAL or creating -shm), and brackets that verification with before/after
// ObservedSourceVersion snapshots. Any unavailable change stamp, probe failure,
// or file mutation across the probe fails closed to the byte-preserving
// private-copy path instead of opening in-place or minting a WAL witness.
func hasDurableFreshOwnershipProvenance(ctx context.Context, databasePath string, lock *processlock.Lock) (*sqlite.ObservedSourceVersion, bool) {
	if lock == nil || !lockMatchesDatabasePath(lock, databasePath) {
		return nil, false
	}
	canonicalDB := lock.DatabasePath()
	pending, pendingErr := lock.PendingFreshAdmission()
	if pendingErr != nil || pending != nil {
		return nil, false
	}
	identity, idErr := lock.FreshIdentity()
	if idErr != nil || identity == nil || !identity.Valid() || identity.DatabasePath != canonicalDB {
		return nil, false
	}
	beforeState, err := inspectOperationEvidenceState(canonicalDB)
	if err != nil || !beforeState.database.present || beforeState.database.size == 0 || !beforeState.wal.present || beforeState.wal.size == 0 {
		return nil, false
	}
	beforeVersion, verErr := sqlite.CaptureObservedSourceVersion(canonicalDB, "")
	if verErr != nil {
		return nil, false
	}
	db, err := sql.Open("sqlite", admissionDataSourceName(canonicalDB, true))
	if err != nil {
		return nil, false
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	var raw string
	queryErr := db.QueryRowContext(ctx, `select value from settings where key = ?`, freshstore.OperationKey).Scan(&raw)
	closeErr := db.Close()
	if queryErr != nil || closeErr != nil {
		return nil, false
	}
	var op bootstrap.FreshOperation
	if err := json.Unmarshal([]byte(raw), &op); err != nil {
		return nil, false
	}
	if op.Version != bootstrap.FreshContractVersion || op.Identity != *identity || op.Identity.DatabasePath != canonicalDB {
		return nil, false
	}
	if afterFreshProvenanceProbe != nil {
		afterFreshProvenanceProbe()
	}
	afterState, err := inspectOperationEvidenceState(canonicalDB)
	if err != nil || afterState != beforeState {
		return nil, false
	}
	afterVersion, verErr := sqlite.CaptureObservedSourceVersion(canonicalDB, "")
	if verErr != nil || !beforeVersion.Matches(afterVersion) {
		return nil, false
	}
	return afterVersion, true
}
