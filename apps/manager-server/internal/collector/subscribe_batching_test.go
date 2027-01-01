package collector

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	deadletterrepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/deadletter"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

func writeRESPSubscribeMessage(c net.Conn, channel, payload string) error {
	_, err := fmt.Fprintf(c, "*3\r\n$7\r\nmessage\r\n$%d\r\n%s\r\n$%d\r\n%s\r\n", len(channel), channel, len(payload), payload)
	return err
}

func TestSubscribeMicroBatchingAggregatesBurstAndRecordsDiagnostics(t *testing.T) {
	const totalEvents = 30
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				br := bufio.NewReader(c)
				for {
					line, err := readRESPCommand(br)
					if err != nil {
						return
					}
					parts := strings.Fields(line)
					if len(parts) == 0 {
						return
					}
					switch strings.ToUpper(parts[0]) {
					case "AUTH":
						_, _ = c.Write([]byte("+OK\r\n"))
					case "SUBSCRIBE":
						ch := "usage_queue"
						if len(parts) > 1 {
							ch = parts[1]
						}
						_, _ = fmt.Fprintf(c, "*3\r\n$9\r\nsubscribe\r\n$%d\r\n%s\r\n:1\r\n", len(ch), ch)
						for i := range totalEvents {
							payload := fmt.Sprintf(`{"request_id":"burst-shared","execution_id":"exec-%03d","timestamp":"2026-12-28T03:15:00.123000000Z","model":"gpt-5","tokens":{"input_tokens":10,"output_tokens":5}}`, i)
							if werr := writeRESPSubscribeMessage(c, ch, payload); werr != nil {
								return
							}
						}
						// Stay idle until closed.
						buf := make([]byte, 16)
						for {
							if _, rerr := c.Read(buf); rerr != nil {
								return
							}
						}
					case "LPOP", "RPOP":
						_, _ = c.Write([]byte("*-1\r\n"))
					case "PING":
						_, _ = c.Write([]byte("+PONG\r\n"))
					}
				}
			}(conn)
		}
	}()

	cfg := testConfig(t, "subscribe")
	db := newTestStore(t)
	manager := NewManager(cfg, db)
	manager.subscribeBatchMaxItemsVal = 10
	manager.subscribeBatchMaxWindowVal = 120 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager.Start(ctx, RuntimeConfig{
		CPAUpstreamURL: "http://" + ln.Addr().String(),
		ManagementKey:  "secret",
		CollectorMode:  "subscribe",
		Queue:          "usage_queue",
		PollInterval:   20 * time.Millisecond,
	})
	defer func() { _ = manager.StopAndWait(context.Background()) }()

	waitFor(t, func() bool {
		st := manager.Status()
		return st.TotalInserted == totalEvents && st.Diagnostics != nil && st.Diagnostics.SubscribeEvents == totalEvents
	})

	st := manager.Status()
	if st.TotalSkipped != 0 {
		t.Fatalf("TotalSkipped = %d, want 0 (execution_id must prevent same-ms collision)", st.TotalSkipped)
	}
	if st.Diagnostics == nil {
		t.Fatalf("expected non-nil Diagnostics in status: %+v", st)
	}
	if st.Diagnostics.SubscribeEvents != totalEvents {
		t.Fatalf("SubscribeEvents = %d, want %d", st.Diagnostics.SubscribeEvents, totalEvents)
	}
	if st.Diagnostics.SubscribeBatches <= 0 || st.Diagnostics.SubscribeBatches >= totalEvents {
		t.Fatalf("SubscribeBatches = %d, want aggregated count in (0, %d)", st.Diagnostics.SubscribeBatches, totalEvents)
	}
	if st.Diagnostics.LastBatchItems <= 0 {
		t.Fatalf("LastBatchItems = %d, want > 0", st.Diagnostics.LastBatchItems)
	}
}

