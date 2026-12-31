package cpa

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// adoptDestinationConfig is a destination staged by an adoption: the Supervisor
// template with the install-derived management credential, carrying the source's
// client keys and two root sections an adoption legitimately brings along.
const adoptDestinationConfig = `{"config-version":8,"server":{"host":"0.0.0.0","port":8317},"management":{"allow-remote":true,"secret-key":"$2a$10$abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXY12","disable-control-panel":true,"disable-auto-update-panel":true},"access":{"api-keys":[]},"routing":{"strategy":"round-robin"},"client":{"codex":{"enable-apply-patch":true}},"oauth":{"auth-dir":"/runtime/supervisor/destination/auth"},"plugins":{"enabled":false,"dir":"/runtime/supervisor/plugins"},"observability":{"logs":{"logging-to-file":false},"usage":{"usage-statistics-enabled":true}}}`

func TestAdoptPostureAcceptsTheAdoptedDestination(t *testing.T) {
	adopt := adoptProofPosture()
	if !adopt.matches([]byte(adoptDestinationConfig)) {
		t.Fatal("adopted destination rejected")
	}
	// Both Adopt and New Managed allow non-core server fields such as
	// github-token and kv-store tuning under the 5 core invariants.
	adoptedServer := strings.Replace(adoptDestinationConfig, `"port":8317`, `"port":8317,"github-token":"ghp_example","kv-store":{"sync-mode":"batch","ttl-refresh-threshold":0.5}`, 1)
	if !adopt.matches([]byte(adoptedServer)) {
		t.Fatal("adopted destination with github-token and kv-store tuning rejected")
	}
	if !managedProofPosture.matches([]byte(adoptedServer)) {
		t.Fatal("managed posture rejected non-core server fields")
	}
	// The plugin switch is the operator's: the plugin page opens for an adopted
	// installation, so saving either value must leave the posture proven. What
	// stays pinned is the Supervisor directory and the closed key set.
	for _, enabled := range []string{"true", "false"} {
		document := strings.Replace(adoptDestinationConfig, `"enabled":false`, `"enabled":`+enabled, 1)
		if !adoptProofPosture().matches([]byte(document)) {
			t.Fatalf("adopted destination rejected the plugin switch %s", enabled)
		}
	}
	for _, enabled := range []string{"true", "false"} {
		document := strings.Replace(adoptDestinationConfig, `"logging-to-file":false`, `"logging-to-file":`+enabled, 1)
		if !adoptProofPosture().matches([]byte(document)) {
			t.Fatalf("adopted destination rejected logging-to-file %s", enabled)
		}
	}
	for name, host := range map[string]string{"ipv4": "127.0.0.1", "ipv6": "::1"} {
		native := strings.NewReplacer(
			`"host":"0.0.0.0"`, `"host":"`+host+`"`,
			`"allow-remote":true`, `"allow-remote":false`,
		).Replace(adoptDestinationConfig)
		if !adoptProofPosture().matches([]byte(native)) {
			t.Fatalf("adopted destination rejected native loopback (%s)", name)
		}
	}
	for name, body := range map[string]string{
		"plugins enabled with installed plugin config and store sources": strings.Replace(
			adoptDestinationConfig,
			`"enabled":false,"dir":"/runtime/supervisor/plugins"`,
			`"enabled":true,"dir":"/runtime/supervisor/plugins","configs":{"sample":{"enabled":true}},"store-sources":["https://plugins.example/index.json"]`,
			1,
		),
		"models root override": strings.Replace(
			adoptDestinationConfig,
			`"routing":`,
			`"models":{"catalog":"builtin","codex-catalog":"remote"},"routing":`,
			1,
		),
		"retained safe server settings and disabled discovery/tls/kv-store": strings.Replace(
			adoptDestinationConfig,
			`"port":8317`,
			`"port":8317,"server-id":"65788ebc-f409-4e5c-be25-e02a43497741","shutdown-timeout":30,"commercial-mode":true,"max-request-body-bytes":10485760,"trusted-proxies":["10.0.0.0/8"],"response-compression":{"enabled":true,"min-bytes":-1},"github-token":"ghp_example","discovery":{"service-type":"_ai-gateway._tcp","subtypes":["_chat-completions"]},"tls":{"enable":false},"kv-store":{"disabled":false}`,
			1,
		),
		"forward-compatible cpa 8.x extensions": strings.NewReplacer(
			`"port":8317`, `"port":8317,"read-header-timeout":"10s"`,
			`"routing":`, `"telemetry":{"enabled":false},"routing":`,
		).Replace(adoptDestinationConfig),
		"full cpa v8.0.55 migrated business config": strings.NewReplacer(
			`"port":8317`,
			`"port":8317,"commercial-mode":true,"max-request-body-bytes":8388608,"shutdown-timeout":15,"trusted-proxies":["10.0.0.0/8"],"response-compression":{"enabled":true,"min-bytes":1024},"github-token":"ghp_migrated","kv-store":{"disabled":true}`,
			`"auth-dir":"/runtime/supervisor/destination/auth"`,
			`"auth-dir":"/runtime/supervisor/destination/auth","auth-auto-refresh-workers":4,"providers":{"aistudio":{"ws-auth":true},"claude":{"oauth-include-create-api-key":false},"codex":{"live-media-relay":{"enabled":true,"ice-servers":[{"urls":["turn:relay.example:3478"],"username":"u","credential":"p"}]}}}`,
			`"enabled":false,"dir":"/runtime/supervisor/plugins"`,
			`"enabled":true,"dir":"/runtime/supervisor/plugins","configs":{"sample":{"enabled":true}},"store-sources":["https://plugins.example/index.json"],"store-auth":[{"host":"plugins.example","token":"tok"}]`,
			`"logging-to-file":false`,
			`"logging-to-file":false,"debug":true,"request-log":true`,
			`"routing":`,
			`"models":{"catalog":"https://models.example/catalog.json"},"quota-exceeded":{"switch-project":true},"credentials":{"concurrency":{"max-limit":100},"in-flight":{"snapshot-interval":"3s","stale-after":"15s"}},"requests":{"payload":{"replace":[{"models":[{"name":"*"}],"target":{"role":"system","all":true},"replacements":[{"pattern":"a","replacement":"b"}]}]}},"routing":`,
		).Replace(adoptDestinationConfig),
	} {
		if !adoptProofPosture().matches([]byte(body)) {
			t.Fatalf("allowed adopted configuration %q rejected", name)
		}
	}
}

