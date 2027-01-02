package usage

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"
)

func TestParseResponseHeaderMetadataCodexQuotaAndTrace(t *testing.T) {
	base := time.Unix(1_780_000_000, 0)
	metadata := ParseResponseHeaderMetadata(map[string]any{
		"X-Codex-Plan-Type":                            []any{"plus"},
		"X-Codex-Active-Limit":                         []any{"premium"},
		"X-Codex-Primary-Used-Percent":                 []any{"87"},
		"X-Codex-Secondary-Used-Percent":               []any{"12"},
		"X-Codex-Primary-Reset-After-Seconds":          []any{"60"},
		"X-Codex-Secondary-Reset-At":                   []any{"1780003600"},
		"X-Codex-Rate-Limit-Reached-Type":              []any{"primary"},
		"X-OAI-Request-ID":                             []any{"req_123"},
		"CF-Ray":                                       []any{"ray-abc"},
		"Content-Type":                                 []any{"text/event-stream"},
		"Set-Cookie":                                   []any{"session=secret"},
		"Authorization":                                []any{"Bearer secret"},
		"X-Codex-Primary-Over-Secondary-Limit-Percent": []any{"50"},
	}, base)
	if metadata == nil {
		t.Fatal("metadata is nil")
	}
	if metadata.Quota == nil || metadata.Quota.PlanType != "plus" || metadata.Quota.ActiveLimit != "premium" {
		t.Fatalf("quota metadata = %#v", metadata.Quota)
	}
	if metadata.Quota.Primary == nil || metadata.Quota.Primary.UsedPercent == nil || *metadata.Quota.Primary.UsedPercent != 87 {
		t.Fatalf("primary quota = %#v", metadata.Quota.Primary)
	}
	if metadata.Quota.Primary.ResetAtMS != base.Add(time.Minute).UnixMilli() {
		t.Fatalf("primary reset = %d, want %d", metadata.Quota.Primary.ResetAtMS, base.Add(time.Minute).UnixMilli())
	}
	if metadata.Quota.Secondary == nil || metadata.Quota.Secondary.ResetAtMS != time.Unix(1_780_003_600, 0).UnixMilli() {
		t.Fatalf("secondary quota = %#v", metadata.Quota.Secondary)
	}
	if metadata.Trace == nil || metadata.Trace.PrimaryTraceID != "req_123" || metadata.Trace.CFRay != "ray-abc" {
		t.Fatalf("trace metadata = %#v", metadata.Trace)
	}
	if metadata.Response == nil || metadata.Response.ContentType != "text/event-stream" {
		t.Fatalf("response metadata = %#v", metadata.Response)
	}
	derived := DeriveResponseHeaderMetadata(metadata)
	if derived.MetadataJSON == "" || derived.QuotaPlanType != "plus" || derived.TraceID != "req_123" {
		t.Fatalf("derived metadata = %#v", derived)
	}
}

func TestParseResponseHeaderMetadataKeepsRecoverAtOnSummaryWindow(t *testing.T) {
	base := time.Unix(1_780_000_000, 0)
	metadata := ParseResponseHeaderMetadata(map[string]any{
		"X-Codex-Primary-Used-Percent":        []any{"100"},
		"X-Codex-Primary-Reset-After-Seconds": []any{"18000"},
		"X-Codex-Primary-Window-Minutes":      []any{"300"},
		"X-Codex-Secondary-Used-Percent":      []any{"20"},
		"X-Codex-Secondary-Reset-At":          []any{base.Add(7 * 24 * time.Hour).UnixMilli()},
		"X-Codex-Secondary-Window-Minutes":    []any{"10080"},
	}, base)
	if metadata == nil || metadata.Quota == nil {
		t.Fatalf("quota metadata missing: %#v", metadata)
	}
	if metadata.Quota.UsedPercent == nil || *metadata.Quota.UsedPercent != 100 {
		t.Fatalf("used percent = %#v", metadata.Quota.UsedPercent)
	}
	if got, want := metadata.Quota.RecoverAtMS, base.Add(5*time.Hour).UnixMilli(); got != want {
		t.Fatalf("recover at = %d, want %d", got, want)
	}
	if metadata.Quota.SummaryWindowKind != "five_hour" || metadata.Quota.SummaryWindowSource != "primary" {
		t.Fatalf("summary window = %s/%s", metadata.Quota.SummaryWindowKind, metadata.Quota.SummaryWindowSource)
	}
	if metadata.Quota.ReachedWindowKind != "five_hour" || metadata.Quota.ReachedWindowSource != "primary" {
		t.Fatalf("reached window = %s/%s", metadata.Quota.ReachedWindowKind, metadata.Quota.ReachedWindowSource)
	}
}

func TestParseResponseHeaderMetadataSummarizesHighestUsedNonReachedWindow(t *testing.T) {
	base := time.Unix(1_780_000_000, 0)
	metadata := ParseResponseHeaderMetadata(map[string]any{
		"X-Codex-Primary-Used-Percent":        []any{"80"},
		"X-Codex-Primary-Reset-After-Seconds": []any{"18000"},
		"X-Codex-Primary-Window-Minutes":      []any{"300"},
		"X-Codex-Secondary-Used-Percent":      []any{"95"},
		"X-Codex-Secondary-Reset-At":          []any{base.Add(7 * 24 * time.Hour).UnixMilli()},
		"X-Codex-Secondary-Window-Minutes":    []any{"10080"},
	}, base)
	if metadata == nil || metadata.Quota == nil {
		t.Fatalf("quota metadata missing: %#v", metadata)
	}
	if metadata.Quota.UsedPercent == nil || *metadata.Quota.UsedPercent != 95 {
		t.Fatalf("used percent = %#v", metadata.Quota.UsedPercent)
	}
	if got, want := metadata.Quota.RecoverAtMS, base.Add(7*24*time.Hour).UnixMilli(); got != want {
		t.Fatalf("recover at = %d, want %d", got, want)
	}
	if metadata.Quota.SummaryWindowKind != "weekly" || metadata.Quota.SummaryWindowSource != "secondary" {
		t.Fatalf("summary window = %s/%s", metadata.Quota.SummaryWindowKind, metadata.Quota.SummaryWindowSource)
	}
	if metadata.Quota.ReachedWindowKind != "" || metadata.Quota.ReachedWindowSource != "" {
		t.Fatalf("reached window = %s/%s", metadata.Quota.ReachedWindowKind, metadata.Quota.ReachedWindowSource)
	}
}

