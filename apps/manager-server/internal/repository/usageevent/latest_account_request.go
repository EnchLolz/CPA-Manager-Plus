package usageevent

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"sort"
	"strings"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

const (
	latestRequestAuthFileIndex   = "idx_usage_events_latest_request_auth_file"
	latestRequestSourceIndex     = "idx_usage_events_latest_request_source"
	latestRequestTimestampIndex  = "idx_usage_events_timestamp"
	latestRequestTargetBatchSize = 100
)

// snapshotLatestRequestByFileAndIndexSQL is the indexed Top-N path for a
// credential with a non-empty auth_index. EXPLAIN tests pin this to the
// composite latest-request auth-file index, including auth_index.
const snapshotLatestRequestByFileAndIndexSQL = `select
	e.id,
	e.timestamp_ms,
	e.failed,
	e.fail_status_code,
	coalesce(e.fail_summary, ''),
	coalesce(e.header_error_kind, ''),
	coalesce(e.header_error_code, ''),
	coalesce(e.header_trace_id, '')
from usage_events e
where e.auth_file_snapshot collate nocase = ?
	and e.auth_index collate nocase = ?
order by e.timestamp_ms desc, e.id desc
limit ?`

// snapshotLatestRequestByFileAndEmptyIndexSQL is the indexed Top-N path for a
// credential whose auth_index is the empty string. EXPLAIN tests pin this to
// the same composite index, including COLLATE NOCASE on auth_index.
const snapshotLatestRequestByFileAndEmptyIndexSQL = `select
	e.id,
	e.timestamp_ms,
	e.failed,
	e.fail_status_code,
	coalesce(e.fail_summary, ''),
	coalesce(e.header_error_kind, ''),
	coalesce(e.header_error_code, ''),
	coalesce(e.header_trace_id, '')
from usage_events e
where e.auth_file_snapshot collate nocase = ?
	and e.auth_index collate nocase = ''
order by e.timestamp_ms desc, e.id desc
limit ?`

// LatestAccountRequestQuery identifies one credential using the immutable
// snapshot captured with a request. AuthFileSnapshot is the primary identity;
// Source is used only for records created before auth-file snapshots existed.
type LatestAccountRequestQuery struct {
	RequestIndex          int
	AuthFileSnapshot      string
	AuthIndex             string
	Provider              string
	AuthAccountIDSnapshot string
	AuthProjectIDSnapshot string
	AccountSnapshot       string
	// Timestamp bounds are inclusive; nil means unbounded.
	MinTimestampMS *int64
	MaxTimestampMS *int64
	// MatchProvider restricts a server-resolved file locator to its provider.
	MatchProvider bool
	// RequireAuthIndex prevents a lineage locator from matching blank event indices.
	RequireAuthIndex bool
	// HistoryKey scopes this branch to the evidence of one history-only edge.
	HistoryKey string
}

// LatestAccountRequest contains the safe diagnostics needed by the credential
// list. Sensitive database-only fields such as fail_body and raw_json are
// deliberately not represented here.
type LatestAccountRequest struct {
	RequestIndex    int
	TimestampMS     int64
	Failed          bool
	FailStatusCode  sql.NullInt64
	FailSummary     string
	HeaderErrorKind string
	HeaderErrorCode string
	HeaderTraceID   string
}

type AccountRecentBucketRow struct {
	RequestIndex int
	BucketID     int64
	SuccessCalls int64
	FailureCalls int64
}

type rankedAccountRequest struct {
	LatestAccountRequest
	id int64
}

type latestRequestPredicate struct {
	sql  string
	args []any
}

func (r *repository) RecentAccountRequests(
	ctx context.Context,
	targets []LatestAccountRequestQuery,
	limit int,
) ([]LatestAccountRequest, error) {
	if len(targets) == 0 || limit <= 0 {
		return []LatestAccountRequest{}, nil
	}
	ready, err := r.latestRequestIndexesReady(ctx)
	if err != nil {
		return nil, err
	}
	if ready {
		return r.recentAccountRequestsIndexed(ctx, targets, limit)
	}
	return r.recentAccountRequestsBatched(ctx, targets, limit)
}

func (r *repository) latestRequestIndexesReady(ctx context.Context) (bool, error) {
	var count int
	err := r.db.QueryRowContext(ctx, `select count(*) from sqlite_master
		where type = 'index'
			and tbl_name = 'usage_events'
			and name in (?, ?)`,
		latestRequestAuthFileIndex,
		latestRequestSourceIndex,
	).Scan(&count)
	if err != nil {
		return false, err
	}
	return count == 2, nil
}

func (r *repository) recentAccountRequestsIndexed(
	ctx context.Context,
	targets []LatestAccountRequestQuery,
	limit int,
) ([]LatestAccountRequest, error) {
	requests := newLatestRequestGroups()
	var historyTargets []LatestAccountRequestQuery
	for _, target := range targets {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if target.HistoryKey != "" {
			historyTargets = append(historyTargets, target)
			continue
		}
		authFileSnapshot := strings.TrimSpace(target.AuthFileSnapshot)
		authIndex := strings.TrimSpace(target.AuthIndex)
		provider := normalizeLatestRequestProvider(target.Provider)
		if authFileSnapshot == "" {
			if authIndex == "" || provider == "" {
				continue
			}
			byAuthIndex, err := r.recentAccountRequestsByPredicates(
				ctx,
				target.RequestIndex,
				limit,
				withLatestRequestBounds(authIndexLatestRequestPredicates(authIndex, provider), target),
			)
			if err != nil {
				return nil, err
			}
			requests.add(target.RequestIndex, limit, byAuthIndex)
			continue
		}
		snapshot, err := r.recentAccountRequestsByPredicates(
			ctx,
			target.RequestIndex,
			limit,
			withLatestRequestIdentity(
				snapshotLatestRequestPredicates(authFileSnapshot, authIndex),
				target,
			),
		)
		if err != nil {
			return nil, err
		}
		legacyTarget := target
		if len(snapshot) >= limit {
			floorMS := snapshot[limit-1].TimestampMS
			if legacyTarget.MinTimestampMS == nil || floorMS > *legacyTarget.MinTimestampMS {
				legacyTarget.MinTimestampMS = &floorMS
			}
		}
		legacy, err := r.recentAccountRequestsByPredicates(
			ctx,
			target.RequestIndex,
			limit,
			withLatestRequestIdentity(
				legacyLatestRequestPredicates(authFileSnapshot, authIndex),
				legacyTarget,
			),
		)
		if err != nil {
			return nil, err
		}
		requests.add(target.RequestIndex, limit, snapshot, legacy)
	}
	for _, target := range historyTargets {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		authFileSnapshot := strings.TrimSpace(target.AuthFileSnapshot)
		authIndex := strings.TrimSpace(target.AuthIndex)
		provider := credentiallineage.NormalizeProvider(target.Provider)
		if authFileSnapshot == "" || authIndex == "" || provider == "" || target.MinTimestampMS == nil || target.MaxTimestampMS == nil {
			continue
		}
		if requests.isSatisfiedAbove(target.RequestIndex, limit, *target.MaxTimestampMS) {
			continue
		}
		predicates := []latestRequestPredicate{{
			sql: `e.auth_file_snapshot collate nocase = ? and ` + exactHistoryEventMatchSQL("e.", "?", "?", "?") +
				` and ` + historyReadFenceSQL("?", "?", "?", "?"),
			args: []any{authFileSnapshot, authFileSnapshot, strings.ToLower(authIndex), provider,
				authFileSnapshot, target.HistoryKey, *target.MinTimestampMS, *target.MaxTimestampMS},
		}}
		rows, err := r.recentAccountRequestsByPredicates(ctx, target.RequestIndex, limit, withLatestRequestBounds(predicates, target))
		if err != nil {
			return nil, err
		}
		requests.add(target.RequestIndex, limit, rows)
	}
	return requests.results(), nil
}