func TestSubscribeMicroBatchRefreshControlActsAsSnapshotBarrier(t *testing.T) {
	var authCalls atomic.Int32
	cpaHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v0/management/auth-files" {
			call := authCalls.Add(1)
			label := "pre-refresh-label"
			if call >= 2 {
				label = "post-refresh-label"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"files": []map[string]any{
					{
						"auth_index": "idx-1",
						"name":       "codex-acct.json",
						"provider":   "codex",
						"label":      label,
						"account":    "acct@example.com",
					},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer cpaHTTP.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				br := bufio.NewReader(c)
				for {
					line, err := readRESPCommand(br)
					if err != nil {
						return
					}
					parts := strings.Fields(line)
					if len(parts) == 0 {
						return
					}
					switch strings.ToUpper(parts[0]) {
					case "AUTH":
						_, _ = c.Write([]byte("+OK\r\n"))
					case "SUBSCRIBE":
						ch := "usage_queue"
						if len(parts) > 1 {
							ch = parts[1]
						}
						_, _ = fmt.Fprintf(c, "*3\r\n$9\r\nsubscribe\r\n$%d\r\n%s\r\n:1\r\n", len(ch), ch)
						// Emit pre-refresh event, refresh control frame, and post-refresh event back-to-back inside one window.
						_ = writeRESPSubscribeMessage(c, ch, `{"request_id":"ev-before","execution_id":"exec-before","timestamp":"2026-12-28T03:20:00Z","model":"gpt-5","auth_index":"idx-1","tokens":{"input_tokens":1,"output_tokens":1}}`)
						_ = writeRESPSubscribeMessage(c, ch, `{"refresh":true}`)
						_ = writeRESPSubscribeMessage(c, ch, `{"request_id":"ev-after","execution_id":"exec-after","timestamp":"2026-12-28T03:20:01Z","model":"gpt-5","auth_index":"idx-1","tokens":{"input_tokens":1,"output_tokens":1}}`)
						buf := make([]byte, 16)
						for {
							if _, rerr := c.Read(buf); rerr != nil {
								return
							}
						}
					case "LPOP", "RPOP":
						_, _ = c.Write([]byte("*-1\r\n"))
					case "PING":
						_, _ = c.Write([]byte("+PONG\r\n"))
					}
				}
			}(conn)
		}
	}()

	cfg := testConfig(t, "subscribe")
	db := newTestStore(t)
	manager := NewManager(cfg, db)
	manager.subscribeBatchMaxItemsVal = 64
	manager.subscribeBatchMaxWindowVal = 150 * time.Millisecond
	// Point snapshot resolver HTTP client to mock auth-files endpoint while RESP connects to ln.
	baseTransport := http.DefaultTransport.(*http.Transport).Clone()
	manager.snapshotResolver.client = &http.Client{
		Timeout: 2 * time.Second,
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			cloned := req.Clone(req.Context())
			cloned.URL.Scheme = "http"
			cloned.URL.Host = strings.TrimPrefix(cpaHTTP.URL, "http://")
			return baseTransport.RoundTrip(cloned)
		}),
	}

	var mu sync.Mutex
	labelsByReq := map[string]string{}
	manager.SetUsageEventHandler(UsageEventHandlerFunc(func(_ context.Context, _ RuntimeConfig, events []usage.Event) {
		mu.Lock()
		defer mu.Unlock()
		for _, ev := range events {
			labelsByReq[ev.RequestID] = ev.AuthLabelSnapshot
		}
	}))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager.Start(ctx, RuntimeConfig{
		CPAUpstreamURL: "http://" + ln.Addr().String(),
		ManagementKey:  "secret",
		CollectorMode:  "subscribe",
		Queue:          "usage_queue",
		PollInterval:   20 * time.Millisecond,
	})
	defer func() { _ = manager.StopAndWait(context.Background()) }()

	waitFor(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		_, okBefore := labelsByReq["ev-before"]
		_, okAfter := labelsByReq["ev-after"]
		return okBefore && okAfter
	})
	if err := manager.StopAndWait(context.Background()); err != nil {
		t.Fatalf("StopAndWait: %v", err)
	}

	mu.Lock()
	beforeLabel := labelsByReq["ev-before"]
	afterLabel := labelsByReq["ev-after"]
	mu.Unlock()
	if beforeLabel != "pre-refresh-label" {
		t.Fatalf("ev-before AuthLabelSnapshot = %q, want pre-refresh-label", beforeLabel)
	}
	if afterLabel != "post-refresh-label" {
		t.Fatalf("ev-after AuthLabelSnapshot = %q, want post-refresh-label (refresh must act as batch barrier)", afterLabel)
	}
}

