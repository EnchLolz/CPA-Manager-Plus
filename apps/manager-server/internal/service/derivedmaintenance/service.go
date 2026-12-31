package derivedmaintenance

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/collector"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/sqliteutil"
	sqlite3 "modernc.org/sqlite/lib"
)

const (
	DefaultStartupDelay    = 5 * time.Second
	defaultWaitBudget      = 15 * time.Second
	defaultStepBudget      = 2 * time.Minute
	minAutoRetentionBudget = 20 * time.Second
	minStepDDLHeadroom     = 2 * time.Second
	mib                    = 1024 * 1024
)

type Status struct {
	sqliterepo.DerivedMaintenanceStatus
	Execution Execution `json:"execution"`
}

type Execution struct {
	OperationID         string `json:"operationId"`
	State               string `json:"state"`
	Mode                string `json:"mode,omitempty"`
	Eligibility         string `json:"eligibility"`
	OnlineEligibleCount int    `json:"onlineEligibleCount"`
	OfflineOnlyCount    int    `json:"offlineOnlyCount"`
	DBSizeBytes         int64  `json:"dbSizeBytes"`
	WALSizeBytes        int64  `json:"walSizeBytes"`
	DiskSpaceOK         bool   `json:"diskSpaceOk"`
	SubscribeGapWarning bool   `json:"subscribeGapWarning"`
	TotalSteps          int    `json:"totalSteps"`
	CompletedSteps      int    `json:"completedSteps"`
	CurrentStepKind     string `json:"currentStepKind"`
	CanStart            bool   `json:"canStart"`
	CanCancel           bool   `json:"canCancel"`
	CancelRequested     bool   `json:"cancelRequested"`
	BlockedReasonCode   string `json:"blockedReasonCode"`
	LastErrorCode       string `json:"lastErrorCode"`
	StartedAtMS         int64  `json:"startedAtMs"`
	UpdatedAtMS         int64  `json:"updatedAtMs"`
	FinishedAtMS        int64  `json:"finishedAtMs"`
}

type Collector interface {
	MaintenanceSafetyInfo() collector.MaintenanceSafetyInfo
	QuiesceForTrialHold(context.Context) error
	WaitPostHoldDrain(context.Context) error
}

type Options struct {
	DB                  *sql.DB
	DBPath              string
	Collector           Collector
	ArchiveActive       func(context.Context) (bool, error)
	StartupDelay        time.Duration
	AwaitRecovery       bool
	RequireStartupReady bool
}

type Service struct {
	opts Options
	ctx  context.Context
	stop context.CancelFunc
	wake chan struct{}
	wg   sync.WaitGroup

	mu                sync.Mutex
	startupReady      atomic.Bool
	awaitRecovery     atomic.Bool
	closing           bool
	sequence          uint64
	active            *operation
	previous          Execution
	failedFingerprint [32]byte
	failedCode        string

	// Replaceable only by package tests, before scheduling work.
	freeBytes  func(string) (uint64, error)
	prepare    func(context.Context, *sql.DB, string) error
	waitBudget time.Duration
}

type operation struct {
	status  Status
	stop    context.CancelCauseFunc
	control context.Context
}

var (
	errCancelled = errors.New("cancelled")
	errPreempted = errors.New("preempted_by_self_update")
)

func New(parent context.Context, opts Options) *Service {
	ctx, cancel := context.WithCancel(parent)
	s := &Service{opts: opts, ctx: ctx, stop: cancel, wake: make(chan struct{}, 1),
		freeBytes: availableBytes, prepare: sqliterepo.PrepareSingleDerivedIndex, waitBudget: defaultWaitBudget}
	s.awaitRecovery.Store(opts.AwaitRecovery)
	s.wg.Add(1)
	go s.schedule()
	return s
}

