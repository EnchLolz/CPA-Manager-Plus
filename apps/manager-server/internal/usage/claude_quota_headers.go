package usage

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const claudeQuotaHeaderPrefix = "anthropic-ratelimit-unified-"

const (
	ClaudeFiveHourSeconds  = 18000
	ClaudeSevenDaySeconds  = 604800
	claudeQuotaResetSkewMS = 120_000
)

type ClaudeHeaderQuotaMetadata struct {
	FiveHour              *ClaudeHeaderQuotaWindow `json:"five_hour,omitempty"`
	SevenDay              *ClaudeHeaderQuotaWindow `json:"seven_day,omitempty"`
	UnifiedStatus         string                   `json:"unified_status,omitempty"`
	UnifiedResetAtMS      int64                    `json:"unified_reset_at_ms,omitempty"`
	RepresentativeClaim   string                   `json:"representative_claim,omitempty"`
	OverageStatus         string                   `json:"overage_status,omitempty"`
	OverageDisabledReason string                   `json:"overage_disabled_reason,omitempty"`
	OverageResetAtMS      int64                    `json:"overage_reset_at_ms,omitempty"`
	SevenDayOIStatus      string                   `json:"seven_day_oi_status,omitempty"`
	SevenDayOIResetAtMS   int64                    `json:"seven_day_oi_reset_at_ms,omitempty"`
}

type ClaudeHeaderQuotaWindow struct {
	UsedPercent *float64 `json:"used_percent,omitempty"`
	ResetAtMS   int64    `json:"reset_at_ms,omitempty"`
	Status      string   `json:"status,omitempty"`
}

// Decode each optional field independently so an invalid field or duplicate
// does not discard the other window or unrelated response metadata.
func (q *ClaudeHeaderQuotaMetadata) UnmarshalJSON(raw []byte) error {
	fields := claudeJSONFields(raw)
	*q = ClaudeHeaderQuotaMetadata{
		FiveHour:              claudeJSONField[*ClaudeHeaderQuotaWindow](fields, "five_hour"),
		SevenDay:              claudeJSONField[*ClaudeHeaderQuotaWindow](fields, "seven_day"),
		UnifiedStatus:         claudeJSONField[string](fields, "unified_status"),
		UnifiedResetAtMS:      claudeJSONField[int64](fields, "unified_reset_at_ms"),
		RepresentativeClaim:   claudeJSONField[string](fields, "representative_claim"),
		OverageStatus:         claudeJSONField[string](fields, "overage_status"),
		OverageDisabledReason: claudeJSONField[string](fields, "overage_disabled_reason"),
		OverageResetAtMS:      claudeJSONField[int64](fields, "overage_reset_at_ms"),
		SevenDayOIStatus:      claudeJSONField[string](fields, "seven_day_oi_status"),
		SevenDayOIResetAtMS:   claudeJSONField[int64](fields, "seven_day_oi_reset_at_ms"),
	}
	return nil
}

func (w *ClaudeHeaderQuotaWindow) UnmarshalJSON(raw []byte) error {
	fields := claudeJSONFields(raw)
	*w = ClaudeHeaderQuotaWindow{
		UsedPercent: claudeJSONField[*float64](fields, "used_percent"),
		ResetAtMS:   claudeJSONField[int64](fields, "reset_at_ms"),
		Status:      claudeJSONField[string](fields, "status"),
	}
	return nil
}

func claudeJSONFields(raw []byte) map[string]json.RawMessage {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	fields := make(map[string]json.RawMessage)
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok {
			return nil
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil
		}
		key = strings.ToLower(key)
		if previous, exists := fields[key]; exists && !bytes.Equal(previous, value) {
			value = nil
		}
		fields[key] = value
	}
	return fields
}

func claudeJSONField[T any](fields map[string]json.RawMessage, key string) T {
	var v T
	if raw := fields[key]; raw != nil && json.Unmarshal(raw, &v) == nil {
		return v
	}
	var zero T
	return zero
}

func isClaudeHeader(key string) bool {
	switch key {
	case "request-id",
		claudeQuotaHeaderPrefix + "5h-utilization", claudeQuotaHeaderPrefix + "5h-reset", claudeQuotaHeaderPrefix + "5h-status",
		claudeQuotaHeaderPrefix + "7d-utilization", claudeQuotaHeaderPrefix + "7d-reset", claudeQuotaHeaderPrefix + "7d-status",
		claudeQuotaHeaderPrefix + "status", claudeQuotaHeaderPrefix + "reset", claudeQuotaHeaderPrefix + "representative-claim",
		claudeQuotaHeaderPrefix + "overage-status", claudeQuotaHeaderPrefix + "overage-disabled-reason", claudeQuotaHeaderPrefix + "overage-reset",
		claudeQuotaHeaderPrefix + "7d_oi-status", claudeQuotaHeaderPrefix + "7d_oi-reset":
		return true
	}
	return false
}

