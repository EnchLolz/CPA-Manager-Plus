package quotasnapshot

import (
	"context"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

func claudeTestUsageEvent(ts int64, id string, five, seven *usage.ClaudeHeaderQuotaWindow) usage.Event {
	return usage.Event{TimestampMS: ts, RequestID: id, Provider: "claude", AuthProviderSnapshot: "claude", AuthType: "oauth",
		AuthFileSnapshot: "claude.json", AuthIndex: "claude-1", AccountSnapshot: "test@example.test",
		ResponseMetadata: &usage.ResponseHeaderMetadata{ClaudeQuota: &usage.ClaudeHeaderQuotaMetadata{FiveHour: five, SevenDay: seven}}}
}

func TestClaudeHeadersRequireNativeCredentialEvidence(t *testing.T) {
	const now = int64(1794538800000)
	zero := 0.0
	base := func() usage.Event {
		return claudeTestUsageEvent(now, "req-1", &usage.ClaudeHeaderQuotaWindow{UsedPercent: &zero, ResetAtMS: now + 18001000},
			&usage.ClaudeHeaderQuotaWindow{ResetAtMS: now - 1000})
	}
	entry, ok := quotaSnapshotEntryFromUsageEvent(base())
	if !ok || entry.Observation.InventoryMode != "partial" || entry.Observation.InventoryScopeKey != "claude:quota-windows" || len(entry.Windows) != 2 {
		t.Fatalf("missing partial shared windows: %#v", entry)
	}
	five, seven := entry.Windows[0], entry.Windows[1]
	if five.ProviderWindowID != "five-hour" || five.WindowKind != "five_hour" || five.ModelScopeKind != "all" || five.WindowMode != "fixed" || five.BoundaryAccuracy != "derived" || *five.CycleStartMS != now+1000 || *five.UsedPercent != 0 || *five.RemainingPercent != 100 || *five.DurationSeconds != 18000 {
		t.Fatalf("5h: %+v", five)
	}
	if seven.ProviderWindowID != "seven-day" || seven.WindowKind != "weekly" || seven.WindowMode != "fixed" || *seven.DurationSeconds != 604800 || seven.UsedPercent != nil || seven.RemainingPercent != nil {
		t.Fatalf("7d boundary-only: %+v", seven)
	}
	for _, mutate := range []func(*usage.Event){
		func(e *usage.Event) { e.AuthType = "api_key" },
		func(e *usage.Event) { e.AuthType = "api-key" },
		func(e *usage.Event) { e.AuthType = "" },
		func(e *usage.Event) { e.RawJSON = `{"auth_type":"api_key"}` },
		func(e *usage.Event) { e.RawJSON = `{"auth":{"attributes":{"base_url":"https://other.example"}}}` },
		func(e *usage.Event) { e.AuthProviderSnapshot = "openai" },
		func(e *usage.Event) { e.ClaudeCredentialMismatch = true },
		func(e *usage.Event) { e.AuthIndex, e.AuthFileSnapshot, e.Source = "", "", e.AccountSnapshot },
	} {
		event := base()
		mutate(&event)
		if _, ok := quotaSnapshotEntryFromUsageEvent(event); ok {
			t.Errorf("accepted ambiguous/non-OAuth attribution: %+v", event)
		}
	}
	event := base()
	event.AuthType, event.RawJSON = "", `{"auth_type":"oauth","base_url":"https://api.anthropic.com","api_key":"downstream-key"}`
	if _, ok := quotaSnapshotEntryFromUsageEvent(event); !ok {
		t.Fatal("explicit OAuth in raw usage should be supported")
	}
	event = base()
	event.Failed, event.FailStatusCode = true, 499
	event.ResponseMetadata.ClaudeQuota.FiveHour.ResetAtMS = now + 18121000
	event.ResponseMetadata.ClaudeQuota.SevenDay = &usage.ClaudeHeaderQuotaWindow{Status: "rejected"}
	entry, ok = quotaSnapshotEntryFromUsageEvent(event)
	if !ok || len(entry.Windows) != 1 || entry.Windows[0].WindowMode != "unknown" || entry.Windows[0].CycleEndMS != nil || *entry.Windows[0].UsedPercent != 0 {
		t.Fatalf("progress-only / status-only: %+v", entry)
	}
}

func TestClaudeHeaderAndAPIInventoryShareLifecycleAndFieldSources(t *testing.T) {
	const now = int64(1794538800000)
	const fiveEnd = now + 3600000
	const sevenEnd = now + 86400000
	ctx := context.Background()
	for _, order := range []string{"api-first", "header-first"} {
		t.Run(order, func(t *testing.T) {
			svc := newQuotaSnapshotTestService(t, now+10000)
			pct := func(v float64) *float64 { return &v }
			makeHeader := func(ts int64, id string, five, seven *float64, reset int64) usage.Event {
				return claudeTestUsageEvent(ts, id, &usage.ClaudeHeaderQuotaWindow{UsedPercent: five, ResetAtMS: reset}, &usage.ClaudeHeaderQuotaWindow{UsedPercent: seven, ResetAtMS: sevenEnd})
			}
			header := makeHeader(now, "header-tie", pct(28), pct(32), fiveEnd)
			entry, _ := quotaSnapshotEntryFromUsageEvent(header)
			account := entry.Account
			writeAPI := func() {
				t.Helper()
				window := func(id, kind, scope, key string, end, duration int64, used float64) WindowInput {
					return WindowInput{ProviderWindowID: id, WindowKind: kind, ModelScopeKind: scope, ModelScopeKey: key, Source: "api_query", ObservedAtMS: now,
						WindowMode: "fixed", BoundaryAccuracy: "derived", CycleStartMS: int64Pointer(end - duration*1000), CycleEndMS: int64Pointer(end), DurationSeconds: int64Pointer(duration), UsedPercent: pct(used)}
				}
				_, err := svc.Write(ctx, WriteRequest{Entries: []WriteEntry{{Provider: "claude", Account: account,
					Observation: &ObservationInput{Source: "api_query", SourceObservationID: "api", ObservedAtMS: now, InventoryScopeKey: "claude:quota-windows", InventoryMode: "complete"},
					Windows: []WindowInput{
						window("five-hour", "five_hour", "all", "", fiveEnd+350, 18000, 20),
						window("seven-day", "weekly", "all", "", sevenEnd+350, 604800, 30),
						window("weekly-scoped-opus", "weekly", "family", "opus", sevenEnd, 604800, 50),
						{ProviderWindowID: "extra-usage", WindowKind: "summary", WindowMode: "non_window", ModelScopeKind: "all", Source: "api_query", ObservedAtMS: now, UsedPercent: pct(10), BoundaryAccuracy: "unknown"},
					},
				}}})
				if err != nil {
					t.Fatal(err)
				}
			}
			writeHeader := func(event usage.Event) {
				t.Helper()
				if err := svc.WriteUsageEvents(ctx, []usage.Event{event}); err != nil {
					t.Fatal(err)
				}
			}
			query := func() map[string]Window {
				t.Helper()
				res, err := svc.Query(ctx, QueryRequest{Accounts: []QueryAccount{{RowKey: "claude", Provider: "claude", Account: account}}})
				if err != nil || len(res.Items) != 1 || len(res.Items[0].Windows) != 4 {
					t.Fatalf("query: %+v / %v", res, err)
				}
				out := map[string]Window{}
				for _, w := range res.Items[0].Windows {
					out[w.ProviderWindowID] = w
				}
				return out
			}
			if order == "api-first" {
				writeAPI()
				writeHeader(header)
			} else {
				writeHeader(header)
				writeAPI()
			}
			writeHeader(makeHeader(now-1000, "older", pct(90), pct(90), fiveEnd))
			before := query()["five-hour"]
			if before.CurrentCycle == nil || before.CycleEndMS == nil || *before.CycleEndMS != fiveEnd+350 || *before.UsedPercent != 20 || before.FieldSources["quota"].Source != "api_query" || before.FieldSources["boundary"].Source != "api_query" {
				t.Fatalf("API should win older observations and ties: %+v", before)
			}
			writeHeader(makeHeader(now+1000, "newer", pct(28), pct(32), fiveEnd))
			writeHeader(makeHeader(now+2000, "progress-only", pct(29), nil, now+604800000))
			windows := query()
			five, seven := windows["five-hour"], windows["seven-day"]
			if five.CurrentCycle == nil || five.CurrentCycle.ID != before.CurrentCycle.ID || five.PreviousCycle != nil || *five.CycleEndMS != fiveEnd+350 || *five.UsedPercent != 29 ||
				five.FieldSources["quota"] != (FieldSource{"response_header", now + 2000}) || five.FieldSources["boundary"] != (FieldSource{"api_query", now}) {
				t.Fatalf("progress and boundary should keep separate freshness: %+v", five)
			}
			if seven.UsedPercent == nil || *seven.UsedPercent != 32 || seven.FieldSources["quota"].ObservedAtMS != now+1000 || seven.FieldSources["boundary"].Source != "api_query" || windows["weekly-scoped-opus"].Availability != "active" || windows["extra-usage"].Availability != "active" {
				t.Fatalf("boundary-only header or partial inventory corrupted other fields/windows: %+v", windows)
			}
		})
	}
}

func TestClaudeDelayedAPIBoundaryAfterProgressOnlyHeaderUpdatesActiveCycle(t *testing.T) {
	const now = int64(1794538800000)
	const fiveEnd = now + 3600000
	ctx := context.Background()
	svc := newQuotaSnapshotTestService(t, now+10000)
	pct := func(v float64) *float64 { return &v }

	initial := claudeTestUsageEvent(now, "initial-header", &usage.ClaudeHeaderQuotaWindow{UsedPercent: pct(10), ResetAtMS: fiveEnd}, nil)
	entry, ok := quotaSnapshotEntryFromUsageEvent(initial)
	if !ok {
		t.Fatal("expected initial header entry")
	}
	if err := svc.WriteUsageEvents(ctx, []usage.Event{initial}); err != nil {
		t.Fatal(err)
	}
	progressOnly := claudeTestUsageEvent(now+3000, "newer-progress-only", &usage.ClaudeHeaderQuotaWindow{UsedPercent: pct(25)}, nil)
	if err := svc.WriteUsageEvents(ctx, []usage.Event{progressOnly}); err != nil {
		t.Fatal(err)
	}
	// Delayed API query observed between initial header and newer progress-only header,
	// with sub-second boundary offset (+350ms, matching PHX api_query vs integer header seconds).
	_, err := svc.Write(ctx, WriteRequest{Entries: []WriteEntry{{
		Provider: "claude",
		Account:  entry.Account,
		Observation: &ObservationInput{
			Source:              "api_query",
			SourceObservationID: "delayed-api",
			ObservedAtMS:        now + 1500,
			InventoryScopeKey:   "claude:quota-windows",
			InventoryMode:       "complete",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "five-hour",
			WindowKind:       "five_hour",
			ModelScopeKind:   "all",
			Source:           "api_query",
			ObservedAtMS:     now + 1500,
			WindowMode:       "fixed",
			BoundaryAccuracy: "derived",
			CycleStartMS:     int64Pointer(fiveEnd + 350 - 18000*1000),
			CycleEndMS:       int64Pointer(fiveEnd + 350),
			DurationSeconds:  int64Pointer(18000),
			UsedPercent:      pct(18),
		}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	res, err := svc.Query(ctx, QueryRequest{Accounts: []QueryAccount{{RowKey: "claude", Provider: "claude", Account: entry.Account}}})
	if err != nil || len(res.Items) != 1 || len(res.Items[0].Windows) != 1 {
		t.Fatalf("unexpected query result: %+v / %v", res, err)
	}
	five := res.Items[0].Windows[0]
	if five.UsedPercent == nil || *five.UsedPercent != 25 || five.FieldSources["quota"] != (FieldSource{Source: "response_header", ObservedAtMS: now + 3000}) {
		t.Fatalf("expected newest progress-only utilization to remain: %+v", five)
	}
	if five.FieldSources["boundary"] != (FieldSource{Source: "api_query", ObservedAtMS: now + 1500}) ||
		five.CycleEndMS == nil || *five.CycleEndMS != fiveEnd+350 ||
		five.CurrentCycle == nil || five.CurrentCycle.ScheduledEndMS == nil || *five.CurrentCycle.ScheduledEndMS != fiveEnd+350 {
		t.Fatalf("expected delayed api_query boundary source and corrected timestamp (+350ms): %+v", five)
	}
}
