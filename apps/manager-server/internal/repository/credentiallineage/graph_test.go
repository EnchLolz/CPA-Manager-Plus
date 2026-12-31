package credentiallineage_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	domain "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

func TestLoadActiveLineageGraphMigrated(t *testing.T) {
	ctx := context.Background()
	s := store.New(openTestDB(t))
	repo := s.CredentialLineage
	insert := func(provider, old, next string, from, until int64) domain.LineageLink {
		t.Helper()
		link, created, err := repo.UpsertLink(ctx, domain.LineageLink{
			Provider: provider, OldAuthIndex: old, OldFileName: "Auth.json", NewAuthIndex: next, NewFileName: "Auth.json",
			AccountSnapshot: "member@example.com", CredentialKind: domain.CredentialKindOAuthFile,
			ProvenanceKind: domain.ProvenanceOperatorConfirmed, ValidFromMS: from, ValidUntilMS: until,
		})
		if err != nil || !created {
			t.Fatalf("insert %s -> %s = %+v, created=%v, err=%v", old, next, link, created, err)
		}
		return link
	}
	old := insert("X_AI", "OLD-XAI", "new-xai", 10, 20)
	later := insert("xai", "later-xai", "new-xai", 30, 40)
	insert("codex", "old-codex", "new-codex", 0, 0)
	revoked := insert("xai", "revoked", "new-xai", 50, 60)
	if _, err := repo.RevokeLink(ctx, revoked.LineageKey, "operator-revoked", revoked.UpdatedAtMS+1); err != nil {
		t.Fatal(err)
	}

	xai := domain.ScopeTarget{Provider: "xai", AuthIndex: "NEW-XAI", FileName: "Auth.json"}
	codex := domain.ScopeTarget{Provider: "codex", AuthIndex: "new-codex", FileName: "Auth.json"}
	for _, tc := range []struct {
		name      string
		providers []string
		xai       bool
		codex     bool
	}{
		{"all", nil, true, true},
		{"normalized aliases and duplicates", []string{" Grok ", " X_AI ", " xai ", " "}, true, false},
		{"one provider", []string{" CODEX "}, false, true},
		{"two providers", []string{"xai", "codex"}, true, true},
		{"only whitespace", []string{" ", "\t", ""}, false, false},
		{"unmatched provider", []string{"gemini"}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, err := s.LoadActiveCredentialLineageGraph(ctx, tc.providers...)
			if err != nil || g == nil || g.Empty() == (tc.xai || tc.codex) {
				t.Fatalf("graph=%v, err=%v; want a graph, nonempty=%v", g, err, tc.xai || tc.codex)
			}
			xaiScope := g.ResolveScope(xai)
			if tc.xai {
				a := xaiScope.Ancestors
				if len(a) != 2 || a[0].LineageKey != later.LineageKey || a[1].LineageKey != old.LineageKey ||
					a[1].AuthIndex != "old-xai" || a[1].AccountSnapshot != "member@example.com" ||
					a[1].ValidUntilMS == nil || *a[1].ValidUntilMS != 20 || a[1].ProvenanceKind != domain.ProvenanceOperatorConfirmed {
					t.Fatalf("loaded XAI ancestors: %+v", a)
				}
			} else if len(xaiScope.Ancestors) != 0 {
				t.Fatalf("excluded provider in graph: %+v", xaiScope)
			}
			codexScope := g.ResolveScope(codex)
			if tc.codex && (len(codexScope.Ancestors) != 1 || codexScope.Ancestors[0].ValidFromMS != nil || codexScope.Ancestors[0].ValidUntilMS != nil) {
				t.Fatalf("loaded Codex ancestor should be unbounded: %+v", codexScope)
			}
			if !tc.codex && len(codexScope.Ancestors) != 0 {
				t.Fatalf("excluded provider in graph: %+v", codexScope)
			}
		})
	}
}

func TestLoadActiveLineageGraphProviderEquivalence(t *testing.T) {
	ctx := context.Background()
	repo := store.New(openTestDB(t)).CredentialLineage
	for _, tc := range []struct{ stored, selector, unrelated, id string }{
		{"gemini-interactions", "interactions", "gemini", "interactions"},
		{"vertex-compat", " VERTEX ", "gemini-cli", "vertex"},
		{"openai", "openai-compatibility", "openai-compatible", "openai"},
		{"openai-compatible-local", "OpenAI", "openai-compatible", "local"},
		{"openai-compatibility", " OPENAI_COMPATIBLE_LOCAL ", "openai-compatible", "compat"},
	} {
		t.Run(tc.stored, func(t *testing.T) {
			target := domain.ScopeTarget{Provider: tc.selector, AuthIndex: "new-" + tc.id, FileName: "new.json"}
			resolve := func(selector string) domain.CredentialHistoryScope {
				t.Helper()
				graph, err := repo.LoadActiveLineageGraph(ctx, selector)
				if err != nil {
					t.Fatal(err)
				}
				return graph.ResolveScope(target)
			}
			if scope := resolve(tc.selector); len(scope.Ancestors) != 0 {
				t.Fatalf("scope before inserting link = %+v", scope)
			}
			stored, created, err := repo.UpsertLink(ctx, domain.LineageLink{
				Provider: tc.stored, OldFileName: "old.json", OldAuthIndex: "old-" + tc.id,
				NewFileName: target.FileName, NewAuthIndex: target.AuthIndex,
				CredentialKind: domain.CredentialKindOAuthFile, ProvenanceKind: domain.ProvenanceOperatorConfirmed,
			})
			if err != nil || !created || stored.Provider != tc.stored {
				t.Fatalf("stored link = %+v, created=%v, err=%v", stored, created, err)
			}
			if scope := resolve(tc.selector); len(scope.Ancestors) != 1 || scope.Ancestors[0].LineageKey != stored.LineageKey {
				t.Fatalf("scope for equivalent provider = %+v", scope)
			}
			if scope := resolve(tc.unrelated); len(scope.Ancestors) != 0 {
				t.Fatalf("scope for unrelated provider = %+v", scope)
			}
		})
	}
}

func TestLoadActiveLineageGraphPreMigration(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	repo := credentiallineage.New(db)
	for _, providers := range [][]string{nil, {" CODeX "}} {
		g, err := repo.LoadActiveLineageGraph(ctx, providers...)
		if err != nil || g == nil || !g.Empty() {
			t.Fatalf("pre-migration graph=%v, err=%v; want non-nil empty graph", g, err)
		}
	}
	var tableExists bool
	if err := db.QueryRowContext(ctx, `select exists(select 1 from sqlite_master where name = 'upgrade_credential_lineage_links')`).Scan(&tableExists); err != nil || tableExists {
		t.Fatalf("read should not migrate the database: tableExists=%v, err=%v", tableExists, err)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if g, err := repo.LoadActiveLineageGraph(canceled); g != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled read: graph=%v err=%v; want nil graph and context.Canceled", g, err)
	}
}
