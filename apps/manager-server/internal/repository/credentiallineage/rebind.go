package credentiallineage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	domain "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

type rebindReader interface {
	rowQuerier
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type rebindWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// RebindRuntimeState moves active runtime state in one immediate transaction.
// A preview uses the same decisions and an in-memory overlay, with no writer.
func (r *Repository) RebindRuntimeState(ctx context.Context, opts domain.RebindRuntimeStateOptions) (domain.RebindRuntimeStateReport, error) {
	report := domain.RebindRuntimeStateReport{DryRun: opts.DryRun}
	if r == nil || r.db == nil {
		return report, errors.New("credential lineage repository is not initialized")
	}
	if opts.ProvenanceFilter != "" && !opts.ProvenanceFilter.IsValid() {
		return report, fmt.Errorf("%w: invalid runtime rebind provenance filter", domain.ErrInvalidLineage)
	}
	if opts.NowMS == 0 {
		opts.NowMS = time.Now().UnixMilli()
	}
	var err error
	if opts.DryRun {
		var tx *sql.Tx
		tx, err = r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err == nil {
			defer func() { _ = tx.Rollback() }()
			err = rebindRuntimeStateTx(ctx, tx, nil, opts, &report)
		}
	} else {
		err = withImmediateTx(ctx, r.db, func(conn *sql.Conn) error {
			return rebindRuntimeStateTx(ctx, conn, conn, opts, &report)
		})
	}
	if err != nil {
		return domain.RebindRuntimeStateReport{DryRun: opts.DryRun}, fmt.Errorf("rebind credential runtime state: %w", err)
	}
	return report, nil
}

const (
	rebindAuditTable = "upgrade_credential_runtime_rebinds"
	rebindRunTable   = "upgrade_credential_runtime_rebind_runs"
)

func rebindObjectExists(ctx context.Context, q rebindReader, kind, name string) (bool, error) {
	var exists bool
	err := q.QueryRowContext(ctx, `select exists(select 1 from sqlite_master where type = ? and name = ?)`, kind, name).Scan(&exists)
	return exists, err
}

type runtimeLocator struct {
	provider, file, index, member string
}

func rebindLocator(provider, file, index, member string) runtimeLocator {
	return runtimeLocator{runtimeProvider(provider), strings.TrimSpace(file), strings.TrimSpace(index), strings.TrimSpace(member)}
}

func (loc runtimeLocator) graphKey() runtimeLocator {
	loc.provider = domain.CanonicalScopeProvider(loc.provider)
	loc.index = strings.ToLower(loc.index)
	return loc
}

type runtimePhysicalKey struct{ file, index string }

// overlapKey fences cross-lane claims, not exact-case destination SQL keys.
func (loc runtimeLocator) overlapKey() runtimePhysicalKey {
	return runtimePhysicalKey{foldLocatorField(loc.file), foldLocatorField(loc.index)}
}

// Source rows match by exact filename and EqualFold index.
func (loc runtimeLocator) sourceKey() runtimePhysicalKey {
	return runtimePhysicalKey{loc.file, foldLocatorField(loc.index)}
}

func runtimeOld(link domain.LineageLink) runtimeLocator {
	return rebindLocator(link.Provider, link.OldFileName, link.OldAuthIndex, link.MemberDiscriminator)
}

func runtimeNew(link domain.LineageLink) runtimeLocator {
	return rebindLocator(link.Provider, link.NewFileName, link.NewAuthIndex, link.MemberDiscriminator)
}

type runtimeRebindPlan struct {
	link      domain.LineageLink
	old, head runtimeLocator
	terminal  domain.ScopeLocator
	path      []runtimeLocator
	pathEdges []domain.LineageLink
	conflict  string
	identity  rebindIdentity
	auditKey  string
}

// Follow stored edges as well as the history graph: the latter omits invalid
// edges and normalizes its locators, neither of which is safe for runtime writes.
func (p *runtimeRebindPlan) walkStoredPath(byOld map[runtimeLocator][]domain.LineageLink) bool {
	p.path = append(p.path, p.old)
	for edge := p.link; ; {
		p.pathEdges = append(p.pathEdges, edge)
		p.head = runtimeNew(edge)
		p.path = append(p.path, p.head)
		edges := byOld[p.head.graphKey()]
		if len(edges) == 0 {
			return true
		}
		if len(edges) != 1 || len(p.pathEdges) >= domain.MaxHistoryScopeDepth {
			return false
		}
		edge = edges[0]
	}
}

func inRuntimeRebindScope(link domain.LineageLink, opts domain.RebindRuntimeStateOptions) bool {
	return (opts.ProvenanceFilter == "" || opts.ProvenanceFilter == link.ProvenanceKind) &&
		(opts.UpgradeOperationID <= 0 || opts.UpgradeOperationID == link.UpgradeOperationID) &&
		(opts.DestinationRuntimeGeneration == "" || opts.DestinationRuntimeGeneration == link.DestinationRuntimeGeneration)
}

func (p runtimeRebindPlan) visitsSource(other runtimeRebindPlan) bool {
	for _, edge := range p.pathEdges {
		if edge.ID == other.link.ID {
			return true
		}
	}
	return false
}

func (p runtimeRebindPlan) usesOnlyLineageKeys(allowed map[string]bool) bool {
	for _, edge := range p.pathEdges {
		if !allowed[edge.LineageKey] {
			return false
		}
	}
	return true
}

func planRuntimeRebinds(links []domain.LineageLink, opts domain.RebindRuntimeStateOptions) ([]runtimeRebindPlan, map[runtimePhysicalKey][]domain.LineageLink) {
	graph := domain.BuildActiveLineageGraph(links)
	byOld := make(map[runtimeLocator][]domain.LineageLink, len(links))
	claims := make(map[runtimePhysicalKey][]domain.LineageLink, len(links))
	for _, link := range links {
		old := runtimeOld(link)
		byOld[old.graphKey()] = append(byOld[old.graphKey()], link)
		claims[old.sourceKey()] = append(claims[old.sourceKey()], link)
	}
	plans := make([]runtimeRebindPlan, 0, len(links))
	byHead := make(map[runtimePhysicalKey][]int)
	for _, link := range links {
		p := runtimeRebindPlan{link: link, old: runtimeOld(link)}
		terminal, ok := graph.ResolveActiveTerminalHead(p.old.provider, p.old.index, p.old.file, p.old.member)
		p.terminal = terminal
		if p.walkStoredPath(byOld) {
			byHead[p.head.overlapKey()] = append(byHead[p.head.overlapKey()], len(plans))
		}
		resolvedHead := rebindLocator(terminal.Provider, terminal.FileName, terminal.AuthIndex, terminal.MemberDiscriminator)
		if !ok || len(byOld[p.old.graphKey()]) != 1 || len(byOld[p.head.graphKey()]) != 0 ||
			len(p.pathEdges) != terminal.HopDepth || p.head.graphKey() != resolvedHead.graphKey() {
			p.conflict = "active lineage does not resolve to a unique terminal destination"
		}
		for _, edge := range p.pathEdges {
			if !inRuntimeRebindScope(edge, opts) {
				p.conflict = "lineage path is outside the requested cutover scope"
			}
			if runtimeProvider(edge.Provider) != p.old.provider {
				p.conflict = "lineage path crosses runtime providers"
			}
		}
		plans = append(plans, p)
	}
	for _, group := range byHead {
		if len(group) < 2 {
			continue
		}
		// A physical head is shared safely only by sources on one chain.
		// Wildcard and explicit lanes (even distinct explicit lanes) share SQL keys.
		farthest := group[0]
		for _, i := range group[1:] {
			if len(plans[i].pathEdges) > len(plans[farthest].pathEdges) {
				farthest = i
			}
		}
		for _, i := range group {
			if !plans[farthest].visitsSource(plans[i]) {
				for _, j := range group {
					plans[j].conflict = "independent lineage paths claim the same terminal destination"
				}
				break
			}
		}
	}
	for i := range plans {
		p := &plans[i]
		// Include intermediate sources so an independent path cannot claim a
		// physical locator which is inside another lane's cutover path.
		for _, node := range p.path[:len(p.path)-1] {
			for _, j := range byHead[node.overlapKey()] {
				if !p.visitsSource(plans[j]) && !plans[j].visitsSource(*p) {
					p.conflict = "independent lineage paths share a runtime source and destination"
					plans[j].conflict = p.conflict
				}
			}
		}
	}
	// Only execution is scoped; independent active claims above are not.
	var allowed map[string]bool
	if opts.RestrictToLineageKeys {
		allowed = make(map[string]bool, len(opts.AllowedLineageKeys))
		for _, key := range opts.AllowedLineageKeys {
			allowed[key] = true
		}
	}
	selected := plans[:0]
	for _, p := range plans {
		if inRuntimeRebindScope(p.link, opts) && (!opts.RestrictToLineageKeys || p.usesOnlyLineageKeys(allowed)) {
			p.auditKey = p.link.ComputeLineageKey()
			// Use the stored evidence: the history projection can discard marker provenance.
			for _, edge := range p.pathEdges {
				p.identity = p.identity.withEvidence(lineageRuntimeIdentity(edge))
			}
			selected = append(selected, p)
		}
	}
	sort.SliceStable(selected, func(i, j int) bool {
		if a, b := selected[i].terminal.HopDepth, selected[j].terminal.HopDepth; a != b {
			return a < b
		}
		return selected[i].link.LineageKey < selected[j].link.LineageKey
	})
	return selected, claims
}

type deleteIntentFence struct {
	files     map[string]bool
	locators  map[[2]string]bool
	uncertain bool
}

func readDeleteIntentFence(ctx context.Context, q rebindReader) (deleteIntentFence, error) {
	const table = "gateway_credential_delete_intents"
	exists, err := rebindObjectExists(ctx, q, "table", table)
	if err != nil || !exists {
		return deleteIntentFence{}, err
	}
	var hasOwnership bool
	if err := q.QueryRowContext(ctx, `select exists(select 1 from pragma_table_info('gateway_credential_delete_intents')
		where name = 'revoked_ownership_json')`).Scan(&hasOwnership); err != nil {
		return deleteIntentFence{}, err
	}
	query := `select physical_name, '' from gateway_credential_delete_intents`
	if hasOwnership {
		query = `select physical_name, coalesce(revoked_ownership_json, '') from gateway_credential_delete_intents`
	}
	rows, err := q.QueryContext(ctx, query)
	if err != nil {
		return deleteIntentFence{}, err
	}
	defer rows.Close()
	fence := deleteIntentFence{files: make(map[string]bool), locators: make(map[[2]string]bool)}
	for rows.Next() {
		var physical, raw string
		if err := rows.Scan(&physical, &raw); err != nil {
			return deleteIntentFence{}, err
		}
		fence.files[foldLocatorField(physical)] = true
		if !hasOwnership {
			continue
		}
		if strings.TrimSpace(raw) == "" {
			fence.uncertain = true
			continue
		}
		// Current entries use the ownership model's Go field names; also
		// accept snake_case persisted by other writers.
		var ownership []struct {
			FileName, AuthIndex string
			WireFileName        string `json:"file_name"`
			WireAuthIndex       string `json:"auth_index"`
		}
		if err := json.Unmarshal([]byte(raw), &ownership); err != nil || ownership == nil {
			fence.uncertain = true
			continue
		}
		for _, item := range ownership {
			file, index := foldLocatorField(item.FileName), foldLocatorField(item.AuthIndex)
			wireFile, wireIndex := foldLocatorField(item.WireFileName), foldLocatorField(item.WireAuthIndex)
			if (file != "" && wireFile != "" && file != wireFile) || (index != "" && wireIndex != "" && index != wireIndex) {
				fence.uncertain = true
				continue
			}
			if file == "" {
				file = wireFile
			}
			if index == "" {
				index = wireIndex
			}
			if file == "" {
				fence.uncertain = true
				continue
			}
			if index == "" {
				fence.files[file] = true
			} else {
				fence.locators[[2]string{file, index}] = true
			}
		}
	}
	return fence, rows.Err()
}

func foldLocatorField(value string) string {
	// Canonicalize each SimpleFold cycle so lookup is equivalent to EqualFold.
	return strings.Map(func(r rune) rune {
		min := r
		for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
			if next < min {
				min = next
			}
		}
		return min
	}, strings.TrimSpace(value))
}

