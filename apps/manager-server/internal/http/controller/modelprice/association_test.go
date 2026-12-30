package modelprice

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/app"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	adminauthsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/adminauth"
	modelpricesvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/modelprice"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/testutil"
)

func TestHandleCandidatesEndpoint(t *testing.T) {
	cfg := testutil.NewConfig(t)
	st := testutil.NewStore(t, cfg)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"openai":{"models":{"gpt-4":{"cost":{"input":1,"output":2}}}}}`))
	}))
	defer srv.Close()

	url := srv.URL
	handler := &Handler{App: &app.Context{
		Config:            cfg,
		AdminAuthService:  adminauthsvc.New(cfg, st),
		ModelPriceService: modelpricesvc.NewMultiSourceWithModelsDev(st, &url, nil, nil),
	}}
	if err := st.SaveModelPrices(context.Background(), map[string]store.ModelPrice{
		"alias": {Prompt: 9, Completion: 9, Source: "manual"},
	}); err != nil {
		t.Fatalf("save manual price: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/v0/management/model-prices/candidates?model=alias&q=gpt-4", nil)
	req.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
	rec := httptest.NewRecorder()
	handler.Handle(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var res modelpricesvc.SyncCandidateSet
	if err := json.NewDecoder(rec.Body).Decode(&res); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if res.Model != "alias" || len(res.Candidates) != 1 || res.Candidates[0].SourceModelID != "openai/gpt-4" {
		t.Fatalf("unexpected candidates: %+v", res)
	}

	bad := httptest.NewRequest(http.MethodGet, "/v0/management/model-prices/candidates", nil)
	bad.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
	badRec := httptest.NewRecorder()
	handler.Handle(badRec, bad)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("missing model status = %d", badRec.Code)
	}
}

func TestHandleAssociationEndpoint(t *testing.T) {
	cfg := testutil.NewConfig(t)
	st := testutil.NewStore(t, cfg)
	ctx := context.Background()

	var catalogMu sync.RWMutex
	catalogBody := `{"b":{"models":{"gpt-4":{"cost":{"input":5,"output":6}}}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		catalogMu.RLock()
		body := catalogBody
		catalogMu.RUnlock()
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	url := srv.URL
	svc := modelpricesvc.NewMultiSourceWithModelsDev(st, &url, nil, nil)
	handler := &Handler{App: &app.Context{
		Config:            cfg,
		AdminAuthService:  adminauthsvc.New(cfg, st),
		ModelPriceService: svc,
	}}
	if err := st.SaveModelPrices(ctx, map[string]store.ModelPrice{
		"gpt-4": {Prompt: 1, Completion: 2, Source: modelpricesvc.SyncSourceModelsDev, SourceModelID: "a/gpt-4"},
	}); err != nil {
		t.Fatalf("seed prices: %v", err)
	}

	// GET returns prices and revision.
	getReq := httptest.NewRequest(http.MethodGet, "/v0/management/model-prices", nil)
	getReq.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
	getRec := httptest.NewRecorder()
	handler.Handle(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("get status = %d body = %s", getRec.Code, getRec.Body.String())
	}
	var getResp struct {
		Prices   map[string]store.ModelPrice `json:"prices"`
		Revision string                      `json:"revision"`
	}
	if err := json.NewDecoder(getRec.Body).Decode(&getResp); err != nil {
		t.Fatalf("decode get: %v", err)
	}
	if getResp.Revision == "" {
		t.Fatalf("expected non-empty table revision")
	}

	cands, err := svc.LookupCandidates(ctx, "gpt-4", "b/gpt-4")
	if err != nil || len(cands.Candidates) != 1 {
		t.Fatalf("lookup candidates: %+v err=%v", cands, err)
	}
	expected := getResp.Prices["gpt-4"]
	chosen := cands.Candidates[0].Price
	chosen.AssociationMode = model.ModelPriceAssociationPinned

	body, _ := json.Marshal(modelpricesvc.UpdateAssociationRequest{
		Model:    "gpt-4",
		Expected: &expected,
		Price:    chosen,
	})
	req := httptest.NewRequest(http.MethodPut, "/v0/management/model-prices/association", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
	rec := httptest.NewRecorder()
	handler.Handle(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("update status = %d body = %s", rec.Code, rec.Body.String())
	}

	// Stale whole-table PUT using pre-pin expectedRevision returns 409 Conflict.
	stalePutBody, _ := json.Marshal(modelpricesvc.UpdateRequest{
		Prices:           getResp.Prices,
		ExpectedRevision: getResp.Revision,
	})
	stalePutReq := httptest.NewRequest(http.MethodPut, "/v0/management/model-prices", bytes.NewReader(stalePutBody))
	stalePutReq.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
	stalePutRec := httptest.NewRecorder()
	handler.Handle(stalePutRec, stalePutReq)
	if stalePutRec.Code != http.StatusConflict {
		t.Fatalf("stale put status = %d body = %s", stalePutRec.Code, stalePutRec.Body.String())
	}

	// Replaying with stale expected row snapshot returns 409 Conflict with model_price_association_conflict.
	conflictReq := httptest.NewRequest(http.MethodPut, "/v0/management/model-prices/association", bytes.NewReader(body))
	conflictReq.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
	conflictRec := httptest.NewRecorder()
	handler.Handle(conflictRec, conflictReq)
	if conflictRec.Code != http.StatusConflict {
		t.Fatalf("conflict status = %d body = %s", conflictRec.Code, conflictRec.Body.String())
	}
	var errBody map[string]string
	if err := json.NewDecoder(conflictRec.Body).Decode(&errBody); err != nil {
		t.Fatalf("decode conflict body: %v", err)
	}
	if errBody["code"] != "model_price_association_conflict" {
		t.Fatalf("unexpected conflict code: %+v", errBody)
	}

	// Stale catalog candidate returns 409 Conflict with model_price_candidate_stale.
	loaded, err := st.LoadModelPrices(ctx)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	current := loaded["gpt-4"]
	catalogMu.Lock()
	catalogBody = `{"b":{"models":{"gpt-4":{"cost":{"input":99,"output":100}}}}}`
	catalogMu.Unlock()
	staleCandBody, _ := json.Marshal(modelpricesvc.UpdateAssociationRequest{
		Model:    "gpt-4",
		Expected: &current,
		Price:    chosen,
	})
	staleCandReq := httptest.NewRequest(http.MethodPut, "/v0/management/model-prices/association", bytes.NewReader(staleCandBody))
	staleCandReq.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
	staleCandRec := httptest.NewRecorder()
	handler.Handle(staleCandRec, staleCandReq)
	if staleCandRec.Code != http.StatusConflict {
		t.Fatalf("stale candidate status = %d body = %s", staleCandRec.Code, staleCandRec.Body.String())
	}
	var staleErrBody map[string]string
	if err := json.NewDecoder(staleCandRec.Body).Decode(&staleErrBody); err != nil {
		t.Fatalf("decode stale candidate body: %v", err)
	}
	if staleErrBody["code"] != "model_price_candidate_stale" {
		t.Fatalf("unexpected stale candidate code: %+v", staleErrBody)
	}
}
