package upgrade

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	domain "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	lineagerepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/credentiallineage"
	managersqlite "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpaauthfiles"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/credentiallineage"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func jsonHTTPResponse(status int, body any) *http.Response {
	raw, _ := json.Marshal(body)
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(string(raw))),
	}
}

func startMockLegacy1xCPAServer(t *testing.T, expectedKey string, files []map[string]any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+expectedKey {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
			return
		}
		if r.URL.Path == "/v8/management/credentials" {
			// Simulate 1.x CPA predating v8 management routes so FetchStrictInventory falls back to /v0/management/auth-files.
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/v0/management/auth-files" && r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"files": files})
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestCaptureSourceCredentialInventoryValidatesURLBeforeFetch(t *testing.T) {
	for _, tc := range []struct {
		url   string
		valid bool
	}{
		{"http://cpa-source.example.com:8317", true},
		{"https://cpamp-v1.internal.example.com", true},
		{"http://cpa_source.example.com", false},
		{"https://source.example.com/ya29.fixture", false},
	} {
		t.Run(tc.url, func(t *testing.T) {
			requests := 0
			client := cpaauthfiles.New(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				requests++
				if !strings.HasPrefix(req.URL.String(), tc.url+"/") {
					t.Errorf("unexpected request URL: %s", req.URL)
				}
				return jsonHTTPResponse(http.StatusOK, map[string]any{"files": []map[string]any{{
					"id": "codex.json", "name": "codex.json", "auth_index": "old", "provider": "codex",
				}}}), nil
			})})
			result, err := CaptureSourceCredentialInventory(context.Background(), CaptureSourceInventoryOptions{
				SourceURL: tc.url, SourceManagementKey: "src-key", Client: client, OutputPath: filepath.Join(t.TempDir(), "capture.json"),
			})
			if !tc.valid {
				if err == nil || requests != 0 {
					t.Fatalf("invalid URL was not rejected before fetch: requests=%d err=%v", requests, err)
				}
				return
			}
			if err != nil || requests != 1 {
				t.Fatalf("valid URL capture: requests=%d err=%v", requests, err)
			}
			capture, err := domain.ReadInventoryCaptureFile(result.OutputPath)
			if err != nil || capture.SourceBaseURL != tc.url || len(capture.Items) != 1 {
				t.Fatalf("invalid capture for %s: %+v (%v)", tc.url, capture, err)
			}
		})
	}
}

func TestCaptureSourceCredentialInventoryLive1xCPAAndZeroSecrets(t *testing.T) {
	const mgmtKey = "legacy-secret-mgmt-key-98765"
	const accessToken = "sk-live-secret-access-token-12345"
	const refreshToken = "rt-secret-refresh-token-67890"

	legacySrv := startMockLegacy1xCPAServer(t, mgmtKey, []map[string]any{
		{
			"id":            "codex-team-a.json",
			"name":          "codex-team-a.json",
			"auth_index":    "1111222233334444",
			"provider":      "codex",
			"account":       "alpha@example.com",
			"account_id":    "acc-alpha-01",
			"runtime_only":  false,
			"access_token":  accessToken,
			"refresh_token": refreshToken,
		},
		{
			"id":           "antigravity-plugin.json#slot-1",
			"name":         "antigravity-plugin.json",
			"auth_index":   "aaaa1111bbbb2222",
			"provider":     "antigravity",
			"account":      "beta@example.com",
			"account_id":   "acc-beta-02",
			"project_id":   "proj-beta-02",
			"runtime_only": true,
			"token":        accessToken,
		},
		{
			// Missing auth_index -> counted as skipped rather than failing capture.
			"id":       "incomplete.json",
			"name":     "incomplete.json",
			"provider": "codex",
		},
		{
			"id": "config-key", "name": "configured", "provider": "codex",
			"account_type": "api_key", "source": "memory",
		},
	})

	targetRoot := canonicalTempDir(t)
	wantPath := filepath.Join(t.TempDir(), "source-inventory.json")
	fixedNow := time.UnixMilli(1760000123000)

	res, err := CaptureSourceCredentialInventory(context.Background(), CaptureSourceInventoryOptions{
		SourceURL:           legacySrv.URL + "/",
		SourceManagementKey: mgmtKey,
		TargetRoot:          targetRoot,
		OutputPath:          wantPath,
		Now:                 func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("CaptureSourceCredentialInventory() error = %v", err)
	}

	if res.OutputPath != wantPath {
		t.Fatalf("OutputPath = %q, want %q", res.OutputPath, wantPath)
	}
	if res.TotalItems != 2 || res.OAuthFileCount != 1 || res.PluginVirtualCount != 1 || res.SkippedCount != 1 || res.SkippedConfigAPIKeyCount != 1 {
		t.Fatalf("counts mismatch: %+v", res)
	}
	if res.PersistedToDB {
		t.Fatal("PersistedToDB = true before upgrade run creates v2 DB, want false")
	}
	if _, err := os.Stat(TargetDatabasePath(targetRoot)); !os.IsNotExist(err) {
		t.Fatalf("v2 database should not be created during pre-stop capture, stat err = %v", err)
	}
	if res.SourceBaseURL != legacySrv.URL {
		t.Fatalf("SourceBaseURL = %q, want %q", res.SourceBaseURL, legacySrv.URL)
	}

	info, err := os.Stat(wantPath)
	if err != nil {
		t.Fatalf("stat capture file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("capture file mode = %o, want 0600", info.Mode().Perm())
	}

	rawFile, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatalf("read capture file: %v", err)
	}
	for _, secret := range []string{mgmtKey, accessToken, refreshToken} {
		if strings.Contains(string(rawFile), secret) {
			t.Fatalf("capture file leaked secret %q", secret)
		}
	}

	for _, original := range []string{string(rawFile), "unrelated existing file"} {
		out := filepath.Join(t.TempDir(), "occupied.json")
		if err := os.WriteFile(out, []byte(original), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := CaptureSourceCredentialInventory(context.Background(), CaptureSourceInventoryOptions{SourceURL: legacySrv.URL, SourceManagementKey: mgmtKey, OutputPath: out})
		if err == nil || !strings.Contains(err.Error(), "capture output path already exists; choose a new --out path") {
			t.Fatalf("occupied output refusal: %v", err)
		}
		if got, err := os.ReadFile(out); err != nil || string(got) != original {
			t.Fatalf("occupied output changed: %v", err)
		}
	}

	rawRes, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	for _, secret := range []string{mgmtKey, accessToken, refreshToken} {
		if strings.Contains(string(rawRes), secret) {
			t.Fatalf("result JSON leaked secret %q", secret)
		}
	}

	verified, err := domain.ReadInventoryCaptureFile(wantPath)
	if err != nil {
		t.Fatalf("ReadInventoryCaptureFile() error = %v", err)
	}
	builtFile, err := domain.BuildInventoryCaptureFile(verified)
	if err != nil {
		t.Fatalf("BuildInventoryCaptureFile() error = %v", err)
	}
	if builtFile.SHA256 != res.SHA256 || verified.CaptureID != res.CaptureID {
		t.Fatalf("verified capture mismatch: %+v vs result %+v", verified, res)
	}
	if len(verified.Items) != 2 {
		t.Fatalf("verified items = %d, want 2", len(verified.Items))
	}

	// Verify unauthorized error never leaks the management key.
	_, err = CaptureSourceCredentialInventory(context.Background(), CaptureSourceInventoryOptions{
		SourceURL:           legacySrv.URL,
		SourceManagementKey: "wrong-" + mgmtKey,
		OutputPath:          filepath.Join(t.TempDir(), "unused.json"),
	})
	if err == nil {
		t.Fatal("expected error for unauthorized management key")
	}
	if strings.Contains(err.Error(), mgmtKey) {
		t.Fatalf("error message leaked management key: %v", err)
	}
}

func TestCaptureSourceCredentialInventoryOptionalDBPersistenceAndLockSafety(t *testing.T) {
	const mgmtKey = "test-mgmt-key"
	legacySrv := startMockLegacy1xCPAServer(t, mgmtKey, []map[string]any{
		{
			"id":         "codex-db.json",
			"name":       "codex-db.json",
			"auth_index": "idx-db-1",
			"provider":   "codex",
			"account":    "dbuser@example.com",
			"account_id": "acc-db-1",
		},
	})

	// 1. Existing unlocked writable v2 DB -> persists to upgrade_source_credential_inventory.
	targetRoot := canonicalTempDir(t)
	dbPath := TargetDatabasePath(targetRoot)
	db, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open v2 DB: %v", err)
	}
	_ = db.Close()
	marker, err := processlock.Acquire(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := marker.Close(); err != nil {
		t.Fatal(err)
	}

	res, err := CaptureSourceCredentialInventory(context.Background(), CaptureSourceInventoryOptions{
		SourceURL:           legacySrv.URL,
		SourceManagementKey: mgmtKey,
		TargetRoot:          targetRoot,
		OutputPath:          filepath.Join(t.TempDir(), "capture.json"),
		Now:                 func() time.Time { return time.UnixMilli(1760000200000) },
	})
	if err != nil {
		t.Fatalf("CaptureSourceCredentialInventory() with unlocked DB error = %v", err)
	}
	if !res.PersistedToDB {
		t.Fatal("PersistedToDB = false for existing unlocked v2 DB, want true")
	}

	readDB, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("reopen v2 DB: %v", err)
	}
	defer func() { _ = readDB.Close() }()
	svc := credentiallineage.New(lineagerepo.New(readDB), nil)
	latest, err := svc.LatestSourceInventoryCapture(context.Background(), 1)
	if err != nil || latest == nil {
		t.Fatalf("LatestSourceInventoryCapture = (%v, %v), want captured row", latest, err)
	}
	if latest.CaptureID != res.CaptureID || len(latest.Items) != 1 {
		t.Fatalf("DB persisted capture = %+v, want CaptureID %q with 1 item", latest, res.CaptureID)
	}

	// 2. Locked DB -> skips DB persistence cleanly while still writing capture JSON file.
	lock, err := processlock.Acquire(dbPath)
	if err != nil {
		t.Fatalf("acquire process lock: %v", err)
	}
	defer func() { _ = lock.Close() }()

	lockedOut := filepath.Join(t.TempDir(), "locked-capture.json")
	lockedRes, err := CaptureSourceCredentialInventory(context.Background(), CaptureSourceInventoryOptions{
		SourceURL:           legacySrv.URL,
		SourceManagementKey: mgmtKey,
		TargetRoot:          targetRoot,
		OutputPath:          lockedOut,
		Now:                 func() time.Time { return time.UnixMilli(1760000300000) },
	})
	if err != nil {
		t.Fatalf("CaptureSourceCredentialInventory() while DB locked error = %v", err)
	}
	if lockedRes.PersistedToDB {
		t.Fatal("PersistedToDB = true while DB processlock held, want false")
	}
	if _, err := domain.ReadInventoryCaptureFile(lockedOut); err != nil {
		t.Fatalf("capture file not readable when DB was locked: %v", err)
	}
}

func TestImportCPALineageContainerVsHostAuthIndexAndZeroSecrets(t *testing.T) {
	const credentialSecret = "sk-cred-access-secret-value-xyz"
	fixture := newImportFixture(t, cleanSourceConfig, map[string]string{
		"codex-container.json": fmt.Sprintf(`{"type":"codex","access_token":%q,"account_id":"acc-1","email":"owner@example.com"}`, credentialSecret),
	})
	destination := newFakeDestinationCPA(t, "")
	runtime := newFakeImportRuntime(model.RuntimeStateOffline)
	runtime.staged = destination
	modTime := time.UnixMilli(1760000399000)
	if err := os.Chtimes(filepath.Join(fixture.cpaDir, cpaAuthDirectoryName, "codex-container.json"), modTime, modTime); err != nil {
		t.Fatal(err)
	}
	fileSize := len(fixture.credentials["codex-container.json"])

	// Pre-stop capture from 1.x container CPA with container-path auth_index.
	legacySrv := startMockLegacy1xCPAServer(t, "old-1x-mgmt-key", []map[string]any{
		{
			"id":         "codex-container.json",
			"name":       "codex-container.json",
			"auth_index": "old-container-idx-001",
			"provider":   "codex",
			"source":     "file", "path": "/root/.cli-proxy-api/codex-container.json",
			"size": fileSize, "modtime": modTime.Format(time.RFC3339Nano),
			"account":      "owner@example.com",
			"account_id":   "acc-1",
			"runtime_only": false,
		},
	})
	seedCaptureAuthority(t, fixture.legacyRoot, legacySrv.URL)
	execTarget(t, TargetDatabasePath(fixture.targetRoot), "delete from settings where key in ('manager_config_v1', 'setup')")
	capRes, err := CaptureSourceCredentialInventory(context.Background(), CaptureSourceInventoryOptions{
		SourceURL:           legacySrv.URL,
		SourceManagementKey: "old-1x-mgmt-key",
		TargetRoot:          fixture.targetRoot,
		OutputPath:          filepath.Join(t.TempDir(), "pre-stop.json"),
		Now:                 func() time.Time { return time.UnixMilli(1760000400000) },
	})
	if err != nil {
		t.Fatalf("CaptureSourceCredentialInventory() error = %v", err)
	}

	// Inject destination runtime auth-files observation with host-path auth_index.
	prevClient := testCPAImportAuthFilesClient
	inventoryRequests := 0
	changeGenerationDuringReadback := false
	testCPAImportAuthFilesClient = cpaauthfiles.New(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials" {
				inventoryRequests++
				if changeGenerationDuringReadback {
					runtime.restart()
				}
				return jsonHTTPResponse(http.StatusOK, map[string]any{
					"files": []map[string]any{
						{
							"id":         "codex-container.json",
							"name":       "codex-container.json",
							"auth_index": "new-host-idx-999",
							"provider":   "codex",
							"source":     "file", "path": "/runtime/auth/codex-container.json",
							"size": fileSize, "modtime": modTime.UnixMilli(),
							"account":      "owner@example.com",
							"account_id":   "acc-1",
							"runtime_only": false,
						},
					},
				}), nil
			}
			return http.DefaultTransport.RoundTrip(r)
		}),
	})
	t.Cleanup(func() { testCPAImportAuthFilesClient = prevClient })

	initial := importOptions(fixture, runtime, destination.url(), boolPointer(true))
	initial.SourceInventoryPath = capRes.OutputPath
	result, err := ImportCPA(context.Background(), initial)
	if err != nil {
		t.Fatalf("ImportCPA() error = %v", err)
	}
	if result.LineageStatus != "reconciled" {
		t.Fatalf("LineageStatus = %q, want reconciled", result.LineageStatus)
	}
	if result.LineageLinkedCount != 1 || result.LineageUnchangedCount != 0 || result.LineageUnresolvedCount != 0 {
		t.Fatalf("lineage counts = (linked=%d, unchanged=%d, unresolved=%d), want (1, 0, 0)",
			result.LineageLinkedCount, result.LineageUnchangedCount, result.LineageUnresolvedCount)
	}

	// Privacy rule: CPAImportResult must never leak raw filenames, emails, or secrets.
	encodedResult, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	for _, forbidden := range []string{"codex-container.json", "owner@example.com", credentialSecret, "old-1x-mgmt-key"} {
		if strings.Contains(string(encodedResult), forbidden) {
			t.Fatalf("CPAImportResult leaked %q: %s", forbidden, string(encodedResult))
		}
	}

	// Verify persisted lineage link in DB.
	db, err := managersqlite.Open(newTargetPaths(fixture.targetRoot).Database)
	if err != nil {
		t.Fatalf("open DB: %v", err)
	}
	defer func() { _ = db.Close() }()
	svc := credentiallineage.New(lineagerepo.New(db), nil)
	links, err := svc.List(context.Background(), domain.ListFilter{})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(links) != 1 {
		t.Fatalf("lineage links = %d, want 1", len(links))
	}
	link := links[0]
	if link.OldAuthIndex != "old-container-idx-001" || link.NewAuthIndex != "new-host-idx-999" {
		t.Fatalf("auth_index link = %s -> %s, want old-container-idx-001 -> new-host-idx-999", link.OldAuthIndex, link.NewAuthIndex)
	}
	if link.ProvenanceKind != domain.ProvenanceUpgradeVerified || link.SourceCaptureID != capRes.CaptureID {
		t.Fatalf("link provenance/capture = %q / %q, want %q / %q", link.ProvenanceKind, link.SourceCaptureID, domain.ProvenanceUpgradeVerified, capRes.CaptureID)
	}
	if link.UpgradeAttempt == "" || link.DestinationRuntimeGeneration == "" {
		t.Fatalf("expected non-empty UpgradeAttempt and DestinationRuntimeGeneration, got %q / %q", link.UpgradeAttempt, link.DestinationRuntimeGeneration)
	}

	if _, err := svc.Unlink(context.Background(), link.LineageKey, "operator_revoked"); err != nil {
		t.Fatal(err)
	}
	requestsBeforeReplay := inventoryRequests
	explicitPath := filepath.Join(t.TempDir(), "explicit.json")
	capture, err := domain.ReadInventoryCaptureFile(capRes.OutputPath)
	if err != nil {
		t.Fatal(err)
	}
	capture.CaptureID = fmt.Sprintf("src-inv-%d-000000000001", capture.CapturedAtMS)
	for i := range capture.Items {
		capture.Items[i].CaptureID = capture.CaptureID
	}
	if err := domain.WriteInventoryCaptureFile(explicitPath, capture); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(capRes.OutputPath, []byte("corrupt default"), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := importOptions(fixture, runtime, destination.url(), boolPointer(true))
	replay, err := ImportCPA(context.Background(), opts)
	if err != nil || !replay.AlreadyComplete || replay.LineageStatus != "recorded" || replay.LineagePreservedRevokedCount != 1 || inventoryRequests != requestsBeforeReplay {
		t.Fatalf("default replay = %+v, %v (inventory requests=%d, previously %d)", replay, err, inventoryRequests, requestsBeforeReplay)
	}
	opts.SourceInventoryPath = explicitPath
	changeGenerationDuringReadback = true
	replay, err = ImportCPA(context.Background(), opts)
	changeGenerationDuringReadback = false
	if err != nil || !replay.AlreadyComplete || replay.LineageStatus != "skipped_replay_generation_changed" || inventoryRequests != requestsBeforeReplay+1 {
		t.Fatalf("replay with generation change during readback = %+v, %v (inventory requests=%d)", replay, err, inventoryRequests)
	}
	requestsBeforeReplay = inventoryRequests
	for _, table := range []string{"upgrade_source_credential_captures", "upgrade_source_credential_inventory", "upgrade_credential_lineage_links"} {
		var count int
		if err := db.QueryRow("select count(*) from " + table).Scan(&count); err != nil || count != 1 {
			t.Fatalf("replay changed rows in %s: %d, %v", table, count, err)
		}
	}
	runtime.restart()
	runtime.mu.Lock()
	runtime.state = model.RuntimeStateOffline
	runtime.mu.Unlock()
	opts.SourceInventoryPath = explicitPath
	replay, err = ImportCPA(context.Background(), opts)
	if err != nil || !replay.AlreadyComplete || replay.LineageStatus != "skipped_replay_generation_changed" || replay.LineageLinkedCount != 0 || inventoryRequests != requestsBeforeReplay {
		t.Fatalf("explicit replay = %+v, %v (inventory requests=%d)", replay, err, inventoryRequests)
	}
	links, err = svc.List(context.Background(), domain.ListFilter{Status: domain.LinkStatusRevoked})
	if err != nil || len(links) != 1 || links[0].LineageKey != link.LineageKey || links[0].RevokeReason != "operator_revoked" {
		t.Fatalf("revocation changed during replay: %+v, %v", links, err)
	}
}

func TestImportCPACorruptedOrMissingExplicitSourceInventoryFailsClosed(t *testing.T) {
	// 1. Corrupted explicit capture file fails closed BEFORE completing cpa_config.
	t.Run("corrupted explicit file", func(t *testing.T) {
		fixture := newImportFixture(t, cleanSourceConfig, map[string]string{
			"codex-a.json": `{"type":"codex","access_token":"tok"}`,
		})
		destination := newFakeDestinationCPA(t, "")
		runtime := newFakeImportRuntime(model.RuntimeStateOffline)
		runtime.staged = destination

		capturePath := filepath.Join(t.TempDir(), "explicit-source-inventory.json")
		err := domain.WriteInventoryCaptureFile(capturePath, domain.InventoryCapture{
			CaptureID:          "src-inv-1760000500000-000000000001",
			UpgradeOperationID: 1,
			SourceBaseURL:      "http://127.0.0.1:8317",
			CapturedAtMS:       1760000500000,
			Items: []domain.InventoryObservation{
				{
					SourceAuthID:      "codex-a.json",
					AuthIndex:         "old-idx-1",
					Provider:          "codex",
					PhysicalName:      "codex-a.json",
					AccountSnapshot:   "a@example.com",
					AccountIDSnapshot: "acc-1",
					CredentialKind:    domain.CredentialKindOAuthFile,
					CapturedAtMS:      1760000500000,
				},
			},
		})
		if err != nil {
			t.Fatalf("WriteInventoryCaptureFile: %v", err)
		}
		raw, err := os.ReadFile(capturePath)
		if err != nil {
			t.Fatalf("read capture file: %v", err)
		}
		corrupted := strings.Replace(string(raw), "old-idx-1", "corrupted-idx-9", 1)
		if corrupted == string(raw) {
			t.Fatal("failed to mutate capture payload for corruption test")
		}
		if err := os.WriteFile(capturePath, []byte(corrupted), 0o600); err != nil {
			t.Fatalf("write corrupted capture file: %v", err)
		}

		opts := importOptions(fixture, runtime, destination.url(), boolPointer(true))
		opts.SourceInventoryPath = capturePath
		_, err = ImportCPA(context.Background(), opts)
		if !errors.Is(err, domain.ErrInvalidLineage) {
			t.Fatalf("corrupted explicit file error = %v, want ErrInvalidLineage", err)
		}
		if op := readOperation(t, fixture.targetRoot); op.Stage == model.UpgradeStageCPAImport || containsValue(op.DomainsDone, model.UpgradeDomainCPAConfig) {
			t.Fatalf("corrupted capture mutated completion: stage=%q domains=%v", op.Stage, op.DomainsDone)
		}
		assertLineageImportUntouched(t, runtime, destination)
	})

	// 2. Missing explicit capture file fails closed BEFORE completing cpa_config.
	t.Run("missing explicit file", func(t *testing.T) {
		fixture := newImportFixture(t, cleanSourceConfig, map[string]string{
			"codex-b.json": `{"type":"codex","access_token":"tok"}`,
		})
		destination := newFakeDestinationCPA(t, "")
		runtime := newFakeImportRuntime(model.RuntimeStateOffline)
		runtime.staged = destination

		opts := importOptions(fixture, runtime, destination.url(), boolPointer(true))
		opts.SourceInventoryPath = filepath.Join(t.TempDir(), "does-not-exist.json")
		_, err := ImportCPA(context.Background(), opts)
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("missing explicit file error = %v, want os.ErrNotExist", err)
		}
		if op := readOperation(t, fixture.targetRoot); op.Stage == model.UpgradeStageCPAImport || containsValue(op.DomainsDone, model.UpgradeDomainCPAConfig) {
			t.Fatalf("missing explicit capture mutated completion: stage=%q domains=%v", op.Stage, op.DomainsDone)
		}
		assertLineageImportUntouched(t, runtime, destination)
	})

	// 3. No source inventory anywhere -> gracefully skips without blocking ImportCPA.
	t.Run("missing capture gracefully skips", func(t *testing.T) {
		fixture := newImportFixture(t, cleanSourceConfig, map[string]string{
			"codex-c.json": `{"type":"codex","access_token":"tok"}`,
		})
		destination := newFakeDestinationCPA(t, "")
		runtime := newFakeImportRuntime(model.RuntimeStateOffline)
		runtime.staged = destination

		res, err := ImportCPA(context.Background(), importOptions(fixture, runtime, destination.url(), boolPointer(true)))
		if err != nil {
			t.Fatalf("ImportCPA() without source capture error = %v", err)
		}
		if res.LineageStatus != "skipped_no_source_inventory" {
			t.Fatalf("LineageStatus = %q, want skipped_no_source_inventory", res.LineageStatus)
		}
		if res.Stage != model.UpgradeStageCPAImport || !containsValue(res.DomainsDone, model.UpgradeDomainCPAConfig) {
			t.Fatalf("expected completed cpa_import, got stage=%q domains=%v", res.Stage, res.DomainsDone)
		}
	})
}

