package collector

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"math/rand/v2"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/httpqueue"
	deadletterrepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/deadletter"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/resp"
	quotasnapshotsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/quotasnapshot"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/sqliteutil"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

type Status struct {
	PendingItems        int    `json:"pendingItems"`
	PendingBytes        int64  `json:"pendingBytes"`
	PendingSince        int64  `json:"pendingSince,omitempty"`
	PersistenceBlocked  bool   `json:"persistenceBlocked"`
	PostCommitUncertain int64  `json:"postCommitUncertain"`
	UncertainPops       int64  `json:"uncertainPops"`
	LastUncertainPopAt  int64  `json:"lastUncertainPopAt,omitempty"`
	Collector           string `json:"collector"`
	Upstream            string `json:"upstream"`
	Mode                string `json:"mode"`
	Transport           string `json:"transport"`
	Queue               string `json:"queue"`
	LastConsumedAt      int64  `json:"lastConsumedAt"`
	LastInsertedAt      int64  `json:"lastInsertedAt"`
	TotalInserted       int64  `json:"totalInserted"`
	TotalSkipped        int64  `json:"totalSkipped"`
	DeadLetters         int64  `json:"deadLetters"`
	LastError           string `json:"lastError,omitempty"`
	PersistBusyRetries  int64  `json:"persistBusyRetries"`
	LastPersistError    string `json:"lastPersistError,omitempty"`
}

type RuntimeConfig struct {
	CPAUpstreamURL string
	ManagementKey  string
	CollectorMode  string
	Queue          string
	PopSide        string
	BatchSize      int
	PollInterval   time.Duration
	TLSSkipVerify  bool
}

type UsageEventHandler interface {
	HandleUsageEvents(ctx context.Context, cfg RuntimeConfig, events []usage.Event)
}

type UsageRuntimeConfigHandler interface {
	UpdateRuntimeConfig(ctx context.Context, cfg RuntimeConfig)
}

type Manager struct {
	// One transport run owns receipt admission at a time, including across Start.
	runGateOnce sync.Once
	runGate chan struct{}
	pendingMu sync.Mutex
	pending *pendingUsageBatch
	base              config.Config
	store             *store.Store
	snapshotResolver  *authSnapshotResolver
	quotaSnapshots    *quotasnapshotsvc.Service
	usageEventHandler UsageEventHandler
	mu                sync.Mutex
	cancel            context.CancelFunc
	status            Status
	runtimeCfg        RuntimeConfig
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
	}
}

func (m *Manager) Start(ctx context.Context, cfg RuntimeConfig) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.runtimeCfg = cfg
	handler := m.usageEventHandler
	m.status.Collector = "starting"
	m.status.Upstream = cfg.CPAUpstreamURL
	m.status.Mode = collectorMode(valueOr(cfg.CollectorMode, m.base.CollectorMode))
	m.status.Transport = ""
	m.status.Queue = valueOr(cfg.Queue, m.base.Queue)
	m.status.LastError = ""

	runCtx, cancel := context.WithCancel(ctx)
	m.cancel = cancel
	if runtimeHandler, ok := handler.(UsageRuntimeConfigHandler); ok {
		go runtimeHandler.UpdateRuntimeConfig(runCtx, cfg)
	}
	go m.run(runCtx, cfg)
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

// StopAndWait is used for process shutdown. Stop remains non-blocking for
// configuration changes; a stopped Manager retains its receipt for restart.
func (m *Manager) StopAndWait(ctx context.Context) error {
	m.Stop()
	flushCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if !m.acquireReceiptRun(flushCtx) {
		return errors.Join(errors.New("collector did not reach safe shutdown"), flushCtx.Err())
	}
	defer m.releaseReceiptRun()
	m.mu.Lock()
	stopped := m.cancel == nil
	m.mu.Unlock()
	if !stopped {
		return errors.New("collector restarted while stopping")
	}
	if err := m.resumePendingUsage(flushCtx); err != nil {
		return errors.Join(errors.New("collector has an unresolved usage receipt"), err)
	}
	return nil
}

