package worker

import (
	"context"
	"log"
	"sync/atomic"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
)

const (
	DefaultCredentialLineageAutoLinkInitialDelay     = 60 * time.Second
	DefaultCredentialLineageAutoLinkStepInterval     = 1 * time.Second
	minCredentialLineageAutoLinkStepInterval         = 500 * time.Millisecond
	maxCredentialLineageAutoLinkStepInterval         = 2 * time.Second
	DefaultCredentialLineageAutoLinkIdlePollInterval = 60 * time.Second
	DefaultCredentialLineageAutoLinkConflictDelay    = 10 * time.Second
	DefaultCredentialLineageAutoLinkRetryBaseDelay   = 5 * time.Second
	DefaultCredentialLineageAutoLinkRetryMaxDelay    = 30 * time.Minute
	DefaultCredentialLineageAutoLinkStepTimeout      = 10 * time.Second
)

// CredentialLineageHistoryStepper advances credential history auto-linking by
// one bounded step. Returning more=false signals that no further work is
// currently queued and the worker should return to slow idle polling.
type CredentialLineageHistoryStepper interface {
	HistoryStep(ctx context.Context) (more bool, err error)
}

// CredentialLineageAutoLinkOptions configures gating and pacing for
// CredentialLineageAutoLinkWorker.
type CredentialLineageAutoLinkOptions struct {
	// Eligible must return (true, nil) only when the installation is an active
	// Managed runtime. When nil, execution is disabled (fail-closed).
	Eligible func(ctx context.Context) (bool, error)
	// ArchiveActive reports whether archive work conflicts with stepping.
	ArchiveActive func(ctx context.Context) (bool, error)
	// BackfillPending reports whether historical usage backfill is still pending.
	BackfillPending func(ctx context.Context) (bool, error)

	InitialDelay     time.Duration
	StepInterval     time.Duration
	IdlePollInterval time.Duration
	ConflictDelay    time.Duration
	RetryBaseDelay   time.Duration
	RetryMaxDelay    time.Duration
	StepTimeout      time.Duration
}

type autoLinkStepOutcome uint8

const (
	autoLinkStepCancelled autoLinkStepOutcome = iota
	autoLinkStepMore
	autoLinkStepIdle
	autoLinkStepIneligible
	autoLinkStepConflict
	autoLinkStepError
)

// CredentialLineageAutoLinkWorker drives incremental 1.x -> v2 credential
// history auto-linking in a single cancellable background loop.
type CredentialLineageAutoLinkWorker struct {
	stepper           CredentialLineageHistoryStepper
	eligible          func(ctx context.Context) (bool, error)
	archiveActive     func(ctx context.Context) (bool, error)
	backfillPending   func(ctx context.Context) (bool, error)
	maintenanceActive func() bool
	beginMutation     func() (done func(), blocked bool)
	holdActivatedChan func() <-chan struct{}

	initialDelay     time.Duration
	stepInterval     time.Duration
	idlePollInterval time.Duration
	conflictDelay    time.Duration
	retryBaseDelay   time.Duration
	retryMaxDelay    time.Duration
	stepTimeout      time.Duration

	wakeCh    chan struct{}
	cancel    context.CancelFunc
	lifecycle workerLifecycle
}

// NewCredentialLineageAutoLinkWorker builds a single-loop background worker
// calling stepper.HistoryStep with bounded step pacing, write admission,
// conflict gating, idle slow polling, and capped exponential failure backoff.
func NewCredentialLineageAutoLinkWorker(stepper CredentialLineageHistoryStepper, opts CredentialLineageAutoLinkOptions) *CredentialLineageAutoLinkWorker {
	initialDelay := opts.InitialDelay
	if initialDelay <= 0 {
		initialDelay = DefaultCredentialLineageAutoLinkInitialDelay
	}
	stepInterval := clampCredentialLineageStepInterval(opts.StepInterval)
	idlePollInterval := opts.IdlePollInterval
	if idlePollInterval <= 0 {
		idlePollInterval = DefaultCredentialLineageAutoLinkIdlePollInterval
	}
	conflictDelay := opts.ConflictDelay
	if conflictDelay <= 0 {
		conflictDelay = DefaultCredentialLineageAutoLinkConflictDelay
	}
	retryBaseDelay := opts.RetryBaseDelay
	if retryBaseDelay <= 0 {
		retryBaseDelay = DefaultCredentialLineageAutoLinkRetryBaseDelay
	}
	retryMaxDelay := opts.RetryMaxDelay
	if retryMaxDelay <= 0 || retryMaxDelay > DefaultCredentialLineageAutoLinkRetryMaxDelay {
		retryMaxDelay = DefaultCredentialLineageAutoLinkRetryMaxDelay
	}
	if retryBaseDelay > retryMaxDelay {
		retryBaseDelay = retryMaxDelay
	}
	stepTimeout := opts.StepTimeout
	if stepTimeout <= 0 || stepTimeout > DefaultCredentialLineageAutoLinkStepTimeout {
		stepTimeout = DefaultCredentialLineageAutoLinkStepTimeout
	}
	return &CredentialLineageAutoLinkWorker{
		stepper:           stepper,
		eligible:          opts.Eligible,
		archiveActive:     opts.ArchiveActive,
		backfillPending:   opts.BackfillPending,
		maintenanceActive: defaultAutoLinkWriteHoldOrMaintenanceActive,
		beginMutation:     middleware.BeginBackgroundMutation,
		holdActivatedChan: middleware.TrialHoldActivatedChan,
		initialDelay:      initialDelay,
		stepInterval:      stepInterval,
		idlePollInterval:  idlePollInterval,
		conflictDelay:     conflictDelay,
		retryBaseDelay:    retryBaseDelay,
		retryMaxDelay:     retryMaxDelay,
		stepTimeout:       stepTimeout,
		wakeCh:            make(chan struct{}, 1),
	}
}

