package monitoring

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	lineage "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

const (
	accountHistoryBenchmarkAccountCount = 200
	accountHistoryBenchmarkModelCount   = 8
	accountHistoryBenchmarkBaseMS       = int64(1_700_000_000_000)
	accountHistoryBenchmarkNowMS        = int64(1_700_100_000_000)
)

func BenchmarkAccountHistoryServiceRead(b *testing.B) {
	ctx := context.Background()
	st, closeStore := openAccountHistoryBenchmarkStore(b)
	defer closeStore()
	saveAccountHistoryBenchmarkPrices(b, ctx, st)
	insertAccountHistoryBenchmarkEvents(b, ctx, st, accountHistoryBenchmarkEvents("read", 0, 20000))
	catchUpAccountHistoryBenchmarkRollups(b, ctx, st, 20000)
	service := New(st)

	for _, targetCount := range []int{20, 100, 200} {
		req := AccountHistoryRequest{
			Accounts: accountHistoryBenchmarkTargets(targetCount),
		}
		b.Run(fmt.Sprintf("targets_%d", targetCount), func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				resp, err := service.AccountHistory(ctx, req)
				if err != nil {
					b.Fatalf("account history: %v", err)
				}
				if len(resp.Items) != targetCount {
					b.Fatalf("items = %d, want %d", len(resp.Items), targetCount)
				}
			}
		})
	}
}

func BenchmarkAccountHistoryServiceCatchUp(b *testing.B) {
	b.ReportAllocs()
	ctx := context.Background()
	st, closeStore := openAccountHistoryBenchmarkStore(b)
	defer closeStore()
	saveAccountHistoryBenchmarkPrices(b, ctx, st)
	insertAccountHistoryBenchmarkEvents(b, ctx, st, accountHistoryBenchmarkEvents("catchup-baseline", 0, 10000))
	catchUpAccountHistoryBenchmarkRollups(b, ctx, st, 10000)
	service := New(st)
	req := AccountHistoryRequest{
		Accounts: accountHistoryBenchmarkTargets(100),
		CatchUp:  true,
	}

	const batchSize = 500
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		start := 10000 + i*batchSize
		insertAccountHistoryBenchmarkEvents(b, ctx, st, accountHistoryBenchmarkEvents("catchup-incremental", start, batchSize))
		b.StartTimer()

		resp, err := service.AccountHistory(ctx, req)

		b.StopTimer()
		if err != nil {
			b.Fatalf("account history catch-up: %v", err)
		}
		if resp.Checkpoint.Processed != batchSize {
			b.Fatalf("processed = %d, want %d", resp.Checkpoint.Processed, batchSize)
		}
	}
}

