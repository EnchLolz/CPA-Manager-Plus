package collector

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/adapters/sqlite/identityusage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/httpqueue"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	identityusageports "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/ports/identityusage"
	deadletterrepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/deadletter"
	usageeventrepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usageevent"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/resp"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpa"
	monitoringsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/monitoring"
	quotasnapshotsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/quotasnapshot"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/testutil"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

type recordingUsageHandler struct {
	events []usage.Event
}

func (h *recordingUsageHandler) HandleUsageEvents(_ context.Context, _ RuntimeConfig, events []usage.Event) {
	h.events = append(h.events, events...)
}

func TestAuthSnapshotResolverStreamsAuthFiles(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0/management/auth-files" || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"files":[{"auth_index":"auth-1","account":"alice@example.com","name":"alice.json","provider":"codex","padding":"`))
		_, _ = w.Write([]byte(strings.Repeat("x", 1024*1024)))
		_, _ = w.Write([]byte(`"}]}`))
	}))
	t.Cleanup(upstream.Close)

	resolver := newAuthSnapshotResolver()
	resolver.client = upstream.Client()
	snapshots, ambiguous, err := resolver.fetch(context.Background(), upstream.URL, "management-key")
	if err != nil {
		t.Fatalf("fetch snapshots: %v", err)
	}
	if len(ambiguous) != 0 {
		t.Fatalf("unexpected ambiguous auth indexes: %#v", ambiguous)
	}
	if snapshot := snapshots["auth-1"]; snapshot.Account != "alice@example.com" || snapshot.FileName != "alice.json" {
		t.Fatalf("snapshot = %#v", snapshot)
	}
}