func TestSubscribeMicroBatchFlushesCleanlyOnTrialHoldWithoutWaitingWindow(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()

	sent := make(chan struct{}, 1)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				br := bufio.NewReader(c)
				for {
					line, err := readRESPCommand(br)
					if err != nil {
						return
					}
					parts := strings.Fields(line)
					if len(parts) == 0 {
						return
					}
					switch strings.ToUpper(parts[0]) {
					case "AUTH":
						_, _ = c.Write([]byte("+OK\r\n"))
					case "SUBSCRIBE":
						ch := "usage_queue"
						if len(parts) > 1 {
							ch = parts[1]
						}
						_, _ = fmt.Fprintf(c, "*3\r\n$9\r\nsubscribe\r\n$%d\r\n%s\r\n:1\r\n", len(ch), ch)
						for i := range 3 {
							_ = writeRESPSubscribeMessage(c, ch, fmt.Sprintf(`{"request_id":"hold-%d","execution_id":"hold-exec-%d","timestamp":"2026-12-28T03:25:00Z","model":"gpt-5","tokens":{"input_tokens":5,"output_tokens":5}}`, i, i))
						}
						select {
						case sent <- struct{}{}:
						default:
						}
						buf := make([]byte, 16)
						for {
							if _, rerr := c.Read(buf); rerr != nil {
								return
							}
						}
					case "LPOP", "RPOP":
						_, _ = c.Write([]byte("*-1\r\n"))
					case "PING":
						_, _ = c.Write([]byte("+PONG\r\n"))
					}
				}
			}(conn)
		}
	}()

	cfg := testConfig(t, "subscribe")
	db := newTestStore(t)
	manager := NewManager(cfg, db)
	manager.subscribeBatchMaxItemsVal = 64
	manager.subscribeBatchMaxWindowVal = 3 * time.Second

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager.Start(ctx, RuntimeConfig{
		CPAUpstreamURL: "http://" + ln.Addr().String(),
		ManagementKey:  "secret",
		CollectorMode:  "subscribe",
		Queue:          "usage_queue",
		PollInterval:   20 * time.Millisecond,
	})
	defer func() { _ = manager.StopAndWait(context.Background()) }()

	<-sent
	waitFor(t, func() bool {
		return manager.subscribeBuffered.Load() == 3
	})

	middleware.EngageProcessTrialHold()
	defer middleware.ReleaseProcessTrialHold()

	quiesceStart := time.Now()
	quiesceCtx, quiesceCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer quiesceCancel()
	if err := manager.QuiesceForTrialHold(quiesceCtx); err != nil {
		t.Fatalf("QuiesceForTrialHold failed: %v", err)
	}
	if elapsed := time.Since(quiesceStart); elapsed >= 1500*time.Millisecond {
		t.Fatalf("QuiesceForTrialHold waited on 3s batch window: elapsed=%v", elapsed)
	}
	eventsCount, _, err := db.Counts(context.Background())
	if err != nil {
		t.Fatalf("db.Counts: %v", err)
	}
	if eventsCount != 3 {
		t.Fatalf("events persisted on TrialHold flush = %d, want 3", eventsCount)
	}
}