// StartupReady enables automatic evaluation once startup workers are wired.
func (s *Service) StartupReady() {
	if s == nil || !s.startupReady.CompareAndSwap(false, true) {
		return
	}
	if !s.awaitRecovery.Load() {
		s.wakeScheduler()
	}
}

// RecoverySettled is called only after Launcher and local reconciliation finish.
func (s *Service) RecoverySettled() {
	if s.awaitRecovery.Swap(false) && s.startupReady.Load() {
		s.wakeScheduler()
	}
}

func (s *Service) wakeScheduler() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Service) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.closing = true
	s.stop()
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *Service) schedule() {
	defer s.wg.Done()
	select {
	case <-s.ctx.Done():
		return
	case <-s.wake:
	}
	timer := time.NewTimer(s.opts.StartupDelay)
	defer timer.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-timer.C:
		}
		probe, cancel := context.WithTimeout(s.ctx, s.waitBudget)
		_, _, _, _ = s.start(probe, "auto", false)
		cancel()
		timer.Reset(30 * time.Second)
	}
}

func (s *Service) Status(ctx context.Context) (Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active != nil {
		return s.active.snapshot(), nil
	}
	status, _, err := s.inspect(ctx)
	return status, err
}

func (op *operation) snapshot() Status {
	status := op.status
	if op.control.Err() != nil {
		status.Execution.State = "pausing"
		status.Execution.CancelRequested = true
		status.Execution.CanCancel = false
	}
	return status
}

func (s *Service) Run(ctx context.Context, acknowledge bool) (Status, int, string, error) {
	return s.start(ctx, "manual", acknowledge)
}

func (s *Service) start(ctx context.Context, mode string, acknowledge bool) (Status, int, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active != nil {
		return s.active.snapshot(), http.StatusAccepted, "", nil
	}
	status, names, err := s.inspect(ctx)
	if err != nil {
		return status, 0, "", err
	}
	x := &status.Execution
	if !status.Required {
		return status, http.StatusOK, "", nil
	}
	if s.closing || s.ctx.Err() != nil || ctx.Err() != nil {
		return status, 0, "", errors.New("database maintenance is unavailable")
	}
	if mode == "auto" && !s.autoEligible(*x, names) {
		return status, http.StatusOK, "", nil
	}
	switch x.BlockedReasonCode {
	case "startup_write_freeze", "insufficient_disk_space":
		return status, http.StatusUnprocessableEntity, x.BlockedReasonCode, nil
	case "self_update_active", "archive_active", "historical_backfill_active":
		return status, http.StatusConflict, x.BlockedReasonCode, nil
	}
	if len(names) == 0 {
		return status, http.StatusUnprocessableEntity, "offline_maintenance_required", nil
	}
	if x.SubscribeGapWarning && !acknowledge {
		return status, http.StatusConflict, "subscribe_gap_ack_required", nil
	}
	control, stop := context.WithCancelCause(s.ctx)
	lease, ok := middleware.TryAcquireDatabaseMaintenance(func() { stop(errPreempted) })
	if !ok {
		stop(nil)
		x.BlockedReasonCode, x.CanStart = "self_update_active", false
		return status, http.StatusConflict, "self_update_active", nil
	}
	info := s.safetyInfo()
	x.SubscribeGapWarning = info.Running && info.Mode == "subscribe"
	if (mode == "auto" && !collectorAutoSafe(info)) || (x.SubscribeGapWarning && !acknowledge) {
		stop(nil)
		lease.Release()
		x.Eligibility, x.State = "manual_recommended", "idle"
		if x.SubscribeGapWarning {
			x.BlockedReasonCode = "subscribe_mode"
			return status, http.StatusConflict, "subscribe_gap_ack_required", nil
		}
		return status, http.StatusOK, "", nil
	}
	if mode == "manual" {
		s.failedFingerprint, s.failedCode = [32]byte{}, ""
	}
	s.sequence++
	now := time.Now()
	x.OperationID = fmt.Sprintf("dm-%x-%x", now.UnixNano(), s.sequence)
	x.State, x.Mode = "running", mode
	x.TotalSteps, x.CompletedSteps = len(names), 0
	x.CurrentStepKind = "query_index"
	x.CanStart, x.CanCancel, x.CancelRequested = false, true, false
	x.BlockedReasonCode, x.LastErrorCode = "", ""
	x.StartedAtMS, x.UpdatedAtMS, x.FinishedAtMS = now.UnixMilli(), now.UnixMilli(), 0
	op := &operation{status: status, stop: stop, control: control}
	s.active = op
	s.wg.Add(1)
	go s.run(op, lease, names, acknowledge)
	return op.snapshot(), http.StatusAccepted, "", nil
}

