package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/collector"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/bootstrap"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/httpapi"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/freshstore"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/freshconfig"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/freshstrategy"
)

func TestV8MigA2FreshManagedBridgeAndSanitizers(t *testing.T) {
	hostCtx, stopHost := context.WithCancel(t.Context())
	defer stopHost()

	mgmtKey := strings.Repeat("b", 64)
	var mu sync.Mutex
	var upstreamHits []string
	var configMode atomic.Value
	configMode.Store("normal")

	cpaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+mgmtKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mu.Lock()
		upstreamHits = append(upstreamHits, r.Method+" "+r.URL.Path)
		mu.Unlock()

		mode, _ := configMode.Load().(string)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"port":8317,"access":{"api-keys":["sk-secret-1","sk-secret-2"]},"api-keys":{"claude":[{"name":"claude-main","keys":[{"api-key":"sk-ant-1"}]}]}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config.yaml":
			w.Header().Set("Content-Type", "application/yaml")
			switch mode {
			case "malformed_yaml":
				_, _ = w.Write([]byte("port: [\n"))
				return
			case "empty_yaml":
				return
			case "null_yaml":
				_, _ = w.Write([]byte("null\n"))
				return
			}
			_, _ = w.Write([]byte("port: 8317\naccess:\n  api-keys:\n    - sk-secret-1\napi-keys:\n  claude:\n    - name: claude-main\n"))
		case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config/access/api-keys":
			w.Header().Set("Content-Type", "application/json")
			switch mode {
			case "malformed_keys":
				_, _ = w.Write([]byte(`{"unexpected":true}`))
				return
			case "omitted_leaf":
				w.Header().Set("X-CPA-VERSION", "8.1.29")
				w.Header().Set("X-CPA-SERVER-ID", "srv-v8-leaf")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"not_found"}`))
				return
			case "oversized_404":
				w.Header().Set("X-CPA-VERSION", "8.1.29")
				w.Header().Set("X-Upstream-Leak", "secret-hdr")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"` + strings.Repeat("x", 2048) + `"}`))
				return
			case "compressed_404":
				w.Header().Set("X-CPA-VERSION", "8.1.29")
				w.Header().Set("X-Upstream-Leak", "secret-hdr")
				w.Header().Set("Content-Encoding", "gzip")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte("compressed-bytes"))
				return
			case "secret_404":
				w.Header().Set("X-CPA-VERSION", "8.1.29")
				w.Header().Set("X-Upstream-Leak", "secret-hdr")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"secret sk-must-not-leak"}`))
				return
			case "duplicate_key_404":
				w.Header().Set("X-CPA-VERSION", "8.1.29")
				w.Header().Set("X-Upstream-Leak", "secret-hdr")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"sk-must-not-leak","error":"not_found"}`))
				return
			}
			_, _ = w.Write([]byte(`["sk-secret-1","sk-secret-2"]`))
		case r.URL.Path == "/v0/management/plugins/management-routes":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"routes":[]}`))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"path":"` + r.URL.Path + `"}`))
		}
	}))
	defer cpaServer.Close()

	runtimeObs := validInstallationRuntime()
	runtimeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/runtime/status" || r.Header.Get("Authorization") != "Bearer bridge-runtime-token" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"protocolVersion":"v1","runtimeIdentity":"` + string(runtimeObs.Identity) + `","runtimeGeneration":` + "1" + `,"state":"ready","cpaObservedVersion":"8.0.55","activeGatewayArtifact":{"engine":"cpa","artifactId":"` + string(runtimeObs.ActiveGatewayArtifact.ArtifactID) + `","version":"8.0.55"},"capabilities":[]}`))
	}))
	defer runtimeServer.Close()
	runtimeTokenFile := filepath.Join(t.TempDir(), "runtime.token")
	if err := os.WriteFile(runtimeTokenFile, []byte("bridge-runtime-token"), 0o600); err != nil {
		t.Fatal(err)
	}

	opened, app := newUsageCompletionApplication(t, hostCtx, config.Config{
		RuntimeURL:       runtimeServer.URL,
		RuntimeTokenFile: runtimeTokenFile,
		CPAUpstreamURL:   cpaServer.URL,
		CollectorMode:    "http",
		PollInterval:     50 * time.Millisecond,
	})
	current, err := app.store.Load(hostCtx)
	if err != nil {
		t.Fatal(err)
	}
	protectedKey, err := opened.Protector.ProtectString(mgmtKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.store.Update(hostCtx, current.Operation.Identity, current.Operation.Revision, func(r *freshstore.Record) error {
		r.Operation.Strategy = bootstrap.FreshStrategyCheckpoint{
			Strategy:                      bootstrap.NewManaged,
			Stage:                         "committed",
			TargetIdentity:                string(runtimeObs.Identity),
			TargetGeneration:              uint64(runtimeObs.Generation),
			TargetArtifactID:              string(runtimeObs.ActiveGatewayArtifact.ArtifactID),
			DestinationConnectionIdentity: freshstrategy.ManagedDestinationIdentity(cpaServer.URL),
		}
		r.Operation.ProductComplete = true
		r.Connection = &model.ManagerCPAConnectionConfig{CPABaseURL: cpaServer.URL, ManagementKey: protectedKey}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	callBridge := func(method, resource, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, currentInstallManagementAPIV2Prefix+resource, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+strategyTestAdmin)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		app.canonicalAPI(rec, req)
		return rec
	}

	// Sanitized reads: client access keys are cleared while provider groups stay intact.
	cfgRes := callBridge(http.MethodGet, "cpamp/v8/management/config", "")
	if cfgRes.Code != http.StatusOK || strings.Contains(cfgRes.Body.String(), "sk-secret-1") || !strings.Contains(cfgRes.Body.String(), "claude-main") {
		t.Fatalf("GET config status=%d body=%s", cfgRes.Code, cfgRes.Body.String())
	}
	yamlRes := callBridge(http.MethodGet, "cpamp/v8/management/config.yaml", "")
	if yamlRes.Code != http.StatusOK || strings.Contains(yamlRes.Body.String(), "sk-secret-1") || !strings.Contains(yamlRes.Body.String(), "claude-main") {
		t.Fatalf("GET config.yaml status=%d body=%s", yamlRes.Code, yamlRes.Body.String())
	}
	accessKeysRes := callBridge(http.MethodGet, "cpamp/v8/management/config/access/api-keys", "")
	if accessKeysRes.Code != http.StatusOK || strings.TrimSpace(accessKeysRes.Body.String()) != "[]" {
		t.Fatalf("GET access/api-keys status=%d body=%q, want []", accessKeysRes.Code, accessKeysRes.Body.String())
	}

	// Malformed sanitized responses fail closed with 502.
	configMode.Store("malformed_keys")
	if bad := callBridge(http.MethodGet, "cpamp/v8/management/config/access/api-keys", ""); bad.Code != http.StatusBadGateway {
		t.Fatalf("malformed access/api-keys status=%d, want 502", bad.Code)
	}
	configMode.Store("malformed_yaml")
	if bad := callBridge(http.MethodGet, "cpamp/v8/management/config.yaml", ""); bad.Code != http.StatusBadGateway {
		t.Fatalf("malformed config.yaml status=%d, want 502", bad.Code)
	}
	configMode.Store("empty_yaml")
	if bad := callBridge(http.MethodGet, "cpamp/v8/management/config.yaml", ""); bad.Code != http.StatusBadGateway {
		t.Fatalf("empty config.yaml status=%d, want 502", bad.Code)
	}
	configMode.Store("null_yaml")
	if bad := callBridge(http.MethodGet, "cpamp/v8/management/config.yaml", ""); bad.Code != http.StatusBadGateway {
		t.Fatalf("null config.yaml status=%d, want 502", bad.Code)
	}
	configMode.Store("omitted_leaf")
	omitted := callBridge(http.MethodGet, "cpamp/v8/management/config/access/api-keys", "")
	if omitted.Code != http.StatusNotFound || strings.TrimSpace(omitted.Body.String()) != `{"error":"not_found"}` ||
		omitted.Header().Get("X-CPA-VERSION") != "8.1.29" || omitted.Header().Get("X-CPA-SERVER-ID") != "srv-v8-leaf" {
		t.Fatalf("omitted v8 leaf = %d body=%q headers=%+v, want 404 {\"error\":\"not_found\"} + X-CPA-VERSION/ID", omitted.Code, omitted.Body.String(), omitted.Header())
	}
	for _, bad404Mode := range []string{"oversized_404", "compressed_404", "secret_404", "duplicate_key_404"} {
		configMode.Store(bad404Mode)
		bad := callBridge(http.MethodGet, "cpamp/v8/management/config/access/api-keys", "")
		if bad.Code != http.StatusBadGateway || strings.Contains(bad.Body.String(), "sk-must-not-leak") {
			t.Fatalf("%s = %d body=%q, want 502 without raw leak", bad404Mode, bad.Code, bad.Body.String())
		}
		if bad.Header().Get("X-CPA-VERSION") != "" || bad.Header().Get("X-Upstream-Leak") != "" {
			t.Fatalf("%s leaked upstream headers on 502: %+v", bad404Mode, bad.Header())
		}
	}
	configMode.Store("normal")

	// Replaced writes are locally refused with 409 legacy_write_replaced without hitting CPA.
	for _, fenced := range []struct {
		method   string
		resource string
	}{
		{http.MethodPut, "cpamp/v8/management/config/access/api-keys"},
		{http.MethodPatch, "cpamp/v8/management/config/access/api-keys"},
		{http.MethodDelete, "cpamp/v8/management/config/access/api-keys?value=sk-1"},
		{http.MethodPut, "cpamp/v8/management/config.yaml"},
		{http.MethodPut, "cpamp/v8/management/config"},
		{http.MethodPut, "cpamp/v8/management/config/observability/usage/usage-statistics-enabled"},
	} {
		mu.Lock()
		before := len(upstreamHits)
		mu.Unlock()
		res := callBridge(fenced.method, fenced.resource, `{}`)
		if res.Code != http.StatusConflict || errorCode(t, res) != legacyWriteReplaced {
			t.Fatalf("%s %s = %d %s, want 409 %s", fenced.method, fenced.resource, res.Code, res.Body.String(), legacyWriteReplaced)
		}
		mu.Lock()
		after := len(upstreamHits)
		mu.Unlock()
		if after != before {
			t.Fatalf("%s %s reached CPA unexpectedly", fenced.method, fenced.resource)
		}
	}

	// Non-replaced migrated v8 routes forward cleanly through the Fresh Managed bridge.
	for _, allowed := range []struct {
		method   string
		resource string
		body     string
	}{
		{http.MethodPut, "cpamp/v8/management/config/observability/logs/debug", `{"value":true}`},
		{http.MethodPut, "cpamp/v8/management/config/routing/retry/request-retry", `{"value":3}`},
		{http.MethodPut, "cpamp/v8/management/config/routing/strategy", `{"value":"round-robin"}`},
		{http.MethodPut, "cpamp/v8/management/config/oauth/providers/aistudio/ws-auth", `{"value":true}`},
		{http.MethodDelete, "cpamp/v8/management/config/requests/proxy-url", ``},
		{http.MethodPatch, "cpamp/v8/management/config/oauth/model-alias/codex", `{"value":[]}`},
		{http.MethodPut, "cpamp/v8/management/config/plugins/configs/workbuddy", `{"enabled":true}`},
		{http.MethodGet, "cpamp/v8/management/credentials/download?name=a.json", ``},
		{http.MethodGet, "cpamp/v8/management/credentials/models?name=a.json", ``},
		{http.MethodPost, "cpamp/v8/management/credentials/refresh", `{}`},
		{http.MethodPost, "cpamp/v8/management/routing/cooldown/reset", `{}`},
		{http.MethodGet, "cpamp/v8/management/routing/model-definitions/codex", ``},
		{http.MethodGet, "cpamp/v8/management/oauth/auth-url?provider=codex", ``},
		{http.MethodPost, "cpamp/v8/management/oauth/import", `{"provider":"vertex"}`},
		{http.MethodGet, "cpamp/v8/management/observability/logs", ``},
		{http.MethodDelete, "cpamp/v8/management/observability/logs", ``},
		{http.MethodGet, "cpamp/v8/management/observability/logs/errors/e.log", ``},
		{http.MethodGet, "cpamp/v8/management/observability/logs/requests/r1", ``},
		{http.MethodGet, "cpamp/v8/management/observability/usage/api-keys", ``},
		{http.MethodPost, "cpamp/v8/management/requests/api-call", `{}`},
		{http.MethodGet, "cpamp/v8/management/plugins", ``},
		{http.MethodDelete, "cpamp/v8/management/plugins/workbuddy", ``},
		{http.MethodGet, "cpamp/v8/management/plugins/store", ``},
		{http.MethodPost, "cpamp/v8/management/plugins/store/workbuddy/install", `{}`},
		{http.MethodGet, "cpamp/v8/management/server/latest-version", ``},
	} {
		res := callBridge(allowed.method, allowed.resource, allowed.body)
		if res.Code != http.StatusOK {
			t.Fatalf("%s %s = %d %s, want 200", allowed.method, allowed.resource, res.Code, res.Body.String())
		}
	}

	// Unexposed & non-canonical v8 paths remain 404 without hitting CPA.
	for _, closed := range []struct {
		method   string
		resource string
	}{
		{http.MethodGet, "cpamp/v8/management/config/management"},
		{http.MethodGet, "cpamp/v8/management/config/remote-management"},
		{http.MethodGet, "cpamp/v8/management/config/server"},
		{http.MethodGet, "cpamp/v8/management/observability/usage/queue"},
		{http.MethodPost, "cpamp/v8/management/reload"},
		{http.MethodGet, "cpamp/v8/management/plugins/store/workbuddy"},
		{http.MethodGet, "cpamp/v8/management/config/plugins/configs/..bad"},
	} {
		mu.Lock()
		before := len(upstreamHits)
		mu.Unlock()
		res := callBridge(closed.method, closed.resource, ``)
		if res.Code != http.StatusNotFound {
			t.Fatalf("%s %s = %d %s, want 404", closed.method, closed.resource, res.Code, res.Body.String())
		}
		mu.Lock()
		after := len(upstreamHits)
		mu.Unlock()
		if after != before {
			t.Fatalf("closed %s %s hit CPA", closed.method, closed.resource)
		}
	}
}

func TestV8MigA2FreshExternalBridgeGatesAndSanitizers(t *testing.T) {
	var management atomic.Value
	management.Store(externalAuthorityManagement)
	var version atomic.Value
	version.Store("v7.9.0")
	var requests atomic.Int32

	cpaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+management.Load().(string) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("X-CPA-Version", version.Load().(string))
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v8/management/config":
			_, _ = w.Write([]byte(`{"port":8317,"access":{"api-keys":["external-client"]}}`))
		case "/v8/management/config/access/api-keys":
			_, _ = w.Write([]byte(`["external-client"]`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer cpaServer.Close()

	app := newExternalApp(t, cpaServer.URL, externalAuthorityManagement)

	// Replaced writes on External return 409 external_legacy_write_replaced with 0 CPA hits.
	for _, fenced := range []struct {
		method   string
		resource string
	}{
		{http.MethodPut, "cpamp/v8/management/config/access/api-keys"},
		{http.MethodPatch, "cpamp/v8/management/config/access/api-keys"},
		{http.MethodDelete, "cpamp/v8/management/config/access/api-keys?value=sk-1"},
		{http.MethodPut, "cpamp/v8/management/config.yaml"},
		{http.MethodPut, "cpamp/v8/management/config"},
		{http.MethodPut, "cpamp/v8/management/config/observability/usage/usage-statistics-enabled"},
	} {
		before := requests.Load()
		res := gatewayRequest(t, app, fenced.method, fenced.resource, `{}`, "application/json")
		if res.Code != http.StatusConflict || errorCode(t, res) != externalLegacyWriteReplaced {
			t.Fatalf("External %s %s = %d %s, want 409 %s", fenced.method, fenced.resource, res.Code, res.Body.String(), externalLegacyWriteReplaced)
		}
		if got := requests.Load() - before; got != 0 {
			t.Fatalf("External %s %s sent %d requests to CPA", fenced.method, fenced.resource, got)
		}
	}

	// Log config write proves v8 contract before forwarding: fails with 409 external_cpa_version_unsupported at v7.9.0, succeeds at v8.0.55.
	lowVerRes := gatewayRequest(t, app, http.MethodPut, "cpamp/v8/management/config/observability/logs/debug", `{"value":true}`, "application/json")
	if lowVerRes.Code != http.StatusConflict || errorCode(t, lowVerRes) != freshconfig.ReasonVersionUnsupported {
		t.Fatalf("External log write at v7.9.0 = %d %s, want 409 %s", lowVerRes.Code, lowVerRes.Body.String(), freshconfig.ReasonVersionUnsupported)
	}
	version.Store("v8.0.55")
	highVerRes := gatewayRequest(t, app, http.MethodPut, "cpamp/v8/management/config/observability/logs/debug", `{"value":true}`, "application/json")
	if highVerRes.Code != http.StatusOK {
		t.Fatalf("External log write at v8.0.55 = %d %s, want 200", highVerRes.Code, highVerRes.Body.String())
	}

	// External sanitized reads work cleanly.
	if res := gatewayRequest(t, app, http.MethodGet, "cpamp/v8/management/config", "", ""); res.Code != http.StatusOK || strings.Contains(res.Body.String(), "external-client") {
		t.Fatalf("External GET config = %d %s", res.Code, res.Body.String())
	}
	if res := gatewayRequest(t, app, http.MethodGet, "cpamp/v8/management/config/access/api-keys", "", ""); res.Code != http.StatusOK || strings.TrimSpace(res.Body.String()) != "[]" {
		t.Fatalf("External GET access/api-keys = %d %s", res.Code, res.Body.String())
	}

	// Rejected stored management key latches locally for newly exposed v8 reads/writes.
	management.Store(strings.Repeat("f", 64))
	first := gatewayRequest(t, app, http.MethodGet, "cpamp/v8/management/plugins", "", "")
	if first.Code != http.StatusConflict || errorCode(t, first) != freshconfig.ReasonManagementRejected {
		t.Fatalf("first rejected v8 read = %d %s", first.Code, first.Body.String())
	}
	beforeLatched := requests.Load()
	for _, latched := range []struct {
		method   string
		resource string
	}{
		{http.MethodGet, "cpamp/v8/management/config"},
		{http.MethodPut, "cpamp/v8/management/config"},
		{http.MethodGet, "cpamp/v8/management/config/access/api-keys"},
		{http.MethodPost, "cpamp/v8/management/credentials/refresh"},
	} {
		res := gatewayRequest(t, app, latched.method, latched.resource, `{}`, "application/json")
		if res.Code != http.StatusConflict || errorCode(t, res) != freshconfig.ReasonManagementRejected {
			t.Fatalf("latched %s %s = %d %s", latched.method, latched.resource, res.Code, res.Body.String())
		}
	}
	if got := requests.Load() - beforeLatched; got != 0 {
		t.Fatalf("latched External rejection leaked %d requests to CPA", got)
	}
}

func TestV8MigA2CompletedUpgradeBridgeParity(t *testing.T) {
	t.Setenv("CPAMP_INGRESS_CONTROL_URL", "")
	t.Setenv("CPAMP_PUBLIC_ORIGIN", "")

	t.Run("managed_upgrade_bridge_enforces_fences_and_sanitizers", func(t *testing.T) {
		mgmtKey := strings.Repeat("b", 64)
		var cpaHits atomic.Int32
		cpaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+mgmtKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			cpaHits.Add(1)
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"port":8317,"access":{"api-keys":["sk-upg-secret"]},"api-keys":{"claude":[{"name":"upg-claude"}]}}`))
			case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config.yaml":
				w.Header().Set("Content-Type", "application/yaml")
				_, _ = w.Write([]byte("port: 8317\naccess:\n  api-keys:\n    - sk-upg-secret\n"))
			case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config/access/api-keys":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`["sk-upg-secret"]`))
			default:
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"status":"ok"}`))
			}
		}))
		defer cpaServer.Close()

		st, cfg, adminKey := seedCompletedManagedUpgradeStore(t, "/upg-console", "/upg-gw")
		keyBytes, _, err := security.LoadOrCreateDataKey("", cfg.DataKeyPath)
		if err != nil {
			t.Fatal(err)
		}
		protector, err := security.NewProtector(keyBytes)
		if err != nil {
			t.Fatal(err)
		}
		sealedDestKey, err := protector.ProtectString(mgmtKey)
		if err != nil {
			t.Fatal(err)
		}
		qualifiedArtifact, err := freshstrategy.QualifiedUpgradeAdoptionArtifactID()
		if err != nil {
			t.Fatal(err)
		}
		sourceIdentity := "external:sha256:" + strings.Repeat("c", 64)
		pluginsInit := false
		destPayload, _ := json.Marshal(upgradeDestinationRecord{
			BaseURL:           cpaServer.URL,
			URLProved:         true,
			ManagementKey:     sealedDestKey,
			ServerFingerprint: "external:sha256:" + strings.Repeat("b", 64),
			Attempt:           1,
			OperationID:       upgradeManagedDestinationOperationID(sourceIdentity, 1),
			Intent: upgradeDestinationIntent{
				ExpectedRuntimeIdentity:   "rt-managed-1",
				ExpectedRuntimeGeneration: 7,
				ExpectedActiveArtifactID:  qualifiedArtifact,
				SourceIdentity:            sourceIdentity,
				SourceClass:               upgradeManagedDestinationClass,
				APIKeys:                   []string{"sk-managed-client"},
				PluginsEnabled:            &pluginsInit,
			},
		})
		if _, err := st.SQLDB().Exec(`insert into settings(key, value, updated_at_ms) values(?, ?, ?)`, upgradeImportDestinationSettingKey, string(destPayload), time.Now().UnixMilli()); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SetEmbeddedRuntimeDesiredLifecycle(context.Background(), model.EmbeddedRuntimeDesiredRunning); err != nil {
			t.Fatal(err)
		}
		rt := &upgradeCanonicalTestRuntime{
			status: model.RuntimeObservedStatus{
				Identity:           "rt-managed-1",
				Generation:         19,
				ProtocolVersion:    "v1",
				State:              model.RuntimeStateReady,
				CPAObservedVersion: "v8.0.55",
				Capabilities:       model.RuntimeCapabilities{model.RuntimeCapabilityStart, model.RuntimeCapabilityStop, model.RuntimeCapabilityRestart},
				ActiveGatewayArtifact: &model.ActiveGatewayArtifact{
					Engine:     "cpa",
					ArtifactID: qualifiedArtifact,
					Version:    "v8.0.55",
				},
			},
		}
		manager := collector.NewManager(cfg, st)
		t.Cleanup(func() { manager.Stop() })
		serverApp := httpapi.New(cfg, st, manager)
		if err := attachCompletedUpgradeRouting(context.Background(), cfg, st, serverApp, func(context.Context) bool { return true }, upgradeCanonicalDependencies{
			Protector: protector,
			Runtime:   rt,
		}); err != nil {
			t.Fatalf("attachCompletedUpgradeRouting(Managed): %v", err)
		}
		ts := httptest.NewServer(serverApp.Handler())
		defer ts.Close()

		reqDo := func(method, path, body string) (int, string) {
			t.Helper()
			var rdr io.Reader
			if body != "" {
				rdr = strings.NewReader(body)
			}
			req, _ := http.NewRequest(method, ts.URL+path, rdr)
			req.Header.Set("Authorization", "Bearer "+adminKey)
			if body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			return resp.StatusCode, string(raw)
		}

		if status, body := reqDo(http.MethodGet, "/upg-console/api/v2/cpamp/v8/management/config", ""); status != http.StatusOK || strings.Contains(body, "sk-upg-secret") || !strings.Contains(body, "upg-claude") {
			t.Fatalf("Managed Upgrade GET config = %d %s", status, body)
		}
		if status, body := reqDo(http.MethodGet, "/upg-console/api/v2/cpamp/v8/management/config.yaml", ""); status != http.StatusOK || strings.Contains(body, "sk-upg-secret") {
			t.Fatalf("Managed Upgrade GET config.yaml = %d %s", status, body)
		}
		if status, body := reqDo(http.MethodGet, "/upg-console/api/v2/cpamp/v8/management/config/access/api-keys", ""); status != http.StatusOK || strings.TrimSpace(body) != "[]" {
			t.Fatalf("Managed Upgrade GET access/api-keys = %d %s", status, body)
		}

		for _, fenced := range []struct {
			method string
			path   string
		}{
			{http.MethodPut, "/upg-console/api/v2/cpamp/v8/management/config"},
			{http.MethodPut, "/upg-console/api/v2/cpamp/v8/management/config.yaml"},
			{http.MethodPut, "/upg-console/api/v2/cpamp/v8/management/config/access/api-keys"},
			{http.MethodPut, "/upg-console/api/v2/cpamp/v8/management/config/observability/usage/usage-statistics-enabled"},
		} {
			before := cpaHits.Load()
			status, body := reqDo(fenced.method, fenced.path, `{}`)
			if status != http.StatusConflict || !strings.Contains(body, legacyWriteReplaced) {
				t.Fatalf("Managed Upgrade %s %s = %d %s, want 409 %s", fenced.method, fenced.path, status, body, legacyWriteReplaced)
			}
			if got := cpaHits.Load() - before; got != 0 {
				t.Fatalf("Managed Upgrade %s %s reached CPA %d times", fenced.method, fenced.path, got)
			}
		}

		if status, body := reqDo(http.MethodPut, "/upg-console/api/v2/cpamp/v8/management/config/observability/logs/debug", `{"value":true}`); status != http.StatusOK {
			t.Fatalf("Managed Upgrade PUT debug log = %d %s", status, body)
		}
		if status, body := reqDo(http.MethodGet, "/upg-console/api/v2/cpamp/v8/management/plugins", ""); status != http.StatusOK {
			t.Fatalf("Managed Upgrade GET plugins = %d %s", status, body)
		}
		if status, _ := reqDo(http.MethodGet, "/upg-console/api/v2/cpamp/v8/management/config/remote-management", ""); status != http.StatusNotFound {
			t.Fatalf("Managed Upgrade unexposed remote-management = %d, want 404", status)
		}
	})

	t.Run("external_upgrade_bridge_releases_gate_and_enforces_fences", func(t *testing.T) {
		extKey := strings.Repeat("a", 64)
		var cpaVersion atomic.Value
		cpaVersion.Store("v7.9.0")
		var writeHits atomic.Int32

		extCPA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+extKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			ver, _ := cpaVersion.Load().(string)
			w.Header().Set("X-CPA-Version", ver)
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodPut && r.URL.Path == "/v8/management/config" {
				writeHits.Add(1)
			}
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config":
				_, _ = w.Write([]byte(`{"port":8317,"access":{"api-keys":["ext-secret"]}}`))
			case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config/access/api-keys":
				_, _ = w.Write([]byte(`["ext-secret"]`))
			case r.Method == http.MethodGet && r.URL.Path == "/v0/management/config":
				_, _ = w.Write([]byte(`{"port":8317}`))
			default:
				_, _ = w.Write([]byte(`{"ok":true}`))
			}
		}))
		defer extCPA.Close()

		st, cfg, adminKey := seedCompletedExternalUpgradeStore(t, "/ext-console", extCPA.URL)
		if err := st.SaveManagerConfig(context.Background(), model.ManagerConfig{
			CPAConnection: model.ManagerCPAConnectionConfig{CPABaseURL: extCPA.URL, ManagementKey: extKey},
		}); err != nil {
			t.Fatal(err)
		}
		serverApp := httpapi.New(cfg, st, nil)
		if err := attachCompletedUpgradeRouting(context.Background(), cfg, st, serverApp, nil); err != nil {
			t.Fatalf("attachCompletedUpgradeRouting(External): %v", err)
		}
		ts := httptest.NewServer(serverApp.Handler())
		defer ts.Close()

		reqDo := func(method, path, body string) (int, string) {
			t.Helper()
			var rdr io.Reader
			if body != "" {
				rdr = strings.NewReader(body)
			}
			req, _ := http.NewRequest(method, ts.URL+path, rdr)
			req.Header.Set("Authorization", "Bearer "+adminKey)
			if body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			return resp.StatusCode, string(raw)
		}

		// PUT /v8/management/config refuses with 409 external_legacy_write_replaced and releases gate cleanly.
		status, body := reqDo(http.MethodPut, "/ext-console/api/v2/cpamp/v8/management/config", `{}`)
		var codePayload struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal([]byte(body), &codePayload)
		if status != http.StatusConflict || codePayload.Code != externalLegacyWriteReplaced || writeHits.Load() != 0 {
			t.Fatalf("External Upgrade PUT config = %d %s writeHits=%d", status, body, writeHits.Load())
		}
		// Immediately follow with GET to prove credentialGate was released on refusal.
		if gStatus, gBody := reqDo(http.MethodGet, "/ext-console/api/v2/cpamp/v8/management/config/access/api-keys", ""); gStatus != http.StatusOK || strings.TrimSpace(gBody) != "[]" {
			t.Fatalf("follow-up GET access/api-keys after refusal = %d %s", gStatus, gBody)
		}

		// Other replaced writes stay refused locally with 409 external_legacy_write_replaced.
		for _, path := range []string{
			"/ext-console/api/v2/cpamp/v8/management/config.yaml",
			"/ext-console/api/v2/cpamp/v8/management/config/access/api-keys",
			"/ext-console/api/v2/cpamp/v8/management/config/observability/usage/usage-statistics-enabled",
		} {
			stCode, stBody := reqDo(http.MethodPut, path, `{}`)
			if stCode != http.StatusConflict || !strings.Contains(stBody, externalLegacyWriteReplaced) {
				t.Fatalf("External Upgrade PUT %s = %d %s", path, stCode, stBody)
			}
		}

		// Log config write proves v8 contract: refuses at v7.9.0, succeeds at v8.0.55.
		stCode, stBody := reqDo(http.MethodPut, "/ext-console/api/v2/cpamp/v8/management/config/observability/logs/debug", `{"value":true}`)
		if stCode != http.StatusConflict || !strings.Contains(stBody, freshconfig.ReasonVersionUnsupported) {
			t.Fatalf("External Upgrade PUT debug log at v7.9.0 = %d %s", stCode, stBody)
		}
		cpaVersion.Store("v8.0.55")
		stCode, stBody = reqDo(http.MethodPut, "/ext-console/api/v2/cpamp/v8/management/config/observability/logs/debug", `{"value":true}`)
		if stCode != http.StatusOK {
			t.Fatalf("External Upgrade PUT debug log at v8.0.55 = %d %s", stCode, stBody)
		}
	})
}