// TestAdoptPostureAcceptsThePluginGroupTheOperatorSaves is the P1 regression: the
// plugin page writes `plugins.enabled` on an adopted installation, so a proof that
// pinned the recorded opt-in failed for every request after one save. Admission
// and the Key snapshot read the same posture, so both are proven here after the
// switch moves in either direction.
func TestAdoptPostureAcceptsThePluginGroupTheOperatorSaves(t *testing.T) {
	keys := []string{"source-key-one", "source-key-two"}
	list, _ := json.Marshal(keys)
	root := strings.Replace(adoptDestinationConfig, `"api-keys":[]`, `"api-keys":`+string(list), 1)
	var served atomic.Value
	served.Store(root)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v8/management/config":
			w.Write([]byte(served.Load().(string)))
		case "/v8/management/config/access/api-keys":
			json.NewEncoder(w).Encode(keys)
		case "/v8/management/config.yaml":
			w.Write([]byte("adopted exact YAML bytes"))
		default:
			t.Error("unexpected request")
		}
	}))
	defer server.Close()
	// The posture is resolved from the committed record, exactly as the default
	// profile installs it.
	transport := NewTransportForEndpoint(server.URL)
	transport.SetPostureSelector(func() (DestinationPosture, bool) { return PostureFor("adopt_existing") })
	// The recorded opt-in was `false`; the operator saves the plugin group on.
	served.Store(strings.Replace(root, `"enabled":false`, `"enabled":true`, 1))
	if snap, err := transport.KeySnapshot(t.Context(), testManagement()); err != nil || len(snap.Keys) != 2 {
		t.Fatalf("a saved plugin switch broke the adopted proof: %v %+v", err, snap)
	}
	// Installing a plugin writes `plugins.configs` (and optional `store-sources`).
	served.Store(strings.Replace(
		root,
		`"enabled":false,"dir":"/runtime/supervisor/plugins"`,
		`"enabled":true,"dir":"/runtime/supervisor/plugins","configs":{"sample":{"enabled":true}},"store-sources":["https://plugins.example/index.json"]`,
		1,
	))
	if snap, err := transport.KeySnapshot(t.Context(), testManagement()); err != nil || len(snap.Keys) != 2 {
		t.Fatalf("an installed plugin config broke the adopted proof: %v %+v", err, snap)
	}
	// And back off again.
	served.Store(root)
	if snap, err := transport.KeySnapshot(t.Context(), testManagement()); err != nil || len(snap.Keys) != 2 {
		t.Fatalf("the recorded switch broke the adopted proof: %v %+v", err, snap)
	}
}

