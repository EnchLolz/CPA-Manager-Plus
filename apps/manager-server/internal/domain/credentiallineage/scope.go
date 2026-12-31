package credentiallineage

import (
	"math"
	"sort"
	"strings"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

// MaxHistoryScopeDepth bounds backward and forward lineage walks.
const MaxHistoryScopeDepth = 16

// ScopeTarget identifies the current credential and supplies its identity snapshots.
type ScopeTarget struct {
	Provider            string
	AuthIndex           string
	FileName            string
	MemberDiscriminator string
	AccountSnapshot     string
	AccountIDSnapshot   string
	ProjectIDSnapshot   string
}

// ScopeLocator identifies one credential era. Non-nil validity bounds are inclusive.
type ScopeLocator struct {
	IsCanonical         bool
	HopDepth            int
	Provider            string
	AuthIndex           string
	RawAuthIndex        string // Preserves case for the canonical usage account key.
	FileName            string
	MemberDiscriminator string
	AccountSnapshot     string
	AccountIDSnapshot   string
	ProjectIDSnapshot   string
	ValidFromMS         *int64
	ValidUntilMS        *int64
	LineageKey          string
	ProvenanceKind      ProvenanceKind
	// ExactProvider is set only on history-only eras; Provider remains the
	// graph's compatibility class, not the provider used to scan evidence.
	ExactProvider string
}

// IdentityFields returns the snapshots used by the usage account identity.
func (l ScopeLocator) IdentityFields() usageidentity.Fields {
	authIndex := strings.TrimSpace(l.RawAuthIndex)
	if authIndex == "" {
		authIndex = l.AuthIndex
	}
	provider := NormalizeProvider(l.Provider)
	fields := usageidentity.Fields{
		AuthFileSnapshot:      strings.TrimSpace(l.FileName),
		AuthIndex:             authIndex,
		AuthProviderSnapshot:  provider,
		AuthAccountIDSnapshot: strings.TrimSpace(l.AccountIDSnapshot),
		AccountSnapshot:       strings.TrimSpace(l.AccountSnapshot),
	}
	if provider != "codex" {
		fields.AuthProjectIDSnapshot = strings.TrimSpace(l.ProjectIDSnapshot)
	}
	return fields
}

// AccountKey returns the usage account key, excluding legacy workspace-only keys.
func (l ScopeLocator) AccountKey() (string, bool) {
	key, ok := usageidentity.AccountKey(l.IdentityFields())
	if strings.Contains(key, ":codex-account:") {
		return "", false
	}
	return key, ok
}

// IntersectsRange clips a half-open query range to the locator's inclusive bounds.
func (l ScopeLocator) IntersectsRange(fromMS, toMS int64) (effFromMS, effToMS int64, ok bool) {
	if l.ValidFromMS != nil && *l.ValidFromMS > fromMS {
		fromMS = *l.ValidFromMS
	}
	if l.ValidUntilMS != nil && *l.ValidUntilMS < math.MaxInt64 && *l.ValidUntilMS+1 < toMS {
		toMS = *l.ValidUntilMS + 1
	}
	return fromMS, toMS, fromMS < toMS
}

// ContainsTimestamp reports whether an observation belongs to this credential era.
func (l ScopeLocator) ContainsTimestamp(tsMS int64) bool {
	return (l.ValidFromMS == nil || tsMS >= *l.ValidFromMS) && (l.ValidUntilMS == nil || tsMS <= *l.ValidUntilMS)
}

// CredentialHistoryScope contains a canonical credential and its resolved history.
type CredentialHistoryScope struct {
	Canonical ScopeLocator
	Ancestors []ScopeLocator
	Ambiguous bool
	Truncated bool
}

// AllLocators returns the canonical locator followed by ancestors in walk order.
func (s CredentialHistoryScope) AllLocators() []ScopeLocator {
	locators := make([]ScopeLocator, 1, 1+len(s.Ancestors))
	locators[0] = s.Canonical
	return append(locators, s.Ancestors...)
}

// AncestorAccountKeys returns distinct, non-canonical usage keys in walk order.
func (s CredentialHistoryScope) AncestorAccountKeys() []string {
	canonical, _ := s.Canonical.AccountKey()
	seen := make(map[string]struct{})
	var keys []string
	for _, ancestor := range s.Ancestors {
		key, ok := ancestor.AccountKey()
		if !ok || key == "" || key == canonical {
			continue
		}
		if _, exists := seen[key]; !exists {
			seen[key] = struct{}{}
			keys = append(keys, key)
		}
	}
	return keys
}

type scopeNode struct {
	provider, authIndex, fileName, member string
}

// CanonicalScopeProvider uses the same equivalence classes as usage read filters.
// It does not change the provider used to compute persisted lineage keys.
func CanonicalScopeProvider(value string) string {
	provider := NormalizeProvider(value)
	switch provider {
	case "gemini-interactions":
		return "interactions"
	case "vertex-compat":
		return "vertex"
	case "openai":
		return "openai-compatibility"
	default:
		if strings.HasPrefix(provider, "openai-compatible-") {
			return "openai-compatibility"
		}
		return provider
	}
}

// EquivalentProviderQueryValues returns the exact normalized spellings to
// match in storage. The openai-compatible- prefix is matched separately.
func EquivalentProviderQueryValues(value string) []string {
	switch provider := CanonicalScopeProvider(value); provider {
	case "":
		return nil
	case "xai":
		return []string{"xai", "x-ai", "grok"}
	case "interactions":
		return []string{"interactions", "gemini-interactions"}
	case "vertex":
		return []string{"vertex", "vertex-compat"}
	case "openai-compatibility":
		return []string{"openai-compatibility", "openai"}
	default:
		return []string{provider}
	}
}

func newScopeNode(provider, authIndex, fileName, member string) scopeNode {
	return scopeNode{CanonicalScopeProvider(provider), strings.ToLower(strings.TrimSpace(authIndex)), strings.TrimSpace(fileName), strings.TrimSpace(member)}
}

func (n scopeNode) locator() ScopeLocator {
	return ScopeLocator{
		Provider: n.provider, AuthIndex: n.authIndex, RawAuthIndex: n.authIndex,
		FileName: n.fileName, MemberDiscriminator: n.member,
	}
}

func (l ScopeLocator) node() scopeNode {
	return scopeNode{l.Provider, l.AuthIndex, l.FileName, l.MemberDiscriminator}
}

type scopeEdge struct {
	old, next                      scopeNode
	account, accountID, project    string
	key                            string
	kind                           CredentialKind
	provenance                     ProvenanceKind
	exactProvider                  string
	fromMS, untilMS, createdMS, id int64
}

func (e *scopeEdge) locator(node scopeNode, depth int) ScopeLocator {
	loc := node.locator()
	loc.HopDepth = depth
	loc.AccountSnapshot = e.account
	loc.AccountIDSnapshot = e.accountID
	loc.ProjectIDSnapshot = e.project
	loc.LineageKey = e.key
	loc.ProvenanceKind = e.provenance
	loc.ExactProvider = e.exactProvider
	return loc
}

// ActiveLineageGraph is an immutable index of active lineage links.
type ActiveLineageGraph struct {
	incoming       map[scopeNode][]*scopeEdge
	outgoing       map[scopeNode][]*scopeEdge
	incomingByFile map[scopeNode][]scopeNode // auth index + file (any provider/member)
	incomingByAuth map[scopeNode][]scopeNode // provider + auth index (any file/member)
	outgoingByFile map[scopeNode][]*scopeEdge
}

// BuildActiveLineageGraph validates links and orders adjacency lists by
// recency, with the lineage key as the final tie-breaker.
func BuildActiveLineageGraph(links []LineageLink) *ActiveLineageGraph {
	g := &ActiveLineageGraph{
		incoming:       make(map[scopeNode][]*scopeEdge),
		outgoing:       make(map[scopeNode][]*scopeEdge),
		incomingByFile: make(map[scopeNode][]scopeNode),
		incomingByAuth: make(map[scopeNode][]scopeNode),
		outgoingByFile: make(map[scopeNode][]*scopeEdge),
	}
	ordered := make([]scopeEdge, 0, len(links))
	for _, link := range links {
		if link.Status != LinkStatusActive || link.Validate() != nil {
			continue
		}
		provenance := ProvenanceKind(strings.TrimSpace(string(link.ProvenanceKind)))
		var exactProvider string
		if provenance == ProvenanceHistoryAuto || provenance == ProvenanceHistoryManual {
			if link.LineageKey == "" || link.ValidFromMS <= 0 || link.ValidUntilMS <= 0 || link.OldFileName != link.NewFileName {
				continue
			}
			exactProvider = NormalizeProvider(link.Provider)
		}
		ordered = append(ordered, scopeEdge{
			old:           newScopeNode(link.Provider, link.OldAuthIndex, link.OldFileName, link.MemberDiscriminator),
			next:          newScopeNode(link.Provider, link.NewAuthIndex, link.NewFileName, link.MemberDiscriminator),
			account:       strings.TrimSpace(link.AccountSnapshot),
			accountID:     strings.TrimSpace(link.AccountIDSnapshot),
			project:       strings.TrimSpace(link.ProjectIDSnapshot),
			key:           link.LineageKey,
			kind:          CredentialKind(strings.TrimSpace(string(link.CredentialKind))),
			provenance:    provenance,
			exactProvider: exactProvider,
			fromMS:        link.ValidFromMS, untilMS: link.ValidUntilMS,
			createdMS: link.CreatedAtMS, id: link.ID,
		})
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		a, b := &ordered[i], &ordered[j]
		switch {
		case a.untilMS != b.untilMS:
			return a.untilMS > b.untilMS
		case a.createdMS != b.createdMS:
			return a.createdMS > b.createdMS
		case a.id != b.id:
			return a.id > b.id
		default:
			return a.key < b.key
		}
	})
	for i := range ordered {
		edge := &ordered[i]
		next := edge.next
		if _, exists := g.incoming[next]; !exists {
			file := scopeNode{authIndex: next.authIndex, fileName: next.fileName}
			auth := scopeNode{provider: next.provider, authIndex: next.authIndex}
			g.incomingByFile[file] = append(g.incomingByFile[file], next)
			g.incomingByAuth[auth] = append(g.incomingByAuth[auth], next)
		}
		g.incoming[next] = append(g.incoming[next], edge)
		g.outgoing[edge.old] = append(g.outgoing[edge.old], edge)
		file := scopeNode{authIndex: edge.old.authIndex, fileName: edge.old.fileName}
		g.outgoingByFile[file] = append(g.outgoingByFile[file], edge)
	}
	return g
}

