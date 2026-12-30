package upgrade

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/datamigration"
	managersqlite "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/upgradebackfill"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/upgradeoperation"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade/copyinmarker"
)

const (
	copyInDeferredDirectory       = "deferred"
	utcHourMilliseconds     int64 = 3_600_000
	deferredHotBatchSize          = 1000
)

type deferredTableClass string

const (
	deferredTableCopyFull             deferredTableClass = "copy_full"
	deferredTableHotThenBackfill      deferredTableClass = "hot_then_backfill"
	deferredTableRebuildAsync         deferredTableClass = "rebuild_async"
	deferredTableArchiveEmptyRequired deferredTableClass = "archive_empty_required"
	deferredTableSkipEphemeral        deferredTableClass = "skip_ephemeral"
	deferredTableV2Only               deferredTableClass = "v2_only"
)

// deferredCopyFullOrder lists every v1.14.x table copied in full during a
// deferred cutover in deterministic dependency order. PRAGMA defer_foreign_keys
// is also enabled inside the transaction to handle self-referential rows such
// as account_quota_cycles.parent_cycle_id.
var deferredCopyFullOrder = []string{
	"settings",
	"api_key_aliases",
	"model_prices",
	"model_price_context_tiers",
	"model_price_service_tiers",
	"codex_inspection_runs",
	"codex_inspection_leases",
	"codex_inspection_results",
	"codex_inspection_logs",
	"codex_inspection_disable_ownership",
	"account_action_candidates",
	"quota_cooldowns",
	"account_quota_observations",
	"account_quota_windows",
	"account_quota_window_activations",
	"account_quota_cycles",
	"account_quota_snapshots",
	"dead_letter_events",
	"usage_codex_legacy_identity_evidence_v1",
	"usage_monitoring_header_latest_v1",
	"usage_data_migrations",
}

// deferredAutoincrementCopyFullTables lists every copy_full table that uses
// SQLite AUTOINCREMENT so its sqlite_sequence entry is synchronized explicitly.
var deferredAutoincrementCopyFullTables = []string{
	"dead_letter_events",
	"account_action_candidates",
	"codex_inspection_runs",
	"codex_inspection_results",
	"codex_inspection_logs",
	"quota_cooldowns",
	"account_quota_observations",
	"account_quota_windows",
	"account_quota_window_activations",
	"account_quota_cycles",
	"account_quota_snapshots",
}

// deferredTableClassifications explicitly classifies every table in
// knownV114SourceTables so no source table can be silently skipped or dropped.
var deferredTableClassifications = map[string]deferredTableClass{
	// copy_full (21 tables)
	"settings":                                deferredTableCopyFull,
	"api_key_aliases":                         deferredTableCopyFull,
	"model_prices":                            deferredTableCopyFull,
	"model_price_context_tiers":               deferredTableCopyFull,
	"model_price_service_tiers":               deferredTableCopyFull,
	"codex_inspection_runs":                   deferredTableCopyFull,
	"codex_inspection_leases":                 deferredTableCopyFull,
	"codex_inspection_results":                deferredTableCopyFull,
	"codex_inspection_logs":                   deferredTableCopyFull,
	"codex_inspection_disable_ownership":      deferredTableCopyFull,
	"account_action_candidates":               deferredTableCopyFull,
	"quota_cooldowns":                         deferredTableCopyFull,
	"account_quota_observations":              deferredTableCopyFull,
	"account_quota_windows":                   deferredTableCopyFull,
	"account_quota_window_activations":        deferredTableCopyFull,
	"account_quota_cycles":                    deferredTableCopyFull,
	"account_quota_snapshots":                 deferredTableCopyFull,
	"dead_letter_events":                      deferredTableCopyFull,
	"usage_codex_legacy_identity_evidence_v1": deferredTableCopyFull,
	"usage_monitoring_header_latest_v1":       deferredTableCopyFull,
	"usage_data_migrations":                   deferredTableCopyFull,

	// hot_then_backfill (2 tables)
	"usage_events":                deferredTableHotThenBackfill,
	"usage_event_identity_ledger": deferredTableHotThenBackfill,

	// rebuild_async (15 tables; FTS shadow tables handled dynamically)
	"usage_hourly_aggregate_v1":                  deferredTableRebuildAsync,
	"usage_hourly_aggregate_state":               deferredTableRebuildAsync,
	"usage_pricing_hourly_rollups_v1":            deferredTableRebuildAsync,
	"usage_pricing_account_rollups_v1":           deferredTableRebuildAsync,
	"usage_pricing_rollup_state":                 deferredTableRebuildAsync,
	"usage_monitoring_account_daily_rollups_v1":  deferredTableRebuildAsync,
	"usage_monitoring_api_key_daily_rollups_v1":  deferredTableRebuildAsync,
	"usage_monitoring_selector_daily_rollups_v1": deferredTableRebuildAsync,
	"usage_monitoring_event_projection_v1":       deferredTableRebuildAsync,
	"usage_monitoring_rollup_state":              deferredTableRebuildAsync,
	"usage_monitoring_search_index_state":        deferredTableRebuildAsync,
	"usage_account_model_rollups":                deferredTableRebuildAsync,
	"usage_dashboard_hourly_rollups":             deferredTableRebuildAsync,
	"usage_rollup_checkpoints":                   deferredTableRebuildAsync,
	"usage_rollup_rebuild_state":                 deferredTableRebuildAsync,

	// archive_empty_required (4 tables)
	"usage_archive_runs":                   deferredTableArchiveEmptyRequired,
	"usage_archive_segments":               deferredTableArchiveEmptyRequired,
	"usage_archive_event_refs":             deferredTableArchiveEmptyRequired,
	"usage_archive_deleted_coverage_daily": deferredTableArchiveEmptyRequired,

	// skip_ephemeral (6 core + 21 parked legacy recovery tables)
	"usage_cache_accounting_v2_changes":                                     deferredTableSkipEphemeral,
	"usage_maintenance_locks":                                               deferredTableSkipEphemeral,
	"usage_derived_cleanup_jobs":                                            deferredTableSkipEphemeral,
	"usage_derived_cleanup_cursors":                                         deferredTableSkipEphemeral,
	"usage_derived_deferred_indexes":                                        deferredTableSkipEphemeral,
	"codex_inspection_disable_ownership_v2":                                 deferredTableSkipEphemeral,
	"usage_account_model_rollups_legacy_v1120_rc2":                          deferredTableSkipEphemeral,
	"usage_account_model_rollups_legacy_identity_v3":                        deferredTableSkipEphemeral,
	"usage_account_model_rollups_legacy_identity_v3_codex_v2":               deferredTableSkipEphemeral,
	"usage_pricing_account_rollups_v1_legacy_v1120_rc2":                     deferredTableSkipEphemeral,
	"usage_dashboard_hourly_rollups_legacy_v1120_rc2":                       deferredTableSkipEphemeral,
	"usage_hourly_aggregate_v1_legacy_v1120_rc2":                            deferredTableSkipEphemeral,
	"usage_monitoring_account_daily_rollups_v1_legacy_recovery":             deferredTableSkipEphemeral,
	"usage_monitoring_api_key_daily_rollups_v1_legacy_recovery":             deferredTableSkipEphemeral,
	"usage_monitoring_account_daily_rollups_v1_legacy_identity_v3":          deferredTableSkipEphemeral,
	"usage_monitoring_api_key_daily_rollups_v1_legacy_identity_v3":          deferredTableSkipEphemeral,
	"usage_monitoring_account_daily_rollups_v1_legacy_identity_v3_codex_v2": deferredTableSkipEphemeral,
	"usage_monitoring_api_key_daily_rollups_v1_legacy_identity_v3_codex_v2": deferredTableSkipEphemeral,
	"usage_monitoring_selector_daily_rollups_v1_legacy_recovery":            deferredTableSkipEphemeral,
	"usage_monitoring_header_latest_v1_legacy_recovery":                     deferredTableSkipEphemeral,
	"usage_monitoring_event_projection_v1_legacy_recovery":                  deferredTableSkipEphemeral,
	"usage_dashboard_hourly_rollups_legacy_source_recovery":                 deferredTableSkipEphemeral,
	"usage_pricing_hourly_rollups_v1_legacy_source_recovery":                deferredTableSkipEphemeral,
	"usage_cache_accounting_v2_changes_legacy_source_recovery":              deferredTableSkipEphemeral,
	"usage_account_model_rollups_legacy_source_recovery":                    deferredTableSkipEphemeral,
	"usage_pricing_account_rollups_v1_legacy_source_recovery":               deferredTableSkipEphemeral,
	"usage_codex_legacy_identity_evidence_v1_legacy_recovery":               deferredTableSkipEphemeral,

	// v2-only operation audit; never copied from a 1.x source.
	"upgrade_credential_runtime_rebinds":     deferredTableV2Only,
	"upgrade_credential_runtime_rebind_runs": deferredTableV2Only,
	"upgrade_credential_history_links":       deferredTableV2Only,
	"upgrade_credential_autolink_runs":       deferredTableV2Only,
	"upgrade_credential_autolink_candidates": deferredTableV2Only,
}

func classifyDeferredSourceTable(name string) (deferredTableClass, bool) {
	if class, ok := deferredTableClassifications[name]; ok {
		return class, true
	}
	if name == "sqlite_sequence" || strings.HasPrefix(name, "sqlite_") {
		return deferredTableSkipEphemeral, true
	}
	if isKnownV114FTSTable(name) {
		if strings.Contains(name, "_legacy_") {
			return deferredTableSkipEphemeral, true
		}
		return deferredTableRebuildAsync, true
	}
	if isKnownV114LegacyTable(name) {
		return deferredTableSkipEphemeral, true
	}
	return "", false
}

func isKnownV114LegacyTable(name string) bool {
	return strings.HasPrefix(name, "usage_monitoring_event_projection_v1_legacy_g") &&
		isDigitsOnly(strings.TrimPrefix(name, "usage_monitoring_event_projection_v1_legacy_g"))
}

