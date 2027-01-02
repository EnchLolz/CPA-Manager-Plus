package quotasnapshot

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/codexquota"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

const (
	quotaBoundaryJitterMS                 = int64(60 * 1000)
	quotaProvisionalStartJitterMS         = int64(60 * 1000)
	antigravityIdleObservationJitterMS    = int64(2 * 1000)
	quotaPreviousCycleOverlapJitterMS     = int64(60 * 1000)
	quotaResetNearZeroPercent             = 1.0
	quotaResetMinimumPriorPercent         = 5.0
	quotaResetLargeDropPercent            = 20.0
	quotaForecastDiscontinuityDropPercent = 5.0
	quotaForecastDiscontinuityMinPeak     = 3.0
)

type logicalWindowRow struct {
	id                        int64
	providerWindowID          string
	windowKind                string
	windowMode                string
	scopeFingerprint          string
	inventoryScopeKey         string
	availability              string
	generation                int
	absenceCount              int
	firstSeenAtMS             int64
	lastSeenAtMS              int64
	missingSinceMS            sql.NullInt64
	deactivatedAtMS           sql.NullInt64
	lastObservationID         sql.NullInt64
	relationshipKind          string
	containerProviderWindowID string
}

func (r *repository) InsertObservationWrites(ctx context.Context, writes []model.AccountQuotaObservationWrite) error {
	if len(writes) == 0 {
		return nil
	}
	sortObservationWrites(writes)
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := insertObservationWrites(ctx, tx, writes); err != nil {
		return err
	}
	return tx.Commit()
}

func insertObservationWrites(ctx context.Context, tx *sql.Tx, writes []model.AccountQuotaObservationWrite) error {
	for writeIndex := range writes {
		write := &writes[writeIndex]
		write.InsertedSnapshotCount = 0
		lifecycleApplied, err := observationAdvancesLifecycle(ctx, tx, write.Observation)
		if err != nil {
			return err
		}
		write.Observation.LifecycleApplied = lifecycleApplied
		observationID, inserted, err := insertObservation(ctx, tx, write.Observation, write.LegacyObservationHash)
		if err != nil {
			return err
		}
		if !inserted {
			legacySnapshots := make([]model.AccountQuotaSnapshot, 0, len(write.Snapshots))
			for _, snapshot := range write.Snapshots {
				if snapshot.ID > 0 {
					legacySnapshots = append(legacySnapshots, snapshot)
				}
			}
			if len(legacySnapshots) == 0 {
				continue
			}
			write.Snapshots = legacySnapshots
			var storedLifecycleApplied int
			if err := tx.QueryRowContext(ctx, `select lifecycle_applied
				from account_quota_observations where id = ?`, observationID).Scan(&storedLifecycleApplied); err != nil {
				return err
			}
			write.Observation.LifecycleApplied = storedLifecycleApplied != 0
		}
		write.Observation.ID = observationID
		if err := persistObservationSnapshots(ctx, tx, write); err != nil {
			return err
		}
	}
	return nil
}

func persistObservationSnapshots(ctx context.Context, tx *sql.Tx, write *model.AccountQuotaObservationWrite) error {
	observationID := write.Observation.ID
	if !write.Observation.LifecycleApplied {
		createdCycle := false
		for snapshotIndex := range write.Snapshots {
			snapshot := &write.Snapshots[snapshotIndex]
			snapshot.ObservationID = observationID
			logicalWindowID, activationID, cycleID, created, err := reconcileHistoricalCodexResponseHeader(
				ctx,
				tx,
				observationID,
				write.Observation,
				snapshot,
			)
			if err != nil {
				return err
			}
			if created {
				snapshot.LogicalWindowID = logicalWindowID
				snapshot.ActivationID = activationID
				snapshot.CycleID = cycleID
				createdCycle = true
			} else {
				snapshot.LogicalWindowID = 0
				snapshot.ActivationID = 0
				snapshot.CycleID = 0
				markUnattachedProvisionalBoundary(snapshot)
			}
			if err := persistSnapshot(ctx, tx, *snapshot); err != nil {
				return err
			}
			write.InsertedSnapshotCount++
		}
		if createdCycle {
			return linkContainerCycles(ctx, tx, write.Observation.AccountKey, write.Observation.Provider)
		}
		return nil
	}
	_, err := restoreSameTimestampDeltaRemovalsForCompleteObservation(
		ctx,
		tx,
		write.Observation,
	)
	if err != nil {
		return err
	}
	reported := make(map[string]struct{}, len(write.Snapshots))
	appliedCount := 0
	earlyClosedCycleIDs := make([]int64, 0, len(write.Snapshots))
	for snapshotIndex := range write.Snapshots {
		snapshot := &write.Snapshots[snapshotIndex]
		snapshot.ObservationID = observationID
		if err := reclassifyLegacyCodexAllScope(ctx, tx, write.Observation, snapshot); err != nil {
			return err
		}
		evidence := *snapshot
		window, activationID, lifecycleOwned, err := reconcileReportedWindow(ctx, tx, write.Observation, snapshot)
		if err != nil {
			return err
		}
		if !lifecycleOwned {
			snapshot.LogicalWindowID = 0
			snapshot.ActivationID = 0
			snapshot.CycleID = 0
			markUnattachedProvisionalBoundary(snapshot)
			// A delayed Claude sample cannot change lifecycle state, but its
			// independent boundary is usable if it identifies the active cycle.
			if isClaudeSharedSnapshot(evidence) && window.availability == "active" &&
				window.inventoryScopeKey == write.Observation.InventoryScopeKey && evidence.CycleEndMS != nil {
				activeID, err := activeActivationID(ctx, tx, window.id)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				if activeID != 0 {
					cycle, err := activeCycle(ctx, tx, activeID)
					if err != nil && !errors.Is(err, sql.ErrNoRows) {
						return err
					}
					if err == nil && evidence.ObservedAtMS >= cycle.ActualStartMS && cycleMatchesSnapshot(cycle, evidence) {
						snapshot.LogicalWindowID, snapshot.ActivationID, snapshot.CycleID = window.id, activeID, cycle.ID
					}
				}
			}
			if err := persistSnapshot(ctx, tx, *snapshot); err != nil {
				return err
			}
			write.InsertedSnapshotCount++
			if window.id != 0 && window.inventoryScopeKey == write.Observation.InventoryScopeKey {
				reported[windowIdentity(snapshot.ProviderWindowID, snapshot.ScopeFingerprint)] = struct{}{}
			}
			continue
		}
		snapshot.LogicalWindowID = window.id
		snapshot.ActivationID = activationID
		cycleID, closedCycleID, closedEarly, err := reconcileCycle(ctx, tx, activationID, observationID, snapshot)
		if err != nil {
			return err
		}
		snapshot.CycleID = cycleID
		if preservesOriginalSnapshotTiming(evidence) && (cycleID != 0 || !isProvisionalZeroBoundary(evidence)) {
			// Do not stamp inherited cycle timing onto persisted evidence.
			// Lifecycle keeps its canonical boundary separately on account_quota_cycles.
			snapshot.WindowMode = evidence.WindowMode
			snapshot.CycleStartMS, snapshot.CycleEndMS = evidence.CycleStartMS, evidence.CycleEndMS
			snapshot.DurationSeconds, snapshot.BoundaryAccuracy = evidence.DurationSeconds, evidence.BoundaryAccuracy
		}
		if closedEarly && closedCycleID > 0 {
			earlyClosedCycleIDs = append(earlyClosedCycleIDs, closedCycleID)
		}
		if err := persistSnapshot(ctx, tx, *snapshot); err != nil {
			return err
		}
		write.InsertedSnapshotCount++
		appliedCount++
		reported[windowIdentity(snapshot.ProviderWindowID, snapshot.ScopeFingerprint)] = struct{}{}
	}
	if len(earlyClosedCycleIDs) > 1 {
		for _, cycleID := range earlyClosedCycleIDs {
			if _, err := tx.ExecContext(ctx, `update account_quota_cycles
				set end_reason = 'provider_reset', updated_at_ms = ? where id = ?`,
				write.Observation.ObservedAtMS, cycleID); err != nil {
				return err
			}
		}
	}
	if isGenericPluginInventoryScopeKey(write.Observation.InventoryScopeKey) &&
		write.Observation.InventoryMode == "partial" &&
		appliedCount == 0 &&
		len(write.Removed) == 0 {
		if _, err := tx.ExecContext(
			ctx,
			`update account_quota_observations set lifecycle_applied = 0 where id = ?`,
			observationID,
		); err != nil {
			return err
		}
	}
	if err := restoreCodexRelationships(ctx, tx, write.Observation); err != nil {
		return err
	}
	if err := reconcileAbsentWindows(ctx, tx, observationID, write.Observation, reported, write.Removed); err != nil {
		return err
	}
	if err := clearInactiveContainerRelationships(
		ctx,
		tx,
		write.Observation.AccountKey,
		write.Observation.Provider,
		write.Observation.CreatedAtMS,
	); err != nil {
		return err
	}
	return linkContainerCycles(ctx, tx, write.Observation.AccountKey, write.Observation.Provider)
}

func sortObservationWrites(writes []model.AccountQuotaObservationWrite) {
	sort.SliceStable(writes, func(i, j int) bool {
		left := writes[i].Observation
		right := writes[j].Observation
		if left.AccountKey != right.AccountKey {
			return left.AccountKey < right.AccountKey
		}
		if left.Provider != right.Provider {
			return left.Provider < right.Provider
		}
		if left.InventoryScopeKey != right.InventoryScopeKey {
			return left.InventoryScopeKey < right.InventoryScopeKey
		}
		return compareObservationOrder(left, right) < 0
	})
}

func compareObservationOrder(left, right model.AccountQuotaObservation) int {
	if left.ObservedAtMS < right.ObservedAtMS {
		return -1
	}
	if left.ObservedAtMS > right.ObservedAtMS {
		return 1
	}
	leftRank := observationAuthorityRank(left)
	rightRank := observationAuthorityRank(right)
	if leftRank < rightRank {
		return -1
	}
	if leftRank > rightRank {
		return 1
	}
	if left.SourceObservationID < right.SourceObservationID {
		return -1
	}
	if left.SourceObservationID > right.SourceObservationID {
		return 1
	}
	if left.ObservationHash < right.ObservationHash {
		return -1
	}
	if left.ObservationHash > right.ObservationHash {
		return 1
	}
	return 0
}

func observationAuthorityRank(observation model.AccountQuotaObservation) int {
	inventoryRank := 0
	switch observation.InventoryMode {
	case "delta":
		inventoryRank = 1
	case "complete":
		inventoryRank = 2
	}
	sourceRank := 0
	switch observation.Source {
	case "response_body":
		sourceRank = 1
	case "api_query":
		sourceRank = 2
	case "inspection":
		sourceRank = 3
	}
	return inventoryRank*10 + sourceRank
}

func observationAdvancesLifecycle(
	ctx context.Context,
	tx *sql.Tx,
	observation model.AccountQuotaObservation,
) (bool, error) {
	// Partial headers must not hide scoped windows from a delayed API poll.
	ignoreHeaders := observation.Provider == "claude" && observation.Source == "api_query"
	var watermark sql.NullInt64
	if err := tx.QueryRowContext(ctx, `select max(observed_at_ms)
		from account_quota_observations
		where account_key = ? and provider = ? and inventory_scope_key = ?
			and lifecycle_applied = 1 and (not ? or source <> 'response_header')`,
		observation.AccountKey,
		observation.Provider,
		observation.InventoryScopeKey,
		ignoreHeaders,
	).Scan(&watermark); err != nil {
		return false, err
	}
	if !watermark.Valid || observation.ObservedAtMS > watermark.Int64 {
		return true, nil
	}
	if observation.ObservedAtMS < watermark.Int64 {
		return false, nil
	}

	rows, err := tx.QueryContext(ctx, `select
		inventory_mode, source, coalesce(source_observation_id, ''), observation_hash
		from account_quota_observations
		where account_key = ? and provider = ? and inventory_scope_key = ?
			and lifecycle_applied = 1 and observed_at_ms = ? and (not ? or source <> 'response_header')`,
		observation.AccountKey,
		observation.Provider,
		observation.InventoryScopeKey,
		watermark.Int64,
		ignoreHeaders,
	)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()

	var highest model.AccountQuotaObservation
	hasHighest := false
	for rows.Next() {
		candidate := model.AccountQuotaObservation{ObservedAtMS: watermark.Int64}
		if err := rows.Scan(
			&candidate.InventoryMode,
			&candidate.Source,
			&candidate.SourceObservationID,
			&candidate.ObservationHash,
		); err != nil {
			return false, err
		}
		if !hasHighest || compareObservationOrder(candidate, highest) > 0 {
			highest = candidate
			hasHighest = true
		}
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	return !hasHighest || compareObservationOrder(observation, highest) > 0, nil
}

func insertObservation(ctx context.Context, tx *sql.Tx, observation model.AccountQuotaObservation, legacyObservationHash string) (int64, bool, error) {
	if legacyObservationHash != "" && legacyObservationHash != observation.ObservationHash {
		var existingID int64
		err := tx.QueryRowContext(ctx,
			`select id from account_quota_observations where observation_hash = ?`,
			legacyObservationHash,
		).Scan(&existingID)
		if err == nil {
			return existingID, false, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return 0, false, err
		}
	}
	result, err := tx.ExecContext(ctx, `insert or ignore into account_quota_observations (
		observation_hash, account_key, provider, source, source_observation_id,
		inventory_scope_key, inventory_mode, observed_at_ms, window_count,
		lifecycle_applied, created_at_ms
	) values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		observation.ObservationHash,
		observation.AccountKey,
		observation.Provider,
		observation.Source,
		nullString(observation.SourceObservationID),
		observation.InventoryScopeKey,
		observation.InventoryMode,
		observation.ObservedAtMS,
		observation.WindowCount,
		boolInteger(observation.LifecycleApplied),
		observation.CreatedAtMS,
	)
	if err != nil {
		return 0, false, err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return 0, false, err
	}
	if rows == 0 {
		var id int64
		if err := tx.QueryRowContext(ctx,
			`select id from account_quota_observations where observation_hash = ?`,
			observation.ObservationHash,
		).Scan(&id); err != nil {
			return 0, false, err
		}
		return id, false, nil
	}
	id, err := result.LastInsertId()
	return id, true, err
}

func boolInteger(value bool) int {
	if value {
		return 1
	}
	return 0
}

func reconcileReportedWindow(
	ctx context.Context,
	tx *sql.Tx,
	observation model.AccountQuotaObservation,
	snapshot *model.AccountQuotaSnapshot,
) (logicalWindowRow, int64, bool, error) {
	window, err := findLogicalWindow(ctx, tx, snapshot.AccountKey, snapshot.Provider, snapshot.ProviderWindowID, snapshot.ScopeFingerprint)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return logicalWindowRow{}, 0, false, err
	}
	if errors.Is(err, sql.ErrNoRows) {
		relationshipKind, containerWindowID, relationErr := resolveWindowRelationship(ctx, tx, observation, *snapshot, nil)
		if relationErr != nil {
			return logicalWindowRow{}, 0, false, relationErr
		}
		snapshot.RelationshipKind = relationshipKind
		snapshot.ContainerWindowID = containerWindowID
		result, insertErr := tx.ExecContext(ctx, `insert into account_quota_windows (
			account_key, provider, provider_window_id, window_kind, window_mode,
			model_scope_kind, model_scope_key, model_ids_json, scope_fingerprint,
			inventory_scope_key, relationship_kind, container_provider_window_id,
			availability, generation, absence_count, first_seen_at_ms, last_seen_at_ms,
			last_observation_id, created_at_ms, updated_at_ms
		) values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', 1, 0, ?, ?, ?, ?, ?)`,
			snapshot.AccountKey,
			snapshot.Provider,
			snapshot.ProviderWindowID,
			snapshot.WindowKind,
			snapshot.WindowMode,
			snapshot.ModelScopeKind,
			nullString(snapshot.ModelScopeKey),
			nullString(snapshot.ModelIDsJSON),
			snapshot.ScopeFingerprint,
			observation.InventoryScopeKey,
			nullString(snapshot.RelationshipKind),
			nullString(snapshot.ContainerWindowID),
			observation.ObservedAtMS,
			observation.ObservedAtMS,
			observation.ID,
			observation.CreatedAtMS,
			observation.CreatedAtMS,
		)
		if insertErr != nil {
			return logicalWindowRow{}, 0, false, insertErr
		}
		windowID, insertErr := result.LastInsertId()
		if insertErr != nil {
			return logicalWindowRow{}, 0, false, insertErr
		}
		window = logicalWindowRow{
			id: windowID, providerWindowID: snapshot.ProviderWindowID,
			windowKind: snapshot.WindowKind, windowMode: snapshot.WindowMode,
			scopeFingerprint: snapshot.ScopeFingerprint, inventoryScopeKey: observation.InventoryScopeKey,
			availability: "active", generation: 1, firstSeenAtMS: observation.ObservedAtMS,
			lastSeenAtMS: observation.ObservedAtMS, relationshipKind: snapshot.RelationshipKind,
			containerProviderWindowID: snapshot.ContainerWindowID,
		}
	} else {
		scopeReplaced := false
		if window.inventoryScopeKey != observation.InventoryScopeKey {
			// When a credential switches from one generic plugin scope to another and a newer
			// valid observation arrives, retire the previous plugin's activation/cycle and hand
			// over the logical window under a new generation so the replacement plugin's
			// snapshots persist and reload cleanly while late observations from the old plugin
			// (ObservedAtMS < lastSeenAtMS) remain rejected.
			if isGenericPluginInventoryScopeKey(window.inventoryScopeKey) &&
				isGenericPluginInventoryScopeKey(observation.InventoryScopeKey) &&
				observation.ObservedAtMS > window.lastSeenAtMS {
				if err := deactivateWindowWithReason(
					ctx,
					tx,
					window,
					observation.ID,
					observation.ObservedAtMS,
					observation.CreatedAtMS,
					"scope_replaced",
					"scope_replaced",
					false,
				); err != nil {
					return logicalWindowRow{}, 0, false, err
				}
				window.inventoryScopeKey = observation.InventoryScopeKey
				window.availability = "inactive"
				window.deactivatedAtMS = sql.NullInt64{Int64: observation.ObservedAtMS, Valid: true}
				scopeReplaced = true
			} else {
				return window, 0, false, nil
			}
		} else if isGenericPluginInventoryScopeKey(window.inventoryScopeKey) {
			prevSourceObservationID, prevErr := activeActivationSourceObservationID(ctx, tx, window)
			if prevErr != nil {
				return logicalWindowRow{}, 0, false, prevErr
			}
			prevProvenance := genericObservationProvenance(prevSourceObservationID)
			nextProvenance := genericObservationProvenance(observation.SourceObservationID)
			if prevProvenance != nextProvenance {
				// Missing provenance on an incoming legacy/untagged observation is unknown,
				// never proof of replacement: keep the proven activation and cycle intact.
				if prevProvenance != "" && nextProvenance == "" {
					return window, 0, false, nil
				}
				if observation.ObservedAtMS > window.lastSeenAtMS {
					if err := deactivateWindowWithReason(
						ctx,
						tx,
						window,
						observation.ID,
						observation.ObservedAtMS,
						observation.CreatedAtMS,
						"provenance_replaced",
						"provenance_replaced",
						false,
					); err != nil {
						return logicalWindowRow{}, 0, false, err
					}
					window.availability = "inactive"
					window.deactivatedAtMS = sql.NullInt64{Int64: observation.ObservedAtMS, Valid: true}
					scopeReplaced = true
				} else {
					return window, 0, false, nil
				}
			}
		}
		if !scopeReplaced {
			if snapshot.WindowKind == "unknown" && window.windowKind != "" && window.windowKind != "unknown" {
				snapshot.WindowKind = window.windowKind
			}
			if snapshot.WindowMode == "unknown" && window.windowMode != "" && window.windowMode != "unknown" {
				snapshot.WindowMode = window.windowMode
			}
		}
		if observation.Provider == "claude" && window.lastSeenAtMS > observation.ObservedAtMS {
			return window, 0, false, nil
		}
		if !scopeReplaced {
			restoredSameTimestampRemoval, restoreErr := restoreSameTimestampRemoval(
				ctx,
				tx,
				observation,
				window,
			)
			if restoreErr != nil {
				return logicalWindowRow{}, 0, false, restoreErr
			}
			if restoredSameTimestampRemoval {
				window.availability = "active"
				window.deactivatedAtMS = sql.NullInt64{}
			}
		}
		relationshipKind, containerWindowID, relationErr := resolveWindowRelationship(ctx, tx, observation, *snapshot, &window)
		if relationErr != nil {
			return logicalWindowRow{}, 0, false, relationErr
		}
		snapshot.RelationshipKind = relationshipKind
		snapshot.ContainerWindowID = containerWindowID
		generation := window.generation
		if window.availability == "inactive" {
			generation++
		}
		lastSeenAtMS := window.lastSeenAtMS
		if observation.ObservedAtMS > lastSeenAtMS {
			lastSeenAtMS = observation.ObservedAtMS
		}
		if _, err := tx.ExecContext(ctx, `update account_quota_windows set
			window_kind = ?, window_mode = ?, model_scope_kind = ?, model_scope_key = ?,
			model_ids_json = ?, inventory_scope_key = ?, relationship_kind = ?,
			container_provider_window_id = ?, availability = 'active', generation = ?,
			absence_count = 0, last_seen_at_ms = ?, missing_since_ms = null,
			deactivated_at_ms = null, last_observation_id = ?, updated_at_ms = ?
			where id = ?`,
			snapshot.WindowKind,
			snapshot.WindowMode,
			snapshot.ModelScopeKind,
			nullString(snapshot.ModelScopeKey),
			nullString(snapshot.ModelIDsJSON),
			window.inventoryScopeKey,
			nullString(snapshot.RelationshipKind),
			nullString(snapshot.ContainerWindowID),
			generation,
			lastSeenAtMS,
			observation.ID,
			observation.CreatedAtMS,
			window.id,
		); err != nil {
			return logicalWindowRow{}, 0, false, err
		}
		window.availability = "active"
		window.windowKind = snapshot.WindowKind
		window.windowMode = snapshot.WindowMode
		window.generation = generation
		window.absenceCount = 0
		window.lastSeenAtMS = lastSeenAtMS
		window.missingSinceMS = sql.NullInt64{}
		window.deactivatedAtMS = sql.NullInt64{}
		window.relationshipKind = snapshot.RelationshipKind
		window.containerProviderWindowID = snapshot.ContainerWindowID
	}

	activationID, err := activeActivationID(ctx, tx, window.id)
	if errors.Is(err, sql.ErrNoRows) {
		result, insertErr := tx.ExecContext(ctx, `insert into account_quota_window_activations (
			window_id, generation, status, activated_at_ms, activation_accuracy,
			activate_observation_id, created_at_ms, updated_at_ms
		) values (?, ?, 'active', ?, ?, ?, ?, ?)`,
			window.id,
			window.generation,
			activationStart(*snapshot, observation.ObservedAtMS),
			activationAccuracy(*snapshot),
			observation.ID,
			observation.CreatedAtMS,
			observation.CreatedAtMS,
		)
		if insertErr != nil {
			return logicalWindowRow{}, 0, false, insertErr
		}
		activationID, insertErr = result.LastInsertId()
		if insertErr != nil {
			return logicalWindowRow{}, 0, false, insertErr
		}
	} else if err != nil {
		return logicalWindowRow{}, 0, false, err
	}
	return window, activationID, true, nil
}

