package quotasnapshot

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
)

const (
	defaultCandidateLimit            = 1000
	candidateRowsPerSource           = 8
	LegacySnapshotMigrationName      = "quota_snapshot_lifecycle_v1"
	LegacySnapshotOfflineErrorMarker = "legacy quota observation group exceeds safe batch limit"
	// PreviousCycleOverlapJitterMS matches the lifecycle reader's tolerance for
	// adjacent cycle boundary skew when selecting a closed previous cycle.
	PreviousCycleOverlapJitterMS = quotaPreviousCycleOverlapJitterMS
)

var ErrLegacySnapshotGroupTooLarge = errors.New("legacy quota observation group exceeds online batch limit")

type LegacySnapshotGroupTooLargeError struct {
	Limit int
}

func (e LegacySnapshotGroupTooLargeError) Error() string {
	return fmt.Sprintf("legacy quota observation group exceeds safe batch limit %d; stop Manager Server and run cleanup-derived", e.Limit)
}

func (e LegacySnapshotGroupTooLargeError) Unwrap() error {
	return ErrLegacySnapshotGroupTooLarge
}

type LegacyBackfillResult struct {
	Processed      int
	LastSnapshotID int64
	Pending        bool
	Completed      bool
}

type CyclePlanEvidence struct {
	SnapshotCount    int64
	MissingPlanCount int64
	PlanTypes        []string
}

type EligibleClosedCycleQuery struct {
	WindowID                int64
	CanonicalCurrentStartMS int64
	ExcludeProviderCycleKey string
	ValidFromMS             *int64
	ValidUntilMS            *int64
}

type Repository interface {
	InsertObservationWrites(ctx context.Context, writes []model.AccountQuotaObservationWrite) error
	ListCandidates(ctx context.Context, accountKey, provider string, limit int) ([]model.AccountQuotaSnapshot, error)
	ListCandidatesBounded(ctx context.Context, accountKey, provider string, minObservedMS, maxObservedMS *int64, limit int) ([]model.AccountQuotaSnapshot, error)
	ListWindowStates(ctx context.Context, accountKey, provider string) ([]model.AccountQuotaWindowState, error)
	ListWindowStatesAsOf(ctx context.Context, accountKey, provider string, minObservedMS, maxObservedMS *int64) ([]model.AccountQuotaWindowState, error)
	ListLegacyCodexWorkspaceWindowStates(ctx context.Context, accountKey, provider string) ([]model.AccountQuotaWindowState, error)
	ListCyclePlanEvidence(ctx context.Context, cycleIDs []int64) (map[int64]CyclePlanEvidence, error)
	ListEligibleClosedCyclesByWindow(ctx context.Context, queries []EligibleClosedCycleQuery) (map[int64]model.AccountQuotaCycle, error)
	ProjectQuotaWindows(ctx context.Context, queries []QuotaProjectionQuery) (map[QuotaProjectionQuery]QuotaProjection, error)
	ProjectQuotaWindowsWithOptions(ctx context.Context, queries []QuotaProjectionQuery, opts QuotaProjectionOptions) (map[QuotaProjectionQuery]QuotaProjection, error)
	LatestCompleteObservationAtByInventoryScope(ctx context.Context, accountKey, provider string) (map[string]int64, error)
	LatestCompleteObservationAtByInventoryScopeBounded(ctx context.Context, accountKey, provider string, minObservedMS, maxObservedMS *int64) (map[string]int64, error)
}

type repository struct {
	db                   *sql.DB
	canonicalCache       *canonicalRecoveryCache
	unassignedIndexMu    sync.RWMutex
	unassignedIndexReady bool
}

func New(db *sql.DB) Repository {
	return &repository{
		db:             db,
		canonicalCache: newCanonicalRecoveryCache(16384),
	}
}

func (r *repository) hasUnassignedWindowIndex(ctx context.Context) bool {
	r.unassignedIndexMu.RLock()
	ready := r.unassignedIndexReady
	r.unassignedIndexMu.RUnlock()
	if ready {
		return true
	}
	if hasQuotaSnapshotUnassignedIndex(ctx, r.db) {
		r.unassignedIndexMu.Lock()
		r.unassignedIndexReady = true
		r.unassignedIndexMu.Unlock()
		return true
	}
	return false
}

func hasQuotaSnapshotUnassignedIndex(ctx context.Context, db *sql.DB) bool {
	if db == nil {
		return false
	}
	var name string
	err := db.QueryRowContext(
		ctx,
		`select name from sqlite_master where type = 'index' and name = 'idx_quota_snapshots_unassigned_window_observed'`,
	).Scan(&name)
	return err == nil && name != ""
}

// ScopeFingerprint returns the canonical identity for one provider quota
// window scope. It is shared by live writes and the legacy snapshot backfill so
// upgraded rows continue in the same logical-window lifecycle.
func ScopeFingerprint(kind, key string, modelIDs []string) string {
	normalizedModels := make([]string, 0, len(modelIDs))
	seenModels := make(map[string]struct{}, len(modelIDs))
	for _, modelID := range modelIDs {
		normalized := strings.ToLower(strings.TrimSpace(modelID))
		if normalized == "" {
			continue
		}
		if _, exists := seenModels[normalized]; exists {
			continue
		}
		seenModels[normalized] = struct{}{}
		normalizedModels = append(normalizedModels, normalized)
	}
	sort.Strings(normalizedModels)
	payload := strings.Join([]string{
		strings.ToLower(strings.TrimSpace(kind)),
		strings.ToLower(strings.TrimSpace(key)),
		strings.Join(normalizedModels, "\x00"),
	}, "\x00")
	return fmt.Sprintf("%x", sha256.Sum256([]byte(payload)))
}

