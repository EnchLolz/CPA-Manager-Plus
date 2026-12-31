package credentiallineage

import (
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

func historyEdge(provider, old, oldFile, next, nextFile, member string, from, until int64) LineageLink {
	link := LineageLink{
		Provider: provider, OldAuthIndex: old, OldFileName: oldFile, NewAuthIndex: next, NewFileName: nextFile,
		MemberDiscriminator: member, CredentialKind: CredentialKindOAuthFile, Status: LinkStatusActive,
		ProvenanceKind: ProvenanceOperatorConfirmed, ValidFromMS: from, ValidUntilMS: until,
	}
	return link.Normalize()
}

func ancestorIndexes(scope CredentialHistoryScope) []string {
	var indexes []string
	for _, loc := range scope.Ancestors {
		indexes = append(indexes, loc.AuthIndex)
	}
	return indexes
}

func TestHistoryScopeStartResolution(t *testing.T) {
	graph := BuildActiveLineageGraph([]LineageLink{
		historyEdge("xai", "old-1", "Old.json", "head", "Head.json", "id:one", 0, 50),
		historyEdge("xai", "old-2", "Old.json", "head", "Head.json", "id:two", 0, 100),
		historyEdge("codex", "old-3", "Old.json", "head", "Head.json", "id:one", 0, 0),
		historyEdge("xai", "old-4", "Old.json", "head", "head.json", "id:one", 0, 0),
		historyEdge("xai", "old-5", "Old.json", "single", "Solo.json", "id:one", 0, 20),
		historyEdge("xai", "old-6", "Old.json", "single", "Solo.json", "id:one", 0, 10),
		historyEdge("xai", "old-7", "Old.json", "members", "Members.json", "", 0, 0),
		historyEdge("xai", "old-8", "Old.json", "members", "Members.json", "id:one", 0, 0),
		historyEdge("xai", "old-9", "Old.json", "files", "One.json", "id:one", 0, 0),
		historyEdge("xai", "old-10", "Old.json", "files", "Two.json", "id:one", 0, 0),
	})
	for _, tc := range []struct {
		name, provider, index, file, member string
		ancestors                           []string
		ambiguous                           bool
	}{
		{"full explicit member", " X_AI ", " HEAD ", " Head.json ", " id:two ", []string{"old-2"}, false},
		{"full file case exact", "grok", "HEAD", "head.json", "", []string{"old-4"}, false},
		{"full file case mismatch", "xai", "head", "HEAD.json", "", nil, false},
		{"full missing member unique with two edges", "xai", "single", "Solo.json", "", []string{"old-5", "old-6"}, false},
		{"full missing member ambiguous", "xai", "head", "Head.json", "", nil, true},
		{"empty member counts toward ambiguity", "xai", "members", "Members.json", "", nil, true},
		{"provider missing unique", "", "head", "head.json", "", []string{"old-4"}, false},
		{"provider missing no match", "", "head", "HEAD.json", "", nil, false},
		{"provider missing ambiguous before member filter", "", "head", "Head.json", "id:two", nil, true},
		{"provider inferred but member ambiguous", "", "members", "Members.json", "", nil, true},
		{"file missing unique pair", "xai", "SINGLE", "", "", []string{"old-5", "old-6"}, false},
		{"file missing no match", "xai", "unknown", "", "", nil, false},
		{"file missing pairs differ on file", "xai", "files", "", "id:one", nil, true},
		{"file missing pairs differ on member", "xai", "members", "", "", nil, true},
		{"file missing explicit member mismatch", "xai", "single", "", "id:two", nil, false},
		{"unsupported missing provider and file", "", "single", "", "", nil, false},
		{"missing index", "xai", "", "Solo.json", "", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scope := graph.ResolveScope(ScopeTarget{Provider: tc.provider, AuthIndex: tc.index, FileName: tc.file, MemberDiscriminator: tc.member})
			if got := ancestorIndexes(scope); !reflect.DeepEqual(got, tc.ancestors) || scope.Ambiguous != tc.ambiguous || scope.Truncated {
				t.Fatalf("ancestors = %v, ambiguous = %v, truncated = %v; want %v, %v, false", got, scope.Ambiguous, scope.Truncated, tc.ancestors, tc.ambiguous)
			}
			canon := scope.Canonical
			if !canon.IsCanonical || canon.HopDepth != 0 || canon.RawAuthIndex != strings.TrimSpace(tc.index) || canon.AuthIndex != strings.ToLower(strings.TrimSpace(tc.index)) {
				t.Fatalf("canonical locator did not preserve auth-index identity: %+v", canon)
			}
			if len(scope.Ancestors) == 0 && (canon.Provider != NormalizeProvider(tc.provider) || canon.FileName != strings.TrimSpace(tc.file) || canon.MemberDiscriminator != strings.TrimSpace(tc.member)) {
				t.Fatalf("canonical-only resolution changed target identity: %+v", canon)
			}
			if len(scope.Ancestors) > 0 && (canon.Provider != "xai" || canon.MemberDiscriminator == "" || canon.FileName == "") {
				t.Fatalf("resolved canonical locator is incomplete: %+v", canon)
			}
		})
	}
}