func reclassifyLegacyCodexAllScope(
	ctx context.Context,
	tx *sql.Tx,
	observation model.AccountQuotaObservation,
	snapshot *model.AccountQuotaSnapshot,
) error {
	if snapshot == nil || observation.Provider != "codex" || strings.EqualFold(strings.TrimSpace(snapshot.ModelScopeKind), "all") {
		return nil
	}
	scope := codexquota.NormalizeScope(codexquota.ModelScope{
		Kind:     snapshot.ModelScopeKind,
		Key:      snapshot.ModelScopeKey,
		Models:   legacyModelIDs(snapshot.ModelIDsJSON),
		Complete: false,
	})
	scope.Complete = len(scope.Models) > 0 || codexquota.IsMainScope(scope.Kind, scope.Key)
	migrateMainScope := codexquota.IsLegacyMainAllScopeMigration(snapshot.ProviderWindowID, scope)
	deactivateLegacyScope := codexquota.IsLegacyAllScopeReplacement(snapshot.ProviderWindowID, scope)
	if !migrateMainScope && !deactivateLegacyScope {
		return nil
	}
	aliases := codexquota.ProviderWindowAliases(
		snapshot.ProviderWindowID,
		scope,
		snapshot.ProviderWindowAliases...,
	)
	if len(aliases) == 0 {
		return nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(aliases)), ",")
	args := make([]any, 0, 3+len(aliases))
	args = append(args, observation.AccountKey, observation.Provider, observation.InventoryScopeKey)
	for _, alias := range aliases {
		args = append(args, alias)
	}
	rows, err := tx.QueryContext(ctx, `select
		id, provider_window_id, window_kind, window_mode, scope_fingerprint,
		inventory_scope_key, availability, generation, absence_count,
		first_seen_at_ms, last_seen_at_ms, missing_since_ms, deactivated_at_ms,
		coalesce(relationship_kind, ''), coalesce(container_provider_window_id, '')
		from account_quota_windows
		where account_key = ? and provider = ? and inventory_scope_key = ?
			and lower(trim(model_scope_kind)) = 'all' and availability <> 'inactive'
			and lower(trim(provider_window_id)) in (`+placeholders+`)`, args...)
	if err != nil {
		return err
	}
	legacyWindows := make([]logicalWindowRow, 0)
	for rows.Next() {
		var window logicalWindowRow
		if err := rows.Scan(
			&window.id,
			&window.providerWindowID,
			&window.windowKind,
			&window.windowMode,
			&window.scopeFingerprint,
			&window.inventoryScopeKey,
			&window.availability,
			&window.generation,
			&window.absenceCount,
			&window.firstSeenAtMS,
			&window.lastSeenAtMS,
			&window.missingSinceMS,
			&window.deactivatedAtMS,
			&window.relationshipKind,
			&window.containerProviderWindowID,
		); err != nil {
			_ = rows.Close()
			return err
		}
		legacyWindows = append(legacyWindows, window)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if migrateMainScope && len(legacyWindows) > 0 {
		var targetExists int
		if err := tx.QueryRowContext(ctx, `select exists (
			select 1 from account_quota_windows
			where account_key = ? and provider = ? and provider_window_id = ?
				and scope_fingerprint = ?
		)`, observation.AccountKey, observation.Provider, snapshot.ProviderWindowID, snapshot.ScopeFingerprint).Scan(&targetExists); err != nil {
			return err
		}
		if targetExists == 0 {
			keeperIndex := 0
			for index, window := range legacyWindows {
				if strings.EqualFold(strings.TrimSpace(window.providerWindowID), strings.TrimSpace(snapshot.ProviderWindowID)) {
					keeperIndex = index
					break
				}
			}
			keeper := legacyWindows[keeperIndex]
			snapshot.ProviderWindowID = keeper.providerWindowID
			snapshot.ModelScopeKind = "all"
			snapshot.ModelScopeKey = ""
			snapshot.ModelIDsJSON = ""
			snapshot.ScopeFingerprint = keeper.scopeFingerprint
			for index, window := range legacyWindows {
				if index == keeperIndex {
					continue
				}
				if err := deactivateWindowWithReason(
					ctx,
					tx,
					window,
					observation.ID,
					observation.ObservedAtMS,
					observation.CreatedAtMS,
					"scope_reclassified",
					"scope_reclassified",
					false,
				); err != nil {
					return err
				}
			}
			return nil
		}
	}

	for _, window := range legacyWindows {
		if err := deactivateWindowWithReason(
			ctx,
			tx,
			window,
			observation.ID,
			observation.ObservedAtMS,
			observation.CreatedAtMS,
			"scope_reclassified",
			"scope_reclassified",
			false,
		); err != nil {
			return err
		}
	}
	return nil
}

func restoreSameTimestampRemoval(
	ctx context.Context,
	tx *sql.Tx,
	observation model.AccountQuotaObservation,
	window logicalWindowRow,
) (bool, error) {
	if window.availability != "inactive" {
		return false, nil
	}

	var activationID, removalObservationID int64
	err := tx.QueryRowContext(ctx, `select activation.id, removal.id
		from account_quota_window_activations activation
		join account_quota_observations removal
			on removal.id = activation.deactivate_observation_id
		where activation.window_id = ? and activation.generation = ?
			and activation.deactivated_at_ms is not null
			and removal.account_key = ? and removal.provider = ?
			and removal.inventory_scope_key = ? and removal.observed_at_ms = ?
		limit 1`,
		window.id,
		window.generation,
		observation.AccountKey,
		observation.Provider,
		observation.InventoryScopeKey,
		observation.ObservedAtMS,
	).Scan(&activationID, &removalObservationID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	if _, err := tx.ExecContext(ctx, `update account_quota_window_activations set
		status = 'active', deactivated_at_ms = null, deactivation_reason = null,
		deactivate_observation_id = null, updated_at_ms = ? where id = ?`,
		observation.CreatedAtMS,
		activationID,
	); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `update account_quota_cycles set
		state = 'active', actual_end_ms = null, end_reason = null,
		updated_at_ms = ? where activation_id = ? and actual_end_ms is not null
			and end_reason = 'window_removed' and last_observation_id = ?`,
		observation.CreatedAtMS,
		activationID,
		removalObservationID,
	); err != nil {
		return false, err
	}
	return true, nil
}

func restoreSameTimestampDeltaRemovalsForCompleteObservation(
	ctx context.Context,
	tx *sql.Tx,
	observation model.AccountQuotaObservation,
) (bool, error) {
	if observation.InventoryMode != "complete" {
		return false, nil
	}
	rows, err := tx.QueryContext(ctx, `select
		window.id, window.provider_window_id, window.scope_fingerprint, window.inventory_scope_key,
		window.availability, window.generation, window.absence_count,
		window.first_seen_at_ms, window.last_seen_at_ms,
		window.missing_since_ms, window.deactivated_at_ms,
		coalesce(window.relationship_kind, ''), coalesce(window.container_provider_window_id, '')
		from account_quota_windows window
		join account_quota_window_activations activation
			on activation.window_id = window.id and activation.generation = window.generation
		join account_quota_observations removal
			on removal.id = activation.deactivate_observation_id
		where window.account_key = ? and window.provider = ?
			and window.inventory_scope_key = ? and window.availability = 'inactive'
			and activation.deactivated_at_ms is not null
			and removal.inventory_mode = 'delta' and removal.observed_at_ms = ?`,
		observation.AccountKey,
		observation.Provider,
		observation.InventoryScopeKey,
		observation.ObservedAtMS,
	)
	if err != nil {
		return false, err
	}
	windows := make([]logicalWindowRow, 0)
	for rows.Next() {
		var window logicalWindowRow
		if err := rows.Scan(
			&window.id,
			&window.providerWindowID,
			&window.scopeFingerprint,
			&window.inventoryScopeKey,
			&window.availability,
			&window.generation,
			&window.absenceCount,
			&window.firstSeenAtMS,
			&window.lastSeenAtMS,
			&window.missingSinceMS,
			&window.deactivatedAtMS,
			&window.relationshipKind,
			&window.containerProviderWindowID,
		); err != nil {
			_ = rows.Close()
			return false, err
		}
		windows = append(windows, window)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return false, err
	}
	if err := rows.Close(); err != nil {
		return false, err
	}

	restoredAny := false
	for _, window := range windows {
		restored, err := restoreSameTimestampRemoval(ctx, tx, observation, window)
		if err != nil {
			return false, err
		}
		if !restored {
			continue
		}
		availability := "active"
		if window.missingSinceMS.Valid {
			availability = "pending_absent"
		}
		absenceCount := window.absenceCount - 1
		if absenceCount < 0 {
			absenceCount = 0
		}
		if _, err := tx.ExecContext(ctx, `update account_quota_windows set
			availability = ?, absence_count = ?, deactivated_at_ms = null,
			last_observation_id = ?, updated_at_ms = ? where id = ?`,
			availability,
			absenceCount,
			observation.ID,
			observation.CreatedAtMS,
			window.id,
		); err != nil {
			return false, err
		}
		restoredAny = true
	}
	return restoredAny, nil
}

func restoreCodexRelationships(
	ctx context.Context,
	tx *sql.Tx,
	observation model.AccountQuotaObservation,
) error {
	if observation.Provider != "codex" {
		return nil
	}
	type relationshipWindow struct {
		id               int64
		providerWindowID string
		scopeFingerprint string
		availability     string
		relationshipKind string
		containerID      string
	}
	rows, err := tx.QueryContext(ctx, `select
		id, provider_window_id, scope_fingerprint, availability,
		coalesce(relationship_kind, ''), coalesce(container_provider_window_id, '')
		from account_quota_windows
		where account_key = ? and provider = ? and inventory_scope_key = ?
			and availability <> 'inactive'`,
		observation.AccountKey,
		observation.Provider,
		observation.InventoryScopeKey,
	)
	if err != nil {
		return err
	}
	windows := make([]relationshipWindow, 0)
	for rows.Next() {
		var window relationshipWindow
		if err := rows.Scan(
			&window.id,
			&window.providerWindowID,
			&window.scopeFingerprint,
			&window.availability,
			&window.relationshipKind,
			&window.containerID,
		); err != nil {
			_ = rows.Close()
			return err
		}
		windows = append(windows, window)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	type containers struct {
		weekly  string
		monthly string
	}
	containersByFamily := make(map[string]containers)
	for _, window := range windows {
		if window.availability != "active" {
			continue
		}
		family, role, ok := codexWindowFamilyRole(window.providerWindowID)
		if !ok || (role != "weekly" && role != "monthly") {
			continue
		}
		key := window.scopeFingerprint + "\x00" + family
		item := containersByFamily[key]
		if role == "weekly" {
			item.weekly = window.providerWindowID
		} else {
			item.monthly = window.providerWindowID
		}
		containersByFamily[key] = item
	}
	for _, window := range windows {
		if strings.TrimSpace(window.relationshipKind) != "" || strings.TrimSpace(window.containerID) != "" {
			continue
		}
		family, role, ok := codexWindowFamilyRole(window.providerWindowID)
		if !ok || role != "five-hour" {
			continue
		}
		container := containersByFamily[window.scopeFingerprint+"\x00"+family]
		containerID := container.weekly
		if containerID == "" {
			containerID = container.monthly
		}
		if containerID == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `update account_quota_windows set
			relationship_kind = 'concurrent_subwindow', container_provider_window_id = ?,
			updated_at_ms = ? where id = ?`,
			containerID,
			observation.CreatedAtMS,
			window.id,
		); err != nil {
			return err
		}
	}
	return nil
}

func resolveWindowRelationship(
	ctx context.Context,
	tx *sql.Tx,
	observation model.AccountQuotaObservation,
	snapshot model.AccountQuotaSnapshot,
	existing *logicalWindowRow,
) (string, string, error) {
	relationshipKind := strings.TrimSpace(snapshot.RelationshipKind)
	containerWindowID := strings.TrimSpace(snapshot.ContainerWindowID)
	if observation.InventoryMode != "complete" && existing != nil {
		if relationshipKind == "" {
			relationshipKind = existing.relationshipKind
		}
		if containerWindowID == "" {
			containerWindowID = existing.containerProviderWindowID
		}
	}
	if observation.InventoryMode == "complete" && existing != nil &&
		relationshipKind == "" && containerWindowID == "" &&
		existing.relationshipKind != "" && existing.containerProviderWindowID != "" {
		// A complete inventory omission only moves the container into
		// pending_absent on its first occurrence. Preserve the established
		// relationship until the second omission confirms that the container is
		// actually inactive.
		relationshipKind = existing.relationshipKind
		containerWindowID = existing.containerProviderWindowID
	}
	if observation.InventoryMode == "complete" || relationshipKind != "" || containerWindowID != "" {
		return relationshipKind, containerWindowID, nil
	}
	if snapshot.Provider != "codex" {
		return "", "", nil
	}
	family, role, ok := codexWindowFamilyRole(snapshot.ProviderWindowID)
	if !ok || role != "five-hour" {
		return "", "", nil
	}
	rows, err := tx.QueryContext(ctx, `select provider_window_id
		from account_quota_windows
		where account_key = ? and provider = ?
			and scope_fingerprint = ? and inventory_scope_key = ? and availability = 'active'
		order by updated_at_ms desc, id desc`,
		snapshot.AccountKey,
		snapshot.Provider,
		snapshot.ScopeFingerprint,
		observation.InventoryScopeKey,
	)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = rows.Close() }()
	weeklyID := ""
	monthlyID := ""
	for rows.Next() {
		var candidateID string
		if err := rows.Scan(&candidateID); err != nil {
			return "", "", err
		}
		candidateFamily, candidateRole, ok := codexWindowFamilyRole(candidateID)
		if !ok || candidateFamily != family {
			continue
		}
		switch candidateRole {
		case "weekly":
			if weeklyID == "" {
				weeklyID = candidateID
			}
		case "monthly":
			if monthlyID == "" {
				monthlyID = candidateID
			}
		}
	}
	if err := rows.Err(); err != nil {
		return "", "", err
	}
	containerID := weeklyID
	if containerID == "" {
		containerID = monthlyID
	}
	if containerID == "" {
		return "", "", nil
	}
	return "concurrent_subwindow", containerID, nil
}

func latestAppliedObservationTime(
	ctx context.Context,
	tx *sql.Tx,
	accountKey, provider, inventoryScopeKey string,
) (int64, error) {
	var latest int64
	err := tx.QueryRowContext(ctx, `select coalesce(max(observed_at_ms), 0)
		from account_quota_observations
		where account_key = ? and provider = ? and inventory_scope_key = ? and lifecycle_applied = 1`,
		accountKey, provider, inventoryScopeKey,
	).Scan(&latest)
	return latest, err
}

func previousDeactivatedAtMS(ctx context.Context, tx *sql.Tx, windowID int64) (int64, bool, error) {
	var deactivated sql.NullInt64
	err := tx.QueryRowContext(ctx, `select max(deactivated_at_ms)
		from account_quota_window_activations
		where window_id = ? and deactivated_at_ms is not null`, windowID).Scan(&deactivated)
	if err != nil {
		return 0, false, err
	}
	return deactivated.Int64, deactivated.Valid, nil
}

func boundaryBelongsToClosedResetPredecessor(prev model.AccountQuotaCycle, snapshot model.AccountQuotaSnapshot) bool {
	if !isEarlyQuotaReset(prev) {
		return false
	}
	if snapshot.Source == "response_header" && prev.ActualEndMS != nil && snapshot.CycleStartMS != nil &&
		*snapshot.CycleStartMS >= *prev.ActualEndMS && snapshot.ObservedAtMS >= *prev.ActualEndMS {
		return false
	}
	if cycleMatchesSnapshot(prev, snapshot) || SameProviderCycleKey(prev.ProviderCycleKey, providerCycleKey(snapshot)) {
		return true
	}
	return prev.ScheduledEndMS != nil && snapshot.CycleEndMS != nil &&
		*snapshot.CycleEndMS <= *prev.ScheduledEndMS+quotaBoundaryJitterMS
}

func reconcileHistoricalCodexResponseHeader(
	ctx context.Context,
	tx *sql.Tx,
	observationID int64,
	observation model.AccountQuotaObservation,
	snapshot *model.AccountQuotaSnapshot,
) (logicalWindowID, activationID, cycleID int64, createdCycle bool, err error) {
	if observation.Provider != "codex" || observation.Source != "response_header" ||
		snapshot.Provider != "codex" || snapshot.Source != "response_header" ||
		!isConfirmedLifecycleBoundary(*snapshot) {
		return 0, 0, 0, false, nil
	}

	window, err := findLogicalWindow(
		ctx,
		tx,
		observation.AccountKey,
		observation.Provider,
		snapshot.ProviderWindowID,
		snapshot.ScopeFingerprint,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, 0, false, nil
	}
	if err != nil {
		return 0, 0, 0, false, err
	}
	if window.inventoryScopeKey != observation.InventoryScopeKey || window.availability == "inactive" {
		return 0, 0, 0, false, nil
	}

	activationID, err = activeActivationID(ctx, tx, window.id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, 0, false, nil
	}
	if err != nil {
		return 0, 0, 0, false, err
	}
	prevDeactivatedMS, hasPrevDeactivated, err := previousDeactivatedAtMS(ctx, tx, window.id)
	if err != nil {
		return 0, 0, 0, false, err
	}
	if hasPrevDeactivated && snapshot.ObservedAtMS <= prevDeactivatedMS {
		return 0, 0, 0, false, nil
	}

	active, err := activeCycle(ctx, tx, activationID)
	if errors.Is(err, sql.ErrNoRows) {
		if !cycleBoundaryCoversObservation(*snapshot) {
			return 0, 0, 0, false, nil
		}
		latestObservedAtMS, latestErr := latestAppliedObservationTime(
			ctx, tx, observation.AccountKey, observation.Provider, observation.InventoryScopeKey,
		)
		if latestErr != nil {
			return 0, 0, 0, false, latestErr
		}
		if latestObservedAtMS > 0 && *snapshot.CycleEndMS <= latestObservedAtMS {
			return 0, 0, 0, false, nil
		}
		prev, prevErr := closedPredecessorForWrite(ctx, tx, activationID, math.MaxInt64)
		if prevErr != nil {
			return 0, 0, 0, false, prevErr
		}
		if prev != nil {
			if prev.EndReason == "mode_changed" {
				return 0, 0, 0, false, nil
			}
			if prev.ActualEndMS != nil {
				if *snapshot.CycleEndMS <= *prev.ActualEndMS {
					return 0, 0, 0, false, nil
				}
				if isEarlyQuotaReset(*prev) {
					if boundaryBelongsToClosedResetPredecessor(*prev, *snapshot) {
						return 0, 0, 0, false, nil
					}
				} else if snapshot.ObservedAtMS < *prev.ActualEndMS {
					return 0, 0, 0, false, nil
				}
			}
		}
		id, startErr := startCycleAfterIdle(ctx, tx, activationID, observationID, snapshot)
		if startErr != nil || id == 0 {
			return 0, 0, 0, false, startErr
		}
		return window.id, activationID, id, true, nil
	}
	if err != nil {
		return 0, 0, 0, false, err
	}
	if snapshot.WindowMode == "fixed" && cycleBoundaryCoversObservation(*snapshot) {
		legacyProvisional, provErr := cycleHasOnlyProvisionalZeroBoundaries(ctx, tx, active, true)
		if provErr != nil {
			return 0, 0, 0, false, provErr
		}
		if legacyProvisional && active.ScheduledEndMS != nil {
			if *snapshot.CycleEndMS-*active.ScheduledEndMS > quotaBoundaryJitterMS {
				latestObservedAtMS, latestErr := latestAppliedObservationTime(
					ctx, tx, observation.AccountKey, observation.Provider, observation.InventoryScopeKey,
				)
				if latestErr != nil {
					return 0, 0, 0, false, latestErr
				}
				if latestObservedAtMS == 0 || *snapshot.CycleEndMS > latestObservedAtMS {
					repaired, repairErr := repairProvisionalCycle(ctx, tx, active, observationID, *snapshot)
					if repairErr != nil {
						return 0, 0, 0, false, repairErr
					}
					if repaired {
						return window.id, activationID, active.ID, true, nil
					}
				}
				return 0, 0, 0, false, nil
			}
			if cycleMatchesSnapshot(active, *snapshot) {
				latestObservedAtMS, latestErr := latestAppliedObservationTime(
					ctx, tx, observation.AccountKey, observation.Provider, observation.InventoryScopeKey,
				)
				if latestErr != nil {
					return 0, 0, 0, false, latestErr
				}
				if latestObservedAtMS > 0 && *snapshot.CycleEndMS <= latestObservedAtMS {
					return 0, 0, 0, false, nil
				}
				prev, prevErr := closedPredecessorForWrite(ctx, tx, activationID, active.ActualStartMS)
				if prevErr != nil {
					return 0, 0, 0, false, prevErr
				}
				if prev != nil && prev.ActualEndMS != nil && snapshot.ObservedAtMS < *prev.ActualEndMS {
					return 0, 0, 0, false, nil
				}
				actualStartMS := active.ActualStartMS
				if cycleBoundaryCanReplaceActive(active, *snapshot) {
					actualStartMS = correctedActiveCycleActualStart(active, *snapshot)
					if canPullCodexFiveHourActualStart(prev, *snapshot) && snapshot.ObservedAtMS < actualStartMS {
						actualStartMS = snapshot.ObservedAtMS
					}
					if _, err := tx.ExecContext(ctx, `update account_quota_cycles set
						scheduled_start_ms = ?, scheduled_end_ms = ?, actual_start_ms = ?,
						duration_seconds = ?, boundary_accuracy = ?, updated_at_ms = ?
						where id = ?`,
						snapshot.CycleStartMS,
						snapshot.CycleEndMS,
						actualStartMS,
						snapshot.DurationSeconds,
						snapshot.BoundaryAccuracy,
						snapshot.CreatedAtMS,
						active.ID,
					); err != nil {
						return 0, 0, 0, false, err
					}
				} else {
					if canPullCodexFiveHourActualStart(prev, *snapshot) && snapshot.ObservedAtMS < actualStartMS {
						actualStartMS = snapshot.ObservedAtMS
					}
					applyActiveCycleBoundary(snapshot, active)
					if actualStartMS < active.ActualStartMS {
						if _, err := tx.ExecContext(ctx, `update account_quota_cycles set
							actual_start_ms = ?, updated_at_ms = ?
							where id = ? and actual_start_ms > ?`,
							actualStartMS,
							snapshot.CreatedAtMS,
							active.ID,
							actualStartMS,
						); err != nil {
							return 0, 0, 0, false, err
						}
					}
				}
				return window.id, activationID, active.ID, true, nil
			}
		}
	}
	if snapshot.WindowMode != "fixed" || snapshot.DurationSeconds == nil ||
		*snapshot.DurationSeconds != 5*60*60 ||
		active.ScheduledStartMS == nil || active.ScheduledEndMS == nil ||
		active.DurationSeconds == nil || *active.DurationSeconds != 5*60*60 ||
		!cycleMatchesSnapshot(active, *snapshot) ||
		snapshot.ObservedAtMS >= active.ActualStartMS ||
		snapshot.ObservedAtMS >= *active.ScheduledStartMS {
		return 0, 0, 0, false, nil
	}

	prev, err := closedPredecessorForWrite(ctx, tx, activationID, active.ActualStartMS)
	if err != nil {
		return 0, 0, 0, false, err
	}
	if prev != nil && (prev.EndReason == "mode_changed" || prev.ActualEndMS == nil || snapshot.ObservedAtMS < *prev.ActualEndMS) {
		return 0, 0, 0, false, nil
	}

	_, err = tx.ExecContext(ctx, `update account_quota_cycles
		set actual_start_ms = ?, updated_at_ms = ?
		where id = ? and actual_start_ms > ?`,
		snapshot.ObservedAtMS,
		snapshot.CreatedAtMS,
		active.ID,
		snapshot.ObservedAtMS,
	)
	return 0, 0, 0, false, err
}