func TestParseResponseHeaderMetadataErrors(t *testing.T) {
	base := time.Unix(1_780_000_000, 0)
	metadata := ParseResponseHeaderMetadata(map[string]any{
		"Retry-After":                  []any{"120"},
		"X-OpenAI-IDE-Error-Code":      []any{"token_invalidated"},
		"X-OpenAI-Authorization-Error": []any{"identity_edge_internal_error"},
		"X-OpenAI-IDE-Root-Error-Code": []any{"token_revoked"},
		"X-RateLimit-Bypass":           []any{"ModelRequestRateLimit"},
		"X-Should-Retry":               []any{"false"},
		"X-CloudAICompanion-Trace-ID":  []any{"ag-trace"},
		"Server-Timing":                []any{"dur=42"},
		"X-MiFE-Upstream-Status":       []any{"200"},
		"X-OneAPI-Request-ID":          []any{"oneapi-1"},
		"X-Zeabur-Request-ID":          []any{"z-1"},
	}, base)
	if metadata == nil || metadata.Errors == nil {
		t.Fatalf("errors metadata missing: %#v", metadata)
	}
	if metadata.Errors.Kind != "auth" || metadata.Errors.Code != "token_revoked" {
		t.Fatalf("errors = %#v", metadata.Errors)
	}
	if metadata.Errors.RetryAfterRecoverAtMS != base.Add(120*time.Second).UnixMilli() {
		t.Fatalf("retry-after recover = %d", metadata.Errors.RetryAfterRecoverAtMS)
	}
	if metadata.Errors.ShouldRetry == nil || *metadata.Errors.ShouldRetry {
		t.Fatalf("should retry = %#v, want false", metadata.Errors.ShouldRetry)
	}
	if metadata.Providers == nil ||
		metadata.Providers.AntigravityTraceID != "ag-trace" ||
		metadata.Providers.MiFEUpstreamStatus != "200" ||
		metadata.Providers.OneAPIRequestID != "oneapi-1" {
		t.Fatalf("provider metadata = %#v", metadata.Providers)
	}
}

func TestParseResponseHeaderMetadataXAIDiagnostics(t *testing.T) {
	metadata := ParseResponseHeaderMetadata(map[string]any{
		"X-Ratelimit-Limit-Requests":     []any{"21"},
		"X-Ratelimit-Remaining-Requests": []any{"20"},
		"X-Ratelimit-Limit-Tokens":       []any{"1000000"},
		"X-Ratelimit-Remaining-Tokens":   []any{"999000"},
		"X-Data-Retention":               []any{"zdr"},
		"X-Zero-Data-Retention":          []any{"true"},
		"Traceparent":                    []any{"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"},
		"X-Internal-Token":               []any{"must-not-leak"},
	}, time.Unix(1_780_000_000, 0))
	if metadata == nil || metadata.RateLimit == nil || metadata.DataPolicy == nil || metadata.Trace == nil {
		t.Fatalf("metadata = %#v", metadata)
	}
	if metadata.RateLimit.Requests == nil || metadata.RateLimit.Requests.Limit == nil || *metadata.RateLimit.Requests.Limit != 21 || metadata.RateLimit.Requests.Remaining == nil || *metadata.RateLimit.Requests.Remaining != 20 {
		t.Fatalf("request rate limit = %#v", metadata.RateLimit.Requests)
	}
	if metadata.RateLimit.Tokens == nil || metadata.RateLimit.Tokens.Limit == nil || *metadata.RateLimit.Tokens.Limit != 1_000_000 || metadata.RateLimit.Tokens.Remaining == nil || *metadata.RateLimit.Tokens.Remaining != 999_000 {
		t.Fatalf("token rate limit = %#v", metadata.RateLimit.Tokens)
	}
	if metadata.DataPolicy.RetentionMode != "zdr" || metadata.DataPolicy.ZeroRetention == nil || !*metadata.DataPolicy.ZeroRetention {
		t.Fatalf("data policy = %#v", metadata.DataPolicy)
	}
	if metadata.Trace.Traceparent != "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01" {
		t.Fatalf("traceparent = %#v", metadata.Trace.Traceparent)
	}
	if metadata.Trace.PrimaryTraceID != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatalf("primary trace id should be compact W3C trace-id, got %#v", metadata.Trace)
	}
}

func TestParseResponseHeaderMetadataRejectsInvalidTraceparent(t *testing.T) {
	metadata := ParseResponseHeaderMetadata(map[string]any{
		"Traceparent":  []any{"Bearer sk-sensitive"},
		"X-Request-ID": []any{"req-safe"},
	}, time.Unix(1_780_000_000, 0))
	if metadata == nil || metadata.Trace == nil {
		t.Fatalf("metadata = %#v", metadata)
	}
	if metadata.Trace.Traceparent != "" || metadata.Trace.PrimaryTraceID != "req-safe" {
		t.Fatalf("trace = %#v", metadata.Trace)
	}
	data, err := json.Marshal(metadata)
	if err != nil {
		t.Fatalf("marshal metadata: %v", err)
	}
	if strings.Contains(string(data), "sk-sensitive") {
		t.Fatalf("metadata leaked invalid traceparent: %s", data)
	}

	for _, invalid := range []string{
		"ff-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		"00-00000000000000000000000000000000-00f067aa0ba902b7-01",
		"00-4bf92f3577b34da6a3ce929d0e0e4736-0000000000000000-01",
	} {
		if got := normalizeTraceparent(invalid); got != "" {
			t.Fatalf("normalizeTraceparent(%q) = %q", invalid, got)
		}
	}
}