func TestDeadLetterUncertainAutoRecoversAfterConsecutiveAbsentProbes(t *testing.T) {
	db := newTestStore(t)
	baseRepo := db.DeadLetters
	writer := &scriptDeadLetterWriter{
		Repository: baseRepo,
		onCall: func(call int64, ctx context.Context, payload string, errText string) error {
			if call == 1 {
				return deadletterrepo.ErrCommitUncertain
			}
			return baseRepo.Insert(ctx, payload, errText)
		},
	}
	db.DeadLetters = writer
	manager := NewManager(testConfig(t, "http"), db)
	manager.deadLetterProbeTick = 10 * time.Millisecond
	manager.deadLetterAutoReplayProbes = 3

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := manager.processItems(ctx, RuntimeConfig{}, []string{"not-json"}); err != nil {
		t.Fatalf("expected dead letter to auto-recover after 3 absent probes, got err=%v", err)
	}
	st := manager.Status()
	_, deadLetters, err := db.Counts(ctx)
	if err != nil || deadLetters != 1 || st.DeadLetters != 1 || st.PersistenceBlocked || writer.callCount() != 2 {
		t.Fatalf("unexpected state after auto-recovery: db=%d status=%+v calls=%d err=%v", deadLetters, st, writer.callCount(), err)
	}
}

func TestSubscribeBurstWithConcurrentDerivedMaintenanceZeroLoss(t *testing.T) {
	const totalEvents = 120
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				br := bufio.NewReader(c)
				for {
					line, err := readRESPCommand(br)
					if err != nil {
						return
					}
					parts := strings.Fields(line)
					if len(parts) == 0 {
						return
					}
					switch strings.ToUpper(parts[0]) {
					case "AUTH":
						_, _ = c.Write([]byte("+OK\r\n"))
					case "SUBSCRIBE":
						ch := "usage_queue"
						if len(parts) > 1 {
							ch = parts[1]
						}
						_, _ = fmt.Fprintf(c, "*3\r\n$9\r\nsubscribe\r\n$%d\r\n%s\r\n:1\r\n", len(ch), ch)
						for i := range totalEvents {
							payload := fmt.Sprintf(`{"request_id":"conc-%d","execution_id":"conc-exec-%d","timestamp":"2026-12-28T03:30:%02d.%03dZ","model":"gpt-5","tokens":{"input_tokens":10,"output_tokens":5}}`, i, i, i%60, i%1000)
							if werr := writeRESPSubscribeMessage(c, ch, payload); werr != nil {
								return
							}
						}
						buf := make([]byte, 16)
						for {
							if _, rerr := c.Read(buf); rerr != nil {
								return
							}
						}
					case "LPOP", "RPOP":
						_, _ = c.Write([]byte("*-1\r\n"))
					case "PING":
						_, _ = c.Write([]byte("+PONG\r\n"))
					}
				}
			}(conn)
		}
	}()

	dbPath := filepath.Join(t.TempDir(), "usage.sqlite")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	cfg := testConfig(t, "subscribe")
	manager := NewManager(cfg, st)
	manager.subscribeBatchMaxItemsVal = 32
	manager.subscribeBatchMaxWindowVal = 80 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Run derived cleanup concurrently with write-pressure awareness.
	stopMaint := sqliterepo.StartDerivedMaintenanceTrackedWithOptions(ctx, st.SQLDB(), sqliterepo.DerivedMaintenanceOptions{
		InitialDelay:  0,
		WritePressure: manager.WritePressureActive,
	})
	defer func() {
		cancel()
		stopMaint()
	}()

	manager.Start(ctx, RuntimeConfig{
		CPAUpstreamURL: "http://" + ln.Addr().String(),
		ManagementKey:  "secret",
		CollectorMode:  "subscribe",
		Queue:          "usage_queue",
		PollInterval:   20 * time.Millisecond,
	})
	defer func() { _ = manager.StopAndWait(context.Background()) }()

	waitFor(t, func() bool {
		return manager.Status().TotalInserted == totalEvents
	})
	count, deadLetters, err := st.Counts(context.Background())
	if err != nil {
		t.Fatalf("st.Counts: %v", err)
	}
	if count != totalEvents || deadLetters != 0 {
		t.Fatalf("counts = (%d, %d), want (%d, 0)", count, deadLetters, totalEvents)
	}
	waitFor(t, func() bool {
		d := manager.Status().Diagnostics
		return d != nil && d.SubscribeEvents == totalEvents
	})
	if errs := manager.Status().Diagnostics; errs == nil || errs.SubscribeBatches >= totalEvents {
		t.Fatalf("expected batched subscribe writes under burst, diagnostics=%+v", errs)
	}
}