func TestReconcileCPAImportCredentialLineageVirtualAndNestedCases(t *testing.T) {
	setupCase := func(t *testing.T, sourceFiles []map[string]any, destFiles []map[string]any, receipts map[string]cpaImportCredentialReceipt) lineageReconcileSummary {
		t.Helper()
		targetRoot := canonicalTempDir(t)
		dbPath := TargetDatabasePath(targetRoot)
		db, err := managersqlite.Open(dbPath)
		if err != nil {
			t.Fatalf("open v2 DB: %v", err)
		}
		_ = db.Close()

		legacySrv := startMockLegacy1xCPAServer(t, "src-key", sourceFiles)
		legacyRoot := canonicalTempDir(t)
		seedCaptureAuthority(t, legacyRoot, legacySrv.URL)
		captureResult, err := CaptureSourceCredentialInventory(context.Background(), CaptureSourceInventoryOptions{
			SourceURL:           legacySrv.URL,
			SourceManagementKey: "src-key",
			TargetRoot:          targetRoot,
			OutputPath:          filepath.Join(t.TempDir(), "capture.json"),
			Now:                 func() time.Time { return time.UnixMilli(1760000600000) },
		})
		if err != nil {
			t.Fatalf("CaptureSourceCredentialInventory: %v", err)
		}
		capture, err := domain.ReadInventoryCaptureFile(captureResult.OutputPath)
		if err != nil {
			t.Fatal(err)
		}
		settled := convertSettledReceipts(receipts, nil)
		for i := range settled {
			for _, obs := range capture.Items {
				if settled[i].FileName == obs.PhysicalName || settled[i].FileName == obs.BackingSourceName {
					settled[i].ExpectedProvider = obs.Provider
					settled[i].ExpectedEmail = obs.AccountSnapshot
					settled[i].ExpectedAccountID = obs.AccountIDSnapshot
					settled[i].ExpectedProjectID = obs.ProjectIDSnapshot
					settled[i].ExpectedFileSizeBytes = obs.FileSizeBytes
					settled[i].ExpectedFileModTimeMS = obs.FileModTimeMS
				}
			}
		}

		destSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer dest-key" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if r.URL.Path == "/v8/management/credentials" && r.Method == http.MethodGet {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"files": destFiles})
				return
			}
			http.NotFound(w, r)
		}))
		t.Cleanup(destSrv.Close)

		summary, err := reconcileCPAImportCredentialLineage(
			context.Background(),
			dbPath,
			&capture,
			destSrv.URL,
			"dest-key",
			func() []domain.SettledImportReceipt { return settled },
			"42",
			"attempt-1",
			CPAImportOptions{LegacyRoot: legacyRoot},
			capture.CapturedAtMS,
			cpaauthfiles.New(nil),
			nil,
			false,
		)
		if err != nil {
			t.Fatalf("reconcileCPAImportCredentialLineage: %v", err)
		}
		return summary
	}

	t.Run("plugin virtual child unambiguous links cleanly", func(t *testing.T) {
		summary := setupCase(
			t,
			[]map[string]any{
				{
					"id":           "antigravity-plugin.json#slot-a",
					"name":         "virtual-child.json",
					"auth_index":   "virt-old-1",
					"provider":     "antigravity",
					"account":      "member-a@example.com",
					"account_id":   "acct-a",
					"project_id":   "proj-a",
					"runtime_only": true,
					"size":         100,
					"modtime":      int64(1760000000000),
					"attributes":   map[string]any{"virtual_source": "/source/auth/antigravity-plugin.json"},
				},
			},
			[]map[string]any{
				{
					"id":           "antigravity-plugin.json#slot-a",
					"name":         "virtual-child.json",
					"auth_index":   "virt-new-1",
					"provider":     "antigravity",
					"account":      "member-a@example.com",
					"account_id":   "acct-a",
					"project_id":   "proj-a",
					"runtime_only": true,
					"attributes":   map[string]any{"virtual_source": "/destination/auth/antigravity-plugin.json"},
				},
			},
			map[string]cpaImportCredentialReceipt{
				"credential:antigravity-plugin.json": {
					Provider:     "antigravity",
					Outcome:      "migrated",
					SourceSHA256: strings.Repeat("a", 64),
				},
			},
		)
		if summary.Status != "reconciled" || summary.LinkedCount != 1 || summary.UnresolvedCount != 0 {
			t.Fatalf("summary = %+v, want reconciled with LinkedCount=1", summary)
		}
	})

	t.Run("plugin virtual child ambiguous stays unresolved", func(t *testing.T) {
		summary := setupCase(
			t,
			[]map[string]any{
				{
					"id":           "antigravity-plugin.json#slot-1",
					"name":         "antigravity-plugin.json",
					"auth_index":   "virt-old-1",
					"provider":     "antigravity",
					"account":      "dup@example.com",
					"account_id":   "acct-dup",
					"project_id":   "proj-dup",
					"runtime_only": true,
					"attributes":   map[string]any{"virtual_source": "/source/auth/antigravity-plugin.json"},
				},
			},
			[]map[string]any{
				{
					"id":           "antigravity-plugin.json#slot-1",
					"name":         "antigravity-plugin.json",
					"auth_index":   "virt-new-1",
					"provider":     "antigravity",
					"account":      "dup@example.com",
					"account_id":   "acct-dup",
					"project_id":   "proj-dup",
					"runtime_only": true,
					"attributes":   map[string]any{"virtual_source": "/destination/auth/antigravity-plugin.json"},
				},
				{
					"id":           "antigravity-plugin.json#slot-1",
					"name":         "antigravity-plugin.json",
					"auth_index":   "virt-new-2",
					"provider":     "antigravity",
					"account":      "dup@example.com",
					"account_id":   "acct-dup",
					"project_id":   "proj-dup",
					"runtime_only": true,
					"attributes":   map[string]any{"virtual_source": "/destination/auth/antigravity-plugin.json"},
				},
			},
			map[string]cpaImportCredentialReceipt{
				"credential:antigravity-plugin.json": {
					Provider:     "antigravity",
					Outcome:      "migrated",
					SourceSHA256: strings.Repeat("b", 64),
				},
			},
		)
		if summary.Status != "reconciled_with_unresolved" || summary.LinkedCount != 0 || summary.UnresolvedCount != 1 {
			t.Fatalf("summary = %+v, want reconciled_with_unresolved UnresolvedCount=1", summary)
		}
		if summary.UnresolvedReasons["plugin_virtual_member_ambiguous"] != 1 {
			t.Fatalf("UnresolvedReasons = %+v, want plugin_virtual_member_ambiguous=1", summary.UnresolvedReasons)
		}
	})

	t.Run("runtime-only child without explicit backing does not inherit a filename receipt", func(t *testing.T) {
		const file = "virtual.json"
		side := func(index string) []map[string]any {
			return []map[string]any{{"name": file, "id": "child", "auth_index": index, "provider": "antigravity", "runtime_only": true, "account": "member@example.com"}}
		}
		summary := setupCase(t, side("old"), side("new"), map[string]cpaImportCredentialReceipt{
			"credential:" + file: {Provider: "antigravity", Outcome: "migrated", SourceSHA256: strings.Repeat("a", 64)},
		})
		if summary.LinkedCount != 0 || summary.UnresolvedReasons["plugin_virtual_backing_unproven"] != 1 {
			t.Fatalf("unexpected reconciliation: %+v", summary)
		}
	})

	for _, tc := range []struct {
		name                   string
		sourceExtra, destExtra map[string]any
		linked, unresolved     int
		reason                 string
	}{
		{name: "config API keys are excluded on both sides", sourceExtra: map[string]any{"account_type": "api_key", "source": "memory", "path": "/auth/codex-shared.json"}, destExtra: map[string]any{"account_type": "api_key", "source": "memory", "path": "/auth/codex-shared.json"}, linked: 1},
		{name: "invalid source sibling is excluded with its group", sourceExtra: map[string]any{}},
		{name: "invalid destination sibling blocks group", destExtra: map[string]any{}, unresolved: 1, reason: "sibling_observation_unverifiable"},
		{name: "unmarked source sibling shares normalized path", sourceExtra: map[string]any{"id": "slot", "auth_index": "src-slot", "source": "file", "path": "/auth/other/../codex-shared.json", "size": 100, "modtime": int64(1760000000000)}},
		{name: "unmarked destination sibling with a different provider shares normalized path", destExtra: map[string]any{"id": "slot", "provider": "antigravity", "auth_index": "dst-slot", "source": "file", "path": "/auth/other/../codex-shared.json", "size": 100, "modtime": int64(1760000000000)}, unresolved: 1, reason: "sibling_observation_unverifiable"},
		{name: "unmarked destination sibling shares provider and basename", destExtra: map[string]any{"id": "slot", "auth_index": "dst-slot", "source": "file", "path": "/other/codex-shared.json", "size": 100, "modtime": int64(1760000000000)}, unresolved: 1, reason: "sibling_observation_unverifiable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const file = "codex-shared.json"
			side := func(index string, extra map[string]any) []map[string]any {
				items := []map[string]any{{"id": file, "name": file, "provider": "codex", "auth_index": index, "account": "member@example.com", "account_id": "workspace", "source": "file", "path": "/auth/" + file, "size": 100, "modtime": int64(1760000000000)}}
				if extra != nil {
					extra["name"] = file
					if _, ok := extra["provider"]; !ok {
						extra["provider"] = "codex"
					}
					items = append(items, extra)
				}
				return items
			}
			summary := setupCase(t, side("old", tc.sourceExtra), side("new", tc.destExtra), map[string]cpaImportCredentialReceipt{
				"credential:" + file: {Provider: "codex", Outcome: "migrated", SourceSHA256: strings.Repeat("a", 64)},
			})
			if summary.LinkedCount != tc.linked || summary.UnresolvedCount != tc.unresolved || (tc.reason != "" && summary.UnresolvedReasons[tc.reason] != 1) {
				t.Fatalf("unexpected reconciliation counts: %+v", summary)
			}
		})
	}

	t.Run("nested subdirectory stays unresolved", func(t *testing.T) {
		summary := setupCase(
			t,
			[]map[string]any{
				{
					"id":           "team-sub/codex-nested.json",
					"name":         "team-sub/codex-nested.json",
					"auth_index":   "nested-old-1",
					"provider":     "codex",
					"account":      "nested@example.com",
					"account_id":   "acc-nested",
					"runtime_only": false,
				},
			},
			[]map[string]any{},
			nil,
		)
		if summary.Status != "reconciled_with_unresolved" || summary.UnresolvedCount != 1 {
			t.Fatalf("summary = %+v, want reconciled_with_unresolved UnresolvedCount=1", summary)
		}
		if summary.UnresolvedReasons["nested_source_not_imported"] != 1 {
			t.Fatalf("UnresolvedReasons = %+v, want nested_source_not_imported=1", summary.UnresolvedReasons)
		}
	})
}

func assertLineageImportUntouched(t *testing.T, runtime *fakeImportRuntime, destination *fakeDestinationCPA) {
	t.Helper()
	if stages, starts := runtime.callCounts(); stages != 0 || starts != 0 {
		t.Fatalf("destination staged=%d started=%d before validation", stages, starts)
	}
	if len(destination.requests()) != 0 {
		t.Fatal("destination contacted before explicit inventory validation")
	}
}

func TestCaptureDoesNotInitializeLegacyDatabase(t *testing.T) {
	root := t.TempDir()
	dbPath := TargetDatabasePath(root)
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("create table settings (key text, value text); create table usage_events (id int)"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	server := startMockLegacy1xCPAServer(t, "source-key", []map[string]any{})
	result, err := CaptureSourceCredentialInventory(context.Background(), CaptureSourceInventoryOptions{
		SourceURL: server.URL, SourceManagementKey: "source-key", TargetRoot: root,
		OutputPath: filepath.Join(t.TempDir(), "capture.json"),
	})
	if err != nil || result.PersistedToDB {
		t.Fatalf("pre-stop capture on 1.x = %+v, %v", result, err)
	}
	for _, suffix := range []string{".manager.lock", "-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(dbPath + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("capture touched DB sidecar %s: %v", suffix, err)
		}
	}
	after, err := os.ReadFile(dbPath)
	if err != nil || string(after) != string(before) {
		t.Fatalf("capture changed 1.x database: %v", err)
	}
}

func TestImportCPAUnreadableExplicitInventoryDoesNotStage(t *testing.T) {
	for _, kind := range []string{"malformed", "oversize", "symlink", "symlink parent"} {
		t.Run(kind, func(t *testing.T) {
			fixture := newImportFixture(t, cleanSourceConfig, nil)
			destination := newFakeDestinationCPA(t, "")
			runtime := newFakeImportRuntime(model.RuntimeStateOffline)
			runtime.staged = destination
			dir := t.TempDir()
			path := filepath.Join(dir, "inventory.json")
			if err := os.WriteFile(path, []byte("not JSON"), 0o600); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "oversize":
				if err := os.Truncate(path, domain.MaxCaptureFileBytes+1); err != nil {
					t.Fatal(err)
				}
			case "symlink", "symlink parent":
				link := filepath.Join(t.TempDir(), "link")
				target := path
				if kind == "symlink parent" {
					target = dir
				}
				if err := os.Symlink(target, link); err != nil {
					t.Fatal(err)
				}
				path = link
				if kind == "symlink parent" {
					path = filepath.Join(link, "inventory.json")
				}
			}
			opts := importOptions(fixture, runtime, destination.url(), boolPointer(true))
			opts.SourceInventoryPath = path
			if _, err := ImportCPA(context.Background(), opts); !errors.Is(err, domain.ErrInvalidLineage) {
				t.Fatalf("invalid explicit file: %v", err)
			}
			if op := readOperation(t, fixture.targetRoot); op.Stage != model.UpgradeStageReconcile {
				t.Fatalf("stage moved to %s", op.Stage)
			}
			assertLineageImportUntouched(t, runtime, destination)
		})
	}
}

func TestImportCPAOptionalLineageDoesNotBlockCompletion(t *testing.T) {
	const upstreamSecret = "unexpected-upstream-refresh-token"
	for _, tc := range []struct{ name, wantStatus string }{
		{"corrupt default", "skipped_no_source_inventory"},
		{"other operation", "skipped_capture_provenance_unverified"},
		{"future capture", "skipped_capture_provenance_unverified"},
		{"post-copy-in capture", "skipped_capture_provenance_unverified"},
		{"missing recorded URL", "skipped_capture_provenance_unverified"},
		{"missing capture URL", "skipped_capture_provenance_unverified"},
		{"different source URL", "skipped_capture_provenance_unverified"},
		{"same-name replacement", "reconciled_with_unresolved"},
		{"destination unavailable", "skipped_destination_inventory_unavailable"},
		{"transaction failure", "failed_nonblocking"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newImportFixture(t, cleanSourceConfig, map[string]string{
				"codex-a.json": `{"type":"codex","access_token":"tok","account_id":"acc","email":"member@example.com"}`,
			})
			destination := newFakeDestinationCPA(t, "")
			runtime := newFakeImportRuntime(model.RuntimeStateOffline)
			runtime.staged = destination
			capture := domain.InventoryCapture{
				CaptureID: "src-inv-1-000000000001", UpgradeOperationID: 1, CapturedAtMS: time.Now().Add(-time.Hour).UnixMilli(),
				Items: []domain.InventoryObservation{{Provider: "codex", PhysicalName: "codex-a.json", SourceAuthID: "codex-a.json", AuthIndex: "idx-old", AccountIDSnapshot: "acc", AccountSnapshot: "member@example.com", CredentialKind: domain.CredentialKindOAuthFile, FileBackedProven: true}},
			}
			fileTime := capture.CapturedAtMS - 1000
			modTime := time.UnixMilli(fileTime)
			if err := os.Chtimes(filepath.Join(fixture.cpaDir, cpaAuthDirectoryName, "codex-a.json"), modTime, modTime); err != nil {
				t.Fatal(err)
			}
			capture.Items[0].FileSizeBytes = int64(len(fixture.credentials["codex-a.json"]))
			capture.Items[0].FileModTimeMS = fileTime
			dbPath := TargetDatabasePath(fixture.targetRoot)
			path := filepath.Join(t.TempDir(), "inventory.json")
			execTarget(t, dbPath, "delete from settings where key in ('manager_config_v1', 'setup')")
			execTarget(t, dbPath, fmt.Sprintf("update upgrade_operations set created_at_ms = %d where id = 1", time.Now().Add(-30*time.Minute).UnixMilli()))
			capture.SourceBaseURL = "http://recorded-cpa.example.com:8317"
			if tc.name != "missing recorded URL" {
				seedCaptureAuthority(t, fixture.legacyRoot, capture.SourceBaseURL)
			} else {
				execTarget(t, SourceDatabasePath(fixture.legacyRoot), "delete from settings where key in ('manager_config_v1', 'setup')")
			}
			switch tc.name {
			case "other operation":
				capture.UpgradeOperationID = 2
			case "future capture":
				capture.CapturedAtMS = time.Now().Add(time.Hour).UnixMilli()
			case "post-copy-in capture":
				capture.CapturedAtMS = time.Now().Add(-time.Minute).UnixMilli()
			case "missing capture URL":
				capture.SourceBaseURL = ""
			case "different source URL":
				capture.SourceBaseURL = "http://different-cpa.example.com:8317"
			case "same-name replacement":
				capture.Items[0].AccountSnapshot = "oldowner@example.com"
			case "transaction failure":
				execTarget(t, dbPath, `create trigger fail_test_lineage before insert on upgrade_credential_lineage_links begin select raise(abort, 'test write failure'); end`)
			}
			if tc.name == "corrupt default" {
				path = filepath.Join(fixture.targetRoot, "upgrade-source-inventory.json")
				if err := os.WriteFile(path, []byte("invalid capture"), 0o600); err != nil {
					t.Fatal(err)
				}
			} else if err := domain.WriteInventoryCaptureFile(path, capture); err != nil {
				t.Fatal(err)
			}
			inventoryCalls := 0
			prev := testCPAImportAuthFilesClient
			testCPAImportAuthFilesClient = cpaauthfiles.New(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				inventoryCalls++
				if tc.name == "destination unavailable" {
					return jsonHTTPResponse(http.StatusServiceUnavailable, map[string]string{"token": upstreamSecret}), nil
				}
				return jsonHTTPResponse(http.StatusOK, map[string]any{"files": []map[string]any{{
					"provider": "codex", "name": "codex-a.json", "id": "codex-a.json", "auth_index": "idx-new", "account_id": "acc", "account": capture.Items[0].AccountSnapshot,
					"source": "file", "path": "/runtime/auth/codex-a.json",
					"size": capture.Items[0].FileSizeBytes, "modtime": fileTime,
				}}}), nil
			})})
			t.Cleanup(func() { testCPAImportAuthFilesClient = prev })
			opts := importOptions(fixture, runtime, destination.url(), boolPointer(true))
			if tc.name != "corrupt default" {
				opts.SourceInventoryPath = path
			}
			res, err := ImportCPA(context.Background(), opts)
			op := readOperation(t, fixture.targetRoot)
			if err != nil || res.LineageStatus != tc.wantStatus || !op.HasDomain(model.UpgradeDomainCPAConfig) {
				t.Fatalf("import did not complete independently of lineage: %+v, %v", res, err)
			}
			if (tc.wantStatus == "skipped_capture_provenance_unverified" || tc.name == "corrupt default") && inventoryCalls != 0 {
				t.Fatal("invalid source capture reached destination inventory")
			}
			encoded, err := json.Marshal(res)
			if err != nil || strings.Contains(string(encoded), upstreamSecret) {
				t.Fatalf("unsafe lineage result: %v", err)
			}
			db, err := managersqlite.OpenUpgradeOperations(dbPath)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			for _, table := range []string{"upgrade_source_credential_captures", "upgrade_source_credential_inventory", "upgrade_credential_lineage_links"} {
				if tc.name == "same-name replacement" && table != "upgrade_credential_lineage_links" {
					continue
				}
				var count int
				if err := db.QueryRow("select count(*) from " + table).Scan(&count); err != nil || count != 0 {
					t.Fatalf("failed lineage left rows in %s: count=%d, err=%v", table, count, err)
				}
			}
		})
	}
}

func TestReconcileCPAImportInventoryHTTPErrorOmitsBody(t *testing.T) {
	root := canonicalTempDir(t)
	dbPath := TargetDatabasePath(root)
	db, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	const token = "opaque-upstream-access-token"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, token, http.StatusServiceUnavailable)
	}))
	defer server.Close()
	seedCaptureAuthority(t, root, server.URL)
	capture := domain.InventoryCapture{
		CaptureID: "src-inv-1-000000000001", UpgradeOperationID: 1, CapturedAtMS: time.Now().Add(-time.Minute).UnixMilli(),
		SourceBaseURL: server.URL,
		Items:         []domain.InventoryObservation{{Provider: "codex", PhysicalName: "codex.json", AuthIndex: "old", CredentialKind: domain.CredentialKindOAuthFile}},
	}
	summary, err := reconcileCPAImportCredentialLineage(context.Background(), dbPath, &capture, server.URL, "dest-key", nil, "1", "attempt", CPAImportOptions{LegacyRoot: root}, time.Now().UnixMilli(), cpaauthfiles.New(nil), nil, false)
	if err == nil || strings.Contains(err.Error(), token) || !strings.Contains(err.Error(), "HTTP 503") || summary.Status != "skipped_destination_inventory_unavailable" {
		t.Fatalf("destination inventory failure was not reported safely: status=%s", summary.Status)
	}
}

func seedCaptureAuthority(t *testing.T, root, baseURL string) {
	t.Helper()
	db, err := sql.Open("sqlite", SourceDatabasePath(root))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("create table if not exists settings (key text primary key, value text, updated_at_ms integer)"); err != nil {
		t.Fatal(err)
	}
	manager := fmt.Sprintf(`{"cpaConnection":{"cpaBaseUrl":%q,"managementKey":"fixture-key"}}`, baseURL)
	if _, err := db.Exec(`insert or replace into settings(key, value, updated_at_ms) values
		('manager_config_v1', ?, 1), ('setup', '{"cpaBaseUrl":"http://stale-mirror.example.com:8317","managementKey":"mirror-key"}', 1)`, manager); err != nil {
		t.Fatal(err)
	}
}

func seedRuntimeRebindTestRows(t *testing.T, dbPath, fileName, authIndex, provider, account, accountID string) {
	t.Helper()
	db, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open DB to seed runtime rows: %v", err)
	}
	defer func() { _ = db.Close() }()
	stmts := []struct {
		query string
		args  []any
	}{
		{
			`insert into quota_cooldowns (auth_file_name, auth_index, account_snapshot, provider, reason_code, window_kind, evidence_json, recover_at_ms, owner, pre_disabled_state, status, disabled_at_ms, created_at_ms, updated_at_ms)
			 values (?, ?, ?, ?, 'quota_exhausted', 'primary', '', 1800000000000, 'codex_quota', 0, 'active', 1750000001000, 1750000001000, 1750000001000)`,
			[]any{fileName, authIndex, account, provider},
		},
		{
			`insert into account_action_candidates (action_type, status, provider, auth_file_name, auth_index, account_snapshot, account_id_snapshot, reason_code, auto_disable_eligible, first_seen_at_ms, last_seen_at_ms, hit_count, created_at_ms, updated_at_ms)
			 values ('disable', 'pending', ?, ?, ?, ?, ?, 'auth_failed', 1, 1750000002000, 1750000003000, 2, 1750000002000, 1750000003000)`,
			[]any{provider, fileName, authIndex, account, accountID},
		},
		{
			`insert into codex_inspection_disable_ownership (file_name, provider, auth_index, account_id, account_snapshot, disabled_at_ms, updated_at_ms)
			 values (?, ?, ?, ?, ?, 1750000004000, 1750000004000)`,
			[]any{fileName, provider, authIndex, accountID, account},
		},
		{
			`insert into gateway_credential_identities (id, revision, lifecycle, created_at_ms, updated_at_ms)
			 values ('cred-test-1', 1, 'active', 1750000000123, 1750000000456)`,
			nil,
		},
		{
			`insert into gateway_credential_source_bindings (credential_id, runtime_identity, source_auth_id, auth_index, provider, physical_name, account_snapshot, account_id_snapshot, first_seen_at_ms, last_seen_at_ms)
			 values ('cred-test-1', 'rt-test-1', ?, ?, ?, ?, ?, ?, 1750000000123, 1750000000456)`,
			[]any{fileName, authIndex, provider, fileName, account, accountID},
		},
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt.query, stmt.args...); err != nil {
			t.Fatalf("seed runtime row (%s): %v", stmt.query, err)
		}
	}
}

