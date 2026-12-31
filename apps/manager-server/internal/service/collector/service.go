package collector

import (
	"context"
	"net/http"
	"time"

	collectorpkg "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/collector"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

type Service struct {
	manager *collectorpkg.Manager
}

func New(manager *collectorpkg.Manager) *Service {
	return &Service{manager: manager}
}

func (s *Service) Start(ctx context.Context, cfg store.ManagerConfig) error {
	s.manager.Start(ctx, RuntimeConfigFromManagerConfig(cfg))
	return nil
}
func (s *Service) SetNowFunc(fn func() int64) {
	if s != nil && s.manager != nil {
		s.manager.SetNowFunc(fn)
	}
}

func (s *Service) StartRuntime(ctx context.Context, cfg collectorpkg.RuntimeConfig) error {
	s.manager.Start(ctx, cfg)
	return nil
}

const defaultServiceStopFlushTimeout = 2 * time.Second

// Stop cancels the active collector run without blocking so callers holding
// coordination locks (such as Fresh usageStartMu) cannot invert lock order with
// in-flight collector callbacks. Callers outside those locks that want a
// bounded pending-receipt flush should call StopAndFlush or StopAndWait.
func (s *Service) Stop(ctx context.Context) error {
	_ = ctx
	if s == nil || s.manager == nil {
		return nil
	}
	s.manager.Stop()
	return nil
}

// StopAndFlush stops the collector and waits up to defaultServiceStopFlushTimeout
// (or ctx's earlier deadline) for in-flight receipts to flush cleanly.
func (s *Service) StopAndFlush(ctx context.Context) error {
	if s == nil || s.manager == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	stopCtx, cancel := context.WithTimeout(ctx, defaultServiceStopFlushTimeout)
	defer cancel()
	return s.manager.StopAndWait(stopCtx)
}

func (s *Service) StopAndWait(ctx context.Context) error {
	if s == nil || s.manager == nil {
		return nil
	}
	return s.manager.StopAndWait(ctx)
}

func (s *Service) FlushPendingIfStopped(ctx context.Context) error {
	if s == nil || s.manager == nil {
		return nil
	}
	return s.manager.FlushPendingIfStopped(ctx)
}

func (s *Service) WritePressureActive() bool {
	if s == nil || s.manager == nil {
		return false
	}
	return s.manager.WritePressureActive()
}

func (s *Service) CancelRuntime() func(context.Context) error {
	if s == nil || s.manager == nil {
		return func(context.Context) error { return nil }
	}
	return s.manager.CancelRuntime()
}

func (s *Service) CancelRun(runID uint64) func(context.Context) error {
	if s == nil || s.manager == nil {
		return func(context.Context) error { return nil }
	}
	return s.manager.CancelRun(runID)
}

func (s *Service) ActiveRun(runID uint64) bool {
	if s == nil || s.manager == nil {
		return false
	}
	return s.manager.ActiveRun(runID)
}
// SetAuthRejectionHandler installs the report of a CPA that refused the
// management credential this Collector runs with. The Collector stops itself
// before it reports, so the handler only records the blocker and the latch.
func (s *Service) SetAuthRejectionHandler(handler func()) {
	s.manager.SetAuthRejectionHandler(handler)
}

func (s *Service) Restart(ctx context.Context, cfg store.ManagerConfig) error {
	if err := s.StopAndFlush(ctx); err != nil {
		return err
	}
	return s.Start(ctx, cfg)
}

func (s *Service) SetPreObserveSeqFunc(fn func(ctx context.Context) (int64, bool)) {
	s.manager.SetPreObserveSeqFunc(fn)
}

func (s *Service) SetObservationCallbacks(
	onObserved func(ctx context.Context, ev collectorpkg.ObservationEvent) error,
	onUnreplayedDisconnect func(ctx context.Context, runID uint64, transport string),
) {
	s.manager.SetObservationCallbacks(onObserved, onUnreplayedDisconnect)
}

func (s *Service) SetFirstPollErrorHandler(fn func(ctx context.Context, runID uint64, transport string, err error)) {
	s.manager.SetFirstPollErrorHandler(fn)
}
func (s *Service) SetRuntimeIncarnationFunc(fn func(context.Context) (string, bool)) {
	if s != nil && s.manager != nil {
		s.manager.SetRuntimeIncarnationFunc(fn)
	}
}
func (s *Service) SetRunRetentionBudget(runID uint64, budgetMS int64) {
	if s != nil && s.manager != nil {
		s.manager.SetRunRetentionBudget(runID, budgetMS)
	}
}

func (s *Service) SetHTTPClient(client *http.Client) {
	if s != nil && s.manager != nil {
		s.manager.SetHTTPClient(client)
	}
}

// StartCount is the identity of the running Collector, so a caller can prove a
// live one was not restarted.
func (s *Service) StartCount() uint64 {
	return s.manager.StartCount()
}

func (s *Service) Status() collectorpkg.Status {
	return s.manager.Status()
}

func (s *Service) ActiveRuntimeConfig() (collectorpkg.RuntimeConfig, bool) {
	if s == nil || s.manager == nil {
		return collectorpkg.RuntimeConfig{}, false
	}
	return s.manager.ActiveRuntimeConfig()
}

func RuntimeConfigFromManagerConfig(cfg store.ManagerConfig) collectorpkg.RuntimeConfig {
	return collectorpkg.RuntimeConfig{
		CPAUpstreamURL: cfg.CPAConnection.CPABaseURL,
		ManagementKey:  cfg.CPAConnection.ManagementKey,
		CollectorMode:  cfg.Collector.CollectorMode,
		Queue:          cfg.Collector.Queue,
		PopSide:        cfg.Collector.PopSide,
		BatchSize:      cfg.Collector.BatchSize,
		PollInterval:   time.Duration(cfg.Collector.PollIntervalMS) * time.Millisecond,
		TLSSkipVerify:  cfg.Collector.TLSSkipVerify,
	}
}

func RuntimeConfigFromManagerConfigWithFallback(managerCfg store.ManagerConfig, base config.Config) collectorpkg.RuntimeConfig {
	pollInterval := time.Duration(managerCfg.Collector.PollIntervalMS) * time.Millisecond
	if pollInterval <= 0 {
		pollInterval = base.PollInterval
	}
	batchSize := managerCfg.Collector.BatchSize
	if batchSize <= 0 {
		batchSize = base.BatchSize
	}
	tlsSkipVerify := base.TLSSkipVerify
	if managerCfg.Collector.TLSSkipVerifyExplicit || managerCfg.Collector.TLSSkipVerify {
		tlsSkipVerify = managerCfg.Collector.TLSSkipVerify
	}
	return collectorpkg.RuntimeConfig{
		CPAUpstreamURL: managerCfg.CPAConnection.CPABaseURL,
		ManagementKey:  managerCfg.CPAConnection.ManagementKey,
		CollectorMode:  valueOr(managerCfg.Collector.CollectorMode, base.CollectorMode),
		Queue:          valueOr(managerCfg.Collector.Queue, base.Queue),
		PopSide:        valueOr(managerCfg.Collector.PopSide, base.PopSide),
		BatchSize:      batchSize,
		PollInterval:   pollInterval,
		TLSSkipVerify:  tlsSkipVerify,
	}
}

func ManagerCollectorEnabled(managerCfg store.ManagerConfig) bool {
	return managerCfg.Collector.Enabled == nil || *managerCfg.Collector.Enabled
}

func valueOr(value string, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