// computeDeferredHotCutoffTimestampMS snaps the deferred hot-window cutoff
// strictly to UTC midnight (00:00:00.000 UTC). When hotWindowMS == 0, it snaps
// to the UTC midnight strictly after sourceMaxTS so every source row falls in
// the cold window (< cutoff) while staying aligned to a UTC day boundary.
func computeDeferredHotCutoffTimestampMS(sourceMaxTS int64, hasEvents bool, hotWindowMS int64, nowMS int64) int64 {
	if !hasEvents || sourceMaxTS <= 0 {
		base := nowMS
		if base < utcDayMilliseconds {
			base = utcDayMilliseconds
		}
		if hotWindowMS == 0 {
			return (floorDiv(base, utcDayMilliseconds) + 1) * utcDayMilliseconds
		}
		cutoff := floorDiv(base-hotWindowMS, utcDayMilliseconds) * utcDayMilliseconds
		if cutoff < utcDayMilliseconds {
			cutoff = utcDayMilliseconds
		}
		return cutoff
	}
	if hotWindowMS == 0 {
		return (floorDiv(sourceMaxTS, utcDayMilliseconds) + 1) * utcDayMilliseconds
	}
	cutoff := floorDiv(sourceMaxTS-hotWindowMS, utcDayMilliseconds) * utcDayMilliseconds
	if cutoff < utcDayMilliseconds {
		cutoff = utcDayMilliseconds
	}
	return cutoff
}

type deferredSourceStats struct {
	sourceDBSize      int64
	sourceDBSHA256    string
	retainedCounts    map[string]int64
	totalSourceEvents int64
	sourceMinAllID    int64
	sourceMaxEventID  int64
	sourceMaxTS       int64
	hotCutoffMS       int64
	coldCount         int64
	minColdID         int64
	sourceSequences   map[string]int64
}

func copyInDeferred(
	ctx context.Context,
	options Options,
	hotWindow time.Duration,
	sourceRoot string,
	targetRoot string,
	bundleDir string,
	paths targetPaths,
	result Result,
) (Result, error) {
	if err := ValidateScratchDirWithBackup(options.ScratchDir, sourceRoot, targetRoot, bundleDir); err != nil {
		return Result{}, snapshotReadError(ctx, err)
	}
	if code, detail, compatErr := checkBundleModeCompatibility(bundleDir, model.UpgradeHistoryModeDeferred); compatErr != nil {
		return Result{}, compatErr
	} else if code != "" {
		return Result{}, newUpgradeError(UpgradeErrorCode(code), detail, nil)
	}

	sourceDBPath := SourceDatabasePath(sourceRoot)
	if code, detail, walErr := checkDeferredSourceWALClean(sourceDBPath); walErr != nil {
		return Result{}, walErr
	} else if code != "" {
		return Result{}, newUpgradeError(UpgradeErrorCode(code), detail, nil)
	}

	before, err := copyInEntryFingerprint(ctx, options, sourceRoot)
	if err != nil {
		return Result{}, err
	}
	result.SourceFingerprintBefore = before.Digest

	sourceSnapshot, err := openFencedSnapshot(withByteProgress(ctx, options.Progress, StageCopyInSnapshot, 0), sourceDBPath, options.ScratchDir, options.Lock)
	if err != nil {
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		if errors.Is(err, ErrSourceChanged) {
			return Result{}, newUpgradeError(UpgradeErrorSourceChanged,
				"the 1.x source changed while it was being opened for deferred copy-in; nothing was copied and nothing was recorded", err)
		}
		if errors.Is(err, ErrSnapshotFailed) {
			return Result{}, snapshotReadError(ctx, err)
		}
		code, detail := ownershipFailure(err)
		return Result{}, newUpgradeError(UpgradeErrorCode(code), detail, err)
	}
	sourceSnapshotClosed := false
	closeSourceSnapshot := func() error {
		if sourceSnapshotClosed {
			return nil
		}
		sourceSnapshotClosed = true
		return sourceSnapshot.Close()
	}
	defer func() { _ = closeSourceSnapshot() }()

	sourceDB := sourceSnapshot.DB()
	var schema sourceSchema
	var resolvedVersion string
	expectedDBFingerprint := &before
	if evidence := options.PreflightEvidence; evidence != nil {
		if !sourceSnapshot.Immutable() || sourceSnapshot.immutableStamp != evidence.sourceDBStamp {
			return Result{}, newUpgradeError(UpgradeErrorSourceChanged,
				"the 1.x source database changed before deferred copy-in opened its snapshot; nothing was copied and nothing was recorded",
				ErrSourceChanged)
		}
		schema = evidence.schema
		resolvedVersion = evidence.resolvedVersion
	} else {
		if !sourceSnapshot.Immutable() {
			if sourceSnapshot.copiedHasWAL || sourceSnapshot.copiedMainSize != before.DatabaseSize || sourceSnapshot.copiedMainSHA256 != before.DatabaseSHA256 {
				return Result{}, newUpgradeError(UpgradeErrorSourceChanged,
					"the 1.x source database changed before deferred copy-in opened its private snapshot; nothing was copied and nothing was recorded",
					ErrSourceChanged)
			}
		}
		options.observed(observationCopyInEntryCompat)
		reportProgressStage(options.Progress, StageCopyInSchema)
		if err := quickCheckSource(ctx, sourceDB); err != nil {
			return Result{}, newUpgradeError(UpgradeErrorCode(CodeSourceUnreadable),
				fmt.Sprintf("source database failed quick_check: %v", err), err)
		}
		schema, err = readSourceSchema(ctx, sourceDB)
		if err != nil {
			return Result{}, newUpgradeError(UpgradeErrorCode(CodeSourceUnreadable),
				fmt.Sprintf("inspect source schema: %v", err), err)
		}
		version, compatCheck, compatErr := evaluateSourceCompatibility(schema.sourceKind(), schema, options.DeclaredVersion)
		if compatErr != nil {
			return Result{}, compatErr
		}
		if compatCheck.Status != StatusPass {
			return Result{}, newUpgradeError(UpgradeErrorCode(compatCheck.Code), compatCheck.Detail, nil)
		}
		resolvedVersion = version
		if code, detail, archErr := checkDeferredArchiveEmpty(ctx, sourceDB, schema); archErr != nil {
			return Result{}, archErr
		} else if code != "" {
			return Result{}, newUpgradeError(UpgradeErrorCode(code), detail, nil)
		}
		if code, detail, migErr := checkDeferredDataMigrationSafe(ctx, sourceDB, schema); migErr != nil {
			return Result{}, migErr
		} else if code != "" {
			return Result{}, newUpgradeError(UpgradeErrorCode(code), detail, nil)
		}
	}
	if err := verifyDeferredSourceClassification(schema); err != nil {
		return Result{}, err
	}

	nowMS := time.Now().UTC().UnixMilli()
	stats, err := inspectDeferredSourceStats(withByteProgress(ctx, options.Progress, StageCopyInInspectDeferred, before.Bytes), sourceDB, sourceDBPath, sourceSnapshot, expectedDBFingerprint, hotWindow.Milliseconds(), nowMS)
	if err != nil {
		return Result{}, err
	}
	if evidence := options.PreflightEvidence; evidence != nil {
		if err := verifyPreflightSourceUnchanged(ctx, sourceRoot, evidence); err != nil {
			return Result{}, err
		}
	}

	sourceDBRef := ThinDatabaseRef{
		SizeBytes:      stats.sourceDBSize,
		SHA256:         stats.sourceDBSHA256,
		MinEventID:     stats.sourceMinAllID,
		MaxEventID:     stats.sourceMaxEventID,
		TotalEvents:    stats.totalSourceEvents,
		RetainedCounts: stats.retainedCounts,
	}
	reportProgressStage(options.Progress, StageCopyInThinBackup)
	thinManifest, digest, err := ensureThinBackup(ctx, sourceRoot, bundleDir, sourceDBRef)
	if err != nil {
		return Result{}, err
	}
	result.BackupManifestSHA256 = digest
	result.BackupSourceRevision = thinManifest.SourceDatabase.SHA256
	result.SourceVersion = resolvedVersion
	if err := runCheckpoint(options, "backup-verified"); err != nil {
		return Result{}, err
	}

	deferredDir, restored, moved, err := materializeThinTarget(ctx, paths, bundleDir, thinManifest, digest, result)
	if err != nil {
		return Result{}, err
	}
	result.Restored = restored
	if err := runCheckpoint(options, "target-restored"); err != nil {
		return Result{}, err
	}

	stagedDBPath := filepath.Join(deferredDir, databaseFileName)
	hotCopied, err := buildDeferredStagedDatabase(ctx, sourceDB, schema, sourceDBPath, before.Digest, stagedDBPath, hotWindow.Milliseconds(), stats, nowMS, options.Progress)
	if err != nil {
		return Result{}, err
	}
	_ = hotCopied

	if closeErr := closeSourceSnapshot(); closeErr != nil {
		if rollbackErr := rollbackMaterializedThin(context.WithoutCancel(ctx), paths, moved, thinManifest); rollbackErr != nil {
			return Result{}, unresumable("the source failed validation and materialized members could not be safely removed; preserve the target, marker and verified thin backup for manual recovery", rollbackErr)
		}
		if errors.Is(closeErr, ErrSourceChanged) {
			return Result{}, newUpgradeError(UpgradeErrorSourceChanged,
				"the 1.x source changed during deferred copy-in; the members this run moved were rolled back and nothing was recorded", closeErr)
		}
		return Result{}, fmt.Errorf("close 1.x source snapshot: %w", closeErr)
	}

	options.observed(observationCopyInVerifyAfter)
	after, err := fingerprintSource(withByteProgress(ctx, options.Progress, StageCopyInVerifySource, before.Bytes), sourceRoot)
	if err != nil {
		if rollbackErr := rollbackMaterializedThin(context.WithoutCancel(ctx), paths, moved, thinManifest); rollbackErr != nil {
			return Result{}, unresumable("the source failed validation and materialized members could not be safely removed; preserve the target, marker and verified thin backup for manual recovery", rollbackErr)
		}
		return Result{}, sourceFingerprintError(ctx, err,
			"the 1.x source changed during deferred copy-in; the members this run moved were rolled back and nothing was recorded")
	}
	if after != before {
		aborted := newUpgradeError(UpgradeErrorSourceChanged,
			"the 1.x source changed during deferred copy-in; the members this run moved were rolled back and nothing was recorded", nil)
		if rollbackErr := rollbackMaterializedThin(context.WithoutCancel(ctx), paths, moved, thinManifest); rollbackErr != nil {
			return Result{}, unresumable("the source changed and materialized members could not be safely removed; preserve the target, marker and verified thin backup for manual recovery", rollbackErr)
		}
		return Result{}, aborted
	}
	result.SourceFingerprintAfter = after.Digest

	reportProgressStage(options.Progress, StageCopyInMigrate)
	recorded, alreadyRecorded, err := recordAndCheckpointDeferredDatabase(ctx, paths, deferredDir, stagedDBPath, result)
	if err != nil {
		return Result{}, err
	}
	if err := writeCopyInMarker(paths, digest, result, copyinmarker.PhaseCommitting); err != nil {
		return Result{}, err
	}
	if err := runCheckpoint(options, "before-rename"); err != nil {
		return Result{}, err
	}
	if err := refuseTargetDatabase(paths); err != nil {
		return Result{}, err
	}
	if err := runCheckpoint(options, "rename-checked"); err != nil {
		return Result{}, err
	}
	if err := validateDeferredStagedDatabase(paths, deferredDir, stagedDBPath, true); err != nil {
		return Result{}, err
	}
	if err := copyinmarker.DatabaseSidecarsAbsent(paths.Database); err != nil {
		return Result{}, unresumable("an unexpected database sidecar arrived before publication; preserve the target and marker for recovery", err)
	}
	reportProgressStage(options.Progress, StageCopyInPublish)
	if err := publishDatabase(stagedDBPath, paths.Database); err != nil {
		if errors.Is(err, os.ErrExist) {
			return Result{}, unresumable("an unexpected database arrived before publication; preserve the existing target and marker for recovery", err)
		}
		return Result{}, fmt.Errorf("publish the staged deferred database without replacement: %w", err)
	}
	if err := copyinmarker.SyncDirectory(paths.Root); err != nil {
		return Result{}, fmt.Errorf("sync the committed data root: %w", err)
	}
	if err := requirePublishedCopyIn(paths); err != nil {
		return Result{}, err
	}
	if err := runCheckpoint(options, "recorded"); err != nil {
		return Result{}, err
	}
	if err := cleanupPublishedCopyIn(paths); err != nil {
		return Result{}, fmt.Errorf("remove the copy-in work directory: %w", err)
	}

	result.AlreadyComplete = alreadyRecorded
	result.Stage = recorded.Stage
	result.DomainsDone = recorded.DomainsDone
	result.UpdatedAtMS = recorded.UpdatedAtMS
	return result, nil
}

