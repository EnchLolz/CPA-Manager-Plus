package credentiallineage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	d "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
)

const historyEvidenceLimit = 4096
const historyMaxShapes = 16

// HistoryUsageGroup is a bounded sketch. Raw payloads are neither loaded into
// Go nor checkpointed. Values rejected by the identity validators are replaced
// by an invalid marker, preserving the classifier's fail-closed result.
type HistoryUsageGroup struct {
	UsageEventIdentityGroup
	Tokens        int64
	NonOAuth      bool
	Shapes        []string
	shapeIDs      []int64
	lastShape     historyEvent
	lastShapeHash string
	Overflow      bool
}

func historyDigest(v any) string {
	data, _ := json.Marshal(v) // callers use only primitive values and fixed structs
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func historyBindings(ctx context.Context, q HistoryReader, file string) ([]ActiveCredentialBinding, error) {
	rows, err := q.QueryContext(ctx, `select binding_id,credential_id,runtime_identity,source_auth_id,auth_index,
		provider,physical_name,account_snapshot,account_id_snapshot,coalesce(observed_runtime_generation,''),first_seen_at_ms
		from gateway_credential_source_bindings where physical_name=? and retired_at_ms is null
		order by binding_id limit 65`, file)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []ActiveCredentialBinding
	for rows.Next() {
		var b ActiveCredentialBinding
		if err := rows.Scan(&b.BindingID, &b.CredentialID, &b.RuntimeIdentity, &b.SourceAuthID, &b.AuthIndex, &b.Provider,
			&b.PhysicalName, &b.AccountSnapshot, &b.AccountIDSnapshot, &b.ObservedRuntimeGeneration, &b.FirstSeenAtMS); err != nil {
			return nil, err
		}
		b.AuthIndex = strings.ToLower(strings.Trim(b.AuthIndex, " "))
		b.Provider = d.NormalizeProvider(b.Provider)
		result = append(result, b)
	}
	return result, rows.Err()
}

const historyEventColumns = `id,timestamp_ms,total_tokens,
	coalesce(nullif(trim(auth_provider_snapshot),''),provider,''),lower(trim(coalesce(auth_index,''))),
	trim(coalesce(account_snapshot,'')),trim(coalesce(auth_account_id_snapshot,'')),trim(coalesce(auth_project_id_snapshot,'')),
	case when json_type(case when json_valid(raw_json) then raw_json else '{}' end,'$.auth_id') in ('text','integer','real')
	then trim(cast(json_extract(raw_json,'$.auth_id') as text)) else '' end,
	trim(coalesce(raw_json,''),char(9,10,13,32)) <> '' and not json_valid(raw_json),
	lower(trim(coalesce(auth_type,'')))`

type historyEvent struct {
	id, ms, tokens                                                 int64
	provider, index, account, accountID, project, authID, authType string
	malformed                                                      bool
}

func (e *historyEvent) scan(rows *sql.Rows) error {
	err := rows.Scan(&e.id, &e.ms, &e.tokens, &e.provider, &e.index, &e.account, &e.accountID, &e.project, &e.authID, &e.malformed, &e.authType)
	e.provider = d.NormalizeProvider(e.provider)
	return err
}

func (e historyEvent) shape() string {
	return historyDigest([]any{e.account, e.accountID, e.project, e.authID, e.malformed, e.authType})
}

func (g *HistoryUsageGroup) eventShape(e historyEvent) string {
	prior := g.lastShape
	if g.lastShapeHash != "" && prior.account == e.account && prior.accountID == e.accountID &&
		prior.project == e.project && prior.authID == e.authID && prior.malformed == e.malformed && prior.authType == e.authType {
		return g.lastShapeHash
	}
	g.lastShape, g.lastShapeHash = e, e.shape()
	return g.lastShapeHash
}

func (e historyEvent) nonOAuth() bool {
	// Older collectors did not always persist auth_type. A file locator with
	// no type is evaluated against the remaining OAuth/file evidence; any
	// explicit non-OAuth type takes precedence over that inference.
	return e.authType != "" && e.authType != "oauth" && e.authType != "oauth_file"
}

func historyAddValue(dst *[]string, v string, valid func(string) bool) {
	if v == "" {
		return
	}
	if !valid(v) {
		v = "\x00"
	}
	if len(*dst) < historyMaxShapes && !slices.Contains(*dst, v) {
		*dst = append(*dst, v)
	}
}

func (g *HistoryUsageGroup) addEvidence(e historyEvent) {
	historyAddValue(&g.AccountSnapshots, e.account, func(s string) bool {
		return d.ValidateAccountSnapshot(s) || len(s) <= 128 && d.ValidateIdentifierField(s)
	})
	historyAddValue(&g.AccountIDSnapshots, e.accountID, d.ValidateAccountID)
	historyAddValue(&g.ProjectIDSnapshots, e.project, d.ValidateProjectID)
	historyAddValue(&g.RawAuthIDs, e.authID, d.ValidateIdentifierField)
}

func (f *HistoryScanFile) collectEvents(rows *sql.Rows) error {
	defer rows.Close()
	type key struct{ provider, index string }
	groups := make(map[key]*HistoryUsageGroup, len(f.Groups))
	providers := make(map[string]bool, len(f.Bindings))
	for _, b := range f.Bindings {
		if validHistoryProvider(b.Provider) {
			providers[b.Provider] = true
		}
	}
	for _, g := range f.Groups {
		groups[key{g.Provider, g.AuthIndex}] = g
	}
	for rows.Next() {
		var e historyEvent
		if err := e.scan(rows); err != nil {
			return err
		}
		if !providers[e.provider] {
			continue
		}
		if e.ms <= 0 || !validHistoryAuthIndex(e.index) {
			f.Overflow = true
			continue
		}
		k := key{e.provider, e.index}
		g := groups[k]
		if g == nil {
			// Large numbers of generations are not candidates for automation.
			// The overflow sentinel prevents the finite sketch from hiding them.
			if len(groups) >= 128 {
				f.Overflow = true
				continue
			}
			g = &HistoryUsageGroup{UsageEventIdentityGroup: UsageEventIdentityGroup{Provider: e.provider, AuthFileSnapshot: f.File,
				AuthIndex: e.index, MinTimestampMS: e.ms, MaxTimestampMS: e.ms}}
			groups[k] = g
			f.Groups = append(f.Groups, g)
		}
		g.EventCount++
		g.Tokens += e.tokens
		g.MinTimestampMS = min(g.MinTimestampMS, e.ms)
		g.MaxTimestampMS = max(g.MaxTimestampMS, e.ms)
		g.NonOAuth = g.NonOAuth || e.nonOAuth()
		if e.malformed {
			g.MalformedRawJSONCount++
		}
		if g.Overflow {
			continue
		}
		shape := g.eventShape(e)
		if !slices.Contains(g.Shapes, shape) {
			if len(g.Shapes) < historyMaxShapes {
				g.Shapes = append(g.Shapes, shape)
				g.shapeIDs = append(g.shapeIDs, e.id)
				g.addEvidence(e)
			} else {
				g.Overflow = true
			}
		}
	}
	return rows.Err()
}

func validHistoryAuthIndex(index string) bool {
	if index == "" || !d.ValidateBoundedNonSecret(index, 64) {
		return false
	}
	for _, ch := range index {
		if !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '_' || ch == '.') {
			return false
		}
	}
	return true
}