func TestAdoptPostureRefusesCoreInvariantViolations(t *testing.T) {
	for name, tc := range map[string]struct {
		body      string
		wantField string
	}{
		"missing management": {
			body:      strings.Replace(adoptDestinationConfig, `"management":`, `"unused":`, 1),
			wantField: "management",
		},
		"plaintext secret": {
			body:      strings.Replace(adoptDestinationConfig, `"$2a$10$abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXY12"`, `"plaintext-management-key"`, 1),
			wantField: "management.secret-key",
		},
		"control panel enabled": {
			body:      strings.Replace(adoptDestinationConfig, `"disable-control-panel":true`, `"disable-control-panel":false`, 1),
			wantField: "management.disable-control-panel",
		},
		"auto update panel enabled": {
			body:      strings.Replace(adoptDestinationConfig, `"disable-auto-update-panel":true`, `"disable-auto-update-panel":false`, 1),
			wantField: "management.disable-auto-update-panel",
		},
		"remote disabled on wildcard host": {
			body:      strings.Replace(adoptDestinationConfig, `"allow-remote":true`, `"allow-remote":false`, 1),
			wantField: "management.allow-remote",
		},
		"loopback host with allow-remote true": {
			body:      strings.Replace(adoptDestinationConfig, `"host":"0.0.0.0"`, `"host":"127.0.0.1"`, 1),
			wantField: "management.allow-remote",
		},
		"non-canonical loopback 127.0.0.2": {
			body: strings.NewReplacer(
				`"host":"0.0.0.0"`, `"host":"127.0.0.2"`,
				`"allow-remote":true`, `"allow-remote":false`,
			).Replace(adoptDestinationConfig),
			wantField: "server.host",
		},
		"server port moved": {
			body:      strings.Replace(adoptDestinationConfig, `"port":8317`, `"port":8318`, 1),
			wantField: "server.port",
		},
		"foreign plugin dir": {
			body:      strings.Replace(adoptDestinationConfig, `"/runtime/supervisor/plugins"`, `"/tmp/plugins"`, 1),
			wantField: "plugins.dir",
		},
		"foreign auth dir": {
			body:      strings.Replace(adoptDestinationConfig, `"/runtime/supervisor/destination/auth"`, `"/tmp/auth"`, 1),
			wantField: "oauth.auth-dir",
		},
		"foreign version": {
			body:      strings.Replace(adoptDestinationConfig, `"config-version":8`, `"config-version":7`, 1),
			wantField: "config-version",
		},
		"non-object document": {
			body:      `[]`,
			wantField: "config-version",
		},
		"server tls enabled": {
			body:      strings.Replace(adoptDestinationConfig, `"port":8317`, `"port":8317,"tls":{"enable":true}`, 1),
			wantField: "server.tls.enable",
		},
		"server kv-store custom path": {
			body:      strings.Replace(adoptDestinationConfig, `"port":8317`, `"port":8317,"kv-store":{"path":"/tmp/kv.db"}`, 1),
			wantField: "server.kv-store.path",
		},
		"management non-bool allow-remote": {
			body:      strings.Replace(adoptDestinationConfig, `"allow-remote":true`, `"allow-remote":"true"`, 1),
			wantField: "management.allow-remote",
		},
		"missing access.api-keys": {
			body:      strings.Replace(adoptDestinationConfig, `"access":{"api-keys":[]}`, `"access":{}`, 1),
			wantField: "access.api-keys",
		},
		"plugin dir suffix under temp prefix": {
			body:      strings.Replace(adoptDestinationConfig, `"dir":"/runtime/supervisor/plugins"`, `"dir":"/tmp/x/supervisor/plugins"`, 1),
			wantField: "plugins.dir",
		},
		"oauth auth dir suffix under temp prefix": {
			body:      strings.Replace(adoptDestinationConfig, `"auth-dir":"/runtime/supervisor/destination/auth"`, `"auth-dir":"/tmp/x/destination/auth"`, 1),
			wantField: "oauth.auth-dir",
		},
		"oauth auth dir supervisor suffix under temp prefix": {
			body:      strings.Replace(adoptDestinationConfig, `"auth-dir":"/runtime/supervisor/destination/auth"`, `"auth-dir":"/tmp/x/supervisor/destination/auth"`, 1),
			wantField: "oauth.auth-dir",
		},
		"gateway destination auth under /runtime": {
			body:      strings.Replace(adoptDestinationConfig, `"auth-dir":"/runtime/supervisor/destination/auth"`, `"auth-dir":"/runtime/gateway/destination/auth"`, 1),
			wantField: "oauth.auth-dir",
		},
		"gateway destination auth under /data/runtime": {
			body:      strings.Replace(adoptDestinationConfig, `"auth-dir":"/runtime/supervisor/destination/auth"`, `"auth-dir":"/data/runtime/gateway/destination/auth"`, 1),
			wantField: "oauth.auth-dir",
		},
	} {
		ok, field, reason := adoptProofPosture().diagnose([]byte(tc.body))
		if ok {
			t.Fatalf("%s permitted", name)
		}
		if field != tc.wantField || reason == "" {
			t.Fatalf("%s diagnose = (%v, %q, %q), want field %q", name, ok, field, reason, tc.wantField)
		}
	}
}