func (s *Service) Cancel(ctx context.Context, operationID string) (Status, int, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if op := s.active; op != nil {
		if op.status.Execution.OperationID != operationID {
			return op.snapshot(), http.StatusConflict, "operation_mismatch", nil
		}
		op.stop(errCancelled)
		op.status.Execution.UpdatedAtMS = time.Now().UnixMilli()
		return op.snapshot(), http.StatusAccepted, "", nil
	}
	status, _, err := s.inspect(ctx)
	return status, http.StatusConflict, "operation_mismatch", err
}

func (s *Service) inspect(ctx context.Context) (Status, []string, error) {
	plan, err := sqliterepo.ReadDerivedMaintenancePlan(ctx, s.opts.DB)
	if err != nil {
		return Status{}, nil, err
	}
	status := Status{DerivedMaintenanceStatus: plan.Status, Execution: s.previous}
	x := &status.Execution
	x.OnlineEligibleCount, x.OfflineOnlyCount = len(plan.OnlineIndexes), plan.OfflineOnlyCount
	x.DBSizeBytes, x.WALSizeBytes, x.DiskSpaceOK = s.diskSpace()
	info := s.safetyInfo()
	x.SubscribeGapWarning = info.Running && info.Mode == "subscribe"
	if x.State == "" {
		x.State = "idle"
	}
	x.Eligibility = "manual_recommended"
	x.BlockedReasonCode = ""
	x.CanStart, x.CanCancel = false, false
	if !status.Required {
		x.Eligibility = "auto"
		return status, plan.OnlineIndexes, nil
	}
	x.BlockedReasonCode, err = s.conflict(ctx)
	if err != nil {
		return Status{}, nil, err
	}
	if x.BlockedReasonCode == "" && !x.DiskSpaceOK {
		x.BlockedReasonCode = "insufficient_disk_space"
	}
	x.CanStart = len(plan.OnlineIndexes) > 0 && x.BlockedReasonCode == "" && !s.closing && s.ctx.Err() == nil
	if x.BlockedReasonCode == "" {
		switch {
		case plan.OfflineOnlyCount > 0:
			x.BlockedReasonCode = "offline_only_items"
		case x.SubscribeGapWarning:
			x.BlockedReasonCode = "subscribe_mode"
		case info.PendingReceipts > 0:
			x.BlockedReasonCode = "pending_receipts"
		case collectorRetentionTooShort(info):
			x.BlockedReasonCode = "retention_budget_too_short"
		case !collectorAutoSafe(info):
			x.BlockedReasonCode = "retention_unverified"
		}
	}
	if x.LastErrorCode == "" && s.failedCode != "" && s.failedFingerprint == fingerprint(plan.OnlineIndexes) {
		x.LastErrorCode = s.failedCode
	}
	switch {
	case len(plan.OnlineIndexes) == 0:
		x.Eligibility, x.State = "offline_only", "offline_only"
	case s.autoEligible(*x, plan.OnlineIndexes):
		x.Eligibility = "auto"
		if x.State == "idle" {
			x.State = "auto_pending"
			x.TotalSteps = len(plan.OnlineIndexes)
		}
	}
	return status, plan.OnlineIndexes, nil
}