func validHistoryProvider(provider string) bool {
	return provider != "unknown" && auditProvider(provider) == provider
}

func validHistoryFile(file string) bool {
	return strings.TrimSpace(file) == file && strings.HasSuffix(strings.ToLower(file), ".json") &&
		!strings.ContainsAny(file, `/\`) && d.ValidateBoundedNonSecret(file, 256)
}

type historyEvidence struct {
	Version                                       int
	Gate, Binding, Pair                           string
	Epoch, BindingRevision, UsageRevision, HighID int64
	NewShapes                                     []string
	NewShapeIDs                                   []int64
}

func parseHistoryEvidence(raw string) (historyEvidence, bool) {
	var e historyEvidence
	if len(raw) > historyEvidenceLimit || json.Unmarshal([]byte(raw), &e) != nil || e.Version != 1 || e.HighID < 0 ||
		e.Epoch < 0 || e.BindingRevision < 0 || e.UsageRevision < 0 || len(e.NewShapes) > historyMaxShapes || len(e.NewShapeIDs) != len(e.NewShapes) {
		return e, false
	}
	for _, id := range e.NewShapeIDs {
		if id <= 0 || id > e.HighID {
			return e, false
		}
	}
	for _, value := range append([]string{e.Gate, e.Binding, e.Pair}, e.NewShapes...) {
		if len(value) != 64 {
			return e, false
		}
		if _, err := hex.DecodeString(value); err != nil {
			return e, false
		}
	}
	canonical, _ := json.Marshal(e)
	return e, string(canonical) == raw
}

func historyPairDigest(c d.DiscoveryCandidate) string {
	return historyDigest([]any{c.Provider, c.OldAuthIndex, c.OldFileName, c.NewAuthIndex, c.NewFileName, c.BindingFirstSeenMS, c.NewFirstSeenMS})
}

func (f *HistoryScanFile) Evidence(c d.DiscoveryCandidate, newGroup *HistoryUsageGroup) string {
	e := historyEvidence{Version: 1, Gate: f.Gate, Binding: historyBindingDigest(f.Bindings), Pair: historyPairDigest(c),
		Epoch: f.Epoch, BindingRevision: f.BindingRevision, UsageRevision: f.UsageRevision, HighID: f.HighID}
	if newGroup != nil {
		e.NewShapes = newGroup.Shapes
		e.NewShapeIDs = newGroup.shapeIDs
	}
	raw, _ := json.Marshal(e)
	return string(raw)
}

func historyBindingDigest(bindings []ActiveCredentialBinding) string {
	// A runtime restart can refresh generation without replacing the file binding.
	semantics := append([]ActiveCredentialBinding(nil), bindings...)
	for i := range semantics {
		semantics[i].ObservedRuntimeGeneration = ""
	}
	return historyDigest(semantics)
}

// checkHistoryBinding checks semantic binding evidence independently of the
// mutation fence so a scan can re-evaluate an existing auto-link.
func checkHistoryBinding(ctx context.Context, q HistoryReader, h d.HistoryCandidate) error {
	_, err := checkHistoryBindingEvidence(ctx, q, h)
	return err
}

func checkHistoryBindingEvidence(ctx context.Context, q HistoryReader, h d.HistoryCandidate) (historyEvidence, error) {
	e, ok := parseHistoryEvidence(h.Evidence)
	c := h.Candidate
	if !ok || c.NewFileName == "" || c.OldFileName != c.NewFileName || e.Pair != historyPairDigest(c) {
		return e, d.ErrHistoryStale
	}
	g, err := readHistoryGate(ctx, q)
	if err != nil {
		return e, err
	}
	if g.state != "ready" || g.fingerprint != e.Gate || c.OldLastSeenMS >= g.cutoff ||
		c.NewFirstSeenMS < g.cutoff || c.BindingFirstSeenMS < g.cutoff {
		return e, d.ErrHistoryStale
	}
	bindings, err := historyBindings(ctx, q, c.NewFileName)
	if err != nil {
		return e, err
	}
	if len(bindings) == 0 || historyBindingDigest(bindings) != e.Binding {
		return e, d.ErrHistoryStale
	}
	return e, nil
}

// checkHistoryCurrent is shared by the graph and status. An operator rescan
// does not hide a valid link; a committed mutation fences it immediately.
func checkHistoryCurrent(ctx context.Context, q HistoryReader, h d.HistoryCandidate, requireEpoch bool) (historyEvidence, error) {
	e, err := checkHistoryBindingEvidence(ctx, q, h)
	if err != nil {
		return e, err
	}
	var matching bool
	err = q.QueryRowContext(ctx, `select exists(select 1 from upgrade_credential_autolink_runs
		where file=? and usage_revision=? and binding_revision=? and
		(not ? or (select epoch from upgrade_credential_autolink_runs where file='')=?))`,
		h.Candidate.NewFileName, e.UsageRevision, e.BindingRevision, requireEpoch, e.Epoch).Scan(&matching)
	if err != nil {
		return e, err
	}
	if !matching {
		return e, d.ErrHistoryStale
	}
	return e, nil
}

func checkHistoryEstablishedEvidence(ctx context.Context, q HistoryReader, h d.HistoryCandidate) (historyEvidence, error) {
	e, err := checkHistoryCurrent(ctx, q, h, true)
	if err != nil {
		return e, err
	}
	missing, err := historyHasRawGap(ctx, q)
	if err != nil {
		return e, err
	}
	if missing {
		return e, d.ErrHistoryStale
	}
	return e, nil
}

// Close the bounded scan-to-write race before publishing a candidate.
func checkHistoryEvidence(ctx context.Context, q HistoryReader, h d.HistoryCandidate) error {
	e, err := checkHistoryEstablishedEvidence(ctx, q, h)
	if err != nil {
		return err
	}
	c := h.Candidate
	high, err := historyLastAppend(ctx, q, c.NewFileName)
	if err != nil || high <= e.HighID {
		return err
	}
	end, n, err := historyRowIDPage(ctx, q, e.HighID, high, historyPageSize+1)
	if err != nil {
		return err
	}
	if n > historyPageSize {
		return d.ErrHistoryStale
	}
	if n == 0 {
		return nil
	}
	rows, err := q.QueryContext(ctx, `select `+historyEventColumns+` from usage_events not indexed
		where id>? and id<=? and auth_file_snapshot collate binary=? order by id`, e.HighID, end, c.NewFileName)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var event historyEvent
		if err := event.scan(rows); err != nil {
			return err
		}
		if event.provider == c.Provider && (event.index != c.NewAuthIndex || event.ms < c.NewFirstSeenMS ||
			!slices.Contains(e.NewShapes, event.shape())) {
			return d.ErrHistoryStale
		}
	}
	return rows.Err()
}

func (r *Repository) ExistingHistoryLineage(ctx context.Context, c d.DiscoveryCandidate) (string, error) {
	// Match the persistence validator before scheduling any retries. These
	// locators cannot become valid by reading a fresh tail.
	edge := historyEdge(c, d.ProvenanceHistoryAuto)
	if edge.Validate() != nil || edge.CredentialKind != d.CredentialKindOAuthFile || edge.MemberDiscriminator != "" ||
		c.OldFileName != c.NewFileName || !validHistoryFile(c.NewFileName) ||
		c.OldAuthIndex != edge.OldAuthIndex || c.NewAuthIndex != edge.NewAuthIndex ||
		!validHistoryProvider(edge.Provider) ||
		!validHistoryAuthIndex(edge.OldAuthIndex) || !validHistoryAuthIndex(edge.NewAuthIndex) {
		return "", d.ErrHistoryStale
	}
	state, _, err := historyExplicitClaim(ctx, r.db, edge)
	return state, err
}