func TestManagerConsumesHTTPUsageQueue(t *testing.T) {
	var calls int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v0/management/auth-files" {
			if r.Header.Get("Authorization") != "Bearer management-key" {
				http.Error(w, "bad key", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"files":[{"auth_index":"auth-1","account":"alice@example.com","label":"Alice","name":"alice.json","provider":"codex"}]}`))
			return
		}
		if r.URL.Path != "/v0/management/usage-queue" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer management-key" {
			http.Error(w, "bad key", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if atomic.AddInt32(&calls, 1) == 1 {
			_, _ = w.Write([]byte(`[{
				"timestamp": "2026-05-06T00:00:00Z",
				"model": "gpt-test",
				"endpoint": "POST /v1/chat/completions",
				"auth_index": "auth-1",
				"input_tokens": 10,
				"output_tokens": 5
			}]`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	t.Cleanup(upstream.Close)

	db := newTestStore(t)
	cfg := testConfig(t, "auto")
	manager := NewManager(cfg, db)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	manager.Start(ctx, RuntimeConfig{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  "management-key",
	})

	waitFor(t, func() bool {
		events, _, err := db.Counts(context.Background())
		return err == nil && events == 1
	})

	status := manager.Status()
	if status.Transport != "http" {
		t.Fatalf("transport = %q, want http", status.Transport)
	}
	if status.TotalInserted != 1 {
		t.Fatalf("total inserted = %d, want 1", status.TotalInserted)
	}
	events, err := db.RecentEvents(context.Background(), 10)
	if err != nil {
		t.Fatalf("recent events: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("len(events) = %d, want 1", len(events))
	}
	if events[0].AccountSnapshot != "alice@example.com" {
		t.Fatalf("account snapshot = %q", events[0].AccountSnapshot)
	}
	if events[0].AuthLabelSnapshot != "Alice" {
		t.Fatalf("auth label snapshot = %q", events[0].AuthLabelSnapshot)
	}
}

func TestManagerEnrichesMissingProjectSnapshotWithoutOverwritingAccount(t *testing.T) {
	var calls int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v0/management/auth-files" {
			if r.Header.Get("Authorization") != "Bearer management-key" {
				http.Error(w, "bad key", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"files":[{"auth_index":"auth-1","account":"alice@example.com","label":"Alice","name":"alice.json","provider":"vertex","project_id":"vertex-project-42"}]}`))
			return
		}
		if r.URL.Path != "/v0/management/usage-queue" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer management-key" {
			http.Error(w, "bad key", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if atomic.AddInt32(&calls, 1) == 1 {
			_, _ = w.Write([]byte(`[{
				"timestamp": "2026-05-06T00:00:00Z",
				"model": "gpt-test",
				"endpoint": "POST /v1/chat/completions",
				"auth_index": "auth-1",
				"account_snapshot": "preserved@example.com",
				"input_tokens": 10,
				"output_tokens": 5
			}]`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	t.Cleanup(upstream.Close)

	db := newTestStore(t)
	cfg := testConfig(t, "auto")
	manager := NewManager(cfg, db)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	manager.Start(ctx, RuntimeConfig{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  "management-key",
	})

	waitFor(t, func() bool {
		events, _, err := db.Counts(context.Background())
		return err == nil && events == 1
	})

	events, err := db.RecentEvents(context.Background(), 10)
	if err != nil {
		t.Fatalf("recent events: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("len(events) = %d, want 1", len(events))
	}
	if events[0].AccountSnapshot != "preserved@example.com" {
		t.Fatalf("account snapshot = %q", events[0].AccountSnapshot)
	}
	if events[0].AuthProjectIDSnapshot != "vertex-project-42" {
		t.Fatalf("project snapshot = %q", events[0].AuthProjectIDSnapshot)
	}
	if events[0].AuthLabelSnapshot != "Alice" {
		t.Fatalf("auth label snapshot = %q", events[0].AuthLabelSnapshot)
	}
}

func TestManagerEnrichesCodexProjectSnapshotFromAccountID(t *testing.T) {
	var calls int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v0/management/auth-files" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"files":[{"auth_index":"auth-1","account":"same@example.com","name":"codex.json","provider":"codex","project_id":"unsafe-generic-project","id_token":{"chatgpt_account_id":"account-a"}}]}`))
			return
		}
		if r.URL.Path != "/v0/management/usage-queue" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if atomic.AddInt32(&calls, 1) == 1 {
			_, _ = w.Write([]byte(`[{"timestamp":"2026-05-06T00:00:00Z","model":"gpt-test","auth_index":"auth-1","input_tokens":10,"output_tokens":5}]`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	t.Cleanup(upstream.Close)

	db := newTestStore(t)
	manager := NewManager(testConfig(t, "auto"), db)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager.Start(ctx, RuntimeConfig{CPAUpstreamURL: upstream.URL, ManagementKey: "management-key"})

	waitFor(t, func() bool {
		events, _, err := db.Counts(context.Background())
		return err == nil && events == 1
	})
	events, err := db.RecentEvents(context.Background(), 10)
	if err != nil || len(events) != 1 {
		t.Fatalf("recent events: len=%d err=%v", len(events), err)
	}
	if events[0].AuthAccountIDSnapshot != "account-a" {
		t.Fatalf("codex account snapshot = %q, want %q", events[0].AuthAccountIDSnapshot, "account-a")
	}
	if events[0].AuthProjectIDSnapshot != "unsafe-generic-project" {
		t.Fatalf("codex project snapshot = %q, want %q", events[0].AuthProjectIDSnapshot, "unsafe-generic-project")
	}
}

// TestManagerEnrichesCodexAccountIDFromEffectiveProvider verifies that a raw
// event with provider="codex" but an empty auth_provider_snapshot still
// triggers auth-files enrichment so an explicit ChatGPT account_id can be
// resolved. Previously needsAccountSnapshotEnrichment only checked
// AuthProviderSnapshot, so a Codex event with all snapshot fields populated
// except AuthAccountIDSnapshot would skip enrichment entirely.
func TestManagerEnrichesCodexAccountIDFromEffectiveProvider(t *testing.T) {
	var calls int32
	var authFilesRequested int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v0/management/auth-files" {
			atomic.AddInt32(&authFilesRequested, 1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"files":[{"auth_index":"auth-1","account":"preserved@example.com","name":"codex.json","provider":"codex","project_id":"preserved-project","id_token":{"chatgpt_account_id":"account-a"}}]}`))
			return
		}
		if r.URL.Path != "/v0/management/usage-queue" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if atomic.AddInt32(&calls, 1) == 1 {
			// Raw event has provider=codex but no auth_provider_snapshot; account
			// and project snapshots are already present; only auth_account_id_snapshot
			// is missing.
			_, _ = w.Write([]byte(`[{"timestamp":"2026-05-06T00:00:00Z","model":"gpt-test","provider":"codex","auth_index":"auth-1","account_snapshot":"preserved@example.com","auth_project_id_snapshot":"preserved-project","input_tokens":10,"output_tokens":5}]`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	t.Cleanup(upstream.Close)

	db := newTestStore(t)
	manager := NewManager(testConfig(t, "auto"), db)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager.Start(ctx, RuntimeConfig{CPAUpstreamURL: upstream.URL, ManagementKey: "management-key"})

	waitFor(t, func() bool {
		events, _, err := db.Counts(context.Background())
		return err == nil && events == 1
	})
	if atomic.LoadInt32(&authFilesRequested) == 0 {
		t.Fatal("auth-files were never requested for effective-provider Codex event")
	}
	events, err := db.RecentEvents(context.Background(), 10)
	if err != nil || len(events) != 1 {
		t.Fatalf("recent events: len=%d err=%v", len(events), err)
	}
	if events[0].AuthAccountIDSnapshot != "account-a" {
		t.Fatalf("codex account id snapshot = %q, want %q", events[0].AuthAccountIDSnapshot, "account-a")
	}
	if events[0].AccountSnapshot != "preserved@example.com" {
		t.Fatalf("account snapshot overwritten = %q, want %q", events[0].AccountSnapshot, "preserved@example.com")
	}
	if events[0].AuthProjectIDSnapshot != "preserved-project" {
		t.Fatalf("project snapshot overwritten = %q, want %q", events[0].AuthProjectIDSnapshot, "preserved-project")
	}
}

func TestManagerReplacesWeakCodexAccountSnapshotWithMemberEmail(t *testing.T) {
	db := newTestStore(t)
	manager := NewManager(testConfig(t, "auto"), db)
	manager.snapshotResolver.baseURL = "http://cpa.local:8317"
	manager.snapshotResolver.managementKey = "management-key"
	manager.snapshotResolver.expiresAt = time.Now().Add(time.Minute)
	manager.snapshotResolver.snapshots = map[string]authSnapshot{
		"auth-1": {
			Account:   "alice@example.com",
			AccountID: "workspace-1",
			Provider:  "codex",
		},
	}

	events := []usage.Event{{
		Provider:              "codex",
		AuthIndex:             "auth-1",
		AuthProviderSnapshot:  "codex",
		AuthAccountIDSnapshot: "workspace-1",
		AccountSnapshot:       "Alice",
		AuthProjectIDSnapshot: "project-1",
	}}
	manager.enrichAccountSnapshots(context.Background(), RuntimeConfig{
		CPAUpstreamURL: "http://cpa.local:8317",
		ManagementKey:  "management-key",
	}, events)

	if events[0].AccountSnapshot != "alice@example.com" {
		t.Fatalf("account snapshot = %q, want strong Codex member email", events[0].AccountSnapshot)
	}
}

func TestManagerDoesNotCombineConflictingCodexIdentityEvidence(t *testing.T) {
	tests := []struct {
		name              string
		eventMember       string
		eventWorkspace    string
		snapshotMember    string
		snapshotWorkspace string
		wantMember        string
		wantWorkspace     string
		wantFile          string
	}{
		{
			name:              "conflicting member",
			eventMember:       "alice@example.com",
			snapshotMember:    "bob@example.com",
			snapshotWorkspace: "workspace-1",
			wantMember:        "alice@example.com",
		},
		{
			name:              "matching member",
			eventMember:       "alice@example.com",
			snapshotMember:    "alice@example.com",
			snapshotWorkspace: "workspace-1",
			wantMember:        "alice@example.com",
			wantWorkspace:     "workspace-1",
			wantFile:          "alice.json",
		},
		{
			name:              "missing event member",
			snapshotMember:    "alice@example.com",
			snapshotWorkspace: "workspace-1",
			wantMember:        "alice@example.com",
			wantWorkspace:     "workspace-1",
			wantFile:          "alice.json",
		},
		{
			name:              "conflicting workspace",
			eventMember:       "alice@example.com",
			eventWorkspace:    "workspace-1",
			snapshotMember:    "alice@example.com",
			snapshotWorkspace: "workspace-2",
			wantMember:        "alice@example.com",
			wantWorkspace:     "workspace-1",
		},
		{
			name:              "strong member plus workspace-only snapshot",
			eventMember:       "alice@example.com",
			snapshotWorkspace: "workspace-2",
			wantMember:        "alice@example.com",
		},
		{
			name:           "strong workspace plus member-only snapshot",
			eventWorkspace: "workspace-1",
			snapshotMember: "alice@example.com",
			wantWorkspace:  "workspace-1",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			db := newTestStore(t)
			manager := NewManager(testConfig(t, "auto"), db)
			manager.snapshotResolver.baseURL = "http://cpa.local:8317"
			manager.snapshotResolver.managementKey = "management-key"
			manager.snapshotResolver.expiresAt = time.Now().Add(time.Minute)
			manager.snapshotResolver.snapshots = map[string]authSnapshot{
				"auth-1": {
					Account:   test.snapshotMember,
					AccountID: test.snapshotWorkspace,
					FileName:  "alice.json",
					Provider:  "codex",
				},
			}

			events := []usage.Event{{
				Provider:              "codex",
				AuthIndex:             "auth-1",
				AuthProviderSnapshot:  "codex",
				AuthAccountIDSnapshot: test.eventWorkspace,
				AccountSnapshot:       test.eventMember,
			}}
			manager.enrichAccountSnapshots(context.Background(), RuntimeConfig{
				CPAUpstreamURL: "http://cpa.local:8317",
				ManagementKey:  "management-key",
			}, events)

			got := events[0]
			if got.AccountSnapshot != test.wantMember || got.AuthAccountIDSnapshot != test.wantWorkspace || got.AuthFileSnapshot != test.wantFile {
				t.Fatalf("enriched identity = member:%q workspace:%q file:%q, want member:%q workspace:%q file:%q", got.AccountSnapshot, got.AuthAccountIDSnapshot, got.AuthFileSnapshot, test.wantMember, test.wantWorkspace, test.wantFile)
			}
		})
	}
}

func TestManagerDoesNotEnrichCodexEventFromMismatchedSnapshotProvider(t *testing.T) {
	db := newTestStore(t)
	manager := NewManager(testConfig(t, "auto"), db)
	manager.snapshotResolver.baseURL = "http://cpa.local:8317"
	manager.snapshotResolver.managementKey = "management-key"
	manager.snapshotResolver.expiresAt = time.Now().Add(time.Minute)
	manager.snapshotResolver.snapshots = map[string]authSnapshot{
		"auth-1": {
			Account:   "alice@example.com",
			AccountID: "workspace-1",
			Provider:  "codex",
		},
	}
	events := []usage.Event{{
		Provider:             "openai",
		AuthIndex:            "auth-1",
		AuthProviderSnapshot: "openai",
	}}
	manager.enrichAccountSnapshots(context.Background(), RuntimeConfig{
		CPAUpstreamURL: "http://cpa.local:8317",
		ManagementKey:  "management-key",
	}, events)
	if events[0].AccountSnapshot != "" || events[0].AuthAccountIDSnapshot != "" || events[0].AuthProviderSnapshot != "openai" {
		t.Fatalf("mismatched Codex snapshot enriched non-Codex event: %#v", events[0])
	}
}

func TestManagerDoesNotEnrichFromInvalidCodexSnapshotEvidence(t *testing.T) {
	db := newTestStore(t)
	manager := NewManager(testConfig(t, "auto"), db)
	manager.snapshotResolver.baseURL = "http://cpa.local:8317"
	manager.snapshotResolver.managementKey = "management-key"
	manager.snapshotResolver.expiresAt = time.Now().Add(time.Minute)
	manager.snapshotResolver.snapshots = map[string]authSnapshot{
		"auth-1": {
			Account:                "alice@example.com",
			AccountID:              "workspace-1",
			AccountSnapshotInvalid: true,
			Provider:               "codex",
			FileName:               "alice.json",
		},
	}
	events := []usage.Event{{
		Provider:              "codex",
		AuthIndex:             "auth-1",
		AuthProviderSnapshot:  "codex",
		AuthAccountIDSnapshot: "workspace-1",
	}}
	manager.enrichAccountSnapshots(context.Background(), RuntimeConfig{
		CPAUpstreamURL: "http://cpa.local:8317",
		ManagementKey:  "management-key",
	}, events)
	if events[0].AccountSnapshot != "" || events[0].AuthAccountIDSnapshot != "workspace-1" || events[0].AuthFileSnapshot != "" {
		t.Fatalf("invalid Codex auth snapshot was used for enrichment: %#v", events[0])
	}
}

func TestManagerFallsBackToRESPWhenHTTPQueueUnsupported(t *testing.T) {
	upstream := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(upstream.Close)

	db := newTestStore(t)
	cfg := testConfig(t, "auto")
	manager := NewManager(cfg, db)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	manager.Start(ctx, RuntimeConfig{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  "management-key",
	})

	waitFor(t, func() bool {
		status := manager.Status()
		return status.Transport == "resp" && strings.Contains(status.LastError, "unsupported RESP prefix")
	})
}

func TestManagerOnlyPassesInsertedEventsToHandler(t *testing.T) {
	db := newTestStore(t)
	cfg := testConfig(t, "http")
	manager := NewManager(cfg, db)
	handler := &recordingUsageHandler{}
	manager.SetUsageEventHandler(handler)

	duplicateQuotaPayload := `{
		"request_id":"duplicate-quota",
		"timestamp":"2026-05-06T00:00:00Z",
		"provider":"codex",
		"model":"gpt-test",
		"endpoint":"POST /v1/chat/completions",
		"auth_file_snapshot":"codex-auth.json",
		"auth_index":"auth-1",
		"failed":true,
		"fail_status_code":429,
		"fail_body":"{\"error\":{\"type\":\"usage_limit_reached\",\"resets_in_seconds\":60}}"
	}`
	duplicateEvent, err := usage.NormalizeRaw([]byte(duplicateQuotaPayload))
	if err != nil {
		t.Fatalf("normalize duplicate payload: %v", err)
	}
	if _, err := db.InsertEvents(context.Background(), []usage.Event{duplicateEvent}); err != nil {
		t.Fatalf("seed duplicate event: %v", err)
	}

	newNormalPayload := `{
		"request_id":"new-normal",
		"timestamp":"2026-05-06T00:00:01Z",
		"provider":"codex",
		"model":"gpt-test",
		"endpoint":"POST /v1/chat/completions",
		"input_tokens":1,
		"output_tokens":2
	}`
	newEvent, err := usage.NormalizeRaw([]byte(newNormalPayload))
	if err != nil {
		t.Fatalf("normalize new payload: %v", err)
	}

	if err := manager.processItems(context.Background(), RuntimeConfig{}, []string{duplicateQuotaPayload, newNormalPayload}); err != nil {
		t.Fatalf("process items: %v", err)
	}

	if len(handler.events) != 1 {
		t.Fatalf("handler events = %#v, want only newly inserted normal event", handler.events)
	}
	if handler.events[0].EventHash != newEvent.EventHash {
		t.Fatalf("handler event hash = %q, want %q", handler.events[0].EventHash, newEvent.EventHash)
	}
	if handler.events[0].EventHash == duplicateEvent.EventHash || handler.events[0].FailStatusCode == http.StatusTooManyRequests {
		t.Fatalf("duplicate quota event was passed to handler: %#v", handler.events[0])
	}
}

func TestManagerPersistsQuotaEvidenceAfterUsageInsert(t *testing.T) {
	db := newTestStore(t)
	manager := NewManager(testConfig(t, "http"), db)
	payload := `{
		"request_id":"quota-header",
		"timestamp":"2026-05-06T00:00:00Z",
		"provider":"codex",
		"model":"gpt-test",
		"endpoint":"POST /v1/responses",
		"auth_file_snapshot":"codex.json",
		"auth_provider_snapshot":"codex",
		"auth_index":"auth-1",
		"account_snapshot":"user@example.com",
		"response_headers":{
			"X-Codex-Primary-Used-Percent":["40"],
			"X-Codex-Primary-Reset-After-Seconds":["18000"],
			"X-Codex-Primary-Window-Minutes":["300"]
		}
	}`
	if err := manager.processItems(context.Background(), RuntimeConfig{}, []string{payload}); err != nil {
		t.Fatalf("process quota event: %v", err)
	}
	query, err := quotasnapshotsvc.New(db).Query(context.Background(), quotasnapshotsvc.QueryRequest{
		Accounts: []quotasnapshotsvc.QueryAccount{{
			RowKey: "row-1", Provider: "codex", Account: quotasnapshotsvc.AccountTarget{
				AuthFileSnapshot: "codex.json", AuthProviderSnapshot: "codex", AuthIndex: "auth-1",
			},
		}},
	})
	if err != nil {
		t.Fatalf("query quota snapshots: %v", err)
	}
	if len(query.Items) != 1 || len(query.Items[0].Windows) != 1 {
		t.Fatalf("quota snapshots = %#v", query)
	}
	window := query.Items[0].Windows[0]
	if window.ProviderWindowID != "five-hour" || window.Source != "response_header" {
		t.Fatalf("quota window = %#v", window)
	}
}

func TestManagerKeepsFirstUsageInCurrentWindowWhenHeaderBoundaryDrifts(t *testing.T) {
	const (
		firstObservedAtMS  = int64(1_785_928_574_638)
		secondObservedAtMS = int64(1_785_928_787_294)
		firstCycleStartMS  = int64(1_785_928_573_000)
		firstCycleEndMS    = int64(1_788_520_573_000)
		durationMS         = int64(30 * 24 * 60 * 60 * 1000)
	)
	db := newTestStore(t)
	manager := NewManager(testConfig(t, "http"), db)
	payloads := []string{
		`{
			"request_id":"quota-first-use",
			"timestamp":"2026-08-05T11:16:14.638Z",
			"provider":"codex",
			"model":"gpt-5.6-terra",
			"endpoint":"POST /v1/responses",
			"auth_file_snapshot":"codex-free.json",
			"auth_provider_snapshot":"codex",
			"auth_index":"auth-first-use",
			"account_snapshot":"first-use@example.com",
			"input_tokens":2500,
			"output_tokens":21,
			"response_headers":{
				"X-Codex-Primary-Used-Percent":["0"],
				"X-Codex-Primary-Reset-At":["1788520573000"],
				"X-Codex-Primary-Reset-After-Seconds":["2592000"],
				"X-Codex-Primary-Window-Minutes":["43200"],
				"X-Codex-Secondary-Used-Percent":["0"],
				"X-Codex-Secondary-Reset-After-Seconds":["0"],
				"X-Codex-Secondary-Window-Minutes":["0"]
			}
		}`,
		`{
			"request_id":"quota-second-use",
			"timestamp":"2026-08-05T11:19:47.294Z",
			"provider":"codex",
			"model":"gpt-5.6-terra",
			"endpoint":"POST /v1/responses",
			"auth_file_snapshot":"codex-free.json",
			"auth_provider_snapshot":"codex",
			"auth_index":"auth-first-use",
			"account_snapshot":"first-use@example.com",
			"input_tokens":1000,
			"output_tokens":24,
			"response_headers":{
				"X-Codex-Primary-Used-Percent":["0"],
				"X-Codex-Primary-Reset-At":["1788520580000"],
				"X-Codex-Primary-Reset-After-Seconds":["2591796"],
				"X-Codex-Primary-Window-Minutes":["43200"],
				"X-Codex-Secondary-Used-Percent":["0"],
				"X-Codex-Secondary-Reset-After-Seconds":["0"],
				"X-Codex-Secondary-Window-Minutes":["0"]
			}
		}`,
	}
	if err := manager.processItems(context.Background(), RuntimeConfig{}, payloads); err != nil {
		t.Fatalf("process first-use quota events: %v", err)
	}

	account := quotasnapshotsvc.AccountTarget{
		AuthFileSnapshot: "codex-free.json", AuthProviderSnapshot: "codex", AuthIndex: "auth-first-use",
	}
	query, err := quotasnapshotsvc.New(db).Query(context.Background(), quotasnapshotsvc.QueryRequest{
		NowMS: secondObservedAtMS + 1_000,
		Accounts: []quotasnapshotsvc.QueryAccount{{
			RowKey: "row-first-use", Provider: "codex", Account: account,
		}},
	})
	if err != nil {
		t.Fatalf("query first-use quota snapshots: %v", err)
	}
	if len(query.Items) != 1 || len(query.Items[0].Windows) != 1 {
		t.Fatalf("quota snapshots = %#v", query)
	}
	window := query.Items[0].Windows[0]
	if window.ProviderWindowID != "monthly" || window.CycleStartMS == nil || *window.CycleStartMS != firstCycleStartMS {
		t.Fatalf("stabilized quota window = %#v", window)
	}

	usageResult, err := monitoringsvc.New(db).AccountWindowUsage(context.Background(), monitoringsvc.AccountWindowUsageRequest{
		Windows: []monitoringsvc.AccountWindowUsageTarget{
			{
				RequestKey: "current", RowKey: "row-first-use", ProviderWindowID: "monthly", Period: "current",
				FromMS: firstCycleStartMS, ToMS: secondObservedAtMS + 1_000,
				ModelScope:           monitoringsvc.AccountWindowModelScope{Kind: "all"},
				AccountSnapshot:      "first-use@example.com",
				AuthFileSnapshot:     account.AuthFileSnapshot,
				AuthProviderSnapshot: account.AuthProviderSnapshot,
				AuthIndex:            account.AuthIndex,
			},
			{
				RequestKey: "previous", RowKey: "row-first-use", ProviderWindowID: "monthly", Period: "previous",
				FromMS: firstCycleStartMS - durationMS, ToMS: firstCycleStartMS,
				ModelScope:           monitoringsvc.AccountWindowModelScope{Kind: "all"},
				AccountSnapshot:      "first-use@example.com",
				AuthFileSnapshot:     account.AuthFileSnapshot,
				AuthProviderSnapshot: account.AuthProviderSnapshot,
				AuthIndex:            account.AuthIndex,
			},
		},
	})
	if err != nil {
		t.Fatalf("query first-use window usage: %v", err)
	}
	if len(usageResult.Items) != 2 {
		t.Fatalf("window usage = %#v", usageResult)
	}
	current, previous := usageResult.Items[0], usageResult.Items[1]
	if !current.Matched || current.TotalRequests != 2 || current.TotalTokens != 3_545 {
		t.Fatalf("current window usage = %#v", current)
	}
	if previous.Matched || previous.TotalRequests != 0 || previous.TotalTokens != 0 {
		t.Fatalf("previous window usage = %#v", previous)
	}
	if firstCycleEndMS-firstCycleStartMS != durationMS || firstObservedAtMS < firstCycleStartMS {
		t.Fatal("invalid first-use test fixture")
	}
}

func TestManagerKeepsFirstRequestAcrossFiveHourScheduledRollover(t *testing.T) {
	for _, scenario := range []struct {
		name              string
		firstOffset       time.Duration
		latencyMS         int64
		previousRequests  int64
		actualStartOffset time.Duration
		outOfOrder        bool
	}{
		{"main_five_seconds_before_header_start", 10 * time.Second, 8_000, 1, 10 * time.Second, false},
		{"A_equal_to_header_start", 15 * time.Second, 1_000, 1, 15 * time.Second, false},
		{"B_after_header_start", 16 * time.Second, 1_000, 1, 15 * time.Second, false},
		{"C_one_second_before_header_start", 14 * time.Second, 2_000, 1, 14 * time.Second, false},
		// Start-time attribution puts this call in the old cycle. Its response
		// headers alone cannot prove which upstream cycle charged the tokens.
		{"D_started_before_old_end_completed_after_new_start", -2 * time.Second, 20_000, 2, 15 * time.Second, false},
		{"out_of_order_completion", 10 * time.Second, 20_000, 1, 10 * time.Second, true},
		{"out_of_order_started_before_old_end_stays_previous", -2 * time.Second, 25_000, 2, 12 * time.Second, true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			// Keep this fixture on one UTC date. Header boundaries come from reset_at
			// minus window_minutes; usage timestamps retain CPA's request-start time.
			base := time.Date(2026, time.October, 1, 0, 0, 0, 0, time.UTC)
			oldEnd := base.Add(5 * time.Hour)
			providerStart := oldEnd.Add(15 * time.Second)
			providerEnd := providerStart.Add(5 * time.Hour)
			firstAt := oldEnd.Add(scenario.firstOffset)
			secondAt := oldEnd.Add(20 * time.Second)
			secondLatencyMS := int64(1_000)
			firstUsed, secondUsed := int64(1), int64(2)
			if scenario.outOfOrder {
				secondAt = oldEnd.Add(12 * time.Second)
				secondLatencyMS = 6_000
				firstUsed, secondUsed = 2, 1
			}
			now := oldEnd.Add(30 * time.Second)
			ctx := context.Background()
			db := newTestStore(t)
			manager := NewManager(testConfig(t, "http"), db)
			if err := db.SaveModelPrices(ctx, map[string]store.ModelPrice{
				"gpt-5.6-terra": {Prompt: 1, Completion: 2},
			}); err != nil {
				t.Fatalf("save fixed model price: %v", err)
			}
			payload := func(id string, at, reset time.Time, input, used, latencyMS int64) string {
				return fmt.Sprintf(`{
			"request_id":%q,"timestamp":%q,"latency_ms":%d,
			"provider":"codex","model":"gpt-5.6-terra",
			"endpoint":"POST /v1/responses","source":"codex-five-hour.json",
			"auth_file_snapshot":"codex-five-hour.json",
			"auth_provider_snapshot":"codex","auth_index":"auth-five-hour",
			"account_snapshot":"five-hour@example.com",
			"tokens":{"input_tokens":%d,"output_tokens":1000,"total_tokens":%d},
			"response_headers":{
				"X-Codex-Primary-Used-Percent":["%d"],
				"X-Codex-Primary-Reset-At":["%d"],
				"X-Codex-Primary-Window-Minutes":["300"]
			}
		}`, id, at.UTC().Format(time.RFC3339Nano), latencyMS, input, input+1000, used, reset.Unix())
			}
			payloads := []string{
				payload("scheduled-old", oldEnd.Add(-10*time.Second), oldEnd, 10_000, 80, 1_000),
				payload("scheduled-first", firstAt, providerEnd, 132_000, firstUsed, scenario.latencyMS),
				payload("scheduled-second", secondAt, providerEnd, 20_000, secondUsed, secondLatencyMS),
			}
			if scenario.outOfOrder {
				// B completes at 05:00:18; A completes at 05:00:30.
				// Separate collector calls preserve completion-order delivery.
				payloads[1], payloads[2] = payloads[2], payloads[1]
			}
			// Import one completed call at a time through the normal collector path.
			for _, item := range payloads {
				if err := manager.processItems(ctx, RuntimeConfig{}, []string{item}); err != nil {
					t.Fatalf("process scheduled rollover event: %v", err)
				}
			}
			count, deadLetters, err := db.Counts(ctx)
			if err != nil || count != 3 || deadLetters != 0 {
				t.Fatalf("persisted=%d dead_letters=%d err=%v, want 3/0/nil", count, deadLetters, err)
			}
			events, err := db.RecentEvents(ctx, 10)
			if err != nil || len(events) != 3 {
				t.Fatalf("read persisted events: len=%d err=%v", len(events), err)
			}
			wantTimes := map[string]int64{
				"scheduled-old":   oldEnd.Add(-10 * time.Second).UnixMilli(),
				"scheduled-first": firstAt.UnixMilli(), "scheduled-second": secondAt.UnixMilli(),
			}
			for _, event := range events {
				want, ok := wantTimes[event.RequestID]
				if !ok || event.TimestampMS != want || event.AuthFileSnapshot != "codex-five-hour.json" ||
					event.AuthProviderSnapshot != "codex" || event.AuthIndex != "auth-five-hour" ||
					event.AccountSnapshot != "five-hour@example.com" || event.Model != "gpt-5.6-terra" ||
					event.Provider != "codex" || event.ResponseMetadata == nil || event.ResponseMetadata.Quota == nil {
					t.Fatalf("persisted event lost timestamp, identity, model or quota evidence: %#v", event)
				}
				delete(wantTimes, event.RequestID)
				if event.RequestID == "scheduled-first" {
					if event.LatencyMS == nil || *event.LatencyMS != scenario.latencyMS {
						t.Fatalf("first request latency = %v", event.LatencyMS)
					}
					t.Logf("first_request.completed_at_ms=%d", event.TimestampMS+*event.LatencyMS)
				}
			}
			account := quotasnapshotsvc.AccountTarget{
				AccountSnapshot: "five-hour@example.com", AuthFileSnapshot: "codex-five-hour.json",
				AuthProviderSnapshot: "codex", AuthIndex: "auth-five-hour",
			}
			query, err := quotasnapshotsvc.New(db).Query(ctx, quotasnapshotsvc.QueryRequest{
				NowMS: now.UnixMilli(), Accounts: []quotasnapshotsvc.QueryAccount{{
					RowKey: "row-five-hour", Provider: "codex", Account: account,
				}},
			})
			if err != nil || len(query.Items) != 1 || len(query.Items[0].Windows) != 1 {
				t.Fatalf("quota query=%#v err=%v", query, err)
			}
			window := query.Items[0].Windows[0]
			current, previous := window.CurrentCycle, window.PreviousCycle
			if window.ProviderWindowID != "five-hour" || window.ModelScopeKind != "family" || window.ModelScopeKey != "codex_main" || window.Stale ||
				current == nil || previous == nil || previous.ActualEndMS == nil ||
				current.ScheduledStartMS == nil || current.ScheduledEndMS == nil {
				t.Fatalf("missing queryable five-hour lifecycle: %#v", window)
			}
			t.Logf("old_cycle.actual_start_ms=%d old_cycle.actual_end_ms=%d end_reason=%s",
				previous.ActualStartMS, *previous.ActualEndMS, previous.EndReason)
			t.Logf("current_cycle.actual_start_ms=%d current_cycle.scheduled_start_ms=%d current_cycle.scheduled_end_ms=%d",
				current.ActualStartMS, *current.ScheduledStartMS, *current.ScheduledEndMS)
			t.Logf("first_request.timestamp_ms=%d second_request.timestamp_ms=%d", firstAt.UnixMilli(), secondAt.UnixMilli())
			if previous.ActualStartMS != base.UnixMilli() || *previous.ActualEndMS != oldEnd.UnixMilli() ||
				previous.EndReason != "scheduled" || *current.ScheduledStartMS != providerStart.UnixMilli() ||
				*current.ScheduledEndMS != providerEnd.UnixMilli() {
				t.Fatalf("unexpected provider timing or scheduled rollover: previous=%#v current=%#v", previous, current)
			}
			if current.ActualStartMS != oldEnd.Add(scenario.actualStartOffset).UnixMilli() {
				t.Errorf("actual_start_ms=%d, want %d after both requests", current.ActualStartMS, oldEnd.Add(scenario.actualStartOffset).UnixMilli())
			}
			monitoring := monitoringsvc.New(db)
			history, err := monitoring.AccountHistory(ctx, monitoringsvc.AccountHistoryRequest{
				CatchUp: true, Accounts: []monitoringsvc.AccountHistoryTarget{{
					RowKey: "row-five-hour", AccountSnapshot: account.AccountSnapshot,
					AuthFileSnapshot: account.AuthFileSnapshot, AuthProviderSnapshot: account.AuthProviderSnapshot,
					AuthIndex: account.AuthIndex,
				}},
			})
			if err != nil || len(history.Items) != 1 || !history.Items[0].Matched || history.Items[0].TotalRequests != 3 {
				t.Fatalf("account history=%#v err=%v", history, err)
			}
			snapshots, err := db.QuotaSnapshots.ListCandidates(ctx, history.Items[0].AccountKey, "codex", 10)
			wantCandidates := 3
			if scenario.outOfOrder {
				// ListCandidates excludes historical observations; the three
				// persisted usage events were checked independently above.
				wantCandidates = 2
			}
			if err != nil || len(snapshots) != wantCandidates {
				t.Fatalf("quota evidence candidates: count=%d err=%v, want %d", len(snapshots), err, wantCandidates)
			}
			for _, snapshot := range snapshots {
				wantCycleID := current.ID
				if snapshot.SourceObservationID == "scheduled-old" {
					wantCycleID = previous.ID
				}
				if snapshot.CycleID != wantCycleID {
					t.Fatalf("Header evidence assigned to wrong cycle: %#v, want cycle %d", snapshot, wantCycleID)
				}
				t.Logf("accepted_header.request=%s cycle_id=%d", snapshot.SourceObservationID, snapshot.CycleID)
			}
			target := func(key, period string, fromMS, toMS int64) monitoringsvc.AccountWindowUsageTarget {
				return monitoringsvc.AccountWindowUsageTarget{
					RequestKey: key, RowKey: "row-five-hour", ProviderWindowID: window.ProviderWindowID,
					Period: period, FromMS: fromMS, ToMS: toMS,
					ModelScope: monitoringsvc.AccountWindowModelScope{
						Kind: window.ModelScopeKind, Key: window.ModelScopeKey, Models: window.ModelIDs, Complete: true,
					},
					AccountSnapshot: account.AccountSnapshot, AuthFileSnapshot: account.AuthFileSnapshot,
					AuthProviderSnapshot: account.AuthProviderSnapshot, AuthIndex: account.AuthIndex,
				}
			}
			result, err := monitoring.AccountWindowUsage(ctx, monitoringsvc.AccountWindowUsageRequest{
				Windows: []monitoringsvc.AccountWindowUsageTarget{
					target("previous", "previous", previous.ActualStartMS, *previous.ActualEndMS),
					target("current", "current", current.ActualStartMS, now.UnixMilli()),
					target("all", "current", base.UnixMilli(), now.UnixMilli()),
				},
			})
			if err != nil || len(result.Items) != 3 {
				t.Fatalf("window usage=%#v err=%v", result, err)
			}
			oldUsage, currentUsage, allUsage := result.Items[0], result.Items[1], result.Items[2]
			for _, item := range result.Items {
				if item.ScopeMatchStatus != "complete" || item.UnmatchedRequests != 0 {
					t.Fatalf("incomplete model scope match: %#v", item)
				}
			}
			for _, event := range events {
				inPrevious := event.TimestampMS >= previous.ActualStartMS && event.TimestampMS < *previous.ActualEndMS
				inCurrent := event.TimestampMS >= current.ActualStartMS && event.TimestampMS < now.UnixMilli()
				t.Logf("request=%s timestamp_ms=%d in_previous=%t in_current=%t", event.RequestID, event.TimestampMS, inPrevious, inCurrent)
				if inPrevious && inCurrent {
					t.Errorf("request %s belongs to both query intervals", event.RequestID)
				}
			}
			t.Logf("previous_window.total_requests=%d current_window.total_requests=%d account_total_requests=%d",
				oldUsage.TotalRequests, currentUsage.TotalRequests, history.Items[0].TotalRequests)
			t.Logf("costs: previous=%.6f current=%.6f all=%.6f gap=%.6f; tokens: previous=%d current=%d all=%d",
				oldUsage.TotalCost, currentUsage.TotalCost, allUsage.TotalCost,
				allUsage.TotalCost-oldUsage.TotalCost-currentUsage.TotalCost,
				oldUsage.TotalTokens, currentUsage.TotalTokens, allUsage.TotalTokens)
			if !allUsage.Matched || allUsage.TotalRequests != 3 || allUsage.TotalTokens != 165_000 ||
				math.Abs(allUsage.TotalCost-0.168) > 1e-9 || history.Items[0].TotalCost == nil ||
				math.Abs(*history.Items[0].TotalCost-allUsage.TotalCost) > 1e-9 {
				t.Fatalf("account identity or price calculation mismatch: all=%#v history=%#v", allUsage, history.Items[0])
			}
			wantPreviousTokens, wantCurrentTokens := int64(11_000), int64(154_000)
			wantPreviousCost, wantCurrentCost := 0.012, 0.156
			if scenario.previousRequests == 2 {
				wantPreviousTokens, wantCurrentTokens = 144_000, 21_000
				wantPreviousCost, wantCurrentCost = 0.146, 0.022
			}
			if !oldUsage.Matched || oldUsage.TotalRequests != scenario.previousRequests || oldUsage.TotalTokens != wantPreviousTokens ||
				math.Abs(oldUsage.TotalCost-wantPreviousCost) > 1e-9 {
				t.Errorf("previous window = %#v, want %d requests", oldUsage, scenario.previousRequests)
			}
			if !currentUsage.Matched || currentUsage.TotalRequests != 3-scenario.previousRequests || currentUsage.TotalTokens != wantCurrentTokens ||
				math.Abs(currentUsage.TotalCost-wantCurrentCost) > 1e-9 {
				t.Errorf("current window = %#v, want %d requests, %d tokens and $%.3f", currentUsage, 3-scenario.previousRequests, wantCurrentTokens, wantCurrentCost)
			}
			if oldUsage.TotalRequests+currentUsage.TotalRequests != allUsage.TotalRequests {
				t.Errorf("cycle partition lost or duplicated requests: previous=%d current=%d all=%d",
					oldUsage.TotalRequests, currentUsage.TotalRequests, allUsage.TotalRequests)
			}
		})
	}
}

func TestManagerAssignsFirstEarlyResetRequestToNewWindow(t *testing.T) {
	const (
		oldRequestAtMS   = int64(1_785_900_000_000)
		firstRequestAtMS = int64(1_785_928_574_638)
		providerStartMS  = int64(1_785_928_600_000)
		durationMS       = int64(7 * 24 * 60 * 60 * 1000)
	)
	db := newTestStore(t)
	manager := NewManager(testConfig(t, "http"), db)
	oldResetAtMS := oldRequestAtMS + durationMS
	providerResetAtMS := providerStartMS + durationMS
	payloads := []string{
		fmt.Sprintf(`{
			"request_id":"quota-before-early-reset",
			"timestamp":"%s",
			"provider":"codex",
			"model":"gpt-5.6-terra",
			"endpoint":"POST /v1/responses",
			"auth_file_snapshot":"codex-early-reset.json",
			"auth_provider_snapshot":"codex",
			"auth_index":"auth-early-reset",
			"account_snapshot":"early-reset@example.com",
			"input_tokens":100,
			"output_tokens":10,
			"response_headers":{
				"X-Codex-Primary-Used-Percent":["4"],
				"X-Codex-Primary-Reset-At":["%d"],
				"X-Codex-Primary-Window-Minutes":["10080"]
			}
		}`, time.UnixMilli(oldRequestAtMS).UTC().Format(time.RFC3339Nano), oldResetAtMS),
		fmt.Sprintf(`{
			"request_id":"quota-first-early-reset-use",
			"timestamp":"%s",
			"provider":"codex",
			"model":"gpt-5.6-terra",
			"endpoint":"POST /v1/responses",
			"auth_file_snapshot":"codex-early-reset.json",
			"auth_provider_snapshot":"codex",
			"auth_index":"auth-early-reset",
			"account_snapshot":"early-reset@example.com",
			"input_tokens":2500,
			"output_tokens":21,
			"response_headers":{
				"X-Codex-Primary-Used-Percent":["0"],
				"X-Codex-Primary-Reset-At":["%d"],
				"X-Codex-Primary-Window-Minutes":["10080"]
			}
		}`, time.UnixMilli(firstRequestAtMS).UTC().Format(time.RFC3339Nano), providerResetAtMS),
	}
	if err := manager.processItems(context.Background(), RuntimeConfig{}, payloads); err != nil {
		t.Fatalf("process early-reset quota events: %v", err)
	}

	account := quotasnapshotsvc.AccountTarget{
		AuthFileSnapshot: "codex-early-reset.json", AuthProviderSnapshot: "codex", AuthIndex: "auth-early-reset",
	}
	query, err := quotasnapshotsvc.New(db).Query(context.Background(), quotasnapshotsvc.QueryRequest{
		NowMS: firstRequestAtMS + 1_000,
		Accounts: []quotasnapshotsvc.QueryAccount{{
			RowKey: "row-early-reset", Provider: "codex", Account: account,
		}},
	})
	if err != nil {
		t.Fatalf("query early-reset quota snapshots: %v", err)
	}
	if len(query.Items) != 1 || len(query.Items[0].Windows) != 1 {
		t.Fatalf("early-reset quota snapshots = %#v", query)
	}
	window := query.Items[0].Windows[0]
	if window.CurrentCycle == nil || window.CurrentCycle.ActualStartMS != firstRequestAtMS ||
		window.PreviousCycle == nil || window.PreviousCycle.ActualEndMS == nil ||
		*window.PreviousCycle.ActualEndMS != firstRequestAtMS {
		t.Fatalf("early-reset lifecycle = %#v", window)
	}

	usageResult, err := monitoringsvc.New(db).AccountWindowUsage(context.Background(), monitoringsvc.AccountWindowUsageRequest{
		Windows: []monitoringsvc.AccountWindowUsageTarget{
			{
				RequestKey: "current", RowKey: "row-early-reset", ProviderWindowID: "weekly", Period: "current",
				FromMS: firstRequestAtMS, ToMS: firstRequestAtMS + 1_000,
				ModelScope:           monitoringsvc.AccountWindowModelScope{Kind: "all"},
				AccountSnapshot:      "early-reset@example.com",
				AuthFileSnapshot:     account.AuthFileSnapshot,
				AuthProviderSnapshot: account.AuthProviderSnapshot,
				AuthIndex:            account.AuthIndex,
			},
			{
				RequestKey: "previous", RowKey: "row-early-reset", ProviderWindowID: "weekly", Period: "previous",
				FromMS: oldRequestAtMS - 1_000, ToMS: firstRequestAtMS,
				ModelScope:           monitoringsvc.AccountWindowModelScope{Kind: "all"},
				AccountSnapshot:      "early-reset@example.com",
				AuthFileSnapshot:     account.AuthFileSnapshot,
				AuthProviderSnapshot: account.AuthProviderSnapshot,
				AuthIndex:            account.AuthIndex,
			},
		},
	})
	if err != nil {
		t.Fatalf("query early-reset window usage: %v", err)
	}
	if len(usageResult.Items) != 2 {
		t.Fatalf("early-reset window usage = %#v", usageResult)
	}
	current, previous := usageResult.Items[0], usageResult.Items[1]
	if !current.Matched || current.TotalRequests != 1 || current.TotalTokens != 2_521 {
		t.Fatalf("current early-reset usage = %#v", current)
	}
	if !previous.Matched || previous.TotalRequests != 1 || previous.TotalTokens != 110 {
		t.Fatalf("previous early-reset usage = %#v", previous)
	}
}

func TestManagerSkipsUsageControlPayloadsAndRefreshesSnapshots(t *testing.T) {
	db := newTestStore(t)
	cfg := testConfig(t, "subscribe")
	manager := NewManager(cfg, db)
	manager.snapshotResolver.baseURL = "http://cpa.local:8317"
	manager.snapshotResolver.managementKey = "management-key"
	manager.snapshotResolver.expiresAt = time.Now().Add(time.Minute)
	manager.snapshotResolver.snapshots = map[string]authSnapshot{
		"auth-1": {Account: "alice@example.com"},
	}

	err := manager.processItems(context.Background(), RuntimeConfig{}, []string{
		`{"support_refresh":true}`,
		`{"refresh":true}`,
		`{"timestamp":"2026-05-06T00:00:00Z","model":"gpt-test","endpoint":"POST /v1/chat/completions","input_tokens":1,"output_tokens":2}`,
	})
	if err != nil {
		t.Fatalf("process items: %v", err)
	}

	events, deadLetters, err := db.Counts(context.Background())
	if err != nil {
		t.Fatalf("counts: %v", err)
	}
	if events != 1 || deadLetters != 0 {
		t.Fatalf("counts events=%d deadLetters=%d, want 1/0", events, deadLetters)
	}
	if manager.snapshotResolver.baseURL != "" ||
		manager.snapshotResolver.managementKey != "" ||
		!manager.snapshotResolver.expiresAt.IsZero() ||
		manager.snapshotResolver.snapshots != nil ||
		manager.snapshotResolver.ambiguous != nil {
		t.Fatalf("snapshot cache was not cleared: %#v", manager.snapshotResolver)
	}
}

func TestManagerRetainsHTTPBatchAcrossSQLiteBusyAndReobserves(t *testing.T) {
	cfg := testConfig(t, "http")
	db, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer db.Close()

	// An independent SQLite connection holds a real write lock. Keep it
	// until the collector has observed a BUSY error, beyond busy_timeout.
	lockDB, err := sql.Open("sqlite", cfg.DBPath)
	if err != nil {
		t.Fatalf("open competing writer: %v", err)
	}
	defer lockDB.Close()
	lockConn, err := lockDB.Conn(context.Background())
	if err != nil {
		t.Fatalf("get competing connection: %v", err)
	}
	defer lockConn.Close()
	if _, err := lockConn.ExecContext(context.Background(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatalf("hold competing write lock: %v", err)
	}
	locked := true
	release := func() {
		if locked {
			if _, err := lockConn.ExecContext(context.Background(), "ROLLBACK"); err != nil {
				t.Errorf("release competing write lock: %v", err)
			}
			locked = false
		}
	}
	defer release()

	var pops atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0/management/usage-queue" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if pops.Add(1) == 1 {
			_, _ = w.Write([]byte(`[{"timestamp":"2026-05-06T00:00:00Z","model":"ucr-busy","endpoint":"POST /v1/chat/completions","input_tokens":10,"output_tokens":5}]`))
			return
		}
		// Destructive POP: the first receipt is not replayed by the server.
		_, _ = w.Write([]byte(`[]`))
	}))
	defer upstream.Close()

	manager := NewManager(cfg, db)
	type observation struct {
		event ObservationEvent
		pops  int64
	}
	observations := make(chan observation, 1)
	var disconnects atomic.Int64
	manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
		select {
		case observations <- observation{event: ev, pops: pops.Load()}:
		default:
		}
		return nil
	}, func(context.Context, uint64, string) {
		disconnects.Add(1)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer func() {
		cancel()
		release()
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer stopCancel()
		if err := manager.StopAndWait(stopCtx); err != nil {
			t.Errorf("stop collector: %v", err)
		}
	}()
	manager.Start(ctx, RuntimeConfig{
		CPAUpstreamURL:          upstream.URL,
		ManagementKey:           "management-key",
		CollectorMode:           "http",
		RetentionBudgetMS:       MaxRetainedQueueOutageMS,
		RetentionBudgetVerified: true,
	})

	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for manager.Status().PersistBusyRetries == 0 {
		select {
		case <-deadline.C:
			t.Fatal("collector did not observe SQLite write contention")
		case <-ticker.C:
		}
	}
	if n := pops.Load(); n != 1 {
		t.Fatalf("POP count while original batch is uncommitted = %d, want 1", n)
	}

	select {
	case observed := <-observations:
		t.Fatalf("coverage observed before receipt was committed: %+v", observed)
	default:
	}

	release()
	deadline2 := time.NewTimer(10 * time.Second)
	defer deadline2.Stop()
	for manager.Status().TotalInserted != 1 || manager.Status().PendingItems != 0 {
		select {
		case <-deadline2.C:
			t.Fatalf("original batch did not recover: %+v", manager.Status())
		case <-ticker.C:
		}
	}
	events, deadLetters, err := db.Counts(context.Background())
	if err != nil || events != 1 || deadLetters != 0 {
		t.Fatalf("counts events=%d deadLetters=%d err=%v, want 1/0", events, deadLetters, err)
	}
	if manager.Status().LastPersistError != "" {
		t.Fatal("persistence error did not clear after recovery")
	}
	select {
	case observed := <-observations:
		if observed.pops < 2 || !observed.event.InitialRunObserve || observed.event.ForceGapAdvance {
			t.Fatalf("first observation must come from a fresh drain within the verified budget: %+v", observed)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("collector did not establish fresh coverage after recovery")
	}
	if got := disconnects.Load(); got != 0 {
		t.Fatalf("temporary local contention invented an unreplayed gap: %d", got)
	}
	rows, err := db.RecentEvents(context.Background(), 10)
	if err != nil || len(rows) != 1 || rows[0].Model != "ucr-busy" {
		t.Fatalf("unexpected recovered events: %#v, err=%v", rows, err)
	}
}

func holdUsageWriter(t *testing.T, path string) func() {
	t.Helper()
	lockDB, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open competing writer: %v", err)
	}
	t.Cleanup(func() { _ = lockDB.Close() })
	conn, err := lockDB.Conn(context.Background())
	if err != nil {
		t.Fatalf("get competing writer: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := conn.ExecContext(context.Background(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatalf("hold competing writer: %v", err)
	}
	released := false
	release := func() {
		if !released {
			released = true
			if _, err := conn.ExecContext(context.Background(), "ROLLBACK"); err != nil {
				t.Errorf("release competing writer: %v", err)
			}
		}
	}
	t.Cleanup(release)
	return release
}

func waitPendingUsage(t *testing.T, manager *Manager, condition func(Status) bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if condition(manager.Status()) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("pending usage condition timed out: %+v", manager.Status())
}

func TestManagerResumesPendingUsageBeforeRebindPOP(t *testing.T) {
	cfg := testConfig(t, "http")
	db, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	release := holdUsageWriter(t, cfg.DBPath)

	var oldPops, newPops atomic.Int64
	oldSource := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0/management/usage-queue" {
			http.NotFound(w, r)
			return
		}
		if oldPops.Add(1) == 1 {
			_, _ = w.Write([]byte(`[{"timestamp":"2026-05-06T00:00:00Z","model":"old-source","input_tokens":10},"not-json"]`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer oldSource.Close()
	newSource := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0/management/usage-queue" {
			http.NotFound(w, r)
			return
		}
		newPops.Add(1)
		_, _ = w.Write([]byte(`[]`))
	}))
	defer newSource.Close()
	manager := NewManager(cfg, db)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer func() {
		cancel()
		release()
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer stopCancel()
		if err := manager.StopAndWait(stopCtx); err != nil && manager.Status().PendingItems == 0 {
			t.Errorf("stop: %v", err)
		}
	}()
	manager.Start(ctx, RuntimeConfig{CPAUpstreamURL: oldSource.URL, ManagementKey: "old", CollectorMode: "http"})
	waitPendingUsage(t, manager, func(s Status) bool { return s.PendingItems == 2 && s.PersistBusyRetries > 0 })
	// StopAndWait must not claim safe maintenance quiescence for an
	// unresolved Manager-owned receipt even after the old run has exited.
	stopCtx, stopCancel := context.WithTimeout(context.Background(), 10*time.Second)
	stopErr := manager.StopAndWait(stopCtx)
	stopCancel()
	if stopErr == nil || manager.Status().PendingItems != 2 {
		t.Fatalf("stop falsely reported quiescence: %v, %+v", stopErr, manager.Status())
	}
	manager.Start(ctx, RuntimeConfig{CPAUpstreamURL: newSource.URL, ManagementKey: "new", CollectorMode: "http"})
	time.Sleep(100 * time.Millisecond)
	if got := newPops.Load(); got != 0 {
		t.Fatalf("new source consumed with outstanding old receipt: %d", got)
	}
	if got := oldPops.Load(); got != 1 {
		t.Fatalf("old source POP count=%d, want 1", got)
	}
	release()
	waitPendingUsage(t, manager, func(s Status) bool {
		return s.PendingItems == 0 && s.TotalInserted == 1 && s.DeadLetters == 1 && newPops.Load() > 0
	})
	events, deadLetters, err := db.Counts(context.Background())
	if err != nil || events != 1 || deadLetters != 1 {
		t.Fatalf("counts=%d/%d err=%v, want 1/1", events, deadLetters, err)
	}
	rows, err := db.RecentEvents(context.Background(), 10)
	if err != nil || len(rows) != 1 || rows[0].Model != "old-source" {
		t.Fatalf("receipt source changed: %#v, %v", rows, err)
	}
}

func TestManagerRetainsDeadLetterDuringSQLiteBusy(t *testing.T) {
	cfg := testConfig(t, "http")
	db, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	release := holdUsageWriter(t, cfg.DBPath)
	manager := NewManager(cfg, db)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	done := make(chan struct{})
	var processErr error
	go func() {
		defer close(done)
		processErr = manager.processItems(ctx, RuntimeConfig{}, []string{"not-json"})
	}()
	defer func() {
		cancel()
		release()
		<-done
	}()
	waitPendingUsage(t, manager, func(s Status) bool { return s.PendingItems == 1 && s.PersistBusyRetries > 0 })
	if got := manager.Status().DeadLetters; got != 0 {
		t.Fatalf("dead letter counted before durable insert: %d", got)
	}
	release()
	select {
	case <-done:
		if processErr != nil {
			t.Fatal(processErr)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	events, deadLetters, err := db.Counts(context.Background())
	if err != nil || events != 0 || deadLetters != 1 || manager.Status().DeadLetters != 1 || manager.Status().PendingItems != 0 {
		t.Fatalf("counts=%d/%d status=%+v err=%v", events, deadLetters, manager.Status(), err)
	}
}

type uncertainDeadLetterWriter struct {
	deadletterrepo.Repository
	calls atomic.Int64
}

func (w *uncertainDeadLetterWriter) Insert(context.Context, string, string) error {
	w.calls.Add(1)
	return deadletterrepo.ErrCommitUncertain
}

func TestManagerDoesNotReplayUncertainDeadLetterCommit(t *testing.T) {
	db := newTestStore(t)
	writer := &uncertainDeadLetterWriter{Repository: db.DeadLetters}
	db.DeadLetters = writer
	manager := NewManager(testConfig(t, "http"), db)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = manager.processItems(ctx, RuntimeConfig{}, []string{"not-json"})
	}()
	defer func() {
		cancel()
		<-done
	}()
	waitPendingUsage(t, manager, func(s Status) bool { return s.PendingItems == 1 && s.PersistenceBlocked })
	cancel()
	<-done
	if manager.Status().DeadLetters != 0 || writer.calls.Load() != 1 {
		t.Fatalf("ambiguous commit falsely counted or retried: %+v", manager.Status())
	}

	replayCtx, replayCancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer replayCancel()
	if err := manager.resumePendingUsage(replayCtx); err == nil {
		t.Fatal("ambiguous commit released without reconciliation")
	}
	if writer.calls.Load() != 1 || manager.Status().PendingItems != 1 {
		t.Fatalf("ambiguous receipt was replayed or released: %+v", manager.Status())
	}
}

func TestPersistenceStallUsesVerifiedBudgetAndSource(t *testing.T) {
	manager := NewManager(testConfig(t, "http"), newTestStore(t))
	ctx := context.Background()
	var clock atomic.Int64
	clock.Store(10_000)
	manager.SetNowFunc(clock.Load)
	cfg := RuntimeConfig{
		RetentionBudgetMS:       1_000,
		RetentionBudgetVerified: true,
	}
	obs := &pollRunObservationState{}
	manager.markPersistenceStall(ctx, 0, cfg, obs, 9_500)
	if !obs.hadPollError || obs.unreplayedLoss || manager.Status().SourceContinuityRisk {
		t.Fatalf("within verified budget falsely marked loss: %+v", obs)
	}
	clock.Store(11_000)
	manager.markPersistenceStall(ctx, 0, cfg, obs, 9_500)
	if !obs.unreplayedLoss || !manager.Status().SourceContinuityRisk {
		t.Fatalf("over-budget stall did not latch risk: %+v", obs)
	}

	unknown := &pollRunObservationState{}
	manager.markPersistenceStall(ctx, 0, RuntimeConfig{}, unknown, 10_999)
	if !unknown.unreplayedLoss {
		t.Fatal("unverified retention was treated as proven continuity")
	}
	manager.mu.Lock()
	manager.recoveredReceipt = receiptRecovery{sourceID: "old-source", transport: "http", receivedAtMS: 9_500}
	manager.mu.Unlock()
	old := manager.recoveredPollObservation(ctx, 0, cfg, "old-source")
	other := manager.recoveredPollObservation(ctx, 0, cfg, "replacement-source")
	if !old.hadPollError || !old.unreplayedLoss || other.hadPollError || other.unreplayedLoss {
		t.Fatalf("source-specific recovery wrong: old=%+v other=%+v", old, other)
	}
}

func newTestStore(t *testing.T) *store.Store {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Close()
	})
	return db
}

func testConfig(t *testing.T, mode string) config.Config {
	t.Helper()
	return config.Config{
		DBPath:        filepath.Join(t.TempDir(), "usage.sqlite"),
		CollectorMode: mode,
		Queue:         "usage",
		PopSide:       "right",
		BatchSize:     10,
		PollInterval:  10 * time.Millisecond,
	}
}

func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition was not met before deadline")
}

// scriptedCPA is a CPA stand-in on one TCP address that answers both protocols the
// Collector speaks: a RESP command gets respReply as an error frame, an HTTP
// request gets an empty usage queue. Which one a run settled on is therefore
// visible from the outside, which is what tells a fallback apart from a stop.
type scriptedCPA struct {
	listener  net.Listener
	respReply string
	// okKey is the one management credential this CPA accepts. When it is empty
	// every credential gets respReply.
	okKey string
	// authGate delays the reply of the nth connection index, so a test can land a
	// refusal after the run that sent it was superseded.
	authGate chan struct{}
	gateConn int
	accepted atomic.Int32
}

func newScriptedCPA(t *testing.T, respReply string) *scriptedCPA {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &scriptedCPA{listener: listener, respReply: respReply, gateConn: -1}
	t.Cleanup(func() { _ = listener.Close() })
	go s.serve()
	return s
}

func (s *scriptedCPA) URL() string { return "http://" + s.listener.Addr().String() }

// gate delays the reply of the connection with the given zero-based index.
func (s *scriptedCPA) gate(index int) chan struct{} {
	s.gateConn = index
	s.authGate = make(chan struct{})
	return s.authGate
}

func (s *scriptedCPA) serve() {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		index := int(s.accepted.Add(1)) - 1
		go s.handle(conn, index)
	}
}

func (s *scriptedCPA) handle(conn net.Conn, index int) {
	defer conn.Close()
	reader := bufio.NewReader(conn)
	for {
		first, err := reader.Peek(1)
		if err != nil {
			return
		}
		if first[0] != '*' {
			if err := s.answerHTTP(reader, conn); err != nil {
				return
			}
			continue
		}
		command, err := readRESPCommand(reader)
		if err != nil {
			return
		}
		fields := strings.Fields(command)
		if len(fields) > 0 && strings.EqualFold(fields[0], "AUTH") {
			if index == s.gateConn && s.authGate != nil {
				<-s.authGate
			}
			if s.okKey != "" && len(fields) == 2 && fields[1] == s.okKey {
				_, _ = io.WriteString(conn, "+OK\r\n")
				continue
			}
			_, _ = io.WriteString(conn, "-"+s.respReply+"\r\n")
			continue
		}
		// An authenticated command answers with an empty pop result.
		_, _ = io.WriteString(conn, "*0\r\n")
	}
}

// answerHTTP serves one HTTP request with an empty usage queue and reports whether
// the connection is still usable.
func (s *scriptedCPA) answerHTTP(reader *bufio.Reader, conn net.Conn) error {
	requestLine, err := reader.ReadString('\n')
	if err != nil {
		return err
	}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return err
		}
		if strings.TrimSpace(line) == "" {
			break
		}
	}
	if !strings.Contains(requestLine, "/v0/management/usage-queue") {
		_, err = io.WriteString(conn, "HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\n\r\n")
		return err
	}
	body := "[]"
	_, err = io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: "+strconv.Itoa(len(body))+"\r\n\r\n"+body)
	return err
}

// readRESPCommand consumes one RESP array command and returns it joined by spaces.
func readRESPCommand(reader *bufio.Reader) (string, error) {
	header, err := reader.ReadString('\n')
	if err != nil {
		return "", err
	}
	header = strings.TrimSpace(header)
	if header == "" || header[0] != '*' {
		return "", fmt.Errorf("unexpected RESP header %q", header)
	}
	count, err := strconv.Atoi(header[1:])
	if err != nil {
		return "", err
	}
	args := make([]string, 0, count)
	for i := 0; i < count; i++ {
		lengthLine, err := reader.ReadString('\n')
		if err != nil {
			return "", err
		}
		lengthLine = strings.TrimSpace(lengthLine)
		if lengthLine == "" || lengthLine[0] != '$' {
			return "", fmt.Errorf("unexpected RESP bulk header %q", lengthLine)
		}
		length, err := strconv.Atoi(lengthLine[1:])
		if err != nil {
			return "", err
		}
		buffer := make([]byte, length+2)
		if _, err := io.ReadFull(reader, buffer); err != nil {
			return "", err
		}
		args = append(args, string(buffer[:length]))
	}
	return strings.Join(args, " "), nil
}

// TestManagerFallsBackToHTTPWhenCPAReportsHomeMode pins CPA's home-mode reply as
// something other than a refused credential. CPA answers every RESP connection
// with it before any command, so auto mode must keep falling back to the HTTP
// queue: a refused-credential stop here would end collection on a CPA that has
// simply disabled the RESP output, and report a key rejection that never happened.
func TestManagerFallsBackToHTTPWhenCPAReportsHomeMode(t *testing.T) {
	upstream := newScriptedCPA(t, "ERR redis usage output disabled in home mode")
	db := newTestStore(t)
	manager := NewManager(testConfig(t, "auto"), db)
	var rejections atomic.Int32
	manager.SetAuthRejectionHandler(func() { rejections.Add(1) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	manager.Start(ctx, RuntimeConfig{CPAUpstreamURL: upstream.URL(), ManagementKey: "management-key"})
	waitFor(t, func() bool {
		status := manager.Status()
		return status.Transport == "http" && status.Collector == "running"
	})
	if rejections.Load() != 0 {
		t.Fatalf("a home-mode reply was reported as a refused credential %d times", rejections.Load())
	}
	if status := manager.Status(); strings.Contains(status.LastError, "rejected") {
		t.Fatalf("last error = %q", status.LastError)
	}
}

// TestManagerStopsOnEachCPAAuthReply proves the stop is driven by the exact
// messages CPA writes when it refuses a management credential, and by nothing
// else. Each of these is terminal: retrying is one more failed authentication
// against a CPA that bans the address after a handful of them.
func TestManagerStopsOnEachCPAAuthReply(t *testing.T) {
	for _, message := range []string{
		"NOAUTH Authentication required.",
		"ERR invalid management key",
		"ERR missing management key",
		"ERR remote management key not set",
		"ERR remote management disabled",
		"ERR IP banned due to too many failed attempts. Try again in 29m59s",
	} {
		t.Run(message, func(t *testing.T) {
			upstream := newScriptedCPA(t, message)
			manager := NewManager(testConfig(t, "resp"), newTestStore(t))
			var rejections atomic.Int32
			manager.SetAuthRejectionHandler(func() { rejections.Add(1) })
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			manager.Start(ctx, RuntimeConfig{CPAUpstreamURL: upstream.URL(), ManagementKey: "management-key"})
			waitFor(t, func() bool { return rejections.Load() == 1 })
			waitFor(t, func() bool { return manager.Status().Collector == "stopped" })
			if attempts := upstream.accepted.Load(); attempts > 2 {
				t.Fatalf("a refused credential was retried %d times", attempts)
			}
		})
	}
}

// TestManagerKeepsRetryingOtherRESPFrames is the other half of the rule, and the
// legacy Collector's own behaviour: an error frame that is not about the
// credential stays retryable. CPA's home-mode greeting is the frame that used to
// stop collection for good.
func TestManagerKeepsRetryingOtherRESPFrames(t *testing.T) {
	upstream := newScriptedCPA(t, "ERR redis usage output disabled in home mode")
	manager := NewManager(testConfig(t, "resp"), newTestStore(t))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	manager.Start(ctx, RuntimeConfig{CPAUpstreamURL: upstream.URL(), ManagementKey: "management-key"})
	waitFor(t, func() bool {
		return strings.Contains(manager.Status().LastError, "redis usage output disabled in home mode")
	})
	waitFor(t, func() bool { return upstream.accepted.Load() >= 2 })
	if status := manager.Status(); status.Collector != "error" {
		t.Fatalf("collector = %q, want a retrying error state", status.Collector)
	}
}

// TestRefuseAuthKeepsLastError and its run scoping: a stop is not evidence that an
// earlier failure never happened, and a report belongs to the run that met the
// refusal.
func TestRefuseAuthKeepsLastError(t *testing.T) {
	manager := NewManager(testConfig(t, "http"), newTestStore(t))
	manager.setStatus(func(status *Status) { status.LastError = "consume: connection reset" })
	rejections := 0
	manager.SetAuthRejectionHandler(func() { rejections++ })

	ctx, cancel := context.WithCancel(context.Background())
	manager.refuseAuth(ctx, cancel, &resp.ErrorReply{Message: "ERR invalid management key"})
	// The earlier cause survives, and the refusal is added to it: a stop is not
	// evidence that the earlier failure never happened.
	if last := manager.Status().LastError; !strings.HasPrefix(last, "consume: connection reset; management credential refused: ERR invalid management key") {
		t.Fatalf("last error = %q, want the earlier cause kept and the refusal added", last)
	}
	if ctx.Err() == nil {
		t.Fatal("the refused run was not cancelled")
	}
	if rejections != 1 {
		t.Fatalf("rejections = %d, want one report", rejections)
	}
}

// TestRefuseAuthIgnoresASupersededRun covers the restart race: a refusal that
// lands after the run it belongs to was cancelled says nothing about the Collector
// running now, so it neither stops it nor reports a blocker for its credential.
func TestManagerIgnoresASupersededRunsLateRefusal(t *testing.T) {
	upstream := newScriptedCPA(t, "ERR invalid management key")
	upstream.okKey = "new-key"
	gate := upstream.gate(0)
	manager := NewManager(testConfig(t, "resp"), newTestStore(t))
	var rejections atomic.Int32
	manager.SetAuthRejectionHandler(func() { rejections.Add(1) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// The first run is held in AUTH, so the restart below supersedes it while its
	// reply is still in flight.
	manager.Start(ctx, RuntimeConfig{CPAUpstreamURL: upstream.URL(), ManagementKey: "old-key"})
	waitFor(t, func() bool { return upstream.accepted.Load() == 1 })
	manager.Start(ctx, RuntimeConfig{CPAUpstreamURL: upstream.URL(), ManagementKey: "new-key"})
	waitFor(t, func() bool { return upstream.accepted.Load() >= 2 })

	// The superseded run's reply lands only now.
	close(gate)
	time.Sleep(100 * time.Millisecond)
	if rejections.Load() != 0 {
		t.Fatalf("a superseded run's refusal reported %d times", rejections.Load())
	}
	// The new run is the one that owns the Collector, and it is still collecting.
	waitFor(t, func() bool {
		status := manager.Status()
		return status.Transport == "resp" && status.Collector == "running"
	})
}

// TestManagerRecordsTheRefusalItStoppedOn proves a refused credential is not a
// silent stop. The legacy Collector installs no rejection handler, so its status
// page is the only place an operator can learn why collection ended; a stop with
// an empty LastError leaves them with a stopped Collector and no cause.
func TestManagerRecordsTheRefusalItStoppedOn(t *testing.T) {
	upstream := newScriptedCPA(t, "ERR invalid management key")
	manager := NewManager(testConfig(t, "resp"), newTestStore(t))
	manager.SetAuthRejectionHandler(func() {})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	manager.Start(ctx, RuntimeConfig{CPAUpstreamURL: upstream.URL(), ManagementKey: "management-key"})
	waitFor(t, func() bool { return manager.Status().Collector == "stopped" })
	if last := manager.Status().LastError; !strings.Contains(last, "ERR invalid management key") {
		t.Fatalf("last error = %q, want the CPA's own refusal", last)
	}
}

// TestManagerKeepsAnEarlierErrorWhenTheCredentialIsRefused proves the refusal is
// added to the record rather than used to erase it: an operator needs both the
// failure that came first and the refusal that ended the run.
func TestManagerKeepsAnEarlierErrorWhenTheCredentialIsRefused(t *testing.T) {
	manager := NewManager(testConfig(t, "http"), newTestStore(t))
	manager.setStatus(func(status *Status) { status.LastError = "consume: connection reset" })
	ctx, cancel := context.WithCancel(context.Background())

	manager.refuseAuth(ctx, cancel, &resp.ErrorReply{Message: "NOAUTH Authentication required."})
	last := manager.Status().LastError
	if !strings.HasPrefix(last, "consume: connection reset; ") || !strings.Contains(last, "NOAUTH") {
		t.Fatalf("last error = %q, want both causes", last)
	}
}

func TestManagerStopAndWaitDrainsSupersededAndAuthRejectionRuns(t *testing.T) {
	upstream1 := newScriptedCPA(t, "ERR invalid management key")
	gate1 := upstream1.gate(0)
	upstream2 := newScriptedCPA(t, "ERR invalid management key")

	manager := NewManager(testConfig(t, "resp"), newTestStore(t))
	rejectionEntered := make(chan struct{})
	releaseRejection := make(chan struct{})
	var enterOnce sync.Once
	manager.SetAuthRejectionHandler(func() {
		enterOnce.Do(func() { close(rejectionEntered) })
		<-releaseRejection
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	manager.Start(ctx, RuntimeConfig{CPAUpstreamURL: upstream1.URL(), ManagementKey: "old-key"})
	waitFor(t, func() bool { return upstream1.accepted.Load() == 1 })

	manager.Start(ctx, RuntimeConfig{CPAUpstreamURL: upstream2.URL(), ManagementKey: "bad-key"})
	<-rejectionEntered

	stopDone := make(chan error, 1)
	go func() {
		stopDone <- manager.StopAndWait(context.Background())
	}()
	select {
	case err := <-stopDone:
		t.Fatalf("StopAndWait returned %v while superseded run and rejection callback were active", err)
	default:
	}

	close(gate1)
	select {
	case err := <-stopDone:
		t.Fatalf("StopAndWait returned %v while auth-rejection callback was still running", err)
	default:
	}

	close(releaseRejection)
	if err := <-stopDone; err != nil {
		t.Fatalf("StopAndWait: %v", err)
	}
}

func TestManagerRunningHandlerRequiresSuccessfulHTTPPollAndFiresAcrossRestarts(t *testing.T) {
	var failQueue atomic.Bool
	failQueue.Store(true)
	var queueCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0/management/usage-queue" {
			http.NotFound(w, r)
			return
		}
		queueCalls.Add(1)
		if failQueue.Load() {
			http.Error(w, "unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	t.Cleanup(upstream.Close)

	manager := NewManager(testConfig(t, "http"), newTestStore(t))
	var runningCalls atomic.Int32
	var seenStatusRunningDuringCallback atomic.Bool
	manager.SetRunningRunHandler(func(ctx context.Context, _ uint64, cfg RuntimeConfig) bool {
		if ctx == nil || cfg.CPAUpstreamURL != upstream.URL {
			return false
		}
		if manager.Status().Collector == "running" {
			seenStatusRunningDuringCallback.Store(true)
		}
		runningCalls.Add(1)
		return true
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	manager.Start(ctx, RuntimeConfig{CPAUpstreamURL: upstream.URL, ManagementKey: "management-key"})
	waitFor(t, func() bool { return queueCalls.Load() >= 1 && manager.Status().Collector == "error" })
	if got := runningCalls.Load(); got != 0 {
		t.Fatalf("running callback fired during failed HTTP polls: got %d, want 0", got)
	}

	failQueue.Store(false)
	waitFor(t, func() bool { return manager.Status().Collector == "running" })
	if got := runningCalls.Load(); got != 1 {
		t.Fatalf("running callback count after recovery = %d, want 1", got)
	}
	if seenStatusRunningDuringCallback.Load() {
		t.Fatal("status transitioned to running before running callback finished")
	}

	callsAtReady := queueCalls.Load()
	waitFor(t, func() bool { return queueCalls.Load() >= callsAtReady+2 })
	if got := runningCalls.Load(); got != 1 {
		t.Fatalf("running callback fired redundantly across steady polls: got %d, want 1", got)
	}

	manager.Start(ctx, RuntimeConfig{CPAUpstreamURL: upstream.URL, ManagementKey: "management-key"})
	waitFor(t, func() bool { return runningCalls.Load() == 2 && manager.Status().Collector == "running" })
	if err := manager.StopAndWait(context.Background()); err != nil {
		t.Fatalf("StopAndWait: %v", err)
	}
}

func TestManagerRunningHandlerStaysSilentOnAuthRejection(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v0/management/usage-queue" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(upstream.Close)

	manager := NewManager(testConfig(t, "http"), newTestStore(t))
	var runningCalls atomic.Int32
	manager.SetRunningHandler(func(context.Context, RuntimeConfig) {
		runningCalls.Add(1)
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	manager.Start(ctx, RuntimeConfig{CPAUpstreamURL: upstream.URL, ManagementKey: "bad-key"})
	waitFor(t, func() bool { return manager.Status().Collector == "stopped" })
	if err := manager.StopAndWait(context.Background()); err != nil {
		t.Fatalf("StopAndWait: %v", err)
	}
	if got := runningCalls.Load(); got != 0 {
		t.Fatalf("running callback fired on auth rejection: got %d, want 0", got)
	}
}

func TestManagerRunningHandlerRetriesBoundedPollsUntilProvenAndFencesStaleRun(t *testing.T) {
	var queueCalls atomic.Int32
	var nonEmptyBurst atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0/management/usage-queue" {
			http.NotFound(w, r)
			return
		}
		queueCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if nonEmptyBurst.Add(-1) >= 0 {
			_, _ = w.Write([]byte(`["{\"request_id\":\"burst\",\"timestamp\":\"1700000000000\",\"model\":\"gpt-4\",\"api_key\":\"k1\",\"total_tokens\":1}"]`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	t.Cleanup(upstream.Close)

	baseCfg := testConfig(t, "http")
	baseCfg.PollInterval = 40 * time.Millisecond
	manager := NewManager(baseCfg, newTestStore(t))

	var (
		allowAck       atomic.Bool
		run1Calls      atomic.Int32
		run2Calls      atomic.Int32
		holdRun1       atomic.Bool
		run1Entered    = make(chan struct{})
		run1EnteredOne sync.Once
		releaseRun1    = make(chan struct{})
		staleObserved  atomic.Bool
	)
	nonEmptyBurst.Store(5)
	manager.SetRunningRunHandler(func(ctx context.Context, runID uint64, cfg RuntimeConfig) bool {
		// Status() and ActiveRunConfig() must never deadlock inside callback.
		_ = manager.Status()
		if runID == 1 {
			run1Calls.Add(1)
			if holdRun1.Load() {
				run1EnteredOne.Do(func() { close(run1Entered) })
				<-releaseRun1
				_, active := manager.ActiveRunConfig(runID)
				if ctx.Err() != nil && !active {
					staleObserved.Store(true)
				}
				return true
			}
			return allowAck.Load() && cfg.CPAUpstreamURL == upstream.URL
		}
		if runID == 2 {
			run2Calls.Add(1)
			return true
		}
		return false
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	manager.Start(ctx, RuntimeConfig{CPAUpstreamURL: upstream.URL, ManagementKey: "management-key"})
	// Non-empty burst drains back-to-back, but unacknowledged proof retries stay bounded by PollInterval
	// while Collector itself reaches "running" and keeps retrying across subsequent healthy ticks.
	waitFor(t, func() bool { return manager.Status().Collector == "running" && queueCalls.Load() >= 6 })
	waitFor(t, func() bool { return run1Calls.Load() >= 2 })

	allowAck.Store(true)
	waitFor(t, func() bool { return !manager.needsRunningProof(1) })
	ackedCalls := run1Calls.Load()
	pollsAtAck := queueCalls.Load()
	waitFor(t, func() bool { return queueCalls.Load() >= pollsAtAck+2 })
	if got := run1Calls.Load(); got != ackedCalls {
		t.Fatalf("running callback fired after acknowledgement: got %d, want %d", got, ackedCalls)
	}

	// Reset acknowledgement and hold run 1 inside callback while superseding with run 2.
	allowAck.Store(false)
	holdRun1.Store(true)
	manager.SetRunningRunHandler(func(ctx context.Context, runID uint64, cfg RuntimeConfig) bool {
		_ = manager.Status()
		if runID == 1 {
			run1EnteredOne.Do(func() { close(run1Entered) })
			<-releaseRun1
			_, active := manager.ActiveRunConfig(runID)
			if ctx.Err() != nil && !active {
				staleObserved.Store(true)
			}
			return true
		}
		if runID == 2 {
			if _, active := manager.ActiveRunConfig(runID); !active || cfg.ManagementKey != "management-key-2" {
				return false
			}
			run2Calls.Add(1)
			return true
		}
		return false
	})
	<-run1Entered
	manager.Start(ctx, RuntimeConfig{CPAUpstreamURL: upstream.URL, ManagementKey: "management-key-2"})
	close(releaseRun1)

	waitFor(t, func() bool { return run2Calls.Load() == 1 && !manager.needsRunningProof(2) })
	if !staleObserved.Load() {
		t.Fatal("superseded run 1 callback did not observe cancelled context and inactive runID")
	}
	if err := manager.StopAndWait(context.Background()); err != nil {
		t.Fatalf("StopAndWait: %v", err)
	}
}

func TestCollectorDoesNotPopUnderTrialHoldAndQuiescesInflightBatch(t *testing.T) {
	t.Cleanup(func() {
		middleware.SetProcessTrialHoldGate(nil)
		middleware.ReleaseProcessTrialHold()
	})

	t.Run("HTTP queue skips Pop while trial hold is active and resumes on release", func(t *testing.T) {
		middleware.EngageProcessTrialHold()
		defer middleware.ReleaseProcessTrialHold()

		var popHits atomic.Int32
		var delivered atomic.Bool
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v0/management/usage-queue" {
				popHits.Add(1)
				w.Header().Set("Content-Type", "application/json")
				if delivered.CompareAndSwap(false, true) {
					_, _ = io.WriteString(w, `[{"request_id":"trial-hold-http-1","timestamp":"2026-11-26T00:00:01Z","provider":"codex","model":"gpt-test","endpoint":"POST /v1/chat/completions","input_tokens":3,"output_tokens":4}]`)
					return
				}
				_, _ = io.WriteString(w, `[]`)
				return
			}
			http.NotFound(w, r)
		}))
		t.Cleanup(upstream.Close)

		st := newTestStore(t)
		cfg := testConfig(t, "http")
		cfg.PollInterval = 20 * time.Millisecond
		manager := NewManager(cfg, st)
		ctx, cancel := context.WithCancel(context.Background())
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL: upstream.URL,
			ManagementKey:  "management-key",
			CollectorMode:  "http",
			PollInterval:   20 * time.Millisecond,
		})
		t.Cleanup(func() {
			cancel()
			_ = manager.StopAndWait(context.Background())
		})
		time.Sleep(250 * time.Millisecond)
		if got := popHits.Load(); got != 0 {
			t.Fatalf("expected 0 HTTP queue Pop calls under TrialHoldGate, got %d", got)
		}

		middleware.ReleaseProcessTrialHold()
		waitFor(t, func() bool {
			return popHits.Load() >= 1 && manager.Status().TotalInserted == 1
		})
	})

	t.Run("RESP queue skips Pop while trial hold is active and resumes on release", func(t *testing.T) {
		middleware.EngageProcessTrialHold()
		defer middleware.ReleaseProcessTrialHold()

		var respPopHits atomic.Int32
		var delivered atomic.Bool
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			for {
				conn, acceptErr := ln.Accept()
				if acceptErr != nil {
					return
				}
				go func(c net.Conn) {
					defer c.Close()
					reader := bufio.NewReader(c)
					for {
						cmd, cmdErr := readRESPCommand(reader)
						if cmdErr != nil {
							return
						}
						upper := strings.ToUpper(cmd)
						switch {
						case strings.HasPrefix(upper, "AUTH "):
							_, _ = io.WriteString(c, "+OK\r\n")
						case strings.HasPrefix(upper, "LPOP ") || strings.HasPrefix(upper, "RPOP "):
							respPopHits.Add(1)
							if delivered.CompareAndSwap(false, true) {
								payload := `{"request_id":"trial-hold-resp-1","timestamp":"2026-11-26T00:00:02Z","provider":"codex","model":"gpt-test","endpoint":"POST /v1/chat/completions","input_tokens":5,"output_tokens":6}`
								_, _ = fmt.Fprintf(c, "*1\r\n$%d\r\n%s\r\n", len(payload), payload)
							} else {
								_, _ = io.WriteString(c, "$-1\r\n")
							}
						default:
							_, _ = io.WriteString(c, "+OK\r\n")
						}
					}
				}(conn)
			}
		}()

		st := newTestStore(t)
		cfg := testConfig(t, "resp")
		cfg.PollInterval = 20 * time.Millisecond
		manager := NewManager(cfg, st)
		ctx, cancel := context.WithCancel(context.Background())
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL: "http://" + ln.Addr().String(),
			ManagementKey:  "management-key",
			CollectorMode:  "resp",
			PollInterval:   20 * time.Millisecond,
		})
		t.Cleanup(func() {
			cancel()
			_ = manager.StopAndWait(context.Background())
		})
		time.Sleep(250 * time.Millisecond)
		if got := respPopHits.Load(); got != 0 {
			t.Fatalf("expected 0 RESP Pop calls under TrialHoldGate, got %d", got)
		}

		middleware.ReleaseProcessTrialHold()
		waitFor(t, func() bool {
			return respPopHits.Load() >= 1 && manager.Status().TotalInserted == 1
		})
	})

	t.Run("QuiesceForTrialHold waits for in-flight batch and fences subsequent pops", func(t *testing.T) {
		middleware.ReleaseProcessTrialHold()
		defer middleware.ReleaseProcessTrialHold()

		var popHits atomic.Int32
		var batchDelivered atomic.Bool
		enteredBatch := make(chan struct{})
		var enteredOnce sync.Once
		allowBatchFinish := make(chan struct{})
		var batchCompleted atomic.Bool

		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v0/management/usage-queue" {
				popHits.Add(1)
				w.Header().Set("Content-Type", "application/json")
				if batchDelivered.CompareAndSwap(false, true) {
					_, _ = io.WriteString(w, `[{"request_id":"quiesce-inflight-1","timestamp":"2026-11-26T00:00:03Z","provider":"codex","model":"gpt-test","endpoint":"POST /v1/chat/completions","input_tokens":1,"output_tokens":2}]`)
					return
				}
				_, _ = io.WriteString(w, `[]`)
				return
			}
			http.NotFound(w, r)
		}))
		t.Cleanup(upstream.Close)

		st := newTestStore(t)
		cfg := testConfig(t, "http")
		cfg.PollInterval = 15 * time.Millisecond
		manager := NewManager(cfg, st)
		manager.SetUsageEventHandler(UsageEventHandlerFunc(func(_ context.Context, _ RuntimeConfig, _ []usage.Event) {
			enteredOnce.Do(func() { close(enteredBatch) })
			<-allowBatchFinish
			batchCompleted.Store(true)
		}))

		ctx, cancel := context.WithCancel(context.Background())
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL: upstream.URL,
			ManagementKey:  "management-key",
			CollectorMode:  "http",
			PollInterval:   15 * time.Millisecond,
		})
		t.Cleanup(func() {
			cancel()
			_ = manager.StopAndWait(context.Background())
		})
		<-enteredBatch
		middleware.EngageProcessTrialHold()

		quiesceDone := make(chan error, 1)
		go func() {
			quiesceDone <- manager.QuiesceForTrialHold(context.Background())
		}()
		select {
		case err := <-quiesceDone:
			t.Fatalf("QuiesceForTrialHold returned before in-flight batch finished: %v", err)
		case <-time.After(30 * time.Millisecond):
		}

		close(allowBatchFinish)
		if err := <-quiesceDone; err != nil {
			t.Fatalf("QuiesceForTrialHold failed: %v", err)
		}
		if !batchCompleted.Load() {
			t.Fatal("QuiesceForTrialHold returned before UsageEventHandler completed")
		}
		popsAfterQuiesce := popHits.Load()
		time.Sleep(150 * time.Millisecond)
		if got := popHits.Load(); got != popsAfterQuiesce {
			t.Fatalf("expected zero Pop calls after QuiesceForTrialHold, got %d -> %d", popsAfterQuiesce, got)
		}
	})
}

func TestObservationCallbacksAcrossSubscribeAndRetainedQueueOutages(t *testing.T) {
	t.Run("subscribe notifies on subscribe ready, reports disconnect gap, and re-observes on reconnect", func(t *testing.T) {
		var connCount atomic.Int32
		dropFirst := make(chan struct{})
		var dropOnce sync.Once

		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })

		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				id := connCount.Add(1)
				go func(conn net.Conn, connID int32) {
					defer func() { _ = conn.Close() }()
					reader := bufio.NewReader(conn)
					for {
						line, err := reader.ReadString('\n')
						if err != nil {
							return
						}
						switch {
						case strings.HasPrefix(line, "*"):
							// Read array length args loosely for AUTH / SUBSCRIBE / PING.
							n := 0
							_, _ = fmt.Sscanf(line, "*%d", &n)
							parts := make([]string, 0, n)
							for range n {
								_, _ = reader.ReadString('\n') // $len
								arg, _ := reader.ReadString('\n')
								parts = append(parts, strings.TrimSpace(arg))
							}
							if len(parts) == 0 {
								continue
							}
							switch strings.ToUpper(parts[0]) {
							case "AUTH":
								_, _ = io.WriteString(conn, "+OK\r\n")
							case "SUBSCRIBE":
								ch := ""
								if len(parts) > 1 {
									ch = parts[1]
								}
								_, _ = fmt.Fprintf(conn, "*3\r\n$9\r\nsubscribe\r\n$%d\r\n%s\r\n:1\r\n", len(ch), ch)
								if connID == 1 {
									go func() {
										<-dropFirst
										_ = conn.Close()
									}()
								}
							case "PING":
								_, _ = io.WriteString(conn, "+PONG\r\n")
							case "LPOP", "RPOP":
								_, _ = io.WriteString(conn, "*-1\r\n")
							}
						}
					}
				}(c, id)
			}
		}()

		st := newTestStore(t)
		cfg := testConfig(t, "subscribe")
		cfg.PollInterval = 20 * time.Millisecond
		manager := NewManager(cfg, st)

		var clockMS atomic.Int64
		clockMS.Store(1_760_000_000_000)
		manager.SetNowFunc(clockMS.Load)

		var mu sync.Mutex
		var observed []ObservationEvent
		var disconnects []string
		manager.SetObservationCallbacks(
			func(_ context.Context, ev ObservationEvent) error {
				mu.Lock()
				observed = append(observed, ev)
				mu.Unlock()
				return nil
			},
			func(_ context.Context, _ uint64, transport string) {
				mu.Lock()
				disconnects = append(disconnects, transport)
				mu.Unlock()
			},
		)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL: "http://" + ln.Addr().String(),
			ManagementKey:  "management-key",
			CollectorMode:  "subscribe",
			Queue:          "usage:queue",
			PollInterval:   20 * time.Millisecond,
		})
		t.Cleanup(func() { _ = manager.StopAndWait(context.Background()) })

		waitFor(t, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(observed) == 1
		})
		mu.Lock()
		first := observed[0]
		mu.Unlock()
		if first.Transport != "subscribe" || first.ObservedAtMS != 1_760_000_000_000 || !first.RetainedQueue || !first.InitialRunObserve || first.ForceGapAdvance {
			t.Fatalf("first subscribe observation = %+v, want subscribe/1760000000000/retained/initial/no-gap", first)
		}

		clockMS.Store(1_760_000_005_000)
		dropOnce.Do(func() { close(dropFirst) })

		waitFor(t, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(disconnects) >= 1 && len(observed) >= 2
		})
		mu.Lock()
		disc := disconnects[0]
		second := observed[1]
		mu.Unlock()
		if disc != "subscribe" {
			t.Fatalf("disconnect transport = %q, want subscribe", disc)
		}
		if second.Transport != "subscribe" || second.ObservedAtMS != 1_760_000_005_000 || !second.RetainedQueue || !second.InitialRunObserve || !second.ForceGapAdvance {
			t.Fatalf("reconnect subscribe observation = %+v, want subscribe/1760000005000/retained/initial/force-gap", second)
		}
	})

	t.Run("http short pre-pop error keeps continuity while outage exceeding budget or uncertain 500 emits disconnect and gap", func(t *testing.T) {
		var failDial atomic.Bool
		var fail500 atomic.Bool
		errServed := make(chan struct{}, 4)
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v0/management/usage-queue" {
				http.NotFound(w, r)
				return
			}
			if fail500.CompareAndSwap(true, false) {
				http.Error(w, "post-pop server failure", http.StatusInternalServerError)
				select {
				case errServed <- struct{}{}:
				default:
				}
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `[]`)
		}))
		t.Cleanup(upstream.Close)

		st := newTestStore(t)
		cfg := testConfig(t, "http")
		cfg.PollInterval = 15 * time.Millisecond
		manager := NewManager(cfg, st)
		baseTransport := http.DefaultTransport.(*http.Transport).Clone()
		t.Cleanup(baseTransport.CloseIdleConnections)
		manager.SetHTTPClient(&http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if strings.HasSuffix(req.URL.Path, "/usage-queue") && failDial.CompareAndSwap(true, false) {
					select {
					case errServed <- struct{}{}:
					default:
					}
					return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
				}
				return baseTransport.RoundTrip(req)
			}),
		})

		var clockMS atomic.Int64
		clockMS.Store(1_760_000_000_000)
		manager.SetNowFunc(clockMS.Load)

		var mu sync.Mutex
		var observed []ObservationEvent
		var disconnects []string
		manager.SetObservationCallbacks(
			func(_ context.Context, ev ObservationEvent) error {
				mu.Lock()
				observed = append(observed, ev)
				mu.Unlock()
				return nil
			},
			func(_ context.Context, _ uint64, transport string) {
				mu.Lock()
				disconnects = append(disconnects, transport)
				mu.Unlock()
			},
		)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          upstream.URL,
			ManagementKey:           "management-key",
			CollectorMode:           "http",
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       7_500,
			RetentionBudgetVerified: true,
		})
		t.Cleanup(func() { _ = manager.StopAndWait(context.Background()) })

		waitFor(t, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(observed) == 1
		})

		// Short 5s pre-pop dial outage -> within 7.5s budget (NO gap).
		clockMS.Store(1_760_000_005_000)
		failDial.Store(true)
		<-errServed
		waitFor(t, func() bool { return manager.Status().Collector == "error" })
		waitFor(t, func() bool { return manager.Status().Collector == "running" })
		mu.Lock()
		for _, ev := range observed {
			if ev.ForceGapAdvance {
				t.Fatalf("short 5s dial outage wrongly marked ForceGapAdvance: %+v", ev)
			}
		}
		if len(disconnects) != 0 {
			t.Fatalf("short 5s dial outage wrongly emitted gap: disconnects=%v observed=%+v", disconnects, observed)
		}
		mu.Unlock()

		// 9s pre-pop dial outage (> 7.5s verified budget) -> emits unreplayed disconnect and ForceGapAdvance.
		clockMS.Store(1_760_000_014_001)
		failDial.Store(true)
		<-errServed
		waitFor(t, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(disconnects) == 1 && len(observed) > 0 && observed[len(observed)-1].ForceGapAdvance
		})
		mu.Lock()
		disc := disconnects[0]
		reobs := observed[len(observed)-1]
		mu.Unlock()
		if disc != "http" || reobs.Transport != "http" || reobs.ObservedAtMS != 1_760_000_014_001 || !reobs.ForceGapAdvance {
			t.Fatalf("outage >7.5s callbacks = disc:%q obs:%+v", disc, reobs)
		}

		// 1ms HTTP 500 error -> uncertain post-pop removal triggers disconnect & ForceGapAdvance immediately.
		clockMS.Store(1_760_000_014_002)
		fail500.Store(true)
		<-errServed
		waitFor(t, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(disconnects) >= 2 && len(observed) > 0 && observed[len(observed)-1].ObservedAtMS == 1_760_000_014_002
		})
		mu.Lock()
		lastObs := observed[len(observed)-1]
		mu.Unlock()
		if !lastObs.ForceGapAdvance {
			t.Fatalf("500 error within 1ms did not mark ForceGapAdvance: %+v", lastObs)
		}
	})

	t.Run("resp outage exceeding 45s emits disconnect and non-retained re-observe", func(t *testing.T) {
		var failNextPop atomic.Bool
		errServed := make(chan struct{}, 4)

		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })

		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				go func(conn net.Conn) {
					defer func() { _ = conn.Close() }()
					reader := bufio.NewReader(conn)
					for {
						line, err := reader.ReadString('\n')
						if err != nil {
							return
						}
						if !strings.HasPrefix(line, "*") {
							continue
						}
						n := 0
						_, _ = fmt.Sscanf(line, "*%d", &n)
						parts := make([]string, 0, n)
						for range n {
							_, _ = reader.ReadString('\n')
							arg, _ := reader.ReadString('\n')
							parts = append(parts, strings.TrimSpace(arg))
						}
						if len(parts) == 0 {
							continue
						}
						switch strings.ToUpper(parts[0]) {
						case "AUTH":
							_, _ = io.WriteString(conn, "+OK\r\n")
						case "RPOP", "LPOP":
							if failNextPop.CompareAndSwap(true, false) {
								_, _ = io.WriteString(conn, "-ERR temporary redis failure\r\n")
								select {
								case errServed <- struct{}{}:
								default:
								}
								return
							}
							_, _ = io.WriteString(conn, "*-1\r\n")
						}
					}
				}(c)
			}
		}()

		st := newTestStore(t)
		cfg := testConfig(t, "resp")
		cfg.PollInterval = 15 * time.Millisecond
		manager := NewManager(cfg, st)

		var clockMS atomic.Int64
		clockMS.Store(1_760_000_000_000)
		manager.SetNowFunc(clockMS.Load)

		var mu sync.Mutex
		var observed []ObservationEvent
		var disconnects []string
		manager.SetObservationCallbacks(
			func(_ context.Context, ev ObservationEvent) error {
				mu.Lock()
				observed = append(observed, ev)
				mu.Unlock()
				return nil
			},
			func(_ context.Context, _ uint64, transport string) {
				mu.Lock()
				disconnects = append(disconnects, transport)
				mu.Unlock()
			},
		)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          "http://" + ln.Addr().String(),
			ManagementKey:           "management-key",
			CollectorMode:           "resp",
			Queue:                   "usage:queue",
			PopSide:                 "right",
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       45_000,
			RetentionBudgetVerified: true,
		})

		waitFor(t, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(observed) == 1
		})

		clockMS.Store(1_760_000_050_001)
		failNextPop.Store(true)
		<-errServed
		waitFor(t, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(disconnects) == 1 && len(observed) > 0 && observed[len(observed)-1].ForceGapAdvance
		})
		mu.Lock()
		disc := disconnects[0]
		reobs := observed[len(observed)-1]
		mu.Unlock()
		if disc != "resp" || reobs.Transport != "resp" || reobs.ObservedAtMS != 1_760_000_050_001 || !reobs.ForceGapAdvance {
			t.Fatalf("resp outage >45s callbacks = disc:%q obs:%+v", disc, reobs)
		}
	})

	t.Run("post-pop DB ingest failure retains receipt and blocks further POP", func(t *testing.T) {
		var pops atomic.Int64
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v0/management/usage-queue" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if pops.Add(1) == 1 {
				_, _ = io.WriteString(w, `[{"timestamp":"2026-11-27T00:00:00Z","model":"m","endpoint":"POST /v1/chat/completions","api_key":"k","input_tokens":1,"output_tokens":1,"total_tokens":2}]`)
				return
			}
			_, _ = io.WriteString(w, `[]`)
		}))
		t.Cleanup(upstream.Close)

		st := newTestStore(t)
		cfg := testConfig(t, "http")
		cfg.PollInterval = 15 * time.Millisecond
		manager := NewManager(cfg, st)
		manager.SetNowFunc(func() int64 { return 1_760_000_000_000 })

		var observations, disconnects atomic.Int64
		manager.SetObservationCallbacks(
			func(_ context.Context, _ ObservationEvent) error {
				observations.Add(1)
				return nil
			},
			func(_ context.Context, _ uint64, _ string) {
				disconnects.Add(1)
			},
		)

		// A closed SQLite store is a permanent failure for this Manager.
		// Unlike the recoverable BUSY case, this receipt cannot be drained.
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		stopped := false
		t.Cleanup(func() {
			cancel()
			if !stopped {
				stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer stopCancel()
				_ = manager.StopAndWait(stopCtx)
			}
		})
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          upstream.URL,
			ManagementKey:           "management-key",
			CollectorMode:           "http",
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       MaxRetainedQueueOutageMS,
			RetentionBudgetVerified: true,
		})

		waitPendingUsage(t, manager, func(s Status) bool {
			return s.PendingItems == 1 && s.PersistenceBlocked && s.LastPersistError != ""
		})

		assertRetained := func() {
			t.Helper()
			status := manager.Status()
			if status.PendingItems != 1 || status.PendingBytes <= 0 || status.PendingSince == 0 ||
				!status.PersistenceBlocked || status.LastPersistError == "" || status.TotalInserted != 0 {
				t.Fatalf("unresolved receipt not retained: %+v", status)
			}
			if got := pops.Load(); got != 1 {
				t.Fatalf("POP continued with an unresolved receipt: %d", got)
			}
			if got := observations.Load(); got != 0 {
				t.Fatalf("coverage observed before persistence: %d", got)
			}
			if got := disconnects.Load(); got != 0 {
				t.Fatalf("local persistence failure within verified budget reported an unreplayed gap: %d", got)
			}
		}
		assertRetained()
		// Observe several normal polling intervals without granting another POP.
		time.Sleep(100 * time.Millisecond)
		assertRetained()

		stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer stopCancel()
		if err := manager.StopAndWait(stopCtx); err == nil {
			t.Fatal("stop falsely reported quiescence with an unresolved receipt")
		}
		stopped = true
		assertRetained()
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestCollectorPreObserveSeqFailClosedAndInitialDrainGating(t *testing.T) {
	t.Run("unreadable preObserveSeqFn refuses Pop and Subscribe without popping items", func(t *testing.T) {
		var httpPops atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v0/management/usage-queue" {
				httpPops.Add(1)
				_, _ = io.WriteString(w, `[]`)
				return
			}
			http.NotFound(w, r)
		}))
		t.Cleanup(upstream.Close)

		st := newTestStore(t)
		cfg := testConfig(t, "http")
		cfg.PollInterval = 15 * time.Millisecond
		manager := NewManager(cfg, st)

		var seqAvailable atomic.Bool
		manager.SetPreObserveSeqFunc(func(context.Context) (int64, bool) {
			if seqAvailable.Load() {
				return 0, true
			}
			return 0, false
		})
		firstErrCh := make(chan error, 1)
		manager.SetFirstPollErrorHandler(func(_ context.Context, _ uint64, _ string, err error) {
			select {
			case firstErrCh <- err:
			default:
			}
		})
		observedCh := make(chan ObservationEvent, 4)
		manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
			observedCh <- ev
			return nil
		}, nil)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          upstream.URL,
			ManagementKey:           "management-key",
			CollectorMode:           "http",
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       45_000,
			RetentionBudgetVerified: true,
		})
		t.Cleanup(func() { _ = manager.StopAndWait(context.Background()) })

		select {
		case <-firstErrCh:
		case <-time.After(3 * time.Second):
			t.Fatal("expected firstPollError when preObserveSeqFn fails closed")
		}
		if got := httpPops.Load(); got != 0 {
			t.Fatalf("Pop called %d times while preObserveSeqFn failed closed, want 0", got)
		}
		select {
		case ev := <-observedCh:
			t.Fatalf("unexpected observation while preObserveSeqFn failed closed: %+v", ev)
		default:
		}

		seqAvailable.Store(true)
		select {
		case ev := <-observedCh:
			if !ev.PreObserveSeqSet || ev.PreObserveSeq != 0 {
				t.Fatalf("recovered observation = %+v, want PreObserveSeqSet=true seq=0", ev)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("collector never observed after preObserveSeqFn recovered")
		}
	})

	t.Run("holds InitialRunObserve until multi-batch retained queue drains below batchSize", func(t *testing.T) {
		var pollNum atomic.Int32
		var obsMu sync.Mutex
		var observed []ObservationEvent
		var observedPollCount int32

		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v0/management/usage-queue" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			n := pollNum.Add(1)
			switch n {
			case 1:
				_, _ = io.WriteString(w, `[{"timestamp":"2026-11-27T00:00:01Z","model":"m","endpoint":"POST /v1/chat/completions","api_key":"k1","input_tokens":1,"output_tokens":1,"total_tokens":2},{"timestamp":"2026-11-27T00:00:02Z","model":"m","endpoint":"POST /v1/chat/completions","api_key":"k2","input_tokens":1,"output_tokens":1,"total_tokens":2}]`)
			case 2:
				_, _ = io.WriteString(w, `[{"timestamp":"2026-11-27T00:00:03Z","model":"m","endpoint":"POST /v1/chat/completions","api_key":"k3","input_tokens":1,"output_tokens":1,"total_tokens":2},{"timestamp":"2026-11-27T00:00:04Z","model":"m","endpoint":"POST /v1/chat/completions","api_key":"k4","input_tokens":1,"output_tokens":1,"total_tokens":2}]`)
			case 3:
				_, _ = io.WriteString(w, `[{"timestamp":"2026-11-27T00:00:05Z","model":"m","endpoint":"POST /v1/chat/completions","api_key":"k5","input_tokens":1,"output_tokens":1,"total_tokens":2}]`)
			default:
				_, _ = io.WriteString(w, `[]`)
			}
		}))
		t.Cleanup(upstream.Close)

		st := newTestStore(t)
		cfg := testConfig(t, "http")
		cfg.BatchSize = 2
		cfg.PollInterval = 15 * time.Millisecond
		manager := NewManager(cfg, st)
		manager.SetPreObserveSeqFunc(func(context.Context) (int64, bool) { return 0, true })
		manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
			obsMu.Lock()
			if len(observed) == 0 {
				observedPollCount = pollNum.Load()
			}
			observed = append(observed, ev)
			obsMu.Unlock()
			return nil
		}, nil)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          upstream.URL,
			ManagementKey:           "management-key",
			CollectorMode:           "http",
			BatchSize:               2,
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       45_000,
			RetentionBudgetVerified: true,
		})
		t.Cleanup(func() { _ = manager.StopAndWait(context.Background()) })

		waitFor(t, func() bool {
			obsMu.Lock()
			defer obsMu.Unlock()
			return len(observed) >= 1
		})
		if observedPollCount < 3 {
			t.Fatalf("InitialRunObserve fired on poll %d, want >= 3 after full batches drained (< batchSize=2)", observedPollCount)
		}
		count, _, err := st.Counts(context.Background())
		if err != nil || count != 5 {
			t.Fatalf("ingested events at InitialRunObserve = (%d, %v), want 5", count, err)
		}
	})

	t.Run("multi-batch drain preserves budget only when final batch finishes within budget", func(t *testing.T) {
		var clockMS atomic.Int64
		clockMS.Store(1_760_000_000_000)

		var pollNum atomic.Int32
		var obsMu sync.Mutex
		var observed []ObservationEvent
		var disconnects atomic.Int32

		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v0/management/usage-queue" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			switch pollNum.Add(1) {
			case 1:
				// Poll 1 at +2s pops full batch; Poll 2 finishes at +5s (still within 7.5s budget).
				clockMS.Store(1_760_000_005_000)
				_, _ = io.WriteString(w, `[{"timestamp":"2026-11-27T00:00:01Z","model":"m","endpoint":"POST /v1/chat/completions","api_key":"k1","input_tokens":1,"output_tokens":1,"total_tokens":2},{"timestamp":"2026-11-27T00:00:02Z","model":"m","endpoint":"POST /v1/chat/completions","api_key":"k2","input_tokens":1,"output_tokens":1,"total_tokens":2}]`)
			case 2:
				_, _ = io.WriteString(w, `[{"timestamp":"2026-11-27T00:00:03Z","model":"m","endpoint":"POST /v1/chat/completions","api_key":"k3","input_tokens":1,"output_tokens":1,"total_tokens":2}]`)
			default:
				_, _ = io.WriteString(w, `[]`)
			}
		}))
		t.Cleanup(upstream.Close)

		st := newTestStore(t)
		cfg := testConfig(t, "http")
		cfg.BatchSize = 2
		cfg.PollInterval = 15 * time.Millisecond
		manager := NewManager(cfg, st)
		manager.SetNowFunc(clockMS.Load)
		manager.SetPreObserveSeqFunc(func(context.Context) (int64, bool) { return 0, true })
		var failedDial atomic.Bool
		manager.SetHTTPClient(&http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if !failedDial.Swap(true) {
					clockMS.Store(1_760_000_002_000)
					return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
				}
				return http.DefaultTransport.RoundTrip(req)
			}),
		})
		manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
			obsMu.Lock()
			observed = append(observed, ev)
			obsMu.Unlock()
			return nil
		}, func(_ context.Context, _ uint64, _ string) {
			disconnects.Add(1)
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          upstream.URL,
			ManagementKey:           "management-key",
			CollectorMode:           "http",
			BatchSize:               2,
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       7_500,
			RetentionBudgetVerified: true,
		})
		t.Cleanup(func() { _ = manager.StopAndWait(context.Background()) })

		waitFor(t, func() bool {
			obsMu.Lock()
			defer obsMu.Unlock()
			return len(observed) >= 1
		})
		obsMu.Lock()
		first := observed[0]
		obsMu.Unlock()
		if first.ForceGapAdvance || disconnects.Load() != 0 {
			t.Fatalf("final batch within budget got ForceGapAdvance=%v disconnects=%d, want (false, 0): %+v", first.ForceGapAdvance, disconnects.Load(), first)
		}
		if first.ObservedAtMS != 1_760_000_005_000 {
			t.Fatalf("ObservedAtMS = %d, want 1760000005000", first.ObservedAtMS)
		}
		_ = manager.StopAndWait(context.Background())

		// Batch 1 starts within budget (+5s <= 7.5s) and inter-batch step is <= 7.5s (+7s),
		// yet final < batchSize batch finishes at +12s (> 7.5s budget): must emit disconnect and ForceGapAdvance=true.
		var exceedPoll atomic.Int32
		var exceedClock atomic.Int64
		exceedClock.Store(1_760_000_000_000)
		var exceedDisconnects atomic.Int32
		exceedServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v0/management/usage-queue" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			switch exceedPoll.Add(1) {
			case 1:
				exceedClock.Store(1_760_000_012_000)
				_, _ = io.WriteString(w, `[{"timestamp":"2026-11-27T00:00:01Z","model":"m","endpoint":"POST /v1/chat/completions","api_key":"k1","input_tokens":1,"output_tokens":1,"total_tokens":2},{"timestamp":"2026-11-27T00:00:02Z","model":"m","endpoint":"POST /v1/chat/completions","api_key":"k2","input_tokens":1,"output_tokens":1,"total_tokens":2}]`)
			case 2:
				_, _ = io.WriteString(w, `[{"timestamp":"2026-11-27T00:00:03Z","model":"m","endpoint":"POST /v1/chat/completions","api_key":"k3","input_tokens":1,"output_tokens":1,"total_tokens":2}]`)
			default:
				_, _ = io.WriteString(w, `[]`)
			}
		}))
		t.Cleanup(exceedServer.Close)

		exceedMgr := NewManager(cfg, newTestStore(t))
		exceedMgr.SetNowFunc(exceedClock.Load)
		exceedMgr.SetPreObserveSeqFunc(func(context.Context) (int64, bool) { return 0, true })
		var exceedDial atomic.Bool
		exceedMgr.SetHTTPClient(&http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if !exceedDial.Swap(true) {
					exceedClock.Store(1_760_000_005_000)
					return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
				}
				return http.DefaultTransport.RoundTrip(req)
			}),
		})
		var exceedObsMu sync.Mutex
		var exceedObserved []ObservationEvent
		exceedMgr.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
			exceedObsMu.Lock()
			exceedObserved = append(exceedObserved, ev)
			exceedObsMu.Unlock()
			return nil
		}, func(_ context.Context, _ uint64, _ string) {
			exceedDisconnects.Add(1)
		})
		exceedMgr.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          exceedServer.URL,
			ManagementKey:           "management-key",
			CollectorMode:           "http",
			BatchSize:               2,
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       7_500,
			RetentionBudgetVerified: true,
		})
		t.Cleanup(func() { _ = exceedMgr.StopAndWait(context.Background()) })
		waitFor(t, func() bool {
			exceedObsMu.Lock()
			defer exceedObsMu.Unlock()
			return exceedDisconnects.Load() >= 1 && len(exceedObserved) >= 1
		})
		exceedObsMu.Lock()
		exceeded := exceedObserved[0]
		exceedObsMu.Unlock()
		if !exceeded.ForceGapAdvance || exceeded.OutageMS != 12_000 || exceeded.ObservedAtMS != 1_760_000_012_000 {
			t.Fatalf("final batch >7.5s budget = %+v, want ForceGapAdvance=true OutageMS=12000 ObservedAtMS=1760000012000", exceeded)
		}
	})
}

func TestErrorFreeIntraRunPauseExceedingBudgetMarksUnreplayedLoss(t *testing.T) {
	var clockMS atomic.Int64
	clockMS.Store(1_760_000_000_000)

	var polls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0/management/usage-queue" {
			http.NotFound(w, r)
			return
		}
		polls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `[]`)
	}))
	t.Cleanup(upstream.Close)

	cfg := config.Config{}
	manager := NewManager(cfg, newTestStore(t))
	manager.SetNowFunc(clockMS.Load)
	manager.SetPreObserveSeqFunc(func(context.Context) (int64, bool) { return 0, true })

	var mu sync.Mutex
	var observed []ObservationEvent
	var disconnects int
	manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
		mu.Lock()
		observed = append(observed, ev)
		n := len(observed)
		mu.Unlock()
		if n == 1 {
			// Simulate an error-free pause > RetentionBudgetMS (7.5s) before Poll 2.
			clockMS.Store(1_760_000_010_000)
		}
		return nil
	}, func(_ context.Context, _ uint64, _ string) {
		mu.Lock()
		disconnects++
		mu.Unlock()
	})

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	manager.Start(ctx, RuntimeConfig{
		CPAUpstreamURL:          upstream.URL,
		ManagementKey:           "management-key",
		CollectorMode:           "http",
		BatchSize:               10,
		PollInterval:            15 * time.Millisecond,
		RetentionBudgetMS:       7_500,
		RetentionBudgetVerified: true,
	})
	t.Cleanup(func() { _ = manager.StopAndWait(context.Background()) })

	waitFor(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return disconnects >= 1 && len(observed) >= 2
	})

	mu.Lock()
	first := observed[0]
	second := observed[1]
	gotDisconnects := disconnects
	mu.Unlock()

	if !first.InitialRunObserve || first.ForceGapAdvance {
		t.Fatalf("first observation = %+v, want InitialRunObserve=true ForceGapAdvance=false", first)
	}
	if gotDisconnects < 1 {
		t.Fatalf("disconnects = %d, want >= 1", gotDisconnects)
	}
	if second.InitialRunObserve || !second.ForceGapAdvance || second.OutageMS != 10_000 {
		t.Fatalf("second observation = %+v, want InitialRunObserve=false ForceGapAdvance=true OutageMS=10000", second)
	}
}

func TestVerifiedRetentionBudgetMSGuardsHugeRetentionOverflow(t *testing.T) {
	hugeValues := []int{
		math.MaxInt64/3000 + 1,
		4_000_000_000_000_000,
		math.MaxInt,
	}
	for _, seconds := range hugeValues {
		got := VerifiedRetentionBudgetMS(cpa.UsageConfig{
			RetentionVerified:               true,
			RedisUsageQueueRetentionSeconds: seconds,
		})
		if got != MaxRetainedQueueOutageMS {
			t.Fatalf("VerifiedRetentionBudgetMS(%d) = %d, want %d", seconds, got, MaxRetainedQueueOutageMS)
		}
	}
}

func TestManagerPersistsPartialHTTPReceipt(t *testing.T) {
	cfg := testConfig(t, "http")
	db, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer db.Close()
	var pops atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if pops.Add(1) == 1 {
			_, _ = w.Write([]byte(`[{"timestamp":"2026-05-06T00:00:00Z","model":"ucr-partial","endpoint":"POST /v1/chat/completions","input_tokens":10,"output_tokens":5},{"model":`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer upstream.Close()
	manager := NewManager(cfg, db)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	runtime := RuntimeConfig{CPAUpstreamURL: upstream.URL, ManagementKey: "management-key", CollectorMode: "http"}
	runtime.RetentionBudgetMS = MaxRetainedQueueOutageMS
	runtime.RetentionBudgetVerified = true
	type observation struct {
		event ObservationEvent
		pops  int64
	}
	observed := make(chan observation, 1)
	manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
		select {
		case observed <- observation{event: ev, pops: pops.Load()}:
		default:
		}
		return nil
	}, func(context.Context, uint64, string) {})
	manager.Start(ctx, runtime)
	defer func() {
		cancel()
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer stopCancel()
		if err := manager.StopAndWait(stopCtx); err != nil {
			t.Errorf("stop collector: %v", err)
		}
	}()
	select {
	case got := <-observed:
		if got.pops < 2 || !got.event.ForceGapAdvance || !got.event.HadPollError {
			t.Fatalf("partial receipt must not prove coverage: %+v", got)
		}
	case <-ctx.Done():
		t.Fatal("no recovery observation after partial receipt")
	}
	rows, err := db.RecentEvents(context.Background(), 10)
	if err != nil || len(rows) != 1 || rows[0].Model != "ucr-partial" {
		t.Fatalf("verified prefix not persisted exactly once: %#v, err=%v", rows, err)
	}
	if manager.Status().PendingItems != 0 {
		t.Fatalf("receipt not released after persistence: %+v", manager.Status())
	}
}

func TestManagerPersistsPartialRESPReceipt(t *testing.T) {
	cfg := testConfig(t, "resp")
	db := newTestStore(t)
	manager := NewManager(cfg, db)
	runtime := RuntimeConfig{CollectorMode: "resp"}
	count := fmt.Sprint(manager.batchSize(runtime))
	command := "*3\r\n$4\r\nRPOP\r\n$5\r\nusage\r\n" + fmt.Sprintf("$%d\r\n%s\r\n", len(count), count)
	payload := `{"timestamp":"2026-05-06T00:00:00Z","model":"ucr-resp-partial","endpoint":"POST /v1/chat/completions","input_tokens":10,"output_tokens":5}`
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	serverDone := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			serverDone <- err
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		buf := make([]byte, len(command))
		if _, err := io.ReadFull(conn, buf); err != nil {
			serverDone <- err
			return
		}
		if string(buf) != command {
			serverDone <- fmt.Errorf("unexpected POP command: %q", buf)
			return
		}
		_, err = io.WriteString(conn, fmt.Sprintf("*2\r\n$%d\r\n%s\r\n$10\r\npartial", len(payload), payload))
		serverDone <- err
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, err := resp.Dial("http://"+listener.Addr().String(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	obs := &pollRunObservationState{}
	err = manager.consumeRESP(ctx, runtime, client, "usage", "right", "test-source", 0, obs)
	if !obs.unreplayedLoss {
		t.Fatal("partial POP must not establish continuous coverage")
	}
	if !resp.IsUncertainPop(err) {
		t.Fatalf("consume error=%v, want uncertain POP", err)
	}
	if err := <-serverDone; err != nil {
		t.Fatal(err)
	}
	rows, err := db.RecentEvents(ctx, 10)
	if err != nil || len(rows) != 1 || rows[0].Model != "ucr-resp-partial" {
		t.Fatalf("verified prefix not persisted exactly once: %#v, err=%v", rows, err)
	}
	if manager.Status().PendingItems != 0 {
		t.Fatalf("receipt not released after persistence: %+v", manager.Status())
	}
}

func TestPartialReceiptHandoffPreservesSourceUncertaintyWithinBudget(t *testing.T) {
	for _, transport := range []string{"http", "resp"} {
		t.Run(transport, func(t *testing.T) {
			db := newTestStore(t)
			manager := NewManager(testConfig(t, transport), db)
			var clock atomic.Int64
			clock.Store(10_000)
			manager.SetNowFunc(clock.Load)
			runtime := RuntimeConfig{RetentionBudgetMS: 1_000, RetentionBudgetVerified: true}
			payload := `{"timestamp":"2026-05-06T00:00:00Z","model":"ucr-partial-handoff","endpoint":"POST /v1/chat/completions","input_tokens":10,"output_tokens":5}`
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			err := manager.processItemsForRunWithOutcome(ctx, runtime, []string{payload}, "old-source", transport, true, nil)
			if !errors.Is(err, context.Canceled) || manager.Status().PendingItems != 1 {
				t.Fatalf("receipt not retained on cancellation: err=%v status=%+v", err, manager.Status())
			}
			clock.Store(10_100)
			resumeCtx, resumeCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer resumeCancel()
			if err := manager.resumePendingUsage(resumeCtx); err != nil {
				t.Fatal(err)
			}
			other := manager.recoveredPollObservation(resumeCtx, 0, runtime, "replacement-source")
			if other.hadPollError || other.unreplayedLoss {
				t.Fatalf("unrelated source inherited uncertainty: %+v", other)
			}
			old := manager.recoveredPollObservation(resumeCtx, 0, runtime, "old-source")
			if !old.hadPollError || !old.unreplayedLoss || !manager.Status().SourceContinuityRisk {
				t.Fatalf("partial receipt lost its uncertainty within verified budget: %+v", old)
			}
			rows, err := db.RecentEvents(resumeCtx, 10)
			if err != nil || len(rows) != 1 || rows[0].Model != "ucr-partial-handoff" {
				t.Fatalf("verified prefix not persisted exactly once: %#v err=%v", rows, err)
			}
		})
	}
}

type scriptDeadLetterWriter struct {
	deadletterrepo.Repository
	mu              sync.Mutex
	calls           int64
	onCall          func(call int64, ctx context.Context, payload string, errText string) error
	onExistsAfterID func(ctx context.Context, afterID int64, payload string, errText string) (bool, error)
}

func (w *scriptDeadLetterWriter) Insert(ctx context.Context, payload string, errText string) error {
	w.mu.Lock()
	w.calls++
	call := w.calls
	fn := w.onCall
	w.mu.Unlock()
	if fn != nil {
		return fn(call, ctx, payload, errText)
	}
	return w.Repository.Insert(ctx, payload, errText)
}

func (w *scriptDeadLetterWriter) ExistsAfterID(ctx context.Context, afterID int64, payload string, errText string) (bool, error) {
	w.mu.Lock()
	fn := w.onExistsAfterID
	w.mu.Unlock()
	if fn != nil {
		return fn(ctx, afterID, payload, errText)
	}
	return w.Repository.ExistsAfterID(ctx, afterID, payload, errText)
}

func (w *scriptDeadLetterWriter) callCount() int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.calls
}

func TestDeadLetterUncertainCommitReconcilesByIDWithoutFalseMatchAndSupportsExplicitReplay(t *testing.T) {
	t.Run("same_ms_duplicate_does_not_false_match", func(t *testing.T) {
		db := newTestStore(t)
		baseRepo := db.DeadLetters
		writer := &scriptDeadLetterWriter{
			Repository: baseRepo,
			onCall: func(call int64, ctx context.Context, payload string, errText string) error {
				if call == 1 {
					return baseRepo.Insert(ctx, payload, errText)
				}
				return deadletterrepo.ErrCommitUncertain
			},
		}
		db.DeadLetters = writer
		manager := NewManager(testConfig(t, "http"), db)

		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		err := manager.processItems(ctx, RuntimeConfig{}, []string{"not-json", "not-json"})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected second identical dead letter to stay blocked, got err=%v", err)
		}
		st := manager.Status()
		if !st.PersistenceBlocked || st.DeadLetters != 1 || st.PendingItems != 2 || writer.callCount() != 2 {
			t.Fatalf("second dead letter falsely matched earlier same-ms row: status=%+v calls=%d", st, writer.callCount())
		}
	})

	t.Run("committed_behind_uncertain_error_reconciles_in_run", func(t *testing.T) {
		db := newTestStore(t)
		baseRepo := db.DeadLetters
		writer := &scriptDeadLetterWriter{
			Repository: baseRepo,
			onCall: func(call int64, ctx context.Context, payload string, errText string) error {
				if err := baseRepo.Insert(ctx, payload, errText); err != nil {
					return err
				}
				return deadletterrepo.ErrCommitUncertain
			},
		}
		db.DeadLetters = writer
		manager := NewManager(testConfig(t, "http"), db)

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := manager.processItems(ctx, RuntimeConfig{}, []string{"not-json"}); err != nil {
			t.Fatalf("expected committed dead letter to reconcile in-run, got err=%v", err)
		}
		st := manager.Status()
		_, deadLetters, err := db.Counts(ctx)
		if err != nil || deadLetters != 1 || st.DeadLetters != 1 || st.PendingItems != 0 || st.PersistenceBlocked || writer.callCount() != 1 {
			t.Fatalf("unexpected reconciled state: db=%d status=%+v calls=%d err=%v", deadLetters, st, writer.callCount(), err)
		}
	})

	t.Run("explicit_reconcile_recovers_rolled_back_item_non_destructively", func(t *testing.T) {
		db := newTestStore(t)
		baseRepo := db.DeadLetters
		writer := &scriptDeadLetterWriter{
			Repository: baseRepo,
			onCall: func(call int64, ctx context.Context, payload string, errText string) error {
				if call == 1 {
					return deadletterrepo.ErrCommitUncertain
				}
				return baseRepo.Insert(ctx, payload, errText)
			},
		}
		db.DeadLetters = writer
		manager := NewManager(testConfig(t, "http"), db)

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		done := make(chan error, 1)
		go func() {
			done <- manager.processItems(ctx, RuntimeConfig{}, []string{"not-json"})
		}()
		waitFor(t, func() bool {
			return manager.Status().PersistenceBlocked
		})
		probe, err := manager.ReconcileBlockedDeadLetter(ctx, false)
		if err != nil || !probe.StillBlocked || probe.Reconciled || probe.Retried || writer.callCount() != 1 {
			t.Fatalf("read-only probe should stay blocked without replay: probe=%+v calls=%d err=%v", probe, writer.callCount(), err)
		}
		retry, err := manager.ReconcileBlockedDeadLetter(ctx, true)
		if err != nil || !retry.Retried || retry.StillBlocked {
			t.Fatalf("explicit retry reconcile failed: retry=%+v err=%v", retry, err)
		}
		if err := <-done; err != nil {
			t.Fatalf("processItems failed after explicit reconcile: %v", err)
		}
		st := manager.Status()
		_, deadLetters, err := db.Counts(ctx)
		if err != nil || deadLetters != 1 || st.DeadLetters != 1 || st.PendingItems != 0 || st.PersistenceBlocked || writer.callCount() != 2 {
			t.Fatalf("unexpected state after explicit reconcile: db=%d status=%+v calls=%d err=%v", deadLetters, st, writer.callCount(), err)
		}
	})
}

func TestSubscribeQuiescesImmediatelyUnderTrialHoldWithoutStalling(t *testing.T) {
	var connections atomic.Int64
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			connections.Add(1)
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				br := bufio.NewReader(c)
				for {
					line, err := readRESPCommand(br)
					if err != nil {
						return
					}
					parts := strings.Fields(line)
					if len(parts) == 0 {
						return
					}
					switch strings.ToUpper(parts[0]) {
					case "AUTH":
						_, _ = c.Write([]byte("+OK\r\n"))
					case "SUBSCRIBE":
						ch := "usage_queue"
						if len(parts) > 1 {
							ch = parts[1]
						}
						_, _ = fmt.Fprintf(c, "*3\r\n$9\r\nsubscribe\r\n$%d\r\n%s\r\n:1\r\n", len(ch), ch)
						// Keep connection idle until client closes on TrialHold / Stop.
						buf := make([]byte, 16)
						for {
							if _, rerr := c.Read(buf); rerr != nil {
								return
							}
						}
					case "PING":
						_, _ = c.Write([]byte("+PONG\r\n"))
					case "LPOP", "RPOP":
						_, _ = c.Write([]byte("*-1\r\n"))
					default:
						_, _ = c.Write([]byte("-ERR unknown command\r\n"))
					}
				}
			}(conn)
		}
	}()

	cfg := testConfig(t, "subscribe")
	cfg.PollInterval = 20 * time.Millisecond
	db := newTestStore(t)
	manager := NewManager(cfg, db)

	var obsMu sync.Mutex
	var observed []ObservationEvent
	manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
		obsMu.Lock()
		observed = append(observed, ev)
		obsMu.Unlock()
		return nil
	}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager.Start(ctx, RuntimeConfig{
		CPAUpstreamURL: "http://" + ln.Addr().String(),
		ManagementKey:  "secret",
		CollectorMode:  "subscribe",
		Queue:          "usage_queue",
		PollInterval:   20 * time.Millisecond,
	})
	defer func() {
		_ = manager.StopAndWait(context.Background())
	}()

	waitFor(t, func() bool {
		obsMu.Lock()
		defer obsMu.Unlock()
		return len(observed) >= 1
	})

	middleware.EngageProcessTrialHold()
	defer middleware.ReleaseProcessTrialHold()

	quiesceCtx, quiesceCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer quiesceCancel()
	start := time.Now()
	if err := manager.QuiesceForTrialHold(quiesceCtx); err != nil {
		t.Fatalf("QuiesceForTrialHold stalled under idle subscribe: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
		t.Fatalf("QuiesceForTrialHold took too long (%v) under subscribe", elapsed)
	}

	middleware.ReleaseProcessTrialHold()
	waitFor(t, func() bool {
		obsMu.Lock()
		defer obsMu.Unlock()
		return len(observed) >= 2 && observed[len(observed)-1].ForceGapAdvance
	})
}

func TestQuiesceForTrialHoldWaitsForPostPollObservationCallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	cfg := testConfig(t, "http")
	cfg.PollInterval = 20 * time.Millisecond
	db := newTestStore(t)
	manager := NewManager(cfg, db)

	enteredObserve := make(chan struct{})
	allowObserve := make(chan struct{})
	var once sync.Once
	manager.SetObservationCallbacks(func(_ context.Context, _ ObservationEvent) error {
		once.Do(func() {
			close(enteredObserve)
			<-allowObserve
		})
		return nil
	}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager.Start(ctx, RuntimeConfig{
		CPAUpstreamURL: srv.URL,
		ManagementKey:  "secret",
		CollectorMode:  "http",
		BatchSize:      10,
		PollInterval:   20 * time.Millisecond,
	})
	defer func() {
		_ = manager.StopAndWait(context.Background())
	}()

	select {
	case <-enteredObserve:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for onObserved")
	}

	middleware.EngageProcessTrialHold()
	defer middleware.ReleaseProcessTrialHold()

	quiesced := make(chan error, 1)
	go func() {
		qctx, qcancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer qcancel()
		quiesced <- manager.QuiesceForTrialHold(qctx)
	}()

	select {
	case err := <-quiesced:
		t.Fatalf("QuiesceForTrialHold returned early while post-poll observation callback still running: %v", err)
	case <-time.After(120 * time.Millisecond):
	}

	close(allowObserve)
	select {
	case err := <-quiesced:
		if err != nil {
			t.Fatalf("QuiesceForTrialHold failed after observation finished: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("QuiesceForTrialHold did not return after observation callback finished")
	}
}

func TestZeroPrefixUncertainPopAndStopAndWaitFlushPreserveSameSourceUncertainty(t *testing.T) {
	t.Run("zero_prefix_uncertain_pop_survives_restart_same_source_only", func(t *testing.T) {
		var hits atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if hits.Add(1) == 1 {
				hj, ok := w.(http.Hijacker)
				if !ok {
					t.Error("response writer not hijackable")
					return
				}
				conn, _, err := hj.Hijack()
				if err == nil {
					_ = conn.Close()
				}
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[]`))
		}))
		defer srv.Close()

		cfg := testConfig(t, "http")
		cfg.PollInterval = 20 * time.Millisecond
		db := newTestStore(t)
		manager := NewManager(cfg, db)
		runtimeCfg := RuntimeConfig{
			CPAUpstreamURL:          srv.URL,
			ManagementKey:           "secret",
			CollectorMode:           "http",
			BatchSize:               10,
			PollInterval:            20 * time.Millisecond,
			RetentionBudgetMS:       45_000,
			RetentionBudgetVerified: true,
		}
		sourceID := ComputeSourceID("http", runtimeCfg, cfg.Queue)
		client := httpqueue.New(srv.URL, "secret")
		obs := &pollRunObservationState{}
		err := manager.consumeHTTP(context.Background(), runtimeCfg, client, sourceID, 1, obs)
		if !httpqueue.IsUncertainPop(err) {
			t.Fatalf("expected uncertain POP error on dropped response, got %v", err)
		}
		other := manager.recoveredPollObservation(context.Background(), 0, runtimeCfg, "replacement-source")
		if other.hadPollError || other.unreplayedLoss {
			t.Fatalf("replacement source should not inherit zero-prefix uncertain POP: %+v", other)
		}
		same := manager.recoveredPollObservation(context.Background(), 0, runtimeCfg, sourceID)
		if !same.hadPollError || !same.unreplayedLoss || !manager.Status().SourceContinuityRisk {
			t.Fatalf("same source lost zero-prefix uncertain POP across restart: obs=%+v status=%+v", same, manager.Status())
		}
	})

	t.Run("stop_and_wait_flush_preserves_recovered_receipt_on_restart", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[]`))
		}))
		defer srv.Close()

		cfg := testConfig(t, "http")
		cfg.PollInterval = 20 * time.Millisecond
		db := newTestStore(t)
		manager := NewManager(cfg, db)
		runtimeCfg := RuntimeConfig{
			CPAUpstreamURL:          srv.URL,
			ManagementKey:           "secret",
			CollectorMode:           "http",
			BatchSize:               10,
			PollInterval:            20 * time.Millisecond,
			RetentionBudgetMS:       45_000,
			RetentionBudgetVerified: true,
		}
		sourceID := ComputeSourceID("http", runtimeCfg, cfg.Queue)
		payload := `{"timestamp":"2026-05-06T00:00:00Z","model":"ucr-stop-flush","endpoint":"POST /v1/chat/completions","input_tokens":10,"output_tokens":5}`
		cancelledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := manager.processItemsForRunWithOutcome(cancelledCtx, runtimeCfg, []string{payload}, sourceID, "http", true, nil); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected retained receipt on canceled ctx, got %v", err)
		}
		if err := manager.StopAndWait(context.Background()); err != nil {
			t.Fatalf("StopAndWait flush failed: %v", err)
		}
		if manager.Status().PendingItems != 0 {
			t.Fatalf("expected pending items flushed by StopAndWait: %+v", manager.Status())
		}

		var obsMu sync.Mutex
		var observed []ObservationEvent
		manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
			obsMu.Lock()
			observed = append(observed, ev)
			obsMu.Unlock()
			return nil
		}, nil)

		runCtx, runCancel := context.WithCancel(context.Background())
		defer runCancel()
		manager.Start(runCtx, runtimeCfg)
		defer func() {
			_ = manager.StopAndWait(context.Background())
		}()

		waitFor(t, func() bool {
			obsMu.Lock()
			defer obsMu.Unlock()
			return len(observed) >= 1
		})
		obsMu.Lock()
		first := observed[0]
		obsMu.Unlock()
		if !first.ForceGapAdvance {
			t.Fatalf("restarted same-source run dropped recoveredReceipt flushed by StopAndWait: %+v", first)
		}
	})
}

func TestEnsureReceiptCapacityBlocksPopWhilePendingReceiptExists(t *testing.T) {
	var pops atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pops.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	cfg := testConfig(t, "http")
	db := newTestStore(t)
	writer := &scriptDeadLetterWriter{
		Repository: db.DeadLetters,
		onCall: func(int64, context.Context, string, string) error {
			return deadletterrepo.ErrCommitUncertain
		},
	}
	db.DeadLetters = writer
	manager := NewManager(cfg, db)

	seedCtx, seedCancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer seedCancel()
	_ = manager.processItems(seedCtx, RuntimeConfig{}, []string{"not-json"})
	if !manager.hasPendingUsage() {
		t.Fatalf("expected pending receipt retained")
	}

	pollCtx, pollCancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer pollCancel()
	client := httpqueue.New(srv.URL, "secret")
	err := manager.consumeHTTP(pollCtx, RuntimeConfig{CPAUpstreamURL: srv.URL, ManagementKey: "secret", BatchSize: 10}, client, "src-cap", 1, &pollRunObservationState{})
	if err == nil {
		t.Fatal("expected consumeHTTP to fail closed while pending receipt is blocked")
	}
	if pops.Load() != 0 {
		t.Fatalf("consuming POP executed despite occupied pending receipt capacity: pops=%d", pops.Load())
	}
}

type collectorTestRoundTripFunc func(*http.Request) (*http.Response, error)

func (fn collectorTestRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return fn(r)
}

func TestRetainedPollRecoveryClearsHadPollErrorResumesHeartbeatCadenceFullBatchesAndStopFlush(t *testing.T) {
	var clock atomic.Int64
	clock.Store(10_000)

	type pollStep struct {
		nextNowMS int64 // clock value for the FOLLOWING poll's popStartedAtMS
		dialErr   bool
		body      string
	}
	eventJSON := func(id int) string {
		return fmt.Sprintf(`{"timestamp":"2026-05-06T00:00:%02dZ","model":"m-%d","endpoint":"POST /v1/chat/completions","input_tokens":1,"output_tokens":1}`, id, id)
	}
	// Note: consumeHTTP captures popStartedAtMS BEFORE client.Pop, so step i runs
	// with the clock set by step i-1 (initial clock = 10_000).
	steps := []pollStep{
		{nextNowMS: 10_500, dialErr: true},                                       // 1 @ 10_000: pre-pop transient error -> sets HadPollError
		{nextNowMS: 11_500, body: `[]`},                                          // 2 @ 10_500: recovery -> persists obs #0 (HadPollError=true, ForceGapAdvance=false)
		{nextNowMS: 12_500, body: `[]`},                                          // 3 @ 11_500: < 11.25s heartbeat -> must NOT persist
		{nextNowMS: 22_000, body: `[]`},                                          // 4 @ 12_500: < 11.25s heartbeat -> must NOT persist
		{nextNowMS: 35_000, body: `[` + eventJSON(1) + `,` + eventJSON(2) + `]`}, // 5 @ 22_000: full batch (>= batchSize=2, >= 11.25s) -> persists heartbeat #1
		{nextNowMS: 50_000, body: `[` + eventJSON(3) + `,` + eventJSON(4) + `]`}, // 6 @ 35_000: full batch -> persists heartbeat #2
		{nextNowMS: 65_000, body: `[` + eventJSON(5) + `,` + eventJSON(6) + `]`}, // 7 @ 50_000: full batch -> persists heartbeat #3
		{nextNowMS: 67_000, body: `[` + eventJSON(7) + `,` + eventJSON(8) + `]`}, // 8 @ 65_000: full batch (>54.5s total > 45s budget, no false gap!) -> persists heartbeat #4
		{nextNowMS: 68_000, body: `[]`},                                          // 9 @ 67_000: < 11.25s after 65_000 -> advances lastHealthyPollMS=67_000 without persisting
	}

	var stepIdx atomic.Int32
	finalPollServed := make(chan struct{})
	var doneOnce sync.Once
	httpClient := &http.Client{
		Transport: collectorTestRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			idx := int(stepIdx.Add(1)) - 1
			if idx >= len(steps) {
				<-r.Context().Done()
				return nil, r.Context().Err()
			}
			st := steps[idx]
			clock.Store(st.nextNowMS)
			if idx == len(steps)-1 {
				doneOnce.Do(func() { close(finalPollServed) })
			}
			if st.dialErr {
				return nil, errors.New("transient pre-pop dial error")
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Status:     "200 OK",
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(st.body)),
				Request:    r,
			}, nil
		}),
	}

	cfg := testConfig(t, "http")
	cfg.PollInterval = 250 * time.Millisecond
	cfg.BatchSize = 2
	db := newTestStore(t)
	manager := NewManager(cfg, db)
	manager.SetHTTPClient(httpClient)
	manager.SetNowFunc(clock.Load)

	var obsMu sync.Mutex
	var observed []ObservationEvent
	manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
		obsMu.Lock()
		observed = append(observed, ev)
		obsMu.Unlock()
		return nil
	}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager.Start(ctx, RuntimeConfig{
		CPAUpstreamURL:          "http://cpa.local",
		ManagementKey:           "secret",
		CollectorMode:           "http",
		BatchSize:               2,
		PollInterval:            250 * time.Millisecond,
		RetentionBudgetMS:       MaxRetainedQueueOutageMS,
		RetentionBudgetVerified: true,
	})

	select {
	case <-finalPollServed:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for poll steps to complete (reached %d/%d)", stepIdx.Load(), len(steps))
	}
	// Wait deterministically for step 9's recordRetainedPollSuccess + endPoll
	// to complete before stopping so the test never races with slow CI runners.
	waitDeadline := time.Now().Add(5 * time.Second)
	for {
		manager.activePollMu.Lock()
		active := manager.activePolls
		manager.activePollMu.Unlock()
		if active == 0 {
			break
		}
		if time.Now().After(waitDeadline) {
			t.Fatalf("timed out waiting for step 9 poll to finish (activePolls=%d)", active)
		}
		time.Sleep(time.Millisecond)
	}
	stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer stopCancel()
	if err := manager.StopAndWait(stopCtx); err != nil {
		t.Fatalf("StopAndWait: %v", err)
	}

	obsMu.Lock()
	got := append([]ObservationEvent(nil), observed...)
	obsMu.Unlock()

	// Expected persisted observations:
	// 0: recovery at 10_500 (HadPollError=true, ForceGapAdvance=false)
	// 1..4: full-batch heartbeats at 22_000, 35_000, 50_000, 65_000 (HadPollError=false, ForceGapAdvance=false)
	// 5: flushRetainedStop at 67_000 (HadPollError=false, ForceGapAdvance=false)
	// Crucially: steps 3 (11_500) and 4 (12_500) MUST NOT have persisted!
	wantTimes := []int64{10_500, 22_000, 35_000, 50_000, 65_000, 67_000}
	if len(got) != len(wantTimes) {
		t.Fatalf("observed count = %d, want %d; events=%+v", len(got), len(wantTimes), got)
	}
	for i, wantMS := range wantTimes {
		if got[i].ObservedAtMS != wantMS {
			t.Fatalf("observed[%d].ObservedAtMS = %d, want %d (all=%+v)", i, got[i].ObservedAtMS, wantMS, got)
		}
		if got[i].ForceGapAdvance {
			t.Fatalf("observed[%d] unexpectedly set ForceGapAdvance=true: %+v", i, got[i])
		}
		wantHadErr := i == 0
		if got[i].HadPollError != wantHadErr {
			t.Fatalf("observed[%d].HadPollError = %v, want %v", i, got[i].HadPollError, wantHadErr)
		}
	}
}

func TestConsumeHTTPResetsTickerAfterSlowBurstDrain(t *testing.T) {
	var pollCount atomic.Int32
	var step2DoneAt atomic.Int64
	step3Gap := make(chan time.Duration, 1)
	eventJSON := `[{"timestamp":"2026-05-06T00:00:01Z","model":"m-1","endpoint":"POST /v1/chat/completions","input_tokens":1,"output_tokens":1}]`
	httpClient := &http.Client{
		Transport: collectorTestRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch pollCount.Add(1) {
			case 1:
				// Sleep longer than PollInterval (150ms) during a full-batch burst so the
				// initial ticker has already buffered a stale tick before the queue drains.
				time.Sleep(180 * time.Millisecond)
				return &http.Response{
					StatusCode: http.StatusOK,
					Status:     "200 OK",
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(eventJSON)),
					Request:    r,
				}, nil
			case 2:
				step2DoneAt.Store(time.Now().UnixNano())
				return &http.Response{
					StatusCode: http.StatusOK,
					Status:     "200 OK",
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`[]`)),
					Request:    r,
				}, nil
			case 3:
				gap := time.Since(time.Unix(0, step2DoneAt.Load()))
				select {
				case step3Gap <- gap:
				default:
				}
				<-r.Context().Done()
				return nil, r.Context().Err()
			default:
				<-r.Context().Done()
				return nil, r.Context().Err()
			}
		}),
	}

	cfg := testConfig(t, "http")
	cfg.PollInterval = 150 * time.Millisecond
	cfg.BatchSize = 1
	db := newTestStore(t)
	manager := NewManager(cfg, db)
	manager.SetHTTPClient(httpClient)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager.Start(ctx, RuntimeConfig{
		CPAUpstreamURL: "http://cpa.local",
		ManagementKey:  "secret",
		CollectorMode:  "http",
		BatchSize:      1,
		PollInterval:   150 * time.Millisecond,
	})
	defer func() { _ = manager.StopAndWait(context.Background()) }()

	select {
	case gap := <-step3Gap:
		if gap < 100*time.Millisecond {
			t.Fatalf("post-burst idle poll fired after %v, want >= 100ms (stale ticker tick not reset)", gap)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for post-burst idle poll")
	}
}

func TestRunRESPDialFailureRespectsTrialHoldAndFencesDisconnectCallback(t *testing.T) {
	t.Run("trial_hold_active_skips_dial_and_error_callbacks", func(t *testing.T) {
		middleware.ReleaseProcessTrialHold()
		t.Cleanup(middleware.ReleaseProcessTrialHold)

		var dials atomic.Int32
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = ln.Close() }()
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				dials.Add(1)
				_ = c.Close()
			}
		}()

		middleware.EngageProcessTrialHold()
		db := newTestStore(t)
		cfg := testConfig(t, "resp")
		manager := NewManager(cfg, db)
		var firstPollErrs atomic.Int32
		var disconnects atomic.Int32
		manager.SetFirstPollErrorHandler(func(context.Context, uint64, string, error) {
			firstPollErrs.Add(1)
		})
		manager.SetObservationCallbacks(nil, func(context.Context, uint64, string) {
			disconnects.Add(1)
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          "http://" + ln.Addr().String(),
			ManagementKey:           "secret",
			CollectorMode:           "resp",
			RetentionBudgetMS:       0,
			RetentionBudgetVerified: true,
		})
		defer func() {
			middleware.ReleaseProcessTrialHold()
			_ = manager.StopAndWait(context.Background())
		}()

		time.Sleep(150 * time.Millisecond)
		if dials.Load() != 0 || firstPollErrs.Load() != 0 || disconnects.Load() != 0 {
			t.Fatalf("runRESP acted during trial hold: dials=%d firstPollErrs=%d disconnects=%d", dials.Load(), firstPollErrs.Load(), disconnects.Load())
		}
		qctx, qcancel := context.WithTimeout(context.Background(), time.Second)
		defer qcancel()
		if err := manager.QuiesceForTrialHold(qctx); err != nil {
			t.Fatalf("QuiesceForTrialHold failed during trial hold: %v", err)
		}

		middleware.ReleaseProcessTrialHold()
		waitFor(t, func() bool {
			return dials.Load() >= 1 && firstPollErrs.Load() >= 1
		})
	})

	t.Run("quiesce_waits_for_inflight_resp_dial_failure_disconnect_callback", func(t *testing.T) {
		middleware.ReleaseProcessTrialHold()
		t.Cleanup(middleware.ReleaseProcessTrialHold)

		// Grab and close a port so resp.DialContext fails immediately with connection refused.
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		closedAddr := ln.Addr().String()
		_ = ln.Close()

		db := newTestStore(t)
		cfg := testConfig(t, "resp")
		manager := NewManager(cfg, db)
		enteredDisconnect := make(chan struct{})
		allowDisconnect := make(chan struct{})
		var once sync.Once
		manager.SetObservationCallbacks(nil, func(context.Context, uint64, string) {
			once.Do(func() {
				close(enteredDisconnect)
				<-allowDisconnect
			})
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          "http://" + closedAddr,
			ManagementKey:           "secret",
			CollectorMode:           "resp",
			RetentionBudgetMS:       0,
			RetentionBudgetVerified: true,
		})
		defer func() {
			select {
			case <-allowDisconnect:
			default:
				close(allowDisconnect)
			}
			middleware.ReleaseProcessTrialHold()
			_ = manager.StopAndWait(context.Background())
		}()

		select {
		case <-enteredDisconnect:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for RESP dial failure disconnect callback")
		}

		middleware.EngageProcessTrialHold()
		quiesced := make(chan error, 1)
		go func() {
			qctx, qcancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer qcancel()
			quiesced <- manager.QuiesceForTrialHold(qctx)
		}()

		select {
		case err := <-quiesced:
			t.Fatalf("QuiesceForTrialHold returned early while RESP dial-failure disconnect callback was running: %v", err)
		case <-time.After(120 * time.Millisecond):
		}

		close(allowDisconnect)
		select {
		case err := <-quiesced:
			if err != nil {
				t.Fatalf("QuiesceForTrialHold failed after callback released: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("QuiesceForTrialHold did not finish after RESP disconnect callback released")
		}
	})
}

func TestReconcileBlockedDeadLetterWhileStoppedAndNonBlockedNoSpin(t *testing.T) {
	t.Run("stopped_exists_true_clears_pending_and_unblocks_quiesce", func(t *testing.T) {
		db := newTestStore(t)
		baseRepo := db.DeadLetters
		writer := &scriptDeadLetterWriter{
			Repository: baseRepo,
			onCall: func(call int64, ctx context.Context, payload string, errText string) error {
				return deadletterrepo.ErrCommitUncertain
			},
		}
		db.DeadLetters = writer
		manager := NewManager(testConfig(t, "http"), db)

		seedCtx, seedCancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
		defer seedCancel()
		_ = manager.processItems(seedCtx, RuntimeConfig{}, []string{"not-json"})
		if !manager.hasPendingUsage() || !manager.Status().PersistenceBlocked {
			t.Fatalf("expected stopped blocked pending receipt: hasPending=%v status=%+v", manager.hasPendingUsage(), manager.Status())
		}
		if err := manager.QuiesceForTrialHold(context.Background()); err == nil {
			t.Fatal("expected QuiesceForTrialHold to fail while blocked pending receipt exists")
		}

		// Simulate the row having actually committed behind the uncertain error.
		_, parseErr := usage.NormalizeRaw([]byte("not-json"))
		if err := baseRepo.Insert(context.Background(), "not-json", parseErr.Error()); err != nil {
			t.Fatalf("insert committed dead letter: %v", err)
		}

		outcome, err := manager.ReconcileBlockedDeadLetter(context.Background(), false)
		if err != nil || !outcome.Reconciled || outcome.StillBlocked || outcome.Retried {
			t.Fatalf("stopped reconcile exists=true: outcome=%+v err=%v", outcome, err)
		}
		st := manager.Status()
		if manager.hasPendingUsage() || st.PendingItems != 0 || st.PersistenceBlocked || st.DeadLetters != 1 {
			t.Fatalf("expected cleared pending state after stopped reconcile: hasPending=%v status=%+v", manager.hasPendingUsage(), st)
		}
		if err := manager.QuiesceForTrialHold(context.Background()); err != nil {
			t.Fatalf("QuiesceForTrialHold should unblock after stopped reconcile: %v", err)
		}
	})

	t.Run("stopped_allow_replay_persists_dead_letter_and_reports_reblock_without_hanging", func(t *testing.T) {
		db := newTestStore(t)
		baseRepo := db.DeadLetters
		writer := &scriptDeadLetterWriter{
			Repository: baseRepo,
			onCall: func(call int64, ctx context.Context, payload string, errText string) error {
				if call <= 2 {
					return deadletterrepo.ErrCommitUncertain
				}
				return baseRepo.Insert(ctx, payload, errText)
			},
		}
		db.DeadLetters = writer
		manager := NewManager(testConfig(t, "http"), db)

		seedCtx, seedCancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
		defer seedCancel()
		_ = manager.processItems(seedCtx, RuntimeConfig{}, []string{"not-json"})

		probe, err := manager.ReconcileBlockedDeadLetter(context.Background(), false)
		if err != nil || !probe.StillBlocked || probe.Reconciled || probe.Retried || writer.callCount() != 1 {
			t.Fatalf("read-only probe while stopped: probe=%+v calls=%d err=%v", probe, writer.callCount(), err)
		}

		// First replay hits ErrCommitUncertain again: must return promptly with StillBlocked=true and error.
		reblockCtx, reblockCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer reblockCancel()
		reblock, err := manager.ReconcileBlockedDeadLetter(reblockCtx, true)
		if !errors.Is(err, deadletterrepo.ErrCommitUncertain) || !reblock.Retried || !reblock.StillBlocked || writer.callCount() != 2 {
			t.Fatalf("reblocked replay: outcome=%+v calls=%d err=%v", reblock, writer.callCount(), err)
		}
		if !manager.Status().PersistenceBlocked || !manager.hasPendingUsage() {
			t.Fatalf("expected still blocked after reblocked replay: status=%+v hasPending=%v", manager.Status(), manager.hasPendingUsage())
		}

		// Second replay succeeds and persists the dead letter to SQLite.
		retry, err := manager.ReconcileBlockedDeadLetter(context.Background(), true)
		if err != nil || !retry.Retried || retry.StillBlocked || writer.callCount() != 3 {
			t.Fatalf("successful replay while stopped: outcome=%+v calls=%d err=%v", retry, writer.callCount(), err)
		}
		st := manager.Status()
		_, deadLetters, err := db.Counts(context.Background())
		if err != nil || deadLetters != 1 || st.DeadLetters != 1 || st.PendingItems != 0 || st.PersistenceBlocked || manager.hasPendingUsage() {
			t.Fatalf("unexpected state after stopped replay: db=%d status=%+v hasPending=%v err=%v", deadLetters, st, manager.hasPendingUsage(), err)
		}
	})

	t.Run("non_blocked_persist_does_not_spin_until_ctx_expires", func(t *testing.T) {
		db := newTestStore(t)
		manager := NewManager(testConfig(t, "http"), db)
		manager.lockPending()
		defer manager.unlockPending()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		start := time.Now()
		outcome, err := manager.ReconcileBlockedDeadLetter(ctx, false)
		elapsed := time.Since(start)
		if err != nil || outcome != (DeadLetterReconciliation{}) {
			t.Fatalf("non-blocked reconcile = %+v err=%v, want empty outcome and nil error", outcome, err)
		}
		if elapsed > 200*time.Millisecond {
			t.Fatalf("ReconcileBlockedDeadLetter spun for %v on non-blocked pendingMu holder", elapsed)
		}
	})

	t.Run("concurrent_stopped_reconcile_waits_for_pending_lock", func(t *testing.T) {
		db := newTestStore(t)
		baseRepo := db.DeadLetters
		probeEntered := make(chan struct{})
		releaseProbe := make(chan struct{})
		var probeCalls atomic.Int32
		writer := &scriptDeadLetterWriter{
			Repository: baseRepo,
			onCall: func(call int64, ctx context.Context, payload string, errText string) error {
				if call == 1 {
					return deadletterrepo.ErrCommitUncertain
				}
				return baseRepo.Insert(ctx, payload, errText)
			},
		}
		db.DeadLetters = writer
		manager := NewManager(testConfig(t, "http"), db)

		seedCtx, seedCancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
		defer seedCancel()
		_ = manager.processItems(seedCtx, RuntimeConfig{}, []string{"not-json"})
		if !manager.hasPendingUsage() || !manager.Status().PersistenceBlocked {
			t.Fatalf("expected stopped blocked pending receipt: hasPending=%v status=%+v", manager.hasPendingUsage(), manager.Status())
		}

		writer.mu.Lock()
		writer.onExistsAfterID = func(ctx context.Context, afterID int64, payload string, errText string) (bool, error) {
			if probeCalls.Add(1) == 1 {
				close(probeEntered)
				select {
				case <-releaseProbe:
				case <-ctx.Done():
					return false, ctx.Err()
				}
			}
			return baseRepo.ExistsAfterID(ctx, afterID, payload, errText)
		}
		writer.mu.Unlock()

		type reconcileRes struct {
			outcome DeadLetterReconciliation
			err     error
		}
		callerARes := make(chan reconcileRes, 1)
		go func() {
			out, err := manager.ReconcileBlockedDeadLetter(context.Background(), false)
			callerARes <- reconcileRes{outcome: out, err: err}
		}()
		select {
		case <-probeEntered:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for caller A to enter probeDeadLetterCommitted")
		}

		callerBRes := make(chan reconcileRes, 1)
		go func() {
			out, err := manager.ReconcileBlockedDeadLetter(context.Background(), true)
			callerBRes <- reconcileRes{outcome: out, err: err}
		}()
		select {
		case res := <-callerBRes:
			close(releaseProbe)
			t.Fatalf("caller B returned prematurely while caller A held pendingMu: outcome=%+v err=%v", res.outcome, res.err)
		case <-time.After(50 * time.Millisecond):
		}

		close(releaseProbe)
		resA := <-callerARes
		if resA.err != nil || !resA.outcome.StillBlocked || resA.outcome.Reconciled || resA.outcome.Retried {
			t.Fatalf("caller A probe while stopped: outcome=%+v err=%v", resA.outcome, resA.err)
		}
		select {
		case resB := <-callerBRes:
			if resB.err != nil || !resB.outcome.Retried || resB.outcome.StillBlocked {
				t.Fatalf("caller B replay after caller A released pendingMu: outcome=%+v err=%v", resB.outcome, resB.err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for caller B to complete replay")
		}
		_, deadLetters, err := db.Counts(context.Background())
		if err != nil || deadLetters != 1 || manager.hasPendingUsage() || manager.Status().PersistenceBlocked {
			t.Fatalf("expected persisted dead letter and cleared state: db=%d hasPending=%v status=%+v err=%v", deadLetters, manager.hasPendingUsage(), manager.Status(), err)
		}
	})
}

func TestConsumeSubscribeMidFrameTimeoutPoisonsAndForcesReconnectWithoutPing(t *testing.T) {
	var connections atomic.Int32
	var pingOnFirstConn atomic.Bool
	payload := `{"timestamp":"2026-05-06T00:00:00Z","model":"sub-reconnected","endpoint":"POST /v1/chat/completions","input_tokens":5,"output_tokens":3}`

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			connNum := connections.Add(1)
			go func(c net.Conn, num int32) {
				defer func() { _ = c.Close() }()
				br := bufio.NewReader(c)
				for {
					line, err := readRESPCommand(br)
					if err != nil {
						return
					}
					parts := strings.Fields(line)
					if len(parts) == 0 {
						return
					}
					switch strings.ToUpper(parts[0]) {
					case "AUTH":
						_, _ = c.Write([]byte("+OK\r\n"))
					case "SUBSCRIBE":
						ch := "usage_queue"
						if len(parts) > 1 {
							ch = parts[1]
						}
						_, _ = fmt.Fprintf(c, "*3\r\n$9\r\nsubscribe\r\n$%d\r\n%s\r\n:1\r\n", len(ch), ch)
						if num == 1 {
							// Write partial RESP frame and stall past the read window.
							_, _ = c.Write([]byte("*3\r\n$7\r\nmessage\r\n$5\r\nusage\r\n$40\r\n{\"partial\""))
							// Observe if client wrongly sends PING on the desynchronized stream.
							buf := make([]byte, 64)
							for {
								n, rerr := c.Read(buf)
								if n > 0 && strings.Contains(strings.ToUpper(string(buf[:n])), "PING") {
									pingOnFirstConn.Store(true)
								}
								if rerr != nil {
									return
								}
							}
						}
						_, _ = fmt.Fprintf(c, "*3\r\n$7\r\nmessage\r\n$%d\r\n%s\r\n$%d\r\n%s\r\n", len(ch), ch, len(payload), payload)
						buf := make([]byte, 16)
						for {
							if _, rerr := c.Read(buf); rerr != nil {
								return
							}
						}
					case "PING":
						_, _ = c.Write([]byte("+PONG\r\n"))
					case "LPOP", "RPOP":
						_, _ = c.Write([]byte("*-1\r\n"))
					default:
						_, _ = c.Write([]byte("-ERR unknown command\r\n"))
					}
				}
			}(conn, connNum)
		}
	}()

	cfg := testConfig(t, "subscribe")
	cfg.PollInterval = 40 * time.Millisecond
	db := newTestStore(t)
	manager := NewManager(cfg, db)
	// Keep needsRunningProof true so consumeSubscribe uses PollInterval as its read window.
	manager.SetRunningRunHandler(func(context.Context, uint64, RuntimeConfig) bool { return false })
	var disconnects atomic.Int32
	manager.SetObservationCallbacks(nil, func(context.Context, uint64, string) {
		disconnects.Add(1)
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager.Start(ctx, RuntimeConfig{
		CPAUpstreamURL: "http://" + ln.Addr().String(),
		ManagementKey:  "secret",
		CollectorMode:  "subscribe",
		Queue:          "usage_queue",
		PollInterval:   40 * time.Millisecond,
	})
	defer func() {
		_ = manager.StopAndWait(context.Background())
	}()

	waitFor(t, func() bool {
		events, _, err := db.Counts(context.Background())
		return err == nil && events == 1
	})
	if pingOnFirstConn.Load() {
		t.Fatal("consumeSubscribe sent PING on a poisoned mid-frame timeout stream")
	}
	if connections.Load() < 2 || disconnects.Load() < 1 {
		t.Fatalf("expected reconnect and disconnect notification after mid-frame timeout: conns=%d disconnects=%d", connections.Load(), disconnects.Load())
	}
}

func TestPartialPrefixUncertainPopPreservesRecoveredReceiptAcrossRestart(t *testing.T) {
	payload := `{"timestamp":"2026-05-06T00:00:00Z","model":"ucr-partial-restart","endpoint":"POST /v1/chat/completions","input_tokens":10,"output_tokens":5}`

	t.Run("http", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[` + payload + `,{"model":"truncated`))
		}))
		defer srv.Close()

		db := newTestStore(t)
		manager := NewManager(testConfig(t, "http"), db)
		runtimeCfg := RuntimeConfig{
			CPAUpstreamURL:          srv.URL,
			ManagementKey:           "secret",
			CollectorMode:           "http",
			BatchSize:               10,
			RetentionBudgetMS:       MaxRetainedQueueOutageMS,
			RetentionBudgetVerified: true,
		}
		sourceID := ComputeSourceID("http", runtimeCfg, "")
		client := httpqueue.New(srv.URL, "secret")
		obs := &pollRunObservationState{}
		err := manager.consumeHTTP(context.Background(), runtimeCfg, client, sourceID, 1, obs)
		if !httpqueue.IsUncertainPop(err) {
			t.Fatalf("expected uncertain POP error, got %v", err)
		}
		if manager.Status().PendingItems != 0 {
			t.Fatalf("expected partial prefix persisted cleanly, status=%+v", manager.Status())
		}
		events, _, err := db.Counts(context.Background())
		if err != nil || events != 1 {
			t.Fatalf("expected 1 persisted prefix event, got %d err=%v", events, err)
		}
		other := manager.recoveredPollObservation(context.Background(), 0, runtimeCfg, "different-source")
		if other.unreplayedLoss || other.hadPollError {
			t.Fatalf("unrelated source inherited partial-prefix uncertainty: %+v", other)
		}
		same := manager.recoveredPollObservation(context.Background(), 0, runtimeCfg, sourceID)
		if !same.unreplayedLoss || !same.hadPollError || !manager.Status().SourceContinuityRisk {
			t.Fatalf("same source lost partial-prefix uncertainty across restart: obs=%+v status=%+v", same, manager.Status())
		}
	})

	t.Run("resp", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = ln.Close() }()
		go func() {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer func() { _ = conn.Close() }()
			br := bufio.NewReader(conn)
			_, _ = readRESPCommand(br)
			_, _ = fmt.Fprintf(conn, "*2\r\n$%d\r\n%s\r\n$10\r\npartial", len(payload), payload)
		}()

		db := newTestStore(t)
		manager := NewManager(testConfig(t, "resp"), db)
		runtimeCfg := RuntimeConfig{
			CPAUpstreamURL:          "http://" + ln.Addr().String(),
			ManagementKey:           "secret",
			CollectorMode:           "resp",
			BatchSize:               10,
			RetentionBudgetMS:       MaxRetainedQueueOutageMS,
			RetentionBudgetVerified: true,
		}
		sourceID := ComputeSourceID("resp", runtimeCfg, "usage")
		client, err := resp.Dial("http://"+ln.Addr().String(), false)
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		obs := &pollRunObservationState{}
		err = manager.consumeRESP(context.Background(), runtimeCfg, client, "usage", "right", sourceID, 1, obs)
		if !resp.IsUncertainPop(err) {
			t.Fatalf("expected uncertain RESP POP error, got %v", err)
		}
		if manager.Status().PendingItems != 0 {
			t.Fatalf("expected RESP partial prefix persisted cleanly, status=%+v", manager.Status())
		}
		same := manager.recoveredPollObservation(context.Background(), 0, runtimeCfg, sourceID)
		if !same.unreplayedLoss || !same.hadPollError || !manager.Status().SourceContinuityRisk {
			t.Fatalf("same RESP source lost partial-prefix uncertainty across restart: obs=%+v status=%+v", same, manager.Status())
		}
	})
}