func TestResponseHeaderMetadataFromRecordMergesXAIProviderUsage(t *testing.T) {
	base := time.Unix(1_784_543_105, 0)
	metadata := ResponseHeaderMetadataFromRecord(map[string]any{
		"provider": "xai",
		"fail": map[string]any{
			"status_code": 429,
			"body":        `{"code":"subscription:free-usage-exhausted","error":"You've used all the included free usage for model grok-4.5-build-free for now. Usage resets over a rolling 24-hour window — tokens (actual/limit): 1024413/1000000."}`,
		},
		"response_headers": map[string]any{
			"Retry-After": []any{"90"},
		},
	}, base)
	if metadata == nil || metadata.ProviderUsage == nil {
		t.Fatalf("metadata = %#v", metadata)
	}
	// Transport Retry-After must not override free-usage rolling-window recovery.
	if metadata.ProviderUsage.RecoverAtMS != base.Add(24*time.Hour).UnixMilli() || !metadata.ProviderUsage.RecoverAtEstimated {
		t.Fatalf("provider usage recovery = %#v", metadata.ProviderUsage)
	}
	if metadata.Errors == nil || metadata.Errors.RetryAfterRecoverAtMS != base.Add(90*time.Second).UnixMilli() {
		t.Fatalf("transport retry-after should remain on errors = %#v", metadata.Errors)
	}
}

func TestResponseHeaderMetadataFromRecordEnrichesExistingMetadataWithHeaders(t *testing.T) {
	metadata := ResponseHeaderMetadataFromRecord(map[string]any{
		"response_metadata": map[string]any{
			"trace": map[string]any{
				"request_id":        "req-existing",
				"client_request_id": "client-existing",
			},
		},
		"raw_json": `{"response_headers":{"X-Ratelimit-Limit-Requests":["21"],"X-Ratelimit-Remaining-Requests":["20"]}}`,
		"response_headers": map[string]any{
			"X-Data-Retention": []any{"zdr"},
			"X-Zero-Retention": []any{"true"},
		},
	}, time.Unix(1_780_000_000, 0))
	if metadata == nil {
		t.Fatal("metadata is nil")
	}
	if metadata.Trace == nil || metadata.Trace.RequestID != "req-existing" || metadata.Trace.ClientRequestID != "client-existing" {
		t.Fatalf("existing trace fields were not preserved: %#v", metadata.Trace)
	}
	if metadata.RateLimit == nil || metadata.RateLimit.Requests == nil || metadata.RateLimit.Requests.Remaining == nil || *metadata.RateLimit.Requests.Remaining != 20 {
		t.Fatalf("same-record rate limit headers were ignored: %#v", metadata.RateLimit)
	}
	if metadata.DataPolicy == nil || metadata.DataPolicy.ZeroRetention == nil || !*metadata.DataPolicy.ZeroRetention {
		t.Fatalf("same-record data policy headers were ignored: %#v", metadata.DataPolicy)
	}
}

func TestMergeResponseHeaderMetadataReplacesStaleEstimatedRecovery(t *testing.T) {
	estimated := true
	reported := false
	existing := &ResponseHeaderMetadata{ProviderUsage: &ProviderUsageMetadata{
		Provider: "xai", Code: xaiFreeUsageExhaustedCode, RecoverAtMS: 1_900_000_000_000, RecoverAtEstimated: estimated,
	}}
	overlay := &ResponseHeaderMetadata{ProviderUsage: &ProviderUsageMetadata{
		Provider: "xai", Code: xaiFreeUsageExhaustedCode, RecoverAtMS: 2_000_000_000_000, RecoverAtEstimated: reported,
	}}
	merged := MergeResponseHeaderMetadata(existing, overlay)
	if merged == nil || merged.ProviderUsage == nil || merged.ProviderUsage.RecoverAtMS != 2_000_000_000_000 || merged.ProviderUsage.RecoverAtEstimated {
		t.Fatalf("stale estimated recovery was not replaced: %#v", merged)
	}
}

func TestMergeResponseHeaderMetadataPreservesReportedRecoveryOverEstimate(t *testing.T) {
	existing := &ResponseHeaderMetadata{ProviderUsage: &ProviderUsageMetadata{
		Provider: "xai", Code: xaiFreeUsageExhaustedCode, RecoverAtMS: 2_000_000_000_000,
	}}
	overlay := &ResponseHeaderMetadata{ProviderUsage: &ProviderUsageMetadata{
		Provider: "xai", Code: xaiFreeUsageExhaustedCode, Actual: int64Pointer(1_024_413),
		RecoverAtMS: 1_900_000_000_000, RecoverAtEstimated: true,
	}}
	merged := MergeResponseHeaderMetadata(existing, overlay)
	if merged == nil || merged.ProviderUsage == nil || merged.ProviderUsage.RecoverAtMS != 2_000_000_000_000 || merged.ProviderUsage.RecoverAtEstimated {
		t.Fatalf("reported recovery was overwritten by estimate: %#v", merged)
	}
	if merged.ProviderUsage.Actual == nil || *merged.ProviderUsage.Actual != 1_024_413 {
		t.Fatalf("overlay usage fields were not merged: %#v", merged.ProviderUsage)
	}
}

func TestResponseHeaderMetadataFromRecordPreservesImportedReportedRecovery(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	reportedRecoverAt := base.Add(6 * time.Hour).UnixMilli()
	metadata := ResponseHeaderMetadataFromRecord(map[string]any{
		"provider": "xai",
		"response_metadata": map[string]any{
			"provider_usage": map[string]any{
				"provider":      "xai",
				"code":          xaiFreeUsageExhaustedCode,
				"recover_at_ms": reportedRecoverAt,
			},
		},
		"raw_json": `{"provider":"xai","fail":{"status_code":429,"body":"{\"code\":\"subscription:free-usage-exhausted\",\"error\":\"tokens (actual/limit): 1024413/1000000\"}"}}`,
	}, base)
	if metadata == nil || metadata.ProviderUsage == nil || metadata.ProviderUsage.RecoverAtMS != reportedRecoverAt || metadata.ProviderUsage.RecoverAtEstimated {
		t.Fatalf("imported reported recovery was not preserved: %#v", metadata)
	}
	if metadata.ProviderUsage.Actual == nil || *metadata.ProviderUsage.Actual != 1_024_413 {
		t.Fatalf("raw usage evidence was not merged: %#v", metadata.ProviderUsage)
	}
}