func TestHistoryScopeBackwardBounds(t *testing.T) {
	ab := historyEdge("gemini", "a", "A.json", "b", "B.json", "", 10, 20)
	bc := historyEdge("gemini", "b", "B.json", "c", "C.json", "", 30, 40)
	unbounded := historyEdge("gemini", "unbounded", "U.json", "b", "B.json", "", 0, 0)
	unbounded.ProvenanceKind = ProvenanceUpgradeVerified
	clipped := historyEdge("gemini", "clipped", "Clip.json", "b", "B.json", "", 21, 50)
	inverted := historyEdge("gemini", "inverted", "Inv.json", "b", "B.json", "", 41, 50)
	pruned := historyEdge("gemini", "pruned", "Pruned.json", "inverted", "Inv.json", "", 0, 0)
	graph := BuildActiveLineageGraph([]LineageLink{ab, bc, unbounded, clipped, inverted, pruned})
	scope := graph.ResolveScope(ScopeTarget{Provider: "gemini", AuthIndex: "c", FileName: "C.json"})
	if want := []string{"b", "clipped", "a", "unbounded"}; !reflect.DeepEqual(ancestorIndexes(scope), want) {
		t.Fatalf("ancestors = %v, want %v", ancestorIndexes(scope), want)
	}
	for i, want := range []struct {
		depth       int
		from, until int64 // zero means nil
	}{{1, 30, 40}, {2, 21, 40}, {2, 10, 20}, {2, 0, 40}} {
		loc := scope.Ancestors[i]
		matches := func(got *int64, value int64) bool {
			return got == nil && value == 0 || got != nil && *got == value
		}
		if loc.HopDepth != want.depth || !matches(loc.ValidFromMS, want.from) || !matches(loc.ValidUntilMS, want.until) {
			t.Fatalf("%s: bounds/depth mismatch: %+v, want %+v", loc.AuthIndex, loc, want)
		}
	}
	if loc := scope.Ancestors[2]; !loc.ContainsTimestamp(10) || !loc.ContainsTimestamp(20) || loc.ContainsTimestamp(21) || loc.LineageKey != ab.LineageKey {
		t.Fatalf("older era lost its original observation interval or metadata: %+v", loc)
	}
	if loc := scope.Ancestors[3]; loc.IsCanonical || loc.RawAuthIndex != loc.AuthIndex || loc.ProvenanceKind != ProvenanceUpgradeVerified {
		t.Fatalf("wrong ancestor metadata: %+v", loc)
	}
	locators := scope.AllLocators()
	if len(locators) != 5 || !locators[0].IsCanonical || locators[2].AuthIndex != "clipped" {
		t.Fatalf("AllLocators() = %+v", locators)
	}
}

func TestHistoryScopeRangeBoundaries(t *testing.T) {
	from, until, max := int64(10), int64(20), int64(math.MaxInt64)
	for _, tc := range []struct {
		name                string
		locator             ScopeLocator
		from, to, low, high int64
		ok                  bool
	}{
		{"inclusive endpoints", ScopeLocator{ValidFromMS: &from, ValidUntilMS: &until}, 0, 30, 10, 21, true},
		{"lower bound at exclusive end", ScopeLocator{ValidFromMS: &from}, 0, 10, 10, 10, false},
		{"last millisecond", ScopeLocator{ValidUntilMS: &until}, 20, 30, 20, 21, true},
		{"after upper bound", ScopeLocator{ValidUntilMS: &until}, 21, 30, 21, 21, false},
		{"max int does not overflow", ScopeLocator{ValidUntilMS: &max}, max - 1, max, max - 1, max, true},
		{"open bounds", ScopeLocator{}, 2, 3, 2, 3, true},
		{"empty range", ScopeLocator{}, 2, 2, 2, 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lo, hi, ok := tc.locator.IntersectsRange(tc.from, tc.to)
			if lo != tc.low || hi != tc.high || ok != tc.ok {
				t.Fatalf("got %d, %d, %v; want %d, %d, %v", lo, hi, ok, tc.low, tc.high, tc.ok)
			}
		})
	}
	if !(ScopeLocator{ValidUntilMS: &max}).ContainsTimestamp(max) || (ScopeLocator{ValidFromMS: &from}).ContainsTimestamp(from-1) {
		t.Fatal("wrong inclusive timestamp boundary")
	}
}

