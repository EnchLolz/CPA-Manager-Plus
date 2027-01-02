package quotasnapshot

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/app"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	adminauthsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/adminauth"
	quotasnapshotsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/quotasnapshot"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

const quotaSnapshotHandlerAdminKey = "cpamp_quota_snapshot_test_key"

func TestHandleWriteAndQueryQuotaSnapshots(t *testing.T) {
	handler := newQuotaSnapshotHandler(t)
	write := executeQuotaSnapshotRequest(t, handler, "/v0/management/quota-snapshots", `{
		"entries":[{
			"row_key":"row-1",
			"provider":"codex",
			"account":{"auth_file_snapshot":"codex.json","auth_index":"auth-1"},
			"windows":[{
				"provider_window_id":"five-hour",
				"window_kind":"five_hour",
				"window_mode":"fixed",
				"model_scope_kind":"all",
				"source":"api_query",
				"observed_at_ms":1000,
				"boundary_accuracy":"exact",
				"cycle_start_ms":1000,
				"cycle_end_ms":19000000,
				"duration_seconds":18999,
				"used_percent":20
			}]
		}]
	}`)
	if write.Code != http.StatusOK {
		t.Fatalf("write status = %d body = %s", write.Code, write.Body.String())
	}

	query := executeQuotaSnapshotRequest(t, handler, "/v0/management/quota-snapshots/query", `{
		"accounts":[{
			"row_key":"row-1",
			"provider":"codex",
			"account":{"auth_file_snapshot":"codex.json","auth_index":"auth-1"}
		}]
	}`)
	if query.Code != http.StatusOK {
		t.Fatalf("query status = %d body = %s", query.Code, query.Body.String())
	}
	var response quotasnapshotsvc.QueryResponse
	if err := json.Unmarshal(query.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode query response: %v", err)
	}
	if len(response.Items) != 1 || len(response.Items[0].Windows) != 1 || response.Items[0].Windows[0].ProviderWindowID != "five-hour" {
		t.Fatalf("query response = %#v", response)
	}
}

func TestHandleQuotaSnapshotsRejectsUnknownFields(t *testing.T) {
	handler := newQuotaSnapshotHandler(t)
	response := executeQuotaSnapshotRequest(
		t,
		handler,
		"/v0/management/quota-snapshots/query",
		`{"accounts":[],"raw_provider_payload":{"secret":"must-not-be-accepted"}}`,
	)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body = %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), "raw_provider_payload") {
		t.Fatalf("body = %s", response.Body.String())
	}
}

func TestHandleWriteAndQueryCustomPluginProviderQuotaSnapshots(t *testing.T) {
	handler := newQuotaSnapshotHandler(t)
	write := executeQuotaSnapshotRequest(t, handler, "/v0/management/quota-snapshots", `{
		"entries": [{
			"row_key": "workbuddy:1",
			"provider": "workbuddy",
			"account": {
				"auth_file_snapshot": "workbuddy.json",
				"auth_provider_snapshot": "workbuddy",
				"auth_index": "wb-1",
				"account_snapshot": "wb@example.com"
			},
			"observation": {
				"source": "api_query",
				"inventory_scope_key": "generic-plugin:workbuddy-quota",
				"inventory_mode": "complete"
			},
			"windows": [
				{
					"provider_window_id": "generic:bucket:chat:5h",
					"window_label": "总积分",
					"description": "745 / 838 积分",
					"window_kind": "5h",
					"window_mode": "unknown",
					"model_scope_kind": "family",
					"model_scope_key": "Chat",
					"source": "api_query",
					"boundary_accuracy": "unknown",
					"used_percent": 30,
					"remaining_percent": 70,
					"plan_type": "pro"
				},
				{
					"provider_window_id": "generic:summary:balance",
					"window_kind": "summary",
					"window_mode": "non_window",
					"model_scope_kind": "feature",
					"model_scope_key": "Balance",
					"source": "api_query",
					"boundary_accuracy": "unknown",
					"used_value": 12.5,
					"quota_unit": "currency:USD",
					"plan_type": "pro"
				}
			]
		}]
	}`)
	if write.Code != http.StatusOK {
		t.Fatalf("write status = %d body = %s", write.Code, write.Body.String())
	}

	query := executeQuotaSnapshotRequest(t, handler, "/v0/management/quota-snapshots/query", `{
		"accounts": [{
			"row_key": "workbuddy:1",
			"provider": "workbuddy",
			"account": {
				"auth_file_snapshot": "workbuddy.json",
				"auth_provider_snapshot": "workbuddy",
				"auth_index": "wb-1",
				"account_snapshot": "wb@example.com"
			}
		}]
	}`)
	if query.Code != http.StatusOK {
		t.Fatalf("query status = %d body = %s", query.Code, query.Body.String())
	}
	var resp quotasnapshotsvc.QueryResponse
	if err := json.Unmarshal(query.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode query response: %v", err)
	}
	if len(resp.Items) != 1 || resp.Items[0].Provider != "workbuddy" || len(resp.Items[0].Windows) != 2 {
		t.Fatalf("query response = %#v", resp)
	}
	var foundBucket bool
	for _, window := range resp.Items[0].Windows {
		if window.ProviderWindowID == "generic:bucket:chat:5h" {
			foundBucket = true
			if window.WindowLabel != "总积分" || window.Description != "745 / 838 积分" {
				t.Fatalf("bucket window = %#v, want label=总积分 description=745 / 838 积分", window)
			}
		}
	}
	if !foundBucket {
		t.Fatalf("bucket window missing in response: %#v", resp.Items[0].Windows)
	}

	for _, rejected := range []string{"summary", "generic", "unknown", "all", "bad/provider"} {
		bad := executeQuotaSnapshotRequest(t, handler, "/v0/management/quota-snapshots/query", `{
			"accounts": [{
				"row_key": "bad:1",
				"provider": "`+rejected+`",
				"account": {"auth_index": "wb-1"}
			}]
		}`)
		if bad.Code != http.StatusBadRequest {
			t.Fatalf("provider %q status = %d, want 400 (body=%s)", rejected, bad.Code, bad.Body.String())
		}
	}
}

