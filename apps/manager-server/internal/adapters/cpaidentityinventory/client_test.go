package cpaidentityinventory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpaauthfiles"
)

func TestFetchAPIKeys_Valid(t *testing.T) {
	rawSecret1 := "secret-token-123"
	rawSecret2 := "  secret-token-456  "     // should be trimmed
	rawSecretDuplicate := "secret-token-123" // duplicate after trim

	expectedHash1 := sha256Hex("secret-token-123")
	expectedHash2 := sha256Hex("secret-token-456")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v8/management/config/access/api-keys" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-mgmt-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			"secret-token-123",
			"  secret-token-456  ",
			"   ",
			"secret-token-123"
		]`))
	}))
	defer server.Close()

	c := New(server.Client(), nil)
	keys, err := c.FetchAPIKeys(context.Background(), server.URL, "test-mgmt-key")
	if err != nil {
		t.Fatalf("FetchAPIKeys failed: %v", err)
	}

	if len(keys) != 2 {
		t.Fatalf("expected 2 keys, got %d", len(keys))
	}

	if keys[0].KeyHash != expectedHash1 {
		t.Errorf("keys[0].KeyHash = %q, want %q", keys[0].KeyHash, expectedHash1)
	}
	if keys[1].KeyHash != expectedHash2 {
		t.Errorf("keys[1].KeyHash = %q, want %q", keys[1].KeyHash, expectedHash2)
	}

	// Verify containment: raw secret must not be present in keys
	for _, k := range keys {
		if strings.Contains(k.KeyHash, rawSecret1) || strings.Contains(k.KeyHash, rawSecret2) || strings.Contains(k.KeyHash, rawSecretDuplicate) {
			t.Errorf("raw secret leaked in returned port model: %v", k.KeyHash)
		}
	}
}

func TestFetchMutationEvidencePreservesExactAndNormalizedCounts(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`["  old  ","old","existing"]`))
	}))
	defer server.Close()
	evidence, err := FetchMutationEvidence(context.Background(), server.URL, "management-key", "old", "new")
	if err != nil {
		t.Fatal(err)
	}
	if evidence.ExactOldCount != 1 || evidence.NormalizedOldCount != 2 ||
		evidence.NormalizedNewCount != 0 || evidence.OldHash != sha256Hex("old") ||
		evidence.NewHash != sha256Hex("new") {
		t.Fatalf("unexpected safe evidence: %+v", evidence)
	}
	for _, secret := range []string{"old", "new", "existing"} {
		if evidence.OldHash == secret || evidence.NewHash == secret {
			t.Fatal("raw API key crossed evidence boundary")
		}
	}
}

func TestFetchAPIKeys_ValidEmpty(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer server.Close()

	c := New(server.Client(), nil)
	keys, err := c.FetchAPIKeys(context.Background(), server.URL, "key")
	if err != nil {
		t.Fatalf("expected nil error for valid empty inventory, got %v", err)
	}
	if len(keys) != 0 {
		t.Errorf("expected 0 keys for empty inventory, got %d", len(keys))
	}
}

func TestFetchAPIKeys_MalformedShapes(t *testing.T) {
	cases := []struct {
		name       string
		body       string
		errContain string
	}{
		{
			name:       "not a json array or object",
			body:       `"key1"`,
			errContain: "expected JSON array root",
		},
		{
			name:       "missing api-keys field",
			body:       `{"keys": ["key1"]}`,
			errContain: "missing 'api-keys' field",
		},
		{
			name:       "empty root object",
			body:       `{}`,
			errContain: "missing 'api-keys' field",
		},
		{
			name:       "api-keys is null",
			body:       `{"api-keys": null}`,
			errContain: "'api-keys' is null",
		},
		{
			name:       "api-keys is not an array",
			body:       `{"api-keys": "not-an-array"}`,
			errContain: "'api-keys' must be a JSON array",
		},
		{
			name:       "api-keys is an object",
			body:       `{"api-keys": {}}`,
			errContain: "'api-keys' must be a JSON array",
		},
		{
			name:       "duplicate authority field",
			body:       `{"api-keys": ["a"], "api-keys": []}`,
			errContain: "duplicate 'api-keys' field",
		},
		{
			name:       "duplicate authority field with other field",
			body:       `{"api-keys": ["a"], "meta": 1, "api-keys": []}`,
			errContain: "duplicate 'api-keys' field",
		},
		{
			name:       "non-string item int in array",
			body:       `{"api-keys": ["valid-key", 12345]}`,
			errContain: "item at index 1 is not a string",
		},
		{
			name:       "non-string item null in array",
			body:       `{"api-keys": ["valid-key", null]}`,
			errContain: "item at index 1 is not a string",
		},
		{
			name:       "object item in array",
			body:       `{"api-keys": [{"nested": "value"}]}`,
			errContain: "item at index 0 is not a string",
		},
		{
			name:       "array item in array",
			body:       `{"api-keys": [["nested"]]}`,
			errContain: "item at index 0 is not a string",
		},
		{
			name:       "trailing JSON object",
			body:       `{"api-keys": []}{"x": 1}`,
			errContain: "unexpected trailing data",
		},
		{
			name:       "trailing garbage",
			body:       `{"api-keys": []}oops`,
			errContain: "unexpected trailing data",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			c := New(server.Client(), nil)
			_, err := c.FetchAPIKeys(context.Background(), server.URL, "key")
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.errContain)
			}
			if !errors.Is(err, ErrMalformedAPIKeysResponse) {
				t.Errorf("expected ErrMalformedAPIKeysResponse, got %v", err)
			}
			if !strings.Contains(err.Error(), tc.errContain) {
				t.Errorf("expected error to contain %q, got %q", tc.errContain, err.Error())
			}
		})
	}
}

func TestFetchAPIKeysV8DirectArrayStrictShapes(t *testing.T) {
	cases := []struct {
		name       string
		body       string
		want       []string
		errContain string
	}{
		{name: "direct string array", body: `["key1"," key2 ",""]`, want: []string{"key1", "key2", ""}},
		{name: "empty array", body: `[]`, want: []string{}},
		{name: "null unconfigured", body: `null`, want: []string{}},
		{name: "wrapped object still accepted", body: `{"api-keys":["key1"]}`, want: []string{"key1"}},
		{name: "non-string item", body: `["key1", 123]`, errContain: "item at index 1 is not a string"},
		{name: "null item", body: `["key1", null]`, errContain: "item at index 1 is not a string"},
		{name: "object item", body: `[{"key":"v"}]`, errContain: "item at index 0 is not a string"},
		{name: "trailing data", body: `["key1"] trailing`, errContain: "unexpected trailing data"},
		{name: "second JSON value", body: `["key1"]["key2"]`, errContain: "unexpected trailing data"},
		{name: "scalar root", body: `42`, errContain: "expected JSON array root"},
		{name: "object missing authority", body: `{}`, errContain: "missing 'api-keys' field"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var paths []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.URL.Path)
				if r.URL.Path != "/v8/management/config/access/api-keys" {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			keys, err := New(server.Client(), nil).FetchAPIKeys(context.Background(), server.URL, "key")
			if tc.errContain != "" {
				if err == nil || !errors.Is(err, ErrMalformedAPIKeysResponse) || !strings.Contains(err.Error(), tc.errContain) {
					t.Fatalf("error = %v, want ErrMalformedAPIKeysResponse containing %q", err, tc.errContain)
				}
				if strings.Join(paths, ",") != "/v8/management/config/access/api-keys" {
					t.Fatalf("paths on malformed v8 answer = %v, want only the v8 path", paths)
				}
				return
			}
			if err != nil {
				t.Fatalf("FetchAPIKeys() error = %v", err)
			}
			// Keys are hashed, so compare by count and by the trimmed key set.
			seen := map[string]bool{}
			for _, k := range keys {
				seen[k.KeyHash] = true
			}
			for _, wantKey := range tc.want {
				if strings.TrimSpace(wantKey) == "" {
					continue
				}
				if !seen[sha256Hex(strings.TrimSpace(wantKey))] {
					t.Fatalf("missing hash for %q in %#v", wantKey, keys)
				}
			}
			if strings.Join(paths, ",") != "/v8/management/config/access/api-keys" {
				t.Fatalf("paths = %v, want only the v8 path", paths)
			}
		})
	}
}

func TestFetchAPIKeysFallsBackToLegacyOnlyOn404Or405(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusMethodNotAllowed} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var paths []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.URL.Path)
				switch r.URL.Path {
				case "/v8/management/config/access/api-keys":
					w.WriteHeader(status)
				case "/v0/management/api-keys":
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"api-keys":["legacy-key"]}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			keys, err := New(server.Client(), nil).FetchAPIKeys(context.Background(), server.URL, "key")
			if err != nil || len(keys) != 1 || keys[0].KeyHash != sha256Hex("legacy-key") {
				t.Fatalf("FetchAPIKeys() = (%#v, %v)", keys, err)
			}
			want := "/v8/management/config/access/api-keys,/v0/management/api-keys"
			if strings.Join(paths, ",") != want {
				t.Fatalf("paths = %v, want %s", paths, want)
			}
		})
	}
}

func TestFetchAPIKeysAuthRefusalDoesNotFallBackToLegacy(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var paths []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.URL.Path)
				w.WriteHeader(status)
			}))
			defer server.Close()

			if _, err := New(server.Client(), nil).FetchAPIKeys(context.Background(), server.URL, "key"); err == nil {
				t.Fatal("FetchAPIKeys() error = nil, want refusal")
			}
			if strings.Join(paths, ",") != "/v8/management/config/access/api-keys" {
				t.Fatalf("paths = %v, want only the v8 path", paths)
			}
		})
	}
}

func TestFetchAPIKeys_UnknownFieldsIgnored(t *testing.T) {
	cases := []struct {
		name      string
		body      string
		wantCount int
	}{
		{
			name:      "unknown meta field before authority field",
			body:      `{"observed_at": "2026-09-22T00:00:00Z", "api-keys": ["a"]}`,
			wantCount: 1,
		},
		{
			name:      "unknown complex object before and scalar after",
			body:      `{"meta": {"version": "v1", "nested": [1, 2]}, "api-keys": ["a", "b"], "count": 2}`,
			wantCount: 2,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			c := New(server.Client(), nil)
			keys, err := c.FetchAPIKeys(context.Background(), server.URL, "key")
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(keys) != tc.wantCount {
				t.Fatalf("expected %d keys, got %d", tc.wantCount, len(keys))
			}
		})
	}
}

func TestFetchAPIKeys_Oversized(t *testing.T) {
	t.Run("custom small limit", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"api-keys": ["a-secret-key-that-causes-the-response-to-exceed-the-small-limit-1234567890"]}`))
		}))
		defer server.Close()

		c := New(server.Client(), nil)
		c.(*client).maxResponseBytes = 32

		_, err := c.FetchAPIKeys(context.Background(), server.URL, "key")
		if err == nil {
			t.Fatal("expected error for oversized response, got nil")
		}
		if !errors.Is(err, ErrResponseTooLarge) {
			t.Errorf("expected ErrResponseTooLarge, got %v", err)
		}
		if strings.Contains(err.Error(), "a-secret-key") {
			t.Errorf("secret leaked in error: %v", err)
		}
	})

	t.Run("default limit exceeded", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			// Stream slightly more than maxAPIKeysBytes (4MB)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"api-keys": [`))
			chunk := `"` + strings.Repeat("a", 1024) + `",`
			totalWritten := 14
			for totalWritten < maxAPIKeysBytes+10 {
				n, _ := w.Write([]byte(chunk))
				totalWritten += n
			}
			_, _ = w.Write([]byte(`"end"]}`))
		}))
		defer server.Close()

		c := New(server.Client(), nil)
		_, err := c.FetchAPIKeys(context.Background(), server.URL, "key")
		if err == nil {
			t.Fatal("expected error for oversized response, got nil")
		}
		if !errors.Is(err, ErrResponseTooLarge) {
			t.Errorf("expected ErrResponseTooLarge, got %v", err)
		}
		if !strings.Contains(err.Error(), fmt.Sprintf("exceeds %d bytes", maxAPIKeysBytes)) {
			t.Errorf("expected error to mention limit %d, got: %v", maxAPIKeysBytes, err)
		}
		if strings.Contains(err.Error(), strings.Repeat("a", 64)) {
			t.Errorf("raw data leaked in oversized error message: %v", err)
		}
	})
}