func TestAdoptPostureCarriesTheSourceKeyList(t *testing.T) {
	keys := []string{"source-key-one", "source-key-two", "source-key-three"}
	list, _ := json.Marshal(keys)
	root := strings.Replace(adoptDestinationConfig, `"api-keys":[]`, `"api-keys":`+string(list), 1)
	if !adoptProofPosture().matches([]byte(root)) {
		t.Fatal("adopted key list rejected")
	}
	// Both Adopt and New Managed accept custom-length keys, while adopted-only
	// short/template keys remain accepted by Adopt and refused by New Managed.
	if !adoptProofPosture().validKeys(keys) {
		t.Fatal("adopted key policy refused a source list")
	}
	adoptedOnly := []string{"src-1", "src-2", "your-api-key-1"}
	if !adoptProofPosture().validKeys(adoptedOnly) {
		t.Fatal("adopted key policy refused adopted-only source keys")
	}
	if managedProofPosture.validKeys(adoptedOnly) {
		t.Fatal("managed key policy accepted adopted-only keys")
	}
	largeList := make([]string, 0, 150)
	for i := range 150 {
		largeList = append(largeList, "source-key-extra-"+strings.Repeat("x", 4)+string(rune('0'+i%10))+strings.Repeat("y", i%7)+"-"+strings.Repeat("z", 1+i/10))
	}
	if !adoptProofPosture().validKeys(largeList) {
		t.Fatal("adopted key policy refused a 150-key source list")
	}
	for name, list := range map[string][]string{
		"empty":         nil,
		"duplicate":     {"a", "a"},
		"not printable": {"a b"},
	} {
		if adoptProofPosture().validKeys(list) {
			t.Fatalf("%s list permitted", name)
		}
	}
}