func verifyDeferredSourceClassification(schema sourceSchema) error {
	var unsupported []string
	for table := range schema.tables {
		if class, ok := classifyDeferredSourceTable(table); !ok || class == deferredTableV2Only {
			unsupported = append(unsupported, table)
		}
	}
	if len(unsupported) == 0 {
		return nil
	}
	sort.Strings(unsupported)
	return newUpgradeError(UpgradeErrorCode(CodeSourceVersionUnsupported),
		fmt.Sprintf("deferred copy-in refused unsupported source table(s): %s", strings.Join(unsupported, ", ")), nil)
}

func inspectDeferredSourceStats(
	ctx context.Context,
	sourceDB *sql.DB,
	sourceDBPath string,
	sourceSnapshot *Snapshot,
	expectedFingerprint *sourceFingerprint,
	hotWindowMS int64,
	nowMS int64,
) (deferredSourceStats, error) {
	retainedCounts, err := countRetainedRows(ctx, sourceDB)
	if err != nil {
		return deferredSourceStats{}, fmt.Errorf("count retained rows on source: %w", err)
	}

	tx, err := sourceDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return deferredSourceStats{}, fmt.Errorf("begin read-only transaction on source: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	stats := deferredSourceStats{
		retainedCounts:  retainedCounts,
		sourceSequences: make(map[string]int64),
	}
	if err := tx.QueryRowContext(ctx, `select count(*), coalesce(min(id), 0), coalesce(max(id), 0), coalesce(max(timestamp_ms), 0) from usage_events`).Scan(
		&stats.totalSourceEvents,
		&stats.sourceMinAllID,
		&stats.sourceMaxEventID,
		&stats.sourceMaxTS,
	); err != nil {
		return deferredSourceStats{}, fmt.Errorf("read source usage_events bounds: %w", err)
	}

	stats.hotCutoffMS = computeDeferredHotCutoffTimestampMS(stats.sourceMaxTS, stats.totalSourceEvents > 0, hotWindowMS, nowMS)

	if err := tx.QueryRowContext(ctx, `select count(*), coalesce(min(id), 0) from usage_events where id <= ? and timestamp_ms < ?`,
		stats.sourceMaxEventID,
		stats.hotCutoffMS,
	).Scan(&stats.coldCount, &stats.minColdID); err != nil {
		return deferredSourceStats{}, fmt.Errorf("read source cold window bounds: %w", err)
	}

	var seqTableExists int
	if err := tx.QueryRowContext(ctx, `select count(*) from sqlite_master where type = 'table' and name = 'sqlite_sequence'`).Scan(&seqTableExists); err != nil {
		return deferredSourceStats{}, fmt.Errorf("inspect source sqlite_sequence: %w", err)
	}
	if seqTableExists == 1 {
		rows, err := tx.QueryContext(ctx, `select name, seq from sqlite_sequence`)
		if err != nil {
			return deferredSourceStats{}, fmt.Errorf("read source sqlite_sequence: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			var seq int64
			if err := rows.Scan(&name, &seq); err != nil {
				return deferredSourceStats{}, fmt.Errorf("scan source sqlite_sequence: %w", err)
			}
			if seq > stats.sourceSequences[name] {
				stats.sourceSequences[name] = seq
			}
		}
		if err := rows.Err(); err != nil {
			return deferredSourceStats{}, fmt.Errorf("iterate source sqlite_sequence: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return deferredSourceStats{}, err
	}
	// Verify snapshot stability and bind the actual read source database bytes
	// to the entry digest before publishing a thin backup manifest.
	if sourceSnapshot != nil {
		if sourceSnapshot.Immutable() {
			afterStamp, afterEligible, stampErr := captureImmutableSnapshotStamp(sourceDBPath)
			if stampErr != nil || !afterEligible || afterStamp != sourceSnapshot.immutableStamp {
				return deferredSourceStats{}, newUpgradeError(UpgradeErrorSourceChanged,
					"the 1.x source database changed while inspecting deferred source statistics; nothing was backed up and nothing was recorded",
					ErrSourceChanged)
			}
		} else if expectedFingerprint != nil {
			if sourceSnapshot.copiedHasWAL || sourceSnapshot.copiedMainSize != expectedFingerprint.DatabaseSize || sourceSnapshot.copiedMainSHA256 != expectedFingerprint.DatabaseSHA256 {
				return deferredSourceStats{}, newUpgradeError(UpgradeErrorSourceChanged,
					"the private deferred snapshot bytes do not match the entry source database digest; nothing was backed up and nothing was recorded",
					ErrSourceChanged)
			}
		}
	}
	info, err := os.Lstat(sourceDBPath)
	if err != nil {
		return deferredSourceStats{}, fmt.Errorf("inspect source database: %w", err)
	}
	if !info.Mode().IsRegular() {
		return deferredSourceStats{}, newUpgradeError(UpgradeErrorCode(CodeSourceSymlinked), symlinkedSourceDetail(), nil)
	}
	digest, err := fileContentDigest(ctx, sourceDBPath)
	if err != nil {
		return deferredSourceStats{}, fmt.Errorf("hash source database: %w", err)
	}
	if expectedFingerprint != nil && (info.Size() != expectedFingerprint.DatabaseSize || digest != expectedFingerprint.DatabaseSHA256) {
		return deferredSourceStats{}, newUpgradeError(UpgradeErrorSourceChanged,
			"the 1.x source database changed since preflight; nothing was backed up and nothing was recorded",
			ErrSourceChanged)
	}
	stats.sourceDBSize = info.Size()
	stats.sourceDBSHA256 = digest
	return stats, nil
}

func ensureThinBackup(ctx context.Context, sourceRoot, bundleDir string, sourceDBRef ThinDatabaseRef) (ThinReferenceManifest, string, error) {
	if code, detail, compatErr := checkBundleModeCompatibility(bundleDir, model.UpgradeHistoryModeDeferred); compatErr != nil {
		return ThinReferenceManifest{}, "", compatErr
	} else if code != "" {
		return ThinReferenceManifest{}, "", newUpgradeError(UpgradeErrorCode(code), detail, nil)
	}

	info, err := os.Lstat(bundleDir)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return ThinReferenceManifest{}, "", errors.New("the backup destination is not a real directory")
		}
		manifestPath := filepath.Join(bundleDir, ThinReferenceManifestFilename)
		if _, mErr := os.Lstat(manifestPath); mErr == nil {
			manifest, digest, revalErr := RevalidateThinReferenceBackup(ctx, sourceRoot, bundleDir, sourceDBRef)
			if revalErr != nil {
				return ThinReferenceManifest{}, "", fmt.Errorf("the existing thin reference backup does not revalidate: %w", revalErr)
			}
			return manifest, digest, nil
		} else if !os.IsNotExist(mErr) {
			return ThinReferenceManifest{}, "", fmt.Errorf("inspect existing thin reference manifest: %w", mErr)
		}
		entries, readErr := os.ReadDir(bundleDir)
		if readErr != nil {
			return ThinReferenceManifest{}, "", fmt.Errorf("read existing backup directory: %w", readErr)
		}
		if len(entries) > 0 {
			return ThinReferenceManifest{}, "", fmt.Errorf("the existing backup destination is non-empty and has no %s", ThinReferenceManifestFilename)
		}
	} else if !os.IsNotExist(err) {
		return ThinReferenceManifest{}, "", fmt.Errorf("inspect the backup destination: %w", err)
	}

	created, createdDigest, err := CreateThinReferenceBackup(ctx, sourceRoot, bundleDir, sourceDBRef)
	if err != nil {
		return ThinReferenceManifest{}, "", fmt.Errorf("create thin reference backup: %w", err)
	}
	verified, verifiedDigest, err := VerifyThinReferenceBackup(ctx, bundleDir)
	if err != nil {
		return ThinReferenceManifest{}, "", fmt.Errorf("verify new thin reference backup: %w", err)
	}
	if createdDigest != verifiedDigest || created.SourceDatabase.SHA256 != verified.SourceDatabase.SHA256 {
		return ThinReferenceManifest{}, "", errors.New("the published thin reference backup differs from the created manifest")
	}
	return verified, verifiedDigest, nil
}

func materializeThinTarget(
	ctx context.Context,
	paths targetPaths,
	bundleDir string,
	manifest ThinReferenceManifest,
	digest string,
	result Result,
) (string, bool, []string, error) {
	marker, found, err := copyinmarker.Read(paths.Root)
	if err != nil {
		return "", false, nil, unresumable("the copy-in marker is unreadable; preserve the data root and verified backup, recover into an empty v2 data root with `cpamp upgrade run`", err)
	}
	if found {
		if err := markerDescribesTarget(marker, paths, digest); err != nil {
			return "", false, nil, err
		}
	} else {
		if err := refuseTargetDatabase(paths); err != nil {
			return "", false, nil, err
		}
		if err := refuseThinMemberConflicts(ctx, paths, manifest); err != nil {
			return "", false, nil, err
		}
		if err := writeCopyInMarker(paths, digest, result, copyinmarker.PhaseMaterializing); err != nil {
			return "", false, nil, err
		}
	}
	if err := refuseTargetDatabase(paths); err != nil {
		return "", false, nil, err
	}
	if err := refuseThinMemberConflicts(ctx, paths, manifest); err != nil {
		return "", false, nil, err
	}
	if err := refuseExtraTargetEntriesForThin(paths, manifest); err != nil {
		return "", false, nil, err
	}
	if err := clearWorkDirectory(paths); err != nil {
		return "", false, nil, err
	}
	deferredDir := filepath.Join(paths.Work, copyInDeferredDirectory)
	if err := os.MkdirAll(deferredDir, 0o700); err != nil {
		return "", false, nil, fmt.Errorf("create deferred staging directory: %w", err)
	}

	moved := []string{}
	// 1. Copy data.key from verified thin backup if not already matching in target.
	keyEntry, hasKey := manifest.Files[thinDataKeyMemberName]
	if !hasKey {
		return "", false, nil, errors.New("thin reference manifest is missing data-key")
	}
	keyMatch, err := thinFileEntryMatches(ctx, paths.DataKey, keyEntry)
	if err != nil {
		return "", false, nil, err
	}
	if !keyMatch {
		if _, statErr := os.Lstat(paths.DataKey); statErr == nil {
			return "", false, nil, unresumable("the v2 data root already holds data.key, which this thin backup does not describe", nil)
		} else if !os.IsNotExist(statErr) {
			return "", false, nil, fmt.Errorf("inspect target data.key: %w", statErr)
		}
		if err := ensureNoSymlinkUnder(bundleDir, thinDataKeyMemberName); err != nil {
			return "", false, nil, fmt.Errorf("inspect thin backup data.key: %w", err)
		}
		stagedKey := filepath.Join(deferredDir, dataKeyFileName)
		copiedKey, err := copyRegularFileWithDigest(ctx, filepath.Join(bundleDir, thinDataKeyMemberName), stagedKey, 0o600)
		if err != nil {
			return "", false, nil, fmt.Errorf("stage data.key from thin backup: %w", err)
		}
		if copiedKey != keyEntry {
			_ = os.Remove(stagedKey)
			return "", false, nil, errors.New("staged data.key digest does not match thin reference manifest")
		}
		if err := os.Rename(stagedKey, paths.DataKey); err != nil {
			_ = os.Remove(stagedKey)
			return "", false, nil, fmt.Errorf("move data.key into v2 data root: %w", err)
		}
		moved = append(moved, paths.DataKey)
	}

	// 2. Copy any usage-archives/* files recorded in the thin backup if not already matching.
	archiveMembers := sortedThinArchiveMembers(manifest)
	if len(archiveMembers) > 0 {
		allArchivesMatch, err := thinArchivesMatch(ctx, paths, manifest, archiveMembers)
		if err != nil {
			return "", false, moved, err
		}
		if !allArchivesMatch {
			if _, statErr := os.Lstat(paths.Archives); statErr == nil {
				return "", false, moved, unresumable("the v2 data root already holds usage-archives, which this thin backup does not describe", nil)
			} else if !os.IsNotExist(statErr) {
				return "", false, moved, fmt.Errorf("inspect target usage-archives: %w", statErr)
			}
			stagedArchives := filepath.Join(deferredDir, archivesDirName)
			if err := os.MkdirAll(stagedArchives, 0o700); err != nil {
				return "", false, moved, fmt.Errorf("create staged usage-archives directory: %w", err)
			}
			for _, name := range archiveMembers {
				if err := ensureNoSymlinkUnder(bundleDir, name); err != nil {
					return "", false, moved, fmt.Errorf("inspect thin backup archive member %s: %w", name, err)
				}
				rel := strings.TrimPrefix(name, archivesDirName+"/")
				srcPath := filepath.Join(bundleDir, filepath.FromSlash(name))
				dstPath := filepath.Join(stagedArchives, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(dstPath), 0o700); err != nil {
					return "", false, moved, fmt.Errorf("create staged archive parent directory: %w", err)
				}
				copiedArchive, err := copyRegularFileWithDigest(ctx, srcPath, dstPath, 0o600)
				if err != nil {
					return "", false, moved, fmt.Errorf("stage archive member %s: %w", name, err)
				}
				if copiedArchive != manifest.Files[name] {
					_ = os.Remove(dstPath)
					return "", false, moved, fmt.Errorf("staged archive member %s digest does not match thin reference manifest", name)
				}
			}
			if err := os.Rename(stagedArchives, paths.Archives); err != nil {
				return "", false, moved, fmt.Errorf("move usage-archives into v2 data root: %w", err)
			}
			moved = append(moved, paths.Archives)
		}
	}

	if err := copyinmarker.SyncDirectory(paths.Root); err != nil {
		return "", false, moved, fmt.Errorf("sync the v2 data root: %w", err)
	}
	return deferredDir, len(moved) > 0, moved, nil
}

func sortedThinArchiveMembers(manifest ThinReferenceManifest) []string {
	var names []string
	for name := range manifest.Files {
		if strings.HasPrefix(name, archivesDirName+"/") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func thinArchivesMatch(ctx context.Context, paths targetPaths, manifest ThinReferenceManifest, archiveMembers []string) (bool, error) {
	for _, name := range archiveMembers {
		if err := ensureNoSymlinkUnder(paths.Root, name); err != nil {
			if os.IsNotExist(err) {
				return false, nil
			}
			return false, err
		}
		entry := manifest.Files[name]
		match, err := thinFileEntryMatches(ctx, filepath.Join(paths.Root, filepath.FromSlash(name)), entry)
		if err != nil || !match {
			return false, err
		}
	}
	return true, nil
}

func refuseThinMemberConflicts(ctx context.Context, paths targetPaths, manifest ThinReferenceManifest) error {
	if _, err := os.Lstat(paths.DataKey); err == nil {
		entry, ok := manifest.Files[thinDataKeyMemberName]
		if !ok {
			return unresumable("the v2 data root holds data.key, absent from the thin reference backup", nil)
		}
		match, matchErr := thinFileEntryMatches(ctx, paths.DataKey, entry)
		if matchErr != nil {
			return matchErr
		}
		if !match {
			return unresumable("the v2 data root already holds data.key, which this thin reference backup does not describe", nil)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("inspect the v2 data root data.key: %w", err)
	}

	if _, err := os.Lstat(paths.Archives); err == nil {
		archiveMembers := sortedThinArchiveMembers(manifest)
		if len(archiveMembers) > 0 {
			match, matchErr := thinArchivesMatch(ctx, paths, manifest, archiveMembers)
			if matchErr != nil {
				return matchErr
			}
			if !match {
				return unresumable("the v2 data root already holds usage-archives, which this thin reference backup does not describe", nil)
			}
		}
		if err := refuseExtraTargetEntriesForThin(paths, manifest); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("inspect the v2 data root usage-archives: %w", err)
	}
	return nil
}

func refuseExtraTargetEntriesForThin(paths targetPaths, manifest ThinReferenceManifest) error {
	info, err := os.Lstat(paths.Archives)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return newUpgradeError(UpgradeErrorTargetModified, "the v2 archive path is not a real directory", nil)
	}
	unexpected := ""
	if err := filepath.WalkDir(paths.Archives, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == paths.Archives {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			unexpected = filepath.Base(path)
			return filepath.SkipAll
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(paths.Root, path)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		if _, ok := manifest.Files[name]; !ok {
			unexpected = name
			return filepath.SkipAll
		}
		return nil
	}); err != nil {
		return err
	}
	if unexpected != "" {
		return newUpgradeError(UpgradeErrorTargetModified,
			fmt.Sprintf("the v2 archive tree holds %s, which the thin reference backup does not describe", unexpected), nil)
	}
	return nil
}

func verifyCompletedThinMembers(ctx context.Context, paths targetPaths, manifest ThinReferenceManifest) error {
	keyEntry, ok := manifest.Files[thinDataKeyMemberName]
	if !ok {
		return newUpgradeError(UpgradeErrorTargetModified, "the thin reference backup does not describe data.key", nil)
	}
	keyMatch, err := thinFileEntryMatches(ctx, paths.DataKey, keyEntry)
	if err != nil {
		return err
	}
	if !keyMatch {
		return newUpgradeError(UpgradeErrorTargetModified, "the v2 data key does not match the thin reference backup", nil)
	}
	archiveMembers := sortedThinArchiveMembers(manifest)
	if len(archiveMembers) > 0 {
		ok, err := thinArchivesMatch(ctx, paths, manifest, archiveMembers)
		if err != nil {
			return err
		}
		if !ok {
			return newUpgradeError(UpgradeErrorTargetModified, "the v2 archive tree does not match the thin reference backup", nil)
		}
	}
	return refuseExtraTargetEntriesForThin(paths, manifest)
}

func rollbackMaterializedThin(ctx context.Context, paths targetPaths, moved []string, manifest ThinReferenceManifest) error {
	if err := validateCopyInWork(paths, false); err != nil {
		return err
	}
	for _, path := range moved {
		switch path {
		case paths.DataKey:
			entry, ok := manifest.Files[thinDataKeyMemberName]
			if !ok {
				return errors.New("thin reference manifest is missing data-key during rollback")
			}
			match, err := thinFileEntryMatches(ctx, path, entry)
			if err != nil {
				return err
			}
			if !match {
				return errors.New("data.key changed before rollback")
			}
		case paths.Archives:
			archiveMembers := sortedThinArchiveMembers(manifest)
			match, err := thinArchivesMatch(ctx, paths, manifest, archiveMembers)
			if err != nil {
				return err
			}
			if !match {
				return errors.New("usage-archives changed before rollback")
			}
			if err := refuseExtraTargetEntriesForThin(paths, manifest); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unexpected moved member %s", path)
		}
	}
	var removeErr error
	for _, path := range moved {
		removeErr = errors.Join(removeErr, os.RemoveAll(path))
	}
	return errors.Join(removeErr, removeCopyInWork(paths))
}

func validateDeferredStagedDatabase(paths targetPaths, deferredDir, databasePath string, closed bool) error {
	if err := validateCopyInWork(paths, false); err != nil {
		return err
	}
	if !within(paths.Work, deferredDir) {
		return unresumable("the deferred staging directory escapes the copy-in work directory", nil)
	}
	dirInfo, err := os.Lstat(deferredDir)
	if err != nil {
		return unresumable("inspect the deferred staging directory", err)
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
		return unresumable("the deferred staging path must be a real directory, not a symbolic link or special file", nil)
	}
	if databasePath != filepath.Join(deferredDir, databaseFileName) {
		return unresumable("the deferred staged database is outside the deferred staging directory", nil)
	}
	info, err := os.Lstat(databasePath)
	if err != nil {
		return unresumable("inspect the deferred staged database", err)
	}
	if !info.Mode().IsRegular() {
		return unresumable("the deferred staged database must be a regular file, not a symbolic link or special file", nil)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		sidecarInfo, err := os.Lstat(databasePath + suffix)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return unresumable("inspect the deferred staged database sidecars", err)
		}
		if closed || !sidecarInfo.Mode().IsRegular() {
			return unresumable("the deferred staged database has an unexpected or linked sidecar", nil)
		}
	}
	return nil
}

func buildDeferredStagedDatabase(
	ctx context.Context,
	sourceDB *sql.DB,
	sourceSchema sourceSchema,
	sourceDBPath string,
	sourceFingerprint string,
	stagedDBPath string,
	hotWindowMS int64,
	stats deferredSourceStats,
	nowMS int64,
	progress ProgressReporter,
) (int64, error) {
	targetDB, err := managersqlite.Open(stagedDBPath)
	if err != nil {
		return 0, fmt.Errorf("open fresh deferred v2 database: %w", err)
	}
	defer func() { _ = targetDB.Close() }()

	// Preserve v2 format-version settings seeded by managersqlite.Open so
	// copying v1 settings never downgrades fresh v2 schema format markers.
	seededV2Settings, err := readSettingsMap(ctx, targetDB)
	if err != nil {
		return 0, fmt.Errorf("read fresh v2 seeded settings: %w", err)
	}
	targetSchema, err := readSourceSchema(ctx, targetDB)
	if err != nil {
		return 0, fmt.Errorf("inspect fresh v2 target schema: %w", err)
	}

	tx, err := targetDB.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin deferred copy-in transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `pragma defer_foreign_keys = on`); err != nil {
		return 0, fmt.Errorf("enable defer_foreign_keys: %w", err)
	}

	// 1. Copy every copy_full table using column intersection.
	for _, table := range deferredCopyFullOrder {
		if !sourceSchema.tables[table] || !targetSchema.tables[table] {
			continue
		}
		if err := copyFullTableTx(ctx, sourceDB, tx, table); err != nil {
			return 0, fmt.Errorf("copy table %s: %w", table, err)
		}
	}

	// Restore fresh v2 seeded settings markers that v1 may carry older values for.
	for key, val := range seededV2Settings {
		if _, err := tx.ExecContext(ctx,
			`insert into settings (key, value, updated_at_ms) values (?, ?, ?)
			 on conflict(key) do update set value = excluded.value, updated_at_ms = excluded.updated_at_ms`,
			key, val.value, val.updatedAtMS,
		); err != nil {
			return 0, fmt.Errorf("restore v2 seeded setting %s: %w", key, err)
		}
	}

	// 2. Copy hot-window usage_events + usage_event_identity_ledger in ascending id order.
	hotTotal := stats.totalSourceEvents - stats.coldCount
	if hotTotal < 0 {
		hotTotal = 0
	}
	reportProgress(progress, ProgressEvent{Stage: StageCopyInCopyHotEvents, RowsTotal: hotTotal})
	hotCopied, hotMaxID, err := copyHotUsageEventsTx(ctx, sourceDB, tx, sourceSchema, stats.sourceMaxEventID, stats.hotCutoffMS, nowMS, hotTotal, progress)
	if err != nil {
		return 0, fmt.Errorf("copy hot usage events: %w", err)
	}

	// 3. Finalize cache accounting semantics revision 3 state so v2 does not
	// trigger clearDerivedBatchInTx while background historical backfill runs.
	if err := finalizeDeferredCacheAccountingStateTx(ctx, tx, nowMS); err != nil {
		return 0, fmt.Errorf("finalize deferred cache accounting state: %w", err)
	}

	// 4. Sync sqlite_sequence for all copied AUTOINCREMENT tables and usage_events.
	if err := syncDeferredSQLiteSequencesTx(ctx, tx, stats, hotMaxID); err != nil {
		return 0, fmt.Errorf("sync sqlite_sequence: %w", err)
	}

	// 5. Mark rollup/aggregate/projection state rows pending when hot rows were inserted.
	if hotCopied > 0 && hotMaxID > 0 {
		if err := markDeferredRollupsPendingTx(ctx, tx, hotMaxID); err != nil {
			return 0, fmt.Errorf("mark deferred rollups pending: %w", err)
		}
	}

	// 6. Initialize upgrade_historical_backfill state row matching the Shared Backfill Contract.
	backfill := model.UpgradeHistoricalBackfill{
		SourcePath:           filepath.Clean(sourceDBPath),
		SourceDBSHA256:       stats.sourceDBSHA256,
		SourceFingerprint:    sourceFingerprint,
		Status:               model.UpgradeBackfillStatusPending,
		HotWindowMS:          hotWindowMS,
		HotCutoffTimestampMS: stats.hotCutoffMS,
		SourceMinEventID:     stats.minColdID,
		SourceMaxEventID:     stats.sourceMaxEventID,
		CursorSourceEventID:  0,
		TotalSourceEvents:    stats.totalSourceEvents,
		HotCopiedEvents:      hotCopied,
		BackfilledEvents:     0,
		UpdatedAtMS:          nowMS,
	}
	if stats.coldCount == 0 {
		backfill.Status = model.UpgradeBackfillStatusCompleted
		backfill.SourceMinEventID = 0
		backfill.CompletedAtMS = &nowMS
		backfill.VerifiedAtMS = &nowMS
	}
	if err := upgradebackfill.InitTx(ctx, tx, backfill); err != nil {
		return 0, fmt.Errorf("initialize upgrade_historical_backfill: %w", err)
	}

	// 7. Explicitly verify foreign key integrity before commit.
	if err := verifyForeignKeysTx(ctx, tx); err != nil {
		return 0, err
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit deferred copy-in transaction: %w", err)
	}
	if err := targetDB.Close(); err != nil {
		return 0, fmt.Errorf("close staged deferred database: %w", err)
	}
	return hotCopied, nil
}

type settingSnapshotRow struct {
	value       string
	updatedAtMS int64
}

func readSettingsMap(ctx context.Context, db *sql.DB) (map[string]settingSnapshotRow, error) {
	rows, err := db.QueryContext(ctx, `select key, value, updated_at_ms from settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]settingSnapshotRow)
	for rows.Next() {
		var key, val string
		var updated int64
		if err := rows.Scan(&key, &val, &updated); err != nil {
			return nil, err
		}
		out[key] = settingSnapshotRow{value: val, updatedAtMS: updated}
	}
	return out, rows.Err()
}

func tableColumnNames(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, table string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `pragma table_info(`+table+`)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cols []string
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			return nil, err
		}
		if !isSafeSQLIdentifier(name) {
			return nil, fmt.Errorf("unsafe column name %q on table %s", name, table)
		}
		cols = append(cols, name)
	}
	return cols, rows.Err()
}