func reconcileCycle(
	ctx context.Context,
	tx *sql.Tx,
	activationID int64,
	observationID int64,
	snapshot *model.AccountQuotaSnapshot,
) (cycleID, closedCycleID int64, closedEarly bool, err error) {
	active, activeErr := activeCycle(ctx, tx, activationID)
	if activeErr != nil && !errors.Is(activeErr, sql.ErrNoRows) {
		return 0, 0, false, activeErr
	}
	if snapshot.WindowMode != "fixed" && snapshot.WindowMode != "calendar" {
		if (snapshot.WindowMode == "rolling" || snapshot.WindowMode == "non_window") && activeErr == nil {
			endMS := snapshot.ObservedAtMS
			if endMS < active.ActualStartMS {
				endMS = active.ActualStartMS
			}
			if _, err := tx.ExecContext(ctx, `update account_quota_cycles set
				state = 'closed', actual_end_ms = ?, end_reason = 'mode_changed',
				last_observation_id = ?, updated_at_ms = ? where id = ?`,
				endMS, observationID, snapshot.CreatedAtMS, active.ID); err != nil {
				return 0, 0, false, err
			}
			return 0, active.ID, false, nil
		}
		return 0, 0, false, nil
	}
	if snapshot.CycleStartMS == nil || snapshot.CycleEndMS == nil || snapshot.DurationSeconds == nil {
		if activeErr != nil {
			return 0, 0, false, nil
		}
		applyActiveCycleBoundary(snapshot, active)
		if _, err := tx.ExecContext(ctx, `update account_quota_cycles set
			last_observation_id = ?, updated_at_ms = ? where id = ?`,
			observationID, snapshot.CreatedAtMS, active.ID); err != nil {
			return 0, 0, false, err
		}
		return active.ID, 0, false, nil
	}
	if snapshot.Provider == "antigravity" && isReliableLifecycleBoundary(*snapshot) &&
		*snapshot.CycleStartMS-snapshot.ObservedAtMS > projectionRoundingJitterMS && !isProvisionalZeroBoundary(*snapshot) {
		// Future geometry cannot repair, replace or close a current cycle.
		return 0, 0, false, nil
	}
	provisional := isProvisionalZeroBoundary(*snapshot)
	if activeErr == nil && isReliableLifecycleBoundary(*snapshot) && active.ScheduledEndMS != nil {
		var strictScheduledRollover, nearScheduledRollover bool
		if provisional {
			// Require both the observation time and the candidate start to be at or
			// past the active scheduled end so slow host clock skew cannot close an
			// unexpired cycle early and negative-jitter provisional samples keep
			// their existing no-rollover contract.
			strictScheduledRollover = snapshot.ObservedAtMS >= *active.ScheduledEndMS &&
				*snapshot.CycleStartMS >= *active.ScheduledEndMS
		} else {
			strictScheduledRollover = *snapshot.CycleStartMS >= *active.ScheduledEndMS
			nearScheduledRollover = cycleBoundaryIsNearScheduledRollover(active, *snapshot)
		}
		if strictScheduledRollover || nearScheduledRollover {
			actualEndMS := *active.ScheduledEndMS
			if actualEndMS < active.ActualStartMS {
				actualEndMS = active.ActualStartMS
			}
			if err := closeQuotaCycle(ctx, tx, active.ID, observationID, actualEndMS, snapshot.CreatedAtMS, "scheduled"); err != nil {
				return 0, 0, false, err
			}
			if provisional {
				snapshot.BoundaryAccuracy = "unknown"
				return 0, active.ID, false, nil
			}
			var id int64
			if nearScheduledRollover {
				id, err = restoreOrInsertCycleAt(ctx, tx, activationID, observationID, &actualEndMS, snapshot)
			} else if startsWithCodexFiveHourCall(*snapshot) && snapshot.ObservedAtMS >= actualEndMS {
				id, err = restoreOrInsertCycleAt(ctx, tx, activationID, observationID, &snapshot.ObservedAtMS, snapshot)
			} else {
				id, err = restoreOrInsertCycle(ctx, tx, activationID, observationID, snapshot)
			}
			return id, active.ID, false, err
		}
	}
	if provisional {
		// A passive zero counter can close an old cycle but cannot establish
		// the next boundary. Leave its timing out of confirmed history.
		if activeErr == nil && cycleBoundaryCoversObservation(*snapshot) &&
			(active.ScheduledEndMS == nil ||
				(snapshot.ObservedAtMS < *active.ScheduledEndMS && *snapshot.CycleStartMS < *active.ScheduledEndMS)) {
			reset, priorObservedAtMS, _, err := quotaCounterResetDetected(ctx, tx, active, *snapshot)
			if err != nil {
				return 0, 0, false, err
			}
			if reset {
				sameBoundary := cycleMatchesSnapshot(active, *snapshot)
				transitionMS := confirmedResetTransitionMS(active, *snapshot, sameBoundary, priorObservedAtMS)
				if err := closeQuotaCycle(ctx, tx, active.ID, observationID, transitionMS, snapshot.CreatedAtMS, "early_reset"); err != nil {
					return 0, 0, false, err
				}
				if snapshot.Provider == "antigravity" && antigravityRefillMatches(active, *snapshot) {
					// The drop anchors the existing interval, not a sliding deadline.
					opening := *snapshot
					applyActiveCycleBoundary(&opening, active)
					key := fmt.Sprintf("%s:reset:%d%s", providerCycleKey(opening), transitionMS, anchoredZeroCycleKeySuffix)
					id, err := insertCycleWithKey(ctx, tx, activationID, observationID, transitionMS, key, opening)
					return id, active.ID, true, err
				}
				snapshot.BoundaryAccuracy = "unknown"
				return 0, active.ID, true, nil
			}
		}
		snapshot.BoundaryAccuracy = "unknown"
		return 0, 0, false, nil
	}
	if errors.Is(activeErr, sql.ErrNoRows) {
		id, restoreErr := startCycleAfterIdle(ctx, tx, activationID, observationID, snapshot)
		return id, 0, false, restoreErr
	}
	// Canonicalization below replaces stale timing geometry with the active
	// boundary, so the incoming evidence authority must be captured first:
	// geometry correction must not promote estimated or unknown evidence into
	// confirmed lifecycle authority.
	incomingBoundaryConfirmed := isConfirmedLifecycleBoundary(*snapshot)
	if incomingBoundaryConfirmed {
		stalePredecessor, staleErr := stalePredecessorBoundaryAgainstActive(ctx, tx, activationID, active, *snapshot)
		if staleErr != nil {
			return 0, 0, false, staleErr
		}
		if stalePredecessor {
			// A delayed response from a closed predecessor generation carries
			// the old cycle's deadline (whether still future or just expired)
			// and usage counter. Keep its original timing unattached before
			// any canonicalization so it cannot contaminate the active cycle's
			// counter series or trigger repeated early resets.
			return 0, 0, false, nil
		}
	}
	temporallyInvalidBoundary := cycleBoundaryIsTemporallyInvalidAgainstActive(active, *snapshot)
	if temporallyInvalidBoundary {
		// The incoming boundary is already expired while the active cycle's
		// scheduled end still covers the observation time. Sanitize the
		// evidence to the current boundary before any lifecycle transition
		// consumes it; the counter and observation time stay untouched.
		applyActiveCycleBoundary(snapshot, active)
	}
	cycleMatches := cycleMatchesSnapshot(active, *snapshot)
	// Counter-reset reconciliation splits lifecycle state, so it needs a
	// canonical boundary that is still current at the observation time to
	// carry the transition. An already expired boundary keeps its usage-drop
	// evidence but cannot drive the split on its own.
	counterResetBoundaryCurrent := cycleBoundaryCoversObservation(*snapshot)
	preserveIncomingBoundary := false
	if incomingBoundaryConfirmed && counterResetBoundaryCurrent {
		counterReset, priorObservedAtMS, sameTimestampBoundaryConflict, err := quotaCounterResetDetected(ctx, tx, active, *snapshot)
		if err != nil {
			return 0, 0, false, err
		}
		preserveIncomingBoundary = sameTimestampBoundaryConflict
		if counterReset {
			transitionMS := confirmedResetTransitionMS(active, *snapshot, cycleMatches, priorObservedAtMS)
			if err := closeQuotaCycle(ctx, tx, active.ID, observationID, transitionMS, snapshot.CreatedAtMS, "early_reset"); err != nil {
				return 0, 0, false, err
			}
			id, err := insertCounterResetCycle(ctx, tx, activationID, observationID, transitionMS, *snapshot)
			return id, active.ID, true, err
		}
	}
	legacyProvisional := false
	if !preserveIncomingBoundary && !temporallyInvalidBoundary &&
		(snapshot.Provider == "codex" || snapshot.Provider == "antigravity") && snapshot.WindowMode == "fixed" &&
		incomingBoundaryConfirmed && cycleBoundaryCoversObservation(*snapshot) {
		var provErr error
		legacyProvisional, provErr = cycleHasOnlyProvisionalZeroBoundaries(ctx, tx, active, snapshot.Provider == "codex")
		if provErr != nil {
			return 0, 0, false, provErr
		}
		shouldRepairProvisional := false
		if legacyProvisional && active.ScheduledEndMS != nil {
			if snapshot.Provider == "codex" {
				shouldRepairProvisional = *snapshot.CycleEndMS-*active.ScheduledEndMS > quotaBoundaryJitterMS
			} else {
				shouldRepairProvisional = antigravityProvisionalBoundaryAdvances(active, *snapshot)
			}
		}
		if shouldRepairProvisional {
			repaired, err := repairProvisionalCycle(ctx, tx, active, observationID, *snapshot)
			if err != nil {
				return 0, 0, false, err
			}
			if repaired {
				return active.ID, 0, false, nil
			}
			// Repair was blocked by predecessor fences; preserve the existing cycle
			// instead of letting accuracy-upgrade or expiry-refresh bypass the fence.
			applyActiveCycleBoundary(snapshot, active)
			if _, err := tx.ExecContext(ctx, `update account_quota_cycles set
				last_observation_id = ?, updated_at_ms = ? where id = ?`,
				observationID, snapshot.CreatedAtMS, active.ID); err != nil {
				return 0, 0, false, err
			}
			return active.ID, 0, false, nil
		}
	}
	refreshExpiredBoundary := cycleBoundaryShouldRefreshExpiredCurrent(active, *snapshot)
	actualStartMS := correctedActiveCycleActualStart(active, *snapshot)
	pulledFiveHourStart := false
	if legacyProvisional && startsWithCodexFiveHourCall(*snapshot) && snapshot.ObservedAtMS < actualStartMS {
		prev, prevErr := closedPredecessorForWrite(ctx, tx, activationID, active.ActualStartMS)
		if prevErr != nil {
			return 0, 0, false, prevErr
		}
		if canPullCodexFiveHourActualStart(prev, *snapshot) {
			actualStartMS = snapshot.ObservedAtMS
			pulledFiveHourStart = actualStartMS < active.ActualStartMS
		}
	}
	if cycleMatches {
		targetKey := active.ProviderCycleKey
		if incomingBoundaryConfirmed && !temporallyInvalidBoundary {
			marked := storedProviderCycleKey(targetKey, *snapshot)
			if marked == targetKey && legacyProvisional && isPassiveZeroCodexSnapshot(*snapshot) && !hasAnchoredZeroCycleKey(targetKey) {
				marked = targetKey + anchoredZeroCycleKeySuffix
			}
			if marked != targetKey {
				var keyErr error
				targetKey, keyErr = availableProviderCycleKey(ctx, tx, activationID, active.ID, observationID, marked)
				if keyErr != nil {
					return 0, 0, false, keyErr
				}
			}
		}
		preferClaudeAPI := isClaudeSharedSnapshot(*snapshot) && snapshot.Source == "api_query" &&
			isConfirmedLifecycleBoundary(*snapshot) && !temporallyInvalidBoundary &&
			boundaryAccuracyValue(snapshot.BoundaryAccuracy) >= boundaryAccuracyValue(active.BoundaryAccuracy)
		if cycleBoundaryCanReplaceActive(active, *snapshot) || refreshExpiredBoundary || preferClaudeAPI {
			if _, err := tx.ExecContext(ctx, `update account_quota_cycles set
				scheduled_start_ms = ?, scheduled_end_ms = ?, actual_start_ms = ?,
				provider_cycle_key = ?, duration_seconds = ?, boundary_accuracy = ?, last_observation_id = ?, updated_at_ms = ?
				where id = ?`,
				snapshot.CycleStartMS,
				snapshot.CycleEndMS,
				actualStartMS,
				targetKey,
				snapshot.DurationSeconds,
				snapshot.BoundaryAccuracy,
				observationID,
				snapshot.CreatedAtMS,
				active.ID,
			); err != nil {
				return 0, 0, false, err
			}
		} else {
			applyActiveCycleBoundary(snapshot, active)
			nextActualStartMS := active.ActualStartMS
			if pulledFiveHourStart {
				nextActualStartMS = actualStartMS
			}
			if _, err := tx.ExecContext(ctx, `update account_quota_cycles set
				actual_start_ms = ?, provider_cycle_key = ?, last_observation_id = ?, updated_at_ms = ? where id = ?`,
				nextActualStartMS, targetKey, observationID, snapshot.CreatedAtMS, active.ID); err != nil {
				return 0, 0, false, err
			}
		}
		return active.ID, 0, false, nil
	}
	if incomingBoundaryConfirmed &&
		(cycleBoundaryCanReplaceActive(active, *snapshot) || refreshExpiredBoundary) {
		targetKey := active.ProviderCycleKey
		if marked := storedProviderCycleKey(targetKey, *snapshot); marked != targetKey {
			var keyErr error
			targetKey, keyErr = availableProviderCycleKey(ctx, tx, activationID, active.ID, observationID, marked)
			if keyErr != nil {
				return 0, 0, false, keyErr
			}
		}
		if _, err := tx.ExecContext(ctx, `update account_quota_cycles set
			scheduled_start_ms = ?, scheduled_end_ms = ?, actual_start_ms = ?,
			provider_cycle_key = ?, duration_seconds = ?, boundary_accuracy = ?, last_observation_id = ?, updated_at_ms = ?
			where id = ?`,
			snapshot.CycleStartMS,
			snapshot.CycleEndMS,
			actualStartMS,
			targetKey,
			snapshot.DurationSeconds,
			snapshot.BoundaryAccuracy,
			observationID,
			snapshot.CreatedAtMS,
			active.ID,
		); err != nil {
			return 0, 0, false, err
		}
		return active.ID, 0, false, nil
	}

	// A boundary change before the confirmed scheduled end is not sufficient
	// evidence of a reset. Preserve the confirmed cycle until a counter reset,
	// scheduled rollover, or stronger boundary correction proves otherwise.
	if !preserveIncomingBoundary {
		applyActiveCycleBoundary(snapshot, active)
	}
	if _, err := tx.ExecContext(ctx, `update account_quota_cycles set
		last_observation_id = ?, updated_at_ms = ? where id = ?`,
		observationID, snapshot.CreatedAtMS, active.ID); err != nil {
		return 0, 0, false, err
	}
	return active.ID, 0, false, nil
}

func closeQuotaCycle(ctx context.Context, tx *sql.Tx, cycleID, observationID, endMS, updatedAtMS int64, reason string) error {
	_, err := tx.ExecContext(ctx, `update account_quota_cycles set
		state = 'closed', actual_end_ms = ?, end_reason = ?, last_observation_id = ?, updated_at_ms = ? where id = ?`,
		endMS, reason, observationID, updatedAtMS, cycleID)
	return err
}

func startsWithCodexFiveHourCall(snapshot model.AccountQuotaSnapshot) bool {
	// CPA timestamps usage at request start, before the response can report
	// when the provider opened the new five-hour window (#730).
	return snapshot.Provider == "codex" && snapshot.Source == "response_header" &&
		*snapshot.DurationSeconds == 5*60*60 && snapshot.ObservedAtMS < *snapshot.CycleStartMS
}

func canPullCodexFiveHourActualStart(prev *model.AccountQuotaCycle, snapshot model.AccountQuotaSnapshot) bool {
	if !startsWithCodexFiveHourCall(snapshot) {
		return false
	}
	if prev == nil {
		return true
	}
	return prev.EndReason != "mode_changed" && prev.ActualEndMS != nil && snapshot.ObservedAtMS >= *prev.ActualEndMS
}

func startCycleAfterIdle(ctx context.Context, tx *sql.Tx, activationID, observationID int64, snapshot *model.AccountQuotaSnapshot) (int64, error) {
	if snapshot.Provider != "antigravity" && (snapshot.Provider != "codex" || !isConfirmedLifecycleBoundary(*snapshot)) {
		return restoreOrInsertCycle(ctx, tx, activationID, observationID, snapshot)
	}
	prev, err := closedPredecessorForWrite(ctx, tx, activationID, math.MaxInt64)
	if err != nil {
		return 0, err
	}
	if snapshot.Provider == "antigravity" {
		if !isConfirmedLifecycleBoundary(*snapshot) || !cycleBoundaryCoversObservation(*snapshot) ||
			*snapshot.CycleStartMS-snapshot.ObservedAtMS > projectionRoundingJitterMS {
			return 0, nil
		}
		if prev != nil && prev.EndReason != "mode_changed" && prev.ActualEndMS != nil {
			seam := *prev.ActualEndMS
			if snapshot.ObservedAtMS < seam || *snapshot.CycleEndMS <= seam {
				return 0, nil
			}
			if isEarlyQuotaReset(*prev) && boundaryBelongsToClosedResetPredecessor(*prev, *snapshot) {
				if antigravityRefillMatches(*prev, *snapshot) {
					return resumeAntigravityIdleRefill(ctx, tx, *prev, observationID, *snapshot)
				}
				return 0, nil
			}
			if *snapshot.CycleStartMS < seam {
				if seam-*snapshot.CycleStartMS > quotaBoundaryJitterMS {
					return 0, nil
				}
				return restoreOrInsertCycleAt(ctx, tx, activationID, observationID, &seam, snapshot)
			}
		}
		return restoreOrInsertCycle(ctx, tx, activationID, observationID, snapshot)
	}
	if prev != nil {
		if !cycleBoundaryCoversObservation(*snapshot) {
			snapshot.BoundaryAccuracy = "unknown"
			return 0, nil
		}
		if !isEarlyQuotaReset(*prev) && prev.EndReason != "mode_changed" && prev.ActualEndMS != nil {
			if *snapshot.CycleEndMS <= *prev.ActualEndMS {
				snapshot.BoundaryAccuracy = "unknown"
				return 0, nil
			}
			if canPullCodexFiveHourActualStart(prev, *snapshot) {
				return restoreOrInsertCycleAt(ctx, tx, activationID, observationID, &snapshot.ObservedAtMS, snapshot)
			}
			if *snapshot.CycleStartMS < *prev.ActualEndMS {
				if *prev.ActualEndMS-*snapshot.CycleStartMS <= quotaBoundaryJitterMS {
					startMS := *prev.ActualEndMS
					return restoreOrInsertCycleAt(ctx, tx, activationID, observationID, &startMS, snapshot)
				}
				snapshot.BoundaryAccuracy = "unknown"
				return 0, nil
			}
			return restoreOrInsertCycle(ctx, tx, activationID, observationID, snapshot)
		}
	}
	if prev != nil && isEarlyQuotaReset(*prev) && prev.ActualEndMS != nil {
		if *snapshot.CycleEndMS <= *prev.ActualEndMS || boundaryBelongsToClosedResetPredecessor(*prev, *snapshot) {
			snapshot.BoundaryAccuracy = "unknown"
			return 0, nil
		}
		if canPullCodexFiveHourActualStart(prev, *snapshot) {
			return restoreOrInsertCycleAt(ctx, tx, activationID, observationID, &snapshot.ObservedAtMS, snapshot)
		}
		if *snapshot.CycleStartMS < *prev.ActualEndMS {
			startMS := *snapshot.CycleStartMS
			shrunk, err := shrinkResetPredecessor(ctx, tx, *prev, startMS, snapshot.CreatedAtMS)
			if err != nil {
				return 0, err
			}
			if !shrunk {
				if *prev.ActualEndMS-*snapshot.CycleStartMS > quotaBoundaryJitterMS ||
					snapshot.ObservedAtMS < *prev.ActualEndMS ||
					*prev.ActualEndMS >= *snapshot.CycleEndMS {
					snapshot.BoundaryAccuracy = "unknown"
					return 0, nil
				}
				// Preserve the predecessor's attached evidence without overlapping it.
				startMS = *prev.ActualEndMS
			}
			if startMS >= *snapshot.CycleEndMS {
				snapshot.BoundaryAccuracy = "unknown"
				return 0, nil
			}
			return restoreOrInsertCycleAt(ctx, tx, activationID, observationID, &startMS, snapshot)
		}
	}
	if canPullCodexFiveHourActualStart(prev, *snapshot) {
		return restoreOrInsertCycleAt(ctx, tx, activationID, observationID, &snapshot.ObservedAtMS, snapshot)
	}
	return restoreOrInsertCycle(ctx, tx, activationID, observationID, snapshot)
}