// TestProveAdoptedDestinationRunsTheProductionRules is the step-3 regression: the
// exported proof the real-CPA harness runs is `KeySnapshot`, so it refuses every
// document the product refuses — not just the record-independent subset a
// harness-local matcher once applied.
func TestProveAdoptedDestinationRunsTheProductionRules(t *testing.T) {
	keys := []string{"source-key-one", "source-key-two"}
	list, _ := json.Marshal(keys)
	root := strings.Replace(adoptDestinationConfig, `"api-keys":[]`, `"api-keys":`+string(list), 1)
	var served atomic.Value
	served.Store(root)
	yaml := "adopted exact YAML bytes"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testManagement() {
			t.Error("wrong authority")
		}
		switch r.URL.Path {
		case "/v8/management/config":
			w.Write([]byte(served.Load().(string)))
		case "/v8/management/config/access/api-keys":
			json.NewEncoder(w).Encode(keys)
		case "/v8/management/config.yaml":
			w.Write([]byte(yaml))
		default:
			t.Error("unexpected request")
		}
	}))
	defer server.Close()
	if got, err := ProveAdoptedDestination(t.Context(), server.URL, testManagement()); err != nil || len(got) != 2 {
		t.Fatalf("the adopted destination did not prove: %v %v", got, err)
	}
	served.Store(strings.Replace(root, `"logging-to-file":false`, `"logging-to-file":true`, 1))
	if got, err := ProveAdoptedDestination(t.Context(), server.URL, testManagement()); err != nil || len(got) != 2 {
		t.Fatalf("the adopted destination with file logging enabled did not prove: %v %v", got, err)
	}
	served.Store(strings.Replace(root, `"/runtime/supervisor/plugins"`, `"/runtime/gateway/plugins"`, 1))
	if got, err := ProveAdoptedDestination(t.Context(), server.URL, testManagement()); err != nil || len(got) != 2 {
		t.Fatalf("the adopted destination with canonical gateway plugins dir did not prove: %v %v", got, err)
	}
	served.Store(root)
	for name, document := range map[string]string{
		// Core invariant violations refused by the production proof.
		"loopback host":                   strings.Replace(root, `"host":"0.0.0.0"`, `"host":"127.0.0.1"`, 1),
		"panel enabled":                   strings.Replace(root, `"disable-control-panel":true`, `"disable-control-panel":false`, 1),
		"foreign auth":                    strings.Replace(root, `"/runtime/supervisor/destination/auth"`, `"/runtime/gateway/auth"`, 1),
		"gateway destination auth":        strings.Replace(root, `"/runtime/supervisor/destination/auth"`, `"/runtime/gateway/destination/auth"`, 1),
		"same suffix temp auth":           strings.Replace(root, `"/runtime/supervisor/destination/auth"`, `"/tmp/x/supervisor/destination/auth"`, 1),
		"foreign plugins":                 strings.Replace(root, `"/runtime/supervisor/plugins"`, `"/tmp/plugins"`, 1),
		"same suffix temp plugin":         strings.Replace(root, `"/runtime/supervisor/plugins"`, `"/tmp/x/supervisor/plugins"`, 1),
		"same suffix temp gateway plugin": strings.Replace(root, `"/runtime/supervisor/plugins"`, `"/tmp/x/gateway/plugins"`, 1),
		"port moved":                      strings.Replace(root, `"port":8317`, `"port":8318`, 1),
		"kv-store custom path":            strings.Replace(root, `"port":8317`, `"port":8317,"kv-store":{"path":"/tmp/kv.db"}`, 1),
	} {
		served.Store(document)
		if _, err := ProveAdoptedDestination(t.Context(), server.URL, testManagement()); err == nil {
			t.Fatalf("%s proved the adopted destination", name)
		}
	}
	// The advertised key list is the same one the document carries, because the
	// production proof compares them.
	served.Store(root)
	if _, err := ProveAdoptedDestination(t.Context(), server.URL, testManagement()); err != nil {
		t.Fatal(err)
	}
	customSupRoot := filepath.ToSlash(filepath.Join(t.TempDir(), "supervisor"))
	served.Store(strings.NewReplacer(
		`"/runtime/supervisor/destination/auth"`, `"`+customSupRoot+`/destination/auth"`,
		`"/runtime/supervisor/plugins"`, `"`+customSupRoot+`/plugins"`,
	).Replace(root))
	if _, err := ProveAdoptedDestination(t.Context(), server.URL, testManagement()); err == nil {
		t.Fatal("default Supervisor roots proved an unconfigured temporary Supervisor root")
	}
	if got, err := ProveAdoptedDestination(t.Context(), server.URL, testManagement(), customSupRoot); err != nil || len(got) != 2 {
		t.Fatalf("configured isolated Supervisor root did not prove adopted destination: %v %v", got, err)
	}
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v8/management/config":
			w.Write([]byte(root))
		case "/v8/management/config/access/api-keys":
			json.NewEncoder(w).Encode([]string{"source-key-one", "source-key-three"})
		case "/v8/management/config.yaml":
			w.Write([]byte(yaml))
		}
	}))
	defer other.Close()
	if _, err := ProveAdoptedDestination(t.Context(), other.URL, testManagement()); err == nil {
		t.Fatal("a destination whose advertised keys differ from its document proved")
	}
}