func (s *Service) autoEligible(x Execution, names []string) bool {
	return len(names) != 0 && x.OfflineOnlyCount == 0 && x.DBSizeBytes < 256*mib && x.WALSizeBytes < 256*mib-x.DBSizeBytes &&
		x.DiskSpaceOK && x.BlockedReasonCode == "" && (s.failedCode == "" || s.failedFingerprint != fingerprint(names))
}

// Names are sorted by the repository; each completed step leaves a sorted suffix.
func fingerprint(names []string) [32]byte { return sha256.Sum256([]byte(strings.Join(names, "\x00"))) }

func collectorRetentionTooShort(info collector.MaintenanceSafetyInfo) bool {
	if !info.Running || (info.Mode != "http" && info.Mode != "resp") || !info.RetentionVerified {
		return false
	}
	return time.Duration(info.RetentionBudgetMS)*time.Millisecond < minAutoRetentionBudget
}

func collectorAutoSafe(info collector.MaintenanceSafetyInfo) bool {
	return info.PendingReceipts == 0 && (!info.Running || ((info.Mode == "http" || info.Mode == "resp") && info.RetentionVerified && time.Duration(info.RetentionBudgetMS)*time.Millisecond >= minAutoRetentionBudget))
}

func autoStepHoldBudget(info collector.MaintenanceSafetyInfo) time.Duration {
	if !info.Running || (info.Mode != "http" && info.Mode != "resp") {
		return defaultStepBudget
	}
	budget := time.Duration(info.RetentionBudgetMS) * time.Millisecond
	if !info.RetentionVerified || budget < minAutoRetentionBudget || info.LowWaterAt.IsZero() {
		return 0
	}
	queueAge := max(time.Duration(0), time.Since(info.LowWaterAt))
	effectiveRemaining := budget - queueAge
	if effectiveRemaining <= 0 {
		return 0
	}
	// Keep 40% of remaining budget as headroom for rollback and post-release drain.
	allowed := (effectiveRemaining * 60) / 100
	if allowed < minStepDDLHeadroom*2 {
		return 0
	}
	if allowed > defaultStepBudget {
		return defaultStepBudget
	}
	return allowed
}

func (s *Service) safetyInfo() collector.MaintenanceSafetyInfo {
	if s.opts.Collector == nil {
		return collector.MaintenanceSafetyInfo{Mode: "none"}
	}
	return s.opts.Collector.MaintenanceSafetyInfo()
}

func (s *Service) conflict(ctx context.Context) (string, error) {
	if middleware.IsProcessStartupWriteFreezeActive() || (s.opts.RequireStartupReady && !s.startupReady.Load()) {
		return "startup_write_freeze", nil
	}
	if s.awaitRecovery.Load() || middleware.IsProcessSelfUpdateHoldActive() || middleware.SelfUpdateOwnsWriteAuthority() {
		return "self_update_active", nil
	}
	if s.opts.ArchiveActive != nil {
		active, err := s.opts.ArchiveActive(ctx)
		if active || err != nil {
			return "archive_active", err
		}
	}
	pending, err := sqliterepo.HistoricalBackfillPending(ctx, s.opts.DB)
	if pending || err != nil {
		return "historical_backfill_active", err
	}
	return "", nil
}