func TestSubscribeFullFrameChBlockedSQLiteStopFlushesAllDecodedFrames(t *testing.T) {
	// Batch size 4 -> frameCh capacity 4. Push 8 usage events + 1 refresh frame
	// (9 total frames): batch 1 (4 events) blocks on SQLite, 4 frames fill
	// frameCh (including the refresh barrier), and frame 9 blocks the reader
	// goroutine on send. StopAndWait must drain, enrich with pre/post-refresh
	// account snapshots, and flush ALL 8 events cleanly.
	const totalEvents = 8
	const totalFrames = totalEvents + 1 // +1 for refresh control frame
	var authCalls atomic.Int32
	cpaHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v0/management/auth-files" {
			call := authCalls.Add(1)
			label := "pre-refresh-label"
			if call >= 2 {
				label = "post-refresh-label"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"files": []map[string]any{
					{
						"auth_index": "idx-1",
						"name":       "codex-acct.json",
						"provider":   "codex",
						"label":      label,
						"account":    "acct@example.com",
					},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer cpaHTTP.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()

	pushedAll := make(chan struct{}, 1)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				br := bufio.NewReader(c)
				for {
					line, err := readRESPCommand(br)
					if err != nil {
						return
					}
					parts := strings.Fields(line)
					if len(parts) == 0 {
						return
					}
					switch strings.ToUpper(parts[0]) {
					case "AUTH":
						_, _ = c.Write([]byte("+OK\r\n"))
					case "SUBSCRIBE":
						ch := "usage_queue"
						if len(parts) > 1 {
							ch = parts[1]
						}
						_, _ = fmt.Fprintf(c, "*3\r\n$9\r\nsubscribe\r\n$%d\r\n%s\r\n:1\r\n", len(ch), ch)
						for i := range totalEvents {
							if i == 6 {
								_ = writeRESPSubscribeMessage(c, ch, `{"refresh":true}`)
							}
							payload := fmt.Sprintf(`{"request_id":"full-%02d","execution_id":"full-exec-%02d","timestamp":"2026-12-28T03:45:00.000Z","model":"gpt-5","auth_index":"idx-1","tokens":{"input_tokens":5,"output_tokens":5}}`, i, i)
							if werr := writeRESPSubscribeMessage(c, ch, payload); werr != nil {
								return
							}
						}
						select {
						case pushedAll <- struct{}{}:
						default:
						}
						buf := make([]byte, 16)
						for {
							if _, rerr := c.Read(buf); rerr != nil {
								return
							}
						}
					case "LPOP", "RPOP":
						_, _ = c.Write([]byte("*-1\r\n"))
					case "PING":
						_, _ = c.Write([]byte("+PONG\r\n"))
					}
				}
			}(conn)
		}
	}()

	dbPath := filepath.Join(t.TempDir(), "usage.sqlite")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	// Hold an external SQLite write lock so the first batch blocks in InsertEvents
	// while the dedicated reader goroutine fills frameCh with remaining frames.
	blocker, err := sqliterepo.Open(dbPath)
	if err != nil {
		t.Fatalf("open blocker: %v", err)
	}
	defer func() { _ = blocker.Close() }()
	tx, err := blocker.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin blocker tx: %v", err)
	}
	released := false
	defer func() {
		if !released {
			_ = tx.Rollback()
		}
	}()

	cfg := testConfig(t, "subscribe")
	manager := NewManager(cfg, st)
	manager.subscribeBatchMaxItemsVal = 4
	manager.subscribeBatchMaxWindowVal = 50 * time.Millisecond
	baseTransport := http.DefaultTransport.(*http.Transport).Clone()
	manager.snapshotResolver.client = &http.Client{
		Timeout: 2 * time.Second,
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			cloned := req.Clone(req.Context())
			cloned.URL.Scheme = "http"
			cloned.URL.Host = strings.TrimPrefix(cpaHTTP.URL, "http://")
			return baseTransport.RoundTrip(cloned)
		}),
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager.Start(ctx, RuntimeConfig{
		CPAUpstreamURL: "http://" + ln.Addr().String(),
		ManagementKey:  "secret",
		CollectorMode:  "subscribe",
		Queue:          "usage_queue",
		PollInterval:   20 * time.Millisecond,
	})

	<-pushedAll
	// Wait until batch 1 (4) is pending in SQLite AND frameCh (4) is full AND
	// the reader goroutine has decoded frame 9 and blocked on frameCh send.
	waitFor(t, func() bool {
		// PendingItems is published before snapshot enrichment. Cancelling
		// there can interrupt the first lookup and force a second one on replay.
		return manager.activeWriteInFlight.Load() > 0 && manager.subscribeBuffered.Load() == totalFrames
	})

	// Release SQLite lock right before StopAndWait so drainReaderToPending +
	// resumePendingUsage flush both batch 1 and every decoded frame from frameCh.
	_ = tx.Rollback()
	released = true
	stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer stopCancel()
	if err := manager.StopAndWait(stopCtx); err != nil {
		t.Fatalf("StopAndWait: %v", err)
	}

	count, deadLetters, err := st.Counts(context.Background())
	if err != nil {
		t.Fatalf("st.Counts: %v", err)
	}
	if count != totalEvents || deadLetters != 0 {
		t.Fatalf("counts after full-frameCh blocked stop = (%d, %d), want (%d, 0)", count, deadLetters, totalEvents)
	}
	if manager.hasPendingUsage() || manager.subscribeBuffered.Load() != 0 {
		t.Fatalf("expected clean pending/buffer after StopAndWait: hasPending=%v buffered=%d", manager.hasPendingUsage(), manager.subscribeBuffered.Load())
	}
	// Verify snapshot enrichment on both sides of the queued refresh barrier.
	rows, err := st.SQLDB().QueryContext(context.Background(), `select request_id, coalesce(auth_label_snapshot, '') from usage_events order by request_id asc`)
	if err != nil {
		t.Fatalf("query usage_events snapshots: %v", err)
	}
	defer func() { _ = rows.Close() }()
	gotLabels := map[string]string{}
	for rows.Next() {
		var reqID, label string
		if err := rows.Scan(&reqID, &label); err != nil {
			t.Fatalf("scan snapshot row: %v", err)
		}
		gotLabels[reqID] = label
	}
	for i := range totalEvents {
		reqID := fmt.Sprintf("full-%02d", i)
		want := "pre-refresh-label"
		if i >= 6 {
			want = "post-refresh-label"
		}
		if gotLabels[reqID] != want {
			t.Fatalf("request %s auth_label_snapshot = %q, want %q (all=%v)", reqID, gotLabels[reqID], want, gotLabels)
		}
	}
}

