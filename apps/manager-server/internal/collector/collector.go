package collector

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/httpqueue"
	deadletterrepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/deadletter"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/resp"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpa"
	quotasnapshotsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/quotasnapshot"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/sqliteutil"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

type Status struct {
	SourceContinuityRisk bool   `json:"sourceContinuityRisk"`
	PendingItems         int    `json:"pendingItems"`
	PendingBytes         int64  `json:"pendingBytes"`
	PendingSince         int64  `json:"pendingSince,omitempty"`
	PersistenceBlocked   bool   `json:"persistenceBlocked"`
	PostCommitUncertain  int64  `json:"postCommitUncertain"`
	Collector            string `json:"collector"`
	Upstream             string `json:"upstream"`
	Mode                 string `json:"mode"`
	Transport            string `json:"transport"`
	Queue                string `json:"queue"`
	LastConsumedAt       int64  `json:"lastConsumedAt"`
	LastInsertedAt       int64  `json:"lastInsertedAt"`
	TotalInserted        int64  `json:"totalInserted"`
	TotalSkipped         int64  `json:"totalSkipped"`
	DeadLetters          int64  `json:"deadLetters"`
	LastError            string       `json:"lastError,omitempty"`
	PersistBusyRetries   int64        `json:"persistBusyRetries"`
	LastPersistError     string       `json:"lastPersistError,omitempty"`
	Diagnostics          *Diagnostics `json:"diagnostics,omitempty"`
}

// Diagnostics exposes lock-free in-memory collector stage telemetry without
// adding any SQLite write overhead.
type Diagnostics struct {
	SubscribeBatches      int64 `json:"subscribeBatches"`
	SubscribeEvents       int64 `json:"subscribeEvents"`
	LastBatchItems        int   `json:"lastBatchItems"`
	LastBatchInsertMS     int64 `json:"lastBatchInsertMs"`
	MaxBatchInsertMS      int64 `json:"maxBatchInsertMs"`
	RawInsertBusyRetries  int64 `json:"rawInsertBusyRetries"`
	QuotaWriteBusyRetries int64 `json:"quotaWriteBusyRetries"`
	SubscribeDisconnects  int64 `json:"subscribeDisconnects"`
	PromoteAborts         int64 `json:"promoteAborts"`
}

// DeadLetterReconciliation reports the outcome of an explicit non-destructive
// reconciliation check for a blocked uncertain dead-letter write.
type DeadLetterReconciliation struct {
	Reconciled   bool
	Retried      bool
	StillBlocked bool
}

type RuntimeConfig struct {
	CPAUpstreamURL          string
	ManagementKey           string
	CollectorMode           string
	Queue                   string
	PopSide                 string
	BatchSize               int
	PollInterval            time.Duration
	TLSSkipVerify           bool
	SourceScope             string
	RetentionBudgetMS       int64
	RetentionBudgetVerified bool
}

type UsageEventHandler interface {
	HandleUsageEvents(ctx context.Context, cfg RuntimeConfig, events []usage.Event)
}

type UsageEventHandlerFunc func(ctx context.Context, cfg RuntimeConfig, events []usage.Event)

func (f UsageEventHandlerFunc) HandleUsageEvents(ctx context.Context, cfg RuntimeConfig, events []usage.Event) {
	if f != nil {
		f(ctx, cfg, events)
	}
}

type UsageRuntimeConfigHandler interface {
	UpdateRuntimeConfig(ctx context.Context, cfg RuntimeConfig)
}

type UsageRuntimeConfigRejecter interface {
	RejectRuntimeConfig(cfg RuntimeConfig)
}

type usageRuntimeConfigBinder interface {
	BindRuntimeConfig(ctx context.Context, cfg RuntimeConfig)
}

type Manager struct {
	// Recovery metadata is scoped to the currently admitted run and only
	// influences coverage for an identical upstream transport/source.
	recoveredReceipt receiptRecovery
	// One transport run owns receipt admission at a time, including across Start.
	runGateOnce                sync.Once
	runGate                    chan struct{}
	pendingSemOnce             sync.Once
	pendingSem                 chan struct{}
	pending                    *pendingUsageBatch
	pendingQueue               []*pendingUsageBatch
	hasPending                 atomic.Bool
	reconcileChOnce               sync.Once
	reconcileCh                   chan deadLetterReconcileRequest
	deadLetterProbeTick           time.Duration
	deadLetterAutoReplayProbes    int
	subscribeBatchMaxItemsVal     int
	subscribeBatchMaxWindowVal    time.Duration
	subscribeBatchMaxBytesVal     int
	subscribeBuffered             atomic.Int32
	activeWriteInFlight           atomic.Int32
	lastWriteBusyAtMS             atomic.Int64
	diagSubscribeBatches          atomic.Int64
	diagSubscribeEvents           atomic.Int64
	diagLastBatchItems            atomic.Int64
	diagLastBatchInsertMS         atomic.Int64
	diagMaxBatchInsertMS          atomic.Int64
	diagRawInsertBusyRetries      atomic.Int64
	diagQuotaWriteBusyRetries     atomic.Int64
	diagSubscribeDisconnects      atomic.Int64
	diagPromoteAborts             atomic.Int64
	waitingDeadLetterReconcile    atomic.Bool
	deadLetterBlocked             atomic.Bool
	base                       config.Config
	store                      *store.Store
	snapshotResolver           *authSnapshotResolver
	quotaSnapshots             *quotasnapshotsvc.Service
	usageEventHandler          UsageEventHandler
	mu                         sync.Mutex
	cancel                     context.CancelFunc
	status                     Status
	runtimeCfg                 RuntimeConfig
	maintenanceLowWaterAt      time.Time
	maintenanceDrainChanged    chan struct{}
	maintenancePromotionRunID  uint64
	// authRejected reports that the CPA refused the management credential this
	// Collector is running with. The Collector stops itself first: resending a
	// refused credential is what turns a rotation into an IP ban.
	authRejected func(runID uint64)
	// running notifies a consumer on healthy Collector polls until it
	// acknowledges readiness for runID by returning true.
	running             func(ctx context.Context, runID uint64, cfg RuntimeConfig) bool
	runningAckRunID     uint64
	runningAckZero      bool
	runningAttemptRunID uint64
	runningLastAttempt  time.Time
	// starts counts how many runs this Manager has opened. It is the identity of
	// the running Collector: every Start supersedes the previous run, so a caller
	// that must not restart one can prove it did not by seeing this unchanged.
	starts                    uint64
	inFlight                  map[uint64]chan struct{}
	runRetention              map[uint64]runRetentionState
	activePollMu              sync.Mutex
	activePollCond            *sync.Cond
	activePolls               int
	nowFn                     func() int64
	httpClient                *http.Client
	preObserveSeqFn           func(ctx context.Context) (int64, bool)
	onObserved                func(ctx context.Context, ev ObservationEvent) error
	onUnreplayedDisconnect    func(ctx context.Context, runID uint64, transport string)
	runtimeIncarnationFn      func(context.Context) (string, bool)
	subscribeRetryDelays      []time.Duration
	promoteSchedule           []time.Duration
	stableSubscribeReset      time.Duration
	promoteProbeTimeout       time.Duration
	subscribeDrainMaxBatches  int
	subscribeDrainMaxDuration time.Duration
	lastSubscribeRun          lastSubscribeRunState
	onFirstPollError          func(ctx context.Context, runID uint64, transport string, err error)
}

type lastSubscribeRunState struct {
	active      bool
	sourceID    string
	targetID    string
	incarnation string
	cleanStop   bool
}

type runRetentionState struct {
	budgetMS int64
	verified bool
}

// ObservationEvent describes one Collector poll/subscribe observation or
// retained-queue heartbeat for atomic provenance persistence.
type ObservationEvent struct {
	RunID                   uint64
	Transport               string
	SourceID                string
	TargetID                string
	Incarnation             string
	RetentionBudgetMS       int64
	RetentionBudgetVerified bool
	ObservedAtMS            int64
	RetainedQueue           bool
	InitialRunObserve       bool
	ForceGapAdvance         bool
	HadPollError            bool
	OutageMS                int64
	PreObserveSeq           int64
	PreObserveSeqSet        bool
}

func NewManager(base config.Config, store *store.Store) *Manager {
	return &Manager{
		base:             base,
		store:            store,
		snapshotResolver: newAuthSnapshotResolver(),
		quotaSnapshots:   quotasnapshotsvc.New(store),
		status: Status{
			Collector: "stopped",
			Mode:      collectorMode(base.CollectorMode),
			Queue:     base.Queue,
		},
		inFlight:     make(map[uint64]chan struct{}),
		runRetention: make(map[uint64]runRetentionState),
	}
}

const trialHoldCollectorPollInterval = 100 * time.Millisecond

// MaxRetainedQueueOutageMS bounds the FIFO queue outage duration across which
// CPA's 60s retained queue can recover without an unreplayed gap.
const (
	MaxRetainedQueueOutageMS            int64 = 45_000
	RetainedQueueHeartbeatIntervalMS    int64 = 5_000
	MaxRetainedQueueHeartbeatIntervalMS int64 = 30_000
	minRetainedQueueHeartbeatIntervalMS int64 = 200
	minSubscribePingIntervalMS          int64 = 250
)

func heartbeatPersistIntervalMS(budgetMS int64, verified bool) int64 {
	if verified && budgetMS > 0 {
		interval := budgetMS / 4
		if interval < minRetainedQueueHeartbeatIntervalMS {
			return minRetainedQueueHeartbeatIntervalMS
		}
		if interval > MaxRetainedQueueHeartbeatIntervalMS {
			return MaxRetainedQueueHeartbeatIntervalMS
		}
		return interval
	}
	interval := MaxRetainedQueueOutageMS / 4
	if interval < RetainedQueueHeartbeatIntervalMS {
		return RetainedQueueHeartbeatIntervalMS
	}
	if interval > MaxRetainedQueueHeartbeatIntervalMS {
		return MaxRetainedQueueHeartbeatIntervalMS
	}
	return interval
}

func subscribePingCadence(budgetMS int64, verified bool) (pingInterval, readWindow time.Duration) {
	const defaultPingInterval = 30 * time.Second
	const defaultReadPad = 10 * time.Second
	pingInterval = defaultPingInterval
	readWindow = defaultPingInterval + defaultReadPad
	if verified && budgetMS > 0 {
		third := time.Duration(budgetMS/3) * time.Millisecond
		if third < time.Duration(minSubscribePingIntervalMS)*time.Millisecond {
			third = time.Duration(minSubscribePingIntervalMS) * time.Millisecond
		}
		if third < pingInterval {
			pingInterval = third
		}
		if pingInterval < readWindow {
			readWindow = pingInterval
		}
	}
	return pingInterval, readWindow
}

var errPreObserveSeqUnavailable = errors.New("usage monitoring disable sequence unavailable")

// VerifiedRetentionBudgetMS computes the conservative retained-queue outage
// budget (75% of CPA retention, capped at 45s) when CPA config retention is
// verified. Unverified or non-positive values return 0 so callers fail closed.
func VerifiedRetentionBudgetMS(cfg cpa.UsageConfig) int64 {
	if !cfg.RetentionVerified || cfg.RedisUsageQueueRetentionSeconds <= 0 {
		return 0
	}
	if cfg.RedisUsageQueueRetentionSeconds >= 60 {
		return MaxRetainedQueueOutageMS
	}
	budget := (int64(cfg.RedisUsageQueueRetentionSeconds) * 1000 * 3) / 4
	if budget > MaxRetainedQueueOutageMS {
		return MaxRetainedQueueOutageMS
	}
	if budget <= 0 {
		return 0
	}
	return budget
}

// ComputeSourceID returns a deterministic, secret-free identifier for one
// upstream queue/channel source so switching CPA URL, transport, queue, or
// installation scope cannot inherit continuity from an earlier source.
func ComputeSourceID(transport string, cfg RuntimeConfig, fallbackQueue string) string {
	t := strings.ToLower(strings.TrimSpace(transport))
	endpoint := canonicalSourceEndpoint(cfg.CPAUpstreamURL)
	queue := ""
	popSide := ""
	if t == "resp" || t == "subscribe" {
		queue = strings.TrimSpace(valueOr(cfg.Queue, fallbackQueue))
	}
	if t == "resp" {
		popSide = strings.ToLower(strings.TrimSpace(cfg.PopSide))
	}
	h := sha256.New()
	_, _ = io.WriteString(h, t)
	_, _ = h.Write([]byte{0})
	_, _ = io.WriteString(h, endpoint)
	_, _ = h.Write([]byte{0})
	_, _ = io.WriteString(h, queue)
	_, _ = h.Write([]byte{0})
	_, _ = io.WriteString(h, popSide)
	_, _ = h.Write([]byte{0})
	_, _ = io.WriteString(h, strings.TrimSpace(cfg.SourceScope))
	return hex.EncodeToString(h.Sum(nil))
}

// ComputeTargetID returns a deterministic, secret-free canonical target
// identity over normalized CPA URL, management key hash, and source scope so
// clean http <-> subscribe transitions on the exact same CPA target preserve
// collection continuity while distinct URLs or rotated keys stay separate.
func ComputeTargetID(cfg RuntimeConfig) string {
	endpoint := canonicalSourceEndpoint(cfg.CPAUpstreamURL)
	keySum := sha256.Sum256([]byte(strings.TrimSpace(cfg.ManagementKey)))
	h := sha256.New()
	_, _ = io.WriteString(h, endpoint)
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(keySum[:])
	_, _ = h.Write([]byte{0})
	_, _ = io.WriteString(h, strings.TrimSpace(cfg.SourceScope))
	return hex.EncodeToString(h.Sum(nil))
}

func canonicalSourceEndpoint(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return trimmed
	}
	u.User = nil
	u.Scheme = strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443") ||
		(u.Scheme == "redis" && port == "6379") || (u.Scheme == "rediss" && port == "6380") {
		port = ""
	}
	if port != "" {
		u.Host = net.JoinHostPort(host, port)
	} else {
		u.Host = host
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

type pollRunObservationState struct {
	observed              bool
	hadPollError          bool
	unreplayedLoss        bool
	continuityRiskLatched bool
	disconnectNotified    bool
	firstPollErrSent      bool
	healthyInAttempt      bool
	drainingInitial       bool
	drainPreSeq           int64
	drainPreSeqSet        bool
	firstPollFailedAtMS   int64
	lastHealthyPollMS     int64
	lastHealthySeq        int64
	lastHealthySeqSet     bool
	lastPersistedAtMS     int64
	lastTransport         string
	lastSourceID          string
	targetID              string
	incarnation           string
	hasIncarnation        bool
}

func (s *pollRunObservationState) resetDrain() {
	s.drainingInitial = false
	s.drainPreSeq = 0
	s.drainPreSeqSet = false
}
func (m *Manager) ensurePollCondLocked() *sync.Cond {
	if m.activePollCond == nil {
		m.activePollCond = sync.NewCond(&m.activePollMu)
	}
	return m.activePollCond
}

func (m *Manager) beginPoll() (func(), bool) {
	m.activePollMu.Lock()
	if middleware.IsProcessTrialHoldActive() {
		m.activePollMu.Unlock()
		return nil, false
	}
	m.ensurePollCondLocked()
	m.activePolls++
	m.activePollMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			m.activePollMu.Lock()
			m.activePolls--
			m.ensurePollCondLocked().Broadcast()
			m.activePollMu.Unlock()
		})
	}, true
}

// QuiesceForTrialHold waits until any in-flight CPA batch pop and SQLite event
// persistence has completed while the process-wide trial hold is active.
func (m *Manager) QuiesceForTrialHold(ctx context.Context) error {
	if m == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() {
		m.activePollMu.Lock()
		m.ensurePollCondLocked().Broadcast()
		m.activePollMu.Unlock()
	})
	defer stop()

	m.activePollMu.Lock()
	defer m.activePollMu.Unlock()
	cond := m.ensurePollCondLocked()
	for m.activePolls > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		cond.Wait()
	}
	if m.hasPendingUsage() || m.subscribeBuffered.Load() > 0 || m.Status().PendingItems > 0 {
		return errors.New("collector has an unresolved usage receipt")
	}
	return ctx.Err()
}

func (m *Manager) hasPendingUsage() bool {
	if m == nil {
		return false
	}
	return m.hasPending.Load()
}

func (m *Manager) pendingLockChan() chan struct{} {
	m.pendingSemOnce.Do(func() {
		m.pendingSem = make(chan struct{}, 1)
	})
	return m.pendingSem
}

func (m *Manager) lockPending() {
	m.pendingLockChan() <- struct{}{}
}

