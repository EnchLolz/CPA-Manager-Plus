package usagemetrics

import (
	"context"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

func span(id string, startMS, latencyMS int64) usage.Event {
	e := event(id, startMS, "model-a", "a.json")
	e.LatencyMS = &latencyMS
	return e
}

func TestActivityCountsRequestsRunningAtOnce(t *testing.T) {
	const minute = int64(60_000)
	db := newStore(t,
		// Started before the range and still running in it.
		span("lead", baseMS-10*minute, 15*minute),
		span("a", baseMS+minute, 2*minute),
		span("b", baseMS+2*minute, 10*minute),
		// Starts the moment "a" ends, so they never overlap.
		span("c", baseMS+3*minute, minute),
		// Runs from the second hour into the fourth; nothing starts in the third.
		span("long", baseMS+110*minute, 80*minute),
	)
	got, err := New(db, true).Activity(context.Background(), Params{FromMS: baseMS, ToMS: baseMS + 4*hourMS})
	if err != nil {
		t.Fatal(err)
	}
	want := []struct{ start, calls, peak int64 }{
		{baseMS, 3, 3}, {baseMS + hourMS, 1, 1}, {baseMS + 2*hourMS, 0, 1}, {baseMS + 3*hourMS, 0, 1},
	}
	if len(got.Hours) != len(want) {
		t.Fatalf("hours = %+v", got.Hours)
	}
	for i, w := range want {
		if h := got.Hours[i]; h.StartMS != w.start || h.Calls != w.calls || h.Peak != w.peak {
			t.Errorf("hour %d = %+v, want %+v", i, h, w)
		}
	}
}

func TestActivityMatchesUsageTotals(t *testing.T) {
	firstToken := int64(400)
	events := fixture()
	events[0].TTFTMS = &firstToken
	service := New(newStore(t, events...), true)
	params := Params{FromMS: baseMS, ToMS: baseMS + 2*hourMS}
	rows, err := service.Usage(context.Background(), params)
	if err != nil {
		t.Fatal(err)
	}
	got, err := service.Activity(context.Background(), params)
	if err != nil {
		t.Fatal(err)
	}
	var want, sum Hour
	for _, r := range rows.Rows {
		want.Calls += r.Calls
		want.Failures += r.Failures
		want.CacheReadTokens += r.CacheReadTokens
		want.CacheSavings += r.CacheSavings
		want.Cost += r.Cost
	}
	for _, h := range got.Hours {
		sum.Calls += h.Calls
		sum.Failures += h.Failures
		sum.CacheReadTokens += h.CacheReadTokens
		sum.CacheSavings += h.CacheSavings
		sum.Cost += h.Cost
		sum.FirstTokenSumMS += h.FirstTokenSumMS
		sum.FirstTokenSamples += h.FirstTokenSamples
	}
	near(t, "cost", sum.Cost, want.Cost)
	near(t, "savings", sum.CacheSavings, want.CacheSavings)
	if sum.Calls != want.Calls || sum.Failures != want.Failures || sum.CacheReadTokens != want.CacheReadTokens {
		t.Errorf("activity = %+v, want %+v", sum, want)
	}
	if sum.FirstTokenSumMS != 400 || sum.FirstTokenSamples != 1 {
		t.Errorf("first token = %d over %d", sum.FirstTokenSumMS, sum.FirstTokenSamples)
	}
}

func TestFailuresGroupByStatus(t *testing.T) {
	failure := func(id string, atMS int64, status int) usage.Event {
		e := event(id, atMS, "model-a", "a.json")
		e.Failed = true
		if status > 0 {
			e.FailStatusCode = status
		}
		return e
	}
	db := newStore(t,
		event("ok", baseMS+1, "model-a", "a.json"),
		failure("before", baseMS-1, 400),
		failure("r1", baseMS+2, 429), failure("r2", baseMS+dayMS+3, 429),
		failure("none", baseMS+4, 0),
		failure("after", baseMS+2*dayMS, 500),
	)
	service := New(db, true)
	// The second pass answers from the finished days it remembered.
	for range 2 {
		got, err := service.Failures(context.Background(), baseMS, baseMS+2*dayMS, baseMS+30*dayMS)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Reasons) != 2 || got.Reasons[0] != (FailureReason{429, 2}) || got.Reasons[1] != (FailureReason{0, 1}) {
			t.Fatalf("reasons = %+v", got.Reasons)
		}
	}
	if len(service.failures.days) == 0 {
		t.Error("finished days were not remembered")
	}
}