func withLatestRequestIdentity(
	predicates []latestRequestPredicate,
	target LatestAccountRequestQuery,
) []latestRequestPredicate {
	identitySQL, identityArgs := latestRequestIdentityPredicate(target)
	if target.MatchProvider {
		identitySQL += " and " + NormalizedEventProviderSQL("e.") + " = ?"
		identityArgs = append(identityArgs, normalizeLatestRequestProvider(target.Provider))
	}
	return withLatestRequestBounds(appendLatestRequestPredicate(predicates, identitySQL, identityArgs), target)
}

// NormalizedEventProviderSQL prefers the credential snapshot to the request provider.
func NormalizedEventProviderSQL(prefix string) string {
	return NormalizedProviderCaseSQL("coalesce(nullif(trim(" + prefix + "auth_provider_snapshot), ''), " + prefix + "provider, '')")
}

func withLatestRequestBounds(predicates []latestRequestPredicate, target LatestAccountRequestQuery) []latestRequestPredicate {
	var sql string
	var args []any
	if target.MinTimestampMS != nil {
		sql += " and e.timestamp_ms >= ?"
		args = append(args, *target.MinTimestampMS)
	}
	if target.MaxTimestampMS != nil {
		sql += " and e.timestamp_ms <= ?"
		args = append(args, *target.MaxTimestampMS)
	}
	return appendLatestRequestPredicate(predicates, sql, args)
}

func appendLatestRequestPredicate(predicates []latestRequestPredicate, sql string, args []any) []latestRequestPredicate {
	if sql == "" {
		return predicates
	}
	for i := range predicates {
		predicates[i].sql += sql
		predicates[i].args = append(predicates[i].args, args...)
	}
	return predicates
}

func latestRequestIdentityPredicate(target LatestAccountRequestQuery) (string, []any) {
	if normalizeLatestRequestProvider(target.Provider) != "codex" {
		return "", nil
	}

	workspaceID, member, identityOK, identityConflict := resolveLatestRequestCodexIdentity(target)
	if identityConflict {
		// Explicitly conflicting Workspace evidence must never fall back to a
		// physical credential selector.
		return " and 1 = 0", nil
	}
	if !identityOK {
		// Missing or weak member evidence is allowed to use the exact physical
		// credential predicate already supplied by the caller.
		return "", nil
	}
	marker := usageidentity.CodexAccountIDSnapshot(workspaceID)
	return `
		and lower(replace(trim(coalesce(nullif(trim(e.auth_provider_snapshot), ''), e.provider, '')), '_', '-')) = 'codex'
		and (trim(coalesce(e.provider, '')) = '' or lower(replace(trim(e.provider), '_', '-')) = 'codex')
		and (trim(coalesce(e.auth_provider_snapshot, '')) = '' or lower(replace(trim(e.auth_provider_snapshot), '_', '-')) = 'codex')
		and lower(trim(coalesce(e.account_snapshot, ''))) = ?
		and (
			(
				trim(coalesce(e.auth_account_id_snapshot, '')) = ?
				and (
					trim(coalesce(e.auth_project_id_snapshot, '')) = ''
					or substr(trim(coalesce(e.auth_project_id_snapshot, '')), 1, length('codex-account-id:v1:')) <> 'codex-account-id:v1:'
					or trim(coalesce(e.auth_project_id_snapshot, '')) = ?
				)
			)
			or (
				trim(coalesce(e.auth_account_id_snapshot, '')) = ''
				and trim(coalesce(e.auth_project_id_snapshot, '')) = ?
			)
		)`, []any{member, workspaceID, marker, marker}
}

// resolveLatestRequestCodexIdentity returns a member filter only when the
// target has complete, non-conflicting Codex Workspace/member evidence. An
// incomplete target deliberately falls back to its file/index predicates;
// only explicit provenance conflicts fail closed.
func resolveLatestRequestCodexIdentity(target LatestAccountRequestQuery) (workspace, member string, complete, conflict bool) {
	workspaceID, workspaceOK := usageidentity.ResolveCodexWorkspace(usageidentity.Fields{
		AuthAccountIDSnapshot: target.AuthAccountIDSnapshot,
		AuthProjectIDSnapshot: target.AuthProjectIDSnapshot,
	})
	workspaceEvidence := strings.Trim(target.AuthAccountIDSnapshot, " ") != "" ||
		strings.HasPrefix(strings.Trim(target.AuthProjectIDSnapshot, " "), "codex-account-id:v1:")
	if workspaceEvidence && !workspaceOK {
		return "", "", false, true
	}
	member, memberOK := usageidentity.NormalizeCodexMemberSnapshot(target.AccountSnapshot)
	if !workspaceOK || !memberOK {
		return "", "", false, false
	}
	return workspaceID, member, true, false
}