func TestParseResponseHeaderMetadataRejectsFractionalIntegerHeaders(t *testing.T) {
	metadata := ParseResponseHeaderMetadata(map[string]any{
		"Content-Length":                 []any{"42.5"},
		"X-Ratelimit-Limit-Requests":     []any{"21.5"},
		"X-Ratelimit-Remaining-Requests": []any{"20"},
	}, time.Unix(1_780_000_000, 0))
	if metadata == nil || metadata.Response != nil && metadata.Response.ContentLength != nil {
		t.Fatalf("fractional content length was accepted: %#v", metadata)
	}
	if metadata.RateLimit == nil || metadata.RateLimit.Requests == nil || metadata.RateLimit.Requests.Limit != nil || metadata.RateLimit.Requests.Remaining == nil || *metadata.RateLimit.Requests.Remaining != 20 {
		t.Fatalf("fractional rate limit was accepted: %#v", metadata.RateLimit)
	}
}

func TestResponseHeaderMetadataFromRecordFallsBackToRawJSON(t *testing.T) {
	base := time.Unix(1_780_000_000, 0)
	metadata := ResponseHeaderMetadataFromRecord(map[string]any{
		"raw_json": `{"response_headers":{"X-Request-ID":["req-fallback"],"Content-Length":["42"]}}`,
	}, base)
	if metadata == nil || metadata.Trace == nil || metadata.Trace.PrimaryTraceID != "req-fallback" {
		t.Fatalf("metadata = %#v", metadata)
	}
	if metadata.Response == nil || metadata.Response.ContentLength == nil || *metadata.Response.ContentLength != 42 {
		t.Fatalf("response metadata = %#v", metadata.Response)
	}
}

func TestParseResponseHeaderMetadataIgnoresNonScalarHeaderValues(t *testing.T) {
	metadata := ParseResponseHeaderMetadata(map[string]any{
		"X-OAI-Request-ID": []any{
			map[string]any{"secret": "sk-sensitive"},
			"req-safe",
		},
		"X-Request-ID": map[string]any{"token": "sk-leak"},
		"Set-Cookie":   []any{"session=secret"},
	}, time.Unix(1_780_000_000, 0))
	if metadata == nil || metadata.Trace == nil {
		t.Fatalf("trace metadata missing: %#v", metadata)
	}
	if metadata.Trace.PrimaryTraceID != "req-safe" {
		t.Fatalf("primary trace id = %q", metadata.Trace.PrimaryTraceID)
	}
	data, err := json.Marshal(metadata)
	if err != nil {
		t.Fatalf("marshal metadata: %v", err)
	}
	if strings.Contains(string(data), "sk-sensitive") || strings.Contains(string(data), "sk-leak") || strings.Contains(string(data), "session=secret") {
		t.Fatalf("metadata leaked unsafe header value: %s", data)
	}
}

func TestParseResponseHeaderMetadataIgnoresFutureHeaderCandidates(t *testing.T) {
	metadata := ParseResponseHeaderMetadata(map[string]any{
		"X-Error-JSON":               []any{"eyJlcnJvciI6eyJjb2RlIjoidG9rZW5fcmV2b2tlZCJ9fQ=="},
		"X-Codex-Promo-Message":      []any{"Start a free trial of Plus today"},
		"X-Codex-Promo-Campaign-ID":  []any{"plus-1-month-free"},
		"X-OpenAI-Internal-Caller":   []any{"unknown_through_ide"},
		"X-Zeabur-IP-Country":        []any{"US"},
		"Date":                       []any{"Tue, 23 Jun 2026 10:48:17 GMT"},
		"Cache-Control":              []any{"no-cache"},
		"Strict-Transport-Security":  []any{"max-age=31536000"},
		"Content-Security-Policy":    []any{"default-src 'none'"},
		"X-Content-Type-Options":     []any{"nosniff"},
		"Cross-Origin-Opener-Policy": []any{"same-origin-allow-popups"},
		"Timing-Allow-Origin":        []any{"*"},
		"Alt-Svc":                    []any{`h3=":443"; ma=86400`},
		"Nel":                        []any{`{"max_age":604800}`},
		"Report-To":                  []any{`{"group":"cf-nel"}`},
		"X-Frame-Options":            []any{"DENY"},
	}, time.Unix(1_780_000_000, 0))
	if metadata != nil {
		t.Fatalf("future header candidates should not be structured yet: %#v", metadata)
	}
}

func TestResponseHeaderMetadataFromRecordSanitizesImportedMetadata(t *testing.T) {
	metadata := ResponseHeaderMetadataFromRecord(map[string]any{
		"response_metadata": map[string]any{
			"errors": map[string]any{
				"authorization_error": "sk-sensitivetoken123456789012345678901234",
				"code":                "token_revoked",
				"kind":                "auth",
			},
			"trace": map[string]any{
				"primary_trace_id": "Bearer secretvalue",
			},
			"response": map[string]any{
				"content_disposition": `attachment; filename="alice@example.com"`,
			},
		},
	}, time.Unix(1_780_000_000, 0))
	if metadata == nil || metadata.Errors == nil || metadata.Trace == nil || metadata.Response == nil {
		t.Fatalf("metadata missing: %#v", metadata)
	}
	data, err := json.Marshal(metadata)
	if err != nil {
		t.Fatalf("marshal metadata: %v", err)
	}
	text := string(data)
	for _, secret := range []string{"sk-sensitivetoken123456789012345678901234", "Bearer secretvalue", "alice@example.com"} {
		if strings.Contains(text, secret) {
			t.Fatalf("metadata leaked %q: %s", secret, text)
		}
	}
	if metadata.Errors.Code != "token_revoked" || metadata.Errors.Kind != "auth" {
		t.Fatalf("metadata error classification = %#v", metadata.Errors)
	}
}

