package worker

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	collectorpkg "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/collector"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	quotacooldownrepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/quotacooldown"
	accountactionsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/accountaction"
	collectorservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/collector"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpaauthfiles"
	managerconfigsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/managerconfig"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

func TestQuotaAutoDisableCandidateRequiresStrictCodexUsageLimit(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	base := usage.Event{
		EventHash:        "evt-1",
		Failed:           true,
		FailStatusCode:   http.StatusTooManyRequests,
		FailBody:         `{"error":{"type":"usage_limit_reached","resets_in_seconds":60}}`,
		AuthFileSnapshot: "codex-auth.json",
		AuthIndex:        "auth-1",
		AccountSnapshot:  "user@example.com",
		Provider:         "codex",
	}

	candidate, ok := quotaAutoDisableCandidateFromEvent(base, "http://cpa", "key", now)
	if !ok {
		t.Fatalf("candidate not detected")
	}
	if candidate.FileName != "codex-auth.json" || candidate.AuthIndex != "auth-1" || candidate.DisplayAccount != "user@example.com" || candidate.AccountSnapshot != "user@example.com" {
		t.Fatalf("candidate identity = %#v", candidate)
	}
	if got := candidate.ResetAt.Unix(); got != 1_700_000_060 {
		t.Fatalf("reset unix = %d", got)
	}
	if candidate.ReasonCode != quotaReasonCodexUsageLimit || candidate.WindowKind != quotaWindowUnknown {
		t.Fatalf("candidate metadata = %#v", candidate)
	}

	cases := []struct {
		name   string
		mutate func(*usage.Event)
	}{
		{
			name: "broad quota exhausted text is ignored",
			mutate: func(event *usage.Event) {
				event.FailBody = `{"error":{"code":"quota_exhausted","message":"quota exhausted","resets_in_seconds":60}}`
			},
		},
		{
			name: "non 429 is ignored",
			mutate: func(event *usage.Event) {
				event.FailStatusCode = http.StatusPaymentRequired
			},
		},
		{
			name: "non codex provider is ignored",
			mutate: func(event *usage.Event) {
				event.Provider = "openai"
			},
		},
		{
			name: "missing explicit reset is ignored",
			mutate: func(event *usage.Event) {
				event.FailBody = `{"error":{"type":"usage_limit_reached"}}`
			},
		},
		{
			name: "legacy reset_at is ignored",
			mutate: func(event *usage.Event) {
				event.FailBody = `{"error":{"type":"usage_limit_reached","reset_at":1700000060}}`
			},
		},
		{
			name: "auth file snapshot required",
			mutate: func(event *usage.Event) {
				event.AuthFileSnapshot = ""
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			event := base
			tc.mutate(&event)
			if _, ok := quotaAutoDisableCandidateFromEvent(event, "http://cpa", "key", now); ok {
				t.Fatalf("candidate should not be detected")
			}
		})
	}
}

func TestQuotaAutoDisableCandidateAcceptsXAIIncludedFreeUsageExhausted(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	for _, statusCode := range []int{http.StatusPaymentRequired, http.StatusTooManyRequests} {
		t.Run(http.StatusText(statusCode), func(t *testing.T) {
			event := usage.Event{
				EventHash:        "evt-xai-free-exhausted",
				Failed:           true,
				FailStatusCode:   statusCode,
				FailBody:         `{"code":"subscription:free-usage-exhausted","error":"You've used all the included free usage for model grok-4.5-build-free for now. Usage resets over a rolling 24-hour window — tokens (actual/limit): 2033137/2000000."}`,
				AuthFileSnapshot: "xai-auth.json",
				AuthIndex:        "auth-xai-1",
				AccountSnapshot:  "[邮箱]",
				Provider:         "xai",
			}

			candidate, ok := quotaAutoDisableCandidateFromEvent(event, "http://cpa", "key", now)
			if !ok {
				t.Fatal("xAI free-usage-exhausted candidate not detected")
			}
			if candidate.Provider != "xai" {
				t.Fatalf("provider = %q, want xai", candidate.Provider)
			}
			if candidate.FileName != "xai-auth.json" || candidate.AuthIndex != "auth-xai-1" {
				t.Fatalf("candidate identity = %#v", candidate)
			}
			if got, want := candidate.ResetAt, now.Add(24*time.Hour); !got.Equal(want) {
				t.Fatalf("reset time = %s, want %s", got, want)
			}
			if candidate.ReasonCode != quotaReasonXAIFreeUsage || candidate.WindowKind != quotaWindowRolling24H {
				t.Fatalf("candidate metadata = %#v", candidate)
			}
			var evidence usage.ProviderUsageMetadata
			if err := json.Unmarshal([]byte(candidate.EvidenceJSON), &evidence); err != nil {
				t.Fatalf("decode evidence: %v", err)
			}
			if evidence.Actual == nil || *evidence.Actual != 2_033_137 || evidence.Limit == nil || *evidence.Limit != 2_000_000 || evidence.Overage == nil || *evidence.Overage != 33_137 {
				t.Fatalf("evidence = %#v", evidence)
			}
		})
	}
}

func TestQuotaAutoDisableCandidateUsesEventTimestampForXAIEstimate(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	eventAt := now.Add(-6 * time.Hour)
	event := usage.Event{
		EventHash:        "evt-xai-event-time",
		TimestampMS:      eventAt.UnixMilli(),
		Failed:           true,
		FailStatusCode:   http.StatusTooManyRequests,
		FailBody:         `{"code":"subscription:free-usage-exhausted"}`,
		AuthFileSnapshot: "xai-auth.json",
		AuthIndex:        "auth-xai-1",
		Provider:         "xai",
	}
	candidate, ok := quotaAutoDisableCandidateFromEvent(event, "http://cpa", "key", now)
	if !ok {
		t.Fatal("xAI event should produce a candidate")
	}
	want := eventAt.Add(24 * time.Hour)
	if !candidate.ResetAt.Equal(want) {
		t.Fatalf("reset time = %s, want event time + 24h %s", candidate.ResetAt, want)
	}
	if candidate.ResetAt.Equal(now.Add(24 * time.Hour)) {
		t.Fatal("reset time was incorrectly based on processing time")
	}

	stale := event
	stale.TimestampMS = now.Add(-25 * time.Hour).UnixMilli()
	if _, ok := quotaAutoDisableCandidateFromEvent(stale, "http://cpa", "key", now); ok {
		t.Fatal("an already expired event-time estimate must not create a cooldown")
	}
}

func TestQuotaAutoDisableCandidatePrefersXAIExplicitResetSignals(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	cases := []struct {
		name      string
		event     usage.Event
		want      time.Time
		estimated bool
	}{
		{
			name: "retry after header ignored for free usage",
			event: usage.Event{
				ResponseMetadata: usage.ParseResponseHeaderMetadata(map[string]any{
					"Retry-After": []any{"90"},
				}, now),
			},
			want:      now.Add(24 * time.Hour),
			estimated: true,
		},
		{
			name: "billing period end",
			event: usage.Event{
				FailBody: fmt.Sprintf(
					`{"code":"subscription:free-usage-exhausted","billing_period_end":%d}`,
					now.Add(6*time.Hour).Unix(),
				),
			},
			want:      now.Add(6 * time.Hour),
			estimated: false,
		},
		{
			name: "code and reset split across event fields",
			event: usage.Event{
				FailBody: `{"code":"subscription:free-usage-exhausted"}`,
				RawJSON: fmt.Sprintf(
					`{"response":{"billing_period_end":%d}}`,
					now.Add(8*time.Hour).Unix(),
				),
			},
			want:      now.Add(8 * time.Hour),
			estimated: false,
		},
		{
			name: "absolute reset wins over nested relative reset",
			event: usage.Event{
				FailBody: fmt.Sprintf(
					`{"code":"subscription:free-usage-exhausted","a":{"reset_after_seconds":60},"z":{"billing_period_end":%d}}`,
					now.Add(10*time.Hour).Unix(),
				),
			},
			want:      now.Add(10 * time.Hour),
			estimated: false,
		},
		{
			name: "retry after body backoff ignored",
			event: usage.Event{
				FailBody: `{"code":"subscription:free-usage-exhausted","retry_after":60}`,
			},
			want:      now.Add(24 * time.Hour),
			estimated: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			event := tc.event
			event.EventHash = "evt-xai-reset"
			event.Failed = true
			event.FailStatusCode = http.StatusPaymentRequired
			if event.FailBody == "" {
				event.FailBody = `{"code":"subscription:free-usage-exhausted"}`
			}
			event.AuthFileSnapshot = "xai-auth.json"
			event.AuthIndex = "auth-xai-1"
			event.Provider = "xai"

			candidate, ok := quotaAutoDisableCandidateFromEvent(event, "http://cpa", "key", now)
			if !ok {
				t.Fatal("xAI free-usage-exhausted candidate not detected")
			}
			if !candidate.ResetAt.Equal(tc.want) {
				t.Fatalf("reset time = %s, want %s", candidate.ResetAt, tc.want)
			}
			var evidence usage.ProviderUsageMetadata
			if err := json.Unmarshal([]byte(candidate.EvidenceJSON), &evidence); err != nil {
				t.Fatalf("decode evidence: %v", err)
			}
			if evidence.RecoverAtMS != tc.want.UnixMilli() || evidence.RecoverAtEstimated != tc.estimated {
				t.Fatalf("evidence recovery = %#v, estimated want %v", evidence, tc.estimated)
			}
		})
	}
}

func TestXAIProviderUsageEvidencePreservesStructuredRecoverySource(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	recoverAt := now.Add(6 * time.Hour)
	event := usage.Event{
		Failed:           true,
		FailStatusCode:   http.StatusTooManyRequests,
		AuthFileSnapshot: "xai-auth.json",
		Provider:         "xai",
		RawJSON:          `{"response":{"reset_after_seconds":60}}`,
		ResponseMetadata: &usage.ResponseHeaderMetadata{ProviderUsage: &usage.ProviderUsageMetadata{
			Provider:    "xai",
			Kind:        usage.ProviderUsageKindIncludedFree,
			State:       usage.ProviderUsageStateExhausted,
			Code:        usage.ProviderUsageCodeXAIFree,
			RecoverAtMS: recoverAt.UnixMilli(),
		}},
	}
	candidate, ok := quotaAutoDisableCandidateFromEvent(event, "http://cpa", "key", now)
	if !ok {
		t.Fatal("structured xAI recovery did not produce a candidate")
	}
	var evidence usage.ProviderUsageMetadata
	if err := json.Unmarshal([]byte(candidate.EvidenceJSON), &evidence); err != nil {
		t.Fatalf("decode evidence: %v", err)
	}
	if evidence.RecoverAtMS != recoverAt.UnixMilli() || evidence.RecoverAtEstimated {
		t.Fatalf("structured provider recovery source was lost: %#v", evidence)
	}
}

func TestXAIResetMatchesSharedFixture(t *testing.T) {
	type fixtureCase struct {
		Name       string            `json:"name"`
		StatusCode int               `json:"statusCode"`
		Body       any               `json:"body"`
		Headers    map[string]string `json:"headers"`
		Expected   struct {
			Classification    string `json:"classification"`
			RetryAfterSeconds *int64 `json:"retryAfterSeconds"`
		} `json:"expected"`
	}
	data, err := os.ReadFile("../../../../tests/fixtures/xai-inspection-cases.json")
	if err != nil {
		t.Fatalf("read shared xAI fixtures: %v", err)
	}
	var fixtures []fixtureCase
	if err := json.Unmarshal(data, &fixtures); err != nil {
		t.Fatalf("decode shared xAI fixtures: %v", err)
	}
	now := time.Unix(1_700_000_000, 0)
	for _, fixture := range fixtures {
		if fixture.Expected.Classification != "free_quota_exhausted" {
			continue
		}
		body, err := json.Marshal(fixture.Body)
		if err != nil {
			t.Fatalf("marshal fixture body: %v", err)
		}
		headerValues := map[string]any{}
		for key, value := range fixture.Headers {
			headerValues[key] = []any{value}
		}
		event := usage.Event{
			Failed:           true,
			FailStatusCode:   fixture.StatusCode,
			FailBody:         string(body),
			Provider:         "xai",
			ResponseMetadata: usage.ParseResponseHeaderMetadata(headerValues, now),
		}
		resetAt, ok := xaiFreeUsageResetTimeFromEvent(event, now)
		if !ok {
			t.Fatalf("fixture %q did not produce reset time", fixture.Name)
		}
		// Fixture RetryAfterSeconds is transport backoff only. Free-usage
		// credential cooldown uses the rolling 24h estimate unless the body
		// publishes an explicit quota reset field.
		want := now.Add(xaiFreeUsageCooldown)
		if !resetAt.Equal(want) {
			t.Fatalf("fixture %q reset = %s, want %s", fixture.Name, resetAt, want)
		}
	}
}

func TestQuotaAutoDisableCandidateAcceptsXAIIncludedFreeUsageExhaustedAliasesAndNestedCode(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	cases := []struct {
		name         string
		provider     string
		executorType string
	}{
		{name: "xai", provider: "xai"},
		{name: "x-ai", provider: "x-ai"},
		{name: "grok-with-xai-executor", provider: "grok", executorType: "XAIExecutor"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			event := usage.Event{
				EventHash:            "evt-xai-nested-" + tc.name,
				Failed:               true,
				FailStatusCode:       http.StatusTooManyRequests,
				FailBody:             `{"error":{"code":"subscription:free-usage-exhausted","message":"rolling 24-hour window"}}`,
				AuthFileSnapshot:     "xai-auth.json",
				AuthIndex:            "auth-xai-1",
				Provider:             tc.provider,
				ExecutorType:         tc.executorType,
				AuthProviderSnapshot: tc.provider,
			}
			candidate, ok := quotaAutoDisableCandidateFromEvent(event, "http://cpa", "key", now)
			if !ok {
				t.Fatal("nested xAI free-usage-exhausted candidate not detected")
			}
			if candidate.Provider != "xai" {
				t.Fatalf("provider = %q, want normalized xai", candidate.Provider)
			}
		})
	}
}

func TestQuotaAutoDisableCandidateRejectsBareGrokWithoutXAIExecutor(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	event := usage.Event{
		EventHash:        "evt-grok-proxy",
		Failed:           true,
		FailStatusCode:   http.StatusTooManyRequests,
		FailBody:         `{"error":{"code":"subscription:free-usage-exhausted","message":"rolling 24-hour window"}}`,
		AuthFileSnapshot: "grok-proxy.json",
		AuthIndex:        "auth-1",
		Provider:         "grok",
		ExecutorType:     "OpenAICompatExecutor",
	}
	if _, ok := quotaAutoDisableCandidateFromEvent(event, "http://cpa", "key", now); ok {
		t.Fatal("bare grok without xAI executor must not auto-disable")
	}
}

func TestQuotaAutoDisableCandidateRejectsExecutorSubstringAndAcceptsNativeSnapshot(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	base := usage.Event{
		Failed:           true,
		FailStatusCode:   http.StatusTooManyRequests,
		FailBody:         `{"code":"subscription:free-usage-exhausted"}`,
		AuthFileSnapshot: "xai-auth.json",
		Provider:         "grok",
	}

	rejected := base
	rejected.ExecutorType = "NotXAIExecutor"
	if _, ok := quotaAutoDisableCandidateFromEvent(rejected, "http://cpa", "key", now); ok {
		t.Fatal("executor substring caused false native xAI match")
	}

	accepted := base
	accepted.AuthProviderSnapshot = "xai"
	if _, ok := quotaAutoDisableCandidateFromEvent(accepted, "http://cpa", "key", now); !ok {
		t.Fatal("native xAI auth snapshot was ignored")
	}

	conflicting := base
	conflicting.Provider = "openai-compatible-example"
	conflicting.ExecutorType = "XAIExecutor"
	if _, ok := quotaAutoDisableCandidateFromEvent(conflicting, "http://cpa", "key", now); ok {
		t.Fatal("conflicting provider identity was treated as native xAI")
	}
}

func TestQuotaAutoDisableCandidateRejectsUnrelatedXAIErrors(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	base := usage.Event{
		EventHash:        "evt-xai-error",
		Failed:           true,
		AuthFileSnapshot: "xai-auth.json",
		AuthIndex:        "auth-xai-1",
		Provider:         "xai",
	}

	cases := []struct {
		name string
		body string
		code int
	}{
		{name: "regional permission denied", body: `{"code":"permission-denied","error":"The model grok-4.5 is not available in your region."}`, code: http.StatusForbidden},
		{name: "bad credentials", body: `{"code":"unauthenticated:bad-credentials","error":"The OAuth2 access token could not be validated."}`, code: http.StatusForbidden},
		{name: "generic rate limit", body: `{"code":"rate-limited","error":"try again later"}`, code: http.StatusTooManyRequests},
		{name: "error text only mentions free usage code", body: `{"code":"rate-limited","error":"This is not subscription:free-usage-exhausted."}`, code: http.StatusTooManyRequests},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			event := base
			event.FailStatusCode = tc.code
			event.FailBody = tc.body
			if _, ok := quotaAutoDisableCandidateFromEvent(event, "http://cpa", "key", now); ok {
				t.Fatal("unrelated xAI error should not create quota cooldown")
			}
		})
	}
}

func TestExtendExistingCooldownKeepsEvidenceForLaterRecovery(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ctx := context.Background()
	now := time.Now()
	existingRecoverAt := now.Add(12 * time.Hour)
	existingEvidence := fmt.Sprintf(`{"provider":"xai","kind":"included_free_usage","code":"subscription:free-usage-exhausted","recover_at_ms":%d}`, existingRecoverAt.UnixMilli())
	if _, err := st.UpsertQuotaCooldown(ctx, store.QuotaCooldownUpsert{
		AuthFileName: "xai-auth.json",
		AuthIndex:    "auth-xai-1",
		Provider:     "xai",
		RecoverAtMS:  existingRecoverAt.UnixMilli(),
		Owner:        model.QuotaCooldownOwnerXAIFreeUsage,
		EvidenceJSON: existingEvidence,
		DisabledAtMS: now.Add(-time.Hour).UnixMilli(),
	}); err != nil {
		t.Fatalf("seed cooldown: %v", err)
	}

	worker := NewRateLimitAutoDisableWorker(st)
	candidate := quotaAutoDisableCandidate{
		FileName:     "xai-auth.json",
		AuthIndex:    "auth-xai-1",
		Provider:     "xai",
		Owner:        model.QuotaCooldownOwnerXAIFreeUsage,
		ResetAt:      now.Add(6 * time.Hour),
		EvidenceJSON: `{"provider":"xai","kind":"included_free_usage","code":"subscription:free-usage-exhausted","recover_at_ms":1}`,
	}
	if !worker.extendExistingCooldown(ctx, candidate, authFile{Name: candidate.FileName, AuthIndex: candidate.AuthIndex, Disabled: true}) {
		t.Fatal("existing cooldown was not extended")
	}

	active, err := st.QuotaCooldowns.ListActive(ctx)
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	if len(active) != 1 || active[0].RecoverAtMS != existingRecoverAt.UnixMilli() || active[0].EvidenceJSON != existingEvidence {
		t.Fatalf("active cooldown = %#v", active)
	}
}

// TestExtendExistingCooldownPrefersTheLegacyRowOverAnIndexedSibling covers an
// already-disabled credential owned by two active rows: an indexed row recorded
// through UpsertActive and the legacy empty-index row that the same evidence
// falls back to. New legacy evidence carries no auth_index, so it must extend
// the legacy row instead of stopping at an indexed sibling it cannot address.
func TestExtendExistingCooldownPrefersTheLegacyRowOverAnIndexedSibling(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ctx := context.Background()
	now := time.Now()
	indexedRecoverAt := now.Add(time.Hour)
	indexed, err := st.UpsertQuotaCooldown(ctx, store.QuotaCooldownUpsert{
		AuthFileName:    "xai-auth.json",
		AuthIndex:       "auth-xai-1",
		AccountSnapshot: "alice@example.com",
		Provider:        "xai",
		RecoverAtMS:     indexedRecoverAt.UnixMilli(),
		Owner:           model.QuotaCooldownOwnerXAIFreeUsage,
		DisabledAtMS:    now.Add(-time.Hour).UnixMilli(),
	})
	if err != nil {
		t.Fatalf("seed indexed cooldown: %v", err)
	}
	legacy, err := st.UpsertQuotaCooldown(ctx, store.QuotaCooldownUpsert{
		AuthFileName:    "xai-auth.json",
		AccountSnapshot: "alice@example.com",
		Provider:        "xai",
		RecoverAtMS:     now.Add(2 * time.Hour).UnixMilli(),
		Owner:           model.QuotaCooldownOwnerXAIFreeUsage,
		DisabledAtMS:    now.Add(-time.Hour).UnixMilli(),
	})
	if err != nil {
		t.Fatalf("seed legacy cooldown: %v", err)
	}
	if legacy.ID == indexed.ID {
		t.Fatalf("legacy evidence reused the indexed row %d", indexed.ID)
	}

	worker := NewRateLimitAutoDisableWorker(st)
	resetAt := now.Add(6 * time.Hour)
	candidate := quotaAutoDisableCandidate{
		FileName:        "xai-auth.json",
		AccountSnapshot: "alice@example.com",
		Provider:        "xai",
		Owner:           model.QuotaCooldownOwnerXAIFreeUsage,
		ResetAt:         resetAt,
	}
	if !worker.extendExistingCooldown(ctx, candidate, authFile{
		Name:            candidate.FileName,
		Provider:        candidate.Provider,
		AccountSnapshot: candidate.AccountSnapshot,
		Disabled:        true,
	}) {
		t.Fatal("legacy cooldown was not extended")
	}

	active, err := st.QuotaCooldowns.ListActive(ctx)
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	byID := make(map[int64]store.QuotaCooldown, len(active))
	for _, item := range active {
		byID[item.ID] = item
	}
	if len(byID) != 2 {
		t.Fatalf("active cooldowns = %#v, want the indexed and the legacy row", active)
	}
	extended, ok := byID[legacy.ID]
	if !ok || extended.RecoverAtMS != resetAt.UnixMilli() {
		t.Fatalf("legacy cooldown = %#v, want its recovery at %d", extended, resetAt.UnixMilli())
	}
	if untouched, ok := byID[indexed.ID]; !ok || untouched.RecoverAtMS != indexedRecoverAt.UnixMilli() ||
		untouched.UpdatedAtMS != indexed.UpdatedAtMS || untouched.AuthIndex != "auth-xai-1" {
		t.Fatalf("indexed cooldown = %#v, want the untouched generation %#v", untouched, indexed)
	}
}

func TestExtendExistingCooldownKeepsWinningRecoveryMetadata(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ctx := context.Background()
	now := time.Now()
	existingRecoverAt := now.Add(12 * time.Hour)
	existingEvidence := fmt.Sprintf(`{"source":"codex-window","recover_at_ms":%d}`, existingRecoverAt.UnixMilli())
	if _, err := st.UpsertQuotaCooldown(ctx, store.QuotaCooldownUpsert{
		AuthFileName: "codex-auth.json",
		AuthIndex:    "auth-codex-1",
		Provider:     "codex",
		ReasonCode:   "weekly_limit",
		WindowKind:   "weekly",
		EvidenceJSON: existingEvidence,
		RecoverAtMS:  existingRecoverAt.UnixMilli(),
		Owner:        model.QuotaCooldownOwnerUsage429,
		EventHash:    "evt-weekly",
		DisabledAtMS: now.Add(-time.Hour).UnixMilli(),
	}); err != nil {
		t.Fatalf("seed cooldown: %v", err)
	}

	worker := NewRateLimitAutoDisableWorker(st)
	candidate := quotaAutoDisableCandidate{
		FileName:        "codex-auth.json",
		AuthIndex:       "auth-codex-1",
		AccountSnapshot: "user@example.com",
		AccountID:       "workspace-1",
		Provider:        "codex",
		Owner:           model.QuotaCooldownOwnerUsage429,
		ReasonCode:      "five_hour_limit",
		WindowKind:      "five_hour",
		ResetAt:         now.Add(6 * time.Hour),
		EventHash:       "evt-five-hour",
	}
	if !worker.extendExistingCooldown(ctx, candidate, authFile{
		Name:            candidate.FileName,
		AuthIndex:       candidate.AuthIndex,
		Provider:        candidate.Provider,
		AccountSnapshot: candidate.AccountSnapshot,
		AccountID:       candidate.AccountID,
		Disabled:        true,
	}) {
		t.Fatal("existing cooldown was not updated")
	}

	active, err := st.QuotaCooldowns.ListActive(ctx)
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	if len(active) != 1 || active[0].RecoverAtMS != existingRecoverAt.UnixMilli() || active[0].ReasonCode != "weekly_limit" || active[0].WindowKind != "weekly" || active[0].EvidenceJSON != existingEvidence || active[0].EventHash != "evt-weekly" {
		t.Fatalf("active cooldown = %#v", active)
	}
}

func TestExtendExistingCooldownUsesAuthIndexWhenDisplayAccountChanges(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ctx := context.Background()
	now := time.Now()
	if _, err := st.UpsertQuotaCooldown(ctx, store.QuotaCooldownUpsert{
		AuthFileName:    "shared.json",
		AuthIndex:       "auth-1",
		AccountSnapshot: "alice@example.com",
		Provider:        "codex",
		EvidenceJSON:    codexCooldownIdentityEvidenceJSON("workspace-1", "alice@example.com"),
		RecoverAtMS:     now.Add(time.Hour).UnixMilli(),
		Owner:           model.QuotaCooldownOwnerUsage429,
		DisabledAtMS:    now.Add(-time.Hour).UnixMilli(),
	}); err != nil {
		t.Fatalf("seed cooldown: %v", err)
	}

	worker := NewRateLimitAutoDisableWorker(st)
	candidate := quotaAutoDisableCandidate{
		FileName:        "shared.json",
		AuthIndex:       "auth-1",
		DisplayAccount:  "new-label@example.com",
		AccountSnapshot: "alice@example.com",
		AccountID:       "workspace-1",
		Provider:        "codex",
		Owner:           model.QuotaCooldownOwnerUsage429,
		ResetAt:         now.Add(2 * time.Hour),
	}
	if !worker.extendExistingCooldown(ctx, candidate, authFile{
		Name:            candidate.FileName,
		AuthIndex:       candidate.AuthIndex,
		Provider:        candidate.Provider,
		AccountSnapshot: candidate.AccountSnapshot,
		AccountID:       candidate.AccountID,
		Disabled:        true,
	}) {
		t.Fatal("stable auth_index cooldown was not extended after display account changed")
	}

	active, err := st.QuotaCooldowns.ListActive(ctx)
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	if len(active) != 1 || active[0].RecoverAtMS != candidate.ResetAt.UnixMilli() ||
		active[0].AuthIndex != candidate.AuthIndex || active[0].AccountSnapshot != candidate.AccountSnapshot {
		t.Fatalf("active cooldown = %#v", active)
	}
}

func TestExtendExistingCooldownRejectsDifferentFallbackIdentity(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ctx := context.Background()
	now := time.Now()
	if _, err := st.UpsertQuotaCooldown(ctx, store.QuotaCooldownUpsert{
		AuthFileName:    "shared.json",
		AccountSnapshot: "original@example.com",
		Provider:        "codex",
		RecoverAtMS:     now.Add(time.Hour).UnixMilli(),
		Owner:           model.QuotaCooldownOwnerUsage429,
		DisabledAtMS:    now.Add(-time.Hour).UnixMilli(),
	}); err != nil {
		t.Fatalf("seed cooldown: %v", err)
	}

	worker := NewRateLimitAutoDisableWorker(st)
	candidate := quotaAutoDisableCandidate{
		FileName:        "shared.json",
		DisplayAccount:  "replacement@example.com",
		AccountSnapshot: "replacement@example.com",
		Provider:        "codex",
		Owner:           model.QuotaCooldownOwnerUsage429,
		ResetAt:         now.Add(2 * time.Hour),
	}
	if worker.extendExistingCooldown(ctx, candidate, authFile{
		Name:            candidate.FileName,
		Provider:        "codex",
		AccountSnapshot: candidate.DisplayAccount,
		Disabled:        true,
	}) {
		t.Fatal("replacement credential inherited an existing fallback cooldown")
	}

	active, err := st.QuotaCooldowns.ListActive(ctx)
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	if len(active) != 1 || active[0].AccountSnapshot != "original@example.com" {
		t.Fatalf("active cooldown = %#v, want original identity unchanged", active)
	}
}

