package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/app"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/adminauth"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

func TestAPIKeysManagementRequiresCPAMPAdminBeforeProxy(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "admin.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	credential, err := security.NewAdminCredential("cpamp-admin-test", "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveAdminCredential(context.Background(), credential); err != nil {
		t.Fatal(err)
	}
	handler := &Handler{App: &app.Context{AdminAuthService: adminauth.New(config.Config{}, st)}}
	for _, method := range []string{http.MethodGet, http.MethodPatch, http.MethodDelete, http.MethodPut} {
		req := httptest.NewRequest(method, "/v0/management/api-keys", nil)
		req.Header.Set("Authorization", "Bearer caller-cpa-key")
		response := httptest.NewRecorder()
		handler.Management(response, req)
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("%s status=%d", method, response.Code)
		}
	}
}

func TestV8PluginQuotaRequiresCPAMPAdminBeforeProxy(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "admin.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	credential, err := security.NewAdminCredential("cpamp-admin-test", "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveAdminCredential(context.Background(), credential); err != nil {
		t.Fatal(err)
	}
	handler := &Handler{App: &app.Context{AdminAuthService: adminauth.New(config.Config{}, st)}}
	for _, tc := range []struct {
		method string
		auth   string
	}{
		{method: http.MethodGet, auth: ""},
		{method: http.MethodPost, auth: ""},
		{method: http.MethodGet, auth: "Bearer caller-cpa-key"},
		{method: http.MethodPost, auth: "Bearer wrong-admin-key"},
	} {
		req := httptest.NewRequest(tc.method, "/v8/management/plugins/workbuddy/quota?auth_index=idx-1", nil)
		if tc.auth != "" {
			req.Header.Set("Authorization", tc.auth)
		}
		res := httptest.NewRecorder()
		handler.V8PluginQuota(res, req)
		if res.Code != http.StatusUnauthorized {
			t.Fatalf("%s auth=%q status=%d, want 401", tc.method, tc.auth, res.Code)
		}
	}
}