// Empty reports whether the graph contains any usable active links.
func (g *ActiveLineageGraph) Empty() bool {
	return g == nil || len(g.incoming) == 0
}

func (g *ActiveLineageGraph) resolveStart(node scopeNode) (start scopeNode, ambiguous bool) {
	if node.fileName == "" {
		matches := g.incomingByAuth[scopeNode{provider: node.provider, authIndex: node.authIndex}]
		if len(matches) > 1 {
			return node, true
		}
		if len(matches) == 1 && (node.member == "" || matches[0].member == node.member) {
			return matches[0], false
		}
		return node, false
	}

	matches := g.incomingByFile[scopeNode{authIndex: node.authIndex, fileName: node.fileName}]
	if node.provider == "" {
		for _, match := range matches {
			if node.provider != "" && node.provider != match.provider {
				return node, true
			}
			node.provider = match.provider
		}
	}
	if node.member == "" {
		found := false
		for _, match := range matches {
			if match.provider != node.provider {
				continue
			}
			if found { // Each match is a distinct node (only member can differ here).
				return node, true
			}
			node.member, found = match.member, true
		}
	}
	return node, false
}

// ResolveScope walks backward from the canonical credential in breadth-first order.
func (g *ActiveLineageGraph) ResolveScope(target ScopeTarget) CredentialHistoryScope {
	return g.resolveScope(target, true)
}