func (m *Manager) lockPendingCtx(ctx context.Context) error {
	if ctx == nil {
		m.lockPending()
		return nil
	}
	select {
	case m.pendingLockChan() <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *Manager) tryLockPending() bool {
	select {
	case m.pendingLockChan() <- struct{}{}:
		return true
	default:
		return false
	}
}

func (m *Manager) unlockPending() {
	<-m.pendingLockChan()
}

func (m *Manager) pendingTotalsLocked() (items int, bytes int64) {
	if m.pending != nil {
		items += m.pending.rawItemsCount
		bytes += m.pending.rawItemsBytes
	}
	for _, queued := range m.pendingQueue {
		if queued != nil {
			items += queued.rawItemsCount
			bytes += queued.rawItemsBytes
		}
	}
	return items, bytes
}

const (
	defaultSubscribeBatchMaxItems     = 64
	defaultSubscribeBatchMaxWindow    = 200 * time.Millisecond
	defaultSubscribeBatchMaxBytes     = 4 * 1024 * 1024
	defaultDeadLetterAutoReplayProbes = 3
	defaultWritePressureCooldownMS    = 2000
)

func (m *Manager) subscribeBatchMaxItems() int {
	if m != nil && m.subscribeBatchMaxItemsVal > 0 {
		return m.subscribeBatchMaxItemsVal
	}
	return defaultSubscribeBatchMaxItems
}

func (m *Manager) subscribeBatchMaxWindow() time.Duration {
	if m != nil && m.subscribeBatchMaxWindowVal > 0 {
		return m.subscribeBatchMaxWindowVal
	}
	return defaultSubscribeBatchMaxWindow
}

func (m *Manager) subscribeBatchMaxBytes() int {
	if m != nil && m.subscribeBatchMaxBytesVal > 0 {
		return m.subscribeBatchMaxBytesVal
	}
	return defaultSubscribeBatchMaxBytes
}

func (m *Manager) deadLetterAutoReplayThreshold() int {
	if m != nil && m.deadLetterAutoReplayProbes > 0 {
		return m.deadLetterAutoReplayProbes
	}
	return defaultDeadLetterAutoReplayProbes
}

// WritePressureActive reports whether the collector is actively persisting
// usage events or recently encountered SQLite write contention.
func (m *Manager) WritePressureActive() bool {
	if m == nil {
		return false
	}
	if m.activeWriteInFlight.Load() > 0 || m.hasPending.Load() {
		return true
	}
	lastBusy := m.lastWriteBusyAtMS.Load()
	if lastBusy <= 0 {
		return false
	}
	nowMS := m.nowMS()
	return nowMS >= lastBusy && nowMS-lastBusy < defaultWritePressureCooldownMS
}

func (m *Manager) recordBatchInsertTiming(items int, durationMS int64) {
	if m == nil {
		return
	}
	if durationMS < 0 {
		durationMS = 0
	}
	m.diagLastBatchItems.Store(int64(items))
	m.diagLastBatchInsertMS.Store(durationMS)
	for {
		prev := m.diagMaxBatchInsertMS.Load()
		if durationMS <= prev {
			break
		}
		if m.diagMaxBatchInsertMS.CompareAndSwap(prev, durationMS) {
			break
		}
	}
}

func (m *Manager) diagnosticsSnapshot() *Diagnostics {
	if m == nil {
		return nil
	}
	d := &Diagnostics{
		SubscribeBatches:      m.diagSubscribeBatches.Load(),
		SubscribeEvents:       m.diagSubscribeEvents.Load(),
		LastBatchItems:        int(m.diagLastBatchItems.Load()),
		LastBatchInsertMS:     m.diagLastBatchInsertMS.Load(),
		MaxBatchInsertMS:      m.diagMaxBatchInsertMS.Load(),
		RawInsertBusyRetries:  m.diagRawInsertBusyRetries.Load(),
		QuotaWriteBusyRetries: m.diagQuotaWriteBusyRetries.Load(),
		SubscribeDisconnects:  m.diagSubscribeDisconnects.Load(),
		PromoteAborts:         m.diagPromoteAborts.Load(),
	}
	if *d == (Diagnostics{}) {
		return nil
	}
	return d
}

func (m *Manager) reconcileDeadLetterChan() chan deadLetterReconcileRequest {
	m.reconcileChOnce.Do(func() {
		m.reconcileCh = make(chan deadLetterReconcileRequest)
	})
	return m.reconcileCh
}

func (m *Manager) deadLetterProbeInterval() time.Duration {
	if m != nil && m.deadLetterProbeTick > 0 {
		return m.deadLetterProbeTick
	}
	return 5 * time.Second
}

func (m *Manager) ensureReceiptCapacity(ctx context.Context) error {
	if !m.hasPendingUsage() {
		return nil
	}
	return m.resumePendingUsage(ctx)
}

func waitWhileTrialHoldActive(ctx context.Context) error {
	for middleware.IsProcessTrialHoldActive() {
		if err := ctx.Err(); err != nil {
			return err
		}
		timer := time.NewTimer(trialHoldCollectorPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return ctx.Err()
}

func (m *Manager) Start(ctx context.Context, cfg RuntimeConfig) {
	m.mu.Lock()
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.runtimeCfg = cfg
	m.starts++
	runID := m.starts
	m.runningAckZero = false
	m.runningAttemptRunID = 0
	m.runningLastAttempt = time.Time{}
	m.maintenanceLowWaterAt = time.Time{}
	handler := m.usageEventHandler
	m.status.Collector = "starting"
	m.status.Upstream = cfg.CPAUpstreamURL
	m.status.Mode = collectorMode(valueOr(cfg.CollectorMode, m.base.CollectorMode))
	m.status.Transport = ""
	m.status.Queue = valueOr(cfg.Queue, m.base.Queue)
	m.status.LastError = ""

	runCtx, cancel := context.WithCancel(ctx)
	m.cancel = cancel
	if m.inFlight == nil {
		m.inFlight = make(map[uint64]chan struct{})
	}
	if m.runRetention == nil {
		m.runRetention = make(map[uint64]runRetentionState)
	}
	for id := range m.runRetention {
		if id+4 < runID {
			delete(m.runRetention, id)
		}
	}
	if cfg.RetentionBudgetVerified {
		budget := cfg.RetentionBudgetMS
		if budget < 0 {
			budget = 0
		}
		m.runRetention[runID] = runRetentionState{budgetMS: budget, verified: true}
	}
	runDone := make(chan struct{})
	m.inFlight[runID] = runDone
	var remaining atomic.Int32
	remaining.Store(1)
	runtimeHandler, hasRuntimeHandler := handler.(UsageRuntimeConfigHandler)
	if hasRuntimeHandler {
		remaining.Add(1)
	}
	m.mu.Unlock()

	finishPart := func() {
		if remaining.Add(-1) == 0 {
			m.mu.Lock()
			delete(m.inFlight, runID)
			m.mu.Unlock()
			close(runDone)
		}
	}
	if binder, ok := handler.(usageRuntimeConfigBinder); ok && runCtx.Err() == nil {
		binder.BindRuntimeConfig(runCtx, cfg)
	}
	if hasRuntimeHandler {
		go func() {
			defer finishPart()
			if runCtx.Err() != nil {
				return
			}
			runtimeHandler.UpdateRuntimeConfig(runCtx, cfg)
		}()
	}
	go func() {
		defer finishPart()
		m.run(runCtx, cancel, cfg, runID)
	}()
}

func (m *Manager) Stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.status.Collector = "stopped"
}

// RejectRuntimeConfig notifies the registered usage event handler that cfg's
// management credential was refused so downstream automation workers immediately
// stop presenting that credential on background retries or cooldown ticks.
func (m *Manager) RejectRuntimeConfig(cfg RuntimeConfig) {
	if m == nil {
		return
	}
	m.mu.Lock()
	handler := m.usageEventHandler
	m.mu.Unlock()
	if rejecter, ok := handler.(UsageRuntimeConfigRejecter); ok {
		rejecter.RejectRuntimeConfig(cfg)
	}
}

// StopAndWait cancels the active run and blocks until every started Collector
// goroutine (including superseded runs and auth-rejection callbacks) has exited
// or ctx expires.
func (m *Manager) StopAndWait(ctx context.Context) error {
	if m == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		m.mu.Lock()
		if m.cancel != nil {
			m.cancel()
			m.cancel = nil
		}
		m.status.Collector = "stopped"
		if len(m.inFlight) == 0 {
			pending := m.hasPendingUsage() || m.status.PendingItems > 0
			m.mu.Unlock()
			if pending {
				return m.flushStoppedPendingUsage(ctx)
			}
			return nil
		}
		var waitCh chan struct{}
		for _, ch := range m.inFlight {
			waitCh = ch
			break
		}
		m.mu.Unlock()
		select {
		case <-waitCh:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// flushStoppedPendingUsage uses the caller's bounded shutdown context. A
// trial hold that already owns the write fence must fail closed, not permit a
// late recovery writer. The normal run is joined before this path is reached.
func (m *Manager) flushStoppedPendingUsage(ctx context.Context) error {
	flushCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if !m.acquireReceiptRun(flushCtx) {
		return errors.Join(errors.New("collector has an unresolved usage receipt"), flushCtx.Err())
	}
	defer m.releaseReceiptRun()
	m.mu.Lock()
	stopped := m.cancel == nil && len(m.inFlight) == 0
	m.mu.Unlock()
	if !stopped {
		return errors.New("collector restarted while stopping")
	}
	endPoll, ok := m.beginPoll()
	if !ok {
		return errors.New("collector has an unresolved usage receipt during trial hold")
	}
	defer endPoll()
	if err := m.resumePendingUsage(flushCtx); err != nil {
		return errors.Join(errors.New("collector has an unresolved usage receipt"), err)
	}
	return nil
}

// FlushPendingIfStopped flushes any retained pending receipts only when no
// collector run is currently active. Unlike StopAndWait, it never cancels a
// replacement run that started concurrently.
func (m *Manager) FlushPendingIfStopped(ctx context.Context) error {
	if m == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	active := m.cancel != nil || len(m.inFlight) > 0
	pending := m.hasPendingUsage() || m.status.PendingItems > 0
	m.mu.Unlock()
	if active || !pending {
		return nil
	}
	return m.flushStoppedPendingUsage(ctx)
}

// CancelRuntime cancels the active Collector run without waiting on goroutines
// and returns a wait closure that blocks until all currently in-flight runs
// (including auth-rejection callbacks) exit or ctx expires.
func (m *Manager) CancelRuntime() func(context.Context) error {
	return m.CancelRun(0)
}

// CancelRun cancels runID if it is the current run (or any active run when
// runID == 0) without waiting on goroutines, and returns a wait closure that
// blocks until that run (or all snapshotted in-flight runs when runID == 0)
// exits or ctx expires.
func (m *Manager) CancelRun(runID uint64) func(context.Context) error {
	if m == nil {
		return func(context.Context) error { return nil }
	}
	m.mu.Lock()
	if runID == 0 || m.starts == runID {
		if m.cancel != nil {
			m.cancel()
			m.cancel = nil
		}
		m.status.Collector = "stopped"
	}
	var waitChans []chan struct{}
	if runID != 0 {
		if ch := m.inFlight[runID]; ch != nil {
			waitChans = []chan struct{}{ch}
		}
	} else if len(m.inFlight) > 0 {
		waitChans = make([]chan struct{}, 0, len(m.inFlight))
		for _, ch := range m.inFlight {
			waitChans = append(waitChans, ch)
		}
	}
	m.mu.Unlock()
	return func(ctx context.Context) error {
		if ctx == nil {
			ctx = context.Background()
		}
		for _, ch := range waitChans {
			select {
			case <-ch:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	}
}

// ActiveRun reports whether runID (or any run when runID == 0) is currently active.
func (m *Manager) ActiveRun(runID uint64) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel == nil || m.status.Collector == "stopped" {
		return false
	}
	return runID == 0 || m.starts == runID
}

// StartCount is the identity of the running Collector: one increment per Start.
// A caller that must not restart a live Collector proves it did not by comparing
// this before and after, which a phase string alone cannot show — a restart is
// observable as "starting" only for a moment.
func (m *Manager) StartCount() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.starts
}

func (m *Manager) Status() Status {
	m.mu.Lock()
	status := m.status
	m.mu.Unlock()
	status.Diagnostics = m.diagnosticsSnapshot()
	return status
}

type MaintenanceSafetyInfo struct {
	Mode              string
	Running           bool
	RetentionVerified bool
	RetentionBudgetMS int64
	PendingReceipts   int
	LowWaterAt        time.Time
}

// MaintenanceSafetyInfo reads the current run, including auto promotion, without changing it.
func (m *Manager) MaintenanceSafetyInfo() MaintenanceSafetyInfo {
	if m == nil {
		return MaintenanceSafetyInfo{Mode: "none"}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.maintenanceSafetyInfoLocked()
}

func (m *Manager) maintenanceSafetyInfoLocked() MaintenanceSafetyInfo {
	mode := m.status.Mode
	if mode == "auto" && m.maintenancePromotionRunID != 0 && m.maintenancePromotionRunID == m.starts {
		mode = "subscribe"
	} else if mode == "auto" && m.status.Transport != "" {
		mode = m.status.Transport
	}
	retention := m.runRetention[m.starts]
	return MaintenanceSafetyInfo{
		Mode: mode, Running: m.cancel != nil && m.status.Collector != "stopped" && mode != "none",
		RetentionVerified: retention.verified, RetentionBudgetMS: retention.budgetMS,
		PendingReceipts: m.maintenancePendingReceiptsLocked(),
		LowWaterAt:      m.maintenanceLowWaterAt,
	}
}

func (m *Manager) maintenancePendingReceiptsLocked() int {
	if m.hasPendingUsage() || m.status.PendingItems > 0 {
		return 1 // At most one retained receipt chain.
	}
	return 0
}

func (m *Manager) markMaintenanceLowWater(runID uint64, pollStarted time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.starts == runID && m.cancel != nil && m.maintenancePendingReceiptsLocked() == 0 {
		m.maintenanceLowWaterAt = pollStarted
		if m.maintenanceDrainChanged != nil {
			close(m.maintenanceDrainChanged)
			m.maintenanceDrainChanged = nil
		}
	}
}

// WaitPostHoldDrain waits for a persisted short batch (or completed subscribe
// reconnect drain) from this run that began after the maintenance hold ended.
func (m *Manager) WaitPostHoldDrain(ctx context.Context) error {
	if m == nil {
		return nil
	}
	releasedAt := middleware.DatabaseMaintenanceReleasedAt()
	if releasedAt.IsZero() {
		releasedAt = time.Now()
	}
	return m.waitLowWaterAfter(ctx, releasedAt)
}

// WaitFreshLowWater waits for a persisted short batch whose poll started after now.
func (m *Manager) WaitFreshLowWater(ctx context.Context) error {
	if m == nil {
		return nil
	}
	return m.waitLowWaterAfter(ctx, time.Now())
}

func (m *Manager) waitLowWaterAfter(ctx context.Context, anchor time.Time) error {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		m.mu.Lock()
		info := m.maintenanceSafetyInfoLocked()
		drained := m.maintenanceLowWaterAt.After(anchor) && info.PendingReceipts == 0
		if !info.Running || drained {
			m.mu.Unlock()
			return nil
		}
		if m.maintenanceDrainChanged == nil {
			m.maintenanceDrainChanged = make(chan struct{})
		}
		changed := m.maintenanceDrainChanged
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		case <-ticker.C: // Also observe a Collector stop without requiring another poll.
		}
	}
}

// ActiveRuntimeConfig reports the configuration of the currently active
// Collector run, or false when the Collector is stopped.
func (m *Manager) ActiveRuntimeConfig() (RuntimeConfig, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel == nil || m.status.Collector == "stopped" {
		return RuntimeConfig{}, false
	}
	return m.runtimeCfg, true
}

// ActiveRunConfig reports the configuration of runID when runID is the
// currently active, non-stopped Collector run.
func (m *Manager) ActiveRunConfig(runID uint64) (RuntimeConfig, bool) {
	if m == nil || runID == 0 {
		return RuntimeConfig{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.starts != runID || m.cancel == nil || m.status.Collector == "stopped" {
		return RuntimeConfig{}, false
	}
	return m.runtimeCfg, true
}

func (m *Manager) SetUsageEventHandler(handler UsageEventHandler) {
	m.mu.Lock()
	m.usageEventHandler = handler
	cfg := m.runtimeCfg
	running := m.cancel != nil
	m.mu.Unlock()
	if running {
		if runtimeHandler, ok := handler.(UsageRuntimeConfigHandler); ok {
			runtimeHandler.UpdateRuntimeConfig(context.Background(), cfg)
		}
	}
}

func (m *Manager) setStatus(update func(*Status)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	update(&m.status)
}

// SetAuthRejectionHandler installs the report of a CPA refusal of this
// Collector's management credential. The Collector stops before it reports: a
// refused credential is terminal until the connection is rebound, and every
// further request is one more failed attempt against a CPA that bans an address
// after a handful of them.
func (m *Manager) SetAuthRejectionHandler(handler func()) {
	if handler == nil {
		m.SetAuthRejectionRunHandler(nil)
		return
	}
	m.SetAuthRejectionRunHandler(func(uint64) { handler() })
}

// SetAuthRejectionRunHandler installs a run-scoped credential refusal callback
// receiving the StartCount identity of the Collector run that hit the refusal.
func (m *Manager) SetAuthRejectionRunHandler(handler func(runID uint64)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.authRejected = handler
}

// SetRunningHandler installs a callback invoked once when a Collector run
// proves transport readiness and transitions into "running".
func (m *Manager) SetRunningHandler(handler func(ctx context.Context, cfg RuntimeConfig)) {
	if handler == nil {
		m.SetRunningRunHandler(nil)
		return
	}
	m.SetRunningRunHandler(func(ctx context.Context, _ uint64, cfg RuntimeConfig) bool {
		handler(ctx, cfg)
		return true
	})
}

// SetRunningRunHandler installs a run-scoped readiness callback invoked on
// healthy Collector polls until it acknowledges readiness for runID by
// returning true.
func (m *Manager) SetRunningRunHandler(handler func(ctx context.Context, runID uint64, cfg RuntimeConfig) bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.running = handler
	m.runningAckRunID = 0
	m.runningAckZero = false
	m.runningAttemptRunID = 0
	m.runningLastAttempt = time.Time{}
}

// SetNowFunc overrides the Manager millisecond clock for deterministic tests.
func (m *Manager) SetNowFunc(fn func() int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nowFn = fn
}

func (m *Manager) nowMS() int64 {
	m.mu.Lock()
	fn := m.nowFn
	m.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return time.Now().UnixMilli()
}

// SetPreObserveSeqFunc installs a callback snapshotting the current durable
// disable sequence immediately before a poll or subscription attempt begins.
func (m *Manager) SetPreObserveSeqFunc(fn func(ctx context.Context) (int64, bool)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.preObserveSeqFn = fn
}

// SetObservationCallbacks installs run-scoped callbacks invoked when a
// Collector run establishes proven observation or heartbeat and when an
// unreplayed gap occurs (Pub/Sub disconnect, post-pop DB failure, or outage
// exceeding MaxRetainedQueueOutageMS).
func (m *Manager) SetObservationCallbacks(
	onObserved func(ctx context.Context, ev ObservationEvent) error,
	onUnreplayedDisconnect func(ctx context.Context, runID uint64, transport string),
) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onObserved = onObserved
	m.onUnreplayedDisconnect = onUnreplayedDisconnect
}

// SetFirstPollErrorHandler installs a callback invoked once per run if its
// first poll fails before establishing observation.
func (m *Manager) SetFirstPollErrorHandler(fn func(ctx context.Context, runID uint64, transport string, err error)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onFirstPollError = fn
}

// SetHTTPClient overrides the HTTP client used by HTTP usage-queue polling.
func (m *Manager) SetHTTPClient(client *http.Client) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.httpClient = client
}

// SetRuntimeIncarnationFunc installs an optional callback returning an opaque
// identifier for the live CPA runtime incarnation (and true when ready).
func (m *Manager) SetRuntimeIncarnationFunc(fn func(context.Context) (string, bool)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.runtimeIncarnationFn = fn
}

// SetPromoteBackoffSchedule overrides the auto-promote backoff delays and
// stable-subscribe reset window for tests.
func (m *Manager) SetPromoteBackoffSchedule(schedule []time.Duration, stableReset time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(schedule) > 0 {
		m.promoteSchedule = append([]time.Duration(nil), schedule...)
	} else {
		m.promoteSchedule = nil
	}
	m.stableSubscribeReset = stableReset
}

// SetSubscribeRetryDelays overrides the transient subscribe startup retry
// delays in auto mode before falling back to HTTP.
func (m *Manager) SetSubscribeRetryDelays(delays []time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(delays) > 0 {
		m.subscribeRetryDelays = append([]time.Duration(nil), delays...)
	} else {
		m.subscribeRetryDelays = nil
	}
}

// SetPromoteProbeTimeout overrides the bounded subscribe probe timeout used
// when attempting to promote from HTTP back to subscribe in auto mode.
func (m *Manager) SetPromoteProbeTimeout(timeout time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.promoteProbeTimeout = timeout
}

// SetSubscribeDrainMaxBatches overrides the per-connect/promote drain batch cap
// for deterministic truncation tests. Non-positive values restore the default.
func (m *Manager) SetSubscribeDrainMaxBatches(maxBatches int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.subscribeDrainMaxBatches = maxBatches
}

func (m *Manager) getSubscribeDrainMaxBatches() int {
	m.mu.Lock()
	n := m.subscribeDrainMaxBatches
	m.mu.Unlock()
	if n <= 0 {
		return maxSubscribeDrainBatches
	}
	return n
}

// SetSubscribeDrainMaxDuration overrides the per-connect/promote drain time
// budget for deterministic tests. Non-positive values restore the default.
func (m *Manager) SetSubscribeDrainMaxDuration(duration time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.subscribeDrainMaxDuration = duration
}

func (m *Manager) getSubscribeDrainMaxDuration() time.Duration {
	m.mu.Lock()
	d := m.subscribeDrainMaxDuration
	m.mu.Unlock()
	if d <= 0 {
		return maxSubscribeDrainDuration
	}
	return d
}

func (m *Manager) snapshotRuntimeIncarnation(ctx context.Context) (string, bool) {
	m.mu.Lock()
	fn := m.runtimeIncarnationFn
	m.mu.Unlock()
	if fn == nil {
		return "", false
	}
	id, ok := fn(ctx)
	id = strings.TrimSpace(id)
	if !ok || id == "" {
		return "", false
	}
	return id, true
}

func (m *Manager) recordSubscribeRunState(sourceID, targetID, incarnation string, cleanStop bool) {
	m.mu.Lock()
	m.lastSubscribeRun = lastSubscribeRunState{
		active:      true,
		sourceID:    strings.TrimSpace(sourceID),
		targetID:    strings.TrimSpace(targetID),
		incarnation: strings.TrimSpace(incarnation),
		cleanStop:   cleanStop,
	}
	m.mu.Unlock()
}

func (m *Manager) priorSubscribeRunState() lastSubscribeRunState {
	m.mu.Lock()
	prev := m.lastSubscribeRun
	m.mu.Unlock()
	return prev
}

// SetRunRetentionBudget binds the verified retained-queue outage budget for
// runID after CPA management config inspection finishes.
func (m *Manager) SetRunRetentionBudget(runID uint64, budgetMS int64) {
	if m == nil || runID == 0 {
		return
	}
	if budgetMS < 0 {
		budgetMS = 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.starts != runID {
		return
	}
	if m.runRetention == nil {
		m.runRetention = make(map[uint64]runRetentionState)
	}
	m.runRetention[runID] = runRetentionState{budgetMS: budgetMS, verified: true}
}

func (m *Manager) retentionBudget(runID uint64, cfg RuntimeConfig) (int64, bool) {
	m.mu.Lock()
	state, ok := m.runRetention[runID]
	m.mu.Unlock()
	if ok && state.verified {
		return state.budgetMS, true
	}
	if cfg.RetentionBudgetVerified {
		if cfg.RetentionBudgetMS < 0 {
			return 0, true
		}
		return cfg.RetentionBudgetMS, true
	}
	return 0, false
}

func (m *Manager) snapshotPreObserveSeq(ctx context.Context) (seq int64, ok bool, configured bool) {
	m.mu.Lock()
	fn := m.preObserveSeqFn
	m.mu.Unlock()
	if fn == nil {
		return 0, false, false
	}
	seq, ok = fn(ctx)
	return seq, ok, true
}

func (m *Manager) notifyObserved(ctx context.Context, ev ObservationEvent, allowStoppedFlush bool) (bool, error) {
	m.mu.Lock()
	sameRun := ev.RunID == 0 || m.starts == ev.RunID
	active := sameRun && ((ctx == nil || ctx.Err() == nil) && m.cancel != nil && m.status.Collector != "stopped" || allowStoppedFlush)
	fn := m.onObserved
	m.mu.Unlock()
	if !active {
		return false, nil
	}
	if fn == nil {
		return true, nil
	}
	if err := fn(ctx, ev); err != nil {
		return false, err
	}
	return true, nil
}

func (m *Manager) notifyUnreplayedDisconnect(ctx context.Context, runID uint64, transport string) {
	m.mu.Lock()
	sameRun := runID == 0 || m.starts == runID
	fn := m.onUnreplayedDisconnect
	m.mu.Unlock()
	if sameRun && fn != nil {
		fn(ctx, runID, transport)
	}
}

func (m *Manager) notifyFirstPollError(ctx context.Context, runID uint64, transport string, err error) {
	m.mu.Lock()
	active := (ctx == nil || ctx.Err() == nil) && m.cancel != nil && m.status.Collector != "stopped" && (runID == 0 || m.starts == runID)
	fn := m.onFirstPollError
	m.mu.Unlock()
	if active && fn != nil {
		fn(ctx, runID, transport, err)
	}
}

func (m *Manager) latchRetainedPollError(ctx context.Context, runID uint64, cfg RuntimeConfig, obs *pollRunObservationState, nowMS int64, postPopLoss bool) {
	obs.hadPollError = true
	if !obs.observed && obs.firstPollFailedAtMS == 0 {
		obs.firstPollFailedAtMS = nowMS
	}
	budgetMS, verified := m.retentionBudget(runID, cfg)
	effectiveBudget := budgetMS
	if !verified {
		effectiveBudget = MaxRetainedQueueOutageMS
	}
	exceededStartup := !obs.observed && obs.firstPollFailedAtMS > 0 && (effectiveBudget <= 0 || nowMS-obs.firstPollFailedAtMS > effectiveBudget)
	exceededHealthy := obs.observed && obs.lastHealthyPollMS > 0 && (effectiveBudget <= 0 || nowMS-obs.lastHealthyPollMS > effectiveBudget)
	if postPopLoss || exceededStartup || exceededHealthy {
		obs.unreplayedLoss = true
		obs.continuityRiskLatched = true
		m.setRunStatus(ctx, runID, func(status *Status) {
			status.SourceContinuityRisk = true
		})
	}
}

func (m *Manager) recordRetainedPollError(ctx context.Context, runID uint64, transport string, cfg RuntimeConfig, obs *pollRunObservationState, nowMS int64, postPopLoss bool) {
	m.latchRetainedPollError(ctx, runID, cfg, obs, nowMS, postPopLoss)
	if obs.unreplayedLoss && !obs.disconnectNotified {
		obs.disconnectNotified = true
		m.notifyUnreplayedDisconnect(context.WithoutCancel(ctx), runID, transport)
	}
}

func (m *Manager) recordUncertainPop(sourceID string, transport string, observedAtMS int64) {
	m.recordUncertainPopForTarget(sourceID, "", transport, observedAtMS)
}

func (m *Manager) recordUncertainPopForTarget(sourceID string, targetID string, transport string, observedAtMS int64) {
	if m == nil || sourceID == "" {
		return
	}
	if observedAtMS <= 0 {
		observedAtMS = m.nowMS()
	}
	m.mu.Lock()
	prev := m.recoveredReceipt
	if prev.sameTargetOrSource(sourceID, targetID, transport) && prev.receivedAtMS > 0 && prev.receivedAtMS < observedAtMS {
		observedAtMS = prev.receivedAtMS
	}
	m.recoveredReceipt = receiptRecovery{
		sourceID:     sourceID,
		targetID:     targetID,
		transport:    transport,
		receivedAtMS: observedAtMS,
		uncertainPop: true,
	}
	m.mu.Unlock()
}

func (m *Manager) clearRecoveredReceipt(ctx context.Context, runID uint64, sourceID string) {
	m.clearRecoveredReceiptForTarget(ctx, runID, sourceID, "", "")
}

func (m *Manager) clearRecoveredReceiptForTarget(ctx context.Context, runID uint64, sourceID string, targetID string, transport string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if (ctx != nil && ctx.Err() != nil) || m.cancel == nil || m.status.Collector == "stopped" || (runID != 0 && m.starts != runID) {
		return
	}
	if sourceID == "" || m.recoveredReceipt.sameTargetOrSource(sourceID, targetID, transport) {
		m.recoveredReceipt = receiptRecovery{}
	}
}

func (m *Manager) recordRetainedPollSuccess(ctx context.Context, runID uint64, transport string, cfg RuntimeConfig, sourceID string, obs *pollRunObservationState, nowMS int64, preSeq int64, preSeqOK bool) {
	budgetMS, verified := m.retentionBudget(runID, cfg)
	effectiveBudget := budgetMS
	if !verified {
		effectiveBudget = MaxRetainedQueueOutageMS
	}
	var outageMS int64
	if obs.hadPollError && !obs.observed && obs.firstPollFailedAtMS > 0 && nowMS >= obs.firstPollFailedAtMS {
		outageMS = nowMS - obs.firstPollFailedAtMS
	}
	if obs.observed && obs.lastHealthyPollMS > 0 && nowMS > obs.lastHealthyPollMS {
		elapsed := nowMS - obs.lastHealthyPollMS
		if (obs.hadPollError || effectiveBudget <= 0 || elapsed > effectiveBudget) && elapsed > outageMS {
			outageMS = elapsed
		}
	}
	exceededStartup := !obs.observed && obs.hadPollError && obs.firstPollFailedAtMS > 0 && (effectiveBudget <= 0 || nowMS-obs.firstPollFailedAtMS > effectiveBudget)
	exceededHealthy := obs.observed && obs.lastHealthyPollMS > 0 && (effectiveBudget <= 0 || nowMS-obs.lastHealthyPollMS > effectiveBudget)
	if exceededStartup || exceededHealthy {
		obs.unreplayedLoss = true
		obs.continuityRiskLatched = true
		m.setRunStatus(ctx, runID, func(status *Status) {
			status.SourceContinuityRisk = true
		})
		if !obs.disconnectNotified {
			obs.disconnectNotified = true
			m.notifyUnreplayedDisconnect(context.WithoutCancel(ctx), runID, transport)
		}
	}
	persistIntervalMS := heartbeatPersistIntervalMS(budgetMS, verified)
	needPersist := !obs.observed ||
		obs.unreplayedLoss ||
		obs.hadPollError ||
		obs.lastPersistedAtMS == 0 ||
		nowMS-obs.lastPersistedAtMS >= persistIntervalMS
	if needPersist {
		targetID := obs.targetID
		if targetID == "" {
			targetID = ComputeTargetID(cfg)
		}
		forceGap := obs.unreplayedLoss
		if forceGap {
			obs.continuityRiskLatched = true
			m.setRunStatus(ctx, runID, func(status *Status) { status.SourceContinuityRisk = true })
			if !obs.disconnectNotified {
				obs.disconnectNotified = true
				m.notifyUnreplayedDisconnect(context.WithoutCancel(ctx), runID, transport)
			}
		}
		incarnation, hasIncarnation := m.snapshotRuntimeIncarnation(ctx)
		ev := ObservationEvent{
			RunID:                   runID,
			Transport:               transport,
			SourceID:                sourceID,
			TargetID:                targetID,
			Incarnation:             incarnation,
			RetentionBudgetMS:       budgetMS,
			RetentionBudgetVerified: verified,
			ObservedAtMS:            nowMS,
			RetainedQueue:           true,
			InitialRunObserve:       !obs.observed,
			ForceGapAdvance:         forceGap,
			HadPollError:            obs.hadPollError,
			OutageMS:                outageMS,
			PreObserveSeq:           preSeq,
			PreObserveSeqSet:        preSeqOK,
		}
		if delivered, err := m.notifyObserved(ctx, ev, false); delivered && err == nil {
			m.clearRecoveredReceiptForTarget(ctx, runID, sourceID, targetID, transport)
			if !forceGap && !obs.continuityRiskLatched {
				m.setRunStatus(ctx, runID, func(status *Status) { status.SourceContinuityRisk = false })
			}
			obs.observed = true
			obs.hadPollError = false
			obs.unreplayedLoss = false
			obs.disconnectNotified = false
			obs.lastPersistedAtMS = nowMS
			obs.lastTransport = transport
			obs.lastSourceID = sourceID
			obs.targetID = targetID
			obs.incarnation = incarnation
			obs.hasIncarnation = hasIncarnation
			obs.resetDrain()
		}
	} else {
		obs.hadPollError = false
		obs.lastTransport = transport
		obs.lastSourceID = sourceID
		obs.resetDrain()
	}
	obs.lastHealthyPollMS = nowMS
	obs.lastHealthySeq = preSeq
	obs.lastHealthySeqSet = preSeqOK
	obs.healthyInAttempt = true
}

func (m *Manager) flushRetainedStop(ctx context.Context, runID uint64, transport string, cfg RuntimeConfig, sourceID string, obs *pollRunObservationState) {
	if !obs.observed || obs.hadPollError || obs.unreplayedLoss || obs.drainingInitial || obs.lastHealthyPollMS <= obs.lastPersistedAtMS {
		return
	}
	endPoll, ok := m.beginPoll()
	if !ok {
		return
	}
	defer endPoll()
	activeTransport := valueOr(obs.lastTransport, transport)
	activeSourceID := valueOr(obs.lastSourceID, sourceID)
	targetID := valueOr(obs.targetID, ComputeTargetID(cfg))
	seq, seqOK := obs.lastHealthySeq, obs.lastHealthySeqSet
	if !seqOK {
		var configured bool
		seq, seqOK, configured = m.snapshotPreObserveSeq(context.WithoutCancel(ctx))
		if configured && !seqOK {
			return
		}
	}
	budgetMS, verified := m.retentionBudget(runID, cfg)
	_, _ = m.notifyObserved(context.WithoutCancel(ctx), ObservationEvent{
		RunID:                   runID,
		Transport:               activeTransport,
		SourceID:                activeSourceID,
		TargetID:                targetID,
		Incarnation:             obs.incarnation,
		RetentionBudgetMS:       budgetMS,
		RetentionBudgetVerified: verified,
		ObservedAtMS:            obs.lastHealthyPollMS,
		RetainedQueue:           true,
		InitialRunObserve:       false,
		ForceGapAdvance:         false,
		PreObserveSeq:           seq,
		PreObserveSeqSet:        seqOK,
	}, true)
}
func (m *Manager) setRunStatus(ctx context.Context, runID uint64, update func(*Status)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if (ctx != nil && ctx.Err() != nil) || (runID != 0 && m.starts != runID) {
		return
	}
	update(&m.status)
}

func (m *Manager) needsRunningProof(runID uint64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel == nil || m.status.Collector == "stopped" || (runID != 0 && m.starts != runID) {
		return false
	}
	if m.running == nil {
		return false
	}
	if runID != 0 {
		return m.runningAckRunID != runID
	}
	return !m.runningAckZero
}

func (m *Manager) markRunning(ctx context.Context, runID uint64, cfg RuntimeConfig, transport string) {
	m.markRunningPoll(ctx, runID, cfg, transport, true)
}

func (m *Manager) markRunningPoll(ctx context.Context, runID uint64, cfg RuntimeConfig, transport string, cadenceElapsed bool) {
	m.mu.Lock()
	if (ctx != nil && ctx.Err() != nil) || m.cancel == nil || m.status.Collector == "stopped" || (runID != 0 && m.starts != runID) {
		m.mu.Unlock()
		return
	}
	notify := m.running
	acked := notify == nil || (runID != 0 && m.runningAckRunID == runID) || (runID == 0 && m.runningAckZero)
	now := time.Now()
	if !acked && !cadenceElapsed && m.runningAttemptRunID == runID && !m.runningLastAttempt.IsZero() &&
		now.Sub(m.runningLastAttempt) < m.pollInterval(cfg) {
		m.status.Collector = "running"
		m.status.Transport = transport
		m.status.LastError = ""
		m.mu.Unlock()
		return
	}
	if acked {
		m.status.Collector = "running"
		m.status.Transport = transport
		m.status.LastError = ""
		m.mu.Unlock()
		return
	}
	m.runningAttemptRunID = runID
	m.runningLastAttempt = now
	m.mu.Unlock()

	proven := notify(ctx, runID, cfg)

	m.mu.Lock()
	defer m.mu.Unlock()
	if (ctx != nil && ctx.Err() != nil) || m.cancel == nil || m.status.Collector == "stopped" || (runID != 0 && m.starts != runID) {
		return
	}
	if proven {
		if runID != 0 {
			m.runningAckRunID = runID
		} else {
			m.runningAckZero = true
		}
	}
	m.status.Collector = "running"
	m.status.Transport = transport
	m.status.LastError = ""
}

// refuseAuth stops one run and reports the refusal. It acts only on the run that
// met it: the cancel func is that run's own, and a run whose context is already
// cancelled or whose StartCount was superseded by a restart must neither stop
// the new Collector nor record a blocker for a credential the new run does not
// use.
//
// The refusal itself is recorded as LastError, because a stop with no reason is
// the worst answer: the legacy Collector installs no handler, so without this it
// would stop silently and its status page would report a stopped Collector with an
// empty cause. An earlier error is kept if there is one — the refusal is added to
// the record, not used to erase why the Collector was already failing.
func (m *Manager) refuseAuth(ctx context.Context, cancel context.CancelFunc, err error) {
	m.refuseAuthRun(ctx, cancel, 0, err)
}

func (m *Manager) refuseAuthRun(ctx context.Context, cancel context.CancelFunc, runID uint64, err error) {
	if ctx != nil && ctx.Err() != nil {
		return
	}
	m.mu.Lock()
	if (ctx != nil && ctx.Err() != nil) || (runID != 0 && m.starts != runID) {
		m.mu.Unlock()
		return
	}
	m.status.Collector = "stopped"
	if message := authRefusalMessage(err); message != "" {
		if m.status.LastError == "" {
			m.status.LastError = message
		} else {
			m.status.LastError += "; " + message
		}
	}
	rejectedCfg := m.runtimeCfg
	handler := m.usageEventHandler
	report := m.authRejected
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if rejecter, ok := handler.(UsageRuntimeConfigRejecter); ok {
		rejecter.RejectRuntimeConfig(rejectedCfg)
	}
	if report != nil {
		report(runID)
	}
}

// authRefusals are CPA's own replies to a management authentication it refused:
// the messages its RESP protocol writes for an invalid or missing key, a banned
// address, disabled remote management, and the NOAUTH it answers a command with.
// The list is deliberately closed. CPA answers other frames too — its home mode
// greets every RESP connection with `ERR redis usage output disabled in home
// mode` before any command — and treating those as a refused credential would
// stop a Collector that used to fall back to the HTTP queue instead.
var authRefusals = []string{
	"NOAUTH Authentication required.",
	"ERR invalid management key",
	"ERR missing management key",
	"ERR remote management key not set",
	"ERR remote management disabled",
	"ERR IP banned due to too many failed attempts",
}

// authRefusalMessage is the refusal as it is recorded for an operator. It is CPA's
// own text when there is one, so the status page says what the CPA said rather than
// paraphrasing it, and it never carries a credential: CPA's auth frames quote none.
func authRefusalMessage(err error) string {
	var reply *resp.ErrorReply
	if errors.As(err, &reply) {
		if message := strings.TrimSpace(reply.Message); message != "" {
			return "management credential refused: " + message
		}
	}
	if errors.Is(err, httpqueue.ErrRejected) {
		return "management credential refused: the CPA rejected the request"
	}
	return ""
}

// isAuthRefusal reports a management credential the CPA itself refused. Only the
// replies above and an HTTP 401/403 from the usage queue qualify: the server
// answered and refused this credential. Any other error frame, and any plain
// transport error, is not an answer about the credential and stays retryable.
func isAuthRefusal(err error) bool {
	var reply *resp.ErrorReply
	if errors.As(err, &reply) {
		message := strings.TrimSpace(reply.Message)
		for _, refusal := range authRefusals {
			if strings.HasPrefix(message, refusal) {
				return true
			}
		}
		return false
	}
	return errors.Is(err, httpqueue.ErrRejected)
}

var (
	defaultSubscribeRetryDelays = []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second}
	defaultPromoteSchedule      = []time.Duration{1 * time.Minute, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute}
)

const (
	defaultStableSubscribeReset = 1 * time.Minute
	defaultPromoteProbeTimeout  = 5 * time.Second
	maxSubscribeDrainBatches    = 100
	maxSubscribeDrainDuration   = 15 * time.Second
)

type autoPromoteState struct {
	schedule              []time.Duration
	stableReset           time.Duration
	attempt               int
	structuralUnsupported bool
	nextProbeAtMS         int64
}

func (m *Manager) newAutoPromoteState() *autoPromoteState {
	m.mu.Lock()
	schedule := append([]time.Duration(nil), m.promoteSchedule...)
	stableReset := m.stableSubscribeReset
	m.mu.Unlock()
	if len(schedule) == 0 {
		schedule = append([]time.Duration(nil), defaultPromoteSchedule...)
	}
	if stableReset <= 0 {
		stableReset = defaultStableSubscribeReset
	}
	return &autoPromoteState{
		schedule:    schedule,
		stableReset: stableReset,
	}
}

func (p *autoPromoteState) structuralDelay() time.Duration {
	if len(p.schedule) == 0 {
		return 30 * time.Minute
	}
	return p.schedule[len(p.schedule)-1]
}

func (p *autoPromoteState) noteStructuralUnsupported(nowMS int64) {
	p.structuralUnsupported = true
	p.nextProbeAtMS = nowMS + p.structuralDelay().Milliseconds()
}

func (p *autoPromoteState) noteTransientFallback(nowMS int64) {
	p.structuralUnsupported = false
	idx := p.attempt
	if idx < 0 {
		idx = 0
	}
	if idx >= len(p.schedule) {
		idx = len(p.schedule) - 1
	}
	p.nextProbeAtMS = nowMS + p.schedule[idx].Milliseconds()
}

func (p *autoPromoteState) onProbeFailure(nowMS int64, structural bool) {
	if structural {
		p.noteStructuralUnsupported(nowMS)
		return
	}
	p.structuralUnsupported = false
	if p.attempt < len(p.schedule)-1 {
		p.attempt++
	}
	p.nextProbeAtMS = nowMS + p.schedule[p.attempt].Milliseconds()
}

func (p *autoPromoteState) reset() {
	p.attempt = 0
	p.structuralUnsupported = false
	p.nextProbeAtMS = 0
}

func (m *Manager) getSubscribeRetryDelays() []time.Duration {
	m.mu.Lock()
	delays := append([]time.Duration(nil), m.subscribeRetryDelays...)
	m.mu.Unlock()
	if len(delays) == 0 {
		return defaultSubscribeRetryDelays
	}
	return delays
}

func (m *Manager) getPromoteProbeTimeout() time.Duration {
	m.mu.Lock()
	t := m.promoteProbeTimeout
	m.mu.Unlock()
	if t <= 0 {
		return defaultPromoteProbeTimeout
	}
	return t
}

func isStructuralSubscribeUnsupported(err error) bool {
	if err == nil || isAuthRefusal(err) {
		return false
	}
	if errors.Is(err, resp.ErrUnsupportedSubscribe) || errors.Is(err, resp.ErrNonRESPProtocol) {
		return true
	}
	var reply *resp.ErrorReply
	if errors.As(err, &reply) {
		lower := strings.ToLower(strings.TrimSpace(reply.Message))
		return strings.Contains(lower, "home mode") ||
			strings.Contains(lower, "disabled") ||
			strings.Contains(lower, "not enabled") ||
			strings.Contains(lower, "unknown command") ||
			strings.Contains(lower, "unsupported")
	}
	return false
}

func (m *Manager) run(ctx context.Context, cancel context.CancelFunc, cfg RuntimeConfig, runID uint64) {
	if !m.acquireReceiptRun(ctx) {
		return
	}
	defer m.releaseReceiptRun()
	if m.hasPendingUsage() || m.Status().PendingItems > 0 {
		for {
			endPoll, ok := m.beginPoll()
			if !ok {
				if err := waitWhileTrialHoldActive(ctx); err != nil {
					return
				}
				continue
			}
			err := m.resumePendingUsage(ctx)
			endPoll()
			if err != nil {
				return
			}
			break
		}
	}
	if ctx.Err() != nil {
		return
	}
	mode := collectorMode(valueOr(cfg.CollectorMode, m.base.CollectorMode))
	queue := valueOr(cfg.Queue, m.base.Queue)
	targetID := ComputeTargetID(cfg)
	initialTransport := mode
	initialSourceID := ""
	switch mode {
	case "http":
		initialSourceID = ComputeSourceID("http", cfg, "")
	case "resp":
		initialSourceID = ComputeSourceID("resp", cfg, queue)
	default:
		initialTransport = "subscribe"
		initialSourceID = ComputeSourceID("subscribe", cfg, queue)
	}
	obs := m.recoveredPollObservationForTarget(ctx, runID, cfg, initialSourceID, targetID, initialTransport)
	obs.targetID = targetID
	promote := m.newAutoPromoteState()

	switch mode {
	case "subscribe":
		_, _ = m.runSubscribe(ctx, cancel, cfg, mode, runID, obs, promote, nil)
		return
	case "http":
		_, _, _ = m.runHTTP(ctx, cancel, cfg, mode, runID, obs, promote)
		return
	case "resp":
		m.runRESP(ctx, cancel, cfg, runID, obs)
		return
	default:
		var promotedClient *resp.Client
		defer func() {
			if promotedClient != nil {
				_ = promotedClient.Close()
			}
		}()
		for ctx.Err() == nil {
			adoptClient := promotedClient
			promotedClient = nil
			fallbackToHTTP, subErr := m.runSubscribe(ctx, cancel, cfg, mode, runID, obs, promote, adoptClient)
			if ctx.Err() != nil || subErr != nil || !fallbackToHTTP {
				return
			}
			m.setRunStatus(ctx, runID, func(status *Status) {
				status.Collector = "starting"
				status.Transport = "http"
				status.LastError = ""
			})
			switchTarget, nextSubClient, httpErr := m.runHTTP(ctx, cancel, cfg, mode, runID, obs, promote)
			if ctx.Err() != nil || httpErr != nil || switchTarget == "" {
				if nextSubClient != nil {
					_ = nextSubClient.Close()
				}
				return
			}
			if switchTarget == "subscribe" && nextSubClient != nil {
				promotedClient = nextSubClient
				m.setRunStatus(ctx, runID, func(status *Status) {
					status.Collector = "running"
					status.Transport = "subscribe"
					status.LastError = ""
				})
				continue
			}
			if nextSubClient != nil {
				_ = nextSubClient.Close()
			}
			m.setRunStatus(ctx, runID, func(status *Status) {
				status.Collector = "starting"
				status.Transport = "resp"
				status.LastError = ""
			})
			m.runRESP(ctx, cancel, cfg, runID, obs)
			return
		}
	}
}

func (m *Manager) drainSubscribeBacklog(
	ctx context.Context,
	cfg RuntimeConfig,
	channel string,
	popSide string,
	subSourceID string,
	targetID string,
	runID uint64,
	obs *pollRunObservationState,
) (authRefused bool, truncated bool, persistenceRetried bool, uncertain bool, err error) {
	conn2, err := resp.DialContext(ctx, cfg.CPAUpstreamURL, cfg.TLSSkipVerify)
	if err != nil {
		return false, false, false, false, err
	}
	stopClose2 := context.AfterFunc(ctx, func() { _ = conn2.Close() })
	defer func() {
		stopClose2()
		_ = conn2.Close()
	}()
	if err := conn2.Auth(cfg.ManagementKey); err != nil {
		if ctx.Err() != nil {
			return false, false, false, false, ctx.Err()
		}
		return isAuthRefusal(err), false, false, false, err
	}

	batchSize := m.batchSize(cfg)
	maxBatches := m.getSubscribeDrainMaxBatches()
	deadline := time.Now().Add(m.getSubscribeDrainMaxDuration())
	for range maxBatches {
		if ctx.Err() != nil {
			return false, false, persistenceRetried, false, ctx.Err()
		}
		if middleware.IsProcessTrialHoldActive() {
			return false, true, persistenceRetried, false, nil
		}
		if time.Now().After(deadline) {
			return false, true, persistenceRetried, false, nil
		}
		popStartedAtMS := m.nowMS()
		items, popErr := conn2.Pop(channel, popSide, batchSize)
		if popErr != nil {
			// Inspect complete decoded prefix and Pop uncertainty BEFORE checking
			// ctx.Err() so cancellation mid-partial reply preserves every decoded
			// item into pending receipt recovery and latches the unknown remainder.
			uncertainPop := resp.IsUncertainPop(popErr)
			if uncertainPop {
				m.recordUncertainPopForTarget(subSourceID, targetID, "subscribe", popStartedAtMS)
			}
			if len(items) > 0 {
				popErr = errors.Join(popErr, m.processItemsForRunWithOutcome(ctx, cfg, items, subSourceID, "subscribe", uncertainPop, nil))
			}
			if ctx.Err() != nil {
				return false, false, persistenceRetried, uncertainPop, ctx.Err()
			}
			if isAuthRefusal(popErr) {
				return true, false, persistenceRetried, false, popErr
			}
			return false, false, persistenceRetried, uncertainPop, popErr
		}
		if len(items) > 0 {
			if err := m.processItemsForRun(ctx, cfg, items, subSourceID, "subscribe", func() {
				persistenceRetried = true
				m.markPersistenceStall(ctx, runID, cfg, obs, popStartedAtMS)
			}); err != nil {
				return false, false, persistenceRetried, false, err
			}
		}
		if len(items) < batchSize {
			return false, false, persistenceRetried, false, nil
		}
	}
	return false, true, persistenceRetried, false, nil
}

func (m *Manager) runSubscribe(
	ctx context.Context,
	cancel context.CancelFunc,
	cfg RuntimeConfig,
	mode string,
	runID uint64,
	obs *pollRunObservationState,
	promote *autoPromoteState,
	initialClient *resp.Client,
) (fallback bool, runErr error) {
	// Single explicit close owner for any promoted client handed into runSubscribe:
	// if runSubscribe exits before consuming initialClient (e.g. cancelled at the
	// handoff boundary), this defer closes the live CPA subscriber cleanly.
	defer func() {
		if initialClient != nil {
			_ = initialClient.Close()
		}
	}()

	channel := valueOr(cfg.Queue, m.base.Queue)
	popSide := valueOr(cfg.PopSide, valueOr(m.base.PopSide, "left"))
	subSourceID := ComputeSourceID("subscribe", cfg, channel)
	targetID := valueOr(obs.targetID, ComputeTargetID(cfg))
	retryDelays := m.getSubscribeRetryDelays()
	const maxAutoTransientAttempts = 3

	backoff := time.Second
	transientFailures := 0
	everSubscribed := initialClient != nil
	cleanTrialHoldDisconnect := false
	priorSubRun := m.priorSubscribeRunState()
	priorSubChecked := false

	handleSetupErr := func(stage string, err error) (stop bool, fallBackToHTTP bool) {
		if ctx.Err() != nil {
			return true, false
		}
		if isAuthRefusal(err) {
			m.refuseAuthRun(ctx, cancel, runID, err)
			return true, false
		}
		if mode == "auto" && isStructuralSubscribeUnsupported(err) {
			promote.noteStructuralUnsupported(m.nowMS())
			return true, true
		}
		if obs.observed {
			if endErrPoll, ok := m.beginPoll(); ok {
				m.recordRetainedPollError(ctx, runID, "subscribe", cfg, obs, m.nowMS(), false)
				endErrPoll()
			} else {
				m.latchRetainedPollError(ctx, runID, cfg, obs, m.nowMS(), false)
				if waitWhileTrialHoldActive(ctx) != nil {
					m.recordSubscribeRunState(subSourceID, targetID, obs.incarnation, !obs.unreplayedLoss && !obs.hadPollError)
					m.flushRetainedStop(ctx, runID, obs.lastTransport, cfg, obs.lastSourceID, obs)
					return true, false
				}
				return false, false
			}
		} else if obs.firstPollFailedAtMS == 0 {
			obs.firstPollFailedAtMS = m.nowMS()
		}
		obs.hadPollError = true
		if mode == "auto" {
			transientFailures++
			if transientFailures >= maxAutoTransientAttempts {
				promote.noteTransientFallback(m.nowMS())
				return true, true
			}
			m.markRunError(ctx, runID, stage, err)
			delay := retryDelays[min(transientFailures-1, len(retryDelays)-1)]
			sleep(ctx, delay)
			return false, false
		}
		if !obs.observed && !obs.firstPollErrSent {
			if endErrPoll, ok := m.beginPoll(); ok {
				obs.firstPollErrSent = true
				m.notifyFirstPollError(ctx, runID, "subscribe", err)
				endErrPoll()
			} else if waitWhileTrialHoldActive(ctx) != nil {
				m.flushRetainedStop(ctx, runID, obs.lastTransport, cfg, obs.lastSourceID, obs)
				return true, false
			} else {
				return false, false
			}
		}
		m.markRunError(ctx, runID, stage, err)
		sleep(ctx, backoff)
		backoff = nextBackoff(backoff)
		return false, false
	}

	for {
		if ctx.Err() != nil {
			if initialClient != nil {
				_ = initialClient.Close()
				initialClient = nil
				noCancelCtx := context.WithoutCancel(ctx)
				cleanTrialHoldDisconnect = false
				obs.unreplayedLoss = true
				obs.continuityRiskLatched = true
				m.setRunStatus(noCancelCtx, runID, func(status *Status) {
					status.SourceContinuityRisk = true
				})
				m.recordSubscribeRunState(subSourceID, targetID, obs.incarnation, false)
				if !obs.disconnectNotified && !middleware.IsProcessTrialHoldActive() {
					if endDiscPoll, ok := m.beginPoll(); ok {
						obs.disconnectNotified = true
						m.notifyUnreplayedDisconnect(noCancelCtx, runID, "subscribe")
						endDiscPoll()
					}
				}
			} else if obs.observed {
				m.recordSubscribeRunState(subSourceID, targetID, obs.incarnation, !obs.unreplayedLoss && !obs.hadPollError)
			}
			m.flushRetainedStop(ctx, runID, obs.lastTransport, cfg, obs.lastSourceID, obs)
			return false, ctx.Err()
		}
		if initialClient == nil && middleware.IsProcessTrialHoldActive() {
			if err := waitWhileTrialHoldActive(ctx); err != nil {
				if obs.observed {
					m.recordSubscribeRunState(subSourceID, targetID, obs.incarnation, !obs.unreplayedLoss && !obs.hadPollError)
				}
				m.flushRetainedStop(ctx, runID, obs.lastTransport, cfg, obs.lastSourceID, obs)
				return false, err
			}
			continue
		}

		var client *resp.Client
		if initialClient != nil {
			client = initialClient
			initialClient = nil
			priorSubChecked = true
		} else {
			// Pre-Subscribe gate under a short-lived poll slot so TrialHold
			// quiesce is never blocked on Dial/Auth/Subscribe and routine
			// pre-observe or receipt-capacity errors do not subscribe conn1
			// only to close it unread.
			endPrePoll, ok := m.beginPoll()
			if !ok {
				if err := waitWhileTrialHoldActive(ctx); err != nil {
					if obs.observed {
						m.recordSubscribeRunState(subSourceID, targetID, obs.incarnation, !obs.unreplayedLoss && !obs.hadPollError)
					}
					m.flushRetainedStop(ctx, runID, obs.lastTransport, cfg, obs.lastSourceID, obs)
					return false, err
				}
				continue
			}
			if err := m.ensureReceiptCapacity(ctx); err != nil {
				endPrePoll()
				if obs.observed {
					m.recordSubscribeRunState(subSourceID, targetID, obs.incarnation, !obs.unreplayedLoss && !obs.hadPollError)
				}
				m.flushRetainedStop(ctx, runID, obs.lastTransport, cfg, obs.lastSourceID, obs)
				return false, err
			}
			if _, preSeqOK, preSeqConfigured := m.snapshotPreObserveSeq(ctx); preSeqConfigured && !preSeqOK {
				endPrePoll()
				if stop, fb := handleSetupErr("pre-observe", errPreObserveSeqUnavailable); stop {
					return fb, nil
				}
				continue
			}
			endPrePoll()

			dialed, err := resp.DialContext(ctx, cfg.CPAUpstreamURL, cfg.TLSSkipVerify)
			if err != nil {
				if stop, fb := handleSetupErr("connect", err); stop {
					return fb, nil
				}
				continue
			}
			stopDialClose := context.AfterFunc(ctx, func() { _ = dialed.Close() })
			if err := dialed.Auth(cfg.ManagementKey); err != nil {
				stopDialClose()
				_ = dialed.Close()
				if stop, fb := handleSetupErr("auth", err); stop {
					return fb, nil
				}
				continue
			}
			if err := dialed.Subscribe(channel); err != nil {
				stopDialClose()
				_ = dialed.Close()
				if stop, fb := handleSetupErr("subscribe", err); stop {
					return fb, nil
				}
				continue
			}
			client = dialed
			failClosedSubscribedUnread := func(holdingPoll bool, allowDisconnectWrite bool) {
				_ = client.Close()
				noCancelCtx := context.WithoutCancel(ctx)
				cleanTrialHoldDisconnect = false
				obs.unreplayedLoss = true
				obs.continuityRiskLatched = true
				m.setRunStatus(noCancelCtx, runID, func(status *Status) {
					status.SourceContinuityRisk = true
				})
				m.recordSubscribeRunState(subSourceID, targetID, obs.incarnation, false)
				if allowDisconnectWrite && !obs.disconnectNotified && !middleware.IsProcessTrialHoldActive() {
					if holdingPoll {
						obs.disconnectNotified = true
						m.notifyUnreplayedDisconnect(noCancelCtx, runID, "subscribe")
					} else if endDiscPoll, discOK := m.beginPoll(); discOK {
						obs.disconnectNotified = true
						m.notifyUnreplayedDisconnect(noCancelCtx, runID, "subscribe")
						endDiscPoll()
					}
				}
			}
			if !stopDialClose() || ctx.Err() != nil {
				failClosedSubscribedUnread(false, true)
				if err := ctx.Err(); err != nil {
					return false, err
				}
				return false, context.Canceled
			}

			// Step 2: Once conn1 is subscribed, drain CPA's retained queue over a
			// separate short-lived conn2 before calling notifyObserved.
			endObsPoll, ok := m.beginPoll()
			if !ok {
				failClosedSubscribedUnread(false, false)
				if err := waitWhileTrialHoldActive(ctx); err != nil {
					m.flushRetainedStop(ctx, runID, obs.lastTransport, cfg, obs.lastSourceID, obs)
					return false, err
				}
				continue
			}
			drainStarted := time.Now()
			if err := m.ensureReceiptCapacity(ctx); err != nil {
				failClosedSubscribedUnread(true, true)
				endObsPoll()
				return false, err
			}
			preSeq, preSeqOK, preSeqConfigured := m.snapshotPreObserveSeq(ctx)
			if preSeqConfigured && !preSeqOK {
				failClosedSubscribedUnread(true, true)
				endObsPoll()
				if stop, fb := handleSetupErr("pre-observe", errPreObserveSeqUnavailable); stop {
					return fb, nil
				}
				continue
			}
			authRefused, drainTruncated, persistenceRetried, _, drainErr := m.drainSubscribeBacklog(
				ctx, cfg, channel, popSide, subSourceID, targetID, runID, obs,
			)
			if drainErr != nil {
				failClosedSubscribedUnread(true, true)
				endObsPoll()
				if ctx.Err() != nil {
					return false, ctx.Err()
				}
				if authRefused {
					m.refuseAuthRun(ctx, cancel, runID, drainErr)
					return false, nil
				}
				if stop, fb := handleSetupErr("drain", drainErr); stop {
					return fb, nil
				}
				continue
			}

			nowMS := m.nowMS()
			incarnation, hasIncarnation := m.snapshotRuntimeIncarnation(ctx)
			budgetMS, verified := m.retentionBudget(runID, cfg)
			effectiveBudget := budgetMS
			if !verified {
				effectiveBudget = MaxRetainedQueueOutageMS
			}

			var outageMS int64
			if !obs.observed && obs.firstPollFailedAtMS > 0 && nowMS >= obs.firstPollFailedAtMS {
				outageMS = nowMS - obs.firstPollFailedAtMS
			}
			if obs.observed && obs.lastHealthyPollMS > 0 && nowMS >= obs.lastHealthyPollMS {
				elapsed := nowMS - obs.lastHealthyPollMS
				if elapsed > outageMS {
					outageMS = elapsed
				}
			}

			forceGapAdvance := obs.unreplayedLoss || drainTruncated || persistenceRetried
			if obs.observed {
				switch obs.lastTransport {
				case "subscribe":
					// Require positive verified incarnation equality to treat a
					// clean TrialHold reconnect as continuous; fail closed when
					// the checker is absent or returns unverified/empty.
					incarnationChanged := !obs.hasIncarnation || !hasIncarnation ||
						obs.incarnation == "" || incarnation == "" || incarnation != obs.incarnation
					exceededBudget := !verified || budgetMS <= 0 || outageMS > budgetMS
					if !cleanTrialHoldDisconnect || incarnationChanged || exceededBudget {
						forceGapAdvance = true
					}
				case "http":
					if obs.hadPollError || !verified || budgetMS <= 0 || outageMS > budgetMS {
						forceGapAdvance = true
					}
				default:
					forceGapAdvance = true
				}
			} else {
				if obs.hadPollError && (effectiveBudget <= 0 || outageMS > effectiveBudget) {
					forceGapAdvance = true
				}
				// Cross-run subscribe continuity within the same Manager must
				// fail closed when a prior subscribe run ended uncleanly or
				// runtime incarnation cannot be proven identical.
				if !priorSubChecked && priorSubRun.active {
					priorSubChecked = true
					samePrior := priorSubRun.sourceID == subSourceID ||
						(priorSubRun.targetID != "" && priorSubRun.targetID == targetID)
					if samePrior {
						if !priorSubRun.cleanStop || priorSubRun.incarnation == "" || !hasIncarnation || incarnation == "" || priorSubRun.incarnation != incarnation {
							forceGapAdvance = true
						}
					}
				}
			}
			if forceGapAdvance {
				obs.unreplayedLoss = true
				obs.continuityRiskLatched = true
				m.setRunStatus(ctx, runID, func(status *Status) {
					status.SourceContinuityRisk = true
				})
				if !obs.disconnectNotified {
					obs.disconnectNotified = true
					m.notifyUnreplayedDisconnect(context.WithoutCancel(ctx), runID, "subscribe")
				}
			}

			delivered, obsErr := m.notifyObserved(ctx, ObservationEvent{
				RunID:                   runID,
				Transport:               "subscribe",
				SourceID:                subSourceID,
				TargetID:                targetID,
				Incarnation:             incarnation,
				RetentionBudgetMS:       budgetMS,
				RetentionBudgetVerified: verified,
				ObservedAtMS:            nowMS,
				RetainedQueue:           !drainTruncated && !persistenceRetried,
				InitialRunObserve:       true,
				ForceGapAdvance:         forceGapAdvance,
				HadPollError:            obs.hadPollError || forceGapAdvance,
				OutageMS:                outageMS,
				PreObserveSeq:           preSeq,
				PreObserveSeqSet:        preSeqOK,
			}, false)
			m.markRunning(ctx, runID, cfg, "subscribe")
			if delivered && obsErr == nil {
				m.clearRecoveredReceiptForTarget(ctx, runID, subSourceID, targetID, "subscribe")
				if !forceGapAdvance && !obs.continuityRiskLatched {
					m.setRunStatus(ctx, runID, func(status *Status) {
						status.SourceContinuityRisk = false
					})
				}
				obs.observed = true
				obs.hadPollError = false
				// Keep unreplayedLoss set when backlog replay was incomplete or
				// stalled so routine heartbeats and clean-stop flushes cannot
				// claim proven continuity over an un-drained backlog.
				obs.unreplayedLoss = drainTruncated || persistenceRetried
				obs.disconnectNotified = false
				obs.lastPersistedAtMS = nowMS
				obs.lastHealthyPollMS = nowMS
				obs.lastHealthySeq = preSeq
				obs.lastHealthySeqSet = preSeqOK
				obs.lastTransport = "subscribe"
				obs.lastSourceID = subSourceID
				obs.targetID = targetID
				obs.incarnation = incarnation
				obs.hasIncarnation = hasIncarnation
				obs.resetDrain()
				m.recordSubscribeRunState(subSourceID, targetID, incarnation, false)
				if !drainTruncated && !persistenceRetried {
					m.markMaintenanceLowWater(runID, drainStarted)
				}
			} else if !m.needsRunningProof(runID) {
				obs.unreplayedLoss = true
				obs.continuityRiskLatched = true
				m.setRunStatus(ctx, runID, func(status *Status) {
					status.SourceContinuityRisk = true
				})
			}
			endObsPoll()
		}

		everSubscribed = true
		transientFailures = 0
		backoff = time.Second
		cleanTrialHoldDisconnect = false
		subConnectedAtMS := m.nowMS()

		trialHold, cleanCancel, subErr := m.consumeSubscribe(ctx, cfg, client, subSourceID, targetID, runID, obs, promote, subConnectedAtMS)
		_ = client.Close()
		if ctx.Err() != nil {
			if !cleanCancel {
				noCancelCtx := context.WithoutCancel(ctx)
				obs.unreplayedLoss = true
				obs.continuityRiskLatched = true
				m.setRunStatus(noCancelCtx, runID, func(status *Status) {
					status.SourceContinuityRisk = true
				})
				if !obs.disconnectNotified {
					if endDiscPoll, ok := m.beginPoll(); ok {
						obs.disconnectNotified = true
						m.notifyUnreplayedDisconnect(noCancelCtx, runID, "subscribe")
						endDiscPoll()
					}
				}
			}
			m.recordSubscribeRunState(subSourceID, targetID, obs.incarnation, cleanCancel && !obs.unreplayedLoss && !obs.hadPollError)
			m.flushRetainedStop(ctx, runID, obs.lastTransport, cfg, obs.lastSourceID, obs)
			return false, ctx.Err()
		}
		if trialHold {
			// TrialHold only pauses manager writes; keep continuity clean until
			// reconnect proves runtime incarnation & retention window still hold.
			cleanTrialHoldDisconnect = true
			if err := waitWhileTrialHoldActive(ctx); err != nil {
				m.recordSubscribeRunState(subSourceID, targetID, obs.incarnation, !obs.unreplayedLoss && !obs.hadPollError)
				m.flushRetainedStop(ctx, runID, obs.lastTransport, cfg, obs.lastSourceID, obs)
				return false, err
			}
			continue
		}

		// Unexpected disconnect: mark continuity risk and notify unreplayed gap,
		// then reconnect (or fall back in auto mode after bounded retries).
		m.diagSubscribeDisconnects.Add(1)
		cleanTrialHoldDisconnect = false
		obs.unreplayedLoss = true
		obs.continuityRiskLatched = true
		obs.hadPollError = true
		m.recordSubscribeRunState(subSourceID, targetID, obs.incarnation, false)
		m.setRunStatus(context.WithoutCancel(ctx), runID, func(status *Status) {
			status.SourceContinuityRisk = true
		})
		if !obs.disconnectNotified {
			if endDiscPoll, ok := m.beginPoll(); ok {
				obs.disconnectNotified = true
				m.notifyUnreplayedDisconnect(context.WithoutCancel(ctx), runID, "subscribe")
				endDiscPoll()
			}
		}
		if subErr != nil {
			if isAuthRefusal(subErr) {
				m.refuseAuthRun(ctx, cancel, runID, subErr)
				return false, nil
			}
			if mode == "auto" && isStructuralSubscribeUnsupported(subErr) {
				promote.noteStructuralUnsupported(m.nowMS())
				return true, nil
			}
			m.markRunError(ctx, runID, "subscribe", subErr)
			if mode == "auto" && !everSubscribed {
				transientFailures++
				if transientFailures >= maxAutoTransientAttempts {
					promote.noteTransientFallback(m.nowMS())
					return true, nil
				}
			}
			sleep(ctx, backoff)
			backoff = nextBackoff(backoff)
		}
	}
}

func (m *Manager) recordSubscribedHeartbeat(
	ctx context.Context,
	runID uint64,
	cfg RuntimeConfig,
	subSourceID string,
	targetID string,
	obs *pollRunObservationState,
	nowMS int64,
) {
	obs.lastHealthyPollMS = nowMS
	if !obs.observed || obs.unreplayedLoss || obs.hadPollError {
		return
	}
	budgetMS, verified := m.retentionBudget(runID, cfg)
	persistIntervalMS := heartbeatPersistIntervalMS(budgetMS, verified)
	if nowMS-obs.lastPersistedAtMS < persistIntervalMS {
		return
	}
	seq, seqOK := obs.lastHealthySeq, obs.lastHealthySeqSet
	if !seqOK {
		var configured bool
		seq, seqOK, configured = m.snapshotPreObserveSeq(ctx)
		if configured && !seqOK {
			return
		}
	}
	if delivered, err := m.notifyObserved(ctx, ObservationEvent{
		RunID:                   runID,
		Transport:               "subscribe",
		SourceID:                subSourceID,
		TargetID:                targetID,
		Incarnation:             obs.incarnation,
		RetentionBudgetMS:       budgetMS,
		RetentionBudgetVerified: verified,
		ObservedAtMS:            nowMS,
		RetainedQueue:           true,
		InitialRunObserve:       false,
		ForceGapAdvance:         false,
		PreObserveSeq:           seq,
		PreObserveSeqSet:        seqOK,
	}, false); delivered && err == nil {
		obs.lastPersistedAtMS = nowMS
		obs.lastHealthySeq = seq
		obs.lastHealthySeqSet = seqOK
	}
}

type subscribeReadEvent struct {
	payload      string
	isPong       bool
	idleTick     bool
	pingActive   bool
	receivedAtMS int64
	err          error
}

func (m *Manager) consumeSubscribe(
	ctx context.Context,
	cfg RuntimeConfig,
	client *resp.Client,
	subSourceID string,
	targetID string,
	runID uint64,
	obs *pollRunObservationState,
	promote *autoPromoteState,
	subConnectedAtMS int64,
) (trialHold bool, cleanCancel bool, err error) {
	if ctx.Err() != nil {
		return false, client.AtIdleBoundary(), ctx.Err()
	}
	if middleware.IsProcessTrialHoldActive() {
		if client.AtIdleBoundary() {
			return true, true, nil
		}
		return false, false, errors.New("subscribe interrupted with buffered frame")
	}
	endPoll, ok := m.beginPoll()
	if !ok {
		if client.AtIdleBoundary() {
			return true, true, nil
		}
		return false, false, errors.New("subscribe interrupted with buffered frame")
	}
	defer endPoll()

	if err := m.ensureReceiptCapacity(ctx); err != nil {
		return false, false, err
	}

	stopDeadline := context.AfterFunc(ctx, func() {
		_ = client.SetReadDeadline(time.Now())
		_ = client.Close()
	})
	defer stopDeadline()

	var holdTriggered atomic.Bool
	holdNotify := make(chan struct{})
	var holdNotifyOnce sync.Once
	consumeDone := make(chan struct{})
	defer close(consumeDone)
	if holdCh := middleware.TrialHoldActivatedChan(); holdCh != nil {
		go func() {
			select {
			case <-holdCh:
				holdTriggered.Store(true)
				holdNotifyOnce.Do(func() { close(holdNotify) })
				_ = client.SetReadDeadline(time.Now())
				_ = client.Close()
			case <-consumeDone:
			case <-ctx.Done():
			}
		}()
	}

	isCleanHold := func(readErr error) bool {
		if ctx.Err() != nil {
			return false
		}
		if isAuthRefusal(readErr) {
			return false
		}
		if !holdTriggered.Load() && !middleware.IsProcessTrialHoldActive() {
			return false
		}
		if client.Poisoned() || resp.IsStreamPoisoned(readErr) || !client.AtIdleBoundary() {
			return false
		}
		return readErr == nil || errors.Is(readErr, net.ErrClosed) || errors.Is(readErr, io.ErrClosedPipe) || isNetTimeout(readErr)
	}

	maxItems := m.subscribeBatchMaxItems()
	maxWindow := m.subscribeBatchMaxWindow()
	maxBytes := m.subscribeBatchMaxBytes()

	frameCh := make(chan subscribeReadEvent, maxItems)
	readerStop := make(chan struct{})
	readerDone := make(chan struct{})

	// Dedicated single reader keeps draining RESP frames while SQLite commits a
	// previous micro-batch and never uses the batch window as a socket read
	// deadline (preventing mid-frame stream poisoning).
	go func() {
		defer close(readerDone)
		defer close(frameCh)
		send := func(ev subscribeReadEvent) bool {
			select {
			case frameCh <- ev:
				return true
			case <-readerStop:
				return false
			}
		}

		lastPing := time.Now()
		for {
			if ctx.Err() != nil || holdTriggered.Load() || middleware.IsProcessTrialHoldActive() {
				return
			}
			budgetMS, verified := m.retentionBudget(runID, cfg)
			pingInterval, window := subscribePingCadence(budgetMS, verified)
			if verified && budgetMS > 0 {
				if untilPing := time.Until(lastPing.Add(pingInterval)); untilPing < window {
					if untilPing < 20*time.Millisecond {
						untilPing = 20 * time.Millisecond
					}
					window = untilPing
				}
			}
			if m.needsRunningProof(runID) {
				if poll := m.pollInterval(cfg); poll < window {
					window = poll
				}
			}
			if err := client.SetReadDeadline(time.Now().Add(window)); err != nil {
				send(subscribeReadEvent{err: err})
				return
			}
			_, payload, isPong, err := client.ReadMessageOrPong()
			if err != nil {
				if ctx.Err() != nil || isAuthRefusal(err) || holdTriggered.Load() || middleware.IsProcessTrialHoldActive() {
					send(subscribeReadEvent{err: err})
					return
				}
				if !client.Poisoned() && !resp.IsStreamPoisoned(err) && isNetTimeout(err) {
					const timerSlack = 5 * time.Millisecond
					if time.Since(lastPing)+timerSlack >= pingInterval {
						// Once PING is sent, any interruption during PING send or PONG
						// wait is treated as uncertain / unclean (never a clean hold).
						if perr := client.SendSubscribePing(); perr != nil {
							send(subscribeReadEvent{err: perr, pingActive: true})
							return
						}
						lastPing = time.Now()
						ackTimeout := 5 * time.Second
						if verified && budgetMS > 0 {
							if half := time.Duration(budgetMS/2) * time.Millisecond; half < ackTimeout {
								if half < 500*time.Millisecond {
									half = 500 * time.Millisecond
								}
								ackTimeout = half
							}
						}
						ackDeadline := time.Now().Add(ackTimeout)
						for {
							if err := client.SetReadDeadline(ackDeadline); err != nil {
								send(subscribeReadEvent{err: err, pingActive: true})
								return
							}
							_, ackPayload, gotPong, ackErr := client.ReadMessageOrPong()
							if ackErr != nil {
								send(subscribeReadEvent{err: ackErr, pingActive: true})
								return
							}
							if gotPong {
								if !send(subscribeReadEvent{isPong: true, receivedAtMS: m.nowMS()}) {
									return
								}
								break
							}
							if strings.TrimSpace(ackPayload) != "" {
								m.subscribeBuffered.Add(1)
								if !send(subscribeReadEvent{payload: ackPayload, receivedAtMS: m.nowMS()}) {
									m.subscribeBuffered.Add(-1)
									return
								}
							}
						}
					}
					if m.needsRunningProof(runID) {
						if !send(subscribeReadEvent{idleTick: true}) {
							return
						}
					}
					continue
				}
				send(subscribeReadEvent{err: err})
				return
			}
			if isPong {
				if !send(subscribeReadEvent{isPong: true, receivedAtMS: m.nowMS()}) {
					return
				}
				continue
			}
			if payload == "" {
				if m.needsRunningProof(runID) {
					if !send(subscribeReadEvent{idleTick: true}) {
						return
					}
				}
				continue
			}
			m.subscribeBuffered.Add(1)
			if !send(subscribeReadEvent{payload: payload, receivedAtMS: m.nowMS()}) {
				m.subscribeBuffered.Add(-1)
				return
			}
		}
	}()

	batch := make([]string, 0, maxItems)
	batchBytes := 0
	var batchLatestReceivedAtMS int64
	var batchTimer *time.Timer
	var batchTimerC <-chan time.Time
	stopBatchTimer := func() {
		if batchTimer == nil {
			return
		}
		if !batchTimer.Stop() {
			select {
			case <-batchTimer.C:
			default:
			}
		}
		batchTimer = nil
		batchTimerC = nil
	}

	readerDrained := false
	// drainReaderToPending closes the RESP connection to stop new TCP reads,
	// drains every already-decoded frame from batch and frameCh (unblocking a
	// reader goroutine holding a final decoded frame without dropping it), and
	// hands them to the pending queue before releasing subscribeBuffered.
	drainReaderToPending := func() {
		if readerDrained {
			return
		}
		readerDrained = true
		stopBatchTimer()
		_ = client.SetReadDeadline(time.Now())
		_ = client.Close()

		remaining := make([]string, 0, len(batch)+len(frameCh))
		if len(batch) > 0 {
			remaining = append(remaining, batch...)
			batch = nil
			batchBytes = 0
			batchLatestReceivedAtMS = 0
		}
		for ev := range frameCh {
			if ev.payload != "" {
				remaining = append(remaining, ev.payload)
			}
		}
		<-readerDone
		if len(remaining) > 0 {
			m.retainPendingSubscribeItems(cfg, remaining, subSourceID)
			m.subscribeBuffered.Add(-int32(len(remaining)))
		}
	}

	defer func() {
		stopBatchTimer()
		if !readerDrained {
			drainReaderToPending()
		}
		close(readerStop)
	}()

	flushBatch := func(publishHeartbeat bool) error {
		stopBatchTimer()
		if len(batch) == 0 {
			return nil
		}
		items := batch
		batchHeartbeatMS := batchLatestReceivedAtMS
		batch = make([]string, 0, maxItems)
		batchBytes = 0
		batchLatestReceivedAtMS = 0
		if err := m.ensureReceiptCapacity(ctx); err != nil {
			m.retainPendingSubscribeItems(cfg, items, subSourceID)
			m.subscribeBuffered.Add(-int32(len(items)))
			return err
		}
		batchStart := time.Now()
		onBusy := func() {
			obs.continuityRiskLatched = true
			m.setRunStatus(ctx, runID, func(status *Status) {
				status.SourceContinuityRisk = true
			})
		}
		err := m.processItemsForRun(ctx, cfg, items, subSourceID, "subscribe", onBusy)
		m.subscribeBuffered.Add(-int32(len(items)))
		if err != nil {
			return err
		}
		m.diagSubscribeBatches.Add(1)
		m.diagSubscribeEvents.Add(int64(len(items)))
		if publishHeartbeat {
			if batchHeartbeatMS <= 0 {
				batchHeartbeatMS = m.nowMS()
			}
			m.recordSubscribedHeartbeat(ctx, runID, cfg, subSourceID, targetID, obs, batchHeartbeatMS)
		}
		if len(frameCh) == 0 && len(batch) == 0 && !m.hasPendingUsage() {
			m.markMaintenanceLowWater(runID, batchStart)
		}
		return nil
	}

	handlePayload := func(payload string, receivedAtMS int64) error {
		if m.needsRunningProof(runID) {
			m.markRunningPoll(ctx, runID, cfg, "subscribe", false)
			if !m.needsRunningProof(runID) && !obs.observed {
				m.recordSubscribeDelayedProof(ctx, runID, cfg, subSourceID, targetID, obs)
			}
		}
		// Refresh control frames act as strict snapshot barriers: flush prior
		// events with pre-refresh snapshots, then apply refresh before newer events.
		if classifyUsageControlPayload(strings.TrimSpace(payload)) == usageControlRefresh {
			if err := flushBatch(true); err != nil {
				m.retainPendingSubscribeItems(cfg, []string{payload}, subSourceID)
				m.subscribeBuffered.Add(-1)
				return err
			}
			batch = append(batch, payload)
			batchBytes += len(payload)
			if receivedAtMS > batchLatestReceivedAtMS {
				batchLatestReceivedAtMS = receivedAtMS
			}
			return flushBatch(true)
		}
		batch = append(batch, payload)
		batchBytes += len(payload)
		if receivedAtMS > batchLatestReceivedAtMS {
			batchLatestReceivedAtMS = receivedAtMS
		}
		if len(batch) >= maxItems || batchBytes >= maxBytes || maxWindow <= 0 {
			return flushBatch(true)
		}
		if len(batch) == 1 {
			batchTimer = time.NewTimer(maxWindow)
			batchTimerC = batchTimer.C
		}
		return nil
	}

	activeHoldNotify := (<-chan struct{})(holdNotify)
	for {
		if promote != nil && subConnectedAtMS > 0 && m.nowMS()-subConnectedAtMS >= promote.stableReset.Milliseconds() {
			promote.reset()
		}
		select {
		case <-batchTimerC:
			batchTimer = nil
			batchTimerC = nil
			if err := flushBatch(true); err != nil {
				return false, false, err
			}
		case <-activeHoldNotify:
			// Abort batch waiting immediately under TrialHold and flush any
			// frames already collected while draining the closed reader channel.
			activeHoldNotify = nil
			if err := flushBatch(true); err != nil {
				return false, false, err
			}
		case ev, ok := <-frameCh:
			if !ok {
				if err := flushBatch(true); err != nil {
					return false, false, err
				}
				if ctx.Err() != nil {
					return false, !client.Poisoned() && client.AtIdleBoundary(), ctx.Err()
				}
				if holdTriggered.Load() || middleware.IsProcessTrialHoldActive() {
					if isCleanHold(nil) {
						return true, true, nil
					}
					return false, false, errors.New("subscribe interrupted with buffered frame")
				}
				return false, false, io.EOF
			}
			if ev.err != nil {
				if err := flushBatch(true); err != nil {
					return false, false, err
				}
				if ev.pingActive {
					if ctx.Err() != nil {
						return false, false, ctx.Err()
					}
					return false, false, ev.err
				}
				if ctx.Err() != nil {
					return false, !client.Poisoned() && !resp.IsStreamPoisoned(ev.err) && client.AtIdleBoundary(), ctx.Err()
				}
				if isAuthRefusal(ev.err) {
					return false, false, ev.err
				}
				if isCleanHold(ev.err) {
					return true, true, nil
				}
				return false, false, ev.err
			}
			if ev.isPong {
				// Flush any preceding frames without publishing a post-write wall
				// clock heartbeat, then publish the PONG's network receive time so
				// continuity never overtakes unpersisted data or post-dates the wire.
				if err := flushBatch(false); err != nil {
					return false, false, err
				}
				pongAtMS := ev.receivedAtMS
				if pongAtMS <= 0 {
					pongAtMS = m.nowMS()
				}
				m.recordSubscribedHeartbeat(ctx, runID, cfg, subSourceID, targetID, obs, pongAtMS)
				continue
			}
			if ev.idleTick {
				if err := flushBatch(true); err != nil {
					return false, false, err
				}
				if m.needsRunningProof(runID) {
					m.markRunningPoll(ctx, runID, cfg, "subscribe", true)
					if !m.needsRunningProof(runID) && !obs.observed {
						m.recordSubscribeDelayedProof(ctx, runID, cfg, subSourceID, targetID, obs)
					}
				}
				continue
			}
			if ev.payload != "" {
				if err := handlePayload(ev.payload, ev.receivedAtMS); err != nil {
					return false, false, err
				}
			}
		}
	}
}

func (m *Manager) recordSubscribeDelayedProof(
	ctx context.Context,
	runID uint64,
	cfg RuntimeConfig,
	subSourceID string,
	targetID string,
	obs *pollRunObservationState,
) {
	if obs.observed {
		return
	}
	preSeq, preSeqOK, preSeqConfigured := m.snapshotPreObserveSeq(ctx)
	if preSeqConfigured && !preSeqOK {
		return
	}
	nowMS := m.nowMS()
	incarnation, hasIncarnation := m.snapshotRuntimeIncarnation(ctx)
	budgetMS, verified := m.retentionBudget(runID, cfg)
	forceGap := obs.unreplayedLoss
	if delivered, err := m.notifyObserved(ctx, ObservationEvent{
		RunID:                   runID,
		Transport:               "subscribe",
		SourceID:                subSourceID,
		TargetID:                targetID,
		Incarnation:             incarnation,
		RetentionBudgetMS:       budgetMS,
		RetentionBudgetVerified: verified,
		ObservedAtMS:            nowMS,
		RetainedQueue:           true,
		InitialRunObserve:       true,
		ForceGapAdvance:         forceGap,
		HadPollError:            obs.hadPollError || forceGap,
		PreObserveSeq:           preSeq,
		PreObserveSeqSet:        preSeqOK,
	}, false); delivered && err == nil {
		m.clearRecoveredReceiptForTarget(ctx, runID, subSourceID, targetID, "subscribe")
		if forceGap {
			obs.continuityRiskLatched = true
		} else if !obs.continuityRiskLatched {
			m.setRunStatus(ctx, runID, func(status *Status) {
				status.SourceContinuityRisk = false
			})
		}
		obs.observed = true
		obs.hadPollError = false
		obs.unreplayedLoss = false
		obs.disconnectNotified = false
		obs.lastPersistedAtMS = nowMS
		obs.lastHealthyPollMS = nowMS
		obs.lastHealthySeq = preSeq
		obs.lastHealthySeqSet = preSeqOK
		obs.lastTransport = "subscribe"
		obs.lastSourceID = subSourceID
		obs.targetID = targetID
		obs.incarnation = incarnation
		obs.hasIncarnation = hasIncarnation
		obs.resetDrain()
		m.recordSubscribeRunState(subSourceID, targetID, incarnation, false)
	}
}

func (m *Manager) runHTTP(
	ctx context.Context,
	cancel context.CancelFunc,
	cfg RuntimeConfig,
	mode string,
	runID uint64,
	obs *pollRunObservationState,
	promote *autoPromoteState,
) (switchTarget string, promotedClient *resp.Client, runErr error) {
	client := httpqueue.New(cfg.CPAUpstreamURL, cfg.ManagementKey)
	m.mu.Lock()
	if m.httpClient != nil {
		client.HTTPClient = m.httpClient
	}
	m.mu.Unlock()
	sourceID := ComputeSourceID("http", cfg, "")
	backoff := time.Second

	for {
		if ctx.Err() != nil {
			m.flushRetainedStop(ctx, runID, valueOr(obs.lastTransport, "http"), cfg, valueOr(obs.lastSourceID, sourceID), obs)
			return "", nil, ctx.Err()
		}
		obs.healthyInAttempt = false
		promoted, err := m.consumeHTTPWithPromote(ctx, cancel, cfg, mode, client, sourceID, runID, obs, promote)
		if promoted != nil {
			if ctx.Err() != nil {
				_ = promoted.Close()
				noCancelCtx := context.WithoutCancel(ctx)
				obs.unreplayedLoss = true
				obs.continuityRiskLatched = true
				m.setRunStatus(noCancelCtx, runID, func(status *Status) {
					status.SourceContinuityRisk = true
				})
				subChannel := valueOr(cfg.Queue, m.base.Queue)
				subSourceID := ComputeSourceID("subscribe", cfg, subChannel)
				targetID := valueOr(obs.targetID, ComputeTargetID(cfg))
				m.recordSubscribeRunState(subSourceID, targetID, obs.incarnation, false)
				if !obs.disconnectNotified && !middleware.IsProcessTrialHoldActive() {
					if endDiscPoll, ok := m.beginPoll(); ok {
						obs.disconnectNotified = true
						m.notifyUnreplayedDisconnect(noCancelCtx, runID, "subscribe")
						endDiscPoll()
					}
				}
				m.flushRetainedStop(ctx, runID, valueOr(obs.lastTransport, "http"), cfg, valueOr(obs.lastSourceID, sourceID), obs)
				return "", nil, ctx.Err()
			}
			return "subscribe", promoted, nil
		}
		if ctx.Err() != nil {
			m.flushRetainedStop(ctx, runID, valueOr(obs.lastTransport, "http"), cfg, valueOr(obs.lastSourceID, sourceID), obs)
			return "", nil, ctx.Err()
		}
		if obs.healthyInAttempt {
			backoff = time.Second
		}
		if errors.Is(err, httpqueue.ErrUnsupported) && mode == "auto" {
			return "resp", nil, nil
		}
		if ctx.Err() == nil && isAuthRefusal(err) {
			// The CPA answered and refused the management credential. That is
			// terminal until the connection is rebound, and every retry would be
			// another failed authentication against a CPA that bans the address.
			m.refuseAuthRun(ctx, cancel, runID, err)
			return "", nil, nil
		}
		if err != nil {
			m.markRunError(ctx, runID, "http", err)
			sleep(ctx, backoff)
			backoff = nextBackoff(backoff)
		}
	}
}

func (m *Manager) runRESP(ctx context.Context, cancel context.CancelFunc, cfg RuntimeConfig, runID uint64, obs *pollRunObservationState) {
	queue := valueOr(cfg.Queue, m.base.Queue)
	popSide := valueOr(cfg.PopSide, m.base.PopSide)
	sourceID := ComputeSourceID("resp", cfg, queue)
	backoff := time.Second
	if obs == nil {
		obs = m.recoveredPollObservation(ctx, runID, cfg, sourceID)
	}

	for {
		if ctx.Err() != nil {
			m.flushRetainedStop(ctx, runID, "resp", cfg, sourceID, obs)
			return
		}
		if middleware.IsProcessTrialHoldActive() {
			if waitWhileTrialHoldActive(ctx) != nil {
				m.flushRetainedStop(ctx, runID, "resp", cfg, sourceID, obs)
				return
			}
			continue
		}
		client, err := resp.DialContext(ctx, cfg.CPAUpstreamURL, cfg.TLSSkipVerify)
		if err != nil {
			if ctx.Err() != nil {
				m.flushRetainedStop(ctx, runID, "resp", cfg, sourceID, obs)
				return
			}
			obs.resetDrain()
			if endErrPoll, ok := m.beginPoll(); ok {
				m.recordRetainedPollError(ctx, runID, "resp", cfg, obs, m.nowMS(), false)
				if !obs.observed && !obs.firstPollErrSent {
					obs.firstPollErrSent = true
					m.notifyFirstPollError(ctx, runID, "resp", err)
				}
				endErrPoll()
			} else {
				m.latchRetainedPollError(ctx, runID, cfg, obs, m.nowMS(), false)
				if waitWhileTrialHoldActive(ctx) != nil {
					m.flushRetainedStop(ctx, runID, "resp", cfg, sourceID, obs)
					return
				}
				continue
			}
			m.markRunError(ctx, runID, "connect", err)
			sleep(ctx, backoff)
			backoff = nextBackoff(backoff)
			continue
		}
		stopClose := context.AfterFunc(ctx, func() { _ = client.Close() })
		if err := client.Auth(cfg.ManagementKey); err != nil {
			stopClose()
			_ = client.Close()
			// A superseded run's late reply is not about the Collector running
			// now: the run ends without stopping it or recording its blocker.
			if ctx.Err() != nil {
				m.flushRetainedStop(ctx, runID, "resp", cfg, sourceID, obs)
				return
			}
			if isAuthRefusal(err) {
				m.refuseAuthRun(ctx, cancel, runID, err)
				return
			}
			obs.resetDrain()
			if endErrPoll, ok := m.beginPoll(); ok {
				m.recordRetainedPollError(ctx, runID, "resp", cfg, obs, m.nowMS(), false)
				if !obs.observed && !obs.firstPollErrSent {
					obs.firstPollErrSent = true
					m.notifyFirstPollError(ctx, runID, "resp", err)
				}
				endErrPoll()
			} else {
				m.latchRetainedPollError(ctx, runID, cfg, obs, m.nowMS(), false)
				if waitWhileTrialHoldActive(ctx) != nil {
					m.flushRetainedStop(ctx, runID, "resp", cfg, sourceID, obs)
					return
				}
				continue
			}
			m.markRunError(ctx, runID, "auth", err)
			sleep(ctx, backoff)
			backoff = nextBackoff(backoff)
			continue
		}
		backoff = time.Second
		err = m.consumeRESP(ctx, cfg, client, queue, popSide, sourceID, runID, obs)
		stopClose()
		_ = client.Close()
		if ctx.Err() != nil {
			m.flushRetainedStop(ctx, runID, "resp", cfg, sourceID, obs)
			return
		}
		if err != nil {
			obs.hadPollError = true
			m.markRunError(ctx, runID, "consume", err)
			sleep(ctx, backoff)
			backoff = nextBackoff(backoff)
		}
	}
}

func (m *Manager) tryPromoteToSubscribe(
	ctx context.Context,
	cancel context.CancelFunc,
	cfg RuntimeConfig,
	httpClient *httpqueue.Client,
	httpSourceID string,
	runID uint64,
	obs *pollRunObservationState,
	promote *autoPromoteState,
) (promotedClient *resp.Client, abortErr error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if promote == nil || m.nowMS() < promote.nextProbeAtMS || m.hasPendingUsage() || m.WritePressureActive() || middleware.IsProcessTrialHoldActive() || middleware.DatabaseMaintenanceOwnsWriteAuthority() {
		return nil, nil
	}
	defer func() {
		m.mu.Lock()
		if m.maintenancePromotionRunID == runID {
			m.maintenancePromotionRunID = 0
		}
		m.mu.Unlock()
	}()
	// Pre-Subscribe gate under a short-lived poll slot so TrialHold quiesce
	// never blocks on Dial/Auth/Subscribe and pre-observe/capacity errors abort
	// before SUBSCRIBE routes events exclusively to probeClient.
	endPrePoll, ok := m.beginPoll()
	if !ok {
		return nil, nil
	}
	if err := m.ensureReceiptCapacity(ctx); err != nil {
		endPrePoll()
		return nil, err
	}
	if _, preSeqOK, preSeqConfigured := m.snapshotPreObserveSeq(ctx); preSeqConfigured && !preSeqOK {
		endPrePoll()
		return nil, nil
	}
	endPrePoll()
	if middleware.IsProcessTrialHoldActive() {
		return nil, nil
	}

	channel := valueOr(cfg.Queue, m.base.Queue)
	subSourceID := ComputeSourceID("subscribe", cfg, channel)
	targetID := valueOr(obs.targetID, ComputeTargetID(cfg))

	probeCtx, cancelProbe := context.WithTimeout(ctx, m.getPromoteProbeTimeout())
	defer cancelProbe()
	var holdTriggered atomic.Bool
	probeDone := make(chan struct{})
	defer close(probeDone)
	if holdCh := middleware.TrialHoldActivatedChan(); holdCh != nil {
		go func() {
			select {
			case <-holdCh:
				holdTriggered.Store(true)
				cancelProbe()
			case <-probeDone:
			case <-ctx.Done():
			}
		}()
	}

	var probeClient *resp.Client
	handOff := false
	subscribed := false
	var endPoll func()
	failClosedPromote := func() {
		if !subscribed {
			return
		}
		m.diagPromoteAborts.Add(1)
		noCancelCtx := context.Background()
		if ctx != nil {
			noCancelCtx = context.WithoutCancel(ctx)
		}
		obs.unreplayedLoss = true
		obs.continuityRiskLatched = true
		m.setRunStatus(noCancelCtx, runID, func(status *Status) {
			status.SourceContinuityRisk = true
		})
		m.recordSubscribeRunState(subSourceID, targetID, obs.incarnation, false)
		underTrialHold := holdTriggered.Load() || middleware.IsProcessTrialHoldActive()
		if !obs.disconnectNotified && !underTrialHold {
			if endPoll != nil {
				obs.disconnectNotified = true
				m.notifyUnreplayedDisconnect(noCancelCtx, runID, "subscribe")
			} else if endDiscPoll, discOK := m.beginPoll(); discOK {
				obs.disconnectNotified = true
				m.notifyUnreplayedDisconnect(noCancelCtx, runID, "subscribe")
				endDiscPoll()
			}
		}
	}
	defer func() {
		if !handOff {
			if probeClient != nil {
				_ = probeClient.Close()
			}
			failClosedPromote()
		}
		if endPoll != nil {
			endPoll()
		}
	}()

	var err error
	probeClient, err = resp.DialContext(probeCtx, cfg.CPAUpstreamURL, cfg.TLSSkipVerify)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if holdTriggered.Load() || middleware.IsProcessTrialHoldActive() {
			return nil, nil
		}
		promote.onProbeFailure(m.nowMS(), isStructuralSubscribeUnsupported(err))
		return nil, nil
	}

	stopProbeClose := context.AfterFunc(probeCtx, func() { _ = probeClient.Close() })
	if err := probeClient.Auth(cfg.ManagementKey); err != nil {
		stopProbeClose()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if isAuthRefusal(err) {
			m.refuseAuthRun(ctx, cancel, runID, err)
			return nil, err
		}
		if holdTriggered.Load() || middleware.IsProcessTrialHoldActive() {
			return nil, nil
		}
		promote.onProbeFailure(m.nowMS(), isStructuralSubscribeUnsupported(err))
		return nil, nil
	}
	m.mu.Lock()
	if m.starts == runID {
		m.maintenancePromotionRunID = runID
	}
	m.mu.Unlock()
	if middleware.DatabaseMaintenanceOwnsWriteAuthority() || probeCtx.Err() != nil {
		stopProbeClose()
		return nil, nil
	}
	if err := probeClient.Subscribe(channel); err != nil {
		stopProbeClose()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if isAuthRefusal(err) {
			m.refuseAuthRun(ctx, cancel, runID, err)
			return nil, err
		}
		if holdTriggered.Load() || middleware.IsProcessTrialHoldActive() {
			return nil, nil
		}
		promote.onProbeFailure(m.nowMS(), isStructuralSubscribeUnsupported(err))
		return nil, nil
	}
	// probeClient is now actively subscribed: CPA routes new events to it
	// exclusively, so any subsequent abort without handoff must fail closed.
	subscribed = true
	if !stopProbeClose() {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if holdTriggered.Load() || middleware.IsProcessTrialHoldActive() {
			return nil, nil
		}
		promote.onProbeFailure(m.nowMS(), false)
		return nil, nil
	}

	if holdTriggered.Load() || middleware.IsProcessTrialHoldActive() {
		return nil, nil
	}
	var pollOK bool
	endPoll, pollOK = m.beginPoll()
	if !pollOK {
		endPoll = nil
		return nil, nil
	}

	if err := m.ensureReceiptCapacity(ctx); err != nil {
		return nil, err
	}
	preSeq, preSeqOK, preSeqConfigured := m.snapshotPreObserveSeq(ctx)
	if preSeqConfigured && !preSeqOK {
		promote.onProbeFailure(m.nowMS(), false)
		return nil, nil
	}

	// Final bounded HTTP drain before handing off live probeClient to consumeSubscribe.
	// Any post-SUBSCRIBE abort closes probeClient unread and fails closed.
	batchSize := m.batchSize(cfg)
	maxBatches := m.getSubscribeDrainMaxBatches()
	drainDeadline := time.Now().Add(m.getSubscribeDrainMaxDuration())
	for round := range maxBatches {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if holdTriggered.Load() || middleware.IsProcessTrialHoldActive() {
			return nil, nil
		}
		if time.Now().After(drainDeadline) {
			promote.onProbeFailure(m.nowMS(), false)
			return nil, nil
		}
		popStartedAtMS := m.nowMS()
		items, popErr := httpClient.Pop(ctx, batchSize)
		if popErr != nil {
			// Inspect complete decoded prefix and Pop uncertainty BEFORE checking
			// ctx.Err() so cancellation mid-partial response preserves decoded
			// items and latches the unknown remainder.
			uncertainPop := httpqueue.IsUncertainPop(popErr)
			if uncertainPop {
				m.recordUncertainPopForTarget(httpSourceID, targetID, "http", popStartedAtMS)
			}
			if len(items) > 0 {
				popErr = errors.Join(popErr, m.processItemsForRunWithOutcome(ctx, cfg, items, httpSourceID, "http", uncertainPop, nil))
			}
			obs.resetDrain()
			m.recordRetainedPollError(ctx, runID, "http", cfg, obs, popStartedAtMS, uncertainPop)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if isAuthRefusal(popErr) {
				m.refuseAuthRun(ctx, cancel, runID, popErr)
				return nil, popErr
			}
			promote.onProbeFailure(m.nowMS(), false)
			return nil, popErr
		}
		persistenceRetried := false
		if len(items) > 0 {
			if procErr := m.processItemsForRun(ctx, cfg, items, httpSourceID, "http", func() {
				persistenceRetried = true
				if probeClient != nil {
					_ = probeClient.Close()
				}
				m.markPersistenceStall(ctx, runID, cfg, obs, popStartedAtMS)
				failClosedPromote()
			}); procErr != nil {
				m.markPersistenceStall(ctx, runID, cfg, obs, popStartedAtMS)
				m.recordRetainedPollError(ctx, runID, "http", cfg, obs, m.nowMS(), len(items) > 0 && !m.hasPendingUsage())
				promote.onProbeFailure(m.nowMS(), false)
				return nil, procErr
			}
		}
		if persistenceRetried {
			m.noteRetainedPersistenceRecovery(ctx, runID, "http", cfg, obs, popStartedAtMS)
			promote.onProbeFailure(m.nowMS(), false)
			return nil, nil
		}
		if len(items) < batchSize {
			break
		}
		if round == maxBatches-1 {
			// Queue still returned a full batch at cap: abort promotion and fail
			// closed so runHTTP drains the remaining HTTP backlog with a gap.
			promote.onProbeFailure(m.nowMS(), false)
			return nil, nil
		}
	}

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if holdTriggered.Load() || middleware.IsProcessTrialHoldActive() {
		return nil, nil
	}

	nowMS := m.nowMS()
	incarnation, hasIncarnation := m.snapshotRuntimeIncarnation(ctx)
	budgetMS, verified := m.retentionBudget(runID, cfg)
	effectiveBudget := budgetMS
	if !verified {
		effectiveBudget = MaxRetainedQueueOutageMS
	}
	var outageMS int64
	if obs.observed && obs.lastHealthyPollMS > 0 && nowMS >= obs.lastHealthyPollMS {
		outageMS = nowMS - obs.lastHealthyPollMS
	}
	forceGap := obs.unreplayedLoss ||
		(obs.observed && (effectiveBudget <= 0 || outageMS > effectiveBudget))
	if forceGap {
		obs.unreplayedLoss = true
		obs.continuityRiskLatched = true
		m.setRunStatus(ctx, runID, func(status *Status) {
			status.SourceContinuityRisk = true
		})
		if !obs.disconnectNotified && !holdTriggered.Load() && !middleware.IsProcessTrialHoldActive() {
			obs.disconnectNotified = true
			m.notifyUnreplayedDisconnect(context.WithoutCancel(ctx), runID, "subscribe")
		}
	}

	delivered, obsErr := m.notifyObserved(ctx, ObservationEvent{
		RunID:                   runID,
		Transport:               "subscribe",
		SourceID:                subSourceID,
		TargetID:                targetID,
		Incarnation:             incarnation,
		RetentionBudgetMS:       budgetMS,
		RetentionBudgetVerified: verified,
		ObservedAtMS:            nowMS,
		RetainedQueue:           true,
		InitialRunObserve:       !obs.observed,
		ForceGapAdvance:         forceGap,
		HadPollError:            obs.hadPollError || forceGap,
		OutageMS:                outageMS,
		PreObserveSeq:           preSeq,
		PreObserveSeqSet:        preSeqOK,
	}, false)
	if !delivered || obsErr != nil {
		promote.onProbeFailure(m.nowMS(), false)
		return nil, obsErr
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if holdTriggered.Load() || middleware.IsProcessTrialHoldActive() {
		return nil, nil
	}
	m.markRunning(ctx, runID, cfg, "subscribe")
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if holdTriggered.Load() || middleware.IsProcessTrialHoldActive() {
		return nil, nil
	}
	m.clearRecoveredReceiptForTarget(ctx, runID, subSourceID, targetID, "subscribe")
	if forceGap {
		obs.continuityRiskLatched = true
	} else if !obs.continuityRiskLatched {
		m.setRunStatus(ctx, runID, func(status *Status) {
			status.SourceContinuityRisk = false
		})
	}
	obs.observed = true
	obs.hadPollError = false
	obs.unreplayedLoss = false
	obs.disconnectNotified = false
	obs.lastPersistedAtMS = nowMS
	obs.lastHealthyPollMS = nowMS
	obs.lastHealthySeq = preSeq
	obs.lastHealthySeqSet = preSeqOK
	obs.lastTransport = "subscribe"
	obs.lastSourceID = subSourceID
	obs.targetID = targetID
	obs.incarnation = incarnation
	obs.hasIncarnation = hasIncarnation
	obs.resetDrain()
	m.recordSubscribeRunState(subSourceID, targetID, incarnation, false)
	handOff = true
	return probeClient, nil
}

func (m *Manager) consumeHTTP(ctx context.Context, cfg RuntimeConfig, client *httpqueue.Client, sourceID string, runID uint64, obs *pollRunObservationState) error {
	_, err := m.consumeHTTPWithPromote(ctx, nil, cfg, "http", client, sourceID, runID, obs, nil)
	return err
}

func (m *Manager) consumeHTTPWithPromote(
	ctx context.Context,
	cancel context.CancelFunc,
	cfg RuntimeConfig,
	mode string,
	client *httpqueue.Client,
	sourceID string,
	runID uint64,
	obs *pollRunObservationState,
	promote *autoPromoteState,
) (*resp.Client, error) {
	pollInterval := m.pollInterval(cfg)
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	batchSize := m.batchSize(cfg)
	cadenceElapsed := true
	targetID := valueOr(obs.targetID, ComputeTargetID(cfg))
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		endPoll, ok := m.beginPoll()
		if !ok {
			if err := waitWhileTrialHoldActive(ctx); err != nil {
				return nil, err
			}
			cadenceElapsed = true
			continue
		}
		pollStarted := time.Now()
		if err := m.ensureReceiptCapacity(ctx); err != nil {
			endPoll()
			return nil, err
		}
		popStartedAtMS := m.nowMS()
		preSeq, preSeqOK, preSeqConfigured := m.snapshotPreObserveSeq(ctx)
		if preSeqConfigured && !preSeqOK {
			obs.resetDrain()
			m.recordRetainedPollError(ctx, runID, "http", cfg, obs, popStartedAtMS, false)
			if !obs.observed && !obs.firstPollErrSent {
				obs.firstPollErrSent = true
				m.notifyFirstPollError(ctx, runID, "http", errPreObserveSeqUnavailable)
			}
			endPoll()
			return nil, errPreObserveSeqUnavailable
		}
		items, err := client.Pop(ctx, batchSize)
		if err != nil {
			uncertainPop := httpqueue.IsUncertainPop(err)
			// Preserve complete entries from a partial consuming response
			// without treating that response as a successful drain.
			if uncertainPop {
				m.recordUncertainPopForTarget(sourceID, targetID, "http", popStartedAtMS)
			}
			if len(items) > 0 {
				err = errors.Join(err, m.processItemsForRunWithOutcome(ctx, cfg, items, sourceID, "http", uncertainPop, nil))
			}
			obs.resetDrain()
			if !errors.Is(err, httpqueue.ErrUnsupported) {
				m.recordRetainedPollError(ctx, runID, "http", cfg, obs, popStartedAtMS, uncertainPop)
				if !obs.observed && !obs.firstPollErrSent {
					obs.firstPollErrSent = true
					m.notifyFirstPollError(ctx, runID, "http", err)
				}
			}
			endPoll()
			return nil, err
		}
		persistenceRetried := false
		if err := m.processItemsForRun(ctx, cfg, items, sourceID, "http", func() {
			persistenceRetried = true
			m.markPersistenceStall(ctx, runID, cfg, obs, popStartedAtMS)
		}); err != nil {
			obs.resetDrain()
			m.markPersistenceStall(ctx, runID, cfg, obs, popStartedAtMS)
			m.recordRetainedPollError(ctx, runID, "http", cfg, obs, m.nowMS(), len(items) > 0 && !m.hasPendingUsage())
			endPoll()
			return nil, err
		}
		if persistenceRetried {
			// The receipt is now committed, but the queue could have aged or
			// accumulated new messages during the local write outage. Require
			// a fresh drain observation rather than treating the old partial
			// response as proof of current coverage.
			m.markRunningPoll(ctx, runID, cfg, "http", cadenceElapsed)
			m.noteRetainedPersistenceRecovery(ctx, runID, "http", cfg, obs, popStartedAtMS)
			endPoll()
			cadenceElapsed = false
			continue
		}
		needsDrainObserve := !obs.observed || obs.unreplayedLoss || obs.hadPollError
		if needsDrainObserve {
			if !obs.drainingInitial || (preSeqConfigured && obs.drainPreSeqSet && preSeq != obs.drainPreSeq) {
				obs.drainingInitial = true
				obs.drainPreSeq = preSeq
				obs.drainPreSeqSet = preSeqOK
			}
			if len(items) >= batchSize {
				m.markRunningPoll(ctx, runID, cfg, "http", cadenceElapsed)
				endPoll()
				cadenceElapsed = false
				continue
			}
		} else {
			obs.resetDrain()
		}
		m.recordRetainedPollSuccess(ctx, runID, "http", cfg, sourceID, obs, popStartedAtMS, preSeq, preSeqOK)
		m.markRunningPoll(ctx, runID, cfg, "http", cadenceElapsed)
		if len(items) < batchSize {
			m.markMaintenanceLowWater(runID, pollStarted)
		}
		endPoll()
		if len(items) < batchSize {
			if mode == "auto" && promote != nil && !obs.drainingInitial && !obs.unreplayedLoss && !obs.hadPollError &&
				!m.hasPendingUsage() && !middleware.IsProcessTrialHoldActive() && m.nowMS() >= promote.nextProbeAtMS {
				promoted, promoteErr := m.tryPromoteToSubscribe(ctx, cancel, cfg, client, sourceID, runID, obs, promote)
				if promoted != nil {
					return promoted, nil
				}
				if promoteErr != nil {
					return nil, promoteErr
				}
			}
			if !cadenceElapsed {
				// A multi-batch drain burst can outlast pollInterval and leave
				// a stale tick buffered in ticker.C; reset so idle polling
				// waits a full pollInterval after the queue drains.
				ticker.Reset(pollInterval)
				select {
				case <-ticker.C:
				default:
				}
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-ticker.C:
				cadenceElapsed = true
				continue
			}
		}
		cadenceElapsed = false
	}
}

func (m *Manager) consumeRESP(ctx context.Context, cfg RuntimeConfig, client *resp.Client, queue string, popSide string, sourceID string, runID uint64, obs *pollRunObservationState) error {
	pollInterval := m.pollInterval(cfg)
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	batchSize := m.batchSize(cfg)
	cadenceElapsed := true
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		endPoll, ok := m.beginPoll()
		if !ok {
			if err := waitWhileTrialHoldActive(ctx); err != nil {
				return err
			}
			cadenceElapsed = true
			continue
		}
		pollStarted := time.Now()
		if err := m.ensureReceiptCapacity(ctx); err != nil {
			endPoll()
			return err
		}
		popStartedAtMS := m.nowMS()
		preSeq, preSeqOK, preSeqConfigured := m.snapshotPreObserveSeq(ctx)
		if preSeqConfigured && !preSeqOK {
			obs.resetDrain()
			m.recordRetainedPollError(ctx, runID, "resp", cfg, obs, popStartedAtMS, false)
			if !obs.observed && !obs.firstPollErrSent {
				obs.firstPollErrSent = true
				m.notifyFirstPollError(ctx, runID, "resp", errPreObserveSeqUnavailable)
			}
			endPoll()
			return errPreObserveSeqUnavailable
		}
		targetID := valueOr(obs.targetID, ComputeTargetID(cfg))
		items, err := client.Pop(queue, popSide, batchSize)
		if err != nil {
			uncertainPop := resp.IsUncertainPop(err)
			// Preserve complete RESP entries without treating a partial
			// consuming response as a successful drain.
			if uncertainPop {
				m.recordUncertainPopForTarget(sourceID, targetID, "resp", popStartedAtMS)
			}
			if len(items) > 0 {
				err = errors.Join(err, m.processItemsForRunWithOutcome(ctx, cfg, items, sourceID, "resp", uncertainPop, nil))
			}
			obs.resetDrain()
			m.recordRetainedPollError(ctx, runID, "resp", cfg, obs, popStartedAtMS, uncertainPop)
			if !obs.observed && !obs.firstPollErrSent {
				obs.firstPollErrSent = true
				m.notifyFirstPollError(ctx, runID, "resp", err)
			}
			endPoll()
			return err
		}
		persistenceRetried := false
		if err := m.processItemsForRun(ctx, cfg, items, sourceID, "resp", func() {
			persistenceRetried = true
			m.markPersistenceStall(ctx, runID, cfg, obs, popStartedAtMS)
		}); err != nil {
			obs.resetDrain()
			m.markPersistenceStall(ctx, runID, cfg, obs, popStartedAtMS)
			m.recordRetainedPollError(ctx, runID, "resp", cfg, obs, m.nowMS(), len(items) > 0 && !m.hasPendingUsage())
			endPoll()
			return err
		}
		if persistenceRetried {
			// The receipt is now committed, but the queue could have aged or
			// accumulated new messages during the local write outage. Require
			// a fresh drain observation rather than treating the old partial
			// response as proof of current coverage.
			m.markRunningPoll(ctx, runID, cfg, "resp", cadenceElapsed)
			m.noteRetainedPersistenceRecovery(ctx, runID, "resp", cfg, obs, popStartedAtMS)
			endPoll()
			cadenceElapsed = false
			continue
		}
		needsDrainObserve := !obs.observed || obs.unreplayedLoss || obs.hadPollError
		if needsDrainObserve {
			if !obs.drainingInitial || (preSeqConfigured && obs.drainPreSeqSet && preSeq != obs.drainPreSeq) {
				obs.drainingInitial = true
				obs.drainPreSeq = preSeq
				obs.drainPreSeqSet = preSeqOK
			}
			if len(items) >= batchSize {
				m.markRunningPoll(ctx, runID, cfg, "resp", cadenceElapsed)
				endPoll()
				cadenceElapsed = false
				continue
			}
		} else {
			obs.resetDrain()
		}
		m.recordRetainedPollSuccess(ctx, runID, "resp", cfg, sourceID, obs, popStartedAtMS, preSeq, preSeqOK)
		m.markRunningPoll(ctx, runID, cfg, "resp", cadenceElapsed)
		if len(items) < batchSize {
			m.markMaintenanceLowWater(runID, pollStarted)
		}
		endPoll()
		if len(items) < batchSize {
			if !cadenceElapsed {
				ticker.Reset(pollInterval)
				select {
				case <-ticker.C:
				default:
				}
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-ticker.C:
				cadenceElapsed = true
				continue
			}
		}
		cadenceElapsed = false
	}
}

type deadLetterReconcileRequest struct {
	ctx         context.Context
	allowReplay bool
	resp        chan deadLetterReconcileResult
}

type deadLetterReconcileResult struct {
	outcome DeadLetterReconciliation
	err     error
}

type pendingDeadLetter struct {
	payload string
	err     error
}

// The Manager retains a single received batch until its local persistence stages
// complete. Transport cancellation ends the processor, not ownership. A later
// run resumes it before issuing any new consuming command. This is in-memory,
// not a crash-durable inbox.
type receiptRecovery struct {
	sourceID     string
	targetID     string
	transport    string
	receivedAtMS int64
	uncertainPop bool
}

func isCrossTransportContinuous(left, right string) bool {
	l := strings.ToLower(strings.TrimSpace(left))
	r := strings.ToLower(strings.TrimSpace(right))
	return (l == "http" && r == "subscribe") || (l == "subscribe" && r == "http")
}

func (r receiptRecovery) sameTargetOrSource(sourceID string, targetID string, transport string) bool {
	if targetID != "" && r.targetID != "" && targetID != r.targetID {
		return false
	}
	if sourceID != "" && r.sourceID == sourceID {
		return true
	}
	if targetID != "" && r.targetID == targetID {
		return isCrossTransportContinuous(r.transport, transport)
	}
	return false
}

type pendingUsageBatch struct {
	recovery                receiptRecovery
	cfg                     RuntimeConfig
	events                  []usage.Event
	deadLetters             []pendingDeadLetter
	rawItemsCount           int
	rawItemsBytes           int64
	needsEnrich             bool
	refreshBefore           bool
	refreshAfter            bool
	deadLetterNext          int
	deadLetterUncertain     bool
	deadLetterAttemptedAtMS int64
	deadLetterBeforeID      int64
	deadLetterBeforeIDSet   bool
	usageCommitted          bool
	usageUncertain          bool
	inserted                []usage.Event
	handoff                 bool
	quotaComplete           bool
	effectsUncertain        bool
}

func (m *Manager) acquireReceiptRun(ctx context.Context) bool {
	m.runGateOnce.Do(func() { m.runGate = make(chan struct{}, 1) })
	select {
	case m.runGate <- struct{}{}:
		if ctx.Err() != nil {
			m.releaseReceiptRun()
			return false
		}
		return true
	case <-ctx.Done():
		return false
	}
}

func (m *Manager) releaseReceiptRun() {
	<-m.runGate
}

func (m *Manager) processItems(ctx context.Context, cfg RuntimeConfig, items []string) error {
	return m.processItemsForRun(ctx, cfg, items, "", "", nil)
}

func (m *Manager) processItemsForRun(ctx context.Context, cfg RuntimeConfig, items []string, sourceID string, transport string, onBusy func()) error {
	return m.processItemsForRunWithOutcome(ctx, cfg, items, sourceID, transport, false, onBusy)
}

func (m *Manager) processItemsForRunWithOutcome(ctx context.Context, cfg RuntimeConfig, items []string, sourceID string, transport string, uncertainPop bool, onBusy func()) error {
	if len(items) == 0 {
		return nil
	}
	m.lockPending()
	defer m.unlockPending()
	// Production runs hold runGate across POP and processing; reaching this
	// branch would violate admission ownership. Never overwrite an old receipt.
	if m.pending != nil {
		return errors.New("collector receipt already pending")
	}
	var bytes int64
	for _, item := range items {
		bytes += int64(len(item))
	}
	batch := &pendingUsageBatch{
		cfg:           cfg,
		events:        make([]usage.Event, 0, len(items)),
		rawItemsCount: len(items),
		rawItemsBytes: bytes,
		needsEnrich:   true,
		recovery: receiptRecovery{
			sourceID:     sourceID,
			targetID:     ComputeTargetID(cfg),
			transport:    transport,
			receivedAtMS: m.nowMS(),
			uncertainPop: uncertainPop,
		},
	}
	m.pending = batch
	m.hasPending.Store(true)
	totalItems, totalBytes := m.pendingTotalsLocked()
	m.setStatus(func(status *Status) {
		now := time.Now().UnixMilli()
		status.LastConsumedAt = now
		status.PendingItems = totalItems
		status.PendingBytes = totalBytes
		if status.PendingSince == 0 {
			status.PendingSince = now
		}
	})
	for _, item := range items {
		payload := strings.TrimSpace(item)
		if payload == "" {
			continue
		}
		if control := classifyUsageControlPayload(payload); control != usageControlNone {
			if control == usageControlRefresh && m.snapshotResolver != nil {
				m.snapshotResolver.clear()
			}
			continue
		}
		event, err := usage.NormalizeRaw([]byte(payload))
		if err != nil {
			batch.deadLetters = append(batch.deadLetters, pendingDeadLetter{payload: item, err: err})
			continue
		}
		batch.events = append(batch.events, event)
	}
	// Enrich once, with the receipt's own configuration, never with a
	// replacement source during replay. If cancelled before enrichment
	// completes, keep needsEnrich=true so resumePendingUsage can enrich with
	// the receipt's original cfg before committing.
	if ctx.Err() == nil {
		m.enrichAccountSnapshots(ctx, cfg, batch.events)
		if ctx.Err() == nil {
			batch.needsEnrich = false
		}
	}
	return m.persistPendingUsage(ctx, onBusy)
}

func (m *Manager) recordRecoveredReceipt(recovery receiptRecovery) {
	if m == nil || recovery.sourceID == "" {
		return
	}
	m.mu.Lock()
	prev := m.recoveredReceipt
	if prev.sameTargetOrSource(recovery.sourceID, recovery.targetID, recovery.transport) {
		if prev.uncertainPop {
			recovery.uncertainPop = true
		}
		if prev.receivedAtMS > 0 && (recovery.receivedAtMS <= 0 || prev.receivedAtMS < recovery.receivedAtMS) {
			recovery.receivedAtMS = prev.receivedAtMS
		}
	}
	m.recoveredReceipt = recovery
	m.mu.Unlock()
}

// retainPendingSubscribeItems preserves already-decoded subscribe payloads
// across cancellation or handoff boundaries, splitting on refresh control
// frames so pre- and post-refresh events stay ordered in the pending queue.
func (m *Manager) retainPendingSubscribeItems(cfg RuntimeConfig, items []string, sourceID string) {
	if m == nil || len(items) == 0 {
		return
	}
	m.lockPending()
	defer m.unlockPending()

	nowMS := m.nowMS()
	targetID := ComputeTargetID(cfg)
	var current *pendingUsageBatch
	pendingRefresh := false

	enqueueCurrent := func() {
		if current == nil || (len(current.events) == 0 && len(current.deadLetters) == 0 && !current.refreshBefore) {
			current = nil
			return
		}
		if m.pending == nil {
			m.pending = current
		} else {
			m.pendingQueue = append(m.pendingQueue, current)
		}
		current = nil
	}

	for _, item := range items {
		payload := strings.TrimSpace(item)
		if payload == "" {
			continue
		}
		if control := classifyUsageControlPayload(payload); control != usageControlNone {
			if control == usageControlRefresh {
				enqueueCurrent()
				pendingRefresh = true
			}
			continue
		}
		if current == nil {
			current = &pendingUsageBatch{
				cfg:           cfg,
				needsEnrich:   true,
				refreshBefore: pendingRefresh,
				handoff:       true,
				recovery: receiptRecovery{
					sourceID:     sourceID,
					targetID:     targetID,
					transport:    "subscribe",
					receivedAtMS: nowMS,
				},
			}
			pendingRefresh = false
		}
		current.rawItemsCount++
		current.rawItemsBytes += int64(len(item))
		event, err := usage.NormalizeRaw([]byte(payload))
		if err != nil {
			current.deadLetters = append(current.deadLetters, pendingDeadLetter{payload: item, err: err})
			continue
		}
		current.events = append(current.events, event)
	}
	enqueueCurrent()
	if pendingRefresh {
		// Keep trailing refresh strictly ordered after all queued pre-refresh
		// batches rather than clearing the snapshot cache prematurely.
		if len(m.pendingQueue) > 0 {
			m.pendingQueue[len(m.pendingQueue)-1].refreshAfter = true
		} else if m.pending != nil {
			m.pending.refreshAfter = true
		} else if m.snapshotResolver != nil {
			m.snapshotResolver.clear()
		}
	}

	if m.pending != nil {
		m.hasPending.Store(true)
		totalItems, totalBytes := m.pendingTotalsLocked()
		m.setStatus(func(status *Status) {
			now := time.Now().UnixMilli()
			status.LastConsumedAt = now
			status.PendingItems = totalItems
			status.PendingBytes = totalBytes
			if status.PendingSince == 0 {
				status.PendingSince = now
			}
		})
	}
}

func (m *Manager) resumePendingUsage(ctx context.Context) error {
	if err := m.lockPendingCtx(ctx); err != nil {
		return err
	}
	defer m.unlockPending()
	for m.pending != nil {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if m.pending.refreshBefore {
			if m.snapshotResolver != nil {
				m.snapshotResolver.clear()
			}
			m.pending.refreshBefore = false
		}
		if m.pending.needsEnrich && !m.pending.usageCommitted && len(m.pending.events) > 0 {
			m.enrichAccountSnapshots(ctx, m.pending.cfg, m.pending.events)
			if ctx == nil || ctx.Err() == nil {
				m.pending.needsEnrich = false
			}
		}
		m.pending.handoff = true
		recovery := m.pending.recovery
		if recovery.targetID == "" && (m.pending.cfg.CPAUpstreamURL != "" || m.pending.cfg.ManagementKey != "") {
			recovery.targetID = ComputeTargetID(m.pending.cfg)
		}
		if err := m.persistPendingUsage(ctx, nil); err != nil {
			return err
		}
		m.recordRecoveredReceipt(recovery)
	}
	return nil
}

// persistPendingUsage runs with pendingMu held, never with the status mutex held.
// Definite BUSY/LOCKED failures may be retried without changing event identity.
// Other usage errors keep ownership and retry slowly through the existing
// identity ledger. Dead letter pre-commit failures can also retry; an
// ambiguous commit must stop automatic replay instead of duplicating an item.
func (m *Manager) persistPendingUsage(ctx context.Context, onBusy func()) error {
	return m.persistPendingUsageLocked(ctx, onBusy, true)
}

func (m *Manager) persistPendingUsageLocked(ctx context.Context, onBusy func(), allowWaitBlocked bool) error {
	batch := m.pending
	if batch == nil {
		return nil
	}
	defer func() {
		if m.pending != nil && ctx.Err() != nil {
			blocked := m.pending.deadLetterUncertain
			m.setStatus(func(status *Status) {
				if blocked {
					status.PersistenceBlocked = true
				}
				status.LastPersistError = "usage receipt retained after collector cancellation"
				if status.PersistenceBlocked {
					status.LastPersistError = "usage receipt blocked; persistence outcome requires reconciliation"
				}
			})
			log.Printf("collector: stopped with an unresolved in-memory usage receipt")
		}
	}()
	if !batch.usageCommitted {
		writeUsage := func() error {
			m.activeWriteInFlight.Add(1)
			startedAt := time.Now()
			result, err := m.store.InsertEvents(ctx, batch.events)
			elapsedMS := time.Since(startedAt).Milliseconds()
			m.activeWriteInFlight.Add(-1)
			if err != nil {
				if sqliteutil.IsBusyError(err) {
					m.diagRawInsertBusyRetries.Add(1)
					m.lastWriteBusyAtMS.Store(m.nowMS())
				} else {
					batch.usageUncertain = true
				}
				return err
			}
			m.recordBatchInsertTiming(len(batch.events), elapsedMS)
			batch.usageCommitted = true
			batch.inserted = insertedEvents(batch.events, result.InsertedEventHashes)
			m.setStatus(func(status *Status) {
				if result.Inserted > 0 || result.Skipped > 0 {
					status.LastInsertedAt = time.Now().UnixMilli()
					status.TotalInserted += int64(result.Inserted)
					status.TotalSkipped += int64(result.Skipped)
				}
				// A skipped hash after an ambiguous write proves the raw fact,
				// not whether post-commit actions ran. Never replay those
				// actions blindly or present them as reconciled.
				if batch.usageUncertain && result.Skipped > 0 {
					status.PostCommitUncertain += int64(result.Skipped)
				}
			})
			return nil
		}
		var err error
		if allowWaitBlocked {
			err = m.retryPendingWrite(ctx, onBusy, writeUsage, true)
		} else {
			err = writeUsage()
		}
		if err != nil {
			return err
		}
	}
	for batch.deadLetterNext < len(batch.deadLetters) {
		item := batch.deadLetters[batch.deadLetterNext]
		if batch.deadLetterUncertain {
			exists, err := m.probeDeadLetterCommitted(ctx, batch, item)
			if err == nil && exists {
				m.advanceReconciledDeadLetter(batch)
				continue
			}
			if !allowWaitBlocked {
				m.setStatus(func(status *Status) {
					status.PersistenceBlocked = true
					status.LastPersistError = "dead letter write outcome uncertain; automatic replay blocked"
				})
				if err != nil {
					return err
				}
				return deadletterrepo.ErrCommitUncertain
			}
			if onBusy != nil {
				onBusy()
			}
			m.waitingDeadLetterReconcile.Store(true)
			m.setStatus(func(status *Status) {
				status.PersistenceBlocked = true
				status.LastPersistError = "dead letter write outcome uncertain; automatic replay blocked"
			})
			reconciled, waitErr := m.waitForDeadLetterReconciliation(ctx, batch, item)
			if waitErr != nil {
				return waitErr
			}
			if reconciled {
				continue
			}
		}
		writeDeadLetter := func() error {
			if idRec, ok := any(m.store).(deadLetterIDReconciler); ok {
				maxID, maxErr := idRec.DeadLetterMaxID(ctx)
				if maxErr != nil {
					return maxErr
				}
				batch.deadLetterBeforeID = maxID
				batch.deadLetterBeforeIDSet = true
			}
			batch.deadLetterAttemptedAtMS = time.Now().UnixMilli()
			err := m.store.AddDeadLetter(ctx, item.payload, item.err)
			if err == nil {
				batch.deadLetterNext++
				batch.deadLetterBeforeIDSet = false
				batch.deadLetterBeforeID = 0
				m.setStatus(func(status *Status) { status.DeadLetters++ })
			} else if errors.Is(err, deadletterrepo.ErrCommitUncertain) {
				batch.deadLetterUncertain = true
				m.deadLetterBlocked.Store(true)
			}
			return err
		}
		var err error
		if allowWaitBlocked {
			err = m.retryPendingWrite(ctx, onBusy, writeDeadLetter, true)
		} else {
			err = writeDeadLetter()
		}
		if errors.Is(err, deadletterrepo.ErrCommitUncertain) {
			continue
		}
		if err != nil {
			return err
		}
	}
	if len(batch.inserted) > 0 {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Usage quota evidence is keyed by the event-derived observation hash
		// and the repository skips an already committed observation. Preserve
		// the stage on cancellation and retry only definite SQLite contention;
		// never reinsert usage_events merely to recover quota evidence.
		if !batch.quotaComplete {
			writeQuota := func() error {
				m.activeWriteInFlight.Add(1)
				err := m.quotaSnapshots.WriteUsageEvents(ctx, batch.inserted)
				m.activeWriteInFlight.Add(-1)
				if err == nil {
					batch.quotaComplete = true
					return nil
				}
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if sqliteutil.IsBusyError(err) {
					m.diagQuotaWriteBusyRetries.Add(1)
					m.lastWriteBusyAtMS.Store(m.nowMS())
					return err
				}
				// Non-contention evidence errors require reconciliation. Do
				// not block all new raw facts on an invalid derived record.
				batch.effectsUncertain = true
				batch.quotaComplete = true
				log.Printf("collector: usage committed but quota evidence requires reconciliation")
				return nil
			}
			var err error
			if allowWaitBlocked {
				err = m.retryPendingWrite(ctx, onBusy, writeQuota, false)
			} else {
				err = writeQuota()
			}
			if err != nil {
				return err
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !batch.handoff {
			m.handleUsageEvents(ctx, batch.cfg, batch.inserted)
			if ctx.Err() != nil {
				batch.effectsUncertain = true
			}
		} else {
			// Old-source external automation cannot be replayed safely using
			// a replacement run. Retain an explicit reconciliation debt.
			batch.effectsUncertain = true
			log.Printf("collector: usage committed; automation not replayed across cancelled run")
		}
		if batch.effectsUncertain {
			m.setStatus(func(status *Status) {
				status.PostCommitUncertain += int64(len(batch.inserted))
			})
		}
	}
	if batch.refreshAfter && m.snapshotResolver != nil {
		m.snapshotResolver.clear()
	}
	if len(m.pendingQueue) > 0 {
		m.pending = m.pendingQueue[0]
		m.pendingQueue = m.pendingQueue[1:]
		m.hasPending.Store(true)
		m.deadLetterBlocked.Store(m.pending.deadLetterUncertain)
		totalItems, totalBytes := m.pendingTotalsLocked()
		m.setStatus(func(status *Status) {
			status.PendingItems = totalItems
			status.PendingBytes = totalBytes
			status.PersistenceBlocked = m.pending.deadLetterUncertain
			if !m.pending.deadLetterUncertain {
				status.LastPersistError = ""
			}
		})
		return nil
	}
	m.pending = nil
	m.hasPending.Store(false)
	m.deadLetterBlocked.Store(false)
	m.setStatus(func(status *Status) {
		status.PendingItems = 0
		status.PendingBytes = 0
		status.PendingSince = 0
		status.PersistenceBlocked = false
		status.LastPersistError = ""
	})
	return nil
}

type deadLetterIDReconciler interface {
	DeadLetterMaxID(ctx context.Context) (int64, error)
	DeadLetterExistsAfterID(ctx context.Context, afterID int64, payload string, parseErr error) (bool, error)
}

type deadLetterSinceReconciler interface {
	DeadLetterExistsSince(ctx context.Context, payload string, parseErr error, sinceMS int64) (bool, error)
}

func (m *Manager) probeDeadLetterCommitted(ctx context.Context, batch *pendingUsageBatch, item pendingDeadLetter) (bool, error) {
	if m == nil || m.store == nil || batch == nil {
		return false, nil
	}
	if batch.deadLetterBeforeIDSet {
		if reconciler, ok := any(m.store).(deadLetterIDReconciler); ok {
			return reconciler.DeadLetterExistsAfterID(ctx, batch.deadLetterBeforeID, item.payload, item.err)
		}
	}
	if batch.deadLetterAttemptedAtMS > 0 {
		if reconciler, ok := any(m.store).(deadLetterSinceReconciler); ok {
			return reconciler.DeadLetterExistsSince(ctx, item.payload, item.err, batch.deadLetterAttemptedAtMS)
		}
	}
	return false, nil
}

func (m *Manager) advanceReconciledDeadLetter(batch *pendingUsageBatch) {
	batch.deadLetterUncertain = false
	m.deadLetterBlocked.Store(false)
	batch.deadLetterBeforeIDSet = false
	batch.deadLetterBeforeID = 0
	batch.deadLetterNext++
	m.setStatus(func(status *Status) {
		status.DeadLetters++
		status.PersistenceBlocked = false
		status.LastPersistError = ""
	})
}

func (m *Manager) waitForDeadLetterReconciliation(ctx context.Context, batch *pendingUsageBatch, item pendingDeadLetter) (bool, error) {
	m.waitingDeadLetterReconcile.Store(true)
	defer m.waitingDeadLetterReconcile.Store(false)
	probeTicker := time.NewTicker(m.deadLetterProbeInterval())
	defer probeTicker.Stop()
	reconcileCh := m.reconcileDeadLetterChan()
	absentProbes := 0
	autoReplayAfter := m.deadLetterAutoReplayThreshold()
	for {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-probeTicker.C:
			exists, err := m.probeDeadLetterCommitted(ctx, batch, item)
			if err != nil {
				absentProbes = 0
				continue
			}
			if exists {
				m.advanceReconciledDeadLetter(batch)
				return true, nil
			}
			absentProbes++
			if autoReplayAfter > 0 && absentProbes >= autoReplayAfter {
				log.Printf("collector: dead letter absent after %d reconciliation probes; unblocking non-destructive retry", absentProbes)
				batch.deadLetterUncertain = false
				m.deadLetterBlocked.Store(false)
				m.setStatus(func(status *Status) {
					status.PersistenceBlocked = false
					status.LastPersistError = ""
				})
				return false, nil
			}
		case req := <-reconcileCh:
			probeCtx := req.ctx
			if probeCtx == nil {
				probeCtx = ctx
			}
			exists, err := m.probeDeadLetterCommitted(probeCtx, batch, item)
			if err != nil {
				req.resp <- deadLetterReconcileResult{
					outcome: DeadLetterReconciliation{StillBlocked: true},
					err:     err,
				}
				continue
			}
			if exists {
				m.advanceReconciledDeadLetter(batch)
				req.resp <- deadLetterReconcileResult{
					outcome: DeadLetterReconciliation{Reconciled: true},
				}
				return true, nil
			}
			if req.allowReplay {
				batch.deadLetterUncertain = false
				m.deadLetterBlocked.Store(false)
				m.setStatus(func(status *Status) {
					status.PersistenceBlocked = false
					status.LastPersistError = ""
				})
				req.resp <- deadLetterReconcileResult{
					outcome: DeadLetterReconciliation{Retried: true},
				}
				return false, nil
			}
			req.resp <- deadLetterReconcileResult{
				outcome: DeadLetterReconciliation{StillBlocked: true},
			}
		}
	}
}

// ReconcileBlockedDeadLetter probes a blocked uncertain dead-letter commit and,
// when verified absent and allowReplay is true, explicitly unblocks a single
// non-destructive retry without dropping items or fabricating success counts.
func (m *Manager) ReconcileBlockedDeadLetter(ctx context.Context, allowReplay bool) (DeadLetterReconciliation, error) {
	if m == nil {
		return DeadLetterReconciliation{}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	req := deadLetterReconcileRequest{
		ctx:         ctx,
		allowReplay: allowReplay,
		resp:        make(chan deadLetterReconcileResult, 1),
	}
	reconcileCh := m.reconcileDeadLetterChan()
	for {
		if m.waitingDeadLetterReconcile.Load() {
			select {
			case reconcileCh <- req:
				select {
				case res := <-req.resp:
					return res.outcome, res.err
				case <-ctx.Done():
					return DeadLetterReconciliation{StillBlocked: true}, ctx.Err()
				}
			default:
			}
		}
		if m.tryLockPending() {
			outcome, err := m.reconcileBlockedDeadLetterLocked(ctx, allowReplay)
			m.unlockPending()
			return outcome, err
		}
		if !m.waitingDeadLetterReconcile.Load() && !m.deadLetterBlocked.Load() {
			return DeadLetterReconciliation{}, nil
		}
		timer := time.NewTimer(10 * time.Millisecond)
		select {
		case reconcileCh <- req:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			select {
			case res := <-req.resp:
				return res.outcome, res.err
			case <-ctx.Done():
				return DeadLetterReconciliation{StillBlocked: true}, ctx.Err()
			}
		case <-timer.C:
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return DeadLetterReconciliation{StillBlocked: true}, ctx.Err()
		}
	}
}

func (m *Manager) reconcileBlockedDeadLetterLocked(ctx context.Context, allowReplay bool) (DeadLetterReconciliation, error) {
	defer func() {
		m.deadLetterBlocked.Store(m.pending != nil && m.pending.deadLetterUncertain)
	}()
	batch := m.pending
	if batch == nil || !batch.deadLetterUncertain || batch.deadLetterNext >= len(batch.deadLetters) {
		return DeadLetterReconciliation{}, nil
	}
	item := batch.deadLetters[batch.deadLetterNext]
	exists, err := m.probeDeadLetterCommitted(ctx, batch, item)
	if err != nil {
		return DeadLetterReconciliation{StillBlocked: true}, err
	}
	if exists {
		m.advanceReconciledDeadLetter(batch)
		batch.handoff = true
		recovery := batch.recovery
		needsWrite := !batch.usageCommitted ||
			batch.deadLetterNext < len(batch.deadLetters) ||
			(len(batch.inserted) > 0 && !batch.quotaComplete)
		if needsWrite {
			endPoll, ok := m.beginPoll()
			if !ok {
				return DeadLetterReconciliation{Reconciled: true}, errors.New("collector trial hold is active")
			}
			defer endPoll()
		}
		if err := m.persistPendingUsageLocked(ctx, nil, false); err != nil {
			return DeadLetterReconciliation{
				Reconciled:   true,
				StillBlocked: batch.deadLetterUncertain,
			}, err
		}
		m.recordRecoveredReceipt(recovery)
		return DeadLetterReconciliation{Reconciled: true}, nil
	}
	if allowReplay {
		if err := ctx.Err(); err != nil {
			return DeadLetterReconciliation{StillBlocked: true}, err
		}
		endPoll, ok := m.beginPoll()
		if !ok {
			return DeadLetterReconciliation{StillBlocked: true}, errors.New("collector trial hold is active")
		}
		defer endPoll()
		batch.deadLetterUncertain = false
		batch.handoff = true
		recovery := batch.recovery
		m.setStatus(func(status *Status) {
			status.PersistenceBlocked = false
			status.LastPersistError = ""
		})
		if err := m.persistPendingUsageLocked(ctx, nil, false); err != nil {
			return DeadLetterReconciliation{
				Retried:      true,
				StillBlocked: batch.deadLetterUncertain,
			}, err
		}
		m.recordRecoveredReceipt(recovery)
		return DeadLetterReconciliation{Retried: true}, nil
	}
	return DeadLetterReconciliation{StillBlocked: true}, nil
}

func (m *Manager) retryPendingWrite(ctx context.Context, onBusy func(), write func() error, retryUnknown bool) error {
	const maxDelay = 5 * time.Second
	delay := 250 * time.Millisecond
	var lastLog time.Time
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := write()
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, deadletterrepo.ErrCommitUncertain) {
			log.Printf("collector: dead letter commit outcome uncertain; receipt retained")
			return err
		}
		busy := sqliteutil.IsBusyError(err)
		if onBusy != nil {
			onBusy()
		}
		if !busy {
			m.setStatus(func(status *Status) {
				status.PersistenceBlocked = true
				status.LastPersistError = "usage persistence outcome uncertain; receipt retained"
			})
			if !retryUnknown {
				log.Printf("collector: persistence stage outcome uncertain; automatic replay blocked")
				<-ctx.Done()
				return ctx.Err()
			}
			// Valid usage has an identity ledger; dead letter failures here
			// occurred before commit. Keep ownership and probe slowly.
			if time.Since(lastLog) >= 30*time.Second {
				log.Printf("collector: usage persistence blocked; retaining receipt")
				lastLog = time.Now()
			}
			sleep(ctx, 30*time.Second)
			continue
		}
		m.setStatus(func(status *Status) {
			status.PersistBusyRetries++
			status.LastPersistError = "SQLite usage write contention; retrying retained batch"
		})
		if time.Since(lastLog) >= 30*time.Second {
			log.Printf("collector: SQLite usage write contention; retaining received batch")
			lastLog = time.Now()
		}
		sleep(ctx, delay/2+time.Duration(rand.Int64N(int64(delay/2)+1)))
		delay = min(delay*2, maxDelay)
	}
}

// noteRetainedPersistenceRecovery keeps the committed receipt separate from
// source continuity. The next successful drain must establish fresh coverage.
// This retains the existing conservative outage-budget and disconnect logic.
func (m *Manager) noteRetainedPersistenceRecovery(ctx context.Context, runID uint64, transport string, cfg RuntimeConfig, obs *pollRunObservationState, popStartedAtMS int64) {
	obs.resetDrain()
	m.markPersistenceStall(ctx, runID, cfg, obs, popStartedAtMS)
	m.recordRetainedPollError(ctx, runID, transport, cfg, obs, m.nowMS(), false)
	// An unverified retention budget cannot justify replay continuity even
	// if the old optimistic fallback window has not elapsed.
	if obs.unreplayedLoss && !obs.disconnectNotified {
		obs.disconnectNotified = true
		notifyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		m.notifyUnreplayedDisconnect(notifyCtx, runID, transport)
	}
}

// Do not persist a gap callback while a local SQLite writer is blocked. Latch
// risk in the run's observation state and diagnostics immediately, and persist
// it on the recovery observation rather than declaring the receipt lost.
func (m *Manager) markPersistenceStall(ctx context.Context, runID uint64, cfg RuntimeConfig, obs *pollRunObservationState, startedAtMS int64) {
	obs.hadPollError = true
	if !obs.observed && obs.firstPollFailedAtMS == 0 {
		obs.firstPollFailedAtMS = startedAtMS
	}
	anchor := obs.firstPollFailedAtMS
	if obs.observed {
		anchor = obs.lastHealthyPollMS
	}
	if anchor <= 0 {
		anchor = startedAtMS
	}
	budget, verified := m.retentionBudget(runID, cfg)
	if !verified || budget <= 0 || m.nowMS()-anchor > budget {
		obs.unreplayedLoss = true
		obs.continuityRiskLatched = true
		m.setRunStatus(ctx, runID, func(status *Status) { status.SourceContinuityRisk = true })
	}
}

func (m *Manager) recoveredSameSource(sourceID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return sourceID != "" && m.recoveredReceipt.sourceID == sourceID
}

func (m *Manager) recoveredPollObservation(ctx context.Context, runID uint64, cfg RuntimeConfig, sourceID string) *pollRunObservationState {
	return m.recoveredPollObservationForTarget(ctx, runID, cfg, sourceID, ComputeTargetID(cfg), "")
}

func (m *Manager) recoveredPollObservationForTarget(ctx context.Context, runID uint64, cfg RuntimeConfig, sourceID string, targetID string, transport string) *pollRunObservationState {
	obs := &pollRunObservationState{targetID: targetID}
	m.mu.Lock()
	recovery := m.recoveredReceipt
	m.mu.Unlock()
	if recovery.sameTargetOrSource(sourceID, targetID, transport) {
		m.markPersistenceStall(ctx, runID, cfg, obs, recovery.receivedAtMS)
		// A recovered local prefix never proves the unknown remainder was
		// retained upstream, even inside a verified retention window.
		if recovery.uncertainPop {
			obs.unreplayedLoss = true
			obs.continuityRiskLatched = true
			m.setRunStatus(ctx, runID, func(status *Status) { status.SourceContinuityRisk = true })
		}
	}
	return obs
}

func isNetTimeout(err error) bool {
	if err == nil {
		return false
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

type usageControlPayload int

const (
	usageControlNone usageControlPayload = iota
	usageControlSupportRefresh
	usageControlRefresh
	usageControlStateOnly
)

var topLevelUsageTokenKeys = []string{
	"input_tokens",
	"inputTokens",
	"prompt_tokens",
	"promptTokens",
	"output_tokens",
	"outputTokens",
	"completion_tokens",
	"completionTokens",
	"reasoning_tokens",
	"reasoningTokens",
	"cached_tokens",
	"cachedTokens",
	"cache_tokens",
	"cacheTokens",
	"cache_read_tokens",
	"cacheReadTokens",
	"cache_read_input_tokens",
	"cacheReadInputTokens",
	"cache_creation_tokens",
	"cacheCreationTokens",
	"cache_creation_input_tokens",
	"cacheCreationInputTokens",
	"cache_write_tokens",
	"cacheWriteTokens",
	"cache_write_input_tokens",
	"cacheWriteInputTokens",
	"total_tokens",
	"totalTokens",
	"total",
	"cache_creation_5m_tokens",
	"cache_creation_30m_tokens",
	"cache_creation_1h_tokens",
	"cache_creation_12h_tokens",
	"text_input_tokens",
	"image_input_tokens",
	"audio_input_tokens",
	"video_input_tokens",
	"file_input_tokens",
	"cached_text_tokens",
	"cached_image_tokens",
	"cached_audio_tokens",
	"text_output_tokens",
	"image_output_tokens",
	"audio_output_tokens",
	"accepted_prediction_tokens",
	"rejected_prediction_tokens",
}

var nestedUsageContainerKeys = []string{
	"tokens",
	"usage",
	"token_breakdown",
	"tokenBreakdown",
	"web_search_requests",
	"webSearchRequests",
	"image_count",
	"imageCount",
	"cache_details",
	"cacheDetails",
	"requested_image_details",
	"requestedImageDetails",
	"image_details",
	"imageDetails",
	"media_counts",
	"mediaCounts",
	"tool_usage_details",
	"toolUsageDetails",
	"cost_details",
	"costDetails",
}

func classifyUsageControlPayload(payload string) usageControlPayload {
	if !strings.Contains(payload, "refresh") && !strings.Contains(payload, "state_only") {
		return usageControlNone
	}
	var record map[string]bool
	if err := json.Unmarshal([]byte(payload), &record); err == nil {
		if len(record) != 1 {
			return usageControlNone
		}
		if record["refresh"] {
			return usageControlRefresh
		}
		if record["support_refresh"] {
			return usageControlSupportRefresh
		}
		if record["state_only"] {
			return usageControlStateOnly
		}
		return usageControlNone
	}
	if isStateOnlyFailureControlPayload(payload) {
		return usageControlStateOnly
	}
	return usageControlNone
}

// isStateOnlyFailureControlPayload recognizes CPA v8.1.29+ fail.state_only=true
// health/cooldown notifications enqueued via EnqueueForHome. It stays
// conservative so malformed payloads still dead-letter and any record carrying
// real usage volume (or marked non-failed) continues into usage normalization.
func isStateOnlyFailureControlPayload(payload string) bool {
	if !strings.Contains(payload, "state_only") {
		return false
	}
	var record map[string]any
	if err := json.Unmarshal([]byte(payload), &record); err != nil || len(record) == 0 {
		return false
	}
	fail, ok := record["fail"].(map[string]any)
	if !ok {
		return false
	}
	stateOnly, ok := fail["state_only"].(bool)
	if !ok || !stateOnly {
		return false
	}
	if payloadExplicitlySucceeded(record) {
		return false
	}
	return !usagePayloadHasRecordedUsage(record)
}

func payloadExplicitlySucceeded(record map[string]any) bool {
	for _, key := range []string{"failed", "is_failed", "isFailed"} {
		if value, ok := record[key].(bool); ok {
			return !value
		}
	}
	for _, key := range []string{"success", "ok"} {
		if value, ok := record[key].(bool); ok {
			return value
		}
	}
	for _, key := range []string{"status", "status_code", "statusCode", "http_status", "httpStatus"} {
		if raw, ok := record[key]; ok {
			if status, okNum := parseUsageStatusCode(raw); okNum && status > 0 && status < http.StatusBadRequest {
				if record["error"] == nil && record["error_message"] == nil && record["errorMessage"] == nil {
					return true
				}
			}
			break
		}
	}
	return false
}

func parseUsageStatusCode(raw any) (int64, bool) {
	switch value := raw.(type) {
	case float64:
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return 0, false
		}
		return int64(value), true
	case json.Number:
		if n, err := value.Int64(); err == nil {
			return n, true
		}
		return 0, false
	case string:
		if n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64); err == nil {
			return n, true
		}
		return 0, false
	default:
		return 0, false
	}
}

func usagePayloadHasRecordedUsage(record map[string]any) bool {
	for _, key := range topLevelUsageTokenKeys {
		if valueHasPositiveUsageNumber(record[key]) {
			return true
		}
	}
	for _, key := range nestedUsageContainerKeys {
		if raw, exists := record[key]; exists && anyHasPositiveUsageNumber(raw) {
			return true
		}
	}
	for _, key := range []string{"iterations", "measurements"} {
		if items, ok := record[key].([]any); ok && len(items) > 0 {
			return true
		}
	}
	return false
}

func anyHasPositiveUsageNumber(raw any) bool {
	switch value := raw.(type) {
	case map[string]any:
		for key, item := range value {
			switch key {
			case "schema_version", "schemaVersion", "accounting_version", "accountingVersion":
				continue
			}
			if anyHasPositiveUsageNumber(item) {
				return true
			}
		}
		return false
	case []any:
		for _, item := range value {
			if anyHasPositiveUsageNumber(item) {
				return true
			}
		}
		return false
	default:
		return valueHasPositiveUsageNumber(raw)
	}
}

func valueHasPositiveUsageNumber(raw any) bool {
	switch value := raw.(type) {
	case float64:
		return !math.IsNaN(value) && !math.IsInf(value, 0) && value > 0
	case json.Number:
		if n, err := value.Int64(); err == nil {
			return n > 0
		}
		if f, err := value.Float64(); err == nil {
			return !math.IsNaN(f) && !math.IsInf(f, 0) && f > 0
		}
		return false
	case string:
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			return false
		}
		if n, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
			return n > 0
		}
		if f, err := strconv.ParseFloat(trimmed, 64); err == nil {
			return !math.IsNaN(f) && !math.IsInf(f, 0) && f > 0
		}
		return false
	default:
		return false
	}
}