func setupLineageImportRebindFixture(t *testing.T, credSecret string) (importFixture, *fakeDestinationCPA, *fakeImportRuntime, CaptureSourceInventoryResult, int64) {
	t.Helper()
	fileName := "codex-container.json"
	fixture := newImportFixture(t, cleanSourceConfig, map[string]string{
		fileName: fmt.Sprintf(`{"type":"codex","access_token":%q,"account_id":"acc-1","email":"owner@example.com"}`, credSecret),
	})
	destination := newFakeDestinationCPA(t, "")
	runtime := newFakeImportRuntime(model.RuntimeStateOffline)
	runtime.staged = destination
	modTime := time.UnixMilli(1760000399000)
	if err := os.Chtimes(filepath.Join(fixture.cpaDir, cpaAuthDirectoryName, fileName), modTime, modTime); err != nil {
		t.Fatal(err)
	}
	fileSize := len(fixture.credentials[fileName])
	legacySrv := startMockLegacy1xCPAServer(t, "old-1x-mgmt-key", []map[string]any{
		{
			"id":           fileName,
			"name":         fileName,
			"auth_index":   "old-container-idx-001",
			"provider":     "codex",
			"source":       "file",
			"path":         "/root/.cli-proxy-api/" + fileName,
			"size":         fileSize,
			"modtime":      modTime.Format(time.RFC3339Nano),
			"account":      "owner@example.com",
			"account_id":   "acc-1",
			"runtime_only": false,
		},
	})
	seedCaptureAuthority(t, fixture.legacyRoot, legacySrv.URL)
	execTarget(t, TargetDatabasePath(fixture.targetRoot), "delete from settings where key in ('manager_config_v1', 'setup')")
	capRes, err := CaptureSourceCredentialInventory(context.Background(), CaptureSourceInventoryOptions{
		SourceURL:           legacySrv.URL,
		SourceManagementKey: "old-1x-mgmt-key",
		TargetRoot:          fixture.targetRoot,
		OutputPath:          filepath.Join(t.TempDir(), "pre-stop.json"),
		Now:                 func() time.Time { return time.UnixMilli(1760000400000) },
	})
	if err != nil {
		t.Fatalf("CaptureSourceCredentialInventory() error = %v", err)
	}
	return fixture, destination, runtime, capRes, modTime.UnixMilli()
}

func TestImportCPALineageAutomaticRuntimeRebindAndReplay(t *testing.T) {
	const credentialSecret = "sk-cred-rebind-secret-value"
	const fileName = "codex-container.json"
	fixture, destination, runtime, capRes, modTimeMS := setupLineageImportRebindFixture(t, credentialSecret)
	dbPath := TargetDatabasePath(fixture.targetRoot)
	seedRuntimeRebindTestRows(t, dbPath, fileName, "old-container-idx-001", "codex", "owner@example.com", "acc-1")
	fileSize := len(fixture.credentials[fileName])

	prevClient := testCPAImportAuthFilesClient
	inventoryRequests := 0
	changeGenerationDuringReadback := false
	testCPAImportAuthFilesClient = cpaauthfiles.New(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials" {
				inventoryRequests++
				if changeGenerationDuringReadback {
					runtime.restart()
				}
				return jsonHTTPResponse(http.StatusOK, map[string]any{
					"files": []map[string]any{
						{
							"id":           fileName,
							"name":         fileName,
							"auth_index":   "new-host-idx-999",
							"provider":     "codex",
							"source":       "file",
							"path":         "/runtime/auth/" + fileName,
							"size":         fileSize,
							"modtime":      modTimeMS,
							"account":      "owner@example.com",
							"account_id":   "acc-1",
							"runtime_only": false,
						},
					},
				}), nil
			}
			return http.DefaultTransport.RoundTrip(r)
		}),
	})
	t.Cleanup(func() { testCPAImportAuthFilesClient = prevClient })

	initial := importOptions(fixture, runtime, destination.url(), boolPointer(true))
	initial.SourceInventoryPath = capRes.OutputPath
	result, err := ImportCPA(context.Background(), initial)
	if err != nil {
		t.Fatalf("ImportCPA() error = %v", err)
	}
	if result.LineageStatus != "reconciled" || result.RuntimeRebindStatus != "rebound" ||
		result.RuntimeReboundCount != 3 || result.RuntimeMergedCount != 0 || result.RuntimeSkippedCount != 0 {
		t.Fatalf("unexpected import result: lineage=%q rebind=%q counts=(%d,%d,%d)",
			result.LineageStatus, result.RuntimeRebindStatus,
			result.RuntimeReboundCount, result.RuntimeMergedCount, result.RuntimeSkippedCount)
	}

	encodedResult, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	for _, forbidden := range []string{fileName, "owner@example.com", credentialSecret, "old-1x-mgmt-key", "old-container-idx-001", "new-host-idx-999", "acc-1"} {
		if strings.Contains(string(encodedResult), forbidden) {
			t.Fatalf("CPAImportResult leaked %q: %s", forbidden, string(encodedResult))
		}
	}

	db, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open DB: %v", err)
	}
	defer func() { _ = db.Close() }()

	var cooldownFile, cooldownIndex string
	if err := db.QueryRow(`select auth_file_name, auth_index from quota_cooldowns where status = 'active'`).Scan(&cooldownFile, &cooldownIndex); err != nil {
		t.Fatalf("read quota_cooldowns: %v", err)
	}
	if cooldownFile != fileName || cooldownIndex != "new-host-idx-999" {
		t.Fatalf("quota_cooldowns = (%q, %q), want (%q, new-host-idx-999)", cooldownFile, cooldownIndex, fileName)
	}
	var candFile, candIndex string
	var eligible int
	if err := db.QueryRow(`select auth_file_name, auth_index, auto_disable_eligible from account_action_candidates where status = 'pending'`).Scan(&candFile, &candIndex, &eligible); err != nil {
		t.Fatalf("read account_action_candidates: %v", err)
	}
	if candFile != fileName || candIndex != "new-host-idx-999" || eligible != 0 {
		t.Fatalf("account_action_candidates = (%q, %q, eligible=%d), want (%q, new-host-idx-999, eligible=0)", candFile, candIndex, eligible, fileName)
	}
	var ownerFile, ownerIndex string
	if err := db.QueryRow(`select file_name, auth_index from codex_inspection_disable_ownership`).Scan(&ownerFile, &ownerIndex); err != nil {
		t.Fatalf("read codex_inspection_disable_ownership: %v", err)
	}
	if ownerFile != fileName || ownerIndex != "new-host-idx-999" {
		t.Fatalf("codex_inspection_disable_ownership = (%q, %q), want (%q, new-host-idx-999)", ownerFile, ownerIndex, fileName)
	}
	var firstSeen int64
	var bindingIndex string
	if err := db.QueryRow(`select first_seen_at_ms, auth_index from gateway_credential_source_bindings where credential_id = 'cred-test-1'`).Scan(&firstSeen, &bindingIndex); err != nil {
		t.Fatalf("read gateway_credential_source_bindings: %v", err)
	}
	if firstSeen != 1750000000123 || bindingIndex != "old-container-idx-001" {
		t.Fatalf("gateway_credential_source_bindings = (first_seen=%d, auth_index=%q), want (1750000000123, old-container-idx-001)", firstSeen, bindingIndex)
	}
	var auditCount int
	if err := db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds where outcome = 'rebound'`).Scan(&auditCount); err != nil || auditCount != 3 {
		t.Fatalf("upgrade_credential_runtime_rebinds count = %d, err = %v; want 3", auditCount, err)
	}

	// Replay without --source-inventory reports recorded rebind summary without mutating or re-fetching.
	requestsBeforeReplay := inventoryRequests
	replayOpts := importOptions(fixture, runtime, destination.url(), boolPointer(true))
	replay, err := ImportCPA(context.Background(), replayOpts)
	if err != nil || !replay.AlreadyComplete ||
		replay.LineageStatus != "recorded" ||
		replay.RuntimeRebindStatus != "rebound" || replay.RuntimeReboundCount != 3 ||
		replay.RuntimeMergedCount != 0 || replay.RuntimeSkippedCount != 0 ||
		inventoryRequests != requestsBeforeReplay {
		t.Fatalf("replay without source inventory = %+v, err=%v (inventoryRequests=%d vs %d)", replay, err, inventoryRequests, requestsBeforeReplay)
	}

	// Replay with --source-inventory on same generation reports the recorded cutover outcome without re-running rebind or adding audit rows.
	replayOpts.SourceInventoryPath = capRes.OutputPath
	replay, err = ImportCPA(context.Background(), replayOpts)
	if err != nil || !replay.AlreadyComplete ||
		replay.LineageStatus != "reconciled" || replay.LineageLinkedCount != 1 ||
		replay.RuntimeRebindStatus != "rebound" || replay.RuntimeReboundCount != 3 ||
		replay.RuntimeMergedCount != 0 || replay.RuntimeSkippedCount != 0 {
		t.Fatalf("idempotent replay with source inventory = %+v, err=%v", replay, err)
	}
	var linkCount int
	if err := db.QueryRow(`select count(*) from upgrade_credential_lineage_links`).Scan(&linkCount); err != nil || linkCount != 1 {
		t.Fatalf("idempotent replay changed lineage link count: %d, err=%v; want 1", linkCount, err)
	}
	if err := db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds`).Scan(&auditCount); err != nil || auditCount != 3 {
		t.Fatalf("idempotent replay changed audit row count: %d, err=%v; want 3", auditCount, err)
	}
	var runStatus string
	var runRebound int
	if err := db.QueryRow(`select status, rebound_count from upgrade_credential_runtime_rebind_runs`).Scan(&runStatus, &runRebound); err != nil || runStatus != "rebound" || runRebound != 3 {
		t.Fatalf("idempotent replay changed rebind run record: (%q, %d), err=%v; want (rebound, 3)", runStatus, runRebound, err)
	}

	// Replay with generation drift during destination readback skips without mutating runtime state.
	requestsBeforeReplay = inventoryRequests
	changeGenerationDuringReadback = true
	replay, err = ImportCPA(context.Background(), replayOpts)
	changeGenerationDuringReadback = false
	if err != nil || !replay.AlreadyComplete ||
		replay.LineageStatus != "skipped_replay_generation_changed" ||
		replay.RuntimeRebindStatus != "" ||
		inventoryRequests != requestsBeforeReplay+1 {
		t.Fatalf("replay with generation drift during readback = %+v, err=%v (inventoryRequests=%d)", replay, err, inventoryRequests)
	}

	// Replay with generation change before readback skips without calling inventory or mutating state.
	requestsBeforeReplay = inventoryRequests
	runtime.restart()
	runtime.mu.Lock()
	runtime.state = model.RuntimeStateOffline
	runtime.mu.Unlock()
	replay, err = ImportCPA(context.Background(), replayOpts)
	if err != nil || !replay.AlreadyComplete ||
		replay.LineageStatus != "skipped_replay_generation_changed" ||
		replay.RuntimeRebindStatus != "" ||
		inventoryRequests != requestsBeforeReplay {
		t.Fatalf("replay with changed generation = %+v, err=%v (inventoryRequests=%d)", replay, err, inventoryRequests)
	}
	if err := db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds`).Scan(&auditCount); err != nil || auditCount != 3 {
		t.Fatalf("generation-drift replay changed audit row count: %d, err=%v; want 3", auditCount, err)
	}
}

func TestReconcileCPAImportCredentialLineageSkipsRebindOnPostReconcileGenerationDrift(t *testing.T) {
	const fileName = "codex-drift.json"
	root := canonicalTempDir(t)
	dbPath := TargetDatabasePath(root)
	seedRuntimeRebindTestRows(t, dbPath, fileName, "idx-old", "codex", "member@example.com", "acc-drift")
	captureTime := time.Now().Add(-time.Hour).UnixMilli()
	copyInTime := time.Now().Add(-30 * time.Minute).UnixMilli()
	legacyRoot := canonicalTempDir(t)
	seedCaptureAuthority(t, legacyRoot, "http://source-cpa.example.com:8317")
	capture := domain.InventoryCapture{
		CaptureID:          "src-inv-1-000000000001",
		UpgradeOperationID: 1,
		SourceBaseURL:      "http://source-cpa.example.com:8317",
		CapturedAtMS:       captureTime,
		Items: []domain.InventoryObservation{{
			Provider:          "codex",
			PhysicalName:      fileName,
			SourceAuthID:      fileName,
			AuthIndex:         "idx-old",
			AccountIDSnapshot: "acc-drift",
			AccountSnapshot:   "member@example.com",
			CredentialKind:    domain.CredentialKindOAuthFile,
			FileBackedProven:  true,
			FileSizeBytes:     42,
			FileModTimeMS:     captureTime - 1000,
		}},
	}
	capPath := filepath.Join(t.TempDir(), "drift-capture.json")
	if err := domain.WriteInventoryCaptureFile(capPath, capture); err != nil {
		t.Fatalf("write capture file: %v", err)
	}
	capture, err := domain.ReadInventoryCaptureFile(capPath)
	if err != nil {
		t.Fatalf("read capture file: %v", err)
	}
	client := cpaauthfiles.New(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return jsonHTTPResponse(http.StatusOK, map[string]any{"files": []map[string]any{{
			"provider": "codex", "name": fileName, "id": fileName, "auth_index": "idx-new",
			"account_id": "acc-drift", "account": "member@example.com",
			"source": "file", "path": "/runtime/auth/" + fileName,
			"size": 42, "modtime": captureTime - 1000,
		}}}), nil
	})})
	verifyCalls := 0
	summary, err := reconcileCPAImportCredentialLineage(
		context.Background(), dbPath, &capture, "http://dest-cpa.example.com:8317", "dest-key",
		func() []domain.SettledImportReceipt {
			return []domain.SettledImportReceipt{{
				ItemKey:               "credential:" + fileName,
				FileName:              fileName,
				Provider:              "codex",
				Outcome:               "migrated",
				SourceSHA256:          digestBytes([]byte("drift-fixture")),
				ExpectedProvider:      "codex",
				ExpectedEmail:         "member@example.com",
				ExpectedAccountID:     "acc-drift",
				ExpectedFileSizeBytes: 42,
				ExpectedFileModTimeMS: captureTime - 1000,
			}}
		}, "2", "attempt-drift", CPAImportOptions{LegacyRoot: legacyRoot}, copyInTime, client,
		func(context.Context) error {
			verifyCalls++
			if verifyCalls >= 2 {
				return errors.New("runtime generation drifted before rebind")
			}
			return nil
		},
		true,
	)
	if err != nil {
		t.Fatalf("reconcileCPAImportCredentialLineage() error = %v", err)
	}
	if verifyCalls != 2 || summary.Status != "reconciled" || summary.RuntimeRebindStatus != "skipped_replay_generation_changed" {
		t.Fatalf("unexpected summary = %+v (verifyCalls=%d)", summary, verifyCalls)
	}
	db, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var linkCount int
	if err := db.QueryRow(`select count(*) from upgrade_credential_lineage_links`).Scan(&linkCount); err != nil || linkCount != 1 {
		t.Fatalf("expected persisted lineage link before drift skip: count=%d, err=%v", linkCount, err)
	}
	var cooldownIndex string
	if err := db.QueryRow(`select auth_index from quota_cooldowns where status = 'active'`).Scan(&cooldownIndex); err != nil || cooldownIndex != "idx-old" {
		t.Fatalf("quota_cooldowns mutated despite post-reconcile generation drift: %q, err=%v", cooldownIndex, err)
	}
	var auditCount int
	if err := db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds`).Scan(&auditCount); err != nil || auditCount != 0 {
		t.Fatalf("unexpected audit rows: %d, err=%v", auditCount, err)
	}
}

func TestImportCPALineagePendingDeleteIntentSkipsRuntimeRebind(t *testing.T) {
	const fileName = "codex-container.json"
	fixture, destination, runtime, capRes, modTimeMS := setupLineageImportRebindFixture(t, "sk-cred-del-intent-secret")
	dbPath := TargetDatabasePath(fixture.targetRoot)
	seedRuntimeRebindTestRows(t, dbPath, fileName, "old-container-idx-001", "codex", "owner@example.com", "acc-1")
	execTarget(t, dbPath, `insert into gateway_credential_delete_intents (id, runtime_identity, observed_runtime_generation, physical_name, owner_instance, created_at_ms, revoked_ownership_json) values ('del-intent-1', 'rt-test-1', '1', 'codex-container.json', 'inst-1', 1750000005000, '[]')`)
	fileSize := len(fixture.credentials[fileName])

	prevClient := testCPAImportAuthFilesClient
	testCPAImportAuthFilesClient = cpaauthfiles.New(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials" {
				return jsonHTTPResponse(http.StatusOK, map[string]any{
					"files": []map[string]any{{
						"id": fileName, "name": fileName, "auth_index": "new-host-idx-999",
						"provider": "codex", "source": "file", "path": "/runtime/auth/" + fileName,
						"size": fileSize, "modtime": modTimeMS,
						"account": "owner@example.com", "account_id": "acc-1", "runtime_only": false,
					}},
				}), nil
			}
			return http.DefaultTransport.RoundTrip(r)
		}),
	})
	t.Cleanup(func() { testCPAImportAuthFilesClient = prevClient })

	opts := importOptions(fixture, runtime, destination.url(), boolPointer(true))
	opts.SourceInventoryPath = capRes.OutputPath
	res, err := ImportCPA(context.Background(), opts)
	op := readOperation(t, fixture.targetRoot)
	if err != nil || !op.HasDomain(model.UpgradeDomainCPAConfig) {
		t.Fatalf("ImportCPA() failed under pending delete intent: res=%+v err=%v", res, err)
	}
	if res.LineageStatus != "reconciled" || res.RuntimeRebindStatus != "skipped" ||
		res.RuntimeReboundCount != 0 || res.RuntimeMergedCount != 0 || res.RuntimeSkippedCount != 3 {
		t.Fatalf("unexpected pending-delete result: %+v", res)
	}

	db, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var cooldownIndex, candIndex, ownerIndex string
	var eligible, intentCount int
	if err := db.QueryRow(`select auth_index from quota_cooldowns where status = 'active'`).Scan(&cooldownIndex); err != nil || cooldownIndex != "old-container-idx-001" {
		t.Fatalf("quota_cooldowns changed despite delete intent: %q, err=%v", cooldownIndex, err)
	}
	if err := db.QueryRow(`select auth_index, auto_disable_eligible from account_action_candidates where status = 'pending'`).Scan(&candIndex, &eligible); err != nil || candIndex != "old-container-idx-001" || eligible != 1 {
		t.Fatalf("account_action_candidates changed despite delete intent: (%q, eligible=%d), err=%v", candIndex, eligible, err)
	}
	if err := db.QueryRow(`select auth_index from codex_inspection_disable_ownership`).Scan(&ownerIndex); err != nil || ownerIndex != "old-container-idx-001" {
		t.Fatalf("codex_inspection_disable_ownership changed despite delete intent: %q, err=%v", ownerIndex, err)
	}
	if err := db.QueryRow(`select count(*) from gateway_credential_delete_intents`).Scan(&intentCount); err != nil || intentCount != 1 {
		t.Fatalf("gateway_credential_delete_intents count = %d, err=%v; want 1", intentCount, err)
	}

	// Replay without --source-inventory reports skipped counts without mutating.
	replayOpts := importOptions(fixture, runtime, destination.url(), boolPointer(true))
	replay, err := ImportCPA(context.Background(), replayOpts)
	if err != nil || !replay.AlreadyComplete ||
		replay.LineageStatus != "recorded" || replay.RuntimeRebindStatus != "skipped" ||
		replay.RuntimeReboundCount != 0 || replay.RuntimeMergedCount != 0 || replay.RuntimeSkippedCount != 3 {
		t.Fatalf("replay under pending delete intent = %+v, err=%v", replay, err)
	}

	// Replay with --source-inventory while pending delete intent is still present preserves exact counts and 0 duplicate audit rows.
	var auditCount int
	if err := db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds`).Scan(&auditCount); err != nil || auditCount != 3 {
		t.Fatalf("initial pending-delete audit row count = %d, err=%v; want 3", auditCount, err)
	}
	replayOpts.SourceInventoryPath = capRes.OutputPath
	replay, err = ImportCPA(context.Background(), replayOpts)
	if err != nil || !replay.AlreadyComplete ||
		replay.LineageStatus != "reconciled" || replay.RuntimeRebindStatus != "skipped" ||
		replay.RuntimeReboundCount != 0 || replay.RuntimeMergedCount != 0 || replay.RuntimeSkippedCount != 3 {
		t.Fatalf("replay with source inventory under pending delete intent = %+v, err=%v", replay, err)
	}
	if err := db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds`).Scan(&auditCount); err != nil || auditCount != 3 {
		t.Fatalf("replay with source inventory duplicated audit rows: %d, err=%v; want 3", auditCount, err)
	}

	// Even after the pending delete intent is removed, replay reports the recorded skipped outcome without mutating runtime rows.
	execTarget(t, dbPath, `delete from gateway_credential_delete_intents`)
	replay, err = ImportCPA(context.Background(), replayOpts)
	if err != nil || !replay.AlreadyComplete ||
		replay.LineageStatus != "reconciled" || replay.RuntimeRebindStatus != "skipped" ||
		replay.RuntimeReboundCount != 0 || replay.RuntimeMergedCount != 0 || replay.RuntimeSkippedCount != 3 {
		t.Fatalf("replay after delete intent removal = %+v, err=%v", replay, err)
	}
	if err := db.QueryRow(`select auth_index from quota_cooldowns where status = 'active'`).Scan(&cooldownIndex); err != nil || cooldownIndex != "old-container-idx-001" {
		t.Fatalf("replay mutated quota_cooldowns after delete intent removal: %q, err=%v", cooldownIndex, err)
	}
	if err := db.QueryRow(`select auth_index, auto_disable_eligible from account_action_candidates where status = 'pending'`).Scan(&candIndex, &eligible); err != nil || candIndex != "old-container-idx-001" || eligible != 1 {
		t.Fatalf("replay mutated account_action_candidates after delete intent removal: (%q, eligible=%d), err=%v", candIndex, eligible, err)
	}
	if err := db.QueryRow(`select auth_index from codex_inspection_disable_ownership`).Scan(&ownerIndex); err != nil || ownerIndex != "old-container-idx-001" {
		t.Fatalf("replay mutated codex_inspection_disable_ownership after delete intent removal: %q, err=%v", ownerIndex, err)
	}
	if err := db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds`).Scan(&auditCount); err != nil || auditCount != 3 {
		t.Fatalf("replay after delete intent removal changed audit rows: %d, err=%v; want 3", auditCount, err)
	}
	var runStatus string
	var runSkipped int
	if err := db.QueryRow(`select status, skipped_count from upgrade_credential_runtime_rebind_runs`).Scan(&runStatus, &runSkipped); err != nil || runStatus != "skipped" || runSkipped != 3 {
		t.Fatalf("replay after delete intent removal changed run record: (%q, %d), err=%v; want (skipped, 3)", runStatus, runSkipped, err)
	}
}

func TestImportCPALineageRuntimeRebindFailureIsNonBlocking(t *testing.T) {
	const fileName = "codex-container.json"
	fixture, destination, runtime, capRes, modTimeMS := setupLineageImportRebindFixture(t, "sk-cred-rebind-fail-secret")
	dbPath := TargetDatabasePath(fixture.targetRoot)
	seedRuntimeRebindTestRows(t, dbPath, fileName, "old-container-idx-001", "codex", "owner@example.com", "acc-1")
	execTarget(t, dbPath, `create trigger fail_runtime_rebind_audit before insert on upgrade_credential_runtime_rebinds begin select raise(abort, 'test rebind failure'); end`)
	fileSize := len(fixture.credentials[fileName])

	prevClient := testCPAImportAuthFilesClient
	testCPAImportAuthFilesClient = cpaauthfiles.New(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials" {
				return jsonHTTPResponse(http.StatusOK, map[string]any{
					"files": []map[string]any{{
						"id": fileName, "name": fileName, "auth_index": "new-host-idx-999",
						"provider": "codex", "source": "file", "path": "/runtime/auth/" + fileName,
						"size": fileSize, "modtime": modTimeMS,
						"account": "owner@example.com", "account_id": "acc-1", "runtime_only": false,
					}},
				}), nil
			}
			return http.DefaultTransport.RoundTrip(r)
		}),
	})
	t.Cleanup(func() { testCPAImportAuthFilesClient = prevClient })

	opts := importOptions(fixture, runtime, destination.url(), boolPointer(true))
	opts.SourceInventoryPath = capRes.OutputPath
	res, err := ImportCPA(context.Background(), opts)
	op := readOperation(t, fixture.targetRoot)
	if err != nil || !op.HasDomain(model.UpgradeDomainCPAConfig) {
		t.Fatalf("ImportCPA() failed when runtime rebind errored: res=%+v err=%v", res, err)
	}
	if res.LineageStatus != "reconciled" || res.LineageLinkedCount != 1 || res.RuntimeRebindStatus != "failed_nonblocking" {
		t.Fatalf("unexpected non-blocking failure result: %+v", res)
	}
	db, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var linkCount int
	if err := db.QueryRow(`select count(*) from upgrade_credential_lineage_links`).Scan(&linkCount); err != nil || linkCount != 1 {
		t.Fatalf("persisted lineage links = %d, err=%v; want 1", linkCount, err)
	}
	var cooldownIndex string
	if err := db.QueryRow(`select auth_index from quota_cooldowns where status = 'active'`).Scan(&cooldownIndex); err != nil || cooldownIndex != "old-container-idx-001" {
		t.Fatalf("failed rebind did not roll back quota_cooldowns: %q, err=%v", cooldownIndex, err)
	}
	replayOpts := importOptions(fixture, runtime, destination.url(), boolPointer(true))
	replay, err := ImportCPA(context.Background(), replayOpts)
	if err != nil || !replay.AlreadyComplete ||
		replay.LineageStatus != "recorded" || replay.RuntimeRebindStatus != "failed_nonblocking" ||
		replay.RuntimeReboundCount != 0 || replay.RuntimeMergedCount != 0 || replay.RuntimeSkippedCount != 0 {
		t.Fatalf("replay without source inventory after rebind failure = %+v, err=%v", replay, err)
	}
}

func TestImportCPAWithoutSourceInventoryDoesNotMutateRuntimeState(t *testing.T) {
	const fileName = "codex-container.json"
	fixture := newImportFixture(t, cleanSourceConfig, map[string]string{
		fileName: `{"type":"codex","access_token":"sk-no-inv-secret","account_id":"acc-1","email":"owner@example.com"}`,
	})
	destination := newFakeDestinationCPA(t, "")
	runtime := newFakeImportRuntime(model.RuntimeStateOffline)
	runtime.staged = destination
	dbPath := TargetDatabasePath(fixture.targetRoot)
	seedRuntimeRebindTestRows(t, dbPath, fileName, "old-container-idx-001", "codex", "owner@example.com", "acc-1")

	opts := importOptions(fixture, runtime, destination.url(), boolPointer(true))
	res, err := ImportCPA(context.Background(), opts)
	if err != nil {
		t.Fatalf("ImportCPA() error = %v", err)
	}
	if res.LineageStatus != "skipped_no_source_inventory" || res.RuntimeRebindStatus != "" ||
		res.RuntimeReboundCount != 0 || res.RuntimeMergedCount != 0 || res.RuntimeSkippedCount != 0 {
		t.Fatalf("unexpected import result without source inventory: %+v", res)
	}

	replay, err := ImportCPA(context.Background(), opts)
	if err != nil || !replay.AlreadyComplete ||
		replay.LineageStatus != "skipped_no_source_inventory" || replay.RuntimeRebindStatus != "" ||
		replay.RuntimeReboundCount != 0 || replay.RuntimeMergedCount != 0 || replay.RuntimeSkippedCount != 0 {
		t.Fatalf("unexpected replay result without source inventory: %+v, err=%v", replay, err)
	}

	db, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var cooldownIndex, candIndex, ownerIndex string
	var eligible, auditCount int
	if err := db.QueryRow(`select auth_index from quota_cooldowns where status = 'active'`).Scan(&cooldownIndex); err != nil || cooldownIndex != "old-container-idx-001" {
		t.Fatalf("quota_cooldowns mutated without source inventory: %q, err=%v", cooldownIndex, err)
	}
	if err := db.QueryRow(`select auth_index, auto_disable_eligible from account_action_candidates where status = 'pending'`).Scan(&candIndex, &eligible); err != nil || candIndex != "old-container-idx-001" || eligible != 1 {
		t.Fatalf("account_action_candidates mutated without source inventory: (%q, eligible=%d), err=%v", candIndex, eligible, err)
	}
	if err := db.QueryRow(`select auth_index from codex_inspection_disable_ownership`).Scan(&ownerIndex); err != nil || ownerIndex != "old-container-idx-001" {
		t.Fatalf("codex_inspection_disable_ownership mutated without source inventory: %q, err=%v", ownerIndex, err)
	}
	if err := db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds`).Scan(&auditCount); err != nil || auditCount != 0 {
		t.Fatalf("upgrade_credential_runtime_rebinds count = %d, err=%v; want 0", auditCount, err)
	}
}