func TestClaudeQuotaHeadersPHXFixtures(t *testing.T) {
	for _, tc := range []struct {
		code                  int
		five, seven, overage  string
		wantsFive, wantsSeven float64
	}{
		{200, "0.28", "0.32", "rejected", 28, 32},
		{499, "0", "0.28", "allowed", 0, 28},
		{429, "1", "0.32", "rejected", 100, 32},
	} {
		base := time.Unix(1794538800, 0)
		metadata := ResponseHeaderMetadataFromRecord(map[string]any{
			"fail_status_code": tc.code,
			"response_headers": map[string]any{
				"Anthropic-Ratelimit-Unified-5H-Utilization":        []any{tc.five},
				claudeQuotaHeaderPrefix + "5h-reset":                "1794542400.350",
				claudeQuotaHeaderPrefix + "5h-status":               " ALLOWED ",
				claudeQuotaHeaderPrefix + "7d-utilization":          tc.seven,
				claudeQuotaHeaderPrefix + "7d-reset":                time.Unix(1794654000, 0).UTC().Format(time.RFC3339),
				claudeQuotaHeaderPrefix + "7d-status":               "allowed_warning",
				claudeQuotaHeaderPrefix + "status":                  "allowed_warning",
				claudeQuotaHeaderPrefix + "reset":                   "1794542400",
				claudeQuotaHeaderPrefix + "representative-claim":    "five_hour",
				claudeQuotaHeaderPrefix + "overage-status":          tc.overage,
				claudeQuotaHeaderPrefix + "overage-disabled-reason": "org_level_disabled",
				claudeQuotaHeaderPrefix + "overage-reset":           "1796000000",
				claudeQuotaHeaderPrefix + "7d_oi-status":            "allowed",
				claudeQuotaHeaderPrefix + "7d_oi-reset":             "1794654000",
				"Request-Id":                                        "req_abc123", "X-Request-ID": "other-id",
			},
		}, base)
		if metadata == nil || metadata.ClaudeQuota == nil {
			t.Fatalf("HTTP %d: missing Claude quota", tc.code)
		}
		q := metadata.ClaudeQuota
		if q.FiveHour == nil || q.FiveHour.UsedPercent == nil || math.Abs(*q.FiveHour.UsedPercent-tc.wantsFive) > 1e-9 || q.FiveHour.ResetAtMS != 1794542400350 || q.FiveHour.Status != "allowed" ||
			q.SevenDay == nil || q.SevenDay.UsedPercent == nil || math.Abs(*q.SevenDay.UsedPercent-tc.wantsSeven) > 1e-9 || q.SevenDay.ResetAtMS != 1794654000000 || q.SevenDay.Status != "allowed_warning" {
			t.Fatalf("HTTP %d: five=%+v seven=%+v", tc.code, q.FiveHour, q.SevenDay)
		}
		if q.UnifiedStatus != "allowed_warning" || q.UnifiedResetAtMS != 1794542400000 || q.RepresentativeClaim != "five_hour" || q.OverageStatus != tc.overage || q.OverageDisabledReason != "org_level_disabled" || q.OverageResetAtMS != 1796000000000 || q.SevenDayOIStatus != "allowed" || q.SevenDayOIResetAtMS != 1794654000000 {
			t.Fatalf("unified diagnostics: %+v", q)
		}
		if metadata.Trace.AnthropicRequestID != "req_abc123" || metadata.Trace.RequestID != "other-id" || metadata.Trace.PrimaryTraceID != "other-id" {
			t.Fatalf("trace: %+v", metadata.Trace)
		}
		derived := DeriveResponseHeaderMetadata(metadata)
		if metadata.Quota != nil || derived.QuotaUsedPercent != nil || derived.QuotaRecoverAtMS != 0 || derived.QuotaPlanType != "" {
			t.Fatalf("Claude populated Codex quota: %+v", derived)
		}
		encoded, err := json.Marshal(metadata)
		if err != nil {
			t.Fatal(err)
		}
		roundTrip := ResponseHeaderMetadataFromJSON(string(encoded))
		if roundTrip == nil || roundTrip.ClaudeQuota.FiveHour.UsedPercent == nil {
			t.Fatalf("round trip: %s", encoded)
		}
	}
}

func TestClaudeQuotaHeadersFailClosedPerField(t *testing.T) {
	for _, bad := range []any{"-0.01", "1.001", "NaN", "+Inf", "0.28%", "0.28, 0.32", []any{"", "0.28"}, []string{"0.28", "0.32"}, []any{nil, "0.28"}} {
		got := ParseResponseHeaderMetadata(map[string]any{
			claudeQuotaHeaderPrefix + "5h-utilization": bad,
			claudeQuotaHeaderPrefix + "5h-reset":       "9223372036854776",
			claudeQuotaHeaderPrefix + "5h-status":      "unknown",
			claudeQuotaHeaderPrefix + "7d-utilization": []string{"0.32", "0.32"},
		}, time.Time{})
		if got == nil || got.ClaudeQuota == nil || got.ClaudeQuota.FiveHour != nil || got.ClaudeQuota.SevenDay.UsedPercent == nil {
			t.Errorf("bad utilization %#v: %+v", bad, got)
		}
	}
	got := ParseResponseHeaderMetadata(map[string]any{
		claudeQuotaHeaderPrefix + "5h-reset": "0", strings.ToUpper(claudeQuotaHeaderPrefix + "5h-reset"): "1794542400",
		claudeQuotaHeaderPrefix + "5h-status": "allowed", strings.ToUpper(claudeQuotaHeaderPrefix + "5h-status"): "rejected",
		claudeQuotaHeaderPrefix + "7d-reset":          "Tue, 10 Nov 2026 12:00:00 GMT",
		claudeQuotaHeaderPrefix + "unexpected-status": "rejected",
	}, time.Time{})
	if got.ClaudeQuota.FiveHour != nil || got.ClaudeQuota.SevenDay.ResetAtMS != time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatalf("duplicate or HTTP-date handling: %+v", got.ClaudeQuota)
	}
	if isResponseHeaderAllowed(claudeQuotaHeaderPrefix+"unexpected-status") || parseClaudeReset("60") != 60000 || parseClaudeReset("1794542400000") != 1794542400000000 {
		t.Fatal("allowlist or seconds-only contract violated")
	}
	for _, bad := range []any{"req_ok\r\n", strings.Repeat("a", 257), "Bearer fictitious-secret", "sk-ant-123456789012345678901234567890", []string{"", "req_ok"}, []string{"req_a", "req_b"}} {
		got := ParseResponseHeaderMetadata(map[string]any{"request-id": bad, "x-request-id": "safe"}, time.Time{})
		if got.Trace.AnthropicRequestID != "" || got.Trace.RequestID != "safe" {
			t.Errorf("ignored bad request-id %#v: %+v", bad, got.Trace)
		}
	}
}