func TestExtendExistingCooldownSelectsMatchingSharedFileIdentity(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ctx := context.Background()
	now := time.Now()
	for _, item := range []store.QuotaCooldownUpsert{
		{
			AuthFileName:    "shared.json",
			AuthIndex:       "alice-auth-1",
			AccountSnapshot: "alice@example.com",
			Provider:        "codex",
			EvidenceJSON:    codexCooldownIdentityEvidenceJSON("workspace-1", "alice@example.com"),
			RecoverAtMS:     now.Add(time.Hour).UnixMilli(),
			Owner:           model.QuotaCooldownOwnerUsage429,
			DisabledAtMS:    now.Add(-time.Hour).UnixMilli(),
		},
		{
			AuthFileName:    "shared.json",
			AuthIndex:       "bob-auth-1",
			AccountSnapshot: "bob@example.com",
			Provider:        "codex",
			EvidenceJSON:    codexCooldownIdentityEvidenceJSON("workspace-1", "bob@example.com"),
			RecoverAtMS:     now.Add(2 * time.Hour).UnixMilli(),
			Owner:           model.QuotaCooldownOwnerUsage429,
			DisabledAtMS:    now.Add(-time.Hour).UnixMilli(),
		},
	} {
		if _, err := st.UpsertQuotaCooldown(ctx, item); err != nil {
			t.Fatalf("seed cooldown: %v", err)
		}
	}

	worker := NewRateLimitAutoDisableWorker(st)
	candidate := quotaAutoDisableCandidate{
		FileName:        "shared.json",
		AuthIndex:       "bob-auth-1",
		DisplayAccount:  "bob@example.com",
		AccountSnapshot: "bob@example.com",
		AccountID:       "workspace-1",
		Provider:        "codex",
		Owner:           model.QuotaCooldownOwnerUsage429,
		ResetAt:         now.Add(3 * time.Hour),
	}
	if !worker.extendExistingCooldown(ctx, candidate, authFile{
		Name:            candidate.FileName,
		AuthIndex:       candidate.AuthIndex,
		Provider:        candidate.Provider,
		AccountSnapshot: candidate.DisplayAccount,
		AccountID:       candidate.AccountID,
		Disabled:        true,
	}) {
		t.Fatal("matching shared-file cooldown was not extended")
	}

	active, err := st.QuotaCooldowns.ListActive(ctx)
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	if len(active) != 2 {
		t.Fatalf("active cooldowns = %#v, want two identities", active)
	}
	recoverAtByAccount := map[string]int64{}
	for _, item := range active {
		recoverAtByAccount[item.AccountSnapshot] = item.RecoverAtMS
	}
	if recoverAtByAccount["alice@example.com"] != now.Add(time.Hour).UnixMilli() || recoverAtByAccount["bob@example.com"] != candidate.ResetAt.UnixMilli() {
		t.Fatalf("recoveries = %#v", recoverAtByAccount)
	}
}

func TestRateLimitAutoDisableWorkerSkipsOwnershipWithoutStableIdentity(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	patchCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v8/management/credentials" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id":       "runtime-auth",
				"name":     "auth.json",
				"provider": "codex",
				"disabled": false,
			}})
		case r.URL.Path == "/v8/management/credentials/status" && r.Method == http.MethodPatch:
			patchCalls++
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	NewRateLimitAutoDisableWorker(st).handleCandidate(context.Background(), quotaAutoDisableCandidate{
		BaseURL:        server.URL,
		ManagementKey:  "mgmt",
		FileName:       "auth.json",
		AuthIndex:      "auth-1",
		DisplayAccount: "auth.json",
		Provider:       "codex",
		ResetAt:        time.Now().Add(time.Hour),
	})

	if patchCalls != 0 {
		t.Fatalf("patch calls = %d, want 0", patchCalls)
	}
	active, err := st.QuotaCooldowns.ListActive(context.Background())
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	if len(active) != 0 {
		t.Fatalf("active cooldowns = %#v, want none", active)
	}
}

func TestRateLimitAutoDisableWorkerPersistsVerifiedFallbackSnapshot(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v8/management/credentials" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id":         "runtime-auth",
				"name":       "auth.json",
				"auth_index": "auth-1",
				"provider":   "codex",
				"account":    "verified@example.com",
				"account_id": "workspace-1",
				"disabled":   false,
			}})
		case r.URL.Path == "/v8/management/credentials/status" && r.Method == http.MethodPatch:
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	NewRateLimitAutoDisableWorker(st).handleCandidate(context.Background(), quotaAutoDisableCandidate{
		BaseURL:        server.URL,
		ManagementKey:  "mgmt",
		FileName:       "auth.json",
		AuthIndex:      "auth-1",
		DisplayAccount: "auth.json",
		ResetAt:        time.Now().Add(time.Hour),
	})

	active, err := st.QuotaCooldowns.ListActive(context.Background())
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	if len(active) != 1 || active[0].AuthIndex != "auth-1" || active[0].AccountSnapshot != "verified@example.com" || active[0].Provider != "codex" {
		t.Fatalf("active cooldowns = %#v, want verified provider/account fallback identity", active)
	}
}

func TestRateLimitAutoDisableWorkerRejectsFallbackIdentityWithoutProvider(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	patchCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v8/management/credentials" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id":       "runtime-auth",
				"name":     "auth.json",
				"account":  "verified@example.com",
				"disabled": false,
			}})
		case r.URL.Path == "/v8/management/credentials/status" && r.Method == http.MethodPatch:
			patchCalls++
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	NewRateLimitAutoDisableWorker(st).handleCandidate(context.Background(), quotaAutoDisableCandidate{
		BaseURL:        server.URL,
		ManagementKey:  "mgmt",
		FileName:       "auth.json",
		DisplayAccount: "verified@example.com",
		ResetAt:        time.Now().Add(time.Hour),
	})

	if patchCalls != 0 {
		t.Fatalf("patch calls = %d, want 0", patchCalls)
	}
	active, err := st.QuotaCooldowns.ListActive(context.Background())
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	if len(active) != 0 {
		t.Fatalf("active cooldowns = %#v, want none", active)
	}
}

func TestMergeXAIProviderUsageEvidenceKeepsPrimaryRecoveryAndFillsUsage(t *testing.T) {
	primaryRecoverAt := int64(2_000_000_000_000)
	primary := fmt.Sprintf(
		`{"provider":"xai","kind":"included_free_usage","state":"exhausted","code":"subscription:free-usage-exhausted","recover_at_ms":%d,"recover_at_estimated":true}`,
		primaryRecoverAt,
	)
	supplemental := `{"provider":"xai","kind":"included_free_usage","state":"exhausted","code":"subscription:free-usage-exhausted","actual":1024413,"limit":1000000,"remaining":0,"overage":24413,"recover_at_ms":1900000000000}`

	mergedJSON := mergeXAIProviderUsageEvidence(primary, supplemental, primaryRecoverAt)
	var merged usage.ProviderUsageMetadata
	if err := json.Unmarshal([]byte(mergedJSON), &merged); err != nil {
		t.Fatalf("decode merged evidence: %v", err)
	}
	if merged.RecoverAtMS != primaryRecoverAt || !merged.RecoverAtEstimated {
		t.Fatalf("merged recovery = %#v", merged)
	}
	if merged.Actual == nil || *merged.Actual != 1_024_413 || merged.Limit == nil || *merged.Limit != 1_000_000 || merged.Overage == nil || *merged.Overage != 24_413 {
		t.Fatalf("merged usage = %#v", merged)
	}
}

func TestMergeXAIProviderUsageEvidenceMarksUnknownWinningRecoveryEstimated(t *testing.T) {
	supplemental := `{"provider":"xai","kind":"included_free_usage","state":"exhausted","code":"subscription:free-usage-exhausted","recover_at_ms":1900000000000,"recover_at_estimated":false}`
	mergedJSON := mergeXAIProviderUsageEvidence("", supplemental, 2000000000000)
	var merged usage.ProviderUsageMetadata
	if err := json.Unmarshal([]byte(mergedJSON), &merged); err != nil {
		t.Fatalf("decode merged evidence: %v", err)
	}
	if merged.RecoverAtMS != 2000000000000 || !merged.RecoverAtEstimated {
		t.Fatalf("unknown winning recovery was presented as provider-reported: %#v", merged)
	}

	matchingSupplemental := `{"provider":"xai","kind":"included_free_usage","state":"exhausted","code":"subscription:free-usage-exhausted","recover_at_ms":2000000000000,"recover_at_estimated":false}`
	mergedJSON = mergeXAIProviderUsageEvidence(
		`{"provider":"xai","kind":"included_free_usage","state":"exhausted","code":"subscription:free-usage-exhausted"}`,
		matchingSupplemental,
		2000000000000,
	)
	merged = usage.ProviderUsageMetadata{}
	if err := json.Unmarshal([]byte(mergedJSON), &merged); err != nil {
		t.Fatalf("decode matching supplemental evidence: %v", err)
	}
	if merged.RecoverAtMS != 2000000000000 || merged.RecoverAtEstimated {
		t.Fatalf("matching supplemental recovery should remain reported: %#v", merged)
	}
}

func TestQuotaAutoDisableCandidateUsesResponseHeaderReset(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	event := usage.Event{
		EventHash:        "evt-header-quota",
		Failed:           true,
		FailStatusCode:   http.StatusTooManyRequests,
		AuthFileSnapshot: "codex-auth.json",
		AuthIndex:        "auth-1",
		AccountSnapshot:  "user@example.com",
		Provider:         "codex",
		ResponseMetadata: usage.ParseResponseHeaderMetadata(map[string]any{
			"Retry-After":                     []any{"90"},
			"x-codex-rate-limit-reached-type": []any{"primary"},
		}, now),
		HeaderErrorKind: "rate_limit",
		HeaderErrorCode: "retry_after",
		HeaderTraceID:   "req-header",
	}
	candidate, ok := quotaAutoDisableCandidateFromEvent(event, "http://cpa", "key", now)
	if !ok {
		t.Fatal("candidate not detected")
	}
	if got := candidate.ResetAt.Unix(); got != now.Add(90*time.Second).Unix() {
		t.Fatalf("reset unix = %d", got)
	}
}

func TestQuotaAutoDisableCandidateUsesNormalizedHeaderMetadataWithoutFailBodyHeaders(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	payload := fmt.Sprintf(`{
		"timestamp": %q,
		"failed": true,
		"fail": {"status_code": 429, "body": "rate limit exceeded"},
		"provider": "codex",
		"model": "gpt-5.4",
		"endpoint": "POST /v1/chat/completions",
		"auth_file_snapshot": "codex-auth.json",
		"auth_index": "auth-1",
		"account_snapshot": "user@example.com",
		"response_headers": {
			"x-codex-rate-limit-reached-type": ["primary"],
			"x-codex-primary-used-percent": ["100"],
			"x-codex-primary-reset-after-seconds": ["300"],
			"x-codex-primary-window-minutes": ["300"]
		}
	}`, now.UTC().Format(time.RFC3339Nano))
	event, err := usage.NormalizeRaw([]byte(payload))
	if err != nil {
		t.Fatalf("normalize header-only quota event: %v", err)
	}
	if event.FailBody != "rate limit exceeded" || strings.Contains(event.FailBody, "x-codex") {
		t.Fatalf("fail body = %q", event.FailBody)
	}
	if event.ResponseMetadata == nil || event.ResponseMetadata.Quota == nil {
		t.Fatalf("response metadata = %#v", event.ResponseMetadata)
	}

	// Isolate the structured path: historical raw/failure fallbacks are covered
	// separately and must not be required for newly normalized events.
	event.RawJSON = ""
	candidate, ok := quotaAutoDisableCandidateFromEvent(event, "http://cpa", "key", now)
	if !ok {
		t.Fatal("candidate not detected from structured response metadata")
	}
	if got := candidate.ResetAt.Unix(); got != now.Add(5*time.Minute).Unix() {
		t.Fatalf("reset unix = %d", got)
	}
}

func TestQuotaAutoDisableCandidateUsesReachedWindowResetWithoutReachedType(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	event := usage.Event{
		EventHash:        "evt-header-quota-window",
		Failed:           true,
		FailStatusCode:   http.StatusTooManyRequests,
		AuthFileSnapshot: "codex-auth.json",
		AuthIndex:        "auth-1",
		AccountSnapshot:  "user@example.com",
		Provider:         "codex",
		ResponseMetadata: usage.ParseResponseHeaderMetadata(map[string]any{
			"x-codex-primary-used-percent":        []any{"100"},
			"x-codex-primary-reset-after-seconds": []any{"18000"},
			"x-codex-primary-window-minutes":      []any{"300"},
			"x-codex-secondary-used-percent":      []any{"20"},
			"x-codex-secondary-reset-at":          []any{now.Add(7 * 24 * time.Hour).UnixMilli()},
			"x-codex-secondary-window-minutes":    []any{"10080"},
		}, now),
		HeaderTraceID: "req-header",
	}
	candidate, ok := quotaAutoDisableCandidateFromEvent(event, "http://cpa", "key", now)
	if !ok {
		t.Fatal("candidate not detected")
	}
	if got := candidate.ResetAt.Unix(); got != now.Add(5*time.Hour).Unix() {
		t.Fatalf("reset unix = %d", got)
	}
	if candidate.WindowKind != "five_hour" {
		t.Fatalf("window kind = %q, want five_hour", candidate.WindowKind)
	}
}

func TestQuotaAutoDisableCandidateIgnoresUnreachedWindowResetWithoutRetryAfter(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	event := usage.Event{
		EventHash:        "evt-header-quota-unreached-window",
		Failed:           true,
		FailStatusCode:   http.StatusTooManyRequests,
		AuthFileSnapshot: "codex-auth.json",
		AuthIndex:        "auth-1",
		AccountSnapshot:  "user@example.com",
		Provider:         "codex",
		ResponseMetadata: usage.ParseResponseHeaderMetadata(map[string]any{
			"x-codex-primary-used-percent":        []any{"80"},
			"x-codex-primary-reset-after-seconds": []any{"18000"},
			"x-codex-primary-window-minutes":      []any{"300"},
			"x-codex-secondary-used-percent":      []any{"95"},
			"x-codex-secondary-reset-at":          []any{now.Add(7 * 24 * time.Hour).UnixMilli()},
			"x-codex-secondary-window-minutes":    []any{"10080"},
		}, now),
		HeaderErrorKind: "rate_limit",
		HeaderErrorCode: "usage_limit_reached",
		HeaderTraceID:   "req-header",
	}
	if _, ok := quotaAutoDisableCandidateFromEvent(event, "http://cpa", "key", now); ok {
		t.Fatal("unreached window reset should not create auto-disable candidate")
	}
}

func TestQuotaAutoDisableCandidateIgnoresGenericRetryAfterHeader(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	event := usage.Event{
		EventHash:        "evt-generic-retry-after",
		Failed:           true,
		FailStatusCode:   http.StatusTooManyRequests,
		AuthFileSnapshot: "codex-auth.json",
		AuthIndex:        "auth-1",
		AccountSnapshot:  "user@example.com",
		Provider:         "codex",
		ResponseMetadata: usage.ParseResponseHeaderMetadata(map[string]any{"Retry-After": []any{"90"}}, now),
		HeaderErrorKind:  "rate_limit",
		HeaderErrorCode:  "retry_after",
		HeaderTraceID:    "req-header",
	}

	if _, ok := quotaAutoDisableCandidateFromEvent(event, "http://cpa", "key", now); ok {
		t.Fatal("generic Retry-After header should not create auto-disable candidate")
	}
}

func TestRateLimitAutoDisableWorkerRejectsAmbiguousStatusMutationScope(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	patchCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v8/management/credentials" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": "shared.json", "name": "shared.json", "auth_index": "auth-1", "provider": "codex", "account": "user@example.com", "disabled": false},
				{"id": "runtime-auth-2", "name": "shared.json", "auth_index": "auth-2", "provider": "codex", "disabled": false},
			})
		case r.URL.Path == "/v8/management/credentials/status" && r.Method == http.MethodPatch:
			patchCalls++
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ctx := context.Background()
	worker := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	})
	worker.handleCandidate(ctx, quotaAutoDisableCandidate{
		BaseURL:        server.URL,
		ManagementKey:  "mgmt",
		FileName:       "shared.json",
		AuthIndex:      "auth-1",
		DisplayAccount: "user@example.com",
		Provider:       "codex",
		ResetAt:        time.Now().Add(time.Hour),
		EventHash:      "evt-ambiguous-disable",
	})

	if patchCalls != 0 {
		t.Fatalf("patch calls = %d, want 0", patchCalls)
	}
	active, err := st.QuotaCooldowns.ListActive(ctx)
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	if len(active) != 0 {
		t.Fatalf("active cooldowns = %#v, want none", active)
	}
}

func TestRateLimitAutoDisableWorkerRejectsSamePathReplacementIdentity(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	patchCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v8/management/credentials" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id":         "runtime-replacement",
				"name":       "codex-auth.json",
				"auth_index": "auth-1",
				"provider":   "codex",
				"account":    "replacement@example.com",
				"disabled":   false,
			}})
		case r.URL.Path == "/v8/management/credentials/status" && r.Method == http.MethodPatch:
			patchCalls++
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	worker := NewRateLimitAutoDisableWorker(st)
	worker.handleCandidate(context.Background(), quotaAutoDisableCandidate{
		BaseURL:         server.URL,
		ManagementKey:   "mgmt",
		FileName:        "codex-auth.json",
		AuthIndex:       "auth-1",
		DisplayAccount:  "original@example.com",
		AccountSnapshot: "original@example.com",
		Provider:        "codex",
		ResetAt:         time.Now().Add(time.Hour),
		EventHash:       "evt-replacement",
	})

	if patchCalls != 0 {
		t.Fatalf("patch calls = %d, want 0", patchCalls)
	}
	active, err := st.QuotaCooldowns.ListActive(context.Background())
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	if len(active) != 0 {
		t.Fatalf("active cooldowns = %#v, want none", active)
	}
}

func TestRateLimitAutoDisableWorkerDoesNotRollbackSamePathReplacementAfterPersistenceFailure(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}

	getCalls := 0
	patchStates := make([]bool, 0, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v8/management/credentials" && r.Method == http.MethodGet:
			getCalls++
			account := "original@example.com"
			runtimeID := "runtime-original"
			if getCalls > 1 {
				account = "replacement@example.com"
				runtimeID = "runtime-replacement"
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id":         runtimeID,
				"name":       "codex-auth.json",
				"auth_index": "auth-1",
				"provider":   "codex",
				"account":    account,
				"account_id": "workspace-1",
				"disabled":   getCalls > 1,
			}})
		case r.URL.Path == "/v8/management/credentials/status" && r.Method == http.MethodPatch:
			var payload struct {
				Disabled bool `json:"disabled"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			patchStates = append(patchStates, payload.Disabled)
			if payload.Disabled {
				_ = st.Close()
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	NewRateLimitAutoDisableWorker(st).handleCandidate(context.Background(), quotaAutoDisableCandidate{
		BaseURL:         server.URL,
		ManagementKey:   "mgmt",
		FileName:        "codex-auth.json",
		AuthIndex:       "auth-1",
		DisplayAccount:  "original@example.com",
		AccountSnapshot: "original@example.com",
		AccountID:       "workspace-1",
		Provider:        "codex",
		ResetAt:         time.Now().Add(time.Hour),
		EventHash:       "evt-persist-failure-replacement",
	})

	if getCalls != 2 {
		t.Fatalf("auth file reads = %d, want initial and rollback verification", getCalls)
	}
	if len(patchStates) != 1 || !patchStates[0] {
		t.Fatalf("patch states = %#v, replacement must not be enabled", patchStates)
	}
}

func TestRateLimitAutoDisableWorkerCompensatesAfterParentCancellation(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	getCalls := 0
	patchStates := make([]bool, 0, 2)
	client := &http.Client{Transport: workerRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.Method + " " + r.URL.Path {
		case http.MethodGet + " /v8/management/credentials":
			getCalls++
			disabled := len(patchStates) > 0 && patchStates[len(patchStates)-1]
			body := fmt.Sprintf(
				`[{"id":"runtime-codex-7","name":"codex-auth.json","auth_index":"auth-1","provider":"codex","account":"user@example.com","account_id":"workspace-1","disabled":%t}]`,
				disabled,
			)
			return workerHTTPResponse(r, io.NopCloser(strings.NewReader(body))), nil
		case http.MethodPatch + " /v8/management/credentials/status":
			var payload struct {
				Disabled bool `json:"disabled"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				return nil, err
			}
			patchStates = append(patchStates, payload.Disabled)
			body := io.ReadCloser(io.NopCloser(strings.NewReader(`{"ok":true}`)))
			if payload.Disabled {
				body = &cancelAtEOFReadCloser{reader: strings.NewReader(`{"ok":true}`), cancel: cancel}
			}
			return workerHTTPResponse(r, body), nil
		default:
			return workerHTTPResponse(r, io.NopCloser(strings.NewReader(`{"error":"not found"}`))), nil
		}
	})}
	worker := NewRateLimitAutoDisableWorker(st)
	worker.client = client
	worker.handleCandidate(ctx, quotaAutoDisableCandidate{
		BaseURL:         "http://cpa.test",
		ManagementKey:   "mgmt",
		FileName:        "codex-auth.json",
		AuthIndex:       "auth-1",
		DisplayAccount:  "user@example.com",
		AccountSnapshot: "user@example.com",
		AccountID:       "workspace-1",
		Provider:        "codex",
		ResetAt:         time.Now().Add(time.Hour),
		EventHash:       "evt-parent-canceled",
	})

	if ctx.Err() != context.Canceled {
		t.Fatalf("parent context error = %v, want context.Canceled", ctx.Err())
	}
	if getCalls != 2 {
		t.Fatalf("auth file reads = %d, want initial and compensation verification", getCalls)
	}
	if len(patchStates) != 2 || !patchStates[0] || patchStates[1] {
		t.Fatalf("patch states = %#v, want [true false]", patchStates)
	}
}

func TestRateLimitAutoDisableWorkerCompensationHasTotalTimeout(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}

	getCalls := 0
	rollbackCanceled := make(chan error, 1)
	client := &http.Client{Transport: workerRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.Method + " " + r.URL.Path {
		case http.MethodGet + " /v8/management/credentials":
			getCalls++
			if getCalls > 1 {
				<-r.Context().Done()
				rollbackCanceled <- r.Context().Err()
				return nil, r.Context().Err()
			}
			return workerHTTPResponse(r, io.NopCloser(strings.NewReader(
				`[{"id":"runtime-codex-7","name":"codex-auth.json","auth_index":"auth-1","provider":"codex","account":"user@example.com","account_id":"workspace-1","disabled":false}]`,
			))), nil
		case http.MethodPatch + " /v8/management/credentials/status":
			_ = st.Close()
			return workerHTTPResponse(r, io.NopCloser(strings.NewReader(`{"ok":true}`))), nil
		default:
			return workerHTTPResponse(r, io.NopCloser(strings.NewReader(`{"error":"not found"}`))), nil
		}
	})}
	worker := NewRateLimitAutoDisableWorker(st)
	worker.client = client
	worker.compensationTimeout = 25 * time.Millisecond
	started := time.Now()
	worker.handleCandidate(context.Background(), quotaAutoDisableCandidate{
		BaseURL:         "http://cpa.test",
		ManagementKey:   "mgmt",
		FileName:        "codex-auth.json",
		AuthIndex:       "auth-1",
		DisplayAccount:  "user@example.com",
		AccountSnapshot: "user@example.com",
		AccountID:       "workspace-1",
		Provider:        "codex",
		ResetAt:         time.Now().Add(time.Hour),
		EventHash:       "evt-compensation-timeout",
	})
	if elapsed := time.Since(started); elapsed > 500*time.Millisecond {
		t.Fatalf("bounded compensation elapsed = %s, want <= 500ms", elapsed)
	}
	select {
	case err := <-rollbackCanceled:
		if err != context.DeadlineExceeded {
			t.Fatalf("rollback context error = %v, want context.DeadlineExceeded", err)
		}
	case <-time.After(time.Second):
		t.Fatal("rollback request did not observe the compensation deadline")
	}
}