// BackfillLegacySnapshotsBatch attaches one complete pre-lifecycle observation
// group per transaction. Partial inventory is intentional: migration must not
// infer provider removals that were never observed by the legacy writer.
func BackfillLegacySnapshotsBatch(ctx context.Context, db *sql.DB, maxGroupSize int) (LegacyBackfillResult, error) {
	if maxGroupSize <= 0 {
		maxGroupSize = 1000
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return LegacyBackfillResult{}, err
	}
	defer func() { _ = tx.Rollback() }()

	firstRows, err := loadLegacySnapshots(ctx, tx, `where observation_id is null
		and `+excludeLegacyCodexWorkspaceSnapshotSQL("")+`
		order by account_key, provider, observed_at_ms,
			case lower(trim(source))
				when 'response_body' then 1
				when 'api_query' then 2
				when 'inspection' then 3
				else 0
			end,
			coalesce(source_observation_id, ''), id
		limit 1`)
	if err != nil {
		return LegacyBackfillResult{}, err
	}
	if len(firstRows) == 0 {
		result := LegacyBackfillResult{Completed: true}
		if err := updateLegacyBackfillState(ctx, tx, result); err != nil {
			return LegacyBackfillResult{}, err
		}
		if err := tx.Commit(); err != nil {
			return LegacyBackfillResult{}, err
		}
		return result, nil
	}
	first := firstRows[0]
	groupWhere := `where observation_id is null
		and ` + excludeLegacyCodexWorkspaceSnapshotSQL("") + `
		and account_key = ? and provider = ? and source = ?
		and coalesce(source_observation_id, '') = ? and observed_at_ms = ?`
	args := []any{first.AccountKey, first.Provider, first.Source, first.SourceObservationID, first.ObservedAtMS}
	if strings.EqualFold(strings.TrimSpace(first.Provider), "xai") {
		operator := "not"
		if first.InventoryScopeKey == "xai:included-free" {
			operator = ""
		}
		groupWhere += ` and ` + operator + ` (
			lower(trim(source)) = 'response_body'
			or lower(trim(provider_window_id)) = 'included-free-rolling-24h'
		)`
	}
	groupWhere += ` order by id limit ?`
	args = append(args, maxGroupSize+1)
	snapshots, err := loadLegacySnapshots(ctx, tx, groupWhere, args...)
	if err != nil {
		return LegacyBackfillResult{}, err
	}
	if len(snapshots) > maxGroupSize {
		return LegacyBackfillResult{}, LegacySnapshotGroupTooLargeError{Limit: maxGroupSize}
	}
	groupKey := strings.Join([]string{
		first.AccountKey,
		first.Provider,
		first.InventoryScopeKey,
		first.Source,
		first.SourceObservationID,
		fmt.Sprintf("%d", first.ObservedAtMS),
	}, "\x00")
	write := model.AccountQuotaObservationWrite{
		Observation: model.AccountQuotaObservation{
			AccountKey:          first.AccountKey,
			Provider:            first.Provider,
			Source:              first.Source,
			SourceObservationID: first.SourceObservationID,
			InventoryScopeKey:   first.InventoryScopeKey,
			InventoryMode:       "partial",
			ObservedAtMS:        first.ObservedAtMS,
			CreatedAtMS:         first.CreatedAtMS,
		},
		Snapshots: snapshots,
	}
	lastSnapshotID := int64(0)
	for _, snapshot := range snapshots {
		if snapshot.CreatedAtMS > write.Observation.CreatedAtMS {
			write.Observation.CreatedAtMS = snapshot.CreatedAtMS
		}
		if snapshot.ID > lastSnapshotID {
			lastSnapshotID = snapshot.ID
		}
	}
	applyLegacyCodexRelationships(write.Snapshots)
	write.Observation.WindowCount = len(write.Snapshots)
	write.Observation.ObservationHash = legacyObservationHash(groupKey, write.Snapshots)
	writes := []model.AccountQuotaObservationWrite{write}
	if err := insertObservationWrites(ctx, tx, writes); err != nil {
		return LegacyBackfillResult{}, err
	}
	processed := writes[0].InsertedSnapshotCount
	var pending int
	if err := tx.QueryRowContext(ctx, `select exists (
		select 1 from account_quota_snapshots
		where observation_id is null and `+excludeLegacyCodexWorkspaceSnapshotSQL("")+` limit 1
	)`).Scan(&pending); err != nil {
		return LegacyBackfillResult{}, err
	}
	result := LegacyBackfillResult{
		Processed:      processed,
		LastSnapshotID: lastSnapshotID,
		Pending:        pending != 0,
		Completed:      pending == 0,
	}
	if err := updateLegacyBackfillState(ctx, tx, result); err != nil {
		return LegacyBackfillResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return LegacyBackfillResult{}, err
	}
	return result, nil
}

type legacySnapshotRows interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func loadLegacySnapshots(ctx context.Context, db legacySnapshotRows, suffix string, args ...any) ([]model.AccountQuotaSnapshot, error) {
	rows, err := db.QueryContext(ctx, `select
		id, account_key, provider, provider_window_id, window_kind, window_mode,
		model_scope_kind, coalesce(model_scope_key, ''), coalesce(model_ids_json, ''),
		source, coalesce(source_observation_id, ''), observed_at_ms,
		boundary_accuracy, cycle_start_ms, cycle_end_ms, duration_seconds,
		used_percent, remaining_percent, used_value, limit_value,
		coalesce(quota_unit, ''), reset_credits_available,
		coalesce(reset_credits_json, ''), coalesce(plan_type, ''), coalesce(window_label, ''), coalesce(description, ''), created_at_ms
		from account_quota_snapshots `+suffix, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]model.AccountQuotaSnapshot, 0)
	for rows.Next() {
		var snapshot model.AccountQuotaSnapshot
		var cycleStart, cycleEnd, duration sql.NullInt64
		var usedPercent, remainingPercent, usedValue, limitValue sql.NullFloat64
		var resetCreditsAvailable sql.NullInt64
		if err := rows.Scan(
			&snapshot.ID,
			&snapshot.AccountKey,
			&snapshot.Provider,
			&snapshot.ProviderWindowID,
			&snapshot.WindowKind,
			&snapshot.WindowMode,
			&snapshot.ModelScopeKind,
			&snapshot.ModelScopeKey,
			&snapshot.ModelIDsJSON,
			&snapshot.Source,
			&snapshot.SourceObservationID,
			&snapshot.ObservedAtMS,
			&snapshot.BoundaryAccuracy,
			&cycleStart,
			&cycleEnd,
			&duration,
			&usedPercent,
			&remainingPercent,
			&usedValue,
			&limitValue,
			&snapshot.QuotaUnit,
			&resetCreditsAvailable,
			&snapshot.ResetCreditsJSON,
			&snapshot.PlanType,
			&snapshot.WindowLabel,
			&snapshot.Description,
			&snapshot.CreatedAtMS,
		); err != nil {
			return nil, err
		}
		snapshot.CycleStartMS = int64Pointer(cycleStart)
		snapshot.CycleEndMS = int64Pointer(cycleEnd)
		snapshot.DurationSeconds = int64Pointer(duration)
		snapshot.UsedPercent = float64Pointer(usedPercent)
		snapshot.RemainingPercent = float64Pointer(remainingPercent)
		snapshot.UsedValue = float64Pointer(usedValue)
		snapshot.LimitValue = float64Pointer(limitValue)
		snapshot.ResetCreditsAvailable = int64Pointer(resetCreditsAvailable)
		snapshot.ScopeFingerprint = ScopeFingerprint(snapshot.ModelScopeKind, snapshot.ModelScopeKey, legacyModelIDs(snapshot.ModelIDsJSON))
		snapshot.ContentHash = legacySnapshotContentHash(snapshot)
		snapshot.InventoryScopeKey = legacyInventoryScopeKey(snapshot)
		result = append(result, snapshot)
	}
	return result, rows.Err()
}

type legacyBackfillStateWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func updateLegacyBackfillState(ctx context.Context, db legacyBackfillStateWriter, result LegacyBackfillResult) error {
	nowMS := time.Now().UnixMilli()
	status := "running"
	finishedAt := any(nil)
	if result.Completed {
		status = "completed"
		finishedAt = nowMS
	}
	_, err := db.ExecContext(ctx, `update usage_data_migrations set
		status = ?, last_event_id = max(last_event_id, ?),
		target_event_id = max(target_event_id, coalesce((select max(id) from account_quota_snapshots), 0)),
		processed_rows = processed_rows + ?, changed_rows = changed_rows + ?,
		started_at_ms = coalesce(started_at_ms, ?), updated_at_ms = ?,
		finished_at_ms = ?, last_error = null where name = ?`,
		status,
		result.LastSnapshotID,
		result.Processed,
		result.Processed,
		nowMS,
		nowMS,
		finishedAt,
		LegacySnapshotMigrationName,
	)
	return err
}

// Legacy Codex quota snapshots were keyed by chatgpt_account_id, which is a
// shared Workspace identifier for Team/Business credentials. They cannot be
// attributed to a member after the fact. Keep those derived rows as orphaned
// evidence: do not attach them to the lifecycle graph or expose them through
// the normal quota readers. The key kind is intentionally matched as a
// segment, rather than by decoding the opaque value, so this remains valid for
// every v3 codex-account key without adding schema or a mapping table. Do not
// require provider='codex' here: old derived rows can have incomplete provider
// metadata, and the opaque key kind is the stronger evidence that this is the
// un-attributable workspace-level bucket.
func excludeLegacyCodexWorkspaceSnapshotSQL(alias string) string {
	column := func(name string) string {
		if alias == "" {
			return name
		}
		return alias + "." + name
	}
	return "not (instr(coalesce(" + column("account_key") + ", ''), ':codex-account:') > 0)"
}

func RecordLegacyBackfillFailure(ctx context.Context, db *sql.DB, migrationErr error) error {
	if migrationErr == nil {
		return nil
	}
	nowMS := time.Now().UnixMilli()
	status := "failed"
	finishedAt := any(nowMS)
	if errors.Is(migrationErr, ErrLegacySnapshotGroupTooLarge) {
		status = "offline_required"
		finishedAt = nil
	}
	_, err := db.ExecContext(ctx, `update usage_data_migrations set
		status = ?, started_at_ms = coalesce(started_at_ms, ?),
		updated_at_ms = ?, finished_at_ms = ?, last_error = ? where name = ?`,
		status,
		nowMS,
		nowMS,
		finishedAt,
		migrationErr.Error(),
		LegacySnapshotMigrationName,
	)
	return err
}

// InventoryScopeKey returns the canonical provider inventory scope shared by
// live evidence and legacy snapshot backfills.
func InventoryScopeKey(provider string) string {
	if strings.EqualFold(strings.TrimSpace(provider), "codex") {
		return "codex:rate-limits"
	}
	return strings.ToLower(strings.TrimSpace(provider)) + ":quota-windows"
}

func legacyInventoryScopeKey(snapshot model.AccountQuotaSnapshot) string {
	if strings.EqualFold(strings.TrimSpace(snapshot.Provider), "xai") &&
		(strings.EqualFold(strings.TrimSpace(snapshot.Source), "response_body") ||
			strings.EqualFold(strings.TrimSpace(snapshot.ProviderWindowID), "included-free-rolling-24h")) {
		return "xai:included-free"
	}
	return InventoryScopeKey(snapshot.Provider)
}

func legacyModelIDs(raw string) []string {
	var result []string
	if json.Unmarshal([]byte(raw), &result) != nil {
		return nil
	}
	return result
}

func legacySnapshotContentHash(snapshot model.AccountQuotaSnapshot) string {
	payload, _ := json.Marshal(struct {
		ProviderWindowID string
		WindowKind       string
		WindowMode       string
		ScopeFingerprint string
		CycleStartMS     *int64
		CycleEndMS       *int64
		DurationSeconds  *int64
		UsedPercent      *float64
		RemainingPercent *float64
		UsedValue        *float64
		LimitValue       *float64
		QuotaUnit        string
		PlanType         string
	}{
		ProviderWindowID: snapshot.ProviderWindowID,
		WindowKind:       snapshot.WindowKind,
		WindowMode:       snapshot.WindowMode,
		ScopeFingerprint: snapshot.ScopeFingerprint,
		CycleStartMS:     snapshot.CycleStartMS,
		CycleEndMS:       snapshot.CycleEndMS,
		DurationSeconds:  snapshot.DurationSeconds,
		UsedPercent:      snapshot.UsedPercent,
		RemainingPercent: snapshot.RemainingPercent,
		UsedValue:        snapshot.UsedValue,
		LimitValue:       snapshot.LimitValue,
		QuotaUnit:        snapshot.QuotaUnit,
		PlanType:         snapshot.PlanType,
	})
	return fmt.Sprintf("%x", sha256.Sum256(payload))
}