func (g *ActiveLineageGraph) resolveScope(target ScopeTarget, usageEvidence bool) CredentialHistoryScope {
	start := newScopeNode(target.Provider, target.AuthIndex, target.FileName, target.MemberDiscriminator)
	canonical := start.locator()
	canonical.IsCanonical = true
	canonical.RawAuthIndex = strings.TrimSpace(target.AuthIndex)
	canonical.AccountSnapshot = strings.TrimSpace(target.AccountSnapshot)
	canonical.AccountIDSnapshot = strings.TrimSpace(target.AccountIDSnapshot)
	canonical.ProjectIDSnapshot = strings.TrimSpace(target.ProjectIDSnapshot)
	scope := CredentialHistoryScope{Canonical: canonical}
	if g.Empty() || start.authIndex == "" || (start.provider == "" && start.fileName == "") {
		return scope
	}
	start, scope.Ambiguous = g.resolveStart(start)
	if scope.Ambiguous || len(g.incoming[start]) == 0 {
		return scope
	}
	scope.Canonical.Provider = start.provider
	scope.Canonical.FileName = start.fileName
	scope.Canonical.MemberDiscriminator = start.member

	type step struct {
		node    scopeNode
		depth   int
		untilMS int64 // Zero denotes an unset bound.
	}
	queue := []step{{node: start}}
	visited := map[scopeNode]struct{}{start: {}}
	for len(queue) != 0 {
		curr := queue[0]
		queue = queue[1:]
		incoming := g.incoming[curr.node]
		if curr.depth == MaxHistoryScopeDepth {
			scope.Truncated = scope.Truncated || len(incoming) != 0
			continue
		}
		for _, edge := range incoming {
			if edge.exactProvider != "" && (!usageEvidence || curr.depth != 0 ||
				(target.Provider != "" && NormalizeProvider(target.Provider) != edge.exactProvider)) {
				continue
			}
			// Provider aliases share one graph node, and empty members overlap
			// explicit members. Reject any predecessor that forks forward.
			if _, conflicted := g.outgoingForNode(edge.old); conflicted {
				scope.Ambiguous = true
				continue
			}
			if _, seen := visited[edge.old]; seen {
				continue
			}
			// Later cutoffs cap earlier eras; later first observations do not.
			until, valid := edge.effectiveUntil(curr.untilMS)
			if !valid {
				continue
			}
			from := edge.fromMS
			loc := edge.locator(edge.old, curr.depth+1)
			if from != 0 {
				loc.ValidFromMS = &from
			}
			if until != 0 {
				loc.ValidUntilMS = &until
			}
			scope.Ancestors = append(scope.Ancestors, loc)
			visited[edge.old] = struct{}{}
			if edge.exactProvider == "" {
				queue = append(queue, step{edge.old, loc.HopDepth, until})
			}
		}
	}
	return scope
}