func TestSharedMutationCoordinatorSerializesAccountActionAndQuotaWorker(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ctx := context.Background()
	if err := st.SaveSetup(ctx, store.Setup{
		CPAUpstreamURL: "http://cpa.test",
		ManagementKey:  "mgmt",
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}
	candidate, err := st.UpsertAccountActionCandidate(ctx, model.AccountActionCandidateUpsert{
		ActionType:        model.AccountActionTypeDelete,
		Provider:          "codex",
		AuthFileName:      "shared.json",
		AuthIndex:         "auth-1",
		AccountSnapshot:   "user@example.com",
		AccountIDSnapshot: "acct-123",
		Reason:            "token revoked",
	})
	if err != nil {
		t.Fatalf("upsert account action candidate: %v", err)
	}

	var stateMu sync.Mutex
	getCalls := 0
	disabled := true
	patchStates := make([]bool, 0, 2)
	firstGetStarted := make(chan struct{})
	releaseFirstGet := make(chan struct{})
	client := &http.Client{Transport: workerRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.Method + " " + r.URL.Path {
		case http.MethodGet + " /v8/management/credentials":
			stateMu.Lock()
			getCalls++
			call := getCalls
			currentDisabled := disabled
			stateMu.Unlock()
			if call == 1 {
				close(firstGetStarted)
				<-releaseFirstGet
			}
			body := fmt.Sprintf(
				`[{"id":"runtime-auth-1","name":"shared.json","auth_index":"auth-1","provider":"codex","account":"user@example.com","account_id":"acct-123","disabled":%t}]`,
				currentDisabled,
			)
			return workerHTTPResponse(r, io.NopCloser(strings.NewReader(body))), nil
		case http.MethodPatch + " /v8/management/credentials/status":
			var payload struct {
				Disabled bool `json:"disabled"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				return nil, err
			}
			stateMu.Lock()
			disabled = payload.Disabled
			patchStates = append(patchStates, payload.Disabled)
			stateMu.Unlock()
			return workerHTTPResponse(r, io.NopCloser(strings.NewReader(`{"ok":true}`))), nil
		default:
			return workerHTTPResponse(r, io.NopCloser(strings.NewReader(`{"error":"not found"}`))), nil
		}
	})}
	coordinator := cpaauthfiles.NewMutationCoordinator()
	accountService := accountactionsvc.NewWithMutationCoordinator(
		st,
		managerconfigsvc.New(config.Config{}, st, collectorservice.New(nil)),
		coordinator,
		client,
	)
	quotaWorker := NewRateLimitAutoDisableWorkerWithMutationCoordinator(st, coordinator)
	quotaWorker.client = client

	accountDone := make(chan error, 1)
	go func() {
		_, enableErr := accountService.Enable(ctx, candidate.ID)
		accountDone <- enableErr
	}()
	select {
	case <-firstGetStarted:
	case <-time.After(time.Second):
		t.Fatal("account action did not start auth file verification")
	}

	quotaDone := make(chan struct{})
	go func() {
		quotaWorker.handleCandidate(ctx, quotaAutoDisableCandidate{
			BaseURL:         "http://cpa.test",
			ManagementKey:   "mgmt",
			FileName:        "shared.json",
			AuthIndex:       "auth-1",
			DisplayAccount:  "user@example.com",
			AccountSnapshot: "user@example.com",
			Provider:        "codex",
			ResetAt:         time.Now().Add(time.Hour),
			EventHash:       "evt-shared-coordinator",
		})
		close(quotaDone)
	}()

	time.Sleep(25 * time.Millisecond)
	stateMu.Lock()
	concurrentGetCalls := getCalls
	stateMu.Unlock()
	if concurrentGetCalls != 1 {
		close(releaseFirstGet)
		t.Fatalf("auth file reads before first mutation release = %d, want 1", concurrentGetCalls)
	}
	close(releaseFirstGet)
	select {
	case err := <-accountDone:
		if err != nil {
			t.Fatalf("enable account action: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("account action did not complete")
	}
	select {
	case <-quotaDone:
	case <-time.After(time.Second):
		t.Fatal("quota worker did not complete")
	}

	stateMu.Lock()
	defer stateMu.Unlock()
	if getCalls != 2 {
		t.Fatalf("auth file reads = %d, want one per serialized mutation", getCalls)
	}
	if len(patchStates) != 2 || patchStates[0] || !patchStates[1] {
		t.Fatalf("patch states = %#v, want [false true]", patchStates)
	}
}

func TestRateLimitAutoDisableWorkerDoesNotRecoverAmbiguousStatusMutationScope(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	patchCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v8/management/credentials" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": "shared.json", "name": "shared.json", "auth_index": "auth-1", "provider": "codex", "account": "user@example.com", "account_id": "workspace-1", "disabled": true},
				{"id": "runtime-auth-2", "name": "shared.json", "auth_index": "auth-2", "provider": "codex", "account": "other@example.com", "account_id": "workspace-1", "disabled": true},
			})
		case r.URL.Path == "/v8/management/credentials/status" && r.Method == http.MethodPatch:
			patchCalls++
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ctx := context.Background()
	now := time.Now()
	if _, err := st.UpsertQuotaCooldown(ctx, store.QuotaCooldownUpsert{
		AuthFileName:     "shared.json",
		AuthIndex:        "auth-1",
		AccountSnapshot:  "user@example.com",
		Provider:         "codex",
		EvidenceJSON:     codexCooldownIdentityEvidenceJSON("workspace-1", "user@example.com"),
		RecoverAtMS:      now.Add(-time.Minute).UnixMilli(),
		Owner:            model.QuotaCooldownOwnerUsage429,
		EventHash:        "evt-ambiguous-recovery",
		PreDisabledState: false,
		DisabledAtMS:     now.Add(-time.Hour).UnixMilli(),
	}); err != nil {
		t.Fatalf("upsert cooldown: %v", err)
	}

	worker := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	})
	worker.enableDue(ctx, now)

	if patchCalls != 0 {
		t.Fatalf("patch calls = %d, want 0", patchCalls)
	}
	active, err := st.QuotaCooldowns.ListActive(ctx)
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	if len(active) != 1 || !strings.Contains(active[0].LastError, "scope is ambiguous") {
		t.Fatalf("active cooldowns = %#v, want retained ambiguous failure", active)
	}
}

func TestRateLimitAutoDisableWorkerRejectsDuplicateCodexCredentialLocator(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	patchCalls := 0
	patchedName := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v0/management/auth-files":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"id":         "runtime-alice",
					"name":       "shared.json",
					"auth_index": "shared-auth",
					"provider":   "codex",
					"account":    "alice@example.com",
					"account_id": "workspace-1",
					"disabled":   false,
				},
				{
					"id":         "runtime-bob",
					"name":       "shared.json",
					"auth_index": "shared-auth",
					"provider":   "codex",
					"account":    "bob@example.com",
					"account_id": "workspace-1",
					"disabled":   false,
				},
			})
		case "PATCH /v0/management/auth-files/status":
			var payload struct {
				Name     string `json:"name"`
				Disabled bool   `json:"disabled"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			patchCalls++
			patchedName = payload.Name
			if !payload.Disabled {
				http.Error(w, "expected disable", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	now := time.Now()
	NewRateLimitAutoDisableWorker(st).handleCandidate(context.Background(), quotaAutoDisableCandidate{
		BaseURL:         server.URL,
		ManagementKey:   "mgmt",
		FileName:        "shared.json",
		AuthIndex:       "shared-auth",
		DisplayAccount:  "alice@example.com",
		AccountSnapshot: "alice@example.com",
		AccountID:       "workspace-1",
		Provider:        "codex",
		ResetAt:         now.Add(time.Hour),
		EventHash:       "evt-shared-alice",
	})

	if patchCalls != 0 || patchedName != "" {
		t.Fatalf("patch target = %q with %d calls, want no mutation for duplicate locator", patchedName, patchCalls)
	}
	active, err := st.QuotaCooldowns.ListActive(context.Background())
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	if len(active) != 0 {
		t.Fatalf("active cooldowns = %#v, want no cooldown for duplicate locator", active)
	}
}

func TestRateLimitAutoDisableWorkerRejectsDuplicateCodexRecoveryLocator(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	patchCalls := 0
	patchedName := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v0/management/auth-files":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"id":         "runtime-alice",
					"name":       "shared.json",
					"auth_index": "shared-auth",
					"provider":   "codex",
					"account":    "alice@example.com",
					"account_id": "workspace-1",
					"disabled":   true,
				},
				{
					"id":         "runtime-bob",
					"name":       "shared.json",
					"auth_index": "shared-auth",
					"provider":   "codex",
					"account":    "bob@example.com",
					"account_id": "workspace-1",
					"disabled":   true,
				},
			})
		case "PATCH /v0/management/auth-files/status":
			var payload struct {
				Name     string `json:"name"`
				Disabled bool   `json:"disabled"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			patchCalls++
			patchedName = payload.Name
			if payload.Disabled {
				http.Error(w, "expected enable", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ctx := context.Background()
	if _, err := st.UpsertQuotaCooldown(ctx, store.QuotaCooldownUpsert{
		AuthFileName:     "shared.json",
		AuthIndex:        "shared-auth",
		AccountSnapshot:  "alice@example.com",
		Provider:         "codex",
		EvidenceJSON:     codexCooldownIdentityEvidenceJSON("workspace-1", "alice@example.com"),
		RecoverAtMS:      time.Now().Add(-time.Minute).UnixMilli(),
		Owner:            model.QuotaCooldownOwnerUsage429,
		EventHash:        "evt-shared-alice-recovery",
		PreDisabledState: false,
		DisabledAtMS:     time.Now().Add(-time.Hour).UnixMilli(),
	}); err != nil {
		t.Fatalf("seed cooldown: %v", err)
	}

	NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	}).enableDue(ctx, time.Now())

	if patchCalls != 0 || patchedName != "" {
		t.Fatalf("patch target = %q with %d calls, want no mutation for duplicate locator", patchedName, patchCalls)
	}
	active, err := st.QuotaCooldowns.ListActive(ctx)
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	if len(active) != 1 || !strings.Contains(active[0].LastError, "scope is ambiguous") {
		t.Fatalf("active cooldowns = %#v, want retained ambiguous failure", active)
	}
}

func TestRateLimitAutoDisableWorkerEarlyRecoveryIsEventDriven(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	disabled := true
	patchCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v0/management/auth-files":
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id":         "runtime-alice",
				"name":       "codex-auth.json",
				"auth_index": "auth-1",
				"provider":   "codex",
				"account":    "alice@example.com",
				"account_id": "workspace-1",
				"disabled":   disabled,
			}})
		case "PATCH /v0/management/auth-files/status":
			var payload struct {
				Disabled bool `json:"disabled"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			patchCalls++
			disabled = payload.Disabled
			if payload.Disabled {
				http.Error(w, "expected enable", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ctx := context.Background()
	now := time.Now()
	if _, err := st.UpsertQuotaCooldown(ctx, store.QuotaCooldownUpsert{
		AuthFileName:     "codex-auth.json",
		AuthIndex:        "auth-1",
		AccountSnapshot:  "alice@example.com",
		Provider:         "codex",
		EvidenceJSON:     codexCooldownIdentityEvidenceJSON("workspace-1", "alice@example.com"),
		RecoverAtMS:      now.Add(time.Hour).UnixMilli(),
		Owner:            model.QuotaCooldownOwnerUsage429,
		EventHash:        "evt-early-recovery",
		PreDisabledState: false,
		DisabledAtMS:     now.Add(-time.Minute).UnixMilli(),
	}); err != nil {
		t.Fatalf("seed cooldown: %v", err)
	}

	worker := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	})
	verified, err := st.QuotaCooldowns.ListActive(ctx)
	if err != nil || len(verified) != 1 {
		t.Fatalf("read recovery generation: %v, %#v", err, verified)
	}
	recovered, err := worker.RecoverOwnedCooldown(ctx, "codex-auth.json", "auth-1", "codex", &model.QuotaCooldownRecoveryExpectation{ID: verified[0].ID, UpdatedAtMS: verified[0].UpdatedAtMS})
	if err != nil {
		t.Fatalf("early recover: %v", err)
	}
	if !recovered {
		t.Fatal("early recover = false, want true")
	}
	if patchCalls != 1 {
		t.Fatalf("patch calls = %d, want 1", patchCalls)
	}
	active, err := st.QuotaCooldowns.ListActive(ctx)
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	if len(active) != 0 {
		t.Fatalf("active cooldowns = %#v, want recovered", active)
	}
}

func TestRateLimitAutoDisableWorkerEarlyRecoveryRejectsNew429Generation(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	upsert := store.QuotaCooldownUpsert{
		AuthFileName: "codex-auth.json", AuthIndex: "auth-1", Provider: "codex",
		AccountSnapshot: "alice@example.com",
		EvidenceJSON:    codexCooldownIdentityEvidenceJSON("workspace-1", "alice@example.com"),
		Owner:           model.QuotaCooldownOwnerUsage429,
		RecoverAtMS:     time.Now().Add(time.Hour).UnixMilli(), EventHash: "old-429",
	}
	verified, err := st.UpsertQuotaCooldown(ctx, upsert)
	if err != nil {
		t.Fatal(err)
	}
	// The one-shot healthy observation has completed for verified. A new 429
	// arrives before the recovery request acquires operationMu.
	upsert.EventHash = "new-429"
	upsert.RecoverAtMS += 3600000
	current, err := st.UpsertQuotaCooldown(ctx, upsert)
	if err != nil {
		t.Fatal(err)
	}
	if current.ID != verified.ID || current.UpdatedAtMS <= verified.UpdatedAtMS {
		t.Fatalf("new generation not advanced: old=%+v new=%+v", verified, current)
	}
	patchCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			patchCalls++
		}
		http.Error(w, "stale recovery must not contact CPA", http.StatusInternalServerError)
	}))
	defer server.Close()
	worker := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
		CPAUpstreamURL: server.URL, ManagementKey: "mgmt",
	})
	for _, generation := range [][2]int64{
		{verified.ID, verified.UpdatedAtMS},
		{verified.ID + 1, current.UpdatedAtMS},
	} {
		recovered, err := worker.RecoverOwnedCooldown(ctx, "codex-auth.json", "auth-1", "codex", &model.QuotaCooldownRecoveryExpectation{ID: generation[0], UpdatedAtMS: generation[1]})
		if err != nil || recovered {
			t.Fatalf("stale recovery = %v, %v", recovered, err)
		}
	}
	active, err := st.QuotaCooldowns.ListActive(ctx)
	if err != nil || len(active) != 1 || active[0] != current || patchCalls != 0 {
		t.Fatalf("new cooldown changed: active=%+v err=%v patchCalls=%d", active, err, patchCalls)
	}

	// Also force the update after the first active-list snapshot, but before
	// recovery takes the credential mutation lock. The second read must fence it.
	read, resume := make(chan struct{}), make(chan struct{})
	st.QuotaCooldowns = &pausedActiveQuotaCooldownRepository{
		Repository: st.QuotaCooldowns, read: read, resume: resume,
	}
	result := make(chan struct {
		recovered bool
		err       error
	}, 1)
	go func() {
		recovered, err := worker.RecoverOwnedCooldown(ctx, "codex-auth.json", "auth-1", "codex", &model.QuotaCooldownRecoveryExpectation{ID: current.ID, UpdatedAtMS: current.UpdatedAtMS})
		result <- struct {
			recovered bool
			err       error
		}{recovered, err}
	}()
	select {
	case <-read:
	case <-time.After(5 * time.Second):
		close(resume)
		t.Fatal("recovery did not capture the initial generation")
	}
	upsert.EventHash = "concurrent-new-429"
	upsert.RecoverAtMS += 3600000
	latest, upsertErr := st.UpsertQuotaCooldown(ctx, upsert)
	close(resume)
	if upsertErr != nil {
		t.Fatal(upsertErr)
	}
	select {
	case outcome := <-result:
		if outcome.err != nil || outcome.recovered {
			t.Fatalf("late generation recovery = %+v", outcome)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("recovery did not finish")
	}
	active, err = st.QuotaCooldowns.ListActive(ctx)
	if err != nil || len(active) != 1 || active[0] != latest || patchCalls != 0 {
		t.Fatalf("concurrent cooldown changed: active=%+v err=%v patchCalls=%d", active, err, patchCalls)
	}
}

type pausedActiveQuotaCooldownRepository struct {
	quotacooldownrepo.Repository
	read   chan struct{}
	resume chan struct{}
	paused bool
}

func (r *pausedActiveQuotaCooldownRepository) ListActive(ctx context.Context) ([]model.QuotaCooldown, error) {
	items, err := r.Repository.ListActive(ctx)
	if !r.paused {
		r.paused = true
		close(r.read)
		<-r.resume
	}
	return items, err
}

func TestRateLimitAutoDisableWorkerEarlyRecoveryRequiresEnabledPostCondition(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.sqlite")
	st, err := store.Open(path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	patchCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v0/management/auth-files":
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id":         "runtime-alice",
				"name":       "codex-auth.json",
				"auth_index": "auth-1",
				"provider":   "codex",
				"account":    "alice@example.com",
				"account_id": "workspace-1",
				"disabled":   true,
			}})
		case "PATCH /v0/management/auth-files/status":
			patchCalls++
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ctx := context.Background()
	now := time.Now()
	seeded, err := st.UpsertQuotaCooldown(ctx, store.QuotaCooldownUpsert{
		AuthFileName:     "codex-auth.json",
		AuthIndex:        "auth-1",
		AccountSnapshot:  "alice@example.com",
		Provider:         "codex",
		EvidenceJSON:     codexCooldownIdentityEvidenceJSON("workspace-1", "alice@example.com"),
		RecoverAtMS:      now.Add(time.Hour).UnixMilli(),
		Owner:            model.QuotaCooldownOwnerUsage429,
		EventHash:        "evt-post-condition",
		PreDisabledState: false,
		DisabledAtMS:     now.Add(-time.Minute).UnixMilli(),
	})
	if err != nil {
		t.Fatalf("seed cooldown: %v", err)
	}

	worker := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	})
	recovered, err := worker.RecoverOwnedCooldown(ctx, "codex-auth.json", "auth-1", "codex", &model.QuotaCooldownRecoveryExpectation{ID: seeded.ID, UpdatedAtMS: seeded.UpdatedAtMS})
	if err == nil || !strings.Contains(err.Error(), "could not be confirmed") {
		t.Fatalf("early recover error = %v, want unconfirmed-enable failure", err)
	}
	if recovered {
		t.Fatal("early recover = true, want false when post-condition is not observed")
	}
	if patchCalls != 1 {
		t.Fatalf("patch calls = %d, want 1", patchCalls)
	}
	// The enable PATCH already applied, so the generation that issued it keeps no
	// automatic enable authority. A later due tick or a retry with the same
	// generation must not enable the credential again on stale evidence.
	worker.enableDue(ctx, now.Add(2*time.Hour))
	if patchCalls != 1 {
		t.Fatalf("patch calls after due tick = %d, want 1; unconfirmed enable must not stay retryable", patchCalls)
	}
	again, err := worker.RecoverOwnedCooldown(ctx, "codex-auth.json", "auth-1", "codex", &model.QuotaCooldownRecoveryExpectation{ID: seeded.ID, UpdatedAtMS: seeded.UpdatedAtMS})
	if err != nil {
		t.Fatalf("retry with old generation: %v", err)
	}
	if again || patchCalls != 1 {
		t.Fatalf("retry = %v patches = %d, want no second enable", again, patchCalls)
	}
	active, err := st.QuotaCooldowns.ListActive(ctx)
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	if len(active) != 0 {
		t.Fatalf("active cooldowns = %#v, want terminal cooldown after unconfirmed enable", active)
	}
	status, reason, _ := readQuotaCooldownRow(t, path, seeded.ID)
	if status != model.QuotaCooldownStatusSkipped {
		t.Fatalf("cooldown status = %q, want %q", status, model.QuotaCooldownStatusSkipped)
	}
	if !strings.Contains(reason, "manual verification required") {
		t.Fatalf("cooldown reason = %q, want manual verification marker", reason)
	}
}

func TestRateLimitAutoDisableWorkerRetiresEnableWhoseResultIsUnconfirmed(t *testing.T) {
	now := time.Now()
	fixtures := []struct {
		name      string
		owner     string
		provider  string
		fileName  string
		authIndex string
		account   string
		accountID string
		evidence  string
	}{
		{
			name: "usage429", owner: model.QuotaCooldownOwnerUsage429, provider: "codex",
			fileName: "codex-auth.json", authIndex: "auth-1",
			account: "alice@example.com", accountID: "workspace-1",
			evidence: codexCooldownIdentityEvidenceJSON("workspace-1", "alice@example.com"),
		},
		{
			name: "xai-free-usage", owner: model.QuotaCooldownOwnerXAIFreeUsage, provider: "xai",
			fileName: "xai-auth.json", authIndex: "auth-xai-1",
		},
	}
	for _, fixture := range fixtures {
		for _, verification := range []string{"verification-error", "stale-disabled", "cancelled-request"} {
			t.Run(fixture.name+"/"+verification, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "usage.sqlite")
				st, err := store.Open(path)
				if err != nil {
					t.Fatalf("open store: %v", err)
				}
				defer st.Close()

				var mu sync.Mutex
				disabled := true
				patched := false
				patches := make([]bool, 0, 2)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					mu.Lock()
					currentDisabled, alreadyPatched := disabled, patched
					mu.Unlock()
					switch {
					case r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials":
						if verification == "verification-error" && alreadyPatched {
							http.Error(w, "verification unavailable", http.StatusInternalServerError)
							return
						}
						if verification == "stale-disabled" {
							currentDisabled = true
						}
						file := map[string]any{
							"id":         "runtime-" + fixture.authIndex,
							"name":       fixture.fileName,
							"auth_index": fixture.authIndex,
							"provider":   fixture.provider,
							"disabled":   currentDisabled,
						}
						if fixture.account != "" {
							file["account"] = fixture.account
						}
						if fixture.accountID != "" {
							file["account_id"] = fixture.accountID
						}
						_ = json.NewEncoder(w).Encode([]map[string]any{file})
					case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/credentials/status":
						var payload struct {
							Disabled bool `json:"disabled"`
						}
						if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
							http.Error(w, err.Error(), http.StatusBadRequest)
							return
						}
						mu.Lock()
						disabled = payload.Disabled
						patched = true
						patches = append(patches, payload.Disabled)
						mu.Unlock()
						_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
					default:
						http.NotFound(w, r)
					}
				}))
				defer server.Close()

				ctx := context.Background()
				var cancel context.CancelFunc
				if verification == "cancelled-request" {
					ctx, cancel = context.WithCancel(context.Background())
					defer cancel()
				}
				worker := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
					CPAUpstreamURL: server.URL,
					ManagementKey:  "mgmt",
				})
				if verification == "cancelled-request" {
					// Cancel at the end of the PATCH response so the enable is
					// applied but the same call can no longer verify it.
					clientCancel := cancel
					worker.client = &http.Client{Transport: workerRoundTripFunc(func(r *http.Request) (*http.Response, error) {
						response, err := http.DefaultTransport.RoundTrip(r)
						if err == nil && r.Method == http.MethodPatch {
							response.Body = &cancelAtEOFReadCloser{reader: response.Body, cancel: clientCancel}
						}
						return response, err
					})}
				}

				seeded, err := st.UpsertQuotaCooldown(ctx, store.QuotaCooldownUpsert{
					AuthFileName:     fixture.fileName,
					AuthIndex:        fixture.authIndex,
					AccountSnapshot:  fixture.account,
					Provider:         fixture.provider,
					EvidenceJSON:     fixture.evidence,
					RecoverAtMS:      now.Add(-time.Minute).UnixMilli(),
					Owner:            fixture.owner,
					EventHash:        "evt-unconfirmed-" + verification,
					PreDisabledState: false,
					DisabledAtMS:     now.Add(-2 * time.Minute).UnixMilli(),
				})
				if err != nil {
					t.Fatalf("seed cooldown: %v", err)
				}

				worker.enableDue(ctx, now)

				mu.Lock()
				firstPatches := append([]bool(nil), patches...)
				mu.Unlock()
				if len(firstPatches) != 1 || firstPatches[0] {
					t.Fatalf("patches = %v, want exactly the enable PATCH", firstPatches)
				}

				// The enable really applied, then a human disables the credential
				// again before the cooldown would come due.
				mu.Lock()
				disabled = true
				mu.Unlock()

				followUpCtx := context.Background()
				worker.enableDue(followUpCtx, now.Add(2*time.Hour))
				if fixture.provider == "codex" {
					recovered, recoverErr := worker.RecoverOwnedCooldown(
						followUpCtx,
						fixture.fileName,
						fixture.authIndex,
						"codex",
						&model.QuotaCooldownRecoveryExpectation{ID: seeded.ID, UpdatedAtMS: seeded.UpdatedAtMS},
					)
					if recoverErr != nil {
						t.Fatalf("retry with old generation: %v", recoverErr)
					}
					if recovered {
						t.Fatal("old generation recovered a cooldown whose enable was never confirmed")
					}
				}

				mu.Lock()
				finalPatches := append([]bool(nil), patches...)
				finalDisabled := disabled
				mu.Unlock()
				if len(finalPatches) != 1 {
					t.Fatalf("patches = %v, want no second enable PATCH", finalPatches)
				}
				if !finalDisabled {
					t.Fatal("credential ended enabled; the manual disable was overridden")
				}
				status, reason, _ := readQuotaCooldownRow(t, path, seeded.ID)
				if status != model.QuotaCooldownStatusSkipped {
					t.Fatalf("cooldown status = %q, want %q", status, model.QuotaCooldownStatusSkipped)
				}
				if !strings.Contains(reason, "could not be confirmed") || !strings.Contains(reason, "manual verification required") {
					t.Fatalf("cooldown reason = %q, want unconfirmed-enable reason with manual verification", reason)
				}
			})
		}
	}
}

func TestRateLimitAutoDisableWorkerKeepsNewerCooldownGenerationOnRecoveryConflict(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.sqlite")
	st, err := store.Open(path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	// A second store handle on the same database file stands in for another
	// writer that records newer quota evidence for the same credential.
	otherWriter, err := store.Open(path)
	if err != nil {
		t.Fatalf("open second store: %v", err)
	}
	defer otherWriter.Close()

	ctx := context.Background()
	now := time.Now()
	upsert := store.QuotaCooldownUpsert{
		AuthFileName:     "codex-auth.json",
		AuthIndex:        "auth-1",
		AccountSnapshot:  "alice@example.com",
		Provider:         "codex",
		EvidenceJSON:     codexCooldownIdentityEvidenceJSON("workspace-1", "alice@example.com"),
		RecoverAtMS:      now.Add(-time.Minute).UnixMilli(),
		Owner:            model.QuotaCooldownOwnerUsage429,
		EventHash:        "evt-recovery-cas-old",
		PreDisabledState: false,
		DisabledAtMS:     now.Add(-time.Hour).UnixMilli(),
	}
	seeded, err := st.UpsertQuotaCooldown(ctx, upsert)
	if err != nil {
		t.Fatalf("seed cooldown: %v", err)
	}

	var mu sync.Mutex
	disabled := true
	patches := make([]bool, 0, 2)
	var newer store.QuotaCooldown
	var newerErr error
	var advanceOnce sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials":
			mu.Lock()
			currentDisabled := disabled
			mu.Unlock()
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id":         "runtime-alice",
				"name":       "codex-auth.json",
				"auth_index": "auth-1",
				"provider":   "codex",
				"account":    "alice@example.com",
				"account_id": "workspace-1",
				"disabled":   currentDisabled,
			}})
		case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/credentials/status":
			var payload struct {
				Disabled bool `json:"disabled"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			disabled = payload.Disabled
			patches = append(patches, payload.Disabled)
			mu.Unlock()
			// Between the enable PATCH and the recovery marker, newer quota
			// evidence advances the same cooldown row.
			advanceOnce.Do(func() {
				next := upsert
				next.EventHash = "evt-recovery-cas-new"
				next.RecoverAtMS = now.Add(time.Hour).UnixMilli()
				next.DisabledAtMS = now.Add(-time.Minute).UnixMilli()
				newer, newerErr = otherWriter.UpsertQuotaCooldown(context.Background(), next)
			})
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	worker := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	})
	recovered, err := worker.RecoverOwnedCooldown(ctx, "codex-auth.json", "auth-1", "codex", &model.QuotaCooldownRecoveryExpectation{ID: seeded.ID, UpdatedAtMS: seeded.UpdatedAtMS})
	if err == nil || !strings.Contains(err.Error(), "generation conflict") {
		t.Fatalf("recovery error = %v, want generation conflict", err)
	}
	if recovered {
		t.Fatal("old writer recovered a cooldown generation it no longer owns")
	}
	if newerErr != nil {
		t.Fatalf("advance cooldown generation: %v", newerErr)
	}
	if newer.ID == 0 || newer.ID == seeded.ID {
		t.Fatalf("newer generation did not take over the credential: old=%+v new=%+v", seeded, newer)
	}

	mu.Lock()
	gotPatches := append([]bool(nil), patches...)
	gotDisabled := disabled
	mu.Unlock()
	if len(gotPatches) != 2 || gotPatches[0] || !gotPatches[1] {
		t.Fatalf("patches = %v, want enable followed by compensating disable", gotPatches)
	}
	if !gotDisabled {
		t.Fatal("credential ended enabled although newer quota evidence owns the cooldown")
	}
	// The newer generation owns the credential and must stay untouched.
	newerStatus, newerReason, newerUpdatedAtMS := readQuotaCooldownRow(t, path, newer.ID)
	if newerStatus != model.QuotaCooldownStatusActive {
		t.Fatalf("newer cooldown status = %q, want %q", newerStatus, model.QuotaCooldownStatusActive)
	}
	if newerUpdatedAtMS != newer.UpdatedAtMS {
		t.Fatalf("newer cooldown generation = %d, want untouched generation %d", newerUpdatedAtMS, newer.UpdatedAtMS)
	}
	if newerReason != "" {
		t.Fatalf("newer generation last_error = %q, want untouched", newerReason)
	}
	// The generation that issued the enable stays terminal: it can never enable
	// the credential again on its stale evidence.
	retiredStatus, retiredReason, _ := readQuotaCooldownRow(t, path, seeded.ID)
	if retiredStatus != model.QuotaCooldownStatusSkipped {
		t.Fatalf("retired cooldown status = %q, want %q", retiredStatus, model.QuotaCooldownStatusSkipped)
	}
	if !strings.Contains(retiredReason, "newer cooldown generation") || !strings.Contains(retiredReason, "manual verification required") {
		t.Fatalf("retired cooldown reason = %q, want newer-generation evidence with manual verification", retiredReason)
	}
	// A tick after the retired generation's recover_at but before the newer
	// generation comes due must not enable anything.
	worker.enableDue(ctx, now.Add(30*time.Minute))
	mu.Lock()
	gotPatches = append([]bool(nil), patches...)
	mu.Unlock()
	if len(gotPatches) != 2 {
		t.Fatalf("patches = %v, want no further enable from the retired generation", gotPatches)
	}
}

func readQuotaCooldownRow(t *testing.T, path string, id int64) (string, string, int64) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open cooldown database: %v", err)
	}
	defer func() { _ = db.Close() }()
	var status string
	var lastError sql.NullString
	var updatedAtMS int64
	if err := db.QueryRow(
		`select status, last_error, updated_at_ms from quota_cooldowns where id = ?`,
		id,
	).Scan(&status, &lastError, &updatedAtMS); err != nil {
		t.Fatalf("read cooldown %d: %v", id, err)
	}
	return status, lastError.String, updatedAtMS
}

func readQuotaCooldownRecoverAt(t *testing.T, path string, id int64) int64 {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open cooldown database: %v", err)
	}
	defer func() { _ = db.Close() }()
	var recoverAtMS int64
	if err := db.QueryRow(
		`select recover_at_ms from quota_cooldowns where id = ?`,
		id,
	).Scan(&recoverAtMS); err != nil {
		t.Fatalf("read cooldown %d recover_at: %v", id, err)
	}
	return recoverAtMS
}

func TestRateLimitAutoDisableWorkerEarlyRecoveryDoesNotEnablePreDisabledCredential(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	requestCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCalls++
		http.Error(w, "unexpected request", http.StatusInternalServerError)
	}))
	defer server.Close()

	ctx := context.Background()
	now := time.Now()
	if _, err := st.UpsertQuotaCooldown(ctx, store.QuotaCooldownUpsert{
		AuthFileName:     "manual-disabled.json",
		AuthIndex:        "auth-manual",
		Provider:         "codex",
		RecoverAtMS:      now.Add(time.Hour).UnixMilli(),
		Owner:            model.QuotaCooldownOwnerUsage429,
		EventHash:        "evt-pre-disabled",
		PreDisabledState: true,
		DisabledAtMS:     now.Add(-time.Minute).UnixMilli(),
	}); err != nil {
		t.Fatalf("seed cooldown: %v", err)
	}

	worker := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	})
	recovered, err := worker.RecoverOwnedCooldown(
		ctx,
		"manual-disabled.json",
		"auth-manual",
		"codex",
		&model.QuotaCooldownRecoveryExpectation{ID: 1, UpdatedAtMS: now.UnixMilli()},
	)
	if err != nil {
		t.Fatalf("early recover: %v", err)
	}
	if recovered {
		t.Fatal("early recover = true, want false for pre-disabled credential")
	}
	if requestCalls != 0 {
		t.Fatalf("provider/CPA requests = %d, want 0", requestCalls)
	}
	active, err := st.QuotaCooldowns.ListActive(ctx)
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	if len(active) != 1 {
		t.Fatalf("active cooldowns = %#v, want manual/pre-disabled cooldown untouched", active)
	}
}

func TestRateLimitAutoDisableWorkerRecoversLegacyCodexCooldownWithoutIdentityEvidence(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	disabled := true
	patchCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v0/management/auth-files":
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id":         "runtime-alice",
				"name":       "codex-auth.json",
				"auth_index": "auth-1",
				"provider":   "codex",
				"account":    "alice@example.com",
				"account_id": "workspace-1",
				"disabled":   disabled,
			}})
		case "PATCH /v0/management/auth-files/status":
			var payload struct {
				Disabled bool `json:"disabled"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			patchCalls++
			disabled = payload.Disabled
			if payload.Disabled {
				http.Error(w, "expected enable", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ctx := context.Background()
	if _, err := st.UpsertQuotaCooldown(ctx, store.QuotaCooldownUpsert{
		AuthFileName:     "codex-auth.json",
		AuthIndex:        "auth-1",
		Provider:         "codex",
		EvidenceJSON:     "",
		RecoverAtMS:      time.Now().Add(-time.Minute).UnixMilli(),
		Owner:            model.QuotaCooldownOwnerUsage429,
		PreDisabledState: false,
		DisabledAtMS:     time.Now().Add(-time.Hour).UnixMilli(),
	}); err != nil {
		t.Fatalf("seed legacy cooldown: %v", err)
	}

	NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	}).enableDue(ctx, time.Now())

	if patchCalls != 1 {
		t.Fatalf("patch calls = %d, want one enable for legacy cooldown", patchCalls)
	}
	active, err := st.QuotaCooldowns.ListActive(ctx)
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	if len(active) != 0 {
		t.Fatalf("active cooldowns = %#v, want legacy cooldown recovered", active)
	}
}

