package identityreconcile

import (
	"context"
	"sync"
	"time"
)

// DefaultInterval is the periodic interval for identity reconciliation (30 seconds).
const DefaultInterval = 30 * time.Second

// Logger is the logging function type.
type Logger func(format string, args ...any)

// Worker runs the identity reconciliation process on a periodic loop for Embedded Runtime.
type Worker struct {
	service     *Service
	mu          sync.Mutex
	interval    time.Duration
	phaseOffset time.Duration
	logger      Logger

	lastFailed bool
	lastErrMsg string
}

// NewWorker creates a new reconciliation worker.
func NewWorker(service *Service, logger Logger) *Worker {
	if logger == nil {
		logger = func(format string, args ...any) {}
	}
	return &Worker{
		service:  service,
		interval: DefaultInterval,
		logger:   logger,
	}
}

// SetInterval overrides the interval (useful for tests).
func (w *Worker) SetInterval(d time.Duration) {
	if w == nil || d <= 0 {
		return
	}
	w.mu.Lock()
	w.interval = d
	w.mu.Unlock()
}

// SetPeriodicPhaseOffset offsets the recurring periodic ticker phase relative to
// startup without delaying the initial startup reconciliation step.
func (w *Worker) SetPeriodicPhaseOffset(d time.Duration) {
	if w == nil {
		return
	}
	if d < 0 {
		d = 0
	}
	w.mu.Lock()
	w.phaseOffset = d
	w.mu.Unlock()
}

// Run starts the worker loop. It performs an immediate initial run, optionally
// waits phaseOffset before the second run and ticker start, then repeats every interval.
// Canceling ctx exits cleanly.
func (w *Worker) Run(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return
	}

	w.mu.Lock()
	interval := w.interval
	phaseOffset := w.phaseOffset
	w.mu.Unlock()
	if interval <= 0 {
		interval = DefaultInterval
	}

	// Startup immediate run
	w.step(ctx)
	if ctx.Err() != nil {
		return
	}

	if phaseOffset > 0 {
		phaseTimer := time.NewTimer(phaseOffset)
		select {
		case <-ctx.Done():
			if !phaseTimer.Stop() {
				select {
				case <-phaseTimer.C:
				default:
				}
			}
			return
		case <-phaseTimer.C:
		}
		if ctx.Err() != nil {
			return
		}
		w.step(ctx)
		if ctx.Err() != nil {
			return
		}
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.step(ctx)
		}
	}
}

func (w *Worker) step(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}

	_, err := w.service.ReconcileOnce(ctx)
	if err == nil {
		if w.lastFailed {
			w.logger("[identity-reconcile] recovered from reconciliation failure")
			w.lastFailed = false
			w.lastErrMsg = ""
		}
		return
	}

	if ctx.Err() != nil {
		return
	}

	errMsg := err.Error()
	if !w.lastFailed {
		w.logger("[identity-reconcile] reconciliation waiting: %v", err)
		w.lastFailed = true
		w.lastErrMsg = errMsg
	} else if errMsg != w.lastErrMsg {
		w.logger("[identity-reconcile] reconciliation error changed: %v", err)
		w.lastErrMsg = errMsg
	}
	// If same error repeated, do not spam logs
}