func TestBridgeSanitizesExpandedDuplicateClientKeysWhilePreservingProviders(t *testing.T) {
	for _, emptyOrNull := range [][]byte{[]byte(""), []byte("   \n\t "), []byte("null\n"), []byte("~\n"), []byte("---\nnull\n")} {
		if _, _, err := sanitizeBridgedConfigYAML(emptyOrNull); err == nil {
			t.Fatalf("sanitizeBridgedConfigYAML(%q) succeeded, want fail-closed error", string(emptyOrNull))
		}
	}

	rawJSON := []byte(`{
		"port": 8317,
		"access": {
			"api-keys": ["sk-expanded-dup-1", "sk-expanded-dup-2"],
			"mode": "strict"
		},
		"api-keys": {
			"openai": [{"api-key": "sk-openai-provider-keep"}],
			"gemini": [{"api-key": "AIzaSyGeminiProviderKeep"}]
		},
		"expanded-scalar": "sk-expanded-dup-1",
		"nested": {
			"copied-list": ["sk-expanded-dup-2", "keep-me"]
		}
	}`)
	sanitizedJSON, _, err := sanitizeBridgedConfigJSON(rawJSON)
	if err != nil {
		t.Fatalf("sanitizeBridgedConfigJSON: %v", err)
	}
	outJSON := string(sanitizedJSON)
	for _, leaked := range []string{"sk-expanded-dup-1", "sk-expanded-dup-2"} {
		if strings.Contains(outJSON, leaked) {
			t.Fatalf("sanitized JSON leaked expanded duplicate client key %q: %s", leaked, outJSON)
		}
	}
	for _, preserved := range []string{"sk-openai-provider-keep", "AIzaSyGeminiProviderKeep", "keep-me", "strict"} {
		if !strings.Contains(outJSON, preserved) {
			t.Fatalf("sanitized JSON dropped preserved field %q: %s", preserved, outJSON)
		}
	}

	// Plain expanded YAML (no YAML anchors or aliases) must still scrub duplicate client keys everywhere.
	rawYAML := []byte("port: 8317\naccess:\n  api-keys:\n    - sk-expanded-dup-1\n    - sk-expanded-dup-2\n  mode: strict\napi-keys:\n  openai:\n    - api-key: sk-openai-provider-keep\n  gemini:\n    - api-key: AIzaSyGeminiProviderKeep\nexpanded-scalar: sk-expanded-dup-1\nnested:\n  copied-list:\n    - sk-expanded-dup-2\n    - keep-me\n")
	sanitizedYAML, _, err := sanitizeBridgedConfigYAML(rawYAML)
	if err != nil {
		t.Fatalf("sanitizeBridgedConfigYAML: %v", err)
	}
	outYAML := string(sanitizedYAML)
	for _, leaked := range []string{"sk-expanded-dup-1", "sk-expanded-dup-2"} {
		if strings.Contains(outYAML, leaked) {
			t.Fatalf("sanitized YAML leaked expanded duplicate client key %q:\n%s", leaked, outYAML)
		}
	}
	for _, preserved := range []string{"sk-openai-provider-keep", "AIzaSyGeminiProviderKeep", "keep-me", "strict"} {
		if !strings.Contains(outYAML, preserved) {
			t.Fatalf("sanitized YAML dropped preserved field %q:\n%s", preserved, outYAML)
		}
	}
}