func TestClaudeQuotaMetadataValidatesStructuredAndMergedFields(t *testing.T) {
	got := ResponseHeaderMetadataFromJSON(`{"trace":{"request_id":"safe","anthropic_request_id":"req_bad\n"}, "claude_quota":{"five_hour":{"used_percent":101,"reset_at_ms":9223372036854775809,"status":"allowed","STATUS":"rejected"},"seven_day":{"used_percent":0,"reset_at_ms":1794542400350,"status":" ALLOWED_WARNING "}}}`)
	if got == nil || got.ClaudeQuota.FiveHour != nil || got.ClaudeQuota.SevenDay.UsedPercent == nil || *got.ClaudeQuota.SevenDay.UsedPercent != 0 || got.ClaudeQuota.SevenDay.Status != "allowed_warning" || got.Trace.AnthropicRequestID != "" {
		t.Fatalf("structured metadata: %+v", got)
	}
	merged := MergeResponseHeaderMetadata(got, &ResponseHeaderMetadata{ClaudeQuota: &ClaudeHeaderQuotaMetadata{
		FiveHour: &ClaudeHeaderQuotaWindow{UsedPercent: float64Pointer(math.NaN()), ResetAtMS: -1},
		SevenDay: &ClaudeHeaderQuotaWindow{Status: "rejected", UsedPercent: float64Pointer(101)},
	}})
	if merged == nil || merged.ClaudeQuota.FiveHour != nil || merged.ClaudeQuota.SevenDay.Status != "" || merged.ClaudeQuota.SevenDay.UsedPercent == nil || *merged.ClaudeQuota.SevenDay.UsedPercent != 0 || merged.ClaudeQuota.SevenDay.ResetAtMS != 1794542400350 {
		t.Fatalf("invalid overlay affected a sibling field: %+v", merged)
	}
}