func isSafeSQLIdentifier(name string) bool {
	if name == "" {
		return false
	}
	for i := range len(name) {
		ch := name[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' {
			continue
		}
		return false
	}
	return true
}

func copyFullTableTx(ctx context.Context, sourceDB *sql.DB, targetTx *sql.Tx, table string) error {
	sourceCols, err := tableColumnNames(ctx, sourceDB, table)
	if err != nil {
		return fmt.Errorf("read source columns: %w", err)
	}
	targetCols, err := tableColumnNames(ctx, targetTx, table)
	if err != nil {
		return fmt.Errorf("read target columns: %w", err)
	}
	targetSet := make(map[string]bool, len(targetCols))
	for _, col := range targetCols {
		targetSet[col] = true
	}
	commonCols := make([]string, 0, len(sourceCols))
	for _, col := range sourceCols {
		if targetSet[col] {
			commonCols = append(commonCols, col)
		}
	}
	if len(commonCols) == 0 {
		return nil
	}

	colList := strings.Join(commonCols, ", ")
	placeholders := make([]string, len(commonCols))
	for i := range placeholders {
		placeholders[i] = "?"
	}
	insertSQL := fmt.Sprintf("insert or replace into %s (%s) values (%s)", table, colList, strings.Join(placeholders, ", "))
	stmt, err := targetTx.PrepareContext(ctx, insertSQL)
	if err != nil {
		return fmt.Errorf("prepare insert: %w", err)
	}
	defer func() { _ = stmt.Close() }()

	rows, err := sourceDB.QueryContext(ctx, fmt.Sprintf("select %s from %s", colList, table))
	if err != nil {
		return fmt.Errorf("select source rows: %w", err)
	}
	defer rows.Close()

	values := make([]any, len(commonCols))
	scanDest := make([]any, len(commonCols))
	for i := range values {
		scanDest[i] = &values[i]
	}

	for rows.Next() {
		if err := rows.Scan(scanDest...); err != nil {
			return fmt.Errorf("scan source row: %w", err)
		}
		// Copy byte slices returned by sqlite driver before reuse on next Scan.
		args := make([]any, len(values))
		for i, v := range values {
			if b, ok := v.([]byte); ok {
				cp := make([]byte, len(b))
				copy(cp, b)
				args[i] = cp
			} else {
				args[i] = v
			}
		}
		if _, err := stmt.ExecContext(ctx, args...); err != nil {
			return fmt.Errorf("insert target row: %w", err)
		}
	}
	return rows.Err()
}