func latestRequestBatchedIdentityPredicate(targetAlias, eventAlias string) string {
	return `(
		` + targetAlias + `.provider <> 'codex'
		or ` + targetAlias + `.identity_mode = 0
		or (
			` + targetAlias + `.identity_mode = 1
			and lower(replace(trim(coalesce(nullif(trim(` + eventAlias + `.auth_provider_snapshot), ''), ` + eventAlias + `.provider, '')), '_', '-')) = 'codex'
			and (trim(coalesce(` + eventAlias + `.provider, '')) = '' or lower(replace(trim(` + eventAlias + `.provider), '_', '-')) = 'codex')
			and (trim(coalesce(` + eventAlias + `.auth_provider_snapshot, '')) = '' or lower(replace(trim(` + eventAlias + `.auth_provider_snapshot), '_', '-')) = 'codex')
			and lower(trim(coalesce(` + eventAlias + `.account_snapshot, ''))) = ` + targetAlias + `.member
			and (
				substr(trim(coalesce(` + targetAlias + `.project_id, '')), 1, length('codex-account-id:v1:')) <> 'codex-account-id:v1:'
				or trim(coalesce(` + targetAlias + `.project_id, '')) = 'codex-account-id:v1:' || ` + targetAlias + `.workspace_id
			)
			and (
				(
					trim(coalesce(` + eventAlias + `.auth_account_id_snapshot, '')) = ` + targetAlias + `.workspace_id
					and (
						trim(coalesce(` + eventAlias + `.auth_project_id_snapshot, '')) = ''
						or substr(trim(coalesce(` + eventAlias + `.auth_project_id_snapshot, '')), 1, length('codex-account-id:v1:')) <> 'codex-account-id:v1:'
						or trim(coalesce(` + eventAlias + `.auth_project_id_snapshot, '')) = 'codex-account-id:v1:' || ` + targetAlias + `.workspace_id
					)
				)
				or (
					trim(coalesce(` + eventAlias + `.auth_account_id_snapshot, '')) = ''
					and trim(coalesce(` + eventAlias + `.auth_project_id_snapshot, '')) = 'codex-account-id:v1:' || ` + targetAlias + `.workspace_id
				)
			)
		)
	)`
}

func normalizeLatestRequestProvider(value string) string {
	value = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(value), "_", "-"))
	switch value {
	case "grok", "x-ai":
		return "xai"
	case "gemini-interactions":
		return "interactions"
	case "vertex-compat":
		return "vertex"
	case "openai":
		return "openai-compatibility"
	default:
		if strings.HasPrefix(value, "openai-compatible-") {
			return "openai-compatibility"
		}
		return value
	}
}

// NormalizeProviderFilterValues normalizes and deduplicates provider selectors.
func NormalizeProviderFilterValues(values []string) []string {
	var normalized []string
	for _, value := range values {
		if provider := normalizeLatestRequestProvider(value); provider != "" && !slices.Contains(normalized, provider) {
			normalized = append(normalized, provider)
		}
	}
	return normalized
}

// NormalizedProviderCaseSQL applies the same provider aliases as NormalizeProviderFilterValues.
func NormalizedProviderCaseSQL(expr string) string {
	norm := `lower(replace(trim(` + expr + `), '_', '-'))`
	return `(case
		when ` + norm + ` in ('x-ai', 'grok') then 'xai'
		when ` + norm + ` in ('gemini-interactions', 'interactions') then 'interactions'
		when ` + norm + ` in ('vertex-compat', 'vertex') then 'vertex'
		when ` + norm + ` in ('openai', 'openai-compatibility') or ` + norm + ` like 'openai-compatible-%' then 'openai-compatibility'
		else ` + norm + `
	end)`
}

func snapshotLatestRequestPredicates(authFileSnapshot, authIndex string) []latestRequestPredicate {
	return latestRequestPredicates(
		`e.auth_file_snapshot collate nocase = ?`,
		[]any{authFileSnapshot},
		authIndex,
	)
}

func authIndexLatestRequestPredicates(authIndex, provider string) []latestRequestPredicate {
	// Keep e.auth_index equality candidates indexable by idx_usage_events_auth_index
	// while restricting to API-key rows without an auth_file_snapshot or OAuth account identity.
	providerSQL := ` and ` + NormalizedEventProviderSQL("e.") + ` = ?`
	noFileFilter := ` and (e.auth_file_snapshot is null or e.auth_file_snapshot = '')` +
		` and coalesce(trim(e.auth_account_id_snapshot), '') = ''`
	variants := uniqueAuthIndexVariants(authIndex)
	predicates := make([]latestRequestPredicate, 0, len(variants))
	for _, variant := range variants {
		predicates = append(predicates, latestRequestPredicate{
			sql:  `e.auth_index = ?` + noFileFilter + providerSQL,
			args: []any{variant, provider},
		})
	}
	return predicates
}

func uniqueAuthIndexVariants(authIndex string) []string {
	trimmed := strings.TrimSpace(authIndex)
	if trimmed == "" {
		return nil
	}
	lower := strings.ToLower(trimmed)
	upper := strings.ToUpper(trimmed)
	variants := []string{trimmed}
	if lower != trimmed {
		variants = append(variants, lower)
	}
	if upper != trimmed && upper != lower {
		variants = append(variants, upper)
	}
	return variants
}

func legacyLatestRequestPredicates(authFileSnapshot, authIndex string) []latestRequestPredicate {
	filePredicates := []latestRequestPredicate{
		{sql: `e.auth_file_snapshot is null and e.source collate nocase = ?`, args: []any{authFileSnapshot}},
		{sql: `e.auth_file_snapshot = '' and e.source collate nocase = ?`, args: []any{authFileSnapshot}},
	}
	predicates := make([]latestRequestPredicate, 0, 4)
	for _, filePredicate := range filePredicates {
		predicates = append(predicates, latestRequestPredicates(filePredicate.sql, filePredicate.args, authIndex)...)
	}
	return predicates
}
func latestRequestPredicates(baseSQL string, baseArgs []any, authIndex string) []latestRequestPredicate {
	if authIndex != "" {
		return []latestRequestPredicate{{
			sql:  baseSQL + ` and e.auth_index collate nocase = ?`,
			args: append(append([]any{}, baseArgs...), authIndex),
		}}
	}
	return []latestRequestPredicate{
		{sql: baseSQL + ` and e.auth_index is null`, args: append([]any{}, baseArgs...)},
		{sql: baseSQL + ` and e.auth_index collate nocase = ''`, args: append([]any{}, baseArgs...)},
	}
}