func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status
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

func (m *Manager) setRunStatus(ctx context.Context, update func(*Status)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx.Err() == nil {
		update(&m.status)
	}
}

func (m *Manager) run(ctx context.Context, cfg RuntimeConfig) {
	if !m.acquireReceiptRun(ctx) {
		return
	}
	defer m.releaseReceiptRun()
	if err := m.resumePendingUsage(ctx); err != nil {
		return
	}
	if ctx.Err() != nil {
		return
	}
	mode := collectorMode(valueOr(cfg.CollectorMode, m.base.CollectorMode))

	if mode == "subscribe" {
		m.runSubscribe(ctx, cfg, mode)
		return
	}
	if mode == "auto" && m.runSubscribe(ctx, cfg, mode) {
		return
	}
	if mode == "http" {
		m.runHTTP(ctx, cfg, mode)
		return
	}
	if mode == "auto" && m.runHTTP(ctx, cfg, mode) {
		return
	}
	m.runRESP(ctx, cfg)
}

func (m *Manager) runSubscribe(ctx context.Context, cfg RuntimeConfig, mode string) bool {
	channel := valueOr(cfg.Queue, m.base.Queue)
	backoff := time.Second
	subscribed := false

	fallback := func() bool {
		m.setRunStatus(ctx, func(status *Status) {
			status.Collector = "starting"
			status.Transport = "http"
			status.LastError = ""
		})
		return false
	}

	for {
		if ctx.Err() != nil {
			return true
		}
		client, err := resp.Dial(cfg.CPAUpstreamURL, cfg.TLSSkipVerify)
		if err != nil {
			if mode == "auto" && !subscribed {
				return fallback()
			}
			m.markError(ctx, "connect", err)
			sleep(ctx, backoff)
			backoff = nextBackoff(backoff)
			continue
		}
		stopClose := context.AfterFunc(ctx, func() { _ = client.Close() })
		if err := client.Auth(cfg.ManagementKey); err != nil {
			stopClose()
			_ = client.Close()
			if ctx.Err() != nil {
				return true
			}
			if mode == "auto" && !subscribed {
				return fallback()
			}
			m.markError(ctx, "auth", err)
			sleep(ctx, backoff)
			backoff = nextBackoff(backoff)
			continue
		}
		if err := client.Subscribe(channel); err != nil {
			stopClose()
			_ = client.Close()
			if ctx.Err() != nil {
				return true
			}
			if mode == "auto" && !subscribed {
				return fallback()
			}
			m.markError(ctx, "subscribe", err)
			sleep(ctx, backoff)
			backoff = nextBackoff(backoff)
			continue
		}
		subscribed = true
		backoff = time.Second
		m.setRunStatus(ctx, func(status *Status) {
			status.Collector = "running"
			status.Transport = "subscribe"
			status.LastError = ""
		})

		err = m.consumeSubscribe(ctx, cfg, client)
		stopClose()
		_ = client.Close()
		if ctx.Err() != nil {
			return true
		}
		if err != nil {
			m.markError(ctx, "subscribe", err)
			sleep(ctx, backoff)
			backoff = nextBackoff(backoff)
		}
	}
}

func (m *Manager) consumeSubscribe(ctx context.Context, cfg RuntimeConfig, client *resp.Client) error {
	const pingInterval = 30 * time.Second
	const readWindow = pingInterval + 10*time.Second

	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = client.SetReadDeadline(time.Now())
		case <-done:
		}
	}()

	lastPing := time.Now()
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := client.SetReadDeadline(time.Now().Add(readWindow)); err != nil {
			return err
		}
		_, payload, err := client.ReadMessage()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				if time.Since(lastPing) >= pingInterval {
					if perr := client.SendSubscribePing(); perr != nil {
						return perr
					}
					lastPing = time.Now()
				}
				continue
			}
			return err
		}
		if strings.TrimSpace(payload) == "" {
			continue
		}
		if err := m.processItems(ctx, cfg, []string{payload}); err != nil {
			return err
		}
	}
}

