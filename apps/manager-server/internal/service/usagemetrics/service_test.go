package usagemetrics

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"path/filepath"
	"testing"
	"time"

	monitoringsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/monitoring"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

const baseMS = int64(1_777_996_800_000) // a whole UTC hour

func near(t *testing.T, name string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-9 {
		t.Errorf("%s = %v, want %v", name, got, want)
	}
}

func hash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func newStore(t *testing.T, events ...usage.Event) *store.Store {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.SaveModelPrices(context.Background(), map[string]store.ModelPrice{
		"model-a": {
			Prompt: 10, Completion: 50, CacheRead: 1, CacheCreation: 12.5,
			PromptConfigured: true, CompletionConfigured: true,
			CacheReadConfigured: true, CacheCreationConfigured: true,
		},
		"gpt-5.5": {Prompt: 2, Completion: 8, Cache: 0.5},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.InsertEvents(context.Background(), events); err != nil {
		t.Fatal(err)
	}
	return db
}

func event(id string, atMS int64, model, file string) usage.Event {
	latency := int64(2000)
	return usage.Event{
		EventHash: hash(id), TimestampMS: atMS, CreatedAtMS: atMS,
		Timestamp: time.UnixMilli(atMS).UTC().Format(time.RFC3339Nano),
		Model:     model, Endpoint: "POST /v1/messages", Method: "POST", Path: "/v1/messages",
		AuthIndex: "index-" + file, AuthFileSnapshot: file, AccountSnapshot: file,
		LatencyMS: &latency,
	}
}

func fixture() []usage.Event {
	cached := event("cached", baseMS+5*60_000, "model-a", "a.json")
	// Anthropic reports input without the cached part; storage normalizes it.
	cached.InputTokens, cached.CacheReadTokens, cached.CacheCreationTokens = 100_000, 700_000, 200_000
	cached.OutputTokens, cached.ReasoningTokens, cached.TotalTokens = 100_000, 40_000, 1_100_000

	fast := event("fast", baseMS+65*60_000, "gpt-5.5", "b.json")
	fast.InputTokens, fast.CachedTokens, fast.OutputTokens, fast.TotalTokens = 100_000, 50_000, 10_000, 110_000
	fast.ServiceTier = "priority"

	failed := event("failed", baseMS+70*60_000, "gpt-5.5", "b.json")
	failed.Failed = true
	return []usage.Event{cached, fast, failed}
}

func TestUsageSplitsCostByKindAndSpeed(t *testing.T) {
	db := newStore(t, fixture()...)
	got, err := New(db, true).Usage(context.Background(), Params{FromMS: baseMS, ToMS: baseMS + 2*3_600_000})
	if err != nil {
		t.Fatal(err)
	}
	if got.CostUnavailable || len(got.Rows) != 3 {
		t.Fatalf("response = %+v", got)
	}

	cached := got.Rows[0]
	if cached.Model != "model-a" || cached.Fast || cached.BucketMS != baseMS {
		t.Fatalf("first row = %+v", cached)
	}
	if cached.InputTokens != 100_000 || cached.CacheReadTokens != 700_000 ||
		cached.CacheWriteTokens != 200_000 || cached.OutputTokens != 100_000 || cached.ReasoningTokens != 40_000 {
		t.Errorf("token kinds overlap: %+v", cached)
	}
	near(t, "input cost", cached.InputCost, 1)
	near(t, "cache read cost", cached.CacheReadCost, 0.7)
	near(t, "cache write cost", cached.CacheWriteCost, 2.5)
	near(t, "output cost", cached.OutputCost, 5)
	near(t, "cost", cached.Cost, 9.2)
	near(t, "cache savings", cached.CacheSavings, 6.3)
	near(t, "latency", cached.LatencySumMS, 2000)

	failed, fast := got.Rows[1], got.Rows[2]
	if failed.Fast || failed.Failures != 1 || failed.Calls != 1 || !fast.Fast || fast.Failures != 0 {
		t.Fatalf("speed rows = %+v / %+v", failed, fast)
	}
	near(t, "fast cost", fast.Cost, 2.5*0.205)
	near(t, "fast premium", fast.FastPremium, 1.5*0.205)
	near(t, "fast parts", fast.InputCost+fast.CacheReadCost+fast.CacheWriteCost+fast.OutputCost, fast.Cost)
}

// The Usage page and upstream's analytics must never disagree on a total, with
// or without the rollups, including a partial hour at each end.
func TestUsageMatchesMonitoringTotals(t *testing.T) {
	ctx := context.Background()
	db := newStore(t, fixture()...)
	for {
		hourly, err := db.CatchUpUsageHourlyAggregate(ctx, 100, baseMS+4*3_600_000)
		if err != nil {
			t.Fatal(err)
		}
		priced, err := db.CatchUpUsagePricing(ctx, 100, baseMS+4*3_600_000)
		if err != nil {
			t.Fatal(err)
		}
		if !hourly.Pending && !priced.Pending {
			break
		}
	}
	for _, zone := range []string{"UTC", "America/Los_Angeles", "Asia/Kolkata"} {
		location, err := time.LoadLocation(zone)
		if err != nil {
			t.Fatal(err)
		}
		for _, granularity := range []string{"hour", "day"} {
			for _, rollup := range []bool{true, false} {
				from, to := baseMS-30*60_000, baseMS+2*3_600_000+30*60_000
				want, err := monitoringsvc.New(db, rollup).Analytics(ctx, monitoringsvc.Request{
					FromMS: from, ToMS: to, Include: monitoringsvc.Include{Summary: true},
				})
				if err != nil {
					t.Fatal(err)
				}
				got, err := New(db, rollup).Usage(ctx, Params{FromMS: from, ToMS: to, Granularity: granularity, Location: location})
				if err != nil {
					t.Fatal(err)
				}
				var cost float64
				var calls, failures, tokens int64
				for _, row := range got.Rows {
					cost += row.Cost
					calls += row.Calls
					failures += row.Failures
					tokens += row.InputTokens + row.CacheReadTokens + row.CacheWriteTokens + row.OutputTokens
				}
				near(t, zone+" "+granularity+" cost", cost, want.Summary.TotalCost)
				if calls != want.Summary.TotalCalls || failures != want.Summary.FailureCalls || tokens != want.Summary.TotalTokens {
					t.Errorf("%s %s rollup=%v: calls %d failures %d tokens %d, want %+v",
						zone, granularity, rollup, calls, failures, tokens, want.Summary)
				}
			}
		}
	}
}

func TestUsageRejectsInvalidRange(t *testing.T) {
	service := New(newStore(t), true)
	for _, p := range []Params{{}, {FromMS: 10, ToMS: 10}, {FromMS: 1, ToMS: baseMS}} {
		if _, err := service.Usage(context.Background(), p); !errors.Is(err, ErrInvalidRange) {
			t.Errorf("%+v: err = %v", p, err)
		}
	}
}

func TestUnpricedModelsListsOnlyUsedModelsWithoutAPrice(t *testing.T) {
	now := baseMS + 3_600_000
	unpriced := event("new", now-60_000, "model-new", "a.json")
	unpriced.InputTokens, unpriced.TotalTokens = 500, 500
	empty := event("empty", now-60_000, "model-without-tokens", "a.json")
	stale := event("stale", now-8*24*3_600_000, "model-old", "a.json")
	stale.InputTokens, stale.TotalTokens = 500, 500
	got, err := New(newStore(t, append(fixture()[:1], unpriced, empty, stale)...), true).UnpricedModels(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "model-new" {
		t.Fatalf("unpriced = %v", got)
	}
}

func TestLiveListsAccountsNewestFirst(t *testing.T) {
	now := baseMS + 3_600_000
	db := newStore(t,
		event("old", now-31*60_000, "model-a", "old.json"),
		event("a1", now-20*60_000, "model-a", "a.json"),
		event("a2", now-10*60_000, "gpt-5.5", "a.json"),
		event("b1", now-60_000, "gpt-5.5", "b.json"),
	)
	got, err := New(db, true).Live(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	if got.Calls != 3 || got.WindowMinutes != 30 || len(got.Accounts) != 2 {
		t.Fatalf("live = %+v", got)
	}
	if got.Accounts[0].AuthFile != "b.json" || got.Accounts[1].AuthFile != "a.json" ||
		got.Accounts[1].Calls != 2 || got.Accounts[1].LastSeenMS != now-10*60_000 {
		t.Fatalf("accounts = %+v", got.Accounts)
	}
}