const antigravityIdleRefillCycleKeySuffix = ":idle-refill"

func antigravityRefillMatches(cycle model.AccountQuotaCycle, s model.AccountQuotaSnapshot) bool {
	return cycle.ScheduledStartMS != nil && cycle.ScheduledEndMS != nil && cycle.DurationSeconds != nil &&
		*s.DurationSeconds == *cycle.DurationSeconds && absInt64(*s.CycleStartMS-*cycle.ScheduledStartMS) <= projectionRoundingJitterMS &&
		absInt64(*s.CycleEndMS-*cycle.ScheduledEndMS) <= projectionRoundingJitterMS
}

func resumeAntigravityIdleRefill(ctx context.Context, tx *sql.Tx, prev model.AccountQuotaCycle, observationID int64, s model.AccountQuotaSnapshot) (int64, error) {
	if prev.LastObservationID == nil || prev.ActualEndMS == nil || prev.ScheduledEndMS == nil || s.ObservedAtMS >= *prev.ScheduledEndMS {
		return 0, nil
	}
	var zeroID int64
	err := tx.QueryRowContext(ctx, `select id from account_quota_snapshots
		where observation_id = ? and activation_id = ? and logical_window_id = ? and observed_at_ms = ?
			and cycle_id is null and provider = 'antigravity' and source in ('api_query', 'inspection')
			and window_mode = 'fixed' and boundary_accuracy = 'unknown'
			and coalesce(used_percent, 100-remaining_percent) = 0
			and abs(cycle_start_ms - observed_at_ms) <= ? and cycle_end_ms > observed_at_ms`,
		*prev.LastObservationID, prev.ActivationID, s.LogicalWindowID, *prev.ActualEndMS, antigravityIdleObservationJitterMS).Scan(&zeroID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	opening := s
	applyActiveCycleBoundary(&opening, prev)
	key := fmt.Sprintf("%s:reset:%d%s", providerCycleKey(opening), *prev.ActualEndMS, antigravityIdleRefillCycleKeySuffix)
	id, err := insertCycleWithKey(ctx, tx, prev.ActivationID, observationID, *prev.ActualEndMS, key, opening)
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `update account_quota_cycles set first_observation_id = ? where id = ?`, *prev.LastObservationID, id); err != nil {
		return 0, err
	}
	_, err = tx.ExecContext(ctx, `update account_quota_snapshots set cycle_id = ? where id = ?`, id, zeroID)
	return id, err
}

func closedPredecessorForWrite(ctx context.Context, tx *sql.Tx, activationID, beforeStartMS int64) (*model.AccountQuotaCycle, error) {
	prev, err := scanCycle(tx.QueryRowContext(ctx, `select
		id, activation_id, provider_cycle_key, state, scheduled_start_ms, scheduled_end_ms,
		actual_start_ms, actual_end_ms, duration_seconds, boundary_accuracy,
		coalesce(end_reason, ''), first_observation_id, last_observation_id, parent_cycle_id,
		created_at_ms, updated_at_ms
		from account_quota_cycles where activation_id = ? and actual_end_ms is not null and actual_start_ms < ?
		order by actual_end_ms desc, id desc limit 1`, activationID, beforeStartMS))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &prev, nil
}

func isEarlyQuotaReset(cycle model.AccountQuotaCycle) bool {
	return cycle.EndReason == "early_reset" || cycle.EndReason == "provider_reset"
}

func shrinkResetPredecessor(ctx context.Context, tx *sql.Tx, prev model.AccountQuotaCycle, startMS, updatedAtMS int64) (bool, error) {
	if !isEarlyQuotaReset(prev) || prev.ActualEndMS == nil || startMS >= *prev.ActualEndMS || startMS < prev.ActualStartMS {
		return false, nil
	}
	result, err := tx.ExecContext(ctx, `update account_quota_cycles set actual_end_ms = ?, updated_at_ms = ?
		where id = ? and not exists (
			select 1 from account_quota_snapshots where cycle_id = ? and observed_at_ms >= ? and observed_at_ms <= ?
		)`, startMS, updatedAtMS, prev.ID, prev.ID, startMS, *prev.ActualEndMS)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	if err != nil || count == 0 {
		return false, err
	}
	_, err = tx.ExecContext(ctx, `update account_quota_cycles set parent_cycle_id = null
		where parent_cycle_id = ? and actual_start_ms >= ?`, prev.ID, startMS)
	return err == nil, err
}

func repairProvisionalCycle(ctx context.Context, tx *sql.Tx, active model.AccountQuotaCycle, observationID int64, snapshot model.AccountQuotaSnapshot) (bool, error) {
	if (snapshot.Provider != "codex" && snapshot.Provider != "antigravity") || snapshot.WindowMode != "fixed" || !isConfirmedLifecycleBoundary(snapshot) ||
		active.ScheduledEndMS == nil || !cycleBoundaryCoversObservation(snapshot) {
		return false, nil
	}
	if snapshot.Provider == "codex" && *snapshot.CycleEndMS-*active.ScheduledEndMS <= quotaBoundaryJitterMS {
		return false, nil
	}
	if snapshot.Provider == "antigravity" && !antigravityProvisionalBoundaryAdvances(active, snapshot) {
		return false, nil
	}
	provisional, err := cycleHasOnlyProvisionalZeroBoundaries(ctx, tx, active, snapshot.Provider == "codex")
	if err != nil || !provisional {
		return false, err
	}
	prev, err := closedPredecessorForWrite(ctx, tx, active.ActivationID, active.ActualStartMS)
	if err != nil {
		return false, err
	}
	startMS := *snapshot.CycleStartMS
	if canPullCodexFiveHourActualStart(prev, snapshot) {
		startMS = snapshot.ObservedAtMS
	}
	if prev != nil && prev.ActualEndMS != nil && startMS < *prev.ActualEndMS {
		if isEarlyQuotaReset(*prev) {
			shrunk, err := shrinkResetPredecessor(ctx, tx, *prev, startMS, snapshot.CreatedAtMS)
			if err != nil || !shrunk {
				return false, err
			}
		} else if prev.EndReason != "mode_changed" && *prev.ActualEndMS-startMS <= quotaBoundaryJitterMS && *snapshot.CycleEndMS > *prev.ActualEndMS {
			startMS = *prev.ActualEndMS
		} else if prev.EndReason != "mode_changed" {
			return false, nil
		}
	}
	if _, err := tx.ExecContext(ctx, `update account_quota_snapshots set cycle_id = null, boundary_accuracy = 'unknown'
		where cycle_id = ?`, active.ID); err != nil {
		return false, err
	}
	cycleKey, err := availableProviderCycleKey(ctx, tx, active.ActivationID, active.ID, observationID, storedProviderCycleKey(providerCycleKey(snapshot), snapshot))
	if err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `update account_quota_cycles set scheduled_start_ms = ?, scheduled_end_ms = ?,
		actual_start_ms = ?, provider_cycle_key = ?, duration_seconds = ?, boundary_accuracy = ?,
		first_observation_id = ?, last_observation_id = ?, updated_at_ms = ?, parent_cycle_id = null where id = ?`,
		snapshot.CycleStartMS, snapshot.CycleEndMS, startMS, cycleKey, snapshot.DurationSeconds,
		snapshot.BoundaryAccuracy, observationID, observationID, snapshot.CreatedAtMS, active.ID); err != nil {
		return false, err
	}
	// Keep valid historical links. The enclosing observation write will
	// resolve parent links again for all active children.
	_, err = tx.ExecContext(ctx, `update account_quota_cycles set parent_cycle_id = null
		where parent_cycle_id = ? and (actual_start_ms < ? or actual_start_ms >= ?)`,
		active.ID, startMS, *snapshot.CycleEndMS)
	return err == nil, err
}

func antigravityProvisionalBoundaryAdvances(active model.AccountQuotaCycle, snapshot model.AccountQuotaSnapshot) bool {
	return active.DurationSeconds != nil && *active.DurationSeconds == *snapshot.DurationSeconds &&
		*snapshot.CycleStartMS-snapshot.ObservedAtMS <= projectionRoundingJitterMS &&
		active.ScheduledStartMS != nil && *snapshot.CycleStartMS-*active.ScheduledStartMS > projectionRoundingJitterMS &&
		active.ScheduledEndMS != nil && *snapshot.CycleEndMS-*active.ScheduledEndMS == *snapshot.CycleStartMS-*active.ScheduledStartMS &&
		boundaryAccuracyValue(snapshot.BoundaryAccuracy) >= boundaryAccuracyValue(active.BoundaryAccuracy)
}

func isClaudeSharedSnapshot(snapshot model.AccountQuotaSnapshot) bool {
	return snapshot.Provider == "claude" && snapshot.ModelScopeKind == "all" &&
		(snapshot.ProviderWindowID == "five-hour" || snapshot.ProviderWindowID == "seven-day")
}

func preservesOriginalSnapshotTiming(snapshot model.AccountQuotaSnapshot) bool {
	return snapshot.Provider == "claude" || snapshot.Provider == "antigravity"
}

func isConfirmedLifecycleBoundary(snapshot model.AccountQuotaSnapshot) bool {
	return isReliableLifecycleBoundary(snapshot) && !isProvisionalZeroBoundary(snapshot)
}

func isReliableLifecycleBoundary(snapshot model.AccountQuotaSnapshot) bool {
	return (snapshot.Source == "response_header" || snapshot.Source == "api_query" || snapshot.Source == "inspection") &&
		(snapshot.WindowMode == "fixed" || snapshot.WindowMode == "calendar") &&
		(snapshot.BoundaryAccuracy == "exact" || snapshot.BoundaryAccuracy == "derived") &&
		snapshot.CycleStartMS != nil && snapshot.CycleEndMS != nil && snapshot.DurationSeconds != nil
}

func isProvisionalZeroBoundary(snapshot model.AccountQuotaSnapshot) bool {
	if !isPassiveZeroBoundarySnapshot(snapshot) || !isReliableLifecycleBoundary(snapshot) {
		return false
	}
	if snapshot.Provider == "antigravity" {
		return absInt64(*snapshot.CycleStartMS-snapshot.ObservedAtMS) <= antigravityIdleObservationJitterMS &&
			*snapshot.CycleEndMS > snapshot.ObservedAtMS && *snapshot.DurationSeconds > 0
	}
	if snapshot.Provider == "codex" && snapshot.ResetAfterSeconds != nil && *snapshot.ResetAfterSeconds > 0 {
		// Provider-relative time wins over the fallback even when host clock
		// skew makes an anchored start appear to be in the future.
		return *snapshot.DurationSeconds-*snapshot.ResetAfterSeconds <= quotaProvisionalStartJitterMS/1000
	}
	return *snapshot.CycleStartMS >= snapshot.ObservedAtMS-quotaProvisionalStartJitterMS
}

func isPassiveZeroBoundarySnapshot(snapshot model.AccountQuotaSnapshot) bool {
	if (snapshot.Source != "api_query" && snapshot.Source != "inspection") || snapshot.WindowMode != "fixed" {
		return false
	}
	switch snapshot.Provider {
	case "codex":
		return snapshot.UsedPercent != nil && *snapshot.UsedPercent == 0
	case "antigravity":
		return (snapshot.UsedPercent != nil && *snapshot.UsedPercent == 0) ||
			(snapshot.UsedPercent == nil && snapshot.RemainingPercent != nil && *snapshot.RemainingPercent == 100)
	default:
		return false
	}
}

func isPassiveZeroCodexSnapshot(snapshot model.AccountQuotaSnapshot) bool {
	return snapshot.Provider == "codex" && isPassiveZeroBoundarySnapshot(snapshot)
}

func markUnattachedProvisionalBoundary(snapshot *model.AccountQuotaSnapshot) {
	if isProvisionalZeroBoundary(*snapshot) {
		snapshot.BoundaryAccuracy = "unknown"
	}
}

func providerResetStartIsDerivedOnly(provider string) bool {
	normalized := strings.ToLower(strings.TrimSpace(provider))
	return normalized == "claude" || normalized == "antigravity"
}

func confirmedResetTransitionMS(
	cycle model.AccountQuotaCycle,
	snapshot model.AccountQuotaSnapshot,
	sameBoundary bool,
	priorObservedAtMS int64,
) int64 {
	transitionMS := *snapshot.CycleStartMS
	if sameBoundary ||
		providerResetStartIsDerivedOnly(snapshot.Provider) ||
		(priorObservedAtMS > 0 && transitionMS <= priorObservedAtMS) {
		transitionMS = snapshot.ObservedAtMS
	}
	if transitionMS > snapshot.ObservedAtMS {
		transitionMS = snapshot.ObservedAtMS
	}
	if transitionMS < cycle.ActualStartMS {
		transitionMS = cycle.ActualStartMS
	}
	return transitionMS
}

func cycleBoundaryShouldUpgrade(cycle model.AccountQuotaCycle, snapshot model.AccountQuotaSnapshot) bool {
	return boundaryAccuracyValue(snapshot.BoundaryAccuracy) > boundaryAccuracyValue(cycle.BoundaryAccuracy)
}

// cycleBoundaryShouldRefreshExpiredCurrent reports whether a confirmed fresh
// boundary that still covers the observation time must replace an active cycle
// whose scheduled end has already passed. This is a temporal-validity
// correction rather than a precision upgrade: once the stored scheduled end is
// in the past it can no longer represent the current window, even when its
// accuracy rank is higher than the fresh evidence. The cycle keeps its
// identity, so no rollover, reset, or additional cycle is created.
func cycleBoundaryShouldRefreshExpiredCurrent(
	cycle model.AccountQuotaCycle,
	snapshot model.AccountQuotaSnapshot,
) bool {
	if !isConfirmedLifecycleBoundary(snapshot) ||
		cycle.ScheduledEndMS == nil ||
		cycle.DurationSeconds == nil ||
		snapshot.CycleEndMS == nil ||
		snapshot.DurationSeconds == nil {
		return false
	}
	if *cycle.DurationSeconds != *snapshot.DurationSeconds {
		return false
	}
	return snapshot.ObservedAtMS >= *cycle.ScheduledEndMS &&
		*snapshot.CycleEndMS > snapshot.ObservedAtMS
}

// cycleBoundaryIsNearScheduledRollover reports whether a reliable incoming
// boundary is just before the active scheduled end because of provider timing
// jitter. The observation must already be at the old end, while the incoming
// boundary must still cover that observation, so material overlaps continue to
// use the expired-boundary refresh path.
func cycleBoundaryIsNearScheduledRollover(
	cycle model.AccountQuotaCycle,
	snapshot model.AccountQuotaSnapshot,
) bool {
	if isProvisionalZeroBoundary(snapshot) {
		return false
	}
	if cycle.ScheduledEndMS == nil ||
		cycle.DurationSeconds == nil ||
		snapshot.CycleStartMS == nil ||
		snapshot.CycleEndMS == nil ||
		snapshot.DurationSeconds == nil {
		return false
	}
	if *cycle.DurationSeconds != *snapshot.DurationSeconds ||
		*snapshot.CycleStartMS >= *cycle.ScheduledEndMS {
		return false
	}
	return *cycle.ScheduledEndMS-*snapshot.CycleStartMS <= quotaBoundaryJitterMS &&
		snapshot.ObservedAtMS >= *cycle.ScheduledEndMS &&
		*snapshot.CycleEndMS > snapshot.ObservedAtMS
}

const quotaCodexStalePollutionWindowMS = int64(30 * 60 * 1000)

// stalePredecessorBoundaryAgainstActive reports whether a confirmed Codex
// response_header boundary matches an already-closed predecessor cycle's
// scheduled end (two-sided within jitter) while the active cycle has moved to
// a materially later deadline. Scoped strictly to Codex response_header so
// legitimate boundary corrections on other providers or exact API updates are
// never suppressed.
func stalePredecessorBoundaryAgainstActive(
	ctx context.Context,
	tx *sql.Tx,
	activationID int64,
	active model.AccountQuotaCycle,
	snapshot model.AccountQuotaSnapshot,
) (bool, error) {
	if snapshot.Provider != "codex" || snapshot.Source != "response_header" {
		return false, nil
	}
	if active.ScheduledEndMS == nil || active.DurationSeconds == nil ||
		snapshot.CycleStartMS == nil || snapshot.CycleEndMS == nil || snapshot.DurationSeconds == nil {
		return false, nil
	}
	if *snapshot.DurationSeconds != *active.DurationSeconds ||
		*snapshot.CycleEndMS >= *active.ScheduledEndMS-quotaBoundaryJitterMS {
		return false, nil
	}
	var matched int
	err := tx.QueryRowContext(ctx, `select 1
		from account_quota_cycles
		where activation_id = ?
			and state = 'closed'
			and end_reason != 'mode_changed'
			and actual_start_ms < ?
			and scheduled_end_ms is not null
			and duration_seconds = ?
			and scheduled_end_ms < ? - ?
			and abs(scheduled_end_ms - ?) <= ?
		order by actual_start_ms desc, id desc
		limit 1`,
		activationID,
		active.ActualStartMS,
		*snapshot.DurationSeconds,
		*active.ScheduledEndMS,
		quotaBoundaryJitterMS,
		*snapshot.CycleEndMS,
		quotaBoundaryJitterMS,
	).Scan(&matched)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return matched == 1, nil
}

// cycleBoundaryIsTemporallyInvalidAgainstActive reports whether an incoming
// boundary is already expired while the active cycle's scheduled end still
// covers the observation time. Such evidence is temporally stale: temporal
// validity outranks accuracy, so it must not move a current cycle into the
// past.
func cycleBoundaryIsTemporallyInvalidAgainstActive(
	cycle model.AccountQuotaCycle,
	snapshot model.AccountQuotaSnapshot,
) bool {
	if cycle.ScheduledEndMS == nil ||
		snapshot.CycleEndMS == nil {
		return false
	}
	return *cycle.ScheduledEndMS > snapshot.ObservedAtMS &&
		*snapshot.CycleEndMS <= snapshot.ObservedAtMS
}

// cycleBoundaryCoversObservation reports whether the snapshot's canonical
// boundary still extends beyond the observation time. Counter-reset
// reconciliation needs a boundary that is current at the observation to carry
// the transition; an expired boundary keeps its usage-drop evidence but cannot
// split lifecycle state on its own.
func cycleBoundaryCoversObservation(snapshot model.AccountQuotaSnapshot) bool {
	return snapshot.CycleEndMS != nil &&
		*snapshot.CycleEndMS > snapshot.ObservedAtMS
}

// cycleBoundaryWouldRegressExpiredActive reports whether an already expired
// incoming boundary is materially older than the active boundary. Differences
// within the provider jitter stay the same canonical boundary and may still be
// upgraded for precision; a larger backward movement would rewind a previously
// refreshed boundary into the past. The difference is computed after the
// ordering precondition, so the subtraction cannot overflow or go negative.
func cycleBoundaryWouldRegressExpiredActive(
	cycle model.AccountQuotaCycle,
	snapshot model.AccountQuotaSnapshot,
) bool {
	if cycle.ScheduledEndMS == nil ||
		snapshot.CycleEndMS == nil ||
		*snapshot.CycleEndMS > snapshot.ObservedAtMS ||
		*cycle.ScheduledEndMS <= *snapshot.CycleEndMS {
		return false
	}
	return *cycle.ScheduledEndMS-*snapshot.CycleEndMS >
		quotaBoundaryJitterMS
}

// cycleBoundaryCanReplaceActive reports whether an incoming higher-accuracy
// boundary may replace the active cycle boundary. A temporally stale incoming
// boundary never qualifies, even on a precision upgrade, and neither does an
// expired boundary that is materially older than the active one: accuracy
// alone must not rewind a known boundary into the past.
func cycleBoundaryCanReplaceActive(
	cycle model.AccountQuotaCycle,
	snapshot model.AccountQuotaSnapshot,
) bool {
	if snapshot.CycleEndMS == nil {
		return false
	}
	if cycleBoundaryIsTemporallyInvalidAgainstActive(cycle, snapshot) {
		return false
	}
	if cycleBoundaryWouldRegressExpiredActive(cycle, snapshot) {
		return false
	}
	return cycleBoundaryShouldUpgrade(cycle, snapshot)
}

// correctedActiveCycleActualStart preserves an independently established
// actual transition when the active cycle's actual start differs from its
// scheduled start. Boundary evidence updates scheduled timing and must not
// rewrite that transition.
func correctedActiveCycleActualStart(
	cycle model.AccountQuotaCycle,
	snapshot model.AccountQuotaSnapshot,
) int64 {
	if cycle.ScheduledStartMS != nil &&
		cycle.ActualStartMS != *cycle.ScheduledStartMS {
		return cycle.ActualStartMS
	}
	return *snapshot.CycleStartMS
}