func BenchmarkAccountHistoryServiceWithHistoryLink(b *testing.B) {
	ctx := context.Background()
	st, closeStore := openAccountHistoryBenchmarkStore(b)
	defer closeStore()
	saveAccountHistoryBenchmarkPrices(b, ctx, st)

	const (
		oldEventsCount = 25000
		newEventsCount = 2000
		fileName       = "antigravity-history-bench@example.com.json"
		oldAuthIndex   = "3c012db33202d39f"
		newAuthIndex   = "00feaeac2573cb67"
	)
	events := make([]usage.Event, 0, oldEventsCount+newEventsCount)
	var oldTokens int64
	oldFirstMS := accountHistoryBenchmarkBaseMS
	oldLastMS := oldFirstMS + int64(oldEventsCount-1)*1000
	for i := range oldEventsCount {
		ts := oldFirstMS + int64(i)*1000
		modelIndex := i % accountHistoryBenchmarkModelCount
		totalTokens := int64(155)
		oldTokens += totalTokens
		events = append(events, usage.Event{
			EventHash:            testCanonicalHash(fmt.Sprintf("hist-old-%08d", i)),
			TimestampMS:          ts,
			Timestamp:            time.UnixMilli(ts).UTC().Format(time.RFC3339Nano),
			Provider:             "antigravity",
			Model:                fmt.Sprintf("alias-%02d", modelIndex),
			ResolvedModel:        fmt.Sprintf("resolved-%02d", modelIndex),
			Endpoint:             "POST /v1/chat/completions",
			Method:               "POST",
			Path:                 "/v1/chat/completions",
			AuthIndex:            oldAuthIndex,
			Source:               fileName,
			SourceHash:           "source-hist-old",
			AccountSnapshot:      "history-bench@example.com",
			AuthType:             "oauth",
			AuthFileSnapshot:     fileName,
			AuthProviderSnapshot: "antigravity",
			InputTokens:          100,
			OutputTokens:         50,
			CachedTokens:         5,
			TotalTokens:          totalTokens,
			CreatedAtMS:          ts,
		})
	}
	cutMS := oldLastMS + 30_000
	newFirstMS := cutMS + 30_000
	newLastMS := newFirstMS + int64(newEventsCount-1)*1000
	for i := range newEventsCount {
		ts := newFirstMS + int64(i)*1000
		modelIndex := i % accountHistoryBenchmarkModelCount
		events = append(events, usage.Event{
			EventHash:            testCanonicalHash(fmt.Sprintf("hist-new-%08d", i)),
			TimestampMS:          ts,
			Timestamp:            time.UnixMilli(ts).UTC().Format(time.RFC3339Nano),
			Provider:             "antigravity",
			Model:                fmt.Sprintf("alias-%02d", modelIndex),
			ResolvedModel:        fmt.Sprintf("resolved-%02d", modelIndex),
			Endpoint:             "POST /v1/chat/completions",
			Method:               "POST",
			Path:                 "/v1/chat/completions",
			AuthIndex:            newAuthIndex,
			AuthType:             "oauth",
			Source:               fileName,
			SourceHash:           "source-hist-new",
			AccountSnapshot:      "history-bench@example.com",
			AuthFileSnapshot:     fileName,
			AuthProviderSnapshot: "antigravity",
			InputTokens:          100,
			OutputTokens:         50,
			CachedTokens:         5,
			TotalTokens:          155,
			CreatedAtMS:          ts,
		})
	}
	if _, err := st.SQLDB().ExecContext(ctx,
		`insert into upgrade_operations(id,stage,domains_done,source_kind,source_version,source_fingerprint_before,source_fingerprint_after,backup_manifest_sha256,created_at_ms,updated_at_ms) values(1,'complete','["source_copy"]','upgraded-legacy','v1.14.14','before','after','manifest',?,?)`,
		cutMS, cutMS+50); err != nil {
		b.Fatalf("insert upgrade op: %v", err)
	}
	if _, err := st.SQLDB().ExecContext(ctx,
		`update upgrade_operations set domains_done='["source_copy","cpa_config"]',verification=? where id=1`,
		fmt.Sprintf(`{"targetMode":"managed","sourceFingerprint":"after","domains":["source_copy","cpa_config"],"observedAtMs":%d}`, cutMS+20)); err != nil {
		b.Fatalf("update upgrade op: %v", err)
	}
	if _, err := st.SQLDB().ExecContext(ctx,
		`insert into gateway_credential_identities(id,revision,lifecycle,created_at_ms,updated_at_ms) values('cred-bench',1,'active',?,?)`,
		cutMS, cutMS); err != nil {
		b.Fatalf("insert gateway identity: %v", err)
	}
	if _, err := st.SQLDB().ExecContext(ctx,
		`insert into gateway_credential_source_bindings(credential_id,runtime_identity,source_auth_id,auth_index,provider,physical_name,account_snapshot,first_seen_at_ms,last_seen_at_ms) values('cred-bench','managed',?,?,'antigravity',?,?,?,?)`,
		fileName, newAuthIndex, fileName, "history-bench@example.com", cutMS+1, newLastMS); err != nil {
		b.Fatalf("insert gateway source binding: %v", err)
	}
	insertAccountHistoryBenchmarkEvents(b, ctx, st, events)
	catchUpAccountHistoryBenchmarkRollups(b, ctx, st, len(events))
	for {
		projRes, err := st.CatchUpUsageMonitoringProjection(ctx, 10000, time.Now().UnixMilli())
		if err != nil {
			b.Fatalf("catch up monitoring projection: %v", err)
		}
		if !projRes.Pending {
			break
		}
	}
	if _, err := st.SQLDB().ExecContext(ctx, `create index if not exists idx_usage_events_latest_request_auth_file on usage_events(auth_file_snapshot collate nocase, auth_index collate nocase, timestamp_ms desc, id desc)`); err != nil {
		b.Fatalf("create latest auth_file index: %v", err)
	}
	if _, err := st.SQLDB().ExecContext(ctx, `create index if not exists idx_usage_events_latest_request_source on usage_events(source collate nocase, auth_index collate nocase, timestamp_ms desc, id desc)`); err != nil {
		b.Fatalf("create latest source index: %v", err)
	}
	lineageSvc := lineage.New(st.CredentialLineage, time.Now)
	for range 16 {
		more, err := lineageSvc.HistoryStep(ctx)
		if err != nil {
			b.Fatalf("history step: %v", err)
		}
		if !more {
			break
		}
	}
	_ = oldTokens

	service := New(st)
	req := AccountHistoryRequest{
		Accounts: []AccountHistoryTarget{{
			RowKey:               fileName,
			AuthFileSnapshot:     fileName,
			AuthProviderSnapshot: "antigravity",
			AuthIndex:            newAuthIndex,
			AccountSnapshot:      "history-bench@example.com",
		}},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		resp, err := service.AccountHistory(ctx, req)
		if err != nil {
			b.Fatalf("account history: %v", err)
		}
		if len(resp.Items) != 1 || resp.Items[0].TotalRequests != oldEventsCount+newEventsCount {
			b.Fatalf("unexpected items: %+v", resp.Items)
		}
	}
}