func (r *repository) recentAccountRequestsByPredicates(
	ctx context.Context,
	requestIndex int,
	limit int,
	predicates []latestRequestPredicate,
) ([]rankedAccountRequest, error) {
	parts := make([][]rankedAccountRequest, 0, len(predicates))
	for _, predicate := range predicates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rows, err := r.recentAccountRequestsByPredicate(ctx, requestIndex, limit, predicate)
		if err != nil {
			return nil, err
		}
		parts = append(parts, rows)
	}
	merged := mergeRankedAccountRequests(limit, parts...)
	return merged, nil
}

func (r *repository) recentAccountRequestsByPredicate(
	ctx context.Context,
	requestIndex int,
	limit int,
	predicate latestRequestPredicate,
) ([]rankedAccountRequest, error) {
	args := append(append([]any{}, predicate.args...), limit)
	rows, err := r.db.QueryContext(ctx, latestRequestByPredicateSQL(predicate), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	requests := make([]rankedAccountRequest, 0, limit)
	for rows.Next() {
		var request rankedAccountRequest
		var failed int
		if err := rows.Scan(
			&request.id,
			&request.TimestampMS,
			&failed,
			&request.FailStatusCode,
			&request.FailSummary,
			&request.HeaderErrorKind,
			&request.HeaderErrorCode,
			&request.HeaderTraceID,
		); err != nil {
			return nil, err
		}
		request.RequestIndex = requestIndex
		request.Failed = failed != 0
		requests = append(requests, request)
	}
	return requests, rows.Err()
}

func latestRequestByPredicateSQL(predicate latestRequestPredicate) string {
	return `select
	e.id,
	e.timestamp_ms,
	e.failed,
	e.fail_status_code,
	coalesce(e.fail_summary, ''),
	coalesce(e.header_error_kind, ''),
	coalesce(e.header_error_code, ''),
	coalesce(e.header_trace_id, '')
from usage_events e
where ` + predicate.sql + `
order by e.timestamp_ms desc, e.id desc
limit ?`
}

// JSON targets keep even a large group of overlapping branches in one SQL
// query, so that the bucket UNION deduplicates before counting.
func buildLatestRequestTargetValues(targets []LatestAccountRequestQuery) (string, bool) {
	values := make([][]any, 0, len(targets))
	for _, target := range targets {
		authFileSnapshot := strings.TrimSpace(target.AuthFileSnapshot)
		authIndex := strings.TrimSpace(target.AuthIndex)
		provider := normalizeLatestRequestProvider(target.Provider)
		if target.HistoryKey != "" {
			provider = credentiallineage.NormalizeProvider(target.Provider)
			authIndex = strings.ToLower(authIndex)
			if authFileSnapshot == "" || authIndex == "" || provider == "" {
				continue
			}
		}
		if authFileSnapshot == "" && (authIndex == "" || provider == "") {
			continue
		}
		workspaceID, member := "", ""
		identityMode := 0
		if provider == "codex" && authFileSnapshot != "" {
			var identityOK, identityConflict bool
			workspaceID, member, identityOK, identityConflict = resolveLatestRequestCodexIdentity(target)
			switch {
			case identityConflict:
				identityMode = 2
			case identityOK:
				identityMode = 1
			}
		}
		values = append(values, []any{
			target.RequestIndex,
			authFileSnapshot,
			authIndex,
			provider,
			workspaceID,
			member,
			strings.TrimSpace(target.AuthProjectIDSnapshot),
			identityMode,
			target.MinTimestampMS,
			target.MaxTimestampMS,
			target.MatchProvider,
			target.RequireAuthIndex,
			target.HistoryKey,
		})
	}
	encoded, _ := json.Marshal(values)
	return string(encoded), len(values) > 0
}

const latestRequestTargetsCTE = `with credential_targets as (
	select json_extract(value, '$[0]') as request_index,
		json_extract(value, '$[1]') as auth_file_snapshot, json_extract(value, '$[2]') as auth_index,
		json_extract(value, '$[3]') as provider, json_extract(value, '$[4]') as workspace_id,
		json_extract(value, '$[5]') as member, json_extract(value, '$[6]') as project_id,
		json_extract(value, '$[7]') as identity_mode, json_extract(value, '$[8]') as min_timestamp_ms,
		json_extract(value, '$[9]') as max_timestamp_ms, json_extract(value, '$[10]') as match_provider,
		json_extract(value, '$[11]') as require_auth_index, json_extract(value, '$[12]') as history_key
	from json_each(?)
)`

const latestRequestBatchedBounds = `(t.min_timestamp_ms is null or e.timestamp_ms >= t.min_timestamp_ms)
	and (t.max_timestamp_ms is null or e.timestamp_ms <= t.max_timestamp_ms)`

func latestRequestBatchedFileFilters() string {
	return latestRequestBatchedBounds + " and (t.match_provider = 0 or " + NormalizedEventProviderSQL("e.") + " = t.provider) and " + latestRequestBatchedIdentityPredicate("t", "e")
}

func latestRequestSnapshotFilter(compatibleIndex string, history bool) string {
	compatible := "(" + compatibleIndex + ") and " + latestRequestBatchedFileFilters()
	if !history {
		return compatible
	}
	exact := exactHistoryEventMatchSQL("e.", "t.auth_file_snapshot", "t.auth_index", "t.provider")
	fence := historyReadFenceSQL("t.auth_file_snapshot", "t.history_key", "t.min_timestamp_ms", "t.max_timestamp_ms")
	return `(case when t.history_key <> '' then ` + exact + ` and ` + fence + ` else ` + compatible + ` end) and ` + latestRequestBatchedBounds
}

func hasLatestRequestHistory(targets []LatestAccountRequestQuery) bool {
	return slices.ContainsFunc(targets, func(t LatestAccountRequestQuery) bool { return t.HistoryKey != "" })
}

func (r *repository) timestampIndexReady(ctx context.Context) (bool, error) {
	var count int
	err := r.db.QueryRowContext(ctx, `select count(*) from sqlite_master
		where type = 'index'
			and tbl_name = 'usage_events'
			and name = ?`,
		latestRequestTimestampIndex,
	).Scan(&count)
	if err != nil {
		return false, err
	}
	return count == 1, nil
}

func (r *repository) recentAccountRequestsBatched(
	ctx context.Context,
	targets []LatestAccountRequestQuery,
	limit int,
) ([]LatestAccountRequest, error) {
	requests := newLatestRequestGroups()
	var ordinary, history []LatestAccountRequestQuery
	for _, target := range targets {
		if target.HistoryKey != "" {
			history = append(history, target)
		} else {
			ordinary = append(ordinary, target)
		}
	}
	if len(ordinary) > 0 {
		if err := r.recentAccountRequestsScan(ctx, ordinary, limit, requests); err != nil {
			return nil, err
		}
	}
	filteredHistory := history[:0]
	for _, target := range history {
		if target.MaxTimestampMS != nil && requests.isSatisfiedAbove(target.RequestIndex, limit, *target.MaxTimestampMS) {
			continue
		}
		filteredHistory = append(filteredHistory, target)
	}
	for batch := range slices.Chunk(filteredHistory, latestRequestTargetBatchSize) {
		rows, err := r.recentAccountRequestsBatch(ctx, batch, limit)
		if err != nil {
			return nil, err
		}
		for len(rows) > 0 {
			index := rows[0].RequestIndex
			end := 1
			for end < len(rows) && rows[end].RequestIndex == index {
				end++
			}
			requests.add(index, limit, rows[:end])
			rows = rows[end:]
		}
	}
	return requests.results(), nil
}

type latestScanTarget struct {
	requestIndex     int
	authFileLower    string
	authIndexLower   string
	provider         string
	workspaceID      string
	workspaceMarker  string
	member           string
	identityMode     int
	minTimestampMS   *int64
	maxTimestampMS   *int64
	matchProvider    bool
	isAuthIndexOnly  bool
}

func asciiLower(s string) string {
	for i := range len(s) {
		if s[i] >= 'A' && s[i] <= 'Z' {
			b := []byte(s)
			for j := i; j < len(b); j++ {
				if b[j] >= 'A' && b[j] <= 'Z' {
					b[j] += 'a' - 'A'
				}
			}
			return string(b)
		}
	}
	return s
}

func sqliteTrim(s string) string {
	return strings.Trim(s, " ")
}

func normalizeLatestRequestProviderSQL(value string) string {
	value = asciiLower(strings.ReplaceAll(sqliteTrim(value), "_", "-"))
	switch value {
	case "grok", "x-ai":
		return "xai"
	case "gemini-interactions", "interactions":
		return "interactions"
	case "vertex-compat", "vertex":
		return "vertex"
	case "openai", "openai-compatibility":
		return "openai-compatibility"
	default:
		if strings.HasPrefix(value, "openai-compatible-") {
			return "openai-compatibility"
		}
		return value
	}
}

func normalizedEventProviderValue(authProviderSnapshot, provider string) string {
	chosen := sqliteTrim(authProviderSnapshot)
	if chosen == "" {
		chosen = provider
	}
	return normalizeLatestRequestProviderSQL(chosen)
}

func matchesCodexScanIdentity(
	target latestScanTarget,
	provider, authProviderSnapshot, accountSnapshot, authAccountIDSnapshot, authProjectIDSnapshot string,
) bool {
	if target.provider != "codex" || target.identityMode == 0 {
		return true
	}
	if target.identityMode != 1 {
		return false
	}
	effProvider := sqliteTrim(authProviderSnapshot)
	if effProvider == "" {
		effProvider = provider
	}
	if asciiLower(strings.ReplaceAll(sqliteTrim(effProvider), "_", "-")) != "codex" {
		return false
	}
	trimmedProvider := sqliteTrim(provider)
	if trimmedProvider != "" && asciiLower(strings.ReplaceAll(trimmedProvider, "_", "-")) != "codex" {
		return false
	}
	trimmedAuthProvider := sqliteTrim(authProviderSnapshot)
	if trimmedAuthProvider != "" && asciiLower(strings.ReplaceAll(trimmedAuthProvider, "_", "-")) != "codex" {
		return false
	}
	if asciiLower(sqliteTrim(accountSnapshot)) != target.member {
		return false
	}
	trimmedAcctID := sqliteTrim(authAccountIDSnapshot)
	trimmedProjID := sqliteTrim(authProjectIDSnapshot)
	if trimmedAcctID == target.workspaceID {
		return trimmedProjID == "" ||
			!strings.HasPrefix(trimmedProjID, "codex-account-id:v1:") ||
			trimmedProjID == target.workspaceMarker
	}
	return trimmedAcctID == "" && trimmedProjID == target.workspaceMarker
}

// recentAccountRequestsScan executes a single descending pass over usage_events
// when the per-credential latest-request indexes are not yet created, matching
// targets via O(1) lookup maps and stopping early once every group reaches limit.
func (r *repository) recentAccountRequestsScan(
	ctx context.Context,
	targets []LatestAccountRequestQuery,
	limit int,
	requests *latestRequestGroups,
) error {
	compiled := make([]latestScanTarget, 0, len(targets))
	byAuthFile := make(map[string][]int)
	byAuthIndex := make(map[string][]int)
	pendingGroups := make(map[int]struct{})

	allHaveMin, allHaveMax := true, true
	var globalMinTS, globalMaxTS int64
	hasGlobalMin, hasGlobalMax := false, false

	for _, target := range targets {
		authFile := strings.TrimSpace(target.AuthFileSnapshot)
		authIndex := strings.TrimSpace(target.AuthIndex)
		provider := normalizeLatestRequestProvider(target.Provider)
		if authFile == "" && (authIndex == "" || provider == "") {
			continue
		}
		item := latestScanTarget{
			requestIndex:   target.RequestIndex,
			authFileLower:  asciiLower(authFile),
			authIndexLower: asciiLower(authIndex),
			provider:       provider,
			minTimestampMS: target.MinTimestampMS,
			maxTimestampMS: target.MaxTimestampMS,
			matchProvider:  target.MatchProvider,
			isAuthIndexOnly: authFile == "",
		}
		if provider == "codex" && authFile != "" {
			workspaceID, member, identityOK, identityConflict := resolveLatestRequestCodexIdentity(target)
			if identityConflict {
				item.identityMode = 2
			} else if identityOK {
				item.identityMode = 1
				item.workspaceID = workspaceID
				item.workspaceMarker = usageidentity.CodexAccountIDSnapshot(workspaceID)
				item.member = member
				trimmedTargetProj := strings.TrimSpace(target.AuthProjectIDSnapshot)
				if strings.HasPrefix(trimmedTargetProj, "codex-account-id:v1:") && trimmedTargetProj != item.workspaceMarker {
					item.identityMode = 2
				}
			}
		}
		if item.identityMode == 2 {
			continue
		}
		idx := len(compiled)
		compiled = append(compiled, item)
		pendingGroups[item.requestIndex] = struct{}{}
		if item.isAuthIndexOnly {
			byAuthIndex[item.authIndexLower] = append(byAuthIndex[item.authIndexLower], idx)
		} else {
			byAuthFile[item.authFileLower] = append(byAuthFile[item.authFileLower], idx)
		}
		if item.minTimestampMS == nil {
			allHaveMin = false
		} else if !hasGlobalMin || *item.minTimestampMS < globalMinTS {
			globalMinTS = *item.minTimestampMS
			hasGlobalMin = true
		}
		if item.maxTimestampMS == nil {
			allHaveMax = false
		} else if !hasGlobalMax || *item.maxTimestampMS > globalMaxTS {
			globalMaxTS = *item.maxTimestampMS
			hasGlobalMax = true
		}
	}
	if len(compiled) == 0 {
		return nil
	}

	useTimestampOrder, err := r.timestampIndexReady(ctx)
	if err != nil {
		return err
	}

	var where []string
	var args []any
	if allHaveMin && hasGlobalMin {
		where = append(where, "timestamp_ms >= ?")
		args = append(args, globalMinTS)
	}
	if allHaveMax && hasGlobalMax {
		where = append(where, "timestamp_ms <= ?")
		args = append(args, globalMaxTS)
	}
	query := `select
		id,
		timestamp_ms,
		failed,
		fail_status_code,
		coalesce(fail_summary, ''),
		coalesce(header_error_kind, ''),
		coalesce(header_error_code, ''),
		coalesce(header_trace_id, ''),
		coalesce(auth_file_snapshot, ''),
		coalesce(source, ''),
		coalesce(auth_index, ''),
		coalesce(provider, ''),
		coalesce(auth_provider_snapshot, ''),
		coalesce(account_snapshot, ''),
		coalesce(auth_account_id_snapshot, ''),
		coalesce(auth_project_id_snapshot, '')
	from usage_events`
	if len(where) > 0 {
		query += " where " + strings.Join(where, " and ")
	}
	if useTimestampOrder {
		query += " order by timestamp_ms desc, id desc"
	} else {
		query += " order by id desc"
	}

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()

	remaining := len(pendingGroups)
	doneGroups := make(map[int]bool, len(pendingGroups))
	rowCount := 0
scanLoop:
	for rows.Next() {
		rowCount++
		if rowCount&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		var (
			req                   rankedAccountRequest
			failed                int
			authFileSnapshot      string
			source                string
			authIndex             string
			provider              string
			authProviderSnapshot  string
			accountSnapshot       string
			authAccountIDSnapshot string
			authProjectIDSnapshot string
		)
		if err := rows.Scan(
			&req.id,
			&req.TimestampMS,
			&failed,
			&req.FailStatusCode,
			&req.FailSummary,
			&req.HeaderErrorKind,
			&req.HeaderErrorCode,
			&req.HeaderTraceID,
			&authFileSnapshot,
			&source,
			&authIndex,
			&provider,
			&authProviderSnapshot,
			&accountSnapshot,
			&authAccountIDSnapshot,
			&authProjectIDSnapshot,
		); err != nil {
			return err
		}
		req.Failed = failed != 0

		var candidates []int
		if authFileSnapshot != "" {
			candidates = byAuthFile[asciiLower(authFileSnapshot)]
		} else {
			if len(byAuthFile) > 0 && source != "" {
				candidates = byAuthFile[asciiLower(source)]
			}
			if len(byAuthIndex) > 0 && authIndex != "" && sqliteTrim(authAccountIDSnapshot) == "" {
				idxCandidates := byAuthIndex[asciiLower(authIndex)]
				if len(candidates) == 0 {
					candidates = idxCandidates
				} else if len(idxCandidates) > 0 {
					combined := make([]int, 0, len(candidates)+len(idxCandidates))
					combined = append(combined, candidates...)
					combined = append(combined, idxCandidates...)
					candidates = combined
				}
			}
		}
		if len(candidates) == 0 {
			continue
		}
		authIndexLower := asciiLower(authIndex)
		var normProvider string
		normProviderComputed := false
		getNormProvider := func() string {
			if !normProviderComputed {
				normProvider = normalizedEventProviderValue(authProviderSnapshot, provider)
				normProviderComputed = true
			}
			return normProvider
		}
		for _, targetIdx := range candidates {
			t := compiled[targetIdx]
			if useTimestampOrder && doneGroups[t.requestIndex] {
				continue
			}
			if t.minTimestampMS != nil && req.TimestampMS < *t.minTimestampMS {
				continue
			}
			if t.maxTimestampMS != nil && req.TimestampMS > *t.maxTimestampMS {
				continue
			}
			if t.isAuthIndexOnly {
				if authFileSnapshot != "" || sqliteTrim(authAccountIDSnapshot) != "" || authIndexLower != t.authIndexLower {
					continue
				}
				if getNormProvider() != t.provider {
					continue
				}
			} else {
				if authIndexLower != t.authIndexLower {
					continue
				}
				if t.matchProvider && getNormProvider() != t.provider {
					continue
				}
				if !matchesCodexScanIdentity(t, provider, authProviderSnapshot, accountSnapshot, authAccountIDSnapshot, authProjectIDSnapshot) {
					continue
				}
			}
			matched := req
			matched.RequestIndex = t.requestIndex
			requests.add(t.requestIndex, limit, []rankedAccountRequest{matched})
			if useTimestampOrder && !doneGroups[t.requestIndex] && len(requests.byIndex[t.requestIndex]) >= limit {
				doneGroups[t.requestIndex] = true
				remaining--
				if remaining == 0 {
					break scanLoop
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	ordered := make([]int, 0, len(requests.order))
	seenOrder := make(map[int]struct{}, len(requests.order))
	for _, t := range compiled {
		if _, ok := requests.byIndex[t.requestIndex]; !ok {
			continue
		}
		if _, dup := seenOrder[t.requestIndex]; dup {
			continue
		}
		seenOrder[t.requestIndex] = struct{}{}
		ordered = append(ordered, t.requestIndex)
	}
	for _, idx := range requests.order {
		if _, dup := seenOrder[idx]; !dup {
			seenOrder[idx] = struct{}{}
			ordered = append(ordered, idx)
		}
	}
	requests.order = ordered
	return nil
}

func (r *repository) recentAccountRequestsBatch(ctx context.Context, targets []LatestAccountRequestQuery, limit int) ([]rankedAccountRequest, error) {
	encoded, ok := buildLatestRequestTargetValues(targets)
	if !ok {
		return nil, nil
	}
	rows, err := r.db.QueryContext(ctx, latestRequestTargetsCTE+`, snapshot_candidates as (
	select
		t.request_index,
		e.id,
		e.timestamp_ms,
		e.failed,
		e.fail_status_code,
		coalesce(e.fail_summary, '') as fail_summary,
		coalesce(e.header_error_kind, '') as header_error_kind,
		coalesce(e.header_error_code, '') as header_error_code,
		coalesce(e.header_trace_id, '') as header_trace_id
	from credential_targets t
	join usage_events e
		on t.auth_file_snapshot <> ''
		and e.auth_file_snapshot collate nocase = t.auth_file_snapshot
		and `+latestRequestSnapshotFilter("coalesce(e.auth_index, '') collate nocase = t.auth_index", hasLatestRequestHistory(targets))+`
), legacy_source_candidates as (
	select
		t.request_index,
		e.id,
		e.timestamp_ms,
		e.failed,
		e.fail_status_code,
		coalesce(e.fail_summary, '') as fail_summary,
		coalesce(e.header_error_kind, '') as header_error_kind,
		coalesce(e.header_error_code, '') as header_error_code,
		coalesce(e.header_trace_id, '') as header_trace_id
	from credential_targets t
	join usage_events e
		on t.auth_file_snapshot <> ''
		and t.history_key = ''
		and coalesce(e.auth_file_snapshot, '') = ''
		and e.source collate nocase = t.auth_file_snapshot
		and coalesce(e.auth_index, '') collate nocase = t.auth_index
		and `+latestRequestBatchedFileFilters()+`
), auth_index_candidates as (
	select
		t.request_index,
		e.id,
		e.timestamp_ms,
		e.failed,
		e.fail_status_code,
		coalesce(e.fail_summary, '') as fail_summary,
		coalesce(e.header_error_kind, '') as header_error_kind,
		coalesce(e.header_error_code, '') as header_error_code,
		coalesce(e.header_trace_id, '') as header_trace_id
	from credential_targets t
	join usage_events e
		on t.auth_file_snapshot = ''
		and t.history_key = ''
		and t.auth_index <> ''
		and coalesce(e.auth_file_snapshot, '') = ''
		and coalesce(trim(e.auth_account_id_snapshot), '') = ''
		and e.auth_index collate nocase = t.auth_index
		and `+NormalizedEventProviderSQL("e.")+` = t.provider
		and `+latestRequestBatchedBounds+`
 ), candidates as (
	select * from snapshot_candidates
	union
	select * from legacy_source_candidates
	union
	select * from auth_index_candidates
), ranked as (
	select
		request_index,
		id,
		timestamp_ms,
		failed,
		fail_status_code,
		fail_summary,
		header_error_kind,
		header_error_code,
		header_trace_id,
		row_number() over (
			partition by request_index
			order by timestamp_ms desc, id desc
		) as row_number
	from candidates
)
select
	request_index,
	id,
	timestamp_ms,
	failed,
	fail_status_code,
	fail_summary,
	header_error_kind,
	header_error_code,
	header_trace_id
from ranked
where row_number <= ?
order by request_index, row_number`, encoded, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	requests := make([]rankedAccountRequest, 0, len(targets)*limit)
	for rows.Next() {
		var request rankedAccountRequest
		var failed int
		if err := rows.Scan(
			&request.RequestIndex,
			&request.id,
			&request.TimestampMS,
			&failed,
			&request.FailStatusCode,
			&request.FailSummary,
			&request.HeaderErrorKind,
			&request.HeaderErrorCode,
			&request.HeaderTraceID,
		); err != nil {
			return nil, err
		}
		request.Failed = failed != 0
		requests = append(requests, request)
	}
	return requests, rows.Err()
}

type latestRequestGroups struct {
	byIndex map[int][]rankedAccountRequest
	order   []int
}

func newLatestRequestGroups() *latestRequestGroups {
	return &latestRequestGroups{byIndex: make(map[int][]rankedAccountRequest)}
}

func (g *latestRequestGroups) isSatisfiedAbove(index, limit int, maxTS int64) bool {
	rows := g.byIndex[index]
	return len(rows) >= limit && rows[limit-1].TimestampMS > maxTS
}

func (g *latestRequestGroups) add(index, limit int, parts ...[]rankedAccountRequest) {
	if current, ok := g.byIndex[index]; ok {
		parts = append(parts, current)
	} else {
		g.order = append(g.order, index)
	}
	g.byIndex[index] = mergeRankedAccountRequests(limit, parts...)
}

func (g *latestRequestGroups) results() []LatestAccountRequest {
	var out []LatestAccountRequest
	for _, index := range g.order {
		for _, row := range g.byIndex[index] {
			out = append(out, row.LatestAccountRequest)
		}
	}
	return out
}

func mergeRankedAccountRequests(limit int, parts ...[]rankedAccountRequest) []rankedAccountRequest {
	total := 0
	for _, part := range parts {
		total += len(part)
	}
	if total == 0 {
		return nil
	}
	merged := make([]rankedAccountRequest, 0, total)
	for _, part := range parts {
		merged = append(merged, part...)
	}
	sort.SliceStable(merged, func(i, j int) bool {
		if merged[i].TimestampMS != merged[j].TimestampMS {
			return merged[i].TimestampMS > merged[j].TimestampMS
		}
		return merged[i].id > merged[j].id
	})
	// An event has one timestamp, so duplicate IDs are adjacent after sorting.
	kept := merged[:0]
	for _, row := range merged {
		if len(kept) > 0 && kept[len(kept)-1].id == row.id {
			continue
		}
		kept = append(kept, row)
		if len(kept) == limit {
			break
		}
	}
	return kept
}

func (r *repository) RecentAccountRequestBuckets(
	ctx context.Context,
	targets []LatestAccountRequestQuery,
	fromMS, toMS, bucketMS int64,
) ([]AccountRecentBucketRow, error) {
	if len(targets) == 0 || bucketMS <= 0 || toMS <= fromMS {
		return []AccountRecentBucketRow{}, nil
	}
	// Never split a logical request across batches: an event can match several
	// of its branches and must be counted once, even for oversized groups.
	groups := make(map[int][]LatestAccountRequestQuery)
	var order []int
	for _, target := range targets {
		if (target.MaxTimestampMS != nil && *target.MaxTimestampMS < fromMS) ||
			(target.MinTimestampMS != nil && *target.MinTimestampMS >= toMS) {
			continue
		}
		if _, exists := groups[target.RequestIndex]; !exists {
			order = append(order, target.RequestIndex)
		}
		groups[target.RequestIndex] = append(groups[target.RequestIndex], target)
	}
	result := make([]AccountRecentBucketRow, 0, len(order)*4)
	batch := make([]LatestAccountRequestQuery, 0, latestRequestTargetBatchSize)
	flush := func() error {
		rows, err := r.recentAccountRequestBucketsBatch(ctx, batch, fromMS, toMS, bucketMS)
		result = append(result, rows...)
		batch = batch[:0]
		return err
	}
	for _, index := range order {
		group := groups[index]
		if len(batch) > 0 && len(batch)+len(group) > latestRequestTargetBatchSize {
			if err := flush(); err != nil {
				return nil, err
			}
		}
		batch = append(batch, group...)
	}
	if len(batch) > 0 {
		if err := flush(); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func (r *repository) recentAccountRequestBucketsBatch(
	ctx context.Context,
	targets []LatestAccountRequestQuery,
	fromMS, toMS, bucketMS int64,
) ([]AccountRecentBucketRow, error) {
	encoded, ok := buildLatestRequestTargetValues(targets)
	if !ok {
		return nil, nil
	}
	hasSnapshotTargets := false
	hasLegacyFileTargets := false
	hasAuthIndexTargets := false
	for _, target := range targets {
		authFile := strings.TrimSpace(target.AuthFileSnapshot)
		authIndex := strings.TrimSpace(target.AuthIndex)
		provider := normalizeLatestRequestProvider(target.Provider)
		if authFile != "" {
			hasSnapshotTargets = true
			if target.HistoryKey == "" {
				hasLegacyFileTargets = true
			}
		} else if target.HistoryKey == "" && authIndex != "" && provider != "" {
			hasAuthIndexTargets = true
		}
	}
	if !hasSnapshotTargets && !hasLegacyFileTargets && !hasAuthIndexTargets {
		return nil, nil
	}

	fileFilters := latestRequestBatchedFileFilters()
	var cteParts []string
	var unionParts []string
	args := []any{encoded}
	if hasSnapshotTargets {
		cteParts = append(cteParts, `snapshot_candidates as (
	select
		t.request_index,
		e.id,
		e.timestamp_ms,
		e.failed
	from credential_targets t
	join usage_events e
		on t.auth_file_snapshot <> ''
		and e.timestamp_ms >= ?
		and e.timestamp_ms < ?
		and e.auth_file_snapshot collate nocase = t.auth_file_snapshot
		and `+latestRequestSnapshotFilter(`t.auth_index = ''
			or (t.require_auth_index = 0 and coalesce(e.auth_index, '') = '')
			or e.auth_index collate nocase = t.auth_index`, hasLatestRequestHistory(targets))+`
)`)
		unionParts = append(unionParts, `select request_index, id, timestamp_ms, failed from snapshot_candidates`)
		args = append(args, fromMS, toMS)
	}
	if hasLegacyFileTargets {
		cteParts = append(cteParts, `legacy_source_candidates as (
	select
		t.request_index,
		e.id,
		e.timestamp_ms,
		e.failed
	from credential_targets t
	join usage_events e
		on t.auth_file_snapshot <> ''
		and t.history_key = ''
		and e.timestamp_ms >= ?
		and e.timestamp_ms < ?
		and coalesce(e.auth_file_snapshot, '') = ''
		and e.source collate nocase = t.auth_file_snapshot
		and (e.account_snapshot is null or lower(trim(e.source)) <> lower(trim(e.account_snapshot)))
		and (e.auth_label_snapshot is null or lower(trim(e.source)) <> lower(trim(e.auth_label_snapshot)))
		and (
			t.auth_index = ''
			or (t.require_auth_index = 0 and coalesce(e.auth_index, '') = '')
			or e.auth_index collate nocase = t.auth_index
		)
		and `+fileFilters+`
)`)
		unionParts = append(unionParts, `select request_index, id, timestamp_ms, failed from legacy_source_candidates`)
		args = append(args, fromMS, toMS)
	}
	if hasAuthIndexTargets {
		cteParts = append(cteParts, `auth_index_candidates as (
	select
		t.request_index,
		e.id,
		e.timestamp_ms,
		e.failed
	from credential_targets t
	join usage_events e
		on t.auth_file_snapshot = ''
		and t.history_key = ''
		and t.auth_index <> ''
		and e.timestamp_ms >= ?
		and e.timestamp_ms < ?
		and coalesce(e.auth_file_snapshot, '') = ''
		and coalesce(trim(e.auth_account_id_snapshot), '') = ''
		and e.auth_index collate nocase = t.auth_index
		and `+NormalizedEventProviderSQL("e.")+` = t.provider
		and `+latestRequestBatchedBounds+`
)`)
		unionParts = append(unionParts, `select request_index, id, timestamp_ms, failed from auth_index_candidates`)
		args = append(args, fromMS, toMS)
	}
	args = append(args, bucketMS)
	dedupedBody := strings.Join(unionParts, "\n\tunion\n\t")
	if len(unionParts) == 1 {
		dedupedBody = strings.Replace(dedupedBody, "select ", "select distinct ", 1)
	}
	query := latestRequestTargetsCTE + `, ` + strings.Join(cteParts, `, `) + `, deduped as (
	` + dedupedBody + `
)
select
	request_index,
	(timestamp_ms / ?) as bucket_id,
	coalesce(sum(case when failed = 0 then 1 else 0 end), 0) as success_calls,
	coalesce(sum(case when failed != 0 then 1 else 0 end), 0) as failure_calls
from deduped
group by request_index, bucket_id
order by request_index asc, bucket_id asc`

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []AccountRecentBucketRow
	for rows.Next() {
		var row AccountRecentBucketRow
		if err := rows.Scan(&row.RequestIndex, &row.BucketID, &row.SuccessCalls, &row.FailureCalls); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
