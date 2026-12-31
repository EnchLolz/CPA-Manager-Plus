package worker

import (
	"context"
	"sync"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
)

type workerLifecycle struct {
	mu      sync.Mutex
	wg      sync.WaitGroup
	started bool
	stopped bool
}

func (l *workerLifecycle) goRun(ctx context.Context, fn func()) bool {
	if ctx == nil || ctx.Err() != nil {
		return false
	}
	l.mu.Lock()
	if l.stopped || l.started || ctx.Err() != nil {
		l.mu.Unlock()
		return false
	}
	l.started = true
	l.wg.Add(1)
	l.mu.Unlock()
	go func() {
		defer l.wg.Done()
		fn()
	}()
	return true
}

func (l *workerLifecycle) wait() {
	l.mu.Lock()
	l.stopped = true
	l.mu.Unlock()
	l.wg.Wait()
}

const (
	defaultRollupContinuationDelay = 250 * time.Millisecond
	defaultRollupBusyBackoffBase   = 500 * time.Millisecond
	defaultRollupBusyBackoffMax    = 15 * time.Second
	defaultRollupPressureYield     = 500 * time.Millisecond
	defaultRollupMaxPressureDefer  = 5 * time.Second
)

type rollupLoopOptions struct {
	initialDelay       time.Duration
	checkInterval      time.Duration
	continuationDelay  time.Duration
	writePressure      func() bool
	lastRunWasBusy     func() bool
	busyBackoffBase    time.Duration
	busyBackoffMax     time.Duration
	pressureYieldDelay time.Duration
	maxPressureDefer   time.Duration
}

func runRollupLoop(
	ctx context.Context,
	wake <-chan struct{},
	checkInterval time.Duration,
	continuationDelay time.Duration,
	catchUp func(context.Context) bool,
) {
	runRollupLoopWithInitialDelay(ctx, wake, 0, checkInterval, continuationDelay, catchUp)
}

func runRollupLoopWithInitialDelay(
	ctx context.Context,
	wake <-chan struct{},
	initialDelay time.Duration,
	checkInterval time.Duration,
	continuationDelay time.Duration,
	catchUp func(context.Context) bool,
) {
	runRollupLoopWithOptions(ctx, wake, rollupLoopOptions{
		initialDelay:      initialDelay,
		checkInterval:     checkInterval,
		continuationDelay: continuationDelay,
	}, catchUp)
}

func runRollupLoopWithOptions(
	ctx context.Context,
	wake <-chan struct{},
	opts rollupLoopOptions,
	catchUp func(context.Context) bool,
) {
	if ctx == nil || ctx.Err() != nil {
		return
	}
	checkInterval := opts.checkInterval
	if checkInterval <= 0 {
		checkInterval = 30 * time.Second
	}
	continuationDelay := opts.continuationDelay
	if continuationDelay <= 0 {
		continuationDelay = defaultRollupContinuationDelay
	}
	busyBackoffBase := opts.busyBackoffBase
	if busyBackoffBase <= 0 {
		busyBackoffBase = defaultRollupBusyBackoffBase
	}
	busyBackoffMax := opts.busyBackoffMax
	if busyBackoffMax <= 0 {
		busyBackoffMax = defaultRollupBusyBackoffMax
	}
	if busyBackoffMax < busyBackoffBase {
		busyBackoffMax = busyBackoffBase
	}
	pressureYieldDelay := opts.pressureYieldDelay
	if pressureYieldDelay <= 0 {
		pressureYieldDelay = defaultRollupPressureYield
	}
	maxPressureDefer := opts.maxPressureDefer
	if maxPressureDefer <= 0 {
		maxPressureDefer = defaultRollupMaxPressureDefer
	}

	var continuationTimer *time.Timer
	var continuation <-chan time.Time
	stopContinuation := func() {
		if continuationTimer == nil {
			return
		}
		if !continuationTimer.Stop() {
			select {
			case <-continuationTimer.C:
			default:
			}
		}
		continuationTimer = nil
		continuation = nil
	}
	armContinuation := func(d time.Duration) {
		if ctx.Err() != nil {
			return
		}
		if d <= 0 {
			d = time.Millisecond
		}
		stopContinuation()
		continuationTimer = time.NewTimer(d)
		continuation = continuationTimer.C
	}
	defer stopContinuation()

	var (
		earliestNextRun       time.Time
		busyLevel             int
		pressureDeferredSince time.Time
		pendingWake           bool
	)

	run := func() {
		if ctx.Err() != nil {
			return
		}
		now := time.Now()
		if !earliestNextRun.IsZero() && now.Before(earliestNextRun) {
			// Preserve shared BUSY cooldown without resetting the periodic ticker
			// phase; Wake() coalesces as a pending hint until cooldown elapses.
			pendingWake = true
			if continuationTimer == nil {
				armContinuation(time.Until(earliestNextRun))
			}
			return
		}
		stopContinuation()
		if opts.writePressure != nil && opts.writePressure() {
			if pressureDeferredSince.IsZero() {
				pressureDeferredSince = now
			}
			if now.Sub(pressureDeferredSince) < maxPressureDefer {
				pendingWake = true
				remaining := maxPressureDefer - now.Sub(pressureDeferredSince)
				delay := pressureYieldDelay
				if remaining < delay {
					delay = remaining
				}
				armContinuation(delay)
				return
			}
			// Anti-starvation floor reached under sustained high QPS: allow one
			// bounded catch-up cycle, then reset the deferral window.
			pressureDeferredSince = time.Time{}
		} else {
			pressureDeferredSince = time.Time{}
		}

		pendingWake = false
		done, blocked := middleware.BeginBackgroundMutation()
		if blocked {
			armContinuation(continuationDelay)
			return
		}
		hasMore := func() bool {
			defer done()
			return catchUp(ctx)
		}()
		if ctx.Err() != nil {
			return
		}
		if opts.lastRunWasBusy != nil && opts.lastRunWasBusy() {
			busyLevel++
			shift := min(busyLevel-1, 6)
			delay := busyBackoffBase << shift
			if delay > busyBackoffMax || delay <= 0 {
				delay = busyBackoffMax
			}
			earliestNextRun = time.Now().Add(delay)
			if hasMore || pendingWake {
				armContinuation(delay)
			}
			return
		}
		busyLevel = 0
		earliestNextRun = time.Time{}
		if hasMore || pendingWake {
			armContinuation(continuationDelay)
		}
	}
	var (
		delayTimer *time.Timer
		delayC     <-chan time.Time
		ticker     *time.Ticker
		tickC      <-chan time.Time
	)
	if opts.initialDelay > 0 {
		delayTimer = time.NewTimer(opts.initialDelay)
		delayC = delayTimer.C
	} else {
		ticker = time.NewTicker(checkInterval)
		tickC = ticker.C
	}
	defer func() {
		if delayTimer != nil {
			if !delayTimer.Stop() {
				select {
				case <-delayTimer.C:
				default:
				}
			}
		}
		if ticker != nil {
			ticker.Stop()
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return
		case <-delayC:
			delayTimer = nil
			delayC = nil
			if ctx.Err() != nil {
				return
			}
			ticker = time.NewTicker(checkInterval)
			tickC = ticker.C
			run()
		case <-wake:
			run()
		case <-tickC:
			run()
		case <-continuation:
			continuationTimer = nil
			continuation = nil
			run()
		}
	}
}
