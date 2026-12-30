package collector

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	collectorpkg "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/collector"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

func TestServiceStopFlushesPendingUsageWithinBoundedTimeout(t *testing.T) {
	var pops atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0/management/usage-queue" {
			http.NotFound(w, r)
			return
		}
		if pops.Add(1) == 1 {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"request_id":"svc-stop-1","execution_id":"svc-stop-exec-1","timestamp":"2026-12-28T03:40:00Z","model":"gpt-5","tokens":{"input_tokens":10,"output_tokens":5}}]`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer upstream.Close()

	dbPath := filepath.Join(t.TempDir(), "usage.sqlite")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	// Hold an external SQLite write lock so the popped batch stays pending in memory.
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

	cfg := config.Config{
		CollectorMode: "http",
		BatchSize:     10,
		PollInterval:  15 * time.Millisecond,
	}
	mgr := collectorpkg.NewManager(cfg, st)
	svc := New(mgr)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := svc.StartRuntime(ctx, collectorpkg.RuntimeConfig{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  "secret",
		CollectorMode:  "http",
		BatchSize:      10,
		PollInterval:   15 * time.Millisecond,
	}); err != nil {
		t.Fatalf("StartRuntime: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if svc.Status().PendingItems == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if svc.Status().PendingItems != 1 {
		t.Fatalf("expected 1 pending item under write lock, got status=%+v", svc.Status())
	}

	// StopAndFlush under a short ctx deadline while SQLite is still locked must
	// surface the deadline error rather than silently swallowing it.
	shortCtx, shortCancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer shortCancel()
	if err := svc.StopAndFlush(shortCtx); err == nil {
		t.Fatal("expected StopAndFlush to return timeout error while SQLite write lock is held")
	}

	// Release write lock and flush cleanly via StopAndFlush.
	_ = tx.Rollback()
	released = true
	if err := svc.StopAndFlush(context.Background()); err != nil {
		t.Fatalf("Service.StopAndFlush: %v", err)
	}
	count, _, err := st.Counts(context.Background())
	if err != nil {
		t.Fatalf("st.Counts: %v", err)
	}
	if count != 1 {
		t.Fatalf("persisted count after Service.StopAndFlush = %d, want 1", count)
	}
}