type deferredUsageEventRow struct {
	id                            int64
	requestID                     sql.NullString
	eventHash                     string
	timestampMS                   int64
	timestamp                     string
	provider                      sql.NullString
	executorType                  sql.NullString
	model                         string
	endpoint                      sql.NullString
	method                        sql.NullString
	path                          sql.NullString
	clientIP                      sql.NullString
	xForwardedFor                 sql.NullString
	userAgent                     sql.NullString
	authType                      sql.NullString
	authIndex                     sql.NullString
	source                        sql.NullString
	sourceHash                    sql.NullString
	apiKeyHash                    sql.NullString
	accountSnapshot               sql.NullString
	authLabelSnapshot             sql.NullString
	authFileSnapshot              sql.NullString
	authProviderSnapshot          sql.NullString
	authAccountIDSnapshot         sql.NullString
	authProjectIDSnapshot         sql.NullString
	authSnapshotAtMS              sql.NullInt64
	requestedModel                sql.NullString
	resolvedModel                 sql.NullString
	reasoningEffort               sql.NullString
	serviceTier                   sql.NullString
	requestServiceTier            sql.NullString
	responseServiceTier           sql.NullString
	cacheInputMode                sql.NullString
	inputTokens                   int64
	outputTokens                  int64
	reasoningTokens               int64
	cachedTokens                  int64
	cacheTokens                   int64
	cacheReadTokens               int64
	cacheCreationTokens           int64
	normalizedUncachedInputTokens sql.NullInt64
	normalizedTotalInputTokens    sql.NullInt64
	normalizedCacheReadTokens     sql.NullInt64
	normalizedCacheCreationTokens sql.NullInt64
	totalTokens                   int64
	latencyMS                     sql.NullInt64
	ttftMS                        sql.NullInt64
	failed                        int64
	failStatusCode                sql.NullInt64
	failSummary                   sql.NullString
	responseMetadataJSON          sql.NullString
	headerQuotaRecoverAtMS        sql.NullInt64
	headerQuotaUsedPercent        sql.NullFloat64
	headerQuotaPlanType           sql.NullString
	headerErrorKind               sql.NullString
	headerErrorCode               sql.NullString
	headerTraceID                 sql.NullString
	failBody                      sql.NullString
	rawJSON                       sql.NullString
	responseModel                 sql.NullString
	sessionID                     sql.NullString
	parentSessionID               sql.NullString
	accessTokenSHA256             sql.NullString
	generate                      sql.NullInt64
	stream                        sql.NullInt64
	createdAtMS                   int64
}