// The ordinary record decoder loses repeated JSON object keys. Check the
// original header object only when it contains one of the strict headers.
func clearConflictingClaudeRawHeaders(raw []byte, record map[string]any) {
	containerKeys := []string{"response_headers", "responseHeaders", "headers"}
	headers, ok := first(record, containerKeys...).(map[string]any)
	if !ok {
		return
	}
	var fields map[string]json.RawMessage
	for key := range headers {
		if !isClaudeHeader(strings.ToLower(strings.TrimSpace(key))) {
			continue
		}
		if fields == nil {
			outer := claudeJSONFields(raw)
			for _, name := range containerKeys {
				if record[name] != nil {
					fields = claudeJSONFields(outer[strings.ToLower(name)])
					break
				}
			}
			if fields == nil {
				fields = map[string]json.RawMessage{}
			}
		}
		if fields[strings.ToLower(key)] == nil {
			headers[key] = nil
		}
	}
}

// Keep empty and malformed elements until duplicates have been checked.
func strictHeaderValues(raw any) []string {
	switch v := raw.(type) {
	case []string:
		if len(v) != 0 {
			return v
		}
	case []any:
		if len(v) != 0 {
			values := make([]string, 0, len(v))
			for _, item := range v {
				values = append(values, strictHeaderScalar(item))
			}
			return values
		}
	}
	return []string{strictHeaderScalar(raw)}
}

func strictHeaderScalar(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case json.Number, int, int64, float32:
		return scalarHeaderValue(value)
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64)
	default:
		return ""
	}
}

func unambiguousHeader(headers map[string][]string, key string) string {
	values := headers[key]
	if len(values) == 0 {
		return ""
	}
	first := strings.TrimSpace(values[0])
	for _, value := range values {
		if strings.ContainsFunc(value, unicode.IsControl) || strings.TrimSpace(value) != first {
			return ""
		}
	}
	return first
}

func parseClaudeQuotaHeaders(headers map[string][]string) *ClaudeHeaderQuotaMetadata {
	get := func(key string) string { return unambiguousHeader(headers, claudeQuotaHeaderPrefix+key) }
	window := func(prefix string) *ClaudeHeaderQuotaWindow {
		w := ClaudeHeaderQuotaWindow{Status: get(prefix + "-status"), ResetAtMS: parseClaudeReset(get(prefix + "-reset"))}
		if v, err := strconv.ParseFloat(get(prefix+"-utilization"), 64); err == nil && v >= 0 && v <= 1 {
			w.UsedPercent = float64Pointer(v * 100)
		}
		return &w
	}
	return validatedClaudeQuota(&ClaudeHeaderQuotaMetadata{
		FiveHour: window("5h"), SevenDay: window("7d"),
		UnifiedStatus: get("status"), UnifiedResetAtMS: parseClaudeReset(get("reset")),
		RepresentativeClaim: get("representative-claim"),
		OverageStatus:       get("overage-status"), OverageDisabledReason: get("overage-disabled-reason"),
		OverageResetAtMS: parseClaudeReset(get("overage-reset")),
		SevenDayOIStatus: get("7d_oi-status"), SevenDayOIResetAtMS: parseClaudeReset(get("7d_oi-reset")),
	})
}

func parseClaudeReset(value string) int64 {
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		if seconds > 0 && seconds <= math.MaxInt64/1000 {
			return seconds * 1000
		}
		return 0
	}
	if seconds, err := strconv.ParseFloat(value, 64); err == nil {
		ms := seconds * 1000
		if ms >= 1 && ms < float64(math.MaxInt64) {
			return int64(math.Round(ms))
		}
		return 0
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		parsed, err = http.ParseTime(value)
	}
	if err == nil {
		return max(0, parsed.UnixMilli())
	}
	return 0
}

// PlausibleClaudeQuotaReset checks the boundary against the event, not ingestion
// time. It tolerates provider/collector clock skew at both ends of the window.
func PlausibleClaudeQuotaReset(resetAtMS, observedAtMS, durationSeconds int64) bool {
	if resetAtMS <= 0 || observedAtMS <= 0 {
		return false
	}
	if durationSeconds != ClaudeFiveHourSeconds && durationSeconds != ClaudeSevenDaySeconds {
		return false
	}
	delta := resetAtMS - observedAtMS
	return delta >= -claudeQuotaResetSkewMS && delta <= durationSeconds*1000+claudeQuotaResetSkewMS
}

func normalizeClaudeStatus(value string) string {
	if strings.ContainsFunc(value, unicode.IsControl) {
		return ""
	}
	switch v := strings.ToLower(strings.TrimSpace(value)); v {
	case "allowed", "allowed_warning", "rejected":
		return v
	}
	return ""
}