func TestRateLimitAutoDisableWorkerSkipsRecoveryAfterCredentialIdentityChanges(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	patchCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v8/management/credentials" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id":         "runtime-replacement",
				"name":       "codex-auth.json",
				"auth_index": "auth-1",
				"provider":   "codex",
				"account":    "replacement@example.com",
				"account_id": "workspace-1",
				"disabled":   true,
			}})
		case r.URL.Path == "/v8/management/credentials/status" && r.Method == http.MethodPatch:
			patchCalls++
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ctx := context.Background()
	now := time.Now()
	if _, err := st.UpsertQuotaCooldown(ctx, store.QuotaCooldownUpsert{
		AuthFileName:     "codex-auth.json",
		AuthIndex:        "auth-1",
		AccountSnapshot:  "original@example.com",
		Provider:         "codex",
		EvidenceJSON:     codexCooldownIdentityEvidenceJSON("workspace-1", "original@example.com"),
		RecoverAtMS:      now.Add(-time.Minute).UnixMilli(),
		Owner:            model.QuotaCooldownOwnerUsage429,
		PreDisabledState: false,
		DisabledAtMS:     now.Add(-time.Hour).UnixMilli(),
	}); err != nil {
		t.Fatalf("upsert cooldown: %v", err)
	}

	worker := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	})
	worker.enableDue(ctx, now)

	if patchCalls != 0 {
		t.Fatalf("patch calls = %d, want 0", patchCalls)
	}
	active, err := st.QuotaCooldowns.ListActive(ctx)
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	if len(active) != 0 {
		t.Fatalf("active cooldowns = %#v, want stale identity skipped", active)
	}
}

func TestRateLimitAutoDisableWorkerSkipsRecoveryWithoutStableIdentity(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	requestCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCalls++
		http.Error(w, "unexpected request", http.StatusInternalServerError)
	}))
	defer server.Close()

	ctx := context.Background()
	now := time.Now()
	if _, err := st.UpsertQuotaCooldown(ctx, store.QuotaCooldownUpsert{
		AuthFileName:     "replaceable.json",
		AccountSnapshot:  "legacy@example.com",
		RecoverAtMS:      now.Add(-time.Minute).UnixMilli(),
		Owner:            model.QuotaCooldownOwnerUsage429,
		PreDisabledState: false,
		DisabledAtMS:     now.Add(-time.Hour).UnixMilli(),
	}); err != nil {
		t.Fatalf("upsert cooldown: %v", err)
	}

	worker := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	})
	worker.enableDue(ctx, now)

	if requestCalls != 0 {
		t.Fatalf("request calls = %d, want 0", requestCalls)
	}
	active, err := st.QuotaCooldowns.ListActive(ctx)
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	if len(active) != 0 {
		t.Fatalf("active cooldowns = %#v, want skipped", active)
	}
}

func TestRateLimitAutoDisableWorkerSerializesRecoveryAndCooldownExtension(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	now := time.Now()
	if _, err := st.UpsertQuotaCooldown(ctx, store.QuotaCooldownUpsert{
		AuthFileName:     "codex-auth.json",
		AuthIndex:        "auth-1",
		AccountSnapshot:  "user@example.com",
		Provider:         "codex",
		EvidenceJSON:     codexCooldownIdentityEvidenceJSON("workspace-1", "user@example.com"),
		RecoverAtMS:      now.Add(-time.Minute).UnixMilli(),
		Owner:            model.QuotaCooldownOwnerUsage429,
		PreDisabledState: false,
		DisabledAtMS:     now.Add(-time.Hour).UnixMilli(),
	}); err != nil {
		t.Fatalf("upsert cooldown: %v", err)
	}

	var stateMu sync.Mutex
	disabled := true
	getCalls := 0
	firstGetStarted := make(chan struct{})
	releaseFirstGet := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v8/management/credentials" && r.Method == http.MethodGet:
			stateMu.Lock()
			getCalls++
			call := getCalls
			currentDisabled := disabled
			stateMu.Unlock()
			if call == 1 {
				close(firstGetStarted)
				<-releaseFirstGet
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id":         "runtime-auth-1",
				"name":       "codex-auth.json",
				"auth_index": "auth-1",
				"provider":   "codex",
				"account":    "user@example.com",
				"account_id": "workspace-1",
				"disabled":   currentDisabled,
			}})
		case r.URL.Path == "/v8/management/credentials/status" && r.Method == http.MethodPatch:
			var payload struct {
				Disabled bool `json:"disabled"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			stateMu.Lock()
			disabled = payload.Disabled
			stateMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	worker := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	})
	recoveryDone := make(chan struct{})
	go func() {
		worker.enableDue(ctx, now)
		close(recoveryDone)
	}()
	<-firstGetStarted

	extensionDone := make(chan struct{})
	go func() {
		worker.handleCandidate(ctx, quotaAutoDisableCandidate{
			BaseURL:         server.URL,
			ManagementKey:   "mgmt",
			FileName:        "codex-auth.json",
			AuthIndex:       "auth-1",
			DisplayAccount:  "user@example.com",
			AccountSnapshot: "user@example.com",
			AccountID:       "workspace-1",
			Provider:        "codex",
			ResetAt:         now.Add(time.Hour),
			EventHash:       "evt-extended",
		})
		close(extensionDone)
	}()

	time.Sleep(50 * time.Millisecond)
	stateMu.Lock()
	concurrentGetCalls := getCalls
	stateMu.Unlock()
	if concurrentGetCalls != 1 {
		close(releaseFirstGet)
		t.Fatalf("auth file reads before recovery release = %d, want serialized single read", concurrentGetCalls)
	}
	close(releaseFirstGet)
	<-recoveryDone
	<-extensionDone

	stateMu.Lock()
	finalDisabled := disabled
	stateMu.Unlock()
	if !finalDisabled {
		t.Fatal("credential was left enabled after a concurrent later cooldown event")
	}
	active, err := st.QuotaCooldowns.ListActive(ctx)
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	if len(active) != 1 || active[0].RecoverAtMS != now.Add(time.Hour).UnixMilli() {
		t.Fatalf("active cooldowns = %#v, want later cooldown preserved", active)
	}
}

func TestRateLimitAutoDisableWorkerRecoversDueCooldownFromManagerRuntimeConfigAfterRestart(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	var mu sync.Mutex
	disabled := true
	patches := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer db-management-key" {
			http.Error(w, "missing auth", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v8/management/credentials":
			if r.Method != http.MethodGet {
				http.NotFound(w, r)
				return
			}
			mu.Lock()
			currentDisabled := disabled
			mu.Unlock()
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id":         "runtime-codex-auth-1",
				"name":       "codex-auth.json",
				"auth_index": "auth-1",
				"provider":   "codex",
				"account":    "user@example.com",
				"account_id": "workspace-1",
				"disabled":   currentDisabled,
			}})
		case "/v8/management/credentials/status":
			if r.Method != http.MethodPatch {
				http.NotFound(w, r)
				return
			}
			var item struct {
				Name     string `json:"name"`
				Disabled bool   `json:"disabled"`
			}
			if err := json.NewDecoder(r.Body).Decode(&item); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			disabled = item.Disabled
			patches++
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case "/v0/management/usage-queue":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := st.UpsertQuotaCooldown(ctx, store.QuotaCooldownUpsert{
		AuthFileName:     "codex-auth.json",
		AuthIndex:        "auth-1",
		AccountSnapshot:  "user@example.com",
		Provider:         "codex",
		EvidenceJSON:     codexCooldownIdentityEvidenceJSON("workspace-1", "user@example.com"),
		RecoverAtMS:      time.Now().Add(-time.Minute).UnixMilli(),
		Owner:            model.QuotaCooldownOwnerUsage429,
		EventHash:        "evt-due",
		PreDisabledState: false,
		DisabledAtMS:     time.Now().Add(-2 * time.Minute).UnixMilli(),
	}); err != nil {
		t.Fatalf("upsert due cooldown: %v", err)
	}
	if err := st.SaveManagerConfig(ctx, store.ManagerConfig{
		CPAConnection: store.ManagerCPAConnectionConfig{
			CPABaseURL:    server.URL,
			ManagementKey: "db-management-key",
		},
		Collector: store.ManagerCollectorConfig{
			CollectorMode:  "http",
			BatchSize:      10,
			PollIntervalMS: 10,
		},
	}); err != nil {
		t.Fatalf("save manager config: %v", err)
	}

	manager := collectorpkg.NewManager(config.Config{CollectorMode: "http", PollInterval: 10 * time.Millisecond}, st)
	rateLimitWorker := NewRateLimitAutoDisableWorker(st)
	manager.SetUsageEventHandler(rateLimitWorker)
	collectorWorker := NewCollectorWorker(config.Config{CollectorMode: "http", PollInterval: 10 * time.Millisecond}, st, collectorservice.New(manager))
	collectorWorker.Start(ctx)

	waitForWorkerTest(t, func() bool {
		mu.Lock()
		patched := patches == 1 && !disabled
		mu.Unlock()
		if !patched {
			return false
		}
		active, err := st.QuotaCooldowns.ListActive(ctx)
		return err == nil && len(active) == 0
	})

	mu.Lock()
	gotPatches := patches
	gotDisabled := disabled
	mu.Unlock()
	if gotPatches != 1 {
		t.Fatalf("patches = %d, want 1", gotPatches)
	}
	if gotDisabled {
		t.Fatal("credential remained disabled after cooldown recovery")
	}

	active, err := st.QuotaCooldowns.ListActive(ctx)
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	if len(active) != 0 {
		t.Fatalf("active cooldowns = %#v, want recovered", active)
	}
}

func TestConditionalRecoveryRejectsExtendedOrReplacedCooldown(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	patchCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v0/management/auth-files":
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id":         "runtime-alice",
				"name":       "codex-auth.json",
				"auth_index": "auth-1",
				"provider":   "codex",
				"account":    "alice@example.com",
				"account_id": "workspace-1",
				"disabled":   true,
			}})
		case "PATCH /v0/management/auth-files/status":
			patchCalls++
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ctx := context.Background()
	now := time.Now()
	seed := store.QuotaCooldownUpsert{
		AuthFileName:    "codex-auth.json",
		AuthIndex:       "auth-1",
		AccountSnapshot: "alice@example.com",
		Provider:        "codex",
		EvidenceJSON:    codexCooldownIdentityEvidenceJSON("workspace-1", "alice@example.com"),
		RecoverAtMS:     now.Add(time.Hour).UnixMilli(),
		Owner:           model.QuotaCooldownOwnerUsage429,
		EventHash:       "evt-observed",
		DisabledAtMS:    now.Add(-time.Minute).UnixMilli(),
	}
	observed, err := st.UpsertQuotaCooldown(ctx, seed)
	if err != nil {
		t.Fatalf("seed observed cooldown: %v", err)
	}
	seed.RecoverAtMS = now.Add(2 * time.Hour).UnixMilli()
	seed.EventHash = "evt-extended"
	current, err := st.UpsertQuotaCooldown(ctx, seed)
	if err != nil {
		t.Fatalf("extend cooldown: %v", err)
	}

	worker := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	})
	recovered, err := worker.RecoverOwnedCooldown(ctx, seed.AuthFileName, seed.AuthIndex, seed.Provider, &model.QuotaCooldownRecoveryExpectation{
		ID:              observed.ID,
		UpdatedAtMS:     observed.UpdatedAtMS,
		AccountID:       "workspace-1",
		AccountSnapshot: "alice@example.com",
		Conditional:     true,
	})
	if recovered || err != nil {
		t.Fatalf("stale conditional recovery = %v, %v; want false, nil", recovered, err)
	}

	// Missing generation must fail closed rather than downgrade to unguarded recovery.
	recoveredMissing, errMissing := worker.RecoverOwnedCooldown(ctx, seed.AuthFileName, seed.AuthIndex, seed.Provider, &model.QuotaCooldownRecoveryExpectation{
		ID:          current.ID,
		Conditional: true,
	})
	if recoveredMissing || errMissing == nil {
		t.Fatalf("missing generation conditional recovery = %v, %v; want false, error", recoveredMissing, errMissing)
	}

	if patchCalls != 0 {
		t.Fatalf("patch calls = %d, want 0", patchCalls)
	}
	active, err := st.QuotaCooldowns.ListActive(ctx)
	if err != nil || len(active) != 1 || active[0].UpdatedAtMS != current.UpdatedAtMS {
		t.Fatalf("active cooldowns = %#v (err=%v), want extended cooldown preserved", active, err)
	}
}

func TestConditionalRecoveryRequiresTheObservedCredential(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	patchCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v0/management/auth-files":
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id":         "runtime-alice",
				"name":       "codex-auth.json",
				"auth_index": "auth-1",
				"provider":   "codex",
				"account":    "alice@example.com",
				"account_id": "new-workspace",
				"disabled":   true,
			}})
		case "PATCH /v0/management/auth-files/status":
			patchCalls++
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ctx := context.Background()
	now := time.Now()
	seeded, err := st.UpsertQuotaCooldown(ctx, store.QuotaCooldownUpsert{
		AuthFileName:    "codex-auth.json",
		AuthIndex:       "auth-1",
		AccountSnapshot: "alice@example.com",
		Provider:        "codex",
		RecoverAtMS:     now.Add(time.Hour).UnixMilli(),
		Owner:           model.QuotaCooldownOwnerUsage429,
		EventHash:       "evt-legacy-no-workspace",
		DisabledAtMS:    now.Add(-time.Minute).UnixMilli(),
	})
	if err != nil {
		t.Fatalf("seed cooldown: %v", err)
	}

	worker := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	})
	recovered, err := worker.RecoverOwnedCooldown(ctx, seeded.AuthFileName, seeded.AuthIndex, seeded.Provider, &model.QuotaCooldownRecoveryExpectation{
		ID:              seeded.ID,
		UpdatedAtMS:     seeded.UpdatedAtMS,
		AccountID:       "old-workspace",
		AccountSnapshot: "alice@example.com",
		Conditional:     true,
	})
	if recovered || err != nil {
		t.Fatalf("mismatched workspace conditional recovery = %v, %v; want false, nil", recovered, err)
	}
	if patchCalls != 0 {
		t.Fatalf("patch calls = %d, want 0", patchCalls)
	}
	// Conditional mismatch must leave the active cooldown intact (not skipped).
	active, err := st.QuotaCooldowns.ListActive(ctx)
	if err != nil || len(active) != 1 || active[0].ID != seeded.ID {
		t.Fatalf("active cooldowns = %#v (err=%v), want cooldown preserved", active, err)
	}
}

func TestConditionalRecoveryEnablesAndRecoversMatchingCredential(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	disabled := true
	patchCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v0/management/auth-files":
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id":         "runtime-alice",
				"name":       "codex-auth.json",
				"auth_index": "auth-1",
				"provider":   "codex",
				"account":    "alice@example.com",
				"account_id": "workspace-1",
				"disabled":   disabled,
			}})
		case "PATCH /v0/management/auth-files/status":
			var payload struct {
				Disabled bool `json:"disabled"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			patchCalls++
			disabled = payload.Disabled
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ctx := context.Background()
	now := time.Now()
	seeded, err := st.UpsertQuotaCooldown(ctx, store.QuotaCooldownUpsert{
		AuthFileName:    "codex-auth.json",
		AuthIndex:       "auth-1",
		AccountSnapshot: "alice@example.com",
		Provider:        "codex",
		EvidenceJSON:    codexCooldownIdentityEvidenceJSON("workspace-1", "alice@example.com"),
		RecoverAtMS:     now.Add(time.Hour).UnixMilli(),
		Owner:           model.QuotaCooldownOwnerUsage429,
		EventHash:       "evt-conditional-ok",
		DisabledAtMS:    now.Add(-time.Minute).UnixMilli(),
	})
	if err != nil {
		t.Fatalf("seed cooldown: %v", err)
	}

	worker := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	})
	recovered, err := worker.RecoverOwnedCooldown(ctx, seeded.AuthFileName, seeded.AuthIndex, seeded.Provider, &model.QuotaCooldownRecoveryExpectation{
		ID:              seeded.ID,
		UpdatedAtMS:     seeded.UpdatedAtMS,
		AccountID:       "workspace-1",
		AccountSnapshot: "ALICE@example.com",
		Conditional:     true,
	})
	if err != nil || !recovered {
		t.Fatalf("matching conditional recovery = %v, %v; want true, nil", recovered, err)
	}
	if patchCalls != 1 || disabled {
		t.Fatalf("patchCalls=%d disabled=%v, want 1 and false", patchCalls, disabled)
	}
	active, err := st.QuotaCooldowns.ListActive(ctx)
	if err != nil || len(active) != 0 {
		t.Fatalf("active cooldowns = %#v (err=%v), want empty", active, err)
	}
}

func TestRateLimitAutoDisableWorkerXAIEventDisablesAndRecoversEndToEnd(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	now := time.Now()
	oldRecoverAt := now.Add(7 * 24 * time.Hour)
	oldEvidence := fmt.Sprintf(`{"provider":"xai","kind":"included_free_usage","code":"subscription:free-usage-exhausted","model":"grok-old","actual":1000,"limit":1000,"recover_at_ms":%d}`, oldRecoverAt.UnixMilli())
	old, err := st.UpsertQuotaCooldown(ctx, store.QuotaCooldownUpsert{
		AuthFileName: "xai-auth.json",
		AuthIndex:    "auth-xai-1",
		Provider:     "xai",
		ReasonCode:   quotaReasonXAIFreeUsage,
		WindowKind:   quotaWindowRolling24H,
		EvidenceJSON: oldEvidence,
		RecoverAtMS:  oldRecoverAt.UnixMilli(),
		Owner:        model.QuotaCooldownOwnerXAIFreeUsage,
		EventHash:    "evt-xai-old",
		DisabledAtMS: now.Add(-time.Hour).UnixMilli(),
	})
	if err != nil {
		t.Fatalf("seed stale xAI cooldown: %v", err)
	}

	disabled := false
	patches := []bool{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-management-key" {
			http.Error(w, "missing auth", http.StatusUnauthorized)
			return
		}
		switch {
		case r.URL.Path == "/v8/management/credentials" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": "runtime-xai-auth-1", "name": "xai-auth.json", "authIndex": "auth-xai-1", "provider": "xai", "disabled": disabled}})
		case r.URL.Path == "/v8/management/credentials/status" && r.Method == http.MethodPatch:
			var item struct {
				Disabled bool `json:"disabled"`
			}
			if err := json.NewDecoder(r.Body).Decode(&item); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			disabled = item.Disabled
			patches = append(patches, item.Disabled)
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	event := usage.Event{
		EventHash:        "evt-xai-e2e",
		Failed:           true,
		FailStatusCode:   http.StatusTooManyRequests,
		FailBody:         `{"code":"subscription:free-usage-exhausted","error":"rolling 24-hour window"}`,
		AuthFileSnapshot: "xai-auth.json",
		AuthIndex:        "auth-xai-1",
		Provider:         "xai",
	}
	candidate, ok := quotaAutoDisableCandidateFromEvent(event, server.URL, "test-management-key", now)
	if !ok {
		t.Fatal("xAI candidate not detected")
	}
	if candidate.EvidenceJSON == "" {
		t.Fatal("xAI candidate has no evidence")
	}

	worker := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{CPAUpstreamURL: server.URL, ManagementKey: "test-management-key"})
	worker.handleCandidate(ctx, candidate)
	if !disabled || len(patches) != 1 || !patches[0] {
		t.Fatalf("disable state=%v patches=%#v", disabled, patches)
	}
	active, err := st.QuotaCooldowns.ListActive(ctx)
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	if len(active) != 1 || active[0].ID == old.ID || active[0].Owner != model.QuotaCooldownOwnerXAIFreeUsage || active[0].Provider != "xai" || active[0].ReasonCode != quotaReasonXAIFreeUsage || active[0].WindowKind != quotaWindowRolling24H || active[0].EventHash != event.EventHash {
		t.Fatalf("xAI cooldown = %#v", active)
	}
	if active[0].EvidenceJSON != candidate.EvidenceJSON || strings.Contains(active[0].EvidenceJSON, "grok-old") {
		t.Fatalf("xAI cooldown carried stale evidence: %s", active[0].EvidenceJSON)
	}

	worker.enableDue(ctx, now.Add(24*time.Hour+time.Second))
	if disabled || len(patches) != 2 || patches[1] {
		t.Fatalf("recovery state=%v patches=%#v", disabled, patches)
	}
}

func TestRateLimitAutoDisableWorkerRecoversXAICooldownWithoutTouchingManualDisable(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	type authState struct {
		disabled bool
		patches  int
	}
	states := map[string]*authState{
		"xai-owned.json":  {disabled: true},
		"xai-manual.json": {disabled: true},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-management-key" {
			http.Error(w, "missing auth", http.StatusUnauthorized)
			return
		}
		switch {
		case r.URL.Path == "/v8/management/credentials" && r.Method == http.MethodGet:
			files := []map[string]any{}
			for name, state := range states {
				files = append(files, map[string]any{"id": name, "name": name, "authIndex": name, "provider": "xai", "disabled": state.disabled})
			}
			_ = json.NewEncoder(w).Encode(files)
		case r.URL.Path == "/v8/management/credentials/status" && r.Method == http.MethodPatch:
			var item struct {
				Name     string `json:"name"`
				Disabled bool   `json:"disabled"`
			}
			if err := json.NewDecoder(r.Body).Decode(&item); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			state := states[item.Name]
			state.disabled = item.Disabled
			state.patches++
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ctx := context.Background()
	now := time.Now()
	for _, cooldown := range []store.QuotaCooldownUpsert{
		{AuthFileName: "xai-owned.json", AuthIndex: "xai-owned.json", Provider: "xai", RecoverAtMS: now.Add(-time.Minute).UnixMilli(), Owner: model.QuotaCooldownOwnerXAIFreeUsage, EventHash: "owned", PreDisabledState: false, DisabledAtMS: now.Add(-25 * time.Hour).UnixMilli()},
		{AuthFileName: "xai-manual.json", AuthIndex: "xai-manual.json", Provider: "xai", RecoverAtMS: now.Add(-time.Minute).UnixMilli(), Owner: model.QuotaCooldownOwnerXAIFreeUsage, EventHash: "manual", PreDisabledState: true, DisabledAtMS: now.Add(-25 * time.Hour).UnixMilli()},
	} {
		if _, err := st.UpsertQuotaCooldown(ctx, cooldown); err != nil {
			t.Fatalf("upsert cooldown: %v", err)
		}
	}

	worker := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{CPAUpstreamURL: server.URL, ManagementKey: "test-management-key"})
	worker.enableDue(ctx, now)

	if states["xai-owned.json"].disabled || states["xai-owned.json"].patches != 1 {
		t.Fatalf("CPAMP-owned state = %#v, want enabled once", states["xai-owned.json"])
	}
	if !states["xai-manual.json"].disabled || states["xai-manual.json"].patches != 0 {
		t.Fatalf("manual state = %#v, want untouched disabled", states["xai-manual.json"])
	}
}