func TestCompletedUpgradeExternalBridgeHoldFinishCleanup(t *testing.T) {
	t.Setenv("CPAMP_INGRESS_CONTROL_URL", "")
	extKey := strings.Repeat("a", 64)
	extCPA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+extKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("X-CPA-Version", "8.1.29")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config":
			_, _ = w.Write([]byte(`{"port":8317,"access":{"api-keys":["ext-secret"]}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config/access/api-keys":
			_, _ = w.Write([]byte(`["ext-secret"]`))
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer extCPA.Close()

	st, cfg, adminKey := seedCompletedExternalUpgradeStore(t, "/ext-console", extCPA.URL)
	if err := st.SaveManagerConfig(context.Background(), model.ManagerConfig{
		CPAConnection: model.ManagerCPAConnectionConfig{CPABaseURL: extCPA.URL, ManagementKey: extKey},
	}); err != nil {
		t.Fatal(err)
	}
	serverApp := httpapi.New(cfg, st, nil)
	var u *upgradeCanonicalServer
	if err := attachCompletedUpgradeRouting(context.Background(), cfg, st, serverApp, nil, upgradeCanonicalDependencies{
		CanonicalOut: &u,
	}); err != nil {
		t.Fatalf("attachCompletedUpgradeRouting(External): %v", err)
	}
	if u == nil || u.workspace == nil {
		t.Fatal("expected initialized upgradeCanonicalServer with workspace")
	}

	var mode atomic.Value
	mode.Store("stream")
	var capturedHoldCtx context.Context
	u.inner = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedHoldCtx = r.Context()
		switch mode.Load().(string) {
		case "stream":
			// Write chunks without calling WriteHeader explicitly, forcing rec.finish() streaming path.
			_, _ = w.Write([]byte("chunk-1\n"))
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			_, _ = w.Write([]byte("chunk-2\n"))
		case "panic":
			panic("simulated inner panic")
		}
	})

	// 1. Provider-wait request (budget=0, no timer) with normal streaming completion must cancel holdCtx via defer hold.finish().
	mode.Store("stream")
	reqStream := httptest.NewRequest(http.MethodPost, "/ext-console/api/v2/cpamp/v8/management/requests/api-call", strings.NewReader(`{}`))
	reqStream.Header.Set("Authorization", "Bearer "+adminKey)
	recStream := httptest.NewRecorder()
	u.serveBridgedLegacyResource(recStream, reqStream, "cpamp/v8/management/requests/api-call")
	if recStream.Code != http.StatusOK || !strings.Contains(recStream.Body.String(), "chunk-2") {
		t.Fatalf("streaming provider-wait status=%d body=%q", recStream.Code, recStream.Body.String())
	}
	if capturedHoldCtx == nil || capturedHoldCtx.Err() != context.Canceled {
		t.Fatalf("holdCtx after streaming completion = %v, want context.Canceled", capturedHoldCtx.Err())
	}
	if !u.workspace.credentialGate.acquire(context.Background()) {
		t.Fatal("credentialGate stayed held after streaming completion")
	}
	u.workspace.credentialGate.release()

	// 2. Abnormal panic exit during provider-wait request must still cancel holdCtx and release credentialGate.
	mode.Store("panic")
	capturedHoldCtx = nil
	reqPanic := httptest.NewRequest(http.MethodPost, "/ext-console/api/v2/cpamp/v8/management/requests/api-call", strings.NewReader(`{}`))
	reqPanic.Header.Set("Authorization", "Bearer "+adminKey)
	recPanic := httptest.NewRecorder()
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected panic from inner handler")
			}
		}()
		u.serveBridgedLegacyResource(recPanic, reqPanic, "cpamp/v8/management/requests/api-call")
	}()
	if capturedHoldCtx == nil || capturedHoldCtx.Err() != context.Canceled {
		t.Fatalf("holdCtx after panic exit = %v, want context.Canceled", capturedHoldCtx.Err())
	}
	if !u.workspace.credentialGate.acquire(context.Background()) {
		t.Fatal("credentialGate stayed held after panic exit")
	}
	u.workspace.credentialGate.release()

	// 3. Early 409 config-write refusal inside serveBridgedLegacyResource must also cancel holdCtx and release credentialGate.
	reqWrite := httptest.NewRequest(http.MethodPut, "/ext-console/api/v2/cpamp/v8/management/config", strings.NewReader(`{}`))
	reqWrite = reqWrite.WithContext(withCPAMPBridgeExternalConfigWrite(reqWrite.Context()))
	reqWrite.Header.Set("Authorization", "Bearer "+adminKey)
	recWrite := httptest.NewRecorder()
	u.serveBridgedLegacyResource(recWrite, reqWrite, "cpamp/v8/management/config")
	if recWrite.Code != http.StatusConflict {
		t.Fatalf("PUT config status=%d, want 409", recWrite.Code)
	}
	if !u.workspace.credentialGate.acquire(context.Background()) {
		t.Fatal("credentialGate stayed held after 409 refusal")
	}
	u.workspace.credentialGate.release()
}

func TestCompletedUpgradeExternalPluginRouteIsolationAndGateRelease(t *testing.T) {
	t.Setenv("CPAMP_INGRESS_CONTROL_URL", "")
	extKey := strings.Repeat("a", 64)

	pluginEntered := make(chan struct{})
	pluginRelease := make(chan struct{})
	// Close the release channel from a deferred sync.Once so a failed assertion
	// on the main goroutine cannot strand the upstream handler on the select
	// below until the extCPA server shuts down.
	var pluginReleaseOnce sync.Once
	releasePlugin := func() { pluginReleaseOnce.Do(func() { close(pluginRelease) }) }
	defer releasePlugin()
	var pluginDelay atomic.Bool
	var pluginStatus atomic.Int32
	pluginStatus.Store(http.StatusUnauthorized)
	var cpaPluginHits atomic.Int32
	var cpaCoreRefuse atomic.Bool

	extCPA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+extKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("X-CPA-Version", "8.1.29")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasPrefix(r.URL.Path, "/v8/management/plugin-routes/"):
			cpaPluginHits.Add(1)
			if pluginDelay.Load() {
				close(pluginEntered)
				select {
				case <-pluginRelease:
				case <-r.Context().Done():
					return
				}
			}
			w.Header().Add("Set-Cookie", "plugin_cookie=drop; Path=/")
			w.Header().Set("Set-Cookie2", "plugin_cookie2=drop")
			st := int(pluginStatus.Load())
			w.WriteHeader(st)
			_, _ = w.Write([]byte(`{"plugin_status":` + strconv.Itoa(st) + `}`))
		case r.URL.Path == "/v8/management/plugins":
			if cpaCoreRefuse.Load() {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"invalid_management_key"}`))
				return
			}
			_, _ = w.Write([]byte(`{"plugins_enabled":true,"plugins":[]}`))
		case r.URL.Path == "/v0/management/config":
			_, _ = w.Write([]byte(`{"port":8317}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer extCPA.Close()

	st, cfg, adminKey := seedCompletedExternalUpgradeStore(t, "/ext-console", extCPA.URL)
	if err := st.SaveManagerConfig(context.Background(), model.ManagerConfig{
		CPAConnection: model.ManagerCPAConnectionConfig{CPABaseURL: extCPA.URL, ManagementKey: extKey},
	}); err != nil {
		t.Fatal(err)
	}
	serverApp := httpapi.New(cfg, st, nil)
	var u *upgradeCanonicalServer
	if err := attachCompletedUpgradeRouting(context.Background(), cfg, st, serverApp, nil, upgradeCanonicalDependencies{
		CanonicalOut: &u,
	}); err != nil {
		t.Fatalf("attachCompletedUpgradeRouting(External): %v", err)
	}
	if u == nil || u.workspace == nil {
		t.Fatal("expected initialized upgradeCanonicalServer with workspace")
	}
	ts := httptest.NewServer(serverApp.Handler())
	defer ts.Close()

	// reqResult is what a request delivers to the main test goroutine. Every
	// assertion — including transport errors — happens on the main goroutine so
	// background callers never touch the testing.T they do not own.
	type reqResult struct {
		status int
		header http.Header
		body   string
		err    error
	}
	doRequest := func(method, path string) reqResult {
		req, err := http.NewRequest(method, ts.URL+path, nil)
		if err != nil {
			return reqResult{err: err}
		}
		req.Header.Set("Authorization", "Bearer "+adminKey)
		resp, err := ts.Client().Do(req)
		if err != nil {
			return reqResult{err: err}
		}
		defer resp.Body.Close()
		raw, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			return reqResult{status: resp.StatusCode, header: resp.Header.Clone(), err: readErr}
		}
		return reqResult{status: resp.StatusCode, header: resp.Header.Clone(), body: string(raw)}
	}
	// doRequest must be called synchronously from the main goroutine here;
	// background callers only collect the reqResult through their channel.
	reqDo := func(method, path string) reqResult {
		t.Helper()
		res := doRequest(method, path)
		if res.err != nil {
			t.Fatalf("%s %s: %v", method, path, res.err)
		}
		return res
	}

	// 1. Plugin route 401 and 403 must pass through cleanly without triggering durable refusal or locking out /v8/management/plugins or /v0/management/config.
	for _, stCode := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		pluginStatus.Store(int32(stCode))
		pluginRes := reqDo(http.MethodGet, "/ext-console/api/v2/cpamp/v8/management/plugin-routes/workbuddy/v1/items")
		if pluginRes.status != stCode || !strings.Contains(pluginRes.body, `"plugin_status":`+strconv.Itoa(stCode)) {
			t.Fatalf("plugin route status=%d body=%s, want %d with plugin body", pluginRes.status, pluginRes.body, stCode)
		}
		if cookies := pluginRes.header.Values("Set-Cookie"); len(cookies) != 0 {
			t.Fatalf("Set-Cookie leaked: %v", cookies)
		}
		if cookies2 := pluginRes.header.Values("Set-Cookie2"); len(cookies2) != 0 {
			t.Fatalf("Set-Cookie2 leaked: %v", cookies2)
		}
		pluginsRes := reqDo(http.MethodGet, "/ext-console/api/v2/cpamp/v8/management/plugins")
		if pluginsRes.status != http.StatusOK {
			t.Fatalf("subsequent /v8/management/plugins=%d %s, want 200", pluginsRes.status, pluginsRes.body)
		}
		cfgRes := reqDo(http.MethodGet, "/ext-console/api/v2/cpamp/v0/management/config")
		if cfgRes.status != http.StatusOK {
			t.Fatalf("subsequent /v0/management/config=%d %s, want 200", cfgRes.status, cfgRes.body)
		}
	}

	// 2. Slow/hung plugin route must NOT stall concurrent External reads behind credentialGate.
	pluginStatus.Store(http.StatusOK)
	pluginDelay.Store(true)
	slowDone := make(chan reqResult, 1)
	go func() {
		slowDone <- doRequest(http.MethodGet, "/ext-console/api/v2/cpamp/v8/management/plugin-routes/workbuddy/v1/slow")
	}()
	select {
	case <-pluginEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("slow plugin route never reached upstream")
	}
	if !u.workspace.credentialGate.acquire(context.Background()) {
		t.Fatal("credentialGate stayed held while slow plugin route was waiting on upstream")
	}
	u.workspace.credentialGate.release()
	concurrentPlugins := make(chan reqResult, 1)
	go func() {
		concurrentPlugins <- doRequest(http.MethodGet, "/ext-console/api/v2/cpamp/v8/management/plugins")
	}()
	select {
	case res := <-concurrentPlugins:
		if res.err != nil {
			t.Fatalf("concurrent /v8/management/plugins error: %v", res.err)
		}
		if res.status != http.StatusOK {
			t.Fatalf("concurrent /v8/management/plugins while plugin route slow=%d, want 200", res.status)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("concurrent /v8/management/plugins stalled behind slow plugin route")
	}
	pluginDelay.Store(false)
	releasePlugin()
	select {
	case res := <-slowDone:
		if res.err != nil {
			t.Fatalf("slow plugin route error: %v", res.err)
		}
		if res.status != http.StatusOK {
			t.Fatalf("slow plugin route finished with %d, want 200", res.status)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("slow plugin route never completed")
	}

	// 3. Once the External installation IS refused (e.g. via /v8/management/plugins returning 401),
	// /v8/management/plugin-routes/* must fail closed locally with 409 without contacting upstream.
	cpaCoreRefuse.Store(true)
	refuseRes := reqDo(http.MethodGet, "/ext-console/api/v2/cpamp/v8/management/plugins")
	if refuseRes.status != http.StatusConflict || !strings.Contains(refuseRes.body, freshconfig.ReasonManagementRejected) {
		t.Fatalf("core /v8/management/plugins refusal = %d %s, want 409 %s", refuseRes.status, refuseRes.body, freshconfig.ReasonManagementRejected)
	}
	beforePluginHits := cpaPluginHits.Load()
	blockedRes := reqDo(http.MethodGet, "/ext-console/api/v2/cpamp/v8/management/plugin-routes/workbuddy/v1/items")
	if blockedRes.status != http.StatusConflict || !strings.Contains(blockedRes.body, freshconfig.ReasonManagementRejected) {
		t.Fatalf("plugin route under active refusal = %d %s, want 409 %s", blockedRes.status, blockedRes.body, freshconfig.ReasonManagementRejected)
	}
	if got := cpaPluginHits.Load() - beforePluginHits; got != 0 {
		t.Fatalf("refused External installation contacted upstream plugin-route %d times", got)
	}
}