func clampCredentialLineageStepInterval(d time.Duration) time.Duration {
	if d <= 0 {
		return DefaultCredentialLineageAutoLinkStepInterval
	}
	if d < minCredentialLineageAutoLinkStepInterval {
		return minCredentialLineageAutoLinkStepInterval
	}
	if d > maxCredentialLineageAutoLinkStepInterval {
		return maxCredentialLineageAutoLinkStepInterval
	}
	return d
}

func defaultAutoLinkWriteHoldOrMaintenanceActive() bool {
	return middleware.IsProcessWriteHoldActive() ||
		middleware.DatabaseMaintenanceOwnsWriteAuthority() ||
		middleware.SelfUpdateOwnsWriteAuthority()
}

// Start launches the worker loop once for ctx. Repeated calls or calls after
// Stop/Wait are no-ops.
func (w *CredentialLineageAutoLinkWorker) Start(ctx context.Context) {
	if w == nil || w.stepper == nil || ctx == nil || ctx.Err() != nil {
		return
	}
	w.lifecycle.mu.Lock()
	if w.lifecycle.stopped || w.lifecycle.started || ctx.Err() != nil {
		w.lifecycle.mu.Unlock()
		return
	}
	workerCtx, cancel := context.WithCancel(ctx)
	w.cancel = cancel
	w.lifecycle.started = true
	w.lifecycle.wg.Add(1)
	w.lifecycle.mu.Unlock()
	go func() {
		defer w.lifecycle.wg.Done()
		defer cancel()
		w.run(workerCtx)
	}()
}

