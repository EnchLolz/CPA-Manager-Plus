package modelprice

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/testutil"
)

func TestPinnedAssociationRefreshAndPreserve(t *testing.T) {
	ctx := context.Background()
	st := testutil.NewStore(t, testutil.NewConfig(t))
	catalog := `{"a":{"models":{"gpt-4":{"cost":{"input":1,"output":2}}}},"b":{"models":{"gpt-4":{"cost":{"input":5,"output":6}}}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(catalog))
	}))
	defer srv.Close()

	url := srv.URL
	svc := NewMultiSourceWithModelsDev(st, &url, nil, nil)
	if err := st.SaveModelPrices(ctx, map[string]store.ModelPrice{
		"gpt-4": {Prompt: 4, Completion: 5, Cache: 0, Source: SyncSourceModelsDev, SourceModelID: "b/gpt-4", AssociationMode: model.ModelPriceAssociationPinned},
	}); err != nil {
		t.Fatalf("save pinned price: %v", err)
	}

	res, err := svc.Sync(ctx, SyncRequest{Models: []string{"gpt-4"}})
	if err != nil {
		t.Fatalf("sync pinned: %v", err)
	}
	got := res.Prices["gpt-4"]
	if got.SourceModelID != "b/gpt-4" || got.Prompt != 5 || got.AssociationMode != model.ModelPriceAssociationPinned {
		t.Fatalf("pinned price not refreshed from pinned entry: %+v", got)
	}

	// Upstream entry removed: keep last-known-good price instead of switching to a/gpt-4.
	catalog = `{"a":{"models":{"gpt-4":{"cost":{"input":1,"output":2}}}}}`
	res, err = svc.Sync(ctx, SyncRequest{Models: []string{"gpt-4"}})
	if err != nil {
		t.Fatalf("sync missing pinned: %v", err)
	}
	got = res.Prices["gpt-4"]
	if got.SourceModelID != "b/gpt-4" || got.Prompt != 5 || len(res.Preserved) != 1 || res.Preserved[0] != "gpt-4" {
		t.Fatalf("missing pinned entry should be preserved: price=%+v preserved=%v", got, res.Preserved)
	}

	// Restoring auto mode allows the next sync to resolve a/gpt-4.
	got.AssociationMode = model.ModelPriceAssociationAuto
	if err := st.SaveModelPrices(ctx, map[string]store.ModelPrice{"gpt-4": got}); err != nil {
		t.Fatalf("restore auto: %v", err)
	}
	res, err = svc.Sync(ctx, SyncRequest{Models: []string{"gpt-4"}})
	if err != nil {
		t.Fatalf("sync auto: %v", err)
	}
	got = res.Prices["gpt-4"]
	if got.SourceModelID != "a/gpt-4" || got.Prompt != 1 || got.AssociationMode != model.ModelPriceAssociationAuto {
		t.Fatalf("restored auto model did not rematch: %+v", got)
	}
}

func TestLookupCandidatesReturnsPricedAndQueryMatches(t *testing.T) {
	ctx := context.Background()
	st := testutil.NewStore(t, testutil.NewConfig(t))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"openai":{"models":{"gpt-4":{"cost":{"input":1,"output":2}}}},"openrouter":{"models":{"claude-3":{"cost":{"input":3,"output":4}}}}}`))
	}))
	defer srv.Close()

	url := srv.URL
	svc := NewMultiSourceWithModelsDev(st, &url, nil, nil)
	if err := st.SaveModelPrices(ctx, map[string]store.ModelPrice{
		"gpt-4": {Prompt: 1, Completion: 2, Source: SyncSourceModelsDev, SourceModelID: "openai/gpt-4"},
	}); err != nil {
		t.Fatalf("save price: %v", err)
	}

	set, err := svc.LookupCandidates(ctx, "gpt-4", "")
	if err != nil || len(set.Candidates) != 1 || set.Candidates[0].SourceModelID != "openai/gpt-4" {
		t.Fatalf("lookup for priced model = %+v err=%v", set, err)
	}
	set, err = svc.LookupCandidates(ctx, "gpt-4", "claude")
	if err != nil || len(set.Candidates) != 1 || set.Candidates[0].SourceModelID != "openrouter/claude-3" {
		t.Fatalf("query lookup = %+v err=%v", set, err)
	}
}

