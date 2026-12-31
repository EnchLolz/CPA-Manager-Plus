package upgrade

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	domain "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
)

func TestCaptureSourceInventoryFlagValidation(t *testing.T) {
	t.Setenv("CPA_MANAGEMENT_KEY", "")
	t.Setenv("CPAMP_DB_PATH", filepath.Join(t.TempDir(), "unconfigured", "usage.sqlite"))
	t.Setenv("CPAMP_DATA_DIR", "")

	keyFile := filepath.Join(t.TempDir(), "mgmt.key")
	if err := os.WriteFile(keyFile, []byte("secret-mgmt-key\n"), 0o600); err != nil {
		t.Fatalf("write key file: %v", err)
	}
	emptyKeyFile := filepath.Join(t.TempDir(), "empty.key")
	if err := os.WriteFile(emptyKeyFile, []byte("   \n"), 0o600); err != nil {
		t.Fatalf("write empty key file: %v", err)
	}

	outPath := filepath.Join(t.TempDir(), "capture.json")

	cases := []struct {
		name string
		args []string
	}{
		{
			name: "missing source url",
			args: []string{"capture-source-inventory", "--source-management-key-file", keyFile, "--out", outPath},
		},
		{
			name: "positional argument rejected",
			args: []string{"capture-source-inventory", "--source-url", "http://127.0.0.1:8317", "--source-management-key-file", keyFile, "--out", outPath, "extra"},
		},
		{
			name: "missing key file and env",
			args: []string{"capture-source-inventory", "--source-url", "http://127.0.0.1:8317", "--out", outPath},
		},
		{
			name: "empty key file rejected",
			args: []string{"capture-source-inventory", "--source-url", "http://127.0.0.1:8317", "--source-management-key-file", emptyKeyFile, "--out", outPath},
		},
		{
			name: "raw secret flag rejected",
			args: []string{"capture-source-inventory", "--source-url", "http://127.0.0.1:8317", "--source-management-key", "raw-secret", "--out", outPath},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, _, stderr := run(t, tc.args...)
			if code != 2 {
				t.Fatalf("exit code = %d, want 2; stderr: %s", code, stderr)
			}
			if strings.Contains(stderr, "secret-mgmt-key") || strings.Contains(stderr, "raw-secret") {
				t.Fatalf("stderr leaked secret: %s", stderr)
			}
		})
	}
}

func TestCaptureSourceInventoryRequiresExplicitOut(t *testing.T) {
	t.Setenv("CPA_MANAGEMENT_KEY", "env-secret-key")
	t.Setenv("CPAMP_CONFIG_FILE", filepath.Join(t.TempDir(), "missing-config.yaml"))
	t.Setenv("CPAMP_DB_PATH", "")
	t.Setenv("CPAMP_DATA_DIR", "")

	var stderr bytes.Buffer
	err := Run(context.Background(), []string{"capture-source-inventory", "--source-url", "http://localhost:8317", "--target", t.TempDir()}, &bytes.Buffer{}, &stderr)
	if !errors.Is(err, ErrUsage) || !strings.Contains(err.Error(), "--out <path> is required") {
		t.Fatalf("missing --out error = %v", err)
	}
	if strings.Contains(err.Error()+stderr.String(), "env-secret-key") {
		t.Fatal("missing --out leaked the management key")
	}
}

