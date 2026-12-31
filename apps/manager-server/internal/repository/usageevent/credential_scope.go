package usageevent

import (
	"encoding/json"
	"strings"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
)

// CredentialScopeLocator matches one file/index tuple, optionally restricted
// to a provider and an inclusive time range.
type CredentialScopeLocator struct {
	Provider          string `json:"provider,omitempty"`
	AuthFile          string `json:"file"`
	AuthIndex         string `json:"index"`
	MinTimestampMS    *int64 `json:"min_ms,omitempty"`
	MaxTimestampMS    *int64 `json:"max_ms,omitempty"`
	MatchLegacySource bool   `json:"legacy_source,omitempty"`
	HistoryKey        string `json:"history_key,omitempty"`
	MatchRawIndex     bool   `json:"raw_index,omitempty"`
}

// CredentialScopeFilter replaces independent file/index filters with exact tuples.
type CredentialScopeFilter []CredentialScopeLocator

// AppendEventConditions applies the same tuple predicate to raw and projected
// events. EXISTS implements the disjunction without expanding SQLite bind or
// expression limits and without duplicating events matched by multiple tuples.
func (scopes CredentialScopeFilter) AppendEventConditions(prefix string, conditions []string, args []any) ([]string, []any) {
	return scopes.appendEventConditions(prefix, "", conditions, args)
}

// AppendProjectedEventConditions checks history-only evidence against the
// current raw row, never an archived or stale event projection.
func (scopes CredentialScopeFilter) AppendProjectedEventConditions(prefix string, conditions []string, args []any) ([]string, []any) {
	return scopes.appendEventConditions(prefix, prefix+"event_id", conditions, args)
}

func (scopes CredentialScopeFilter) appendEventConditions(prefix, projectedEventID string, conditions []string, args []any) ([]string, []any) {
	hasHistory := false
	normalized := make(CredentialScopeFilter, 0, len(scopes))
	for _, locator := range scopes {
		locator.AuthFile = strings.TrimSpace(locator.AuthFile)
		switch {
		case locator.HistoryKey != "":
			hasHistory = true
			locator.Provider = credentiallineage.NormalizeProvider(locator.Provider)
			if locator.Provider == "" {
				continue
			}
			locator.AuthIndex = strings.ToLower(strings.TrimSpace(locator.AuthIndex))
		case locator.MatchRawIndex:
			locator.AuthIndex = strings.TrimSpace(locator.AuthIndex)
		default:
			locator.Provider = normalizeLatestRequestProvider(locator.Provider)
			locator.AuthIndex = strings.ToLower(strings.TrimSpace(locator.AuthIndex))
		}
		if locator.AuthFile != "" && locator.AuthIndex != "" {
			normalized = append(normalized, locator)
		}
	}
	if len(normalized) == 0 {
		return append(conditions, "1 = 0"), args
	}
	encoded, _ := json.Marshal(normalized) // Locators contain only JSON primitives.
	column := func(name string) string { return prefix + name }
	provider := NormalizedEventProviderSQL(prefix)
	var historyBranch string
	if hasHistory {
		target := "credential_scope.value ->> "
		targetFile := target + "'$.file'"
		key := target + "'$.history_key'"
		if projectedEventID == "" {
			historyBranch = exactHistoryEventMatchSQL(prefix, targetFile, target+"'$.index'", target+"'$.provider'")
		} else {
			historyBranch = `exists(select 1 from usage_events history_event where history_event.id = ` + projectedEventID +
				` and history_event.timestamp_ms = ` + column("timestamp_ms") +
				` and ` + exactHistoryEventMatchSQL("history_event.", targetFile, target+"'$.index'", target+"'$.provider'") + `)`
			historyBranch += ` and ` + exactHistoryEventMatchSQL(prefix, targetFile, target+"'$.index'", target+"'$.provider'")
		}
		historyBranch = `when ` + key + ` is not null then ` + historyBranch + ` and ` +
			historyReadFenceSQL(targetFile, key, target+"'$.min_ms'", target+"'$.max_ms'")
	}
	return append(conditions, `exists (
		select 1 from json_each(?) as credential_scope
		where (case
			`+historyBranch+`
			when credential_scope.value ->> '$.raw_index' = 1 then
				`+column("auth_file_snapshot")+` collate binary = credential_scope.value ->> '$.file'
				and `+column("auth_index")+` collate binary = credential_scope.value ->> '$.index'
			else (coalesce(`+column("auth_file_snapshot")+`, '') = credential_scope.value ->> '$.file'
				or (credential_scope.value ->> '$.legacy_source' = 1
					and coalesce(`+column("auth_file_snapshot")+`, '') = ''
					and `+column("source")+` = credential_scope.value ->> '$.file'))
				and lower(trim(coalesce(`+column("auth_index")+`, ''))) = credential_scope.value ->> '$.index'
				and (credential_scope.value ->> '$.provider' is null or `+provider+` = credential_scope.value ->> '$.provider')
		end)
		and (credential_scope.value ->> '$.min_ms' is null or `+column("timestamp_ms")+` >= credential_scope.value ->> '$.min_ms')
		and (credential_scope.value ->> '$.max_ms' is null or `+column("timestamp_ms")+` <= credential_scope.value ->> '$.max_ms')
	)`), append(args, string(encoded))
}

// exactHistoryEventMatchSQL mirrors scan_pages and scan_evidence: the physical
// snapshot must match byte-for-byte, and provider aliases used only by the
// compatibility graph (e.g. vertex-compat) must not extend scanned evidence.
// ExactHistoryEventMatchSQL exports the exact history-era predicate so rollup
// equivalence checks validate the identical provider, file, and auth_index rules.
func ExactHistoryEventMatchSQL(prefix, file, index, provider string) string {
	return exactHistoryEventMatchSQL(prefix, file, index, provider)
}

func exactHistoryEventMatchSQL(prefix, file, index, provider string) string {
	return prefix + "auth_file_snapshot collate binary = " + file +
		" and lower(trim(coalesce(" + prefix + "auth_index, ''))) = " + index +
		" and " + historyEventProviderSQL(prefix) + " = " + provider
}

// The graph and the usage read use separate snapshots. A changed evidence
// revision or revoked link must also fail in the event query's own snapshot.
func historyReadFenceSQL(file, key, from, until string) string {
	return `exists(select 1 from upgrade_credential_history_links l
		join upgrade_credential_autolink_candidates c on c.id = l.candidate_id
		join upgrade_credential_autolink_runs r on r.file collate binary = ` + file + `
		where c.pair_key = ` + key + ` and c.old_first_ms = ` + from + ` and c.old_last_ms = ` + until + `
		and l.status = 'active' and json_extract(c.evidence, '$.Version') = 1
		and json_extract(c.evidence, '$.UsageRevision') = r.usage_revision
		and json_extract(c.evidence, '$.BindingRevision') = r.binding_revision)`
}

func historyEventProviderSQL(prefix string) string {
	value := "coalesce(nullif(trim(" + prefix + "auth_provider_snapshot), ''), " + prefix + "provider, '')"
	// Match Go TrimSpace/ToLower for the scanner's ASCII provider identifiers.
	const spaces = "char(9,10,11,12,13,32,133,160,5760,8192,8193,8194,8195,8196,8197,8198,8199,8200,8201,8202,8232,8233,8239,8287,12288)"
	norm := "lower(replace(replace(replace(trim(" + value + ", " + spaces + "), '_', '-'), 'İ', 'i'), 'K', 'k'))"
	return "(case when " + norm + " in ('x-ai', 'grok') then 'xai' else " + norm + " end)"
}