func TestUpdateAssociationRowScopedConflictAndCatalogFreshness(t *testing.T) {
	ctx := context.Background()
	st := testutil.NewStore(t, testutil.NewConfig(t))

	var catalogMu sync.RWMutex
	catalogBody := `{
		"b":{"models":{
			"model-a":{"cost":{"input":5,"output":6}},
			"model-b":{"cost":{"input":9,"output":10}}
		}}
	}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		catalogMu.RLock()
		body := catalogBody
		catalogMu.RUnlock()
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	url := srv.URL
	svc := NewMultiSourceWithModelsDev(st, &url, nil, nil)
	if err := st.SaveModelPrices(ctx, map[string]store.ModelPrice{
		"model-a": {Prompt: 1, Completion: 2, Source: SyncSourceModelsDev, SourceModelID: "a/model-a", AssociationMode: model.ModelPriceAssociationAuto},
		"model-b": {Prompt: 3, Completion: 4, Source: SyncSourceModelsDev, SourceModelID: "a/model-b", AssociationMode: model.ModelPriceAssociationAuto},
	}); err != nil {
		t.Fatalf("seed prices: %v", err)
	}

	initial, err := st.LoadModelPrices(ctx)
	if err != nil {
		t.Fatalf("load initial: %v", err)
	}
	initialRevision := model.ModelPriceTableRevision(initial)
	staleA := initial["model-a"]
	snapB := initial["model-b"]

	// Lookup fresh candidates as the UI does.
	candB, err := svc.LookupCandidates(ctx, "model-b", "b/model-b")
	if err != nil || len(candB.Candidates) != 1 {
		t.Fatalf("lookup model-b: %+v err=%v", candB, err)
	}
	candA, err := svc.LookupCandidates(ctx, "model-a", "b/model-a")
	if err != nil || len(candA.Candidates) != 1 {
		t.Fatalf("lookup model-a: %+v err=%v", candA, err)
	}

	// Client 2 pins model-b concurrently.
	pinB := candB.Candidates[0].Price
	pinB.AssociationMode = model.ModelPriceAssociationPinned
	if _, err := svc.UpdateAssociation(ctx, UpdateAssociationRequest{
		Model:    "model-b",
		Expected: &snapB,
		Price:    pinB,
	}); err != nil {
		t.Fatalf("client 2 update model-b: %v", err)
	}

	// Reverse-order regression: Tab B submits a stale whole-table manual edit to model-a with pre-pin revision -> must fail with ErrAssociationConflict and preserve model-b's pin.
	staleTable := map[string]store.ModelPrice{
		"model-a": {Prompt: 11, Completion: 12, Source: "manual", AssociationMode: model.ModelPriceAssociationManual},
		"model-b": initial["model-b"],
	}
	if _, err := svc.ReplaceWithRevision(ctx, staleTable, initialRevision); !errors.Is(err, ErrAssociationConflict) {
		t.Fatalf("stale whole-table edit should fail with ErrAssociationConflict, got %v", err)
	}

	// Legacy unversioned PUT omitting associationMode with a stale different sourceModelId for pinned model-b must also be rejected.
	legacyStale := map[string]store.ModelPrice{
		"model-a": initial["model-a"],
		"model-b": {Prompt: 3, Completion: 4, Source: SyncSourceModelsDev, SourceModelID: "a/model-b"},
	}
	if _, err := svc.Replace(ctx, legacyStale); !errors.Is(err, ErrAssociationConflict) {
		t.Fatalf("ambiguous legacy PUT overwriting pinned model-b should fail with ErrAssociationConflict, got %v", err)
	}

	// Client 1 re-associates model-a using its earlier snapshot of model-a: succeeds without clobbering model-b.
	pinA := candA.Candidates[0].Price
	pinA.AssociationMode = model.ModelPriceAssociationPinned
	after, err := svc.UpdateAssociation(ctx, UpdateAssociationRequest{
		Model:    "model-a",
		Expected: &staleA,
		Price:    pinA,
	})
	if err != nil {
		t.Fatalf("client 1 update model-a: %v", err)
	}
	if after["model-a"].SourceModelID != "b/model-a" || after["model-a"].AssociationMode != model.ModelPriceAssociationPinned {
		t.Fatalf("model-a not updated: %+v", after["model-a"])
	}
	if after["model-b"].SourceModelID != "b/model-b" || after["model-b"].Prompt != 9 || after["model-b"].AssociationMode != model.ModelPriceAssociationPinned {
		t.Fatalf("model-b was overwritten by model-a association update: %+v", after["model-b"])
	}

	// Retrying model-a with the now-stale witness must fail with ErrAssociationConflict.
	_, err = svc.UpdateAssociation(ctx, UpdateAssociationRequest{
		Model:    "model-a",
		Expected: &staleA,
		Price:    pinA,
	})
	if !errors.Is(err, ErrAssociationConflict) {
		t.Fatalf("expected ErrAssociationConflict, got %v", err)
	}

	// Catalog freshness: if b/model-a is repriced in models.dev between lookup and Save, Save must fail with ErrCandidateStale.
	currentA := after["model-a"]
	catalogMu.Lock()
	catalogBody = `{"b":{"models":{"model-a":{"cost":{"input":50,"output":60}}}}}`
	catalogMu.Unlock()
	if _, err := svc.UpdateAssociation(ctx, UpdateAssociationRequest{
		Model:    "model-a",
		Expected: &currentA,
		Price:    pinA,
	}); !errors.Is(err, ErrCandidateStale) {
		t.Fatalf("repriced catalog candidate should fail with ErrCandidateStale, got %v", err)
	}

	// Catalog freshness: if b/model-a disappears between lookup and Save, Save must fail with ErrCandidateStale.
	catalogMu.Lock()
	catalogBody = `{"b":{"models":{"other-model":{"cost":{"input":1,"output":2}}}}}`
	catalogMu.Unlock()
	if _, err := svc.UpdateAssociation(ctx, UpdateAssociationRequest{
		Model:    "model-a",
		Expected: &currentA,
		Price:    pinA,
	}); !errors.Is(err, ErrCandidateStale) {
		t.Fatalf("missing catalog candidate should fail with ErrCandidateStale, got %v", err)
	}
}

func TestLegacyReplacePreservesPinnedAndCatalogManualModes(t *testing.T) {
	ctx := context.Background()
	st := testutil.NewStore(t, testutil.NewConfig(t))
	if err := st.SaveModelPrices(ctx, map[string]store.ModelPrice{
		"pinned-m": {Prompt: 5, Completion: 6, Source: SyncSourceModelsDev, SourceModelID: "b/gpt-4", AssociationMode: model.ModelPriceAssociationPinned},
		"manual-m": {Prompt: 9, Completion: 10, Source: SyncSourceModelsDev, SourceModelID: "a/gpt-4", AssociationMode: model.ModelPriceAssociationManual},
	}); err != nil {
		t.Fatalf("seed prices: %v", err)
	}

	// Legacy PUT omits associationMode while preserving source and sourceModelId.
	if err := st.SaveModelPrices(ctx, map[string]store.ModelPrice{
		"pinned-m": {Prompt: 5, Completion: 6, Source: SyncSourceModelsDev, SourceModelID: "b/gpt-4"},
		"manual-m": {Prompt: 9, Completion: 10, Source: SyncSourceModelsDev, SourceModelID: "a/gpt-4"},
	}); err != nil {
		t.Fatalf("legacy replace: %v", err)
	}

	loaded, err := st.LoadModelPrices(ctx)
	if err != nil {
		t.Fatalf("load prices: %v", err)
	}
	if loaded["pinned-m"].AssociationMode != model.ModelPriceAssociationPinned {
		t.Fatalf("legacy replace cleared pinned mode: %+v", loaded["pinned-m"])
	}
	if loaded["manual-m"].AssociationMode != model.ModelPriceAssociationManual {
		t.Fatalf("legacy replace cleared catalog-provenance manual mode: %+v", loaded["manual-m"])
	}
}

func TestConcurrentSyncPreservesNewerPinnedRates(t *testing.T) {
	ctx := context.Background()
	st := testutil.NewStore(t, testutil.NewConfig(t))
	if err := st.SaveModelPrices(ctx, map[string]store.ModelPrice{
		"my-alias": {Prompt: 4, Completion: 5, Source: SyncSourceModelsDev, SourceModelID: "b/gpt-4", AssociationMode: model.ModelPriceAssociationPinned},
	}); err != nil {
		t.Fatalf("seed pinned alias: %v", err)
	}

	var modelsDevCalls atomic.Int32
	modelsDevSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if modelsDevCalls.Add(1) == 1 {
			_, _ = w.Write([]byte(`{"b":{"models":{"gpt-4":{"cost":{"input":5,"output":6}}}}}`))
			return
		}
		_, _ = w.Write([]byte(`{"b":{"models":{"gpt-4":{"cost":{"input":9,"output":12}}}}}`))
	}))
	defer modelsDevSrv.Close()

	var fallbackCalls atomic.Int32
	syncAFetchedOld := make(chan struct{})
	releaseSyncA := make(chan struct{})
	var releaseOnce sync.Once
	release := func() {
		releaseOnce.Do(func() { close(releaseSyncA) })
	}
	fallbackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fallbackCalls.Add(1) == 1 {
			close(syncAFetchedOld)
			select {
			case <-releaseSyncA:
			case <-r.Context().Done():
			}
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer fallbackSrv.Close()

	modelsDevURL := modelsDevSrv.URL
	fallbackURL := fallbackSrv.URL
	svc := NewMultiSourceWithModelsDev(st, &modelsDevURL, &fallbackURL, nil)

	var (
		resA SyncResult
		errA error
		wg   sync.WaitGroup
	)
	defer func() {
		release()
		wg.Wait()
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		resA, errA = svc.Sync(ctx, SyncRequest{Models: []string{"my-alias"}})
	}()

	select {
	case <-syncAFetchedOld:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for sync A to fetch initial catalog")
	}

	// Sync B fetches and commits the newer rate ($9) while Sync A is still blocked on fallback.
	resB, err := svc.Sync(ctx, SyncRequest{Models: []string{"my-alias"}})
	if err != nil {
		t.Fatalf("sync B failed: %v", err)
	}
	if resB.Prices["my-alias"].Prompt != 9 {
		t.Fatalf("sync B did not commit newer rate: %+v", resB.Prices["my-alias"])
	}

	release()
	wg.Wait()
	if errA != nil {
		t.Fatalf("sync A failed: %v", errA)
	}
	if resA.Prices["my-alias"].Prompt != 9 {
		t.Fatalf("older sync A overwrote newer sync B rate: %+v", resA.Prices["my-alias"])
	}
	if len(resA.Preserved) != 1 || resA.Preserved[0] != "my-alias" {
		t.Fatalf("older sync A should report my-alias as preserved: %v", resA.Preserved)
	}
}

func TestExplicitManualModeAndPinnedCanonicalization(t *testing.T) {
	ctx := context.Background()
	st := testutil.NewStore(t, testutil.NewConfig(t))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"a":{"models":{"gpt-4":{"cost":{"input":1,"output":2}}}},"b":{"models":{"gpt-4":{"cost":{"input":7,"output":8}}}}}`))
	}))
	defer srv.Close()

	// Reject manual source paired with auto association mode.
	if err := st.SaveModelPrices(ctx, map[string]store.ModelPrice{
		"bad-auto": {Prompt: 1, Completion: 2, Source: "manual", AssociationMode: model.ModelPriceAssociationAuto},
	}); err == nil {
		t.Fatalf("expected manual source with auto associationMode to be rejected")
	}

	// Explicit manual mode with models.dev provenance must be preserved as manual and never overwritten by Sync.
	// Pinned source casing/whitespace must be canonicalized and refresh cleanly.
	if err := st.SaveModelPrices(ctx, map[string]store.ModelPrice{
		"gpt-4":       {Prompt: 42, Completion: 43, Source: SyncSourceModelsDev, SourceModelID: "a/gpt-4", AssociationMode: model.ModelPriceAssociationManual},
		"pinned-case": {Prompt: 2, Completion: 3, Source: " Models.Dev ", SourceModelID: " b/gpt-4 ", AssociationMode: model.ModelPriceAssociationPinned},
	}); err != nil {
		t.Fatalf("save prices: %v", err)
	}

	loaded, err := st.LoadModelPrices(ctx)
	if err != nil {
		t.Fatalf("load prices: %v", err)
	}
	if loaded["gpt-4"].AssociationMode != model.ModelPriceAssociationManual {
		t.Fatalf("explicit manual mode with models.dev source was coerced: %+v", loaded["gpt-4"])
	}
	if loaded["pinned-case"].Source != SyncSourceModelsDev || loaded["pinned-case"].SourceModelID != "b/gpt-4" {
		t.Fatalf("pinned source/id not canonicalized: %+v", loaded["pinned-case"])
	}

	url := srv.URL
	svc := NewMultiSourceWithModelsDev(st, &url, nil, nil)
	res, err := svc.Sync(ctx, SyncRequest{Models: []string{"gpt-4", "pinned-case"}})
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if res.Prices["gpt-4"].Prompt != 42 || res.Prices["gpt-4"].AssociationMode != model.ModelPriceAssociationManual {
		t.Fatalf("sync overwrote explicit manual model with catalog provenance: %+v", res.Prices["gpt-4"])
	}
	if res.Prices["pinned-case"].Prompt != 7 || res.Prices["pinned-case"].AssociationMode != model.ModelPriceAssociationPinned {
		t.Fatalf("canonicalized pinned model failed to refresh: %+v", res.Prices["pinned-case"])
	}
}