func buildDeferredUsageEventSelectSQL(cols map[string]bool) string {
	expr := func(name, fallback string) string {
		if cols[name] {
			return name
		}
		return fallback
	}
	intExpr := func(name string) string {
		if cols[name] {
			return "coalesce(" + name + ", 0)"
		}
		return "0"
	}
	strExpr := func(name string) string {
		if cols[name] {
			return "coalesce(" + name + ", '')"
		}
		return "''"
	}
	parts := []string{
		"id",
		expr("request_id", "null"),
		strExpr("event_hash"),
		intExpr("timestamp_ms"),
		strExpr("timestamp"),
		expr("provider", "null"),
		expr("executor_type", "null"),
		strExpr("model"),
		expr("endpoint", "null"),
		expr("method", "null"),
		expr("path", "null"),
		expr("client_ip", "null"),
		expr("x_forwarded_for", "null"),
		expr("user_agent", "null"),
		expr("auth_type", "null"),
		expr("auth_index", "null"),
		expr("source", "null"),
		expr("source_hash", "null"),
		expr("api_key_hash", "null"),
		expr("account_snapshot", "null"),
		expr("auth_label_snapshot", "null"),
		expr("auth_file_snapshot", "null"),
		expr("auth_provider_snapshot", "null"),
		expr("auth_account_id_snapshot", "null"),
		expr("auth_project_id_snapshot", "null"),
		expr("auth_snapshot_at_ms", "null"),
		expr("requested_model", "null"),
		expr("resolved_model", "null"),
		expr("reasoning_effort", "null"),
		expr("service_tier", "null"),
		expr("request_service_tier", "null"),
		expr("response_service_tier", "null"),
		expr("cache_input_mode", "null"),
		intExpr("input_tokens"),
		intExpr("output_tokens"),
		intExpr("reasoning_tokens"),
		intExpr("cached_tokens"),
		intExpr("cache_tokens"),
		intExpr("cache_read_tokens"),
		intExpr("cache_creation_tokens"),
		expr("normalized_uncached_input_tokens", "null"),
		expr("normalized_total_input_tokens", "null"),
		expr("normalized_cache_read_tokens", "null"),
		expr("normalized_cache_creation_tokens", "null"),
		intExpr("total_tokens"),
		expr("latency_ms", "null"),
		expr("ttft_ms", "null"),
		intExpr("failed"),
		expr("fail_status_code", "null"),
		expr("fail_summary", "null"),
		expr("response_metadata_json", "null"),
		expr("header_quota_recover_at_ms", "null"),
		expr("header_quota_used_percent", "null"),
		expr("header_quota_plan_type", "null"),
		expr("header_error_kind", "null"),
		expr("header_error_code", "null"),
		expr("header_trace_id", "null"),
		expr("fail_body", "null"),
		expr("raw_json", "null"),
		expr("response_model", "null"),
		expr("session_id", "null"),
		expr("parent_session_id", "null"),
		expr("access_token_sha256", "null"),
		expr("generate", "null"),
		expr("stream", "null"),
		intExpr("created_at_ms"),
	}
	return "select " + strings.Join(parts, ", ") +
		" from usage_events where id > ? and id <= ? and timestamp_ms >= ? order by id asc limit ?"
}

func normalizeDeferredUsageEventRow(row *deferredUsageEventRow) {
	in := upgradebackfill.UsageEventNormalizationInput{
		TimestampMS:                   row.timestampMS,
		Provider:                      row.provider,
		ExecutorType:                  row.executorType,
		Model:                         row.model,
		AuthType:                      row.authType,
		AuthProviderSnapshot:          row.authProviderSnapshot,
		RequestedModel:                row.requestedModel,
		ResolvedModel:                 row.resolvedModel,
		ServiceTier:                   row.serviceTier,
		RequestServiceTier:            row.requestServiceTier,
		ResponseServiceTier:           row.responseServiceTier,
		CacheInputMode:                row.cacheInputMode,
		InputTokens:                   row.inputTokens,
		OutputTokens:                  row.outputTokens,
		ReasoningTokens:               row.reasoningTokens,
		CachedTokens:                  row.cachedTokens,
		CacheTokens:                   row.cacheTokens,
		CacheReadTokens:               row.cacheReadTokens,
		CacheCreationTokens:           row.cacheCreationTokens,
		TotalTokens:                   row.totalTokens,
		RawJSON:                       row.rawJSON,
		NormalizedUncachedInputTokens: row.normalizedUncachedInputTokens,
		NormalizedTotalInputTokens:    row.normalizedTotalInputTokens,
		NormalizedCacheReadTokens:     row.normalizedCacheReadTokens,
		NormalizedCacheCreationTokens: row.normalizedCacheCreationTokens,
		ResponseMetadataJSON:          row.responseMetadataJSON,
		HeaderQuotaRecoverAtMS:        row.headerQuotaRecoverAtMS,
		HeaderQuotaUsedPercent:        row.headerQuotaUsedPercent,
		HeaderQuotaPlanType:           row.headerQuotaPlanType,
		HeaderErrorKind:               row.headerErrorKind,
		HeaderErrorCode:               row.headerErrorCode,
		HeaderTraceID:                 row.headerTraceID,
	}
	upgradebackfill.NormalizeUsageEventFields(&in)
	row.cacheInputMode = in.CacheInputMode
	row.normalizedUncachedInputTokens = in.NormalizedUncachedInputTokens
	row.normalizedTotalInputTokens = in.NormalizedTotalInputTokens
	row.normalizedCacheReadTokens = in.NormalizedCacheReadTokens
	row.normalizedCacheCreationTokens = in.NormalizedCacheCreationTokens
	row.totalTokens = in.TotalTokens
	row.requestServiceTier = in.RequestServiceTier
	row.serviceTier = in.ServiceTier
	row.responseMetadataJSON = in.ResponseMetadataJSON
	row.headerQuotaRecoverAtMS = in.HeaderQuotaRecoverAtMS
	row.headerQuotaUsedPercent = in.HeaderQuotaUsedPercent
	row.headerQuotaPlanType = in.HeaderQuotaPlanType
	row.headerErrorKind = in.HeaderErrorKind
	row.headerErrorCode = in.HeaderErrorCode
	row.headerTraceID = in.HeaderTraceID
}

