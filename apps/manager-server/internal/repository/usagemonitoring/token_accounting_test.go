package usagemonitoring_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

// tokenAccountingTestEvent builds a Gemini "thoughts" event whose 10 reasoning
// tokens are billed at the completion rate by the pricing layer.
func tokenAccountingTestEvent(hash string, timestampMS int64, reasoningTokens int64) usage.Event {
	return usage.Event{
		EventHash:             canonicalMonitoringEventHash(hash),
		TimestampMS:           timestampMS,
		Timestamp:             time.UnixMilli(timestampMS).UTC().Format(time.RFC3339Nano),
		Provider:              "gemini",
		ExecutorType:          "gemini",
		Model:                 "gemini-2.5-pro",
		ResolvedModel:         "gemini-2.5-pro",
		Endpoint:              "POST /v1beta/models/gemini-2.5-pro:generateContent",
		Method:                "POST",
		Path:                  "/v1beta/models/gemini-2.5-pro:generateContent",
		AuthType:              "gemini",
		AuthIndex:             "auth-gemini",
		Source:                "gemini@example.com",
		SourceHash:            "source-gemini",
		APIKeyHash:            "key-gemini",
		AccountSnapshot:       "gemini@example.com",
		AuthLabelSnapshot:     "Gemini",
		AuthFileSnapshot:      "gemini.json",
		AuthProviderSnapshot:  "gemini",
		AuthProjectIDSnapshot: "project-gemini",
		ServiceTier:           "default",
		InputTokens:           100,
		OutputTokens:          30,
		ReasoningTokens:       reasoningTokens,
		CacheReadTokens:       20,
		TotalTokens:           100 + 30 + reasoningTokens,
		CreatedAtMS:           timestampMS,
	}
}