func (s *Service) run(op *operation, lease middleware.WriteAuthorityLease, names []string, acknowledge bool) {
	defer s.wg.Done()
	remaining := names
	code, blocked := "", ""
	defer func() {
		lease.Release()
		s.mu.Lock()
		defer s.mu.Unlock()
		x := &op.status.Execution
		if len(remaining) != 0 {
			if cause := context.Cause(op.control); cause != nil {
				code = "cancelled"
				if errors.Is(cause, errPreempted) {
					code = "preempted_by_self_update"
				}
			}
			if code == "" {
				code = "step_failed"
			}
		}
		x.State = "completed"
		if code != "" {
			x.State = "failed"
			s.failedFingerprint, s.failedCode = fingerprint(remaining), code
		}
		x.CancelRequested = op.control.Err() != nil
		x.CanCancel, x.CurrentStepKind = false, ""
		x.LastErrorCode, x.BlockedReasonCode = code, blocked
		x.FinishedAtMS = time.Now().UnixMilli()
		x.UpdatedAtMS = x.FinishedAtMS
		s.previous, s.active = *x, nil
		op.stop(nil)
	}()

	s.mu.Lock()
	runMode := op.status.Execution.Mode
	s.mu.Unlock()
	if runMode == "auto" && s.opts.Collector != nil {
		preInfo := s.safetyInfo()
		if preInfo.Running && (preInfo.Mode == "http" || preInfo.Mode == "resp") {
			budget := time.Duration(preInfo.RetentionBudgetMS) * time.Millisecond
			needFresh := preInfo.LowWaterAt.IsZero() || time.Since(preInfo.LowWaterAt) > budget/5
			if needFresh {
				s.setStep(op, "draining_queue")
				drain, cancel := context.WithTimeout(op.control, s.waitBudget)
				var err error
				if freshWaiter, ok := s.opts.Collector.(interface{ WaitFreshLowWater(context.Context) error }); ok {
					err = freshWaiter.WaitFreshLowWater(drain)
				} else {
					err = s.opts.Collector.WaitPostHoldDrain(drain)
				}
				cancel()
				if err != nil {
					code = "collector_backlog_deferred"
					return
				}
			}
		}
	}
	for len(remaining) != 0 && op.control.Err() == nil {
		s.setStep(op, "query_index")
		if !lease.SetMaintenanceHold(true) {
			code, blocked = "preempted_by_self_update", "self_update_active"
			return
		}
		code, blocked = s.runStep(op, lease, remaining[0], acknowledge)
		lease.SetMaintenanceHold(false)
		if code != "" {
			return
		}
		remaining = remaining[1:]
		s.mu.Lock()
		op.status.Execution.CompletedSteps++
		op.status.Execution.OnlineEligibleCount--
		op.status.Execution.UpdatedAtMS = time.Now().UnixMilli()
		s.mu.Unlock()
		if len(remaining) == 0 || op.control.Err() != nil {
			return
		}
		s.setStep(op, "draining_queue")
		if s.opts.Collector != nil {
			drain, cancel := context.WithTimeout(op.control, s.waitBudget)
			err := s.opts.Collector.WaitPostHoldDrain(drain)
			cancel()
			if err != nil {
				code = "collector_backlog_deferred"
				return
			}
		}
	}
}

func (s *Service) setStep(op *operation, kind string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op.status.Execution.CurrentStepKind = kind
	op.status.Execution.UpdatedAtMS = time.Now().UnixMilli()
}