func legacyObservationHash(groupKey string, snapshots []model.AccountQuotaSnapshot) string {
	identities := make([]string, 0, len(snapshots))
	for _, snapshot := range snapshots {
		identities = append(identities, fmt.Sprintf("%d:%s", snapshot.ID, snapshot.ContentHash))
	}
	sort.Strings(identities)
	payload := "legacy-quota-snapshot\x00" + groupKey + "\x00" + strings.Join(identities, "\x00")
	return fmt.Sprintf("%x", sha256.Sum256([]byte(payload)))
}

func applyLegacyCodexRelationships(snapshots []model.AccountQuotaSnapshot) {
	type familyContainer struct {
		weeklyID  string
		monthlyID string
	}
	containersByFamily := make(map[string]familyContainer)
	weeklyByScope := make(map[string][]string)
	for _, snapshot := range snapshots {
		if snapshot.Provider != "codex" {
			continue
		}
		if snapshot.WindowKind == "weekly" {
			weeklyByScope[snapshot.ScopeFingerprint] = append(
				weeklyByScope[snapshot.ScopeFingerprint],
				snapshot.ProviderWindowID,
			)
		}
		family, role, ok := codexWindowFamilyRole(snapshot.ProviderWindowID)
		if !ok || (role != "weekly" && role != "monthly") {
			continue
		}
		key := snapshot.ScopeFingerprint + "\x00" + family
		container := containersByFamily[key]
		if role == "weekly" {
			container.weeklyID = snapshot.ProviderWindowID
		} else {
			container.monthlyID = snapshot.ProviderWindowID
		}
		containersByFamily[key] = container
	}
	for index := range snapshots {
		snapshot := &snapshots[index]
		if snapshot.Provider != "codex" || snapshot.WindowKind != "five_hour" {
			continue
		}
		if family, role, ok := codexWindowFamilyRole(snapshot.ProviderWindowID); ok && role == "five-hour" {
			container := containersByFamily[snapshot.ScopeFingerprint+"\x00"+family]
			containerID := container.weeklyID
			if containerID == "" {
				containerID = container.monthlyID
			}
			if containerID != "" {
				snapshot.RelationshipKind = "concurrent_subwindow"
				snapshot.ContainerWindowID = containerID
				continue
			}
		}
		containers := weeklyByScope[snapshot.ScopeFingerprint]
		if len(containers) != 1 {
			continue
		}
		snapshot.RelationshipKind = "concurrent_subwindow"
		snapshot.ContainerWindowID = containers[0]
	}
}

func codexWindowFamilyRole(providerWindowID string) (string, string, bool) {
	id := strings.TrimSpace(providerWindowID)
	switch id {
	case "five-hour", "weekly", "monthly":
		return "main", id, true
	case "code-review-five-hour":
		return "code-review", "five-hour", true
	case "code-review-weekly":
		return "code-review", "weekly", true
	case "code-review-monthly":
		return "code-review", "monthly", true
	}
	for _, role := range []string{"five-hour", "weekly", "monthly"} {
		marker := "-" + role + "-"
		position := strings.LastIndex(id, marker)
		if position <= 0 {
			continue
		}
		index := id[position+len(marker):]
		if index == "" {
			continue
		}
		if _, err := strconv.Atoi(index); err != nil {
			continue
		}
		return id[:position] + "\x00" + index, role, true
	}
	return "", "", false
}

func (r *repository) ListCandidates(ctx context.Context, accountKey, provider string, limit int) ([]model.AccountQuotaSnapshot, error) {
	return r.listCandidates(ctx, accountKey, provider, nil, nil, limit)
}

func (r *repository) ListCandidatesBounded(
	ctx context.Context,
	accountKey, provider string,
	minObservedMS, maxObservedMS *int64,
	limit int,
) ([]model.AccountQuotaSnapshot, error) {
	return r.listCandidates(ctx, accountKey, provider, minObservedMS, maxObservedMS, limit)
}