func (f deleteIntentFence) blocks(loc runtimeLocator) bool {
	file := foldLocatorField(loc.file)
	return f.uncertain || f.files[file] || f.locators[[2]string{file, foldLocatorField(loc.index)}]
}

func rebindRuntimeStateTx(ctx context.Context, q rebindReader, w rebindWriter, opts domain.RebindRuntimeStateOptions, report *domain.RebindRuntimeStateReport) error {
	auditExists, runExists, err := runtimeRebindAuditSchema(ctx, q)
	if err != nil {
		return err
	}
	if w != nil && (!auditExists || !runExists) {
		return errors.New("runtime rebind requires both audit tables")
	}
	linksExist, err := rebindObjectExists(ctx, q, "table", "upgrade_credential_lineage_links")
	if err != nil {
		return err
	}
	report.SchemaInitialized = linksExist && auditExists && runExists
	if !linksExist {
		return persistRuntimeRebind(ctx, q, w, opts, nil, report)
	}
	rows, err := q.QueryContext(ctx, lineageSelectBase+" where status = 'active' order by id")
	if err != nil {
		return err
	}
	links, err := scanLineageLinks(rows)
	_ = rows.Close()
	if err != nil {
		return err
	}
	plans, claims := planRuntimeRebinds(links, opts)
	report.EvaluatedLinks = len(plans)
	if len(plans) == 0 {
		return persistRuntimeRebind(ctx, q, w, opts, plans, report)
	}
	fence, err := readDeleteIntentFence(ctx, q)
	if err != nil {
		return fmt.Errorf("read credential delete intents: %w", err)
	}
	states := make([]runtimeRebindTable, 0, len(rebindTables))
	for _, spec := range rebindTables {
		exists, err := rebindObjectExists(ctx, q, "table", string(spec.table))
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		var legacy bool
		if spec.legacyIndex != "" {
			legacy, err = rebindObjectExists(ctx, q, "index", spec.legacyIndex)
			if err != nil {
				return err
			}
		}
		states = append(states, runtimeRebindTable{spec: spec, legacy: legacy, byFile: make(map[string][]*runtimeRebindRow)})
	}
	for _, p := range plans {
		for i := range states {
			s := &states[i]
			if err := s.rebind(ctx, q, w, p, claims[p.old.sourceKey()], fence, opts, report); err != nil {
				return fmt.Errorf("%s: %w", s.spec.table, err)
			}
		}
	}
	return persistRuntimeRebind(ctx, q, w, opts, plans, report)
}

