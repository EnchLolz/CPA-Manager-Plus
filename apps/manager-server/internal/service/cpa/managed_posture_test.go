package cpa

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The default new_managed destination template: 0.0.0.0 with a child identity,
// remote management, usage statistics, the Supervisor-owned auth directory and
// a bcrypt management digest CPA wrote back at first startup.
const managedDestinationConfig = `{"config-version":8,"server":{"host":"0.0.0.0","port":8317},"management":{"allow-remote":true,"secret-key":"$2a$10$abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXY12","disable-control-panel":true,"disable-auto-update-panel":true},"access":{"api-keys":[]},"oauth":{"auth-dir":"/runtime/supervisor/destination/auth"},"plugins":{"enabled":false,"dir":"/runtime/supervisor/plugins"},"observability":{"logs":{"logging-to-file":false},"usage":{"usage-statistics-enabled":true}}}`

func TestManagedPostureAllowsOperatorEditsWhileEnforcingSecurityInvariants(t *testing.T) {
	if !managedProofPosture.matches([]byte(managedDestinationConfig)) {
		t.Fatal("managed destination template rejected")
	}
	if privateProofPosture.matches([]byte(managedDestinationConfig)) {
		t.Fatal("private seed posture accepted the managed destination")
	}

	allowedTests := []struct {
		name string
		body string
	}{
		{
			name: "plugins enabled",
			body: strings.Replace(managedDestinationConfig, `"enabled":false`, `"enabled":true`, 1),
		},
		{
			name: "canonical gateway plugins dir under /runtime",
			body: strings.Replace(managedDestinationConfig, `"dir":"/runtime/supervisor/plugins"`, `"dir":"/runtime/gateway/plugins"`, 1),
		},
		{
			name: "canonical gateway plugins dir under /data/runtime",
			body: strings.Replace(managedDestinationConfig, `"dir":"/runtime/supervisor/plugins"`, `"dir":"/data/runtime/gateway/plugins"`, 1),
		},
		{
			name: "plugins enabled with installed plugin config and store sources",
			body: strings.Replace(
				managedDestinationConfig,
				`"enabled":false,"dir":"/runtime/supervisor/plugins"`,
				`"enabled":true,"dir":"/runtime/gateway/plugins","configs":{"sample":{"enabled":true}},"store-sources":["https://plugins.example.com/index.json"]`,
				1,
			),
		},
		{
			name: "native loopback ipv4",
			body: strings.NewReplacer(
				`"host":"0.0.0.0"`, `"host":"127.0.0.1"`,
				`"allow-remote":true`, `"allow-remote":false`,
			).Replace(managedDestinationConfig),
		},
		{
			name: "native loopback ipv6",
			body: strings.NewReplacer(
				`"host":"0.0.0.0"`, `"host":"::1"`,
				`"allow-remote":true`, `"allow-remote":false`,
			).Replace(managedDestinationConfig),
		},
		{
			name: "openai compatibility provider in api-keys",
			body: strings.Replace(
				managedDestinationConfig,
				`"access":{"api-keys":[]}`,
				`"access":{"api-keys":[]},"api-keys":{"openai-compatibility":[{"name":"mock-openai","base-url":"http://127.0.0.1:38339/v1","keys":[{"api-key":"sk-mock-upstream"}],"models":[{"name":"gpt-4o-mini"}]}]}`,
				1,
			),
		},
		{
			name: "multiple provider families in api-keys",
			body: strings.Replace(
				managedDestinationConfig,
				`"access":{"api-keys":[]}`,
				`"access":{"api-keys":[]},"api-keys":{"claude":[{"name":"claude-1","keys":[{"api-key":"sk-ant-test"}]}],"gemini":[{"name":"gem-1","keys":[{"api-key":"AIza-test"}]}]}`,
				1,
			),
		},
		{
			name: "gateway config groups routing requests upstream client multimedia",
			body: strings.Replace(
				managedDestinationConfig,
				`"access":{"api-keys":[]}`,
				`"access":{"api-keys":[]},"routing":{"strategy":"round-robin","retry":{"request-retry":2},"cooldown":{"disable-cooling":false}},"requests":{"proxy-url":"http://127.0.0.1:8080","passthrough-headers":true,"streaming":{"keepalive-seconds":15},"payload":{"filter":[{"models":[{"name":"*"}],"params":["metadata"]}]}},"upstream":{"codex":{"response-steering":true},"claude":{"disable-claude-cloak-mode":true},"xai":{"inject-x-search":false}},"client":{"codex":{"enable-apply-patch":true}},"multimedia":{"disable-image-generation":"false"}`,
				1,
			),
		},
		{
			name: "oauth model alias and excluded models keeping supervisor auth-dir",
			body: strings.Replace(
				managedDestinationConfig,
				`"oauth":{"auth-dir":"/runtime/supervisor/destination/auth"}`,
				`"oauth":{"auth-dir":"/data/runtime/supervisor/destination/auth","auth-auto-refresh-workers":2,"model-alias":{"codex":[{"name":"gpt-5","alias":"codex-main"}]},"excluded-models":{"codex":["legacy-model"]},"providers":{"aistudio":{"ws-auth":true}}}`,
				1,
			),
		},
		{
			name: "observability debug and request-log keeping stdout and usage queue",
			body: strings.Replace(
				managedDestinationConfig,
				`"observability":{"logs":{"logging-to-file":false},"usage":{"usage-statistics-enabled":true}}`,
				`"observability":{"logs":{"logging-to-file":false,"debug":true,"request-log":true},"usage":{"usage-statistics-enabled":true,"redis-usage-queue-retention-seconds":120},"pprof":{"enable":false}}`,
				1,
			),
		},
		{
			name: "logging to file enabled",
			body: strings.Replace(managedDestinationConfig, `"logging-to-file":false`, `"logging-to-file":true`, 1),
		},
		{
			name: "logging to file enabled with size and error file retention limits",
			body: strings.Replace(
				managedDestinationConfig,
				`"observability":{"logs":{"logging-to-file":false},"usage":{"usage-statistics-enabled":true}}`,
				`"observability":{"logs":{"logging-to-file":true,"debug":true,"request-log":true,"logs-max-total-size-mb":256,"error-logs-max-files":20},"usage":{"usage-statistics-enabled":true,"redis-usage-queue-retention-seconds":120},"pprof":{"enable":false}}`,
				1,
			),
		},
		{
			name: "optional models credentials and quota-exceeded sections",
			body: strings.Replace(
				managedDestinationConfig,
				`"access":{"api-keys":[]}`,
				`"access":{"api-keys":[]},"models":{"openai":{"source":"builtin"}},"credentials":{"in-flight":{"enabled":true}},"quota-exceeded":{"switch-project":true}`,
				1,
			),
		},
		{
			name: "cpa SaveConfigPreserveComments rewrite with disabled server discovery and defaults",
			body: `{"config-version":8,"plugins":{"dir":"/data/runtime/supervisor/plugins","enabled":false},"access":{"api-keys":[]},"server":{"host":"127.0.0.1","port":8317,"discovery":{"service-type":"_ai-gateway._tcp","subtypes":["_chat-completions","_responses","_messages","_generate-content","_interactions"]}},"management":{"allow-remote":false,"secret-key":"$2a$10$SO5RdGiOYIGOuA3sHAWDouh0VHJ7Lx6FqoP3XHRyNGLGlMEodr2ga","disable-control-panel":true,"disable-auto-update-panel":true},"oauth":{"auth-dir":"/data/runtime/supervisor/destination/auth","providers":{"aistudio":{"ws-auth":true}}},"observability":{"logs":{"logging-to-file":false},"usage":{"usage-statistics-enabled":true,"redis-usage-queue-retention-seconds":60}},"credentials":{"concurrency":{"max-limit":1000000},"in-flight":{"snapshot-interval":"2s"}},"routing":{"cooldown":{"disable-cooling":false},"retry":{"request-retry":0}},"api-keys":{"openai-compatibility":[{"name":"mock-fixa1","base-url":"http://host.docker.internal:38339/v1","models":[{"name":"gpt-4.1-mini"}],"keys":[{"api-key":"sk-mock-fixa1"}]}]}}`,
		},
		{
			name: "cpa 8.1.5 server-id shutdown-timeout and source-editor server settings",
			body: strings.Replace(
				managedDestinationConfig,
				`"port":8317`,
				`"port":8317,"server-id":"65788ebc-f409-4e5c-be25-e02a43497741","shutdown-timeout":30,"commercial-mode":true,"max-request-body-bytes":10485760,"trusted-proxies":["10.0.0.0/8"],"response-compression":{"enabled":true,"min-bytes":-1},"kv-store":{"disabled":false}`,
				1,
			),
		},
		{
			name: "forward-compatible cpa 8.x minor-release non-sensitive extensions",
			body: strings.NewReplacer(
				`"port":8317`, `"port":8317,"server-id":"65788ebc-f409-4e5c-be25-e02a43497741","read-header-timeout":"10s"`,
				`"auth-dir":"/runtime/supervisor/destination/auth"`, `"auth-dir":"/runtime/supervisor/destination/auth","token-refresh-skew":"5m"`,
				`"logging-to-file":false`, `"logging-to-file":false,"logs-max-age-days":7`,
				`"usage-statistics-enabled":true`, `"usage-statistics-enabled":true,"usage-flush-interval-ms":500`,
				`"access":{"api-keys":[]}`, `"access":{"api-keys":[]},"telemetry":{"enabled":false,"interval":"30s"}`,
			).Replace(managedDestinationConfig),
		},
		{
			name: "server kv-store tuning and empty or null path",
			body: strings.Replace(
				managedDestinationConfig,
				`"port":8317`,
				`"port":8317,"kv-store":{"disabled":false,"sync-mode":"batch","sync-interval":"5s","ttl-refresh-threshold":0.5,"path":""}`,
				1,
			),
		},
		{
			name: "server kv-store null path and null tls enable",
			body: strings.Replace(
				managedDestinationConfig,
				`"port":8317`,
				`"port":8317,"kv-store":{"path":null,"sync-mode":"periodic"},"tls":{"enable":null}`,
				1,
			),
		},
		{
			name: "server kv-store null and tls null",
			body: strings.Replace(
				managedDestinationConfig,
				`"port":8317`,
				`"port":8317,"kv-store":null,"tls":null`,
				1,
			),
		},
		{
			name: "benign extra access keys and future null values",
			body: strings.NewReplacer(
				`"port":8317`, `"port":8317,"github-token":"ghp_example","discovery":{"enabled":true},"custom-note":null`,
				`"api-keys":[]`, `"api-keys":[],"future-rate-limit":null,"extra":true`,
				`"enabled":false`, `"enabled":false,"auth-revision":2,"future-plugin-flag":true`,
				`"disable-auto-update-panel":true`, `"disable-auto-update-panel":true,"future-mgmt-flag":null`,
			).Replace(managedDestinationConfig),
		},
		{
			name: "observability absent or customized",
			body: strings.Replace(
				managedDestinationConfig,
				`,"observability":{"logs":{"logging-to-file":false},"usage":{"usage-statistics-enabled":true}}`,
				`,"future-root":{"nested":null}`,
				1,
			),
		},
	}
	for _, tc := range allowedTests {
		t.Run("allow/"+tc.name, func(t *testing.T) {
			if !managedProofPosture.matches([]byte(tc.body)) {
				t.Fatalf("allowed managed edit %q was rejected", tc.name)
			}
		})
	}

	rejectedTests := []struct {
		name      string
		body      string
		wantField string
	}{
		{
			name:      "non-object document",
			body:      `[]`,
			wantField: "config-version",
		},
		{
			name:      "unsupported config-version",
			body:      strings.Replace(managedDestinationConfig, `"config-version":8`, `"config-version":7`, 1),
			wantField: "config-version",
		},
		{
			name:      "missing config-version",
			body:      strings.Replace(managedDestinationConfig, `"config-version":8,`, ``, 1),
			wantField: "config-version",
		},
		{
			name:      "control panel enabled",
			body:      strings.Replace(managedDestinationConfig, `"disable-control-panel":true`, `"disable-control-panel":false`, 1),
			wantField: "management.disable-control-panel",
		},
		{
			name:      "auto update panel enabled",
			body:      strings.Replace(managedDestinationConfig, `"disable-auto-update-panel":true`, `"disable-auto-update-panel":false`, 1),
			wantField: "management.disable-auto-update-panel",
		},
		{
			name:      "plaintext management secret",
			body:      strings.Replace(managedDestinationConfig, `"$2a$10$abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXY12"`, `"plaintext-management-key"`, 1),
			wantField: "management.secret-key",
		},
		{
			name:      "missing management secret",
			body:      strings.Replace(managedDestinationConfig, `"secret-key":"$2a$10$abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXY12",`, ``, 1),
			wantField: "management.secret-key",
		},
		{
			name:      "server port changed",
			body:      strings.Replace(managedDestinationConfig, `"port":8317`, `"port":9000`, 1),
			wantField: "server.port",
		},
		{
			name:      "loopback host with remote management enabled",
			body:      strings.Replace(managedDestinationConfig, `"host":"0.0.0.0"`, `"host":"127.0.0.1"`, 1),
			wantField: "management.allow-remote",
		},
		{
			name:      "wildcard host with remote management disabled",
			body:      strings.Replace(managedDestinationConfig, `"allow-remote":true`, `"allow-remote":false`, 1),
			wantField: "management.allow-remote",
		},
		{
			name: "non-canonical loopback 127.0.0.2",
			body: strings.NewReplacer(
				`"host":"0.0.0.0"`, `"host":"127.0.0.2"`,
				`"allow-remote":true`, `"allow-remote":false`,
			).Replace(managedDestinationConfig),
			wantField: "server.host",
		},
		{
			name:      "server tls enabled",
			body:      strings.Replace(managedDestinationConfig, `"port":8317`, `"port":8317,"tls":{"enable":true}`, 1),
			wantField: "server.tls.enable",
		},
		{
			name:      "server tls non-bool enable",
			body:      strings.Replace(managedDestinationConfig, `"port":8317`, `"port":8317,"tls":{"enable":"true"}`, 1),
			wantField: "server.tls.enable",
		},
		{
			name:      "server kv-store non-empty path",
			body:      strings.Replace(managedDestinationConfig, `"port":8317`, `"port":8317,"kv-store":{"path":"/tmp/kv.db"}`, 1),
			wantField: "server.kv-store.path",
		},
		{
			name:      "server kv-store non-string path",
			body:      strings.Replace(managedDestinationConfig, `"port":8317`, `"port":8317,"kv-store":{"path":123}`, 1),
			wantField: "server.kv-store.path",
		},
		{
			name:      "server kv-store non-object string",
			body:      strings.Replace(managedDestinationConfig, `"port":8317`, `"port":8317,"kv-store":"/tmp/kv.db"`, 1),
			wantField: "server.kv-store",
		},
		{
			name:      "server kv-store non-object number",
			body:      strings.Replace(managedDestinationConfig, `"port":8317`, `"port":8317,"kv-store":123`, 1),
			wantField: "server.kv-store",
		},
		{
			name:      "server kv-store non-object array",
			body:      strings.Replace(managedDestinationConfig, `"port":8317`, `"port":8317,"kv-store":[]`, 1),
			wantField: "server.kv-store",
		},
		{
			name:      "plugin dir outside supervisor root",
			body:      strings.Replace(managedDestinationConfig, `"dir":"/runtime/supervisor/plugins"`, `"dir":"/tmp/plugins"`, 1),
			wantField: "plugins.dir",
		},
		{
			name:      "plugin dir traversal",
			body:      strings.Replace(managedDestinationConfig, `"dir":"/runtime/supervisor/plugins"`, `"dir":"/runtime/gateway/x/../supervisor/plugins"`, 1),
			wantField: "plugins.dir",
		},
		{
			name:      "plugin dir not supervisor root",
			body:      strings.Replace(managedDestinationConfig, `"dir":"/runtime/supervisor/plugins"`, `"dir":"/runtime/gateway/plugins/sub"`, 1),
			wantField: "plugins.dir",
		},
		{
			name:      "plugin dir suffix under arbitrary temp prefix",
			body:      strings.Replace(managedDestinationConfig, `"dir":"/runtime/supervisor/plugins"`, `"dir":"/tmp/x/supervisor/plugins"`, 1),
			wantField: "plugins.dir",
		},
		{
			name:      "plugin dir suffix under arbitrary temp prefix (gateway)",
			body:      strings.Replace(managedDestinationConfig, `"dir":"/runtime/supervisor/plugins"`, `"dir":"/tmp/x/gateway/plugins"`, 1),
			wantField: "plugins.dir",
		},
		{
			name:      "plugin dir unclean repeated slash",
			body:      strings.Replace(managedDestinationConfig, `"dir":"/runtime/supervisor/plugins"`, `"dir":"/runtime//supervisor/plugins"`, 1),
			wantField: "plugins.dir",
		},
		{
			name:      "plugin dir missing",
			body:      strings.Replace(managedDestinationConfig, `,"dir":"/runtime/supervisor/plugins"`, ``, 1),
			wantField: "plugins.dir",
		},
		{
			name:      "foreign oauth auth dir",
			body:      strings.Replace(managedDestinationConfig, `"auth-dir":"/runtime/supervisor/destination/auth"`, `"auth-dir":"/tmp/auth"`, 1),
			wantField: "oauth.auth-dir",
		},
		{
			name:      "bootstrap oauth auth dir",
			body:      strings.Replace(managedDestinationConfig, `"auth-dir":"/runtime/supervisor/destination/auth"`, `"auth-dir":"/runtime/gateway/auth"`, 1),
			wantField: "oauth.auth-dir",
		},
		{
			name:      "gateway destination auth dir under /runtime",
			body:      strings.Replace(managedDestinationConfig, `"auth-dir":"/runtime/supervisor/destination/auth"`, `"auth-dir":"/runtime/gateway/destination/auth"`, 1),
			wantField: "oauth.auth-dir",
		},
		{
			name:      "gateway destination auth dir under /data/runtime",
			body:      strings.Replace(managedDestinationConfig, `"auth-dir":"/runtime/supervisor/destination/auth"`, `"auth-dir":"/data/runtime/gateway/destination/auth"`, 1),
			wantField: "oauth.auth-dir",
		},
		{
			name:      "oauth auth dir traversal",
			body:      strings.Replace(managedDestinationConfig, `"auth-dir":"/runtime/supervisor/destination/auth"`, `"auth-dir":"/runtime/supervisor/x/../destination/auth"`, 1),
			wantField: "oauth.auth-dir",
		},
		{
			name:      "oauth auth dir suffix under arbitrary temp prefix",
			body:      strings.Replace(managedDestinationConfig, `"auth-dir":"/runtime/supervisor/destination/auth"`, `"auth-dir":"/tmp/x/destination/auth"`, 1),
			wantField: "oauth.auth-dir",
		},
		{
			name:      "oauth auth dir supervisor suffix under arbitrary temp prefix",
			body:      strings.Replace(managedDestinationConfig, `"auth-dir":"/runtime/supervisor/destination/auth"`, `"auth-dir":"/tmp/x/supervisor/destination/auth"`, 1),
			wantField: "oauth.auth-dir",
		},
		{
			name:      "oauth auth dir unclean repeated slash",
			body:      strings.Replace(managedDestinationConfig, `"auth-dir":"/runtime/supervisor/destination/auth"`, `"auth-dir":"/runtime/supervisor//destination/auth"`, 1),
			wantField: "oauth.auth-dir",
		},
		{
			name:      "unblanked client key in pre-install seed check",
			body:      strings.Replace(managedDestinationConfig, `"api-keys":[]`, `"api-keys":["cpamp_sk_`+strings.Repeat("a", 64)+`"]`, 1),
			wantField: "access.api-keys",
		},
		{
			name:      "missing access.api-keys",
			body:      strings.Replace(managedDestinationConfig, `"access":{"api-keys":[]}`, `"access":{}`, 1),
			wantField: "access.api-keys",
		},
	}
	for _, tc := range rejectedTests {
		t.Run("reject/"+tc.name, func(t *testing.T) {
			ok, field, reason := managedProofPosture.diagnose([]byte(tc.body))
			if ok {
				t.Fatalf("unsafe managed edit %q was permitted", tc.name)
			}
			if field != tc.wantField || reason == "" {
				t.Fatalf("diagnose(%q) = (%v, %q, %q), want field %q with non-empty reason", tc.name, ok, field, reason, tc.wantField)
			}
		})
	}

	keyOne := "cpamp_sk_" + strings.Repeat("a", 64)
	keyTwo := "cpamp_sk_" + strings.Repeat("b", 64)
	keyThree := "cpamp_sk_" + strings.Repeat("c", 64)
	installKey := "sk-" + strings.Repeat("Z", 64)
	// The product keeps every client key the operator holds: nothing counts them,
	// so both canonical shapes and a list far past the retired 128-entry
	// boundary must stay accepted.
	manyKeys := make([]string, 0, 200)
	for index := range 200 {
		manyKeys = append(manyKeys, fmt.Sprintf("cpamp_sk_%064x", index+1))
	}
	allowedKeyLists := []struct {
		name string
		keys []string
	}{
		{name: "single canonical key", keys: []string{keyOne}},
		{name: "replacement pair of canonical keys", keys: []string{keyOne, keyTwo}},
		{name: "three canonical keys", keys: []string{keyOne, keyTwo, keyThree}},
		{name: "both canonical key shapes", keys: []string{keyOne, installKey}},
		{name: "two hundred canonical keys", keys: manyKeys},
		{name: "valid custom client key", keys: []string{"sk-user-defined"}},
		{name: "boundary 8-char custom key", keys: []string{"12345678"}},
		{name: "boundary 256-char custom key", keys: []string{strings.Repeat("x", 256)}},
		{name: "canonical and custom mix", keys: []string{keyOne, "custom_client_key_01"}},
	}
	for _, tc := range allowedKeyLists {
		if !managedProofPosture.validKeys(tc.keys) {
			t.Fatalf("valid managed client keys %q rejected", tc.name)
		}
	}

	duplicatedMany := append(append([]string{}, manyKeys...), manyKeys[0])
	rejectedKeyLists := []struct {
		name string
		keys []string
	}{
		{name: "empty client key list", keys: nil},
		{name: "zero client keys", keys: []string{}},
		{name: "empty key item", keys: []string{""}},
		{name: "too short custom key", keys: []string{"short7!"}},
		{name: "too long custom key", keys: []string{strings.Repeat("x", 257)}},
		{name: "whitespace in custom key", keys: []string{"custom key 1"}},
		{name: "double quote in custom key", keys: []string{`custom"key1`}},
		{name: "example template key", keys: []string{"your-api-key-1"}},
		{name: "management digest as client key", keys: []string{"$2a$10$abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXY12"}},
		{name: "duplicate canonical key", keys: []string{keyOne, keyOne}},
		{name: "duplicate custom key", keys: []string{"custom-key-01", "custom-key-01"}},
		{name: "duplicate inside a large key list", keys: duplicatedMany},
	}
	for _, tc := range rejectedKeyLists {
		if managedProofPosture.validKeys(tc.keys) {
			t.Fatalf("unsafe managed client keys %q permitted", tc.name)
		}
	}
	if privateProofPosture.validKeys([]string{"sk-user-defined"}) || privateProofPosture.validKeys([]string{keyOne[:len(keyOne)-1]}) {
		t.Fatal("private fixture accepted non-canonical custom key")
	}
}