func TestFetchAPIKeys_RawKeyContainmentInError(t *testing.T) {
	rawSecret := "super-sensitive-raw-api-key-9999"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("internal error dump with sensitive key: " + rawSecret))
	}))
	defer server.Close()

	c := New(server.Client(), nil)
	_, err := c.FetchAPIKeys(context.Background(), server.URL, "key")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if strings.Contains(err.Error(), rawSecret) {
		t.Errorf("raw key %q leaked in error message: %v", rawSecret, err)
	}
	if !strings.Contains(err.Error(), "HTTP 500") {
		t.Errorf("expected error to contain 'HTTP 500', got: %v", err)
	}
}

func TestFetchCredentials_ValidAndExcluded(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v8/management/credentials" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"files": [
				{
					"id": "runtime-auth-1",
					"name": "cred1.json",
					"auth_index": "10",
					"provider": "codex",
					"account": "user1@example.com",
					"account_id": "acct-1",
					"disabled": false,
					"runtime_only": false
				},
				{
					"id": "runtime-auth-virtual",
					"name": "virtual.json",
					"auth_index": "11",
					"provider": "plugin",
					"runtime_only": true
				},
				{
					"id": "runtime-auth-2",
					"name": "cred2.json",
					"auth_index": "20",
					"provider": "claude",
					"account": "user2@example.com",
					"account_id": "acct-2",
					"disabled": true
				}
			]
		}`))
	}))
	defer server.Close()

	authFilesClient := cpaauthfiles.New(server.Client())
	c := New(server.Client(), authFilesClient)

	creds, err := c.FetchCredentials(context.Background(), server.URL, "mgmt-key")
	if err != nil {
		t.Fatalf("FetchCredentials failed: %v", err)
	}

	// runtime_only should be excluded, leaving 2 items
	if len(creds) != 2 {
		t.Fatalf("expected 2 creds, got %d", len(creds))
	}

	// Verify metadata mapped correctly
	c1 := creds[0]
	if c1.SourceAuthID != "runtime-auth-1" {
		t.Errorf("SourceAuthID = %q, want runtime-auth-1", c1.SourceAuthID)
	}
	if c1.PhysicalName != "cred1.json" {
		t.Errorf("PhysicalName = %q, want cred1.json", c1.PhysicalName)
	}
	if c1.AuthIndex != "10" {
		t.Errorf("AuthIndex = %q, want 10", c1.AuthIndex)
	}
	if c1.Provider != "codex" {
		t.Errorf("Provider = %q, want codex", c1.Provider)
	}
	if c1.AccountSnapshot != "user1@example.com" {
		t.Errorf("AccountSnapshot = %q, want user1@example.com", c1.AccountSnapshot)
	}
	if c1.AccountIDSnapshot != "acct-1" {
		t.Errorf("AccountIDSnapshot = %q, want acct-1", c1.AccountIDSnapshot)
	}
	if c1.Disabled != false {
		t.Errorf("Disabled = %v, want false", c1.Disabled)
	}

	c2 := creds[1]
	if c2.SourceAuthID != "runtime-auth-2" {
		t.Errorf("SourceAuthID = %q, want runtime-auth-2", c2.SourceAuthID)
	}
	if c2.Disabled != true {
		t.Errorf("Disabled = %v, want true", c2.Disabled)
	}

	// Confirm virtual item was omitted
	for _, c := range creds {
		if c.SourceAuthID == "runtime-auth-virtual" {
			t.Errorf("runtime_only credential was not excluded: %v", c)
		}
	}
}

func TestFetchCredentials_EmptyAuthID_FailClosed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// Credential without id (e.g. disk-only fallback)
		_, _ = w.Write([]byte(`{
			"files": [
				{
					"name": "disk-only.json",
					"auth_index": "1",
					"provider": "codex",
					"runtime_only": false
				}
			]
		}`))
	}))
	defer server.Close()

	authFilesClient := cpaauthfiles.New(server.Client())
	c := New(server.Client(), authFilesClient)

	_, err := c.FetchCredentials(context.Background(), server.URL, "mgmt-key")
	if err == nil {
		t.Fatal("expected error for empty Auth.ID, got nil")
	}
	if !errors.Is(err, ErrIncompleteCredentialInventory) {
		t.Errorf("expected ErrIncompleteCredentialInventory, got %v", err)
	}
}

func TestFetchCredentials_StrictInventoryContract(t *testing.T) {
	tests := []struct {
		name        string
		body        string
		wantCount   int
		wantErr     bool
		errSentinel error
	}{
		{
			name:      "valid non-empty",
			body:      `{"files": [{"id": "auth-1", "name": "cred.json", "runtime_only": false}]}`,
			wantCount: 1,
			wantErr:   false,
		},
		{
			name:      "valid empty",
			body:      `{"files": []}`,
			wantCount: 0,
			wantErr:   false,
		},
		{
			name:        "malformed root empty object",
			body:        `{}`,
			wantErr:     true,
			errSentinel: cpaauthfiles.ErrMalformedAuthFilesResponse,
		},
		{
			name:        "null list",
			body:        `{"files": null}`,
			wantErr:     true,
			errSentinel: cpaauthfiles.ErrMalformedAuthFilesResponse,
		},
		{
			name:        "wrong list type string",
			body:        `{"files": "bad"}`,
			wantErr:     true,
			errSentinel: cpaauthfiles.ErrMalformedAuthFilesResponse,
		},
		{
			name:        "empty object item",
			body:        `{"files": [{}]}`,
			wantErr:     true,
			errSentinel: cpaauthfiles.ErrMalformedAuthFilesResponse,
		},
		{
			name:        "non-object item string",
			body:        `{"files": ["bad"]}`,
			wantErr:     true,
			errSentinel: cpaauthfiles.ErrMalformedAuthFilesResponse,
		},
		{
			name:        "non-object item null",
			body:        `{"files": [null]}`,
			wantErr:     true,
			errSentinel: cpaauthfiles.ErrMalformedAuthFilesResponse,
		},
		{
			name:      "runtime_only only",
			body:      `{"files": [{"id": "virtual-1", "runtime_only": true}]}`,
			wantCount: 0,
			wantErr:   false,
		},
		{
			name:        "missing Auth.ID non-runtime-only",
			body:        `{"files": [{"name": "disk-only.json", "runtime_only": false}]}`,
			wantErr:     true,
			errSentinel: ErrIncompleteCredentialInventory,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tt.body))
			}))
			defer server.Close()

			authFilesClient := cpaauthfiles.New(server.Client())
			c := New(server.Client(), authFilesClient)

			creds, err := c.FetchCredentials(context.Background(), server.URL, "key")
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				if tt.errSentinel != nil && !errors.Is(err, tt.errSentinel) {
					t.Fatalf("expected error %v, got %v", tt.errSentinel, err)
				}
				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(creds) != tt.wantCount {
				t.Fatalf("creds count = %d, want %d", len(creds), tt.wantCount)
			}
		})
	}
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestFetchAPIKeysOmittedV8LeafCorroboratesFullConfigWithoutTouchingV0(t *testing.T) {
	cases := []struct {
		name       string
		configBody string
	}{
		{
			name:       "access section omitted",
			configBody: `{"config-version":8,"server":{"port":8317},"oauth":{"auth-dir":"auths"}}`,
		},
		{
			name:       "access section empty",
			configBody: `{"config-version":8,"access":{}}`,
		},
		{
			name:       "access api-keys null",
			configBody: `{"config-version":8,"access":{"api-keys":null}}`,
		},
		{
			name:       "access api-keys empty array",
			configBody: `{"config-version":8,"access":{"api-keys":[]}}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var v0Hits int
			var paths []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.Method+" "+r.URL.Path)
				if strings.HasPrefix(r.URL.Path, "/v0/management/") {
					v0Hits++
					http.NotFound(w, r)
					return
				}
				w.Header().Set("X-CPA-Version", "v8.1.29")
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/v8/management/config/access/api-keys":
					w.WriteHeader(http.StatusNotFound)
					_, _ = io.WriteString(w, `{"error":"not_found"}`)
				case "/v8/management/config":
					_, _ = io.WriteString(w, tc.configBody)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			keys, err := New(server.Client(), nil).FetchAPIKeys(context.Background(), server.URL, "key")
			if err != nil {
				t.Fatalf("FetchAPIKeys() error = %v", err)
			}
			if len(keys) != 0 {
				t.Fatalf("keys = %+v, want empty", keys)
			}
			if v0Hits != 0 {
				t.Fatalf("v0Hits = %d, want 0", v0Hits)
			}
			want := []string{"GET /v8/management/config/access/api-keys", "GET /v8/management/config"}
			if strings.Join(paths, ",") != strings.Join(want, ",") {
				t.Fatalf("paths = %v, want %v", paths, want)
			}
		})
	}

	t.Run("bare 404 without v8 config corroboration fails instead of returning empty", func(t *testing.T) {
		var paths []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			paths = append(paths, r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"not_found"}`)
		}))
		defer server.Close()

		if _, err := New(server.Client(), nil).FetchAPIKeys(context.Background(), server.URL, "key"); err == nil {
			t.Fatal("FetchAPIKeys() error = nil, want failure when /v8/management/config also returns 404 and /v0 returns 404")
		}
		want := []string{
			"/v8/management/config/access/api-keys",
			"/v8/management/config",
			"/v0/management/api-keys",
		}
		if strings.Join(paths, ",") != strings.Join(want, ",") {
			t.Fatalf("paths = %v, want %v", paths, want)
		}
	})
}

func TestFetchAPIKeysOmittedV8LeafCorroborationRequiresExactConfigVersion(t *testing.T) {
	serve := func(t *testing.T, configBody string) (*httptest.Server, *int) {
		t.Helper()
		v0Hits := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/v0/management/") {
				v0Hits++
				http.NotFound(w, r)
				return
			}
			w.Header().Set("X-CPA-Version", "v8.1.29")
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v8/management/config/access/api-keys":
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"error":"not_found"}`)
			case "/v8/management/config":
				_, _ = io.WriteString(w, configBody)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(server.Close)
		return server, &v0Hits
	}

	for _, tc := range []struct {
		name       string
		configBody string
	}{
		{name: "empty object", configBody: `{}`},
		{name: "status only", configBody: `{"status":"ok"}`},
		{name: "null config-version", configBody: `{"config-version":null}`},
		{name: "old config-version", configBody: `{"config-version":7}`},
		{name: "string config-version", configBody: `{"config-version":"8"}`},
		{name: "fractional config-version", configBody: `{"config-version":8.5}`},
		{name: "boolean config-version", configBody: `{"config-version":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, v0Hits := serve(t, tc.configBody)
			if _, err := New(server.Client(), nil).FetchAPIKeys(context.Background(), server.URL, "key"); err == nil {
				t.Fatal("FetchAPIKeys() error = nil, want invalid config rejection")
			} else if !errors.Is(err, ErrMalformedAPIKeysResponse) {
				t.Fatalf("FetchAPIKeys() err = %v, want ErrMalformedAPIKeysResponse", err)
			}
			if *v0Hits != 0 {
				t.Fatalf("v0Hits = %d, want 0", *v0Hits)
			}
		})
	}

	t.Run("exact 8 succeeds with empty inventory", func(t *testing.T) {
		server, v0Hits := serve(t, `{"config-version":8}`)
		keys, err := New(server.Client(), nil).FetchAPIKeys(context.Background(), server.URL, "key")
		if err != nil {
			t.Fatalf("FetchAPIKeys() error = %v", err)
		}
		if len(keys) != 0 {
			t.Fatalf("keys = %+v, want empty", keys)
		}
		if *v0Hits != 0 {
			t.Fatalf("v0Hits = %d, want 0", *v0Hits)
		}
	})
}

func TestDefaultClientNeverFollowsRedirectsOrForwardsAuthorization(t *testing.T) {
	for _, code := range []int{
		http.StatusMovedPermanently,
		http.StatusFound,
		http.StatusTemporaryRedirect,
		http.StatusPermanentRedirect,
	} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			var targetHits atomic.Int32
			var forwarded atomic.Value
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				targetHits.Add(1)
				forwarded.Store(r.Header.Get("Authorization"))
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `["secret-key"]`)
			}))
			defer target.Close()

			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, target.URL+r.URL.Path, code)
			}))
			defer upstream.Close()

			c := New(nil, nil)
			if _, err := c.FetchAPIKeys(context.Background(), upstream.URL, "management-key"); err == nil {
				t.Fatalf("FetchAPIKeys() error = nil, want redirect refusal for HTTP %d", code)
			}
			if _, err := FetchMutationEvidence(context.Background(), upstream.URL, "management-key", "old", "new"); err == nil {
				t.Fatalf("FetchMutationEvidence() error = nil, want redirect refusal for HTTP %d", code)
			}
			if targetHits.Load() != 0 {
				t.Fatalf("redirect target received %d requests for HTTP %d", targetHits.Load(), code)
			}
			if got, _ := forwarded.Load().(string); got != "" {
				t.Fatalf("Authorization reached redirect target: %q", got)
			}
		})
	}
}

func TestNewNilClientsUseBoundedRedirectRefusingHTTPClient(t *testing.T) {
	c := New(nil, nil).(*client)
	if c.httpClient == http.DefaultClient || c.httpClient.Timeout <= 0 {
		t.Fatalf("unexpected default client: %+v", c.httpClient)
	}
	if c.httpClient.CheckRedirect == nil {
		t.Fatal("CheckRedirect = nil, want refusal")
	}
	if err := c.httpClient.CheckRedirect(nil, nil); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("CheckRedirect() = %v, want ErrUseLastResponse", err)
	}
}

func TestRetiredV0APIKeysOmittedLeafKeepsVersionAcrossConfigProbe(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case apiKeysV8Path:
			w.Header().Set("X-CPA-Version", "8.2.0")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"not_found"}`)
		case configV8Path:
			http.NotFound(w, r)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	_, err := New(upstream.Client(), nil).FetchAPIKeys(context.Background(), upstream.URL, "test-key")
	if err == nil || calls.Load() != 2 {
		t.Fatalf("calls = %d, error = %v", calls.Load(), err)
	}
}