func TestHistoryScopeOrderedBFS(t *testing.T) {
	edge := func(old, next, key string, until, created, id int64) LineageLink {
		l := historyEdge("gemini", old, "file.json", next, "file.json", "", 0, until)
		l.LineageKey, l.CreatedAtMS, l.ID = strings.Repeat(key, 64), created, id
		return l
	}
	graph := BuildActiveLineageGraph([]LineageLink{
		edge("lowest-until", "head", "a", 10, 90, 90), edge("last-key", "head", "f", 20, 30, 5),
		edge("lower-id", "head", "b", 20, 30, 4), edge("nested", "first-key", "d", 0, 200, 99),
		edge("lower-created", "head", "c", 20, 20, 90), edge("first-key", "head", "a", 20, 30, 5),
	})
	scope := graph.ResolveScope(ScopeTarget{Provider: "gemini", AuthIndex: "head", FileName: "file.json"})
	want := []string{"first-key", "last-key", "lower-id", "lower-created", "lowest-until", "nested"}
	if got := ancestorIndexes(scope); !reflect.DeepEqual(got, want) || scope.Ancestors[5].HopDepth != 2 {
		t.Fatalf("ordered BFS = %v, want %v (nested at depth two)", got, want)
	}
}

func TestHistoryScopeIgnoresUnusableLinksAndStopsCycles(t *testing.T) {
	ab := historyEdge("gemini", "a", "X.json", "b", "X.json", "", 0, 0)
	ba := historyEdge("gemini", "b", "X.json", "a", "X.json", "", 0, 0)
	self := historyEdge("gemini", " A ", " X.json ", "a", "X.json", "", 0, 0)
	revoked := historyEdge("gemini", "revoked", "X.json", "a", "X.json", "", 0, 0)
	revoked.Status = LinkStatusRevoked
	missing := historyEdge("gemini", "", "X.json", "a", "X.json", "", 0, 0)
	inverted := historyEdge("gemini", "inverted", "X.json", "a", "X.json", "", 11, 10)
	statusless := historyEdge("gemini", "statusless", "X.json", "a", "X.json", "", 0, 0)
	statusless.Status = ""
	invalid := []LineageLink{self, revoked, missing, inverted, statusless}
	if graph := BuildActiveLineageGraph(invalid); !graph.Empty() {
		t.Fatal("graph should be empty without usable links")
	}
	graph := BuildActiveLineageGraph(append(invalid, ab, ba))
	scope := graph.ResolveScope(ScopeTarget{Provider: "gemini", AuthIndex: "a", FileName: "X.json"})
	if got := ancestorIndexes(scope); !reflect.DeepEqual(got, []string{"b"}) || scope.Truncated || scope.Ambiguous {
		t.Fatalf("cycle should not repeat nodes: %+v", scope)
	}
	if head, ok := graph.ResolveTerminalHead("gemini", "a", "X.json", "", 0); ok || head != (ScopeLocator{}) {
		t.Fatalf("cycle returned a terminal head: %+v", head)
	}
}

func TestHistoryScopeDepthLimit(t *testing.T) {
	var edges []LineageLink
	for i := range MaxHistoryScopeDepth + 1 {
		edges = append(edges, historyEdge("gemini", fmt.Sprint(i), "x.json", fmt.Sprint(i+1), "x.json", "", 0, 0))
	}
	for _, truncated := range []bool{false, true} {
		count := MaxHistoryScopeDepth
		if truncated {
			count++
		}
		graph := BuildActiveLineageGraph(edges[:count])
		scope := graph.ResolveScope(ScopeTarget{Provider: "gemini", AuthIndex: fmt.Sprint(count), FileName: "x.json"})
		if len(scope.Ancestors) != MaxHistoryScopeDepth || scope.Ancestors[MaxHistoryScopeDepth-1].HopDepth != 16 || scope.Truncated != truncated {
			t.Fatalf("depth %d: ancestors=%d truncated=%v", count, len(scope.Ancestors), scope.Truncated)
		}
		head, ok := graph.ResolveTerminalHead("gemini", "0", "x.json", "", 1)
		if ok == truncated || (ok && (head.AuthIndex != "16" || head.HopDepth != 16)) || (!ok && head != (ScopeLocator{})) {
			t.Fatalf("depth %d: terminal head=%+v, ok=%v", count, head, ok)
		}
	}
}