func TestClaudeRawHeadersRejectRepeatedJSONKeys(t *testing.T) {
	raw := `{"timestamp":"2026-11-13T04:20:00Z","provider":"claude","auth_type":"oauth","response_headers":{"anthropic-ratelimit-unified-5h-status":"allowed","anthropic-ratelimit-unified-5h-status":"rejected","anthropic-ratelimit-unified-7d-utilization":["0"],"request-id":"req_a","Request-ID":"req_b","x-request-id":"safe"}}`
	event, err := NormalizeRaw([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	for _, got := range []*ResponseHeaderMetadata{event.ResponseMetadata, ParseResponseHeaderMetadataFromRawJSON(raw, time.Time{}), ParseResponseHeaderMetadataFromRawJSON(event.RawJSON, time.Time{})} {
		if got == nil || got.ClaudeQuota == nil || got.ClaudeQuota.FiveHour != nil || got.ClaudeQuota.SevenDay == nil || got.ClaudeQuota.SevenDay.UsedPercent == nil || *got.ClaudeQuota.SevenDay.UsedPercent != 0 || got.Trace == nil || got.Trace.AnthropicRequestID != "" || got.Trace.RequestID != "safe" {
			t.Fatalf("repeated keys were trusted or affected sibling evidence: %+v", got)
		}
	}
}

func TestCodexActiveLimitHeaderConflictAndMergeSemantics(t *testing.T) {
	base := time.Unix(1_780_000_000, 0)

	t.Run("consistent_case_insensitive_values_accepted", func(t *testing.T) {
		got := ParseResponseHeaderMetadata(map[string]any{
			"X-Codex-Active-Limit": []any{"imagegen_premium", "IMAGEGEN_PREMIUM"},
		}, base)
		if got == nil || got.Quota == nil || !IsCodexImageGenActiveLimit(got.Quota.ActiveLimit) {
			t.Fatalf("expected unambiguous imagegen_premium, got %+v", got)
		}
	})

	t.Run("conflicting_multi_value_and_case_keys_cleared", func(t *testing.T) {
		for name, headers := range map[string]map[string]any{
			"multi_value_array": {
				"X-Codex-Active-Limit":         []any{"imagegen_premium", "premium"},
				"X-Codex-Primary-Used-Percent": []any{"100"},
			},
			"case_split_keys": {
				"X-Codex-Active-Limit":         []any{"imagegen_premium"},
				"x-codex-active-limit":         []any{"premium"},
				"X-Codex-Primary-Used-Percent": []any{"100"},
			},
			"empty_mixed_with_value": {
				"X-Codex-Active-Limit":         []any{"", "imagegen_premium"},
				"X-Codex-Primary-Used-Percent": []any{"100"},
			},
			"control_char_value": {
				"X-Codex-Active-Limit":         []any{"imagegen_premium\r\n"},
				"X-Codex-Primary-Used-Percent": []any{"100"},
			},
		} {
			t.Run(name, func(t *testing.T) {
				got := ParseResponseHeaderMetadata(headers, base)
				if got == nil || got.Quota == nil {
					t.Fatalf("expected sibling quota field preserved, got %+v", got)
				}
				if got.Quota.ActiveLimit != "" {
					t.Fatalf("conflicting/malformed active_limit must be cleared, got %q", got.Quota.ActiveLimit)
				}
			})
		}
	})

	t.Run("raw_json_duplicate_active_limit_key_cleared_and_flagged", func(t *testing.T) {
		raw := `{"timestamp":"2026-11-13T04:20:00Z","provider":"codex","response_headers":{"x-codex-active-limit":"premium","x-codex-active-limit":"imagegen_premium","x-codex-primary-used-percent":["100"]}}`
		event, err := NormalizeRaw([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if event.ResponseMetadata == nil || event.ResponseMetadata.Quota == nil {
			t.Fatalf("sibling quota metadata missing: %+v", event.ResponseMetadata)
		}
		if event.ResponseMetadata.Quota.ActiveLimit != "" {
			t.Fatalf("duplicate raw active_limit was trusted: %q", event.ResponseMetadata.Quota.ActiveLimit)
		}
		if limit, conflict := CodexActiveLimitFromRawJSON(raw); limit != "" || !conflict {
			t.Fatalf("CodexActiveLimitFromRawJSON = (%q, %v), want (\"\", true)", limit, conflict)
		}
	})

	t.Run("record_three_source_conflict_does_not_revive_active_limit", func(t *testing.T) {
		got := ResponseHeaderMetadataFromRecord(map[string]any{
			"response_metadata": map[string]any{
				"quota": map[string]any{"active_limit": "premium", "used_percent": 100},
			},
			"raw_json": `{"response_headers":{"X-Codex-Active-Limit":["imagegen_premium"]}}`,
			"response_headers": map[string]any{
				"X-Codex-Active-Limit": []any{"imagegen_premium"},
			},
		}, base)
		if got == nil || got.Quota == nil {
			t.Fatalf("expected quota metadata, got %+v", got)
		}
		if got.Quota.ActiveLimit != "" {
			t.Fatalf("three-source conflict revived active_limit = %q, want empty", got.Quota.ActiveLimit)
		}
	})

	t.Run("record_missing_stored_active_limit_enriched_from_raw_json", func(t *testing.T) {
		got := ResponseHeaderMetadataFromRecord(map[string]any{
			"response_metadata": map[string]any{
				"quota": map[string]any{"used_percent": 100},
			},
			"raw_json": `{"response_headers":{"X-Codex-Active-Limit":["imagegen_premium"]}}`,
		}, base)
		if got == nil || got.Quota == nil || got.Quota.ActiveLimit != "imagegen_premium" {
			t.Fatalf("expected active_limit enriched from raw_json, got %+v", got)
		}
	})

	t.Run("metadata_json_conflict_and_malformed_detection", func(t *testing.T) {
		if limit, conflict := CodexActiveLimitFromMetadataJSON(`{"quota":{"active_limit":"imagegen_premium"}}`); limit != "imagegen_premium" || conflict {
			t.Fatalf("valid metadata JSON = (%q, %v)", limit, conflict)
		}
		if limit, conflict := CodexActiveLimitFromMetadataJSON(`{}`); limit != "" || conflict {
			t.Fatalf("empty object metadata JSON = (%q, %v)", limit, conflict)
		}
		for _, bad := range []string{
			`{"quota":{"active_limit":`,
			`{"quota":{"active_limit":123}}`,
			`{"quota":{"active_limit":null}}`,
			`{"quota":{"active_limit":"imagegen_premium","active_limit_conflict":null}}`,
			`{"quota":{"active_limit":"","active_limit":"imagegen_premium"}}`,
			`{"quota":{"active_limit":"premium","active_limit":"imagegen_premium"}}`,
		} {
			if limit, conflict := CodexActiveLimitFromMetadataJSON(bad); limit != "" || !conflict {
				t.Fatalf("bad metadata JSON %s = (%q, %v), want (\"\", true)", bad, limit, conflict)
			}
		}
	})

	t.Run("singleton_non_string_headers_are_rejected_and_veto_stored_image_limit", func(t *testing.T) {
		for name, badVal := range map[string]any{
			"null":        nil,
			"bool":        true,
			"number":      123,
			"object":      map[string]any{"pool": "imagegen_premium"},
			"empty_array": []any{},
		} {
			t.Run(name, func(t *testing.T) {
				got := ResponseHeaderMetadataFromRecord(map[string]any{
					"response_metadata": map[string]any{
						"quota": map[string]any{"active_limit": "imagegen_premium", "used_percent": 100},
					},
					"response_headers": map[string]any{
						"X-Codex-Active-Limit": badVal,
					},
				}, base)
				if got == nil || got.Quota == nil {
					t.Fatalf("expected sibling quota metadata preserved, got %+v", got)
				}
				if got.Quota.ActiveLimit != "" {
					t.Fatalf("malformed singleton header %s failed to veto stored active_limit: %q", name, got.Quota.ActiveLimit)
				}
			})
		}
	})

	t.Run("string_form_response_metadata_supports_image_and_vetoes_conflict", func(t *testing.T) {
		positive := ResponseHeaderMetadataFromRecord(map[string]any{
			"response_metadata": `{"quota":{"active_limit":"imagegen_premium","used_percent":100}}`,
		}, base)
		if positive == nil || positive.Quota == nil || positive.Quota.ActiveLimit != "imagegen_premium" {
			t.Fatalf("string-form response_metadata failed to supply imagegen_premium: %+v", positive)
		}

		conflicting := ResponseHeaderMetadataFromRecord(map[string]any{
			"response_metadata": `{"quota":{"active_limit":"premium","used_percent":100}}`,
			"response_headers": map[string]any{
				"X-Codex-Active-Limit": []any{"imagegen_premium"},
			},
		}, base)
		if conflicting == nil || conflicting.Quota == nil {
			t.Fatalf("expected sibling quota metadata preserved, got %+v", conflicting)
		}
		if conflicting.Quota.ActiveLimit != "" {
			t.Fatalf("string-form premium metadata failed to veto conflicting raw image header: %q", conflicting.Quota.ActiveLimit)
		}
	})

	t.Run("duplicate_response_headers_container_without_active_limit_in_last_still_conflicts", func(t *testing.T) {
		raw := `{"timestamp":"2026-11-13T04:20:00Z","provider":"codex","response_metadata":{"quota":{"active_limit":"imagegen_premium"}},"response_headers":{"X-Codex-Active-Limit":"premium"},"response_headers":{"X-Codex-Primary-Used-Percent":["100"]}}`
		ev, err := NormalizeRaw([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if ev.ResponseMetadata == nil || ev.ResponseMetadata.Quota == nil || !ev.ResponseMetadata.Quota.ActiveLimitConflict || ev.ResponseMetadata.Quota.ActiveLimit != "" {
			t.Fatalf("duplicate container conflict not preserved on ResponseMetadata: %+v", ev.ResponseMetadata)
		}
		if limit, conflict := CodexActiveLimitFromMetadataJSON(ev.ResponseMetadataJSON); limit != "" || !conflict {
			t.Fatalf("CodexActiveLimitFromMetadataJSON(ev.ResponseMetadataJSON) = (%q, %v), want (\"\", true)", limit, conflict)
		}
	})

	t.Run("present_null_response_headers_matches_first_precedence", func(t *testing.T) {
		raw := `{"response_headers":null,"headers":{"X-Codex-Active-Limit":["imagegen_premium"]}}`
		if limit, conflict := CodexActiveLimitFromRawJSON(raw); limit != "" || conflict {
			t.Fatalf("present null response_headers fell through to headers alias: (%q, %v)", limit, conflict)
		}
	})

	t.Run("conflicting_secondary_alias_vetoes_primary_imagegen", func(t *testing.T) {
		for name, raw := range map[string]string{
			"response_headers_vs_responseHeaders": `{"response_headers":{"X-Codex-Active-Limit":["imagegen_premium"]},"responseHeaders":{"X-Codex-Active-Limit":["premium"]}}`,
			"response_metadata_vs_responseMetadata": `{"response_metadata":{"quota":{"active_limit":"imagegen_premium"}},"responseMetadata":{"quota":{"active_limit":"premium"}}}`,
			"raw_json_vs_rawJson": `{"raw_json":"{\"response_headers\":{\"X-Codex-Active-Limit\":[\"imagegen_premium\"]}}","rawJson":"{\"response_headers\":{\"X-Codex-Active-Limit\":[\"premium\"]}}"}`,
			"null_primary_header_with_secondary_premium_vetoes_stored_imagegen": `{"response_metadata":{"quota":{"active_limit":"imagegen_premium"}},"response_headers":null,"headers":{"X-Codex-Active-Limit":["premium"]}}`,
		} {
			t.Run(name, func(t *testing.T) {
				if limit, conflict := CodexActiveLimitFromRawJSON(raw); limit != "" || !conflict {
					t.Fatalf("alias conflict %s = (%q, %v), want (\"\", true)", name, limit, conflict)
				}
			})
		}
	})

	t.Run("merge_preserves_existing_active_limit_idempotently", func(t *testing.T) {
		existing := &ResponseHeaderMetadata{
			Quota: &HeaderQuotaMetadata{ActiveLimit: "premium", UsedPercent: float64Pointer(100)},
		}
		overlay := &ResponseHeaderMetadata{
			Quota: &HeaderQuotaMetadata{ActiveLimit: "imagegen_premium"},
		}
		pass1 := MergeResponseHeaderMetadata(existing, overlay)
		pass2 := MergeResponseHeaderMetadata(pass1, overlay)
		if pass1 == nil || pass1.Quota == nil || pass1.Quota.ActiveLimit != "premium" {
			t.Fatalf("pass1 active_limit = %+v, want premium", pass1)
		}
		if pass2 == nil || pass2.Quota == nil || pass2.Quota.ActiveLimit != "premium" {
			t.Fatalf("pass2 active_limit = %+v, want premium (idempotent)", pass2)
		}
	})

	t.Run("duplicate_response_metadata_preserves_string_form_sibling_diagnostics", func(t *testing.T) {
		raw := `{"timestamp":"2026-11-13T04:20:00Z","provider":"codex","response_metadata":{"quota":{"active_limit":"premium"}},"response_metadata":"{\"errors\":{\"retry_after_recover_at_ms\":1794542400000},\"trace\":{\"request_id\":\"req-keep\"}}"}`
		ev, err := NormalizeRaw([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if ev.ResponseMetadata == nil || ev.ResponseMetadata.Errors == nil || ev.ResponseMetadata.Errors.RetryAfterRecoverAtMS != 1794542400000 {
			t.Fatalf("sibling retry_after_recover_at_ms lost on duplicate response_metadata conflict: %+v", ev.ResponseMetadata)
		}
		if ev.ResponseMetadata.Trace == nil || ev.ResponseMetadata.Trace.RequestID != "req-keep" {
			t.Fatalf("sibling trace lost on duplicate response_metadata conflict: %+v", ev.ResponseMetadata)
		}
		if ev.ResponseMetadata.Quota == nil || !ev.ResponseMetadata.Quota.ActiveLimitConflict || ev.ResponseMetadata.Quota.ActiveLimit != "" {
			t.Fatalf("conflicting active_limit state not preserved: %+v", ev.ResponseMetadata.Quota)
		}
		if limit, conflict := CodexActiveLimitFromMetadataJSON(ev.ResponseMetadataJSON); limit != "" || !conflict {
			t.Fatalf("CodexActiveLimitFromMetadataJSON(ev.ResponseMetadataJSON) = (%q, %v), want (\"\", true)", limit, conflict)
		}
	})

	t.Run("nested_raw_json_duplicate_active_limit_and_identical_duplicate_containers_conflict", func(t *testing.T) {
		nestedDupMeta := `{"raw_json":"{\"response_metadata\":{\"quota\":{\"active_limit\":\"premium\",\"active_limit\":\"imagegen_premium\"}}}"}`
		if limit, conflict := CodexActiveLimitFromRawJSON(nestedDupMeta); limit != "" || !conflict {
			t.Fatalf("nested duplicate metadata active_limit = (%q, %v), want (\"\", true)", limit, conflict)
		}
		identicalDupContainers := `{"response_headers":{"x-codex-active-limit":"premium","x-codex-active-limit":"imagegen_premium"},"response_headers":{"x-codex-active-limit":"premium","x-codex-active-limit":"imagegen_premium"}}`
		if limit, conflict := CodexActiveLimitFromRawJSON(identicalDupContainers); limit != "" || !conflict {
			t.Fatalf("identical duplicate containers with conflicting inner header = (%q, %v), want (\"\", true)", limit, conflict)
		}
	})

	t.Run("case_split_semantically_equal_active_limit_keys_accepted_across_normalize_raw", func(t *testing.T) {
		raw := `{"timestamp":"2026-11-13T04:20:00Z","provider":"codex","response_headers":{"X-Codex-Active-Limit":"imagegen_premium","x-codex-active-limit":"IMAGEGEN_PREMIUM"}}`
		ev, err := NormalizeRaw([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if ev.ResponseMetadata == nil || ev.ResponseMetadata.Quota == nil || ev.ResponseMetadata.Quota.ActiveLimitConflict || !IsCodexImageGenActiveLimit(ev.ResponseMetadata.Quota.ActiveLimit) {
			t.Fatalf("semantically equal case-split active_limit wrongly rejected: %+v", ev.ResponseMetadata)
		}
		if limit, conflict := CodexActiveLimitFromRawJSON(raw); conflict || !IsCodexImageGenActiveLimit(limit) {
			t.Fatalf("CodexActiveLimitFromRawJSON = (%q, %v), want imagegen_premium without conflict", limit, conflict)
		}
	})

	t.Run("deep_nested_raw_json_exceeding_depth_cap_fails_closed", func(t *testing.T) {
		leaf := `{"response_headers":{"X-Codex-Active-Limit":["premium"]}}`
		nested := leaf
		for range 6 {
			b, _ := json.Marshal(map[string]any{"raw_json": nested})
			nested = string(b)
		}
		if limit, conflict := CodexActiveLimitFromRawJSON(nested); limit != "" || !conflict {
			t.Fatalf("deeply nested raw_json = (%q, %v), want fail-closed conflict", limit, conflict)
		}
	})
}
