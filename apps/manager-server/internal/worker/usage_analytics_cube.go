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
	defaultUsageAnalyticsCubeBatchLimit    = 1000
	defaultUsageAnalyticsCubeMaxBatches    = 10
	defaultUsageAnalyticsCubeCheckInterval = 30 * time.Second
)

type UsageAnalyticsCubeWorker struct {
	store              *store.Store
	wake               chan struct{}
	running            int32
	batchLimit         int
	maxBatches         int
	checkInterval      time.Duration
	continuationDelay  time.Duration
	initialDelay       time.Duration
	writePressure      func() bool
	busyStreak         int
	lastBusy           atomic.Bool
	classificationDone bool
	reportedStarted    bool
	lastReported       int64
	lifecycle          workerLifecycle
}

func NewUsageAnalyticsCubeWorker(store *store.Store) *UsageAnalyticsCubeWorker {
	return &UsageAnalyticsCubeWorker{
		store:             store,
		wake:              make(chan struct{}, 1),
		batchLimit:        defaultUsageAnalyticsCubeBatchLimit,
		maxBatches:        defaultUsageAnalyticsCubeMaxBatches,
		checkInterval:     defaultUsageAnalyticsCubeCheckInterval,
		continuationDelay: defaultRollupContinuationDelay,
	}
}

func (w *UsageAnalyticsCubeWorker) SetInitialDelay(d time.Duration) {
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

func (w *UsageAnalyticsCubeWorker) SetWritePressureFunc(fn func() bool) {
	if w == nil {
		return
	}
	w.lifecycle.mu.Lock()
	w.writePressure = fn
	w.lifecycle.mu.Unlock()
}

func (w *UsageAnalyticsCubeWorker) Start(ctx context.Context) {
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

func (w *UsageAnalyticsCubeWorker) Wait() {
	if w == nil {
		return
	}
	w.lifecycle.wait()
}

func (w *UsageAnalyticsCubeWorker) HandleUsageEvents(ctx context.Context, _ collectorpkg.RuntimeConfig, events []usage.Event) {
	if w == nil || len(events) == 0 || ctx.Err() != nil {
		return
	}
	w.Wake()
}

func (w *UsageAnalyticsCubeWorker) Wake() {
	if w == nil {
		return
	}
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *UsageAnalyticsCubeWorker) loop(ctx context.Context, initialDelay time.Duration, writePressure func() bool) {
	runRollupLoopWithOptions(ctx, w.wake, rollupLoopOptions{
		initialDelay:      initialDelay,
		checkInterval:     w.checkInterval,
		continuationDelay: w.continuationDelay,
		writePressure:     writePressure,
		lastRunWasBusy:    w.lastBusy.Load,
	}, w.catchUp)
}

func (w *UsageAnalyticsCubeWorker) catchUp(ctx context.Context) bool {
	if !atomic.CompareAndSwapInt32(&w.running, 0, 1) {
		return false
	}
	defer atomic.StoreInt32(&w.running, 0)
	w.lastBusy.Store(false)

	pending := false
	batchesUsed := 0

	// Run bounded historical classification backfill before or alongside cube
	// catch-up without blocking server startup. Once caught up, new rows are
	// classified on ingest and idle checks advance only by primary-key cursor.
	classificationPending := false
	if !w.classificationDone {
		for batchesUsed < w.maxBatches {
			if ctx.Err() != nil {
				return false
			}
			batchesUsed++
			result, err := w.store.BackfillUsageClassification(ctx, w.batchLimit)
			if err != nil {
				if sqliteutil.IsBusyError(err) {
					w.lastBusy.Store(true)
					w.busyStreak++
					if w.busyStreak <= maxConsecutiveBusyContinues {
						log.Printf("[usage-cube] classification backfill deferred on sqlite busy (consecutive=%d): %v", w.busyStreak, err)
						return true
					}
					log.Printf("[usage-cube] classification backfill stalled on sqlite busy (consecutive=%d), backing off until next check interval: %v", w.busyStreak, err)
					return false
				}
				log.Printf("[usage-cube] classification backfill failed: %v", err)
				break
			}
			if result.Scanned > 0 || !result.Pending {
				w.busyStreak = 0
			}
			if !result.Pending {
				w.classificationDone = true
				classificationPending = false
				break
			}
			classificationPending = true
		}
	}
	pending = classificationPending

	for batchesUsed < w.maxBatches {
		if ctx.Err() != nil {
			return false
		}
		batchesUsed++
		nowMS := time.Now().UnixMilli()
		result, err := w.store.CatchUpUsageAnalyticsCube(ctx, w.batchLimit, nowMS)
		if err != nil {
			if sqliteutil.IsBusyError(err) {
				w.lastBusy.Store(true)
				w.busyStreak++
				if w.busyStreak <= maxConsecutiveBusyContinues {
					log.Printf("[usage-cube] analytics cube catch-up deferred on sqlite busy (consecutive=%d): %v", w.busyStreak, err)
					return true
				}
				log.Printf("[usage-cube] analytics cube catch-up stalled on sqlite busy (consecutive=%d), backing off until next check interval: %v", w.busyStreak, err)
				return false
			}
			log.Printf("[usage-cube] analytics cube catch-up failed: %v", err)
			if recordErr := w.store.RecordUsageAnalyticsCubeFailure(ctx, err, nowMS); recordErr != nil && ctx.Err() == nil {
				log.Printf("[usage-cube] record analytics cube catch-up failure: %v", recordErr)
			}
			return false
		}
		if result.Processed > 0 || result.ContinueSoon || !result.Pending {
			w.busyStreak = 0
		}
		if result.Rebuilt && !w.reportedStarted {
			log.Printf("[usage-cube] analytics cube rebuild started targetEventID=%d batchSize=%d", result.TargetEventID, w.batchLimit)
			w.reportedStarted = true
			w.lastReported = 0
		}
		rebuildCompleted := result.Rebuilt &&
			((result.TargetEventID > 0 && result.CoverageEventID >= result.TargetEventID) ||
				(result.TargetEventID == 0 && !result.Pending && !result.ContinueSoon))
		if w.reportedStarted && result.Rebuilt && result.Processed > 0 &&
			(result.CoverageEventID-w.lastReported >= 10000 || rebuildCompleted) {
			log.Printf("[usage-cube] analytics cube rebuild progress coverageEventID=%d targetEventID=%d pending=%t", result.CoverageEventID, result.TargetEventID, result.Pending)
			w.lastReported = result.CoverageEventID
		}
		if w.reportedStarted && rebuildCompleted {
			log.Printf("[usage-cube] analytics cube rebuild completed coverageEventID=%d", result.CoverageEventID)
			w.reportedStarted = false
			w.lastReported = 0
		}
		pending = pending || (result.Pending && (result.Processed > 0 || result.ContinueSoon))
		if (result.Processed == 0 && !result.ContinueSoon) || !result.Pending {
			return pending
		}
	}
	return pending
}