func TestRateLimitAutoDisableWorkerRollsBackEnableWhenRecoveryPersistenceFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.sqlite")
	st, err := store.Open(path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	baseRepository := st.QuotaCooldowns
	st.QuotaCooldowns = &failMarkRecoveredQuotaCooldownRepository{
		Repository: baseRepository,
		remaining:  1,
		err:        errors.New("forced recovered marker failure"),
	}

	disabled := true
	patches := make([]bool, 0, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v8/management/credentials" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id":         "runtime-auth-1",
				"name":       "shared.json",
				"auth_index": "auth-1",
				"provider":   "codex",
				"account":    "user@example.com",
				"account_id": "workspace-1",
				"disabled":   disabled,
			}})
		case r.URL.Path == "/v8/management/credentials/status" && r.Method == http.MethodPatch:
			var payload struct {
				Disabled bool `json:"disabled"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			disabled = payload.Disabled
			patches = append(patches, payload.Disabled)
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ctx := context.Background()
	now := time.Now()
	seeded, err := st.UpsertQuotaCooldown(ctx, store.QuotaCooldownUpsert{
		AuthFileName:     "shared.json",
		AuthIndex:        "auth-1",
		AccountSnapshot:  "user@example.com",
		Provider:         "codex",
		EvidenceJSON:     codexCooldownIdentityEvidenceJSON("workspace-1", "user@example.com"),
		RecoverAtMS:      now.Add(-time.Minute).UnixMilli(),
		Owner:            model.QuotaCooldownOwnerUsage429,
		EventHash:        "recovery-persistence-failure",
		PreDisabledState: false,
		DisabledAtMS:     now.Add(-time.Hour).UnixMilli(),
	})
	if err != nil {
		t.Fatalf("upsert cooldown: %v", err)
	}

	worker := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "test-management-key",
	})
	worker.enableDue(ctx, now)

	if !disabled || len(patches) != 2 || patches[0] || !patches[1] {
		t.Fatalf("disabled=%v patches=%v, want enable followed by rollback disable", disabled, patches)
	}
	// The generation that issued the enable is retired, not kept active: after the
	// marker failure the row must never regain automatic enable authority.
	status, reason, _ := readQuotaCooldownRow(t, path, seeded.ID)
	if status != model.QuotaCooldownStatusSkipped {
		t.Fatalf("cooldown status = %q, want %q", status, model.QuotaCooldownStatusSkipped)
	}
	if !strings.Contains(reason, "recovery marker persistence failed") {
		t.Fatalf("cooldown reason = %q, want recovery marker failure evidence", reason)
	}
	active, err := st.QuotaCooldowns.ListActive(ctx)
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	if len(active) != 0 {
		t.Fatalf("active cooldowns = %#v, want none after a failed recovery marker", active)
	}
	worker.enableDue(ctx, now.Add(2*time.Hour))
	worker.enableDue(ctx, now.Add(4*time.Hour))
	if len(patches) != 2 {
		t.Fatalf("patches = %v, want no further enable after the marker failure", patches)
	}
}

func TestRateLimitAutoDisableWorkerPersistsAndRecoversAfterRestart(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	var mu sync.Mutex
	disabled := false
	type action struct {
		Name     string `json:"name"`
		Disabled bool   `json:"disabled"`
	}
	actions := make([]action, 0)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-management-key" {
			http.Error(w, "missing auth", http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/v8/management/credentials" && r.URL.Path != "/v8/management/credentials/status" {
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet:
			mu.Lock()
			currentDisabled := disabled
			mu.Unlock()
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id":         "runtime-codex-auth-1",
				"name":       "codex-auth.json",
				"authIndex":  "auth-1",
				"provider":   "codex",
				"account":    "user@example.com",
				"account_id": "workspace-1",
				"disabled":   currentDisabled,
			}})
		case http.MethodPatch:
			if r.URL.Path != "/v8/management/credentials/status" {
				http.NotFound(w, r)
				return
			}
			var item action
			if err := json.NewDecoder(r.Body).Decode(&item); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			disabled = item.Disabled
			actions = append(actions, item)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ctx := context.Background()
	worker := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{CPAUpstreamURL: server.URL, ManagementKey: "test-management-key"})
	worker.handleCandidate(ctx, quotaAutoDisableCandidate{
		BaseURL:         server.URL,
		ManagementKey:   "test-management-key",
		FileName:        "codex-auth.json",
		AuthIndex:       "auth-1",
		DisplayAccount:  "user@example.com",
		AccountSnapshot: "user@example.com",
		AccountID:       "workspace-1",
		Provider:        "codex",
		ResetAt:         time.Now().Add(time.Minute),
		EventHash:       "evt-quota",
	})

	mu.Lock()
	if len(actions) != 1 || actions[0].Name != "runtime-codex-auth-1" || !actions[0].Disabled || !disabled {
		t.Fatalf("disable actions = %#v disabled=%v", actions, disabled)
	}
	mu.Unlock()
	active, err := st.QuotaCooldowns.ListActive(ctx)
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	if len(active) != 1 {
		t.Fatalf("active cooldowns = %#v", active)
	}
	if active[0].Owner != model.QuotaCooldownOwnerUsage429 || active[0].PreDisabledState {
		t.Fatalf("cooldown ownership = %#v", active[0])
	}

	// Simulate a process restart: a fresh worker recovers from the persisted record.
	restarted := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{CPAUpstreamURL: server.URL, ManagementKey: "test-management-key"})
	restarted.enableDue(ctx, time.Now().Add(2*time.Minute))

	mu.Lock()
	defer mu.Unlock()
	if len(actions) != 2 {
		t.Fatalf("actions = %#v, want disable and enable", actions)
	}
	if actions[1].Name != "runtime-codex-auth-1" || actions[1].Disabled || disabled {
		t.Fatalf("enable action = %#v disabled=%v", actions[1], disabled)
	}
}

func TestRateLimitAutoDisableWorkerStartsNewCycleAfterExternalEnable(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ctx := context.Background()
	now := time.Now()
	old, err := st.UpsertQuotaCooldown(ctx, store.QuotaCooldownUpsert{
		AuthFileName:    "codex-auth.json",
		AuthIndex:       "auth-1",
		AccountSnapshot: "user@example.com",
		Provider:        "codex",
		EvidenceJSON:    codexCooldownIdentityEvidenceJSON("workspace-1", "user@example.com"),
		ReasonCode:      "weekly_limit",
		WindowKind:      "weekly",
		RecoverAtMS:     now.Add(7 * 24 * time.Hour).UnixMilli(),
		Owner:           model.QuotaCooldownOwnerUsage429,
		EventHash:       "evt-old-weekly",
		DisabledAtMS:    now.Add(-time.Hour).UnixMilli(),
	})
	if err != nil {
		t.Fatalf("seed stale cooldown: %v", err)
	}

	var mu sync.Mutex
	disabled := false
	patchStates := make([]bool, 0, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v8/management/credentials" && r.Method == http.MethodGet:
			mu.Lock()
			currentDisabled := disabled
			mu.Unlock()
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id":         "runtime-auth-1",
				"name":       "codex-auth.json",
				"auth_index": "auth-1",
				"provider":   "codex",
				"account":    "user@example.com",
				"account_id": "workspace-1",
				"disabled":   currentDisabled,
			}})
		case r.URL.Path == "/v8/management/credentials/status" && r.Method == http.MethodPatch:
			var payload struct {
				Disabled bool `json:"disabled"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			disabled = payload.Disabled
			patchStates = append(patchStates, payload.Disabled)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	newResetAt := now.Add(5 * time.Hour)
	worker := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	})
	candidate := quotaAutoDisableCandidate{
		BaseURL:         server.URL,
		ManagementKey:   "mgmt",
		FileName:        "codex-auth.json",
		AuthIndex:       "auth-1",
		DisplayAccount:  "user@example.com",
		AccountSnapshot: "user@example.com",
		AccountID:       "workspace-1",
		Provider:        "codex",
		ReasonCode:      quotaReasonCodexUsageLimit,
		WindowKind:      "five_hour",
		ResetAt:         newResetAt,
		EventHash:       "evt-new-five-hour",
	}
	worker.handleCandidate(ctx, candidate)

	mu.Lock()
	statesAfterDisable := append([]bool(nil), patchStates...)
	disabledAfterDisable := disabled
	mu.Unlock()
	if len(statesAfterDisable) != 1 || !statesAfterDisable[0] || !disabledAfterDisable {
		t.Fatalf("patch states = %#v disabled=%v, want one disable", statesAfterDisable, disabledAfterDisable)
	}
	active, err := st.QuotaCooldowns.ListActive(ctx)
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	if len(active) != 1 {
		t.Fatalf("active cooldowns = %#v, want one new cycle", active)
	}
	if active[0].ID == old.ID || active[0].RecoverAtMS != newResetAt.UnixMilli() || active[0].WindowKind != "five_hour" || active[0].EventHash != "evt-new-five-hour" {
		t.Fatalf("active cooldown = %#v, old = %#v", active[0], old)
	}
	newCycleID := active[0].ID

	worker.handleCandidate(ctx, candidate)
	mu.Lock()
	statesAfterRepeat := append([]bool(nil), patchStates...)
	mu.Unlock()
	if len(statesAfterRepeat) != 1 {
		t.Fatalf("patch states after repeated event = %#v, want no second disable", statesAfterRepeat)
	}
	active, err = st.QuotaCooldowns.ListActive(ctx)
	if err != nil {
		t.Fatalf("list active cooldowns after repeated event: %v", err)
	}
	if len(active) != 1 || active[0].ID != newCycleID {
		t.Fatalf("active cooldowns after repeated event = %#v, want cycle %d", active, newCycleID)
	}

	worker.enableDue(ctx, newResetAt.Add(time.Second))
	mu.Lock()
	statesAfterRecovery := append([]bool(nil), patchStates...)
	disabledAfterRecovery := disabled
	mu.Unlock()
	if len(statesAfterRecovery) != 2 || statesAfterRecovery[1] || disabledAfterRecovery {
		t.Fatalf("patch states = %#v disabled=%v, want disable then enable", statesAfterRecovery, disabledAfterRecovery)
	}
	active, err = st.QuotaCooldowns.ListActive(ctx)
	if err != nil {
		t.Fatalf("list active cooldowns after recovery: %v", err)
	}
	if len(active) != 0 {
		t.Fatalf("active cooldowns after recovery = %#v, want none", active)
	}
}

func TestRateLimitAutoDisableWorkerSkipsSameNameCredentialWithoutAuthIndex(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	patchCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v8/management/credentials" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": "runtime-first", "name": "shared.json", "provider": "codex", "account": "first@example.com", "disabled": false},
				{"id": "runtime-second", "name": "shared.json", "provider": "codex", "account": "second@example.com", "disabled": false},
			})
		case r.URL.Path == "/v8/management/credentials/status" && r.Method == http.MethodPatch:
			patchCalls++
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	NewRateLimitAutoDisableWorker(st).handleCandidate(context.Background(), quotaAutoDisableCandidate{
		BaseURL:         server.URL,
		ManagementKey:   "mgmt",
		FileName:        "shared.json",
		DisplayAccount:  "second@example.com",
		AccountSnapshot: "second@example.com",
		Provider:        "codex",
		ResetAt:         time.Now().Add(time.Hour),
		EventHash:       "evt-no-auth-index",
	})

	if patchCalls != 0 {
		t.Fatalf("patch calls = %d, want 0", patchCalls)
	}
	active, err := st.QuotaCooldowns.ListActive(context.Background())
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	if len(active) != 0 {
		t.Fatalf("active cooldowns = %#v, want none", active)
	}
}

func waitForWorkerTest(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition was not met before deadline")
}

type failMarkRecoveredQuotaCooldownRepository struct {
	quotacooldownrepo.Repository
	remaining int
	err       error
}

func (r *failMarkRecoveredQuotaCooldownRepository) MarkRecovered(ctx context.Context, id int64, expectedUpdatedAtMS int64, recoveredAtMS int64) error {
	if r.remaining > 0 {
		r.remaining--
		return r.err
	}
	return r.Repository.MarkRecovered(ctx, id, expectedUpdatedAtMS, recoveredAtMS)
}

func (r *failMarkRecoveredQuotaCooldownRepository) MarkClaimedRecovered(ctx context.Context, id int64, claimedUpdatedAtMS int64, recoveredAtMS int64) error {
	if r.remaining > 0 {
		r.remaining--
		return r.err
	}
	return r.Repository.MarkClaimedRecovered(ctx, id, claimedUpdatedAtMS, recoveredAtMS)
}

type quotaEnableFixture struct {
	name      string
	owner     string
	provider  string
	fileName  string
	authIndex string
	account   string
	accountID string
	evidence  string
}

func quotaEnableFixtures() []quotaEnableFixture {
	return []quotaEnableFixture{
		{
			name: "usage429", owner: model.QuotaCooldownOwnerUsage429, provider: "codex",
			fileName: "codex-auth.json", authIndex: "auth-1",
			account: "alice@example.com", accountID: "workspace-1",
			evidence: codexCooldownIdentityEvidenceJSON("workspace-1", "alice@example.com"),
		},
		{
			name: "xai-free-usage", owner: model.QuotaCooldownOwnerXAIFreeUsage, provider: "xai",
			fileName: "xai-auth.json", authIndex: "auth-xai-1",
		},
	}
}

func (f quotaEnableFixture) authFilePayload(disabled bool) map[string]any {
	file := map[string]any{
		"id":         "runtime-" + f.authIndex,
		"name":       f.fileName,
		"auth_index": f.authIndex,
		"provider":   f.provider,
		"disabled":   disabled,
	}
	if f.account != "" {
		file["account"] = f.account
	}
	if f.accountID != "" {
		file["account_id"] = f.accountID
	}
	return file
}

func seedDueQuotaCooldown(t *testing.T, st *store.Store, fixture quotaEnableFixture, eventHash string) store.QuotaCooldown {
	t.Helper()
	now := time.Now()
	seeded, err := st.UpsertQuotaCooldown(context.Background(), store.QuotaCooldownUpsert{
		AuthFileName:     fixture.fileName,
		AuthIndex:        fixture.authIndex,
		AccountSnapshot:  fixture.account,
		Provider:         fixture.provider,
		EvidenceJSON:     fixture.evidence,
		RecoverAtMS:      now.Add(-time.Minute).UnixMilli(),
		Owner:            fixture.owner,
		EventHash:        eventHash,
		PreDisabledState: false,
		DisabledAtMS:     now.Add(-2 * time.Minute).UnixMilli(),
	})
	if err != nil {
		t.Fatalf("seed cooldown: %v", err)
	}
	return seeded
}

// TestRateLimitAutoDisableWorkerRetiresEnableWhoseResponseWasLost covers the
// case where CPA applied the enable PATCH but the caller never learned it: the
// connection dropped after the request was sent, the 2xx body did not confirm
// success, or a gateway answered 5xx. None of these proves the credential was
// not enabled, so the generation that issued the request must never enable the
// credential again.
func TestRateLimitAutoDisableWorkerRetiresEnableWhoseResponseWasLost(t *testing.T) {
	for _, fixture := range quotaEnableFixtures() {
		for _, mode := range []string{"connection-closed", "unconfirmed-body", "gateway-5xx"} {
			t.Run(fixture.name+"/"+mode, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "usage.sqlite")
				st, err := store.Open(path)
				if err != nil {
					t.Fatalf("open store: %v", err)
				}
				defer st.Close()

				var mu sync.Mutex
				disabled := true
				patches := make([]bool, 0, 2)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch {
					case r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials":
						mu.Lock()
						current := disabled
						mu.Unlock()
						_ = json.NewEncoder(w).Encode([]map[string]any{fixture.authFilePayload(current)})
					case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/credentials/status":
						var payload struct {
							Disabled bool `json:"disabled"`
						}
						if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
							http.Error(w, err.Error(), http.StatusBadRequest)
							return
						}
						// CPA applies the request before the caller loses the answer.
						mu.Lock()
						disabled = payload.Disabled
						patches = append(patches, payload.Disabled)
						mu.Unlock()
						switch mode {
						case "connection-closed":
							hijacker, ok := w.(http.Hijacker)
							if !ok {
								t.Error("response writer does not support hijacking")
								return
							}
							conn, _, err := hijacker.Hijack()
							if err != nil {
								t.Errorf("hijack connection: %v", err)
								return
							}
							_ = conn.Close()
						case "unconfirmed-body":
							w.WriteHeader(http.StatusOK)
							_, _ = w.Write([]byte(`{"message":"accepted"}`))
						case "gateway-5xx":
							w.WriteHeader(http.StatusBadGateway)
							_, _ = w.Write([]byte(`{"error":"bad gateway"}`))
						}
					default:
						http.NotFound(w, r)
					}
				}))
				defer server.Close()

				ctx := context.Background()
				now := time.Now()
				seeded := seedDueQuotaCooldown(t, st, fixture, "evt-lost-enable-"+mode)
				worker := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
					CPAUpstreamURL: server.URL,
					ManagementKey:  "mgmt",
				})
				worker.enableDue(ctx, now)

				mu.Lock()
				firstPatches := append([]bool(nil), patches...)
				firstDisabled := disabled
				mu.Unlock()
				if len(firstPatches) != 1 || firstPatches[0] {
					t.Fatalf("patches = %v, want exactly the enable request", firstPatches)
				}
				if firstDisabled {
					t.Fatal("fake CPA did not apply the enable whose response was lost")
				}
				// A human disables the credential again before the cooldown is due.
				mu.Lock()
				disabled = true
				mu.Unlock()

				followUp := context.Background()
				worker.enableDue(followUp, now.Add(2*time.Hour))
				worker.enableDue(followUp, now.Add(4*time.Hour))
				if fixture.provider == "codex" {
					recovered, recoverErr := worker.RecoverOwnedCooldown(
						followUp, fixture.fileName, fixture.authIndex, "codex",
						&model.QuotaCooldownRecoveryExpectation{ID: seeded.ID, UpdatedAtMS: seeded.UpdatedAtMS},
					)
					if recoverErr != nil {
						t.Fatalf("retry with the old generation: %v", recoverErr)
					}
					if recovered {
						t.Fatal("old generation recovered a cooldown whose enable response was lost")
					}
				}

				mu.Lock()
				finalPatches := append([]bool(nil), patches...)
				finalDisabled := disabled
				mu.Unlock()
				if len(finalPatches) != 1 {
					t.Fatalf("patches = %v, want no second enable request", finalPatches)
				}
				if !finalDisabled {
					t.Fatal("credential ended enabled; the manual disable was overridden")
				}
				status, reason, _ := readQuotaCooldownRow(t, path, seeded.ID)
				if status != model.QuotaCooldownStatusSkipped {
					t.Fatalf("cooldown status = %q, want %q", status, model.QuotaCooldownStatusSkipped)
				}
				if !strings.Contains(reason, "manual verification required") {
					t.Fatalf("cooldown reason = %q, want the manual verification marker", reason)
				}
				active, err := st.QuotaCooldowns.ListActive(ctx)
				if err != nil {
					t.Fatalf("list active cooldowns: %v", err)
				}
				if len(active) != 0 {
					t.Fatalf("active cooldowns = %#v, want the lost-response generation retired", active)
				}
			})
		}
	}
}

func TestRateLimitAutoDisableWorkerRetriesEnableRejectedByCPA(t *testing.T) {
	for _, fixture := range quotaEnableFixtures() {
		t.Run(fixture.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "usage.sqlite")
			st, err := store.Open(path)
			if err != nil {
				t.Fatalf("open store: %v", err)
			}
			defer st.Close()

			var mu sync.Mutex
			disabled := true
			attempts := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials":
					mu.Lock()
					current := disabled
					mu.Unlock()
					_ = json.NewEncoder(w).Encode([]map[string]any{fixture.authFilePayload(current)})
				case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/credentials/status":
					var payload struct {
						Disabled bool `json:"disabled"`
					}
					if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
						http.Error(w, err.Error(), http.StatusBadRequest)
						return
					}
					mu.Lock()
					attempts++
					first := attempts == 1
					if !first {
						disabled = payload.Disabled
					}
					mu.Unlock()
					if first {
						// A definite CPA rejection: nothing was applied.
						w.WriteHeader(http.StatusForbidden)
						_, _ = w.Write([]byte(`{"error":"credential is locked by policy"}`))
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			ctx := context.Background()
			now := time.Now()
			seeded := seedDueQuotaCooldown(t, st, fixture, "evt-rejected-enable")
			worker := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
				CPAUpstreamURL: server.URL,
				ManagementKey:  "mgmt",
			})
			worker.enableDue(ctx, now)

			mu.Lock()
			firstAttempts := attempts
			firstDisabled := disabled
			mu.Unlock()
			if firstAttempts != 1 {
				t.Fatalf("patch attempts = %d, want 1", firstAttempts)
			}
			if !firstDisabled {
				t.Fatal("rejected enable changed the credential")
			}
			status, lastError, _ := readQuotaCooldownRow(t, path, seeded.ID)
			if status != model.QuotaCooldownStatusActive {
				t.Fatalf("cooldown status = %q, want %q for a definite rejection", status, model.QuotaCooldownStatusActive)
			}
			if !strings.Contains(lastError, "credential is locked by policy") {
				t.Fatalf("cooldown last_error = %q, want the CPA rejection", lastError)
			}

			worker.enableDue(ctx, now.Add(time.Minute))

			mu.Lock()
			finalAttempts := attempts
			finalDisabled := disabled
			mu.Unlock()
			if finalAttempts != 2 {
				t.Fatalf("patch attempts = %d, want a retry after a definite rejection", finalAttempts)
			}
			if finalDisabled {
				t.Fatal("retried enable did not enable the credential")
			}
			status, _, _ = readQuotaCooldownRow(t, path, seeded.ID)
			if status != model.QuotaCooldownStatusRecovered {
				t.Fatalf("cooldown status = %q, want %q after the retry succeeded", status, model.QuotaCooldownStatusRecovered)
			}
		})
	}
}

type supersedingReopenQuotaCooldownRepository struct {
	quotacooldownrepo.Repository
	prepare func() error
	once    sync.Once
}

// ReopenClaim inserts another writer's active generation for the same
// credential just before delegating, reproducing the window between the
// worker's newer-generation check and its reopen of a rejected enable.
func (r *supersedingReopenQuotaCooldownRepository) ReopenClaim(ctx context.Context, id int64, claimedUpdatedAtMS int64, reason string) error {
	r.once.Do(func() {
		if r.prepare != nil {
			_ = r.prepare()
		}
	})
	return r.Repository.ReopenClaim(ctx, id, claimedUpdatedAtMS, reason)
}

// TestRateLimitAutoDisableWorkerKeepsSupersededClaimSkipped covers a second
// writer recording newer active cooldown evidence for the same credential
// after the worker checked for newer generations but before it reopened a
// rejected enable. The claimed generation must stay skipped with a reason that
// names the superseding owner instead of becoming a second active owner.
func TestRateLimitAutoDisableWorkerKeepsSupersededClaimSkipped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.sqlite")
	st, err := store.Open(path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	otherWriter, err := store.Open(path)
	if err != nil {
		t.Fatalf("open second store: %v", err)
	}
	defer otherWriter.Close()

	fixture := quotaEnableFixtures()[0]
	var mu sync.Mutex
	disabled := true
	patches := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials":
			mu.Lock()
			current := disabled
			mu.Unlock()
			_ = json.NewEncoder(w).Encode([]map[string]any{fixture.authFilePayload(current)})
		case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/credentials/status":
			mu.Lock()
			patches++
			mu.Unlock()
			// A definite CPA rejection: nothing was applied.
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"credential is locked by policy"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ctx := context.Background()
	now := time.Now()
	seeded := seedDueQuotaCooldown(t, st, fixture, "evt-superseded-claim")
	var sibling store.QuotaCooldown
	var siblingErr error
	st.QuotaCooldowns = &supersedingReopenQuotaCooldownRepository{
		Repository: st.QuotaCooldowns,
		prepare: func() error {
			sibling, siblingErr = otherWriter.UpsertQuotaCooldown(context.Background(), store.QuotaCooldownUpsert{
				AuthFileName:     fixture.fileName,
				AuthIndex:        fixture.authIndex,
				AccountSnapshot:  fixture.account,
				Provider:         fixture.provider,
				EvidenceJSON:     fixture.evidence,
				RecoverAtMS:      now.Add(time.Hour).UnixMilli(),
				Owner:            fixture.owner,
				EventHash:        "evt-superseding-evidence",
				PreDisabledState: false,
				DisabledAtMS:     now.Add(-time.Minute).UnixMilli(),
			})
			return siblingErr
		},
	}
	worker := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	})
	worker.enableDue(ctx, now)

	if siblingErr != nil {
		t.Fatalf("record superseding cooldown evidence: %v", siblingErr)
	}
	if sibling.ID == 0 || sibling.ID == seeded.ID {
		t.Fatalf("superseding evidence did not take its own generation: seeded=%+v sibling=%+v", seeded, sibling)
	}
	mu.Lock()
	gotPatches := patches
	gotDisabled := disabled
	mu.Unlock()
	if gotPatches != 1 {
		t.Fatalf("patch attempts = %d, want 1", gotPatches)
	}
	if !gotDisabled {
		t.Fatal("rejected enable changed the credential")
	}
	owners, err := st.QuotaCooldowns.ListActive(ctx)
	if err != nil {
		t.Fatalf("list active cooldowns: %v", err)
	}
	if len(owners) != 1 || owners[0].ID != sibling.ID {
		t.Fatalf("active cooldowns = %#v, want only the superseding generation %d", owners, sibling.ID)
	}
	status, reason, updatedAtMS := readQuotaCooldownRow(t, path, seeded.ID)
	if status != model.QuotaCooldownStatusSkipped {
		t.Fatalf("claimed cooldown status = %q, want %q", status, model.QuotaCooldownStatusSkipped)
	}
	if !strings.Contains(reason, "superseded by a newer active cooldown") {
		t.Fatalf("claimed cooldown reason = %q, want the superseded reason", reason)
	}
	if updatedAtMS <= seeded.UpdatedAtMS {
		t.Fatalf("claimed cooldown generation = %d, want it advanced past %d", updatedAtMS, seeded.UpdatedAtMS)
	}
	siblingStatus, siblingReason, siblingUpdatedAtMS := readQuotaCooldownRow(t, path, sibling.ID)
	if siblingStatus != model.QuotaCooldownStatusActive || siblingReason != "" || siblingUpdatedAtMS != sibling.UpdatedAtMS {
		t.Fatalf("superseding cooldown = (%q, %q, %d), want the untouched active generation (%d)", siblingStatus, siblingReason, siblingUpdatedAtMS, sibling.UpdatedAtMS)
	}
}