func (r *repository) listCandidates(
	ctx context.Context,
	accountKey, provider string,
	minObservedMS, maxObservedMS *int64,
	limit int,
) ([]model.AccountQuotaSnapshot, error) {
	if limit <= 0 {
		limit = defaultCandidateLimit
	}
	if minObservedMS != nil && maxObservedMS != nil && *minObservedMS > *maxObservedMS {
		return []model.AccountQuotaSnapshot{}, nil
	}
	where := []string{
		`s.account_key = ?`,
		`s.provider = ?`,
		excludeLegacyCodexWorkspaceSnapshotSQL("s"),
		`(s.observation_id is null or (s.logical_window_id is not null and observation.lifecycle_applied = 1))`,
		`not (
			s.cycle_id is null
			and s.provider = 'codex'
			and s.source = 'response_header'
			and s.cycle_end_ms is not null
			and s.duration_seconds is not null
			and exists (
				select 1 from account_quota_cycles ac
				where ac.activation_id = s.activation_id
					and ac.state = 'active'
					and ac.scheduled_end_ms is not null
					and ac.duration_seconds = s.duration_seconds
					and s.cycle_end_ms < ac.scheduled_end_ms - 60000
			)
		)`,
	}
	args := []any{strings.TrimSpace(accountKey), strings.TrimSpace(provider)}
	if minObservedMS != nil {
		where = append(where, `s.observed_at_ms >= ?`)
		args = append(args, *minObservedMS)
	}
	if maxObservedMS != nil {
		where = append(where, `s.observed_at_ms <= ?`)
		args = append(args, *maxObservedMS)
	}
	args = append(args, candidateRowsPerSource, limit)
	rows, err := r.db.QueryContext(ctx, `with ranked as (
	select
		s.id, coalesce(s.observation_id, 0) as observation_id,
		coalesce(s.logical_window_id, 0) as logical_window_id,
		coalesce(s.activation_id, 0) as activation_id,
		coalesce(s.cycle_id, 0) as cycle_id,
		s.account_key, s.provider, s.provider_window_id, s.window_kind, s.window_mode,
		s.model_scope_kind, coalesce(s.model_scope_key, '') as model_scope_key,
		coalesce(s.model_ids_json, '') as model_ids_json,
		coalesce(s.scope_fingerprint, '') as scope_fingerprint,
		coalesce(s.content_hash, '') as content_hash,
		s.source, coalesce(s.source_observation_id, '') as source_observation_id, s.observed_at_ms,
		s.boundary_accuracy, s.cycle_start_ms, s.cycle_end_ms, s.duration_seconds,
		s.used_percent, s.remaining_percent, s.used_value, s.limit_value,
		coalesce(s.quota_unit, '') as quota_unit, s.reset_credits_available,
		coalesce(s.reset_credits_json, '') as reset_credits_json,
		coalesce(s.plan_type, '') as plan_type,
		coalesce(s.window_label, '') as window_label, coalesce(s.description, '') as description, s.created_at_ms,
		row_number() over (
			partition by coalesce(
				cast(s.logical_window_id as text),
				'legacy:' || s.provider_window_id || char(0) || s.model_scope_kind ||
				char(0) || coalesce(s.model_scope_key, '') || char(0) ||
				coalesce(s.model_ids_json, '')
			), s.source,
			case when s.provider = 'claude' and s.model_scope_kind = 'all' and s.provider_window_id in ('five-hour', 'seven-day')
				then 2 * (s.cycle_end_ms is not null) + (s.used_percent is not null or s.remaining_percent is not null or s.used_value is not null or s.limit_value is not null)
				else 0 end
			order by s.observed_at_ms desc, s.id desc
		) as source_rank
		from account_quota_snapshots s
		left join account_quota_observations observation on observation.id = s.observation_id
		where `+strings.Join(where, "\n\t\t\tand ")+`
	)
	select
		ranked.id, ranked.observation_id, ranked.logical_window_id,
		ranked.activation_id, ranked.cycle_id,
		ranked.account_key, ranked.provider, ranked.provider_window_id, ranked.window_kind, ranked.window_mode,
		ranked.model_scope_kind, ranked.model_scope_key, ranked.model_ids_json,
		ranked.scope_fingerprint, ranked.content_hash,
		ranked.source, ranked.source_observation_id, ranked.observed_at_ms,
		ranked.boundary_accuracy, ranked.cycle_start_ms, ranked.cycle_end_ms, ranked.duration_seconds,
		ranked.used_percent, ranked.remaining_percent, ranked.used_value, ranked.limit_value,
		ranked.quota_unit, ranked.reset_credits_available,
		ranked.reset_credits_json, ranked.plan_type, ranked.window_label, ranked.description, ranked.created_at_ms
	from ranked
	left join account_quota_windows window on window.id = ranked.logical_window_id
	where ranked.source_rank <= ?
	order by case when ranked.observation_id = 0 then 0 else case coalesce(window.availability, 'inactive') when 'active' then 0 when 'pending_absent' then 1 else 2 end end,
		ranked.source_rank, ranked.observed_at_ms desc, ranked.id desc
	limit ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]model.AccountQuotaSnapshot, 0)
	for rows.Next() {
		var item model.AccountQuotaSnapshot
		var cycleStart, cycleEnd, duration sql.NullInt64
		var usedPercent, remainingPercent, usedValue, limitValue sql.NullFloat64
		var resetCreditsAvailable sql.NullInt64
		if err := rows.Scan(
			&item.ID,
			&item.ObservationID,
			&item.LogicalWindowID,
			&item.ActivationID,
			&item.CycleID,
			&item.AccountKey,
			&item.Provider,
			&item.ProviderWindowID,
			&item.WindowKind,
			&item.WindowMode,
			&item.ModelScopeKind,
			&item.ModelScopeKey,
			&item.ModelIDsJSON,
			&item.ScopeFingerprint,
			&item.ContentHash,
			&item.Source,
			&item.SourceObservationID,
			&item.ObservedAtMS,
			&item.BoundaryAccuracy,
			&cycleStart,
			&cycleEnd,
			&duration,
			&usedPercent,
			&remainingPercent,
			&usedValue,
			&limitValue,
			&item.QuotaUnit,
			&resetCreditsAvailable,
			&item.ResetCreditsJSON,
			&item.PlanType,
			&item.WindowLabel,
			&item.Description,
			&item.CreatedAtMS,
		); err != nil {
			return nil, err
		}
		item.CycleStartMS = int64Pointer(cycleStart)
		item.CycleEndMS = int64Pointer(cycleEnd)
		item.DurationSeconds = int64Pointer(duration)
		item.UsedPercent = float64Pointer(usedPercent)
		item.RemainingPercent = float64Pointer(remainingPercent)
		item.UsedValue = float64Pointer(usedValue)
		item.LimitValue = float64Pointer(limitValue)
		item.ResetCreditsAvailable = int64Pointer(resetCreditsAvailable)
		items = append(items, item)
	}
	return items, rows.Err()
}

func (r *repository) ListCyclePlanEvidence(ctx context.Context, cycleIDs []int64) (map[int64]CyclePlanEvidence, error) {
	uniqueIDs := make([]int64, 0, len(cycleIDs))
	seen := make(map[int64]struct{}, len(cycleIDs))
	for _, cycleID := range cycleIDs {
		if cycleID <= 0 {
			continue
		}
		if _, exists := seen[cycleID]; exists {
			continue
		}
		seen[cycleID] = struct{}{}
		uniqueIDs = append(uniqueIDs, cycleID)
	}
	if len(uniqueIDs) == 0 {
		return map[int64]CyclePlanEvidence{}, nil
	}
	sort.Slice(uniqueIDs, func(i, j int) bool { return uniqueIDs[i] < uniqueIDs[j] })
	placeholders := make([]string, len(uniqueIDs))
	args := make([]any, len(uniqueIDs))
	for index, cycleID := range uniqueIDs {
		placeholders[index] = "?"
		args[index] = cycleID
	}
	rows, err := r.db.QueryContext(ctx, `select
		cycle_id, lower(trim(coalesce(plan_type, ''))) as normalized_plan_type, count(*)
		from account_quota_snapshots
		where cycle_id in (`+strings.Join(placeholders, ",")+`)
		group by cycle_id, normalized_plan_type
		order by cycle_id, normalized_plan_type`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	evidenceByCycle := make(map[int64]CyclePlanEvidence, len(uniqueIDs))
	for rows.Next() {
		var cycleID, count int64
		var planType string
		if err := rows.Scan(&cycleID, &planType, &count); err != nil {
			return nil, err
		}
		evidence := evidenceByCycle[cycleID]
		evidence.SnapshotCount += count
		if planType == "" {
			evidence.MissingPlanCount += count
		} else {
			evidence.PlanTypes = append(evidence.PlanTypes, planType)
		}
		evidenceByCycle[cycleID] = evidence
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return evidenceByCycle, nil
}

const closedCycleObservationJoins = `
	left join account_quota_observations first_obs on first_obs.id = candidate.first_observation_id
	left join account_quota_observations last_obs on last_obs.id = candidate.last_observation_id`

// The writer sets last_observation_id to the observation that closes a cycle,
// even when the effective end is backdated. Null references keep legacy rows
// readable using their effective timestamps alone.
const closedCycleAsOfFilter = `candidate.actual_start_ms <= ?
	and (candidate.first_observation_id is null or first_obs.observed_at_ms <= ?)
	and candidate.actual_end_ms <= ?
	and (candidate.last_observation_id is null or last_obs.observed_at_ms <= ?)`

func previousCycleModeBarrierSQL(bounded bool) string {
	var join, observationFilter string
	if bounded {
		join = `left join account_quota_observations barrier_obs on barrier_obs.id = barrier.last_observation_id`
		observationFilter = `and (barrier.last_observation_id is null or barrier_obs.observed_at_ms <= ?)`
	}
	return `not exists (
		select 1 from account_quota_cycles barrier ` + join + `
		where barrier.activation_id = candidate.activation_id
			and barrier.end_reason = 'mode_changed'
			and barrier.actual_end_ms >= candidate.actual_start_ms
			and barrier.actual_end_ms <= ?
			` + observationFilter + `
	)`
}

func (r *repository) ListEligibleClosedCyclesByWindow(ctx context.Context, queries []EligibleClosedCycleQuery) (map[int64]model.AccountQuotaCycle, error) {
	unique := make([]EligibleClosedCycleQuery, 0, len(queries))
	seen := make(map[int64]struct{}, len(queries))
	for _, query := range queries {
		if query.WindowID <= 0 || query.CanonicalCurrentStartMS <= 0 {
			continue
		}
		if query.ValidFromMS != nil && query.ValidUntilMS != nil && *query.ValidFromMS > *query.ValidUntilMS {
			continue
		}
		if _, exists := seen[query.WindowID]; exists {
			continue
		}
		seen[query.WindowID] = struct{}{}
		unique = append(unique, query)
	}
	if len(unique) == 0 {
		return map[int64]model.AccountQuotaCycle{}, nil
	}
	sort.Slice(unique, func(i, j int) bool { return unique[i].WindowID < unique[j].WindowID })

	result := make(map[int64]model.AccountQuotaCycle, len(unique))
	for _, query := range unique {
		overlapCutoffMS := previousCycleOverlapCutoffMS(query.CanonicalCurrentStartMS)
		activationJoin := `a.window_id = w.id and a.generation = w.generation`
		var cycleObservationJoins string
		bounded := query.ValidUntilMS != nil
		args := make([]any, 0, 13)
		if bounded {
			activationJoin = `a.id = (
				select act.id
				from account_quota_window_activations act
				left join account_quota_observations act_obs on act_obs.id = act.activate_observation_id
				where act.window_id = w.id and act.activated_at_ms <= ?
					and (act.activate_observation_id is null or act_obs.observed_at_ms <= ?)
				order by act.generation desc, act.id desc
				limit 1
			)`
			args = append(args, *query.ValidUntilMS, *query.ValidUntilMS)
			cycleObservationJoins = closedCycleObservationJoins
		}
		where := []string{
			`candidate.activation_id = a.id`,
			`candidate.actual_end_ms is not null`,
			`candidate.actual_end_ms > candidate.actual_start_ms`,
			`candidate.actual_start_ms > 0`,
			`candidate.actual_start_ms < ?`,
			`candidate.actual_end_ms <= ?`,
			`coalesce(candidate.end_reason, '') <> 'mode_changed'`,
		}
		args = append(args, query.CanonicalCurrentStartMS, overlapCutoffMS)
		if bounded {
			cutoffMS := *query.ValidUntilMS
			where = append(where, closedCycleAsOfFilter)
			args = append(args, cutoffMS, cutoffMS, cutoffMS, cutoffMS)
		}
		if query.ValidFromMS != nil {
			where = append(where, `candidate.actual_end_ms >= ?`)
			args = append(args, *query.ValidFromMS)
		}
		if query.ExcludeProviderCycleKey != "" {
			key := canonicalProviderCycleKey(query.ExcludeProviderCycleKey)
			where = append(where, `candidate.provider_cycle_key not in (?, ?) and candidate.provider_cycle_key not like ?`)
			args = append(args, key, key+anchoredZeroCycleKeySuffix, key+observationCycleKeyMarker+"%")
		}
		where = append(where, previousCycleModeBarrierSQL(bounded))
		if bounded {
			cutoffMS := *query.ValidUntilMS
			args = append(args, min(query.CanonicalCurrentStartMS, cutoffMS), cutoffMS)
		} else {
			args = append(args, query.CanonicalCurrentStartMS)
		}
		args = append(args, query.WindowID)
		cycle, err := scanCycle(r.db.QueryRowContext(ctx, `select
		c.id, c.activation_id, c.provider_cycle_key, c.state,
		c.scheduled_start_ms, c.scheduled_end_ms, c.actual_start_ms,
		c.actual_end_ms, c.duration_seconds, c.boundary_accuracy,
		coalesce(c.end_reason, ''), c.first_observation_id,
		c.last_observation_id, c.parent_cycle_id,
		c.created_at_ms, c.updated_at_ms
		from account_quota_windows w
		join account_quota_window_activations a
			on `+activationJoin+`
		join account_quota_cycles c
			on c.id = (
				select candidate.id
				from account_quota_cycles candidate `+cycleObservationJoins+`
				where `+strings.Join(where, "\n\t\t\t\t\tand ")+`
				order by candidate.actual_start_ms desc, candidate.id desc
				limit 1
			)
		where w.id = ?
			and `+excludeLegacyCodexWorkspaceSnapshotSQL("w"), args...))
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		result[query.WindowID] = cycle
	}
	return result, nil
}

type activationAsOfRow struct {
	id              int64
	generation      int
	deactivatedAtMS *int64
}

func previousCycleOverlapCutoffMS(canonicalCurrentStartMS int64) int64 {
	if canonicalCurrentStartMS > math.MaxInt64-quotaPreviousCycleOverlapJitterMS {
		return math.MaxInt64
	}
	return canonicalCurrentStartMS + quotaPreviousCycleOverlapJitterMS
}

// ListWindowStatesAsOf returns read-only window lifecycle states reconstructed
// as of maxObservedMS. When maxObservedMS is nil it delegates to
// ListWindowStates.
func (r *repository) ListWindowStatesAsOf(
	ctx context.Context,
	accountKey, provider string,
	minObservedMS, maxObservedMS *int64,
) ([]model.AccountQuotaWindowState, error) {
	if maxObservedMS == nil {
		return r.ListWindowStates(ctx, accountKey, provider)
	}
	if minObservedMS != nil && *minObservedMS > *maxObservedMS {
		return []model.AccountQuotaWindowState{}, nil
	}
	cutoffMS := *maxObservedMS
	rows, err := r.db.QueryContext(ctx, `select
		id, account_key, provider, provider_window_id, window_kind, window_mode,
		model_scope_kind, coalesce(model_scope_key, ''), coalesce(model_ids_json, ''),
		scope_fingerprint, inventory_scope_key, coalesce(relationship_kind, ''),
		coalesce(container_provider_window_id, ''), availability, generation,
		first_seen_at_ms, last_seen_at_ms, missing_since_ms, deactivated_at_ms
		from account_quota_windows
		where account_key = ? and provider = ?
			and first_seen_at_ms <= ?
			and `+excludeLegacyCodexWorkspaceSnapshotSQL("")+`
		order by updated_at_ms desc, id desc`,
		strings.TrimSpace(accountKey), strings.TrimSpace(provider), cutoffMS,
	)
	if err != nil {
		return nil, err
	}
	rawStates := make([]model.AccountQuotaWindowState, 0)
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
		rawStates = append(rawStates, state)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	result := make([]model.AccountQuotaWindowState, 0, len(rawStates))
	for _, state := range rawStates {
		act, actErr := latestActivationAsOf(ctx, r.db, state.ID, cutoffMS)
		if errors.Is(actErr, sql.ErrNoRows) {
			continue
		}
		if actErr != nil {
			return nil, actErr
		}
		state.Generation = act.generation
		state.ActivationID = act.id
		state.CurrentCycle = nil
		state.PreviousCycle = nil

		maxObs, obsErr := latestWindowObservedAtAsOf(ctx, r.db, state.ID, cutoffMS)
		if obsErr != nil {
			return nil, obsErr
		}
		if maxObs.Valid {
			state.LastSeenAtMS = maxObs.Int64
		} else if state.LastSeenAtMS > cutoffMS {
			state.LastSeenAtMS = state.FirstSeenAtMS
		}

		if act.deactivatedAtMS != nil {
			state.Availability = "inactive"
			state.DeactivatedAtMS = act.deactivatedAtMS
			if state.MissingSinceMS != nil && *state.MissingSinceMS > cutoffMS {
				state.MissingSinceMS = nil
			}
			result = append(result, state)
			continue
		}

		state.DeactivatedAtMS = nil
		if state.MissingSinceMS != nil && *state.MissingSinceMS <= cutoffMS {
			state.Availability = "pending_absent"
		} else {
			state.MissingSinceMS = nil
			state.Availability = "active"
		}

		cycle, cycleErr := latestCycleStartedAsOf(ctx, r.db, act.id, cutoffMS)
		if cycleErr != nil && !errors.Is(cycleErr, sql.ErrNoRows) {
			return nil, cycleErr
		}
		if cycleErr == nil {
			if cycle.ActualEndMS != nil {
				if cycle.EndReason != "mode_changed" && *cycle.ActualEndMS > cycle.ActualStartMS {
					copied := cycle
					state.PreviousCycle = &copied
				}
			} else {
				state.CurrentCycle = &cycle
				prev, prevErr := latestClosedCycleBeforeAsOf(ctx, r.db, act.id, cycle.ActualStartMS, cutoffMS)
				if prevErr != nil && !errors.Is(prevErr, sql.ErrNoRows) {
					return nil, prevErr
				}
				if prevErr == nil {
					state.PreviousCycle = &prev
				}
			}
		}
		result = append(result, state)
	}
	return result, nil
}

func latestActivationAsOf(ctx context.Context, db *sql.DB, windowID, cutoffMS int64) (activationAsOfRow, error) {
	var row activationAsOfRow
	var deactivatedAt sql.NullInt64
	err := db.QueryRowContext(ctx, `select a.id, a.generation,
		case when a.deactivated_at_ms <= ?
			and (a.deactivate_observation_id is null or deact_obs.observed_at_ms <= ?)
			then a.deactivated_at_ms end
		from account_quota_window_activations a
		left join account_quota_observations act_obs on act_obs.id = a.activate_observation_id
		left join account_quota_observations deact_obs on deact_obs.id = a.deactivate_observation_id
		where a.window_id = ? and a.activated_at_ms <= ?
			and (a.activate_observation_id is null or act_obs.observed_at_ms <= ?)
		order by a.generation desc, a.id desc
		limit 1`, cutoffMS, cutoffMS, windowID, cutoffMS, cutoffMS).Scan(&row.id, &row.generation, &deactivatedAt)
	if err != nil {
		return activationAsOfRow{}, err
	}
	row.deactivatedAtMS = int64Pointer(deactivatedAt)
	return row, nil
}

func latestWindowObservedAtAsOf(ctx context.Context, db *sql.DB, windowID, cutoffMS int64) (sql.NullInt64, error) {
	var maxObs sql.NullInt64
	err := db.QueryRowContext(ctx, `select max(s.observed_at_ms)
		from account_quota_snapshots s
		where s.logical_window_id = ?
			and s.observed_at_ms <= ?
			and (s.observation_id is null or exists (
				select 1 from account_quota_observations obs
				where obs.id = s.observation_id and obs.lifecycle_applied = 1
			))`, windowID, cutoffMS).Scan(&maxObs)
	return maxObs, err
}

func latestCycleStartedAsOf(ctx context.Context, db *sql.DB, activationID, cutoffMS int64) (model.AccountQuotaCycle, error) {
	cycle, err := scanCycle(db.QueryRowContext(ctx, `select
		c.id, c.activation_id, c.provider_cycle_key, c.state, c.scheduled_start_ms, c.scheduled_end_ms,
		c.actual_start_ms, case when c.actual_end_ms <= ?
			and (c.last_observation_id is null or last_obs.observed_at_ms <= ?)
			then c.actual_end_ms end, c.duration_seconds, c.boundary_accuracy,
		coalesce(c.end_reason, ''), c.first_observation_id, c.last_observation_id, c.parent_cycle_id,
		c.created_at_ms, c.updated_at_ms
		from account_quota_cycles c
		left join account_quota_observations first_obs on first_obs.id = c.first_observation_id
		left join account_quota_observations last_obs on last_obs.id = c.last_observation_id
		where c.activation_id = ? and c.actual_start_ms <= ?
			and (c.first_observation_id is null or first_obs.observed_at_ms <= ?)
		order by c.actual_start_ms desc, c.id desc
		limit 1`, cutoffMS, cutoffMS, activationID, cutoffMS, cutoffMS))
	if err == nil && cycle.ActualEndMS == nil && cycle.State == "closed" {
		cycle.State = "active"
		cycle.EndReason = ""
	}
	return cycle, err
}

// The current cycle's start supplies the adjacency bound; cutoffMS limits
// which lifecycle facts were actually known in the credential era.
func latestClosedCycleBeforeAsOf(ctx context.Context, db *sql.DB, activationID, currentStartMS, cutoffMS int64) (model.AccountQuotaCycle, error) {
	return scanCycle(db.QueryRowContext(ctx, `select
		candidate.id, candidate.activation_id, candidate.provider_cycle_key, candidate.state,
		candidate.scheduled_start_ms, candidate.scheduled_end_ms, candidate.actual_start_ms,
		candidate.actual_end_ms, candidate.duration_seconds, candidate.boundary_accuracy,
		coalesce(candidate.end_reason, ''), candidate.first_observation_id,
		candidate.last_observation_id, candidate.parent_cycle_id,
		candidate.created_at_ms, candidate.updated_at_ms
		from account_quota_cycles candidate `+closedCycleObservationJoins+`
		where candidate.activation_id = ?
			and candidate.actual_start_ms < ?
			and candidate.actual_end_ms <= ?
			and coalesce(candidate.end_reason, '') <> 'mode_changed'
			and `+closedCycleAsOfFilter+`
			and `+previousCycleModeBarrierSQL(true)+`
		order by candidate.actual_end_ms desc, candidate.id desc limit 1`,
		activationID, currentStartMS, previousCycleOverlapCutoffMS(currentStartMS),
		cutoffMS, cutoffMS, cutoffMS, cutoffMS, min(currentStartMS, cutoffMS), cutoffMS))
}

func (r *repository) LatestCompleteObservationAtByInventoryScope(ctx context.Context, accountKey, provider string) (map[string]int64, error) {
	return r.latestCompleteObservationAtByInventoryScope(ctx, accountKey, provider, nil, nil)
}

func (r *repository) LatestCompleteObservationAtByInventoryScopeBounded(
	ctx context.Context,
	accountKey, provider string,
	minObservedMS, maxObservedMS *int64,
) (map[string]int64, error) {
	return r.latestCompleteObservationAtByInventoryScope(ctx, accountKey, provider, minObservedMS, maxObservedMS)
}

func (r *repository) latestCompleteObservationAtByInventoryScope(
	ctx context.Context,
	accountKey, provider string,
	minObservedMS, maxObservedMS *int64,
) (map[string]int64, error) {
	accountKey = strings.TrimSpace(accountKey)
	provider = strings.TrimSpace(provider)
	if accountKey == "" || provider == "" {
		return map[string]int64{}, nil
	}
	if minObservedMS != nil && maxObservedMS != nil && *minObservedMS > *maxObservedMS {
		return map[string]int64{}, nil
	}
	where := []string{
		`account_key = ?`,
		`provider = ?`,
		`lifecycle_applied = 1`,
		`inventory_mode = 'complete'`,
		excludeLegacyCodexWorkspaceSnapshotSQL(""),
	}
	args := []any{accountKey, provider}
	if minObservedMS != nil {
		where = append(where, `observed_at_ms >= ?`)
		args = append(args, *minObservedMS)
	}
	if maxObservedMS != nil {
		where = append(where, `observed_at_ms <= ?`)
		args = append(args, *maxObservedMS)
	}
	rows, err := r.db.QueryContext(ctx, `select inventory_scope_key, max(observed_at_ms)
		from account_quota_observations
		where `+strings.Join(where, "\n\t\t\tand ")+`
		group by inventory_scope_key`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make(map[string]int64)
	for rows.Next() {
		var scopeKey string
		var observedAtMS int64
		if err := rows.Scan(&scopeKey, &observedAtMS); err != nil {
			return nil, err
		}
		result[scopeKey] = observedAtMS
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func nullString(value string) any {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	return trimmed
}

func nullInt64(value int64) any {
	if value <= 0 {
		return nil
	}
	return value
}

func int64Pointer(value sql.NullInt64) *int64 {
	if !value.Valid {
		return nil
	}
	result := value.Int64
	return &result
}

func float64Pointer(value sql.NullFloat64) *float64 {
	if !value.Valid {
		return nil
	}
	result := value.Float64
	return &result
}