func (m *Manager) runHTTP(ctx context.Context, cfg RuntimeConfig, mode string) bool {
	client := httpqueue.New(cfg.CPAUpstreamURL, cfg.ManagementKey)
	backoff := time.Second

	for {
		if ctx.Err() != nil {
			return true
		}
		err := m.consumeHTTP(ctx, cfg, client)
		if ctx.Err() != nil {
			return true
		}
		if errors.Is(err, httpqueue.ErrUnsupported) && mode == "auto" {
			m.setRunStatus(ctx, func(status *Status) {
				status.Collector = "starting"
				status.Transport = "resp"
				status.LastError = ""
			})
			return false
		}
		if err != nil {
			m.markError(ctx, "http", err)
			sleep(ctx, backoff)
			backoff = nextBackoff(backoff)
		}
	}
}

func (m *Manager) runRESP(ctx context.Context, cfg RuntimeConfig) {
	queue := valueOr(cfg.Queue, m.base.Queue)
	popSide := valueOr(cfg.PopSide, m.base.PopSide)
	backoff := time.Second

	for {
		if ctx.Err() != nil {
			return
		}
		client, err := resp.Dial(cfg.CPAUpstreamURL, cfg.TLSSkipVerify)
		if err != nil {
			m.markError(ctx, "connect", err)
			sleep(ctx, backoff)
			backoff = nextBackoff(backoff)
			continue
		}
		stopClose := context.AfterFunc(ctx, func() { _ = client.Close() })
		if err := client.Auth(cfg.ManagementKey); err != nil {
			stopClose()
			_ = client.Close()
			if ctx.Err() != nil {
				return
			}
			m.markError(ctx, "auth", err)
			sleep(ctx, backoff)
			backoff = nextBackoff(backoff)
			continue
		}
		backoff = time.Second
		m.setRunStatus(ctx, func(status *Status) {
			status.Collector = "running"
			status.Transport = "resp"
			status.LastError = ""
		})

		err = m.consumeRESP(ctx, cfg, client, queue, popSide)
		stopClose()
		_ = client.Close()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			m.markError(ctx, "consume", err)
			sleep(ctx, backoff)
			backoff = nextBackoff(backoff)
		}
	}
}

func (m *Manager) consumeHTTP(ctx context.Context, cfg RuntimeConfig, client *httpqueue.Client) error {
	ticker := time.NewTicker(m.pollInterval(cfg))
	defer ticker.Stop()

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		m.setRunStatus(ctx, func(status *Status) {
			status.Collector = "running"
			status.Transport = "http"
			status.LastError = ""
		})
		items, err := client.Pop(ctx, m.batchSize(cfg))
		if err != nil {
			if httpqueue.IsUncertainPop(err) {
				m.noteUncertainPop()
			}
			// A consuming response may contain a verified prefix even when
			// its remainder is uncertain. Retain it before another POP.
			if len(items) > 0 {
				return errors.Join(err, m.processItems(ctx, cfg, items))
			}
			return err
		}
		if len(items) == 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-ticker.C:
				continue
			}
		}
		if err := m.processItems(ctx, cfg, items); err != nil {
			return err
		}
	}
}

func (m *Manager) consumeRESP(ctx context.Context, cfg RuntimeConfig, client *resp.Client, queue string, popSide string) error {
	ticker := time.NewTicker(m.pollInterval(cfg))
	defer ticker.Stop()

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		items, err := client.Pop(queue, popSide, m.batchSize(cfg))
		if err != nil {
			if resp.IsUncertainPop(err) {
				m.noteUncertainPop()
			}
			if len(items) > 0 {
				return errors.Join(err, m.processItems(ctx, cfg, items))
			}
			return err
		}
		if len(items) == 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-ticker.C:
				continue
			}
		}
		if err := m.processItems(ctx, cfg, items); err != nil {
			return err
		}
	}
}