func TestImportCPALineageInitialImportLiveGenerationDrift(t *testing.T) {
	t.Run("initial import skips before reconcile on generation drift during readback", func(t *testing.T) {
		const fileName = "codex-container.json"
		fixture, destination, runtime, capRes, modTimeMS := setupLineageImportRebindFixture(t, "sk-init-drift-secret")
		dbPath := TargetDatabasePath(fixture.targetRoot)
		seedRuntimeRebindTestRows(t, dbPath, fileName, "old-container-idx-001", "codex", "owner@example.com", "acc-1")
		fileSize := len(fixture.credentials[fileName])

		prevClient := testCPAImportAuthFilesClient
		testCPAImportAuthFilesClient = cpaauthfiles.New(&http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials" {
					runtime.restart()
					return jsonHTTPResponse(http.StatusOK, map[string]any{
						"files": []map[string]any{{
							"id": fileName, "name": fileName, "auth_index": "new-host-idx-999",
							"provider": "codex", "source": "file", "path": "/runtime/auth/" + fileName,
							"size": fileSize, "modtime": modTimeMS,
							"account": "owner@example.com", "account_id": "acc-1", "runtime_only": false,
						}},
					}), nil
				}
				return http.DefaultTransport.RoundTrip(r)
			}),
		})
		t.Cleanup(func() { testCPAImportAuthFilesClient = prevClient })

		opts := importOptions(fixture, runtime, destination.url(), boolPointer(true))
		opts.SourceInventoryPath = capRes.OutputPath
		res, err := ImportCPA(context.Background(), opts)
		op := readOperation(t, fixture.targetRoot)
		if err != nil || !op.HasDomain(model.UpgradeDomainCPAConfig) {
			t.Fatalf("ImportCPA() failed on initial generation drift: res=%+v err=%v", res, err)
		}
		if res.LineageStatus != "skipped_runtime_generation_changed" || res.RuntimeRebindStatus != "" {
			t.Fatalf("unexpected initial generation drift result: %+v", res)
		}
		db, err := managersqlite.Open(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		var linkCount, auditCount int
		var cooldownIndex string
		if err := db.QueryRow(`select count(*) from upgrade_credential_lineage_links`).Scan(&linkCount); err != nil || linkCount != 0 {
			t.Fatalf("expected 0 lineage links on initial drift, got %d (err=%v)", linkCount, err)
		}
		if err := db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds`).Scan(&auditCount); err != nil || auditCount != 0 {
			t.Fatalf("expected 0 audit rows on initial drift, got %d (err=%v)", auditCount, err)
		}
		if err := db.QueryRow(`select auth_index from quota_cooldowns where status = 'active'`).Scan(&cooldownIndex); err != nil || cooldownIndex != "old-container-idx-001" {
			t.Fatalf("quota_cooldowns mutated on initial drift: %q (err=%v)", cooldownIndex, err)
		}
	})

	t.Run("initial import skips rebind on post-reconcile generation drift", func(t *testing.T) {
		const fileName = "codex-init-drift.json"
		root := canonicalTempDir(t)
		dbPath := TargetDatabasePath(root)
		seedRuntimeRebindTestRows(t, dbPath, fileName, "idx-old", "codex", "member@example.com", "acc-drift")
		captureTime := time.Now().Add(-time.Hour).UnixMilli()
		copyInTime := time.Now().Add(-30 * time.Minute).UnixMilli()
		legacyRoot := canonicalTempDir(t)
		seedCaptureAuthority(t, legacyRoot, "http://source-cpa.example.com:8317")
		capture := domain.InventoryCapture{
			CaptureID:          "src-inv-1-000000000002",
			UpgradeOperationID: 1,
			SourceBaseURL:      "http://source-cpa.example.com:8317",
			CapturedAtMS:       captureTime,
			Items: []domain.InventoryObservation{{
				Provider:          "codex",
				PhysicalName:      fileName,
				SourceAuthID:      fileName,
				AuthIndex:         "idx-old",
				AccountIDSnapshot: "acc-drift",
				AccountSnapshot:   "member@example.com",
				CredentialKind:    domain.CredentialKindOAuthFile,
				FileBackedProven:  true,
				FileSizeBytes:     42,
				FileModTimeMS:     captureTime - 1000,
			}},
		}
		capPath := filepath.Join(t.TempDir(), "init-drift-capture.json")
		if err := domain.WriteInventoryCaptureFile(capPath, capture); err != nil {
			t.Fatal(err)
		}
		capture, err := domain.ReadInventoryCaptureFile(capPath)
		if err != nil {
			t.Fatal(err)
		}
		client := cpaauthfiles.New(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return jsonHTTPResponse(http.StatusOK, map[string]any{"files": []map[string]any{{
				"provider": "codex", "name": fileName, "id": fileName, "auth_index": "idx-new",
				"account_id": "acc-drift", "account": "member@example.com",
				"source": "file", "path": "/runtime/auth/" + fileName,
				"size": 42, "modtime": captureTime - 1000,
			}}}), nil
		})})
		verifyCalls := 0
		summary, err := reconcileCPAImportCredentialLineage(
			context.Background(), dbPath, &capture, "http://dest-cpa.example.com:8317", "dest-key",
			func() []domain.SettledImportReceipt {
				return []domain.SettledImportReceipt{{
					ItemKey:               "credential:" + fileName,
					FileName:              fileName,
					Provider:              "codex",
					Outcome:               "migrated",
					SourceSHA256:          digestBytes([]byte("init-drift-fixture")),
					ExpectedProvider:      "codex",
					ExpectedEmail:         "member@example.com",
					ExpectedAccountID:     "acc-drift",
					ExpectedFileSizeBytes: 42,
					ExpectedFileModTimeMS: captureTime - 1000,
				}}
			}, "2", "attempt-init-drift", CPAImportOptions{LegacyRoot: legacyRoot}, copyInTime, client,
			func(context.Context) error {
				verifyCalls++
				if verifyCalls >= 2 {
					return errors.New("runtime generation drifted before rebind")
				}
				return nil
			},
			false,
		)
		if err != nil {
			t.Fatalf("reconcileCPAImportCredentialLineage() error = %v", err)
		}
		if verifyCalls != 2 || summary.Status != "reconciled" || summary.RuntimeRebindStatus != "skipped_runtime_generation_changed" {
			t.Fatalf("unexpected summary = %+v (verifyCalls=%d)", summary, verifyCalls)
		}
	})

	t.Run("runtime verifier checks readiness identity and nonzero generation", func(t *testing.T) {
		if makeCPAImportRuntimeGenerationVerifier(nil, "rt-1", 4) != nil {
			t.Fatal("expected nil verifier when runtime is nil")
		}
		rt := newFakeImportRuntime(model.RuntimeStateReady)
		if err := makeCPAImportRuntimeGenerationVerifier(rt, rt.identity, rt.generation)(context.Background()); err != nil {
			t.Fatalf("expected matching ready runtime to pass, got %v", err)
		}
		if err := makeCPAImportRuntimeGenerationVerifier(rt, rt.identity, 0)(context.Background()); err == nil {
			t.Fatal("expected zero expected generation to fail")
		}
		if err := makeCPAImportRuntimeGenerationVerifier(rt, "other-identity", rt.generation)(context.Background()); err == nil {
			t.Fatal("expected identity mismatch to fail")
		}
		rt.mu.Lock()
		rt.state = model.RuntimeStateOffline
		rt.mu.Unlock()
		if err := makeCPAImportRuntimeGenerationVerifier(rt, rt.identity, rt.generation)(context.Background()); err == nil {
			t.Fatal("expected non-ready runtime state to fail")
		}
	})
}

func TestReadRecordedLineageSummaryWithDroppedAuditTable(t *testing.T) {
	root := canonicalTempDir(t)
	dbPath := TargetDatabasePath(root)
	migratedDB, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migratedDB.Exec(`insert into upgrade_credential_lineage_links (
		lineage_key, provider, credential_kind, old_auth_index, old_file_name, new_auth_index, new_file_name,
		provenance_kind, upgrade_operation_id, upgrade_attempt, destination_runtime_generation, status, created_at_ms, updated_at_ms
	) values (
		'key-drop-audit', 'codex', 'oauth_file', 'old-1', 'codex-a.json', 'new-1', 'codex-a.json',
		'upgrade_verified', 1, 'attempt-drop', '4', 'active', 1760000000000, 1760000000000
	)`); err != nil {
		_ = migratedDB.Close()
		t.Fatal(err)
	}
	if _, err := migratedDB.Exec(`drop table upgrade_credential_runtime_rebinds`); err != nil {
		_ = migratedDB.Close()
		t.Fatal(err)
	}
	if err := migratedDB.Close(); err != nil {
		t.Fatal(err)
	}
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rawDB.Close() }()
	svc := credentiallineage.New(lineagerepo.New(rawDB), nil)
	if _, err := svc.RebindRuntimeState(context.Background(), domain.RebindRuntimeStateOptions{
		DryRun:                       false,
		ProvenanceFilter:             domain.ProvenanceUpgradeVerified,
		UpgradeOperationID:           1,
		UpgradeAttempt:               "attempt-drop",
		DestinationRuntimeGeneration: "4",
		NowMS:                        1760000002000,
	}); err == nil {
		t.Fatal("expected RebindRuntimeState to fail when upgrade_credential_runtime_rebinds is dropped")
	}
	if err := svc.RecordRuntimeRebindRunFailure(context.Background(), 1, "attempt-drop", "4", 1760000002000); err != nil {
		t.Fatalf("RecordRuntimeRebindRunFailure() error = %v", err)
	}
	summary, err := readRecordedLineageSummary(context.Background(), rawDB, "attempt-drop", "4")
	if err != nil {
		t.Fatalf("readRecordedLineageSummary() error = %v", err)
	}
	if summary.Status != "recorded" || summary.RuntimeRebindStatus != "failed_nonblocking" ||
		summary.RuntimeReboundCount != 0 || summary.RuntimeMergedCount != 0 || summary.RuntimeSkippedCount != 0 {
		t.Fatalf("unexpected summary after dropped audit table failure: %+v", summary)
	}
}

func TestReadRecordedLineageSummaryGenerationFallback(t *testing.T) {
	root := canonicalTempDir(t)
	dbPath := TargetDatabasePath(root)
	db, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`insert into upgrade_credential_lineage_links (
		lineage_key, provider, credential_kind, old_auth_index, old_file_name, new_auth_index, new_file_name,
		provenance_kind, upgrade_operation_id, upgrade_attempt, destination_runtime_generation, status, created_at_ms, updated_at_ms
	) values (
		'key-gen-fallback', 'codex', 'oauth_file', 'old-1', 'codex-a.json', 'new-1', 'codex-a.json',
		'upgrade_verified', 1, 'attempt-fallback', '5', 'active', 1760000000000, 1760000000000
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`insert into upgrade_credential_runtime_rebind_runs (
		upgrade_operation_id, upgrade_attempt, destination_runtime_generation, status,
		rebound_count, merged_count, skipped_count, updated_at_ms
	) values (1, 'attempt-fallback', '5', 'rebound_with_skips', 2, 1, 3, 1760000001000)`); err != nil {
		t.Fatal(err)
	}
	summary, err := readRecordedLineageSummary(context.Background(), db, "attempt-fallback", "4")
	if err != nil {
		t.Fatalf("readRecordedLineageSummary() error = %v", err)
	}
	if summary.Status != "recorded" || summary.RuntimeRebindStatus != "rebound_with_skips" ||
		summary.RuntimeReboundCount != 2 || summary.RuntimeMergedCount != 1 || summary.RuntimeSkippedCount != 3 {
		t.Fatalf("unexpected fallback summary: %+v", summary)
	}
}

func TestReadRecordedLineageSummaryPreCutoverLeavesStatusEmpty(t *testing.T) {
	root := canonicalTempDir(t)
	dbPath := TargetDatabasePath(root)
	db, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`insert into upgrade_credential_lineage_links (
		lineage_key, provider, credential_kind, old_auth_index, old_file_name, new_auth_index, new_file_name,
		provenance_kind, upgrade_operation_id, upgrade_attempt, destination_runtime_generation, status, created_at_ms, updated_at_ms
	) values (
		'key-pre-cutover', 'codex', 'oauth_file', 'old-1', 'codex-a.json', 'new-1', 'codex-a.json',
		'upgrade_verified', 1, 'attempt-pre', '4', 'active', 1760000000000, 1760000000000
	)`); err != nil {
		t.Fatal(err)
	}
	summary, err := readRecordedLineageSummary(context.Background(), db, "attempt-pre", "4")
	if err != nil {
		t.Fatalf("readRecordedLineageSummary() error = %v", err)
	}
	if summary.Status != "recorded" || summary.RuntimeRebindStatus != "" ||
		summary.RuntimeReboundCount != 0 || summary.RuntimeMergedCount != 0 || summary.RuntimeSkippedCount != 0 {
		t.Fatalf("expected empty RuntimeRebindStatus for pre-cutover DB, got %+v", summary)
	}

	if _, err := db.Exec(`insert into upgrade_credential_runtime_rebind_runs (
		upgrade_operation_id, upgrade_attempt, destination_runtime_generation, status,
		rebound_count, merged_count, skipped_count, updated_at_ms
	) values (1, 'attempt-pre', '4', 'no_op', 0, 0, 0, 1760000001000)`); err != nil {
		t.Fatal(err)
	}
	summary, err = readRecordedLineageSummary(context.Background(), db, "attempt-pre", "4")
	if err != nil {
		t.Fatalf("readRecordedLineageSummary() with recorded no_op error = %v", err)
	}
	if summary.Status != "recorded" || summary.RuntimeRebindStatus != "no_op" {
		t.Fatalf("expected recorded no_op summary, got %+v", summary)
	}
}

func TestImportCPALineageStalePersistedEdgeAfterFailedRebindNotExecutedOnReplay(t *testing.T) {
	const fileName = "codex-container.json"
	fixture, destination, runtime, capRes, modTimeMS := setupLineageImportRebindFixture(t, "sk-cred-stale-edge-secret")
	dbPath := TargetDatabasePath(fixture.targetRoot)
	seedRuntimeRebindTestRows(t, dbPath, fileName, "old-container-idx-001", "codex", "owner@example.com", "acc-1")
	execTarget(t, dbPath, `create trigger fail_runtime_rebind_audit before insert on upgrade_credential_runtime_rebinds begin select raise(abort, 'test rebind failure'); end`)
	fileSize := len(fixture.credentials[fileName])

	destMissing := false
	prevClient := testCPAImportAuthFilesClient
	testCPAImportAuthFilesClient = cpaauthfiles.New(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials" {
				if destMissing {
					return jsonHTTPResponse(http.StatusOK, map[string]any{"files": []map[string]any{}}), nil
				}
				return jsonHTTPResponse(http.StatusOK, map[string]any{
					"files": []map[string]any{{
						"id": fileName, "name": fileName, "auth_index": "new-host-idx-999",
						"provider": "codex", "source": "file", "path": "/runtime/auth/" + fileName,
						"size": fileSize, "modtime": modTimeMS,
						"account": "owner@example.com", "account_id": "acc-1", "runtime_only": false,
					}},
				}), nil
			}
			return http.DefaultTransport.RoundTrip(r)
		}),
	})
	t.Cleanup(func() { testCPAImportAuthFilesClient = prevClient })

	opts := importOptions(fixture, runtime, destination.url(), boolPointer(true))
	opts.SourceInventoryPath = capRes.OutputPath
	res, err := ImportCPA(context.Background(), opts)
	if err != nil {
		t.Fatalf("ImportCPA() error = %v", err)
	}
	if res.LineageStatus != "reconciled" || res.LineageLinkedCount != 1 || res.RuntimeRebindStatus != "failed_nonblocking" {
		t.Fatalf("unexpected initial failed rebind result: %+v", res)
	}

	execTarget(t, dbPath, `drop trigger fail_runtime_rebind_audit`)
	destMissing = true

	replay, err := ImportCPA(context.Background(), opts)
	if err != nil || !replay.AlreadyComplete {
		t.Fatalf("replay ImportCPA() = %+v, err=%v", replay, err)
	}
	if replay.LineageStatus != "reconciled_with_unresolved" || replay.LineageUnresolvedCount != 1 ||
		replay.RuntimeRebindStatus != "no_op" ||
		replay.RuntimeReboundCount != 0 || replay.RuntimeMergedCount != 0 || replay.RuntimeSkippedCount != 0 {
		t.Fatalf("unexpected replay result with stale persisted link: %+v", replay)
	}

	db, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var linkCount, auditCount, eligible int
	var cooldownIndex, candIndex, ownerIndex, runStatus string
	var runRebound, runMerged, runSkipped int
	if err := db.QueryRow(`select count(*) from upgrade_credential_lineage_links`).Scan(&linkCount); err != nil || linkCount != 1 {
		t.Fatalf("persisted lineage links = %d, err=%v; want 1", linkCount, err)
	}
	if err := db.QueryRow(`select auth_index from quota_cooldowns where status = 'active'`).Scan(&cooldownIndex); err != nil || cooldownIndex != "old-container-idx-001" {
		t.Fatalf("stale persisted link moved quota_cooldowns: %q, err=%v", cooldownIndex, err)
	}
	if err := db.QueryRow(`select auth_index, auto_disable_eligible from account_action_candidates where status = 'pending'`).Scan(&candIndex, &eligible); err != nil || candIndex != "old-container-idx-001" || eligible != 1 {
		t.Fatalf("stale persisted link moved account_action_candidates: (%q, eligible=%d), err=%v", candIndex, eligible, err)
	}
	if err := db.QueryRow(`select auth_index from codex_inspection_disable_ownership`).Scan(&ownerIndex); err != nil || ownerIndex != "old-container-idx-001" {
		t.Fatalf("stale persisted link moved codex_inspection_disable_ownership: %q, err=%v", ownerIndex, err)
	}
	if err := db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds`).Scan(&auditCount); err != nil || auditCount != 0 {
		t.Fatalf("unexpected audit rows after stale-link replay: %d, err=%v; want 0", auditCount, err)
	}
	if err := db.QueryRow(`select status, rebound_count, merged_count, skipped_count from upgrade_credential_runtime_rebind_runs`).Scan(&runStatus, &runRebound, &runMerged, &runSkipped); err != nil ||
		runStatus != "no_op" || runRebound != 0 || runMerged != 0 || runSkipped != 0 {
		t.Fatalf("unexpected rebind run row after stale-link replay: (%q, %d, %d, %d), err=%v", runStatus, runRebound, runMerged, runSkipped, err)
	}
}

func TestImportCPALineageMetadataOnlyCaptureIDRefreshDoesNotReopenSkippedLink(t *testing.T) {
	const fileName = "codex-container.json"
	fixture, destination, runtime, capRes, modTimeMS := setupLineageImportRebindFixture(t, "sk-cred-meta-refresh-secret")
	dbPath := TargetDatabasePath(fixture.targetRoot)
	seedRuntimeRebindTestRows(t, dbPath, fileName, "old-container-idx-001", "codex", "owner@example.com", "acc-1")
	execTarget(t, dbPath, `insert into gateway_credential_delete_intents (id, runtime_identity, observed_runtime_generation, physical_name, owner_instance, created_at_ms, revoked_ownership_json) values ('del-intent-1', 'rt-test-1', '1', 'codex-container.json', 'inst-1', 1750000005000, '[]')`)
	fileSize := len(fixture.credentials[fileName])

	prevClient := testCPAImportAuthFilesClient
	testCPAImportAuthFilesClient = cpaauthfiles.New(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials" {
				return jsonHTTPResponse(http.StatusOK, map[string]any{
					"files": []map[string]any{{
						"id": fileName, "name": fileName, "auth_index": "new-host-idx-999",
						"provider": "codex", "source": "file", "path": "/runtime/auth/" + fileName,
						"size": fileSize, "modtime": modTimeMS,
						"account": "owner@example.com", "account_id": "acc-1", "runtime_only": false,
					}},
				}), nil
			}
			return http.DefaultTransport.RoundTrip(r)
		}),
	})
	t.Cleanup(func() { testCPAImportAuthFilesClient = prevClient })

	opts := importOptions(fixture, runtime, destination.url(), boolPointer(true))
	opts.SourceInventoryPath = capRes.OutputPath
	res, err := ImportCPA(context.Background(), opts)
	if err != nil {
		t.Fatalf("ImportCPA() error = %v", err)
	}
	if res.LineageStatus != "reconciled" || res.RuntimeRebindStatus != "skipped" ||
		res.RuntimeReboundCount != 0 || res.RuntimeMergedCount != 0 || res.RuntimeSkippedCount != 3 {
		t.Fatalf("unexpected initial skipped result: %+v", res)
	}

	execTarget(t, dbPath, `delete from gateway_credential_delete_intents`)
	refreshedCapture, err := domain.ReadInventoryCaptureFile(capRes.OutputPath)
	if err != nil {
		t.Fatalf("read initial capture: %v", err)
	}
	refreshedCapture.CaptureID = "src-inv-1760000400000-000000000002"
	if refreshedCapture.CaptureID == capRes.CaptureID {
		t.Fatalf("refreshed capture ID did not differ from initial capture ID %q", capRes.CaptureID)
	}
	for i := range refreshedCapture.Items {
		refreshedCapture.Items[i].CaptureID = refreshedCapture.CaptureID
	}
	cap2Path := filepath.Join(t.TempDir(), "pre-stop-refreshed.json")
	if err := domain.WriteInventoryCaptureFile(cap2Path, refreshedCapture); err != nil {
		t.Fatalf("write refreshed capture: %v", err)
	}

	replayOpts := importOptions(fixture, runtime, destination.url(), boolPointer(true))
	replayOpts.SourceInventoryPath = cap2Path
	replay, err := ImportCPA(context.Background(), replayOpts)
	if err != nil || !replay.AlreadyComplete {
		t.Fatalf("replay ImportCPA() = %+v, err=%v", replay, err)
	}
	if replay.LineageStatus != "reconciled" || replay.LineageLinkedCount != 1 ||
		replay.RuntimeRebindStatus != "skipped" ||
		replay.RuntimeReboundCount != 0 || replay.RuntimeMergedCount != 0 || replay.RuntimeSkippedCount != 3 {
		t.Fatalf("metadata-only capture refresh reopened skipped link: %+v", replay)
	}

	db, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var persistedCaptureID, cooldownIndex, candIndex, ownerIndex, runStatus string
	var eligible, auditCount, runSkipped int
	if err := db.QueryRow(`select source_capture_id from upgrade_credential_lineage_links`).Scan(&persistedCaptureID); err != nil || persistedCaptureID != refreshedCapture.CaptureID {
		t.Fatalf("source_capture_id = %q, err=%v; want %q", persistedCaptureID, err, refreshedCapture.CaptureID)
	}
	if err := db.QueryRow(`select auth_index from quota_cooldowns where status = 'active'`).Scan(&cooldownIndex); err != nil || cooldownIndex != "old-container-idx-001" {
		t.Fatalf("metadata refresh mutated quota_cooldowns: %q, err=%v", cooldownIndex, err)
	}
	if err := db.QueryRow(`select auth_index, auto_disable_eligible from account_action_candidates where status = 'pending'`).Scan(&candIndex, &eligible); err != nil || candIndex != "old-container-idx-001" || eligible != 1 {
		t.Fatalf("metadata refresh mutated account_action_candidates: (%q, eligible=%d), err=%v", candIndex, eligible, err)
	}
	if err := db.QueryRow(`select auth_index from codex_inspection_disable_ownership`).Scan(&ownerIndex); err != nil || ownerIndex != "old-container-idx-001" {
		t.Fatalf("metadata refresh mutated codex_inspection_disable_ownership: %q, err=%v", ownerIndex, err)
	}
	if err := db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds`).Scan(&auditCount); err != nil || auditCount != 3 {
		t.Fatalf("audit row count = %d, err=%v; want 3", auditCount, err)
	}
	if err := db.QueryRow(`select status, skipped_count from upgrade_credential_runtime_rebind_runs`).Scan(&runStatus, &runSkipped); err != nil || runStatus != "skipped" || runSkipped != 3 {
		t.Fatalf("rebind run row = (%q, %d), err=%v; want (skipped, 3)", runStatus, runSkipped, err)
	}
}