func TestHistoryScopeIdentityFieldsAndAncestorKeys(t *testing.T) {
	graph := BuildActiveLineageGraph([]LineageLink{historyEdge("gemini-cli", "old", "Old.json", "new", "New.json", "", 0, 0)})
	scope := graph.ResolveScope(ScopeTarget{
		Provider: " Gemini_CLI ", AuthIndex: " NeW ", FileName: " New.json ",
		AccountSnapshot: " member@example.com ", AccountIDSnapshot: " acct-1 ", ProjectIDSnapshot: " project-1 ",
	})
	want := usageidentity.Fields{
		AuthProviderSnapshot: "gemini-cli", AuthIndex: "NeW", AuthFileSnapshot: "New.json",
		AccountSnapshot: "member@example.com", AuthAccountIDSnapshot: "acct-1", AuthProjectIDSnapshot: "project-1",
	}
	if got := scope.Canonical.IdentityFields(); got != want {
		t.Fatalf("canonical identity = %+v, want %+v", got, want)
	}
	key, ok := scope.Canonical.AccountKey()
	wantKey, _ := usageidentity.AccountKey(want)
	if !ok || key != wantKey {
		t.Fatalf("canonical key = %q, %v; want %q", key, ok, wantKey)
	}

	workspace := "workspace-1"
	legacyKey, ok := usageidentity.LegacyCodexWorkspaceAccountKey("codex", workspace)
	if !ok || !strings.Contains(legacyKey, ":codex-account:") {
		t.Fatalf("bad legacy workspace fixture: %q", legacyKey)
	}
	codex := ScopeLocator{
		Provider: "codex", AuthIndex: "old-codex", FileName: "Codex.json", AccountSnapshot: "member@example.com",
		ProjectIDSnapshot: usageidentity.CodexAccountIDSnapshot(workspace),
	}
	legacyFields := codex.IdentityFields()
	if codex.ProjectIDSnapshot == "" || legacyFields.AuthProjectIDSnapshot != "" {
		t.Fatalf("Codex project snapshot was not omitted: %+v", legacyFields)
	}
	fallbackKey, ok := codex.AccountKey()
	if !ok || !strings.Contains(fallbackKey, ":file-index:") {
		t.Fatalf("legacy workspace data must use the file/index key, got %q", fallbackKey)
	}
	member := codex
	member.AccountIDSnapshot = workspace
	memberKey, ok := member.AccountKey()
	if !ok || !strings.Contains(memberKey, ":codex-member:") {
		t.Fatalf("explicit workspace and member should use the member key, got %q", memberKey)
	}
	scope = CredentialHistoryScope{Canonical: member, Ancestors: []ScopeLocator{member, codex, {}, codex}}
	if got := scope.AncestorAccountKeys(); !reflect.DeepEqual(got, []string{fallbackKey}) {
		t.Fatalf("ancestor keys = %v, want only %q (no %q)", got, fallbackKey, legacyKey)
	}
}

func TestHistoryScopeBatchConflictFence(t *testing.T) {
	for _, byAccount := range []bool{false, true} {
		t.Run(fmt.Sprintf("byAccount=%v", byAccount), func(t *testing.T) {
			leftProvider, rightProvider := "codex", "codex"
			if byAccount {
				leftProvider, rightProvider = "gemini", "xai"
			}
			left := historyEdge(leftProvider, "shared", "Old.json", "a", "A.json", "", 0, 0)
			right := historyEdge(rightProvider, "shared", "Old.json", "b", "B.json", "", 0, 0)
			if !byAccount { // Same locator, but distinct Codex member keys.
				left.AccountSnapshot, left.AccountIDSnapshot = "left@example.com", "workspace-1"
				right.AccountSnapshot, right.AccountIDSnapshot = "right@example.com", "workspace-1"
			}
			graph := BuildActiveLineageGraph([]LineageLink{left, right,
				historyEdge(leftProvider, "only-a", "Old.json", "a", "A.json", "", 0, 0),
			})
			a := ScopeTarget{Provider: leftProvider, AuthIndex: "a", FileName: "A.json"}
			b := ScopeTarget{Provider: rightProvider, AuthIndex: "b", FileName: "B.json"}
			duplicate := a
			duplicate.AuthIndex = "A" // Same canonical node, different canonical account key.
			for i, scope := range graph.ResolveScopesBatch([]ScopeTarget{a, duplicate}) {
				want := []string{"only-a"}
				if byAccount {
					want = append(want, "shared")
				}
				wantAmbiguous := !byAccount // A same-node fork is rejected before batch conflict detection.
				if scope.Ambiguous != wantAmbiguous || !reflect.DeepEqual(ancestorIndexes(scope), want) {
					t.Fatalf("same canonical node #%d: %+v, want ancestors %v and ambiguous=%t", i, scope, want, wantAmbiguous)
				}
			}
			scopes := graph.ResolveScopesBatch([]ScopeTarget{a, duplicate, b})
			for i, scope := range scopes {
				var want []string
				if i < 2 {
					want = []string{"only-a"}
				}
				if !scope.Ambiguous || !reflect.DeepEqual(ancestorIndexes(scope), want) {
					t.Fatalf("batch target #%d = %+v, want %v and ambiguous", i, scope, want)
				}
			}
		})
	}
}

