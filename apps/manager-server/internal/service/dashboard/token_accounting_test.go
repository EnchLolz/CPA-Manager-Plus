package dashboard

import (
	"context"
	"math"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

// dashboardGeminiPrices prices Gemini "thoughts" at prompt=1, completion=4,
// cache_read=0.1, cache_creation=1.25 per 1M tokens.
func dashboardGeminiPrices() map[string]store.ModelPrice {
	return map[string]store.ModelPrice{
		"gemini-2.5-pro": {
			Prompt:        1,
			Completion:    4,
			CacheRead:     0.1,
			CacheCreation: 1.25,
		},
	}
}

// TestCostForChannelStatIncludesGeminiReasoningTokens pins the channel-health
// cost helper to the canonical Gemini thoughts fixture: input=100,
// cache_read=20, output=30, reasoning=10. Prompt is input minus fine-grained
// cache buckets (80), so the cost is 80*1 + 20*0.1 + 30*4 + 10*4 = 242 micros.
func TestCostForChannelStatIncludesGeminiReasoningTokens(t *testing.T) {
	stat := store.ChannelModelStat{
		Model:           "gemini-2.5-pro",
		BillingModel:    "gemini-2.5-pro",
		InputTokens:     100,
		OutputTokens:    30,
		ReasoningTokens: 10,
		CacheReadTokens: 20,
	}
	stat.PricingBand = usage.PricingBand{PricingModel: "gemini-2.5-pro"}

	got := math.Round(costForChannelStat(stat, dashboardGeminiPrices()) * 1_000_000)
	if got != 242 {
		t.Fatalf("channel cost = %.0f micros, want 242", got)
	}

	withoutReasoning := stat
	withoutReasoning.ReasoningTokens = 0
	if old := math.Round(costForChannelStat(withoutReasoning, dashboardGeminiPrices()) * 1_000_000); old != 202 {
		t.Fatalf("channel cost without reasoning = %.0f micros, want 202", old)
	}
}

// TestSummaryChannelHealthIncludesGeminiReasoningCost drives the full dashboard
// summary and checks the Gemini reasoning cost reaches ChannelHealth.
func TestSummaryChannelHealthIncludesGeminiReasoningCost(t *testing.T) {
	db := newDashboardTestStore(t)
	ctx := context.Background()
	todayStart := int64(1_778_000_000_000)
	nowMS := todayStart + 60*60*1000
	latency := int64(50)

	if err := db.SaveModelPrices(ctx, dashboardGeminiPrices()); err != nil {
		t.Fatalf("save prices: %v", err)
	}
	event := dashboardEvent("gemini-thoughts-dashboard", todayStart+10*60*1000, "gemini-2.5-pro", false, 100, 30, 10, 0, 0, 140, &latency)
	event.CacheReadTokens = 20
	event.ResolvedModel = "gemini-2.5-pro"
	event.AuthType = "gemini"
	if _, err := db.InsertEvents(ctx, []usage.Event{event}); err != nil {
		t.Fatalf("insert events: %v", err)
	}

	resp, err := New(db).Summary(ctx, SummaryParams{
		TodayStartMS: todayStart,
		NowMS:        nowMS,
	})
	if err != nil {
		t.Fatalf("summary: %v", err)
	}
	if got := math.Round(resp.Today.TotalCost * 1_000_000); got != 242 {
		t.Fatalf("today total cost = %.0f micros, want 242", got)
	}
	if len(resp.ChannelHealth) != 1 {
		t.Fatalf("channel health = %#v", resp.ChannelHealth)
	}
	if got := math.Round(resp.ChannelHealth[0].Cost * 1_000_000); got != 242 {
		t.Fatalf("channel health cost = %.0f micros, want 242", got)
	}
}