// ResolveScopesBatch resolves targets and drops ancestors claimed by different
// canonical nodes with different canonical account keys within this batch.
// History-only edges are excluded from this compatibility read.
func (g *ActiveLineageGraph) ResolveScopesBatch(targets []ScopeTarget) []CredentialHistoryScope {
	return g.resolveScopesBatch(targets, false)
}

// ResolveUsageScopesBatch also includes history-only edges. Callers must
// match their raw event evidence instead of using compatibility rollups.
func (g *ActiveLineageGraph) ResolveUsageScopesBatch(targets []ScopeTarget) []CredentialHistoryScope {
	return g.resolveScopesBatch(targets, true)
}

func (g *ActiveLineageGraph) resolveScopesBatch(targets []ScopeTarget, usageEvidence bool) []CredentialHistoryScope {
	type owner struct {
		node    scopeNode
		account string
	}
	type claim struct {
		scope, ancestor int
	}
	scopes := make([]CredentialHistoryScope, len(targets))
	owners := make([]owner, len(targets))
	byNode := make(map[scopeNode][]claim)
	byAccount := make(map[string][]claim)
	for i, target := range targets {
		scopes[i] = g.resolveScope(target, usageEvidence)
		canonical := scopes[i].Canonical
		account, _ := canonical.AccountKey()
		owners[i] = owner{canonical.node(), account}
		for j, ancestor := range scopes[i].Ancestors {
			c := claim{i, j}
			byNode[ancestor.node()] = append(byNode[ancestor.node()], c)
			if key, ok := ancestor.AccountKey(); ok && key != "" && key != account {
				byAccount[key] = append(byAccount[key], c)
			}
		}
	}

	conflicted := make(map[claim]struct{})
	markConflicts := func(claims []claim) {
		if len(claims) < 2 {
			return
		}
		nodes := make(map[scopeNode]int)
		accounts := make(map[string]int)
		pairs := make(map[owner]int)
		for _, c := range claims {
			o := owners[c.scope]
			nodes[o.node]++
			accounts[o.account]++
			pairs[o]++
		}
		for _, c := range claims {
			o := owners[c.scope]
			// A claim conflicts only with owners differing on both dimensions.
			if len(claims)-nodes[o.node]-accounts[o.account]+pairs[o] > 0 {
				conflicted[c] = struct{}{}
			}
		}
	}
	for _, claims := range byNode {
		markConflicts(claims)
	}
	for _, claims := range byAccount {
		markConflicts(claims)
	}
	for i := range scopes {
		scope := &scopes[i]
		kept := scope.Ancestors[:0]
		for j, ancestor := range scope.Ancestors {
			if _, drop := conflicted[claim{i, j}]; drop {
				scope.Ambiguous = true
			} else {
				kept = append(kept, ancestor)
			}
		}
		scope.Ancestors = kept
	}
	return scopes
}

func (e *scopeEdge) effectiveUntil(laterUntil int64) (int64, bool) {
	until := e.untilMS
	if laterUntil != 0 && (until == 0 || laterUntil < until) {
		until = laterUntil
	}
	return until, until == 0 || e.fromMS <= until
}

// ResolveTerminalHead follows the active lineage of an observation, returning a
// head only if the walk completes after at least one valid hop.
func (g *ActiveLineageGraph) ResolveTerminalHead(provider, authIndex, fileName, memberDiscriminator string, observedAtMS int64) (ScopeLocator, bool) {
	return g.ResolveUsageTerminalHead(provider, authIndex, fileName, "", memberDiscriminator, observedAtMS, false)
}

