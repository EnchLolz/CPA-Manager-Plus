package proxy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpa"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpaauthfiles"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/managerconfig"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

func testAuthFileContentSHA256(content []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(content))
}

func testVerifiedAuthFileWriteRequest(t *testing.T, name string, currentContent []byte, nextContent []byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", name)
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := part.Write(nextContent); err != nil {
		t.Fatalf("write form file: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}
	identityJSON, err := json.Marshal([]map[string]any{{
		"name":      name,
		"runtimeId": "runtime-1",
		"authIndex": "auth-1",
		"provider":  "codex",
		"accountId": "account-1",
	}})
	if err != nil {
		t.Fatalf("marshal identities: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, "/v0/management/auth-files", bytes.NewReader(body.Bytes()))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set(authFileWriteIdentitiesHeader, url.QueryEscape(string(identityJSON)))
	req.Header.Set(authFileWriteContentSHA256Header, testAuthFileContentSHA256(currentContent))
	return req
}

func TestInspectAuthFileOwnershipMutationRestoresStatusBody(t *testing.T) {
	body := `{"name":"auth-a.json","auth_index":"auth-1","disabled":false}`
	req, err := http.NewRequest(http.MethodPatch, "/v0/management/auth-files/status", strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	mutation, err := inspectAuthFileOwnershipMutation(req)
	if err != nil {
		t.Fatalf("inspect mutation: %v", err)
	}
	if len(mutation.fileNames) != 1 || mutation.fileNames[0] != "auth-a.json" || mutation.clearAll || mutation.statusMutation == nil {
		t.Fatalf("mutation = %#v", mutation)
	}
	if mutation.statusMutation.selector != "auth-a.json" || mutation.statusMutation.authIndex != "auth-1" {
		t.Fatalf("status mutation = %#v", mutation.statusMutation)
	}
	raw, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatalf("read restored body: %v", err)
	}
	if string(raw) != body {
		t.Fatalf("restored body = %q, want %q", raw, body)
	}
}

func TestInspectAuthFileOwnershipMutationDetectsLegacyDisabledPatch(t *testing.T) {
	req, err := http.NewRequest(
		http.MethodPatch,
		"/v0/management/auth-files",
		strings.NewReader(`{"name":"auth-a.json","auth_index":"auth-1","disabled":true}`),
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	mutation, err := inspectAuthFileOwnershipMutation(req)
	if err != nil {
		t.Fatalf("inspect mutation: %v", err)
	}
	if len(mutation.fileNames) != 1 || mutation.fileNames[0] != "auth-a.json" || mutation.statusMutation == nil {
		t.Fatalf("mutation = %#v", mutation)
	}
}

func TestInspectAuthFileOwnershipMutationUsesPhysicalNameForRuntimeDeleteSelector(t *testing.T) {
	req, err := http.NewRequest(http.MethodDelete, "/v0/management/auth-files?name=runtime-auth-1", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set(authFilePhysicalNameHeader, "shared.json")

	mutation, err := inspectAuthFileOwnershipMutation(req)
	if err != nil {
		t.Fatalf("inspect mutation: %v", err)
	}
	if len(mutation.fileNames) != 1 || mutation.fileNames[0] != "shared.json" {
		t.Fatalf("runtime delete mutation = %#v, want physical file ownership", mutation)
	}
}

func TestAuthFileMutationLockTargetsUseGlobalLockForUnverifiedSelectors(t *testing.T) {
	tests := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{
			name:   "legacy status runtime selector",
			method: http.MethodPatch,
			path:   "/v0/management/auth-files/status",
			body:   `{"name":"runtime-auth-1","auth_index":"auth-1","disabled":true}`,
		},
		{
			name:   "legacy delete runtime selector",
			method: http.MethodDelete,
			path:   "/v0/management/auth-files?name=runtime-auth-1",
		},
		{
			name:   "legacy fields runtime selector",
			method: http.MethodPatch,
			path:   "/v0/management/auth-files/fields",
			body:   `{"name":"runtime-auth-1","priority":10}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var body io.Reader
			if tc.body != "" {
				body = strings.NewReader(tc.body)
			}
			req, err := http.NewRequest(tc.method, tc.path, body)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			mutation, err := inspectAuthFileOwnershipMutation(req)
			if err != nil {
				t.Fatalf("inspect mutation: %v", err)
			}
			if keys, all := authFileMutationLockTargets(mutation); !all || len(keys) != 0 {
				t.Fatalf("lock targets = %v all=%t, want global lock", keys, all)
			}
		})
	}
}

func TestAuthFileMutationLockTargetsKeepPhysicalMetadataFileScoped(t *testing.T) {
	req, err := http.NewRequest(
		http.MethodPatch,
		"/v0/management/auth-files/status",
		strings.NewReader(`{"name":"runtime-auth-1","auth_index":"auth-1","disabled":true,"cpamp_physical_name":"shared.json"}`),
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	mutation, err := inspectAuthFileOwnershipMutation(req)
	if err != nil {
		t.Fatalf("inspect mutation: %v", err)
	}
	keys, all := authFileMutationLockTargets(mutation)
	if all || strings.Join(keys, ",") != "runtime-auth-1,shared.json" {
		t.Fatalf("lock targets = %v all=%t, want shared.json file lock", keys, all)
	}
}

func TestPrepareAuthFileDeleteMutationVerifiesIdentityAndPreservesExplicitSourceFallback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0/management/auth-files" || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"id":         "runtime-plugin",
			"name":       "source.json",
			"auth_index": "auth-1",
			"provider":   "gemini-cli",
			"account":    "project@example.com",
		}})
	}))
	defer server.Close()

	identityJSON, err := json.Marshal([]map[string]any{{
		"name":            "source.json",
		"runtimeId":       "runtime-plugin",
		"authIndex":       "auth-1",
		"provider":        "gemini-cli",
		"accountSnapshot": "project@example.com",
	}})
	if err != nil {
		t.Fatalf("marshal identities: %v", err)
	}
	req, err := http.NewRequest(http.MethodDelete, "/v0/management/auth-files?name=source.json", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set(authFilePhysicalNameHeader, "source.json")
	req.Header.Set(authFileDeleteIdentitiesHeader, url.QueryEscape(string(identityJSON)))

	mutation, err := inspectAuthFileOwnershipMutation(req)
	if err != nil {
		t.Fatalf("inspect mutation: %v", err)
	}
	if mutation.deleteMutation == nil || len(mutation.deleteMutation.identities) != 1 {
		t.Fatalf("delete mutation = %#v", mutation.deleteMutation)
	}
	mutation, err = New(nil).prepareAuthFileDeleteMutation(context.Background(), store.Setup{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	}, req, mutation)
	if err != nil {
		t.Fatalf("prepare delete mutation: %v", err)
	}
	if got := req.URL.Query().Get("name"); got != "source.json" {
		t.Fatalf("forward selector = %q, want explicit physical source fallback", got)
	}
	if len(mutation.fileNames) != 1 || mutation.fileNames[0] != "source.json" {
		t.Fatalf("prepared mutation = %#v", mutation)
	}
}

func TestPrepareAuthFileDeleteMutationRejectsSingleSourceRuntimeCollision(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0/management/auth-files" || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"id":         "runtime-plugin",
				"name":       "source.json",
				"auth_index": "auth-1",
				"provider":   "gemini-cli",
				"account":    "project@example.com",
			},
			{
				"id":         "source.json",
				"name":       "other.json",
				"auth_index": "auth-2",
				"provider":   "codex",
				"account_id": "other-account",
			},
		})
	}))
	defer server.Close()

	identityJSON, err := json.Marshal([]map[string]any{{
		"name":            "source.json",
		"runtimeId":       "runtime-plugin",
		"authIndex":       "auth-1",
		"provider":        "gemini-cli",
		"accountSnapshot": "project@example.com",
	}})
	if err != nil {
		t.Fatalf("marshal identities: %v", err)
	}
	req, err := http.NewRequest(http.MethodDelete, "/v0/management/auth-files?name=source.json", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set(authFilePhysicalNameHeader, "source.json")
	req.Header.Set(authFileDeleteIdentitiesHeader, url.QueryEscape(string(identityJSON)))

	mutation, err := inspectAuthFileOwnershipMutation(req)
	if err != nil {
		t.Fatalf("inspect mutation: %v", err)
	}
	_, err = New(nil).prepareAuthFileDeleteMutation(context.Background(), store.Setup{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	}, req, mutation)
	if !errors.Is(err, cpaauthfiles.ErrDeleteMutationScopeAmbiguous) {
		t.Fatalf("prepare single source collision error = %v, want ErrDeleteMutationScopeAmbiguous", err)
	}
}

func TestPrepareAuthFileDeleteMutationRejectsChangedIdentity(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0/management/auth-files" || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"id":         "runtime-1",
			"name":       "shared.json",
			"auth_index": "auth-1",
			"provider":   "codex",
			"account_id": "replacement-account",
		}})
	}))
	defer server.Close()

	identityJSON, err := json.Marshal([]map[string]any{{
		"name":      "shared.json",
		"runtimeId": "runtime-1",
		"authIndex": "auth-1",
		"provider":  "codex",
		"accountId": "original-account",
	}})
	if err != nil {
		t.Fatalf("marshal identities: %v", err)
	}
	req, err := http.NewRequest(http.MethodDelete, "/v0/management/auth-files?name=runtime-1", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set(authFilePhysicalNameHeader, "shared.json")
	req.Header.Set(authFileDeleteIdentitiesHeader, url.QueryEscape(string(identityJSON)))
	mutation, err := inspectAuthFileOwnershipMutation(req)
	if err != nil {
		t.Fatalf("inspect mutation: %v", err)
	}
	_, err = New(nil).prepareAuthFileDeleteMutation(context.Background(), store.Setup{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	}, req, mutation)
	if !errors.Is(err, cpaauthfiles.ErrIdentityMismatch) {
		t.Fatalf("prepare delete mutation error = %v, want ErrIdentityMismatch", err)
	}
}

func TestPrepareAuthFileStatusMutationTargetsSameNameCredential(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0/management/auth-files" || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"id": "runtime-1", "name": "shared.json", "auth_index": "auth-1", "provider": "codex", "account_id": "account-1"},
			{"id": "runtime-2", "name": "shared.json", "auth_index": "2", "provider": "codex", "account_id": "account-2"},
		})
	}))
	defer server.Close()

	req, err := http.NewRequest(
		http.MethodPatch,
		"/v0/management/auth-files/status",
		strings.NewReader(`{"name":"shared.json","auth_index":2,"disabled":true}`),
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	mutation, err := inspectAuthFileOwnershipMutation(req)
	if err != nil {
		t.Fatalf("inspect mutation: %v", err)
	}
	mutation, err = New(nil).prepareAuthFileStatusMutation(context.Background(), store.Setup{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	}, req, mutation)
	if err != nil {
		t.Fatalf("prepare status mutation: %v", err)
	}
	if len(mutation.fileNames) != 0 || len(mutation.ownershipTargets) != 1 {
		t.Fatalf("prepared mutation = %#v", mutation)
	}
	target := mutation.ownershipTargets[0]
	if target.FileName != "shared.json" || target.Provider == nil || *target.Provider != "codex" ||
		target.AuthIndex == nil || *target.AuthIndex != "2" ||
		target.AccountID == nil || *target.AccountID != "account-2" {
		t.Fatalf("ownership target = %#v", target)
	}
	var payload struct {
		Name      string `json:"name"`
		AuthIndex string `json:"auth_index"`
		Disabled  bool   `json:"disabled"`
	}
	if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
		t.Fatalf("decode rewritten request: %v", err)
	}
	if payload.Name != "runtime-2" || payload.AuthIndex != "2" || !payload.Disabled {
		t.Fatalf("rewritten payload = %#v", payload)
	}
}

func TestPrepareAuthFileStatusMutationRejectsCPAMPIdentityReplacement(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0/management/auth-files" || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"id":         "runtime-1",
			"name":       "shared.json",
			"auth_index": "auth-1",
			"provider":   "codex",
			"account_id": "replacement-account",
		}})
	}))
	defer server.Close()

	req, err := http.NewRequest(
		http.MethodPatch,
		"/v0/management/auth-files/status",
		strings.NewReader(`{"name":"runtime-1","auth_index":"auth-1","disabled":true,"cpamp_physical_name":"shared.json","cpamp_runtime_id":"runtime-1","cpamp_provider":"codex","cpamp_account_id":"original-account"}`),
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	mutation, err := inspectAuthFileOwnershipMutation(req)
	if err != nil {
		t.Fatalf("inspect mutation: %v", err)
	}
	_, err = New(nil).prepareAuthFileStatusMutation(context.Background(), store.Setup{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	}, req, mutation)
	if !errors.Is(err, cpaauthfiles.ErrIdentityMismatch) {
		t.Fatalf("prepare status mutation error = %v, want ErrIdentityMismatch", err)
	}
}

func TestPrepareAuthFileFieldsMutationVerifiesIdentityAndRewritesRuntimeSelector(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0/management/auth-files" || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"id":         "runtime-1",
			"name":       "shared.json",
			"auth_index": "auth-1",
			"provider":   "codex",
			"account_id": "account-1",
			"account":    "user@example.com",
		}})
	}))
	defer server.Close()

	identityJSON, err := json.Marshal([]map[string]any{{
		"name":      "shared.json",
		"runtimeId": "runtime-1",
		"authIndex": "auth-1",
		"provider":  "codex",
		"accountId": "account-1",
	}})
	if err != nil {
		t.Fatalf("marshal identity: %v", err)
	}
	req, err := http.NewRequest(
		http.MethodPatch,
		"/v0/management/auth-files/fields",
		strings.NewReader(`{"name":"shared.json","priority":10}`),
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set(authFileMutationIdentityHeader, url.QueryEscape(string(identityJSON)))

	mutation, err := inspectAuthFileOwnershipMutation(req)
	if err != nil {
		t.Fatalf("inspect fields mutation: %v", err)
	}
	if mutation.fieldsMutation == nil || len(mutation.fileNames) != 0 {
		t.Fatalf("fields mutation = %#v", mutation)
	}
	mutation, err = New(nil).prepareAuthFileFieldsMutation(context.Background(), store.Setup{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	}, req, mutation)
	if err != nil {
		t.Fatalf("prepare fields mutation: %v", err)
	}
	var payload map[string]any
	if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
		t.Fatalf("decode rewritten fields payload: %v", err)
	}
	if payload["name"] != "runtime-1" || payload["priority"] != float64(10) {
		t.Fatalf("rewritten fields payload = %#v", payload)
	}
}

func TestPrepareAuthFileFieldsMutationRejectsIdentityReplacement(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"id":         "runtime-1",
			"name":       "shared.json",
			"auth_index": "auth-1",
			"provider":   "codex",
			"account_id": "replacement-account",
		}})
	}))
	defer server.Close()

	identityJSON, err := json.Marshal([]map[string]any{{
		"name":      "shared.json",
		"runtimeId": "runtime-1",
		"authIndex": "auth-1",
		"provider":  "codex",
		"accountId": "original-account",
	}})
	if err != nil {
		t.Fatalf("marshal identity: %v", err)
	}
	req, err := http.NewRequest(
		http.MethodPatch,
		"/v0/management/auth-files/fields",
		strings.NewReader(`{"name":"runtime-1","priority":10}`),
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set(authFileMutationIdentityHeader, url.QueryEscape(string(identityJSON)))
	mutation, err := inspectAuthFileOwnershipMutation(req)
	if err != nil {
		t.Fatalf("inspect fields mutation: %v", err)
	}
	_, err = New(nil).prepareAuthFileFieldsMutation(context.Background(), store.Setup{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	}, req, mutation)
	if !errors.Is(err, cpaauthfiles.ErrIdentityMismatch) {
		t.Fatalf("prepare fields mutation error = %v, want ErrIdentityMismatch", err)
	}
}

func TestPrepareAuthFileStatusMutationStripsCPAMPIdentityBeforeForwarding(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"id":         "runtime-1",
			"name":       "shared.json",
			"auth_index": "auth-1",
			"provider":   "codex",
			"account_id": "account-1",
			"account":    "user@example.com",
		}})
	}))
	defer server.Close()

	req, err := http.NewRequest(
		http.MethodPatch,
		"/v0/management/auth-files/status",
		strings.NewReader(`{"name":"runtime-1","auth_index":"auth-1","disabled":true,"cpamp_physical_name":"shared.json","cpamp_runtime_id":"runtime-1","cpamp_provider":"codex","cpamp_account_id":"account-1","cpamp_account_snapshot":"user@example.com","cpamp_source_identities":[{"name":"shared.json","runtime_id":"runtime-1","auth_index":"auth-1","provider":"codex","account_id":"account-1"}]}`),
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	mutation, err := inspectAuthFileOwnershipMutation(req)
	if err != nil {
		t.Fatalf("inspect mutation: %v", err)
	}
	_, err = New(nil).prepareAuthFileStatusMutation(context.Background(), store.Setup{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	}, req, mutation)
	if err != nil {
		t.Fatalf("prepare status mutation: %v", err)
	}
	var payload map[string]any
	if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
		t.Fatalf("decode rewritten request: %v", err)
	}
	for _, key := range []string{
		"cpamp_physical_name",
		"cpamp_runtime_id",
		"cpamp_provider",
		"cpamp_account_id",
		"cpamp_account_snapshot",
		"cpamp_source_identities",
	} {
		if _, exists := payload[key]; exists {
			t.Fatalf("rewritten payload leaked %s: %#v", key, payload)
		}
	}
}

func TestPrepareAuthFileStatusMutationRejectsAddedPluginSourceMember(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v0/management/auth-files" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"id": "runtime-a", "name": "source.json", "auth_index": "auth-a", "provider": "gemini-cli", "account_id": "account-a"},
			{"id": "runtime-b", "name": "source.json", "auth_index": "auth-b", "provider": "gemini-cli", "account_id": "account-b"},
			{"id": "runtime-added", "name": "source.json", "auth_index": "auth-added", "provider": "gemini-cli", "account_id": "account-added"},
		})
	}))
	defer server.Close()

	req, err := http.NewRequest(
		http.MethodPatch,
		"/v0/management/auth-files/status",
		strings.NewReader(`{"name":"source.json","auth_index":"auth-b","disabled":true,"cpamp_source_file":true,"cpamp_physical_name":"source.json","cpamp_runtime_id":"runtime-b","cpamp_provider":"gemini-cli","cpamp_account_id":"account-b","cpamp_source_identities":[{"name":"source.json","runtime_id":"runtime-a","auth_index":"auth-a","provider":"gemini-cli","account_id":"account-a"},{"name":"source.json","runtime_id":"runtime-b","auth_index":"auth-b","provider":"gemini-cli","account_id":"account-b"}]}`),
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	mutation, err := inspectAuthFileOwnershipMutation(req)
	if err != nil {
		t.Fatalf("inspect mutation: %v", err)
	}
	_, err = New(nil).prepareAuthFileStatusMutation(context.Background(), store.Setup{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	}, req, mutation)
	if !errors.Is(err, cpaauthfiles.ErrIdentityMismatch) {
		t.Fatalf("prepare status mutation error = %v, want ErrIdentityMismatch", err)
	}
}

func TestPrepareAuthFileStatusMutationDoesNotFallBackFromRuntimeIDOnAuthIndexMismatch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v0/management/auth-files" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"id": "source.json", "name": "other.json", "auth_index": "auth-other"},
			{"id": "runtime-target", "name": "source.json", "auth_index": "auth-target"},
		})
	}))
	defer server.Close()

	req, err := http.NewRequest(
		http.MethodPatch,
		"/v0/management/auth-files/status",
		strings.NewReader(`{"name":"source.json","auth_index":"auth-target","disabled":true}`),
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	mutation, err := inspectAuthFileOwnershipMutation(req)
	if err != nil {
		t.Fatalf("inspect mutation: %v", err)
	}
	_, err = New(nil).prepareAuthFileStatusMutation(context.Background(), store.Setup{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	}, req, mutation)
	if !errors.Is(err, cpaauthfiles.ErrAuthFileNotFound) {
		t.Fatalf("prepare status mutation error = %v, want ErrAuthFileNotFound", err)
	}
}

func TestPrepareLegacyAuthFileStatusMutationPreservesPhysicalSelector(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0/management/auth-files" || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"id": "runtime-2", "name": "shared.json", "auth_index": "auth-2", "provider": "codex", "account_id": "account-2"},
		})
	}))
	defer server.Close()

	req, err := http.NewRequest(
		http.MethodPatch,
		"/v0/management/auth-files",
		strings.NewReader(`{"name":"shared.json","auth_index":"auth-2","disabled":true}`),
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	mutation, err := inspectAuthFileOwnershipMutation(req)
	if err != nil {
		t.Fatalf("inspect mutation: %v", err)
	}
	mutation, err = New(nil).prepareAuthFileStatusMutation(context.Background(), store.Setup{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	}, req, mutation)
	if err != nil {
		t.Fatalf("prepare status mutation: %v", err)
	}
	if len(mutation.ownershipTargets) != 1 {
		t.Fatalf("prepared mutation = %#v", mutation)
	}
	var payload struct {
		Name      string `json:"name"`
		AuthIndex string `json:"auth_index"`
		Disabled  bool   `json:"disabled"`
	}
	if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
		t.Fatalf("decode rewritten request: %v", err)
	}
	if payload.Name != "shared.json" || payload.AuthIndex != "auth-2" || !payload.Disabled {
		t.Fatalf("rewritten legacy payload = %#v", payload)
	}
}

func TestPrepareAuthFileStatusMutationAllowsSharedPhysicalSourceScope(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"id": "source.json", "name": "source.json", "auth_index": "source-index"},
			{"id": "virtual-child", "name": "source.json", "auth_index": "child-index"},
		})
	}))
	defer server.Close()

	req, err := http.NewRequest(
		http.MethodPatch,
		"/v0/management/auth-files/status",
		strings.NewReader(`{"name":"source.json","auth_index":"source-index","disabled":true}`),
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	mutation, err := inspectAuthFileOwnershipMutation(req)
	if err != nil {
		t.Fatalf("inspect mutation: %v", err)
	}
	mutation, err = New(nil).prepareAuthFileStatusMutation(context.Background(), store.Setup{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	}, req, mutation)
	if err != nil {
		t.Fatalf("prepare status mutation: %v", err)
	}
	if len(mutation.fileNames) != 1 || mutation.fileNames[0] != "source.json" || len(mutation.ownershipTargets) != 0 {
		t.Fatalf("prepared mutation = %#v, want whole source file ownership scope", mutation)
	}
	var payload struct {
		Name      string `json:"name"`
		AuthIndex string `json:"auth_index"`
		Disabled  bool   `json:"disabled"`
	}
	if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
		t.Fatalf("decode rewritten request: %v", err)
	}
	if payload.Name != "source.json" || payload.AuthIndex != "source-index" || !payload.Disabled {
		t.Fatalf("rewritten payload = %#v", payload)
	}
}

func TestPrepareAuthFileStatusMutationAllowsExplicitPluginSourceFallbackWithoutSourceRow(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"id": "virtual-a", "name": "source.json", "auth_index": "auth-a", "provider": "gemini-cli"},
			{"id": "virtual-b", "name": "source.json", "auth_index": "auth-b", "provider": "gemini-cli"},
		})
	}))
	defer server.Close()

	req, err := http.NewRequest(
		http.MethodPatch,
		"/v0/management/auth-files/status",
		strings.NewReader(`{"name":"source.json","auth_index":"auth-b","disabled":true,"cpamp_source_file":true,"cpamp_source_identities":[{"name":"source.json","runtime_id":"virtual-a","auth_index":"auth-a","provider":"gemini-cli"},{"name":"source.json","runtime_id":"virtual-b","auth_index":"auth-b","provider":"gemini-cli"}]}`),
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	mutation, err := inspectAuthFileOwnershipMutation(req)
	if err != nil {
		t.Fatalf("inspect mutation: %v", err)
	}
	if mutation.statusMutation == nil || !mutation.statusMutation.sourceFile {
		t.Fatalf("status mutation = %#v, want explicit source-file fallback", mutation.statusMutation)
	}
	mutation, err = New(nil).prepareAuthFileStatusMutation(context.Background(), store.Setup{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	}, req, mutation)
	if err != nil {
		t.Fatalf("prepare status mutation: %v", err)
	}
	if len(mutation.fileNames) != 1 || mutation.fileNames[0] != "source.json" || len(mutation.ownershipTargets) != 0 {
		t.Fatalf("prepared mutation = %#v, want whole source file ownership scope", mutation)
	}
	var payload map[string]any
	if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
		t.Fatalf("decode rewritten request: %v", err)
	}
	if payload["name"] != "source.json" || payload["auth_index"] != "auth-b" || payload["disabled"] != true {
		t.Fatalf("rewritten payload = %#v", payload)
	}
	if _, exists := payload["cpamp_source_file"]; exists {
		t.Fatalf("rewritten payload leaked CPAMP fallback marker: %#v", payload)
	}
}

func TestPrepareAuthFileStatusMutationRejectsExplicitSourceFileRuntimeCollision(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v0/management/auth-files" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"id": "source.json", "name": "other.json", "auth_index": "auth-other"},
			{"id": "runtime-target", "name": "source.json", "auth_index": "auth-target", "provider": "gemini-cli"},
		})
	}))
	defer server.Close()

	req, err := http.NewRequest(
		http.MethodPatch,
		"/v0/management/auth-files/status",
		strings.NewReader(`{"name":"source.json","auth_index":"auth-target","disabled":true,"cpamp_source_file":true,"cpamp_source_identities":[{"name":"source.json","runtime_id":"runtime-target","auth_index":"auth-target","provider":"gemini-cli"}]}`),
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	mutation, err := inspectAuthFileOwnershipMutation(req)
	if err != nil {
		t.Fatalf("inspect mutation: %v", err)
	}
	_, err = New(nil).prepareAuthFileStatusMutation(context.Background(), store.Setup{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	}, req, mutation)
	if !errors.Is(err, cpaauthfiles.ErrStatusMutationScopeAmbiguous) {
		t.Fatalf("prepare source-file mutation error = %v, want ErrStatusMutationScopeAmbiguous", err)
	}
}

func TestPrepareAuthFileStatusMutationAllowsExplicitSinglePluginSourceFallback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"id": "virtual-a", "name": "source.json", "auth_index": "auth-a", "provider": "gemini-cli",
		}})
	}))
	defer server.Close()

	req, err := http.NewRequest(
		http.MethodPatch,
		"/v0/management/auth-files/status",
		strings.NewReader(`{"name":"source.json","auth_index":"auth-a","disabled":true,"cpamp_source_file":true,"cpamp_source_identities":[{"name":"source.json","runtime_id":"virtual-a","auth_index":"auth-a","provider":"gemini-cli"}]}`),
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	mutation, err := inspectAuthFileOwnershipMutation(req)
	if err != nil {
		t.Fatalf("inspect mutation: %v", err)
	}
	mutation, err = New(nil).prepareAuthFileStatusMutation(context.Background(), store.Setup{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	}, req, mutation)
	if err != nil {
		t.Fatalf("prepare status mutation: %v", err)
	}
	if len(mutation.fileNames) != 1 || mutation.fileNames[0] != "source.json" || len(mutation.ownershipTargets) != 0 {
		t.Fatalf("prepared mutation = %#v, want whole single-member source ownership scope", mutation)
	}
	var payload map[string]any
	if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
		t.Fatalf("decode rewritten request: %v", err)
	}
	if payload["name"] != "source.json" || payload["auth_index"] != "auth-a" || payload["disabled"] != true {
		t.Fatalf("rewritten payload = %#v", payload)
	}
	if _, exists := payload["cpamp_source_file"]; exists {
		t.Fatalf("rewritten payload leaked CPAMP fallback marker: %#v", payload)
	}
}

func TestPrepareAuthFileStatusMutationRejectsExpandedChild(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("name") {
		case "virtual-child":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": "virtual-child", "name": "source.json", "auth_index": "child-index"},
			})
		case "source.json":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": "source.json", "name": "source.json", "auth_index": "source-index"},
				{"id": "virtual-child", "name": "source.json", "auth_index": "child-index"},
			})
		default:
			t.Fatalf("unexpected query = %q", r.URL.RawQuery)
		}
	}))
	defer server.Close()

	req, err := http.NewRequest(
		http.MethodPatch,
		"/v0/management/auth-files/status",
		strings.NewReader(`{"name":"virtual-child","auth_index":"child-index","disabled":true}`),
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	mutation, err := inspectAuthFileOwnershipMutation(req)
	if err != nil {
		t.Fatalf("inspect mutation: %v", err)
	}
	_, err = New(nil).prepareAuthFileStatusMutation(context.Background(), store.Setup{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	}, req, mutation)
	if !errors.Is(err, cpaauthfiles.ErrStatusMutationScopeAmbiguous) {
		t.Fatalf("prepare error = %v, want ErrStatusMutationScopeAmbiguous", err)
	}
}

func TestInspectAuthFileOwnershipMutationReadsMultipartUpload(t *testing.T) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "auth-a.json")
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := part.Write([]byte(`{"type":"codex"}`)); err != nil {
		t.Fatalf("write form file: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	req, err := http.NewRequest(http.MethodPost, "/v0/management/auth-files", bytes.NewReader(body.Bytes()))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	mutation, err := inspectAuthFileOwnershipMutation(req)
	if err != nil {
		t.Fatalf("inspect mutation: %v", err)
	}
	if len(mutation.fileNames) != 1 || mutation.fileNames[0] != "auth-a.json" {
		t.Fatalf("mutation = %#v", mutation)
	}
	restored, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatalf("read restored request: %v", err)
	}
	if !bytes.Equal(restored, body.Bytes()) {
		t.Fatal("multipart request body was not restored")
	}
}

func TestPrepareAuthFileWriteMutationVerifiesCompleteSourceMembership(t *testing.T) {
	sourceContent := []byte(`[{"auth_index":"auth-1"},{"auth_index":"auth-2"}]`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v0/management/auth-files":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": "runtime-1", "name": "shared.json", "auth_index": "auth-1", "provider": "codex", "account_id": "account-1"},
				{"id": "runtime-2", "name": "shared.json", "auth_index": "auth-2", "provider": "codex", "account_id": "account-2"},
			})
		case "/v0/management/auth-files/download":
			if got := r.URL.Query().Get("name"); got != "shared.json" {
				t.Fatalf("download name = %q", got)
			}
			_, _ = w.Write(sourceContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "shared.json")
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := part.Write(sourceContent); err != nil {
		t.Fatalf("write form file: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}
	identityJSON, err := json.Marshal([]map[string]any{
		{"name": "shared.json", "runtimeId": "runtime-1", "authIndex": "auth-1", "provider": "codex", "accountId": "account-1"},
		{"name": "shared.json", "runtimeId": "runtime-2", "authIndex": "auth-2", "provider": "codex", "accountId": "account-2"},
	})
	if err != nil {
		t.Fatalf("marshal identities: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, "/v0/management/auth-files", bytes.NewReader(body.Bytes()))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set(authFileWriteIdentitiesHeader, url.QueryEscape(string(identityJSON)))
	req.Header.Set(authFileWriteContentSHA256Header, testAuthFileContentSHA256(sourceContent))
	mutation, err := inspectAuthFileOwnershipMutation(req)
	if err != nil {
		t.Fatalf("inspect write mutation: %v", err)
	}
	if mutation.writeMutation == nil || len(mutation.fileNames) != 1 {
		t.Fatalf("write mutation = %#v", mutation)
	}
	prepared, err := New(nil).prepareAuthFileWriteMutation(context.Background(), store.Setup{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	}, req, mutation)
	if err != nil {
		t.Fatalf("prepare write mutation: %v", err)
	}
	if len(prepared.fileNames) != 0 || len(prepared.ownershipTargets) != 0 {
		t.Fatalf("verified fields write ownership mutation = %#v, want none", prepared)
	}
}

func TestPrepareAuthFileWriteMutationRejectsChangedSourceContent(t *testing.T) {
	currentContent := []byte(`[{"auth_index":"auth-1","note":"new"}]`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v0/management/auth-files":
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id":         "runtime-1",
				"name":       "shared.json",
				"auth_index": "auth-1",
				"provider":   "codex",
				"account_id": "account-1",
			}})
		case "/v0/management/auth-files/download":
			_, _ = w.Write(currentContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	mutation := authFileOwnershipMutation{
		fileNames: []string{"shared.json"},
		writeMutation: &authFileWriteMutation{
			physicalName: "shared.json",
			identities: []cpaauthfiles.Identity{{
				AuthFileName:      "shared.json",
				RuntimeID:         "runtime-1",
				AuthIndex:         "auth-1",
				Provider:          "codex",
				AccountIDSnapshot: "account-1",
			}},
			contentSHA256: testAuthFileContentSHA256(
				[]byte(`[{"auth_index":"auth-1","note":"old"}]`),
			),
		},
	}

	_, err := New(nil).prepareAuthFileWriteMutation(context.Background(), store.Setup{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	}, nil, mutation)
	if !errors.Is(err, cpaauthfiles.ErrIdentityMismatch) || !strings.Contains(err.Error(), "content changed") {
		t.Fatalf("prepare write mutation error = %v, want content identity mismatch", err)
	}
}

func TestProxyVerifiedAuthFileWritesRecheckContentAfterSameFileMutation(t *testing.T) {
	initialContent := []byte(`[{"auth_index":"auth-1","note":"old"}]`)
	firstContent := []byte(`[{"auth_index":"auth-1","note":"first"}]`)
	secondContent := []byte(`[{"auth_index":"auth-1","note":"second"}]`)
	firstPostStarted := make(chan struct{})
	allowFirstPost := make(chan struct{})
	secondPostStarted := make(chan struct{})
	var firstPostOnce sync.Once
	var secondPostOnce sync.Once
	var stateMu sync.Mutex
	currentContent := append([]byte(nil), initialContent...)
	downloadCalls := 0
	postCalls := 0

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v0/management/auth-files":
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id":         "runtime-1",
				"name":       "shared.json",
				"auth_index": "auth-1",
				"provider":   "codex",
				"account_id": "account-1",
			}})
		case r.Method == http.MethodGet && r.URL.Path == "/v0/management/auth-files/download":
			stateMu.Lock()
			downloadCalls++
			content := append([]byte(nil), currentContent...)
			stateMu.Unlock()
			_, _ = w.Write(content)
		case r.Method == http.MethodPost && r.URL.Path == "/v0/management/auth-files":
			file, _, err := r.FormFile("file")
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			uploaded, err := io.ReadAll(file)
			_ = file.Close()
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			stateMu.Lock()
			postCalls++
			call := postCalls
			stateMu.Unlock()
			if call == 1 {
				firstPostOnce.Do(func() { close(firstPostStarted) })
				<-allowFirstPost
			} else {
				secondPostOnce.Do(func() { close(secondPostStarted) })
			}
			stateMu.Lock()
			currentContent = append(currentContent[:0], uploaded...)
			stateMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.SaveSetup(context.Background(), store.Setup{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  "management-key",
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}
	service := New(managerconfig.New(config.Config{}, st, nil), st)
	writeError := func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	}
	run := func(req *http.Request) <-chan *httptest.ResponseRecorder {
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			recorder := httptest.NewRecorder()
			service.ProxyManagement(recorder, req, writeError)
			done <- recorder
		}()
		return done
	}

	firstDone := run(testVerifiedAuthFileWriteRequest(t, "shared.json", initialContent, firstContent))
	<-firstPostStarted
	secondDone := run(testVerifiedAuthFileWriteRequest(t, "shared.json", initialContent, secondContent))
	concurrentForward := false
	select {
	case <-secondPostStarted:
		concurrentForward = true
	case <-time.After(150 * time.Millisecond):
	}
	close(allowFirstPost)
	firstResponse := <-firstDone
	secondResponse := <-secondDone

	if concurrentForward {
		t.Fatal("second same-file upload reached CPA before the first mutation completed")
	}
	if firstResponse.Code != http.StatusOK {
		t.Fatalf("first response status = %d body=%q", firstResponse.Code, firstResponse.Body.String())
	}
	if secondResponse.Code != http.StatusConflict || !strings.Contains(secondResponse.Body.String(), "content changed") {
		t.Fatalf("second response status = %d body=%q, want content conflict", secondResponse.Code, secondResponse.Body.String())
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	if postCalls != 1 || downloadCalls != 2 {
		t.Fatalf("CPA calls post=%d download=%d, want 1 post and 2 downloads", postCalls, downloadCalls)
	}
}

func TestInspectAuthFileOwnershipMutationRequiresWriteContentSHA256(t *testing.T) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "shared.json")
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := part.Write([]byte(`{"type":"codex"}`)); err != nil {
		t.Fatalf("write form file: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}
	identityJSON, err := json.Marshal([]map[string]any{{
		"name":      "shared.json",
		"runtimeId": "runtime-1",
	}})
	if err != nil {
		t.Fatalf("marshal identities: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, "/v0/management/auth-files", bytes.NewReader(body.Bytes()))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set(authFileWriteIdentitiesHeader, url.QueryEscape(string(identityJSON)))

	_, err = inspectAuthFileOwnershipMutation(req)
	if err == nil || !strings.Contains(err.Error(), "content SHA-256 is required") {
		t.Fatalf("inspect error = %v, want missing content SHA-256", err)
	}
}

func TestPrepareAuthFileWriteMutationRejectsAddedSourceMember(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"id": "runtime-1", "name": "shared.json", "auth_index": "auth-1", "provider": "codex", "account_id": "account-1"},
			{"id": "runtime-2", "name": "shared.json", "auth_index": "auth-2", "provider": "codex", "account_id": "account-2"},
			{"id": "runtime-3", "name": "shared.json", "auth_index": "auth-3", "provider": "codex", "account_id": "account-3"},
		})
	}))
	defer server.Close()

	identityJSON, err := json.Marshal([]map[string]any{
		{"name": "shared.json", "runtimeId": "runtime-1", "authIndex": "auth-1", "provider": "codex", "accountId": "account-1"},
		{"name": "shared.json", "runtimeId": "runtime-2", "authIndex": "auth-2", "provider": "codex", "accountId": "account-2"},
	})
	if err != nil {
		t.Fatalf("marshal identities: %v", err)
	}
	mutation := authFileOwnershipMutation{
		fileNames: []string{"shared.json"},
		writeMutation: &authFileWriteMutation{
			physicalName: "shared.json",
			identities: func() []cpaauthfiles.Identity {
				req, reqErr := http.NewRequest(http.MethodPost, "/", nil)
				if reqErr != nil {
					t.Fatalf("new identity request: %v", reqErr)
				}
				req.Header.Set(authFileWriteIdentitiesHeader, url.QueryEscape(string(identityJSON)))
				identities, readErr := readAuthFileIdentitiesHeader(req, authFileWriteIdentitiesHeader, "write")
				if readErr != nil {
					t.Fatalf("read identities: %v", readErr)
				}
				return identities
			}(),
		},
	}
	_, err = New(nil).prepareAuthFileWriteMutation(context.Background(), store.Setup{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	}, nil, mutation)
	if !errors.Is(err, cpaauthfiles.ErrDeleteMutationScopeAmbiguous) {
		t.Fatalf("prepare write mutation error = %v, want ErrDeleteMutationScopeAmbiguous", err)
	}
}

func TestSuccessfulAuthFileOwnershipMutationKeepsOnlySuccessfulFiles(t *testing.T) {
	response := &http.Response{
		Body: io.NopCloser(strings.NewReader(`{"files":["auth-a.json"],"failed":[{"name":"auth-b.json"}]}`)),
	}
	mutation, err := successfulAuthFileOwnershipMutation(response, authFileOwnershipMutation{
		fileNames: []string{"auth-a.json", "auth-b.json"},
	})
	if err != nil {
		t.Fatalf("resolve successful mutation: %v", err)
	}
	if len(mutation.fileNames) != 1 || mutation.fileNames[0] != "auth-a.json" {
		t.Fatalf("mutation = %#v", mutation)
	}
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read restored response: %v", err)
	}
	if !bytes.Contains(raw, []byte("auth-b.json")) {
		t.Fatalf("restored response = %q", raw)
	}
}

func TestSuccessfulAuthFileOwnershipMutationDerivesClearAllPartialSuccess(t *testing.T) {
	response := &http.Response{
		Body: io.NopCloser(strings.NewReader(`{"deleted":1,"failed":[{"name":"auth-b.json"}]}`)),
	}
	mutation, err := successfulAuthFileOwnershipMutation(response, authFileOwnershipMutation{
		fileNames: []string{"auth-a.json", "auth-b.json"},
		clearAll:  true,
	})
	if err != nil {
		t.Fatalf("resolve clear-all mutation: %v", err)
	}
	if mutation.clearAll || len(mutation.fileNames) != 1 || mutation.fileNames[0] != "auth-a.json" {
		t.Fatalf("mutation = %#v", mutation)
	}
}

func TestSuccessfulAuthFileOwnershipMutationRejectsLogicalFailure(t *testing.T) {
	response := &http.Response{
		Body: io.NopCloser(strings.NewReader(`{"status":"error","deleted":0}`)),
	}
	mutation, err := successfulAuthFileOwnershipMutation(response, authFileOwnershipMutation{
		fileNames: []string{"auth-a.json"},
	})
	if err != nil {
		t.Fatalf("resolve logical failure: %v", err)
	}
	if mutation.clearAll || len(mutation.fileNames) != 0 {
		t.Fatalf("logical failure mutation = %#v, want empty", mutation)
	}
}

func TestSuccessfulAuthFileOwnershipMutationKeepsOwnershipRevokedWithoutSuccessEvidence(t *testing.T) {
	want := authFileOwnershipMutation{fileNames: []string{"auth-a.json"}}
	for _, body := range []string{
		`not-json`,
		`{}`,
		`{"status":"partial"}`,
	} {
		t.Run(body, func(t *testing.T) {
			response := &http.Response{Body: io.NopCloser(strings.NewReader(body))}
			mutation, err := successfulAuthFileOwnershipMutation(response, want)
			if err != nil {
				t.Fatalf("resolve uncertain mutation: %v", err)
			}
			if mutation.clearAll || len(mutation.fileNames) != 1 || mutation.fileNames[0] != "auth-a.json" {
				t.Fatalf("uncertain response %q mutation = %#v, want original mutation", body, mutation)
			}
		})
	}
}

func TestSuccessfulAuthFileOwnershipMutationAcceptsCanonicalStatusResponse(t *testing.T) {
	provider := "codex"
	authIndex := "auth-1"
	accountID := "account-1"
	response := &http.Response{
		Body: io.NopCloser(strings.NewReader(`{"status":"ok","disabled":true}`)),
	}
	want := authFileOwnershipMutation{
		ownershipTargets: []model.CodexInspectionDisableOwnershipTarget{{
			FileName:  "auth-a.json",
			Provider:  &provider,
			AuthIndex: &authIndex,
			AccountID: &accountID,
		}},
	}
	mutation, err := successfulAuthFileOwnershipMutation(response, want)
	if err != nil {
		t.Fatalf("resolve canonical status mutation: %v", err)
	}
	if len(mutation.ownershipTargets) != 1 || mutation.ownershipTargets[0].FileName != "auth-a.json" {
		t.Fatalf("canonical status mutation = %#v, want target retained", mutation)
	}
}

func TestSuccessfulAuthFileOwnershipMutationDoesNotExpandCredentialTargetFromResponseFiles(t *testing.T) {
	provider := "codex"
	authIndex := "auth-1"
	accountID := "account-1"
	response := &http.Response{
		Body: io.NopCloser(strings.NewReader(`{"status":"ok","files":["shared.json"],"disabled":true}`)),
	}
	mutation, err := successfulAuthFileOwnershipMutation(response, authFileOwnershipMutation{
		ownershipTargets: []model.CodexInspectionDisableOwnershipTarget{{
			FileName:  "shared.json",
			Provider:  &provider,
			AuthIndex: &authIndex,
			AccountID: &accountID,
		}},
	})
	if err != nil {
		t.Fatalf("resolve credential status mutation: %v", err)
	}
	if len(mutation.fileNames) != 0 || len(mutation.ownershipTargets) != 1 {
		t.Fatalf("credential status mutation = %#v, want exact target only", mutation)
	}
}

func TestSuccessfulAuthFileOwnershipMutationKeepsOwnershipRevokedForEncodedResponse(t *testing.T) {
	response := &http.Response{
		Header: http.Header{"Content-Encoding": []string{"gzip"}},
		Body:   io.NopCloser(strings.NewReader("compressed")),
	}
	mutation, err := successfulAuthFileOwnershipMutation(response, authFileOwnershipMutation{
		fileNames: []string{"auth-a.json"},
	})
	if err != nil {
		t.Fatalf("resolve encoded response: %v", err)
	}
	if len(mutation.fileNames) != 1 || mutation.fileNames[0] != "auth-a.json" {
		t.Fatalf("encoded response mutation = %#v, want original mutation", mutation)
	}
}

func TestRevokeAndRestoreInspectionOwnership(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.UpsertCodexInspectionDisableOwnership(context.Background(), model.CodexInspectionDisableOwnership{
		FileName:  "auth-a.json",
		AuthIndex: "auth-1",
	}); err != nil {
		t.Fatalf("save ownership: %v", err)
	}
	if err := st.UpsertCodexInspectionDisableOwnership(context.Background(), model.CodexInspectionDisableOwnership{
		FileName:  "auth-b.json",
		AuthIndex: "auth-2",
	}); err != nil {
		t.Fatalf("save second ownership: %v", err)
	}
	if err := st.UpsertCodexInspectionDisableOwnership(context.Background(), model.CodexInspectionDisableOwnership{
		FileName:  "auth-a.json",
		AuthIndex: "auth-3",
	}); err != nil {
		t.Fatalf("save same-file ownership: %v", err)
	}
	if err := st.UpsertCodexInspectionDisableOwnership(context.Background(), model.CodexInspectionDisableOwnership{
		FileName: "auth-a.json",
	}); err != nil {
		t.Fatalf("save legacy wildcard ownership: %v", err)
	}
	service := New(nil, st)
	revoked, err := service.revokeInspectionOwnership(context.Background(), authFileOwnershipMutation{
		fileNames: []string{"auth-a.json"},
	})
	if err != nil {
		t.Fatalf("revoke ownership: %v", err)
	}
	if len(revoked) != 3 || revoked[0].FileName != "auth-a.json" || revoked[1].FileName != "auth-a.json" || revoked[2].FileName != "auth-a.json" {
		t.Fatalf("revoked ownership = %#v", revoked)
	}
	items, err := st.ListCodexInspectionDisableOwnership(context.Background())
	if err != nil {
		t.Fatalf("list ownership: %v", err)
	}
	if len(items) != 1 || items[0].FileName != "auth-b.json" {
		t.Fatalf("ownership = %#v, want auth-b only", items)
	}
	if err := service.restoreInspectionOwnership(context.Background(), revoked); err != nil {
		t.Fatalf("restore ownership: %v", err)
	}
	items, err = st.ListCodexInspectionDisableOwnership(context.Background())
	if err != nil {
		t.Fatalf("list ownership after restore: %v", err)
	}
	if len(items) != 4 {
		t.Fatalf("ownership after restore = %#v, want 4 items", items)
	}
}

func TestStatusMutationRemovesExactAndCompatibleLegacyInspectionOwnership(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	items := []model.CodexInspectionDisableOwnership{
		{FileName: "shared.json", Provider: "codex", AuthIndex: "auth-1", AccountID: "account-1"},
		{FileName: "shared.json", Provider: "codex", AuthIndex: "auth-2", AccountID: "account-2"},
		{FileName: "shared.json"},
		{FileName: "shared.json", Provider: "codex", AuthIndex: "auth-1"},
		{FileName: "shared.json", Provider: "codex", AccountID: "account-1"},
	}
	for _, item := range items {
		if err := st.UpsertCodexInspectionDisableOwnership(context.Background(), item); err != nil {
			t.Fatalf("save ownership %#v: %v", item, err)
		}
	}
	provider := "codex"
	authIndex := "auth-1"
	accountID := "account-1"
	mutation := authFileOwnershipMutation{
		ownershipTargets: []model.CodexInspectionDisableOwnershipTarget{{
			FileName:  "shared.json",
			Provider:  &provider,
			AuthIndex: &authIndex,
			AccountID: &accountID,
		}},
	}
	service := New(nil, st)
	revoked, err := service.revokeInspectionOwnership(context.Background(), mutation)
	if err != nil {
		t.Fatalf("revoke exact ownership: %v", err)
	}
	if len(revoked) != 4 {
		t.Fatalf("revoked ownership = %#v, want exact and compatible legacy wildcards", revoked)
	}
	if err := service.restoreInspectionOwnership(
		context.Background(),
		ownershipItemsNotMutated(revoked, mutation),
	); err != nil {
		t.Fatalf("restore non-target ownership: %v", err)
	}
	remaining, err := st.ListCodexInspectionDisableOwnership(context.Background())
	if err != nil {
		t.Fatalf("list remaining ownership: %v", err)
	}
	if len(remaining) != 1 {
		t.Fatalf("remaining ownership = %#v, want sibling only", remaining)
	}
	for _, item := range remaining {
		if item.AuthIndex == "auth-1" && item.AccountID == "account-1" {
			t.Fatalf("target ownership was restored: %#v", remaining)
		}
		if item.AuthIndex == "" || item.AccountID == "" {
			t.Fatalf("legacy wildcard ownership was restored: %#v", remaining)
		}
	}
}

func TestReadAndRestoreRequestBodyRejectsOversizedBody(t *testing.T) {
	req, err := http.NewRequest(http.MethodPost, "/v0/management/auth-files", strings.NewReader("12345"))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if _, err := readAndRestoreRequestBody(req, 4); !errors.Is(err, errAuthFileMutationBodyTooLarge) {
		t.Fatalf("read oversized body error = %v", err)
	}
}

func TestOwnershipItemsNotMutatedRestoresOnlyFailedFiles(t *testing.T) {
	items := []store.CodexInspectionDisableOwnership{
		{FileName: "auth-a.json", AuthIndex: "auth-1"},
		{FileName: "auth-a.json", AuthIndex: "auth-2"},
		{FileName: "auth-a.json"},
		{FileName: "auth-b.json"},
	}
	remaining := ownershipItemsNotMutated(items, authFileOwnershipMutation{
		fileNames: []string{"auth-a.json"},
	})
	if len(remaining) != 1 || remaining[0].FileName != "auth-b.json" {
		t.Fatalf("remaining ownership = %#v", remaining)
	}
}

func TestOwnershipItemsNotMutatedKeepsSameFileSiblingsForExactTarget(t *testing.T) {
	provider := "codex"
	authIndex := "auth-1"
	accountID := "account-1"
	items := []store.CodexInspectionDisableOwnership{
		{FileName: "shared.json", Provider: "codex", AuthIndex: "auth-1", AccountID: "account-1"},
		{FileName: "shared.json", Provider: "codex", AuthIndex: "auth-2", AccountID: "account-2"},
		{FileName: "shared.json"},
		{FileName: "shared.json", Provider: "codex", AuthIndex: "auth-1"},
		{FileName: "shared.json", Provider: "codex", AccountID: "account-1"},
	}
	remaining := ownershipItemsNotMutated(items, authFileOwnershipMutation{
		ownershipTargets: []model.CodexInspectionDisableOwnershipTarget{{
			FileName:  "shared.json",
			Provider:  &provider,
			AuthIndex: &authIndex,
			AccountID: &accountID,
		}},
	})
	if len(remaining) != 1 || remaining[0].AuthIndex != "auth-2" {
		t.Fatalf("remaining ownership = %#v, want sibling only", remaining)
	}
}

func TestOwnershipItemsNotMutatedKeepsSnapshotFallbackSibling(t *testing.T) {
	provider := "codex"
	authIndex := ""
	accountID := ""
	accountSnapshot := "alice@example.com"
	items := []store.CodexInspectionDisableOwnership{
		{FileName: "shared.json", Provider: "codex", AccountSnapshot: "alice@example.com"},
		{FileName: "shared.json", Provider: "codex", AccountSnapshot: "bob@example.com"},
		{FileName: "shared.json", Provider: "codex"},
	}
	remaining := ownershipItemsNotMutated(items, authFileOwnershipMutation{
		ownershipTargets: []model.CodexInspectionDisableOwnershipTarget{{
			FileName:        "shared.json",
			Provider:        &provider,
			AuthIndex:       &authIndex,
			AccountID:       &accountID,
			AccountSnapshot: &accountSnapshot,
		}},
	})
	if len(remaining) != 1 || remaining[0].AccountSnapshot != "bob@example.com" {
		t.Fatalf("remaining ownership = %#v, want bob only", remaining)
	}
}

func TestOwnershipItemsNotMutatedKeepsDifferentSnapshotWhenTargetHasAccountID(t *testing.T) {
	provider := "codex"
	authIndex := "auth-1"
	accountID := "account-alice"
	accountSnapshot := "alice@example.com"
	items := []store.CodexInspectionDisableOwnership{
		{FileName: "shared.json", Provider: "codex", AuthIndex: "auth-1", AccountSnapshot: "alice@example.com"},
		{FileName: "shared.json", Provider: "codex", AuthIndex: "auth-1", AccountSnapshot: "bob@example.com"},
		{FileName: "shared.json", Provider: "codex", AuthIndex: "auth-1"},
	}
	remaining := ownershipItemsNotMutated(items, authFileOwnershipMutation{
		ownershipTargets: []model.CodexInspectionDisableOwnershipTarget{{
			FileName:        "shared.json",
			Provider:        &provider,
			AuthIndex:       &authIndex,
			AccountID:       &accountID,
			AccountSnapshot: &accountSnapshot,
		}},
	})
	if len(remaining) != 1 || remaining[0].AccountSnapshot != "bob@example.com" {
		t.Fatalf("remaining ownership = %#v, want different snapshot only", remaining)
	}
}

func TestOwnershipItemsNotMutatedTreatsEmptyProviderAsLegacyWildcard(t *testing.T) {
	provider := "xai"
	authIndex := "auth-1"
	accountID := "account-1"
	items := []store.CodexInspectionDisableOwnership{
		{FileName: "shared.json", Provider: "xai", AuthIndex: "auth-1", AccountID: "account-1"},
		{FileName: "shared.json", AuthIndex: "auth-1", AccountID: "account-1"},
		{FileName: "shared.json", Provider: "codex", AuthIndex: "auth-1", AccountID: "account-1"},
	}
	remaining := ownershipItemsNotMutated(items, authFileOwnershipMutation{
		ownershipTargets: []model.CodexInspectionDisableOwnershipTarget{{
			FileName:  "shared.json",
			Provider:  &provider,
			AuthIndex: &authIndex,
			AccountID: &accountID,
		}},
	})
	if len(remaining) != 1 || remaining[0].Provider != "codex" {
		t.Fatalf("remaining ownership = %#v, want incompatible provider only", remaining)
	}
}

func TestIsManagementPath(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{path: "/v0/management", want: true},
		{path: "/v0/management/", want: true},
		{path: "/v0/management/auth-files", want: true},
		{path: "/v0/management/auth-files/status", want: true},
		{path: "/v0/management/api-call", want: true},
		{path: "/v0/management/api-key-usage", want: true},
		{path: "/v0/resource/plugins", want: false},
		{path: "/v0/resource/plugins/codex-invite/invite", want: false},
		{path: "/v0/resource/plugin", want: false},
		{path: "/v0/resource/plugin-store", want: false},
		{path: "/v1/models", want: false},
		{path: "/models", want: false},
		{path: "/auth-files", want: false},
		{path: "/api-call", want: false},
		{path: "/", want: false},
		{path: "", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			if got := isManagementPath(tt.path); got != tt.want {
				t.Fatalf("isManagementPath(%q) = %v, want %v", tt.path, got, tt.want)
			}
		})
	}
}

func TestIsModelListPath(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{path: "/v1/models", want: true},
		{path: "/v1/models/", want: true},
		{path: "/models", want: true},
		{path: "/models/", want: true},
		{path: "/v1/chat/completions", want: false},
		{path: "", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			if got := isModelListPath(tt.path); got != tt.want {
				t.Fatalf("isModelListPath(%q) = %v, want %v", tt.path, got, tt.want)
			}
		})
	}
}

func TestIsCPAPluginManagementPath(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{path: "/v0/management/codex-invite/accounts", want: true},
		{path: "/v0/management/sample-plugin/custom/action", want: true},
		{path: "/v0/management/custom-auth-url/action", want: true},
		{path: "/v0/management/accounts", want: false},
		{path: "/v0/management/ampcode", want: false},
		{path: "/v0/management/ampcode/config", want: false},
		{path: "/v0/management/api-keys", want: false},
		{path: "/v0/management/accounts/", want: false},
		{path: "/v0/management/config", want: false},
		{path: "/v0/management/reload", want: false},
		{path: "/v0/management/plugins/demo/custom", want: false},
		{path: "/v0/management/plugin-store/demo/install", want: false},
		{path: "/v0/management/usage", want: false},
		{path: "/v0/management/oauth-callback", want: false},
		{path: "/v0/management/config.yaml", want: false},
		{path: "/v0/management/oauth-excluded-models", want: false},
		{path: "/v0/management/oauth-model-alias", want: false},
		{path: "/v0/management/oauth-request-scoped-errors", want: false},
		{path: "/v0/management/quota/providers", want: false},
		{path: "/v0/management/vertex/import", want: false},
		{path: "/v0/management/logs", want: false},
		{path: "/v0/management/request-log", want: false},
		{path: "/v0/management/oauth-callback/", want: false},
		{path: "/v0/management/oauth-session", want: false},
		{path: "/v0/management/oauth-session/", want: false},
		{path: "/v0/management/get-auth-status", want: false},
		{path: "/v0/management/codex-auth-url", want: false},
		{path: "/v0/management/kimi-ai-auth-url", want: false},
		{path: "/v0/management/kimi-ai-auth-url/", want: false},
		{path: "/v0/management/acme-cloud-auth-url", want: false},
		{path: "/v0/management/collector/restart", want: false},
		{path: "/v0/management/-auth-url", want: false},
		{path: "/v0/management/.foo-auth-url", want: false},
		{path: "/v0/resource/plugins/codex-invite/invite", want: false},
		{path: "/v0/management", want: false},
		{path: "/v0/management/", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			if got := IsCPAPluginManagementPath(tt.path); got != tt.want {
				t.Fatalf("IsCPAPluginManagementPath(%q) = %v, want %v", tt.path, got, tt.want)
			}
		})
	}
}

func TestIsCPAPluginResourcePath(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{path: "/v0/resource/plugins", want: true},
		{path: "/v0/resource/plugins/", want: true},
		{path: "/v0/resource/plugins/codex-invite/invite", want: true},
		{path: "/v0/resource/plugins/codex-invite/assets/app.js", want: true},
		{path: "/v0/resource/plugin", want: false},
		{path: "/v0/resource/plugin-store", want: false},
		{path: "/plugins/codex-invite/invite", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			if got := IsCPAPluginResourcePath(tt.path); got != tt.want {
				t.Fatalf("IsCPAPluginResourcePath(%q) = %v, want %v", tt.path, got, tt.want)
			}
		})
	}
}

func TestRewriteCodexInviteOrigin(t *testing.T) {
	target, err := url.Parse("http://cpa.local:8317/base")
	if err != nil {
		t.Fatalf("parse target: %v", err)
	}

	header := http.Header{}
	header.Set(codexInviteOriginHeader, "http://manager.local:18317")
	header.Set("Origin", "http://manager.local:18317")

	rewriteCodexInviteOrigin(header, target)

	if got := header.Get(codexInviteOriginHeader); got != "http://cpa.local:8317" {
		t.Fatalf("%s = %q", codexInviteOriginHeader, got)
	}
	if got := header.Get("Origin"); got != "http://manager.local:18317" {
		t.Fatalf("Origin = %q", got)
	}

	emptyHeader := http.Header{}
	rewriteCodexInviteOrigin(emptyHeader, target)
	if got := emptyHeader.Get(codexInviteOriginHeader); got != "" {
		t.Fatalf("empty %s = %q", codexInviteOriginHeader, got)
	}
}

func TestRewritePluginManagementOriginBody(t *testing.T) {
	target, err := url.Parse("http://cpa.local:8317")
	if err != nil {
		t.Fatalf("parse target: %v", err)
	}

	req, err := http.NewRequest(
		http.MethodPost,
		"/v0/management/codex-invite/invite",
		strings.NewReader(`{"management_origin":"http://manager.local:18317","refresh":true}`),
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")

	if err := rewritePluginManagementOriginBody(req, target); err != nil {
		t.Fatalf("rewritePluginManagementOriginBody() error = %v", err)
	}
	raw, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	want := `{"management_origin":"http://cpa.local:8317","refresh":true}`
	if string(raw) != want {
		t.Fatalf("body = %q, want %q", raw, want)
	}
	if req.ContentLength != int64(len(want)) {
		t.Fatalf("content length = %d, want %d", req.ContentLength, len(want))
	}
}

func TestRewritePluginManagementOriginBodyLeavesOtherBodies(t *testing.T) {
	target, err := url.Parse("http://cpa.local:8317")
	if err != nil {
		t.Fatalf("parse target: %v", err)
	}

	req, err := http.NewRequest(http.MethodPost, "/v0/resource/plugins/demo", strings.NewReader(`{"refresh":true}`))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")

	if err := rewritePluginManagementOriginBody(req, target); err != nil {
		t.Fatalf("rewritePluginManagementOriginBody() error = %v", err)
	}
	raw, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if string(raw) != `{"refresh":true}` {
		t.Fatalf("body = %q", raw)
	}
}

func TestRewritePluginManagementOriginBodyRejectsOversizedBody(t *testing.T) {
	target, err := url.Parse("http://cpa.local:8317")
	if err != nil {
		t.Fatalf("parse target: %v", err)
	}

	oversized := bytes.Repeat([]byte("a"), int(maxPluginManagementOriginBodyBytes)+1)
	req, err := http.NewRequest(
		http.MethodPost,
		"/v0/management/codex-invite/invite",
		bytes.NewReader(oversized),
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")

	err = rewritePluginManagementOriginBody(req, target)
	if !errors.Is(err, errPluginManagementBodyTooLarge) {
		t.Fatalf("rewritePluginManagementOriginBody() error = %v, want %v", err, errPluginManagementBodyTooLarge)
	}
}

func TestProxyStripsIncomingCookiesBeforeForwardingToUpstreamCPA(t *testing.T) {
	var capturedManagementCookie string
	var capturedModelsCookie string
	var capturedAuthorization string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v0/management/usage":
			capturedManagementCookie = r.Header.Get("Cookie")
			capturedAuthorization = r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/v1/models":
			capturedModelsCookie = r.Header.Get("Cookie")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	st, err := store.Open(filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	setup := store.Setup{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  "cpa-secret-key",
	}
	if err := st.SaveSetup(context.Background(), setup); err != nil {
		t.Fatalf("save setup: %v", err)
	}
	svc := New(managerconfig.New(config.Config{}, st, nil), st)

	mgmtReq := httptest.NewRequest(http.MethodGet, "/v0/management/usage", nil)
	mgmtReq.Header.Set("Cookie", "CF_Authorization=edge-jwt; other=1")
	mgmtW := httptest.NewRecorder()
	svc.ProxyManagement(mgmtW, mgmtReq, func(w http.ResponseWriter, status int, err error) {
		t.Fatalf("proxy error %d: %v", status, err)
	})
	if mgmtW.Code != http.StatusOK {
		t.Fatalf("management status = %d, want 200", mgmtW.Code)
	}
	if capturedManagementCookie != "" {
		t.Fatalf("upstream received Cookie header %q, want stripped", capturedManagementCookie)
	}
	if capturedAuthorization != "Bearer cpa-secret-key" {
		t.Fatalf("upstream Authorization = %q, want Bearer cpa-secret-key", capturedAuthorization)
	}

	modelReq := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	modelReq.Header.Set("Cookie", "CF_Authorization=edge-jwt")
	modelW := httptest.NewRecorder()
	svc.ProxyModelList(modelW, modelReq, func(w http.ResponseWriter, status int, err error) {
		t.Fatalf("model proxy error %d: %v", status, err)
	}, func(w http.ResponseWriter) {
		t.Fatal("unexpected methodNotAllowed")
	})
	if modelW.Code != http.StatusOK {
		t.Fatalf("model list status = %d, want 200", modelW.Code)
	}
	if capturedModelsCookie != "" {
		t.Fatalf("upstream /v1/models received Cookie header %q, want stripped", capturedModelsCookie)
	}
}

func TestProxyV8PluginRouteGuardsAndForwarding(t *testing.T) {
	type observedReq struct {
		method       string
		path         string
		auth         string
		inviteOrigin string
	}
	var observed atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		observed.Store(observedReq{
			method:       r.Method,
			path:         r.URL.Path,
			auth:         r.Header.Get("Authorization"),
			inviteOrigin: r.Header.Get(codexInviteOriginHeader),
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	st, err := store.Open(filepath.Join(t.TempDir(), "v8-plugin-route.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	if err := st.SaveSetup(context.Background(), store.Setup{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  "cpa-secret-key",
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}
	svc := New(managerconfig.New(config.Config{}, st, nil), st)
	writeErr := func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	}
	methodNotAllowed := func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusMethodNotAllowed)
	}

	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead} {
		req := httptest.NewRequest(method, "/v8/management/plugin-routes/workbuddy/v1/status", nil)
		req.Header.Set(codexInviteOriginHeader, "https://caller.example")
		rec := httptest.NewRecorder()
		svc.ProxyV8PluginRoute(rec, req, writeErr, methodNotAllowed)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200 (body=%q)", method, rec.Code, rec.Body.String())
		}
		got, _ := observed.Load().(observedReq)
		if got.method != method || got.path != "/v8/management/plugin-routes/workbuddy/v1/status" || got.auth != "Bearer cpa-secret-key" || got.inviteOrigin != upstream.URL {
			t.Fatalf("%s forwarded = %#v", method, got)
		}
	}

	for _, tc := range []struct {
		name       string
		method     string
		target     string
		wantStatus int
	}{
		{"disallowed method TRACE", http.MethodTrace, "/v8/management/plugin-routes/workbuddy/status", http.StatusMethodNotAllowed},
		{"missing subpath", http.MethodGet, "/v8/management/plugin-routes/workbuddy", http.StatusNotFound},
		{"trailing slash", http.MethodGet, "/v8/management/plugin-routes/workbuddy/status/", http.StatusNotFound},
		{"encoded segment", http.MethodGet, "/v8/management/plugin-routes/%77orkbuddy/status", http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.target, nil)
			rec := httptest.NewRecorder()
			svc.ProxyV8PluginRoute(rec, req, writeErr, methodNotAllowed)
			if rec.Code != tc.wantStatus {
				t.Fatalf("%s status = %d, want %d", tc.name, rec.Code, tc.wantStatus)
			}
		})
	}
}

func TestPluginManagementRouteCacheLifecycleAndFallback(t *testing.T) {
	var listCalls atomic.Int32
	var routeMode atomic.Value
	routeMode.Store("v8_initial")

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v8/management/plugins":
			listCalls.Add(1)
			switch routeMode.Load().(string) {
			case "v8_initial":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"plugins_enabled":true,"plugins":[{"id":"demo","registered":true,"effective_enabled":true,"management_routes":[{"method":"GET","path":"/v0/management/demo/alpha"}]}]}`))
			case "v8_updated":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"plugins_enabled":true,"plugins":[{"id":"demo","registered":true,"effective_enabled":true,"management_routes":[{"method":"GET","path":"/v0/management/demo/alpha"},{"method":"GET","path":"/v0/management/demo/beta"}]}]}`))
			case "legacy_404":
				w.WriteHeader(http.StatusNotFound)
			case "error_500":
				w.WriteHeader(http.StatusInternalServerError)
			}
		case "/v0/management/plugins/demo/enabled":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer upstream.Close()

	st, err := store.Open(filepath.Join(t.TempDir(), "plugin-route-cache.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	if err := st.SaveSetup(context.Background(), store.Setup{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  "cpa-secret-key",
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}
	svc := New(managerconfig.New(config.Config{}, st, nil), st)
	now := time.Unix(1_700_000_000, 0)
	svc.pluginRoutes.now = func() time.Time { return now }
	writeErr := func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	}

	// 1. Concurrent cold requests coalesce via singleflight into 1 /v8/management/plugins call.
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			svc.ProxyPluginManagement(rec, httptest.NewRequest(http.MethodGet, "/v0/management/demo/alpha", nil), writeErr)
			if rec.Code != http.StatusOK {
				t.Errorf("concurrent alpha status = %d, want 200", rec.Code)
			}
		}()
	}
	wg.Wait()
	if got := listCalls.Load(); got != 1 {
		t.Fatalf("concurrent cold listCalls = %d, want 1", got)
	}

	// 2. Second hit within TTL uses cache without calling /v8/management/plugins.
	rec2 := httptest.NewRecorder()
	svc.ProxyPluginManagement(rec2, httptest.NewRequest(http.MethodGet, "/v0/management/demo/alpha", nil), writeErr)
	if rec2.Code != http.StatusOK || listCalls.Load() != 1 {
		t.Fatalf("cached hit = (code=%d, listCalls=%d), want (200, 1)", rec2.Code, listCalls.Load())
	}

	// 3. Miss refreshes once; unregistered route still fails closed with 404 without hammering on repeat.
	unregRec := httptest.NewRecorder()
	svc.ProxyPluginManagement(unregRec, httptest.NewRequest(http.MethodGet, "/v0/management/demo/missing", nil), writeErr)
	if unregRec.Code != http.StatusNotFound || listCalls.Load() != 2 {
		t.Fatalf("first miss = (code=%d, listCalls=%d), want (404, 2)", unregRec.Code, listCalls.Load())
	}
	unregRepeat := httptest.NewRecorder()
	svc.ProxyPluginManagement(unregRepeat, httptest.NewRequest(http.MethodGet, "/v0/management/demo/missing", nil), writeErr)
	if unregRepeat.Code != http.StatusNotFound || listCalls.Load() != 2 {
		t.Fatalf("second miss = (code=%d, listCalls=%d), want (404, 2)", unregRepeat.Code, listCalls.Load())
	}

	// 4. Mutation to /v0/management/plugins/* invalidates cache immediately so newly enabled /beta succeeds.
	routeMode.Store("v8_updated")
	toggleRec := httptest.NewRecorder()
	svc.ProxyManagement(toggleRec, httptest.NewRequest(http.MethodPatch, "/v0/management/plugins/demo/enabled", nil), writeErr)
	if toggleRec.Code != http.StatusNoContent {
		t.Fatalf("toggle status = %d, want 204", toggleRec.Code)
	}
	betaRec := httptest.NewRecorder()
	svc.ProxyPluginManagement(betaRec, httptest.NewRequest(http.MethodGet, "/v0/management/demo/beta", nil), writeErr)
	if betaRec.Code != http.StatusOK || listCalls.Load() != 3 {
		t.Fatalf("post-mutation beta = (code=%d, listCalls=%d), want (200, 3)", betaRec.Code, listCalls.Load())
	}

	// 5. After TTL expiry, upstream 404 falls back to < v8.1.29 legacy admission; 500 fails closed with 502.
	now = now.Add(pluginManagementRoutesCacheTTL + time.Second)
	routeMode.Store("legacy_404")
	legacyRec := httptest.NewRecorder()
	svc.ProxyPluginManagement(legacyRec, httptest.NewRequest(http.MethodGet, "/v0/management/demo/any-legacy", nil), writeErr)
	if legacyRec.Code != http.StatusOK || listCalls.Load() != 4 {
		t.Fatalf("legacy 404 fallback = (code=%d, listCalls=%d), want (200, 4)", legacyRec.Code, listCalls.Load())
	}

	svc.InvalidatePluginManagementRoutesCache()
	routeMode.Store("error_500")
	errRec := httptest.NewRecorder()
	svc.ProxyPluginManagement(errRec, httptest.NewRequest(http.MethodGet, "/v0/management/demo/alpha", nil), writeErr)
	if errRec.Code != http.StatusBadGateway {
		t.Fatalf("upstream 500 discovery = %d, want 502", errRec.Code)
	}
}

func TestIsCPAV8PluginRoutePath(t *testing.T) {
	for _, tc := range []struct {
		path string
		want bool
	}{
		{path: "/v8/management/plugin-routes/workbuddy/status", want: true},
		{path: "/v8/management/plugin-routes/workbuddy/v1/items/123", want: true},
		{path: "/v8/management/plugin-routes/workbuddy/:id", want: false},
		{path: "/v8/management/plugin-routes/workbuddy/v1/:param/status", want: false},
		{path: "/v8/management/plugin-routes/workbuddy/*", want: false},
		{path: "/v8/management/plugin-routes/workbuddy/v1/*/status", want: false},
		{path: "/v8/management/plugin-routes/workbuddy/status/", want: false},
		{path: "/v8/management/plugin-routes/workbuddy", want: false},
	} {
		if got := IsCPAV8PluginRoutePath(tc.path); got != tc.want {
			t.Fatalf("IsCPAV8PluginRoutePath(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestPluginManagementRouteDiscoveryForbiddenReturns403(t *testing.T) {
	var mode atomic.Value
	mode.Store("forbidden")

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v8/management/plugins" {
			w.WriteHeader(http.StatusOK)
			return
		}
		switch mode.Load().(string) {
		case "forbidden":
			w.WriteHeader(http.StatusForbidden)
		case "alpha_only":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"plugins_enabled":true,"plugins":[{"id":"demo","registered":true,"effective_enabled":true,"management_routes":[{"method":"GET","path":"/v0/management/demo/alpha"}]}]}`))
		}
	}))
	defer upstream.Close()

	st, err := store.Open(filepath.Join(t.TempDir(), "plugin-route-403.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	if err := st.SaveSetup(context.Background(), store.Setup{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  "cpa-secret-key",
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}
	svc := New(managerconfig.New(config.Config{}, st, nil), st)
	writeErr := func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	}

	// 1. Initial discovery 403 surfaces 403 (not 401).
	rec := httptest.NewRecorder()
	svc.ProxyPluginManagement(rec, httptest.NewRequest(http.MethodGet, "/v0/management/demo/alpha", nil), writeErr)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("initial 403 discovery status = %d, want 403", rec.Code)
	}

	// 2. Miss-refresh 403 surfaces 403 (not 401).
	mode.Store("alpha_only")
	okRec := httptest.NewRecorder()
	svc.ProxyPluginManagement(okRec, httptest.NewRequest(http.MethodGet, "/v0/management/demo/alpha", nil), writeErr)
	if okRec.Code != http.StatusOK {
		t.Fatalf("seed discovery status = %d, want 200", okRec.Code)
	}
	mode.Store("forbidden")
	refreshRec := httptest.NewRecorder()
	svc.ProxyPluginManagement(refreshRec, httptest.NewRequest(http.MethodGet, "/v0/management/demo/missing", nil), writeErr)
	if refreshRec.Code != http.StatusForbidden {
		t.Fatalf("miss-refresh 403 discovery status = %d, want 403", refreshRec.Code)
	}
}

