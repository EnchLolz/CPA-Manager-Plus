package worker

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

func TestWorkerLifecycleGoRunIsIdempotentAndHonoursStopAndCanceledContext(t *testing.T) {
	t.Run("nil and canceled contexts do not mark started and subsequent live Start runs once", func(t *testing.T) {
		var l workerLifecycle
		var runs atomic.Int32
		startedCh := make(chan struct{})
		releaseCh := make(chan struct{})

		var nilCtx context.Context
		if l.goRun(nilCtx, func() { runs.Add(1) }) {
			t.Fatal("goRun with nil context returned true, want false")
		}

		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		if l.goRun(canceledCtx, func() { runs.Add(1) }) {
			t.Fatal("goRun with canceled context returned true, want false")
		}
		liveCtx, cancelLive := context.WithCancel(context.Background())
		defer cancelLive()
		if !l.goRun(liveCtx, func() {
			runs.Add(1)
			close(startedCh)
			<-releaseCh
		}) {
			t.Fatal("first live goRun returned false, want true")
		}
		if l.goRun(liveCtx, func() { runs.Add(1) }) {
			t.Fatal("second live goRun returned true, want false (already started)")
		}

		<-startedCh
		close(releaseCh)
		l.wait()

		if l.goRun(context.Background(), func() { runs.Add(1) }) {
			t.Fatal("goRun after wait() returned true, want false")
		}
		if got := runs.Load(); got != 1 {
			t.Fatalf("goroutine run count = %d, want 1", got)
		}
	})

	t.Run("rollup worker Start called repeatedly spawns only one loop", func(t *testing.T) {
		st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })

		ctx, cancel := context.WithCancel(context.Background())
		w := NewDashboardHourlyRollupWorker(st)
		w.checkInterval = time.Hour
		w.Start(ctx)
		w.Start(ctx)
		w.Start(ctx)

		cancel()
		done := make(chan struct{})
		go func() {
			w.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("DashboardHourlyRollupWorker.Wait() hung after repeated Start calls")
		}
	})
}

func TestRunRollupLoopWithInitialDelay(t *testing.T) {
	t.Run("initialDelay=0 triggers catchUp immediately on Start", func(t *testing.T) {
		st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })

		w := NewAccountHistoryRollupWorker(st)
		w.SetInitialDelay(-5 * time.Second)
		if w.initialDelay != 0 {
			t.Fatalf("negative initialDelay = %v, want 0", w.initialDelay)
		}
		w.checkInterval = time.Hour

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		w.Start(ctx)
		// Ensure Wait returns cleanly after Start with initialDelay == 0.
		cancel()
		w.Wait()
	})

	t.Run("initialDelay>0 delays idle run until timer expires", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		wake := make(chan struct{}, 1)
		ran := make(chan time.Time, 2)
		done := make(chan struct{})
		start := time.Now()
		go func() {
			defer close(done)
			runRollupLoopWithInitialDelay(ctx, wake, 120*time.Millisecond, time.Hour, 10*time.Millisecond, func(context.Context) bool {
				ran <- time.Now()
				return false
			})
		}()

		select {
		case ts := <-ran:
			t.Fatalf("catchUp ran too early after %v (want >= 120ms)", ts.Sub(start))
		case <-time.After(20 * time.Millisecond):
		}

		select {
		case ts := <-ran:
			if elapsed := ts.Sub(start); elapsed < 80*time.Millisecond {
				t.Fatalf("catchUp ran after %v, want staggered delay", elapsed)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for delayed initial catchUp")
		}

		cancel()
		<-done
	})

	t.Run("initialDelay>0 cancels cleanly before firing", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		wake := make(chan struct{}, 1)
		var runs atomic.Int32
		done := make(chan struct{})
		go func() {
			defer close(done)
			runRollupLoopWithInitialDelay(ctx, wake, time.Hour, time.Hour, 10*time.Millisecond, func(context.Context) bool {
				runs.Add(1)
				return false
			})
		}()

		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("runRollupLoopWithInitialDelay did not exit on ctx cancel during initialDelay")
		}
		if got := runs.Load(); got != 0 {
			t.Fatalf("catchUp runs after early cancel = %d, want 0", got)
		}
	})

	t.Run("initialDelay>0 wakes immediately when Wake is signaled early", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		wake := make(chan struct{}, 1)
		ran := make(chan struct{}, 1)
		done := make(chan struct{})
		go func() {
			defer close(done)
			runRollupLoopWithInitialDelay(ctx, wake, time.Hour, time.Hour, 10*time.Millisecond, func(context.Context) bool {
				select {
				case ran <- struct{}{}:
				default:
				}
				return false
			})
		}()

		select {
		case wake <- struct{}{}:
		default:
		}

		select {
		case <-ran:
		case <-time.After(2 * time.Second):
			t.Fatal("early Wake did not bypass initialDelay")
		}

		cancel()
		<-done
	})

	t.Run("early Wake during initialDelay runs immediately without shifting initialDelay or periodic ticker phase", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		wake := make(chan struct{}, 1)
		ran := make(chan time.Time, 8)
		done := make(chan struct{})
		start := time.Now()
		go func() {
			defer close(done)
			runRollupLoopWithInitialDelay(ctx, wake, 350*time.Millisecond, 120*time.Millisecond, 10*time.Millisecond, func(context.Context) bool {
				ran <- time.Now()
				return false
			})
		}()

		select {
		case wake <- struct{}{}:
		default:
		}

		var hit1, hit2, hit3 time.Time
		select {
		case hit1 = <-ran:
			if elapsed := hit1.Sub(start); elapsed >= 200*time.Millisecond {
				t.Fatalf("early Wake took %v, want immediate execution before initialDelay", elapsed)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for early Wake execution")
		}

		select {
		case hit2 = <-ran:
			if fromStart := hit2.Sub(start); fromStart < 290*time.Millisecond {
				t.Fatalf("second run occurred after %v, want initialDelay ~350ms preserved", fromStart)
			}
			if delta := hit2.Sub(hit1); delta < 180*time.Millisecond {
				t.Fatalf("second run occurred %v after early Wake, ticker phase shifted to early Wake", delta)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for initialDelay-anchored run")
		}

		select {
		case hit3 = <-ran:
			if delta := hit3.Sub(hit2); delta < 80*time.Millisecond || delta > 500*time.Millisecond {
				t.Fatalf("periodic tick occurred %v after initialDelay run, want ~120ms checkInterval", delta)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for periodic tick anchored to initialDelay")
		}

		cancel()
		<-done
	})

	t.Run("SetInitialDelay synchronizes with Start under race detector", func(t *testing.T) {
		st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })

		w := NewAccountHistoryRollupWorker(st)
		w.checkInterval = time.Hour
		ctx, cancel := context.WithCancel(context.Background())
		doneSet := make(chan struct{})
		go func() {
			defer close(doneSet)
			for range 50 {
				w.SetInitialDelay(time.Hour)
			}
		}()
		w.Start(ctx)
		<-doneSet
		cancel()
		w.Wait()
	})

	t.Run("SetInitialDelay clamps negative values across rollup workers", func(t *testing.T) {
		st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })

		a := NewAccountHistoryRollupWorker(st)
		a.SetInitialDelay(-time.Second)
		a.SetInitialDelay(3 * time.Second)
		if a.initialDelay != 3*time.Second {
			t.Fatalf("AccountHistoryRollupWorker.initialDelay = %v, want 3s", a.initialDelay)
		}

		p := NewUsagePricingRollupWorker(st)
		p.SetInitialDelay(-time.Second)
		if p.initialDelay != 0 {
			t.Fatalf("UsagePricingRollupWorker.initialDelay = %v, want 0", p.initialDelay)
		}

		h := NewUsageHourlyAggregateWorker(st)
		h.SetInitialDelay(6 * time.Second)
		if h.initialDelay != 6*time.Second {
			t.Fatalf("UsageHourlyAggregateWorker.initialDelay = %v, want 6s", h.initialDelay)
		}

		d := NewDashboardHourlyRollupWorker(st)
		d.SetInitialDelay(21 * time.Second)
		if d.initialDelay != 21*time.Second {
			t.Fatalf("DashboardHourlyRollupWorker.initialDelay = %v, want 21s", d.initialDelay)
		}
	})
}

