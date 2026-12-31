package worker

import (
	"context"
	"errors"
	"reflect"
	"testing"

	modelpricesvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/modelprice"
)

type fakePriceFill struct {
	models   []string
	err      error
	requests []modelpricesvc.SyncRequest
}

func (f *fakePriceFill) UnpricedModels(context.Context, int64) ([]string, error) {
	return f.models, f.err
}
func (f *fakePriceFill) Sync(_ context.Context, req modelpricesvc.SyncRequest) (modelpricesvc.SyncResult, error) {
	f.requests = append(f.requests, req)
	return modelpricesvc.SyncResult{Imported: len(req.Models)}, nil
}

func TestModelPriceFillAsksOnlyForUnpricedModels(t *testing.T) {
	fake := &fakePriceFill{models: []string{"claude-new", "gpt-new"}}
	if err := NewModelPriceFillWorker(fake, fake).fill(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := []modelpricesvc.SyncRequest{{Models: []string{"claude-new", "gpt-new"}}}
	if !reflect.DeepEqual(fake.requests, want) {
		t.Fatalf("requests = %+v", fake.requests)
	}
}

func TestModelPriceFillNeverSyncsTheWholePriceBook(t *testing.T) {
	for _, fake := range []*fakePriceFill{{}, {models: []string{"x"}, err: errors.New("read failed")}} {
		err := NewModelPriceFillWorker(fake, fake).fill(context.Background())
		if !errors.Is(err, fake.err) || len(fake.requests) != 0 {
			t.Fatalf("err = %v, requests = %+v", err, fake.requests)
		}
	}
}