func TestSubscribeQueuedPongPreservesNetworkReceiveTimestamp(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()

	sendPong := make(chan struct{}, 1)
	sent := make(chan struct{}, 1)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				br := bufio.NewReader(c)
				for {
					line, err := readRESPCommand(br)
					if err != nil {
						return
					}
					parts := strings.Fields(line)
					if len(parts) == 0 {
						return
					}
					switch strings.ToUpper(parts[0]) {
					case "AUTH":
						_, _ = c.Write([]byte("+OK\r\n"))
					case "SUBSCRIBE":
						ch := "usage_queue"
						if len(parts) > 1 {
							ch = parts[1]
						}
						_, _ = fmt.Fprintf(c, "*3\r\n$9\r\nsubscribe\r\n$%d\r\n%s\r\n:1\r\n", len(ch), ch)
						// Emit 1 event (blocks SQLite), then wait for test to advance
						// wire clock to pongTimeMS before sending PONG so the PONG's
						// exact wire timestamp is distinguishable from both initial
						// observation and post-block wall time.
						_ = writeRESPSubscribeMessage(c, ch, `{"request_id":"pong-ev-1","execution_id":"pong-exec-1","timestamp":"2026-12-28T03:50:00Z","model":"gpt-5","tokens":{"input_tokens":5,"output_tokens":5}}`)
						<-sendPong
						_, _ = c.Write([]byte("+PONG\r\n"))
						select {
						case sent <- struct{}{}:
						default:
						}
						buf := make([]byte, 16)
						for {
							if _, rerr := c.Read(buf); rerr != nil {
								return
							}
						}
					case "LPOP", "RPOP":
						_, _ = c.Write([]byte("*-1\r\n"))
					case "PING":
						_, _ = c.Write([]byte("+PONG\r\n"))
					}
				}
			}(conn)
		}
	}()

	dbPath := filepath.Join(t.TempDir(), "usage.sqlite")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	// Hold SQLite write lock so the event + PONG sit received on the wire while
	// our fake clock advances before commit.
	blocker, err := sqliterepo.Open(dbPath)
	if err != nil {
		t.Fatalf("open blocker: %v", err)
	}
	defer func() { _ = blocker.Close() }()
	tx, err := blocker.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin blocker tx: %v", err)
	}
	released := false
	defer func() {
		if !released {
			_ = tx.Rollback()
		}
	}()

	var fakeNow atomic.Int64
	const receiveTimeMS int64 = 1_766_900_000_000
	const pongTimeMS int64 = receiveTimeMS + 35_000 // > 30s subscribe heartbeat throttle so PONG emits a distinct observation
	const postBlockTimeMS int64 = receiveTimeMS + 90_000
	fakeNow.Store(receiveTimeMS)

	cfg := testConfig(t, "subscribe")
	manager := NewManager(cfg, st)
	manager.SetNowFunc(fakeNow.Load)
	manager.subscribeBatchMaxItemsVal = 1
	manager.subscribeBatchMaxWindowVal = 50 * time.Millisecond

	var obsMu sync.Mutex
	var observedTimes []int64
	manager.SetObservationCallbacks(func(_ context.Context, ev ObservationEvent) error {
		obsMu.Lock()
		observedTimes = append(observedTimes, ev.ObservedAtMS)
		obsMu.Unlock()
		return nil
	}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager.Start(ctx, RuntimeConfig{
		CPAUpstreamURL: "http://" + ln.Addr().String(),
		ManagementKey:  "secret",
		CollectorMode:  "subscribe",
		Queue:          "usage_queue",
		PollInterval:   20 * time.Millisecond,
	})
	defer func() { _ = manager.StopAndWait(context.Background()) }()

	waitFor(t, func() bool {
		return manager.Status().PendingItems == 1
	})
	// Advance wire clock to pongTimeMS and send PONG while SQLite is still blocked.
	fakeNow.Store(pongTimeMS)
	sendPong <- struct{}{}
	<-sent
	time.Sleep(30 * time.Millisecond)

	// Advance wall clock to postBlockTimeMS before unblocking SQLite.
	fakeNow.Store(postBlockTimeMS)
	_ = tx.Rollback()
	released = true

	waitFor(t, func() bool {
		obsMu.Lock()
		defer obsMu.Unlock()
		for _, ts := range observedTimes {
			if ts == pongTimeMS {
				return true
			}
		}
		return false
	})

	obsMu.Lock()
	times := append([]int64(nil), observedTimes...)
	obsMu.Unlock()
	for _, ts := range times {
		if ts >= postBlockTimeMS {
			t.Fatalf("heartbeat published post-block wall time %d instead of wire receive time %d (all=%v)", ts, pongTimeMS, times)
		}
	}
}