// ResolveUsageTerminalHead accepts a legacy source only for authoritative eras.
// History-only projection requires an observation read through the raw fence.
func (g *ActiveLineageGraph) ResolveUsageTerminalHead(provider, authIndex, file, legacySource, memberDiscriminator string, observedAtMS int64, historyVerified bool) (ScopeLocator, bool) {
	lookupFile := file
	if lookupFile == "" {
		lookupFile = legacySource
	}
	head, ancestor, ok := g.readTerminalEra(newScopeNode(provider, authIndex, lookupFile, memberDiscriminator), historyVerified)
	if !ok || !ancestor.ContainsTimestamp(observedAtMS) ||
		(ancestor.ExactProvider != "" && (!historyVerified || file != ancestor.FileName || NormalizeProvider(provider) != ancestor.ExactProvider)) {
		return ScopeLocator{}, false
	}
	return head, true
}

// TerminalEra identifies an ancestor and the unique terminal head to which its
// observations may be projected.
type TerminalEra struct {
	Ancestor ScopeLocator
	Head     ScopeLocator
}

// TerminalEras enumerates projectable file/index eras for observations that
// carry provider evidence but no explicit member discriminator.
func (g *ActiveLineageGraph) TerminalEras() []TerminalEra {
	if g.Empty() {
		return nil
	}
	var eras []TerminalEra
	for node := range g.outgoing {
		query := scopeNode{provider: node.provider, authIndex: node.authIndex, fileName: node.fileName}
		if head, ancestor, ok := g.readTerminalEra(query, true); ok {
			eras = append(eras, TerminalEra{Ancestor: ancestor, Head: head})
		}
	}
	return eras
}

func (g *ActiveLineageGraph) terminalEra(node scopeNode) (head, ancestor ScopeLocator, ok bool) {
	return g.readTerminalEra(node, false)
}

func (g *ActiveLineageGraph) readTerminalEra(node scopeNode, usageEvidence bool) (head, ancestor ScopeLocator, ok bool) {
	if g.Empty() || node.authIndex == "" || node.fileName == "" {
		return head, ancestor, false
	}
	edge := g.firstOutgoing(node)
	if edge == nil {
		return head, ancestor, false
	}
	var path [MaxHistoryScopeDepth]*scopeEdge
	depth := 0
	visited := map[scopeNode]struct{}{edge.old: {}}
	for edge != nil {
		// A history-only edge proves one pair, never a chain or a runtime move.
		if (edge.exactProvider != "" && (!usageEvidence || depth != 0)) || (depth > 0 && path[0].exactProvider != "") {
			return head, ancestor, false
		}
		if depth == len(path) {
			return head, ancestor, false
		}
		if _, seen := visited[edge.next]; seen {
			return head, ancestor, false
		}
		visited[edge.next] = struct{}{}
		path[depth] = edge
		depth++
		if len(g.outgoing[edge.next]) == 0 {
			edge = nil
			continue
		}
		var conflicted bool
		edge, conflicted = g.outgoingForNode(edge.next)
		if conflicted {
			return head, ancestor, false
		}
	}
	var until int64
	for i := depth - 1; i >= 0; i-- {
		until, ok = path[i].effectiveUntil(until)
		if !ok {
			return head, ancestor, false
		}
	}
	last, first := path[depth-1], path[0]
	head = last.locator(last.next, depth)
	head.IsCanonical = true
	ancestor = first.locator(first.old, depth)
	if first.fromMS != 0 {
		from := first.fromMS
		ancestor.ValidFromMS = &from
	}
	if until != 0 {
		ancestor.ValidUntilMS = &until
	}
	return head, ancestor, true
}

func sameOutgoing(left, right *scopeEdge) bool {
	return left.old == right.old && left.next == right.next && left.key == right.key && left.kind == right.kind
}

func (g *ActiveLineageGraph) outgoingForNode(node scopeNode) (match *scopeEdge, conflicted bool) {
	for _, edge := range g.outgoingByFile[scopeNode{authIndex: node.authIndex, fileName: node.fileName}] {
		if node.provider != "" && node.provider != edge.old.provider {
			continue
		}
		if node.member != "" && edge.old.member != "" && node.member != edge.old.member {
			continue
		}
		if match == nil {
			match = edge
		} else if !sameOutgoing(match, edge) {
			return nil, true
		}
	}
	return match, false
}

func (g *ActiveLineageGraph) firstOutgoing(node scopeNode) *scopeEdge {
	edge, conflicted := g.outgoingForNode(node)
	if conflicted || edge == nil || (node.member != "" && edge.old.member != node.member) {
		return nil
	}
	return edge
}