func TestBlockedDeadLetterInvokesOnBusyAndPreservesPersistenceBlockedOnCancel(t *testing.T) {
	t.Run("blocked_dead_letter_triggers_onBusy_and_fresh_drain_recovery", func(t *testing.T) {
		var clock atomic.Int64
		clock.Store(10_000)
		var pops atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if pops.Add(1) == 1 {
				_, _ = w.Write([]byte(`["not-json"]`))
				return
			}
			_, _ = w.Write([]byte(`[]`))
		}))
		defer srv.Close()

		db := newTestStore(t)
		baseRepo := db.DeadLetters
		writer := &scriptDeadLetterWriter{
			Repository: baseRepo,
			onCall: func(call int64, ctx context.Context, payload string, errText string) error {
				if call == 1 {
					return deadletterrepo.ErrCommitUncertain
				}
				return baseRepo.Insert(ctx, payload, errText)
			},
		}
		db.DeadLetters = writer

		cfg := testConfig(t, "http")
		cfg.PollInterval = 15 * time.Millisecond
		manager := NewManager(cfg, db)
		manager.SetNowFunc(clock.Load)

		var obsMu sync.Mutex
		var observed []ObservationEvent
		manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
			obsMu.Lock()
			observed = append(observed, ev)
			obsMu.Unlock()
			return nil
		}, nil)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          srv.URL,
			ManagementKey:           "secret",
			CollectorMode:           "http",
			BatchSize:               10,
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       1_000,
			RetentionBudgetVerified: true,
		})
		defer func() {
			_ = manager.StopAndWait(context.Background())
		}()

		waitFor(t, func() bool {
			return manager.Status().PersistenceBlocked
		})
		// Advance clock past 1s budget while blocked, then reconcile with replay.
		clock.Store(20_000)
		retry, err := manager.ReconcileBlockedDeadLetter(ctx, true)
		if err != nil || !retry.Retried || retry.StillBlocked {
			t.Fatalf("ReconcileBlockedDeadLetter: %+v err=%v", retry, err)
		}

		waitFor(t, func() bool {
			obsMu.Lock()
			defer obsMu.Unlock()
			return len(observed) >= 1
		})
		obsMu.Lock()
		first := observed[0]
		obsMu.Unlock()
		if first.ObservedAtMS != 20_000 || !first.ForceGapAdvance || !first.HadPollError {
			t.Fatalf("blocked dead letter recovery reused stale poll timestamp or missed onBusy recovery: %+v", first)
		}
	})

	t.Run("cancelled_dead_letter_uncertain_keeps_persistence_blocked_true", func(t *testing.T) {
		db := newTestStore(t)
		baseRepo := db.DeadLetters
		ctx, cancel := context.WithCancel(context.Background())
		writer := &scriptDeadLetterWriter{
			Repository: baseRepo,
			onCall: func(call int64, _ context.Context, _ string, _ string) error {
				cancel()
				return deadletterrepo.ErrCommitUncertain
			},
		}
		db.DeadLetters = writer
		manager := NewManager(testConfig(t, "http"), db)
		err := manager.processItems(ctx, RuntimeConfig{}, []string{"not-json"})
		if err == nil {
			t.Fatal("expected cancellation error on dead-letter uncertain commit")
		}
		st := manager.Status()
		if !st.PersistenceBlocked || !strings.Contains(st.LastPersistError, "reconciliation") {
			t.Fatalf("expected PersistenceBlocked=true after cancellation during deadLetterUncertain: %+v", st)
		}
	})
}