func TestPluginManagementRouteReloadInvalidatesCache(t *testing.T) {
	var listCalls atomic.Int32
	var routeMode atomic.Value
	routeMode.Store("initial")

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v8/management/plugins":
			listCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if routeMode.Load().(string) == "updated" {
				_, _ = w.Write([]byte(`{"plugins_enabled":true,"plugins":[{"id":"demo","registered":true,"effective_enabled":true,"management_routes":[{"method":"GET","path":"/v0/management/demo/alpha"},{"method":"GET","path":"/v0/management/demo/beta"}]}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"plugins_enabled":true,"plugins":[{"id":"demo","registered":true,"effective_enabled":true,"management_routes":[{"method":"GET","path":"/v0/management/demo/alpha"}]}]}`))
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer upstream.Close()

	st, err := store.Open(filepath.Join(t.TempDir(), "plugin-route-reload.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	if err := st.SaveSetup(context.Background(), store.Setup{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  "cpa-secret-key",
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}
	svc := New(managerconfig.New(config.Config{}, st, nil), st)
	writeErr := func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	}

	alphaRec := httptest.NewRecorder()
	svc.ProxyPluginManagement(alphaRec, httptest.NewRequest(http.MethodGet, "/v0/management/demo/alpha", nil), writeErr)
	if alphaRec.Code != http.StatusOK || listCalls.Load() != 1 {
		t.Fatalf("seed alpha = (%d, %d), want (200, 1)", alphaRec.Code, listCalls.Load())
	}

	routeMode.Store("updated")
	getReload := httptest.NewRecorder()
	svc.ProxyManagement(getReload, httptest.NewRequest(http.MethodGet, "/v0/management/reload", nil), writeErr)
	if getReload.Code != http.StatusOK {
		t.Fatalf("GET /v0/management/reload = %d, want 200", getReload.Code)
	}
	alphaCached := httptest.NewRecorder()
	svc.ProxyPluginManagement(alphaCached, httptest.NewRequest(http.MethodGet, "/v0/management/demo/alpha", nil), writeErr)
	if alphaCached.Code != http.StatusOK || listCalls.Load() != 1 {
		t.Fatalf("GET reload unexpectedly invalidated cache: calls=%d", listCalls.Load())
	}

	postReload := httptest.NewRecorder()
	svc.ProxyManagement(postReload, httptest.NewRequest(http.MethodPost, "/v0/management/reload", nil), writeErr)
	if postReload.Code != http.StatusOK {
		t.Fatalf("POST /v0/management/reload = %d, want 200", postReload.Code)
	}

	betaRec := httptest.NewRecorder()
	svc.ProxyPluginManagement(betaRec, httptest.NewRequest(http.MethodGet, "/v0/management/demo/beta", nil), writeErr)
	if betaRec.Code != http.StatusOK || listCalls.Load() != 2 {
		t.Fatalf("post-reload beta = (%d, calls=%d), want (200, 2)", betaRec.Code, listCalls.Load())
	}
}

func TestPluginRouteCacheSingleflightConcurrency(t *testing.T) {
	t.Run("leader_cancellation_does_not_fail_waiter_and_preserves_context_values", func(t *testing.T) {
		type ctxKey struct{}
		fetchStarted := make(chan struct{})
		releaseFetch := make(chan struct{})
		waiterJoined := make(chan struct{}, 4)

		var fetchCtxErr atomic.Value
		var sawCtxValue atomic.Bool
		var sawGate atomic.Bool

		cache := &pluginRouteCache{
			onJoinInflight: func() {
				waiterJoined <- struct{}{}
			},
			fetch: func(ctx context.Context, _, _ string) (cpa.PluginManagementRoutesObservation, error) {
				close(fetchStarted)
				<-releaseFetch
				if ctx.Err() != nil {
					fetchCtxErr.Store(ctx.Err().Error())
				} else {
					fetchCtxErr.Store("")
				}
				sawCtxValue.Store(ctx.Value(ctxKey{}) == "preserved")
				sawGate.Store(cpa.HasExternalSavedCredentialGate(ctx))
				return cpa.PluginManagementRoutesObservation{
					Outcome:        cpa.PluginManagementRoutesSupported,
					PluginsEnabled: true,
					Routes: []cpa.PluginManagementRoute{
						{Method: http.MethodGet, Path: "/v0/management/demo/alpha"},
					},
				}, nil
			},
		}

		leaderCtx, cancelLeader := context.WithCancel(context.WithValue(context.Background(), ctxKey{}, "preserved"))
		leaderCtx = cpa.WithExternalSavedCredentialGate(leaderCtx, func(ctx context.Context, fn func(context.Context, cpa.ExternalSavedCredentialTarget) error) error {
			return fn(ctx, cpa.ExternalSavedCredentialTarget{})
		})

		var wg sync.WaitGroup
		var leaderErr error
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, leaderErr = cache.load(leaderCtx, "http://cpa.local", "saved-key", false, false)
		}()
		<-fetchStarted

		var waiterEntry pluginRouteCacheEntry
		var waiterErr error
		wg.Add(1)
		go func() {
			defer wg.Done()
			waiterEntry, waiterErr = cache.load(context.Background(), "http://cpa.local", "saved-key", false, false)
		}()
		<-waiterJoined

		canceledWaiterCtx, cancelWaiter := context.WithCancel(context.Background())
		canceledWaiterDone := make(chan error, 1)
		go func() {
			_, err := cache.load(canceledWaiterCtx, "http://cpa.local", "saved-key", false, false)
			canceledWaiterDone <- err
		}()
		<-waiterJoined
		cancelWaiter()
		if err := <-canceledWaiterDone; !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled waiter err = %v, want context.Canceled", err)
		}

		// Cancel leader after waiters joined; shared fetch must stay alive for Waiter 1.
		cancelLeader()
		close(releaseFetch)
		wg.Wait()

		if got := fetchCtxErr.Load(); got != "" {
			t.Fatalf("fetchCtx.Err() after leader cancel = %q, want empty", got)
		}
		if !sawCtxValue.Load() || !sawGate.Load() {
			t.Fatalf("detached fetchCtx lost values: custom=%v gate=%v", sawCtxValue.Load(), sawGate.Load())
		}
		if leaderErr != nil {
			t.Fatalf("leader load err = %v", leaderErr)
		}
		if waiterErr != nil {
			t.Fatalf("coalesced waiter failed after leader cancellation: %v", waiterErr)
		}
		if _, ok := waiterEntry.routes[http.MethodGet+"\x00/v0/management/demo/alpha"]; !ok {
			t.Fatalf("waiter missing route: %+v", waiterEntry.routes)
		}
	})

	t.Run("post_invalidation_starts_fresh_fetch_and_ignores_stale_flight", func(t *testing.T) {
		firstStarted := make(chan struct{})
		releaseFirst := make(chan struct{})
		secondStarted := make(chan struct{})
		releaseSecond := make(chan struct{})
		waiterJoined := make(chan struct{}, 2)
		var fetchCalls atomic.Int32

		cache := &pluginRouteCache{
			onJoinInflight: func() {
				waiterJoined <- struct{}{}
			},
			fetch: func(ctx context.Context, _, _ string) (cpa.PluginManagementRoutesObservation, error) {
				n := fetchCalls.Add(1)
				if n == 1 {
					close(firstStarted)
					<-releaseFirst
					return cpa.PluginManagementRoutesObservation{
						Outcome:        cpa.PluginManagementRoutesSupported,
						PluginsEnabled: true,
						Routes:         []cpa.PluginManagementRoute{{Method: http.MethodGet, Path: "/v0/management/demo/old"}},
					}, nil
				}
				close(secondStarted)
				<-releaseSecond
				return cpa.PluginManagementRoutesObservation{
					Outcome:        cpa.PluginManagementRoutesSupported,
					PluginsEnabled: true,
					Routes:         []cpa.PluginManagementRoute{{Method: http.MethodGet, Path: "/v0/management/demo/new"}},
				}, nil
			},
		}

		var wg sync.WaitGroup
		var firstEntry pluginRouteCacheEntry
		var firstErr error
		wg.Add(1)
		go func() {
			defer wg.Done()
			firstEntry, firstErr = cache.load(context.Background(), "http://cpa.local", "saved-key", false, false)
		}()
		<-firstStarted

		// Invalidate while Flight 1 is in flight.
		cache.invalidate()

		var secondEntry, secondWaiterEntry pluginRouteCacheEntry
		var secondErr, secondWaiterErr error
		wg.Add(1)
		go func() {
			defer wg.Done()
			secondEntry, secondErr = cache.load(context.Background(), "http://cpa.local", "saved-key", false, false)
		}()
		<-secondStarted

		// A third concurrent caller joins Flight 2 (not stale Flight 1).
		wg.Add(1)
		go func() {
			defer wg.Done()
			secondWaiterEntry, secondWaiterErr = cache.load(context.Background(), "http://cpa.local", "saved-key", false, false)
		}()
		<-waiterJoined

		// Finish stale Flight 1 while Flight 2 is active: it must neither delete Flight 2's
		// inflight entry nor poison the cache with old routes.
		close(releaseFirst)
		// Finish Flight 2 after Flight 1, then verify cache contains only new routes.
		close(releaseSecond)
		wg.Wait()

		if fetchCalls.Load() != 2 {
			t.Fatalf("fetchCalls = %d, want 2", fetchCalls.Load())
		}
		if firstErr != nil || secondErr != nil || secondWaiterErr != nil {
			t.Fatalf("errors: first=%v second=%v waiter=%v", firstErr, secondErr, secondWaiterErr)
		}
		if _, ok := firstEntry.routes[http.MethodGet+"\x00/v0/management/demo/old"]; !ok {
			t.Fatalf("first flight missing old route: %+v", firstEntry.routes)
		}
		for _, entry := range []pluginRouteCacheEntry{secondEntry, secondWaiterEntry} {
			if _, ok := entry.routes[http.MethodGet+"\x00/v0/management/demo/new"]; !ok {
				t.Fatalf("post-invalidation caller did not get new route: %+v", entry.routes)
			}
			if _, stale := entry.routes[http.MethodGet+"\x00/v0/management/demo/old"]; stale {
				t.Fatalf("post-invalidation caller received stale old route: %+v", entry.routes)
			}
		}

		cachedEntry, err := cache.load(context.Background(), "http://cpa.local", "saved-key", false, false)
		if err != nil || fetchCalls.Load() != 2 {
			t.Fatalf("cached load err=%v fetchCalls=%d, want nil and 2", err, fetchCalls.Load())
		}
		if _, ok := cachedEntry.routes[http.MethodGet+"\x00/v0/management/demo/new"]; !ok {
			t.Fatalf("cached entry lost new route: %+v", cachedEntry.routes)
		}
	})

	t.Run("coalesced_waiter_notes_saved_key_on_401_and_403", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			statusCode int
		}{
			{name: "401_unauthorized", statusCode: http.StatusUnauthorized},
			{name: "403_forbidden", statusCode: http.StatusForbidden},
		} {
			t.Run(tc.name, func(t *testing.T) {
				started := make(chan struct{})
				release := make(chan struct{})
				waiterJoined := make(chan struct{}, 2)

				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/v8/management/plugins" {
						close(started)
						<-release
					}
					w.WriteHeader(tc.statusCode)
				}))
				defer upstream.Close()

				st, err := store.Open(filepath.Join(t.TempDir(), "waiter-mark.sqlite"))
				if err != nil {
					t.Fatalf("open store: %v", err)
				}
				defer st.Close()
				if err := st.SaveSetup(context.Background(), store.Setup{
					CPAUpstreamURL: upstream.URL,
					ManagementKey:  "cpa-secret-key",
				}); err != nil {
					t.Fatalf("save setup: %v", err)
				}
				svc := New(managerconfig.New(config.Config{}, st, nil), st)
				svc.pluginRoutes.onJoinInflight = func() {
					waiterJoined <- struct{}{}
				}
				writeErr := func(w http.ResponseWriter, status int, err error) {
					http.Error(w, err.Error(), status)
				}

				leaderCtx, leaderMark := WithSavedKeyMark(context.Background())
				waiterCtx, waiterMark := WithSavedKeyMark(context.Background())
				leaderRec := httptest.NewRecorder()
				waiterRec := httptest.NewRecorder()

				var wg sync.WaitGroup
				wg.Add(1)
				go func() {
					defer wg.Done()
					req := httptest.NewRequest(http.MethodGet, "/v0/management/demo/alpha", nil).WithContext(leaderCtx)
					svc.ProxyPluginManagement(leaderRec, req, writeErr)
				}()
				<-started

				wg.Add(1)
				go func() {
					defer wg.Done()
					req := httptest.NewRequest(http.MethodGet, "/v0/management/demo/alpha", nil).WithContext(waiterCtx)
					svc.ProxyPluginManagement(waiterRec, req, writeErr)
				}()
				<-waiterJoined

				close(release)
				wg.Wait()

				if leaderRec.Code != tc.statusCode || waiterRec.Code != tc.statusCode {
					t.Fatalf("statuses = (%d, %d), want %d", leaderRec.Code, waiterRec.Code, tc.statusCode)
				}
				if !leaderMark.Attached() || !waiterMark.Attached() {
					t.Fatalf("saved-key marks = (leader=%v, waiter=%v), want (true, true)", leaderMark.Attached(), waiterMark.Attached())
				}
			})
		}
	})
}