func TestPrivatePostureRejectsUsageStatisticsAndRemoteManagement(t *testing.T) {
	for name, body := range map[string]string{
		"usage statistics":  strings.Replace(proofConfig, `"usage-statistics-enabled":false`, `"usage-statistics-enabled":true`, 1),
		"remote management": strings.Replace(proofConfig, `"allow-remote":false`, `"allow-remote":true`, 1),
		"foreign auth dir":  strings.Replace(proofConfig, `"/runtime/gateway/auth"`, `"/runtime/gateway/destination/auth"`, 1),
	} {
		if emptyProofConfig([]byte(body)) {
			t.Fatalf("%s permitted", name)
		}
	}
	if !emptyProofConfig([]byte(proofConfig)) {
		t.Fatal("private seed rejected")
	}
}

func TestLooksLikeBcrypt(t *testing.T) {
	for value, want := range map[string]bool{
		"$2a$10$abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXY12": true,
		"$2y$04$abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXY12": true,
		"$2a$10$abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXY":   false,
		"$3a$10$abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXY12": false,
		"plaintext-management-key":                                     false,
		strings.Repeat("m", 60):                                        false,
	} {
		if looksLikeBcrypt(value) != want {
			t.Fatalf("looksLikeBcrypt(%q) != %v", value, want)
		}
	}
}