func TestSupersededOrStoppedNotifyObservedDoesNotClearActiveRecoveredReceipt(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	db := newTestStore(t)
	cfg := testConfig(t, "http")
	cfg.PollInterval = 15 * time.Millisecond
	manager := NewManager(cfg, db)

	runtimeCfg := RuntimeConfig{
		CPAUpstreamURL:          srv.URL,
		ManagementKey:           "secret",
		CollectorMode:           "http",
		BatchSize:               10,
		PollInterval:            15 * time.Millisecond,
		RetentionBudgetMS:       MaxRetainedQueueOutageMS,
		RetentionBudgetVerified: true,
	}
	sourceID := ComputeSourceID("http", runtimeCfg, "")

	enteredRun1Obs := make(chan struct{})
	allowRun1Obs := make(chan struct{})
	var run1Once sync.Once
	manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
		if ev.RunID == 1 {
			run1Once.Do(func() {
				close(enteredRun1Obs)
				<-allowRun1Obs
			})
		}
		return nil
	}, nil)

	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	manager.Start(ctx1, runtimeCfg)
	defer func() {
		select {
		case <-allowRun1Obs:
		default:
			close(allowRun1Obs)
		}
		_ = manager.StopAndWait(context.Background())
	}()

	select {
	case <-enteredRun1Obs:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for run 1 onObserved")
	}

	// Supersede run 1 with a stopped state + recovered receipt, then release run 1's callback.
	manager.Stop()
	manager.recordUncertainPop(sourceID, "http", 10_000)
	close(allowRun1Obs)

	// Also simulate a late superseded run calling recordRetainedPollSuccess directly.
	staleObs := &pollRunObservationState{}
	manager.recordRetainedPollSuccess(ctx1, 1, "http", runtimeCfg, sourceID, staleObs, 11_000, 0, false)

	// The recovered receipt must still be intact for the next active run!
	recovered := manager.recoveredPollObservation(context.Background(), 0, runtimeCfg, sourceID)
	if !recovered.unreplayedLoss || !recovered.hadPollError {
		t.Fatalf("superseded/stopped notifyObserved cleared recoveredReceipt: %+v", recovered)
	}
}