func insertedEvents(events []usage.Event, insertedHashes []string) []usage.Event {
	if len(events) == 0 || len(insertedHashes) == 0 {
		return nil
	}
	remaining := make(map[string]int, len(insertedHashes))
	for _, hash := range insertedHashes {
		remaining[hash]++
	}
	inserted := make([]usage.Event, 0, len(insertedHashes))
	for _, event := range events {
		if remaining[event.EventHash] <= 0 {
			continue
		}
		inserted = append(inserted, event)
		remaining[event.EventHash]--
	}
	return inserted
}

func (m *Manager) handleUsageEvents(ctx context.Context, cfg RuntimeConfig, events []usage.Event) {
	m.mu.Lock()
	handler := m.usageEventHandler
	m.mu.Unlock()
	if handler == nil {
		return
	}
	handler.HandleUsageEvents(ctx, cfg, events)
}

func (m *Manager) enrichAccountSnapshots(ctx context.Context, cfg RuntimeConfig, events []usage.Event) {
	if len(events) == 0 || m.snapshotResolver == nil {
		return
	}
	authIndices := make(map[string]struct{})
	for i := range events {
		if events[i].AuthIndex == "" || !needsAccountSnapshotEnrichment(events[i]) {
			continue
		}
		authIndices[events[i].AuthIndex] = struct{}{}
	}
	if len(authIndices) == 0 {
		return
	}
	snapshots, ambiguous := m.snapshotResolver.lookup(ctx, cfg, authIndices)
	for i := range events {
		if events[i].AuthIndex == "" || !needsAccountSnapshotEnrichment(events[i]) {
			continue
		}
		if _, conflict := ambiguous[events[i].AuthIndex]; conflict && strings.EqualFold(strings.TrimSpace(events[i].Provider), "claude") {
			events[i].ClaudeCredentialMismatch = true
			continue
		}
		snapshot, ok := snapshots[events[i].AuthIndex]
		if !ok {
			if strings.EqualFold(strings.TrimSpace(events[i].Provider), "claude") {
				events[i].ClaudeCredentialMismatch = true
			}
			continue
		}
		if strings.EqualFold(strings.TrimSpace(events[i].Provider), "claude") {
			// Separate native Claude OAuth quota-attribution proof from ordinary
			// usage-event snapshot enrichment. CPA's raw source is captured before
			// NormalizeRaw masks emails; masked values ("***") never prove identity.
			eventAccount := firstNonEmpty(events[i].AccountSnapshot, events[i].ClaudeSourceAccount)
			if eventAccount == "" && !strings.Contains(events[i].Source, "***") {
				eventAccount = events[i].Source
			}
			if strings.Contains(eventAccount, "***") {
				eventAccount = ""
			}
			normalized, valid := usageidentity.NormalizeClaudeAccountSnapshot(eventAccount)
			if snapshot.Provider != "claude" || snapshot.ClaudeCredentialMismatch ||
				!valid || snapshot.ClaudeAccount == "" || normalized != snapshot.ClaudeAccount ||
				(snapshot.CredentialChangedAtMS > 0 && snapshot.CredentialChangedAtMS > events[i].TimestampMS) ||
				(events[i].AuthFileSnapshot != "" && snapshot.FileName != "" && events[i].AuthFileSnapshot != snapshot.FileName) {
				events[i].ClaudeCredentialMismatch = true
			}
			// Skip generic usage-event enrichment only on an actual cross-credential
			// identity conflict so API-key, custom-base_url, and token-refreshed
			// Claude credentials keep their standard usage attribution.
			explicitAccountConflict := false
			if events[i].AccountSnapshot != "" && snapshot.ClaudeAccount != "" {
				if existingNorm, ok := usageidentity.NormalizeClaudeAccountSnapshot(events[i].AccountSnapshot); ok && existingNorm != snapshot.ClaudeAccount {
					explicitAccountConflict = true
				}
			}
			if snapshot.Provider != "claude" ||
				(events[i].AuthFileSnapshot != "" && snapshot.FileName != "" && events[i].AuthFileSnapshot != snapshot.FileName) ||
				explicitAccountConflict {
				continue
			}
		}
		if (isCodexEvent(events[i]) || isCodexSnapshot(snapshot)) && !codexSnapshotCanEnrichEvent(events[i], snapshot) {
			// An auth-index lookup is only a credential locator. If the raw event
			// and the current auth-file response provide conflicting strong Codex
			// identity evidence, do not manufacture a workspace/member pair by
			// combining fields from the two observations.
			continue
		}
		updated := false
		accountSnapshotMissing := events[i].AccountSnapshot == ""
		if isCodexEvent(events[i]) {
			_, strongMember := usageidentity.NormalizeCodexMemberSnapshot(events[i].AccountSnapshot)
			accountSnapshotMissing = !strongMember
		}
		if accountSnapshotMissing {
			enrichedAccount := snapshot.Account
			if strings.EqualFold(strings.TrimSpace(events[i].Provider), "claude") && !events[i].ClaudeCredentialMismatch && snapshot.ClaudeAccount != "" {
				enrichedAccount = snapshot.ClaudeAccount
			}
			if enrichedAccount != "" {
				events[i].AccountSnapshot = enrichedAccount
				updated = true
			}
		}
		if events[i].AuthLabelSnapshot == "" && snapshot.Label != "" {
			events[i].AuthLabelSnapshot = snapshot.Label
			updated = true
		}
		if events[i].AuthFileSnapshot == "" && snapshot.FileName != "" {
			events[i].AuthFileSnapshot = snapshot.FileName
			updated = true
		}
		if events[i].AuthProviderSnapshot == "" && snapshot.Provider != "" {
			events[i].AuthProviderSnapshot = snapshot.Provider
			updated = true
		}
		if events[i].AuthAccountIDSnapshot == "" && snapshot.AccountID != "" {
			events[i].AuthAccountIDSnapshot = snapshot.AccountID
			updated = true
		}
		if events[i].AuthProjectIDSnapshot == "" && snapshot.ProjectID != "" {
			events[i].AuthProjectIDSnapshot = snapshot.ProjectID
			updated = true
		}
		if updated && events[i].AuthSnapshotAtMS == 0 {
			events[i].AuthSnapshotAtMS = snapshot.CapturedAtMS
		}
	}
}