func TestRollupLoopWakeRespectsBusyCooldownAndAntiStarvationFloor(t *testing.T) {
	t.Run("wake does not bypass shared BUSY cooldown", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		wake := make(chan struct{}, 1)
		var busy atomic.Bool
		var runs atomic.Int32
		hits := make(chan time.Time, 8)
		done := make(chan struct{})
		go func() {
			defer close(done)
			runRollupLoopWithOptions(ctx, wake, rollupLoopOptions{
				checkInterval:     time.Hour,
				continuationDelay: 10 * time.Millisecond,
				busyBackoffBase:   160 * time.Millisecond,
				busyBackoffMax:    320 * time.Millisecond,
				lastRunWasBusy:    busy.Load,
			}, func(context.Context) bool {
				n := runs.Add(1)
				hits <- time.Now()
				if n == 1 {
					busy.Store(true)
					return true
				}
				busy.Store(false)
				return false
			})
		}()

		wake <- struct{}{}
		first := <-hits
		// Send repeated Wakes during the 160ms BUSY cooldown; none may bypass it.
		for range 4 {
			time.Sleep(15 * time.Millisecond)
			select {
			case wake <- struct{}{}:
			default:
			}
		}
		select {
		case second := <-hits:
			if delta := second.Sub(first); delta < 120*time.Millisecond {
				t.Fatalf("Wake bypassed BUSY cooldown: delta=%v, want >= 120ms", delta)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for post-cooldown retry")
		}
		cancel()
		<-done
	})

	t.Run("sustained write pressure yields then hits anti-starvation progress floor", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		wake := make(chan struct{}, 1)
		hits := make(chan time.Time, 4)
		done := make(chan struct{})
		start := time.Now()
		go func() {
			defer close(done)
			runRollupLoopWithOptions(ctx, wake, rollupLoopOptions{
				checkInterval:      time.Hour,
				continuationDelay:  10 * time.Millisecond,
				pressureYieldDelay: 25 * time.Millisecond,
				maxPressureDefer:   120 * time.Millisecond,
				writePressure:      func() bool { return true },
			}, func(context.Context) bool {
				hits <- time.Now()
				return false
			})
		}()

		wake <- struct{}{}
		select {
		case hit := <-hits:
			elapsed := hit.Sub(start)
			if elapsed < 90*time.Millisecond {
				t.Fatalf("ran too early under write pressure: elapsed=%v, want >= 90ms", elapsed)
			}
			if elapsed > 1*time.Second {
				t.Fatalf("anti-starvation floor took too long: elapsed=%v", elapsed)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("background worker starved indefinitely under sustained write pressure")
		}
		cancel()
		<-done
	})
}