func openAccountHistoryBenchmarkStore(b *testing.B) (*store.Store, func()) {
	b.Helper()
	st, err := store.Open(filepath.Join(b.TempDir(), "usage.sqlite"))
	if err != nil {
		b.Fatalf("open store: %v", err)
	}
	return st, func() {
		_ = st.Close()
	}
}

func saveAccountHistoryBenchmarkPrices(b *testing.B, ctx context.Context, st *store.Store) {
	b.Helper()
	prices := make(map[string]store.ModelPrice, accountHistoryBenchmarkModelCount)
	for index := 0; index < accountHistoryBenchmarkModelCount; index++ {
		prices[fmt.Sprintf("resolved-%02d", index)] = store.ModelPrice{
			Prompt:        1,
			Completion:    2,
			Cache:         0.5,
			CacheRead:     0.25,
			CacheCreation: 1.5,
			ContextTiers: []store.ModelPriceContextTier{
				{ThresholdTokens: 128, Prompt: 2, PromptConfigured: true},
				{ThresholdTokens: 176, Prompt: 3, Completion: 4, PromptConfigured: true, CompletionConfigured: true},
			},
		}
	}
	if err := st.SaveModelPrices(ctx, prices); err != nil {
		b.Fatalf("save prices: %v", err)
	}
}

func catchUpAccountHistoryBenchmarkRollups(b *testing.B, ctx context.Context, st *store.Store, wantProcessed int) {
	b.Helper()
	result, err := st.CatchUpAccountHistoryRollups(ctx, wantProcessed, accountHistoryBenchmarkNowMS)
	if err != nil {
		b.Fatalf("account-history catch-up: %v", err)
	}
	if result.Processed != wantProcessed {
		b.Fatalf("account-history processed = %d, want %d", result.Processed, wantProcessed)
	}
	pricingResult, err := st.CatchUpUsagePricing(ctx, wantProcessed, accountHistoryBenchmarkNowMS)
	if err != nil {
		b.Fatalf("pricing catch-up: %v", err)
	}
	if pricingResult.Processed != wantProcessed {
		b.Fatalf("pricing processed = %d, want %d", pricingResult.Processed, wantProcessed)
	}
}

func insertAccountHistoryBenchmarkEvents(b *testing.B, ctx context.Context, st *store.Store, events []usage.Event) {
	b.Helper()
	if _, err := st.InsertEvents(ctx, events); err != nil {
		b.Fatalf("insert events: %v", err)
	}
}

func accountHistoryBenchmarkEvents(prefix string, start int, count int) []usage.Event {
	result := make([]usage.Event, 0, count)
	for offset := 0; offset < count; offset++ {
		seq := start + offset
		accountIndex := seq % accountHistoryBenchmarkAccountCount
		cycle := seq / accountHistoryBenchmarkAccountCount
		modelIndex := (accountIndex + cycle) % accountHistoryBenchmarkModelCount
		timestampMS := accountHistoryBenchmarkBaseMS + int64(seq)
		event := usage.Event{
			EventHash:            fmt.Sprintf("%s-%08d", prefix, seq),
			TimestampMS:          timestampMS,
			Timestamp:            time.UnixMilli(timestampMS).UTC().Format(time.RFC3339Nano),
			Provider:             "openai",
			Model:                fmt.Sprintf("alias-%02d", modelIndex),
			ResolvedModel:        fmt.Sprintf("resolved-%02d", modelIndex),
			Endpoint:             "POST /v1/chat/completions",
			Method:               "POST",
			Path:                 "/v1/chat/completions",
			AuthIndex:            fmt.Sprintf("auth-%04d", accountIndex),
			Source:               fmt.Sprintf("account-%04d@example.com", accountIndex),
			SourceHash:           fmt.Sprintf("source-%04d", accountIndex),
			AccountSnapshot:      fmt.Sprintf("account-%04d@example.com", accountIndex),
			AuthLabelSnapshot:    fmt.Sprintf("Account %04d", accountIndex),
			AuthProviderSnapshot: "openai",
			InputTokens:          int64(100 + seq%97),
			OutputTokens:         int64(40 + seq%53),
			ReasoningTokens:      int64(seq % 11),
			CachedTokens:         int64(seq % 7),
			CacheReadTokens:      int64(seq % 5),
			CacheCreationTokens:  int64(seq % 3),
			TotalTokens:          int64(140 + seq%151),
			Failed:               seq%17 == 0,
			CreatedAtMS:          timestampMS,
		}
		if seq%5 == 0 {
			event.ServiceTier = "priority"
		}
		result = append(result, event)
	}
	return result
}

func accountHistoryBenchmarkTargets(count int) []AccountHistoryTarget {
	targets := make([]AccountHistoryTarget, 0, count)
	for index := 0; index < count; index++ {
		targets = append(targets, AccountHistoryTarget{
			RowKey:               fmt.Sprintf("row-%04d", index),
			AuthIndex:            fmt.Sprintf("auth-%04d", index),
			AuthProviderSnapshot: "openai",
			AccountSnapshot:      fmt.Sprintf("account-%04d@example.com", index),
		})
	}
	return targets
}
