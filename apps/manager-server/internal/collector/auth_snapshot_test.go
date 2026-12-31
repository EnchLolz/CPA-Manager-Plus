package collector

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

func TestAuthSnapshotResolverCacheRequiresEveryRequestedAuthIndex(t *testing.T) {
	resolver := newAuthSnapshotResolver()
	resolver.snapshots = map[string]authSnapshot{
		"auth-1": {Account: "a@example.com", Provider: "codex"},
	}

	if !resolver.hasAllLocked(map[string]struct{}{"auth-1": {}}) {
		t.Fatal("expected cache hit for known auth index")
	}
	if resolver.hasAllLocked(map[string]struct{}{"auth-1": {}, "auth-2": {}}) {
		t.Fatal("cache with missing auth index must force a refresh")
	}
}

func TestAuthSnapshotResolverTreatsDuplicateAuthIndexAsAmbiguous(t *testing.T) {
	resolver := newAuthSnapshotResolver()
	resolver.snapshots = map[string]authSnapshot{
		"auth-1": {Account: "alice@example.com", Provider: "codex"},
	}
	resolver.ambiguous = map[string]struct{}{"auth-1": {}}

	if resolver.hasAllLocked(map[string]struct{}{"auth-1": {}}) != true {
		t.Fatal("an ambiguous auth index should be considered resolved in the cache")
	}
	if snapshots := resolver.lookupLocked(map[string]struct{}{"auth-1": {}}); len(snapshots) != 0 {
		t.Fatalf("ambiguous auth index returned a snapshot: %#v", snapshots)
	}
}

func TestAuthSnapshotResolverFetchMarksDuplicateAuthIndexAmbiguous(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"files":[
			{"auth_index":"auth-1","provider":"codex","account":"alice@example.com"},
			{"auth_index":"auth-1","provider":"codex","account":"bob@example.com"}
		]}`))
	}))
	t.Cleanup(server.Close)

	resolver := newAuthSnapshotResolver()
	resolver.client = server.Client()
	snapshots, ambiguous, err := resolver.fetch(context.Background(), server.URL, "management-key")
	if err != nil {
		t.Fatalf("fetch snapshots: %v", err)
	}
	if _, ok := snapshots["auth-1"]; ok {
		t.Fatalf("duplicate auth index retained a snapshot: %#v", snapshots["auth-1"])
	}
	if _, ok := ambiguous["auth-1"]; !ok {
		t.Fatalf("duplicate auth index was not marked ambiguous: %#v", ambiguous)
	}
}

func TestAuthSnapshotResolverPreservesNonCodexAccountLabelFallback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"files":[
			{"auth_index":"auth-1","provider":"openai","account":"account-id"}
		]}`))
	}))
	t.Cleanup(server.Close)

	resolver := newAuthSnapshotResolver()
	resolver.client = server.Client()
	snapshots, _, err := resolver.fetch(context.Background(), server.URL, "management-key")
	if err != nil {
		t.Fatalf("fetch snapshots: %v", err)
	}
	snapshot, ok := snapshots["auth-1"]
	if !ok {
		t.Fatalf("missing auth snapshot: %#v", snapshots)
	}
	if snapshot.Account != "account-id" || snapshot.Label != "account-id" {
		t.Fatalf("non-Codex account/label fallback = account:%q label:%q, want account-id", snapshot.Account, snapshot.Label)
	}
}

func TestCodexAuthSnapshotUsesExplicitAccountIDProvenance(t *testing.T) {
	marked := usageidentity.CodexAccountIDSnapshot("account-a")
	if got := usageidentity.CodexAccountIDFromSnapshot(marked); got != "account-a" {
		t.Fatalf("marked account id = %q", got)
	}
	if got := usageidentity.CodexAccountIDFromSnapshot("generic-project"); got != "" {
		t.Fatalf("generic project unexpectedly trusted as Codex account id: %q", got)
	}
}