func quotaCounterResetDetected(
	ctx context.Context,
	tx *sql.Tx,
	cycle model.AccountQuotaCycle,
	snapshot model.AccountQuotaSnapshot,
) (bool, int64, bool, error) {
	var current float64
	if snapshot.Provider == "antigravity" {
		var ok bool
		current, ok = projectionUsed(snapshot)
		if !ok {
			return false, 0, false, nil
		}
	} else if snapshot.UsedPercent != nil {
		current = *snapshot.UsedPercent
	} else {
		return false, 0, false, nil
	}
	if snapshot.ObservedAtMS <= cycle.ActualStartMS {
		return false, 0, false, nil
	}
	// Check both attached cycle snapshots and unattached (cycle_id IS NULL)
	// same-window snapshots at the exact same timestamp. Deterministic tie-break
	// ordering at the same millisecond is not proof of chronological order, so do
	// not manufacture or backdate a split when another counter already exists at
	// snapshot.ObservedAtMS; material same-ms conflicts suppress forecast
	// eligibility on read instead.
	const progress = `coalesce(used_percent, case when provider = 'antigravity' then 100-remaining_percent end)`
	sameTimestampRows, err := tx.QueryContext(ctx, `select `+progress+`
		from account_quota_snapshots
		where `+progress+` is not null
			and observed_at_ms = ?
			and (
				cycle_id = ?
				or (
					cycle_id is null
					and account_key = ?
					and provider = ?
					and provider_window_id = ?
					and scope_fingerprint = ?
					and not (
						provider = 'codex'
						and source = 'response_header'
						and cycle_end_ms is not null
						and duration_seconds is not null
						and ? is not null
						and ? is not null
						and duration_seconds = ?
						and cycle_end_ms < ? - ?
					)
				)
			)`,
		snapshot.ObservedAtMS,
		cycle.ID,
		snapshot.AccountKey,
		snapshot.Provider,
		snapshot.ProviderWindowID,
		snapshot.ScopeFingerprint,
		cycle.ScheduledEndMS,
		cycle.DurationSeconds,
		cycle.DurationSeconds,
		cycle.ScheduledEndMS,
		quotaBoundaryJitterMS,
	)
	if err != nil {
		return false, 0, false, err
	}
	sameTimestampExists := false
	sameTimestampBoundaryConflict := false
	for sameTimestampRows.Next() {
		var existingUsed float64
		if scanErr := sameTimestampRows.Scan(&existingUsed); scanErr != nil {
			_ = sameTimestampRows.Close()
			return false, 0, false, scanErr
		}
		sameTimestampExists = true
		if quotaLowUsageBoundaryResetForSnapshot(cycle, snapshot, existingUsed, current) {
			sameTimestampBoundaryConflict = true
		}
	}
	if rowsErr := sameTimestampRows.Err(); rowsErr != nil {
		_ = sameTimestampRows.Close()
		return false, 0, false, rowsErr
	}
	if closeErr := sameTimestampRows.Close(); closeErr != nil {
		return false, 0, false, closeErr
	}
	if sameTimestampExists {
		return false, 0, sameTimestampBoundaryConflict, nil
	}

	var previous float64
	var priorObservedAtMS int64
	err = tx.QueryRowContext(ctx, `select `+progress+`, observed_at_ms
		from account_quota_snapshots
		where cycle_id = ? and `+progress+` is not null and observed_at_ms < ?
		order by observed_at_ms desc, id desc limit 1`,
		cycle.ID,
		snapshot.ObservedAtMS,
	).Scan(&previous, &priorObservedAtMS)
	if errors.Is(err, sql.ErrNoRows) {
		return false, 0, false, nil
	}
	if err != nil {
		return false, 0, false, err
	}
	detected := quotaCounterResetValues(previous, current) ||
		quotaLowUsageBoundaryResetForSnapshot(cycle, snapshot, previous, current)
	return detected, priorObservedAtMS, false, nil
}

func quotaCounterResetValues(previous, current float64) bool {
	if previous < quotaResetMinimumPriorPercent || current >= previous {
		return false
	}
	drop := previous - current
	return current <= quotaResetNearZeroPercent ||
		(drop >= quotaResetLargeDropPercent && current <= previous/2)
}

// quotaCounterDiscontinuity reports whether an intra-cycle used_percent drop is
// large enough to indicate an unsplit reset or counter discontinuity that makes
// ratio forecasting unreliable, while tolerating small benign corrections (such
// as 40 -> 38).
func quotaCounterDiscontinuity(peak, current float64) bool {
	if current >= peak {
		return false
	}
	drop := peak - current
	return drop >= quotaForecastDiscontinuityDropPercent ||
		(peak >= quotaForecastDiscontinuityMinPeak && current <= peak/2)
}

func quotaLowUsageBoundaryResetForSnapshot(
	cycle model.AccountQuotaCycle,
	snapshot model.AccountQuotaSnapshot,
	previous, current float64,
) bool {
	return quotaLowUsageBoundaryResetValues(
		previous,
		current,
		cycle.ScheduledStartMS,
		cycle.ScheduledEndMS,
		cycle.DurationSeconds,
		cycle.BoundaryAccuracy,
		snapshot.CycleStartMS,
		snapshot.CycleEndMS,
		snapshot.DurationSeconds,
		snapshot.BoundaryAccuracy,
	)
}

func quotaLowUsageBoundaryResetValues(
	previous, current float64,
	previousStartMS, previousEndMS, previousDurationSeconds *int64,
	previousAccuracy string,
	nextStartMS, nextEndMS, nextDurationSeconds *int64,
	nextAccuracy string,
) bool {
	if previous >= quotaResetMinimumPriorPercent || previous <= current || current > quotaResetNearZeroPercent ||
		previousStartMS == nil || previousEndMS == nil || previousDurationSeconds == nil ||
		nextStartMS == nil || nextEndMS == nil || nextDurationSeconds == nil ||
		boundaryAccuracyValue(previousAccuracy) < boundaryAccuracyValue("derived") ||
		boundaryAccuracyValue(nextAccuracy) < boundaryAccuracyValue("derived") ||
		boundaryAccuracyValue(nextAccuracy) > boundaryAccuracyValue(previousAccuracy) ||
		*previousDurationSeconds != *nextDurationSeconds {
		return false
	}
	startShiftMS := *nextStartMS - *previousStartMS
	endShiftMS := *nextEndMS - *previousEndMS
	return startShiftMS > quotaBoundaryJitterMS &&
		absInt64(startShiftMS-endShiftMS) <= quotaBoundaryJitterMS &&
		*nextStartMS < *previousEndMS-quotaBoundaryJitterMS
}

func boundaryAccuracyValue(value string) int {
	switch value {
	case "exact":
		return 3
	case "derived":
		return 2
	case "estimated":
		return 1
	default:
		return 0
	}
}

func restoreOrInsertCycle(
	ctx context.Context,
	tx *sql.Tx,
	activationID, observationID int64,
	snapshot *model.AccountQuotaSnapshot,
) (int64, error) {
	return restoreOrInsertCycleAt(ctx, tx, activationID, observationID, nil, snapshot)
}

func restoreOrInsertCycleAt(
	ctx context.Context,
	tx *sql.Tx,
	activationID, observationID int64,
	actualStartMS *int64,
	snapshot *model.AccountQuotaSnapshot,
) (int64, error) {
	closed, err := matchingClosedCycle(ctx, tx, activationID, *snapshot)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	if errors.Is(err, sql.ErrNoRows) {
		if actualStartMS == nil {
			actualStartMS = snapshot.CycleStartMS
		}
		return insertCycleWithKey(
			ctx,
			tx,
			activationID,
			observationID,
			*actualStartMS,
			providerCycleKey(*snapshot),
			*snapshot,
		)
	}
	cycleKey := closed.ProviderCycleKey
	if marked := storedProviderCycleKey(cycleKey, *snapshot); marked != cycleKey {
		cycleKey, err = availableProviderCycleKey(ctx, tx, activationID, closed.ID, observationID, marked)
		if err != nil {
			return 0, err
		}
	}

	if !cycleBoundaryShouldUpgrade(closed, *snapshot) {
		applyActiveCycleBoundary(snapshot, closed)
	}
	if actualStartMS == nil {
		actualStartMS = snapshot.CycleStartMS
	}
	if _, err := tx.ExecContext(ctx, `update account_quota_cycles set
		state = 'active', scheduled_start_ms = ?, scheduled_end_ms = ?, actual_start_ms = ?,
		actual_end_ms = null, duration_seconds = ?, boundary_accuracy = ?, end_reason = null,
		provider_cycle_key = ?, last_observation_id = ?, updated_at_ms = ? where id = ?`,
		snapshot.CycleStartMS,
		snapshot.CycleEndMS,
		*actualStartMS,
		snapshot.DurationSeconds,
		snapshot.BoundaryAccuracy,
		cycleKey,
		observationID,
		snapshot.CreatedAtMS,
		closed.ID,
	); err != nil {
		return 0, err
	}
	return closed.ID, nil
}

func matchingClosedCycle(
	ctx context.Context,
	tx *sql.Tx,
	activationID int64,
	snapshot model.AccountQuotaSnapshot,
) (model.AccountQuotaCycle, error) {
	cycleKey := providerCycleKey(snapshot)
	return scanCycle(tx.QueryRowContext(ctx, `select
		id, activation_id, provider_cycle_key, state, scheduled_start_ms, scheduled_end_ms,
		actual_start_ms, actual_end_ms, duration_seconds, boundary_accuracy,
		coalesce(end_reason, ''), first_observation_id, last_observation_id, parent_cycle_id,
		created_at_ms, updated_at_ms
		from account_quota_cycles
		where activation_id = ? and actual_end_ms is not null and end_reason = 'mode_changed' and (
			provider_cycle_key in (?, ?) or provider_cycle_key like ? or (
				duration_seconds = ? and scheduled_end_ms is not null
				and abs(scheduled_end_ms - ?) <= ?
			)
		)
		order by case when provider_cycle_key in (?, ?) or provider_cycle_key like ? then 0 else 1 end,
			case boundary_accuracy when 'exact' then 0 when 'derived' then 1 else 2 end,
			actual_end_ms desc, id desc limit 1`,
		activationID,
		cycleKey,
		cycleKey+anchoredZeroCycleKeySuffix,
		cycleKey+observationCycleKeyMarker+"%",
		snapshot.DurationSeconds,
		snapshot.CycleEndMS,
		quotaBoundaryJitterMS,
		cycleKey,
		cycleKey+anchoredZeroCycleKeySuffix,
		cycleKey+observationCycleKeyMarker+"%",
	))
}

func applyActiveCycleBoundary(snapshot *model.AccountQuotaSnapshot, cycle model.AccountQuotaCycle) {
	if cycle.ScheduledStartMS != nil {
		snapshot.CycleStartMS = copyInt64(cycle.ScheduledStartMS)
	} else {
		startMS := cycle.ActualStartMS
		snapshot.CycleStartMS = &startMS
	}
	snapshot.CycleEndMS = copyInt64(cycle.ScheduledEndMS)
	snapshot.DurationSeconds = copyInt64(cycle.DurationSeconds)
	snapshot.BoundaryAccuracy = cycle.BoundaryAccuracy
}

func copyInt64(value *int64) *int64 {
	if value == nil {
		return nil
	}
	result := *value
	return &result
}

func insertCounterResetCycle(
	ctx context.Context,
	tx *sql.Tx,
	activationID, observationID, actualStartMS int64,
	snapshot model.AccountQuotaSnapshot,
) (int64, error) {
	cycleKey := fmt.Sprintf("%s:reset:%d", providerCycleKey(snapshot), actualStartMS)
	return insertCycleWithKey(ctx, tx, activationID, observationID, actualStartMS, cycleKey, snapshot)
}

func insertCycleWithKey(
	ctx context.Context,
	tx *sql.Tx,
	activationID, observationID, actualStartMS int64,
	cycleKey string,
	snapshot model.AccountQuotaSnapshot,
) (int64, error) {
	cycleKey, err := availableProviderCycleKey(ctx, tx, activationID, 0, observationID, storedProviderCycleKey(cycleKey, snapshot))
	if err != nil {
		return 0, err
	}
	result, err := tx.ExecContext(ctx, `insert into account_quota_cycles (
		activation_id, provider_cycle_key, state, scheduled_start_ms, scheduled_end_ms,
		actual_start_ms, duration_seconds, boundary_accuracy, first_observation_id,
		last_observation_id, created_at_ms, updated_at_ms
	) values (?, ?, 'active', ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		activationID,
		cycleKey,
		snapshot.CycleStartMS,
		snapshot.CycleEndMS,
		actualStartMS,
		snapshot.DurationSeconds,
		snapshot.BoundaryAccuracy,
		observationID,
		observationID,
		snapshot.CreatedAtMS,
		snapshot.CreatedAtMS,
	)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

func reconcileAbsentWindows(
	ctx context.Context,
	tx *sql.Tx,
	observationID int64,
	observation model.AccountQuotaObservation,
	reported map[string]struct{},
	removed []model.AccountQuotaWindowRemoval,
) error {
	for _, item := range removed {
		window, err := findLogicalWindow(ctx, tx, observation.AccountKey, observation.Provider, item.ProviderWindowID, item.ScopeFingerprint)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if window.inventoryScopeKey != observation.InventoryScopeKey {
			continue
		}
		if window.availability == "inactive" {
			continue
		}
		if err := deactivateWindow(ctx, tx, window, observationID, observation.ObservedAtMS, observation.CreatedAtMS); err != nil {
			return err
		}
	}
	if observation.InventoryMode != "complete" {
		return nil
	}
	rows, err := tx.QueryContext(ctx, `select
		id, provider_window_id, scope_fingerprint, inventory_scope_key,
		availability, generation, absence_count, first_seen_at_ms, last_seen_at_ms,
		missing_since_ms, deactivated_at_ms,
		coalesce(relationship_kind, ''), coalesce(container_provider_window_id, '')
		from account_quota_windows
		where account_key = ? and provider = ? and inventory_scope_key = ? and availability <> 'inactive'`,
		observation.AccountKey, observation.Provider, observation.InventoryScopeKey)
	if err != nil {
		return err
	}
	windows := make([]logicalWindowRow, 0)
	for rows.Next() {
		var window logicalWindowRow
		if err := rows.Scan(
			&window.id, &window.providerWindowID, &window.scopeFingerprint,
			&window.inventoryScopeKey, &window.availability, &window.generation,
			&window.absenceCount, &window.firstSeenAtMS, &window.lastSeenAtMS,
			&window.missingSinceMS, &window.deactivatedAtMS,
			&window.relationshipKind, &window.containerProviderWindowID,
		); err != nil {
			_ = rows.Close()
			return err
		}
		windows = append(windows, window)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, window := range windows {
		if observation.Provider == "claude" && window.lastSeenAtMS > observation.ObservedAtMS {
			continue
		}
		if _, ok := reported[windowIdentity(window.providerWindowID, window.scopeFingerprint)]; ok {
			continue
		}
		if window.availability == "pending_absent" && window.absenceCount >= 1 {
			if window.missingSinceMS.Valid && observation.ObservedAtMS <= window.missingSinceMS.Int64 {
				continue
			}
			if err := deactivateWindow(ctx, tx, window, observationID, observation.ObservedAtMS, observation.CreatedAtMS); err != nil {
				return err
			}
			continue
		}
		if _, err := tx.ExecContext(ctx, `update account_quota_windows set
			availability = 'pending_absent', absence_count = absence_count + 1,
			missing_since_ms = coalesce(missing_since_ms, ?), last_observation_id = ?, updated_at_ms = ?
			where id = ?`, observation.ObservedAtMS, observationID, observation.CreatedAtMS, window.id); err != nil {
			return err
		}
	}
	return nil
}

func deactivateWindow(
	ctx context.Context,
	tx *sql.Tx,
	window logicalWindowRow,
	observationID, observedAtMS, updatedAtMS int64,
) error {
	return deactivateWindowWithReason(
		ctx,
		tx,
		window,
		observationID,
		observedAtMS,
		updatedAtMS,
		"provider_removed",
		"window_removed",
		true,
	)
}

func deactivateWindowWithReason(
	ctx context.Context,
	tx *sql.Tx,
	window logicalWindowRow,
	observationID, observedAtMS, updatedAtMS int64,
	activationReason, cycleReason string,
	preferMissingSince bool,
) error {
	transitionMS := observedAtMS
	if preferMissingSince && window.missingSinceMS.Valid {
		transitionMS = window.missingSinceMS.Int64
	}
	if _, err := tx.ExecContext(ctx, `update account_quota_windows set
		availability = 'inactive', deactivated_at_ms = ?, absence_count = absence_count + 1,
		last_observation_id = ?, updated_at_ms = ? where id = ?`,
		transitionMS, observationID, updatedAtMS, window.id); err != nil {
		return err
	}
	activationID, err := activeActivationID(ctx, tx, window.id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `update account_quota_window_activations set
		status = 'inactive', deactivated_at_ms = ?, deactivation_reason = ?,
		deactivate_observation_id = ?, updated_at_ms = ? where id = ?`,
		transitionMS, activationReason, observationID, updatedAtMS, activationID); err != nil {
		return err
	}
	active, err := activeCycle(ctx, tx, activationID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	endMS := transitionMS
	if endMS < active.ActualStartMS {
		endMS = active.ActualStartMS
	}
	_, err = tx.ExecContext(ctx, `update account_quota_cycles set
		state = 'closed', actual_end_ms = ?, end_reason = ?,
		last_observation_id = ?, updated_at_ms = ? where id = ?`,
		endMS, cycleReason, observationID, updatedAtMS, active.ID)
	return err
}

func clearInactiveContainerRelationships(
	ctx context.Context,
	tx *sql.Tx,
	accountKey, provider string,
	updatedAtMS int64,
) error {
	if _, err := tx.ExecContext(ctx, `update account_quota_cycles
		set parent_cycle_id = null, updated_at_ms = ?
		where actual_end_ms is null and activation_id in (
			select activation.id
			from account_quota_window_activations activation
			join account_quota_windows child on child.id = activation.window_id
			join account_quota_windows parent
				on parent.account_key = child.account_key
				and parent.provider = child.provider
				and parent.provider_window_id = child.container_provider_window_id
				and parent.scope_fingerprint = child.scope_fingerprint
				and parent.inventory_scope_key = child.inventory_scope_key
			where child.account_key = ? and child.provider = ?
				and activation.deactivated_at_ms is null
				and coalesce(trim(child.relationship_kind), '') <> ''
				and coalesce(trim(child.container_provider_window_id), '') <> ''
				and parent.availability = 'inactive'
		)`, updatedAtMS, accountKey, provider); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `update account_quota_windows
		set relationship_kind = null, container_provider_window_id = null, updated_at_ms = ?
		where account_key = ? and provider = ?
			and coalesce(trim(relationship_kind), '') <> ''
			and coalesce(trim(container_provider_window_id), '') <> ''
			and exists (
				select 1 from account_quota_windows parent
				where parent.account_key = account_quota_windows.account_key
					and parent.provider = account_quota_windows.provider
					and parent.provider_window_id = account_quota_windows.container_provider_window_id
					and parent.scope_fingerprint = account_quota_windows.scope_fingerprint
					and parent.inventory_scope_key = account_quota_windows.inventory_scope_key
					and parent.availability = 'inactive'
			)`, updatedAtMS, accountKey, provider)
	return err
}

func insertSnapshot(ctx context.Context, tx *sql.Tx, snapshot model.AccountQuotaSnapshot) error {
	_, err := tx.ExecContext(ctx, `insert into account_quota_snapshots (
		observation_id, logical_window_id, activation_id, cycle_id,
		account_key, provider, provider_window_id, window_kind, window_mode,
		model_scope_kind, model_scope_key, model_ids_json, scope_fingerprint, content_hash,
		source, source_observation_id, observed_at_ms, boundary_accuracy,
		cycle_start_ms, cycle_end_ms, duration_seconds, used_percent,
		remaining_percent, used_value, limit_value, quota_unit,
		reset_credits_available, reset_credits_json, plan_type, window_label, description, created_at_ms
	) values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		nullInt64(snapshot.ObservationID),
		nullInt64(snapshot.LogicalWindowID),
		nullInt64(snapshot.ActivationID),
		nullInt64(snapshot.CycleID),
		snapshot.AccountKey,
		snapshot.Provider,
		snapshot.ProviderWindowID,
		snapshot.WindowKind,
		snapshot.WindowMode,
		snapshot.ModelScopeKind,
		nullString(snapshot.ModelScopeKey),
		nullString(snapshot.ModelIDsJSON),
		snapshot.ScopeFingerprint,
		snapshot.ContentHash,
		snapshot.Source,
		nullString(snapshot.SourceObservationID),
		snapshot.ObservedAtMS,
		snapshot.BoundaryAccuracy,
		snapshot.CycleStartMS,
		snapshot.CycleEndMS,
		snapshot.DurationSeconds,
		snapshot.UsedPercent,
		snapshot.RemainingPercent,
		snapshot.UsedValue,
		snapshot.LimitValue,
		nullString(snapshot.QuotaUnit),
		snapshot.ResetCreditsAvailable,
		nullString(snapshot.ResetCreditsJSON),
		nullString(snapshot.PlanType),
		nullString(snapshot.WindowLabel),
		nullString(snapshot.Description),
		snapshot.CreatedAtMS,
	)
	return err
}

func persistSnapshot(ctx context.Context, tx *sql.Tx, snapshot model.AccountQuotaSnapshot) error {
	if snapshot.ID <= 0 {
		return insertSnapshot(ctx, tx, snapshot)
	}
	result, err := tx.ExecContext(ctx, `update account_quota_snapshots set
		observation_id = ?, logical_window_id = ?, activation_id = ?, cycle_id = ?,
		scope_fingerprint = ?, content_hash = ?,
		boundary_accuracy = case when ? is null and ? = 'unknown' then 'unknown' else boundary_accuracy end
		where id = ? and observation_id is null`,
		nullInt64(snapshot.ObservationID),
		nullInt64(snapshot.LogicalWindowID),
		nullInt64(snapshot.ActivationID),
		nullInt64(snapshot.CycleID),
		snapshot.ScopeFingerprint,
		snapshot.ContentHash,
		nullInt64(snapshot.CycleID),
		snapshot.BoundaryAccuracy,
		snapshot.ID,
	)
	if err != nil {
		return err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if updated != 1 {
		return fmt.Errorf("legacy quota snapshot %d was not attached to lifecycle", snapshot.ID)
	}
	return nil
}

func findLogicalWindow(ctx context.Context, tx *sql.Tx, accountKey, provider, providerWindowID, scopeFingerprint string) (logicalWindowRow, error) {
	var window logicalWindowRow
	err := tx.QueryRowContext(ctx, `select
		id, provider_window_id, window_kind, window_mode, scope_fingerprint, inventory_scope_key,
		availability, generation, absence_count, first_seen_at_ms, last_seen_at_ms,
		missing_since_ms, deactivated_at_ms, last_observation_id,
		coalesce(relationship_kind, ''), coalesce(container_provider_window_id, '')
		from account_quota_windows
		where account_key = ? and provider = ? and provider_window_id = ? and scope_fingerprint = ?`,
		accountKey, provider, providerWindowID, scopeFingerprint,
	).Scan(
		&window.id, &window.providerWindowID, &window.windowKind, &window.windowMode,
		&window.scopeFingerprint,
		&window.inventoryScopeKey, &window.availability, &window.generation,
		&window.absenceCount, &window.firstSeenAtMS, &window.lastSeenAtMS,
		&window.missingSinceMS, &window.deactivatedAtMS, &window.lastObservationID,
		&window.relationshipKind, &window.containerProviderWindowID,
	)
	return window, err
}

func isGenericPluginInventoryScopeKey(scopeKey string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(scopeKey)), "generic-plugin:")
}