func TestImportCPALineagePartialNewLinkOnReplayDoesNotReopenSkippedLink(t *testing.T) {
	const (
		file1 = "codex-first.json"
		file2 = "codex-second.json"
	)
	fixture := newImportFixture(t, cleanSourceConfig, map[string]string{
		file1: `{"type":"codex","access_token":"sk-partial-first-secret","account_id":"acc-1","email":"owner1@example.com"}`,
		file2: `{"type":"codex","access_token":"sk-partial-second-secret","account_id":"acc-2","email":"owner2@example.com"}`,
	})
	destination := newFakeDestinationCPA(t, "")
	runtime := newFakeImportRuntime(model.RuntimeStateOffline)
	runtime.staged = destination
	modTime := time.UnixMilli(1760000399000)
	for _, name := range []string{file1, file2} {
		if err := os.Chtimes(filepath.Join(fixture.cpaDir, cpaAuthDirectoryName, name), modTime, modTime); err != nil {
			t.Fatal(err)
		}
	}
	legacySrv := startMockLegacy1xCPAServer(t, "old-1x-mgmt-key", []map[string]any{
		{
			"id": file1, "name": file1, "auth_index": "old-idx-1", "provider": "codex", "source": "file",
			"path": "/root/.cli-proxy-api/" + file1, "size": len(fixture.credentials[file1]),
			"modtime": modTime.Format(time.RFC3339Nano), "account": "owner1@example.com", "account_id": "acc-1", "runtime_only": false,
		},
		{
			"id": file2, "name": file2, "auth_index": "old-idx-2", "provider": "codex", "source": "file",
			"path": "/root/.cli-proxy-api/" + file2, "size": len(fixture.credentials[file2]),
			"modtime": modTime.Format(time.RFC3339Nano), "account": "owner2@example.com", "account_id": "acc-2", "runtime_only": false,
		},
	})
	seedCaptureAuthority(t, fixture.legacyRoot, legacySrv.URL)
	execTarget(t, TargetDatabasePath(fixture.targetRoot), "delete from settings where key in ('manager_config_v1', 'setup')")
	capRes, err := CaptureSourceCredentialInventory(context.Background(), CaptureSourceInventoryOptions{
		SourceURL:           legacySrv.URL,
		SourceManagementKey: "old-1x-mgmt-key",
		TargetRoot:          fixture.targetRoot,
		OutputPath:          filepath.Join(t.TempDir(), "pre-stop-two.json"),
		Now:                 func() time.Time { return time.UnixMilli(1760000400000) },
	})
	if err != nil {
		t.Fatalf("CaptureSourceCredentialInventory() error = %v", err)
	}

	dbPath := TargetDatabasePath(fixture.targetRoot)
	seedRuntimeRebindTestRows(t, dbPath, file1, "old-idx-1", "codex", "owner1@example.com", "acc-1")
	db, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, stmt := range []struct {
		query string
		args  []any
	}{
		{
			`insert into quota_cooldowns (auth_file_name, auth_index, account_snapshot, provider, reason_code, window_kind, evidence_json, recover_at_ms, owner, pre_disabled_state, status, disabled_at_ms, created_at_ms, updated_at_ms)
			 values (?, ?, ?, 'codex', 'quota_exhausted', 'primary', '', 1800000000000, 'codex_quota', 0, 'active', 1750000001000, 1750000001000, 1750000001000)`,
			[]any{file2, "old-idx-2", "owner2@example.com"},
		},
		{
			`insert into account_action_candidates (action_type, status, provider, auth_file_name, auth_index, account_snapshot, account_id_snapshot, reason_code, auto_disable_eligible, first_seen_at_ms, last_seen_at_ms, hit_count, created_at_ms, updated_at_ms)
			 values ('disable', 'pending', 'codex', ?, ?, ?, 'acc-2', 'auth_failed', 1, 1750000002000, 1750000003000, 2, 1750000002000, 1750000003000)`,
			[]any{file2, "old-idx-2", "owner2@example.com"},
		},
		{
			`insert into codex_inspection_disable_ownership (file_name, provider, auth_index, account_id, account_snapshot, disabled_at_ms, updated_at_ms)
			 values (?, 'codex', ?, 'acc-2', ?, 1750000004000, 1750000004000)`,
			[]any{file2, "old-idx-2", "owner2@example.com"},
		},
		{
			`insert into gateway_credential_identities (id, revision, lifecycle, created_at_ms, updated_at_ms)
			 values ('cred-test-2', 1, 'active', 1750000000123, 1750000000456)`,
			nil,
		},
		{
			`insert into gateway_credential_source_bindings (credential_id, runtime_identity, source_auth_id, auth_index, provider, physical_name, account_snapshot, account_id_snapshot, first_seen_at_ms, last_seen_at_ms)
			 values ('cred-test-2', 'rt-test-1', ?, ?, 'codex', ?, ?, 'acc-2', 1750000000123, 1750000000456)`,
			[]any{file2, "old-idx-2", file2, "owner2@example.com"},
		},
		{
			`insert into gateway_credential_delete_intents (id, runtime_identity, observed_runtime_generation, physical_name, owner_instance, created_at_ms, revoked_ownership_json)
			 values ('del-intent-first', 'rt-test-1', '1', ?, 'inst-1', 1750000005000, '[]')`,
			[]any{file1},
		},
	} {
		if _, err := db.Exec(stmt.query, stmt.args...); err != nil {
			t.Fatalf("seed second credential row (%s): %v", stmt.query, err)
		}
	}

	includeSecond := false
	prevClient := testCPAImportAuthFilesClient
	testCPAImportAuthFilesClient = cpaauthfiles.New(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials" {
				files := []map[string]any{{
					"id": file1, "name": file1, "auth_index": "new-idx-1",
					"provider": "codex", "source": "file", "path": "/runtime/auth/" + file1,
					"size": len(fixture.credentials[file1]), "modtime": modTime.UnixMilli(),
					"account": "owner1@example.com", "account_id": "acc-1", "runtime_only": false,
				}}
				if includeSecond {
					files = append(files, map[string]any{
						"id": file2, "name": file2, "auth_index": "new-idx-2",
						"provider": "codex", "source": "file", "path": "/runtime/auth/" + file2,
						"size": len(fixture.credentials[file2]), "modtime": modTime.UnixMilli(),
						"account": "owner2@example.com", "account_id": "acc-2", "runtime_only": false,
					})
				}
				return jsonHTTPResponse(http.StatusOK, map[string]any{"files": files}), nil
			}
			return http.DefaultTransport.RoundTrip(r)
		}),
	})
	t.Cleanup(func() { testCPAImportAuthFilesClient = prevClient })

	opts := importOptions(fixture, runtime, destination.url(), boolPointer(true))
	opts.SourceInventoryPath = capRes.OutputPath
	res, err := ImportCPA(context.Background(), opts)
	if err != nil {
		t.Fatalf("ImportCPA() error = %v", err)
	}
	if res.LineageStatus != "reconciled_with_unresolved" || res.LineageLinkedCount != 1 || res.LineageUnresolvedCount != 1 ||
		res.RuntimeRebindStatus != "skipped" ||
		res.RuntimeReboundCount != 0 || res.RuntimeMergedCount != 0 || res.RuntimeSkippedCount != 3 {
		t.Fatalf("unexpected initial partial import result: %+v", res)
	}

	execTarget(t, dbPath, `delete from gateway_credential_delete_intents`)
	includeSecond = true

	replay, err := ImportCPA(context.Background(), opts)
	if err != nil || !replay.AlreadyComplete {
		t.Fatalf("replay with second credential = %+v, err=%v", replay, err)
	}
	if replay.LineageStatus != "reconciled" || replay.LineageUnresolvedCount != 0 ||
		replay.RuntimeRebindStatus != "rebound_with_skips" ||
		replay.RuntimeReboundCount != 3 || replay.RuntimeMergedCount != 0 || replay.RuntimeSkippedCount != 3 {
		t.Fatalf("unexpected partial replay result: %+v", replay)
	}

	var cooldownIdx, candIdx, ownerIdx string
	var eligible int
	if err := db.QueryRow(`select auth_index from quota_cooldowns where auth_file_name = ?`, file1).Scan(&cooldownIdx); err != nil || cooldownIdx != "old-idx-1" {
		t.Fatalf("file1 quota_cooldowns reopened: %q, err=%v", cooldownIdx, err)
	}
	if err := db.QueryRow(`select auth_index, auto_disable_eligible from account_action_candidates where auth_file_name = ?`, file1).Scan(&candIdx, &eligible); err != nil || candIdx != "old-idx-1" || eligible != 1 {
		t.Fatalf("file1 account_action_candidates reopened: (%q, eligible=%d), err=%v", candIdx, eligible, err)
	}
	if err := db.QueryRow(`select auth_index from codex_inspection_disable_ownership where file_name = ?`, file1).Scan(&ownerIdx); err != nil || ownerIdx != "old-idx-1" {
		t.Fatalf("file1 codex_inspection_disable_ownership reopened: %q, err=%v", ownerIdx, err)
	}
	if err := db.QueryRow(`select auth_index from quota_cooldowns where auth_file_name = ?`, file2).Scan(&cooldownIdx); err != nil || cooldownIdx != "new-idx-2" {
		t.Fatalf("file2 quota_cooldowns not rebound: %q, err=%v", cooldownIdx, err)
	}
	if err := db.QueryRow(`select auth_index, auto_disable_eligible from account_action_candidates where auth_file_name = ?`, file2).Scan(&candIdx, &eligible); err != nil || candIdx != "new-idx-2" || eligible != 0 {
		t.Fatalf("file2 account_action_candidates not rebound: (%q, eligible=%d), err=%v", candIdx, eligible, err)
	}
	if err := db.QueryRow(`select auth_index from codex_inspection_disable_ownership where file_name = ?`, file2).Scan(&ownerIdx); err != nil || ownerIdx != "new-idx-2" {
		t.Fatalf("file2 codex_inspection_disable_ownership not rebound: %q, err=%v", ownerIdx, err)
	}

	var linkCount, reboundAudit, skippedAudit int
	if err := db.QueryRow(`select count(*) from upgrade_credential_lineage_links`).Scan(&linkCount); err != nil || linkCount != 2 {
		t.Fatalf("lineage link count = %d, err=%v; want 2", linkCount, err)
	}
	if err := db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds where outcome = 'rebound'`).Scan(&reboundAudit); err != nil || reboundAudit != 3 {
		t.Fatalf("rebound audit count = %d, err=%v; want 3", reboundAudit, err)
	}
	if err := db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds where outcome = 'skipped_pending_delete_intent'`).Scan(&skippedAudit); err != nil || skippedAudit != 3 {
		t.Fatalf("skipped audit count = %d, err=%v; want 3", skippedAudit, err)
	}
	var runStatus string
	var runRebound, runMerged, runSkipped int
	if err := db.QueryRow(`select status, rebound_count, merged_count, skipped_count from upgrade_credential_runtime_rebind_runs`).Scan(&runStatus, &runRebound, &runMerged, &runSkipped); err != nil ||
		runStatus != "rebound_with_skips" || runRebound != 3 || runMerged != 0 || runSkipped != 3 {
		t.Fatalf("unexpected cumulative run row: (%q, %d, %d, %d), err=%v", runStatus, runRebound, runMerged, runSkipped, err)
	}

	// Subsequent replay without source inventory preserves exact cumulative counts.
	noInvOpts := importOptions(fixture, runtime, destination.url(), boolPointer(true))
	recordedReplay, err := ImportCPA(context.Background(), noInvOpts)
	if err != nil || !recordedReplay.AlreadyComplete ||
		recordedReplay.LineageStatus != "recorded" ||
		recordedReplay.RuntimeRebindStatus != "rebound_with_skips" ||
		recordedReplay.RuntimeReboundCount != 3 || recordedReplay.RuntimeMergedCount != 0 || recordedReplay.RuntimeSkippedCount != 3 {
		t.Fatalf("recorded replay after partial cutover = %+v, err=%v", recordedReplay, err)
	}
}