type runtimeRebindTableSpec struct {
	table        domain.RuntimeRebindTargetTable
	legacyIndex  string
	selectByFile string
}

var rebindTables = []runtimeRebindTableSpec{
	{domain.RuntimeRebindTableQuotaCooldowns, "idx_quota_cooldowns_active_owner", `
		select id, coalesce(auth_index, ''), coalesce(provider, ''), coalesce(account_snapshot, ''),
		       owner, coalesce(evidence_json, '')
		from quota_cooldowns where auth_file_name = ? and status = 'active' order by id`},
	{domain.RuntimeRebindTableAccountActionCandidates, "idx_account_action_candidates_pending_file_action", `
		select id, coalesce(auth_index, ''), coalesce(provider, ''), coalesce(account_snapshot, ''),
		       action_type, coalesce(trim(reason_code), ''), coalesce(account_id_snapshot, '')
		from account_action_candidates where auth_file_name = ? and status = 'pending' order by id`},
	{domain.RuntimeRebindTableCodexInspectionOwnership, "", `
		select auth_index, provider, account_snapshot, account_id
		from codex_inspection_disable_ownership where file_name = ? order by provider, auth_index, account_id, account_snapshot`},
}

type runtimeRebindRow struct {
	id                                        int64
	file, index, provider, account, accountID string
	group, reason, evidence                   string // Owner or action type, action reason, cooldown identity evidence.
	inactive                                  bool
	touched                                   bool // Stable cached row identity (ID or ownership PK), even after moving.
}

// Only identity, locator and active-state changes affect later decisions;
// aggregate values and timestamps are computed by SQL when applying a move.
type runtimeRebindTable struct {
	spec   runtimeRebindTableSpec
	legacy bool
	byFile map[string][]*runtimeRebindRow
}