func genericObservationProvenance(sourceObservationID string) string {
	trimmed := strings.TrimSpace(sourceObservationID)
	idx := strings.IndexByte(trimmed, '|')
	if idx < 0 {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(trimmed[idx+1:]))
}

func activeActivationSourceObservationID(ctx context.Context, tx *sql.Tx, window logicalWindowRow) (string, error) {
	var sourceObservationID string
	err := tx.QueryRowContext(
		ctx,
		`select coalesce(o.source_observation_id, '')
		 from account_quota_window_activations a
		 join account_quota_observations o on o.id = a.activate_observation_id
		 where a.window_id = ? and a.deactivated_at_ms is null
		 order by a.generation desc limit 1`,
		window.id,
	).Scan(&sourceObservationID)
	if err == nil {
		return sourceObservationID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if !window.lastObservationID.Valid {
		return "", nil
	}
	err = tx.QueryRowContext(
		ctx,
		`select coalesce(source_observation_id, '') from account_quota_observations where id = ?`,
		window.lastObservationID.Int64,
	).Scan(&sourceObservationID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return sourceObservationID, err
}

func activeActivationID(ctx context.Context, tx *sql.Tx, windowID int64) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `select id from account_quota_window_activations
		where window_id = ? and deactivated_at_ms is null order by generation desc limit 1`, windowID).Scan(&id)
	return id, err
}

func activeCycle(ctx context.Context, queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, activationID int64) (model.AccountQuotaCycle, error) {
	return scanCycle(queryer.QueryRowContext(ctx, `select
		id, activation_id, provider_cycle_key, state, scheduled_start_ms, scheduled_end_ms,
		actual_start_ms, actual_end_ms, duration_seconds, boundary_accuracy,
		coalesce(end_reason, ''), first_observation_id, last_observation_id, parent_cycle_id,
		created_at_ms, updated_at_ms
		from account_quota_cycles where activation_id = ? and actual_end_ms is null
		order by actual_start_ms desc limit 1`, activationID))
}

func scanCycle(row *sql.Row) (model.AccountQuotaCycle, error) {
	var cycle model.AccountQuotaCycle
	var scheduledStart, scheduledEnd, actualEnd, duration sql.NullInt64
	var firstObservationID, lastObservationID, parentCycleID sql.NullInt64
	err := row.Scan(
		&cycle.ID, &cycle.ActivationID, &cycle.ProviderCycleKey, &cycle.State,
		&scheduledStart, &scheduledEnd, &cycle.ActualStartMS, &actualEnd, &duration,
		&cycle.BoundaryAccuracy, &cycle.EndReason, &firstObservationID,
		&lastObservationID, &parentCycleID, &cycle.CreatedAtMS, &cycle.UpdatedAtMS,
	)
	if err != nil {
		return model.AccountQuotaCycle{}, err
	}
	cycle.ScheduledStartMS = int64Pointer(scheduledStart)
	cycle.ScheduledEndMS = int64Pointer(scheduledEnd)
	cycle.ActualEndMS = int64Pointer(actualEnd)
	cycle.DurationSeconds = int64Pointer(duration)
	cycle.FirstObservationID = int64Pointer(firstObservationID)
	cycle.LastObservationID = int64Pointer(lastObservationID)
	cycle.ParentCycleID = int64Pointer(parentCycleID)
	return cycle, nil
}