// TestPostureFollowsTheCommittedStrategy proves the selector is the only source
// of the posture: the transport never assumes the New Managed template, and a
// strategy it does not own is refused rather than proven.
func TestPostureFollowsTheCommittedStrategy(t *testing.T) {
	if _, ok := PostureFor("connect_external"); ok {
		t.Fatal("external answered by the Manager-owned posture")
	}
	if _, ok := PostureFor(""); ok {
		t.Fatal("unselected strategy answered")
	}
	if v, ok := PostureFor("new_managed"); !ok || v.Adopt {
		t.Fatal("new managed posture not resolved")
	}
	if v, ok := PostureFor("adopt_existing"); !ok || !v.Adopt {
		t.Fatal("adopt posture not resolved")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer srv.Close()
	transport := &Transport{client: srv.Client(), endpoint: srv.URL, posture: managedProofPosture}
	// A selector that cannot answer refuses: it never degrades to the template.
	transport.SetPostureSelector(func() (DestinationPosture, bool) { return DestinationPosture{}, false })
	if _, err := transport.KeySnapshot(t.Context(), testManagement()); err == nil {
		t.Fatal("refusing selector proved a destination")
	}
}

// TestKeySnapshotProvesTheAdoptedDestination is the step's real proof: an
// authenticated read of a destination shaped like an adopted source — short
// opaque source keys and extra root sections — proves under the Adopt posture
// and fails under the New Managed one.
func TestKeySnapshotProvesTheAdoptedDestination(t *testing.T) {
	keys := []string{"src-1", "src-2", "src-3"}
	list, _ := json.Marshal(keys)
	root := strings.Replace(adoptDestinationConfig, `"api-keys":[]`, `"api-keys":`+string(list), 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testManagement() {
			t.Error("wrong authority")
		}
		switch r.URL.Path {
		case "/v8/management/config":
			w.Write([]byte(root))
		case "/v8/management/config/access/api-keys":
			json.NewEncoder(w).Encode(keys)
		case "/v8/management/config.yaml":
			w.Write([]byte("adopted exact YAML bytes"))
		default:
			t.Error("unexpected request")
		}
	}))
	defer server.Close()
	transport := NewTransportForEndpoint(server.URL)
	transport.SetPostureSelector(func() (DestinationPosture, bool) { return PostureFor("adopt_existing") })
	got, err := transport.KeySnapshot(t.Context(), testManagement())
	if err != nil || len(got.SourceSHA256) != 64 || len(got.Keys) != 3 {
		t.Fatalf("adopted destination not proven: %v %+v", err, got)
	}
	// New Managed with three keys still fails: the posture is selected by the
	// strategy, not by the document's shape.
	transport.SetPostureSelector(func() (DestinationPosture, bool) { return PostureFor("new_managed") })
	if _, err = transport.KeySnapshot(t.Context(), testManagement()); err == nil {
		t.Fatal("new managed posture accepted an adopted destination")
	}
}

func TestAdoptPostureAllowsNonCorePluginsObservabilityAndExtraAccessKeys(t *testing.T) {
	doc := strings.NewReplacer(
		`"enabled":false,"dir":"/runtime/supervisor/plugins"`,
		`"enabled":true,"dir":"/runtime/supervisor/plugins","store-sources":["http://registry.internal/registry.json"],"store-auth":[{"match":"http://registry.internal/","allow-insecure":true}],"configs":{"sample-provider":{"enabled":true}},"future-field":null`,
		`"api-keys":[]`,
		`"api-keys":[],"extra-access-option":true`,
		`"port":8317`,
		`"port":8317,"kv-store":{"sync-mode":"batch","sync-interval":"5s","ttl-refresh-threshold":0.5,"path":""}`,
	).Replace(adoptDestinationConfig)
	if ok, field, reason := adoptProofPosture().diagnose([]byte(doc)); !ok {
		t.Fatalf("adopt posture rejected benign non-core fields: field=%q reason=%q", field, reason)
	}
}