func TestReconcileCPAImportCredentialLineageRecordsFailureWhenContextCanceled(t *testing.T) {
	const fileName = "codex-cancel.json"
	root := canonicalTempDir(t)
	dbPath := TargetDatabasePath(root)
	seedRuntimeRebindTestRows(t, dbPath, fileName, "idx-old", "codex", "member@example.com", "acc-cancel")
	captureTime := time.Now().Add(-time.Hour).UnixMilli()
	copyInTime := time.Now().Add(-30 * time.Minute).UnixMilli()
	legacyRoot := canonicalTempDir(t)
	seedCaptureAuthority(t, legacyRoot, "http://source-cpa.example.com:8317")
	capture := domain.InventoryCapture{
		CaptureID:          "src-inv-1-000000000003",
		UpgradeOperationID: 1,
		SourceBaseURL:      "http://source-cpa.example.com:8317",
		CapturedAtMS:       captureTime,
		Items: []domain.InventoryObservation{{
			Provider:          "codex",
			PhysicalName:      fileName,
			SourceAuthID:      fileName,
			AuthIndex:         "idx-old",
			AccountIDSnapshot: "acc-cancel",
			AccountSnapshot:   "member@example.com",
			CredentialKind:    domain.CredentialKindOAuthFile,
			FileBackedProven:  true,
			FileSizeBytes:     42,
			FileModTimeMS:     captureTime - 1000,
		}},
	}
	capPath := filepath.Join(t.TempDir(), "cancel-capture.json")
	if err := domain.WriteInventoryCaptureFile(capPath, capture); err != nil {
		t.Fatalf("write capture file: %v", err)
	}
	capture, err := domain.ReadInventoryCaptureFile(capPath)
	if err != nil {
		t.Fatalf("read capture file: %v", err)
	}
	client := cpaauthfiles.New(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return jsonHTTPResponse(http.StatusOK, map[string]any{"files": []map[string]any{{
			"provider": "codex", "name": fileName, "id": fileName, "auth_index": "idx-new",
			"account_id": "acc-cancel", "account": "member@example.com",
			"source": "file", "path": "/runtime/auth/" + fileName,
			"size": 42, "modtime": captureTime - 1000,
		}}}), nil
	})})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	verifyCalls := 0
	summary, err := reconcileCPAImportCredentialLineage(
		ctx, dbPath, &capture, "http://dest-cpa.example.com:8317", "dest-key",
		func() []domain.SettledImportReceipt {
			return []domain.SettledImportReceipt{{
				ItemKey:               "credential:" + fileName,
				FileName:              fileName,
				Provider:              "codex",
				Outcome:               "migrated",
				SourceSHA256:          digestBytes([]byte("cancel-fixture")),
				ExpectedProvider:      "codex",
				ExpectedEmail:         "member@example.com",
				ExpectedAccountID:     "acc-cancel",
				ExpectedFileSizeBytes: 42,
				ExpectedFileModTimeMS: captureTime - 1000,
			}}
		}, "2", "attempt-cancel", CPAImportOptions{LegacyRoot: legacyRoot}, copyInTime, client,
		func(context.Context) error {
			verifyCalls++
			if verifyCalls == 2 {
				cancel()
			}
			return nil
		},
		false,
	)
	if err != nil {
		t.Fatalf("reconcileCPAImportCredentialLineage() error = %v", err)
	}
	if verifyCalls != 2 || summary.Status != "reconciled" || summary.LinkedCount != 1 || summary.RuntimeRebindStatus != "failed_nonblocking" {
		t.Fatalf("unexpected summary after canceled rebind: %+v (verifyCalls=%d)", summary, verifyCalls)
	}

	db, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var cooldownIndex string
	var auditCount int
	if err := db.QueryRow(`select auth_index from quota_cooldowns where status = 'active'`).Scan(&cooldownIndex); err != nil || cooldownIndex != "idx-old" {
		t.Fatalf("quota_cooldowns mutated despite canceled rebind: %q, err=%v", cooldownIndex, err)
	}
	if err := db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds`).Scan(&auditCount); err != nil || auditCount != 0 {
		t.Fatalf("unexpected audit rows: %d, err=%v; want 0", auditCount, err)
	}
	recorded, err := readRecordedLineageSummary(context.Background(), db, "attempt-cancel", "2")
	if err != nil {
		t.Fatalf("readRecordedLineageSummary() error = %v", err)
	}
	if recorded.Status != "recorded" || recorded.RuntimeRebindStatus != "failed_nonblocking" {
		t.Fatalf("expected recorded failed_nonblocking summary, got %+v", recorded)
	}
}

func TestImportCPALineageFailedRestrictedReplayPreservesCheckpointAndDoesNotReopenSkippedLink(t *testing.T) {
	const (
		file1 = "codex-first.json"
		file2 = "codex-second.json"
	)
	fixture := newImportFixture(t, cleanSourceConfig, map[string]string{
		file1: `{"type":"codex","access_token":"sk-failed-replay-first-secret","account_id":"acc-1","email":"owner1@example.com"}`,
		file2: `{"type":"codex","access_token":"sk-failed-replay-second-secret","account_id":"acc-2","email":"owner2@example.com"}`,
	})
	destination := newFakeDestinationCPA(t, "")
	runtime := newFakeImportRuntime(model.RuntimeStateOffline)
	runtime.staged = destination
	modTime := time.UnixMilli(1760000399000)
	for _, name := range []string{file1, file2} {
		if err := os.Chtimes(filepath.Join(fixture.cpaDir, cpaAuthDirectoryName, name), modTime, modTime); err != nil {
			t.Fatal(err)
		}
	}
	legacySrv := startMockLegacy1xCPAServer(t, "old-1x-mgmt-key", []map[string]any{
		{
			"id": file1, "name": file1, "auth_index": "old-idx-1", "provider": "codex", "source": "file",
			"path": "/root/.cli-proxy-api/" + file1, "size": len(fixture.credentials[file1]),
			"modtime": modTime.Format(time.RFC3339Nano), "account": "owner1@example.com", "account_id": "acc-1", "runtime_only": false,
		},
		{
			"id": file2, "name": file2, "auth_index": "old-idx-2", "provider": "codex", "source": "file",
			"path": "/root/.cli-proxy-api/" + file2, "size": len(fixture.credentials[file2]),
			"modtime": modTime.Format(time.RFC3339Nano), "account": "owner2@example.com", "account_id": "acc-2", "runtime_only": false,
		},
	})
	seedCaptureAuthority(t, fixture.legacyRoot, legacySrv.URL)
	execTarget(t, TargetDatabasePath(fixture.targetRoot), "delete from settings where key in ('manager_config_v1', 'setup')")
	capRes, err := CaptureSourceCredentialInventory(context.Background(), CaptureSourceInventoryOptions{
		SourceURL:           legacySrv.URL,
		SourceManagementKey: "old-1x-mgmt-key",
		TargetRoot:          fixture.targetRoot,
		OutputPath:          filepath.Join(t.TempDir(), "pre-stop-two.json"),
		Now:                 func() time.Time { return time.UnixMilli(1760000400000) },
	})
	if err != nil {
		t.Fatalf("CaptureSourceCredentialInventory() error = %v", err)
	}

	dbPath := TargetDatabasePath(fixture.targetRoot)
	seedRuntimeRebindTestRows(t, dbPath, file1, "old-idx-1", "codex", "owner1@example.com", "acc-1")
	db, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, stmt := range []struct {
		query string
		args  []any
	}{
		{
			`insert into quota_cooldowns (auth_file_name, auth_index, account_snapshot, provider, reason_code, window_kind, evidence_json, recover_at_ms, owner, pre_disabled_state, status, disabled_at_ms, created_at_ms, updated_at_ms)
			 values (?, ?, ?, 'codex', 'quota_exhausted', 'primary', '', 1800000000000, 'codex_quota', 0, 'active', 1750000001000, 1750000001000, 1750000001000)`,
			[]any{file2, "old-idx-2", "owner2@example.com"},
		},
		{
			`insert into account_action_candidates (action_type, status, provider, auth_file_name, auth_index, account_snapshot, account_id_snapshot, reason_code, auto_disable_eligible, first_seen_at_ms, last_seen_at_ms, hit_count, created_at_ms, updated_at_ms)
			 values ('disable', 'pending', 'codex', ?, ?, ?, 'acc-2', 'auth_failed', 1, 1750000002000, 1750000003000, 2, 1750000002000, 1750000003000)`,
			[]any{file2, "old-idx-2", "owner2@example.com"},
		},
		{
			`insert into codex_inspection_disable_ownership (file_name, provider, auth_index, account_id, account_snapshot, disabled_at_ms, updated_at_ms)
			 values (?, 'codex', ?, 'acc-2', ?, 1750000004000, 1750000004000)`,
			[]any{file2, "old-idx-2", "owner2@example.com"},
		},
		{
			`insert into gateway_credential_identities (id, revision, lifecycle, created_at_ms, updated_at_ms)
			 values ('cred-test-2', 1, 'active', 1750000000123, 1750000000456)`,
			nil,
		},
		{
			`insert into gateway_credential_source_bindings (credential_id, runtime_identity, source_auth_id, auth_index, provider, physical_name, account_snapshot, account_id_snapshot, first_seen_at_ms, last_seen_at_ms)
			 values ('cred-test-2', 'rt-test-1', ?, ?, 'codex', ?, ?, 'acc-2', 1750000000123, 1750000000456)`,
			[]any{file2, "old-idx-2", file2, "owner2@example.com"},
		},
		{
			`insert into gateway_credential_delete_intents (id, runtime_identity, observed_runtime_generation, physical_name, owner_instance, created_at_ms, revoked_ownership_json)
			 values ('del-intent-first', 'rt-test-1', '1', ?, 'inst-1', 1750000005000, '[]')`,
			[]any{file1},
		},
	} {
		if _, err := db.Exec(stmt.query, stmt.args...); err != nil {
			t.Fatalf("seed second credential row (%s): %v", stmt.query, err)
		}
	}

	includeSecond := false
	prevClient := testCPAImportAuthFilesClient
	testCPAImportAuthFilesClient = cpaauthfiles.New(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials" {
				files := []map[string]any{{
					"id": file1, "name": file1, "auth_index": "new-idx-1",
					"provider": "codex", "source": "file", "path": "/runtime/auth/" + file1,
					"size": len(fixture.credentials[file1]), "modtime": modTime.UnixMilli(),
					"account": "owner1@example.com", "account_id": "acc-1", "runtime_only": false,
				}}
				if includeSecond {
					files = append(files, map[string]any{
						"id": file2, "name": file2, "auth_index": "new-idx-2",
						"provider": "codex", "source": "file", "path": "/runtime/auth/" + file2,
						"size": len(fixture.credentials[file2]), "modtime": modTime.UnixMilli(),
						"account": "owner2@example.com", "account_id": "acc-2", "runtime_only": false,
					})
				}
				return jsonHTTPResponse(http.StatusOK, map[string]any{"files": files}), nil
			}
			return http.DefaultTransport.RoundTrip(r)
		}),
	})
	t.Cleanup(func() { testCPAImportAuthFilesClient = prevClient })

	opts := importOptions(fixture, runtime, destination.url(), boolPointer(true))
	opts.SourceInventoryPath = capRes.OutputPath
	res, err := ImportCPA(context.Background(), opts)
	if err != nil {
		t.Fatalf("ImportCPA() error = %v", err)
	}
	if res.LineageStatus != "reconciled_with_unresolved" || res.LineageLinkedCount != 1 || res.LineageUnresolvedCount != 1 ||
		res.RuntimeRebindStatus != "skipped" ||
		res.RuntimeReboundCount != 0 || res.RuntimeMergedCount != 0 || res.RuntimeSkippedCount != 3 {
		t.Fatalf("unexpected initial import result: %+v", res)
	}

	var initialVersionsJSON string
	if err := db.QueryRow(`select completed_lineage_versions_json from upgrade_credential_runtime_rebind_runs`).Scan(&initialVersionsJSON); err != nil {
		t.Fatalf("read initial completed versions: %v", err)
	}
	var initialVersions map[string]string
	if err := json.Unmarshal([]byte(initialVersionsJSON), &initialVersions); err != nil || len(initialVersions) != 1 {
		t.Fatalf("initial completed_lineage_versions_json = %q, err=%v; want 1 version entry", initialVersionsJSON, err)
	}

	execTarget(t, dbPath, `delete from gateway_credential_delete_intents`)
	execTarget(t, dbPath, `create trigger fail_rebind_second before update on quota_cooldowns when new.auth_index = 'new-idx-2' begin select raise(abort, 'test second rebind failure'); end`)
	includeSecond = true

	replay1, err := ImportCPA(context.Background(), opts)
	if err != nil || !replay1.AlreadyComplete {
		t.Fatalf("replay1 ImportCPA() = %+v, err=%v", replay1, err)
	}
	if replay1.LineageStatus != "reconciled" || replay1.LineageUnresolvedCount != 0 ||
		replay1.RuntimeRebindStatus != "failed_nonblocking" || replay1.RuntimeRebindWarning != "" {
		t.Fatalf("unexpected replay1 result: %+v", replay1)
	}

	var cooldownIdx, candIdx, ownerIdx string
	var eligible int
	for _, check := range []struct {
		fileName string
		wantIdx  string
	}{
		{file1, "old-idx-1"},
		{file2, "old-idx-2"},
	} {
		if err := db.QueryRow(`select auth_index from quota_cooldowns where auth_file_name = ?`, check.fileName).Scan(&cooldownIdx); err != nil || cooldownIdx != check.wantIdx {
			t.Fatalf("after replay1 %s quota_cooldowns = %q, err=%v; want %q", check.fileName, cooldownIdx, err, check.wantIdx)
		}
		if err := db.QueryRow(`select auth_index, auto_disable_eligible from account_action_candidates where auth_file_name = ?`, check.fileName).Scan(&candIdx, &eligible); err != nil || candIdx != check.wantIdx || eligible != 1 {
			t.Fatalf("after replay1 %s account_action_candidates = (%q, eligible=%d), err=%v; want (%q, 1)", check.fileName, candIdx, eligible, err, check.wantIdx)
		}
		if err := db.QueryRow(`select auth_index from codex_inspection_disable_ownership where file_name = ?`, check.fileName).Scan(&ownerIdx); err != nil || ownerIdx != check.wantIdx {
			t.Fatalf("after replay1 %s codex_inspection_disable_ownership = %q, err=%v; want %q", check.fileName, ownerIdx, err, check.wantIdx)
		}
	}

	var linkCount int
	if err := db.QueryRow(`select count(*) from upgrade_credential_lineage_links`).Scan(&linkCount); err != nil || linkCount != 2 {
		t.Fatalf("after replay1 lineage link count = %d, err=%v; want 2", linkCount, err)
	}
	var runStatus, afterFailVersionsJSON string
	var runRebound, runMerged, runSkipped int
	if err := db.QueryRow(`select status, rebound_count, merged_count, skipped_count, completed_lineage_versions_json from upgrade_credential_runtime_rebind_runs`).Scan(
		&runStatus, &runRebound, &runMerged, &runSkipped, &afterFailVersionsJSON); err != nil ||
		runStatus != "failed_nonblocking" || runRebound != 0 || runMerged != 0 || runSkipped != 3 || afterFailVersionsJSON != initialVersionsJSON {
		t.Fatalf("after replay1 run row = (%q, %d, %d, %d, %s), err=%v; want (failed_nonblocking, 0, 0, 3, %s)",
			runStatus, runRebound, runMerged, runSkipped, afterFailVersionsJSON, err, initialVersionsJSON)
	}

	noInvOpts := importOptions(fixture, runtime, destination.url(), boolPointer(true))
	failedRecordedReplay, err := ImportCPA(context.Background(), noInvOpts)
	if err != nil || !failedRecordedReplay.AlreadyComplete ||
		failedRecordedReplay.LineageStatus != "recorded" ||
		failedRecordedReplay.RuntimeRebindStatus != "failed_nonblocking" ||
		failedRecordedReplay.RuntimeReboundCount != 0 || failedRecordedReplay.RuntimeMergedCount != 0 || failedRecordedReplay.RuntimeSkippedCount != 3 {
		t.Fatalf("recorded replay after failed restricted replay = %+v, err=%v", failedRecordedReplay, err)
	}

	execTarget(t, dbPath, `drop trigger fail_rebind_second`)

	replay2, err := ImportCPA(context.Background(), opts)
	if err != nil || !replay2.AlreadyComplete {
		t.Fatalf("replay2 ImportCPA() = %+v, err=%v", replay2, err)
	}
	if replay2.LineageStatus != "reconciled" || replay2.LineageUnresolvedCount != 0 ||
		replay2.RuntimeRebindStatus != "rebound_with_skips" ||
		replay2.RuntimeReboundCount != 3 || replay2.RuntimeMergedCount != 0 || replay2.RuntimeSkippedCount != 3 {
		t.Fatalf("unexpected replay2 result: %+v", replay2)
	}

	if err := db.QueryRow(`select auth_index from quota_cooldowns where auth_file_name = ?`, file1).Scan(&cooldownIdx); err != nil || cooldownIdx != "old-idx-1" {
		t.Fatalf("file1 quota_cooldowns reopened on replay2: %q, err=%v", cooldownIdx, err)
	}
	if err := db.QueryRow(`select auth_index, auto_disable_eligible from account_action_candidates where auth_file_name = ?`, file1).Scan(&candIdx, &eligible); err != nil || candIdx != "old-idx-1" || eligible != 1 {
		t.Fatalf("file1 account_action_candidates reopened on replay2: (%q, eligible=%d), err=%v", candIdx, eligible, err)
	}
	if err := db.QueryRow(`select auth_index from codex_inspection_disable_ownership where file_name = ?`, file1).Scan(&ownerIdx); err != nil || ownerIdx != "old-idx-1" {
		t.Fatalf("file1 codex_inspection_disable_ownership reopened on replay2: %q, err=%v", ownerIdx, err)
	}
	if err := db.QueryRow(`select auth_index from quota_cooldowns where auth_file_name = ?`, file2).Scan(&cooldownIdx); err != nil || cooldownIdx != "new-idx-2" {
		t.Fatalf("file2 quota_cooldowns not rebound on replay2: %q, err=%v", cooldownIdx, err)
	}
	if err := db.QueryRow(`select auth_index, auto_disable_eligible from account_action_candidates where auth_file_name = ?`, file2).Scan(&candIdx, &eligible); err != nil || candIdx != "new-idx-2" || eligible != 0 {
		t.Fatalf("file2 account_action_candidates not rebound on replay2: (%q, eligible=%d), err=%v", candIdx, eligible, err)
	}
	if err := db.QueryRow(`select auth_index from codex_inspection_disable_ownership where file_name = ?`, file2).Scan(&ownerIdx); err != nil || ownerIdx != "new-idx-2" {
		t.Fatalf("file2 codex_inspection_disable_ownership not rebound on replay2: %q, err=%v", ownerIdx, err)
	}

	var reboundAudit, skippedAudit int
	if err := db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds where outcome = 'rebound'`).Scan(&reboundAudit); err != nil || reboundAudit != 3 {
		t.Fatalf("rebound audit count = %d, err=%v; want 3", reboundAudit, err)
	}
	if err := db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds where outcome = 'skipped_pending_delete_intent'`).Scan(&skippedAudit); err != nil || skippedAudit != 3 {
		t.Fatalf("skipped audit count = %d, err=%v; want 3", skippedAudit, err)
	}
	var finalVersionsJSON string
	if err := db.QueryRow(`select status, rebound_count, merged_count, skipped_count, completed_lineage_versions_json from upgrade_credential_runtime_rebind_runs`).Scan(
		&runStatus, &runRebound, &runMerged, &runSkipped, &finalVersionsJSON); err != nil ||
		runStatus != "rebound_with_skips" || runRebound != 3 || runMerged != 0 || runSkipped != 3 {
		t.Fatalf("after replay2 run row = (%q, %d, %d, %d), err=%v; want (rebound_with_skips, 3, 0, 3)",
			runStatus, runRebound, runMerged, runSkipped, err)
	}
	var finalVersions map[string]string
	if err := json.Unmarshal([]byte(finalVersionsJSON), &finalVersions); err != nil || len(finalVersions) != 2 {
		t.Fatalf("final completed_lineage_versions_json = %q, err=%v; want 2 version entries", finalVersionsJSON, err)
	}

	recordedReplay, err := ImportCPA(context.Background(), noInvOpts)
	if err != nil || !recordedReplay.AlreadyComplete ||
		recordedReplay.LineageStatus != "recorded" ||
		recordedReplay.RuntimeRebindStatus != "rebound_with_skips" ||
		recordedReplay.RuntimeReboundCount != 3 || recordedReplay.RuntimeMergedCount != 0 || recordedReplay.RuntimeSkippedCount != 3 {
		t.Fatalf("recorded replay after replay2 = %+v, err=%v", recordedReplay, err)
	}
}

func TestImportCPALineageFailureRecordingErrorSurfacesWarningNonBlocking(t *testing.T) {
	const fileName = "codex-container.json"
	fixture, destination, runtime, capRes, modTimeMS := setupLineageImportRebindFixture(t, "sk-cred-warning-secret")
	dbPath := TargetDatabasePath(fixture.targetRoot)
	seedRuntimeRebindTestRows(t, dbPath, fileName, "old-container-idx-001", "codex", "owner@example.com", "acc-1")
	execTarget(t, dbPath, `create trigger fail_runtime_rebind_audit before insert on upgrade_credential_runtime_rebinds begin select raise(abort, 'test rebind failure'); end`)
	execTarget(t, dbPath, `create trigger fail_runtime_rebind_run_insert before insert on upgrade_credential_runtime_rebind_runs begin select raise(abort, 'test run record failure'); end`)
	execTarget(t, dbPath, `create trigger fail_runtime_rebind_run_update before update on upgrade_credential_runtime_rebind_runs begin select raise(abort, 'test run update failure'); end`)
	fileSize := len(fixture.credentials[fileName])

	prevClient := testCPAImportAuthFilesClient
	testCPAImportAuthFilesClient = cpaauthfiles.New(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials" {
				return jsonHTTPResponse(http.StatusOK, map[string]any{
					"files": []map[string]any{{
						"id": fileName, "name": fileName, "auth_index": "new-host-idx-999",
						"provider": "codex", "source": "file", "path": "/runtime/auth/" + fileName,
						"size": fileSize, "modtime": modTimeMS,
						"account": "owner@example.com", "account_id": "acc-1", "runtime_only": false,
					}},
				}), nil
			}
			return http.DefaultTransport.RoundTrip(r)
		}),
	})
	t.Cleanup(func() { testCPAImportAuthFilesClient = prevClient })

	opts := importOptions(fixture, runtime, destination.url(), boolPointer(true))
	opts.SourceInventoryPath = capRes.OutputPath
	res, err := ImportCPA(context.Background(), opts)
	if err != nil {
		t.Fatalf("ImportCPA() error = %v", err)
	}
	hasCPAConfig := false
	for _, d := range res.DomainsDone {
		if d == "cpa_config" {
			hasCPAConfig = true
			break
		}
	}
	if !hasCPAConfig {
		t.Fatalf("expected cpa_config in DomainsDone, got %v", res.DomainsDone)
	}
	if res.LineageStatus != "reconciled" || res.LineageLinkedCount != 1 ||
		res.RuntimeRebindStatus != "failed_nonblocking" ||
		res.RuntimeRebindWarning != "runtime_rebind_failure_not_recorded" {
		t.Fatalf("unexpected warning result: %+v", res)
	}

	db, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var cooldownIndex, candIndex, ownerIndex string
	var eligible, auditCount, runCount int
	if err := db.QueryRow(`select auth_index from quota_cooldowns where status = 'active'`).Scan(&cooldownIndex); err != nil || cooldownIndex != "old-container-idx-001" {
		t.Fatalf("quota_cooldowns mutated on failed rebind: %q, err=%v", cooldownIndex, err)
	}
	if err := db.QueryRow(`select auth_index, auto_disable_eligible from account_action_candidates where status = 'pending'`).Scan(&candIndex, &eligible); err != nil || candIndex != "old-container-idx-001" || eligible != 1 {
		t.Fatalf("account_action_candidates mutated on failed rebind: (%q, eligible=%d), err=%v", candIndex, eligible, err)
	}
	if err := db.QueryRow(`select auth_index from codex_inspection_disable_ownership`).Scan(&ownerIndex); err != nil || ownerIndex != "old-container-idx-001" {
		t.Fatalf("codex_inspection_disable_ownership mutated on failed rebind: %q, err=%v", ownerIndex, err)
	}
	if err := db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds`).Scan(&auditCount); err != nil || auditCount != 0 {
		t.Fatalf("unexpected audit count = %d, err=%v; want 0", auditCount, err)
	}
	if err := db.QueryRow(`select count(*) from upgrade_credential_runtime_rebind_runs`).Scan(&runCount); err != nil || runCount != 0 {
		t.Fatalf("unexpected run count = %d, err=%v; want 0", runCount, err)
	}
}