func TestClaudeUsageEnrichmentRejectsConflictingCredentialMetadata(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"files":[
			{"auth_index":"api","provider":"claude","account_type":"api_key","name":"apikey.json","label":"Claude API Key"},
			{"auth_index":"proxy","provider":"claude","account_type":"oauth","name":"proxy.json","account":"alice@example.com","attributes":{"base_url":"https://proxy.example"}},
			{"auth_index":"official","provider":"claude","account_type":"oauth","name":"native.json","email":"Alice@Example.com","label":"Native Claude","modtime":"2026-11-10T10:00:00Z"}
		]}`))
	}))
	defer server.Close()

	m := &Manager{snapshotResolver: newAuthSnapshotResolver()}
	m.snapshotResolver.client = server.Client()

	rawEmailMatch, err := usage.NormalizeRaw([]byte(`{"timestamp":"2026-11-10T10:01:00Z","provider":"claude","auth_type":"oauth","auth_index":"official","model":"claude-sonnet-4","source":"Alice@Example.com"}`))
	if err != nil {
		t.Fatalf("expected NormalizeRaw to accept Claude email event: %v", err)
	}
	if !strings.Contains(rawEmailMatch.Source, "***") {
		t.Fatalf("expected NormalizeRaw to mask email source, got %q", rawEmailMatch.Source)
	}
	rawEmailMismatch, err := usage.NormalizeRaw([]byte(`{"timestamp":"2026-11-10T10:01:00Z","provider":"claude","auth_type":"oauth","auth_index":"official","model":"claude-sonnet-4","source":"bob@example.com"}`))
	if err != nil {
		t.Fatalf("expected NormalizeRaw to accept mismatched Claude email event: %v", err)
	}
	rawAPIKey, err := usage.NormalizeRaw([]byte(`{"timestamp":"2026-11-10T10:01:00Z","provider":"claude","auth_type":"api_key","auth_index":"api","model":"claude-sonnet-4","source":"sk-ant-api03-1234567890"}`))
	if err != nil {
		t.Fatalf("expected NormalizeRaw to accept Claude api_key event: %v", err)
	}
	rawBeforeRefresh, err := usage.NormalizeRaw([]byte(`{"timestamp":"2026-11-10T09:59:00Z","provider":"claude","auth_type":"oauth","auth_index":"official","model":"claude-sonnet-4","source":"alice@example.com"}`))
	if err != nil {
		t.Fatalf("expected NormalizeRaw to accept pre-modtime Claude email event: %v", err)
	}
	events := []usage.Event{
		rawAPIKey,
		{Provider: "claude", AuthType: "oauth", AuthIndex: "proxy", ClaudeSourceAccount: "alice@example.com", TimestampMS: time.Date(2026, 11, 10, 10, 1, 0, 0, time.UTC).UnixMilli()},
		{Provider: "claude", AuthType: "oauth", AuthIndex: "official", AuthFileSnapshot: "other.json", ClaudeSourceAccount: "alice@example.com", TimestampMS: time.Date(2026, 11, 10, 10, 1, 0, 0, time.UTC).UnixMilli()},
		{Provider: "claude", AuthType: "oauth", AuthIndex: "official", TimestampMS: time.Date(2026, 11, 10, 10, 1, 0, 0, time.UTC).UnixMilli()},
		rawEmailMismatch,
		rawBeforeRefresh,
		rawEmailMatch,
	}
	m.enrichAccountSnapshots(context.Background(), RuntimeConfig{CPAUpstreamURL: server.URL, ManagementKey: "test"}, events)
	for idx, event := range events[:6] {
		if !event.ClaudeCredentialMismatch || usage.IsNativeClaudeOAuthEvent(event) {
			t.Errorf("case %d should reject native Claude OAuth quota eligibility: %+v", idx, event)
		}
	}
	// Standard usage-event enrichment must remain intact for API-key, custom-URL, and refreshed OAuth events.
	if events[0].AuthFileSnapshot != "apikey.json" || events[0].AuthLabelSnapshot != "Claude API Key" || events[0].AccountSnapshot != "Claude API Key" || events[0].AuthProviderSnapshot != "claude" {
		t.Fatalf("Claude api_key event lost standard usage enrichment: %+v", events[0])
	}
	if events[1].AuthFileSnapshot != "proxy.json" || events[1].AccountSnapshot != "alice@example.com" {
		t.Fatalf("Claude custom-URL event lost standard usage enrichment: %+v", events[1])
	}
	if events[5].AuthFileSnapshot != "native.json" || events[5].AccountSnapshot != "Alice@Example.com" {
		t.Fatalf("pre-modtime Claude OAuth event lost standard usage enrichment: %+v", events[5])
	}
	// Live email-based native Claude OAuth event after NormalizeRaw masking must pass end-to-end.
	if event := events[6]; !usage.IsNativeClaudeOAuthEvent(event) || event.AuthFileSnapshot != "native.json" || event.AccountSnapshot != "alice@example.com" || event.AuthLabelSnapshot != "Native Claude" {
		t.Fatalf("official Claude email credential not enriched end-to-end: %+v", event)
	}
	// File mismatch must not overwrite standard snapshots across different files.
	if events[2].AccountSnapshot != "" {
		t.Fatalf("file-conflicting event should not have been enriched: %+v", events[2])
	}
}