func copyHotUsageEventsTx(
	ctx context.Context,
	sourceDB *sql.DB,
	targetTx *sql.Tx,
	sourceSchema sourceSchema,
	sourceMaxEventID int64,
	hotCutoffMS int64,
	nowMS int64,
	hotTotal int64,
	progress ProgressReporter,
) (int64, int64, error) {
	if sourceMaxEventID <= 0 {
		return 0, 0, nil
	}

	selectSQL := buildDeferredUsageEventSelectSQL(sourceSchema.columns["usage_events"])

	ledgerStmt, err := targetTx.PrepareContext(ctx, `insert or ignore into usage_event_identity_ledger (
		event_hash, raw_event_id, timestamp_ms, bucket_ms,
		aggregate_schema_version, aggregate_structure_revision,
		first_seen_at_ms, updated_at_ms
	) values (?, null, ?, ?, 0, '', ?, ?)`)
	if err != nil {
		return 0, 0, fmt.Errorf("prepare ledger insert: %w", err)
	}
	defer func() { _ = ledgerStmt.Close() }()

	eventStmt, err := targetTx.PrepareContext(ctx, `insert or ignore into usage_events (
		id, request_id, event_hash, timestamp_ms, timestamp, provider, executor_type, model, endpoint, method, path,
		client_ip, x_forwarded_for, user_agent,
		auth_type, auth_index, source, source_hash, api_key_hash,
		account_snapshot, auth_label_snapshot, auth_file_snapshot, auth_provider_snapshot, auth_account_id_snapshot, auth_project_id_snapshot, auth_snapshot_at_ms,
		requested_model, resolved_model, reasoning_effort, service_tier, request_service_tier, response_service_tier, cache_input_mode,
		input_tokens, output_tokens, reasoning_tokens, cached_tokens, cache_tokens, cache_read_tokens, cache_creation_tokens,
		normalized_uncached_input_tokens, normalized_total_input_tokens, normalized_cache_read_tokens, normalized_cache_creation_tokens, total_tokens,
		latency_ms, ttft_ms, failed, fail_status_code, fail_summary,
		response_metadata_json, header_quota_recover_at_ms, header_quota_used_percent, header_quota_plan_type, header_error_kind, header_error_code, header_trace_id,
		fail_body, raw_json,
		response_model, session_id, parent_session_id, access_token_sha256, generate, stream,
		created_at_ms
	) values (
		?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?,
		?, ?, ?,
		?, ?, ?, ?, ?,
		?, ?, ?, ?, ?, ?, ?,
		?, ?, ?, ?, ?, ?, ?,
		?, ?, ?, ?, ?, ?, ?,
		?, ?, ?, ?, ?,
		?, ?, ?, ?, ?,
		?, ?, ?, ?, ?, ?, ?,
		?, ?,
		?, ?, ?, ?, ?, ?,
		?
	)`)
	if err != nil {
		return 0, 0, fmt.Errorf("prepare usage_events insert: %w", err)
	}
	defer func() { _ = eventStmt.Close() }()

	attachLedgerStmt, err := targetTx.PrepareContext(ctx, `update usage_event_identity_ledger set
		raw_event_id = ?, updated_at_ms = ?
	where event_hash = ?`)
	if err != nil {
		return 0, 0, fmt.Errorf("prepare ledger attach: %w", err)
	}
	defer func() { _ = attachLedgerStmt.Close() }()

	var (
		cursorID    int64
		hotCopied   int64
		hotMaxID    int64
		batchBuffer = make([]deferredUsageEventRow, 0, deferredHotBatchSize)
	)
	for {
		if err := ctx.Err(); err != nil {
			return 0, 0, err
		}
		batchBuffer = batchBuffer[:0]
		rows, err := sourceDB.QueryContext(ctx, selectSQL, cursorID, sourceMaxEventID, hotCutoffMS, deferredHotBatchSize)
		if err != nil {
			return 0, 0, fmt.Errorf("query hot usage_events batch: %w", err)
		}
		for rows.Next() {
			var r deferredUsageEventRow
			if err := rows.Scan(
				&r.id, &r.requestID, &r.eventHash, &r.timestampMS, &r.timestamp,
				&r.provider, &r.executorType, &r.model, &r.endpoint, &r.method, &r.path,
				&r.clientIP, &r.xForwardedFor, &r.userAgent,
				&r.authType, &r.authIndex, &r.source, &r.sourceHash, &r.apiKeyHash,
				&r.accountSnapshot, &r.authLabelSnapshot, &r.authFileSnapshot, &r.authProviderSnapshot, &r.authAccountIDSnapshot, &r.authProjectIDSnapshot, &r.authSnapshotAtMS,
				&r.requestedModel, &r.resolvedModel, &r.reasoningEffort, &r.serviceTier, &r.requestServiceTier, &r.responseServiceTier, &r.cacheInputMode,
				&r.inputTokens, &r.outputTokens, &r.reasoningTokens, &r.cachedTokens, &r.cacheTokens, &r.cacheReadTokens, &r.cacheCreationTokens,
				&r.normalizedUncachedInputTokens, &r.normalizedTotalInputTokens, &r.normalizedCacheReadTokens, &r.normalizedCacheCreationTokens, &r.totalTokens,
				&r.latencyMS, &r.ttftMS, &r.failed, &r.failStatusCode, &r.failSummary,
				&r.responseMetadataJSON, &r.headerQuotaRecoverAtMS, &r.headerQuotaUsedPercent, &r.headerQuotaPlanType, &r.headerErrorKind, &r.headerErrorCode, &r.headerTraceID,
				&r.failBody, &r.rawJSON,
				&r.responseModel, &r.sessionID, &r.parentSessionID, &r.accessTokenSHA256, &r.generate, &r.stream,
				&r.createdAtMS,
			); err != nil {
				_ = rows.Close()
				return 0, 0, fmt.Errorf("scan hot usage_events row: %w", err)
			}
			batchBuffer = append(batchBuffer, r)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return 0, 0, fmt.Errorf("iterate hot usage_events batch: %w", err)
		}
		_ = rows.Close()
		if len(batchBuffer) == 0 {
			break
		}

		for i := range batchBuffer {
			r := &batchBuffer[i]
			cursorID = r.id
			if strings.TrimSpace(r.eventHash) == "" {
				return 0, 0, fmt.Errorf("source usage_events row %d has an empty event_hash", r.id)
			}
			normalizeDeferredUsageEventRow(r)

			bucketMS := floorDiv(r.timestampMS, utcHourMilliseconds) * utcHourMilliseconds
			firstSeenMS := r.createdAtMS
			if firstSeenMS <= 0 {
				firstSeenMS = nowMS
			}
			ledgerRes, err := ledgerStmt.ExecContext(ctx, r.eventHash, r.timestampMS, bucketMS, firstSeenMS, nowMS)
			if err != nil {
				return 0, 0, fmt.Errorf("insert ledger row for event %d: %w", r.id, err)
			}
			claimed, _ := ledgerRes.RowsAffected()
			if claimed == 0 {
				continue
			}

			evRes, err := eventStmt.ExecContext(ctx,
				r.id, r.requestID, r.eventHash, r.timestampMS, r.timestamp,
				r.provider, r.executorType, r.model, r.endpoint, r.method, r.path,
				r.clientIP, r.xForwardedFor, r.userAgent,
				r.authType, r.authIndex, r.source, r.sourceHash, r.apiKeyHash,
				r.accountSnapshot, r.authLabelSnapshot, r.authFileSnapshot, r.authProviderSnapshot, r.authAccountIDSnapshot, r.authProjectIDSnapshot, r.authSnapshotAtMS,
				r.requestedModel, r.resolvedModel, r.reasoningEffort, r.serviceTier, r.requestServiceTier, r.responseServiceTier, r.cacheInputMode,
				r.inputTokens, r.outputTokens, r.reasoningTokens, r.cachedTokens, r.cacheTokens, r.cacheReadTokens, r.cacheCreationTokens,
				r.normalizedUncachedInputTokens, r.normalizedTotalInputTokens, r.normalizedCacheReadTokens, r.normalizedCacheCreationTokens, r.totalTokens,
				r.latencyMS, r.ttftMS, r.failed, r.failStatusCode, r.failSummary,
				r.responseMetadataJSON, r.headerQuotaRecoverAtMS, r.headerQuotaUsedPercent, r.headerQuotaPlanType, r.headerErrorKind, r.headerErrorCode, r.headerTraceID,
				r.failBody, r.rawJSON,
				r.responseModel, r.sessionID, r.parentSessionID, r.accessTokenSHA256, r.generate, r.stream,
				r.createdAtMS,
			)
			if err != nil {
				return 0, 0, fmt.Errorf("insert hot usage_events row %d: %w", r.id, err)
			}
			inserted, _ := evRes.RowsAffected()
			if inserted == 0 {
				continue
			}
			if _, err := attachLedgerStmt.ExecContext(ctx, r.id, nowMS, r.eventHash); err != nil {
				return 0, 0, fmt.Errorf("attach ledger raw_event_id for event %d: %w", r.id, err)
			}
			hotCopied++
			if r.id > hotMaxID {
				hotMaxID = r.id
			}
		}
		reportProgress(progress, ProgressEvent{
			Stage:     StageCopyInCopyHotEvents,
			RowsDone:  hotCopied,
			RowsTotal: hotTotal,
		})

		if len(batchBuffer) < deferredHotBatchSize {
			break
		}
	}

	return hotCopied, hotMaxID, nil
}