type raceSafeUsageHandler struct {
	mu     sync.Mutex
	events []usage.Event
}

func (h *raceSafeUsageHandler) HandleUsageEvents(_ context.Context, _ RuntimeConfig, events []usage.Event) {
	h.mu.Lock()
	h.events = append(h.events, events...)
	h.mu.Unlock()
}

func (h *raceSafeUsageHandler) Count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.events)
}

func (h *raceSafeUsageHandler) RequestIDs() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	ids := make([]string, 0, len(h.events))
	for _, ev := range h.events {
		ids = append(ids, ev.RequestID)
	}
	return ids
}

func TestSubscribeFirstSubscribesThenDrainsBacklogOnSecondConnBeforeNotifyObserved(t *testing.T) {
	srv := testutil.NewMockRESPServer(t, testutil.MockRESPOptions{
		ExpectedKey: "secret",
	})
	ev1 := `{"request_id":"sub-drain-1","timestamp":"2026-05-06T00:00:01Z","provider":"openai","model":"gpt-4o","api_key":"sk-1","input_tokens":10,"output_tokens":5}`
	ev2 := `{"request_id":"sub-drain-2","timestamp":"2026-05-06T00:00:02Z","provider":"openai","model":"gpt-4o","api_key":"sk-1","input_tokens":20,"output_tokens":10}`
	srv.Enqueue(ev1, ev2)

	db := newTestStore(t)
	usageHandler := &raceSafeUsageHandler{}
	cfg := testConfig(t, "subscribe")
	manager := NewManager(cfg, db)
	manager.SetUsageEventHandler(usageHandler)

	observedCh := make(chan ObservationEvent, 4)
	var obsMu sync.Mutex
	var observedAtPopLen int
	var observedCmds []string
	manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
		obsMu.Lock()
		observedAtPopLen = len(srv.PopCalls())
		observedCmds = srv.Commands()
		obsMu.Unlock()
		observedCh <- ev
		return nil
	}, nil)

	runtimeCfg := RuntimeConfig{
		CPAUpstreamURL:          srv.URL(),
		ManagementKey:           "secret",
		CollectorMode:           "subscribe",
		Queue:                   "usage",
		PopSide:                 "left",
		BatchSize:               10,
		PollInterval:            50 * time.Millisecond,
		RetentionBudgetMS:       MaxRetainedQueueOutageMS,
		RetentionBudgetVerified: true,
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager.Start(ctx, runtimeCfg)
	defer func() { _ = manager.StopAndWait(context.Background()) }()

	var ev ObservationEvent
	select {
	case ev = <-observedCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for initial subscribe observation")
	}
	if ev.Transport != "subscribe" || !ev.RetainedQueue || ev.ForceGapAdvance {
		t.Fatalf("unexpected initial observation event: %+v", ev)
	}
	obsMu.Lock()
	popLenBeforeObs := observedAtPopLen
	cmdsBeforeObs := append([]string(nil), observedCmds...)
	obsMu.Unlock()
	if popLenBeforeObs == 0 {
		t.Fatalf("expected conn2 LPOP drain BEFORE notifyObserved, cmds=%v", cmdsBeforeObs)
	}
	subCalls := srv.SubCalls()
	popCalls := srv.PopCalls()
	if len(subCalls) == 0 || len(popCalls) == 0 {
		t.Fatalf("expected subCalls and popCalls, got sub=%v pop=%v", subCalls, popCalls)
	}
	if subCalls[0].ConnID == popCalls[0].ConnID {
		t.Fatalf("drain MUST happen on separate conn2, got same ConnID=%d", subCalls[0].ConnID)
	}
	subIdx, popIdx := -1, -1
	for i, c := range cmdsBeforeObs {
		if c == "SUBSCRIBE" && subIdx == -1 {
			subIdx = i
		}
		if (c == "LPOP" || c == "RPOP") && popIdx == -1 {
			popIdx = i
		}
	}
	if subIdx == -1 || popIdx == -1 || popIdx <= subIdx {
		t.Fatalf("expected SUBSCRIBE before LPOP/RPOP before notifyObserved, cmds=%v", cmdsBeforeObs)
	}
	if srv.QueueLen() != 0 {
		t.Fatalf("expected drained queue to be empty, remaining=%d", srv.QueueLen())
	}
	if got := usageHandler.Count(); got < 2 {
		t.Fatalf("expected 2 drained usage events persisted, got %d", got)
	}

	// Live publish after subscription must also be persisted.
	ev3 := `{"request_id":"sub-live-3","timestamp":"2026-05-06T00:00:03Z","provider":"openai","model":"gpt-4o","api_key":"sk-1","input_tokens":30,"output_tokens":15}`
	if n := srv.Publish("usage", ev3); n == 0 {
		t.Fatal("expected at least 1 active subscriber for live publish")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if usageHandler.Count() >= 3 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := usageHandler.Count(); got < 3 {
		t.Fatalf("expected live published event persisted (count=%d)", got)
	}
}

func TestSubscribeTrialHoldContinuityVsFailClosedReconnect(t *testing.T) {
	t.Run("clean_trial_hold_same_incarnation_clean_drain_within_budget_keeps_continuity", func(t *testing.T) {
		middleware.SetProcessTrialHoldGate(nil)
		middleware.ReleaseProcessTrialHold()
		defer middleware.ReleaseProcessTrialHold()

		srv := testutil.NewMockRESPServer(t, testutil.MockRESPOptions{ExpectedKey: "secret"})
		db := newTestStore(t)
		usageHandler := &raceSafeUsageHandler{}
		manager := NewManager(testConfig(t, "subscribe"), db)
		manager.SetUsageEventHandler(usageHandler)
		manager.SetRuntimeIncarnationFunc(func(context.Context) (string, bool) {
			return "inc-1", true
		})

		observedCh := make(chan ObservationEvent, 8)
		gapCh := make(chan string, 4)
		manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
			observedCh <- ev
			return nil
		}, func(_ context.Context, _ uint64, transport string) {
			gapCh <- transport
		})

		runtimeCfg := RuntimeConfig{
			CPAUpstreamURL:          srv.URL(),
			ManagementKey:           "secret",
			CollectorMode:           "subscribe",
			Queue:                   "usage",
			PopSide:                 "left",
			BatchSize:               10,
			PollInterval:            25 * time.Millisecond,
			RetentionBudgetMS:       45_000,
			RetentionBudgetVerified: true,
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, runtimeCfg)
		defer func() { _ = manager.StopAndWait(context.Background()) }()

		first := <-observedCh
		if first.ForceGapAdvance {
			t.Fatalf("initial event ForceGapAdvance=true: %+v", first)
		}

		// Engage TrialHold: clean disconnect must NOT trigger gap immediately.
		middleware.EngageProcessTrialHold()
		if err := manager.QuiesceForTrialHold(context.Background()); err != nil {
			t.Fatalf("QuiesceForTrialHold: %v", err)
		}
		select {
		case r := <-gapCh:
			t.Fatalf("clean TrialHold disconnect unexpectedly fired onUnreplayedDisconnect (%q)", r)
		case <-time.After(80 * time.Millisecond):
		}

		// Enqueue backlog item during hold, then release TrialHold.
		srv.Enqueue(`{"request_id":"hold-backlog-1","timestamp":"2026-05-06T00:00:05Z","provider":"openai","model":"gpt-4o","api_key":"sk-1","input_tokens":5,"output_tokens":2}`)
		middleware.ReleaseProcessTrialHold()

		var reconn ObservationEvent
		select {
		case reconn = <-observedCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for TrialHold reconnect observation")
		}
		if !reconn.RetainedQueue || reconn.ForceGapAdvance {
			t.Fatalf("clean TrialHold reconnect should preserve continuity, got %+v", reconn)
		}
		select {
		case r := <-gapCh:
			t.Fatalf("unexpected gap on clean TrialHold reconnect: %q", r)
		default:
		}
	})

	t.Run("incarnation_change_across_trial_hold_forces_gap_advance", func(t *testing.T) {
		middleware.SetProcessTrialHoldGate(nil)
		middleware.ReleaseProcessTrialHold()
		defer middleware.ReleaseProcessTrialHold()

		srv := testutil.NewMockRESPServer(t, testutil.MockRESPOptions{ExpectedKey: "secret"})
		db := newTestStore(t)
		manager := NewManager(testConfig(t, "subscribe"), db)
		var inc atomic.Int32
		inc.Store(1)
		manager.SetRuntimeIncarnationFunc(func(context.Context) (string, bool) {
			return fmt.Sprintf("inc-%d", inc.Load()), true
		})

		observedCh := make(chan ObservationEvent, 8)
		manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
			observedCh <- ev
			return nil
		}, nil)

		runtimeCfg := RuntimeConfig{
			CPAUpstreamURL:          srv.URL(),
			ManagementKey:           "secret",
			CollectorMode:           "subscribe",
			Queue:                   "usage",
			PopSide:                 "left",
			BatchSize:               10,
			PollInterval:            25 * time.Millisecond,
			RetentionBudgetMS:       45_000,
			RetentionBudgetVerified: true,
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, runtimeCfg)
		defer func() { _ = manager.StopAndWait(context.Background()) }()

		<-observedCh
		middleware.EngageProcessTrialHold()
		if err := manager.QuiesceForTrialHold(context.Background()); err != nil {
			t.Fatalf("QuiesceForTrialHold: %v", err)
		}
		inc.Store(2)
		middleware.ReleaseProcessTrialHold()

		select {
		case reconn := <-observedCh:
			if !reconn.ForceGapAdvance {
				t.Fatalf("incarnation change MUST fail closed with ForceGapAdvance, got %+v", reconn)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for reconnect after incarnation change")
		}
	})

	t.Run("unexpected_disconnect_and_uncertain_conn2_drain_both_fail_closed", func(t *testing.T) {
		middleware.SetProcessTrialHoldGate(nil)
		middleware.ReleaseProcessTrialHold()
		defer middleware.ReleaseProcessTrialHold()

		srv := testutil.NewMockRESPServer(t, testutil.MockRESPOptions{ExpectedKey: "secret"})
		db := newTestStore(t)
		manager := NewManager(testConfig(t, "subscribe"), db)
		manager.SetRuntimeIncarnationFunc(func(context.Context) (string, bool) {
			return "inc-1", true
		})

		observedCh := make(chan ObservationEvent, 8)
		manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
			observedCh <- ev
			return nil
		}, nil)

		runtimeCfg := RuntimeConfig{
			CPAUpstreamURL:          srv.URL(),
			ManagementKey:           "secret",
			CollectorMode:           "subscribe",
			Queue:                   "usage",
			PopSide:                 "left",
			BatchSize:               10,
			PollInterval:            25 * time.Millisecond,
			RetentionBudgetMS:       45_000,
			RetentionBudgetVerified: true,
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, runtimeCfg)
		defer func() { _ = manager.StopAndWait(context.Background()) }()

		<-observedCh
		// Unexpected subscriber EOF (not TrialHold): must force gap on reconnect.
		srv.DropSubscribers()
		select {
		case reconn := <-observedCh:
			if !reconn.ForceGapAdvance {
				t.Fatalf("unexpected disconnect MUST set ForceGapAdvance=true, got %+v", reconn)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for reconnect after unexpected disconnect")
		}

		// Clean TrialHold, then conn2 drops mid-LPOP once: must record uncertain pop & fail closed on recovery!
		popsBefore := len(srv.PopCalls())
		middleware.EngageProcessTrialHold()
		if err := manager.QuiesceForTrialHold(context.Background()); err != nil {
			t.Fatalf("QuiesceForTrialHold: %v", err)
		}
		srv.SetDropMidPop(true)
		middleware.ReleaseProcessTrialHold()

		waitFor(t, func() bool {
			return len(srv.PopCalls()) > popsBefore
		})
		srv.SetDropMidPop(false)

		select {
		case reconn := <-observedCh:
			if !reconn.ForceGapAdvance {
				t.Fatalf("uncertain conn2 pop under TrialHold MUST set ForceGapAdvance=true, got %+v", reconn)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for reconnect after mid-pop drop")
		}
	})
}

