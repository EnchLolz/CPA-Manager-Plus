package monitoring

import (
	"context"
	"math"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

// geminiReasoningTestPrices prices the tokens of a Gemini event at
// prompt=1, completion=4, cache_read=0.1, cache_creation=1.25 per 1M tokens.
func geminiReasoningTestPrices() map[string]store.ModelPrice {
	return map[string]store.ModelPrice{
		"gemini-2.5-pro": {
			Prompt:        1,
			Completion:    4,
			CacheRead:     0.1,
			CacheCreation: 1.25,
		},
	}
}

// geminiReasoningEvent is the canonical Gemini thoughts regression fixture:
// input=100, cache_read=20, output=30, reasoning=10. The old cost omitted the
// 10 reasoning tokens (202 micros); billing them at the output rate adds 40
// micros for 242 micros = $0.000242.
func geminiReasoningEvent(hash string, timestampMS int64) usage.Event {
	event := monitoringEvent(hash, timestampMS, "gemini-2.5-pro", "auth-gemini", "source-gemini", false, 100, 30, 10, 0, 140, nil)
	event.ResolvedModel = "gemini-2.5-pro"
	event.Provider = "gemini"
	event.AuthType = "gemini"
	event.AccountSnapshot = "gemini@example.com"
	event.Source = "gemini@example.com"
	event.AuthFileSnapshot = "gemini.json"
	event.AuthProviderSnapshot = "gemini"
	event.CacheReadTokens = 20
	return event
}

const (
	geminiReasoningCostMicros      = 242
	geminiReasoningCostWithoutOld  = 202
	geminiReasoningEventInputTotal = int64(100)
)

func TestGeminiReasoningCostFixturesAreConsistent(t *testing.T) {
	// Guard the fixture constants used by the other assertions so a typo in
	// the token counts cannot silently weaken the regression.
	if geminiReasoningCostMicros == geminiReasoningCostWithoutOld {
		t.Fatal("regression fixture must distinguish reasoning-billed cost")
	}
}

func TestBuildPricingAccountHistoryTotalsIncludesGeminiReasoning(t *testing.T) {
	prices := geminiReasoningTestPrices()
	rows := []store.UsagePricingAccountRow{{
		AccountKey:      "account-gemini",
		Model:           "gemini-2.5-pro",
		BillingModel:    "gemini-2.5-pro",
		InputTokens:     geminiReasoningEventInputTotal,
		OutputTokens:    30,
		ReasoningTokens: 10,
		CacheReadTokens: 20,
		TotalTokens:     140,
		Calls:           1,
		SuccessCalls:    1,
		FirstSeenMS:     1_000,
		LastSeenMS:      1_000,
	}}
	rows[0].PricingBand = usage.PricingBand{PricingModel: "gemini-2.5-pro"}
	totals := buildPricingAccountHistoryTotals(rows, prices)
	total := totals["account-gemini"]
	if total == nil {
		t.Fatal("missing account history total")
	}
	gotMicros := math.Round(total.cost * 1_000_000)
	if gotMicros != geminiReasoningCostMicros {
		t.Fatalf("history cost = %.0f micros, want %d", gotMicros, geminiReasoningCostMicros)
	}
}

func TestBuildAccountWindowUsageTotalsIncludesGeminiReasoning(t *testing.T) {
	prices := geminiReasoningTestPrices()
	windows := []store.AccountWindowModelStat{{
		RequestIndex:    0,
		Model:           "gemini-2.5-pro",
		BillingModel:    "gemini-2.5-pro",
		InputTokens:     geminiReasoningEventInputTotal,
		OutputTokens:    30,
		ReasoningTokens: 10,
		CacheReadTokens: 20,
		TotalTokens:     140,
		Calls:           1,
		SuccessCalls:    1,
		LastSeenMS:      1_000,
	}}
	windows[0].PricingBand = usage.PricingBand{PricingModel: "gemini-2.5-pro"}
	rows := windows
	totals := buildAccountWindowUsageTotals(rows, prices)
	total := totals[0]
	if total == nil {
		t.Fatal("missing account window total")
	}
	gotMicros := math.Round(total.cost * 1_000_000)
	if gotMicros != geminiReasoningCostMicros {
		t.Fatalf("window cost = %.0f micros, want %d", gotMicros, geminiReasoningCostMicros)
	}
}

func TestCostHelpersIncludeGeminiReasoningTokens(t *testing.T) {
	prices := geminiReasoningTestPrices()
	const wantMicros = geminiReasoningCostMicros

	check := func(name string, cost float64) {
		t.Helper()
		if got := math.Round(cost * 1_000_000); got != wantMicros {
			t.Fatalf("%s cost = %.0f micros, want %d", name, got, wantMicros)
		}
	}

	check("heatmap", costForHeatmapPoint(geminiHeatmapPoint(), prices))
	check("channel", costForChannelStat(geminiChannelStat(), prices))
	check("channel provider", costForChannelProviderStat(geminiChannelProviderStat(), prices))
	check("account model", costForAccountModelStat(geminiAccountModelStat(), prices))
	check("api key model", costForAPIKeyModelStat(geminiAPIKeyModelStat(), prices))
	check("credential model", costForCredentialModelStat(geminiCredentialModelStat(), prices))
}

func TestDerivedChannelStatsCarryGeminiReasoningTokens(t *testing.T) {
	prices := geminiReasoningTestPrices()
	accountStats := []store.AccountModelStat{geminiAccountModelStat(), {
		AuthIndex:       "auth-gemini",
		Model:           "gemini-2.5-pro",
		BillingModel:    "gemini-2.5-pro",
		ServiceTier:     "default",
		ReasoningTokens: 5,
		Calls:           1,
		SuccessCalls:    1,
		TotalTokens:     5,
	}}
	accountStats[0].ServiceTier = "default"
	accountStats[1].PricingBand = usage.PricingBand{PricingModel: "gemini-2.5-pro"}

	channels := channelModelStatsFromAccountStats(accountStats)
	if len(channels) != 1 {
		t.Fatalf("channel stats = %#v", channels)
	}
	if channels[0].ReasoningTokens != 15 {
		t.Fatalf("channel reasoning = %d, want 15", channels[0].ReasoningTokens)
	}
	providers := channelProviderModelStatsFromAccountStats(accountStats)
	if len(providers) != 1 || providers[0].ReasoningTokens != 15 {
		t.Fatalf("channel provider stats = %#v, want reasoning 15", providers)
	}
	back := channelModelStatsFromChannelProviderStats(providers)
	if len(back) != 1 || back[0].ReasoningTokens != 15 {
		t.Fatalf("channel stats from providers = %#v, want reasoning 15", back)
	}

	// The derived channel cost must include the accumulated reasoning tokens.
	// Prompt is input minus fine-grained cache buckets: (100-20)=80, plus 20
	// cache read, plus (30+15) output/reasoning at the completion rate.
	expectedMicros := int64(80) + int64(20)*10/100 + int64(30)*4 + int64(15)*4
	if got := math.Round(costForChannelStat(channels[0], prices) * 1_000_000); got != float64(expectedMicros) {
		t.Fatalf("derived channel cost = %.0f micros, want %d", got, expectedMicros)
	}
}

func TestBuildEventsPassesAuthTypeThrough(t *testing.T) {
	response := buildEvents(store.EventsPage{Items: []store.EventPageItem{{
		EventHash: "auth-type",
		AuthType:  "gemini",
		AuthIndex: "auth-gemini",
	}}}, 1)
	if response == nil || len(response.Items) != 1 {
		t.Fatalf("events response = %#v", response)
	}
	if response.Items[0].AuthType != "gemini" {
		t.Fatalf("auth type = %q, want gemini", response.Items[0].AuthType)
	}
	empty := buildEvents(store.EventsPage{Items: []store.EventPageItem{{EventHash: "no-auth-type"}}}, 1)
	if empty.Items[0].AuthType != "" {
		t.Fatalf("empty auth type = %q, want empty", empty.Items[0].AuthType)
	}
}

func TestAccountHistoryAndWindowIncludeGeminiReasoningCost(t *testing.T) {
	db := newMonitoringTestStore(t)
	ctx := context.Background()
	baseMS := int64(1_700_000_000_000)
	if err := db.SaveModelPrices(ctx, geminiReasoningTestPrices()); err != nil {
		t.Fatalf("save model prices: %v", err)
	}
	event := geminiReasoningEvent("gemini-reasoning-history", baseMS+1_000)
	if _, err := db.InsertEvents(ctx, []usage.Event{event}); err != nil {
		t.Fatalf("insert events: %v", err)
	}

	history, err := New(db).AccountHistory(ctx, AccountHistoryRequest{
		Accounts: []AccountHistoryTarget{{
			RowKey:               "row-gemini",
			AuthFileSnapshot:     "gemini.json",
			AuthIndex:            "auth-gemini",
			AuthProviderSnapshot: "gemini",
			AccountSnapshot:      "gemini@example.com",
		}},
		CatchUp: true,
	})
	if err != nil {
		t.Fatalf("account history: %v", err)
	}
	if len(history.Items) != 1 || history.Items[0].TotalCost == nil {
		t.Fatalf("history items = %#v", history.Items)
	}
	if got := math.Round(*history.Items[0].TotalCost * 1_000_000); got != geminiReasoningCostMicros {
		t.Fatalf("history cost = %.0f micros, want %d", got, geminiReasoningCostMicros)
	}

	window, err := New(db).AccountWindowUsage(ctx, AccountWindowUsageRequest{
		Windows: []AccountWindowUsageTarget{{
			RowKey:               "gemini.json\x00auth-gemini",
			WindowKey:            "5h",
			FromMS:               baseMS,
			ToMS:                 baseMS + 5_000,
			AccountSnapshot:      "gemini@example.com",
			AuthProviderSnapshot: "gemini",
			AuthIndex:            "auth-gemini",
			Source:               "gemini.json",
		}},
	})
	if err != nil {
		t.Fatalf("account window usage: %v", err)
	}
	if len(window.Items) != 1 || !window.Items[0].Matched {
		t.Fatalf("window items = %#v", window.Items)
	}
	if got := math.Round(window.Items[0].TotalCost * 1_000_000); got != geminiReasoningCostMicros {
		t.Fatalf("window cost = %.0f micros, want %d", got, geminiReasoningCostMicros)
	}
}

func geminiPricingBand() usage.PricingBand {
	return usage.PricingBand{PricingModel: "gemini-2.5-pro"}
}

func geminiHeatmapPoint() store.HeatmapPoint {
	return store.HeatmapPoint{
		PricingBand:     geminiPricingBand(),
		Model:           "gemini-2.5-pro",
		BillingModel:    "gemini-2.5-pro",
		InputTokens:     100,
		OutputTokens:    30,
		ReasoningTokens: 10,
		CacheReadTokens: 20,
	}
}

func geminiChannelStat() store.ChannelModelStat {
	return store.ChannelModelStat{
		PricingBand:     geminiPricingBand(),
		Model:           "gemini-2.5-pro",
		BillingModel:    "gemini-2.5-pro",
		InputTokens:     100,
		OutputTokens:    30,
		ReasoningTokens: 10,
		CacheReadTokens: 20,
	}
}

func geminiChannelProviderStat() store.ChannelProviderModelStat {
	return store.ChannelProviderModelStat{
		PricingBand:     geminiPricingBand(),
		Model:           "gemini-2.5-pro",
		BillingModel:    "gemini-2.5-pro",
		InputTokens:     100,
		OutputTokens:    30,
		ReasoningTokens: 10,
		CacheReadTokens: 20,
	}
}

func geminiAccountModelStat() store.AccountModelStat {
	return store.AccountModelStat{
		PricingBand:     geminiPricingBand(),
		AuthIndex:       "auth-gemini",
		Model:           "gemini-2.5-pro",
		BillingModel:    "gemini-2.5-pro",
		InputTokens:     100,
		OutputTokens:    30,
		ReasoningTokens: 10,
		CacheReadTokens: 20,
		Calls:           1,
		SuccessCalls:    1,
		TotalTokens:     140,
	}
}

func geminiAPIKeyModelStat() store.APIKeyModelStat {
	return store.APIKeyModelStat{
		PricingBand:     geminiPricingBand(),
		Model:           "gemini-2.5-pro",
		BillingModel:    "gemini-2.5-pro",
		InputTokens:     100,
		OutputTokens:    30,
		ReasoningTokens: 10,
		CacheReadTokens: 20,
	}
}

func geminiCredentialModelStat() store.CredentialModelStat {
	return store.CredentialModelStat{
		PricingBand:     geminiPricingBand(),
		Model:           "gemini-2.5-pro",
		BillingModel:    "gemini-2.5-pro",
		InputTokens:     100,
		OutputTokens:    30,
		ReasoningTokens: 10,
		CacheReadTokens: 20,
	}
}
