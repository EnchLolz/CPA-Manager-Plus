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
	defaultAccountHistoryRollupBatchLimit    = 1000
	defaultAccountHistoryRollupMaxBatches    = 10
	defaultAccountHistoryRollupCheckInterval = 30 * time.Second
)

type AccountHistoryRollupWorker struct {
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

func NewAccountHistoryRollupWorker(store *store.Store) *AccountHistoryRollupWorker {
	return &AccountHistoryRollupWorker{
		store:             store,
		wake:              make(chan struct{}, 1),
		batchLimit:        defaultAccountHistoryRollupBatchLimit,
		maxBatches:        defaultAccountHistoryRollupMaxBatches,
		checkInterval:     defaultAccountHistoryRollupCheckInterval,
		continuationDelay: defaultRollupContinuationDelay,
	}
}
func (w *AccountHistoryRollupWorker) SetInitialDelay(d time.Duration) {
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

func (w *AccountHistoryRollupWorker) SetWritePressureFunc(fn func() bool) {
	if w == nil {
		return
	}
	w.lifecycle.mu.Lock()
	w.writePressure = fn
	w.lifecycle.mu.Unlock()
}

func (w *AccountHistoryRollupWorker) Start(ctx context.Context) {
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

func (w *AccountHistoryRollupWorker) Wait() {
	if w == nil {
		return
	}
	w.lifecycle.wait()
}

func (w *AccountHistoryRollupWorker) HandleUsageEvents(ctx context.Context, _ collectorpkg.RuntimeConfig, events []usage.Event) {
	if w == nil || len(events) == 0 || ctx.Err() != nil {
		return
	}
	w.Wake()
}

func (w *AccountHistoryRollupWorker) Wake() {
	if w == nil {
		return
	}
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *AccountHistoryRollupWorker) loop(ctx context.Context, initialDelay time.Duration, writePressure func() bool) {
	runRollupLoopWithOptions(ctx, w.wake, rollupLoopOptions{
		initialDelay:      initialDelay,
		checkInterval:     w.checkInterval,
		continuationDelay: w.continuationDelay,
		writePressure:     writePressure,
		lastRunWasBusy:    w.lastBusy.Load,
	}, w.catchUp)
}

func (w *AccountHistoryRollupWorker) catchUp(ctx context.Context) bool {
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
		result, err := w.store.CatchUpAccountHistoryRollups(ctx, w.batchLimit, time.Now().UnixMilli())
		if err != nil {
			if sqliteutil.IsBusyError(err) {
				w.lastBusy.Store(true)
				w.busyStreak++
				if w.busyStreak <= maxConsecutiveBusyContinues {
					log.Printf("[usage-rollup] account history catch-up deferred on sqlite busy (consecutive=%d): %v", w.busyStreak, err)
					return true
				}
				log.Printf("[usage-rollup] account history catch-up stalled on sqlite busy (consecutive=%d), backing off until next check interval: %v", w.busyStreak, err)
				return false
			}
			log.Printf("[usage-rollup] account history catch-up failed: %v", err)
			return false
		}
		if result.Processed > 0 || !result.Pending {
			w.busyStreak = 0
		}
		if result.Rebuilt && result.Processed > 0 && !w.reportedStarted {
			log.Printf("[usage-rollup] account history rebuild started batchSize=%d", w.batchLimit)
			w.reportedStarted = true
			w.lastReported = 0
		}
		rebuildCompleted := result.Rebuilt && result.RebuildTargetEventID > 0 && result.LastEventID >= result.RebuildTargetEventID
		if w.reportedStarted && result.Rebuilt && result.Processed > 0 &&
			(result.LastEventID-w.lastReported >= 10000 || rebuildCompleted) {
			log.Printf("[usage-rollup] account history rebuild progress lastEventID=%d pending=%t", result.LastEventID, result.Pending)
			w.lastReported = result.LastEventID
		}
		if w.reportedStarted && rebuildCompleted {
			log.Printf("[usage-rollup] account history rebuild completed lastEventID=%d", result.LastEventID)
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
