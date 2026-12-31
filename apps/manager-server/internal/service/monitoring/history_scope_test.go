package monitoring

import (
	"testing"

	lineage "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

func TestHistoryScopeRetainsAuthoritativeCompatibilityOnly(t *testing.T) {
	c := lineageFixtureCredential{"vertex", "Team.json", "old", "Team.json", "new", "alice@example.test", ""}
	for _, p := range []lineage.ProvenanceKind{
		lineage.ProvenanceHistoryAuto, lineage.ProvenanceHistoryManual, lineage.ProvenanceUpgradeVerified,
	} {
		t.Run(string(p), func(t *testing.T) {
			link := c.link(100, 150)
			link.ProvenanceKind = p
			link = link.Normalize()
			graph := lineage.BuildActiveLineageGraph([]lineage.LineageLink{link})
			target := lineage.ScopeTarget{Provider: c.provider, FileName: c.newFile, AuthIndex: "NEW"}
			scope := graph.ResolveScope(target)
			if len(scope.Ancestors) != 1 || scope.Canonical.RawAuthIndex != "NEW" {
				t.Fatalf("canonical/scope lost: %+v", scope)
			}
			strict := p != lineage.ProvenanceUpgradeVerified
			if got := scope.Ancestors[0].ExactProvider; (got != "") != strict || (strict && got != c.provider) {
				t.Fatalf("wrong scan provider: %q", got)
			}
			if got := graph.ResolveScopesBatch([]lineage.ScopeTarget{target}); (len(got[0].Ancestors) == 0) != strict {
				t.Fatalf("unexpected compatibility-only scope: %+v", got)
			}
			if _, ok := graph.ResolveActiveTerminalHead(c.provider, c.oldIndex, c.oldFile, ""); ok == strict {
				t.Fatalf("runtime graph resolved history-only=%v: %v", strict, ok)
			}
			target.Provider = "vertex-compat"
			if got := graph.ResolveScope(target); (len(got.Ancestors) == 0) != strict {
				t.Fatalf("provider alias resolved incorrectly: %+v", got)
			}
			for _, tc := range []struct {
				name, file, provider string
				verified, wantHead   bool
			}{
				{"proven exact snapshot", c.oldFile, "vertex", true, true},
				{"ordinary header without current proof", c.oldFile, "vertex", false, !strict},
				{"provider alias", c.oldFile, "vertex-compat", false, !strict},
				{"legacy source", "", "vertex", false, !strict},
			} {
				t.Run(tc.name, func(t *testing.T) {
					row := store.HeaderSnapshot{ID: 1, AuthFileSnapshot: tc.file, Source: c.oldFile,
						AuthIndex: c.oldIndex, AuthProviderSnapshot: tc.provider, TimestampMS: 150}
					rows := []store.HeaderSnapshot{row}
					var verified []store.HeaderSnapshot
					if tc.verified {
						verified = rows
					}
					got := projectLineageHeaders(graph, rows, verified, 10)
					if len(got) != 1 || (got[0].AuthIndex == c.newIndex) != tc.wantHead {
						t.Fatalf("header projection = %+v, want head %v", got, tc.wantHead)
					}
				})
			}
		})
	}
}
