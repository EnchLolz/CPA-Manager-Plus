package worker

import (
	"context"
	"log"
	"sync/atomic"
	"time"

	collectorpkg "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/collector"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/sqliteutil"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

const (
	defaultUsageHourlyAggregateBatchLimit    = 1000
	defaultUsageHourlyAggregateMaxBatches    = 10
	defaultUsageHourlyAggregateCheckInterval = 30 * time.Second
)

type UsageHourlyAggregateWorker struct {
	store             *store.Store
	wake              chan struct{}
	running           int32
	batchLimit        int
	maxBatches        int
	checkInterval     time.Duration
	continuationDelay time.Duration
	initialDelay      time.Duration
	writePressure     func() bool
	busyStreak        int
	lastBusy          atomic.Bool
	reportedStarted   bool
	lastReported      int64
	lifecycle         workerLifecycle
}

func NewUsageHourlyAggregateWorker(store *store.Store) *UsageHourlyAggregateWorker {
	return &UsageHourlyAggregateWorker{
		store:             store,
		wake:              make(chan struct{}, 1),
		batchLimit:        defaultUsageHourlyAggregateBatchLimit,
		maxBatches:        defaultUsageHourlyAggregateMaxBatches,
		checkInterval:     defaultUsageHourlyAggregateCheckInterval,
		continuationDelay: defaultRollupContinuationDelay,
	}
}
func (w *UsageHourlyAggregateWorker) SetInitialDelay(d time.Duration) {
	if w == nil {
		return
	}
	if d < 0 {
		d = 0
	}
	w.lifecycle.mu.Lock()
	w.initialDelay = d
	w.lifecycle.mu.Unlock()
}

func (w *UsageHourlyAggregateWorker) SetWritePressureFunc(fn func() bool) {
	if w == nil {
		return
	}
	w.lifecycle.mu.Lock()
	w.writePressure = fn
	w.lifecycle.mu.Unlock()
}

func (w *UsageHourlyAggregateWorker) Start(ctx context.Context) {
	if w == nil || w.store == nil {
		return
	}
	w.lifecycle.mu.Lock()
	initialDelay := w.initialDelay
	writePressure := w.writePressure
	w.lifecycle.mu.Unlock()
	if w.lifecycle.goRun(ctx, func() { w.loop(ctx, initialDelay, writePressure) }) && initialDelay <= 0 {
		w.Wake()
	}
}

func (w *UsageHourlyAggregateWorker) Wait() {
	if w == nil {
		return
	}
	w.lifecycle.wait()
}

func (w *UsageHourlyAggregateWorker) HandleUsageEvents(ctx context.Context, _ collectorpkg.RuntimeConfig, events []usage.Event) {
	if w == nil || len(events) == 0 || ctx.Err() != nil {
		return
	}
	w.Wake()
}

func (w *UsageHourlyAggregateWorker) Wake() {
	if w == nil {
		return
	}
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *UsageHourlyAggregateWorker) loop(ctx context.Context, initialDelay time.Duration, writePressure func() bool) {
	runRollupLoopWithOptions(ctx, w.wake, rollupLoopOptions{
		initialDelay:      initialDelay,
		checkInterval:     w.checkInterval,
		continuationDelay: w.continuationDelay,
		writePressure:     writePressure,
		lastRunWasBusy:    w.lastBusy.Load,
	}, w.catchUp)
}

func (w *UsageHourlyAggregateWorker) catchUp(ctx context.Context) bool {
	if !atomic.CompareAndSwapInt32(&w.running, 0, 1) {
		return false
	}
	defer atomic.StoreInt32(&w.running, 0)
	w.lastBusy.Store(false)

	pending := false
	for batch := 0; batch < w.maxBatches; batch++ {
		if ctx.Err() != nil {
			return false
		}
		nowMS := time.Now().UnixMilli()
		result, err := w.store.CatchUpUsageHourlyAggregate(ctx, w.batchLimit, nowMS)
		if err != nil {
			if sqliteutil.IsBusyError(err) {
				w.lastBusy.Store(true)
				w.busyStreak++
				if w.busyStreak <= maxConsecutiveBusyContinues {
					log.Printf("[usage-aggregate] hourly catch-up deferred on sqlite busy (consecutive=%d): %v", w.busyStreak, err)
					return true
				}
				log.Printf("[usage-aggregate] hourly catch-up stalled on sqlite busy (consecutive=%d), backing off until next check interval: %v", w.busyStreak, err)
				return false
			}
			log.Printf("[usage-aggregate] hourly catch-up failed: %v", err)
			if recordErr := w.store.RecordUsageHourlyAggregateFailure(ctx, err, nowMS); recordErr != nil && ctx.Err() == nil {
				log.Printf("[usage-aggregate] record hourly catch-up failure: %v", recordErr)
			}
			return false
		}
		if result.Processed > 0 || !result.Pending {
			w.busyStreak = 0
		}
		if result.Rebuilt && result.Processed > 0 && !w.reportedStarted {
			log.Printf("[usage-aggregate] hourly rebuild started targetEventID=%d batchSize=%d", result.TargetEventID, w.batchLimit)
			w.reportedStarted = true
			w.lastReported = 0
		}
		rebuildCompleted := result.Rebuilt && result.TargetEventID > 0 && result.CoverageEventID >= result.TargetEventID
		if w.reportedStarted && result.Rebuilt && result.Processed > 0 &&
			(result.CoverageEventID-w.lastReported >= 10000 || rebuildCompleted) {
			log.Printf("[usage-aggregate] hourly rebuild progress coverageEventID=%d targetEventID=%d pending=%t", result.CoverageEventID, result.TargetEventID, result.Pending)
			w.lastReported = result.CoverageEventID
		}
		if w.reportedStarted && rebuildCompleted {
			log.Printf("[usage-aggregate] hourly rebuild completed coverageEventID=%d", result.CoverageEventID)
			w.reportedStarted = false
			w.lastReported = 0
		}
		pending = result.Pending
		if result.Processed == 0 || !result.Pending {
			return false
		}
	}
	return pending
}