func TestImportCPALineageFailedSameKeyEvidenceUpdateRetryDoesNotReopenSkippedLink(t *testing.T) {
	const (
		file1 = "codex-first.json"
		file2 = "codex-second.json"
	)
	fixture := newImportFixture(t, cleanSourceConfig, map[string]string{
		file1: `{"type":"codex","access_token":"sk-evidence-update-first-secret","account_id":"acc-1","email":"owner1@example.com"}`,
		file2: `{"type":"codex","access_token":"sk-evidence-update-second-secret","account_id":"acc-2","email":"owner2@example.com"}`,
	})
	destination := newFakeDestinationCPA(t, "")
	runtime := newFakeImportRuntime(model.RuntimeStateOffline)
	runtime.staged = destination
	modTime := time.UnixMilli(1760000399000)
	for _, name := range []string{file1, file2} {
		if err := os.Chtimes(filepath.Join(fixture.cpaDir, cpaAuthDirectoryName, name), modTime, modTime); err != nil {
			t.Fatal(err)
		}
	}
	legacySrv := startMockLegacy1xCPAServer(t, "old-1x-mgmt-key", []map[string]any{
		{
			"id": file1, "name": file1, "auth_index": "old-idx-1", "provider": "codex", "source": "file",
			"path": "/root/.cli-proxy-api/" + file1, "size": len(fixture.credentials[file1]),
			"modtime": modTime.Format(time.RFC3339Nano), "account": "owner1@example.com", "account_id": "acc-1", "runtime_only": false,
		},
		{
			"id": file2, "name": file2, "auth_index": "old-idx-2", "provider": "codex", "source": "file",
			"path": "/root/.cli-proxy-api/" + file2, "size": len(fixture.credentials[file2]),
			"modtime": modTime.Format(time.RFC3339Nano), "account": "owner2@example.com", "account_id": "acc-2", "runtime_only": false,
		},
	})
	seedCaptureAuthority(t, fixture.legacyRoot, legacySrv.URL)
	execTarget(t, TargetDatabasePath(fixture.targetRoot), "delete from settings where key in ('manager_config_v1', 'setup')")
	capRes, err := CaptureSourceCredentialInventory(context.Background(), CaptureSourceInventoryOptions{
		SourceURL:           legacySrv.URL,
		SourceManagementKey: "old-1x-mgmt-key",
		TargetRoot:          fixture.targetRoot,
		OutputPath:          filepath.Join(t.TempDir(), "pre-stop-two.json"),
		Now:                 func() time.Time { return time.UnixMilli(1760000400000) },
	})
	if err != nil {
		t.Fatalf("CaptureSourceCredentialInventory() error = %v", err)
	}

	dbPath := TargetDatabasePath(fixture.targetRoot)
	seedRuntimeRebindTestRows(t, dbPath, file1, "old-idx-1", "codex", "owner1@example.com", "acc-1")
	db, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, stmt := range []struct {
		query string
		args  []any
	}{
		{
			`insert into quota_cooldowns (auth_file_name, auth_index, account_snapshot, provider, reason_code, window_kind, evidence_json, recover_at_ms, owner, pre_disabled_state, status, disabled_at_ms, created_at_ms, updated_at_ms)
			 values (?, ?, ?, 'codex', 'quota_exhausted', 'primary', '', 1800000000000, 'codex_quota', 0, 'active', 1750000001000, 1750000001000, 1750000001000)`,
			[]any{file2, "old-idx-2", "owner2@example.com"},
		},
		{
			`insert into account_action_candidates (action_type, status, provider, auth_file_name, auth_index, account_snapshot, account_id_snapshot, reason_code, auto_disable_eligible, first_seen_at_ms, last_seen_at_ms, hit_count, created_at_ms, updated_at_ms)
			 values ('disable', 'pending', 'codex', ?, ?, ?, 'acc-2', 'auth_failed', 1, 1750000002000, 1750000003000, 2, 1750000002000, 1750000003000)`,
			[]any{file2, "old-idx-2", "owner2@example.com"},
		},
		{
			`insert into codex_inspection_disable_ownership (file_name, provider, auth_index, account_id, account_snapshot, disabled_at_ms, updated_at_ms)
			 values (?, 'codex', ?, 'acc-2', ?, 1750000004000, 1750000004000)`,
			[]any{file2, "old-idx-2", "owner2@example.com"},
		},
		{
			`insert into gateway_credential_identities (id, revision, lifecycle, created_at_ms, updated_at_ms)
			 values ('cred-test-2', 1, 'active', 1750000000123, 1750000000456)`,
			nil,
		},
		{
			`insert into gateway_credential_source_bindings (credential_id, runtime_identity, source_auth_id, auth_index, provider, physical_name, account_snapshot, account_id_snapshot, first_seen_at_ms, last_seen_at_ms)
			 values ('cred-test-2', 'rt-test-1', ?, ?, 'codex', ?, ?, 'acc-2', 1750000000123, 1750000000456)`,
			[]any{file2, "old-idx-2", file2, "owner2@example.com"},
		},
		{
			`insert into gateway_credential_delete_intents (id, runtime_identity, observed_runtime_generation, physical_name, owner_instance, created_at_ms, revoked_ownership_json)
			 values ('del-intent-first', 'rt-test-1', '1', ?, 'inst-1', 1750000005000, '[]')`,
			[]any{file1},
		},
		{
			`insert into gateway_credential_delete_intents (id, runtime_identity, observed_runtime_generation, physical_name, owner_instance, created_at_ms, revoked_ownership_json)
			 values ('del-intent-second', 'rt-test-1', '1', ?, 'inst-1', 1750000005001, '[]')`,
			[]any{file2},
		},
	} {
		if _, err := db.Exec(stmt.query, stmt.args...); err != nil {
			t.Fatalf("seed row (%s): %v", stmt.query, err)
		}
	}

	readLinkDigests := func() (map[string]string, map[string]string) {
		t.Helper()
		rows, err := db.Query(`select old_file_name, lineage_key, old_source_auth_id, new_source_auth_id,
			account_snapshot, account_id_snapshot, project_id_snapshot, provenance_kind,
			upgrade_operation_id, upgrade_attempt, destination_runtime_generation
			from upgrade_credential_lineage_links`)
		if err != nil {
			t.Fatalf("query lineage links: %v", err)
		}
		defer func() { _ = rows.Close() }()
		keysByFile := make(map[string]string)
		digestsByFile := make(map[string]string)
		for rows.Next() {
			var fileName, key, provenance string
			var link domain.LineageLink
			if err := rows.Scan(&fileName, &key, &link.OldSourceAuthID, &link.NewSourceAuthID,
				&link.AccountSnapshot, &link.AccountIDSnapshot, &link.ProjectIDSnapshot, &provenance,
				&link.UpgradeOperationID, &link.UpgradeAttempt, &link.DestinationRuntimeGeneration); err != nil {
				t.Fatalf("scan lineage link: %v", err)
			}
			link.ProvenanceKind = domain.ProvenanceKind(provenance)
			keysByFile[fileName] = key
			digestsByFile[fileName] = domain.RuntimeRebindLinkSemanticDigest(link)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("iterate lineage links: %v", err)
		}
		return keysByFile, digestsByFile
	}

	secondProjectID := ""
	prevClient := testCPAImportAuthFilesClient
	testCPAImportAuthFilesClient = cpaauthfiles.New(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials" {
				secondFile := map[string]any{
					"id": file2, "name": file2, "auth_index": "new-idx-2",
					"provider": "codex", "source": "file", "path": "/runtime/auth/" + file2,
					"size": len(fixture.credentials[file2]), "modtime": modTime.UnixMilli(),
					"account": "owner2@example.com", "account_id": "acc-2", "runtime_only": false,
				}
				if secondProjectID != "" {
					secondFile["project_id"] = secondProjectID
				}
				files := []map[string]any{
					{
						"id": file1, "name": file1, "auth_index": "new-idx-1",
						"provider": "codex", "source": "file", "path": "/runtime/auth/" + file1,
						"size": len(fixture.credentials[file1]), "modtime": modTime.UnixMilli(),
						"account": "owner1@example.com", "account_id": "acc-1", "runtime_only": false,
					},
					secondFile,
				}
				return jsonHTTPResponse(http.StatusOK, map[string]any{"files": files}), nil
			}
			return http.DefaultTransport.RoundTrip(r)
		}),
	})
	t.Cleanup(func() { testCPAImportAuthFilesClient = prevClient })

	opts := importOptions(fixture, runtime, destination.url(), boolPointer(true))
	opts.SourceInventoryPath = capRes.OutputPath
	res, err := ImportCPA(context.Background(), opts)
	if err != nil {
		t.Fatalf("ImportCPA() error = %v", err)
	}
	if res.LineageStatus != "reconciled" || res.LineageLinkedCount != 2 || res.LineageUnresolvedCount != 0 ||
		res.RuntimeRebindStatus != "skipped" ||
		res.RuntimeReboundCount != 0 || res.RuntimeMergedCount != 0 || res.RuntimeSkippedCount != 6 {
		t.Fatalf("unexpected initial import result: %+v", res)
	}

	initialKeys, initialDigests := readLinkDigests()
	keyA, keyB := initialKeys[file1], initialKeys[file2]
	dA1, dB1 := initialDigests[file1], initialDigests[file2]
	if keyA == "" || keyB == "" || dA1 == "" || dB1 == "" {
		t.Fatalf("missing initial keys/digests: keys=%v digests=%v", initialKeys, initialDigests)
	}
	var initialVersionsJSON string
	if err := db.QueryRow(`select completed_lineage_versions_json from upgrade_credential_runtime_rebind_runs`).Scan(&initialVersionsJSON); err != nil {
		t.Fatalf("read initial completed versions: %v", err)
	}
	var initialVersions map[string]string
	if err := json.Unmarshal([]byte(initialVersionsJSON), &initialVersions); err != nil ||
		len(initialVersions) != 2 || initialVersions[keyA] != dA1 || initialVersions[keyB] != dB1 {
		t.Fatalf("initial completed_lineage_versions_json = %q, err=%v; want {%s:%s, %s:%s}",
			initialVersionsJSON, err, keyA, dA1, keyB, dB1)
	}

	// Remove delete intents, update verified identity evidence on B (same lineage_key), and abort B's rebind.
	execTarget(t, dbPath, `delete from gateway_credential_delete_intents`)
	execTarget(t, dbPath, `create trigger fail_rebind_second before update on quota_cooldowns when new.auth_index = 'new-idx-2' begin select raise(abort, 'test second rebind failure'); end`)
	secondProjectID = "proj-2"

	replay1, err := ImportCPA(context.Background(), opts)
	if err != nil || !replay1.AlreadyComplete {
		t.Fatalf("replay1 ImportCPA() = %+v, err=%v", replay1, err)
	}
	if replay1.LineageStatus != "reconciled" || replay1.LineageUnresolvedCount != 0 ||
		replay1.RuntimeRebindStatus != "failed_nonblocking" || replay1.RuntimeRebindWarning != "" {
		t.Fatalf("unexpected replay1 result: %+v", replay1)
	}

	afterReplay1Keys, afterReplay1Digests := readLinkDigests()
	dB2 := afterReplay1Digests[file2]
	if afterReplay1Keys[file1] != keyA || afterReplay1Keys[file2] != keyB {
		t.Fatalf("replay1 changed lineage keys: got %v, want (%s, %s)", afterReplay1Keys, keyA, keyB)
	}
	if afterReplay1Digests[file1] != dA1 || dB2 == "" || dB2 == dB1 {
		t.Fatalf("replay1 digests = %v; want A=%s unchanged and B!=%s", afterReplay1Digests, dA1, dB1)
	}

	var cooldownIdx, candIdx, ownerIdx string
	var eligible int
	for _, check := range []struct {
		fileName string
		wantIdx  string
	}{
		{file1, "old-idx-1"},
		{file2, "old-idx-2"},
	} {
		if err := db.QueryRow(`select auth_index from quota_cooldowns where auth_file_name = ?`, check.fileName).Scan(&cooldownIdx); err != nil || cooldownIdx != check.wantIdx {
			t.Fatalf("after replay1 %s quota_cooldowns = %q, err=%v; want %q", check.fileName, cooldownIdx, err, check.wantIdx)
		}
		if err := db.QueryRow(`select auth_index, auto_disable_eligible from account_action_candidates where auth_file_name = ?`, check.fileName).Scan(&candIdx, &eligible); err != nil || candIdx != check.wantIdx || eligible != 1 {
			t.Fatalf("after replay1 %s account_action_candidates = (%q, eligible=%d), err=%v; want (%q, 1)", check.fileName, candIdx, eligible, err, check.wantIdx)
		}
		if err := db.QueryRow(`select auth_index from codex_inspection_disable_ownership where file_name = ?`, check.fileName).Scan(&ownerIdx); err != nil || ownerIdx != check.wantIdx {
			t.Fatalf("after replay1 %s codex_inspection_disable_ownership = %q, err=%v; want %q", check.fileName, ownerIdx, err, check.wantIdx)
		}
	}

	var runStatus, afterFailVersionsJSON string
	var runRebound, runMerged, runSkipped int
	if err := db.QueryRow(`select status, rebound_count, merged_count, skipped_count, completed_lineage_versions_json from upgrade_credential_runtime_rebind_runs`).Scan(
		&runStatus, &runRebound, &runMerged, &runSkipped, &afterFailVersionsJSON); err != nil ||
		runStatus != "failed_nonblocking" || runRebound != 0 || runMerged != 0 || runSkipped != 6 || afterFailVersionsJSON != initialVersionsJSON {
		t.Fatalf("after replay1 run row = (%q, %d, %d, %d, %s), err=%v; want (failed_nonblocking, 0, 0, 6, %s)",
			runStatus, runRebound, runMerged, runSkipped, afterFailVersionsJSON, err, initialVersionsJSON)
	}

	execTarget(t, dbPath, `drop trigger fail_rebind_second`)

	replay2, err := ImportCPA(context.Background(), opts)
	if err != nil || !replay2.AlreadyComplete {
		t.Fatalf("replay2 ImportCPA() = %+v, err=%v", replay2, err)
	}
	if replay2.LineageStatus != "reconciled" || replay2.LineageUnresolvedCount != 0 ||
		replay2.RuntimeRebindStatus != "rebound_with_skips" ||
		replay2.RuntimeReboundCount != 3 || replay2.RuntimeMergedCount != 0 || replay2.RuntimeSkippedCount != 3 {
		t.Fatalf("unexpected replay2 result: %+v", replay2)
	}

	if err := db.QueryRow(`select auth_index from quota_cooldowns where auth_file_name = ?`, file1).Scan(&cooldownIdx); err != nil || cooldownIdx != "old-idx-1" {
		t.Fatalf("file1 quota_cooldowns reopened on replay2: %q, err=%v", cooldownIdx, err)
	}
	if err := db.QueryRow(`select auth_index, auto_disable_eligible from account_action_candidates where auth_file_name = ?`, file1).Scan(&candIdx, &eligible); err != nil || candIdx != "old-idx-1" || eligible != 1 {
		t.Fatalf("file1 account_action_candidates reopened on replay2: (%q, eligible=%d), err=%v", candIdx, eligible, err)
	}
	if err := db.QueryRow(`select auth_index from codex_inspection_disable_ownership where file_name = ?`, file1).Scan(&ownerIdx); err != nil || ownerIdx != "old-idx-1" {
		t.Fatalf("file1 codex_inspection_disable_ownership reopened on replay2: %q, err=%v", ownerIdx, err)
	}
	if err := db.QueryRow(`select auth_index from quota_cooldowns where auth_file_name = ?`, file2).Scan(&cooldownIdx); err != nil || cooldownIdx != "new-idx-2" {
		t.Fatalf("file2 quota_cooldowns not rebound on replay2: %q, err=%v", cooldownIdx, err)
	}
	if err := db.QueryRow(`select auth_index, auto_disable_eligible from account_action_candidates where auth_file_name = ?`, file2).Scan(&candIdx, &eligible); err != nil || candIdx != "new-idx-2" || eligible != 0 {
		t.Fatalf("file2 account_action_candidates not rebound on replay2: (%q, eligible=%d), err=%v", candIdx, eligible, err)
	}
	if err := db.QueryRow(`select auth_index from codex_inspection_disable_ownership where file_name = ?`, file2).Scan(&ownerIdx); err != nil || ownerIdx != "new-idx-2" {
		t.Fatalf("file2 codex_inspection_disable_ownership not rebound on replay2: %q, err=%v", ownerIdx, err)
	}

	var reboundAudit, skippedAudit int
	if err := db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds where outcome = 'rebound'`).Scan(&reboundAudit); err != nil || reboundAudit != 3 {
		t.Fatalf("rebound audit count = %d, err=%v; want 3", reboundAudit, err)
	}
	if err := db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds where outcome = 'skipped_pending_delete_intent'`).Scan(&skippedAudit); err != nil || skippedAudit != 3 {
		t.Fatalf("skipped audit count = %d, err=%v; want 3", skippedAudit, err)
	}
	var finalVersionsJSON string
	var replay2UpdatedAtMS int64
	if err := db.QueryRow(`select status, rebound_count, merged_count, skipped_count, updated_at_ms, completed_lineage_versions_json from upgrade_credential_runtime_rebind_runs`).Scan(
		&runStatus, &runRebound, &runMerged, &runSkipped, &replay2UpdatedAtMS, &finalVersionsJSON); err != nil ||
		runStatus != "rebound_with_skips" || runRebound != 3 || runMerged != 0 || runSkipped != 3 {
		t.Fatalf("after replay2 run row = (%q, %d, %d, %d), err=%v; want (rebound_with_skips, 3, 0, 3)",
			runStatus, runRebound, runMerged, runSkipped, err)
	}
	var finalVersions map[string]string
	if err := json.Unmarshal([]byte(finalVersionsJSON), &finalVersions); err != nil ||
		len(finalVersions) != 2 || finalVersions[keyA] != dA1 || finalVersions[keyB] != dB2 {
		t.Fatalf("final completed_lineage_versions_json = %q, err=%v; want {%s:%s, %s:%s}",
			finalVersionsJSON, err, keyA, dA1, keyB, dB2)
	}

	// Replay #3 with no further change short-circuits with zero additional mutations.
	replay3, err := ImportCPA(context.Background(), opts)
	if err != nil || !replay3.AlreadyComplete ||
		replay3.LineageStatus != "reconciled" ||
		replay3.RuntimeRebindStatus != "rebound_with_skips" ||
		replay3.RuntimeReboundCount != 3 || replay3.RuntimeMergedCount != 0 || replay3.RuntimeSkippedCount != 3 {
		t.Fatalf("replay3 ImportCPA() = %+v, err=%v", replay3, err)
	}
	var replay3UpdatedAtMS int64
	var replay3VersionsJSON string
	if err := db.QueryRow(`select updated_at_ms, completed_lineage_versions_json from upgrade_credential_runtime_rebind_runs`).Scan(
		&replay3UpdatedAtMS, &replay3VersionsJSON); err != nil || replay3UpdatedAtMS != replay2UpdatedAtMS || replay3VersionsJSON != finalVersionsJSON {
		t.Fatalf("replay3 mutated run row: updated_at_ms=%d (want %d), versions=%q (want %q), err=%v",
			replay3UpdatedAtMS, replay2UpdatedAtMS, replay3VersionsJSON, finalVersionsJSON, err)
	}
	if err := db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds where outcome = 'rebound'`).Scan(&reboundAudit); err != nil || reboundAudit != 3 {
		t.Fatalf("replay3 rebound audit count = %d, err=%v; want 3", reboundAudit, err)
	}
	if err := db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds where outcome = 'skipped_pending_delete_intent'`).Scan(&skippedAudit); err != nil || skippedAudit != 3 {
		t.Fatalf("replay3 skipped audit count = %d, err=%v; want 3", skippedAudit, err)
	}
}