func linkContainerCycles(ctx context.Context, tx *sql.Tx, accountKey, provider string) error {
	type childCycle struct {
		id                int64
		containerWindowID string
		scopeFingerprint  string
		inventoryScopeKey string
		actualStartMS     int64
	}
	rows, err := tx.QueryContext(ctx, `select c.id, w.container_provider_window_id,
			w.scope_fingerprint, w.inventory_scope_key, c.actual_start_ms
		from account_quota_windows w
		join account_quota_window_activations a
			on a.window_id = w.id and a.deactivated_at_ms is null
		join account_quota_cycles c
			on c.activation_id = a.id and c.actual_end_ms is null
		where w.account_key = ? and w.provider = ? and w.availability = 'active'
			and coalesce(trim(w.relationship_kind), '') <> ''
			and coalesce(trim(w.container_provider_window_id), '') <> ''`,
		accountKey,
		provider,
	)
	if err != nil {
		return err
	}
	children := make([]childCycle, 0)
	for rows.Next() {
		var child childCycle
		if err := rows.Scan(
			&child.id,
			&child.containerWindowID,
			&child.scopeFingerprint,
			&child.inventoryScopeKey,
			&child.actualStartMS,
		); err != nil {
			_ = rows.Close()
			return err
		}
		children = append(children, child)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	for _, child := range children {
		parentCycleID, found, err := resolveContainerCycleID(
			ctx,
			tx,
			accountKey,
			provider,
			child.containerWindowID,
			child.scopeFingerprint,
			child.inventoryScopeKey,
			child.actualStartMS,
		)
		if err != nil {
			return err
		}
		if !found {
			if _, err := tx.ExecContext(ctx, `update account_quota_cycles
				set parent_cycle_id = null where id = ?`, child.id); err != nil {
				return err
			}
			continue
		}
		if _, err := tx.ExecContext(ctx, `update account_quota_cycles
			set parent_cycle_id = ? where id = ?`, parentCycleID, child.id); err != nil {
			return err
		}
	}
	return nil
}

func resolveContainerCycleID(
	ctx context.Context,
	tx *sql.Tx,
	accountKey, provider, providerWindowID, scopeFingerprint, inventoryScopeKey string,
	childStartMS int64,
) (int64, bool, error) {
	var parentCycleID int64
	err := tx.QueryRowContext(ctx, `select c.id
		from account_quota_windows w
		join account_quota_window_activations a
			on a.window_id = w.id and a.deactivated_at_ms is null
		join account_quota_cycles c
			on c.activation_id = a.id
		where w.account_key = ? and w.provider = ? and w.provider_window_id = ?
			and w.scope_fingerprint = ? and w.inventory_scope_key = ?
			and w.availability <> 'inactive'
			and c.actual_start_ms <= ?
			and ((c.actual_end_ms is null and (c.scheduled_end_ms is null or ? < c.scheduled_end_ms))
				or (c.actual_end_ms is not null and ? < c.actual_end_ms))
		order by c.actual_start_ms desc, c.id desc limit 1`,
		accountKey,
		provider,
		providerWindowID,
		scopeFingerprint,
		inventoryScopeKey,
		childStartMS,
		childStartMS,
		childStartMS,
	).Scan(&parentCycleID)
	if err == nil {
		return parentCycleID, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	return 0, false, nil
}

func (r *repository) ListWindowStates(ctx context.Context, accountKey, provider string) ([]model.AccountQuotaWindowState, error) {
	return r.listWindowStates(ctx, accountKey, provider, false)
}

func (r *repository) ListLegacyCodexWorkspaceWindowStates(
	ctx context.Context,
	accountKey, provider string,
) ([]model.AccountQuotaWindowState, error) {
	legacyPrefix := "usage-account-history:" + usageidentity.FormatVersion + ":codex-account:"
	if !strings.EqualFold(strings.TrimSpace(provider), "codex") || !strings.HasPrefix(strings.TrimSpace(accountKey), legacyPrefix) {
		return []model.AccountQuotaWindowState{}, nil
	}
	return r.listWindowStates(ctx, accountKey, provider, true)
}

func (r *repository) listWindowStates(
	ctx context.Context,
	accountKey, provider string,
	includeLegacyCodexWorkspace bool,
) ([]model.AccountQuotaWindowState, error) {
	legacyFilter := `and ` + excludeLegacyCodexWorkspaceSnapshotSQL("")
	if includeLegacyCodexWorkspace {
		legacyFilter = ""
	}
	rows, err := r.db.QueryContext(ctx, `select
		id, account_key, provider, provider_window_id, window_kind, window_mode,
		model_scope_kind, coalesce(model_scope_key, ''), coalesce(model_ids_json, ''),
		scope_fingerprint, inventory_scope_key, coalesce(relationship_kind, ''),
		coalesce(container_provider_window_id, ''), availability, generation,
		first_seen_at_ms, last_seen_at_ms, missing_since_ms, deactivated_at_ms
		from account_quota_windows where account_key = ? and provider = ?
			`+legacyFilter+`
		order by updated_at_ms desc, id desc`, strings.TrimSpace(accountKey), strings.TrimSpace(provider))
	if err != nil {
		return nil, err
	}
	states := make([]model.AccountQuotaWindowState, 0)
	for rows.Next() {
		var state model.AccountQuotaWindowState
		var missingSince, deactivatedAt sql.NullInt64
		if err := rows.Scan(
			&state.ID, &state.AccountKey, &state.Provider, &state.ProviderWindowID,
			&state.WindowKind, &state.WindowMode, &state.ModelScopeKind,
			&state.ModelScopeKey, &state.ModelIDsJSON, &state.ScopeFingerprint,
			&state.InventoryScopeKey, &state.RelationshipKind,
			&state.ContainerProviderWindowID, &state.Availability, &state.Generation,
			&state.FirstSeenAtMS, &state.LastSeenAtMS, &missingSince, &deactivatedAt,
		); err != nil {
			_ = rows.Close()
			return nil, err
		}
		state.MissingSinceMS = int64Pointer(missingSince)
		state.DeactivatedAtMS = int64Pointer(deactivatedAt)
		states = append(states, state)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	hasUnassignedIndex := r.hasUnassignedWindowIndex(ctx)
	cycleAliases := make(map[int64]int64)
	for index := range states {
		state := &states[index]
		activationID, err := latestActivationID(ctx, r.db, state.ID, state.Generation)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if err == nil {
			state.ActivationID = activationID
			current, currentErr := activeCycle(ctx, r.db, activationID)
			if currentErr != nil && !errors.Is(currentErr, sql.ErrNoRows) {
				return nil, currentErr
			}
			if currentErr == nil {
				normalizedCurrent, normalizedPrevious, aliases, normalizeErr := normalizeCycleView(ctx, r.db, *state, activationID, current, hasUnassignedIndex)
				if normalizeErr != nil {
					return nil, normalizeErr
				}
				for cycleID, canonicalID := range aliases {
					cycleAliases[cycleID] = canonicalID
				}
				state.CurrentCycle = &normalizedCurrent
				state.PreviousCycle = normalizedPrevious
			} else {
				previous, err := latestClosedCycleBefore(ctx, r.db, activationID, math.MaxInt64)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return nil, err
				}
				if err == nil {
					if state.Provider == "codex" {
						if collapseErr := collapseClosedCodexPollutionChain(ctx, r.db, activationID, &previous); collapseErr != nil {
							return nil, collapseErr
						}
					}
					if err := setPreviousCycleDiscontinuity(ctx, r.db, *state, activationID, &previous, hasUnassignedIndex); err != nil {
						return nil, err
					}
					state.PreviousCycle = &previous
				}
			}
		}
	}
	for index := range states {
		applyCycleParentAliases(states[index].CurrentCycle, cycleAliases)
		applyCycleParentAliases(states[index].PreviousCycle, cycleAliases)
	}
	return states, nil
}

func applyCycleParentAliases(cycle *model.AccountQuotaCycle, aliases map[int64]int64) {
	if cycle == nil || cycle.ParentCycleID == nil {
		return
	}
	canonicalID, ok := aliases[*cycle.ParentCycleID]
	if !ok {
		return
	}
	cycle.ParentCycleID = &canonicalID
}

func latestActivationID(ctx context.Context, db *sql.DB, windowID int64, generation int) (int64, error) {
	var id int64
	err := db.QueryRowContext(ctx, `select id from account_quota_window_activations
		where window_id = ? and generation = ? limit 1`, windowID, generation).Scan(&id)
	return id, err
}

// adjacentPreviousCycle returns the cycle immediately preceding currentStartMS.
// The jitter bound is intentional: this helper is used only while normalizing
// early-reset fragments, where time adjacency is part of the collapse proof.
func adjacentPreviousCycle(ctx context.Context, db *sql.DB, activationID, currentStartMS int64) (model.AccountQuotaCycle, error) {
	return scanCycle(db.QueryRowContext(ctx, `select
		id, activation_id, provider_cycle_key, state, scheduled_start_ms, scheduled_end_ms,
		actual_start_ms, actual_end_ms, duration_seconds, boundary_accuracy,
		coalesce(end_reason, ''), first_observation_id, last_observation_id, parent_cycle_id,
		created_at_ms, updated_at_ms
		from account_quota_cycles
		where activation_id = ? and actual_end_ms is not null
			and actual_start_ms < ? and abs(actual_end_ms - ?) <= ?
		order by actual_end_ms desc, id desc limit 1`,
		activationID, currentStartMS, currentStartMS, quotaBoundaryJitterMS))
}

// latestClosedCycleBefore returns the most recent completed quota cycle in the
// same activation before cutoffMS. Unlike adjacentPreviousCycle, it intentionally
// permits observation gaps; activation identity provides the lifecycle fence.
// A mode change is an explicit boundary between fixed/calendar cycle histories,
// so candidates before that boundary are not exposed as a previous quota cycle.
func latestClosedCycleBefore(ctx context.Context, db *sql.DB, activationID, cutoffMS int64) (model.AccountQuotaCycle, error) {
	overlapCutoffMS := cutoffMS
	if overlapCutoffMS > math.MaxInt64-quotaPreviousCycleOverlapJitterMS {
		overlapCutoffMS = math.MaxInt64
	} else {
		overlapCutoffMS += quotaPreviousCycleOverlapJitterMS
	}
	return scanCycle(db.QueryRowContext(ctx, `select
		candidate.id, candidate.activation_id, candidate.provider_cycle_key, candidate.state,
		candidate.scheduled_start_ms, candidate.scheduled_end_ms, candidate.actual_start_ms,
		candidate.actual_end_ms, candidate.duration_seconds, candidate.boundary_accuracy,
		coalesce(candidate.end_reason, ''), candidate.first_observation_id,
		candidate.last_observation_id, candidate.parent_cycle_id,
		candidate.created_at_ms, candidate.updated_at_ms
		from account_quota_cycles candidate
		where candidate.activation_id = ? and candidate.actual_end_ms is not null
			and coalesce(candidate.end_reason, '') <> 'mode_changed'
			and candidate.actual_start_ms < ?
			and candidate.actual_end_ms <= ?
			and not exists (
				select 1 from account_quota_cycles barrier
				where barrier.activation_id = candidate.activation_id
					and barrier.end_reason = 'mode_changed'
					and barrier.actual_end_ms is not null
					and barrier.actual_end_ms >= candidate.actual_start_ms
					and barrier.actual_end_ms <= ?
			)
		order by candidate.actual_end_ms desc, candidate.id desc limit 1`,
		activationID, cutoffMS, overlapCutoffMS, cutoffMS))
}

type quotaCycleEvidence struct {
	firstObservedAtMS    int64
	firstSource          string
	firstUsedPercent     *float64
	lastUsedPercent      *float64
	hasHighUsed          bool
	hasNonHeaderHighUsed bool
	highSnapshots        []model.AccountQuotaSnapshot
	minHighUsed          float64
	maxHighUsed          float64
	confirmed            bool
	confirmedAtMS        int64
	onlyProvisional      bool
}

func codexRelationshipCandidates(providerWindowID string) [][2]string {
	id := strings.TrimSpace(providerWindowID)
	if id == "five-hour" {
		return [][2]string{
			{"", ""},
			{"concurrent_subwindow", "weekly"},
			{"concurrent_subwindow", "monthly"},
		}
	}
	if strings.Contains(id, "five-hour") {
		return [][2]string{
			{"", ""},
			{"concurrent_subwindow", strings.Replace(id, "five-hour", "weekly", 1)},
			{"concurrent_subwindow", strings.Replace(id, "five-hour", "monthly", 1)},
		}
	}
	return [][2]string{{"", ""}}
}

// snapshotMatchesPredecessorGeometry cryptographically verifies via the stored
// SHA-256 ContentHash that a canonicalized response_header snapshot originally
// carried a boundary within ±jitter of the closed predecessor cycle AND strictly
// outside the current cycle's ±jitter tolerance (mirroring the write-side fence),
// including subsecond derived reset-at offsets and concurrent_subwindow pairs.
func snapshotMatchesPredecessorGeometry(
	ctx context.Context,
	snapshot model.AccountQuotaSnapshot,
	predecessor model.AccountQuotaCycle,
	jitterMS int64,
) bool {
	if snapshot.ContentHash == "" || snapshot.Source != "response_header" ||
		snapshot.CycleEndMS == nil ||
		predecessor.ScheduledStartMS == nil || predecessor.ScheduledEndMS == nil ||
		predecessor.DurationSeconds == nil || snapshot.DurationSeconds == nil ||
		*snapshot.DurationSeconds != *predecessor.DurationSeconds {
		return false
	}
	storedEnd := *snapshot.CycleEndMS
	relCandidates := codexRelationshipCandidates(snapshot.ProviderWindowID)
	for _, rel := range relCandidates {
		stored := snapshot
		stored.RelationshipKind = rel[0]
		stored.ContainerWindowID = rel[1]
		if model.QuotaSnapshotContentHash(stored) == snapshot.ContentHash {
			return false
		}
	}
	predStart := *predecessor.ScheduledStartMS
	predEnd := *predecessor.ScheduledEndMS
	// Derived Codex response headers compute reset_at = observed_at_ms + reset_after_seconds*1000,
	// so hint the millisecond phase matching observed_at_ms first across all relationship candidates
	// before falling back to any exhaustive subsecond scan.
	subsecondPhase := ((snapshot.ObservedAtMS - predEnd) % 1000 + 1000) % 1000
	var hintDeltas []int64
	if subsecondPhase != 0 {
		maxSec := jitterMS / 1000
		hintDeltas = make([]int64, 0, int(maxSec)*2+2)
		for sec := int64(0); sec <= maxSec; sec++ {
			if d := sec*1000 + subsecondPhase; d <= jitterMS {
				hintDeltas = append(hintDeltas, d)
			}
			if d := -(sec*1000 + (1000 - subsecondPhase)); -d <= jitterMS {
				hintDeltas = append(hintDeltas, d)
			}
		}
	}
	// Pass 1: exact + observed_at_ms subsecond phase hints + whole-second offsets across all candidates.
	accuracies := []string{snapshot.BoundaryAccuracy}
	if snapshot.BoundaryAccuracy != "derived" {
		accuracies = append(accuracies, "derived")
	}
	if snapshot.BoundaryAccuracy != "exact" {
		accuracies = append(accuracies, "exact")
	}
	for _, rel := range relCandidates {
		probe := snapshot
		probe.RelationshipKind = rel[0]
		probe.ContainerWindowID = rel[1]
		probe.CycleStartMS = &predStart
		probe.CycleEndMS = &predEnd
		if predEnd < storedEnd-jitterMS && model.QuotaSnapshotContentHash(probe) == snapshot.ContentHash {
			return true
		}
		for _, delta := range hintDeltas {
			s := predStart + delta
			e := predEnd + delta
			probe.CycleStartMS = &s
			probe.CycleEndMS = &e
			for _, acc := range accuracies {
				probe.BoundaryAccuracy = acc
				if model.QuotaSnapshotContentHash(probe) == snapshot.ContentHash {
					return e < storedEnd-jitterMS
				}
			}
		}
		probe.BoundaryAccuracy = snapshot.BoundaryAccuracy
		probe.CycleStartMS = &predStart
		probe.CycleEndMS = &predEnd
		if _, recoveredEnd, _, ok := model.RecoverCanonicalizedQuotaSnapshotBoundaryContext(ctx, probe, jitterMS, false); ok {
			return recoveredEnd < storedEnd-jitterMS
		}
	}
	// Pass 2: exhaustive subsecond scan only when Pass 1 found no match.
	for _, rel := range relCandidates {
		probe := snapshot
		probe.RelationshipKind = rel[0]
		probe.ContainerWindowID = rel[1]
		probe.CycleStartMS = &predStart
		probe.CycleEndMS = &predEnd
		if _, recoveredEnd, _, ok := model.RecoverCanonicalizedQuotaSnapshotBoundaryContext(ctx, probe, jitterMS, true); ok {
			return recoveredEnd < storedEnd-jitterMS
		}
	}
	return false
}

func (e quotaCycleEvidence) isStalePollutionFragment() bool {
	return !e.hasNonHeaderHighUsed &&
		len(e.highSnapshots) > 0 &&
		e.firstUsedPercent != nil &&
		*e.firstUsedPercent <= quotaResetNearZeroPercent &&
		e.hasHighUsed &&
		e.minHighUsed >= quotaResetMinimumPriorPercent &&
		e.maxHighUsed-e.minHighUsed <= 1.0+1e-7
}

func (e quotaCycleEvidence) matchesPredecessorPollution(
	ctx context.Context,
	predecessor model.AccountQuotaCycle,
	predEvidence quotaCycleEvidence,
	jitterMS int64,
) bool {
	if !e.isStalePollutionFragment() || predEvidence.lastUsedPercent == nil {
		return false
	}
	if math.Abs(e.maxHighUsed-*predEvidence.lastUsedPercent) > 1.0+1e-7 {
		return false
	}
	for _, snap := range e.highSnapshots {
		if !snapshotMatchesPredecessorGeometry(ctx, snap, predecessor, jitterMS) {
			return false
		}
	}
	return true
}

func normalizeCycleView(
	ctx context.Context,
	db *sql.DB,
	state model.AccountQuotaWindowState,
	activationID int64,
	current model.AccountQuotaCycle,
	hasUnassignedIndex bool,
) (model.AccountQuotaCycle, *model.AccountQuotaCycle, map[int64]int64, error) {
	currentOnlyProvisional, err := cycleHasOnlyProvisionalZeroBoundaries(ctx, db, current, false)
	if err != nil {
		return model.AccountQuotaCycle{}, nil, nil, err
	}

	canonical := current
	canonicalEvidence := quotaCycleEvidence{onlyProvisional: currentOnlyProvisional}
	next := current
	var nextEvidence quotaCycleEvidence
	evidenceLoaded := false
	lookupStartMS := current.ActualStartMS
	collapsed := false
	collapsedPollution := false
	collapsedCycleIDs := []int64{current.ID}
	collapsedCycles := []model.AccountQuotaCycle{current}
	discontinuityCycles := []model.AccountQuotaCycle{current}
	var previousResult *model.AccountQuotaCycle
	for {
		previous, previousErr := adjacentPreviousCycle(ctx, db, activationID, lookupStartMS)
		if errors.Is(previousErr, sql.ErrNoRows) {
			break
		}
		if previousErr != nil {
			return model.AccountQuotaCycle{}, nil, nil, previousErr
		}
		if !structurallyCollapsibleEarlyResetFragment(previous, next) {
			previousResult = &previous
			break
		}
		if !evidenceLoaded {
			currentEvidence, evidenceErr := loadQuotaCycleEvidence(ctx, db, current, currentOnlyProvisional)
			if evidenceErr != nil {
				return model.AccountQuotaCycle{}, nil, nil, evidenceErr
			}
			canonicalEvidence = currentEvidence
			nextEvidence = currentEvidence
			evidenceLoaded = true
		}
		previousOnlyProvisional, evidenceErr := cycleHasOnlyProvisionalZeroBoundaries(ctx, db, previous, false)
		if evidenceErr != nil {
			return model.AccountQuotaCycle{}, nil, nil, evidenceErr
		}
		previousEvidence, evidenceErr := loadQuotaCycleEvidence(ctx, db, previous, previousOnlyProvisional)
		if evidenceErr != nil {
			return model.AccountQuotaCycle{}, nil, nil, evidenceErr
		}
		if collapsibleEarlyResetFragment(previous, next, previousEvidence, nextEvidence) {
			collapsed = true
			collapsedCycleIDs = append(collapsedCycleIDs, previous.ID)
			collapsedCycles = append(collapsedCycles, previous)
			discontinuityCycles = append(discontinuityCycles, previous)
			if quotaCycleEvidencePreferred(previous, previousEvidence, canonical, canonicalEvidence) {
				canonical = previous
				canonicalEvidence = previousEvidence
			}
			lookupStartMS = previous.ActualStartMS
			next = previous
			nextEvidence = previousEvidence
			continue
		}
		if state.Provider == "codex" && collapsibleCodexStalePollutionCandidate(previous, next, previousEvidence, nextEvidence) {
			chain, witnessPred, witnessErr := resolveCodexStalePollutionChain(ctx, db, activationID, next, previous, previousEvidence)
			if witnessErr != nil {
				return model.AccountQuotaCycle{}, nil, nil, witnessErr
			}
			if len(chain) > 0 {
				collapsed = true
				collapsedPollution = true
				for _, frag := range chain {
					collapsedCycleIDs = append(collapsedCycleIDs, frag.ID)
					collapsedCycles = append(collapsedCycles, frag)
					lookupStartMS = frag.ActualStartMS
				}
				previousResult = witnessPred
				break
			}
		}
		previousResult = &previous
		break
	}

	if canonical.ID != current.ID {
		current.ID = canonical.ID
		current.ActivationID = canonical.ActivationID
		current.ProviderCycleKey = canonical.ProviderCycleKey
		current.ScheduledStartMS = copyInt64(canonical.ScheduledStartMS)
		current.ScheduledEndMS = copyInt64(canonical.ScheduledEndMS)
		current.ActualStartMS = canonical.ActualStartMS
		current.DurationSeconds = copyInt64(canonical.DurationSeconds)
		current.BoundaryAccuracy = canonical.BoundaryAccuracy
		current.FirstObservationID = copyInt64(canonical.FirstObservationID)
		current.ParentCycleID = copyInt64(canonical.ParentCycleID)
		current.CreatedAtMS = canonical.CreatedAtMS
	}
	if collapsedPollution && lookupStartMS < current.ActualStartMS {
		current.ActualStartMS = lookupStartMS
	}
	if canonicalEvidence.onlyProvisional {
		current.State = "provisional"
		current.BoundaryAccuracy = "unknown"
	}
	if previousResult != nil && previousResult.EndReason == "early_reset" &&
		canonicalEvidence.confirmedAtMS > 0 && canonicalEvidence.confirmedAtMS < current.ActualStartMS {
		current.ActualStartMS = canonicalEvidence.confirmedAtMS
		actualEndMS := canonicalEvidence.confirmedAtMS
		previousResult.ActualEndMS = &actualEndMS
	}
	if collapsed && previousResult != nil && previousResult.ActualEndMS != nil {
		actualEndMS := current.ActualStartMS
		previousResult.ActualEndMS = &actualEndMS
	}
	if previousResult != nil && previousResult.EndReason == "mode_changed" {
		previousResult = nil
	}
	if previousResult == nil {
		fallback, fallbackErr := latestClosedCycleBefore(ctx, db, activationID, lookupStartMS)
		if fallbackErr != nil && !errors.Is(fallbackErr, sql.ErrNoRows) {
			return model.AccountQuotaCycle{}, nil, nil, fallbackErr
		}
		if fallbackErr == nil {
			previousResult = &fallback
		}
	}
	if previousResult != nil && state.Provider == "codex" {
		if collapseErr := collapseClosedCodexPollutionChain(ctx, db, activationID, previousResult); collapseErr != nil {
			return model.AccountQuotaCycle{}, nil, nil, collapseErr
		}
	}
	currentDiscontinuous, err := cycleHasCounterDiscontinuity(ctx, db, state, discontinuityCycles, hasUnassignedIndex)
	if err != nil {
		return model.AccountQuotaCycle{}, nil, nil, err
	}
	current.CounterDiscontinuous = currentDiscontinuous
	if err := setPreviousCycleDiscontinuity(ctx, db, state, activationID, previousResult, hasUnassignedIndex); err != nil {
		return model.AccountQuotaCycle{}, nil, nil, err
	}
	aliases := make(map[int64]int64)
	if collapsed {
		canonicalID := current.ID
		for _, cycleID := range collapsedCycleIDs {
			if cycleID != canonicalID {
				aliases[cycleID] = canonicalID
			}
		}
	}
	_ = collapsedCycles
	return current, previousResult, aliases, nil
}

// resolveCodexStalePollutionChain walks contiguous same-period Codex
// stale-pollution candidates backward from head and accepts the chain only
// when an immediately preceding closed cycle with an earlier deadline bears a
// closing counter matching every fragment's spike.
func resolveCodexStalePollutionChain(
	ctx context.Context,
	db *sql.DB,
	activationID int64,
	head model.AccountQuotaCycle,
	firstCandidate model.AccountQuotaCycle,
	firstEvidence quotaCycleEvidence,
) ([]model.AccountQuotaCycle, *model.AccountQuotaCycle, error) {
	chain := []model.AccountQuotaCycle{firstCandidate}
	evidences := []quotaCycleEvidence{firstEvidence}
	next := firstCandidate
	nextEvidence := firstEvidence
	lookupStartMS := firstCandidate.ActualStartMS
	var predecessor *model.AccountQuotaCycle
	for {
		prev, err := adjacentPreviousCycle(ctx, db, activationID, lookupStartMS)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return nil, nil, err
		}
		if structurallyCollapsibleEarlyResetFragment(prev, next) {
			prevOnlyProvisional, provErr := cycleHasOnlyProvisionalZeroBoundaries(ctx, db, prev, false)
			if provErr != nil {
				return nil, nil, provErr
			}
			prevEv, loadErr := loadQuotaCycleEvidence(ctx, db, prev, prevOnlyProvisional)
			if loadErr != nil {
				return nil, nil, loadErr
			}
			if collapsibleCodexStalePollutionCandidate(prev, next, prevEv, nextEvidence) {
				chain = append(chain, prev)
				evidences = append(evidences, prevEv)
				lookupStartMS = prev.ActualStartMS
				next = prev
				nextEvidence = prevEv
				continue
			}
		}
		predecessor = &prev
		break
	}
	if predecessor == nil || predecessor.State != "closed" || predecessor.EndReason == "mode_changed" ||
		predecessor.ScheduledEndMS == nil || head.ScheduledEndMS == nil ||
		predecessor.DurationSeconds == nil || head.DurationSeconds == nil ||
		*predecessor.DurationSeconds != *head.DurationSeconds ||
		*predecessor.ScheduledEndMS >= *head.ScheduledEndMS-quotaBoundaryJitterMS {
		return nil, nil, nil
	}
	predOnlyProvisional, err := cycleHasOnlyProvisionalZeroBoundaries(ctx, db, *predecessor, false)
	if err != nil {
		return nil, nil, err
	}
	predEvidence, err := loadQuotaCycleEvidence(ctx, db, *predecessor, predOnlyProvisional)
	if err != nil {
		return nil, nil, err
	}
	for _, ev := range evidences {
		if !ev.matchesPredecessorPollution(ctx, *predecessor, predEvidence, quotaBoundaryJitterMS) {
			return nil, nil, nil
		}
	}
	return chain, predecessor, nil
}

func collapseClosedCodexPollutionChain(
	ctx context.Context,
	db *sql.DB,
	activationID int64,
	target *model.AccountQuotaCycle,
) error {
	if target == nil || target.State != "closed" {
		return nil
	}
	previous, err := adjacentPreviousCycle(ctx, db, activationID, target.ActualStartMS)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !structurallyCollapsibleEarlyResetFragment(previous, *target) {
		return nil
	}
	targetOnlyProvisional, err := cycleHasOnlyProvisionalZeroBoundaries(ctx, db, *target, false)
	if err != nil {
		return err
	}
	targetEvidence, err := loadQuotaCycleEvidence(ctx, db, *target, targetOnlyProvisional)
	if err != nil {
		return err
	}
	prevOnlyProvisional, err := cycleHasOnlyProvisionalZeroBoundaries(ctx, db, previous, false)
	if err != nil {
		return err
	}
	prevEvidence, err := loadQuotaCycleEvidence(ctx, db, previous, prevOnlyProvisional)
	if err != nil {
		return err
	}
	if !collapsibleCodexStalePollutionCandidate(previous, *target, prevEvidence, targetEvidence) {
		return nil
	}
	chain, _, err := resolveCodexStalePollutionChain(ctx, db, activationID, *target, previous, prevEvidence)
	if err != nil || len(chain) == 0 {
		return err
	}
	earliest := chain[len(chain)-1].ActualStartMS
	if earliest < target.ActualStartMS {
		target.ActualStartMS = earliest
	}
	return nil
}

func setPreviousCycleDiscontinuity(ctx context.Context, db *sql.DB, state model.AccountQuotaWindowState, activationID int64, previous *model.AccountQuotaCycle, hasUnassignedIndex bool) error {
	if previous == nil || previous.EndReason != "scheduled" {
		return nil
	}
	discontinuous, err := cycleHasCounterDiscontinuity(ctx, db, state, []model.AccountQuotaCycle{*previous}, hasUnassignedIndex)
	if err != nil {
		return err
	}
	if !discontinuous && providerResetStartIsDerivedOnly(state.Provider) {
		prior, err := adjacentPreviousCycle(ctx, db, activationID, previous.ActualStartMS)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		discontinuous = err == nil && isEarlyQuotaReset(prior)
	}
	previous.CounterDiscontinuous = discontinuous
	return nil
}

func cycleHasOnlyProvisionalZeroBoundaries(ctx context.Context, queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, cycle model.AccountQuotaCycle, allowScheduledPredecessor bool) (bool, error) {
	if hasAnchoredZeroCycleKey(cycle.ProviderCycleKey) {
		return false, nil
	}
	// Codex retains its legacy first-reading rule. A later Antigravity zero
	// with a stationary boundary cannot be discarded as a sliding observation.
	var provisional bool
	err := queryer.QueryRowContext(ctx, `select coalesce((
		select cycle_start_ms is not null and cycle_start_ms >= observed_at_ms - ?
		from account_quota_snapshots where cycle_id = ? order by observed_at_ms, id limit 1
	), 0) and not exists (
		select 1 from account_quota_snapshots where cycle_id = ? and coalesce((
			(provider = 'codex' and source in ('api_query', 'inspection') and window_mode = 'fixed' and used_percent = 0)
			or (provider = 'antigravity' and source in ('api_query', 'inspection') and window_mode = 'fixed'
				and (used_percent = 0 or (used_percent is null and remaining_percent = 100))
				and boundary_accuracy in ('exact', 'derived') and cycle_start_ms >= observed_at_ms - ?
				and cycle_start_ms <= observed_at_ms + ? and cycle_end_ms > observed_at_ms and duration_seconds > 0)
		), 0) = 0
	) and (? or not exists (
		select 1 from account_quota_cycles where activation_id = ? and actual_start_ms < ?
			and end_reason = 'scheduled' and abs(actual_end_ms - ?) <= ?
	))`, quotaProvisionalStartJitterMS, cycle.ID, cycle.ID, antigravityIdleObservationJitterMS,
		antigravityIdleObservationJitterMS, allowScheduledPredecessor,
		cycle.ActivationID, cycle.ActualStartMS, cycle.ActualStartMS, quotaBoundaryJitterMS).Scan(&provisional)
	return provisional, err
}

type cycleCounterSample struct {
	observedAtMS     int64
	id               int64
	usedPercent      float64
	cycleStartMS     *int64
	cycleEndMS       *int64
	durationSeconds  *int64
	boundaryAccuracy string
}

func cycleHasCounterDiscontinuity(
	ctx context.Context,
	db *sql.DB,
	state model.AccountQuotaWindowState,
	cycles []model.AccountQuotaCycle,
	hasUnassignedIndex bool,
) (bool, error) {
	if len(cycles) == 0 {
		return false, nil
	}
	seenIDs := make(map[int64]struct{})
	samples := make([]cycleCounterSample, 0)

	for _, frag := range cycles {
		attachedQuery := `select observed_at_ms, id, used_percent,
				cycle_start_ms, cycle_end_ms, duration_seconds, coalesce(boundary_accuracy, '')
			from account_quota_snapshots
			where cycle_id = ? and used_percent is not null`
		attachedArgs := []any{frag.ID}
		if frag.ScheduledEndMS != nil {
			upperBoundMS := *frag.ScheduledEndMS
			if frag.ActualEndMS != nil && *frag.ActualEndMS < upperBoundMS {
				upperBoundMS = *frag.ActualEndMS
			}
			attachedQuery += ` and observed_at_ms <= ?`
			attachedArgs = append(attachedArgs, upperBoundMS)
		}
		attachedQuery += ` order by observed_at_ms asc, id asc`
		rows, err := db.QueryContext(ctx, attachedQuery, attachedArgs...)
		if err != nil {
			return false, err
		}
		for rows.Next() {
			var sample cycleCounterSample
			var startMS, endMS, durationSec sql.NullInt64
			if scanErr := rows.Scan(
				&sample.observedAtMS,
				&sample.id,
				&sample.usedPercent,
				&startMS,
				&endMS,
				&durationSec,
				&sample.boundaryAccuracy,
			); scanErr != nil {
				_ = rows.Close()
				return false, scanErr
			}
			sample.cycleStartMS = int64Pointer(startMS)
			sample.cycleEndMS = int64Pointer(endMS)
			sample.durationSeconds = int64Pointer(durationSec)
			if _, exists := seenIDs[sample.id]; !exists {
				seenIDs[sample.id] = struct{}{}
				samples = append(samples, sample)
			}
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			_ = rows.Close()
			return false, rowsErr
		}
		if closeErr := rows.Close(); closeErr != nil {
			return false, closeErr
		}

		// Include late out-of-order observations persisted with cycle_id = NULL when
		// identity, observation time, and confirmed boundary prove they belong to
		// this constituent fragment. They remain historical for lifecycle mutations.
		if frag.ScheduledEndMS != nil {
			upperBoundMS := *frag.ScheduledEndMS
			if frag.ActualEndMS != nil && *frag.ActualEndMS < upperBoundMS {
				upperBoundMS = *frag.ActualEndMS
			}
			cyclePred := `+cycle_id is null`
			extraPred := ` and model_scope_kind = ?`
			if hasUnassignedIndex {
				cyclePred = `cycle_id is null`
				extraPred = ``
			}
			lateQuery := `select observed_at_ms, id, used_percent,
					cycle_start_ms, cycle_end_ms, duration_seconds, coalesce(boundary_accuracy, '')
				from account_quota_snapshots
				where ` + cyclePred + `
					and account_key = ?
					and provider = ?
					and provider_window_id = ?` + extraPred + `
					and scope_fingerprint = ?
					and used_percent is not null
					and observed_at_ms >= ?
					and observed_at_ms <= ?
					and boundary_accuracy in ('exact', 'derived')
					and cycle_end_ms is not null
					and (
						abs(cycle_end_ms - ?) <= ?
						or (
							cycle_start_ms is not null
							and cycle_end_ms > ? + ?
							and cycle_start_ms < ? - ?
						)
					)`
			lateArgs := []any{
				state.AccountKey,
				state.Provider,
				state.ProviderWindowID,
			}
			if !hasUnassignedIndex {
				lateArgs = append(lateArgs, state.ModelScopeKind)
			}
			lateArgs = append(lateArgs,
				state.ScopeFingerprint,
				frag.ActualStartMS,
				upperBoundMS,
				*frag.ScheduledEndMS,
				quotaBoundaryJitterMS,
				*frag.ScheduledEndMS,
				quotaBoundaryJitterMS,
				*frag.ScheduledEndMS,
				quotaBoundaryJitterMS,
			)
			if frag.DurationSeconds != nil {
				lateQuery += ` and (duration_seconds is null or duration_seconds = ?)`
				lateArgs = append(lateArgs, *frag.DurationSeconds)
			}
			lateQuery += ` order by observed_at_ms asc, id asc`
			lateRows, lateErr := db.QueryContext(ctx, lateQuery, lateArgs...)
			if lateErr != nil {
				return false, lateErr
			}
			for lateRows.Next() {
				var sample cycleCounterSample
				var startMS, endMS, durationSec sql.NullInt64
				if scanErr := lateRows.Scan(
					&sample.observedAtMS,
					&sample.id,
					&sample.usedPercent,
					&startMS,
					&endMS,
					&durationSec,
					&sample.boundaryAccuracy,
				); scanErr != nil {
					_ = lateRows.Close()
					return false, scanErr
				}
				sample.cycleStartMS = int64Pointer(startMS)
				sample.cycleEndMS = int64Pointer(endMS)
				sample.durationSeconds = int64Pointer(durationSec)
				if _, exists := seenIDs[sample.id]; !exists {
					seenIDs[sample.id] = struct{}{}
					samples = append(samples, sample)
				}
			}
			if rowsErr := lateRows.Err(); rowsErr != nil {
				_ = lateRows.Close()
				return false, rowsErr
			}
			if closeErr := lateRows.Close(); closeErr != nil {
				return false, closeErr
			}
		}
	}
	return samplesHaveCounterDiscontinuity(ctx, samples)
}

func samplesHaveCounterDiscontinuity(ctx context.Context, samples []cycleCounterSample) (bool, error) {
	if len(samples) < 2 {
		return false, nil
	}
	sort.Slice(samples, func(i, j int) bool {
		if samples[i].observedAtMS != samples[j].observedAtMS {
			return samples[i].observedAtMS < samples[j].observedAtMS
		}
		return samples[i].id < samples[j].id
	})

	type lowUsagePoint struct {
		groupIdx    int
		accuracyVal int
		startMS     int64
		endMS       int64
		spanMS      int64
		usedPercent float64
	}
	type durBucket struct {
		points      []lowUsagePoint
		hasNearZero bool
	}

	derivedAcc := boundaryAccuracyValue("derived")
	exactAcc := boundaryAccuracyValue("exact")
	byDur := make(map[int64]*durBucket)

	var peak float64
	hasPeak := false
	groupIdx := 0
	for i := 0; i < len(samples); {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		ts := samples[i].observedAtMS
		minAtTS := samples[i].usedPercent
		maxAtTS := samples[i].usedPercent
		j := i + 1
		for j < len(samples) && samples[j].observedAtMS == ts {
			if samples[j].usedPercent < minAtTS {
				minAtTS = samples[j].usedPercent
			}
			if samples[j].usedPercent > maxAtTS {
				maxAtTS = samples[j].usedPercent
			}
			j++
		}
		if quotaCounterDiscontinuity(maxAtTS, minAtTS) || (hasPeak && quotaCounterDiscontinuity(peak, minAtTS)) {
			return true, nil
		}
		if !hasPeak || maxAtTS > peak {
			peak = maxAtTS
			hasPeak = true
		}
		for k := i; k < j; k++ {
			s := samples[k]
			if s.usedPercent >= quotaResetMinimumPriorPercent ||
				s.cycleStartMS == nil || s.cycleEndMS == nil || s.durationSeconds == nil {
				continue
			}
			acc := boundaryAccuracyValue(s.boundaryAccuracy)
			if acc < derivedAcc {
				continue
			}
			dur := *s.durationSeconds
			b := byDur[dur]
			if b == nil {
				b = &durBucket{}
				byDur[dur] = b
			}
			start, end := *s.cycleStartMS, *s.cycleEndMS
			b.points = append(b.points, lowUsagePoint{
				groupIdx:    groupIdx,
				accuracyVal: acc,
				startMS:     start,
				endMS:       end,
				spanMS:      end - start,
				usedPercent: s.usedPercent,
			})
			if s.usedPercent <= quotaResetNearZeroPercent {
				b.hasNearZero = true
			}
		}
		groupIdx++
		i = j
	}

	mergeUniqueSorted := func(a, b []int64) []int64 {
		out := make([]int64, 0, len(a)+len(b))
		i, j := 0, 0
		for i < len(a) && j < len(b) {
			var v int64
			if a[i] < b[j] {
				v = a[i]
				i++
			} else if b[j] < a[i] {
				v = b[j]
				j++
			} else {
				v = a[i]
				i++
				j++
			}
			if len(out) == 0 || out[len(out)-1] != v {
				out = append(out, v)
			}
		}
		for ; i < len(a); i++ {
			if len(out) == 0 || out[len(out)-1] != a[i] {
				out = append(out, a[i])
			}
		}
		for ; j < len(b); j++ {
			if len(out) == 0 || out[len(out)-1] != b[j] {
				out = append(out, b[j])
			}
		}
		return out
	}

	// 2D orthogonal range tree (outer segment tree over prior spanMS, inner Fenwick prefix-max
	// over prior startMS storing max endMS) enforces the joint predicate:
	//   |span_p - span_n| <= J  AND  S_p < S_n - J  AND  E_p > S_n + J
	// on the SAME prior sample with U_p > U_n in worst-case O((P+Q) log^2 P).
	type rangeNode struct {
		starts []int64
		bit    []int64
	}
	checkCrossAcc := func(priors, nexts []lowUsagePoint) bool {
		if len(priors) == 0 || len(nexts) == 0 {
			return false
		}
		maxPriorU := priors[0].usedPercent
		for _, p := range priors[1:] {
			if p.usedPercent > maxPriorU {
				maxPriorU = p.usedPercent
			}
		}
		minNextU := nexts[0].usedPercent
		for _, n := range nexts[1:] {
			if n.usedPercent < minNextU {
				minNextU = n.usedPercent
			}
		}
		if maxPriorU <= minNextU {
			return false
		}
		pSorted := make([]lowUsagePoint, 0, len(priors))
		for _, p := range priors {
			if p.usedPercent > minNextU {
				pSorted = append(pSorted, p)
			}
		}
		if len(pSorted) == 0 {
			return false
		}
		nSorted := append([]lowUsagePoint(nil), nexts...)
		sort.Slice(pSorted, func(a, b int) bool { return pSorted[a].usedPercent > pSorted[b].usedPercent })
		sort.Slice(nSorted, func(a, b int) bool { return nSorted[a].usedPercent > nSorted[b].usedPercent })

		spans := make([]int64, len(pSorted))
		for i, p := range pSorted {
			spans[i] = p.spanMS
		}
		sort.Slice(spans, func(a, b int) bool { return spans[a] < spans[b] })
		uniqSpans := spans[:0]
		for _, s := range spans {
			if len(uniqSpans) == 0 || uniqSpans[len(uniqSpans)-1] != s {
				uniqSpans = append(uniqSpans, s)
			}
		}
		segSize := 1
		for segSize < len(uniqSpans) {
			segSize <<= 1
		}
		nodes := make([]rangeNode, segSize*2)
		for _, p := range pSorted {
			sp := sort.Search(len(uniqSpans), func(i int) bool { return uniqSpans[i] >= p.spanMS })
			nodes[segSize+sp].starts = append(nodes[segSize+sp].starts, p.startMS)
		}
		for i := range len(uniqSpans) {
			st := nodes[segSize+i].starts
			sort.Slice(st, func(a, b int) bool { return st[a] < st[b] })
			uniq := st[:0]
			for _, v := range st {
				if len(uniq) == 0 || uniq[len(uniq)-1] != v {
					uniq = append(uniq, v)
				}
			}
			nodes[segSize+i].starts = uniq
		}
		for v := segSize - 1; v >= 1; v-- {
			left, right := nodes[v<<1].starts, nodes[v<<1|1].starts
			if len(left) == 0 {
				nodes[v].starts = right
			} else if len(right) == 0 {
				nodes[v].starts = left
			} else {
				nodes[v].starts = mergeUniqueSorted(left, right)
			}
		}
		for v := 1; v < len(nodes); v++ {
			if len(nodes[v].starts) == 0 {
				continue
			}
			bit := make([]int64, len(nodes[v].starts)+1)
			for k := range bit {
				bit[k] = math.MinInt64
			}
			nodes[v].bit = bit
		}

		update := func(spanPos int, startMS, endMS int64) {
			for v := spanPos + segSize; v > 0; v >>= 1 {
				n := &nodes[v]
				pos := sort.Search(len(n.starts), func(i int) bool { return n.starts[i] >= startMS }) + 1
				for ; pos <= len(n.starts); pos += pos & -pos {
					if endMS > n.bit[pos] {
						n.bit[pos] = endMS
					}
				}
			}
		}
		queryNode := func(n *rangeNode, upperStart int64) int64 {
			if len(n.starts) == 0 {
				return math.MinInt64
			}
			cnt := sort.Search(len(n.starts), func(i int) bool { return n.starts[i] >= upperStart })
			best := int64(math.MinInt64)
			for pos := cnt; pos > 0; pos -= pos & -pos {
				if n.bit[pos] > best {
					best = n.bit[pos]
				}
			}
			return best
		}
		query := func(loSpan, hiSpan int, upperStart int64) int64 {
			best := int64(math.MinInt64)
			for l, r := loSpan+segSize, hiSpan+segSize; l < r; l, r = l>>1, r>>1 {
				if l&1 == 1 {
					if v := queryNode(&nodes[l], upperStart); v > best {
						best = v
					}
					l++
				}
				if r&1 == 1 {
					r--
					if v := queryNode(&nodes[r], upperStart); v > best {
						best = v
					}
				}
			}
			return best
		}

		pIdx := 0
		for _, nxt := range nSorted {
			for pIdx < len(pSorted) && pSorted[pIdx].usedPercent > nxt.usedPercent {
				pr := pSorted[pIdx]
				sp := sort.Search(len(uniqSpans), func(i int) bool { return uniqSpans[i] >= pr.spanMS })
				update(sp, pr.startMS, pr.endMS)
				pIdx++
			}
			if pIdx == 0 {
				continue
			}
			loSpan := sort.Search(len(uniqSpans), func(i int) bool { return uniqSpans[i] >= nxt.spanMS-quotaBoundaryJitterMS })
			hiSpan := sort.Search(len(uniqSpans), func(i int) bool { return uniqSpans[i] > nxt.spanMS+quotaBoundaryJitterMS })
			if loSpan < hiSpan && query(loSpan, hiSpan, nxt.startMS-quotaBoundaryJitterMS) > nxt.startMS+quotaBoundaryJitterMS {
				return true
			}
		}
		return false
	}

	checkCross := func(priors, nexts []lowUsagePoint) bool {
		if len(priors) == 0 || len(nexts) == 0 {
			return false
		}
		var exactPriors, derivedPriors, derivedNexts []lowUsagePoint
		for _, p := range priors {
			if p.accuracyVal >= exactAcc {
				exactPriors = append(exactPriors, p)
			} else {
				derivedPriors = append(derivedPriors, p)
			}
		}
		if len(exactPriors) > 0 && checkCrossAcc(exactPriors, nexts) {
			return true
		}
		if len(derivedPriors) == 0 {
			return false
		}
		for _, n := range nexts {
			if n.accuracyVal <= derivedAcc {
				derivedNexts = append(derivedNexts, n)
			}
		}
		return checkCrossAcc(derivedPriors, derivedNexts)
	}

	// CDQ divide-and-conquer over distinct timestamp runs gives a proven O(n log^3 n) worst-case
	// bound across all time, usage, span, start, and end dimensions simultaneously.
	type tsRun struct {
		start int
		end   int
	}
	for _, b := range byDur {
		if !b.hasNearZero || len(b.points) < 2 {
			continue
		}
		pts := b.points
		runs := make([]tsRun, 0, len(pts))
		for i := 0; i < len(pts); {
			j := i + 1
			for j < len(pts) && pts[j].groupIdx == pts[i].groupIdx {
				j++
			}
			runs = append(runs, tsRun{start: i, end: j})
			i = j
		}
		var solve func(l, r int) (bool, error)
		solve = func(l, r int) (bool, error) {
			if err := ctx.Err(); err != nil {
				return false, err
			}
			if r-l == 1 {
				run := runs[l]
				if run.end-run.start < 2 {
					return false, nil
				}
				priors := pts[run.start:run.end]
				var nexts []lowUsagePoint
				for _, p := range priors {
					if p.usedPercent <= quotaResetNearZeroPercent {
						nexts = append(nexts, p)
					}
				}
				return checkCross(priors, nexts), nil
			}
			mid := l + (r-l)/2
			if found, err := solve(l, mid); err != nil || found {
				return found, err
			}
			if found, err := solve(mid, r); err != nil || found {
				return found, err
			}
			priors := pts[runs[l].start:runs[mid-1].end]
			rightPts := pts[runs[mid].start:runs[r-1].end]
			var nexts []lowUsagePoint
			for _, p := range rightPts {
				if p.usedPercent <= quotaResetNearZeroPercent {
					nexts = append(nexts, p)
				}
			}
			return checkCross(priors, nexts), nil
		}
		if found, err := solve(0, len(runs)); err != nil || found {
			return found, err
		}
	}
	return false, nil
}

const quotaCycleEvidenceSnapshotColumns = `s.provider, s.provider_window_id, s.source, s.window_mode,
	s.boundary_accuracy, s.cycle_start_ms, s.cycle_end_ms, s.duration_seconds,
	s.used_percent, s.remaining_percent, s.observed_at_ms` + projectionFingerprintColumns

func scanQuotaCycleEvidenceSnapshot(rows *sql.Rows, extra ...any) (model.AccountQuotaSnapshot, error) {
	var snapshot model.AccountQuotaSnapshot
	var cycleStart, cycleEnd, duration, resetCredits sql.NullInt64
	var used, remaining, usedValue, limitValue sql.NullFloat64
	dest := make([]any, 0, len(extra)+27)
	dest = append(dest, extra...)
	dest = append(dest,
		&snapshot.Provider,
		&snapshot.ProviderWindowID,
		&snapshot.Source,
		&snapshot.WindowMode,
		&snapshot.BoundaryAccuracy,
		&cycleStart,
		&cycleEnd,
		&duration,
		&used,
		&remaining,
		&snapshot.ObservedAtMS,
		&snapshot.ContentHash,
		&snapshot.WindowKind,
		&snapshot.ModelScopeKind,
		&snapshot.ModelScopeKey,
		&snapshot.ModelIDsJSON,
		&snapshot.ScopeFingerprint,
		&snapshot.InventoryScopeKey,
		&snapshot.SourceObservationID,
		&usedValue,
		&limitValue,
		&snapshot.QuotaUnit,
		&resetCredits,
		&snapshot.ResetCreditsJSON,
		&snapshot.PlanType,
		&snapshot.WindowLabel,
		&snapshot.Description,
	)
	if err := rows.Scan(dest...); err != nil {
		return model.AccountQuotaSnapshot{}, err
	}
	snapshot.CycleStartMS = int64Pointer(cycleStart)
	snapshot.CycleEndMS = int64Pointer(cycleEnd)
	snapshot.DurationSeconds = int64Pointer(duration)
	snapshot.UsedPercent = float64Pointer(used)
	snapshot.RemainingPercent = float64Pointer(remaining)
	snapshot.UsedValue = float64Pointer(usedValue)
	snapshot.LimitValue = float64Pointer(limitValue)
	snapshot.ResetCreditsAvailable = int64Pointer(resetCredits)
	return snapshot, nil
}

func loadQuotaCycleEvidence(ctx context.Context, db *sql.DB, cycle model.AccountQuotaCycle, onlyProvisional bool) (quotaCycleEvidence, error) {
	rows, err := db.QueryContext(ctx, `select `+quotaCycleEvidenceSnapshotColumns+`
		from account_quota_snapshots s
		left join account_quota_observations o on o.id = s.observation_id
		where s.cycle_id = ?
		order by s.observed_at_ms asc, s.id asc`, cycle.ID)
	if err != nil {
		return quotaCycleEvidence{}, err
	}
	defer func() { _ = rows.Close() }()
	evidence := quotaCycleEvidence{onlyProvisional: onlyProvisional}
	total := 0
	for rows.Next() {
		snapshot, err := scanQuotaCycleEvidenceSnapshot(rows)
		if err != nil {
			return quotaCycleEvidence{}, err
		}
		counter := snapshot.UsedPercent
		if counter == nil && snapshot.Provider == "antigravity" {
			if value, ok := projectionUsed(snapshot); ok {
				counter = &value
			}
		}
		if counter != nil {
			if evidence.firstUsedPercent == nil {
				evidence.firstUsedPercent = copyFloat64(counter)
				evidence.firstSource = snapshot.Source
			}
			evidence.lastUsedPercent = copyFloat64(counter)
			if *counter > quotaResetNearZeroPercent {
				if snapshot.Source != "response_header" {
					evidence.hasNonHeaderHighUsed = true
				} else if snapshot.Provider == "codex" {
					evidence.highSnapshots = append(evidence.highSnapshots, snapshot)
				}
				if !evidence.hasHighUsed {
					evidence.hasHighUsed = true
					evidence.minHighUsed = *counter
					evidence.maxHighUsed = *counter
				} else {
					if *counter < evidence.minHighUsed {
						evidence.minHighUsed = *counter
					}
					if *counter > evidence.maxHighUsed {
						evidence.maxHighUsed = *counter
					}
				}
			}
		}
		if total == 0 {
			evidence.firstObservedAtMS = snapshot.ObservedAtMS
		}
		total++
		if !onlyProvisional && isReliableLifecycleBoundary(snapshot) &&
			(hasAnchoredZeroCycleKey(cycle.ProviderCycleKey) || !isProvisionalZeroBoundary(snapshot)) {
			evidence.confirmed = true
			if evidence.confirmedAtMS == 0 || snapshot.ObservedAtMS < evidence.confirmedAtMS {
				evidence.confirmedAtMS = snapshot.ObservedAtMS
			}
		}
	}
	if err := rows.Err(); err != nil {
		return quotaCycleEvidence{}, err
	}
	return evidence, nil
}

func collapsibleEarlyResetFragment(
	previous model.AccountQuotaCycle,
	next model.AccountQuotaCycle,
	previousEvidence quotaCycleEvidence,
	nextEvidence quotaCycleEvidence,
) bool {
	if !structurallyCollapsibleEarlyResetFragment(previous, next) ||
		previousEvidence.firstObservedAtMS == 0 || nextEvidence.firstObservedAtMS == 0 ||
		previousEvidence.lastUsedPercent == nil || nextEvidence.firstUsedPercent == nil {
		return false
	}
	startShiftMS := *next.ScheduledStartMS - *previous.ScheduledStartMS
	endShiftMS := *next.ScheduledEndMS - *previous.ScheduledEndMS
	observationShiftMS := nextEvidence.firstObservedAtMS - previousEvidence.firstObservedAtMS
	if absInt64(startShiftMS-endShiftMS) > quotaBoundaryJitterMS ||
		absInt64(startShiftMS-observationShiftMS) > quotaBoundaryJitterMS {
		return false
	}
	return !quotaCounterResetValues(*previousEvidence.lastUsedPercent, *nextEvidence.firstUsedPercent) &&
		!quotaLowUsageBoundaryResetValues(
			*previousEvidence.lastUsedPercent,
			*nextEvidence.firstUsedPercent,
			previous.ScheduledStartMS,
			previous.ScheduledEndMS,
			previous.DurationSeconds,
			previous.BoundaryAccuracy,
			next.ScheduledStartMS,
			next.ScheduledEndMS,
			next.DurationSeconds,
			next.BoundaryAccuracy,
		)
}

func collapsibleCodexStalePollutionCandidate(
	previous model.AccountQuotaCycle,
	next model.AccountQuotaCycle,
	previousEvidence quotaCycleEvidence,
	nextEvidence quotaCycleEvidence,
) bool {
	if !structurallyCollapsibleEarlyResetFragment(previous, next) {
		return false
	}
	if previous.ActualEndMS == nil || *previous.ActualEndMS != next.ActualStartMS {
		return false
	}
	if absInt64(*next.ScheduledStartMS-*previous.ScheduledStartMS) > quotaBoundaryJitterMS ||
		absInt64(*next.ScheduledEndMS-*previous.ScheduledEndMS) > quotaBoundaryJitterMS {
		return false
	}
	if *previous.ActualEndMS-*previous.ScheduledStartMS > quotaCodexStalePollutionWindowMS {
		return false
	}
	if nextEvidence.firstSource != "response_header" ||
		nextEvidence.firstUsedPercent == nil || *nextEvidence.firstUsedPercent > quotaResetNearZeroPercent {
		return false
	}
	return previousEvidence.isStalePollutionFragment()
}

func structurallyCollapsibleEarlyResetFragment(previous, next model.AccountQuotaCycle) bool {
	return previous.EndReason == "early_reset" && previous.ActualEndMS != nil &&
		absInt64(*previous.ActualEndMS-next.ActualStartMS) <= quotaBoundaryJitterMS &&
		previous.ScheduledStartMS != nil && previous.ScheduledEndMS != nil &&
		next.ScheduledStartMS != nil && next.ScheduledEndMS != nil &&
		previous.DurationSeconds != nil && next.DurationSeconds != nil &&
		*previous.DurationSeconds == *next.DurationSeconds &&
		next.ActualStartMS < *previous.ScheduledEndMS
}

func quotaCycleEvidencePreferred(
	candidate model.AccountQuotaCycle,
	candidateEvidence quotaCycleEvidence,
	current model.AccountQuotaCycle,
	currentEvidence quotaCycleEvidence,
) bool {
	if candidateEvidence.confirmed != currentEvidence.confirmed {
		return candidateEvidence.confirmed
	}
	if candidateEvidence.onlyProvisional != currentEvidence.onlyProvisional {
		return !candidateEvidence.onlyProvisional
	}
	candidateAccuracy := boundaryAccuracyValue(candidate.BoundaryAccuracy)
	currentAccuracy := boundaryAccuracyValue(current.BoundaryAccuracy)
	if candidateAccuracy != currentAccuracy {
		return candidateAccuracy > currentAccuracy
	}
	if candidateEvidence.confirmedAtMS != currentEvidence.confirmedAtMS {
		if candidateEvidence.confirmedAtMS == 0 {
			return false
		}
		if currentEvidence.confirmedAtMS == 0 {
			return true
		}
		return candidateEvidence.confirmedAtMS < currentEvidence.confirmedAtMS
	}
	return candidate.ActualStartMS < current.ActualStartMS
}

func copyFloat64(value *float64) *float64 {
	if value == nil {
		return nil
	}
	result := *value
	return &result
}

func activationStart(snapshot model.AccountQuotaSnapshot, fallback int64) int64 {
	if snapshot.CycleStartMS != nil && *snapshot.CycleStartMS > 0 {
		return *snapshot.CycleStartMS
	}
	return fallback
}

func activationAccuracy(snapshot model.AccountQuotaSnapshot) string {
	if snapshot.CycleStartMS == nil {
		return "estimated"
	}
	return snapshot.BoundaryAccuracy
}

func cycleMatchesSnapshot(cycle model.AccountQuotaCycle, snapshot model.AccountQuotaSnapshot) bool {
	if cycle.ScheduledEndMS == nil || cycle.DurationSeconds == nil || snapshot.CycleEndMS == nil || snapshot.DurationSeconds == nil {
		return false
	}
	return *cycle.DurationSeconds == *snapshot.DurationSeconds &&
		absInt64(*cycle.ScheduledEndMS-*snapshot.CycleEndMS) <= quotaBoundaryJitterMS
}

func preferredAccuracy(current, next string) string {
	rank := func(value string) int {
		switch value {
		case "exact":
			return 3
		case "derived":
			return 2
		case "estimated":
			return 1
		default:
			return 0
		}
	}
	if rank(next) > rank(current) {
		return next
	}
	return current
}

func providerCycleKey(snapshot model.AccountQuotaSnapshot) string {
	return fmt.Sprintf("%d:%d:%d", *snapshot.CycleStartMS, *snapshot.CycleEndMS, *snapshot.DurationSeconds)
}

const (
	anchoredZeroCycleKeySuffix = ":anchored-zero"
	observationCycleKeyMarker  = ":observation:"
)

func cycleKeyWithoutAnchor(key string) string {
	return strings.TrimSuffix(key, anchoredZeroCycleKeySuffix)
}

func canonicalProviderCycleKey(key string) string {
	base := cycleKeyWithoutAnchor(key)
	index := strings.LastIndex(base, observationCycleKeyMarker)
	if index < 0 {
		return base
	}
	suffix := base[index+len(observationCycleKeyMarker):]
	if suffix == "" {
		return base
	}
	for i := 0; i < len(suffix); i++ {
		if suffix[i] < '0' || suffix[i] > '9' {
			return base
		}
	}
	return base[:index]
}

// SameProviderCycleKey compares nonempty cycle keys across credential eras.
func SameProviderCycleKey(left, right string) bool {
	return left != "" && right != "" && canonicalProviderCycleKey(left) == canonicalProviderCycleKey(right)
}
func hasAnchoredZeroCycleKey(key string) bool {
	return strings.HasSuffix(key, anchoredZeroCycleKeySuffix)
}

func storedProviderCycleKey(key string, snapshot model.AccountQuotaSnapshot) string {
	// Only mark the narrow case where the write-time relative clock confirms a
	// zero window the historical heuristic would otherwise label provisional.
	if !hasAnchoredZeroCycleKey(key) && isPassiveZeroCodexSnapshot(snapshot) && isConfirmedLifecycleBoundary(snapshot) &&
		snapshot.ResetAfterSeconds != nil && *snapshot.ResetAfterSeconds > 0 &&
		*snapshot.CycleStartMS >= snapshot.ObservedAtMS-quotaProvisionalStartJitterMS {
		return key + anchoredZeroCycleKeySuffix
	}
	return key
}

func availableProviderCycleKey(ctx context.Context, tx *sql.Tx, activationID, cycleID, observationID int64, key string) (string, error) {
	var taken bool
	if err := tx.QueryRowContext(ctx, `select exists(select 1 from account_quota_cycles
		where activation_id = ? and provider_cycle_key = ? and id <> ?)`, activationID, key, cycleID).Scan(&taken); err != nil {
		return "", err
	}
	if !taken {
		return key, nil
	}
	// A closed reset fragment or repaired cycle can already use this geometry.
	// Give this lifecycle transition a distinct key without replacing history.
	alternate := fmt.Sprintf("%s%s%d", canonicalProviderCycleKey(key), observationCycleKeyMarker, observationID)
	if hasAnchoredZeroCycleKey(key) {
		alternate += anchoredZeroCycleKeySuffix
	}
	return alternate, nil
}

func windowIdentity(providerWindowID, scopeFingerprint string) string {
	return providerWindowID + "\x00" + scopeFingerprint
}

func absInt64(value int64) int64 {
	if value < 0 {
		return -value
	}
	return value
}
