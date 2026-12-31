package setup

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/app"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/adminauth"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

func setupHandlerForTest(t *testing.T) (*Handler, string) {
	t.Helper()
	const adminKey = "cpamp_setup_body_limit_admin_key"
	st, err := store.Open(filepath.Join(t.TempDir(), "setup-body.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	cred, err := security.NewAdminCredential(adminKey, "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveAdminCredential(context.Background(), cred); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DBPath: filepath.Join(t.TempDir(), "unused.sqlite")}
	h := &Handler{App: &app.Context{
		Config:           cfg,
		Store:            st,
		AdminAuthService: adminauth.New(cfg, st),
	}}
	return h, adminKey
}

func TestSetupRejectsOversizedRequestBody(t *testing.T) {
	h, adminKey := setupHandlerForTest(t)
	body := `{"cpaBaseUrl":"http://127.0.0.1:8317","managementKey":"k","padding":"` +
		strings.Repeat("a", int(MaxSetupBodyBytes)+64) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/setup", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+adminKey)
	rec := httptest.NewRecorder()
	h.Setup(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413 (body=%q)", rec.Code, rec.Body.String())
	}
}

func TestSetupRejectsTrailingJSONTokens(t *testing.T) {
	h, adminKey := setupHandlerForTest(t)
	body := `{"cpaBaseUrl":"http://127.0.0.1:8317","managementKey":"k"} {"extra":true}`
	req := httptest.NewRequest(http.MethodPost, "/setup", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+adminKey)
	rec := httptest.NewRecorder()
	h.Setup(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body=%q)", rec.Code, rec.Body.String())
	}
}

func TestSetupRejectsOversizedTrailingData(t *testing.T) {
	h, adminKey := setupHandlerForTest(t)
	body := `{"cpaBaseUrl":"http://127.0.0.1:8317","managementKey":"k"} ` +
		strings.Repeat(" ", int(MaxSetupBodyBytes)+64)
	req := httptest.NewRequest(http.MethodPost, "/setup", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+adminKey)
	rec := httptest.NewRecorder()
	h.Setup(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413 (body=%q)", rec.Code, rec.Body.String())
	}
}