func TestImportCPALineageMigratedPreCheckpointRunDoesNotReopenSkippedLink(t *testing.T) {
	const fileName = "codex-container.json"
	fixture, destination, runtime, capRes, modTimeMS := setupLineageImportRebindFixture(t, "sk-cred-legacy-checkpoint-secret")
	dbPath := TargetDatabasePath(fixture.targetRoot)
	seedRuntimeRebindTestRows(t, dbPath, fileName, "old-container-idx-001", "codex", "owner@example.com", "acc-1")
	execTarget(t, dbPath, `insert into gateway_credential_delete_intents (id, runtime_identity, observed_runtime_generation, physical_name, owner_instance, created_at_ms, revoked_ownership_json) values ('del-intent-1', 'rt-test-1', '1', 'codex-container.json', 'inst-1', 1750000005000, '[]')`)
	fileSize := len(fixture.credentials[fileName])

	prevClient := testCPAImportAuthFilesClient
	testCPAImportAuthFilesClient = cpaauthfiles.New(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials" {
				return jsonHTTPResponse(http.StatusOK, map[string]any{
					"files": []map[string]any{{
						"id": fileName, "name": fileName, "auth_index": "new-host-idx-999",
						"provider": "codex", "source": "file", "path": "/runtime/auth/" + fileName,
						"size": fileSize, "modtime": modTimeMS,
						"account": "owner@example.com", "account_id": "acc-1", "runtime_only": false,
					}},
				}), nil
			}
			return http.DefaultTransport.RoundTrip(r)
		}),
	})
	t.Cleanup(func() { testCPAImportAuthFilesClient = prevClient })

	opts := importOptions(fixture, runtime, destination.url(), boolPointer(true))
	opts.SourceInventoryPath = capRes.OutputPath
	res, err := ImportCPA(context.Background(), opts)
	if err != nil {
		t.Fatalf("ImportCPA() error = %v", err)
	}
	if res.LineageStatus != "reconciled" || res.RuntimeRebindStatus != "skipped" ||
		res.RuntimeReboundCount != 0 || res.RuntimeMergedCount != 0 || res.RuntimeSkippedCount != 3 {
		t.Fatalf("unexpected initial skipped result: %+v", res)
	}

	// Simulate a pre-checkpoint database migration leaving completed_lineage_versions_json empty.
	execTarget(t, dbPath, `alter table upgrade_credential_runtime_rebind_runs drop column completed_lineage_versions_json`)
	db, err := managersqlite.OpenUpgradeOperations(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := managersqlite.MigrateUpgradeOperations(db); err != nil {
		t.Fatalf("MigrateUpgradeOperations() error = %v", err)
	}

	var keyA, dA1, provenance string
	var linkA domain.LineageLink
	if err := db.QueryRow(`select lineage_key, old_source_auth_id, new_source_auth_id,
		account_snapshot, account_id_snapshot, project_id_snapshot, provenance_kind,
		upgrade_operation_id, upgrade_attempt, destination_runtime_generation
		from upgrade_credential_lineage_links`).Scan(
		&keyA, &linkA.OldSourceAuthID, &linkA.NewSourceAuthID,
		&linkA.AccountSnapshot, &linkA.AccountIDSnapshot, &linkA.ProjectIDSnapshot, &provenance,
		&linkA.UpgradeOperationID, &linkA.UpgradeAttempt, &linkA.DestinationRuntimeGeneration); err != nil {
		t.Fatalf("read initial lineage link: %v", err)
	}
	linkA.ProvenanceKind = domain.ProvenanceKind(provenance)
	dA1 = domain.RuntimeRebindLinkSemanticDigest(linkA)

	var runStatus, versionsJSON string
	var runRebound, runMerged, runSkipped int
	var preReplayUpdatedAtMS, postReplayUpdatedAtMS int64
	if err := db.QueryRow(`select status, rebound_count, merged_count, skipped_count, updated_at_ms, completed_lineage_versions_json from upgrade_credential_runtime_rebind_runs`).Scan(
		&runStatus, &runRebound, &runMerged, &runSkipped, &preReplayUpdatedAtMS, &versionsJSON); err != nil ||
		runStatus != "skipped" || runRebound != 0 || runMerged != 0 || runSkipped != 3 || versionsJSON != "" {
		t.Fatalf("migrated run row = (%q, %d, %d, %d, %q), err=%v; want (skipped, 0, 0, 3, \"\")",
			runStatus, runRebound, runMerged, runSkipped, versionsJSON, err)
	}

	execTarget(t, dbPath, `delete from gateway_credential_delete_intents`)
	replay, err := ImportCPA(context.Background(), opts)
	if err != nil || !replay.AlreadyComplete ||
		replay.LineageStatus != "reconciled" || replay.RuntimeRebindStatus != "skipped" ||
		replay.RuntimeReboundCount != 0 || replay.RuntimeMergedCount != 0 || replay.RuntimeSkippedCount != 3 {
		t.Fatalf("migrated pre-checkpoint replay = %+v, err=%v", replay, err)
	}

	var cooldownIdx, candIdx, ownerIdx string
	var eligible, auditCount int
	if err := db.QueryRow(`select auth_index from quota_cooldowns where status = 'active'`).Scan(&cooldownIdx); err != nil || cooldownIdx != "old-container-idx-001" {
		t.Fatalf("quota_cooldowns reopened after pre-checkpoint migration: %q, err=%v", cooldownIdx, err)
	}
	if err := db.QueryRow(`select auth_index, auto_disable_eligible from account_action_candidates where status = 'pending'`).Scan(&candIdx, &eligible); err != nil || candIdx != "old-container-idx-001" || eligible != 1 {
		t.Fatalf("account_action_candidates reopened after pre-checkpoint migration: (%q, eligible=%d), err=%v", candIdx, eligible, err)
	}
	if err := db.QueryRow(`select auth_index from codex_inspection_disable_ownership`).Scan(&ownerIdx); err != nil || ownerIdx != "old-container-idx-001" {
		t.Fatalf("codex_inspection_disable_ownership reopened after pre-checkpoint migration: %q, err=%v", ownerIdx, err)
	}
	if err := db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds`).Scan(&auditCount); err != nil || auditCount != 3 {
		t.Fatalf("audit row count = %d, err=%v; want 3", auditCount, err)
	}
	if err := db.QueryRow(`select status, rebound_count, merged_count, skipped_count, updated_at_ms, completed_lineage_versions_json from upgrade_credential_runtime_rebind_runs`).Scan(
		&runStatus, &runRebound, &runMerged, &runSkipped, &postReplayUpdatedAtMS, &versionsJSON); err != nil ||
		runStatus != "skipped" || runRebound != 0 || runMerged != 0 || runSkipped != 3 || postReplayUpdatedAtMS != preReplayUpdatedAtMS {
		t.Fatalf("post-replay run row = (%q, %d, %d, %d, updated_at_ms=%d), err=%v; want (skipped, 0, 0, 3, updated_at_ms=%d)",
			runStatus, runRebound, runMerged, runSkipped, postReplayUpdatedAtMS, err, preReplayUpdatedAtMS)
	}
	var materialized map[string]string
	if err := json.Unmarshal([]byte(versionsJSON), &materialized); err != nil ||
		len(materialized) != 1 || materialized[keyA] != dA1 {
		t.Fatalf("post-replay completed_lineage_versions_json = %q, err=%v; want {%s:%s}",
			versionsJSON, err, keyA, dA1)
	}
}

func TestImportCPALineageMigratedPreCheckpointTwoLinkChangedReplaySuccessAndFailure(t *testing.T) {
	const (
		file1 = "codex-first.json"
		file2 = "codex-second.json"
	)
	type migratedTwoLinkFixture struct {
		dbPath          string
		db              *sql.DB
		opts            CPAImportOptions
		keyA            string
		keyB            string
		dA1             string
		dB1             string
		setSecondProjID func(string)
		readLinkDigests func() (map[string]string, map[string]string)
	}
	setup := func(t *testing.T) migratedTwoLinkFixture {
		t.Helper()
		fixture := newImportFixture(t, cleanSourceConfig, map[string]string{
			file1: `{"type":"codex","access_token":"sk-migrated-two-first-secret","account_id":"acc-1","email":"owner1@example.com"}`,
			file2: `{"type":"codex","access_token":"sk-migrated-two-second-secret","account_id":"acc-2","email":"owner2@example.com"}`,
		})
		destination := newFakeDestinationCPA(t, "")
		runtime := newFakeImportRuntime(model.RuntimeStateOffline)
		runtime.staged = destination
		modTime := time.UnixMilli(1760000399000)
		for _, name := range []string{file1, file2} {
			if err := os.Chtimes(filepath.Join(fixture.cpaDir, cpaAuthDirectoryName, name), modTime, modTime); err != nil {
				t.Fatal(err)
			}
		}
		legacySrv := startMockLegacy1xCPAServer(t, "old-1x-mgmt-key", []map[string]any{
			{
				"id": file1, "name": file1, "auth_index": "old-idx-1", "provider": "codex", "source": "file",
				"path": "/root/.cli-proxy-api/" + file1, "size": len(fixture.credentials[file1]),
				"modtime": modTime.Format(time.RFC3339Nano), "account": "owner1@example.com", "account_id": "acc-1", "runtime_only": false,
			},
			{
				"id": file2, "name": file2, "auth_index": "old-idx-2", "provider": "codex", "source": "file",
				"path": "/root/.cli-proxy-api/" + file2, "size": len(fixture.credentials[file2]),
				"modtime": modTime.Format(time.RFC3339Nano), "account": "owner2@example.com", "account_id": "acc-2", "runtime_only": false,
			},
		})
		seedCaptureAuthority(t, fixture.legacyRoot, legacySrv.URL)
		execTarget(t, TargetDatabasePath(fixture.targetRoot), "delete from settings where key in ('manager_config_v1', 'setup')")
		capRes, err := CaptureSourceCredentialInventory(context.Background(), CaptureSourceInventoryOptions{
			SourceURL:           legacySrv.URL,
			SourceManagementKey: "old-1x-mgmt-key",
			TargetRoot:          fixture.targetRoot,
			OutputPath:          filepath.Join(t.TempDir(), "pre-stop-migrated-two.json"),
			Now:                 func() time.Time { return time.UnixMilli(1760000400000) },
		})
		if err != nil {
			t.Fatalf("CaptureSourceCredentialInventory() error = %v", err)
		}

		dbPath := TargetDatabasePath(fixture.targetRoot)
		seedRuntimeRebindTestRows(t, dbPath, file1, "old-idx-1", "codex", "owner1@example.com", "acc-1")
		db, err := managersqlite.OpenUpgradeOperations(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		for _, stmt := range []struct {
			query string
			args  []any
		}{
			{
				`insert into quota_cooldowns (auth_file_name, auth_index, account_snapshot, provider, reason_code, window_kind, evidence_json, recover_at_ms, owner, pre_disabled_state, status, disabled_at_ms, created_at_ms, updated_at_ms)
				 values (?, ?, ?, 'codex', 'quota_exhausted', 'primary', '', 1800000000000, 'codex_quota', 0, 'active', 1750000001000, 1750000001000, 1750000001000)`,
				[]any{file2, "old-idx-2", "owner2@example.com"},
			},
			{
				`insert into account_action_candidates (action_type, status, provider, auth_file_name, auth_index, account_snapshot, account_id_snapshot, reason_code, auto_disable_eligible, first_seen_at_ms, last_seen_at_ms, hit_count, created_at_ms, updated_at_ms)
				 values ('disable', 'pending', 'codex', ?, ?, ?, 'acc-2', 'auth_failed', 1, 1750000002000, 1750000003000, 2, 1750000002000, 1750000003000)`,
				[]any{file2, "old-idx-2", "owner2@example.com"},
			},
			{
				`insert into codex_inspection_disable_ownership (file_name, provider, auth_index, account_id, account_snapshot, disabled_at_ms, updated_at_ms)
				 values (?, 'codex', ?, 'acc-2', ?, 1750000004000, 1750000004000)`,
				[]any{file2, "old-idx-2", "owner2@example.com"},
			},
			{
				`insert into gateway_credential_identities (id, revision, lifecycle, created_at_ms, updated_at_ms)
				 values ('cred-test-2', 1, 'active', 1750000000123, 1750000000456)`,
				nil,
			},
			{
				`insert into gateway_credential_source_bindings (credential_id, runtime_identity, source_auth_id, auth_index, provider, physical_name, account_snapshot, account_id_snapshot, first_seen_at_ms, last_seen_at_ms)
				 values ('cred-test-2', 'rt-test-1', ?, ?, 'codex', ?, ?, 'acc-2', 1750000000123, 1750000000456)`,
				[]any{file2, "old-idx-2", file2, "owner2@example.com"},
			},
			{
				`insert into gateway_credential_delete_intents (id, runtime_identity, observed_runtime_generation, physical_name, owner_instance, created_at_ms, revoked_ownership_json)
				 values ('del-intent-first', 'rt-test-1', '1', ?, 'inst-1', 1750000005000, '[]')`,
				[]any{file1},
			},
			{
				`insert into gateway_credential_delete_intents (id, runtime_identity, observed_runtime_generation, physical_name, owner_instance, created_at_ms, revoked_ownership_json)
				 values ('del-intent-second', 'rt-test-1', '1', ?, 'inst-1', 1750000005001, '[]')`,
				[]any{file2},
			},
		} {
			if _, err := db.Exec(stmt.query, stmt.args...); err != nil {
				t.Fatalf("seed row (%s): %v", stmt.query, err)
			}
		}

		readLinkDigests := func() (map[string]string, map[string]string) {
			t.Helper()
			rows, err := db.Query(`select old_file_name, lineage_key, old_source_auth_id, new_source_auth_id,
				account_snapshot, account_id_snapshot, project_id_snapshot, provenance_kind,
				upgrade_operation_id, upgrade_attempt, destination_runtime_generation
				from upgrade_credential_lineage_links`)
			if err != nil {
				t.Fatalf("query lineage links: %v", err)
			}
			defer func() { _ = rows.Close() }()
			keysByFile := make(map[string]string)
			digestsByFile := make(map[string]string)
			for rows.Next() {
				var fileName, key, provenance string
				var link domain.LineageLink
				if err := rows.Scan(&fileName, &key, &link.OldSourceAuthID, &link.NewSourceAuthID,
					&link.AccountSnapshot, &link.AccountIDSnapshot, &link.ProjectIDSnapshot, &provenance,
					&link.UpgradeOperationID, &link.UpgradeAttempt, &link.DestinationRuntimeGeneration); err != nil {
					t.Fatalf("scan lineage link: %v", err)
				}
				link.ProvenanceKind = domain.ProvenanceKind(provenance)
				keysByFile[fileName] = key
				digestsByFile[fileName] = domain.RuntimeRebindLinkSemanticDigest(link)
			}
			if err := rows.Err(); err != nil {
				t.Fatalf("iterate lineage links: %v", err)
			}
			return keysByFile, digestsByFile
		}

		secondProjectID := ""
		prevClient := testCPAImportAuthFilesClient
		testCPAImportAuthFilesClient = cpaauthfiles.New(&http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials" {
					secondFile := map[string]any{
						"id": file2, "name": file2, "auth_index": "new-idx-2",
						"provider": "codex", "source": "file", "path": "/runtime/auth/" + file2,
						"size": len(fixture.credentials[file2]), "modtime": modTime.UnixMilli(),
						"account": "owner2@example.com", "account_id": "acc-2", "runtime_only": false,
					}
					if secondProjectID != "" {
						secondFile["project_id"] = secondProjectID
					}
					files := []map[string]any{
						{
							"id": file1, "name": file1, "auth_index": "new-idx-1",
							"provider": "codex", "source": "file", "path": "/runtime/auth/" + file1,
							"size": len(fixture.credentials[file1]), "modtime": modTime.UnixMilli(),
							"account": "owner1@example.com", "account_id": "acc-1", "runtime_only": false,
						},
						secondFile,
					}
					return jsonHTTPResponse(http.StatusOK, map[string]any{"files": files}), nil
				}
				return http.DefaultTransport.RoundTrip(r)
			}),
		})
		t.Cleanup(func() { testCPAImportAuthFilesClient = prevClient })

		opts := importOptions(fixture, runtime, destination.url(), boolPointer(true))
		opts.SourceInventoryPath = capRes.OutputPath
		res, err := ImportCPA(context.Background(), opts)
		if err != nil {
			t.Fatalf("ImportCPA() error = %v", err)
		}
		if res.LineageStatus != "reconciled" || res.LineageLinkedCount != 2 || res.LineageUnresolvedCount != 0 ||
			res.RuntimeRebindStatus != "skipped" ||
			res.RuntimeReboundCount != 0 || res.RuntimeMergedCount != 0 || res.RuntimeSkippedCount != 6 {
			t.Fatalf("unexpected initial import result: %+v", res)
		}

		initialKeys, initialDigests := readLinkDigests()
		keyA, keyB := initialKeys[file1], initialKeys[file2]
		dA1, dB1 := initialDigests[file1], initialDigests[file2]
		if keyA == "" || keyB == "" || dA1 == "" || dB1 == "" {
			t.Fatalf("missing initial keys/digests: keys=%v digests=%v", initialKeys, initialDigests)
		}

		// Simulate a pre-checkpoint database migration leaving completed_lineage_versions_json empty.
		execTarget(t, dbPath, `alter table upgrade_credential_runtime_rebind_runs drop column completed_lineage_versions_json`)
		if err := managersqlite.MigrateUpgradeOperations(db); err != nil {
			t.Fatalf("MigrateUpgradeOperations() error = %v", err)
		}
		var runStatus, versionsJSON string
		var runRebound, runMerged, runSkipped int
		if err := db.QueryRow(`select status, rebound_count, merged_count, skipped_count, completed_lineage_versions_json from upgrade_credential_runtime_rebind_runs`).Scan(
			&runStatus, &runRebound, &runMerged, &runSkipped, &versionsJSON); err != nil ||
			runStatus != "skipped" || runRebound != 0 || runMerged != 0 || runSkipped != 6 || versionsJSON != "" {
			t.Fatalf("migrated run row = (%q, %d, %d, %d, %q), err=%v; want (skipped, 0, 0, 6, \"\")",
				runStatus, runRebound, runMerged, runSkipped, versionsJSON, err)
		}

		execTarget(t, dbPath, `delete from gateway_credential_delete_intents`)
		return migratedTwoLinkFixture{
			dbPath: dbPath,
			db:     db,
			opts:   opts,
			keyA:   keyA,
			keyB:   keyB,
			dA1:    dA1,
			dB1:    dB1,
			setSecondProjID: func(v string) {
				secondProjectID = v
			},
			readLinkDigests: readLinkDigests,
		}
	}

	assertFileState := func(t *testing.T, db *sql.DB, fileName, wantIdx string, wantEligible int, label string) {
		t.Helper()
		var cooldownIdx, candIdx, ownerIdx string
		var eligible int
		if err := db.QueryRow(`select auth_index from quota_cooldowns where auth_file_name = ?`, fileName).Scan(&cooldownIdx); err != nil || cooldownIdx != wantIdx {
			t.Fatalf("%s %s quota_cooldowns = %q, err=%v; want %q", label, fileName, cooldownIdx, err, wantIdx)
		}
		if err := db.QueryRow(`select auth_index, auto_disable_eligible from account_action_candidates where auth_file_name = ?`, fileName).Scan(&candIdx, &eligible); err != nil || candIdx != wantIdx || eligible != wantEligible {
			t.Fatalf("%s %s account_action_candidates = (%q, eligible=%d), err=%v; want (%q, %d)", label, fileName, candIdx, eligible, err, wantIdx, wantEligible)
		}
		if err := db.QueryRow(`select auth_index from codex_inspection_disable_ownership where file_name = ?`, fileName).Scan(&ownerIdx); err != nil || ownerIdx != wantIdx {
			t.Fatalf("%s %s codex_inspection_disable_ownership = %q, err=%v; want %q", label, fileName, ownerIdx, err, wantIdx)
		}
	}

	t.Run("success", func(t *testing.T) {
		fx := setup(t)
		fx.setSecondProjID("proj-2")

		replay1, err := ImportCPA(context.Background(), fx.opts)
		if err != nil || !replay1.AlreadyComplete {
			t.Fatalf("replay1 ImportCPA() = %+v, err=%v", replay1, err)
		}
		if replay1.LineageStatus != "reconciled" || replay1.LineageUnresolvedCount != 0 ||
			replay1.RuntimeRebindStatus != "rebound_with_skips" ||
			replay1.RuntimeReboundCount != 3 || replay1.RuntimeMergedCount != 0 || replay1.RuntimeSkippedCount != 3 {
			t.Fatalf("unexpected replay1 result: %+v", replay1)
		}

		afterKeys, afterDigests := fx.readLinkDigests()
		dB2 := afterDigests[file2]
		if afterKeys[file1] != fx.keyA || afterKeys[file2] != fx.keyB {
			t.Fatalf("replay1 changed lineage keys: got %v, want (%s, %s)", afterKeys, fx.keyA, fx.keyB)
		}
		if afterDigests[file1] != fx.dA1 || dB2 == "" || dB2 == fx.dB1 {
			t.Fatalf("replay1 digests = %v; want A=%s unchanged and B!=%s", afterDigests, fx.dA1, fx.dB1)
		}

		assertFileState(t, fx.db, file1, "old-idx-1", 1, "after replay1")
		assertFileState(t, fx.db, file2, "new-idx-2", 0, "after replay1")

		var runStatus, versionsJSON string
		var runRebound, runMerged, runSkipped int
		var replay1UpdatedAtMS int64
		if err := fx.db.QueryRow(`select status, rebound_count, merged_count, skipped_count, updated_at_ms, completed_lineage_versions_json from upgrade_credential_runtime_rebind_runs`).Scan(
			&runStatus, &runRebound, &runMerged, &runSkipped, &replay1UpdatedAtMS, &versionsJSON); err != nil ||
			runStatus != "rebound_with_skips" || runRebound != 3 || runMerged != 0 || runSkipped != 3 {
			t.Fatalf("after replay1 run row = (%q, %d, %d, %d), err=%v; want (rebound_with_skips, 3, 0, 3)",
				runStatus, runRebound, runMerged, runSkipped, err)
		}
		var versions map[string]string
		if err := json.Unmarshal([]byte(versionsJSON), &versions); err != nil ||
			len(versions) != 2 || versions[fx.keyA] != fx.dA1 || versions[fx.keyB] != dB2 {
			t.Fatalf("after replay1 completed_lineage_versions_json = %q, err=%v; want {%s:%s, %s:%s}",
				versionsJSON, err, fx.keyA, fx.dA1, fx.keyB, dB2)
		}
		var reboundAudit, skippedAudit int
		if err := fx.db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds where outcome = 'rebound'`).Scan(&reboundAudit); err != nil || reboundAudit != 3 {
			t.Fatalf("replay1 rebound audit count = %d, err=%v; want 3", reboundAudit, err)
		}
		if err := fx.db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds where outcome = 'skipped_pending_delete_intent'`).Scan(&skippedAudit); err != nil || skippedAudit != 3 {
			t.Fatalf("replay1 skipped audit count = %d, err=%v; want 3", skippedAudit, err)
		}

		replay2, err := ImportCPA(context.Background(), fx.opts)
		if err != nil || !replay2.AlreadyComplete ||
			replay2.LineageStatus != "reconciled" ||
			replay2.RuntimeRebindStatus != "rebound_with_skips" ||
			replay2.RuntimeReboundCount != 3 || replay2.RuntimeMergedCount != 0 || replay2.RuntimeSkippedCount != 3 {
			t.Fatalf("replay2 ImportCPA() = %+v, err=%v", replay2, err)
		}
		assertFileState(t, fx.db, file1, "old-idx-1", 1, "after replay2")
		assertFileState(t, fx.db, file2, "new-idx-2", 0, "after replay2")

		var replay2UpdatedAtMS int64
		var replay2VersionsJSON string
		if err := fx.db.QueryRow(`select updated_at_ms, completed_lineage_versions_json from upgrade_credential_runtime_rebind_runs`).Scan(
			&replay2UpdatedAtMS, &replay2VersionsJSON); err != nil || replay2UpdatedAtMS != replay1UpdatedAtMS || replay2VersionsJSON != versionsJSON {
			t.Fatalf("replay2 mutated run row: updated_at_ms=%d (want %d), versions=%q (want %q), err=%v",
				replay2UpdatedAtMS, replay1UpdatedAtMS, replay2VersionsJSON, versionsJSON, err)
		}
		if err := fx.db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds`).Scan(&reboundAudit); err != nil || reboundAudit != 6 {
			t.Fatalf("replay2 total audit count = %d, err=%v; want 6", reboundAudit, err)
		}
	})

	t.Run("failure", func(t *testing.T) {
		fx := setup(t)
		execTarget(t, fx.dbPath, `create trigger fail_rebind_second before update on quota_cooldowns when new.auth_index = 'new-idx-2' begin select raise(abort, 'test second rebind failure'); end`)
		fx.setSecondProjID("proj-2")

		replay1, err := ImportCPA(context.Background(), fx.opts)
		if err != nil || !replay1.AlreadyComplete {
			t.Fatalf("replay1 ImportCPA() = %+v, err=%v", replay1, err)
		}
		if replay1.LineageStatus != "reconciled" || replay1.LineageUnresolvedCount != 0 ||
			replay1.RuntimeRebindStatus != "failed_nonblocking" || replay1.RuntimeRebindWarning != "" {
			t.Fatalf("unexpected replay1 result: %+v", replay1)
		}

		afterReplay1Keys, afterReplay1Digests := fx.readLinkDigests()
		dB2 := afterReplay1Digests[file2]
		if afterReplay1Keys[file1] != fx.keyA || afterReplay1Keys[file2] != fx.keyB {
			t.Fatalf("replay1 changed lineage keys: got %v, want (%s, %s)", afterReplay1Keys, fx.keyA, fx.keyB)
		}
		if afterReplay1Digests[file1] != fx.dA1 || dB2 == "" || dB2 == fx.dB1 {
			t.Fatalf("replay1 digests = %v; want A=%s unchanged and B!=%s", afterReplay1Digests, fx.dA1, fx.dB1)
		}

		assertFileState(t, fx.db, file1, "old-idx-1", 1, "after replay1")
		assertFileState(t, fx.db, file2, "old-idx-2", 1, "after replay1")

		var runStatus, versionsJSON string
		var runRebound, runMerged, runSkipped int
		if err := fx.db.QueryRow(`select status, rebound_count, merged_count, skipped_count, completed_lineage_versions_json from upgrade_credential_runtime_rebind_runs`).Scan(
			&runStatus, &runRebound, &runMerged, &runSkipped, &versionsJSON); err != nil ||
			runStatus != "failed_nonblocking" || runRebound != 0 || runMerged != 0 || runSkipped != 6 {
			t.Fatalf("after replay1 run row = (%q, %d, %d, %d, %q), err=%v; want (failed_nonblocking, 0, 0, 6)",
				runStatus, runRebound, runMerged, runSkipped, versionsJSON, err)
		}
		var versions map[string]string
		if err := json.Unmarshal([]byte(versionsJSON), &versions); err != nil ||
			len(versions) != 2 || versions[fx.keyA] != fx.dA1 || versions[fx.keyB] != fx.dB1 {
			t.Fatalf("after replay1 completed_lineage_versions_json = %q, err=%v; want {%s:%s, %s:%s}",
				versionsJSON, err, fx.keyA, fx.dA1, fx.keyB, fx.dB1)
		}
		var totalAudit int
		if err := fx.db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds`).Scan(&totalAudit); err != nil || totalAudit != 6 {
			t.Fatalf("after replay1 total audit count = %d, err=%v; want 6", totalAudit, err)
		}

		execTarget(t, fx.dbPath, `drop trigger fail_rebind_second`)

		replay2, err := ImportCPA(context.Background(), fx.opts)
		if err != nil || !replay2.AlreadyComplete {
			t.Fatalf("replay2 ImportCPA() = %+v, err=%v", replay2, err)
		}
		if replay2.LineageStatus != "reconciled" || replay2.LineageUnresolvedCount != 0 ||
			replay2.RuntimeRebindStatus != "rebound_with_skips" ||
			replay2.RuntimeReboundCount != 3 || replay2.RuntimeMergedCount != 0 || replay2.RuntimeSkippedCount != 3 {
			t.Fatalf("unexpected replay2 result: %+v", replay2)
		}

		assertFileState(t, fx.db, file1, "old-idx-1", 1, "after replay2")
		assertFileState(t, fx.db, file2, "new-idx-2", 0, "after replay2")

		if err := fx.db.QueryRow(`select status, rebound_count, merged_count, skipped_count, completed_lineage_versions_json from upgrade_credential_runtime_rebind_runs`).Scan(
			&runStatus, &runRebound, &runMerged, &runSkipped, &versionsJSON); err != nil ||
			runStatus != "rebound_with_skips" || runRebound != 3 || runMerged != 0 || runSkipped != 3 {
			t.Fatalf("after replay2 run row = (%q, %d, %d, %d), err=%v; want (rebound_with_skips, 3, 0, 3)",
				runStatus, runRebound, runMerged, runSkipped, err)
		}
		versions = nil
		if err := json.Unmarshal([]byte(versionsJSON), &versions); err != nil ||
			len(versions) != 2 || versions[fx.keyA] != fx.dA1 || versions[fx.keyB] != dB2 {
			t.Fatalf("after replay2 completed_lineage_versions_json = %q, err=%v; want {%s:%s, %s:%s}",
				versionsJSON, err, fx.keyA, fx.dA1, fx.keyB, dB2)
		}
		var reboundAudit, skippedAudit int
		if err := fx.db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds where outcome = 'rebound'`).Scan(&reboundAudit); err != nil || reboundAudit != 3 {
			t.Fatalf("replay2 rebound audit count = %d, err=%v; want 3", reboundAudit, err)
		}
		if err := fx.db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds where outcome = 'skipped_pending_delete_intent'`).Scan(&skippedAudit); err != nil || skippedAudit != 3 {
			t.Fatalf("replay2 skipped audit count = %d, err=%v; want 3", skippedAudit, err)
		}
	})

	t.Run("materialization_failure", func(t *testing.T) {
		fx := setup(t)
		execTarget(t, fx.dbPath, `create trigger fail_legacy_materialize before update on upgrade_credential_runtime_rebind_runs begin select raise(abort, 'test legacy materialization failure'); end`)
		fx.setSecondProjID("proj-2")

		replay1, err := ImportCPA(context.Background(), fx.opts)
		if err != nil || !replay1.AlreadyComplete {
			t.Fatalf("replay1 ImportCPA() = %+v, err=%v", replay1, err)
		}
		if replay1.LineageStatus != "failed_nonblocking" || replay1.RuntimeRebindStatus != "failed_nonblocking" {
			t.Fatalf("unexpected replay1 result: %+v", replay1)
		}

		// Reconciliation must not have mutated lineage links while the legacy checkpoint remained unmaterialized.
		afterReplay1Keys, afterReplay1Digests := fx.readLinkDigests()
		if afterReplay1Keys[file1] != fx.keyA || afterReplay1Keys[file2] != fx.keyB ||
			afterReplay1Digests[file1] != fx.dA1 || afterReplay1Digests[file2] != fx.dB1 {
			t.Fatalf("replay1 mutated links before materialization: keys=%v digests=%v, want (%s:%s, %s:%s)",
				afterReplay1Keys, afterReplay1Digests, fx.keyA, fx.dA1, fx.keyB, fx.dB1)
		}
		assertFileState(t, fx.db, file1, "old-idx-1", 1, "after failed materialization replay1")
		assertFileState(t, fx.db, file2, "old-idx-2", 1, "after failed materialization replay1")

		var runStatus, versionsJSON string
		var runRebound, runMerged, runSkipped int
		if err := fx.db.QueryRow(`select status, rebound_count, merged_count, skipped_count, completed_lineage_versions_json from upgrade_credential_runtime_rebind_runs`).Scan(
			&runStatus, &runRebound, &runMerged, &runSkipped, &versionsJSON); err != nil ||
			runStatus != "skipped" || runRebound != 0 || runMerged != 0 || runSkipped != 6 || versionsJSON != "" {
			t.Fatalf("after replay1 run row = (%q, %d, %d, %d, %q), err=%v; want (skipped, 0, 0, 6, '')",
				runStatus, runRebound, runMerged, runSkipped, versionsJSON, err)
		}

		execTarget(t, fx.dbPath, `drop trigger fail_legacy_materialize`)

		replay2, err := ImportCPA(context.Background(), fx.opts)
		if err != nil || !replay2.AlreadyComplete {
			t.Fatalf("replay2 ImportCPA() = %+v, err=%v", replay2, err)
		}
		if replay2.LineageStatus != "reconciled" || replay2.LineageUnresolvedCount != 0 ||
			replay2.RuntimeRebindStatus != "rebound_with_skips" ||
			replay2.RuntimeReboundCount != 3 || replay2.RuntimeMergedCount != 0 || replay2.RuntimeSkippedCount != 3 {
			t.Fatalf("unexpected replay2 result: %+v", replay2)
		}

		_, afterReplay2Digests := fx.readLinkDigests()
		dB2 := afterReplay2Digests[file2]
		if afterReplay2Digests[file1] != fx.dA1 || dB2 == "" || dB2 == fx.dB1 {
			t.Fatalf("replay2 digests = %v; want A=%s unchanged and B!=%s", afterReplay2Digests, fx.dA1, fx.dB1)
		}
		assertFileState(t, fx.db, file1, "old-idx-1", 1, "after replay2")
		assertFileState(t, fx.db, file2, "new-idx-2", 0, "after replay2")

		if err := fx.db.QueryRow(`select status, rebound_count, merged_count, skipped_count, completed_lineage_versions_json from upgrade_credential_runtime_rebind_runs`).Scan(
			&runStatus, &runRebound, &runMerged, &runSkipped, &versionsJSON); err != nil ||
			runStatus != "rebound_with_skips" || runRebound != 3 || runMerged != 0 || runSkipped != 3 {
			t.Fatalf("after replay2 run row = (%q, %d, %d, %d), err=%v; want (rebound_with_skips, 3, 0, 3)",
				runStatus, runRebound, runMerged, runSkipped, err)
		}
		var versions map[string]string
		if err := json.Unmarshal([]byte(versionsJSON), &versions); err != nil ||
			len(versions) != 2 || versions[fx.keyA] != fx.dA1 || versions[fx.keyB] != dB2 {
			t.Fatalf("after replay2 completed_lineage_versions_json = %q, err=%v; want {%s:%s, %s:%s}",
				versionsJSON, err, fx.keyA, fx.dA1, fx.keyB, dB2)
		}
	})
}

func TestImportCPALineageReplayCheckpointReadErrorFailsClosed(t *testing.T) {
	const fileName = "codex-container.json"
	fixture, destination, runtime, capRes, modTimeMS := setupLineageImportRebindFixture(t, "sk-cred-corrupt-checkpoint-secret")
	dbPath := TargetDatabasePath(fixture.targetRoot)
	seedRuntimeRebindTestRows(t, dbPath, fileName, "old-container-idx-001", "codex", "owner@example.com", "acc-1")
	execTarget(t, dbPath, `insert into gateway_credential_delete_intents (id, runtime_identity, observed_runtime_generation, physical_name, owner_instance, created_at_ms, revoked_ownership_json) values ('del-intent-1', 'rt-test-1', '1', 'codex-container.json', 'inst-1', 1750000005000, '[]')`)
	fileSize := len(fixture.credentials[fileName])

	prevClient := testCPAImportAuthFilesClient
	testCPAImportAuthFilesClient = cpaauthfiles.New(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials" {
				return jsonHTTPResponse(http.StatusOK, map[string]any{
					"files": []map[string]any{{
						"id": fileName, "name": fileName, "auth_index": "new-host-idx-999",
						"provider": "codex", "source": "file", "path": "/runtime/auth/" + fileName,
						"size": fileSize, "modtime": modTimeMS,
						"account": "owner@example.com", "account_id": "acc-1", "runtime_only": false,
					}},
				}), nil
			}
			return http.DefaultTransport.RoundTrip(r)
		}),
	})
	t.Cleanup(func() { testCPAImportAuthFilesClient = prevClient })

	opts := importOptions(fixture, runtime, destination.url(), boolPointer(true))
	opts.SourceInventoryPath = capRes.OutputPath
	res, err := ImportCPA(context.Background(), opts)
	if err != nil {
		t.Fatalf("ImportCPA() error = %v", err)
	}
	if res.LineageStatus != "reconciled" || res.RuntimeRebindStatus != "skipped" ||
		res.RuntimeReboundCount != 0 || res.RuntimeMergedCount != 0 || res.RuntimeSkippedCount != 3 {
		t.Fatalf("unexpected initial skipped result: %+v", res)
	}

	execTarget(t, dbPath, `delete from gateway_credential_delete_intents`)
	execTarget(t, dbPath, `update upgrade_credential_runtime_rebind_runs set completed_lineage_versions_json = 'not-valid-json'`)

	replay, err := ImportCPA(context.Background(), opts)
	op := readOperation(t, fixture.targetRoot)
	if err != nil || !replay.AlreadyComplete || !op.HasDomain(model.UpgradeDomainCPAConfig) {
		t.Fatalf("replay with corrupt checkpoint = %+v, err=%v", replay, err)
	}
	if replay.LineageStatus != "reconciled" || replay.RuntimeRebindStatus != "failed_nonblocking" {
		t.Fatalf("unexpected replay result on checkpoint read error: %+v", replay)
	}

	db, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var cooldownIdx, candIdx, ownerIdx string
	var eligible, auditCount int
	if err := db.QueryRow(`select auth_index from quota_cooldowns where status = 'active'`).Scan(&cooldownIdx); err != nil || cooldownIdx != "old-container-idx-001" {
		t.Fatalf("quota_cooldowns mutated on checkpoint read error: %q, err=%v", cooldownIdx, err)
	}
	if err := db.QueryRow(`select auth_index, auto_disable_eligible from account_action_candidates where status = 'pending'`).Scan(&candIdx, &eligible); err != nil || candIdx != "old-container-idx-001" || eligible != 1 {
		t.Fatalf("account_action_candidates mutated on checkpoint read error: (%q, eligible=%d), err=%v", candIdx, eligible, err)
	}
	if err := db.QueryRow(`select auth_index from codex_inspection_disable_ownership`).Scan(&ownerIdx); err != nil || ownerIdx != "old-container-idx-001" {
		t.Fatalf("codex_inspection_disable_ownership mutated on checkpoint read error: %q, err=%v", ownerIdx, err)
	}
	if err := db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds`).Scan(&auditCount); err != nil || auditCount != 3 {
		t.Fatalf("audit row count changed on checkpoint read error: %d, err=%v; want 3", auditCount, err)
	}
}