func TestManualClaudeDisableRevokesOnlyTargetCooldownEvenIfForwardingFails(t *testing.T) {
	for _, upstreamStatus := range []int{http.StatusOK, http.StatusBadGateway} {
		t.Run(http.StatusText(upstreamStatus), func(t *testing.T) {
			ctx := context.Background()
			st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			for _, row := range []model.QuotaCooldownUpsert{
				{AuthFileName: "shared.json", AuthIndex: "claude-1", Provider: "claude", Owner: model.QuotaCooldownOwnerClaudeUsage429},
				{AuthFileName: "shared.json", AuthIndex: "claude-2", Provider: "claude", Owner: model.QuotaCooldownOwnerClaudeUsage429},
				{AuthFileName: "shared.json", AuthIndex: "codex-1", Provider: "codex", Owner: model.QuotaCooldownOwnerUsage429},
				{AuthFileName: "shared.json", AuthIndex: "xai-1", Provider: "xai", Owner: model.QuotaCooldownOwnerXAIFreeUsage},
			} {
				row.RecoverAtMS = time.Now().Add(time.Hour).UnixMilli()
				if _, err := st.UpsertQuotaCooldown(ctx, row); err != nil {
					t.Fatal(err)
				}
			}
			var patchCalls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials":
					_, _ = io.WriteString(w, `{"files":[{"id":"runtime-1","name":"shared.json","auth_index":"claude-1","provider":"claude","disabled":true},{"id":"runtime-2","name":"shared.json","auth_index":"claude-2","provider":"claude","disabled":true}]}`)
				case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/credentials/status":
					patchCalls.Add(1)
					active, err := st.QuotaCooldowns.ListActive(ctx)
					if err != nil || len(active) != 3 {
						t.Errorf("ownership was not revoked before forwarding: %+v / %v", active, err)
					}
					for _, row := range active {
						if row.AuthIndex == "claude-1" {
							t.Error("manual disable left Claude recovery authorized")
						}
					}
					w.WriteHeader(upstreamStatus)
					_, _ = io.WriteString(w, `{"status":"ok"}`)
				default:
					http.NotFound(w, r)
				}
			}))
			defer upstream.Close()
			if err := st.SaveSetup(ctx, store.Setup{CPAUpstreamURL: upstream.URL, ManagementKey: "test-key"}); err != nil {
				t.Fatal(err)
			}
			svc := New(managerconfig.New(config.Config{}, st, nil), st)
			req := httptest.NewRequest(http.MethodPatch, "/v8/management/credentials/status", strings.NewReader(`{"name":"runtime-1","auth_index":"claude-1","disabled":true}`))
			res := httptest.NewRecorder()
			svc.ProxyManagement(res, req, func(w http.ResponseWriter, status int, err error) { http.Error(w, err.Error(), status) })
			if res.Code != upstreamStatus || patchCalls.Load() != 1 {
				t.Fatalf("proxy response=%d %s patchCalls=%d", res.Code, res.Body, patchCalls.Load())
			}
			active, err := st.QuotaCooldowns.ListActive(ctx)
			if err != nil || len(active) != 3 {
				t.Fatalf("ownership changed after response: %+v / %v", active, err)
			}
		})
	}
}