func needsAccountSnapshotEnrichment(event usage.Event) bool {
	return accountSnapshotNeedsEnrichment(event) ||
		(strings.EqualFold(strings.TrimSpace(event.Provider), "claude") && event.ResponseMetadata != nil && event.ResponseMetadata.ClaudeQuota != nil) ||
		(isCodexEvent(event) && event.AuthAccountIDSnapshot == "") ||
		event.AuthProjectIDSnapshot == ""
}

func isCodexEvent(event usage.Event) bool {
	provider := strings.TrimSpace(event.AuthProviderSnapshot)
	if provider == "" {
		provider = strings.TrimSpace(event.Provider)
	}
	return strings.EqualFold(provider, "codex")
}

func isCodexSnapshot(snapshot authSnapshot) bool {
	return strings.EqualFold(strings.TrimSpace(snapshot.Provider), "codex")
}

func accountSnapshotNeedsEnrichment(event usage.Event) bool {
	if isCodexEvent(event) {
		_, ok := usageidentity.NormalizeCodexMemberSnapshot(event.AccountSnapshot)
		return !ok
	}
	return event.AccountSnapshot == ""
}

func codexSnapshotCanEnrichEvent(event usage.Event, snapshot authSnapshot) bool {
	if snapshot.AccountSnapshotInvalid || snapshot.AccountIDInvalid {
		return false
	}
	eventProvider := strings.TrimSpace(event.AuthProviderSnapshot)
	if eventProvider == "" {
		eventProvider = strings.TrimSpace(event.Provider)
	}
	snapshotProvider := strings.TrimSpace(snapshot.Provider)
	if eventProvider != "" && snapshotProvider != "" && !strings.EqualFold(eventProvider, snapshotProvider) {
		return false
	}
	eventMember, eventMemberOK := usageidentity.NormalizeCodexMemberSnapshot(event.AccountSnapshot)
	snapshotMember, snapshotMemberOK := usageidentity.NormalizeCodexMemberSnapshot(snapshot.Account)
	if eventMemberOK && snapshotMemberOK && eventMember != snapshotMember {
		return false
	}

	eventWorkspace, eventWorkspaceOK := usageidentity.NormalizeCodexWorkspaceSnapshot(event.AuthAccountIDSnapshot)
	snapshotWorkspace, snapshotWorkspaceOK := usageidentity.NormalizeCodexWorkspaceSnapshot(snapshot.AccountID)
	if eventWorkspaceOK && snapshotWorkspaceOK && eventWorkspace != snapshotWorkspace {
		return false
	}
	// An auth-index lookup may fill missing fields only when the two observations
	// retain enough evidence to prove that they describe the same member. Do not
	// combine a strong member from one side with a workspace-only observation from
	// the other side: that would manufacture e.g. workspace-B + member-A.
	if eventMemberOK && snapshotWorkspaceOK && !snapshotMemberOK && !eventWorkspaceOK {
		return false
	}
	if snapshotMemberOK && eventWorkspaceOK && !eventMemberOK && !snapshotWorkspaceOK {
		return false
	}
	return true
}