// TestRateLimitAutoDisableWorkerKeepsNewerEvidenceOnUnconfirmedEnable covers a
// second database writer recording newer quota evidence for the same credential
// between the enable request and its verification. The newer generation owns the
// credential, stays untouched, and the stale enable is compensated.
func TestRateLimitAutoDisableWorkerKeepsNewerEvidenceOnUnconfirmedEnable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.sqlite")
	st, err := store.Open(path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	otherWriter, err := store.Open(path)
	if err != nil {
		t.Fatalf("open second store: %v", err)
	}
	defer otherWriter.Close()

	fixture := quotaEnableFixtures()[0]
	upsert := store.QuotaCooldownUpsert{
		AuthFileName:     fixture.fileName,
		AuthIndex:        fixture.authIndex,
		AccountSnapshot:  fixture.account,
		Provider:         fixture.provider,
		EvidenceJSON:     fixture.evidence,
		RecoverAtMS:      time.Now().Add(time.Hour).UnixMilli(),
		Owner:            fixture.owner,
		EventHash:        "evt-newer-evidence",
		PreDisabledState: false,
		DisabledAtMS:     time.Now().Add(-time.Minute).UnixMilli(),
	}

	var mu sync.Mutex
	disabled := true
	patched := false
	verifyFailures := 0
	patches := make([]bool, 0, 2)
	var newer store.QuotaCooldown
	var newerErr error
	var advanceOnce sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials":
			mu.Lock()
			alreadyPatched := patched
			// The verification read right after the enable fails once; later
			// reads (the compensating revalidation) succeed.
			failOnce := alreadyPatched && verifyFailures == 0
			if failOnce {
				verifyFailures++
			}
			current := disabled
			mu.Unlock()
			if failOnce {
				http.Error(w, "verification unavailable", http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{fixture.authFilePayload(current)})
		case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/credentials/status":
			var payload struct {
				Disabled bool `json:"disabled"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			disabled = payload.Disabled
			patched = true
			patches = append(patches, payload.Disabled)
			mu.Unlock()
			// Newer quota evidence from another writer lands after the enable
			// request and before its verification.
			advanceOnce.Do(func() {
				newer, newerErr = otherWriter.UpsertQuotaCooldown(context.Background(), upsert)
			})
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ctx := context.Background()
	seeded := seedDueQuotaCooldown(t, st, fixture, "evt-unconfirmed-old")
	worker := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	})
	recovered, err := worker.RecoverOwnedCooldown(ctx, fixture.fileName, fixture.authIndex, "codex", &model.QuotaCooldownRecoveryExpectation{ID: seeded.ID, UpdatedAtMS: seeded.UpdatedAtMS})
	if recovered {
		t.Fatal("old writer recovered a generation that newer evidence owns")
	}
	if newerErr != nil {
		t.Fatalf("record newer evidence: %v", newerErr)
	}
	if newer.ID == 0 || newer.UpdatedAtMS <= seeded.UpdatedAtMS {
		t.Fatalf("newer evidence did not take over the credential: old=%+v new=%+v", seeded, newer)
	}
	mu.Lock()
	gotDisabled := disabled
	mu.Unlock()
	if !gotDisabled {
		t.Fatal("credential ended enabled although newer quota evidence owns it")
	}
	newerStatus, newerReason, newerUpdatedAtMS := readQuotaCooldownRow(t, path, newer.ID)
	if newerStatus != model.QuotaCooldownStatusActive {
		t.Fatalf("newer cooldown status = %q, want %q", newerStatus, model.QuotaCooldownStatusActive)
	}
	if newerUpdatedAtMS != newer.UpdatedAtMS || newerReason != "" {
		t.Fatalf("newer generation was modified: updated_at=%d last_error=%q want updated_at=%d last_error=\"\"", newerUpdatedAtMS, newerReason, newer.UpdatedAtMS)
	}
	mu.Lock()
	gotPatches := append([]bool(nil), patches...)
	mu.Unlock()
	if len(gotPatches) != 2 || gotPatches[0] || !gotPatches[1] {
		t.Fatalf("patches = %v, want enable followed by compensating disable", gotPatches)
	}
	retiredStatus, retiredReason, _ := readQuotaCooldownRow(t, path, seeded.ID)
	if retiredStatus != model.QuotaCooldownStatusSkipped || !strings.Contains(retiredReason, "manual verification required") {
		t.Fatalf("retired cooldown status=%q reason=%q, want a terminal generation", retiredStatus, retiredReason)
	}
	// A later tick before the newer generation is due must not enable anything.
	worker.enableDue(ctx, time.Now().Add(30*time.Minute))
	mu.Lock()
	gotPatches = append([]bool(nil), patches...)
	mu.Unlock()
	if len(gotPatches) != 2 {
		t.Fatalf("patches = %v, want no enable from the retired generation", gotPatches)
	}
	if err == nil || !strings.Contains(err.Error(), "generation conflict") {
		t.Fatalf("recovery error = %v, want a generation conflict", err)
	}
}

// TestRateLimitAutoDisableWorkerKeepsNewerIndexedEvidenceOverLegacyClaim covers
// a second writer recording newer quota evidence for the same physical
// credential under its auth_index while this worker holds the claim of the
// legacy empty-index row. UpsertActive resolves both row shapes to one
// credential, so the newer indexed generation must own it before a stale enable
// is confirmed.
func TestRateLimitAutoDisableWorkerKeepsNewerIndexedEvidenceOverLegacyClaim(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.sqlite")
	st, err := store.Open(path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	otherWriter, err := store.Open(path)
	if err != nil {
		t.Fatalf("open second store: %v", err)
	}
	defer otherWriter.Close()

	fixture := quotaEnableFixture{
		name: "xai-legacy", owner: model.QuotaCooldownOwnerXAIFreeUsage, provider: "xai",
		fileName: "xai-auth.json", account: "alice@example.com",
	}
	var mu sync.Mutex
	disabled := true
	patches := make([]bool, 0, 2)
	var indexed store.QuotaCooldown
	var indexedErr error
	var recordOnce sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials":
			mu.Lock()
			current := disabled
			mu.Unlock()
			_ = json.NewEncoder(w).Encode([]map[string]any{fixture.authFilePayload(current)})
		case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/credentials/status":
			var payload struct {
				Disabled bool `json:"disabled"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			disabled = payload.Disabled
			patches = append(patches, payload.Disabled)
			mu.Unlock()
			// The second writer records newer evidence for the same credential
			// under its auth_index right after this worker claimed the legacy
			// row, so the claim and the newer generation coexist.
			recordOnce.Do(func() {
				indexed, indexedErr = otherWriter.UpsertQuotaCooldown(context.Background(), store.QuotaCooldownUpsert{
					AuthFileName:     fixture.fileName,
					AuthIndex:        "auth-xai-1",
					AccountSnapshot:  fixture.account,
					Provider:         fixture.provider,
					RecoverAtMS:      time.Now().Add(time.Hour).UnixMilli(),
					Owner:            fixture.owner,
					EventHash:        "evt-newer-indexed-evidence",
					PreDisabledState: false,
					DisabledAtMS:     time.Now().Add(-time.Minute).UnixMilli(),
				})
			})
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ctx := context.Background()
	now := time.Now()
	seeded := seedDueQuotaCooldown(t, st, fixture, "evt-legacy-claim")
	worker := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	})
	worker.enableDue(ctx, now)

	if indexedErr != nil {
		t.Fatalf("record newer indexed evidence: %v", indexedErr)
	}
	if indexed.ID == 0 || indexed.ID == seeded.ID {
		t.Fatalf("newer indexed evidence did not take its own generation: seeded=%+v indexed=%+v", seeded, indexed)
	}
	mu.Lock()
	gotDisabled := disabled
	gotPatches := append([]bool(nil), patches...)
	mu.Unlock()
	if !gotDisabled {
		t.Fatal("credential ended enabled although newer indexed evidence owns it")
	}
	if len(gotPatches) != 2 || gotPatches[0] || !gotPatches[1] {
		t.Fatalf("patches = %v, want enable followed by compensating disable", gotPatches)
	}
	status, reason, updatedAtMS := readQuotaCooldownRow(t, path, seeded.ID)
	if status != model.QuotaCooldownStatusSkipped {
		t.Fatalf("claimed cooldown status = %q, want %q", status, model.QuotaCooldownStatusSkipped)
	}
	if !strings.Contains(reason, "newer cooldown generation") {
		t.Fatalf("claimed cooldown reason = %q, want the superseding generation reason", reason)
	}
	if updatedAtMS <= seeded.UpdatedAtMS {
		t.Fatalf("claimed cooldown generation = %d, want it advanced past %d", updatedAtMS, seeded.UpdatedAtMS)
	}
	indexedStatus, indexedReason, indexedUpdatedAtMS := readQuotaCooldownRow(t, path, indexed.ID)
	if indexedStatus != model.QuotaCooldownStatusActive || indexedReason != "" || indexedUpdatedAtMS != indexed.UpdatedAtMS {
		t.Fatalf("newer indexed cooldown = (%q, %q, %d), want the untouched active generation (%d)", indexedStatus, indexedReason, indexedUpdatedAtMS, indexed.UpdatedAtMS)
	}
	// A later tick before the newer generation is due must not enable anything.
	worker.enableDue(ctx, now.Add(30*time.Minute))
	mu.Lock()
	gotPatches = append([]bool(nil), patches...)
	mu.Unlock()
	if len(gotPatches) != 2 {
		t.Fatalf("patches = %v, want no enable from the retired legacy generation", gotPatches)
	}
}