func TestManualClaudeFieldsDisableAndUploadRevokeCooldownOwnership(t *testing.T) {
	t.Run("v8_fields_disable_revokes_only_target_claude_cooldown", func(t *testing.T) {
		ctx := context.Background()
		st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		for _, row := range []model.QuotaCooldownUpsert{
			{AuthFileName: "shared.json", AuthIndex: "claude-1", Provider: "claude", Owner: model.QuotaCooldownOwnerClaudeUsage429},
			{AuthFileName: "shared.json", AuthIndex: "claude-2", Provider: "claude", Owner: model.QuotaCooldownOwnerClaudeUsage429},
			{AuthFileName: "shared.json", AuthIndex: "codex-1", Provider: "codex", Owner: model.QuotaCooldownOwnerUsage429},
		} {
			row.RecoverAtMS = time.Now().Add(time.Hour).UnixMilli()
			if _, err := st.UpsertQuotaCooldown(ctx, row); err != nil {
				t.Fatal(err)
			}
		}
		var patchCalls atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials":
				_, _ = io.WriteString(w, `{"files":[{"id":"runtime-1","name":"shared.json","auth_index":"claude-1","provider":"claude","disabled":true},{"id":"runtime-2","name":"shared.json","auth_index":"claude-2","provider":"claude","disabled":true}]}`)
			case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/credentials/fields":
				patchCalls.Add(1)
				active, err := st.QuotaCooldowns.ListActive(ctx)
				if err != nil || len(active) != 2 {
					t.Errorf("fields disable did not revoke target before forwarding: %+v / %v", active, err)
				}
				for _, row := range active {
					if row.AuthIndex == "claude-1" {
						t.Error("fields disable left claude-1 cooldown active")
					}
				}
				_, _ = io.WriteString(w, `{"status":"ok"}`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer upstream.Close()
		if err := st.SaveSetup(ctx, store.Setup{CPAUpstreamURL: upstream.URL, ManagementKey: "test-key"}); err != nil {
			t.Fatal(err)
		}
		svc := New(managerconfig.New(config.Config{}, st, nil), st)
		req := httptest.NewRequest(http.MethodPatch, "/v8/management/credentials/fields", strings.NewReader(`{"name":"runtime-1","auth_index":"claude-1","disabled":true}`))
		res := httptest.NewRecorder()
		svc.ProxyManagement(res, req, func(w http.ResponseWriter, status int, err error) { http.Error(w, err.Error(), status) })
		if res.Code != http.StatusOK || patchCalls.Load() != 1 {
			t.Fatalf("fields disable response=%d %s calls=%d", res.Code, res.Body, patchCalls.Load())
		}
		active, err := st.QuotaCooldowns.ListActive(ctx)
		if err != nil || len(active) != 2 {
			t.Fatalf("expected sibling claude-2 and codex-1 to remain active: %+v / %v", active, err)
		}
	})

	t.Run("upload_replacement_with_disabled_true_revokes_claude_cooldown", func(t *testing.T) {
		ctx := context.Background()
		st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		for _, row := range []model.QuotaCooldownUpsert{
			{AuthFileName: "claude.json", AuthIndex: "claude-1", Provider: "claude", Owner: model.QuotaCooldownOwnerClaudeUsage429},
			{AuthFileName: "other.json", AuthIndex: "claude-2", Provider: "claude", Owner: model.QuotaCooldownOwnerClaudeUsage429},
		} {
			row.RecoverAtMS = time.Now().Add(time.Hour).UnixMilli()
			if _, err := st.UpsertQuotaCooldown(ctx, row); err != nil {
				t.Fatal(err)
			}
		}
		currentContent := []byte(`{"type":"claude","email":"team@example.test","disabled":false}`)
		nextContent := []byte(`{"type":"claude","email":"team@example.test","disabled":true}`)
		var uploadCalls atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials":
				_, _ = io.WriteString(w, `{"files":[{"id":"runtime-1","name":"claude.json","auth_index":"claude-1","provider":"claude","email":"team@example.test","disabled":true}]}`)
			case r.Method == http.MethodGet && (r.URL.Path == "/v8/management/credentials/download" || r.URL.Path == "/v0/management/auth-files/download"):
				_, _ = w.Write(currentContent)
			case r.Method == http.MethodPost && r.URL.Path == "/v0/management/auth-files":
				uploadCalls.Add(1)
				active, err := st.QuotaCooldowns.ListActive(ctx)
				if err != nil || len(active) != 1 || active[0].AuthFileName != "other.json" {
					t.Errorf("upload replacement did not revoke claude.json cooldown before forwarding: %+v / %v", active, err)
				}
				_, _ = io.WriteString(w, `{"status":"ok"}`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer upstream.Close()
		if err := st.SaveSetup(ctx, store.Setup{CPAUpstreamURL: upstream.URL, ManagementKey: "test-key"}); err != nil {
			t.Fatal(err)
		}
		svc := New(managerconfig.New(config.Config{}, st, nil), st)
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		part, err := writer.CreateFormFile("file", "claude.json")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(nextContent); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		identityJSON, _ := json.Marshal([]map[string]any{{
			"name":      "claude.json",
			"runtimeId": "runtime-1",
			"authIndex": "claude-1",
			"provider":  "claude",
		}})
		req := httptest.NewRequest(http.MethodPost, "/v0/management/auth-files", bytes.NewReader(body.Bytes()))
		req.Header.Set("Content-Type", writer.FormDataContentType())
		req.Header.Set(authFileWriteIdentitiesHeader, url.QueryEscape(string(identityJSON)))
		req.Header.Set(authFileWriteContentSHA256Header, testAuthFileContentSHA256(currentContent))
		res := httptest.NewRecorder()
		svc.ProxyManagement(res, req, func(w http.ResponseWriter, status int, err error) { http.Error(w, err.Error(), status) })
		if res.Code != http.StatusOK || uploadCalls.Load() != 1 {
			t.Fatalf("upload replacement response=%d %s calls=%d", res.Code, res.Body, uploadCalls.Load())
		}
		active, err := st.QuotaCooldowns.ListActive(ctx)
		if err != nil || len(active) != 1 || active[0].AuthFileName != "other.json" {
			t.Fatalf("expected only other.json to remain active: %+v / %v", active, err)
		}
	})

	t.Run("definite_4xx_rejection_restores_claude_cooldown_while_5xx_keeps_revoked", func(t *testing.T) {
		for _, tc := range []struct {
			name         string
			statusCode   int
			expectActive bool
		}{
			{"rejected_409_restores_active", http.StatusConflict, true},
			{"ambiguous_502_stays_revoked", http.StatusBadGateway, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ctx := context.Background()
				st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
				if err != nil {
					t.Fatal(err)
				}
				defer st.Close()
				seeded, err := st.UpsertQuotaCooldown(ctx, model.QuotaCooldownUpsert{
					AuthFileName:    "claude.json",
					AuthIndex:       "claude-1",
					AccountSnapshot: "alice@example.test",
					Provider:        "claude",
					Owner:           model.QuotaCooldownOwnerClaudeUsage429,
					RecoverAtMS:     time.Now().Add(time.Hour).UnixMilli(),
				})
				if err != nil {
					t.Fatal(err)
				}
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch {
					case r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials":
						_, _ = io.WriteString(w, `{"files":[{"id":"runtime-1","name":"claude.json","auth_index":"claude-1","provider":"claude","disabled":true}]}`)
					case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/credentials/status":
						active, err := st.QuotaCooldowns.ListActive(ctx)
						if err != nil || len(active) != 0 {
							t.Errorf("cooldown must be fenced before forwarding: %+v / %v", active, err)
						}
						http.Error(w, `{"error":"rejected"}`, tc.statusCode)
					default:
						http.NotFound(w, r)
					}
				}))
				defer upstream.Close()
				if err := st.SaveSetup(ctx, store.Setup{CPAUpstreamURL: upstream.URL, ManagementKey: "test-key"}); err != nil {
					t.Fatal(err)
				}
				svc := New(managerconfig.New(config.Config{}, st, nil), st)
				req := httptest.NewRequest(http.MethodPatch, "/v8/management/credentials/status", strings.NewReader(`{"name":"runtime-1","auth_index":"claude-1","disabled":false}`))
				res := httptest.NewRecorder()
				svc.ProxyManagement(res, req, func(w http.ResponseWriter, status int, err error) { http.Error(w, err.Error(), status) })
				if res.Code != tc.statusCode {
					t.Fatalf("status=%d want %d body=%s", res.Code, tc.statusCode, res.Body)
				}
				active, err := st.QuotaCooldowns.ListActive(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if tc.expectActive {
					if len(active) != 1 || active[0].ID != seeded.ID || active[0].Owner != model.QuotaCooldownOwnerClaudeUsage429 {
						t.Fatalf("expected Claude cooldown restored active after definite %d rejection: %+v", tc.statusCode, active)
					}
				} else if len(active) != 0 {
					t.Fatalf("expected Claude cooldown to stay revoked after ambiguous %d: %+v", tc.statusCode, active)
				}
			})
		}
	})

	t.Run("partial_batch_delete_restores_only_unmutated_claude_cooldown", func(t *testing.T) {
		ctx := context.Background()
		st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		for _, row := range []model.QuotaCooldownUpsert{
			{AuthFileName: "deleted.json", AuthIndex: "claude-1", Provider: "claude", Owner: model.QuotaCooldownOwnerClaudeUsage429},
			{AuthFileName: "kept.json", AuthIndex: "claude-2", Provider: "claude", Owner: model.QuotaCooldownOwnerClaudeUsage429},
		} {
			row.RecoverAtMS = time.Now().Add(time.Hour).UnixMilli()
			if _, err := st.UpsertQuotaCooldown(ctx, row); err != nil {
				t.Fatal(err)
			}
		}
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials":
				_, _ = io.WriteString(w, `{"files":[{"id":"r1","name":"deleted.json","auth_index":"claude-1","provider":"claude","disabled":true},{"id":"r2","name":"kept.json","auth_index":"claude-2","provider":"claude","disabled":true}]}`)
			case r.Method == http.MethodDelete && r.URL.Path == "/v0/management/auth-files":
				_, _ = io.WriteString(w, `{"status":"ok","deleted":1,"failed":[{"name":"kept.json","error":"locked"}]}`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer upstream.Close()
		if err := st.SaveSetup(ctx, store.Setup{CPAUpstreamURL: upstream.URL, ManagementKey: "test-key"}); err != nil {
			t.Fatal(err)
		}
		svc := New(managerconfig.New(config.Config{}, st, nil), st)
		req := httptest.NewRequest(http.MethodDelete, "/v0/management/auth-files?all=true", nil)
		res := httptest.NewRecorder()
		svc.ProxyManagement(res, req, func(w http.ResponseWriter, status int, err error) { http.Error(w, err.Error(), status) })
		if res.Code != http.StatusOK {
			t.Fatalf("batch delete status=%d body=%s", res.Code, res.Body)
		}
		active, err := st.QuotaCooldowns.ListActive(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(active) != 1 || active[0].AuthFileName != "kept.json" {
			t.Fatalf("expected only unmutated kept.json cooldown to be restored: %+v", active)
		}
	})

	t.Run("multipart_upload_207_failed_keeps_claude_cooldown_revoked", func(t *testing.T) {
		ctx := context.Background()
		st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		for _, row := range []model.QuotaCooldownUpsert{
			{AuthFileName: "ok.json", AuthIndex: "claude-1", Provider: "claude", Owner: model.QuotaCooldownOwnerClaudeUsage429},
			{AuthFileName: "hook-fail.json", AuthIndex: "claude-2", Provider: "claude", Owner: model.QuotaCooldownOwnerClaudeUsage429},
		} {
			row.RecoverAtMS = time.Now().Add(time.Hour).UnixMilli()
			if _, err := st.UpsertQuotaCooldown(ctx, row); err != nil {
				t.Fatal(err)
			}
		}
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodPost && r.URL.Path == "/v0/management/auth-files":
				w.WriteHeader(http.StatusMultiStatus)
				_, _ = io.WriteString(w, `{"status":"ok","uploaded":1,"failed":[{"name":"hook-fail.json","error":"post-persist hook failed"}]}`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer upstream.Close()
		if err := st.SaveSetup(ctx, store.Setup{CPAUpstreamURL: upstream.URL, ManagementKey: "test-key"}); err != nil {
			t.Fatal(err)
		}
		svc := New(managerconfig.New(config.Config{}, st, nil), st)
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		for _, name := range []string{"ok.json", "hook-fail.json"} {
			part, err := writer.CreateFormFile("file", name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write([]byte(`{"type":"claude","disabled":true}`)); err != nil {
				t.Fatal(err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/v0/management/auth-files", bytes.NewReader(body.Bytes()))
		req.Header.Set("Content-Type", writer.FormDataContentType())
		res := httptest.NewRecorder()
		svc.ProxyManagement(res, req, func(w http.ResponseWriter, status int, err error) { http.Error(w, err.Error(), status) })
		if res.Code != http.StatusMultiStatus {
			t.Fatalf("upload 207 status=%d body=%s", res.Code, res.Body)
		}
		active, err := st.QuotaCooldowns.ListActive(ctx)
		if err != nil || len(active) != 0 {
			t.Fatalf("upload 207 failed entry must not reopen Claude cooldown ownership: %+v / %v", active, err)
		}
	})
}