func TestHistoryScopeBatchIgnoresSameCanonicalAccountAndSelfAlias(t *testing.T) {
	graph := BuildActiveLineageGraph([]LineageLink{
		historyEdge("gemini", "old", "Old.json", "new", "New.json", "id:one", 0, 0),
		historyEdge("gemini", "old", "Old.json", "new", "New.json", "id:two", 0, 0),
	})
	first := ScopeTarget{Provider: "gemini", AuthIndex: "new", FileName: "New.json", MemberDiscriminator: "id:one"}
	second := first
	second.MemberDiscriminator = "id:two"
	for _, scope := range graph.ResolveScopesBatch([]ScopeTarget{first, second}) {
		if scope.Ambiguous || len(scope.Ancestors) != 1 {
			t.Fatalf("same canonical account should not conflict: %+v", scope)
		}
	}

	ab := historyEdge("codex", "a", "A.json", "b", "B.json", "", 0, 0)
	ab.AccountSnapshot, ab.AccountIDSnapshot = "member@example.com", "workspace-1"
	cd := historyEdge("codex", "c", "C.json", "d", "D.json", "", 0, 0)
	cd.AccountSnapshot, cd.AccountIDSnapshot = ab.AccountSnapshot, ab.AccountIDSnapshot
	graph = BuildActiveLineageGraph([]LineageLink{ab, cd})
	for _, scope := range graph.ResolveScopesBatch([]ScopeTarget{
		{Provider: "codex", AuthIndex: "b", FileName: "B.json", AccountSnapshot: ab.AccountSnapshot, AccountIDSnapshot: ab.AccountIDSnapshot},
		{Provider: "codex", AuthIndex: "d", FileName: "D.json"},
	}) {
		if scope.Ambiguous || len(scope.Ancestors) != 1 {
			t.Fatalf("an ancestor account alias of its own canonical is not a claim: %+v", scope)
		}
	}
}