// Stop cancels the worker loop without blocking.
func (w *CredentialLineageAutoLinkWorker) Stop() {
	if w == nil {
		return
	}
	w.lifecycle.mu.Lock()
	w.lifecycle.stopped = true
	cancel := w.cancel
	w.lifecycle.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Wait stops the worker loop and waits for any in-flight step to drain.
func (w *CredentialLineageAutoLinkWorker) Wait() {
	if w == nil {
		return
	}
	w.Stop()
	w.lifecycle.wg.Wait()
}

// Wake requests a prompt re-check when the worker is in its initial delay or
// idle slow-poll wait. It never bypasses active step pacing, conflict gating,
// or failure backoff.
func (w *CredentialLineageAutoLinkWorker) Wake() {
	if w == nil || w.wakeCh == nil {
		return
	}
	select {
	case w.wakeCh <- struct{}{}:
	default:
	}
}

func (w *CredentialLineageAutoLinkWorker) run(ctx context.Context) {
	if w.initialDelay > 0 && !waitForContextOrWake(ctx, w.initialDelay, w.wakeCh) {
		return
	}
	failures := 0
	for ctx.Err() == nil {
		outcome, err := w.runStep(ctx)
		var (
			delay    time.Duration
			wakeable bool
		)
		switch outcome {
		case autoLinkStepCancelled:
			return
		case autoLinkStepMore:
			failures = 0
			delay = w.stepInterval
		case autoLinkStepIdle:
			failures = 0
			delay = w.idlePollInterval
			wakeable = true
		case autoLinkStepIneligible:
			delay = w.idlePollInterval
			wakeable = true
		case autoLinkStepConflict:
			delay = w.conflictDelay
		case autoLinkStepError:
			failures++
			delay = w.retryDelay(failures)
			log.Printf("[credential-lineage-autolink] step failed (attempt=%d retry_in=%s): %v", failures, delay, err)
		}
		if wakeable {
			if !waitForContextOrWake(ctx, delay, w.wakeCh) {
				return
			}
			continue
		}
		if !waitForContextDelay(ctx, delay) {
			return
		}
	}
}

func (w *CredentialLineageAutoLinkWorker) runStep(ctx context.Context) (autoLinkStepOutcome, error) {
	if ctx.Err() != nil {
		return autoLinkStepCancelled, nil
	}
	if w.eligible == nil {
		return autoLinkStepIneligible, nil
	}

	stepTimeout := w.stepTimeout
	if stepTimeout <= 0 {
		stepTimeout = DefaultCredentialLineageAutoLinkStepTimeout
	}
	checkCtx, cancelCheck := context.WithTimeout(ctx, stepTimeout)
	ok, err := w.eligible(checkCtx)
	cancelCheck()
	if err != nil {
		if ctx.Err() != nil {
			return autoLinkStepCancelled, nil
		}
		return autoLinkStepError, err
	}
	if !ok {
		return autoLinkStepIneligible, nil
	}
	if w.isWriteHoldOrMaintenanceActive() {
		return autoLinkStepConflict, nil
	}

	beginMutation := w.beginMutation
	if beginMutation == nil {
		beginMutation = middleware.BeginBackgroundMutation
	}
	done, blocked := beginMutation()
	if blocked {
		return autoLinkStepConflict, nil
	}
	defer done()

	// Re-check after write admission to close the window where a maintenance or
	// self-update lease was acquired between the pre-check and admission.
	if w.isWriteHoldOrMaintenanceActive() {
		return autoLinkStepConflict, nil
	}

	stepCtx, cancelStep := context.WithTimeout(ctx, stepTimeout)
	defer cancelStep()

	var holdCancelled atomic.Bool
	var holdCh <-chan struct{}
	if w.holdActivatedChan != nil {
		holdCh = w.holdActivatedChan()
	}
	stopWatch := make(chan struct{})
	watchDone := make(chan struct{})
	if holdCh != nil {
		go func() {
			defer close(watchDone)
			select {
			case <-holdCh:
				holdCancelled.Store(true)
				cancelStep()
			case <-stopWatch:
			}
		}()
	} else {
		close(watchDone)
	}
	defer func() {
		close(stopWatch)
		<-watchDone
	}()

	if w.backfillPending != nil {
		pending, backfillErr := w.backfillPending(stepCtx)
		if backfillErr != nil {
			if ctx.Err() != nil {
				return autoLinkStepCancelled, nil
			}
			if holdCancelled.Load() || w.isWriteHoldOrMaintenanceActive() {
				return autoLinkStepConflict, nil
			}
			return autoLinkStepError, backfillErr
		}
		if pending {
			return autoLinkStepConflict, nil
		}
	}
	if w.archiveActive != nil {
		active, archiveErr := w.archiveActive(stepCtx)
		if archiveErr != nil {
			if ctx.Err() != nil {
				return autoLinkStepCancelled, nil
			}
			if holdCancelled.Load() || w.isWriteHoldOrMaintenanceActive() {
				return autoLinkStepConflict, nil
			}
			return autoLinkStepError, archiveErr
		}
		if active {
			return autoLinkStepConflict, nil
		}
	}
	if holdCancelled.Load() || w.isWriteHoldOrMaintenanceActive() {
		return autoLinkStepConflict, nil
	}

	more, stepErr := w.stepper.HistoryStep(stepCtx)
	if stepErr != nil {
		if ctx.Err() != nil {
			return autoLinkStepCancelled, nil
		}
		if holdCancelled.Load() || w.isWriteHoldOrMaintenanceActive() {
			return autoLinkStepConflict, nil
		}
		return autoLinkStepError, stepErr
	}
	if more {
		return autoLinkStepMore, nil
	}
	return autoLinkStepIdle, nil
}

func (w *CredentialLineageAutoLinkWorker) isWriteHoldOrMaintenanceActive() bool {
	if w.maintenanceActive != nil {
		return w.maintenanceActive()
	}
	return defaultAutoLinkWriteHoldOrMaintenanceActive()
}

func (w *CredentialLineageAutoLinkWorker) retryDelay(failures int) time.Duration {
	base := w.retryBaseDelay
	if base <= 0 {
		base = DefaultCredentialLineageAutoLinkRetryBaseDelay
	}
	maxDelay := w.retryMaxDelay
	if maxDelay <= 0 || maxDelay > DefaultCredentialLineageAutoLinkRetryMaxDelay {
		maxDelay = DefaultCredentialLineageAutoLinkRetryMaxDelay
	}
	if base >= maxDelay {
		return maxDelay
	}
	delay := base
	for i := 1; i < failures; i++ {
		if delay >= maxDelay/2 {
			return maxDelay
		}
		delay *= 2
	}
	return delay
}

func waitForContextOrWake(ctx context.Context, d time.Duration, wake <-chan struct{}) bool {
	if ctx != nil && ctx.Err() != nil {
		return false
	}
	if d <= 0 {
		return true
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-wake:
		return ctx.Err() == nil
	case <-timer.C:
		return ctx.Err() == nil
	}
}