func TestExternalAutoModeErrorClassificationAndCleanBoundaryPromote(t *testing.T) {
	t.Run("class1_auth_refusal_stops_immediately_without_http_fallback_or_retry", func(t *testing.T) {
		var httpHits atomic.Int32
		srv := testutil.NewDualProtoCPAServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			httpHits.Add(1)
			http.NotFound(w, r)
		}), testutil.MockRESPOptions{
			ExpectedKey:     "secret",
			PreAuthGreeting: "-ERR remote management disabled",
		})

		db := newTestStore(t)
		manager := NewManager(testConfig(t, "auto"), db)
		manager.SetSubscribeRetryDelays([]time.Duration{5 * time.Millisecond, 5 * time.Millisecond, 5 * time.Millisecond})
		authRefusedCh := make(chan struct{}, 2)
		manager.SetAuthRejectionHandler(func() {
			select {
			case authRefusedCh <- struct{}{}:
			default:
			}
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          srv.URL(),
			ManagementKey:           "secret",
			CollectorMode:           "auto",
			Queue:                   "usage",
			PopSide:                 "left",
			BatchSize:               10,
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       45_000,
			RetentionBudgetVerified: true,
		})
		defer func() { _ = manager.StopAndWait(context.Background()) }()

		select {
		case <-authRefusedCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for auth refusal callback")
		}
		if httpHits.Load() != 0 {
			t.Fatalf("Class 1 auth refusal must NOT fallback to HTTP, got %d hits", httpHits.Load())
		}
	})

	t.Run("class2_structural_unsupported_and_non_resp_immediately_fallback_to_http", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			nonRESP bool
		}{
			{name: "home_mode_disabled", nonRESP: false},
			{name: "http_only_non_resp", nonRESP: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var httpPolls atomic.Int32
				httpHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if strings.HasPrefix(r.URL.Path, "/v0/management/usage-queue") {
						httpPolls.Add(1)
						w.Header().Set("Content-Type", "application/json")
						_, _ = w.Write([]byte(`[]`))
						return
					}
					http.NotFound(w, r)
				})

				var baseURL string
				var respSrv *testutil.MockRESPServer
				if tc.nonRESP {
					httpOnly := httptest.NewServer(httpHandler)
					t.Cleanup(httpOnly.Close)
					baseURL = httpOnly.URL
				} else {
					respSrv = testutil.NewDualProtoCPAServer(t, httpHandler, testutil.MockRESPOptions{
						ExpectedKey:     "secret",
						RejectSubscribe: "-ERR redis usage output disabled in home mode",
					})
					baseURL = respSrv.URL()
				}

				db := newTestStore(t)
				manager := NewManager(testConfig(t, "auto"), db)
				manager.SetPromoteBackoffSchedule([]time.Duration{5 * time.Second}, time.Minute)
				observedCh := make(chan ObservationEvent, 4)
				manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
					observedCh <- ev
					return nil
				}, nil)

				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				manager.Start(ctx, RuntimeConfig{
					CPAUpstreamURL:          baseURL,
					ManagementKey:           "secret",
					CollectorMode:           "auto",
					Queue:                   "usage",
					PopSide:                 "left",
					BatchSize:               10,
					PollInterval:            15 * time.Millisecond,
					RetentionBudgetMS:       45_000,
					RetentionBudgetVerified: true,
				})
				defer func() { _ = manager.StopAndWait(context.Background()) }()

				select {
				case ev := <-observedCh:
					if ev.Transport != "http" {
						t.Fatalf("expected immediate fallback to http, got %+v", ev)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("timed out waiting for HTTP observation")
				}
				if respSrv != nil && respSrv.AuthCount() != 1 {
					t.Fatalf("Class 2 structural unsupported must NOT retry subscribe before fallback, authCount=%d", respSrv.AuthCount())
				}
			})
		}
	})

	t.Run("class3_transient_retries_then_falls_back_and_promotes_at_clean_boundary", func(t *testing.T) {
		var mu sync.Mutex
		var httpQueue []string
		httpHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/v0/management/usage-queue") {
				mu.Lock()
				items := append([]string(nil), httpQueue...)
				httpQueue = nil
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`[` + strings.Join(items, ",") + `]`))
				return
			}
			http.NotFound(w, r)
		})

		var stageOnSubscribe atomic.Bool
		var stagedOnce sync.Once
		srv := testutil.NewDualProtoCPAServer(t, httpHandler, testutil.MockRESPOptions{
			ExpectedKey: "secret",
			OnSubscribe: func(string) {
				if stageOnSubscribe.Load() {
					stagedOnce.Do(func() {
						mu.Lock()
						httpQueue = append(httpQueue, `{"request_id":"promote-http-1","timestamp":"2026-05-06T00:00:10Z","provider":"openai","model":"gpt-4o","api_key":"sk-1","input_tokens":7,"output_tokens":3}`)
						mu.Unlock()
					})
				}
			},
		})
		// Start with transient drop after AUTH so all 3 pre-subscribe retries fail, then fallback to HTTP.
		srv.SetDropAfterAuth(true)
		db := newTestStore(t)
		usageHandler := &raceSafeUsageHandler{}
		manager := NewManager(testConfig(t, "auto"), db)
		manager.SetUsageEventHandler(usageHandler)
		manager.SetSubscribeRetryDelays([]time.Duration{5 * time.Millisecond, 5 * time.Millisecond, 5 * time.Millisecond})
		manager.SetPromoteBackoffSchedule([]time.Duration{20 * time.Millisecond, 30 * time.Millisecond, 40 * time.Millisecond}, 50*time.Millisecond)
		manager.SetPromoteProbeTimeout(200 * time.Millisecond)

		observedCh := make(chan ObservationEvent, 16)
		manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
			observedCh <- ev
			return nil
		}, nil)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          srv.URL(),
			ManagementKey:           "secret",
			CollectorMode:           "auto",
			Queue:                   "usage",
			PopSide:                 "left",
			BatchSize:               10,
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       45_000,
			RetentionBudgetVerified: true,
		})
		defer func() { _ = manager.StopAndWait(context.Background()) }()

		// Wait for HTTP fallback observation after 3 transient subscribe attempts.
		var httpEv ObservationEvent
		select {
		case httpEv = <-observedCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for HTTP fallback observation")
		}
		if httpEv.Transport != "http" {
			t.Fatalf("expected http fallback observation, got %+v", httpEv)
		}
		if srv.AuthCount() < 3 {
			t.Fatalf("expected >= 3 transient subscribe auth attempts before HTTP fallback, got %d", srv.AuthCount())
		}

		// Stage promote-http-1 strictly inside OnSubscribe once SUBSCRIBE is confirmed
		// so only the final HTTP POP inside tryPromoteToSubscribe can drain it.
		stageOnSubscribe.Store(true)
		srv.SetDropAfterAuth(false)
		// Wait for auto-promote observation to subscribe.
		var promotedEv ObservationEvent
		deadline := time.After(5 * time.Second)
		for {
			select {
			case ev := <-observedCh:
				if ev.Transport == "subscribe" {
					promotedEv = ev
					goto promoted
				}
			case <-deadline:
				t.Fatal("timed out waiting for auto-promote to subscribe")
			}
		}
	promoted:
		if promotedEv.TargetID == "" || promotedEv.TargetID != httpEv.TargetID {
			t.Fatalf("TargetID mismatch across http->subscribe promote: http=%q sub=%q", httpEv.TargetID, promotedEv.TargetID)
		}
		if !promotedEv.RetainedQueue || promotedEv.ForceGapAdvance {
			t.Fatalf("clean auto-promote should preserve continuity, got %+v", promotedEv)
		}
		ids := usageHandler.RequestIDs()
		if len(ids) != 1 || ids[0] != "promote-http-1" {
			t.Fatalf("final HTTP promote drain events = %v, want [promote-http-1]", ids)
		}
	})
}

func TestCancelDuringConn2SubscribeDrainPreservesCompletePrefixAndForcesGap(t *testing.T) {
	ev1 := `{"request_id":"conn2-prefix-1","timestamp":"2026-05-06T00:01:01Z","provider":"openai","model":"gpt-4o","api_key":"sk-1","input_tokens":11,"output_tokens":4}`
	partialSent := make(chan struct{})
	var firstPop atomic.Bool
	srv := testutil.NewMockRESPServer(t, testutil.MockRESPOptions{
		ExpectedKey: "secret",
		RawPopHandler: func(_, _ string, _ int, conn net.Conn) bool {
			if !firstPop.CompareAndSwap(false, true) {
				return false
			}
			// Write a complete first bulk string and a truncated second bulk string,
			// then stall until the collector cancels and closes conn2.
			partial := fmt.Sprintf("*2\r\n$%d\r\n%s\r\n$50\r\n{\"request_id\":\"cut", len(ev1), ev1)
			_, _ = io.WriteString(conn, partial)
			close(partialSent)
			buf := make([]byte, 1)
			_, _ = conn.Read(buf)
			return true
		},
	})

	db := newTestStore(t)
	usageHandler := &raceSafeUsageHandler{}
	manager := NewManager(testConfig(t, "subscribe"), db)
	manager.SetUsageEventHandler(usageHandler)
	manager.SetRuntimeIncarnationFunc(func(context.Context) (string, bool) { return "inc-1", true })

	observedCh := make(chan ObservationEvent, 8)
	manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
		observedCh <- ev
		return nil
	}, nil)

	rtCfg := RuntimeConfig{
		CPAUpstreamURL:          srv.URL(),
		ManagementKey:           "secret",
		CollectorMode:           "subscribe",
		Queue:                   "usage",
		PopSide:                 "left",
		BatchSize:               10,
		PollInterval:            15 * time.Millisecond,
		RetentionBudgetMS:       45_000,
		RetentionBudgetVerified: true,
	}

	ctx1, cancel1 := context.WithCancel(context.Background())
	manager.Start(ctx1, rtCfg)
	select {
	case <-partialSent:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for partial conn2 POP response")
	}
	time.Sleep(25 * time.Millisecond)
	cancel1()
	if err := manager.StopAndWait(context.Background()); err != nil {
		t.Fatalf("StopAndWait run 1: %v", err)
	}

	// Restart collector: complete decoded prefix must persist once, and the
	// unknown truncated remainder must force a gap on the next observation.
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	manager.Start(ctx2, rtCfg)
	defer func() { _ = manager.StopAndWait(context.Background()) }()

	select {
	case ev := <-observedCh:
		if !ev.ForceGapAdvance {
			t.Fatalf("restarted run after cancelled partial conn2 drain should ForceGapAdvance=true, got %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for restarted subscribe observation")
	}
	var persistedIDs []string
	rows, err := db.SQLDB().QueryContext(context.Background(), `select request_id from usage_events order by id asc`)
	if err != nil {
		t.Fatalf("query usage_events: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan request_id: %v", err)
		}
		persistedIDs = append(persistedIDs, id)
	}
	if len(persistedIDs) != 1 || persistedIDs[0] != "conn2-prefix-1" {
		t.Fatalf("persisted usage_events after restart = %v, want [conn2-prefix-1]", persistedIDs)
	}
	if !manager.Status().SourceContinuityRisk {
		t.Fatal("expected SourceContinuityRisk=true after uncertain conn2 drain recovery")
	}
}

func TestCancelDuringFinalHTTPPromoteDrainPreservesCompletePrefixAndForcesGap(t *testing.T) {
	ev1 := `{"request_id":"promote-prefix-1","timestamp":"2026-05-06T00:01:02Z","provider":"openai","model":"gpt-4o","api_key":"sk-1","input_tokens":9,"output_tokens":2}`
	var injectPartial atomic.Bool
	var injectedOnce atomic.Bool
	partialSent := make(chan struct{})

	httpHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v0/management/usage-queue") {
			if injectPartial.Load() && injectedOnce.CompareAndSwap(false, true) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, `[`+ev1+`,{"request_id":"truncated`)
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				close(partialSent)
				<-r.Context().Done()
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `[]`)
			return
		}
		http.NotFound(w, r)
	})

	srv := testutil.NewDualProtoCPAServer(t, httpHandler, testutil.MockRESPOptions{
		ExpectedKey: "secret",
		OnSubscribe: func(string) {
			injectPartial.Store(true)
		},
	})
	srv.SetDropAfterAuth(true)

	db := newTestStore(t)
	usageHandler := &raceSafeUsageHandler{}
	manager := NewManager(testConfig(t, "auto"), db)
	manager.SetUsageEventHandler(usageHandler)
	manager.SetSubscribeRetryDelays([]time.Duration{5 * time.Millisecond, 5 * time.Millisecond, 5 * time.Millisecond})
	manager.SetPromoteBackoffSchedule([]time.Duration{15 * time.Millisecond}, 50*time.Millisecond)
	manager.SetPromoteProbeTimeout(300 * time.Millisecond)

	observedCh := make(chan ObservationEvent, 16)
	manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
		observedCh <- ev
		return nil
	}, nil)

	rtCfg := RuntimeConfig{
		CPAUpstreamURL:          srv.URL(),
		ManagementKey:           "secret",
		CollectorMode:           "auto",
		Queue:                   "usage",
		PopSide:                 "left",
		BatchSize:               10,
		PollInterval:            15 * time.Millisecond,
		RetentionBudgetMS:       45_000,
		RetentionBudgetVerified: true,
	}

	ctx1, cancel1 := context.WithCancel(context.Background())
	manager.Start(ctx1, rtCfg)
	select {
	case ev := <-observedCh:
		if ev.Transport != "http" {
			t.Fatalf("expected initial http fallback observation, got %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for HTTP fallback observation")
	}

	// Allow subscribe probe so final HTTP promotion drain triggers partial response.
	srv.SetDropAfterAuth(false)
	select {
	case <-partialSent:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for partial final HTTP promotion drain")
	}
	time.Sleep(25 * time.Millisecond)
	cancel1()
	if err := manager.StopAndWait(context.Background()); err != nil {
		t.Fatalf("StopAndWait run 1: %v", err)
	}

	// Drain stale observations from run 1, then restart collector.
	for len(observedCh) > 0 {
		<-observedCh
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	manager.Start(ctx2, rtCfg)
	defer func() { _ = manager.StopAndWait(context.Background()) }()

	select {
	case ev := <-observedCh:
		if !ev.ForceGapAdvance {
			t.Fatalf("restarted run after cancelled partial HTTP promote drain should ForceGapAdvance=true, got %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for restarted observation")
	}
	var persistedIDs []string
	rows, err := db.SQLDB().QueryContext(context.Background(), `select request_id from usage_events order by id asc`)
	if err != nil {
		t.Fatalf("query usage_events: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan request_id: %v", err)
		}
		persistedIDs = append(persistedIDs, id)
	}
	if len(persistedIDs) != 1 || persistedIDs[0] != "promote-prefix-1" {
		t.Fatalf("persisted usage_events after restart = %v, want [promote-prefix-1]", persistedIDs)
	}
}

func TestTrialHoldMidFrameAndMidPongInterruptionsForceGapAndRisk(t *testing.T) {
	t.Run("mid_frame_interruption_during_trial_hold_is_unclean", func(t *testing.T) {
		middleware.SetProcessTrialHoldGate(nil)
		middleware.ReleaseProcessTrialHold()
		defer middleware.ReleaseProcessTrialHold()
		srv := testutil.NewMockRESPServer(t, testutil.MockRESPOptions{ExpectedKey: "secret"})
		db := newTestStore(t)
		manager := NewManager(testConfig(t, "subscribe"), db)
		manager.SetRuntimeIncarnationFunc(func(context.Context) (string, bool) { return "inc-stable", true })

		observedCh := make(chan ObservationEvent, 8)
		disconnectCh := make(chan string, 4)
		manager.SetObservationCallbacks(
			func(_ context.Context, ev ObservationEvent) error {
				observedCh <- ev
				return nil
			},
			func(_ context.Context, _ uint64, transport string) {
				disconnectCh <- transport
			},
		)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          srv.URL(),
			ManagementKey:           "secret",
			CollectorMode:           "subscribe",
			Queue:                   "usage",
			PopSide:                 "left",
			BatchSize:               10,
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       45_000,
			RetentionBudgetVerified: true,
		})
		defer func() { _ = manager.StopAndWait(context.Background()) }()

		select {
		case <-observedCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for initial subscribe observation")
		}

		// Send partial frame bytes so the reader consumes mid-frame before TrialHold hits.
		if n := srv.WriteRawToSubscribers("*3\r\n$7\r\nme"); n == 0 {
			t.Fatal("no active subscriber to receive partial frame")
		}
		time.Sleep(25 * time.Millisecond)
		middleware.EngageProcessTrialHold()
		time.Sleep(35 * time.Millisecond)
		middleware.ReleaseProcessTrialHold()
		select {
		case ev := <-observedCh:
			if !ev.ForceGapAdvance {
				t.Fatalf("mid-frame TrialHold reconnect must set ForceGapAdvance=true, got %+v", ev)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for reconnect observation after mid-frame TrialHold")
		}
		if !manager.Status().SourceContinuityRisk {
			t.Fatal("SourceContinuityRisk = false after mid-frame TrialHold interruption, want true")
		}
	})

	t.Run("mid_pong_wait_interruption_during_trial_hold_is_unclean", func(t *testing.T) {
		middleware.SetProcessTrialHoldGate(nil)
		middleware.ReleaseProcessTrialHold()
		defer middleware.ReleaseProcessTrialHold()
		pingArrived := make(chan struct{}, 4)
		unblockPing := make(chan struct{})
		defer close(unblockPing)
		var firstPing atomic.Bool
		srv := testutil.NewMockRESPServer(t, testutil.MockRESPOptions{
			ExpectedKey: "secret",
			BeforePing: func(subscribed bool, _ func(string) error) bool {
				if subscribed && firstPing.CompareAndSwap(false, true) {
					pingArrived <- struct{}{}
					<-unblockPing
					return true
				}
				return false
			},
		})

		db := newTestStore(t)
		manager := NewManager(testConfig(t, "subscribe"), db)
		manager.SetRuntimeIncarnationFunc(func(context.Context) (string, bool) { return "inc-stable", true })

		observedCh := make(chan ObservationEvent, 8)
		manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
			observedCh <- ev
			return nil
		}, nil)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          srv.URL(),
			ManagementKey:           "secret",
			CollectorMode:           "subscribe",
			Queue:                   "usage",
			PopSide:                 "left",
			BatchSize:               10,
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       1_000, // 333ms ping interval so PING arrives quickly
			RetentionBudgetVerified: true,
		})
		defer func() { _ = manager.StopAndWait(context.Background()) }()

		select {
		case <-observedCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for initial subscribe observation")
		}
		select {
		case <-pingArrived:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for subscribe PING")
		}
		middleware.EngageProcessTrialHold()
		time.Sleep(40 * time.Millisecond)
		middleware.ReleaseProcessTrialHold()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case ev := <-observedCh:
				if ev.ForceGapAdvance {
					if !manager.Status().SourceContinuityRisk {
						t.Fatal("SourceContinuityRisk = false after mid-PONG TrialHold interruption, want true")
					}
					return
				}
			case <-deadline:
				t.Fatal("timed out waiting for ForceGapAdvance observation after mid-PONG TrialHold")
			}
		}
	})
}

func TestPendingReceiptTargetIDCapturedAtCreationPreventsCrossTargetRecoveryRace(t *testing.T) {
	db := newTestStore(t)
	manager := NewManager(testConfig(t, "http"), db)

	cfgA := RuntimeConfig{
		CPAUpstreamURL:          "http://127.0.0.1:18317",
		ManagementKey:           "secret-target-A",
		CollectorMode:           "http",
		Queue:                   "usage",
		PopSide:                 "left",
		BatchSize:               10,
		PollInterval:            15 * time.Millisecond,
		RetentionBudgetMS:       45_000,
		RetentionBudgetVerified: true,
	}
	cfgB := cfgA
	cfgB.ManagementKey = "secret-target-B" // same URL/transport/queue, rotated key -> different TargetID!

	// Create a cancelled pending batch under Target A so its receipt is deferred to resumePendingUsage.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	item := `{"request_id":"target-a-ev-1","timestamp":"2026-05-06T00:02:01Z","provider":"openai","model":"gpt-4o","api_key":"sk-1","input_tokens":5,"output_tokens":5}`
	srcA := ComputeSourceID("http", cfgA, "")
	if err := manager.processItemsForRunWithOutcome(canceledCtx, cfgA, []string{item}, srcA, "http", true, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from cancelled pending receipt, got %v", err)
	}
	if !manager.hasPendingUsage() {
		t.Fatal("expected pending usage batch retained after cancellation")
	}

	// Concurrently mutate runtimeCfg by starting a run on Target B (different key) while
	// resuming Target A's pending batch; must be race-free and Target B must NOT inherit A's recovery.
	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `[]`)
	}))
	defer srvB.Close()
	cfgB.CPAUpstreamURL = srvB.URL

	observedCh := make(chan ObservationEvent, 8)
	manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
		observedCh <- ev
		return nil
	}, nil)

	ctxB, cancelB := context.WithCancel(context.Background())
	defer cancelB()
	manager.Start(ctxB, cfgB)
	defer func() { _ = manager.StopAndWait(context.Background()) }()

	select {
	case ev := <-observedCh:
		if ev.ForceGapAdvance {
			t.Fatalf("Target B inherited Target A's uncertain recovery state: %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Target B observation")
	}

	// Also verify same-URL rotated-key target fencing directly in receiptRecovery.
	sameURLRotatedB := cfgA
	sameURLRotatedB.ManagementKey = "secret-target-B"
	recovered := receiptRecovery{
		sourceID:     srcA,
		targetID:     ComputeTargetID(cfgA),
		transport:    "http",
		receivedAtMS: manager.nowMS(),
		uncertainPop: true,
	}
	if recovered.sameTargetOrSource(ComputeSourceID("http", sameURLRotatedB, ""), ComputeTargetID(sameURLRotatedB), "http") {
		t.Fatal("receiptRecovery matched rotated-key target with same SourceID")
	}
	if recovered.sameTargetOrSource(ComputeSourceID("subscribe", cfgA, "usage:b"), ComputeTargetID(cfgA), "subscribe") != true {
		t.Fatal("expected http -> subscribe on same TargetID to match")
	}
	cfgQueueB := cfgA
	cfgQueueB.Queue = "usage:b"
	subRec := receiptRecovery{
		sourceID:     ComputeSourceID("subscribe", cfgA, "usage"),
		targetID:     ComputeTargetID(cfgA),
		transport:    "subscribe",
		receivedAtMS: manager.nowMS(),
	}
	if subRec.sameTargetOrSource(ComputeSourceID("subscribe", cfgQueueB, "usage:b"), ComputeTargetID(cfgQueueB), "subscribe") {
		t.Fatal("receiptRecovery matched subscribe -> subscribe across different queues")
	}
}

type busyOnceUsageEventRepo struct {
	usageeventrepo.Repository
	armBusy atomic.Bool
}

func (r *busyOnceUsageEventRepo) InsertBatch(ctx context.Context, events []model.UsageEvent) (model.InsertResult, error) {
	if r.armBusy.CompareAndSwap(true, false) {
		return model.InsertResult{}, errors.New("database is locked")
	}
	return r.Repository.InsertBatch(ctx, events)
}

func waitForForceGapObserveAfter(t *testing.T, observedCh <-chan ObservationEvent, timeout time.Duration) ObservationEvent {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case ev := <-observedCh:
			if ev.Transport == "http" && ev.ForceGapAdvance {
				return ev
			}
		case <-deadline:
			t.Fatal("timed out waiting for HTTP ObservationEvent with ForceGapAdvance=true")
		}
	}
}