func TestHistoryScopeTerminalHead(t *testing.T) {
	ab := historyEdge("gemini", "a", "A.json", "b", "B.json", "id:one", 10, 20)
	bc := historyEdge("gemini", "b", "B.json", "c", "C.json", "id:one", 30, 40)
	bc.AccountSnapshot, bc.ProjectIDSnapshot = "member@example.com", "project-1"
	competingMember := historyEdge("gemini", "a", "A.json", "x", "X.json", "id:two", 70, 90)
	competingProvider := historyEdge("codex", "a", "A.json", "z", "Z.json", "id:one", 70, 90)
	revoked := historyEdge("gemini", "c", "C.json", "revoked", "R.json", "id:one", 0, 0)
	revoked.Status = LinkStatusRevoked
	graph := BuildActiveLineageGraph([]LineageLink{ab, bc, competingMember, competingProvider, revoked})
	for _, tc := range []struct {
		name, provider, index, file, member string
		ts                                  int64
		depth                               int
	}{
		{"old lower bound reaches c despite b lower bound", " GEMINI ", " A ", " A.json ", "id:one", 10, 2},
		{"old upper bound inclusive", "gemini", "a", "A.json", "id:one", 20, 2},
		{"middle era first hop lower bound", "gemini", "b", "B.json", "id:one", 29, 0},
		{"middle era upper bound inclusive", "gemini", "b", "B.json", "", 40, 1},
		{"missing provider unique", "", "b", "B.json", "id:one", 30, 1},
		{"both missing unique", "", "b", "B.json", "", 30, 1},
		{"before old range", "gemini", "a", "A.json", "id:one", 9, 0},
		{"after old range", "gemini", "a", "A.json", "id:one", 21, 0},
		{"member ambiguity even if only one valid at timestamp", "gemini", "a", "A.json", "", 10, 0},
		{"provider ambiguity even if only one valid at timestamp", "", "a", "A.json", "id:one", 10, 0},
		{"wrong member", "gemini", "a", "A.json", "id:unknown", 10, 0},
		{"wrong case file", "gemini", "a", "a.json", "id:one", 10, 0},
		{"no hops", "gemini", "c", "C.json", "id:one", 15, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			head, ok := graph.ResolveTerminalHead(tc.provider, tc.index, tc.file, tc.member, tc.ts)
			if tc.depth == 0 {
				if ok || head != (ScopeLocator{}) {
					t.Fatalf("unexpected head: %+v", head)
				}
				return
			}
			if !ok || !head.IsCanonical || head.HopDepth != tc.depth || head.AuthIndex != "c" || head.FileName != "C.json" ||
				head.MemberDiscriminator != "id:one" || head.LineageKey != bc.LineageKey || head.AccountSnapshot != bc.AccountSnapshot ||
				head.ProjectIDSnapshot != bc.ProjectIDSnapshot || head.ValidFromMS != nil || head.ValidUntilMS != nil {
				t.Fatalf("terminal head = %+v, %v; want c, depth %d", head, ok, tc.depth)
			}
		})
	}
	ab.ValidUntilMS = 50
	graph = BuildActiveLineageGraph([]LineageLink{ab, bc})
	if head, ok := graph.ResolveTerminalHead("gemini", "a", "A.json", "id:one", 41); ok || head != (ScopeLocator{}) {
		t.Fatalf("later hop exceeded upper bound and returned a head: %+v", head)
	}
}

func TestHistoryScopeTerminalHeadRejectsContradictoryIntermediateEra(t *testing.T) {
	ab := historyEdge("gemini", "a", "A.json", "b", "B.json", "id:one", 10, 20)
	bc := historyEdge("gemini", "b", "B.json", "c", "C.json", "id:one", 100, 200)
	cd := historyEdge("gemini", "c", "C.json", "d", "D.json", "id:one", 30, 40)
	graph := BuildActiveLineageGraph([]LineageLink{ab, bc, cd})
	if head, ok := graph.ResolveTerminalHead("gemini", "a", "A.json", "id:one", 15); ok {
		t.Fatalf("contradictory intermediate era produced head %+v", head)
	}
	scope := graph.ResolveScope(ScopeTarget{Provider: "gemini", AuthIndex: "d", FileName: "D.json"})
	if len(scope.Ancestors) != 1 || scope.Ancestors[0].FileName != "C.json" {
		t.Fatalf("backward resolution retained a contradictory era: %+v", scope.Ancestors)
	}
}

func TestHistoryScopeTerminalHeadRejectsForkAtEveryHop(t *testing.T) {
	ab := historyEdge("gemini", "a", "A.json", "b", "B.json", "id:one", 10, 20)
	bc := historyEdge("gemini", "b", "B.json", "c", "C.json", "id:one", 30, 40)
	bd := historyEdge("gemini", "b", "B.json", "d", "D.json", "id:one", 50, 60)
	graph := BuildActiveLineageGraph([]LineageLink{ab, bc, bd})
	for _, member := range []string{"", "id:one"} {
		if head, ok := graph.ResolveTerminalHead("gemini", "a", "A.json", member, 15); ok {
			t.Fatalf("intermediate fork produced head %+v", head)
		}
		if head, ok := graph.ResolveTerminalHead("gemini", "b", "B.json", member, 35); ok {
			t.Fatalf("first-hop fork produced head %+v", head)
		}
	}
}