func TestHandleWriteGenericPluginMixedBatchAndEmptyCompleteProtection(t *testing.T) {
	handler := newQuotaSnapshotHandler(t)
	write := executeQuotaSnapshotRequest(t, handler, "/v0/management/quota-snapshots", `{
		"entries": [
			{
				"row_key": "row-skip-first",
				"provider": "workbuddy",
				"account": {"auth_file_snapshot": "wb-1.json", "auth_provider_snapshot": "workbuddy", "auth_index": "wb-1"},
				"observation": {"source": "api_query", "inventory_scope_key": "generic-plugin:wb-quota", "inventory_mode": "complete"},
				"windows": []
			},
			{
				"row_key": "row-write-middle",
				"provider": "workbuddy",
				"account": {"auth_file_snapshot": "wb-2.json", "auth_provider_snapshot": "workbuddy", "auth_index": "wb-2"},
				"observation": {"source": "api_query", "inventory_scope_key": "generic-plugin:wb-quota", "inventory_mode": "complete"},
				"windows": [{
					"provider_window_id": "generic:bucket:Chat:5h",
					"window_kind": "five_hour",
					"window_mode": "unknown",
					"model_scope_kind": "family",
					"model_scope_key": "Chat",
					"source": "api_query",
					"boundary_accuracy": "unknown",
					"used_percent": 40,
					"remaining_percent": 60
				}]
			},
			{
				"row_key": "row-skip-last",
				"provider": "workbuddy",
				"account": {"auth_file_snapshot": "wb-3.json", "auth_provider_snapshot": "workbuddy", "auth_index": "wb-3"},
				"observation": {"source": "api_query", "inventory_scope_key": "generic-plugin:wb-quota", "inventory_mode": "complete"},
				"windows": []
			}
		]
	}`)
	if write.Code != http.StatusOK {
		t.Fatalf("mixed write status = %d body = %s", write.Code, write.Body.String())
	}
	var resp quotasnapshotsvc.WriteResponse
	if err := json.Unmarshal(write.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode mixed write response: %v", err)
	}
	if len(resp.Items) != 3 {
		t.Fatalf("items len = %d, want 3 (%+v)", len(resp.Items), resp)
	}
	if resp.Items[0].RowKey != "row-skip-first" || resp.Items[0].InsertedCount != 0 ||
		resp.Items[1].RowKey != "row-write-middle" || resp.Items[1].InsertedCount != 1 ||
		resp.Items[2].RowKey != "row-skip-last" || resp.Items[2].InsertedCount != 0 {
		t.Fatalf("unexpected mixed write items = %+v", resp.Items)
	}

	emptyPartial := executeQuotaSnapshotRequest(t, handler, "/v0/management/quota-snapshots", `{
		"entries": [{
			"row_key": "row-empty-partial",
			"provider": "workbuddy",
			"account": {"auth_file_snapshot": "wb-1.json", "auth_provider_snapshot": "workbuddy", "auth_index": "wb-1"},
			"observation": {"source": "api_query", "inventory_scope_key": "generic-plugin:wb-quota", "inventory_mode": "partial"},
			"windows": []
		}]
	}`)
	if emptyPartial.Code != http.StatusBadRequest {
		t.Fatalf("empty partial status = %d, want 400 (body=%s)", emptyPartial.Code, emptyPartial.Body.String())
	}
}

func newQuotaSnapshotHandler(t *testing.T) *Handler {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	credential, err := security.NewAdminCredential(quotaSnapshotHandlerAdminKey, "test")
	if err != nil {
		t.Fatalf("create admin credential: %v", err)
	}
	if err := st.SaveAdminCredential(context.Background(), credential); err != nil {
		t.Fatalf("save admin credential: %v", err)
	}
	return &Handler{App: &app.Context{
		AdminAuthService:     adminauthsvc.New(config.Config{}, st),
		QuotaSnapshotService: quotasnapshotsvc.New(st),
	}}
}

func executeQuotaSnapshotRequest(t *testing.T, handler *Handler, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	request.Header.Set("Authorization", "Bearer "+quotaSnapshotHandlerAdminKey)
	recorder := httptest.NewRecorder()
	handler.Handle(recorder, request)
	return recorder
}