func TestFinalHTTPPromoteDrainFailuresAbortPromotionAndStayInHTTP(t *testing.T) {
	makeEvent := func(id string) string {
		return fmt.Sprintf(`{"request_id":%q,"timestamp":"2026-05-06T00:03:01Z","provider":"openai","model":"gpt-4o","api_key":"sk-1","input_tokens":3,"output_tokens":2}`, id)
	}

	t.Run("pre_tx_http_500_closes_probe_and_drains_remaining_backlog_in_http", func(t *testing.T) {
		var mu sync.Mutex
		var httpQueue []string
		var failOnce atomic.Bool
		var onSubReady atomic.Bool
		promoteAttempted := make(chan struct{}, 4)

		httpHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/v8/management/usage-queue") || strings.HasPrefix(r.URL.Path, "/v0/management/usage-queue") {
				if failOnce.CompareAndSwap(true, false) {
					http.Error(w, "upstream busy before pop", http.StatusInternalServerError)
					return
				}
				mu.Lock()
				items := append([]string(nil), httpQueue...)
				httpQueue = nil
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `[`+strings.Join(items, ",")+`]`)
				return
			}
			http.NotFound(w, r)
		})
		var srv *testutil.MockRESPServer
		srv = testutil.NewDualProtoCPAServer(t, httpHandler, testutil.MockRESPOptions{
			ExpectedKey: "secret",
			OnSubscribe: func(string) {
				if onSubReady.CompareAndSwap(true, false) {
					mu.Lock()
					httpQueue = append(httpQueue, makeEvent("untouched-http-1"))
					mu.Unlock()
					failOnce.Store(true)
					_ = srv.Publish("usage", makeEvent("sub-lost-pre-tx"))
					promoteAttempted <- struct{}{}
				}
			},
		})
		srv.SetDropAfterAuth(true)

		db := newTestStore(t)
		usageHandler := &raceSafeUsageHandler{}
		manager := NewManager(testConfig(t, "auto"), db)
		manager.SetUsageEventHandler(usageHandler)
		manager.SetSubscribeRetryDelays([]time.Duration{5 * time.Millisecond, 5 * time.Millisecond, 5 * time.Millisecond})
		manager.SetPromoteBackoffSchedule([]time.Duration{15 * time.Millisecond, 5 * time.Second}, 5*time.Second)
		manager.SetPromoteProbeTimeout(2 * time.Second)

		observedCh := make(chan ObservationEvent, 32)
		var discMu sync.Mutex
		var disconnects []string
		manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
			observedCh <- ev
			return nil
		}, func(_ context.Context, _ uint64, transport string) {
			discMu.Lock()
			disconnects = append(disconnects, transport)
			discMu.Unlock()
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          srv.URL(),
			ManagementKey:           "secret",
			CollectorMode:           "auto",
			Queue:                   "usage",
			PopSide:                 "left",
			BatchSize:               10,
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       45_000,
			RetentionBudgetVerified: true,
		})
		defer func() { _ = manager.StopAndWait(context.Background()) }()

		select {
		case ev := <-observedCh:
			if ev.Transport != "http" {
				t.Fatalf("expected http fallback, got %+v", ev)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for HTTP fallback")
		}

		onSubReady.Store(true)
		srv.SetDropAfterAuth(false)
		select {
		case <-promoteAttempted:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for promote attempt")
		}

		waitForForceGapObserveAfter(t, observedCh, 5*time.Second)
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			ids := usageHandler.RequestIDs()
			st := manager.Status()
			discMu.Lock()
			discCount := len(disconnects)
			discMu.Unlock()
			if len(ids) == 1 && ids[0] == "untouched-http-1" && srv.SubscribersCount() == 0 && st.Transport == "http" && st.SourceContinuityRisk && discCount >= 1 {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("did not fail closed & drain untouched item cleanly: ids=%v subs=%d status=%+v", usageHandler.RequestIDs(), srv.SubscribersCount(), manager.Status())
	})

	t.Run("partial_uncertain_http_response_aborts_promote_and_latches_risk", func(t *testing.T) {
		var injectUncertain atomic.Bool
		var onSubReady atomic.Bool
		promoteAttempted := make(chan struct{}, 4)

		httpHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/v0/management/usage-queue") {
				if injectUncertain.CompareAndSwap(true, false) {
					hj, ok := w.(http.Hijacker)
					if ok {
						conn, bw, err := hj.Hijack()
						if err == nil {
							bodyPrefix := `[` + makeEvent("partial-promote-1") + `,{"request_id":"broken`
							_, _ = io.WriteString(bw, fmt.Sprintf("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s", len(bodyPrefix)+50, bodyPrefix))
							_ = bw.Flush()
							_ = conn.Close()
							return
						}
					}
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `[]`)
				return
			}
			http.NotFound(w, r)
		})
		srv := testutil.NewDualProtoCPAServer(t, httpHandler, testutil.MockRESPOptions{
			ExpectedKey: "secret",
			OnSubscribe: func(string) {
				if onSubReady.CompareAndSwap(true, false) {
					injectUncertain.Store(true)
					promoteAttempted <- struct{}{}
				}
			},
		})
		srv.SetDropAfterAuth(true)

		db := newTestStore(t)
		usageHandler := &raceSafeUsageHandler{}
		manager := NewManager(testConfig(t, "auto"), db)
		manager.SetUsageEventHandler(usageHandler)
		manager.SetSubscribeRetryDelays([]time.Duration{5 * time.Millisecond, 5 * time.Millisecond, 5 * time.Millisecond})
		manager.SetPromoteBackoffSchedule([]time.Duration{15 * time.Millisecond, 5 * time.Second}, 5*time.Second)
		manager.SetPromoteProbeTimeout(2 * time.Second)

		observedCh := make(chan ObservationEvent, 32)
		var discMu sync.Mutex
		var disconnects []string
		manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
			observedCh <- ev
			return nil
		}, func(_ context.Context, _ uint64, transport string) {
			discMu.Lock()
			disconnects = append(disconnects, transport)
			discMu.Unlock()
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          srv.URL(),
			ManagementKey:           "secret",
			CollectorMode:           "auto",
			Queue:                   "usage",
			PopSide:                 "left",
			BatchSize:               10,
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       45_000,
			RetentionBudgetVerified: true,
		})
		defer func() { _ = manager.StopAndWait(context.Background()) }()

		select {
		case <-observedCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for HTTP fallback")
		}
		onSubReady.Store(true)
		srv.SetDropAfterAuth(false)
		select {
		case <-promoteAttempted:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for promote attempt")
		}

		waitForForceGapObserveAfter(t, observedCh, 5*time.Second)
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			st := manager.Status()
			ids := usageHandler.RequestIDs()
			discMu.Lock()
			discCount := len(disconnects)
			discMu.Unlock()
			if st.SourceContinuityRisk && srv.SubscribersCount() == 0 && len(ids) == 1 && ids[0] == "partial-promote-1" && st.Transport == "http" && discCount >= 1 {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("partial uncertain promote drain state = status:%+v subs:%d ids:%v", manager.Status(), srv.SubscribersCount(), usageHandler.RequestIDs())
	})

	t.Run("max_batch_truncation_aborts_promote_and_drains_all_items_in_http", func(t *testing.T) {
		var mu sync.Mutex
		var httpQueue []string
		var onSubReady atomic.Bool
		promoteAttempted := make(chan struct{}, 4)

		httpHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/v0/management/usage-queue") {
				mu.Lock()
				n := min(2, len(httpQueue))
				items := append([]string(nil), httpQueue[:n]...)
				httpQueue = append([]string(nil), httpQueue[n:]...)
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `[`+strings.Join(items, ",")+`]`)
				return
			}
			http.NotFound(w, r)
		})
		var srv *testutil.MockRESPServer
		srv = testutil.NewDualProtoCPAServer(t, httpHandler, testutil.MockRESPOptions{
			ExpectedKey: "secret",
			OnSubscribe: func(string) {
				if onSubReady.CompareAndSwap(true, false) {
					mu.Lock()
					for i := 1; i <= 5; i++ {
						httpQueue = append(httpQueue, makeEvent(fmt.Sprintf("trunc-http-%d", i)))
					}
					mu.Unlock()
					_ = srv.Publish("usage", makeEvent("sub-lost-trunc"))
					promoteAttempted <- struct{}{}
				}
			},
		})
		srv.SetDropAfterAuth(true)

		db := newTestStore(t)
		usageHandler := &raceSafeUsageHandler{}
		manager := NewManager(testConfig(t, "auto"), db)
		manager.SetUsageEventHandler(usageHandler)
		manager.SetSubscribeRetryDelays([]time.Duration{5 * time.Millisecond, 5 * time.Millisecond, 5 * time.Millisecond})
		manager.SetPromoteBackoffSchedule([]time.Duration{15 * time.Millisecond, 5 * time.Second}, 5*time.Second)
		manager.SetPromoteProbeTimeout(2 * time.Second)
		manager.SetSubscribeDrainMaxBatches(2) // batchSize=2 * 2 rounds = 4 items -> 5th remains!

		observedCh := make(chan ObservationEvent, 32)
		var discMu sync.Mutex
		var disconnects []string
		manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
			observedCh <- ev
			return nil
		}, func(_ context.Context, _ uint64, transport string) {
			discMu.Lock()
			disconnects = append(disconnects, transport)
			discMu.Unlock()
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          srv.URL(),
			ManagementKey:           "secret",
			CollectorMode:           "auto",
			Queue:                   "usage",
			PopSide:                 "left",
			BatchSize:               2,
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       45_000,
			RetentionBudgetVerified: true,
		})
		defer func() { _ = manager.StopAndWait(context.Background()) }()

		select {
		case <-observedCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for HTTP fallback")
		}
		onSubReady.Store(true)
		srv.SetDropAfterAuth(false)
		select {
		case <-promoteAttempted:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for promote attempt")
		}

		waitForForceGapObserveAfter(t, observedCh, 5*time.Second)
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			ids := usageHandler.RequestIDs()
			st := manager.Status()
			discMu.Lock()
			discCount := len(disconnects)
			discMu.Unlock()
			if len(ids) == 5 && srv.SubscribersCount() == 0 && st.Transport == "http" && st.SourceContinuityRisk && discCount >= 1 {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("truncated promote drain failed closed invariants: ids=%v subs=%d status=%+v", usageHandler.RequestIDs(), srv.SubscribersCount(), manager.Status())
	})

	t.Run("persistence_failure_during_promote_drain_aborts_promote_and_closes_probe", func(t *testing.T) {
		var mu sync.Mutex
		var httpQueue []string
		var onSubReady atomic.Bool
		promoteAttempted := make(chan struct{}, 4)

		httpHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/v0/management/usage-queue") {
				mu.Lock()
				items := append([]string(nil), httpQueue...)
				httpQueue = nil
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `[`+strings.Join(items, ",")+`]`)
				return
			}
			http.NotFound(w, r)
		})
		srv := testutil.NewDualProtoCPAServer(t, httpHandler, testutil.MockRESPOptions{
			ExpectedKey: "secret",
			OnSubscribe: func(string) {
				if onSubReady.CompareAndSwap(true, false) {
					mu.Lock()
					httpQueue = append(httpQueue, makeEvent("persist-fail-1"))
					mu.Unlock()
					promoteAttempted <- struct{}{}
				}
			},
		})
		srv.SetDropAfterAuth(true)

		db := newTestStore(t)
		manager := NewManager(testConfig(t, "auto"), db)
		manager.SetSubscribeRetryDelays([]time.Duration{5 * time.Millisecond, 5 * time.Millisecond, 5 * time.Millisecond})
		manager.SetPromoteBackoffSchedule([]time.Duration{15 * time.Millisecond, 5 * time.Second}, 5*time.Second)
		manager.SetPromoteProbeTimeout(2 * time.Second)

		observedCh := make(chan ObservationEvent, 32)
		var discMu sync.Mutex
		var disconnects []string
		manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
			observedCh <- ev
			return nil
		}, func(_ context.Context, _ uint64, transport string) {
			discMu.Lock()
			disconnects = append(disconnects, transport)
			discMu.Unlock()
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          srv.URL(),
			ManagementKey:           "secret",
			CollectorMode:           "auto",
			Queue:                   "usage",
			PopSide:                 "left",
			BatchSize:               10,
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       45_000,
			RetentionBudgetVerified: true,
		})
		defer func() { _ = manager.StopAndWait(context.Background()) }()

		select {
		case <-observedCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for HTTP fallback")
		}
		// Induce a persistence error by closing the underlying SQLite handle before promote drain persists.
		_ = db.Close()
		onSubReady.Store(true)
		srv.SetDropAfterAuth(false)
		select {
		case <-promoteAttempted:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for promote attempt")
		}

		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			st := manager.Status()
			discMu.Lock()
			discCount := len(disconnects)
			discMu.Unlock()
			if srv.SubscribersCount() == 0 && st.Transport == "http" && st.LastPersistError != "" && st.SourceContinuityRisk && discCount >= 1 {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("persistence failure during promote drain did not abort promote fail-closed: subs=%d status=%+v", srv.SubscribersCount(), manager.Status())
	})

	t.Run("persistence_retried_during_promote_drain_aborts_promote_and_forces_gap", func(t *testing.T) {
		var mu sync.Mutex
		var httpQueue []string
		var onSubReady atomic.Bool
		promoteAttempted := make(chan struct{}, 4)

		db := newTestStore(t)
		usageRepo := &busyOnceUsageEventRepo{Repository: db.UsageEvents}
		db.UsageEvents = usageRepo

		httpHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/v0/management/usage-queue") {
				mu.Lock()
				items := append([]string(nil), httpQueue...)
				httpQueue = nil
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `[`+strings.Join(items, ",")+`]`)
				return
			}
			http.NotFound(w, r)
		})
		var srv *testutil.MockRESPServer
		srv = testutil.NewDualProtoCPAServer(t, httpHandler, testutil.MockRESPOptions{
			ExpectedKey: "secret",
			OnSubscribe: func(string) {
				if onSubReady.CompareAndSwap(true, false) {
					mu.Lock()
					httpQueue = append(httpQueue, makeEvent("persist-retry-http-1"))
					mu.Unlock()
					usageRepo.armBusy.Store(true)
					_ = srv.Publish("usage", makeEvent("sub-lost-persist-retry"))
					promoteAttempted <- struct{}{}
				}
			},
		})
		srv.SetDropAfterAuth(true)

		usageHandler := &raceSafeUsageHandler{}
		manager := NewManager(testConfig(t, "auto"), db)
		manager.SetUsageEventHandler(usageHandler)
		manager.SetSubscribeRetryDelays([]time.Duration{5 * time.Millisecond, 5 * time.Millisecond, 5 * time.Millisecond})
		manager.SetPromoteBackoffSchedule([]time.Duration{15 * time.Millisecond, 5 * time.Second}, 5*time.Second)
		manager.SetPromoteProbeTimeout(2 * time.Second)

		observedCh := make(chan ObservationEvent, 32)
		var discMu sync.Mutex
		var disconnects []string
		manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
			observedCh <- ev
			return nil
		}, func(_ context.Context, _ uint64, transport string) {
			discMu.Lock()
			disconnects = append(disconnects, transport)
			discMu.Unlock()
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          srv.URL(),
			ManagementKey:           "secret",
			CollectorMode:           "auto",
			Queue:                   "usage",
			PopSide:                 "left",
			BatchSize:               10,
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       45_000,
			RetentionBudgetVerified: true,
		})
		defer func() { _ = manager.StopAndWait(context.Background()) }()

		select {
		case <-observedCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for HTTP fallback")
		}
		onSubReady.Store(true)
		srv.SetDropAfterAuth(false)
		select {
		case <-promoteAttempted:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for promote attempt")
		}

		waitForForceGapObserveAfter(t, observedCh, 5*time.Second)
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			ids := usageHandler.RequestIDs()
			st := manager.Status()
			discMu.Lock()
			discCount := len(disconnects)
			discMu.Unlock()
			if len(ids) == 1 && ids[0] == "persist-retry-http-1" && srv.SubscribersCount() == 0 && st.Transport == "http" && st.SourceContinuityRisk && discCount >= 1 {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("persistenceRetried during promote drain did not fail closed: ids=%v subs=%d status=%+v", usageHandler.RequestIDs(), srv.SubscribersCount(), manager.Status())
	})

	t.Run("drain_deadline_aborts_promote_and_forces_gap", func(t *testing.T) {
		var mu sync.Mutex
		var httpQueue []string
		var onSubReady atomic.Bool
		var delayNextPop atomic.Bool
		promoteAttempted := make(chan struct{}, 4)

		httpHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/v0/management/usage-queue") {
				if delayNextPop.CompareAndSwap(true, false) {
					time.Sleep(45 * time.Millisecond)
				}
				mu.Lock()
				n := min(2, len(httpQueue))
				items := append([]string(nil), httpQueue[:n]...)
				httpQueue = append([]string(nil), httpQueue[n:]...)
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `[`+strings.Join(items, ",")+`]`)
				return
			}
			http.NotFound(w, r)
		})
		var srv *testutil.MockRESPServer
		srv = testutil.NewDualProtoCPAServer(t, httpHandler, testutil.MockRESPOptions{
			ExpectedKey: "secret",
			OnSubscribe: func(string) {
				if onSubReady.CompareAndSwap(true, false) {
					mu.Lock()
					for i := 1; i <= 3; i++ {
						httpQueue = append(httpQueue, makeEvent(fmt.Sprintf("deadline-http-%d", i)))
					}
					mu.Unlock()
					delayNextPop.Store(true)
					_ = srv.Publish("usage", makeEvent("sub-lost-deadline"))
					promoteAttempted <- struct{}{}
				}
			},
		})
		srv.SetDropAfterAuth(true)

		db := newTestStore(t)
		usageHandler := &raceSafeUsageHandler{}
		manager := NewManager(testConfig(t, "auto"), db)
		manager.SetUsageEventHandler(usageHandler)
		manager.SetSubscribeRetryDelays([]time.Duration{5 * time.Millisecond, 5 * time.Millisecond, 5 * time.Millisecond})
		manager.SetPromoteBackoffSchedule([]time.Duration{15 * time.Millisecond, 5 * time.Second}, 5*time.Second)
		manager.SetPromoteProbeTimeout(2 * time.Second)
		manager.SetSubscribeDrainMaxBatches(100)
		manager.SetSubscribeDrainMaxDuration(30 * time.Millisecond)

		observedCh := make(chan ObservationEvent, 32)
		var discMu sync.Mutex
		var disconnects []string
		manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
			observedCh <- ev
			return nil
		}, func(_ context.Context, _ uint64, transport string) {
			discMu.Lock()
			disconnects = append(disconnects, transport)
			discMu.Unlock()
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          srv.URL(),
			ManagementKey:           "secret",
			CollectorMode:           "auto",
			Queue:                   "usage",
			PopSide:                 "left",
			BatchSize:               2,
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       45_000,
			RetentionBudgetVerified: true,
		})
		defer func() { _ = manager.StopAndWait(context.Background()) }()

		select {
		case <-observedCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for HTTP fallback")
		}
		onSubReady.Store(true)
		srv.SetDropAfterAuth(false)
		select {
		case <-promoteAttempted:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for promote attempt")
		}

		waitForForceGapObserveAfter(t, observedCh, 5*time.Second)
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			ids := usageHandler.RequestIDs()
			st := manager.Status()
			discMu.Lock()
			discCount := len(disconnects)
			discMu.Unlock()
			if len(ids) == 3 && srv.SubscribersCount() == 0 && st.Transport == "http" && st.SourceContinuityRisk && discCount >= 1 {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("drainDeadline during promote did not fail closed: ids=%v subs=%d status=%+v", usageHandler.RequestIDs(), srv.SubscribersCount(), manager.Status())
	})

	t.Run("pre_observe_seq_failure_pre_and_post_subscribe", func(t *testing.T) {
		var onSubReady atomic.Bool
		var preSeqOK atomic.Bool
		preSeqOK.Store(true)
		promoteAttempted := make(chan struct{}, 4)

		httpHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/v0/management/usage-queue") {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `[]`)
				return
			}
			http.NotFound(w, r)
		})
		var srv *testutil.MockRESPServer
		srv = testutil.NewDualProtoCPAServer(t, httpHandler, testutil.MockRESPOptions{
			ExpectedKey: "secret",
			OnSubscribe: func(string) {
				if onSubReady.CompareAndSwap(true, false) {
					preSeqOK.Store(false)
					_ = srv.Publish("usage", makeEvent("sub-lost-preseq"))
					promoteAttempted <- struct{}{}
				}
			},
		})

		// Part 1: Pre-Subscribe gate prevents dialing/subscribing when preSeqOK is false.
		preGateDB := newTestStore(t)
		preGateMgr := NewManager(testConfig(t, "auto"), preGateDB)
		preGateMgr.SetPreObserveSeqFunc(func(context.Context) (int64, bool) { return 1, false })
		preGateCfg := RuntimeConfig{
			CPAUpstreamURL: srv.URL(),
			ManagementKey:  "secret",
			CollectorMode:  "auto",
			Queue:          "usage",
			PopSide:        "left",
		}
		preGatePromote := &autoPromoteState{schedule: []time.Duration{15 * time.Millisecond}}
		if promoted, err := preGateMgr.tryPromoteToSubscribe(
			context.Background(),
			func() {},
			preGateCfg,
			httpqueue.New(srv.URL(), "secret"),
			"http-src",
			1,
			&pollRunObservationState{observed: true},
			preGatePromote,
		); promoted != nil || err != nil {
			t.Fatalf("expected clean pre-Subscribe abort without dialing, got promoted=%v err=%v", promoted, err)
		}
		if subCalls := len(srv.SubCalls()); subCalls != 0 || preGateMgr.Status().SourceContinuityRisk {
			t.Fatalf("pre-Subscribe gate dialed or marked risk: subCalls=%d risk=%v", subCalls, preGateMgr.Status().SourceContinuityRisk)
		}

		// Part 2: Post-Subscribe preSeq failure closes probeClient unread and fails closed.
		srv.SetDropAfterAuth(true)
		db := newTestStore(t)
		usageHandler := &raceSafeUsageHandler{}
		manager := NewManager(testConfig(t, "auto"), db)
		manager.SetUsageEventHandler(usageHandler)
		manager.SetSubscribeRetryDelays([]time.Duration{5 * time.Millisecond, 5 * time.Millisecond, 5 * time.Millisecond})
		manager.SetPromoteBackoffSchedule([]time.Duration{15 * time.Millisecond, 5 * time.Second}, 5*time.Second)
		manager.SetPromoteProbeTimeout(2 * time.Second)
		manager.SetPreObserveSeqFunc(func(context.Context) (int64, bool) {
			return 7, preSeqOK.Load()
		})

		observedCh := make(chan ObservationEvent, 32)
		var discMu sync.Mutex
		var disconnects []string
		manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
			observedCh <- ev
			return nil
		}, func(_ context.Context, _ uint64, transport string) {
			discMu.Lock()
			disconnects = append(disconnects, transport)
			discMu.Unlock()
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          srv.URL(),
			ManagementKey:           "secret",
			CollectorMode:           "auto",
			Queue:                   "usage",
			PopSide:                 "left",
			BatchSize:               10,
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       45_000,
			RetentionBudgetVerified: true,
		})
		defer func() { _ = manager.StopAndWait(context.Background()) }()

		select {
		case <-observedCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for HTTP fallback")
		}

		onSubReady.Store(true)
		srv.SetDropAfterAuth(false)
		select {
		case <-promoteAttempted:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for promote attempt")
		}

		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			discMu.Lock()
			discCount := len(disconnects)
			discMu.Unlock()
			if srv.SubscribersCount() == 0 && manager.Status().SourceContinuityRisk && discCount >= 1 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		preSeqOK.Store(true)
		waitForForceGapObserveAfter(t, observedCh, 5*time.Second)
		if usageHandler.Count() != 0 || srv.SubscribersCount() != 0 || manager.Status().Transport != "http" || !manager.Status().SourceContinuityRisk {
			t.Fatalf("post-Subscribe preSeq failure invariant violated: ids=%v subs=%d status=%+v", usageHandler.RequestIDs(), srv.SubscribersCount(), manager.Status())
		}
	})

	t.Run("notify_observed_failure_aborts_promote_and_forces_gap", func(t *testing.T) {
		var onSubReady atomic.Bool
		var failSubObserve atomic.Bool
		promoteAttempted := make(chan struct{}, 4)

		httpHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/v0/management/usage-queue") {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `[]`)
				return
			}
			http.NotFound(w, r)
		})
		var srv *testutil.MockRESPServer
		srv = testutil.NewDualProtoCPAServer(t, httpHandler, testutil.MockRESPOptions{
			ExpectedKey: "secret",
			OnSubscribe: func(string) {
				if onSubReady.CompareAndSwap(true, false) {
					failSubObserve.Store(true)
					_ = srv.Publish("usage", makeEvent("sub-lost-observe-err"))
					promoteAttempted <- struct{}{}
				}
			},
		})
		srv.SetDropAfterAuth(true)

		db := newTestStore(t)
		usageHandler := &raceSafeUsageHandler{}
		manager := NewManager(testConfig(t, "auto"), db)
		manager.SetUsageEventHandler(usageHandler)
		manager.SetSubscribeRetryDelays([]time.Duration{5 * time.Millisecond, 5 * time.Millisecond, 5 * time.Millisecond})
		manager.SetPromoteBackoffSchedule([]time.Duration{15 * time.Millisecond, 5 * time.Second}, 5*time.Second)
		manager.SetPromoteProbeTimeout(2 * time.Second)

		observedCh := make(chan ObservationEvent, 32)
		var discMu sync.Mutex
		var disconnects []string
		manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
			if ev.Transport == "subscribe" && failSubObserve.CompareAndSwap(true, false) {
				return errors.New("forced notifyObserved failure")
			}
			observedCh <- ev
			return nil
		}, func(_ context.Context, _ uint64, transport string) {
			discMu.Lock()
			disconnects = append(disconnects, transport)
			discMu.Unlock()
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          srv.URL(),
			ManagementKey:           "secret",
			CollectorMode:           "auto",
			Queue:                   "usage",
			PopSide:                 "left",
			BatchSize:               10,
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       45_000,
			RetentionBudgetVerified: true,
		})
		defer func() { _ = manager.StopAndWait(context.Background()) }()

		select {
		case <-observedCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for HTTP fallback")
		}
		onSubReady.Store(true)
		srv.SetDropAfterAuth(false)
		select {
		case <-promoteAttempted:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for promote attempt")
		}

		waitForForceGapObserveAfter(t, observedCh, 5*time.Second)
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			discMu.Lock()
			discCount := len(disconnects)
			discMu.Unlock()
			st := manager.Status()
			if srv.SubscribersCount() == 0 && st.Transport == "http" && st.SourceContinuityRisk && discCount >= 1 && usageHandler.Count() == 0 {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("notifyObserved failure during promote did not fail closed: subs=%d status=%+v ids=%v", srv.SubscribersCount(), manager.Status(), usageHandler.RequestIDs())
	})
}

func TestForcedGapReconnectAndSubsequentHeartbeatPreserveRisk(t *testing.T) {
	srv := testutil.NewMockRESPServer(t, testutil.MockRESPOptions{ExpectedKey: "secret"})
	db := newTestStore(t)
	manager := NewManager(testConfig(t, "subscribe"), db)
	manager.SetRuntimeIncarnationFunc(func(context.Context) (string, bool) { return "inc-1", true })

	observedCh := make(chan ObservationEvent, 16)
	manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
		observedCh <- ev
		return nil
	}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager.Start(ctx, RuntimeConfig{
		CPAUpstreamURL:          srv.URL(),
		ManagementKey:           "secret",
		CollectorMode:           "subscribe",
		Queue:                   "usage",
		PopSide:                 "left",
		BatchSize:               10,
		PollInterval:            15 * time.Millisecond,
		RetentionBudgetMS:       1_000, // 333ms heartbeat cadence
		RetentionBudgetVerified: true,
	})
	defer func() { _ = manager.StopAndWait(context.Background()) }()

	select {
	case <-observedCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for initial observe")
	}

	// Unexpected disconnect -> forced-gap reconnect.
	srv.DropSubscribers()
	var reconnectEv ObservationEvent
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev := <-observedCh:
			if ev.ForceGapAdvance {
				reconnectEv = ev
				goto gotReconnect
			}
		case <-deadline:
			t.Fatal("timed out waiting for forced-gap reconnect")
		}
	}
gotReconnect:
	if !manager.Status().SourceContinuityRisk {
		t.Fatal("SourceContinuityRisk was cleared on forced-gap reconnect")
	}

	// Wait for at least one subsequent routine heartbeat (ForceGapAdvance=false)
	// and verify SourceContinuityRisk stays true.
	deadline = time.After(5 * time.Second)
	for {
		select {
		case ev := <-observedCh:
			if !ev.ForceGapAdvance && ev.ObservedAtMS > reconnectEv.ObservedAtMS {
				if !manager.Status().SourceContinuityRisk {
					t.Fatal("subsequent routine heartbeat falsely cleared SourceContinuityRisk")
				}
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for subsequent subscribe heartbeat")
		}
	}
}

func TestCrossRunSubscribeRestartWithChangedOrUnverifiedIncarnationForcesGap(t *testing.T) {
	for _, tc := range []struct {
		name       string
		secondInc  func(context.Context) (string, bool)
	}{
		{
			name:      "changed_incarnation",
			secondInc: func(context.Context) (string, bool) { return "inc-2", true },
		},
		{
			name:      "unverified_incarnation",
			secondInc: func(context.Context) (string, bool) { return "", false },
		},
		{
			name:      "nil_incarnation_checker",
			secondInc: nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := testutil.NewMockRESPServer(t, testutil.MockRESPOptions{ExpectedKey: "secret"})
			db := newTestStore(t)
			manager := NewManager(testConfig(t, "subscribe"), db)
			manager.SetRuntimeIncarnationFunc(func(context.Context) (string, bool) { return "inc-1", true })

			observedCh := make(chan ObservationEvent, 8)
			manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
				observedCh <- ev
				return nil
			}, nil)

			rtCfg := RuntimeConfig{
				CPAUpstreamURL:          srv.URL(),
				ManagementKey:           "secret",
				CollectorMode:           "subscribe",
				Queue:                   "usage",
				PopSide:                 "left",
				BatchSize:               10,
				PollInterval:            15 * time.Millisecond,
				RetentionBudgetMS:       45_000,
				RetentionBudgetVerified: true,
			}

			ctx1, cancel1 := context.WithCancel(context.Background())
			manager.Start(ctx1, rtCfg)
			select {
			case ev := <-observedCh:
				if ev.ForceGapAdvance || ev.Incarnation != "inc-1" {
					t.Fatalf("unexpected run 1 observe: %+v", ev)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for run 1 observe")
			}
			cancel1()
			if err := manager.StopAndWait(context.Background()); err != nil {
				t.Fatalf("StopAndWait run 1: %v", err)
			}
			for len(observedCh) > 0 {
				<-observedCh
			}

			manager.SetRuntimeIncarnationFunc(tc.secondInc)
			ctx2, cancel2 := context.WithCancel(context.Background())
			defer cancel2()
			manager.Start(ctx2, rtCfg)
			defer func() { _ = manager.StopAndWait(context.Background()) }()

			select {
			case ev := <-observedCh:
				if !ev.ForceGapAdvance {
					t.Fatalf("run 2 with %s should ForceGapAdvance=true, got %+v", tc.name, ev)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for run 2 observe")
			}
		})
	}
}

func TestCancelAtPromoteHandoffBoundaryClosesPromotedSubscriber(t *testing.T) {
	var onSubReady atomic.Bool
	var cancelOnPromote atomic.Bool
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	httpHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v0/management/usage-queue") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `[]`)
			return
		}
		http.NotFound(w, r)
	})
	srv := testutil.NewDualProtoCPAServer(t, httpHandler, testutil.MockRESPOptions{
		ExpectedKey: "secret",
		OnSubscribe: func(string) {
			if onSubReady.CompareAndSwap(true, false) {
				cancelOnPromote.Store(true)
			}
		},
	})
	srv.SetDropAfterAuth(true)

	db := newTestStore(t)
	manager := NewManager(testConfig(t, "auto"), db)
	manager.SetSubscribeRetryDelays([]time.Duration{5 * time.Millisecond, 5 * time.Millisecond, 5 * time.Millisecond})
	manager.SetPromoteBackoffSchedule([]time.Duration{15 * time.Millisecond}, 50*time.Millisecond)
	manager.SetPromoteProbeTimeout(300 * time.Millisecond)

	observedCh := make(chan ObservationEvent, 16)
	manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
		if ev.Transport == "subscribe" && cancelOnPromote.CompareAndSwap(true, false) {
			// Cancel right at the promotion handoff boundary!
			cancel()
		}
		observedCh <- ev
		return nil
	}, nil)

	manager.Start(ctx, RuntimeConfig{
		CPAUpstreamURL:          srv.URL(),
		ManagementKey:           "secret",
		CollectorMode:           "auto",
		Queue:                   "usage",
		PopSide:                 "left",
		BatchSize:               10,
		PollInterval:            15 * time.Millisecond,
		RetentionBudgetMS:       45_000,
		RetentionBudgetVerified: true,
	})

	select {
	case ev := <-observedCh:
		if ev.Transport != "http" {
			t.Fatalf("expected http fallback, got %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for http fallback")
	}

	onSubReady.Store(true)
	srv.SetDropAfterAuth(false)
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for promotion handoff cancellation")
	}
	if err := manager.StopAndWait(context.Background()); err != nil {
		t.Fatalf("StopAndWait: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && srv.SubscribersCount() > 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if subs := srv.SubscribersCount(); subs != 0 {
		t.Fatalf("promoted subscriber leaked after handoff cancellation: active subscribers = %d, want 0", subs)
	}
}

func TestAuthRefusalDuringTrialHoldAndTrialHoldDuringPromoteDrain(t *testing.T) {
	t.Run("auth_refusal_wins_over_trial_hold_with_zero_reconnects", func(t *testing.T) {
		middleware.SetProcessTrialHoldGate(nil)
		middleware.ReleaseProcessTrialHold()
		defer middleware.ReleaseProcessTrialHold()
		srv := testutil.NewMockRESPServer(t, testutil.MockRESPOptions{ExpectedKey: "secret"})
		db := newTestStore(t)
		manager := NewManager(testConfig(t, "subscribe"), db)
		manager.SetRuntimeIncarnationFunc(func(context.Context) (string, bool) { return "inc-1", true })

		observedCh := make(chan ObservationEvent, 8)
		manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
			observedCh <- ev
			return nil
		}, nil)
		authRefused := make(chan uint64, 1)
		manager.SetAuthRejectionRunHandler(func(runID uint64) {
			authRefused <- runID
		})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          srv.URL(),
			ManagementKey:           "secret",
			CollectorMode:           "subscribe",
			Queue:                   "usage",
			PopSide:                 "left",
			BatchSize:               10,
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       45_000,
			RetentionBudgetVerified: true,
		})
		defer func() { _ = manager.StopAndWait(context.Background()) }()

		select {
		case <-observedCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for subscribe observation")
		}
		// Confirm -NOAUTH on the active subscriber stops immediately with zero reconnects.
		subsBefore := len(srv.SubCalls())
		if n := srv.WriteRawToSubscribers("-NOAUTH Authentication required.\r\n"); n == 0 {
			t.Fatal("no live subscriber for -NOAUTH injection")
		}
		select {
		case <-authRefused:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for auth refusal handler")
		}
		time.Sleep(80 * time.Millisecond)
		if got := len(srv.SubCalls()); got != subsBefore {
			t.Fatalf("collector reconnected after -NOAUTH: sub calls %d -> %d", subsBefore, got)
		}

		// Also verify directly that consumeSubscribe rejects an ErrorReply("-NOAUTH")
		// even when holdTriggered / TrialHold is active concurrently.
		c2, err := resp.DialContext(context.Background(), srv.URL(), false)
		if err != nil {
			t.Fatalf("DialContext: %v", err)
		}
		defer func() { _ = c2.Close() }()
		if err := c2.Auth("secret"); err != nil {
			t.Fatalf("Auth: %v", err)
		}
		if err := c2.Subscribe("usage"); err != nil {
			t.Fatalf("Subscribe: %v", err)
		}
		if n := srv.WriteRawToSubscribers("-NOAUTH Authentication required.\r\n"); n == 0 {
			t.Fatal("no subscriber for direct -NOAUTH check")
		}
		trialHold, _, subErr := manager.consumeSubscribe(
			ctx,
			RuntimeConfig{CPAUpstreamURL: srv.URL(), ManagementKey: "secret"},
			c2,
			"src",
			"tgt",
			1,
			&pollRunObservationState{observed: true},
			nil,
			manager.nowMS(),
		)
		if trialHold {
			t.Fatal("consumeSubscribe treated -NOAUTH as clean trialHold")
		}
		if !isAuthRefusal(subErr) {
			t.Fatalf("expected auth refusal error, got %v", subErr)
		}
	})

	t.Run("trial_hold_during_final_promote_drain_aborts_promotion_cleanly", func(t *testing.T) {
		middleware.SetProcessTrialHoldGate(nil)
		middleware.ReleaseProcessTrialHold()
		defer middleware.ReleaseProcessTrialHold()
		var onSubReady atomic.Bool
		var triggerHoldOnPop atomic.Bool
		popEntered := make(chan struct{}, 2)
		popRelease := make(chan struct{})

		httpHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/v0/management/usage-queue") {
				if triggerHoldOnPop.CompareAndSwap(true, false) {
					popEntered <- struct{}{}
					<-popRelease
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `[]`)
				return
			}
			http.NotFound(w, r)
		})
		var srv *testutil.MockRESPServer
		srv = testutil.NewDualProtoCPAServer(t, httpHandler, testutil.MockRESPOptions{
			ExpectedKey: "secret",
			OnSubscribe: func(string) {
				if onSubReady.CompareAndSwap(true, false) {
					triggerHoldOnPop.Store(true)
					_ = srv.Publish("usage", `{"request_id":"sub-lost-trial-hold","timestamp":"2026-05-06T00:03:01Z","provider":"openai","model":"gpt-4o","api_key":"sk-1","input_tokens":3,"output_tokens":2}`)
				}
			},
		})
		srv.SetDropAfterAuth(true)

		db := newTestStore(t)
		usageHandler := &raceSafeUsageHandler{}
		manager := NewManager(testConfig(t, "auto"), db)
		manager.SetUsageEventHandler(usageHandler)
		manager.SetSubscribeRetryDelays([]time.Duration{5 * time.Millisecond, 5 * time.Millisecond, 5 * time.Millisecond})
		manager.SetPromoteBackoffSchedule([]time.Duration{15 * time.Millisecond, 5 * time.Second}, 5*time.Second)
		manager.SetPromoteProbeTimeout(300 * time.Millisecond)

		observedCh := make(chan ObservationEvent, 32)
		var discMu sync.Mutex
		var disconnects []string
		manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
			observedCh <- ev
			return nil
		}, func(_ context.Context, _ uint64, transport string) {
			discMu.Lock()
			disconnects = append(disconnects, transport)
			discMu.Unlock()
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          srv.URL(),
			ManagementKey:           "secret",
			CollectorMode:           "auto",
			Queue:                   "usage",
			PopSide:                 "left",
			BatchSize:               10,
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       45_000,
			RetentionBudgetVerified: true,
		})
		defer func() { _ = manager.StopAndWait(context.Background()) }()

		select {
		case <-observedCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for HTTP fallback")
		}
		onSubReady.Store(true)
		srv.SetDropAfterAuth(false)

		select {
		case <-popEntered:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for final HTTP promotion drain")
		}
		middleware.EngageProcessTrialHold()
		close(popRelease)
		// Promotion must abort cleanly, closing probeClient, quiescing with zero SQLite writes during hold, and latching risk.
		deadline := time.Now().Add(5 * time.Second)
		for {
			st := manager.Status()
			if srv.SubscribersCount() == 0 && st.Transport == "http" && st.SourceContinuityRisk {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("TrialHold during promote drain did not close probeClient & latch risk: subs=%d status=%+v", srv.SubscribersCount(), st)
			}
			time.Sleep(15 * time.Millisecond)
		}
		qctx, qcancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer qcancel()
		if err := manager.QuiesceForTrialHold(qctx); err != nil {
			t.Fatalf("QuiesceForTrialHold: %v", err)
		}
		discMu.Lock()
		heldDisc := len(disconnects)
		discMu.Unlock()
		if heldDisc != 0 {
			t.Fatalf("expected zero disconnect DB writes during active TrialHold, got %v", disconnects)
		}

		// Releasing TrialHold must immediately trigger disconnect persistence and ForceGapAdvance on next HTTP observation.
		middleware.ReleaseProcessTrialHold()
		waitForForceGapObserveAfter(t, observedCh, 5*time.Second)
		discMu.Lock()
		postDisc := len(disconnects)
		discMu.Unlock()
		if postDisc == 0 || !manager.Status().SourceContinuityRisk || usageHandler.Count() != 0 {
			t.Fatalf("post-TrialHold recovery missed gap/risk invariant: disconnects=%v status=%+v ids=%v", disconnects, manager.Status(), usageHandler.RequestIDs())
		}
	})
}