func (s *runtimeRebindTable) loadFile(ctx context.Context, q rebindReader, file string) ([]*runtimeRebindRow, error) {
	if cached, ok := s.byFile[file]; ok {
		return cached, nil
	}
	rows, err := q.QueryContext(ctx, s.spec.selectByFile, file)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var found []*runtimeRebindRow
	for rows.Next() {
		row := &runtimeRebindRow{file: file}
		switch s.spec.table {
		case domain.RuntimeRebindTableQuotaCooldowns:
			err = rows.Scan(&row.id, &row.index, &row.provider, &row.account, &row.group, &row.evidence)
		case domain.RuntimeRebindTableAccountActionCandidates:
			err = rows.Scan(&row.id, &row.index, &row.provider, &row.account, &row.group, &row.reason, &row.accountID)
		case domain.RuntimeRebindTableCodexInspectionOwnership:
			err = rows.Scan(&row.index, &row.provider, &row.account, &row.accountID)
		}
		if err != nil {
			return nil, err
		}
		found = append(found, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	s.byFile[file] = found
	return found, nil
}

func runtimeProvider(value string) string {
	return domain.NormalizeProvider(value)
}

func compatibleProvider(a, b string) bool {
	a, b = runtimeProvider(a), runtimeProvider(b)
	return a == "" || b == "" || a == b
}

// The SQL expression indexes use SQLite trim(), not case folding.
func runtimeIndex(index string) string { return strings.Trim(index, " ") }

func (s *runtimeRebindTable) rebind(ctx context.Context, q rebindReader, w rebindWriter, p runtimeRebindPlan,
	claims []domain.LineageLink, fence deleteIntentFence, opts domain.RebindRuntimeStateOptions, report *domain.RebindRuntimeStateReport) error {
	if p.old.index == "" || p.old.file == "" {
		return nil
	}
	oldRows, err := s.loadFile(ctx, q, p.old.file)
	if err != nil {
		return err
	}
	emit := func(outcome domain.RuntimeRebindOutcome, affected int, reason string) {
		recordRebindItem(report, domain.RuntimeRebindItem{
			LineageKey: p.auditKey, ProvenanceKind: auditProvenance(p.link.ProvenanceKind), TargetTable: s.spec.table,
			Provider: auditProvider(p.old.provider), OldAuthIndex: auditAuthIndex(p.old.index), NewAuthIndex: auditAuthIndex(p.head.index),
			DestinationRuntimeGeneration: opts.DestinationRuntimeGeneration, UpgradeOperationID: opts.UpgradeOperationID, UpgradeAttempt: opts.UpgradeAttempt,
			Outcome: outcome, AffectedRows: affected, Reason: reason, CreatedAtMS: opts.NowMS,
		})
	}
	var fenced domain.RuntimeRebindOutcome
	var fenceReason string
	for _, node := range p.path {
		if fence.blocks(node) {
			fenced, fenceReason = domain.RuntimeRebindOutcomeSkippedPendingDeleteIntent, "pending credential delete intent"
			break
		}
	}
	if fenced == "" && p.conflict != "" {
		fenced, fenceReason = domain.RuntimeRebindOutcomeSkippedConflict, p.conflict
	}
	codex := p.old.provider == "codex"
	sourceLinkIdentity := lineageRuntimeIdentity(p.link)
	for _, old := range oldRows {
		if old.inactive || old.touched || old.file != p.old.file || !strings.EqualFold(runtimeIndex(old.index), p.old.index) || !compatibleProvider(old.provider, p.old.provider) {
			continue
		}
		sourceIdentity := s.rowIdentity(old, codex)
		matches := sourceIdentity.agrees(sourceLinkIdentity)
		matchingClaims, sibling := 0, false
		for _, other := range claims {
			if other.ID == p.link.ID || !compatibleProvider(old.provider, other.Provider) {
				continue
			}
			otherID := lineageRuntimeIdentity(other)
			rowID := sourceIdentity
			if otherCodex := runtimeProvider(other.Provider) == "codex"; otherCodex != codex {
				rowID = s.rowIdentity(old, otherCodex)
			}
			possibleClaim := rowID.agrees(otherID)
			if otherID.invalid {
				// Malformed evidence cannot attribute the row, but it can still
				// make ownership ambiguous unless the known fields disagree.
				possibleClaim = rowID.compatibleFields(otherID)
			}
			if !possibleClaim {
				continue
			}
			matchingClaims++
			member := strings.TrimSpace(other.MemberDiscriminator)
			sibling = !otherID.invalid && member != "" && p.old.member != "" && member != p.old.member
		}
		if !matches && matchingClaims == 1 && sibling {
			continue // The row belongs to a different, uniquely matching explicit lane.
		}
		if p.identity.malformedMarker {
			emit(domain.RuntimeRebindOutcomeSkippedIdentityMismatch, 0, "lineage path contains malformed account identity evidence")
			continue
		}
		if fenced != "" {
			emit(fenced, 0, fenceReason)
			break // Link-level fence: one item per matching table.
		}
		if !matches || !p.identity.agrees(sourceIdentity) {
			emit(domain.RuntimeRebindOutcomeSkippedIdentityMismatch, 0, "source row identity differs from lineage identity")
			continue
		}
		if matchingClaims != 0 {
			emit(domain.RuntimeRebindOutcomeSkippedConflict, 0, "multiple lineage lanes may own the source row")
			continue
		}
		headRows, err := s.loadFile(ctx, q, p.head.file)
		if err != nil {
			return err
		}
		target, skip, reason := s.targetFor(old, headRows, p, p.identity.withEvidence(sourceIdentity))
		if skip != "" {
			emit(skip, 0, reason)
			continue
		}
		var merged runtimeRebindRow
		if target != nil {
			merged = s.mergedIdentity(old, target, codex)
		}
		if w != nil {
			if err := s.apply(ctx, w, p, old, target, merged, opts.NowMS); err != nil {
				return err
			}
		}
		old.touched = true
		if target != nil {
			merged.touched = true
			*target = merged
			old.inactive = true
			emit(domain.RuntimeRebindOutcomeMerged, 2, "")
		} else {
			old.file, old.index = p.head.file, p.head.index
			if p.old.file != p.head.file {
				s.byFile[p.head.file] = append(headRows, old)
			}
			emit(domain.RuntimeRebindOutcomeRebound, 1, "")
		}
	}
	return nil
}

func (s *runtimeRebindTable) targetFor(old *runtimeRebindRow, rows []*runtimeRebindRow, p runtimeRebindPlan, identity rebindIdentity) (*runtimeRebindRow, domain.RuntimeRebindOutcome, string) {
	var target *runtimeRebindRow
	count := 0
	for _, row := range rows {
		if row == old || row.inactive || row.file != p.head.file || row.group != old.group {
			continue
		}
		if s.spec.table == domain.RuntimeRebindTableCodexInspectionOwnership {
			// Ownership is keyed by its full, exact stored PK, including provider
			// and account snapshots. A differently keyed row is a separate owner.
			if runtimeIndex(row.index) == p.head.index && row.provider == old.provider && row.accountID == old.accountID && row.account == old.account {
				// Prefer the stored exact PK if a pre-existing padded key also matches.
				if row.index == p.head.index {
					target, count = row, 1
					break
				}
				target = row
				count++
			}
			continue
		}
		if runtimeIndex(row.index) != p.head.index || row.reason != old.reason {
			if s.legacy {
				return nil, domain.RuntimeRebindOutcomeSkippedLegacyIndex, "legacy index prevents a separate destination row"
			}
			continue
		}
		target = row
		count++
	}
	if count > 1 {
		return nil, domain.RuntimeRebindOutcomeSkippedConflict, "multiple rows match the destination identity"
	}
	if target != nil && (!compatibleProvider(old.provider, target.provider) || !compatibleProvider(target.provider, p.head.provider) ||
		!identity.agrees(s.rowIdentity(target, p.old.provider == "codex"))) {
		return nil, domain.RuntimeRebindOutcomeSkippedConflict, "destination row has incompatible identity evidence"
	}
	return target, "", ""
}

type rebindIdentity struct {
	accountID, snapshot, member, project string
	invalid, malformedMarker             bool
}

func (id rebindIdentity) agrees(other rebindIdentity) bool {
	return !id.invalid && !other.invalid && id.compatibleFields(other)
}

func (id rebindIdentity) compatibleFields(other rebindIdentity) bool {
	return (id.accountID == "" || other.accountID == "" || id.accountID == other.accountID) &&
		(id.snapshot == "" || other.snapshot == "" || id.snapshot == other.snapshot) &&
		(id.member == "" || other.member == "" || id.member == other.member) &&
		(id.project == "" || other.project == "" || id.project == other.project)
}

func runtimeIdentity(codex bool, accountID, member string) rebindIdentity {
	id := rebindIdentity{accountID: strings.TrimSpace(accountID), member: strings.TrimSpace(member)}
	if codex {
		id.member, _ = usageidentity.NormalizeCodexMemberSnapshot(id.member)
	}
	return id
}

func runtimeSnapshotIdentity(codex bool, accountID, snapshot string) rebindIdentity {
	id := runtimeIdentity(codex, accountID, snapshot)
	// Compare non-empty stored snapshots without treating Codex display labels
	// as member evidence. Email-shaped snapshots use Codex's normalization.
	id.snapshot = id.member
	if id.snapshot == "" {
		id.snapshot = strings.TrimSpace(snapshot)
	}
	return id
}

func lineageRuntimeIdentity(link domain.LineageLink) rebindIdentity {
	codex := runtimeProvider(link.Provider) == "codex"
	id := runtimeSnapshotIdentity(codex, link.AccountIDSnapshot, link.AccountSnapshot)
	project := link.ProjectIDSnapshot
	if usageidentity.HasCodexAccountIDSnapshotMarker(project) {
		workspace := usageidentity.CodexAccountIDFromSnapshot(project)
		if workspace == "" {
			id.invalid, id.malformedMarker = true, true
		} else if codex {
			id = id.withEvidence(rebindIdentity{accountID: workspace})
			project = ""
		}
	}
	id.project = strings.TrimSpace(project)
	// Plugin discriminators encode independent account and member evidence.
	// id: is the source auth ID, not a workspace/account ID.
	for _, part := range strings.Split(link.MemberDiscriminator, "|") {
		label, value, found := strings.Cut(part, ":")
		if !found {
			if codex {
				id = id.withEvidence(runtimeIdentity(true, "", part))
			}
			continue
		}
		switch label {
		case "acct":
			id = id.withEvidence(runtimeIdentity(codex, value, ""))
		case "member":
			id = id.withEvidence(runtimeIdentity(codex, "", value))
		}
	}
	return id
}

func (id rebindIdentity) withEvidence(other rebindIdentity) rebindIdentity {
	id.invalid = !id.agrees(other)
	id.malformedMarker = id.malformedMarker || other.malformedMarker
	if id.accountID == "" {
		id.accountID = other.accountID
	}
	if id.snapshot == "" {
		id.snapshot = other.snapshot
	}
	if id.member == "" {
		id.member = other.member
	}
	if id.project == "" {
		id.project = other.project
	}
	return id
}

func (s *runtimeRebindTable) rowIdentity(row *runtimeRebindRow, codex bool) rebindIdentity {
	id := runtimeSnapshotIdentity(codex, row.accountID, row.account)
	if codex && s.spec.table == domain.RuntimeRebindTableQuotaCooldowns {
		workspace, member, present, valid := usageidentity.ReadCodexCooldownIdentity(row.evidence, row.account)
		if present {
			id = id.withEvidence(rebindIdentity{accountID: workspace, member: member, invalid: !valid})
		}
	}
	return id
}

// Keep the destination evidence, filling only omissions from a compatible
// source. Use the same result for SQL and the dry-run/next-hop overlay.
func (s *runtimeRebindTable) mergedIdentity(old, target *runtimeRebindRow, codex bool) runtimeRebindRow {
	merged := *target
	if !s.rowIdentity(old, codex).agrees(s.rowIdentity(target, codex)) {
		return merged
	}
	switch s.spec.table {
	case domain.RuntimeRebindTableQuotaCooldowns:
		if strings.TrimSpace(merged.account) == "" {
			merged.account = old.account
		}
		if codex {
			workspace, member, present, valid := usageidentity.ReadCodexCooldownIdentity(old.evidence, old.account)
			_, _, hasDestinationIdentity, _ := usageidentity.ReadCodexCooldownIdentity(target.evidence, target.account)
			if present && valid && !hasDestinationIdentity {
				var fields map[string]json.RawMessage
				if json.Unmarshal([]byte(target.evidence), &fields) != nil || fields == nil {
					fields = make(map[string]json.RawMessage)
				}
				fields["workspace"], _ = json.Marshal(workspace)
				fields["member"], _ = json.Marshal(member)
				encoded, _ := json.Marshal(fields)
				merged.evidence = string(encoded)
			}
		}
	case domain.RuntimeRebindTableAccountActionCandidates:
		if strings.TrimSpace(merged.account) == "" {
			merged.account = old.account
		}
		if strings.TrimSpace(merged.accountID) == "" {
			merged.accountID = old.accountID
		}
	}
	return merged
}

const mergedRuntimeStateReason = "merged during credential lineage cutover"

func (s *runtimeRebindTable) apply(ctx context.Context, w rebindWriter, p runtimeRebindPlan, old, target *runtimeRebindRow, merged runtimeRebindRow, nowMS int64) error {
	switch s.spec.table {
	case domain.RuntimeRebindTableQuotaCooldowns:
		if target == nil {
			return changeRuntimeRow(ctx, w, `update quota_cooldowns
				set auth_file_name = ?, auth_index = ?, updated_at_ms = max(updated_at_ms + 1, ?)
				where id = ? and status = 'active'`, p.head.file, p.head.index, nowMS, old.id)
		}
		if err := changeRuntimeRow(ctx, w, `update quota_cooldowns as dst
			set account_snapshot = ?, evidence_json = ?,
			(recover_at_ms, disabled_at_ms, pre_disabled_state, updated_at_ms) = (
				select max(dst.recover_at_ms, src.recover_at_ms), min(dst.disabled_at_ms, src.disabled_at_ms),
				       dst.pre_disabled_state | src.pre_disabled_state, max(dst.updated_at_ms, src.updated_at_ms, ?) + 1
				from quota_cooldowns as src where src.id = ? and src.status = 'active'
			) where dst.id = ? and dst.status = 'active'`, merged.account, merged.evidence, nowMS, old.id, target.id); err != nil {
			return err
		}
		return changeRuntimeRow(ctx, w, `update quota_cooldowns set status = 'skipped', last_error = ?,
			updated_at_ms = max(updated_at_ms + 1, ?) where id = ? and status = 'active'`, mergedRuntimeStateReason, nowMS, old.id)
	case domain.RuntimeRebindTableAccountActionCandidates:
		if target == nil {
			return changeRuntimeRow(ctx, w, `update account_action_candidates
				set auth_file_name = ?, auth_index = ?, auto_disable_eligible = 0, updated_at_ms = max(updated_at_ms + 1, ?)
				where id = ? and status = 'pending'`, p.head.file, p.head.index, nowMS, old.id)
		}
		// The destination keeps its own eligibility. Preserve the earliest
		// auto-disable timestamp and any compatible missing identity evidence.
		if err := changeRuntimeRow(ctx, w, `update account_action_candidates as dst
			set account_snapshot = ?, account_id_snapshot = ?,
			(hit_count, first_seen_at_ms, last_seen_at_ms, auto_disabled_at_ms, updated_at_ms) = (
				select dst.hit_count + src.hit_count, min(dst.first_seen_at_ms, src.first_seen_at_ms),
				       max(dst.last_seen_at_ms, src.last_seen_at_ms),
				       coalesce(min(dst.auto_disabled_at_ms, src.auto_disabled_at_ms), dst.auto_disabled_at_ms, src.auto_disabled_at_ms),
				       max(dst.updated_at_ms, src.updated_at_ms, ?) + 1
				from account_action_candidates as src where src.id = ? and src.status = 'pending'
			) where dst.id = ? and dst.status = 'pending'`, merged.account, merged.accountID, nowMS, old.id, target.id); err != nil {
			return err
		}
		return changeRuntimeRow(ctx, w, `update account_action_candidates set status = 'ignored', last_error = ?,
			updated_at_ms = max(updated_at_ms + 1, ?) where id = ? and status = 'pending'`, mergedRuntimeStateReason, nowMS, old.id)
	case domain.RuntimeRebindTableCodexInspectionOwnership:
		const key = ` file_name = ? and provider = ? and auth_index = ? and account_id = ? and account_snapshot = ?`
		if target == nil {
			return changeRuntimeRow(ctx, w, `update codex_inspection_disable_ownership
				set file_name = ?, auth_index = ?, updated_at_ms = max(updated_at_ms + 1, ?) where`+key,
				p.head.file, p.head.index, nowMS, old.file, old.provider, old.index, old.accountID, old.account)
		}
		if err := changeRuntimeRow(ctx, w, `update codex_inspection_disable_ownership as dst
			set (disabled_at_ms, updated_at_ms) = (
				select min(dst.disabled_at_ms, src.disabled_at_ms), max(dst.updated_at_ms, src.updated_at_ms, ?) + 1
				from codex_inspection_disable_ownership as src where`+key+`
			) where`+key,
			nowMS, old.file, old.provider, old.index, old.accountID, old.account,
			target.file, target.provider, target.index, target.accountID, target.account); err != nil {
			return err
		}
		return changeRuntimeRow(ctx, w, `delete from codex_inspection_disable_ownership where`+key,
			old.file, old.provider, old.index, old.accountID, old.account)
	default:
		return errors.New("unknown runtime rebind table")
	}
}

func changeRuntimeRow(ctx context.Context, w rebindWriter, query string, args ...any) error {
	result, err := w.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != 1 {
		return fmt.Errorf("expected one runtime row to change, got %d", n)
	}
	return err
}

func recordRebindItem(report *domain.RebindRuntimeStateReport, item domain.RuntimeRebindItem) {
	report.Items = append(report.Items, item)
	countRebindOutcome(report, item.Outcome, 1)
}

func countRebindOutcome(report *domain.RebindRuntimeStateReport, outcome domain.RuntimeRebindOutcome, count int) {
	switch outcome {
	case domain.RuntimeRebindOutcomeRebound:
		report.ReboundCount += count
	case domain.RuntimeRebindOutcomeMerged:
		report.MergedCount += count
	case domain.RuntimeRebindOutcomeSkippedConflict:
		report.SkippedConflictCount += count
		report.SkippedCount += count
	case domain.RuntimeRebindOutcomeSkippedPendingDeleteIntent:
		report.SkippedPendingDeleteCount += count
		report.SkippedCount += count
	case domain.RuntimeRebindOutcomeSkippedLegacyIndex:
		report.SkippedLegacyIndexCount += count
		report.SkippedCount += count
	case domain.RuntimeRebindOutcomeSkippedIdentityMismatch:
		report.SkippedIdentityMismatchCount += count
		report.SkippedCount += count
	}
}

func auditProvenance(kind domain.ProvenanceKind) domain.ProvenanceKind {
	if kind.IsValid() {
		return kind
	}
	return "unknown"
}

func auditProvider(provider string) string {
	if len(provider) == 0 || len(provider) > 64 || provider[0] < 'a' || provider[0] > 'z' ||
		!domain.ValidateBoundedNonSecret(provider, 64) {
		return "unknown"
	}
	for _, ch := range provider {
		if !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '_') {
			return "unknown"
		}
	}
	return provider
}

func auditAuthIndex(index string) string {
	// CPA auth indexes are 16 hex digits. Older/nonstandard values may carry
	// identity text; never put those strings in the audit verbatim.
	if len(index) == 16 {
		if _, err := hex.DecodeString(index); err == nil {
			return index
		}
	}
	digest := sha256.Sum256([]byte("runtime-rebind-auth-index:v1:" + index))
	return hex.EncodeToString(digest[:])
}

func runtimeRebindAuditSchema(ctx context.Context, q rebindReader) (auditExists, runExists bool, err error) {
	err = q.QueryRowContext(ctx, `select
		exists(select 1 from sqlite_master where type = 'table' and name = ?),
		exists(select 1 from sqlite_master where type = 'table' and name = ?)`, rebindAuditTable, rebindRunTable).Scan(&auditExists, &runExists)
	return
}

func persistRuntimeRebind(ctx context.Context, q rebindReader, w rebindWriter, opts domain.RebindRuntimeStateOptions, plans []runtimeRebindPlan, report *domain.RebindRuntimeStateReport) error {
	if w == nil {
		return nil
	}
	if err := insertRebindAudit(ctx, w, opts, plans, report.Items); err != nil {
		return err
	}
	if opts.UpgradeOperationID > 0 {
		priorExists, priorStatus, priorVersions, priorLegacyCheckpoint, err := priorRuntimeRebindRun(ctx, q, opts.UpgradeOperationID, opts.UpgradeAttempt, opts.DestinationRuntimeGeneration)
		if err != nil {
			return err
		}
		if opts.RestrictToLineageKeys && priorLegacyCheckpoint {
			return errors.New("restricted runtime rebind requires materializing the legacy checkpoint first")
		}
		hasPriorCompleted := priorExists && (priorStatus != "failed_nonblocking" || len(priorVersions) > 0)
		summary := *report
		if opts.RestrictToLineageKeys && hasPriorCompleted {
			// Keep this evaluation's results in the returned report; the persisted
			// run also summarizes still-current outcomes for unselected links.
			summary, err = summarizeRebindAuditOutcomes(ctx, q, opts)
			if err != nil {
				return err
			}
		}
		// Carry forward previously committed versions and update only evaluated links.
		nextVersions := priorVersions
		if nextVersions == nil {
			nextVersions = make(map[string]string, len(plans))
		}
		for _, p := range plans {
			if opaqueRuntimeRebindKey(p.auditKey) {
				nextVersions[p.auditKey] = domain.RuntimeRebindLinkSemanticDigest(p.link)
			}
		}
		summary.CompletedLineageVersions = nextVersions
		if err := upsertRebindRun(ctx, w, opts.UpgradeOperationID, opts.UpgradeAttempt, opts.DestinationRuntimeGeneration, opts.NowMS, summary); err != nil {
			return err
		}
		if len(nextVersions) > 0 {
			report.CompletedLineageVersions = nextVersions
		}
		report.RecordedStatus, report.Recorded = report.Status(), true
	}
	return nil
}

func priorRuntimeRebindRun(ctx context.Context, q rebindReader, upgradeOpID int64, upgradeAttempt, destGen string) (bool, string, map[string]string, bool, error) {
	var status, versionsJSON string
	err := q.QueryRowContext(ctx, `select status, completed_lineage_versions_json from upgrade_credential_runtime_rebind_runs
		where upgrade_operation_id = ? and upgrade_attempt = ? and destination_runtime_generation = ?`,
		upgradeOpID, upgradeAttempt, destGen).Scan(&status, &versionsJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return false, "", nil, false, nil
	}
	if err != nil {
		return false, "", nil, false, fmt.Errorf("read prior runtime rebind run: %w", err)
	}
	versions, legacyCheckpoint, err := decodeRuntimeRebindCheckpoint(versionsJSON, status)
	return true, status, versions, legacyCheckpoint, err
}

func opaqueRuntimeRebindKey(key string) bool {
	if len(key) != sha256.Size*2 {
		return false
	}
	var decoded [sha256.Size]byte
	_, err := hex.Decode(decoded[:], []byte(key))
	return err == nil
}

func decodeRuntimeRebindCheckpoint(raw, status string) (map[string]string, bool, error) {
	if raw == "" {
		return nil, status != "failed_nonblocking", nil
	}
	var versions map[string]string
	if err := json.Unmarshal([]byte(raw), &versions); err != nil || versions == nil {
		return nil, false, errors.New("invalid runtime rebind checkpoint JSON")
	}
	for key, digest := range versions {
		if !opaqueRuntimeRebindKey(key) || !opaqueRuntimeRebindKey(digest) {
			return nil, false, errors.New("invalid lineage key or digest in runtime rebind checkpoint")
		}
	}
	if len(versions) == 0 {
		return nil, false, nil
	}
	return versions, false, nil
}

func summarizeRebindAuditOutcomes(ctx context.Context, q rebindReader, opts domain.RebindRuntimeStateOptions) (domain.RebindRuntimeStateReport, error) {
	var summary domain.RebindRuntimeStateReport
	rows, err := q.QueryContext(ctx, `select outcome, count(*) from upgrade_credential_runtime_rebinds
		where upgrade_operation_id = ? and upgrade_attempt = ? and destination_runtime_generation = ? group by outcome`,
		opts.UpgradeOperationID, opts.UpgradeAttempt, opts.DestinationRuntimeGeneration)
	if err != nil {
		return summary, fmt.Errorf("summarize runtime rebind audit: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var outcome domain.RuntimeRebindOutcome
		var count int
		if err := rows.Scan(&outcome, &count); err != nil {
			return summary, fmt.Errorf("scan runtime rebind audit counts: %w", err)
		}
		countRebindOutcome(&summary, outcome, count)
	}
	if err := rows.Err(); err != nil {
		return summary, fmt.Errorf("iterate runtime rebind audit counts: %w", err)
	}
	return summary, nil
}

func insertRebindAudit(ctx context.Context, w rebindWriter, opts domain.RebindRuntimeStateOptions, plans []runtimeRebindPlan, items []domain.RuntimeRebindItem) error {
	// A plan with no live source rows can still supersede a previous skip.
	// Clear only skips for evaluated links in the current cutover scope.
	for _, p := range plans {
		if _, err := w.ExecContext(ctx, `delete from upgrade_credential_runtime_rebinds
			where upgrade_operation_id = ? and upgrade_attempt = ? and destination_runtime_generation = ?
			and lineage_key = ? and target_table in (?, ?, ?) and outcome glob 'skipped_*'`,
			opts.UpgradeOperationID, opts.UpgradeAttempt, opts.DestinationRuntimeGeneration, p.auditKey,
			domain.RuntimeRebindTableQuotaCooldowns, domain.RuntimeRebindTableAccountActionCandidates, domain.RuntimeRebindTableCodexInspectionOwnership); err != nil {
			return fmt.Errorf("supersede runtime rebind audit skips: %w", err)
		}
	}
	for _, item := range items {
		if err := changeRuntimeRow(ctx, w, `insert into upgrade_credential_runtime_rebinds (
			lineage_key, provenance_kind, target_table, provider, old_auth_index, new_auth_index,
			destination_runtime_generation, upgrade_operation_id, upgrade_attempt, outcome, affected_rows, reason, created_at_ms
		) values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			item.LineageKey, item.ProvenanceKind, item.TargetTable, item.Provider, item.OldAuthIndex, item.NewAuthIndex,
			item.DestinationRuntimeGeneration, item.UpgradeOperationID, item.UpgradeAttempt,
			item.Outcome, item.AffectedRows, item.Reason, item.CreatedAtMS); err != nil {
			return fmt.Errorf("write runtime rebind audit: %w", err)
		}
	}
	return nil
}

func encodeRuntimeRebindCheckpoint(versions map[string]string) (string, error) {
	if len(versions) == 0 {
		return "{}", nil
	}
	encoded, err := json.Marshal(versions)
	if err != nil {
		return "", fmt.Errorf("encode runtime rebind checkpoint: %w", err)
	}
	return string(encoded), nil
}

func upsertRebindRun(ctx context.Context, w rebindWriter, upgradeOpID int64, upgradeAttempt, destGen string, nowMS int64, report domain.RebindRuntimeStateReport) error {
	versionsJSON, err := encodeRuntimeRebindCheckpoint(report.CompletedLineageVersions)
	if err != nil {
		return err
	}
	if err := changeRuntimeRow(ctx, w, `insert into upgrade_credential_runtime_rebind_runs (
		upgrade_operation_id, upgrade_attempt, destination_runtime_generation, updated_at_ms, status,
		rebound_count, merged_count, skipped_count, skipped_pending_delete_count, skipped_conflict_count,
		skipped_legacy_index_count, skipped_identity_mismatch_count, completed_lineage_versions_json
	) values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	on conflict (upgrade_operation_id, upgrade_attempt, destination_runtime_generation) do update set
		updated_at_ms = excluded.updated_at_ms, status = excluded.status,
		rebound_count = excluded.rebound_count, merged_count = excluded.merged_count, skipped_count = excluded.skipped_count,
		skipped_pending_delete_count = excluded.skipped_pending_delete_count, skipped_conflict_count = excluded.skipped_conflict_count,
		skipped_legacy_index_count = excluded.skipped_legacy_index_count,
		skipped_identity_mismatch_count = excluded.skipped_identity_mismatch_count,
		completed_lineage_versions_json = excluded.completed_lineage_versions_json`,
		upgradeOpID, upgradeAttempt, destGen, nowMS, report.Status(), report.ReboundCount, report.MergedCount, report.SkippedCount,
		report.SkippedPendingDeleteCount, report.SkippedConflictCount, report.SkippedLegacyIndexCount, report.SkippedIdentityMismatchCount,
		versionsJSON); err != nil {
		return fmt.Errorf("write runtime rebind run: %w", err)
	}
	return nil
}

// MaterializeLegacyRuntimeRebindCheckpoint records the caller's baseline for
// an unversioned completed run without changing its status, counts or timestamp.
func (r *Repository) MaterializeLegacyRuntimeRebindCheckpoint(ctx context.Context, upgradeOpID int64, upgradeAttempt, destGen string, baselineVersions map[string]string) error {
	if r == nil || r.db == nil {
		return errors.New("credential lineage repository is not initialized")
	}
	if upgradeOpID <= 0 {
		return errors.New("runtime rebind checkpoint materialization requires a positive upgrade operation ID")
	}
	for key, digest := range baselineVersions {
		if !opaqueRuntimeRebindKey(key) || !opaqueRuntimeRebindKey(digest) {
			return errors.New("invalid lineage key or digest in runtime rebind checkpoint")
		}
	}
	versionsJSON, err := encodeRuntimeRebindCheckpoint(baselineVersions)
	if err != nil {
		return err
	}
	return withImmediateTx(ctx, r.db, func(conn *sql.Conn) error {
		if _, err := conn.ExecContext(ctx, `update upgrade_credential_runtime_rebind_runs
			set completed_lineage_versions_json = ?
			where upgrade_operation_id = ? and upgrade_attempt = ? and destination_runtime_generation = ?
			and completed_lineage_versions_json = '' and status != 'failed_nonblocking'`, versionsJSON, upgradeOpID, upgradeAttempt, destGen); err != nil {
			return fmt.Errorf("materialize legacy runtime rebind checkpoint: %w", err)
		}
		return nil
	})
}

// RecordRuntimeRebindRunFailure records a failed apply in a new transaction,
// after the transaction that attempted the move has rolled back. It preserves
// any committed counts and evidence versions for the cutover.
func (r *Repository) RecordRuntimeRebindRunFailure(ctx context.Context, upgradeOpID int64, upgradeAttempt, destGen string, nowMS int64) error {
	if r == nil || r.db == nil {
		return errors.New("credential lineage repository is not initialized")
	}
	if upgradeOpID <= 0 {
		return errors.New("runtime rebind failure requires a positive upgrade operation ID")
	}
	if nowMS == 0 {
		nowMS = time.Now().UnixMilli()
	}
	return withImmediateTx(ctx, r.db, func(conn *sql.Conn) error {
		priorExists, _, _, priorLegacyCheckpoint, err := priorRuntimeRebindRun(ctx, conn, upgradeOpID, upgradeAttempt, destGen)
		if err != nil {
			return err
		}
		if priorExists && priorLegacyCheckpoint {
			return errors.New("recording a runtime rebind failure requires materializing the legacy checkpoint first")
		}
		if err := changeRuntimeRow(ctx, conn, `insert into upgrade_credential_runtime_rebind_runs (
			upgrade_operation_id, upgrade_attempt, destination_runtime_generation, status, updated_at_ms, completed_lineage_versions_json
		) values (?, ?, ?, 'failed_nonblocking', ?, '{}')
		on conflict (upgrade_operation_id, upgrade_attempt, destination_runtime_generation) do update set
			status = 'failed_nonblocking', updated_at_ms = excluded.updated_at_ms`, upgradeOpID, upgradeAttempt, destGen, nowMS); err != nil {
			return fmt.Errorf("write runtime rebind run failure: %w", err)
		}
		return nil
	})
}

// SummarizeRuntimeRebindsForOperation returns the latest committed execution
// counts and matching audit history without reevaluating the graph. If destGen
// is empty it selects the most recently updated run for the attempt.
func (r *Repository) SummarizeRuntimeRebindsForOperation(ctx context.Context, upgradeOpID int64, upgradeAttempt, destGen string) (domain.RebindRuntimeStateReport, error) {
	var report domain.RebindRuntimeStateReport
	if r == nil || r.db == nil {
		return report, errors.New("credential lineage repository is not initialized")
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return report, fmt.Errorf("begin runtime rebind audit read: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	auditExists, runExists, err := runtimeRebindAuditSchema(ctx, tx)
	if err != nil || !runExists {
		return report, err
	}
	report.SchemaInitialized = auditExists
	query := `select destination_runtime_generation, status, rebound_count, merged_count, skipped_count,
		skipped_pending_delete_count, skipped_conflict_count, skipped_legacy_index_count, skipped_identity_mismatch_count,
		completed_lineage_versions_json
		from upgrade_credential_runtime_rebind_runs where upgrade_operation_id = ? and upgrade_attempt = ?`
	args := []any{upgradeOpID, upgradeAttempt}
	if destGen == "" {
		query += ` order by updated_at_ms desc, destination_runtime_generation desc limit 1`
	} else {
		query += ` and destination_runtime_generation = ?`
		args = append(args, destGen)
	}
	var versionsJSON string
	err = tx.QueryRowContext(ctx, query, args...).Scan(&destGen, &report.RecordedStatus, &report.ReboundCount, &report.MergedCount,
		&report.SkippedCount, &report.SkippedPendingDeleteCount, &report.SkippedConflictCount, &report.SkippedLegacyIndexCount,
		&report.SkippedIdentityMismatchCount, &versionsJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return report, nil
	}
	if err != nil {
		return domain.RebindRuntimeStateReport{}, fmt.Errorf("read runtime rebind run: %w", err)
	}
	report.CompletedLineageVersions, report.LegacyCheckpoint, err = decodeRuntimeRebindCheckpoint(versionsJSON, report.RecordedStatus)
	if err != nil {
		return domain.RebindRuntimeStateReport{}, err
	}
	report.Recorded = true
	if !auditExists {
		return report, nil // A failure can still be recorded when the item table is absent.
	}
	rows, err := tx.QueryContext(ctx, `select lineage_key, provenance_kind, target_table, provider,
		old_auth_index, new_auth_index, outcome, affected_rows, reason, created_at_ms
		from upgrade_credential_runtime_rebinds
		where upgrade_operation_id = ? and upgrade_attempt = ? and destination_runtime_generation = ? order by rowid`,
		upgradeOpID, upgradeAttempt, destGen)
	if err != nil {
		return domain.RebindRuntimeStateReport{}, fmt.Errorf("read runtime rebind audit: %w", err)
	}
	defer rows.Close()
	seen := make(map[string]bool)
	for rows.Next() {
		item := domain.RuntimeRebindItem{UpgradeOperationID: upgradeOpID, UpgradeAttempt: upgradeAttempt, DestinationRuntimeGeneration: destGen}
		if err := rows.Scan(&item.LineageKey, &item.ProvenanceKind, &item.TargetTable, &item.Provider,
			&item.OldAuthIndex, &item.NewAuthIndex, &item.Outcome, &item.AffectedRows, &item.Reason, &item.CreatedAtMS); err != nil {
			return domain.RebindRuntimeStateReport{}, fmt.Errorf("scan runtime rebind audit: %w", err)
		}
		report.Items = append(report.Items, item)
		seen[item.LineageKey] = true
	}
	if err := rows.Err(); err != nil {
		return domain.RebindRuntimeStateReport{}, fmt.Errorf("iterate runtime rebind audit: %w", err)
	}
	report.EvaluatedLinks = len(seen)
	return report, nil
}