func (m *Manager) markError(stage string, err error) {
	m.markRunError(context.Background(), 0, stage, err)
}

func (m *Manager) markRunError(ctx context.Context, runID uint64, stage string, err error) {
	m.setRunStatus(ctx, runID, func(status *Status) {
		status.Collector = "error"
		status.LastError = stage + ": " + err.Error()
	})
}

func sleep(ctx context.Context, duration time.Duration) {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

func nextBackoff(current time.Duration) time.Duration {
	next := current * 2
	if next > 30*time.Second {
		return 30 * time.Second
	}
	return next
}

func valueOr(value string, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func collectorMode(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "http", "resp", "subscribe":
		return strings.ToLower(strings.TrimSpace(value))
	default:
		return "auto"
	}
}

func (m *Manager) batchSize(cfg RuntimeConfig) int {
	if cfg.BatchSize > 0 {
		return cfg.BatchSize
	}
	if m.base.BatchSize <= 0 {
		return 100
	}
	return m.base.BatchSize
}

func (m *Manager) pollInterval(cfg RuntimeConfig) time.Duration {
	if cfg.PollInterval > 0 {
		return cfg.PollInterval
	}
	if m.base.PollInterval <= 0 {
		return 500 * time.Millisecond
	}
	return m.base.PollInterval
}