// A consuming outcome is a manager-lifetime observation, not a count of lost
// usage events. Retain the diagnostic even if its run was cancelled.
func (m *Manager) noteUncertainPop() {
	m.setStatus(func(status *Status) {
		status.UncertainPops++
		status.LastUncertainPopAt = time.Now().UnixMilli()
	})
}

type pendingDeadLetter struct {
	payload string
	err     error
}

// The Manager retains a single received batch until its local persistence stages
// complete. Transport cancellation ends the processor, not ownership. A later
// run resumes it before issuing any new consuming command. This is in-memory,
// not a crash-durable inbox.
type pendingUsageBatch struct {
	cfg                 RuntimeConfig
	events              []usage.Event
	deadLetters             []pendingDeadLetter
	deadLetterNext          int
	deadLetterUncertain     bool
	deadLetterAttemptedAtMS int64
	usageCommitted      bool
	usageUncertain      bool
	inserted            []usage.Event
	handoff             bool
	quotaComplete bool
	effectsUncertain bool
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
	if len(items) == 0 {
		return nil
	}
	m.pendingMu.Lock()
	defer m.pendingMu.Unlock()
	// Production runs hold runGate across POP and processing; reaching this
	// branch would violate admission ownership. Never overwrite an old receipt.
	if m.pending != nil {
		return errors.New("collector receipt already pending")
	}
	batch := &pendingUsageBatch{cfg: cfg, events: make([]usage.Event, 0, len(items))}
	m.pending = batch
	var bytes int64
	for _, item := range items {
		bytes += int64(len(item))
	}
	m.setStatus(func(status *Status) {
		now := time.Now().UnixMilli()
		status.LastConsumedAt = now
		status.PendingItems = len(items)
		status.PendingBytes = bytes
		status.PendingSince = now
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
	// replacement source during replay. If cancelled, preserve raw identity.
	if ctx.Err() == nil {
		m.enrichAccountSnapshots(ctx, cfg, batch.events)
	}
	return m.persistPendingUsage(ctx, nil)
}

func (m *Manager) resumePendingUsage(ctx context.Context) error {
	m.pendingMu.Lock()
	defer m.pendingMu.Unlock()
	if m.pending == nil {
		return nil
	}
	m.pending.handoff = true
	return m.persistPendingUsage(ctx, nil)
}

// persistPendingUsage runs with pendingMu held, never with the status mutex held.
// Definite BUSY/LOCKED failures may be retried without changing event identity.
// Other usage errors keep ownership and retry slowly through the existing
// identity ledger. Dead letter pre-commit failures can also retry; an
// ambiguous commit must stop automatic replay instead of duplicating an item.
func (m *Manager) persistPendingUsage(ctx context.Context, onBusy func()) error {
	batch := m.pending
	if batch == nil {
		return nil
	}
	defer func() {
		if m.pending != nil && ctx.Err() != nil {
			m.setStatus(func(status *Status) {
				status.LastPersistError = "usage receipt retained after collector cancellation"
				if status.PersistenceBlocked {
					status.LastPersistError = "usage receipt blocked; persistence outcome requires reconciliation"
				}
			})
			log.Printf("collector: stopped with an unresolved in-memory usage receipt")
		}
	}()
	if !batch.usageCommitted {
		err := m.retryPendingWrite(ctx, onBusy, func() error {
			result, err := m.store.InsertEvents(ctx, batch.events)
			if err != nil {
				if !sqliteutil.IsBusyError(err) {
					batch.usageUncertain = true
				}
				return err
			}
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
		}, true)
		if err != nil {
			return err
		}
	}
	type deadLetterReconciler interface {
		DeadLetterExistsSince(ctx context.Context, payload string, parseErr error, sinceMS int64) (bool, error)
	}
	for batch.deadLetterNext < len(batch.deadLetters) {
		item := batch.deadLetters[batch.deadLetterNext]
		if batch.deadLetterUncertain {
			if reconciler, ok := any(m.store).(deadLetterReconciler); ok && batch.deadLetterAttemptedAtMS > 0 {
				exists, err := reconciler.DeadLetterExistsSince(ctx, item.payload, item.err, batch.deadLetterAttemptedAtMS)
				if err == nil && exists {
					batch.deadLetterUncertain = false
					batch.deadLetterNext++
					m.setStatus(func(status *Status) {
						status.DeadLetters++
						status.PersistenceBlocked = false
						status.LastPersistError = ""
					})
					continue
				}
			}
			if batch.deadLetterUncertain {
				m.setStatus(func(status *Status) {
					status.PersistenceBlocked = true
					status.LastPersistError = "dead letter write outcome uncertain; automatic replay blocked"
				})
				<-ctx.Done()
				return ctx.Err()
			}
		}
		err := m.retryPendingWrite(ctx, onBusy, func() error {
			batch.deadLetterAttemptedAtMS = time.Now().UnixMilli()
			err := m.store.AddDeadLetter(ctx, item.payload, item.err)
			if err == nil {
				batch.deadLetterNext++
				m.setStatus(func(status *Status) { status.DeadLetters++ })
			} else if errors.Is(err, deadletterrepo.ErrCommitUncertain) {
				batch.deadLetterUncertain = true
			}
			return err
		}, true)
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
			err := m.retryPendingWrite(ctx, onBusy, func() error {
				err := m.quotaSnapshots.WriteUsageEvents(ctx, batch.inserted)
				if err == nil {
					batch.quotaComplete = true
					return nil
				}
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if sqliteutil.IsBusyError(err) {
					return err
				}
				// Non-contention evidence errors require reconciliation. Do
				// not block all new raw facts on an invalid derived record.
				batch.effectsUncertain = true
				batch.quotaComplete = true
				log.Printf("collector: usage committed but quota evidence requires reconciliation")
				return nil
			}, false)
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
	m.pending = nil
	m.setStatus(func(status *Status) {
		status.PendingItems = 0
		status.PendingBytes = 0
		status.PendingSince = 0
		status.PersistenceBlocked = false
		status.LastPersistError = ""
	})
	return nil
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
			m.setStatus(func(status *Status) {
				status.PersistenceBlocked = true
				status.LastPersistError = "dead letter commit outcome uncertain; automatic replay blocked"
			})
			log.Printf("collector: dead letter commit outcome uncertain; receipt retained")
			<-ctx.Done()
			return ctx.Err()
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


type usageControlPayload int

const (
	usageControlNone usageControlPayload = iota
	usageControlSupportRefresh
	usageControlRefresh
)

func classifyUsageControlPayload(payload string) usageControlPayload {
	var record map[string]bool
	if err := json.Unmarshal([]byte(payload), &record); err != nil {
		return usageControlNone
	}
	if len(record) != 1 {
		return usageControlNone
	}
	if record["refresh"] {
		return usageControlRefresh
	}
	if record["support_refresh"] {
		return usageControlSupportRefresh
	}
	return usageControlNone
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
	snapshots := m.snapshotResolver.lookup(ctx, cfg, authIndices)
	if len(snapshots) == 0 {
		return
	}
	for i := range events {
		if events[i].AuthIndex == "" || !needsAccountSnapshotEnrichment(events[i]) {
			continue
		}
		snapshot, ok := snapshots[events[i].AuthIndex]
		if !ok {
			continue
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
		if accountSnapshotMissing && snapshot.Account != "" {
			events[i].AccountSnapshot = snapshot.Account
			updated = true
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

func (m *Manager) markError(ctx context.Context, stage string, err error) {
	m.setRunStatus(ctx, func(status *Status) {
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