func safeClaudeHeaderText(value string) string {
	if len(value) > 256 || strings.ContainsFunc(value, unicode.IsControl) {
		return ""
	}
	value = strings.TrimSpace(value)
	if value == "" || normalizeHeaderValue(value) != value {
		return ""
	}
	return value
}

func validatedClaudeQuota(quota *ClaudeHeaderQuotaMetadata) *ClaudeHeaderQuotaMetadata {
	if quota == nil {
		return nil
	}
	window := func(w *ClaudeHeaderQuotaWindow) *ClaudeHeaderQuotaWindow {
		if w == nil {
			return nil
		}
		out := ClaudeHeaderQuotaWindow{ResetAtMS: max(0, w.ResetAtMS), Status: normalizeClaudeStatus(w.Status)}
		if w.UsedPercent != nil && *w.UsedPercent >= 0 && *w.UsedPercent <= 100 {
			out.UsedPercent = float64Pointer(*w.UsedPercent)
		}
		if out.UsedPercent == nil && out.ResetAtMS == 0 && out.Status == "" {
			return nil
		}
		return &out
	}
	out := ClaudeHeaderQuotaMetadata{
		FiveHour: window(quota.FiveHour), SevenDay: window(quota.SevenDay),
		UnifiedStatus: normalizeClaudeStatus(quota.UnifiedStatus), UnifiedResetAtMS: max(0, quota.UnifiedResetAtMS),
		RepresentativeClaim: safeClaudeHeaderText(quota.RepresentativeClaim),
		OverageStatus:       normalizeClaudeStatus(quota.OverageStatus), OverageDisabledReason: safeClaudeHeaderText(quota.OverageDisabledReason),
		OverageResetAtMS: max(0, quota.OverageResetAtMS), SevenDayOIStatus: normalizeClaudeStatus(quota.SevenDayOIStatus),
		SevenDayOIResetAtMS: max(0, quota.SevenDayOIResetAtMS),
	}
	if out == (ClaudeHeaderQuotaMetadata{}) {
		return nil
	}
	return &out
}

func headerMetadataWithValidatedClaude(metadata *ResponseHeaderMetadata) ResponseHeaderMetadata {
	out := *metadata
	out.ClaudeQuota = validatedClaudeQuota(out.ClaudeQuota)
	if out.Trace != nil && out.Trace.AnthropicRequestID != "" {
		trace := *out.Trace
		trace.AnthropicRequestID = safeClaudeHeaderText(trace.AnthropicRequestID)
		out.Trace = &trace
	}
	return out
}

func mergeClaudeQuota(left, right *ClaudeHeaderQuotaMetadata) *ClaudeHeaderQuotaMetadata {
	if left == nil {
		return right
	}
	if right == nil {
		return left
	}
	window := func(a, b *ClaudeHeaderQuotaWindow) *ClaudeHeaderQuotaWindow {
		if a == nil {
			return b
		}
		if b == nil {
			return a
		}
		used := a.UsedPercent
		if used == nil {
			used = b.UsedPercent
		} else if b.UsedPercent != nil && *used != *b.UsedPercent {
			used = nil
		}
		return &ClaudeHeaderQuotaWindow{UsedPercent: used, ResetAtMS: mergeClaudeField(a.ResetAtMS, b.ResetAtMS), Status: mergeClaudeField(a.Status, b.Status)}
	}
	return &ClaudeHeaderQuotaMetadata{
		FiveHour: window(left.FiveHour, right.FiveHour), SevenDay: window(left.SevenDay, right.SevenDay),
		UnifiedStatus: mergeClaudeField(left.UnifiedStatus, right.UnifiedStatus), UnifiedResetAtMS: mergeClaudeField(left.UnifiedResetAtMS, right.UnifiedResetAtMS),
		RepresentativeClaim: mergeClaudeField(left.RepresentativeClaim, right.RepresentativeClaim),
		OverageStatus:       mergeClaudeField(left.OverageStatus, right.OverageStatus), OverageDisabledReason: mergeClaudeField(left.OverageDisabledReason, right.OverageDisabledReason),
		OverageResetAtMS: mergeClaudeField(left.OverageResetAtMS, right.OverageResetAtMS), SevenDayOIStatus: mergeClaudeField(left.SevenDayOIStatus, right.SevenDayOIStatus),
		SevenDayOIResetAtMS: mergeClaudeField(left.SevenDayOIResetAtMS, right.SevenDayOIResetAtMS),
	}
}

func mergeClaudeField[T comparable](left, right T) T {
	var zero T
	if left == zero {
		return right
	}
	if right == zero || left == right {
		return left
	}
	return zero
}