// TestRateLimitAutoDisableWorkerKeepsCooldownOnAnotherAuthFileOutOfRecovery
// covers two credential files that share a provider and account snapshot. The
// fallback identity cannot tell them apart, but a cooldown recorded for the
// sibling file neither owns this credential nor is due. The claimed generation
// must recover instead of being retired by the sibling and disabled again.
func TestRateLimitAutoDisableWorkerKeepsCooldownOnAnotherAuthFileOutOfRecovery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.sqlite")
	st, err := store.Open(path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	claimedFixture := quotaEnableFixture{
		name: "xai-legacy", owner: model.QuotaCooldownOwnerXAIFreeUsage, provider: "xai",
		fileName: "xai-a.json", account: "alice@example.com",
	}
	siblingFixture := quotaEnableFixture{
		name: "xai-indexed", owner: model.QuotaCooldownOwnerXAIFreeUsage, provider: "xai",
		fileName: "xai-b.json", authIndex: "auth-b", account: "alice@example.com",
	}
	type statusPatch struct {
		name     string
		disabled bool
	}
	var mu sync.Mutex
	disabled := map[string]bool{"runtime-xai-a": true, "runtime-xai-b": true}
	patches := make([]statusPatch, 0, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials":
			mu.Lock()
			payload := []map[string]any{
				{
					"id":       "runtime-xai-a",
					"name":     claimedFixture.fileName,
					"provider": claimedFixture.provider,
					"account":  claimedFixture.account,
					"disabled": disabled["runtime-xai-a"],
				},
				{
					"id":         "runtime-xai-b",
					"name":       siblingFixture.fileName,
					"auth_index": siblingFixture.authIndex,
					"provider":   siblingFixture.provider,
					"account":    siblingFixture.account,
					"disabled":   disabled["runtime-xai-b"],
				},
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(payload)
		case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/credentials/status":
			var payload struct {
				Name     string `json:"name"`
				Disabled bool   `json:"disabled"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			name := strings.TrimSpace(payload.Name)
			mu.Lock()
			patches = append(patches, statusPatch{name: name, disabled: payload.Disabled})
			disabled[name] = payload.Disabled
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ctx := context.Background()
	now := time.Now()
	claimed := seedDueQuotaCooldown(t, st, claimedFixture, "evt-claimed-file")
	sibling, err := st.UpsertQuotaCooldown(ctx, store.QuotaCooldownUpsert{
		AuthFileName:     siblingFixture.fileName,
		AuthIndex:        siblingFixture.authIndex,
		AccountSnapshot:  siblingFixture.account,
		Provider:         siblingFixture.provider,
		RecoverAtMS:      now.Add(time.Hour).UnixMilli(),
		Owner:            siblingFixture.owner,
		EventHash:        "evt-sibling-file",
		PreDisabledState: false,
		DisabledAtMS:     now.Add(-time.Minute).UnixMilli(),
	})
	if err != nil {
		t.Fatalf("seed sibling cooldown: %v", err)
	}
	if sibling.ID == 0 || sibling.ID == claimed.ID {
		t.Fatalf("sibling cooldown took over the claimed generation: claimed=%+v sibling=%+v", claimed, sibling)
	}

	worker := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	})
	worker.enableDue(ctx, now)

	mu.Lock()
	gotPatches := append([]statusPatch(nil), patches...)
	siblingDisabled := disabled["runtime-xai-b"]
	mu.Unlock()
	if !siblingDisabled {
		t.Fatal("sibling credential was enabled despite its own active cooldown")
	}
	enables := 0
	for _, patch := range gotPatches {
		switch {
		case patch.name == "runtime-xai-a" && !patch.disabled:
			enables++
		case patch.name == "runtime-xai-a":
			t.Fatalf("patches = %+v, want no disable after enabling the claimed credential", gotPatches)
		case patch.name == "runtime-xai-b":
			t.Fatalf("patches = %+v, want no mutation of the sibling credential file", gotPatches)
		}
	}
	if enables != 1 {
		t.Fatalf("enable patches for %q = %d in %+v, want exactly one", claimedFixture.fileName, enables, gotPatches)
	}

	status, reason, updatedAtMS := readQuotaCooldownRow(t, path, claimed.ID)
	if status != model.QuotaCooldownStatusRecovered {
		t.Fatalf("claimed cooldown status = %q, want %q", status, model.QuotaCooldownStatusRecovered)
	}
	if reason != "" {
		t.Fatalf("claimed cooldown last_error = %q, want none", reason)
	}
	if updatedAtMS <= claimed.UpdatedAtMS {
		t.Fatalf("claimed cooldown generation = %d, want it advanced past %d", updatedAtMS, claimed.UpdatedAtMS)
	}
	siblingStatus, siblingReason, siblingUpdatedAtMS := readQuotaCooldownRow(t, path, sibling.ID)
	if siblingStatus != model.QuotaCooldownStatusActive || siblingReason != "" || siblingUpdatedAtMS != sibling.UpdatedAtMS {
		t.Fatalf("sibling cooldown = (%q, %q, %d), want the untouched active generation (%d)", siblingStatus, siblingReason, siblingUpdatedAtMS, sibling.UpdatedAtMS)
	}
	if got := readQuotaCooldownRecoverAt(t, path, sibling.ID); got != sibling.RecoverAtMS {
		t.Fatalf("sibling cooldown recover_at = %d, want untouched %d", got, sibling.RecoverAtMS)
	}
}

type failClaimedMarkerQuotaCooldownRepository struct {
	quotacooldownrepo.Repository
	fail bool
	err  error
}

func (r *failClaimedMarkerQuotaCooldownRepository) MarkClaimedSkipped(ctx context.Context, id int64, claimedUpdatedAtMS int64, reason string) error {
	if r.fail {
		return r.err
	}
	return r.Repository.MarkClaimedSkipped(ctx, id, claimedUpdatedAtMS, reason)
}

// TestRateLimitAutoDisableWorkerKeepsClaimedGenerationTerminalWhenMarkerFails
// covers a database that rejects the terminal marker write after the enable was
// applied. The claim written before the request keeps the generation terminal,
// so neither the recovered database, a manual disable, nor a restarted worker
// can turn stale evidence into another enable.
func TestRateLimitAutoDisableWorkerKeepsClaimedGenerationTerminalWhenMarkerFails(t *testing.T) {
	for _, fixture := range quotaEnableFixtures() {
		t.Run(fixture.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "usage.sqlite")
			st, err := store.Open(path)
			if err != nil {
				t.Fatalf("open store: %v", err)
			}
			defer st.Close()

			baseRepository := st.QuotaCooldowns
			failing := &failClaimedMarkerQuotaCooldownRepository{
				Repository: baseRepository,
				fail:       true,
				err:        errors.New("database is busy"),
			}
			st.QuotaCooldowns = failing

			var mu sync.Mutex
			disabled := true
			patched := false
			verifyFailures := 0
			patches := make([]bool, 0, 2)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials":
					mu.Lock()
					// The verification read right after the enable fails once; later
					// reads see the real credential state again.
					failOnce := patched && verifyFailures == 0
					if failOnce {
						verifyFailures++
					}
					current := disabled
					mu.Unlock()
					if failOnce {
						http.Error(w, "verification unavailable", http.StatusServiceUnavailable)
						return
					}
					_ = json.NewEncoder(w).Encode([]map[string]any{fixture.authFilePayload(current)})
				case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/credentials/status":
					var payload struct {
						Disabled bool `json:"disabled"`
					}
					if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
						http.Error(w, err.Error(), http.StatusBadRequest)
						return
					}
					mu.Lock()
					disabled = payload.Disabled
					patched = true
					patches = append(patches, payload.Disabled)
					mu.Unlock()
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			ctx := context.Background()
			now := time.Now()
			seeded := seedDueQuotaCooldown(t, st, fixture, "evt-marker-failure")
			worker := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
				CPAUpstreamURL: server.URL,
				ManagementKey:  "mgmt",
			})
			worker.enableDue(ctx, now)

			mu.Lock()
			firstPatches := append([]bool(nil), patches...)
			mu.Unlock()
			if len(firstPatches) != 1 || firstPatches[0] {
				t.Fatalf("patches = %v, want exactly the enable request", firstPatches)
			}
			// The database recovers and a human disables the credential again.
			failing.fail = false
			mu.Lock()
			disabled = true
			mu.Unlock()

			followUp := context.Background()
			worker.enableDue(followUp, now.Add(2*time.Hour))
			worker.enableDue(followUp, now.Add(4*time.Hour))

			// A restarted worker over the same database must not revive it either.
			restartedStore, err := store.Open(path)
			if err != nil {
				t.Fatalf("reopen store: %v", err)
			}
			defer restartedStore.Close()
			restarted := NewRateLimitAutoDisableWorker(restartedStore, collectorpkg.RuntimeConfig{
				CPAUpstreamURL: server.URL,
				ManagementKey:  "mgmt",
			})
			restarted.enableDue(followUp, now.Add(6*time.Hour))
			restarted.enableDue(followUp, now.Add(8*time.Hour))

			mu.Lock()
			finalPatches := append([]bool(nil), patches...)
			finalDisabled := disabled
			mu.Unlock()
			if len(finalPatches) != 1 {
				t.Fatalf("patches = %v, want no enable after the failed terminal marker", finalPatches)
			}
			if !finalDisabled {
				t.Fatal("credential ended enabled; the manual disable was overridden")
			}
			// Only the claim reason survives the failed detail write.
			status, reason, _ := readQuotaCooldownRow(t, path, seeded.ID)
			if status != model.QuotaCooldownStatusSkipped {
				t.Fatalf("cooldown status = %q, want %q", status, model.QuotaCooldownStatusSkipped)
			}
			if !strings.Contains(reason, "manual verification required") {
				t.Fatalf("cooldown reason = %q, want the claim reason to keep manual verification", reason)
			}
			active, err := st.QuotaCooldowns.ListActive(ctx)
			if err != nil {
				t.Fatalf("list active cooldowns: %v", err)
			}
			if len(active) != 0 {
				t.Fatalf("active cooldowns = %#v, want none after the claim", active)
			}
		})
	}
}

type failClaimRecoveryQuotaCooldownRepository struct {
	quotacooldownrepo.Repository
	err error
}

func (r *failClaimRecoveryQuotaCooldownRepository) ClaimRecovery(ctx context.Context, id int64, expectedUpdatedAtMS int64, reason string) (int64, error) {
	return 0, r.err
}

func TestRateLimitAutoDisableWorkerDoesNotEnableWithoutClaim(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.sqlite")
	st, err := store.Open(path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	st.QuotaCooldowns = &failClaimRecoveryQuotaCooldownRepository{
		Repository: st.QuotaCooldowns,
		err:        errors.New("database is busy"),
	}

	patches := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials":
			_ = json.NewEncoder(w).Encode([]map[string]any{quotaEnableFixtures()[0].authFilePayload(true)})
		case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/credentials/status":
			patches++
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ctx := context.Background()
	now := time.Now()
	fixture := quotaEnableFixtures()[0]
	seeded := seedDueQuotaCooldown(t, st, fixture, "evt-claim-failure")
	worker := NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "mgmt",
	})
	worker.enableDue(ctx, now)

	if patches != 0 {
		t.Fatalf("patch calls = %d, want none while the claim cannot be persisted", patches)
	}
	status, lastError, _ := readQuotaCooldownRow(t, path, seeded.ID)
	if status != model.QuotaCooldownStatusActive {
		t.Fatalf("cooldown status = %q, want the claimable active generation", status)
	}
	if !strings.Contains(lastError, "database is busy") {
		t.Fatalf("cooldown last_error = %q, want the claim failure", lastError)
	}
	due, err := st.QuotaCooldowns.ListDue(ctx, now.UnixMilli(), 10)
	if err != nil {
		t.Fatalf("list due cooldowns: %v", err)
	}
	if len(due) != 1 || due[0].ID != seeded.ID {
		t.Fatalf("due cooldowns = %#v, want the still-retryable generation", due)
	}
}

func TestRateLimitAutoDisableWorkerStopsPresentingRejectedCredentialUntilRebound(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.sqlite")
	st, err := store.Open(path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	var authHeaders []string
	var mu sync.Mutex
	disabled := true
	var worker *RateLimitAutoDisableWorker
	var rejectOnFirstMidBatchGet atomic.Bool
	var midBatchURL string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdr := r.Header.Get("Authorization")
		mu.Lock()
		authHeaders = append(authHeaders, hdr)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials":
			if rejectOnFirstMidBatchGet.CompareAndSwap(true, false) {
				mu.Unlock()
				worker.RejectRuntimeConfig(collectorpkg.RuntimeConfig{
					CPAUpstreamURL: midBatchURL,
					ManagementKey:  "midbatch-mgmt",
				})
				http.Error(w, `{"error":"invalid management key"}`, http.StatusUnauthorized)
				return
			}
			curDisabled := disabled
			mu.Unlock()
			_ = json.NewEncoder(w).Encode([]map[string]any{quotaEnableFixtures()[0].authFilePayload(curDisabled)})
		case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/credentials/status":
			disabled = false
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			mu.Unlock()
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	midBatchURL = server.URL

	ctx := context.Background()
	now := time.Now()
	fixture := quotaEnableFixtures()[0]
	seeded := seedDueQuotaCooldown(t, st, fixture, "evt-rejected-cred")
	worker = NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "rejected-mgmt",
	})
	_, genA := worker.setRuntimeConfig(context.Background(), server.URL, "rejected-mgmt")
	staleCandidateFromGenA := quotaAutoDisableCandidate{
		ConfigGen:      genA,
		BaseURL:        server.URL,
		ManagementKey:  "rejected-mgmt",
		FileName:       "auth.json",
		AuthIndex:      "auth-1",
		DisplayAccount: "auth.json",
		Provider:       "codex",
		ReasonCode:     quotaReasonCodexUsageLimit,
		WindowKind:     "five_hour",
		ResetAt:        now.Add(10 * time.Minute),
		EventHash:      "evt-stale-candidate",
		Reason:         "rate limit",
	}

	// Retire the rejected credential via the collector rejection hook.
	worker.RejectRuntimeConfig(collectorpkg.RuntimeConfig{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "rejected-mgmt",
	})
	// An out-of-order UpdateRuntimeConfig carrying the same rejected credential must not re-enable it.
	worker.UpdateRuntimeConfig(ctx, collectorpkg.RuntimeConfig{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "rejected-mgmt",
	})
	worker.enableDue(ctx, now)
	worker.handleCandidate(ctx, staleCandidateFromGenA)

	mu.Lock()
	hitsWhileRejected := len(authHeaders)
	mu.Unlock()
	if hitsWhileRejected != 0 {
		t.Fatalf("CPA requests while credential is rejected = %d (%v), want 0", hitsWhileRejected, authHeaders)
	}

	// Mid-batch rejection: with 2 due cooldowns under "midbatch-mgmt", if item #1 triggers
	// RejectRuntimeConfig("midbatch-mgmt"), item #2 in the same enableDue batch must NOT send a 2nd request.
	fixture2 := quotaEnableFixtures()[1]
	_ = seedDueQuotaCooldown(t, st, fixture2, "evt-rejected-cred-2")
	_, _ = worker.setRuntimeConfig(context.Background(), server.URL, "midbatch-mgmt")
	rejectOnFirstMidBatchGet.Store(true)
	worker.enableDue(ctx, now)
	mu.Lock()
	midBatchHits := append([]string(nil), authHeaders...)
	authHeaders = nil
	mu.Unlock()
	if len(midBatchHits) != 1 || midBatchHits[0] != "Bearer midbatch-mgmt" {
		t.Fatalf("mid-batch CPA requests = %v, want exactly 1 request before rejection halted batch", midBatchHits)
	}

	// Rebinding to a new credential restores recovery, while draining the old genA candidate
	// AFTER rebind still drops it without ever presenting "rejected-mgmt".
	worker.UpdateRuntimeConfig(ctx, collectorpkg.RuntimeConfig{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "rebound-mgmt",
	})
	worker.handleCandidate(ctx, staleCandidateFromGenA)

	status, _, _ := readQuotaCooldownRow(t, path, seeded.ID)
	if status != model.QuotaCooldownStatusRecovered {
		t.Fatalf("cooldown status after rebind = %q, want %q", status, model.QuotaCooldownStatusRecovered)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(authHeaders) == 0 {
		t.Fatal("expected recovery requests after credential rebind")
	}
	for _, got := range authHeaders {
		if got != "Bearer rebound-mgmt" {
			t.Fatalf("Authorization header after rebind = %q, want Bearer rebound-mgmt (stale candidate leaked?)", got)
		}
	}
}

func TestRateLimitAutoDisableWorkerSkipsFollowUpVerificationAndPreservesTerminalClaimWhenRejectedDuringPatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.sqlite")
	st, err := store.Open(path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	type recordedReq struct {
		method string
		path   string
		auth   string
	}
	var reqs []recordedReq
	var mu sync.Mutex
	disabled := true
	var worker *RateLimitAutoDisableWorker
	var srvURL string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reqs = append(reqs, recordedReq{
			method: r.Method,
			path:   r.URL.Path,
			auth:   r.Header.Get("Authorization"),
		})
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials":
			curDisabled := disabled
			mu.Unlock()
			_ = json.NewEncoder(w).Encode([]map[string]any{quotaEnableFixtures()[0].authFilePayload(curDisabled)})
		case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/credentials/status":
			disabled = false
			mu.Unlock()
			// Rejection arrives from another probe while this enable PATCH is in flight and succeeds.
			worker.RejectRuntimeConfig(collectorpkg.RuntimeConfig{
				CPAUpstreamURL: srvURL,
				ManagementKey:  "inflight-patch-mgmt",
			})
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			mu.Unlock()
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	srvURL = server.URL

	ctx := context.Background()
	now := time.Now()
	fixture := quotaEnableFixtures()[0]
	seeded := seedDueQuotaCooldown(t, st, fixture, "evt-inflight-patch-reject")
	worker = NewRateLimitAutoDisableWorker(st, collectorpkg.RuntimeConfig{
		CPAUpstreamURL: server.URL,
		ManagementKey:  "inflight-patch-mgmt",
	})
	worker.enableDue(ctx, now)

	mu.Lock()
	gotReqs := append([]recordedReq(nil), reqs...)
	mu.Unlock()
	if len(gotReqs) != 2 ||
		gotReqs[0].method != http.MethodGet || gotReqs[0].path != "/v8/management/credentials" ||
		gotReqs[1].method != http.MethodPatch || gotReqs[1].path != "/v8/management/credentials/status" {
		t.Fatalf("requests = %+v, want only pre-claim GET + enable PATCH with zero post-rejection follow-up GET/PATCH", gotReqs)
	}

	status, reason, _ := readQuotaCooldownRow(t, path, seeded.ID)
	if status != model.QuotaCooldownStatusSkipped {
		t.Fatalf("cooldown status after in-flight PATCH rejection = %q (reason=%q), want %q (terminal claim preserved)", status, reason, model.QuotaCooldownStatusSkipped)
	}
}

func claudeCooldownTestEvent(now time.Time) usage.Event {
	return usage.Event{EventHash: "claude-event", TimestampMS: now.UnixMilli(), Failed: true, FailStatusCode: 429,
		Provider: "claude", AuthType: "oauth", AuthFileSnapshot: "claude.json", AuthIndex: "claude-index",
		AccountSnapshot: " Team Claude ", ResponseMetadata: &usage.ResponseHeaderMetadata{ClaudeQuota: &usage.ClaudeHeaderQuotaMetadata{
			FiveHour: &usage.ClaudeHeaderQuotaWindow{Status: "rejected", ResetAtMS: now.Add(5*time.Hour + time.Second).UnixMilli()},
			SevenDay: &usage.ClaudeHeaderQuotaWindow{Status: "rejected", ResetAtMS: now.Add(7*24*time.Hour + time.Minute).UnixMilli()},
		}},
	}
}

func TestClaudeQuotaCandidateRequiresAllRejectedSharedWindowResets(t *testing.T) {
	now := time.Unix(1794538800, 0)
	base := claudeCooldownTestEvent(now)
	candidate, ok := quotaAutoDisableCandidateFromEvent(base, "http://cpa", "key", now)
	if !ok || candidate.Owner != model.QuotaCooldownOwnerClaudeUsage429 || candidate.ReasonCode != "claude_shared_quota_exhausted" || candidate.WindowKind != "weekly" || candidate.ResetAt.UnixMilli() != base.ResponseMetadata.ClaudeQuota.SevenDay.ResetAtMS+30000 || candidate.AccountSnapshot != "team claude" {
		t.Fatalf("candidate: %+v / %v", candidate, ok)
	}
	var evidence usage.ClaudeHeaderQuotaMetadata
	if err := json.Unmarshal([]byte(candidate.EvidenceJSON), &evidence); err != nil || evidence.FiveHour.ResetAtMS != candidate.ClaudeValidUntilMS || evidence.SevenDay.ResetAtMS+30000 != candidate.ResetAt.UnixMilli() {
		t.Fatalf("evidence: %s / %v", candidate.EvidenceJSON, err)
	}
	for _, tc := range []struct {
		name   string
		change func(*usage.Event, *usage.ClaudeHeaderQuotaMetadata)
	}{
		{"future observation and reset", func(e *usage.Event, q *usage.ClaudeHeaderQuotaMetadata) {
			e.TimestampMS += int64((48 * time.Hour) / time.Millisecond)
			q.FiveHour.ResetAtMS += int64((48 * time.Hour) / time.Millisecond)
			q.SevenDay.ResetAtMS += int64((48 * time.Hour) / time.Millisecond)
		}},
		{"not failed", func(e *usage.Event, _ *usage.ClaudeHeaderQuotaMetadata) { e.Failed = false }},
		{"200", func(e *usage.Event, _ *usage.ClaudeHeaderQuotaMetadata) { e.FailStatusCode = 200 }},
		{"403", func(e *usage.Event, _ *usage.ClaudeHeaderQuotaMetadata) { e.FailStatusCode = 403 }},
		{"499", func(e *usage.Event, _ *usage.ClaudeHeaderQuotaMetadata) { e.FailStatusCode = 499 }},
		{"API key", func(e *usage.Event, _ *usage.ClaudeHeaderQuotaMetadata) { e.AuthType = "api-key" }},
		{"missing OAuth", func(e *usage.Event, _ *usage.ClaudeHeaderQuotaMetadata) { e.AuthType = "" }},
		{"custom URL", func(e *usage.Event, _ *usage.ClaudeHeaderQuotaMetadata) {
			e.RawJSON = `{"metadata":{"base_url":"https://anthropic.example"}}`
		}},
		{"missing index", func(e *usage.Event, _ *usage.ClaudeHeaderQuotaMetadata) { e.AuthIndex = "" }},
		{"missing event time", func(e *usage.Event, _ *usage.ClaudeHeaderQuotaMetadata) { e.TimestampMS = 0 }},
		{"missing five-hour reset", func(_ *usage.Event, q *usage.ClaudeHeaderQuotaMetadata) {
			q.FiveHour.ResetAtMS = 0
			q.UnifiedResetAtMS = now.Add(time.Hour).UnixMilli()
		}},
		{"out-of-bounds five-hour reset", func(_ *usage.Event, q *usage.ClaudeHeaderQuotaMetadata) {
			q.FiveHour.ResetAtMS = now.Add(5*time.Hour + 121*time.Second).UnixMilli()
		}},
		{"out-of-bounds weekly reset", func(_ *usage.Event, q *usage.ClaudeHeaderQuotaMetadata) {
			q.SevenDay.ResetAtMS = now.Add(7*24*time.Hour + 121*time.Second).UnixMilli()
		}},
		{"expired reset", func(_ *usage.Event, q *usage.ClaudeHeaderQuotaMetadata) { q.SevenDay.ResetAtMS = now.UnixMilli() }},
		{"overage only", func(_ *usage.Event, q *usage.ClaudeHeaderQuotaMetadata) {
			q.OverageStatus, q.OverageResetAtMS = "rejected", q.SevenDay.ResetAtMS
			q.FiveHour, q.SevenDay = nil, nil
		}},
		{"OI only", func(_ *usage.Event, q *usage.ClaudeHeaderQuotaMetadata) {
			q.SevenDayOIStatus, q.SevenDayOIResetAtMS = "rejected", q.SevenDay.ResetAtMS
			q.FiveHour, q.SevenDay = nil, nil
		}},
		{"unified only", func(_ *usage.Event, q *usage.ClaudeHeaderQuotaMetadata) {
			q.UnifiedStatus, q.UnifiedResetAtMS = "rejected", q.SevenDay.ResetAtMS
			q.FiveHour, q.SevenDay = nil, nil
		}},
		{"full without rejection", func(_ *usage.Event, q *usage.ClaudeHeaderQuotaMetadata) {
			full := 100.0
			q.FiveHour.UsedPercent, q.FiveHour.Status, q.SevenDay.Status = &full, "allowed_warning", "allowed"
		}},
		{"rate limited without window", func(e *usage.Event, q *usage.ClaudeHeaderQuotaMetadata) {
			e.FailSummary = "RPM / TPM / fast mode"
			q.FiveHour, q.SevenDay = nil, nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			event := claudeCooldownTestEvent(now)
			tc.change(&event, event.ResponseMetadata.ClaudeQuota)
			if candidate, ok := quotaAutoDisableCandidateFromEvent(event, "http://cpa", "key", now); ok {
				t.Fatalf("invalid candidate qualified: %+v", candidate)
			}
		})
	}
	base.ResponseMetadata.ClaudeQuota.SevenDay.Status = "allowed"
	candidate, ok = quotaAutoDisableCandidateFromEvent(base, "http://cpa", "key", now)
	if !ok || candidate.WindowKind != "five_hour" || candidate.ResetAt.UnixMilli() != base.ResponseMetadata.ClaudeQuota.FiveHour.ResetAtMS+30000 {
		t.Fatalf("only rejected window counts: %+v", candidate)
	}
}

func TestClaudeCooldownDisablesOnceAndRecoversDueOrConditionally(t *testing.T) {
	for _, mode := range []string{"due", "conditional", "new-generation-during-enable", "switch-off", "lost-disable-ack"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			path := filepath.Join(t.TempDir(), "usage.sqlite")
			st, err := store.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			var disabled atomic.Bool
			var patches atomic.Int32
			var liveAccount atomic.Value
			var quotaState atomic.Int32
			liveAccount.Store("  TEAM CLAUDE ")
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials":
					_ = json.NewEncoder(w).Encode([]map[string]any{{"id": "runtime-claude", "name": "claude.json", "auth_index": "claude-index", "provider": "claude", "account_type": "oauth", "email": liveAccount.Load(), "disabled": disabled.Load()}})
				case r.Method == http.MethodPost && r.URL.Path == "/v8/management/requests/api-call":
					payload := `{"five_hour":{"utilization":20},"seven_day":{"utilization":30}}`
					if quotaState.Load() == 1 {
						payload = `{"five_hour":{"utilization":20}}`
					} else if quotaState.Load() == 2 {
						payload = `{"five_hour":{"utilization":20},"seven_day":{"utilization":100}}`
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "body": payload})
				case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/credentials/status":
					var payload struct {
						Name, AuthIndex string
						Disabled        bool
					}
					var raw map[string]json.RawMessage
					if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
						t.Error(err)
						w.WriteHeader(400)
						return
					}
					_ = json.Unmarshal(raw["name"], &payload.Name)
					_ = json.Unmarshal(raw["auth_index"], &payload.AuthIndex)
					_ = json.Unmarshal(raw["disabled"], &payload.Disabled)
					if payload.Name != "runtime-claude" || payload.AuthIndex != "claude-index" {
						t.Errorf("wrong mutation locator: %+v", payload)
						w.WriteHeader(400)
						return
					}
					patches.Add(1)
					disabled.Store(payload.Disabled)
					if payload.Disabled && mode == "lost-disable-ack" {
						http.Error(w, "disable outcome not acknowledged", http.StatusBadGateway)
						return
					}
					if !payload.Disabled && mode == "new-generation-during-enable" {
						_, err := st.UpsertQuotaCooldown(ctx, model.QuotaCooldownUpsert{AuthFileName: "claude.json", AuthIndex: "claude-index", Provider: "claude", AccountSnapshot: "team claude", Owner: model.QuotaCooldownOwnerClaudeUsage429, EventHash: "in-flight-429", RecoverAtMS: time.Now().Add(time.Hour).UnixMilli()})
						if err != nil {
							t.Error(err)
						}
					}
					_, _ = io.WriteString(w, `{"status":"ok"}`)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()
			cfg := collectorpkg.RuntimeConfig{CPAUpstreamURL: srv.URL, ManagementKey: "test"}
			worker := NewRateLimitAutoDisableWorker(st, cfg)
			now := time.Now()
			event := claudeCooldownTestEvent(now)
			worker.HandleUsageEvents(ctx, cfg, []usage.Event{event})
			select {
			case candidate := <-worker.jobs:
				if mode == "switch-off" {
					worker.claudeAdmission = func(context.Context) bool { return false }
				}
				worker.handleCandidate(ctx, candidate)
				worker.handleCandidate(ctx, candidate)
			default:
				t.Fatal("live event not queued")
			}
			rows, err := st.QuotaCooldowns.ListActive(ctx)
			if mode == "switch-off" {
				if err != nil || len(rows) != 0 || disabled.Load() || patches.Load() != 0 {
					t.Fatalf("queued disable ignored policy change: rows=%+v patches=%d err=%v", rows, patches.Load(), err)
				}
				return
			}
			if err != nil || len(rows) != 1 || !disabled.Load() || patches.Load() != 1 {
				t.Fatalf("disable: rows=%+v patches=%d err=%v", rows, patches.Load(), err)
			}
			row := rows[0]
			if mode == "lost-disable-ack" {
				if row.ReasonCode != model.QuotaCooldownReasonClaudeDisablePending || !row.PreDisabledState {
					t.Fatalf("uncertain disable must have a durable record without enable authority: %+v", row)
				}
				restarted := NewRateLimitAutoDisableWorker(st, cfg)
				restarted.enableDue(ctx, time.UnixMilli(row.RecoverAtMS))
				if !disabled.Load() || patches.Load() != 1 {
					t.Fatal("uncertain disable granted automatic enable authority")
				}
				return
			}
			if row.AccountSnapshot != "team claude" || row.RecoverAtMS != event.ResponseMetadata.ClaudeQuota.SevenDay.ResetAtMS+30000 || row.EventHash != event.EventHash || row.Owner != model.QuotaCooldownOwnerClaudeUsage429 {
				t.Fatalf("persisted ownership: %+v", row)
			}
			if mode == "due" {
				worker.enableDue(ctx, time.UnixMilli(row.RecoverAtMS-1))
				if !disabled.Load() || patches.Load() != 1 {
					t.Fatal("enabled before due time")
				}
				worker.enableDue(ctx, time.UnixMilli(row.RecoverAtMS))
			} else {
				expect := model.QuotaCooldownRecoveryExpectation{ID: row.ID, UpdatedAtMS: row.UpdatedAtMS, Conditional: true, AccountSnapshot: " TEAM CLAUDE "}
				for _, check := range []struct {
					name, file, index, live, snapshot string
					version                           int64
				}{
					{"generation", row.AuthFileName, row.AuthIndex, "team claude", expect.AccountSnapshot, row.UpdatedAtMS + 1},
					{"file", "other.json", row.AuthIndex, "team claude", expect.AccountSnapshot, row.UpdatedAtMS},
					{"index", row.AuthFileName, "other-index", "team claude", expect.AccountSnapshot, row.UpdatedAtMS},
					{"stored snapshot", row.AuthFileName, row.AuthIndex, "team claude", "other", row.UpdatedAtMS},
					{"live snapshot", row.AuthFileName, row.AuthIndex, "other", expect.AccountSnapshot, row.UpdatedAtMS},
					{"live snapshot disappeared", row.AuthFileName, row.AuthIndex, "", expect.AccountSnapshot, row.UpdatedAtMS},
					{"missing expected snapshot", row.AuthFileName, row.AuthIndex, "team claude", "", row.UpdatedAtMS},
				} {
					liveAccount.Store(check.live)
					wrong := expect
					wrong.AccountSnapshot, wrong.UpdatedAtMS = check.snapshot, check.version
					if got, err := worker.RecoverOwnedCooldown(ctx, check.file, check.index, "claude", &wrong); got || err != nil {
						t.Fatalf("%s: recovered=%v err=%v", check.name, got, err)
					}
					if current, ok, err := st.QuotaCooldowns.GetActiveByID(ctx, row.ID); err != nil || !ok || current.UpdatedAtMS != row.UpdatedAtMS || patches.Load() != 1 {
						t.Fatalf("%s changed ownership: %+v / %v", check.name, current, err)
					}
				}
				liveAccount.Store("Team Claude")
				for _, state := range []int32{1, 2} {
					quotaState.Store(state)
					if got, err := worker.RecoverOwnedCooldown(ctx, row.AuthFileName, row.AuthIndex, "claude", &expect); got || err != nil || patches.Load() != 1 || !disabled.Load() {
						t.Fatalf("incomplete/exhausted quota enabled the credential: state=%d recovered=%t err=%v", state, got, err)
					}
				}
				quotaState.Store(0)
				got, err := worker.RecoverOwnedCooldown(ctx, row.AuthFileName, row.AuthIndex, "claude", &expect)
				if mode == "new-generation-during-enable" {
					if got || !disabled.Load() || patches.Load() != 3 {
						t.Fatalf("new 429 lost: recovered=%t disabled=%t patches=%d err=%v", got, disabled.Load(), patches.Load(), err)
					}
					active, err := st.QuotaCooldowns.ListActive(ctx)
					if err != nil || len(active) != 1 || active[0].EventHash != "in-flight-429" {
						t.Fatalf("new 429 ownership: %+v / %v", active, err)
					}
					return
				}
				if !got || err != nil {
					t.Fatalf("conditional recovery=%t / %v", got, err)
				}
			}
			status, _, _ := readQuotaCooldownRow(t, path, row.ID)
			if disabled.Load() || patches.Load() != 2 || status != model.QuotaCooldownStatusRecovered {
				t.Fatalf("recovery: disabled=%t patches=%d status=%s", disabled.Load(), patches.Load(), status)
			}
		})
	}
}

func TestClaudeCooldownSkipsUnverifiedOrPreDisabledCredential(t *testing.T) {
	for _, tc := range []struct {
		name, authType, baseURL, email, modtime string
		disabled                                bool
	}{
		{"OAuth missing", "", "", "team claude", "", false},
		{"API key", "api_key", "", "team claude", "", false},
		{"custom host", "oauth", "https://other.example", "team claude", "", false},
		{"manual disable", "oauth", "", "team claude", "", true},
		{"replaced account", "oauth", "", "other claude", "", false},
		{"replaced modtime after event", "oauth", "", "team claude", time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected mutation: %s", r.Method)
					w.WriteHeader(500)
					return
				}
				row := map[string]any{"id": "runtime-claude", "name": "claude.json", "auth_index": "claude-index", "provider": "claude", "auth_type": tc.authType, "email": tc.email, "disabled": tc.disabled, "attributes": map[string]string{"base_url": tc.baseURL}}
				if tc.modtime != "" {
					row["modtime"] = tc.modtime
				}
				_ = json.NewEncoder(w).Encode([]map[string]any{row})
			}))
			defer srv.Close()
			cfg := collectorpkg.RuntimeConfig{CPAUpstreamURL: srv.URL, ManagementKey: "test"}
			worker := NewRateLimitAutoDisableWorker(st, cfg)
			ctx := context.Background()
			worker.HandleUsageEvents(ctx, cfg, []usage.Event{claudeCooldownTestEvent(time.Now())})
			select {
			case candidate := <-worker.jobs:
				worker.handleCandidate(ctx, candidate)
			default:
				t.Fatal("valid event not queued")
			}
			if rows, err := st.QuotaCooldowns.ListActive(ctx); err != nil || len(rows) != 0 {
				t.Fatalf("unexpected ownership: %+v / %v", rows, err)
			}
		})
	}
}

func TestCodexImageGenQuotaAutoDisableMatrix(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	futureResetSec := now.Add(24 * time.Hour).Unix()
	textResetSec := now.Add(5 * time.Hour).Unix()

	baseEvent := func() usage.Event {
		return usage.Event{
			EventHash:             "evt-codex-matrix",
			TimestampMS:           now.UnixMilli(),
			Failed:                true,
			FailStatusCode:        http.StatusTooManyRequests,
			FailBody:              fmt.Sprintf(`{"error":{"type":"usage_limit_reached","resets_at":%d,"resets_in_seconds":3600}}`, futureResetSec),
			AuthFileSnapshot:      "codex-team.json",
			AuthIndex:             "auth-codex-1",
			AccountSnapshot:       "alice@example.com",
			AuthAccountIDSnapshot: "ws-team-1",
			Provider:              "codex",
			Model:                 "gpt-5.4",
		}
	}

	normalizedEvent := func(t *testing.T, payload string) usage.Event {
		t.Helper()
		ev, err := usage.NormalizeRaw([]byte(payload))
		if err != nil {
			t.Fatalf("NormalizeRaw: %v", err)
		}
		return ev
	}

	cases := []struct {
		name          string
		build         func(t *testing.T) usage.Event
		wantCandidate bool
		wantProvider  string
		wantResetUnix int64
	}{
		{
			name: "A_imagegen_premium_with_usage_limit_reached_and_retry_after_skips_candidate",
			build: func(t *testing.T) usage.Event {
				ev := baseEvent()
				ev.ResponseMetadata = usage.ParseResponseHeaderMetadata(map[string]any{
					"X-Codex-Active-Limit": []any{"imagegen_premium"},
					"Retry-After":          []any{"3600"},
				}, now)
				ev.HeaderErrorKind = "rate_limit"
				ev.HeaderErrorCode = "usage_limit_reached"
				return ev
			},
			wantCandidate: false,
		},
		{
			name: "B_imagegen_premium_with_full_exhausted_headers_skips_candidate",
			build: func(t *testing.T) usage.Event {
				ev := baseEvent()
				ev.ResponseMetadata = usage.ParseResponseHeaderMetadata(map[string]any{
					"X-Codex-Plan-Type":                   []any{"team"},
					"X-Codex-Active-Limit":                []any{"IMAGEGEN_PREMIUM"},
					"X-Codex-Rate-Limit-Reached-Type":     []any{"primary"},
					"X-Codex-Primary-Used-Percent":        []any{"100"},
					"X-Codex-Primary-Reset-At":            []any{fmt.Sprint(futureResetSec)},
					"X-Codex-Primary-Reset-After-Seconds": []any{"86400"},
					"X-Codex-Primary-Window-Minutes":      []any{"1440"},
					"Retry-After":                         []any{"86400"},
				}, now)
				return ev
			},
			wantCandidate: false,
		},
		{
			name: "C_premium_text_pool_header_exhausted_still_creates_candidate",
			build: func(t *testing.T) usage.Event {
				ev := baseEvent()
				ev.FailBody = `{"error":{"message":"rate limited"}}`
				ev.ResponseMetadata = usage.ParseResponseHeaderMetadata(map[string]any{
					"X-Codex-Plan-Type":                   []any{"team"},
					"X-Codex-Active-Limit":                []any{"premium"},
					"X-Codex-Rate-Limit-Reached-Type":     []any{"primary"},
					"X-Codex-Primary-Used-Percent":        []any{"100"},
					"X-Codex-Primary-Reset-At":            []any{fmt.Sprint(textResetSec)},
					"X-Codex-Primary-Window-Minutes":      []any{"300"},
				}, now)
				return ev
			},
			wantCandidate: true,
			wantProvider:  "codex",
			wantResetUnix: textResetSec,
		},
		{
			name: "D_legacy_event_without_active_limit_keeps_original_behavior",
			build: func(t *testing.T) usage.Event {
				ev := baseEvent()
				ev.Model = "gpt-image-1"
				ev.RequestedModel = "gpt-image-1"
				ev.Path = "/v1/images/generations"
				ev.Endpoint = "POST /v1/images/generations"
				ev.FailBody = fmt.Sprintf(`{"error":{"type":"usage_limit_reached","message":"Image generation quota exhausted","resets_at":%d}}`, textResetSec)
				return ev
			},
			wantCandidate: true,
			wantProvider:  "codex",
			wantResetUnix: textResetSec,
		},
		{
			name: "E_unknown_active_limit_does_not_expand_exemption",
			build: func(t *testing.T) usage.Event {
				ev := baseEvent()
				ev.ResponseMetadataJSON = `{"quota":{"active_limit":"spark","used_percent":100}}`
				return ev
			},
			wantCandidate: true,
			wantProvider:  "codex",
			wantResetUnix: futureResetSec,
		},
		{
			name: "E_hyphenated_active_limit_variant_does_not_expand_exemption",
			build: func(t *testing.T) usage.Event {
				ev := baseEvent()
				ev.ResponseMetadataJSON = `{"quota":{"active_limit":"imagegen-premium","used_percent":100}}`
				return ev
			},
			wantCandidate: true,
			wantProvider:  "codex",
			wantResetUnix: futureResetSec,
		},
		{
			name: "E_empty_active_limit_keeps_original_behavior",
			build: func(t *testing.T) usage.Event {
				ev := baseEvent()
				ev.ResponseMetadataJSON = `{"quota":{"active_limit":"   "}}`
				return ev
			},
			wantCandidate: true,
			wantProvider:  "codex",
			wantResetUnix: futureResetSec,
		},
		{
			name: "E_malformed_metadata_json_does_not_exempt",
			build: func(t *testing.T) usage.Event {
				ev := baseEvent()
				ev.ResponseMetadataJSON = `{"quota":{"active_limit":`
				ev.RawJSON = `{"response_headers":{"X-Codex-Active-Limit":["imagegen_premium"]}}`
				return ev
			},
			wantCandidate: true,
			wantProvider:  "codex",
			wantResetUnix: futureResetSec,
		},
		{
			name: "E_invalid_active_limit_type_in_metadata_json_does_not_exempt",
			build: func(t *testing.T) usage.Event {
				ev := baseEvent()
				ev.ResponseMetadataJSON = `{"quota":{"active_limit":123}}`
				ev.RawJSON = `{"response_headers":{"X-Codex-Active-Limit":["imagegen_premium"]}}`
				return ev
			},
			wantCandidate: true,
			wantProvider:  "codex",
			wantResetUnix: futureResetSec,
		},
		{
			name: "H_structured_event_via_normalize_raw_reaches_decision",
			build: func(t *testing.T) usage.Event {
				payload := fmt.Sprintf(`{
					"timestamp": %q,
					"failed": true,
					"fail": {"status_code": 429, "body": "{\"error\":{\"type\":\"usage_limit_reached\",\"resets_in_seconds\":3600}}"},
					"provider": "codex",
					"model": "gpt-image-1",
					"endpoint": "POST /v1/images/generations",
					"auth_file_snapshot": "codex-team.json",
					"auth_index": "auth-codex-1",
					"account_snapshot": "alice@example.com",
					"auth_account_id_snapshot": "ws-team-1",
					"response_headers": {
						"X-Codex-Active-Limit": ["imagegen_premium"],
						"X-Codex-Rate-Limit-Reached-Type": ["primary"],
						"X-Codex-Primary-Used-Percent": ["100"],
						"X-Codex-Primary-Reset-After-Seconds": ["86400"],
						"X-Codex-Primary-Window-Minutes": ["1440"]
					}
				}`, now.Format(time.RFC3339Nano))
				ev := normalizedEvent(t, payload)
				ev.RawJSON = ""
				return ev
			},
			wantCandidate: false,
		},
		{
			name: "H_case_split_semantically_equal_active_limit_via_normalize_raw_skips_candidate",
			build: func(t *testing.T) usage.Event {
				payload := fmt.Sprintf(`{
					"timestamp": %q,
					"failed": true,
					"fail": {"status_code": 429, "body": "{\"error\":{\"type\":\"usage_limit_reached\",\"resets_in_seconds\":3600}}"},
					"provider": "codex",
					"model": "gpt-5.4",
					"endpoint": "POST /v1/responses",
					"auth_file_snapshot": "codex-team.json",
					"auth_index": "auth-codex-1",
					"account_snapshot": "alice@example.com",
					"auth_account_id_snapshot": "ws-team-1",
					"response_headers": {
						"X-Codex-Active-Limit": "imagegen_premium",
						"x-codex-active-limit": "IMAGEGEN_PREMIUM"
					}
				}`, now.Format(time.RFC3339Nano))
				return normalizedEvent(t, payload)
			},
			wantCandidate: false,
		},
		{
			name: "H_persisted_metadata_json_only_reaches_decision",
			build: func(t *testing.T) usage.Event {
				ev := baseEvent()
				ev.ResponseMetadata = nil
				ev.RawJSON = ""
				ev.ResponseMetadataJSON = fmt.Sprintf(`{"quota":{"active_limit":"imagegen_premium","rate_limit_reached_type":"primary","primary":{"used_percent":100,"reset_at_ms":%d,"window_minutes":1440}}}`, now.Add(24*time.Hour).UnixMilli())
				return ev
			},
			wantCandidate: false,
		},
		{
			name: "H_legacy_raw_json_only_reaches_decision",
			build: func(t *testing.T) usage.Event {
				ev := baseEvent()
				ev.ResponseMetadata = nil
				ev.ResponseMetadataJSON = ""
				ev.RawJSON = `{"response_headers":{"X-Codex-Active-Limit":["imagegen_premium"],"X-Codex-Primary-Used-Percent":["100"]}}`
				return ev
			},
			wantCandidate: false,
		},
		{
			name: "E_control_char_in_active_limit_does_not_exempt",
			build: func(t *testing.T) usage.Event {
				ev := baseEvent()
				ev.ResponseMetadata = &usage.ResponseHeaderMetadata{
					Quota: &usage.HeaderQuotaMetadata{ActiveLimit: "imagegen_premium\n"},
				}
				return ev
			},
			wantCandidate: true,
			wantProvider:  "codex",
			wantResetUnix: futureResetSec,
		},
		{
			name: "H_partial_metadata_missing_active_limit_falls_back_to_raw_json",
			build: func(t *testing.T) usage.Event {
				ev := baseEvent()
				ev.ResponseMetadata = &usage.ResponseHeaderMetadata{
					Quota: &usage.HeaderQuotaMetadata{
						RateLimitReachedType: "primary",
						Primary: &usage.HeaderQuotaWindow{
							UsedPercent: new(100.0),
							ResetAtMS:   now.Add(24 * time.Hour).UnixMilli(),
						},
					},
				}
				ev.ResponseMetadataJSON = fmt.Sprintf(`{"quota":{"rate_limit_reached_type":"primary","primary":{"used_percent":100,"reset_at_ms":%d}}}`, now.Add(24*time.Hour).UnixMilli())
				ev.RawJSON = `{"response_headers":{"X-Codex-Active-Limit":["imagegen_premium"]}}`
				return ev
			},
			wantCandidate: false,
		},
		{
			name: "I_non_429_codex_still_ignored",
			build: func(t *testing.T) usage.Event {
				ev := baseEvent()
				ev.FailStatusCode = http.StatusBadGateway
				return ev
			},
			wantCandidate: false,
		},
		{
			name: "I_claude_shared_quota_unaffected",
			build: func(t *testing.T) usage.Event {
				ev := claudeCooldownTestEvent(now)
				ev.ResponseMetadata.Quota = &usage.HeaderQuotaMetadata{ActiveLimit: "imagegen_premium"}
				return ev
			},
			wantCandidate: true,
			wantProvider:  "claude",
		},
		{
			name: "I_xai_free_usage_unaffected",
			build: func(t *testing.T) usage.Event {
				return usage.Event{
					EventHash:            "evt-xai-unaffected",
					TimestampMS:          now.UnixMilli(),
					Failed:               true,
					FailStatusCode:       http.StatusTooManyRequests,
					FailBody:             `{"code":"subscription:free-usage-exhausted"}`,
					AuthFileSnapshot:     "xai-auth.json",
					AuthIndex:            "auth-xai-1",
					Provider:             "xai",
					ResponseMetadataJSON: `{"quota":{"active_limit":"imagegen_premium"}}`,
				}
			},
			wantCandidate: true,
			wantProvider:  "xai",
			wantResetUnix: now.Add(24 * time.Hour).Unix(),
		},
		{
			name: "J_conflict_structured_premium_vs_raw_imagegen_does_not_exempt",
			build: func(t *testing.T) usage.Event {
				ev := baseEvent()
				ev.ResponseMetadata = &usage.ResponseHeaderMetadata{
					Quota: &usage.HeaderQuotaMetadata{
						ActiveLimit:          "premium",
						RateLimitReachedType: "primary",
						Primary: &usage.HeaderQuotaWindow{
							UsedPercent: new(100.0),
							ResetAtMS:   textResetSec * 1000,
						},
					},
				}
				ev.RawJSON = `{"response_headers":{"X-Codex-Active-Limit":["imagegen_premium"]}}`
				return ev
			},
			wantCandidate: true,
			wantProvider:  "codex",
			wantResetUnix: textResetSec,
		},
		{
			name: "J_conflict_duplicate_active_limit_key_in_metadata_json_does_not_exempt",
			build: func(t *testing.T) usage.Event {
				ev := baseEvent()
				ev.ResponseMetadataJSON = `{"quota":{"active_limit":"premium","active_limit":"imagegen_premium"}}`
				return ev
			},
			wantCandidate: true,
			wantProvider:  "codex",
			wantResetUnix: futureResetSec,
		},
		{
			name: "J_conflict_structured_imagegen_vs_raw_premium_does_not_exempt",
			build: func(t *testing.T) usage.Event {
				ev := baseEvent()
				ev.ResponseMetadata = &usage.ResponseHeaderMetadata{
					Quota: &usage.HeaderQuotaMetadata{
						ActiveLimit: "imagegen_premium",
					},
				}
				ev.RawJSON = `{"response_headers":{"X-Codex-Active-Limit":["premium"]}}`
				return ev
			},
			wantCandidate: true,
			wantProvider:  "codex",
			wantResetUnix: futureResetSec,
		},
		{
			name: "J_conflict_metadata_json_imagegen_vs_raw_premium_does_not_exempt",
			build: func(t *testing.T) usage.Event {
				ev := baseEvent()
				ev.ResponseMetadataJSON = `{"quota":{"active_limit":"imagegen_premium"}}`
				ev.RawJSON = `{"response_headers":{"X-Codex-Active-Limit":["premium"]}}`
				return ev
			},
			wantCandidate: true,
			wantProvider:  "codex",
			wantResetUnix: futureResetSec,
		},
		{
			name: "J_conflict_raw_multi_value_active_limit_does_not_exempt",
			build: func(t *testing.T) usage.Event {
				ev := baseEvent()
				ev.RawJSON = `{"response_headers":{"X-Codex-Active-Limit":["imagegen_premium","premium"]}}`
				return ev
			},
			wantCandidate: true,
			wantProvider:  "codex",
			wantResetUnix: futureResetSec,
		},
		{
			name: "J_conflict_raw_duplicate_json_key_active_limit_does_not_exempt",
			build: func(t *testing.T) usage.Event {
				ev := baseEvent()
				ev.RawJSON = `{"response_headers":{"x-codex-active-limit":"premium","x-codex-active-limit":"imagegen_premium"}}`
				return ev
			},
			wantCandidate: true,
			wantProvider:  "codex",
			wantResetUnix: futureResetSec,
		},
		{
			name: "J_conflict_structured_imagegen_with_conflicting_raw_header_does_not_exempt",
			build: func(t *testing.T) usage.Event {
				ev := baseEvent()
				ev.ResponseMetadata = &usage.ResponseHeaderMetadata{
					Quota: &usage.HeaderQuotaMetadata{ActiveLimit: "imagegen_premium"},
				}
				ev.RawJSON = `{"response_headers":{"X-Codex-Active-Limit":["imagegen_premium","premium"]}}`
				return ev
			},
			wantCandidate: true,
			wantProvider:  "codex",
			wantResetUnix: futureResetSec,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev := tc.build(t)
			candidate, ok := quotaAutoDisableCandidateFromEvent(ev, "http://cpa", "key", now)
			if ok != tc.wantCandidate {
				t.Fatalf("quotaAutoDisableCandidateFromEvent ok = %v, want %v (candidate=%#v)", ok, tc.wantCandidate, candidate)
			}
			if !tc.wantCandidate {
				if _, hdrOK := codexUsageLimitResetTimeFromHeaders(ev, now); hdrOK {
					t.Fatalf("codexUsageLimitResetTimeFromHeaders unexpectedly returned reset for non-candidate event")
				}
				if ev.FailStatusCode == http.StatusTooManyRequests && ev.ResponseMetadata != nil && codexUsageLimitSignalFromHeaders(ev, ev.ResponseMetadata) {
					t.Fatalf("codexUsageLimitSignalFromHeaders unexpectedly returned true for imagegen event")
				}
				return
			}
			if tc.wantProvider != "" && candidate.Provider != tc.wantProvider {
				t.Fatalf("provider = %q, want %q", candidate.Provider, tc.wantProvider)
			}
			if tc.wantResetUnix > 0 && candidate.ResetAt.Unix() != tc.wantResetUnix {
				t.Fatalf("reset unix = %d, want %d", candidate.ResetAt.Unix(), tc.wantResetUnix)
			}
		})
	}
}

func TestRateLimitAutoDisableWorkerCodexImageGenBoundaryAndSequences(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	buildNormalizedCodexEvent := func(t *testing.T, hash string, activeLimit string, resetAt time.Time, authIndex string, accountID string) usage.Event {
		t.Helper()
		headers := map[string]any{
			"X-Codex-Plan-Type":               []any{"team"},
			"X-Codex-Rate-Limit-Reached-Type": []any{"primary"},
			"X-Codex-Primary-Used-Percent":    []any{"100"},
			"X-Codex-Primary-Reset-At":        []any{fmt.Sprint(resetAt.Unix())},
			"X-Codex-Primary-Window-Minutes":  []any{"300"},
		}
		if activeLimit != "" {
			headers["X-Codex-Active-Limit"] = []any{activeLimit}
		}
		rawObj := map[string]any{
			"timestamp":                now.Format(time.RFC3339Nano),
			"failed":                   true,
			"fail":                     map[string]any{"status_code": 429, "body": fmt.Sprintf(`{"error":{"type":"usage_limit_reached","resets_at":%d}}`, resetAt.Unix())},
			"provider":                 "codex",
			"model":                    "gpt-5.4",
			"endpoint":                 "POST /v1/responses",
			"auth_file_snapshot":       "codex-team.json",
			"auth_index":               authIndex,
			"account_snapshot":         "alice@example.com",
			"auth_account_id_snapshot": accountID,
			"response_headers":         headers,
		}
		rawBytes, err := json.Marshal(rawObj)
		if err != nil {
			t.Fatalf("marshal raw event: %v", err)
		}
		ev, err := usage.NormalizeRaw(rawBytes)
		if err != nil {
			t.Fatalf("NormalizeRaw: %v", err)
		}
		if hash != "" {
			ev.EventHash = hash
		}
		return ev
	}

	drainWorkerJobs := func(w *RateLimitAutoDisableWorker) int {
		processed := 0
		for {
			select {
			case candidate := <-w.jobs:
				w.handleCandidate(ctx, candidate)
				processed++
			default:
				return processed
			}
		}
	}

	t.Run("imagegen_only_produces_zero_management_calls_and_zero_cooldowns", func(t *testing.T) {
		st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		defer st.Close()

		var managementCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			managementCalls.Add(1)
			http.Error(w, "unexpected call", http.StatusInternalServerError)
		}))
		defer srv.Close()

		cfg := collectorpkg.RuntimeConfig{CPAUpstreamURL: srv.URL, ManagementKey: "test-key"}
		worker := NewRateLimitAutoDisableWorker(st, cfg)
		ev := buildNormalizedCodexEvent(t, "evt-img-only", "imagegen_premium", now.Add(24*time.Hour), "auth-codex-1", "ws-team-1")
		worker.HandleUsageEvents(ctx, cfg, []usage.Event{ev})

		if processed := drainWorkerJobs(worker); processed != 0 {
			t.Fatalf("processed jobs = %d, want 0", processed)
		}
		if got := managementCalls.Load(); got != 0 {
			t.Fatalf("management calls = %d, want 0", got)
		}
		active, err := st.QuotaCooldowns.ListActive(ctx)
		if err != nil || len(active) != 0 {
			t.Fatalf("active cooldowns = %#v (err=%v), want empty", active, err)
		}
	})

	t.Run("F_existing_text_cooldown_not_cleared_shortened_or_extended_by_imagegen", func(t *testing.T) {
		st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		defer st.Close()

		disabled := false
		var patches []bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/v8/management/credentials" && r.Method == http.MethodGet:
				_ = json.NewEncoder(w).Encode([]map[string]any{{
					"id":         "runtime-codex-1",
					"name":       "codex-team.json",
					"auth_index": "auth-codex-1",
					"provider":   "codex",
					"email":      "alice@example.com",
					"account_id": "ws-team-1",
					"disabled":   disabled,
				}})
			case r.URL.Path == "/v8/management/credentials/status" && r.Method == http.MethodPatch:
				var body struct {
					Disabled bool `json:"disabled"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				disabled = body.Disabled
				patches = append(patches, body.Disabled)
				w.WriteHeader(http.StatusOK)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		cfg := collectorpkg.RuntimeConfig{CPAUpstreamURL: srv.URL, ManagementKey: "test-key"}
		worker := NewRateLimitAutoDisableWorker(st, cfg)

		textReset := now.Add(5 * time.Hour)
		textEvent := buildNormalizedCodexEvent(t, "evt-text-1", "premium", textReset, "auth-codex-1", "ws-team-1")
		worker.HandleUsageEvents(ctx, cfg, []usage.Event{textEvent})
		if processed := drainWorkerJobs(worker); processed != 1 {
			t.Fatalf("processed text jobs = %d, want 1", processed)
		}
		if !disabled || len(patches) != 1 || !patches[0] {
			t.Fatalf("after text disable: disabled=%v patches=%#v", disabled, patches)
		}
		beforeRows, err := st.QuotaCooldowns.ListActive(ctx)
		if err != nil || len(beforeRows) != 1 {
			t.Fatalf("active cooldowns after text disable = %#v (err=%v)", beforeRows, err)
		}

		// Follow-up longer (24h) and shorter (10m) imagegen events must not modify the active text cooldown.
		imgLong := buildNormalizedCodexEvent(t, "evt-img-long", "imagegen_premium", now.Add(24*time.Hour), "auth-codex-1", "ws-team-1")
		imgShort := buildNormalizedCodexEvent(t, "evt-img-short", "imagegen_premium", now.Add(10*time.Minute), "auth-codex-1", "ws-team-1")
		worker.HandleUsageEvents(ctx, cfg, []usage.Event{imgLong, imgShort})
		if processed := drainWorkerJobs(worker); processed != 0 {
			t.Fatalf("processed imagegen jobs = %d, want 0", processed)
		}
		if len(patches) != 1 {
			t.Fatalf("patches after imagegen events = %#v, want unchanged [true]", patches)
		}
		afterRows, err := st.QuotaCooldowns.ListActive(ctx)
		if err != nil || len(afterRows) != 1 {
			t.Fatalf("active cooldowns after imagegen = %#v (err=%v)", afterRows, err)
		}
		if afterRows[0].RecoverAtMS != beforeRows[0].RecoverAtMS || afterRows[0].EventHash != beforeRows[0].EventHash || afterRows[0].UpdatedAtMS != beforeRows[0].UpdatedAtMS {
			t.Fatalf("cooldown mutated by imagegen event: before=%#v after=%#v", beforeRows[0], afterRows[0])
		}

		// Text cooldown still recovers normally once due.
		worker.enableDue(ctx, textReset.Add(time.Second))
		if disabled || len(patches) != 2 || patches[1] {
			t.Fatalf("after due recovery: disabled=%v patches=%#v", disabled, patches)
		}
	})

	t.Run("G_manually_disabled_credential_receiving_imagegen_is_not_recovered", func(t *testing.T) {
		st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		defer st.Close()

		disabled := true
		var patchCount atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/v8/management/credentials" && r.Method == http.MethodGet:
				_ = json.NewEncoder(w).Encode([]map[string]any{{
					"id":         "runtime-codex-manual",
					"name":       "codex-team.json",
					"auth_index": "auth-codex-1",
					"provider":   "codex",
					"email":      "alice@example.com",
					"account_id": "ws-team-1",
					"disabled":   disabled,
				}})
			case r.URL.Path == "/v8/management/credentials/status" && r.Method == http.MethodPatch:
				patchCount.Add(1)
				http.Error(w, "manual disable must not be patched", http.StatusInternalServerError)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		cfg := collectorpkg.RuntimeConfig{CPAUpstreamURL: srv.URL, ManagementKey: "test-key"}
		worker := NewRateLimitAutoDisableWorker(st, cfg)
		imgEv := buildNormalizedCodexEvent(t, "evt-manual-img", "imagegen_premium", now.Add(time.Hour), "auth-codex-1", "ws-team-1")
		worker.HandleUsageEvents(ctx, cfg, []usage.Event{imgEv})
		if processed := drainWorkerJobs(worker); processed != 0 {
			t.Fatalf("processed jobs = %d, want 0", processed)
		}
		worker.enableDue(ctx, now.Add(48*time.Hour))
		if !disabled || patchCount.Load() != 0 {
			t.Fatalf("manual disable altered: disabled=%v patches=%d", disabled, patchCount.Load())
		}
		active, err := st.QuotaCooldowns.ListActive(ctx)
		if err != nil || len(active) != 0 {
			t.Fatalf("active cooldowns = %#v (err=%v), want empty", active, err)
		}
	})

	t.Run("H_sqlite_persisted_event_preserves_active_limit_and_skips_auto_disable", func(t *testing.T) {
		st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		defer st.Close()

		ev := buildNormalizedCodexEvent(t, "", "imagegen_premium", now.Add(24*time.Hour), "auth-codex-1", "ws-team-1")
		if _, err := st.UsageEvents.InsertBatch(ctx, []model.UsageEvent{ev}); err != nil {
			t.Fatalf("insert usage event: %v", err)
		}
		loaded, err := st.UsageEvents.ListRecent(ctx, 10)
		if err != nil || len(loaded) != 1 {
			t.Fatalf("list recent usage events = %#v (err=%v)", loaded, err)
		}
		if loaded[0].ResponseMetadata == nil || loaded[0].ResponseMetadata.Quota == nil || loaded[0].ResponseMetadata.Quota.ActiveLimit != "imagegen_premium" {
			t.Fatalf("persisted active_limit lost after SQLite round-trip: metadata=%#v json=%q", loaded[0].ResponseMetadata, loaded[0].ResponseMetadataJSON)
		}
		if _, ok := quotaAutoDisableCandidateFromEvent(loaded[0], "http://cpa", "test-key", now); ok {
			t.Fatalf("persisted imagegen event must not create auto-disable candidate")
		}
		// Verify pure ResponseMetadataJSON path after clearing in-memory struct and raw JSON.
		jsonOnly := loaded[0]
		jsonOnly.ResponseMetadata = nil
		jsonOnly.RawJSON = ""
		if _, ok := quotaAutoDisableCandidateFromEvent(jsonOnly, "http://cpa", "test-key", now); ok {
			t.Fatalf("persisted ResponseMetadataJSON-only imagegen event must not create auto-disable candidate")
		}
	})

	t.Run("J_sequence_imagegen_then_text_and_identity_protection_intact", func(t *testing.T) {
		st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		defer st.Close()

		disabled := false
		var patches []bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/v8/management/credentials" && r.Method == http.MethodGet:
				_ = json.NewEncoder(w).Encode([]map[string]any{{
					"id":         "runtime-codex-1",
					"name":       "codex-team.json",
					"auth_index": "auth-codex-1",
					"provider":   "codex",
					"email":      "alice@example.com",
					"account_id": "ws-team-1",
					"disabled":   disabled,
				}})
			case r.URL.Path == "/v8/management/credentials/status" && r.Method == http.MethodPatch:
				var body struct {
					Disabled bool `json:"disabled"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				disabled = body.Disabled
				patches = append(patches, body.Disabled)
				w.WriteHeader(http.StatusOK)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		cfg := collectorpkg.RuntimeConfig{CPAUpstreamURL: srv.URL, ManagementKey: "test-key"}
		worker := NewRateLimitAutoDisableWorker(st, cfg)

		// 1) Imagegen 429 first: must not disable.
		imgEv := buildNormalizedCodexEvent(t, "evt-seq-img", "imagegen_premium", now.Add(24*time.Hour), "auth-codex-1", "ws-team-1")
		worker.HandleUsageEvents(ctx, cfg, []usage.Event{imgEv})
		if processed := drainWorkerJobs(worker); processed != 0 {
			t.Fatalf("step 1 processed jobs = %d, want 0", processed)
		}
		if disabled || len(patches) != 0 {
			t.Fatalf("step 1 unexpected mutation: disabled=%v patches=%#v", disabled, patches)
		}

		// 2) Text 429 for a mismatched workspace (distinct 6h reset): drained alone
		// and verified to produce zero PATCHes and zero cooldown rows.
		wrongWsText := buildNormalizedCodexEvent(t, "evt-seq-wrong-ws", "premium", now.Add(6*time.Hour), "auth-codex-1", "ws-other-999")
		worker.HandleUsageEvents(ctx, cfg, []usage.Event{wrongWsText})
		if processed := drainWorkerJobs(worker); processed != 1 {
			t.Fatalf("step 2 processed jobs = %d, want 1", processed)
		}
		if disabled || len(patches) != 0 {
			t.Fatalf("step 2 wrong-workspace text mutated credential: disabled=%v patches=%#v", disabled, patches)
		}
		if active, err := st.QuotaCooldowns.ListActive(ctx); err != nil || len(active) != 0 {
			t.Fatalf("step 2 active cooldowns = %#v (err=%v), want empty", active, err)
		}

		// 3) Genuine text 429 for the matching credential (5h reset): must disable cleanly.
		goodTextReset := now.Add(5 * time.Hour)
		goodText := buildNormalizedCodexEvent(t, "evt-seq-good-text", "premium", goodTextReset, "auth-codex-1", "ws-team-1")
		worker.HandleUsageEvents(ctx, cfg, []usage.Event{goodText})
		if processed := drainWorkerJobs(worker); processed != 1 {
			t.Fatalf("step 3 processed jobs = %d, want 1", processed)
		}
		if !disabled || len(patches) != 1 || !patches[0] {
			t.Fatalf("step 3 state: disabled=%v patches=%#v", disabled, patches)
		}
		beforeLate, err := st.QuotaCooldowns.ListActive(ctx)
		if err != nil || len(beforeLate) != 1 {
			t.Fatalf("step 3 active cooldowns = %#v (err=%v), want 1", beforeLate, err)
		}
		if beforeLate[0].EventHash != "evt-seq-good-text" || beforeLate[0].RecoverAtMS != goodTextReset.UnixMilli() {
			t.Fatalf("step 3 active cooldown = %#v, want good text event with 5h reset", beforeLate[0])
		}

		// 4) Out-of-order late imagegen 429 with an older observation timestamp:
		// must not alter or extend the active text cooldown.
		lateImg := buildNormalizedCodexEvent(t, "evt-seq-late-img", "imagegen_premium", now.Add(48*time.Hour), "auth-codex-1", "ws-team-1")
		lateImg.TimestampMS = now.Add(-2 * time.Minute).UnixMilli()
		lateImg.Timestamp = now.Add(-2 * time.Minute).Format(time.RFC3339Nano)
		worker.HandleUsageEvents(ctx, cfg, []usage.Event{lateImg})
		if processed := drainWorkerJobs(worker); processed != 0 {
			t.Fatalf("step 4 processed jobs = %d, want 0", processed)
		}
		if !disabled || len(patches) != 1 || !patches[0] {
			t.Fatalf("step 4 state: disabled=%v patches=%#v", disabled, patches)
		}
		afterLate, err := st.QuotaCooldowns.ListActive(ctx)
		if err != nil || len(afterLate) != 1 {
			t.Fatalf("step 4 active cooldowns = %#v (err=%v), want 1", afterLate, err)
		}
		if afterLate[0].EventHash != beforeLate[0].EventHash || afterLate[0].RecoverAtMS != beforeLate[0].RecoverAtMS || afterLate[0].UpdatedAtMS != beforeLate[0].UpdatedAtMS {
			t.Fatalf("step 4 cooldown mutated by out-of-order imagegen: before=%#v after=%#v", beforeLate[0], afterLate[0])
		}
	})

	t.Run("J_normalize_raw_to_worker_preserves_conflicts_and_does_not_revive_exemption", func(t *testing.T) {
		resetUnix := now.Add(5 * time.Hour).Unix()
		baseBody := fmt.Sprintf(`{"error":{"type":"usage_limit_reached","resets_at":%d}}`, resetUnix)

		payloads := map[string]string{
			"stored_premium_vs_header_imagegen": fmt.Sprintf(`{
				"timestamp": %q, "failed": true,
				"fail": {"status_code": 429, "body": %q},
				"provider": "codex", "model": "gpt-5.4", "endpoint": "POST /v1/responses",
				"auth_file_snapshot": "codex-team.json", "auth_index": "auth-codex-1",
				"account_snapshot": "alice@example.com", "auth_account_id_snapshot": "ws-team-1",
				"response_metadata": {"quota": {"active_limit": "premium"}},
				"response_headers": {"X-Codex-Active-Limit": ["imagegen_premium"]}
			}`, now.Format(time.RFC3339Nano), baseBody),
			"string_stored_premium_vs_header_imagegen": fmt.Sprintf(`{
				"timestamp": %q, "failed": true,
				"fail": {"status_code": 429, "body": %q},
				"provider": "codex", "model": "gpt-5.4", "endpoint": "POST /v1/responses",
				"auth_file_snapshot": "codex-team.json", "auth_index": "auth-codex-1",
				"account_snapshot": "alice@example.com", "auth_account_id_snapshot": "ws-team-1",
				"response_metadata": "{\"quota\":{\"active_limit\":\"premium\"}}",
				"response_headers": {"X-Codex-Active-Limit": ["imagegen_premium"]}
			}`, now.Format(time.RFC3339Nano), baseBody),
			"nested_raw_json_premium_vs_header_imagegen": fmt.Sprintf(`{
				"timestamp": %q, "failed": true,
				"fail": {"status_code": 429, "body": %q},
				"provider": "codex", "model": "gpt-5.4", "endpoint": "POST /v1/responses",
				"auth_file_snapshot": "codex-team.json", "auth_index": "auth-codex-1",
				"account_snapshot": "alice@example.com", "auth_account_id_snapshot": "ws-team-1",
				"raw_json": "{\"response_headers\":{\"X-Codex-Active-Limit\":[\"premium\"]}}",
				"response_headers": {"X-Codex-Active-Limit": ["imagegen_premium"]}
			}`, now.Format(time.RFC3339Nano), baseBody),
			"stored_imagegen_vs_duplicate_header_key_conflict": fmt.Sprintf(`{
				"timestamp": %q, "failed": true,
				"fail": {"status_code": 429, "body": %q},
				"provider": "codex", "model": "gpt-5.4", "endpoint": "POST /v1/responses",
				"auth_file_snapshot": "codex-team.json", "auth_index": "auth-codex-1",
				"account_snapshot": "alice@example.com", "auth_account_id_snapshot": "ws-team-1",
				"response_metadata": {"quota": {"active_limit": "imagegen_premium"}},
				"response_headers": {"x-codex-active-limit": "premium", "x-codex-active-limit": "imagegen_premium"}
			}`, now.Format(time.RFC3339Nano), baseBody),
			"stored_imagegen_vs_singleton_bool_header": fmt.Sprintf(`{
				"timestamp": %q, "failed": true,
				"fail": {"status_code": 429, "body": %q},
				"provider": "codex", "model": "gpt-5.4", "endpoint": "POST /v1/responses",
				"auth_file_snapshot": "codex-team.json", "auth_index": "auth-codex-1",
				"account_snapshot": "alice@example.com", "auth_account_id_snapshot": "ws-team-1",
				"response_metadata": {"quota": {"active_limit": "imagegen_premium"}},
				"response_headers": {"X-Codex-Active-Limit": true}
			}`, now.Format(time.RFC3339Nano), baseBody),
			"stored_imagegen_vs_duplicate_container_omitting_limit_in_last": fmt.Sprintf(`{
				"timestamp": %q, "failed": true,
				"fail": {"status_code": 429, "body": %q},
				"provider": "codex", "model": "gpt-5.4", "endpoint": "POST /v1/responses",
				"auth_file_snapshot": "codex-team.json", "auth_index": "auth-codex-1",
				"account_snapshot": "alice@example.com", "auth_account_id_snapshot": "ws-team-1",
				"response_metadata": {"quota": {"active_limit": "imagegen_premium"}},
				"response_headers": {"X-Codex-Active-Limit": "premium"},
				"response_headers": {"X-Codex-Primary-Used-Percent": ["100"]}
			}`, now.Format(time.RFC3339Nano), baseBody),
			"nested_raw_json_object_metadata_duplicate_active_limit": fmt.Sprintf(`{
				"timestamp": %q, "failed": true,
				"fail": {"status_code": 429, "body": %q},
				"provider": "codex", "model": "gpt-5.4", "endpoint": "POST /v1/responses",
				"auth_file_snapshot": "codex-team.json", "auth_index": "auth-codex-1",
				"account_snapshot": "alice@example.com", "auth_account_id_snapshot": "ws-team-1",
				"raw_json": "{\"response_metadata\":{\"quota\":{\"active_limit\":\"premium\",\"active_limit\":\"imagegen_premium\"}}}"
			}`, now.Format(time.RFC3339Nano), baseBody),
			"duplicate_outer_raw_json_premium_then_empty_with_imagegen_header": fmt.Sprintf(`{
				"timestamp": %q, "failed": true,
				"fail": {"status_code": 429, "body": %q},
				"provider": "codex", "model": "gpt-5.4", "endpoint": "POST /v1/responses",
				"auth_file_snapshot": "codex-team.json", "auth_index": "auth-codex-1",
				"account_snapshot": "alice@example.com", "auth_account_id_snapshot": "ws-team-1",
				"raw_json": "{\"response_headers\":{\"X-Codex-Active-Limit\":[\"premium\"]}}",
				"raw_json": "{}",
				"response_headers": {"X-Codex-Active-Limit": ["imagegen_premium"]}
			}`, now.Format(time.RFC3339Nano), baseBody),
			"nested_raw_json_identical_duplicate_containers_with_conflicting_inner_header": fmt.Sprintf(`{
				"timestamp": %q, "failed": true,
				"fail": {"status_code": 429, "body": %q},
				"provider": "codex", "model": "gpt-5.4", "endpoint": "POST /v1/responses",
				"auth_file_snapshot": "codex-team.json", "auth_index": "auth-codex-1",
				"account_snapshot": "alice@example.com", "auth_account_id_snapshot": "ws-team-1",
				"raw_json": "{\"response_headers\":{\"x-codex-active-limit\":\"premium\",\"x-codex-active-limit\":\"imagegen_premium\"},\"response_headers\":{\"x-codex-active-limit\":\"premium\",\"x-codex-active-limit\":\"imagegen_premium\"}}"
			}`, now.Format(time.RFC3339Nano), baseBody),
			"alias_response_headers_imagegen_vs_responseHeaders_premium": fmt.Sprintf(`{
				"timestamp": %q, "failed": true,
				"fail": {"status_code": 429, "body": %q},
				"provider": "codex", "model": "gpt-5.4", "endpoint": "POST /v1/responses",
				"auth_file_snapshot": "codex-team.json", "auth_index": "auth-codex-1",
				"account_snapshot": "alice@example.com", "auth_account_id_snapshot": "ws-team-1",
				"response_headers": {"X-Codex-Active-Limit": ["imagegen_premium"]},
				"responseHeaders": {"X-Codex-Active-Limit": ["premium"]}
			}`, now.Format(time.RFC3339Nano), baseBody),
			"double_nested_raw_json_premium_vs_outer_imagegen_header": func() string {
				innerLeaf, _ := json.Marshal(map[string]any{
					"response_headers": map[string]any{"X-Codex-Active-Limit": []any{"premium"}},
				})
				midLayer, _ := json.Marshal(map[string]any{
					"raw_json": string(innerLeaf),
				})
				outer, _ := json.Marshal(map[string]any{
					"timestamp":                now.Format(time.RFC3339Nano),
					"failed":                   true,
					"fail":                     map[string]any{"status_code": 429, "body": baseBody},
					"provider":                 "codex",
					"model":                    "gpt-5.4",
					"endpoint":                 "POST /v1/responses",
					"auth_file_snapshot":       "codex-team.json",
					"auth_index":               "auth-codex-1",
					"account_snapshot":         "alice@example.com",
					"auth_account_id_snapshot": "ws-team-1",
					"response_headers":         map[string]any{"X-Codex-Active-Limit": []any{"imagegen_premium"}},
					"raw_json":                 string(midLayer),
				})
				return string(outer)
			}(),
		}

		for name, raw := range payloads {
			t.Run(name, func(t *testing.T) {
				st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
				if err != nil {
					t.Fatalf("open store: %v", err)
				}
				defer st.Close()

				disabled := false
				var patches []bool
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch {
					case r.URL.Path == "/v8/management/credentials" && r.Method == http.MethodGet:
						_ = json.NewEncoder(w).Encode([]map[string]any{{
							"id": "runtime-codex-1", "name": "codex-team.json", "auth_index": "auth-codex-1",
							"provider": "codex", "email": "alice@example.com", "account_id": "ws-team-1", "disabled": disabled,
						}})
					case r.URL.Path == "/v8/management/credentials/status" && r.Method == http.MethodPatch:
						var body struct {
							Disabled bool `json:"disabled"`
						}
						if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
							http.Error(w, err.Error(), http.StatusBadRequest)
							return
						}
						disabled = body.Disabled
						patches = append(patches, body.Disabled)
						w.WriteHeader(http.StatusOK)
					default:
						http.NotFound(w, r)
					}
				}))
				defer srv.Close()

				ev, err := usage.NormalizeRaw([]byte(raw))
				if err != nil {
					t.Fatalf("NormalizeRaw: %v", err)
				}
				cfg := collectorpkg.RuntimeConfig{CPAUpstreamURL: srv.URL, ManagementKey: "test-key"}
				worker := NewRateLimitAutoDisableWorker(st, cfg)
				worker.HandleUsageEvents(ctx, cfg, []usage.Event{ev})
				if processed := drainWorkerJobs(worker); processed != 1 {
					t.Fatalf("conflicting event was wrongly exempted: processed=%d, want 1", processed)
				}
				if !disabled || len(patches) != 1 || !patches[0] {
					t.Fatalf("expected text cooldown disable on conflict: disabled=%v patches=%#v", disabled, patches)
				}
				active, err := st.QuotaCooldowns.ListActive(ctx)
				if err != nil || len(active) != 1 || active[0].RecoverAtMS != resetUnix*1000 {
					t.Fatalf("active cooldowns = %#v (err=%v), want 1 with reset %d", active, err, resetUnix*1000)
				}
			})
		}
	})
}