func (s *Service) runStep(op *operation, lease middleware.WriteAuthorityLease, index string, acknowledge bool) (code, blocked string) {
	s.mu.Lock()
	mode := op.status.Execution.Mode
	s.mu.Unlock()
	initialInfo := s.safetyInfo()
	stepHoldBudget := defaultStepBudget
	if mode == "auto" {
		if collectorRetentionTooShort(initialInfo) {
			return "collector_backlog_deferred", "retention_budget_too_short"
		}
		if !collectorAutoSafe(initialInfo) {
			return "collector_backlog_deferred", "retention_unverified"
		}
		stepHoldBudget = autoStepHoldBudget(initialInfo)
		if stepHoldBudget < minStepDDLHeadroom {
			return "collector_backlog_deferred", "retention_budget_too_short"
		}
	}
	holdDeadline := time.Now().Add(stepHoldBudget)
	probeBudget := s.waitBudget
	if remaining := time.Until(holdDeadline); remaining < probeBudget {
		probeBudget = remaining
	}
	if probeBudget <= 0 {
		return "quiesce_timeout", ""
	}
	probe, cancel := context.WithTimeout(op.control, probeBudget)
	defer cancel()
	if err := middleware.WaitOtherInflightMutations(probe); err != nil {
		return "quiesce_timeout", ""
	}
	if s.opts.Collector != nil {
		if err := s.opts.Collector.QuiesceForTrialHold(probe); err != nil {
			if s.safetyInfo().PendingReceipts > 0 {
				return "collector_backlog_deferred", "pending_receipts"
			}
			return "quiesce_timeout", ""
		}
	}
	blocked, err := s.conflict(probe)
	if err != nil || blocked != "" {
		return "step_failed", blocked
	}
	dbSize, walSize, diskOK := s.diskSpace()
	info := s.safetyInfo()
	s.mu.Lock()
	x := &op.status.Execution
	x.DBSizeBytes, x.WALSizeBytes, x.DiskSpaceOK = dbSize, walSize, diskOK
	x.SubscribeGapWarning = info.Running && info.Mode == "subscribe"
	subscribe := x.SubscribeGapWarning
	s.mu.Unlock()
	if !diskOK {
		return "disk_full", "insufficient_disk_space"
	}
	if info.PendingReceipts != 0 {
		return "collector_backlog_deferred", "pending_receipts"
	}
	if subscribe && !acknowledge {
		return "collector_backlog_deferred", "subscribe_mode"
	}
	if mode == "auto" {
		if collectorRetentionTooShort(info) {
			return "collector_backlog_deferred", "retention_budget_too_short"
		}
		if !collectorAutoSafe(info) {
			return "collector_backlog_deferred", "retention_unverified"
		}
	}
	if !lease.AdmitMaintenanceStep(probe) {
		return "quiesce_timeout", ""
	}
	ddlBudget := defaultStepBudget
	if mode == "auto" && info.Running {
		ddlBudget = time.Until(holdDeadline)
		if refreshedCap := (time.Duration(info.RetentionBudgetMS) * time.Millisecond * 60) / 100; refreshedCap < ddlBudget {
			ddlBudget = refreshedCap
		}
		if ddlBudget < minStepDDLHeadroom {
			return "quiesce_timeout", ""
		}
	}
	// A request to pause never cancels an admitted index transaction. Only the
	// service lifecycle and step deadline can interrupt SQLite execution.
	stepCtx, stopStep := context.WithTimeout(s.ctx, ddlBudget)
	defer stopStep()
	if err := s.prepare(stepCtx, s.opts.DB, index); err != nil {
		var sqliteErr interface{ Code() int }
		if errors.As(err, &sqliteErr) && sqliteErr.Code()&0xff == sqlite3.SQLITE_FULL {
			return "disk_full", ""
		}
		if sqliteutil.IsBusyError(err) {
			return "sqlite_busy", ""
		}
		return "step_failed", ""
	}
	return "", ""
}

func (s *Service) diskSpace() (dbBytes, walBytes int64, ok bool) {
	db, err := os.Stat(s.opts.DBPath)
	if err != nil || !db.Mode().IsRegular() {
		return 0, 0, false
	}
	dbBytes = db.Size()
	wal, err := os.Stat(s.opts.DBPath + "-wal")
	if err == nil {
		walBytes = wal.Size()
	} else if !errors.Is(err, os.ErrNotExist) {
		return dbBytes, 0, false
	}
	const capBytes = 2 * 1024 * mib
	required := uint64(max(64*mib, min(capBytes, min(dbBytes, capBytes)+min(walBytes, capBytes))))
	temp := os.Getenv("SQLITE_TMPDIR")
	if temp == "" {
		temp = os.TempDir()
	}
	dbFree, dbErr := s.freeBytes(filepath.Dir(s.opts.DBPath))
	tempFree, tempErr := s.freeBytes(temp)
	return dbBytes, walBytes, dbErr == nil && tempErr == nil && dbFree >= required && tempFree >= required
}