func TestCaptureSourceInventoryEndToEndJSONWithKeyFile(t *testing.T) {
	const mgmtKey = "cli-mgmt-secret-abc123"
	const accessToken = "sk-cli-oauth-token-xyz789"

	t.Setenv("CPA_MANAGEMENT_KEY", "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+mgmtKey {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
			return
		}
		if r.URL.Path == "/v8/management/credentials" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/v0/management/auth-files" && r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"files": []map[string]any{
					{
						"id":           "codex-cli.json",
						"name":         "codex-cli.json",
						"auth_index":   "cli-idx-100",
						"provider":     "codex",
						"account":      "cli-user@example.com",
						"account_id":   "acc-cli-1",
						"runtime_only": false,
						"access_token": accessToken,
					},
					{
						"id":           "antigravity.json#v1",
						"name":         "antigravity.json",
						"auth_index":   "cli-virt-200",
						"provider":     "antigravity",
						"account":      "cli-virt@example.com",
						"account_id":   "acc-virt-2",
						"project_id":   "proj-virt-2",
						"runtime_only": true,
					},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)

	keyFile := filepath.Join(t.TempDir(), "source-mgmt.key")
	if err := os.WriteFile(keyFile, []byte(mgmtKey+"\n"), 0o600); err != nil {
		t.Fatalf("write key file: %v", err)
	}
	outPath := filepath.Join(t.TempDir(), "nested", "source-inventory.json")

	code, stdout, stderr := run(
		t,
		"capture-source-inventory",
		"--source-url", srv.URL,
		"--source-management-key-file", keyFile,
		"--out", outPath,
		"--json",
	)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s; stdout: %s", code, stderr, stdout)
	}

	var parsed captureSourceInventoryOutput
	if err := json.Unmarshal([]byte(stdout), &parsed); err != nil {
		t.Fatalf("decode json stdout: %v; stdout=%s", err, stdout)
	}
	if parsed.Error != "" || parsed.Result == nil {
		t.Fatalf("unexpected error output: %+v", parsed)
	}
	if parsed.Result.TotalItems != 2 || parsed.Result.OAuthFileCount != 1 || parsed.Result.PluginVirtualCount != 1 {
		t.Fatalf("result counts = %+v, want total=2 oauth=1 virtual=1", parsed.Result)
	}
	if parsed.Result.OutputPath != outPath || parsed.Result.PersistedToDB {
		t.Fatalf("result path/db = (%q, %t), want (%q, false)", parsed.Result.OutputPath, parsed.Result.PersistedToDB, outPath)
	}

	for _, s := range []string{stdout, stderr} {
		if strings.Contains(s, mgmtKey) || strings.Contains(s, accessToken) {
			t.Fatalf("output leaked secret: %s", s)
		}
	}

	info, err := os.Stat(outPath)
	if err != nil {
		t.Fatalf("stat output file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("output file mode = %o, want 0600", info.Mode().Perm())
	}

	verified, err := domain.ReadInventoryCaptureFile(outPath)
	if err != nil {
		t.Fatalf("ReadInventoryCaptureFile() error = %v", err)
	}
	builtFile, err := domain.BuildInventoryCaptureFile(verified)
	if err != nil {
		t.Fatalf("BuildInventoryCaptureFile() error = %v", err)
	}
	if builtFile.SHA256 != parsed.Result.SHA256 || len(verified.Items) != 2 {
		t.Fatalf("verified capture mismatch: %+v", verified)
	}
}

func TestCaptureSourceInventoryEnvFallbackKeepsTargetEmpty(t *testing.T) {
	const mgmtKey = "env-mgmt-key-fallback"
	t.Setenv("CPA_MANAGEMENT_KEY", mgmtKey)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+mgmtKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/v8/management/credentials" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/v0/management/auth-files" && r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"files": []map[string]any{
					{
						"id":         "codex-target.json",
						"name":       "codex-target.json",
						"auth_index": "idx-target-1",
						"provider":   "codex",
						"account":    "target@example.com",
						"account_id": "acc-target-1",
					},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)

	targetDir := t.TempDir()
	out := filepath.Join(t.TempDir(), "inventory.json")
	code, stdout, stderr := run(
		t,
		"capture-source-inventory",
		"--source-url", srv.URL,
		"--out", out,
		"--target", targetDir,
	)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s; stdout: %s", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "source credential inventory capture:") {
		t.Fatalf("unexpected human stdout: %s", stdout)
	}
	if strings.Contains(stdout, mgmtKey) || strings.Contains(stderr, mgmtKey) {
		t.Fatalf("output leaked secret")
	}

	if _, err := domain.ReadInventoryCaptureFile(out); err != nil {
		t.Fatalf("explicit inventory file invalid: %v", err)
	}
	if entries, err := os.ReadDir(targetDir); err != nil || len(entries) != 0 {
		t.Fatalf("pre-stop capture populated --target: %v, %v", entries, err)
	}
}

func TestCPAImportAcceptsSourceInventoryFlag(t *testing.T) {
	var stdout, stderr bytes.Buffer
	err := Run(context.Background(), []string{"cpa-import", "--source-inventory", "/tmp/some-inv.json"}, &stdout, &stderr)
	if code := ExitCode(err); code != 2 {
		t.Fatalf("exit code = %d, want 2; err=%v stderr=%s", code, err, stderr.String())
	}
	if strings.Contains(stderr.String(), "flag provided but not defined") {
		t.Fatalf("--source-inventory was not registered on cpa-import: %s", stderr.String())
	}
	if err == nil || !strings.Contains(err.Error(), "--legacy <dir> is required") {
		t.Fatalf("unexpected err: %v (stderr: %s)", err, stderr.String())
	}
}

func TestCaptureSourceInventoryScrubsURLAndHTTPDetails(t *testing.T) {
	const key = "configured-management-secret"
	const bodyToken = "returned-refresh-token-never-echo"
	t.Setenv("CPA_MANAGEMENT_KEY", key)
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusServiceUnavailable} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, key+" "+bodyToken, status)
		}))
		t.Cleanup(server.Close)
		for _, url := range []string{server.URL, "http://admin:super-secret@127.0.0.1:badport?q=query-secret#fragment-secret"} {
			var stdout, stderr bytes.Buffer
			path := filepath.Join(t.TempDir(), "capture.json")
			err := Run(context.Background(), []string{"capture-source-inventory", "--source-url", url, "--out", path, "--json"}, &stdout, &stderr)
			if err == nil {
				t.Fatal("invalid URL or failed HTTP response was accepted")
			}
			for _, output := range []string{err.Error(), stdout.String(), stderr.String()} {
				if output == "" {
					t.Fatal("expected sanitized error in every output")
				}
				for _, secret := range []string{key, bodyToken, "admin:", "super-secret", "query-secret", "fragment-secret"} {
					if strings.Contains(output, secret) {
						t.Fatal("capture error exposed raw URL or response content")
					}
				}
			}
		}
	}
}

