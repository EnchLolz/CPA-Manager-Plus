package worker

import (
	"context"
	"log"
	"time"

	modelpricesvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/modelprice"
)

const (
	modelPriceFillDelay    = time.Minute
	modelPriceFillInterval = 6 * time.Hour
)

type unpricedModelReader interface {
	UnpricedModels(context.Context, int64) ([]string, error)
}
type modelPriceSyncer interface {
	Sync(context.Context, modelpricesvc.SyncRequest) (modelpricesvc.SyncResult, error)
}

// ModelPriceFillWorker looks up prices for models that were used but have none,
// so a newly released model does not count as free until someone syncs by hand.
// It asks only for those models and leaves every stored price alone.
// Personal fork addition.
type ModelPriceFillWorker struct {
	usage  unpricedModelReader
	prices modelPriceSyncer
	now    func() time.Time
}

func NewModelPriceFillWorker(usage unpricedModelReader, prices modelPriceSyncer) *ModelPriceFillWorker {
	return &ModelPriceFillWorker{usage: usage, prices: prices, now: time.Now}
}

func (w *ModelPriceFillWorker) Start(ctx context.Context) {
	go func() {
		timer := time.NewTimer(modelPriceFillDelay)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				if err := w.fill(ctx); err != nil && ctx.Err() == nil {
					log.Printf("[model-price-fill] %v", err)
				}
				timer.Reset(modelPriceFillInterval)
			}
		}
	}()
}

func (w *ModelPriceFillWorker) fill(ctx context.Context) error {
	models, err := w.usage.UnpricedModels(ctx, w.now().UnixMilli())
	// An empty model list would ask Sync to replace the whole price book.
	if err != nil || len(models) == 0 {
		return err
	}
	result, err := w.prices.Sync(ctx, modelpricesvc.SyncRequest{Models: models})
	if err != nil {
		return err
	}
	log.Printf("[model-price-fill] unpriced=%d imported=%d unmatched=%d", len(models), result.Imported, len(result.Unmatched))
	return nil
}