func finalizeDeferredCacheAccountingStateTx(ctx context.Context, tx *sql.Tx, nowMS int64) error {
	if _, err := tx.ExecContext(ctx, `delete from usage_cache_accounting_v2_changes`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `insert into settings (key, value, updated_at_ms) values (?, ?, ?)
		on conflict(key) do update set value = excluded.value, updated_at_ms = excluded.updated_at_ms`,
		datamigration.UsageCacheAccountingSemanticsRevisionKey,
		strconv.Itoa(datamigration.CurrentUsageCacheAccountingSemanticsRevision),
		nowMS,
	); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `insert into usage_data_migrations (
		name, status, last_event_id, target_event_id, processed_rows, changed_rows, applied_rows,
		started_at_ms, updated_at_ms, finished_at_ms, last_error
	) values (?, ?, 0, 0, 0, 0, 0, ?, ?, ?, null)
	on conflict(name) do update set
		status = excluded.status,
		changed_rows = 0,
		applied_rows = 0,
		updated_at_ms = excluded.updated_at_ms,
		finished_at_ms = coalesce(usage_data_migrations.finished_at_ms, excluded.finished_at_ms),
		last_error = null`,
		datamigration.UsageCacheAccountingMigrationName,
		datamigration.StatusCompleted,
		nowMS, nowMS, nowMS,
	); err != nil {
		return err
	}
	return nil
}

func setSQLiteSequenceTx(ctx context.Context, tx *sql.Tx, table string, seq int64) error {
	if seq <= 0 {
		return nil
	}
	// sqlite_sequence has no PRIMARY KEY/UNIQUE constraint on name, so DELETE + INSERT
	// avoids duplicate sequence rows.
	if _, err := tx.ExecContext(ctx, `delete from sqlite_sequence where name = ?`, table); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `insert into sqlite_sequence (name, seq) values (?, ?)`, table, seq); err != nil {
		return err
	}
	return nil
}

func syncDeferredSQLiteSequencesTx(ctx context.Context, tx *sql.Tx, stats deferredSourceStats, hotMaxID int64) error {
	for _, table := range deferredAutoincrementCopyFullTables {
		var targetMax int64
		if err := tx.QueryRowContext(ctx, `select coalesce(max(id), 0) from `+table).Scan(&targetMax); err != nil {
			return fmt.Errorf("read max id for %s: %w", table, err)
		}
		seq := max(stats.sourceSequences[table], targetMax)
		if err := setSQLiteSequenceTx(ctx, tx, table, seq); err != nil {
			return fmt.Errorf("sync sqlite_sequence for %s: %w", table, err)
		}
	}
	usageSeq := max(stats.sourceSequences["usage_events"], stats.sourceMaxEventID, hotMaxID)
	if err := setSQLiteSequenceTx(ctx, tx, "usage_events", usageSeq); err != nil {
		return fmt.Errorf("sync sqlite_sequence for usage_events: %w", err)
	}
	return nil
}

func markDeferredRollupsPendingTx(ctx context.Context, tx *sql.Tx, hotMaxID int64) error {
	if _, err := tx.ExecContext(ctx, `update usage_hourly_aggregate_state set
		status = 'pending',
		backfill_last_event_id = 0,
		coverage_event_id = 0,
		target_event_id = ?,
		processed_events = 0,
		min_bucket_ms = null,
		max_bucket_ms = null,
		last_run_started_at_ms = null,
		updated_at_ms = 0,
		finished_at_ms = null,
		last_error = null`, hotMaxID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `update usage_pricing_rollup_state set
		status = 'pending',
		backfill_last_event_id = 0,
		coverage_event_id = 0,
		target_event_id = ?,
		processed_events = 0,
		min_bucket_ms = null,
		max_bucket_ms = null,
		last_run_started_at_ms = null,
		updated_at_ms = 0,
		finished_at_ms = null,
		last_error = null`, hotMaxID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `update usage_monitoring_rollup_state set
		status = 'pending',
		backfill_last_event_id = 0,
		coverage_event_id = 0,
		target_event_id = ?,
		processed_events = 0,
		last_run_started_at_ms = null,
		updated_at_ms = 0,
		finished_at_ms = null,
		last_error = null`, hotMaxID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `update usage_monitoring_search_index_state set ready = 0, updated_at_ms = 0 where id = 1`); err != nil {
		return err
	}
	return nil
}

func verifyForeignKeysTx(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `pragma foreign_key_check`)
	if err != nil {
		return fmt.Errorf("run pragma foreign_key_check: %w", err)
	}
	defer rows.Close()
	var violations []string
	for rows.Next() {
		var table string
		var rowid sql.NullInt64
		var parent string
		var fkid int
		if err := rows.Scan(&table, &rowid, &parent, &fkid); err != nil {
			return fmt.Errorf("scan foreign_key_check: %w", err)
		}
		violations = append(violations, fmt.Sprintf("%s(rowid=%d -> %s#%d)", table, rowid.Int64, parent, fkid))
		if len(violations) >= 5 {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate foreign_key_check: %w", err)
	}
	if len(violations) > 0 {
		return fmt.Errorf("deferred copy-in foreign key check failed: %s", strings.Join(violations, ", "))
	}
	return nil
}

func recordAndCheckpointDeferredDatabase(
	ctx context.Context,
	paths targetPaths,
	deferredDir string,
	databasePath string,
	result Result,
) (model.UpgradeOperation, bool, error) {
	if err := validateDeferredStagedDatabase(paths, deferredDir, databasePath, false); err != nil {
		return model.UpgradeOperation{}, false, err
	}
	db, err := managersqlite.Open(databasePath)
	if err != nil {
		return model.UpgradeOperation{}, false, fmt.Errorf("reopen staged deferred database: %w", err)
	}
	defer func() { _ = db.Close() }()

	repository := upgradeoperation.New(db)
	recorded, found, err := repository.Get(ctx)
	if err != nil {
		return model.UpgradeOperation{}, false, err
	}
	alreadyRecorded := found && copyInRecorded(recorded)
	if !found {
		recorded = model.UpgradeOperation{}
	}
	if err := ensureSuggestedPrefixes(&recorded); err != nil {
		return model.UpgradeOperation{}, false, err
	}
	recorded.SourceKind = SourceKindUpgradedLegacy
	recorded.SourceVersion = result.SourceVersion
	recorded.SourceRoot = result.SourceRoot
	recorded.SourceFingerprintBefore = result.SourceFingerprintBefore
	recorded.SourceFingerprintAfter = result.SourceFingerprintAfter
	recorded.BackupManifestSHA256 = result.BackupManifestSHA256
	switch recorded.Stage {
	case "", model.UpgradeStagePreflight, model.UpgradeStageFailed, model.UpgradeStageCopyIn:
		recorded.Stage = model.UpgradeStageCopyIn
	}
	recorded.MarkDomain(model.UpgradeDomainSourceCopy)
	if err := repository.Put(ctx, recorded); err != nil {
		return model.UpgradeOperation{}, false, fmt.Errorf("record deferred copy_in stage: %w", err)
	}
	persisted, found, err := repository.Get(ctx)
	if err != nil {
		return model.UpgradeOperation{}, false, fmt.Errorf("read recorded deferred copy_in stage: %w", err)
	}
	if !found {
		return model.UpgradeOperation{}, false, errors.New("the deferred copy_in stage is missing from the v2 database after it was recorded")
	}
	if err := managersqlite.MarkNoLegacyIdentityArchiveGap(ctx, db); err != nil {
		return model.UpgradeOperation{}, false, fmt.Errorf("close legacy identity archive gap on deferred copy_in: %w", err)
	}

	var busy, logFrames, checkpointed int
	if err := db.QueryRowContext(ctx, `pragma wal_checkpoint(truncate)`).Scan(&busy, &logFrames, &checkpointed); err != nil {
		return model.UpgradeOperation{}, false, fmt.Errorf("checkpoint staged deferred database: %w", err)
	}
	if busy != 0 {
		return model.UpgradeOperation{}, false, errors.New("the staged deferred database checkpoint is busy")
	}
	if err := db.Close(); err != nil {
		return model.UpgradeOperation{}, false, err
	}
	if err := validateDeferredStagedDatabase(paths, deferredDir, databasePath, true); err != nil {
		return model.UpgradeOperation{}, false, err
	}
	file, err := os.OpenFile(databasePath, os.O_RDWR, 0)
	if err != nil {
		return model.UpgradeOperation{}, false, err
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return model.UpgradeOperation{}, false, err
	}
	return persisted, alreadyRecorded, nil
}

// ReadBackfillFrom reads the upgrade_historical_backfill state row from an open
// database handle, returning (zero, false, nil) when the table or row is absent.
func ReadBackfillFrom(ctx context.Context, db *sql.DB) (model.UpgradeHistoricalBackfill, bool, error) {
	if db == nil {
		return model.UpgradeHistoricalBackfill{}, false, nil
	}
	present, err := tablePresent(ctx, db, "upgrade_historical_backfill")
	if err != nil || !present {
		return model.UpgradeHistoricalBackfill{}, false, err
	}
	return upgradebackfill.GetTx(ctx, db)
}

// ReadBackfillFromSnapshot reads the upgrade_historical_backfill row through a
// private read-only snapshot, returning (zero, false, nil) when the database,
// table, or row does not exist.
func ReadBackfillFromSnapshot(ctx context.Context, databasePath, scratchDir string) (model.UpgradeHistoricalBackfill, bool, error) {
	if _, err := os.Lstat(databasePath); os.IsNotExist(err) {
		return model.UpgradeHistoricalBackfill{}, false, nil
	} else if err != nil {
		return model.UpgradeHistoricalBackfill{}, false, err
	}
	var (
		record model.UpgradeHistoricalBackfill
		found  bool
	)
	err := WithSnapshotRetry(ctx, OpenSnapshot, databasePath, strings.TrimSpace(scratchDir), func(snapshot *Snapshot) error {
		record = model.UpgradeHistoricalBackfill{}
		found = false
		var readErr error
		record, found, readErr = ReadBackfillFrom(ctx, snapshot.DB())
		return readErr
	})
	if err != nil {
		return model.UpgradeHistoricalBackfill{}, false, err
	}
	return record, found, nil
}