// TestUsageMonitoringStatsPreserveGeminiReasoningTokens proves that the stored
// daily rollups, the event projection and the raw event reader all report the
// same reasoning token total.
func TestUsageMonitoringStatsPreserveGeminiReasoningTokens(t *testing.T) {
	_, db := newMonitoringRepositoryStore(t)
	ctx := context.Background()
	dayStartMS := int64(1_800_057_600_000)
	if err := db.SaveModelPrices(ctx, map[string]store.ModelPrice{
		"gemini-2.5-pro": {Prompt: 1, Completion: 4, CacheRead: 0.1, CacheCreation: 1.25},
	}); err != nil {
		t.Fatalf("save model prices: %v", err)
	}

	// Place events across three distinct sources for the SAME group:
	// - day 1 (partial start boundary, 10:00, inside FromMS=06:00) -> projected tail (+7)
	// - day 2 (full UTC day, 02:00) -> stored daily rollup (+11)
	// - day 3 (partial end boundary, 03:00, before ToMS=18:00) -> projected tail (+13)
	// - day 3 (inserted AFTER catch-up, 09:00) -> unprojected raw tail (+17)
	// Expected merged total: 7 + 11 + 13 + 17 = 48.
	events := []usage.Event{
		tokenAccountingTestEvent("gemini-reasoning-day-1-partial-start", dayStartMS+int64(10*time.Hour/time.Millisecond), 7),
		tokenAccountingTestEvent("gemini-reasoning-day-2-stored-full", dayStartMS+testDayMS+int64(2*time.Hour/time.Millisecond), 11),
		tokenAccountingTestEvent("gemini-reasoning-day-3-partial-end", dayStartMS+2*testDayMS+int64(3*time.Hour/time.Millisecond), 13),
	}
	if _, err := db.InsertEvents(ctx, events); err != nil {
		t.Fatalf("insert events: %v", err)
	}
	catchUpMonitoringRepository(t, ctx, db)

	unprojectedTail := tokenAccountingTestEvent("gemini-reasoning-day-3-raw-tail", dayStartMS+2*testDayMS+int64(9*time.Hour/time.Millisecond), 17)
	if _, err := db.InsertEvents(ctx, []usage.Event{unprojectedTail}); err != nil {
		t.Fatalf("insert unprojected raw tail: %v", err)
	}

	filter := store.AnalyticsFilter{
		FromMS:        dayStartMS + int64(6*time.Hour/time.Millisecond),
		ToMS:          dayStartMS + 2*testDayMS + int64(18*time.Hour/time.Millisecond),
		IncludeFailed: true,
	}

	// Raw usageevent queries.
	rawAccounts, err := db.AccountModelStatsWithFilter(ctx, filter)
	if err != nil {
		t.Fatalf("raw account stats: %v", err)
	}
	rawAPIKeys, err := db.APIKeyModelStatsWithFilter(ctx, filter)
	if err != nil {
		t.Fatalf("raw api key stats: %v", err)
	}
	if len(rawAccounts) != 1 || rawAccounts[0].ReasoningTokens != 48 {
		t.Fatalf("raw account reasoning = %#v, want 48", rawAccounts)
	}
	if len(rawAPIKeys) != 1 || rawAPIKeys[0].ReasoningTokens != 48 {
		t.Fatalf("raw api key reasoning = %#v, want 48", rawAPIKeys)
	}

	// Stored daily rollups + projected tail.
	rolledAccounts, _, available, err := db.UsageMonitoringAccountStats(ctx, filter)
	if err != nil {
		t.Fatalf("rollup account stats: %v", err)
	}
	if !available || !reflect.DeepEqual(rolledAccounts, rawAccounts) {
		t.Fatalf("account stats mismatch available=%v\nrollup=%#v\nraw=%#v", available, rolledAccounts, rawAccounts)
	}
	rolledAPIKeys, _, available, err := db.UsageMonitoringAPIKeyStats(ctx, filter)
	if err != nil {
		t.Fatalf("rollup api key stats: %v", err)
	}
	if !available || !reflect.DeepEqual(rolledAPIKeys, rawAPIKeys) {
		t.Fatalf("api key stats mismatch available=%v\nrollup=%#v\nraw=%#v", available, rolledAPIKeys, rawAPIKeys)
	}

	// Account window read path must agree with the raw window query too.
	windows := []store.AccountWindowUsageQuery{{
		RequestIndex:          0,
		FromMS:                filter.FromMS,
		ToMS:                  filter.ToMS,
		AccountSnapshot:       "gemini@example.com",
		AuthFileSnapshot:      "gemini.json",
		AuthProviderSnapshot:  "gemini",
		AuthProjectIDSnapshot: "project-gemini",
		AuthIndex:             "auth-gemini",
		Source:                "gemini.json",
	}}
	rawWindows, err := db.AccountWindowModelStats(ctx, windows)
	if err != nil {
		t.Fatalf("raw account window stats: %v", err)
	}
	rolledWindows, _, available, err := db.UsageMonitoringAccountWindowStats(ctx, windows)
	if err != nil {
		t.Fatalf("rollup account window stats: %v", err)
	}
	if !available || !reflect.DeepEqual(rolledWindows, rawWindows) {
		t.Fatalf("account window stats mismatch available=%v\nrollup=%#v\nraw=%#v", available, rolledWindows, rawWindows)
	}
	if len(rolledWindows) != 1 || rolledWindows[0].ReasoningTokens != 48 {
		t.Fatalf("window reasoning = %#v, want 48", rolledWindows)
	}
}

// TestUsageMonitoringEventsPageCarriesAuthType proves the projected event page
// selects and scans auth_type just like the raw event page.
func TestUsageMonitoringEventsPageCarriesAuthType(t *testing.T) {
	_, db := newMonitoringRepositoryStore(t)
	ctx := context.Background()
	dayStartMS := int64(1_800_057_600_000)
	event := tokenAccountingTestEvent("gemini-auth-type-page", dayStartMS+int64(time.Hour/time.Millisecond), 10)
	if _, err := db.InsertEvents(ctx, []usage.Event{event}); err != nil {
		t.Fatalf("insert events: %v", err)
	}
	catchUpMonitoringRepository(t, ctx, db)

	filter := store.AnalyticsFilter{
		FromMS:        dayStartMS,
		ToMS:          dayStartMS + testDayMS,
		IncludeFailed: true,
	}
	rawPage, err := db.EventsPageWithFilter(ctx, filter, 0, 0, 10)
	if err != nil {
		t.Fatalf("raw events page: %v", err)
	}
	if len(rawPage.Items) != 1 || rawPage.Items[0].AuthType != "gemini" {
		t.Fatalf("raw events page items = %#v, want auth_type gemini", rawPage.Items)
	}
	projectedPage, _, available, err := db.UsageMonitoringEventsPage(ctx, filter, 0, 0, 10)
	if err != nil {
		t.Fatalf("projected events page: %v", err)
	}
	if !available || len(projectedPage.Items) != 1 || projectedPage.Items[0].AuthType != "gemini" {
		t.Fatalf("projected events page available=%v items=%#v, want auth_type gemini", available, projectedPage.Items)
	}
}