func TestDiagnosticsBusyAttributionAndJSONOmitempty(t *testing.T) {
	db := newTestStore(t)
	manager := NewManager(testConfig(t, "http"), db)

	// Zero-value Status omits diagnostics in JSON for backward compatibility.
	raw, err := json.Marshal(manager.Status())
	if err != nil {
		t.Fatalf("json.Marshal(Status): %v", err)
	}
	if strings.Contains(string(raw), `"diagnostics"`) {
		t.Fatalf("expected zero diagnostics to be omitted from JSON, got %s", string(raw))
	}

	// Simulate raw BUSY and quota BUSY counters and verify distinct JSON attribution.
	manager.diagRawInsertBusyRetries.Add(2)
	manager.diagQuotaWriteBusyRetries.Add(3)
	raw, err = json.Marshal(manager.Status())
	if err != nil {
		t.Fatalf("json.Marshal(Status with diag): %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	diag, ok := decoded["diagnostics"].(map[string]any)
	if !ok {
		t.Fatalf("expected diagnostics object in JSON, got %s", string(raw))
	}
	if diag["rawInsertBusyRetries"] != float64(2) || diag["quotaWriteBusyRetries"] != float64(3) {
		t.Fatalf("unexpected busy attribution: %+v", diag)
	}
}

type probeErrorDeadLetterWriter struct {
	deadletterrepo.Repository
	calls      atomic.Int64
	probeCalls atomic.Int32
	onCall     func(call int64, ctx context.Context, payload, errText string) error
	onExists   func(probe int32, ctx context.Context, afterID int64, payload, errText string) (bool, error)
}

func (w *probeErrorDeadLetterWriter) Insert(ctx context.Context, payload, errText string) error {
	call := w.calls.Add(1)
	if w.onCall != nil {
		return w.onCall(call, ctx, payload, errText)
	}
	return w.Repository.Insert(ctx, payload, errText)
}

func (w *probeErrorDeadLetterWriter) ExistsAfterID(ctx context.Context, afterID int64, payload, errText string) (bool, error) {
	probe := w.probeCalls.Add(1)
	if w.onExists != nil {
		return w.onExists(probe, ctx, afterID, payload, errText)
	}
	return w.Repository.ExistsAfterID(ctx, afterID, payload, errText)
}

func TestDeadLetterProbeErrorResetsAbsentStreakAndReUncertainReblocks(t *testing.T) {
	db := newTestStore(t)
	baseRepo := db.DeadLetters
	writer := &probeErrorDeadLetterWriter{
		Repository: baseRepo,
		onCall: func(call int64, ctx context.Context, payload string, errText string) error {
			if call <= 2 {
				return deadletterrepo.ErrCommitUncertain
			}
			return baseRepo.Insert(ctx, payload, errText)
		},
		onExists: func(probe int32, ctx context.Context, afterID int64, payload string, errText string) (bool, error) {
			// Fail on the 2nd probe so consecutive absent streak resets to 0.
			if probe == 2 {
				return false, fmt.Errorf("transient probe io error")
			}
			return baseRepo.ExistsAfterID(ctx, afterID, payload, errText)
		},
	}
	db.DeadLetters = writer
	manager := NewManager(testConfig(t, "http"), db)
	manager.deadLetterProbeTick = 10 * time.Millisecond
	manager.deadLetterAutoReplayProbes = 2

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := manager.processItems(ctx, RuntimeConfig{}, []string{"not-json"}); err != nil {
		t.Fatalf("expected eventual auto-recovery after probe error and second uncertain commit, got err=%v", err)
	}
	// Call 1 (uncertain) -> probes 1(absent), 2(err -> reset), 3(absent), 4(absent) -> Call 2 (uncertain again, re-blocks) -> probes 5(absent), 6(absent) -> Call 3 (succeeds).
	if got := writer.calls.Load(); got != 3 {
		t.Fatalf("writer calls = %d, want 3 (initial + re-blocked uncertain + final success)", got)
	}
	if got := writer.probeCalls.Load(); got < 6 {
		t.Fatalf("probeCalls = %d, want >= 6 (probe error must reset absent streak)", got)
	}
}