func TestHistoryScopeRejectsProviderAliasForkInBothDirections(t *testing.T) {
	left := historyEdge("vertex", "old", "Old.json", "head-a", "A.json", "", 10, 20)
	right := historyEdge("vertex-compat", "old", "Old.json", "head-b", "B.json", "", 10, 20)
	graph := BuildActiveLineageGraph([]LineageLink{left, right})
	singleLink := historyEdge("vertex-compat", "old", "Old.json", "head-a", "A.json", "", 10, 20)
	single := BuildActiveLineageGraph([]LineageLink{singleLink})
	for _, provider := range []string{"vertex", "vertex-compat"} {
		t.Run(provider, func(t *testing.T) {
			for _, target := range []ScopeTarget{
				{Provider: provider, AuthIndex: "head-a", FileName: "A.json"},
				{Provider: provider, AuthIndex: "head-b", FileName: "B.json"},
			} {
				if scope := graph.ResolveScope(target); !scope.Ambiguous || len(scope.Ancestors) != 0 {
					t.Fatalf("fork produced a backward scope for %s: %+v", target.AuthIndex, scope)
				}
			}
			if head, ok := graph.ResolveTerminalHead(provider, "old", "Old.json", "", 15); ok {
				t.Fatalf("fork produced a terminal head: %+v", head)
			}
			if scope := single.ResolveScope(ScopeTarget{Provider: provider, AuthIndex: "head-a", FileName: "A.json"});
				scope.Ambiguous || len(scope.Ancestors) != 1 || scope.Ancestors[0].AuthIndex != "old" || scope.Ancestors[0].LineageKey != singleLink.LineageKey {
				t.Fatalf("single alias edge did not resolve backward: %+v", scope)
			}
			if head, ok := single.ResolveTerminalHead(provider, "old", "Old.json", "", 15); !ok || head.AuthIndex != "head-a" || head.Provider != "vertex" {
				t.Fatalf("single alias edge did not resolve forward: head=%+v, found=%t", head, ok)
			}
		})
	}
}

func TestHistoryScopeRejectsEmptyAndExplicitMemberAliasForkInBothDirections(t *testing.T) {
	wildcard := historyEdge("vertex", "old", "Old.json", "head-a", "A.json", "", 10, 20)
	explicit := historyEdge("vertex-compat", "old", "Old.json", "head-b", "B.json", "id:member-1", 10, 20)
	graph := BuildActiveLineageGraph([]LineageLink{wildcard, explicit})

	for _, provider := range []string{"vertex", "vertex-compat"} {
		t.Run(provider, func(t *testing.T) {
			for _, target := range []ScopeTarget{
				{Provider: provider, AuthIndex: "head-a", FileName: "A.json"},
				{Provider: provider, AuthIndex: "head-b", FileName: "B.json", MemberDiscriminator: "id:member-1"},
				{Provider: provider, AuthIndex: "head-b", FileName: "B.json"},
			} {
				if scope := graph.ResolveScope(target); !scope.Ambiguous || len(scope.Ancestors) != 0 {
					t.Fatalf("empty/explicit alias fork resolved backward for %+v: %+v", target, scope)
				}
			}
			for _, member := range []string{"", "id:member-1", "id:member-2"} {
				if head, ok := graph.ResolveTerminalHead(provider, "old", "Old.json", member, 15); ok {
					t.Fatalf("empty/explicit alias fork resolved forward for member %q: %+v", member, head)
				}
			}
		})
	}

	// Distinct explicit members on the same file/index must still resolve independently.
	memberOne := historyEdge("vertex", "old", "Old.json", "head-a", "A.json", "id:member-1", 10, 20)
	memberTwo := historyEdge("vertex-compat", "old", "Old.json", "head-b", "B.json", "id:member-2", 10, 20)
	distinct := BuildActiveLineageGraph([]LineageLink{memberOne, memberTwo})
	if scope := distinct.ResolveScope(ScopeTarget{Provider: "vertex-compat", AuthIndex: "head-a", FileName: "A.json", MemberDiscriminator: "id:member-1"}); scope.Ambiguous || len(scope.Ancestors) != 1 || scope.Ancestors[0].AuthIndex != "old" {
		t.Fatalf("distinct explicit member did not resolve backward: %+v", scope)
	}
	if head, ok := distinct.ResolveTerminalHead("vertex", "old", "Old.json", "id:member-2", 15); !ok || head.AuthIndex != "head-b" {
		t.Fatalf("distinct explicit member did not resolve forward: head=%+v, ok=%t", head, ok)
	}
}