func TestKeySnapshotBindsManagedAndAdoptedPosturesToConfiguredSupervisorRoot(t *testing.T) {
	canonicalManagedKey := "cpamp_sk_" + strings.Repeat("a", 64)
	customDataDir := filepath.ToSlash(t.TempDir())
	customSupervisorRoot := customDataDir + "/runtime/supervisor"

	for _, tc := range []struct {
		strategy string
		baseDoc  string
		keys     []string
	}{
		{
			strategy: "new_managed",
			baseDoc:  managedDestinationConfig,
			keys:     []string{canonicalManagedKey},
		},
		{
			strategy: "adopt_existing",
			baseDoc:  adoptDestinationConfig,
			keys:     []string{"source-key-one", "source-key-two"},
		},
	} {
		t.Run(tc.strategy, func(t *testing.T) {
			keyListJSON, err := json.Marshal(tc.keys)
			if err != nil {
				t.Fatal(err)
			}
			buildDoc := func(authDir, pluginDir string) string {
				return strings.NewReplacer(
					`"api-keys":[]`, `"api-keys":`+string(keyListJSON),
					`"/runtime/supervisor/destination/auth"`, `"`+authDir+`"`,
					`"/runtime/supervisor/plugins"`, `"`+pluginDir+`"`,
				).Replace(tc.baseDoc)
			}

			var served atomic.Value
			served.Store(buildDoc(customSupervisorRoot+"/destination/auth", customSupervisorRoot+"/plugins"))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+testManagement() {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				switch r.URL.Path {
				case "/v8/management/config":
					_, _ = w.Write([]byte(served.Load().(string)))
				case "/v8/management/config/access/api-keys":
					_ = json.NewEncoder(w).Encode(tc.keys)
				case "/v8/management/config.yaml":
					_, _ = w.Write([]byte("config-version: 8\n"))
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()

			transport := NewTransportForEndpoint(server.URL)
			transport.SetTrustedSupervisorRoots([]string{customSupervisorRoot})
			transport.SetPostureSelector(func() (DestinationPosture, bool) {
				return PostureForWithSupervisorRoots(tc.strategy, []string{customSupervisorRoot})
			})

			// Admits the instance's own configured Supervisor root (both legacy
			// supervisor/plugins and canonical sibling gateway/plugins).
			snap, err := transport.KeySnapshot(t.Context(), testManagement())
			if err != nil || len(snap.Keys) != len(tc.keys) {
				t.Fatalf("configured custom Supervisor root rejected on %s: err=%v snap=%+v", tc.strategy, err, snap)
			}
			served.Store(buildDoc(customSupervisorRoot+"/destination/auth", customDataDir+"/runtime/gateway/plugins"))
			snap, err = transport.KeySnapshot(t.Context(), testManagement())
			if err != nil || len(snap.Keys) != len(tc.keys) {
				t.Fatalf("configured custom Gateway plugin root rejected on %s: err=%v snap=%+v", tc.strategy, err, snap)
			}

			// Rejects same-suffix untrusted prefixes, child-writable gateway/destination/auth,
			// and container roots not configured for this instance.
			for name, badDoc := range map[string]string{
				"same suffix untrusted auth prefix": buildDoc(
					"/tmp/foreign/runtime/supervisor/destination/auth",
					customSupervisorRoot+"/plugins",
				),
				"same suffix untrusted plugin prefix (supervisor)": buildDoc(
					customSupervisorRoot+"/destination/auth",
					"/tmp/foreign/runtime/supervisor/plugins",
				),
				"same suffix untrusted plugin prefix (gateway)": buildDoc(
					customSupervisorRoot+"/destination/auth",
					"/tmp/foreign/runtime/gateway/plugins",
				),
				"unconfigured /runtime/gateway/plugins": buildDoc(
					customSupervisorRoot+"/destination/auth",
					"/runtime/gateway/plugins",
				),
				"gateway destination auth under instance runtime root": buildDoc(
					customDataDir+"/runtime/gateway/destination/auth",
					customSupervisorRoot+"/plugins",
				),
				"gateway destination auth under /runtime": buildDoc(
					"/runtime/gateway/destination/auth",
					customSupervisorRoot+"/plugins",
				),
				"unconfigured /runtime/supervisor root": buildDoc(
					"/runtime/supervisor/destination/auth",
					"/runtime/supervisor/plugins",
				),
			} {
				served.Store(badDoc)
				if _, err := transport.KeySnapshot(t.Context(), testManagement()); err == nil {
					t.Fatalf("%s unexpectedly passed KeySnapshot on %s", name, tc.strategy)
				}
			}
		})
	}
}

func TestKeySnapshotAcceptsSiblingGatewayPluginsForCustomSupervisorBasename(t *testing.T) {
	canonicalManagedKey := "cpamp_sk_" + strings.Repeat("b", 64)
	customRootParent := filepath.ToSlash(t.TempDir())
	customSupervisorRoot := customRootParent + "/custom-sup"
	siblingGatewayPlugins := customRootParent + "/gateway/plugins"

	for _, tc := range []struct {
		strategy string
		baseDoc  string
		keys     []string
	}{
		{
			strategy: "new_managed",
			baseDoc:  managedDestinationConfig,
			keys:     []string{canonicalManagedKey},
		},
		{
			strategy: "adopt_existing",
			baseDoc:  adoptDestinationConfig,
			keys:     []string{"source-key-one", "source-key-two"},
		},
	} {
		t.Run(tc.strategy, func(t *testing.T) {
			keyListJSON, err := json.Marshal(tc.keys)
			if err != nil {
				t.Fatal(err)
			}
			buildDoc := func(authDir, pluginDir string) string {
				return strings.NewReplacer(
					`"api-keys":[]`, `"api-keys":`+string(keyListJSON),
					`"/runtime/supervisor/destination/auth"`, `"`+authDir+`"`,
					`"/runtime/supervisor/plugins"`, `"`+pluginDir+`"`,
				).Replace(tc.baseDoc)
			}

			var served atomic.Value
			served.Store(buildDoc(customSupervisorRoot+"/destination/auth", siblingGatewayPlugins))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+testManagement() {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				switch r.URL.Path {
				case "/v8/management/config":
					_, _ = w.Write([]byte(served.Load().(string)))
				case "/v8/management/config/access/api-keys":
					_ = json.NewEncoder(w).Encode(tc.keys)
				case "/v8/management/config.yaml":
					_, _ = w.Write([]byte("config-version: 8\n"))
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()

			transport := NewTransportForEndpoint(server.URL)
			transport.SetTrustedSupervisorRoots([]string{customSupervisorRoot})
			transport.SetPostureSelector(func() (DestinationPosture, bool) {
				return PostureForWithSupervisorRoots(tc.strategy, []string{customSupervisorRoot})
			})

			// Non-"supervisor" basename still admits its sibling gateway/plugins and legacy <root>/plugins.
			snap, err := transport.KeySnapshot(t.Context(), testManagement())
			if err != nil || len(snap.Keys) != len(tc.keys) {
				t.Fatalf("custom-sup sibling gateway/plugins rejected on %s: err=%v snap=%+v", tc.strategy, err, snap)
			}
			served.Store(buildDoc(customSupervisorRoot+"/destination/auth", customSupervisorRoot+"/plugins"))
			snap, err = transport.KeySnapshot(t.Context(), testManagement())
			if err != nil || len(snap.Keys) != len(tc.keys) {
				t.Fatalf("custom-sup legacy plugins rejected on %s: err=%v snap=%+v", tc.strategy, err, snap)
			}

			// Foreign gateway/plugins roots and default /runtime/gateway/plugins remain rejected.
			for name, badDoc := range map[string]string{
				"unconfigured /runtime/gateway/plugins": buildDoc(
					customSupervisorRoot+"/destination/auth",
					"/runtime/gateway/plugins",
				),
				"foreign sibling gateway/plugins": buildDoc(
					customSupervisorRoot+"/destination/auth",
					"/tmp/foreign/gateway/plugins",
				),
				"sibling gateway/destination/auth": buildDoc(
					customRootParent+"/gateway/destination/auth",
					siblingGatewayPlugins,
				),
			} {
				served.Store(badDoc)
				if _, err := transport.KeySnapshot(t.Context(), testManagement()); err == nil {
					t.Fatalf("%s unexpectedly passed KeySnapshot on %s", name, tc.strategy)
				}
			}
		})
	}
}

func TestKeySnapshotAcceptsWindowsDriveLetterSupervisorRootsAndRejectsUnsafePaths(t *testing.T) {
	canonicalManagedKey := "cpamp_sk_" + strings.Repeat("c", 64)
	winSupervisorRoot := `C:\ProgramData\cpa-manager-plus\data\runtime\supervisor`
	winAuthDir := `C:\ProgramData\cpa-manager-plus\data\runtime\supervisor\destination\auth`
	winGatewayPlugins := `C:\ProgramData\cpa-manager-plus\data\runtime\gateway\plugins`
	winLegacyPlugins := `C:\ProgramData\cpa-manager-plus\data\runtime\supervisor\plugins`

	keyListJSON, err := json.Marshal([]string{canonicalManagedKey})
	if err != nil {
		t.Fatal(err)
	}
	buildDoc := func(authDir, pluginDir string) string {
		authJSON, err := json.Marshal(authDir)
		if err != nil {
			t.Fatal(err)
		}
		pluginJSON, err := json.Marshal(pluginDir)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf(`{"config-version":8,"server":{"host":"127.0.0.1","port":8317},"management":{"allow-remote":false,"secret-key":"$2a$10$abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXY12","disable-control-panel":true,"disable-auto-update-panel":true},"access":{"api-keys":%s},"oauth":{"auth-dir":%s},"plugins":{"enabled":false,"dir":%s},"observability":{"logs":{"logging-to-file":false},"usage":{"usage-statistics-enabled":true}}}`, string(keyListJSON), string(authJSON), string(pluginJSON))
	}

	var served atomic.Value
	served.Store(buildDoc(winAuthDir, winGatewayPlugins))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testManagement() {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v8/management/config":
			_, _ = w.Write([]byte(served.Load().(string)))
		case "/v8/management/config/access/api-keys":
			_ = json.NewEncoder(w).Encode([]string{canonicalManagedKey})
		case "/v8/management/config.yaml":
			_, _ = w.Write([]byte("config-version: 8\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	transport := NewTransportForEndpoint(server.URL)
	transport.SetTrustedSupervisorRoots([]string{winSupervisorRoot})
	transport.SetPostureSelector(func() (DestinationPosture, bool) {
		return PostureForWithSupervisorRoots("new_managed", []string{winSupervisorRoot})
	})

	snap, err := transport.KeySnapshot(t.Context(), testManagement())
	if err != nil || len(snap.Keys) != 1 || snap.Keys[0] != canonicalManagedKey {
		t.Fatalf("Windows backslash gateway/plugins posture rejected: err=%v snap=%+v", err, snap)
	}
	served.Store(buildDoc(winAuthDir, winLegacyPlugins))
	snap, err = transport.KeySnapshot(t.Context(), testManagement())
	if err != nil || len(snap.Keys) != 1 {
		t.Fatalf("Windows legacy supervisor/plugins posture rejected: err=%v snap=%+v", err, snap)
	}
	// Lowercase drive letter from config JSON normalizes to uppercase drive letter.
	served.Store(buildDoc(`c:\ProgramData\cpa-manager-plus\data\runtime\supervisor\destination\auth`, `c:\ProgramData\cpa-manager-plus\data\runtime\gateway\plugins`))
	snap, err = transport.KeySnapshot(t.Context(), testManagement())
	if err != nil || len(snap.Keys) != 1 {
		t.Fatalf("Windows lowercase drive posture rejected: err=%v snap=%+v", err, snap)
	}

	for name, badDoc := range map[string]string{
		"traversal auth dir": buildDoc(
			`C:\ProgramData\cpa-manager-plus\data\runtime\supervisor\foo\..\destination\auth`,
			winGatewayPlugins,
		),
		"duplicate backslash auth dir": buildDoc(
			`C:\ProgramData\cpa-manager-plus\data\runtime\supervisor\\destination\auth`,
			winGatewayPlugins,
		),
		"trailing backslash auth dir": buildDoc(
			winAuthDir+`\`,
			winGatewayPlugins,
		),
		"wrong drive letter": buildDoc(
			`D:\ProgramData\cpa-manager-plus\data\runtime\supervisor\destination\auth`,
			winGatewayPlugins,
		),
		"unc auth dir": buildDoc(
			`\\server\share\runtime\supervisor\destination\auth`,
			winGatewayPlugins,
		),
		"device prefix auth dir": buildDoc(
			`\\?\C:\ProgramData\cpa-manager-plus\data\runtime\supervisor\destination\auth`,
			winGatewayPlugins,
		),
		"posix path against windows root": buildDoc(
			"/data/runtime/supervisor/destination/auth",
			"/data/runtime/gateway/plugins",
		),
		"child-writable gateway destination auth": buildDoc(
			`C:\ProgramData\cpa-manager-plus\data\runtime\gateway\destination\auth`,
			winGatewayPlugins,
		),
		"foreign windows plugin dir": buildDoc(
			winAuthDir,
			`C:\Other\runtime\gateway\plugins`,
		),
	} {
		served.Store(badDoc)
		if _, err := transport.KeySnapshot(t.Context(), testManagement()); err == nil {
			t.Fatalf("windows bad posture %q unexpectedly succeeded", name)
		}
	}
}

func TestKeySnapshotReturnsPostureMismatchErrorAndAllowsBenignExtraAccessKeys(t *testing.T) {
	keyOne := "cpamp_sk_" + strings.Repeat("d", 64)
	withKey := strings.Replace(managedDestinationConfig, `"api-keys":[]`, `"api-keys":["`+keyOne+`"]`, 1)
	var served atomic.Value
	served.Store(withKey)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v8/management/config":
			_, _ = w.Write([]byte(served.Load().(string)))
		case "/v8/management/config/access/api-keys":
			_ = json.NewEncoder(w).Encode([]string{keyOne})
		case "/v8/management/config.yaml":
			_, _ = w.Write([]byte("config-version: 8\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	transport := NewTransportForEndpoint(server.URL)
	transport.SetPostureSelector(func() (DestinationPosture, bool) { return PostureFor("new_managed") })

	// Benign extra access.* keys and server.kv-store tuning must pass KeySnapshot.
	served.Store(strings.NewReplacer(
		`"port":8317`, `"port":8317,"kv-store":{"sync-mode":"batch","ttl-refresh-threshold":0.5}`,
		`"api-keys":["`+keyOne+`"]`, `"api-keys":["`+keyOne+`"],"rate-limit":null,"extra-policy":{"enabled":true}`,
	).Replace(withKey))
	snap, err := transport.KeySnapshot(t.Context(), testManagement())
	if err != nil || len(snap.Keys) != 1 || snap.Keys[0] != keyOne {
		t.Fatalf("KeySnapshot rejected benign extra access/kv-store fields: err=%v snap=%+v", err, snap)
	}

	// Core invariant violation returns *PostureMismatchError wrapping ErrSourceConflict.
	served.Store(strings.Replace(withKey, `"port":8317`, `"port":8318`, 1))
	_, err = transport.KeySnapshot(t.Context(), testManagement())
	if !errors.Is(err, ErrSourceConflict) {
		t.Fatalf("expected ErrSourceConflict wrap, got %v", err)
	}
	var mismatch *PostureMismatchError
	if !errors.As(err, &mismatch) || mismatch.Field != "server.port" || mismatch.Reason == "" {
		t.Fatalf("expected PostureMismatchError on server.port, got %v", err)
	}

	// server.kv-store.path non-empty returns *PostureMismatchError on server.kv-store.path.
	served.Store(strings.Replace(withKey, `"port":8317`, `"port":8317,"kv-store":{"path":"/tmp/kv.db"}`, 1))
	_, err = transport.KeySnapshot(t.Context(), testManagement())
	mismatch = nil
	if !errors.Is(err, ErrSourceConflict) || !errors.As(err, &mismatch) || mismatch.Field != "server.kv-store.path" {
		t.Fatalf("expected PostureMismatchError on server.kv-store.path, got %v", err)
	}
}

func TestKeySnapshotMalformedAccessAndInstallOnePostureMismatch(t *testing.T) {
	keyOne := "cpamp_sk_" + strings.Repeat("e", 64)
	var served atomic.Value
	served.Store(managedDestinationConfig)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v8/management/config":
			_, _ = w.Write([]byte(served.Load().(string)))
		case "/v8/management/config/access/api-keys":
			_, _ = w.Write([]byte(`[]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	transport := NewTransportForEndpoint(server.URL)
	transport.SetPostureSelector(func() (DestinationPosture, bool) { return PostureFor("new_managed") })

	keySnapshotCases := []struct {
		name       string
		doc        string
		wantField  string
		wantReason string
	}{
		{
			name:       "access is string",
			doc:        strings.Replace(managedDestinationConfig, `"access":{"api-keys":[]}`, `"access":"bad"`, 1),
			wantField:  "access",
			wantReason: "access must be a JSON object",
		},
		{
			name:       "access is null",
			doc:        strings.Replace(managedDestinationConfig, `"access":{"api-keys":[]}`, `"access":null`, 1),
			wantField:  "access",
			wantReason: "access must be a JSON object",
		},
		{
			name:       "access missing api-keys",
			doc:        strings.Replace(managedDestinationConfig, `"access":{"api-keys":[]}`, `"access":{}`, 1),
			wantField:  "access.api-keys",
			wantReason: "missing access.api-keys",
		},
		{
			name:       "access.api-keys is null",
			doc:        strings.Replace(managedDestinationConfig, `"access":{"api-keys":[]}`, `"access":{"api-keys":null}`, 1),
			wantField:  "access.api-keys",
			wantReason: "access.api-keys must be a string list",
		},
		{
			name:       "access.api-keys is string",
			doc:        strings.Replace(managedDestinationConfig, `"access":{"api-keys":[]}`, `"access":{"api-keys":"not-an-array"}`, 1),
			wantField:  "access.api-keys",
			wantReason: "access.api-keys must be a string list",
		},
		{
			name:       "access.api-keys contains non-string element",
			doc:        strings.Replace(managedDestinationConfig, `"access":{"api-keys":[]}`, `"access":{"api-keys":[123]}`, 1),
			wantField:  "access.api-keys",
			wantReason: "access.api-keys must be a string list",
		},
		{
			name:       "access.api-keys empty slice on installed managed destination",
			doc:        managedDestinationConfig,
			wantField:  "access.api-keys",
			wantReason: "access.api-keys is empty or contains invalid client keys",
		},
		{
			name: "malformed access does not mask earlier server.port mismatch",
			doc: strings.NewReplacer(
				`"port":8317`, `"port":9999`,
				`"access":{"api-keys":[]}`, `"access":"bad"`,
			).Replace(managedDestinationConfig),
			wantField:  "server.port",
			wantReason: "expected server.port 8317",
		},
	}
	for _, tc := range keySnapshotCases {
		t.Run("key_snapshot_"+tc.name, func(t *testing.T) {
			served.Store(tc.doc)
			_, err := transport.KeySnapshot(t.Context(), testManagement())
			if !errors.Is(err, ErrSourceConflict) {
				t.Fatalf("expected ErrSourceConflict wrap, got %v", err)
			}
			var mismatch *PostureMismatchError
			if !errors.As(err, &mismatch) {
				t.Fatalf("expected *PostureMismatchError, got %T (%v)", err, err)
			}
			if mismatch.Field != tc.wantField || mismatch.Reason != tc.wantReason {
				t.Fatalf("mismatch = {%q, %q}, want {%q, %q}", mismatch.Field, mismatch.Reason, tc.wantField, tc.wantReason)
			}
		})
	}

	// InstallOne on a managed posture violation returns *PostureMismatchError unwrapping ErrSourceConflict.
	validProof := TargetProof{
		Ready:       true,
		ArtifactID:  "cpa-managed-artifact",
		Generation:  1,
		ExpiresAtMS: time.Now().Add(time.Minute).UnixMilli(),
	}
	installCases := []struct {
		name      string
		doc       string
		wantField string
	}{
		{
			name:      "server.port drift",
			doc:       strings.Replace(managedDestinationConfig, `"port":8317`, `"port":9999`, 1),
			wantField: "server.port",
		},
		{
			name:      "server.kv-store.path non-empty",
			doc:       strings.Replace(managedDestinationConfig, `"port":8317`, `"port":8317,"kv-store":{"path":"/tmp/kv.db"}`, 1),
			wantField: "server.kv-store.path",
		},
		{
			name:      "non-empty pre-install access.api-keys",
			doc:       strings.Replace(managedDestinationConfig, `"api-keys":[]`, `"api-keys":["`+keyOne+`"]`, 1),
			wantField: "access.api-keys",
		},
	}
	for _, tc := range installCases {
		t.Run("install_one_"+tc.name, func(t *testing.T) {
			served.Store(tc.doc)
			installTransport := NewTransportForEndpoint(server.URL)
			installTransport.SetPostureSelector(func() (DestinationPosture, bool) { return PostureFor("new_managed") })
			_, err := installTransport.InstallOne(t.Context(), validProof, testManagement(), keyOne)
			if !errors.Is(err, ErrSourceConflict) {
				t.Fatalf("InstallOne expected ErrSourceConflict wrap, got %v", err)
			}
			var mismatch *PostureMismatchError
			if !errors.As(err, &mismatch) || mismatch.Field != tc.wantField || mismatch.Reason == "" {
				t.Fatalf("InstallOne mismatch = %+v (err=%v), want field %q", mismatch, err, tc.wantField)
			}
		})
	}
}

type countingSlogHandler struct {
	count atomic.Int64
}

func (h *countingSlogHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *countingSlogHandler) Handle(context.Context, slog.Record) error {
	h.count.Add(1)
	return nil
}
func (h *countingSlogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *countingSlogHandler) WithGroup(string) slog.Handler      { return h }

func TestWarnPostureMismatchRateLimitDeduplication(t *testing.T) {
	postureMismatchLogState.mu.Lock()
	postureMismatchLogState.last = nil
	postureMismatchLogState.mu.Unlock()
	t.Cleanup(func() {
		postureMismatchLogState.mu.Lock()
		postureMismatchLogState.last = nil
		postureMismatchLogState.mu.Unlock()
	})

	handler := &countingSlogHandler{}
	prev := slog.Default()
	slog.SetDefault(slog.New(handler))
	t.Cleanup(func() { slog.SetDefault(prev) })

	warnPostureMismatch("server.port", "expected server.port 8317")
	warnPostureMismatch("server.port", "expected server.port 8317")
	if got := handler.count.Load(); got != 1 {
		t.Fatalf("duplicate warning within interval logged %d times, want 1", got)
	}

	warnPostureMismatch("server.kv-store.path", "server.kv-store.path must be empty")
	if got := handler.count.Load(); got != 2 {
		t.Fatalf("distinct warning logged %d total times, want 2", got)
	}
}