func TestShortVerifiedRetentionHeartbeatCadence(t *testing.T) {
	for _, budgetMS := range []int64{4_000, 1_000} {
		t.Run(fmt.Sprintf("retention_%dms", budgetMS), func(t *testing.T) {
			srv := testutil.NewMockRESPServer(t, testutil.MockRESPOptions{ExpectedKey: "secret"})
			db := newTestStore(t)
			manager := NewManager(testConfig(t, "subscribe"), db)
			manager.SetRuntimeIncarnationFunc(func(context.Context) (string, bool) { return "inc-short", true })

			observedCh := make(chan ObservationEvent, 16)
			manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
				observedCh <- ev
				return nil
			}, nil)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			manager.Start(ctx, RuntimeConfig{
				CPAUpstreamURL:          srv.URL(),
				ManagementKey:           "secret",
				CollectorMode:           "subscribe",
				Queue:                   "usage",
				PopSide:                 "left",
				BatchSize:               10,
				PollInterval:            15 * time.Millisecond,
				RetentionBudgetMS:       budgetMS,
				RetentionBudgetVerified: true,
			})
			defer func() { _ = manager.StopAndWait(context.Background()) }()

			var first, second ObservationEvent
			select {
			case first = <-observedCh:
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for initial subscribe observe")
			}
			select {
			case second = <-observedCh:
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for short-retention subscribe heartbeat")
			}
			elapsed := second.ObservedAtMS - first.ObservedAtMS
			if elapsed <= 0 || elapsed >= budgetMS {
				t.Fatalf("heartbeat elapsed = %dms for retention=%dms, want strictly within (0, %dms)", elapsed, budgetMS, budgetMS)
			}
			if second.ForceGapAdvance {
				t.Fatalf("healthy short-retention heartbeat unexpectedly set ForceGapAdvance=true: %+v", second)
			}
		})
	}
}

func TestNilAndEmptyIncarnationCheckerFailClosedOnCleanHoldReconnect(t *testing.T) {
	for _, tc := range []struct {
		name    string
		checker func(context.Context) (string, bool)
	}{
		{name: "nil_checker", checker: nil},
		{name: "empty_unverified_checker", checker: func(context.Context) (string, bool) { return "", false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			middleware.SetProcessTrialHoldGate(nil)
			middleware.ReleaseProcessTrialHold()
			defer middleware.ReleaseProcessTrialHold()
			srv := testutil.NewMockRESPServer(t, testutil.MockRESPOptions{ExpectedKey: "secret"})
			db := newTestStore(t)
			manager := NewManager(testConfig(t, "subscribe"), db)
			manager.SetRuntimeIncarnationFunc(tc.checker)

			observedCh := make(chan ObservationEvent, 8)
			manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
				observedCh <- ev
				return nil
			}, nil)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			manager.Start(ctx, RuntimeConfig{
				CPAUpstreamURL:          srv.URL(),
				ManagementKey:           "secret",
				CollectorMode:           "subscribe",
				Queue:                   "usage",
				PopSide:                 "left",
				BatchSize:               10,
				PollInterval:            15 * time.Millisecond,
				RetentionBudgetMS:       45_000,
				RetentionBudgetVerified: true,
			})
			defer func() { _ = manager.StopAndWait(context.Background()) }()

			select {
			case <-observedCh:
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for initial observe")
			}
			middleware.EngageProcessTrialHold()
			time.Sleep(35 * time.Millisecond)
			middleware.ReleaseProcessTrialHold()
			select {
			case ev := <-observedCh:
				if !ev.ForceGapAdvance {
					t.Fatalf("%s must fail closed (ForceGapAdvance=true) on TrialHold reconnect, got %+v", tc.name, ev)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for reconnect observe")
			}
		})
	}
}

func TestMockRESPRPOPFIFOOrderingAndPubSubPongInterleavedWithBackoffSchedule(t *testing.T) {
	t.Run("mock_rpop_and_lpop_both_return_fifo_oldest_first", func(t *testing.T) {
		srv := testutil.NewMockRESPServer(t, testutil.MockRESPOptions{ExpectedKey: "secret"})
		srv.Enqueue("oldest-1", "middle-2", "newest-3")
		client, err := resp.DialContext(context.Background(), srv.URL(), false)
		if err != nil {
			t.Fatalf("DialContext: %v", err)
		}
		defer func() { _ = client.Close() }()
		if err := client.Auth("secret"); err != nil {
			t.Fatalf("Auth: %v", err)
		}
		got, err := client.Pop("usage", "right", 2)
		if err != nil {
			t.Fatalf("RPOP 2: %v", err)
		}
		if len(got) != 2 || got[0] != "oldest-1" || got[1] != "middle-2" {
			t.Fatalf("RPOP returned %v, want FIFO [oldest-1 middle-2]", got)
		}
		rest, err := client.Pop("usage", "left", 2)
		if err != nil {
			t.Fatalf("LPOP remaining: %v", err)
		}
		if len(rest) != 1 || rest[0] != "newest-3" {
			t.Fatalf("LPOP remaining = %v, want [newest-3]", rest)
		}
	})

	t.Run("interleaved_live_message_before_cpa_pubsub_pong_array", func(t *testing.T) {
		interleaved := `{"request_id":"interleaved-before-pong","timestamp":"2026-05-06T00:04:01Z","provider":"openai","model":"gpt-4o","api_key":"sk-1","input_tokens":6,"output_tokens":4}`
		var pushedOnce atomic.Bool
		srv := testutil.NewMockRESPServer(t, testutil.MockRESPOptions{
			ExpectedKey: "secret",
			BeforePing: func(subscribed bool, writeRaw func(string) error) bool {
				if subscribed && pushedOnce.CompareAndSwap(false, true) {
					// Interleave a live message frame BEFORE the CPA 2-element Pub/Sub PONG array.
					msgFrame := fmt.Sprintf("*3\r\n$7\r\nmessage\r\n$5\r\nusage\r\n$%d\r\n%s\r\n", len(interleaved), interleaved)
					_ = writeRaw(msgFrame)
					_ = writeRaw("*2\r\n$4\r\npong\r\n$0\r\n\r\n")
					return true
				}
				return false
			},
		})

		db := newTestStore(t)
		usageHandler := &raceSafeUsageHandler{}
		manager := NewManager(testConfig(t, "subscribe"), db)
		manager.SetUsageEventHandler(usageHandler)
		manager.SetRuntimeIncarnationFunc(func(context.Context) (string, bool) { return "inc-pong", true })

		observedCh := make(chan ObservationEvent, 16)
		manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
			observedCh <- ev
			return nil
		}, nil)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          srv.URL(),
			ManagementKey:           "secret",
			CollectorMode:           "subscribe",
			Queue:                   "usage",
			PopSide:                 "left",
			BatchSize:               10,
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       1_000,
			RetentionBudgetVerified: true,
		})
		defer func() { _ = manager.StopAndWait(context.Background()) }()

		select {
		case <-observedCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for initial observe")
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			ids := usageHandler.RequestIDs()
			if len(ids) == 1 && ids[0] == "interleaved-before-pong" && srv.PingCount() >= 1 {
				if manager.Status().SourceContinuityRisk {
					t.Fatal("unexpected continuity risk after interleaved message + Pub/Sub PONG")
				}
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("did not consume interleaved message before Pub/Sub PONG: ids=%v pings=%d", usageHandler.RequestIDs(), srv.PingCount())
	})

	t.Run("promote_backoff_schedule_progression_and_stable_reset", func(t *testing.T) {
		schedule := []time.Duration{30 * time.Second, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute}
		p := &autoPromoteState{schedule: schedule, stableReset: 10 * time.Minute}
		now := int64(1_000_000)

		p.noteTransientFallback(now)
		if got := p.nextProbeAtMS - now; got != (30 * time.Second).Milliseconds() {
			t.Fatalf("initial transient fallback delay = %dms, want 30000ms", got)
		}
		p.onProbeFailure(now, false)
		if got := p.nextProbeAtMS - now; got != (2 * time.Minute).Milliseconds() {
			t.Fatalf("step 1 delay = %dms, want 120000ms", got)
		}
		p.onProbeFailure(now, false)
		if got := p.nextProbeAtMS - now; got != (5 * time.Minute).Milliseconds() {
			t.Fatalf("step 2 delay = %dms, want 300000ms", got)
		}
		p.onProbeFailure(now, false)
		if got := p.nextProbeAtMS - now; got != (15 * time.Minute).Milliseconds() {
			t.Fatalf("step 3 delay = %dms, want 900000ms", got)
		}
		// Additional failure clamps at tail.
		p.onProbeFailure(now, false)
		if got := p.nextProbeAtMS - now; got != (15 * time.Minute).Milliseconds() {
			t.Fatalf("clamped tail delay = %dms, want 900000ms", got)
		}

		// Stable reset returns schedule back to initial step.
		p.reset()
		p.noteTransientFallback(now)
		if got := p.nextProbeAtMS - now; got != (30 * time.Second).Milliseconds() {
			t.Fatalf("post-reset transient delay = %dms, want 30000ms", got)
		}
		// Structural unsupported jumps straight to tail.
		p.noteStructuralUnsupported(now)
		if got := p.nextProbeAtMS - now; got != (15 * time.Minute).Milliseconds() {
			t.Fatalf("structural unsupported delay = %dms, want 900000ms", got)
		}
	})
}

type scriptedSubscribeConnServer struct {
	ln           net.Listener
	mu           sync.Mutex
	conns        []net.Conn
	subAttempts  atomic.Int32
	beforeSubAck func(attempt int32, conn net.Conn)
}

func newScriptedSubscribeConnServer(t *testing.T, beforeSubAck func(attempt int32, conn net.Conn)) *scriptedSubscribeConnServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen scripted subscribe server: %v", err)
	}
	s := &scriptedSubscribeConnServer{
		ln:           ln,
		beforeSubAck: beforeSubAck,
	}
	go s.acceptLoop()
	t.Cleanup(func() {
		_ = ln.Close()
		s.mu.Lock()
		for _, c := range s.conns {
			_ = c.Close()
		}
		s.conns = nil
		s.mu.Unlock()
	})
	return s
}

func (s *scriptedSubscribeConnServer) URL() string {
	return "http://" + s.ln.Addr().String()
}

func (s *scriptedSubscribeConnServer) acceptLoop() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conns = append(s.conns, conn)
		s.mu.Unlock()
		go s.serve(conn)
	}
}

func (s *scriptedSubscribeConnServer) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	reader := bufio.NewReader(conn)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		if !strings.HasPrefix(line, "*") {
			return
		}
		argCount, err := strconv.Atoi(strings.TrimSpace(line[1:]))
		if err != nil || argCount <= 0 {
			return
		}
		args := make([]string, 0, argCount)
		for range argCount {
			hdr, err := reader.ReadString('\n')
			if err != nil || !strings.HasPrefix(hdr, "$") {
				return
			}
			size, err := strconv.Atoi(strings.TrimSpace(hdr[1:]))
			if err != nil || size < 0 {
				return
			}
			buf := make([]byte, size+2)
			if _, err := io.ReadFull(reader, buf); err != nil {
				return
			}
			args = append(args, string(buf[:size]))
		}
		cmd := strings.ToUpper(args[0])
		switch cmd {
		case "AUTH":
			_, _ = io.WriteString(conn, "+OK\r\n")
		case "SUBSCRIBE":
			attempt := s.subAttempts.Add(1)
			if s.beforeSubAck != nil {
				s.beforeSubAck(attempt, conn)
			}
			ch := "usage"
			if len(args) > 1 {
				ch = args[1]
			}
			ack := fmt.Sprintf("*3\r\n$9\r\nsubscribe\r\n$%d\r\n%s\r\n:1\r\n", len(ch), ch)
			if _, err := io.WriteString(conn, ack); err != nil {
				return
			}
		case "PING":
			_, _ = io.WriteString(conn, "*2\r\n$4\r\npong\r\n$0\r\n\r\n")
		case "LPOP", "RPOP":
			_, _ = io.WriteString(conn, "*0\r\n")
		default:
			_, _ = io.WriteString(conn, "-ERR unsupported\r\n")
		}
	}
}

func TestRunSubscribePostSubscribeUnreadCloseFailsClosed(t *testing.T) {
	makeEvent := func(id string) string {
		return fmt.Sprintf(`{"request_id":%q,"timestamp":"2026-05-06T00:05:01Z","provider":"openai","model":"gpt-4o","api_key":"sk-1","input_tokens":3,"output_tokens":2}`, id)
	}

	t.Run("trial_hold_after_subscribe_before_begin_poll_with_observed_true", func(t *testing.T) {
		middleware.SetProcessTrialHoldGate(nil)
		middleware.ReleaseProcessTrialHold()
		defer middleware.ReleaseProcessTrialHold()

		conn2Entered := make(chan struct{}, 1)
		conn2Closed := make(chan struct{}, 1)
		srv := newScriptedSubscribeConnServer(t, func(attempt int32, conn net.Conn) {
			if attempt == 2 {
				// Engage TrialHold BEFORE writing SUBSCRIBE ack so dialed.Subscribe succeeds
				// while beginPoll() immediately returns !ok on conn2.
				middleware.EngageProcessTrialHold()
				conn2Entered <- struct{}{}
				go func() {
					payload := makeEvent("lost-on-unread-conn2")
					frame := fmt.Sprintf("*3\r\n$7\r\nmessage\r\n$5\r\nusage\r\n$%d\r\n%s\r\n", len(payload), payload)
					_, _ = io.WriteString(conn, frame)
					buf := make([]byte, 1)
					for {
						if _, err := conn.Read(buf); err != nil {
							select {
							case conn2Closed <- struct{}{}:
							default:
							}
							return
						}
					}
				}()
			}
		})

		db := newTestStore(t)
		usageHandler := &raceSafeUsageHandler{}
		manager := NewManager(testConfig(t, "subscribe"), db)
		manager.SetUsageEventHandler(usageHandler)
		manager.SetRuntimeIncarnationFunc(func(context.Context) (string, bool) { return "inc-stable", true })

		observedCh := make(chan ObservationEvent, 16)
		var discMu sync.Mutex
		var disconnects []string
		manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
			observedCh <- ev
			return nil
		}, func(_ context.Context, _ uint64, transport string) {
			discMu.Lock()
			disconnects = append(disconnects, transport)
			discMu.Unlock()
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          srv.URL(),
			ManagementKey:           "secret",
			CollectorMode:           "subscribe",
			Queue:                   "usage",
			PopSide:                 "left",
			BatchSize:               10,
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       45_000,
			RetentionBudgetVerified: true,
		})
		defer func() { _ = manager.StopAndWait(context.Background()) }()

		select {
		case ev := <-observedCh:
			if ev.ForceGapAdvance {
				t.Fatalf("initial subscribe observe should not set ForceGapAdvance: %+v", ev)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for initial observe")
		}

		// Clean TrialHold #1 sets cleanTrialHoldDisconnect=true while obs.observed==true.
		middleware.EngageProcessTrialHold()
		qctx1, qcancel1 := context.WithTimeout(context.Background(), 2*time.Second)
		defer qcancel1()
		if err := manager.QuiesceForTrialHold(qctx1); err != nil {
			t.Fatalf("QuiesceForTrialHold #1: %v", err)
		}
		time.Sleep(25 * time.Millisecond)
		middleware.ReleaseProcessTrialHold()

		select {
		case <-conn2Entered:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for conn2 SUBSCRIBE")
		}
		select {
		case <-conn2Closed:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for conn2 to be closed unread")
		}
		waitFor(t, func() bool { return manager.Status().SourceContinuityRisk })
		qctx2, qcancel2 := context.WithTimeout(context.Background(), 2*time.Second)
		defer qcancel2()
		if err := manager.QuiesceForTrialHold(qctx2); err != nil {
			t.Fatalf("QuiesceForTrialHold #2: %v", err)
		}
		discMu.Lock()
		heldDisc := len(disconnects)
		discMu.Unlock()
		if heldDisc != 0 {
			t.Fatalf("expected zero disconnect DB writes during TrialHold #2, got %v", disconnects)
		}

		// Releasing TrialHold #2 must reconnect with ForceGapAdvance=true and persist disconnect.
		middleware.ReleaseProcessTrialHold()
		select {
		case ev := <-observedCh:
			if !ev.ForceGapAdvance {
				t.Fatalf("expected ForceGapAdvance=true after conn2 closed unread, got %+v", ev)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for conn3 reconnect observation")
		}
		discMu.Lock()
		postDisc := len(disconnects)
		discMu.Unlock()
		if postDisc == 0 || !manager.Status().SourceContinuityRisk || usageHandler.Count() != 0 {
			t.Fatalf("reconnect after unread conn2 close failed invariants: disconnects=%v status=%+v ids=%v", disconnects, manager.Status(), usageHandler.RequestIDs())
		}
	})

	t.Run("pre_observe_seq_gate_prevents_dial_and_post_subscribe_pre_seq_failure_fails_closed", func(t *testing.T) {
		middleware.SetProcessTrialHoldGate(nil)
		middleware.ReleaseProcessTrialHold()
		defer middleware.ReleaseProcessTrialHold()

		var preSeqOK atomic.Bool
		preSeqOK.Store(false)
		conn2Entered := make(chan struct{}, 1)
		conn2Closed := make(chan struct{}, 1)
		srv := newScriptedSubscribeConnServer(t, func(attempt int32, conn net.Conn) {
			if attempt == 2 {
				// Pre-Subscribe gate already passed; flip preSeqOK=false right before SUBSCRIBE ack.
				preSeqOK.Store(false)
				conn2Entered <- struct{}{}
				go func() {
					buf := make([]byte, 1)
					for {
						if _, err := conn.Read(buf); err != nil {
							select {
							case conn2Closed <- struct{}{}:
							default:
							}
							return
						}
					}
				}()
			}
		})

		db := newTestStore(t)
		manager := NewManager(testConfig(t, "subscribe"), db)
		manager.SetRuntimeIncarnationFunc(func(context.Context) (string, bool) { return "inc-preseq", true })
		manager.SetPreObserveSeqFunc(func(context.Context) (int64, bool) {
			return 11, preSeqOK.Load()
		})

		observedCh := make(chan ObservationEvent, 16)
		var discMu sync.Mutex
		var disconnects []string
		manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
			observedCh <- ev
			return nil
		}, func(_ context.Context, _ uint64, transport string) {
			discMu.Lock()
			disconnects = append(disconnects, transport)
			discMu.Unlock()
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          srv.URL(),
			ManagementKey:           "secret",
			CollectorMode:           "subscribe",
			Queue:                   "usage",
			PopSide:                 "left",
			BatchSize:               10,
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       45_000,
			RetentionBudgetVerified: true,
		})
		defer func() { _ = manager.StopAndWait(context.Background()) }()

		// Pre-Subscribe gate must prevent any SUBSCRIBE attempt while preSeqOK is false.
		time.Sleep(60 * time.Millisecond)
		if attempts := srv.subAttempts.Load(); attempts != 0 || manager.Status().SourceContinuityRisk {
			t.Fatalf("pre-Subscribe gate allowed subscribe attempts=%d or latched risk=%v", attempts, manager.Status().SourceContinuityRisk)
		}

		preSeqOK.Store(true)
		select {
		case ev := <-observedCh:
			if ev.ForceGapAdvance {
				t.Fatalf("initial observe unexpected ForceGapAdvance: %+v", ev)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for initial observe")
		}

		// Clean TrialHold #1 sets cleanTrialHoldDisconnect=true while obs.observed==true.
		middleware.EngageProcessTrialHold()
		qctx, qcancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer qcancel()
		if err := manager.QuiesceForTrialHold(qctx); err != nil {
			t.Fatalf("QuiesceForTrialHold: %v", err)
		}
		time.Sleep(25 * time.Millisecond)
		middleware.ReleaseProcessTrialHold()

		select {
		case <-conn2Entered:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for conn2 SUBSCRIBE")
		}
		select {
		case <-conn2Closed:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for conn2 to be closed unread")
		}
		waitFor(t, func() bool {
			discMu.Lock()
			n := len(disconnects)
			discMu.Unlock()
			return n >= 1 && manager.Status().SourceContinuityRisk
		})

		preSeqOK.Store(true)
		select {
		case ev := <-observedCh:
			if !ev.ForceGapAdvance {
				t.Fatalf("expected ForceGapAdvance=true after post-Subscribe preSeq abort, got %+v", ev)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for conn3 reconnect observe")
		}
		if !manager.Status().SourceContinuityRisk {
			t.Fatal("expected SourceContinuityRisk=true to remain latched")
		}
	})
}

func TestConsumeSubscribeUncleanCancelAndTrialHoldDisconnectNotification(t *testing.T) {
	t.Run("unclean_mid_frame_cancel_persists_disconnect_before_exit_and_advances_new_process", func(t *testing.T) {
		middleware.SetProcessTrialHoldGate(nil)
		middleware.ReleaseProcessTrialHold()
		defer middleware.ReleaseProcessTrialHold()

		srv := testutil.NewMockRESPServer(t, testutil.MockRESPOptions{ExpectedKey: "secret"})
		db := newTestStore(t)
		usageRepo := identityusage.New(db.SQLDB())

		var clock atomic.Int64
		clock.Store(100_000)
		wireCallbacks := func(m *Manager, observedCh chan<- ObservationEvent, discCount *atomic.Int32) {
			m.SetNowFunc(clock.Load)
			m.SetRuntimeIncarnationFunc(func(context.Context) (string, bool) { return "inc-cross-proc", true })
			m.SetPreObserveSeqFunc(func(context.Context) (int64, bool) { return 0, true })
			m.SetObservationCallbacks(func(ctx context.Context, ev ObservationEvent) error {
				err := usageRepo.RecordObservedCollectionStart(ctx, identityusageports.ObservedCollectionStart{
					ObservedAtMS:       ev.ObservedAtMS,
					RetainedQueue:      ev.RetainedQueue,
					Transport:          ev.Transport,
					SourceID:           ev.SourceID,
					TargetID:           ev.TargetID,
					Incarnation:        ev.Incarnation,
					RetentionBudgetMS:  ev.RetentionBudgetMS,
					ObservedDisableSeq: ev.PreObserveSeq,
					HasDisableSeq:      ev.PreObserveSeqSet,
					InitialRunObserve:  ev.InitialRunObserve,
					ForceGapAdvance:    ev.ForceGapAdvance,
				})
				if err == nil && observedCh != nil {
					observedCh <- ev
				}
				return err
			}, func(ctx context.Context, _ uint64, _ string) {
				discCount.Add(1)
				if err := usageRepo.RecordUnreplayedGap(ctx, clock.Load()); err != nil {
					t.Errorf("RecordUnreplayedGap: %v", err)
				}
			})
		}

		cfg := testConfig(t, "subscribe")
		m1 := NewManager(cfg, db)
		obs1 := make(chan ObservationEvent, 8)
		var disc1 atomic.Int32
		wireCallbacks(m1, obs1, &disc1)

		ctx1, cancel1 := context.WithCancel(context.Background())
		m1.Start(ctx1, RuntimeConfig{
			CPAUpstreamURL:          srv.URL(),
			ManagementKey:           "secret",
			CollectorMode:           "subscribe",
			Queue:                   "usage",
			PopSide:                 "left",
			BatchSize:               10,
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       45_000,
			RetentionBudgetVerified: true,
		})

		select {
		case <-obs1:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for m1 initial observe")
		}
		t0, err := usageRepo.CollectionStartedAtMS(context.Background())
		if err != nil || t0 != 100_000 {
			t.Fatalf("CollectionStartedAtMS=%d err=%v, want 100000", t0, err)
		}

		// Send partial frame so ReadMessageOrPong leaves idle boundary, then cancel.
		if n := srv.WriteRawToSubscribers("*3\r\n$7\r\nmessage\r\n$5\r\nusage\r\n$40\r\n{\"partial\""); n != 1 {
			t.Fatalf("WriteRawToSubscribers=%d, want 1", n)
		}
		time.Sleep(25 * time.Millisecond)
		clock.Store(105_000)
		cancel1()
		if stopErr := m1.StopAndWait(context.Background()); stopErr != nil && !errors.Is(stopErr, context.Canceled) {
			t.Fatalf("m1 StopAndWait: %v", stopErr)
		}

		// Must have already persisted disconnect BEFORE StopAndWait returned.
		if got := disc1.Load(); got != 1 {
			t.Fatalf("disconnects persisted before exit = %d, want 1", got)
		}
		if !m1.Status().SourceContinuityRisk {
			t.Fatal("expected m1 SourceContinuityRisk=true after unclean mid-frame cancel")
		}

		// New Manager process within retention window on same incarnation must advance CollectionStartedAtMS.
		clock.Store(110_000)
		m2 := NewManager(cfg, db)
		obs2 := make(chan ObservationEvent, 8)
		var disc2 atomic.Int32
		wireCallbacks(m2, obs2, &disc2)
		ctx2, cancel2 := context.WithCancel(context.Background())
		defer cancel2()
		m2.Start(ctx2, RuntimeConfig{
			CPAUpstreamURL:          srv.URL(),
			ManagementKey:           "secret",
			CollectorMode:           "subscribe",
			Queue:                   "usage",
			PopSide:                 "left",
			BatchSize:               10,
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       45_000,
			RetentionBudgetVerified: true,
		})
		defer func() { _ = m2.StopAndWait(context.Background()) }()

		select {
		case <-obs2:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for m2 observe")
		}
		t1, err := usageRepo.CollectionStartedAtMS(context.Background())
		if err != nil || t1 <= t0 {
			t.Fatalf("new manager CollectionStartedAtMS=%d err=%v, want > %d (unreplayed gap recorded before m1 exit)", t1, err, t0)
		}
	})

	t.Run("unclean_mid_pong_cancel_persists_disconnect_before_exit", func(t *testing.T) {
		middleware.SetProcessTrialHoldGate(nil)
		middleware.ReleaseProcessTrialHold()
		defer middleware.ReleaseProcessTrialHold()

		pingArrived := make(chan struct{}, 1)
		releasePing := make(chan struct{})
		defer close(releasePing)
		var pingOnce atomic.Bool
		srv := testutil.NewMockRESPServer(t, testutil.MockRESPOptions{
			ExpectedKey: "secret",
			BeforePing: func(subscribed bool, _ func(string) error) bool {
				if subscribed && pingOnce.CompareAndSwap(false, true) {
					pingArrived <- struct{}{}
					<-releasePing
				}
				return false
			},
		})

		db := newTestStore(t)
		manager := NewManager(testConfig(t, "subscribe"), db)
		manager.SetRuntimeIncarnationFunc(func(context.Context) (string, bool) { return "inc-pong-cancel", true })
		observedCh := make(chan ObservationEvent, 8)
		var discCount atomic.Int32
		manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
			observedCh <- ev
			return nil
		}, func(_ context.Context, _ uint64, _ string) {
			discCount.Add(1)
		})

		ctx, cancel := context.WithCancel(context.Background())
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          srv.URL(),
			ManagementKey:           "secret",
			CollectorMode:           "subscribe",
			Queue:                   "usage",
			PopSide:                 "left",
			BatchSize:               10,
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       1_000,
			RetentionBudgetVerified: true,
		})

		select {
		case <-observedCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for initial observe")
		}
		select {
		case <-pingArrived:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for PING")
		}
		cancel()
		if err := manager.StopAndWait(context.Background()); err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("StopAndWait: %v", err)
		}
		if got := discCount.Load(); got != 1 {
			t.Fatalf("mid-PONG unclean cancel persisted disconnects=%d, want 1", got)
		}
		if !manager.Status().SourceContinuityRisk {
			t.Fatal("expected SourceContinuityRisk=true after mid-PONG cancel")
		}
	})

	t.Run("unexpected_disconnect_during_trial_hold_does_not_suppress_disconnect_notified", func(t *testing.T) {
		middleware.SetProcessTrialHoldGate(nil)
		middleware.ReleaseProcessTrialHold()
		defer middleware.ReleaseProcessTrialHold()

		srv := testutil.NewMockRESPServer(t, testutil.MockRESPOptions{ExpectedKey: "secret"})
		db := newTestStore(t)
		manager := NewManager(testConfig(t, "subscribe"), db)
		manager.SetRuntimeIncarnationFunc(func(context.Context) (string, bool) { return "inc-hold-disc", true })

		observedCh := make(chan ObservationEvent, 16)
		var discCount atomic.Int32
		manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
			observedCh <- ev
			return nil
		}, func(_ context.Context, _ uint64, _ string) {
			discCount.Add(1)
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.Start(ctx, RuntimeConfig{
			CPAUpstreamURL:          srv.URL(),
			ManagementKey:           "secret",
			CollectorMode:           "subscribe",
			Queue:                   "usage",
			PopSide:                 "left",
			BatchSize:               10,
			PollInterval:            15 * time.Millisecond,
			RetentionBudgetMS:       45_000,
			RetentionBudgetVerified: true,
		})
		defer func() { _ = manager.StopAndWait(context.Background()) }()

		select {
		case <-observedCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for initial observe")
		}

		// Send partial frame so ReadMessageOrPong exits idle boundary and returns ErrStreamPoisoned
		// when TrialHold closes the socket, forcing unexpected-disconnect path while TrialHold is active.
		if n := srv.WriteRawToSubscribers("*3\r\n$7\r\nmessage\r\n$5\r\nusage\r\n$40\r\n{\"partial\""); n != 1 {
			t.Fatalf("WriteRawToSubscribers=%d, want 1", n)
		}
		time.Sleep(25 * time.Millisecond)
		middleware.EngageProcessTrialHold()

		waitFor(t, func() bool {
			return srv.SubscribersCount() == 0 && manager.Status().SourceContinuityRisk
		})
		qctx, qcancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer qcancel()
		if err := manager.QuiesceForTrialHold(qctx); err != nil {
			t.Fatalf("QuiesceForTrialHold: %v", err)
		}
		if got := discCount.Load(); got != 0 {
			t.Fatalf("expected 0 disconnect DB writes during TrialHold, got %d", got)
		}

		// Release TrialHold: disconnectNotified must NOT have been prematurely set when beginPoll()
		// returned false, so reconnect must fire onUnreplayedDisconnect and ForceGapAdvance=true.
		middleware.ReleaseProcessTrialHold()
		select {
		case ev := <-observedCh:
			if !ev.ForceGapAdvance {
				t.Fatalf("expected ForceGapAdvance=true after TrialHold release, got %+v", ev)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for reconnect observation")
		}
		if got := discCount.Load(); got < 1 || !manager.Status().SourceContinuityRisk {
			t.Fatalf("disconnect notification was suppressed across TrialHold: disconnects=%d status=%+v", got, manager.Status())
		}
	})
}

func TestHeartbeatPersistIntervalMS(t *testing.T) {
	cases := []struct {
		name     string
		budgetMS int64
		verified bool
		want     int64
	}{
		{name: "verified_45s_budget", budgetMS: 45_000, verified: true, want: 11_250},
		{name: "verified_120s_budget_capped_at_30s", budgetMS: 120_000, verified: true, want: 30_000},
		{name: "verified_240s_budget_capped_at_30s", budgetMS: 240_000, verified: true, want: 30_000},
		{name: "verified_7500ms_budget", budgetMS: 7_500, verified: true, want: 1_875},
		{name: "verified_2000ms_budget", budgetMS: 2_000, verified: true, want: 500},
		{name: "verified_400ms_budget_floored_at_200ms", budgetMS: 400, verified: true, want: 200},
		{name: "verified_1ms_budget_floored_at_200ms", budgetMS: 1, verified: true, want: 200},
		{name: "verified_zero_budget_uses_unverified_default", budgetMS: 0, verified: true, want: 11_250},
		{name: "verified_negative_budget_uses_unverified_default", budgetMS: -1, verified: true, want: 11_250},
		{name: "unverified_zero_budget", budgetMS: 0, verified: false, want: 11_250},
		{name: "unverified_ignores_positive_budget", budgetMS: 2_000, verified: false, want: 11_250},
		{name: "unverified_ignores_large_budget", budgetMS: 120_000, verified: false, want: 11_250},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := heartbeatPersistIntervalMS(tc.budgetMS, tc.verified); got != tc.want {
				t.Fatalf("heartbeatPersistIntervalMS(%d, %v) = %d, want %d", tc.budgetMS, tc.verified, got, tc.want)
			}
		})
	}
}

func TestRetainedPollHTTPHeartbeatPersistenceCadence(t *testing.T) {
	runScenario := func(t *testing.T, budgetMS int64, verified bool, probeTimes []int64, wantObserved []int64) {
		t.Helper()
		db := newTestStore(t)
		cfg := testConfig(t, "http")
		manager := NewManager(cfg, db)

		var obsMu sync.Mutex
		var observed []int64
		manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
			obsMu.Lock()
			observed = append(observed, ev.ObservedAtMS)
			obsMu.Unlock()
			return nil
		}, nil)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		manager.mu.Lock()
		manager.cancel = cancel
		manager.starts = 1
		manager.status.Collector = "running"
		manager.mu.Unlock()

		runtimeCfg := RuntimeConfig{
			CPAUpstreamURL:          "http://cpa.local",
			ManagementKey:           "secret",
			CollectorMode:           "http",
			RetentionBudgetMS:       budgetMS,
			RetentionBudgetVerified: verified,
		}
		sourceID := ComputeSourceID("http", runtimeCfg, cfg.Queue)
		obs := &pollRunObservationState{}
		for _, nowMS := range probeTimes {
			manager.recordRetainedPollSuccess(ctx, 1, "http", runtimeCfg, sourceID, obs, nowMS, 0, false)
		}

		obsMu.Lock()
		got := append([]int64(nil), observed...)
		obsMu.Unlock()
		if len(got) != len(wantObserved) {
			t.Fatalf("observed times = %v, want %v", got, wantObserved)
		}
		for i := range wantObserved {
			if got[i] != wantObserved[i] {
				t.Fatalf("observed[%d] = %d, want %d (all=%v)", i, got[i], wantObserved[i], got)
			}
		}
	}

	t.Run("default_45s_budget_persists_every_11250ms", func(t *testing.T) {
		runScenario(t, MaxRetainedQueueOutageMS, true,
			[]int64{10_000, 15_000, 21_249, 21_250, 32_499, 32_500},
			[]int64{10_000, 21_250, 32_500},
		)
	})

	t.Run("large_verified_budget_caps_heartbeat_at_30s", func(t *testing.T) {
		runScenario(t, 240_000, true,
			[]int64{10_000, 25_000, 39_999, 40_000, 69_999, 70_000},
			[]int64{10_000, 40_000, 70_000},
		)
	})

	t.Run("short_verified_budget_scales_heartbeat_within_budget", func(t *testing.T) {
		runScenario(t, 4_000, true,
			[]int64{10_000, 10_999, 11_000, 11_999, 12_000},
			[]int64{10_000, 11_000, 12_000},
		)
	})
}