func TestHistoryScopeForwardContinuationStaysWithinMemberLane(t *testing.T) {
	t.Run("explicit member does not jump onto forked wildcard edge", func(t *testing.T) {
		preToMid := historyEdge("vertex", "pre", "Pre.json", "mid", "Mid.json", "id:m2", 10, 20)
		midWildcard := historyEdge("vertex", "mid", "Mid.json", "head-c", "C.json", "", 10, 30)
		midMember1 := historyEdge("vertex-compat", "mid", "Mid.json", "head-d", "D.json", "id:m1", 10, 30)
		g := BuildActiveLineageGraph([]LineageLink{preToMid, midWildcard, midMember1})

		for _, member := range []string{"", "id:m2"} {
			head, ok := g.ResolveTerminalHead("vertex", "pre", "Pre.json", member, 15)
			if !ok || head.AuthIndex != "mid" || head.FileName != "Mid.json" {
				t.Fatalf("member=%q projected past Mid.json onto wildcard fork: head=%+v ok=%t", member, head, ok)
			}
		}
		for _, era := range g.TerminalEras() {
			if era.Ancestor.AuthIndex == "pre" && era.Head.AuthIndex != "mid" {
				t.Fatalf("TerminalEras projected pre onto %+v instead of mid", era.Head)
			}
			if era.Ancestor.AuthIndex == "mid" {
				t.Fatalf("TerminalEras included forked mid era: %+v", era)
			}
		}
		if scope := g.ResolveScope(ScopeTarget{Provider: "vertex", AuthIndex: "head-c", FileName: "C.json"}); !scope.Ambiguous || len(scope.Ancestors) != 0 {
			t.Fatalf("ResolveScope(head-c) = %+v, want ambiguous empty", scope)
		}
	})

	t.Run("unforked empty and explicit member lanes do not cross", func(t *testing.T) {
		eToB := historyEdge("codex", "e", "Team.json", "b", "Team.json", "", 10, 20)
		bToC := historyEdge("codex", "b", "Team.json", "c", "Team.json", "id:member", 10, 30)
		g := BuildActiveLineageGraph([]LineageLink{eToB, bToC})

		head, ok := g.ResolveTerminalHead("codex", "e", "Team.json", "", 15)
		if !ok || head.AuthIndex != "b" {
			t.Fatalf("empty-member lane crossed into explicit member lane: head=%+v ok=%t", head, ok)
		}
		for _, era := range g.TerminalEras() {
			if era.Ancestor.AuthIndex == "e" && era.Head.AuthIndex != "b" {
				t.Fatalf("TerminalEras crossed lanes for e: %+v", era)
			}
		}
	})

	t.Run("same-member intermediate hop still rejects overlapping wildcard fork", func(t *testing.T) {
		aToB := historyEdge("vertex", "a", "A.json", "b", "B.json", "id:m1", 10, 20)
		bToC := historyEdge("vertex", "b", "B.json", "c", "C.json", "id:m1", 10, 30)
		bFork := historyEdge("vertex-compat", "b", "B.json", "d", "D.json", "", 10, 30)
		g := BuildActiveLineageGraph([]LineageLink{aToB, bToC, bFork})

		for _, member := range []string{"", "id:m1"} {
			if head, ok := g.ResolveTerminalHead("vertex", "a", "A.json", member, 15); ok {
				t.Fatalf("intermediate overlapping fork resolved forward for member %q: %+v", member, head)
			}
		}
	})
}

func TestHistoryScopeProviderEquivalence(t *testing.T) {
	for _, tc := range []struct{ stored, requested, canonical string }{
		{"gemini-interactions", "INTERACTIONS", "interactions"},
		{"interactions", " GEMINI_INTERACTIONS ", "interactions"},
		{"vertex-compat", "vertex", "vertex"},
		{"vertex", "VERTEX_COMPAT", "vertex"},
		{"openai-compatible-local", " OpenAI ", "openai-compatibility"},
		{"openai", "OPENAI_COMPATIBLE_LOCAL", "openai-compatibility"},
		{"xai", " X_AI ", "xai"},
		{"xai", "grok", "xai"},
		{"other_provider", " OTHER-PROVIDER ", "other-provider"},
	} {
		t.Run(tc.requested, func(t *testing.T) {
			target := ScopeTarget{Provider: tc.requested, AuthIndex: "new", FileName: "new.json"}
			link := historyEdge(tc.stored, "old", "old.json", "new", "new.json", "", 10, 20)
			if scope := BuildActiveLineageGraph(nil).ResolveScope(target); scope.Canonical.Provider != tc.canonical || len(scope.Ancestors) != 0 {
				t.Fatalf("scope without a link = %+v", scope)
			}
			g := BuildActiveLineageGraph([]LineageLink{link})
			scope := g.ResolveScope(target)
			if scope.Ambiguous || scope.Canonical.Provider != tc.canonical || len(scope.Ancestors) != 1 ||
				scope.Ancestors[0].Provider != tc.canonical || scope.Ancestors[0].LineageKey != link.LineageKey {
				t.Fatalf("scope with a link = %+v", scope)
			}
		})
	}
}