func TestCaptureSourceInventoryRefusesReservedAndSymlinkPaths(t *testing.T) {
	t.Setenv("CPA_MANAGEMENT_KEY", "capture-key")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("capture contacted source before validating output path")
		http.Error(w, "unexpected", http.StatusInternalServerError)
	}))
	defer server.Close()
	root, outside := t.TempDir(), t.TempDir()
	const original = "keep this data"
	for _, name := range []string{"usage.sqlite", "usage.sqlite-wal", "usage.sqlite-shm", "usage.sqlite-journal", "usage.sqlite.manager.lock", "data.key", "target.json"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(original), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(root, "target.json"), filepath.Join(root, "link.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "linked-parent")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(root, "usage.sqlite"), filepath.Join(root, "alias.json")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"usage.sqlite", "usage.sqlite-wal", "usage.sqlite-shm", "usage.sqlite-journal", "usage.sqlite.manager.lock", "data.key", "usage.sqlite/child.json", "link.json", "alias.json", "linked-parent/child.json", "linked-parent/new/child.json", "target.json"} {
		var stdout, stderr bytes.Buffer
		if err := Run(context.Background(), []string{"capture-source-inventory", "--source-url", server.URL, "--out", filepath.Join(root, name), "--json"}, &stdout, &stderr); err == nil {
			t.Errorf("accepted invalid capture destination %s", name)
		}
	}
	validCapture, err := domain.MarshalInventoryCaptureFile(domain.InventoryCapture{CaptureID: "src-inv-1-000000000001", CapturedAtMS: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{[]byte(original), validCapture} {
		path := filepath.Join(t.TempDir(), "existing.json")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := Run(context.Background(), []string{"capture-source-inventory", "--source-url", server.URL, "--out", path}, &bytes.Buffer{}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "capture output path already exists; choose a new --out path") {
			t.Fatalf("occupied output refusal: %v", err)
		}
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, data) {
			t.Fatalf("existing output changed: %v", err)
		}
	}
	configuredDB := filepath.Join(outside, "custom-manager.db")
	t.Setenv("USAGE_DB_PATH", configuredDB)
	for _, tc := range []struct{ target, out, want string }{
		{out: configuredDB, want: "configured Manager database or key"},
		{target: root, out: filepath.Join(root, "new", "capture.json"), want: "--out must be outside --target"},
	} {
		args := []string{"capture-source-inventory", "--source-url", server.URL, "--out", tc.out}
		if tc.target != "" {
			args = append(args, "--target", tc.target)
		}
		if err := Run(context.Background(), args, &bytes.Buffer{}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("capture refusal = %v, want %q", err, tc.want)
		}
		if _, err := os.Lstat(tc.out); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("refused path was created: %v", err)
		}
	}
	for _, name := range []string{"usage.sqlite", "usage.sqlite-wal", "usage.sqlite-shm", "usage.sqlite-journal", "usage.sqlite.manager.lock", "data.key", "target.json"} {
		got, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || string(got) != original {
			t.Fatalf("capture changed %s: %v", name, err)
		}
	}
	if files, err := os.ReadDir(outside); err != nil || len(files) != 0 {
		t.Fatalf("capture wrote through linked parent: %v, %v", files, err)
	}
}

var errCaptureOutputWrite = errors.New("capture output writer failed")

type rejectedCaptureOutput struct{}

func (rejectedCaptureOutput) Write([]byte) (int, error) { return 0, errCaptureOutputWrite }

func TestCaptureSourceInventoryPropagatesOutputWriteError(t *testing.T) {
	t.Setenv("CPA_MANAGEMENT_KEY", "capture-key")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"files": []any{}})
	}))
	defer server.Close()
	for _, url := range []string{server.URL, "invalid-url"} {
		for _, flags := range [][]string{nil, {"--json"}} {
			args := append([]string{"capture-source-inventory", "--source-url", url, "--out", filepath.Join(t.TempDir(), "capture.json")}, flags...)
			if err := Run(context.Background(), args, rejectedCaptureOutput{}, &bytes.Buffer{}); !errors.Is(err, errCaptureOutputWrite) {
				t.Fatalf("capture did not report stdout failure: %v", err)
			}
		}
	}
}
