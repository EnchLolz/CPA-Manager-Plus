package cpa

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type UsageConfig struct {
	UsageStatisticsEnabled          bool `json:"usageStatisticsEnabled"`
	HasUsageStatisticsEnabled       bool `json:"hasUsageStatisticsEnabled,omitempty"`
	RedisUsageQueueRetentionSeconds int  `json:"redisUsageQueueRetentionSeconds"`
	RetentionSourceDefault          bool `json:"retentionSourceDefault"`
	RetentionConfigValid            bool `json:"retentionConfigValid,omitempty"`
	RetentionVerified               bool `json:"retentionVerified,omitempty"`
}
type ManagementConfig struct {
	UsageConfig
	ProxyURL string `json:"proxyUrl,omitempty"`
}

// managementStatusError is a non-2xx answer to a management read. Its message is
// the text every existing caller already matches, so the wire contract of the
// setup paths is unchanged; the status code is exposed for the callers that must
// tell CPA's own 401 apart from an unreachable CPA.
type managementStatusError struct {
	what   string
	code   int
	status string
}

func (e *managementStatusError) Error() string { return e.what + ": " + e.status }

func (e *managementStatusError) Unwrap() error {
	if e == nil {
		return nil
	}
	switch e.code {
	case http.StatusUnauthorized:
		return ErrManagementRejected
	case http.StatusForbidden:
		return ErrManagementClientForbidden
	default:
		return nil
	}
}

func ValidateManagementAPI(ctx context.Context, baseURL string, key string) error {
	_, err := ObserveManagementAPI(ctx, baseURL, key)
	return err
}

// ObserveManagementAPI verifies authenticated access to CPA and returns the
// running version advertised by the Management API, when available.
func ObserveManagementAPI(ctx context.Context, baseURL string, key string) (string, error) {
	client := managementHTTPClient(ctx, 30*time.Second, false)
	res, err := doManagementConfigGet(ctx, client, baseURL, key)
	if err != nil {
		return "", err
	}
	if CanFallbackToLegacyManagement(res) {
		// A CPA that predates the v8 configuration route answers 404/405 to it;
		// only that answer is retried on the legacy path. Authentication refusals
		// and server errors stay on the v8 answer.
		ObserveExternalResponseStatus(WithoutExternalHeaderRelease(ctx), res.StatusCode)
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, maxResponseBytes))
		_ = res.Body.Close()
		res, err = doManagementConfigGetLegacy(ctx, client, baseURL, key)
		if err != nil {
			return "", err
		}
	}
	ObserveExternalResponseStatus(ctx, res.StatusCode)
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, maxResponseBytes))
		_ = res.Body.Close()
	}()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return "", &managementStatusError{what: "management API validation failed", code: res.StatusCode, status: res.Status}
	}
	return managementVersionHeader(res), nil
}

func managementVersionHeader(res *http.Response) string {
	version := strings.TrimSpace(res.Header.Get("X-CPA-Version"))
	if version == "" {
		version = strings.TrimSpace(res.Header.Get("X-Server-Version"))
	}
	return version
}

const (
	managementConfigV8Path     = "/v8/management/config"
	managementConfigLegacyPath = "/v0/management/config"
)

// CanFallbackToLegacyManagement applies only to route-level failures. A CPA
// version header from 8.2 onward rules out built-in v0 routes. A proxy's
// X-Server-Version alone does not identify the upstream CPA.
func CanFallbackToLegacyManagement(res *http.Response) bool {
	if !isLegacyManagementFallbackStatus(res.StatusCode) {
		return false
	}
	version := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(res.Header.Get("X-CPA-Version"))), "v")
	majorText, rest, ok := strings.Cut(version, ".")
	if !ok {
		return true
	}
	minorText, _, _ := strings.Cut(rest, ".")
	major, errMajor := strconv.Atoi(majorText)
	minor, errMinor := strconv.Atoi(minorText)
	return errMajor != nil || errMinor != nil || major < 8 || (major == 8 && minor < 2)
}

func isLegacyManagementFallbackStatus(status int) bool {
	return status == http.StatusNotFound || status == http.StatusMethodNotAllowed
}

func doManagementConfigGet(ctx context.Context, client *http.Client, baseURL, key string) (*http.Response, error) {
	return doManagementGet(ctx, client, NormalizeBaseURL(baseURL)+managementConfigV8Path, key)
}

func doManagementConfigGetLegacy(ctx context.Context, client *http.Client, baseURL, key string) (*http.Response, error) {
	return doManagementGet(ctx, client, NormalizeBaseURL(baseURL)+managementConfigLegacyPath, key)
}

func doManagementGet(ctx context.Context, client *http.Client, endpoint, key string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	return client.Do(req)
}

func FetchUsageConfig(ctx context.Context, baseURL string, key string) (UsageConfig, error) {
	cfg, err := FetchManagementConfig(ctx, baseURL, key)
	if err != nil {
		return UsageConfig{}, err
	}
	return cfg.UsageConfig, nil
}

func FetchManagementConfig(ctx context.Context, baseURL string, key string) (ManagementConfig, error) {
	if gate := ExternalSavedCredentialGateFromContext(ctx); gate != nil {
		var cfg ManagementConfig
		err := gate(ctx, func(requestCtx context.Context, target ExternalSavedCredentialTarget) error {
			var fetchErr error
			cfg, fetchErr = fetchManagementConfigDirect(requestCtx, target.BaseURL, target.ManagementKey)
			return fetchErr
		})
		return cfg, err
	}
	return fetchManagementConfigDirect(ctx, baseURL, key)
}

func fetchManagementConfigDirect(ctx context.Context, baseURL string, key string) (ManagementConfig, error) {
	client := managementHTTPClient(ctx, 30*time.Second, false)
	res, err := doManagementConfigGet(ctx, client, baseURL, key)
	if err != nil {
		return ManagementConfig{}, err
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		if CanFallbackToLegacyManagement(res) {
			ObserveExternalResponseStatus(WithoutExternalHeaderRelease(ctx), res.StatusCode)
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, maxResponseBytes))
			_ = res.Body.Close()
			res, err = doManagementConfigGetLegacy(ctx, client, baseURL, key)
			if err != nil {
				return ManagementConfig{}, err
			}
		}
	}
	defer res.Body.Close()
	ObserveExternalResponseStatus(ctx, res.StatusCode)
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return ManagementConfig{}, &managementStatusError{what: "management API config request failed", code: res.StatusCode, status: res.Status}
	}
	limited, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes+1))
	if err != nil || len(limited) > maxResponseBytes {
		return ManagementConfig{}, errors.New("management API config response invalid")
	}
	return parseManagementConfigPayload(limited)
}

// ObserveUsageAuthorityConfig authenticates against /v8/management/config in a
// single HTTP round-trip (falling back to /v0/management/config only when the
// v8 route answers 404/405) and verifies CPA retention metadata when JSON is valid.
// A 2xx response with non-JSON or <= 0 retention succeeds authentication with
// RetentionVerified=false so callers fail closed on cross-run queue continuity.
func ObserveUsageAuthorityConfig(ctx context.Context, baseURL string, key string) (UsageConfig, error) {
	doObserve := func(reqCtx context.Context, targetBaseURL, targetKey string) (UsageConfig, error) {
		client := managementHTTPClient(reqCtx, 30*time.Second, false)
		res, err := doManagementConfigGet(reqCtx, client, targetBaseURL, targetKey)
		if err != nil {
			return UsageConfig{}, err
		}
		if CanFallbackToLegacyManagement(res) {
			ObserveExternalResponseStatus(WithoutExternalHeaderRelease(reqCtx), res.StatusCode)
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, maxResponseBytes))
			_ = res.Body.Close()
			res, err = doManagementConfigGetLegacy(reqCtx, client, targetBaseURL, targetKey)
			if err != nil {
				return UsageConfig{}, err
			}
		}
		ObserveExternalResponseStatus(reqCtx, res.StatusCode)
		defer res.Body.Close()
		if res.StatusCode < 200 || res.StatusCode >= 300 {
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, maxResponseBytes))
			return UsageConfig{}, &managementStatusError{what: "management API validation failed", code: res.StatusCode, status: res.Status}
		}
		limited, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes+1))
		if err != nil || len(limited) > maxResponseBytes {
			return UsageConfig{RetentionVerified: false}, nil
		}
		parsed, parseErr := parseManagementConfigPayload(limited)
		if parseErr != nil {
			return UsageConfig{RetentionVerified: false}, nil
		}
		return parsed.UsageConfig, nil
	}
	if gate := ExternalSavedCredentialGateFromContext(ctx); gate != nil {
		var out UsageConfig
		err := gate(ctx, func(requestCtx context.Context, target ExternalSavedCredentialTarget) error {
			var fetchErr error
			out, fetchErr = doObserve(requestCtx, target.BaseURL, target.ManagementKey)
			return fetchErr
		})
		return out, err
	}
	return doObserve(ctx, baseURL, key)
}

func parseManagementConfigPayload(limited []byte) (ManagementConfig, error) {
	raw, err := decodeJSONObject(limited)
	if err != nil {
		return ManagementConfig{}, err
	}
	maps := []map[string]any{raw}
	if obsRaw, ok := raw["observability"]; ok && obsRaw != nil {
		obsMap, isMap := obsRaw.(map[string]any)
		if !isMap {
			return ManagementConfig{}, errors.New("invalid observability config object")
		}
		if usageRaw, hasUsage := obsMap["usage"]; hasUsage && usageRaw != nil {
			usageMap, isUsageMap := usageRaw.(map[string]any)
			if !isUsageMap {
				return ManagementConfig{}, errors.New("invalid observability usage config object")
			}
			maps = append(maps, usageMap)
		}
	}
	usageEnabled, hasUsageEnabled, err := inspectBoolCandidates(maps, "usage-statistics-enabled", "usageStatisticsEnabled")
	if err != nil {
		return ManagementConfig{}, err
	}
	retention, hasRetention, err := inspectIntCandidates(maps, "redis-usage-queue-retention-seconds", "redisUsageQueueRetentionSeconds")
	if err != nil {
		return ManagementConfig{}, err
	}
	retentionConfigValid := true
	if !hasRetention {
		retention = 60
	} else if retention <= 0 {
		retentionConfigValid = false
	}
	proxyURL := ""
	if reqRaw, ok := raw["requests"]; ok && reqRaw != nil {
		reqMap, isMap := reqRaw.(map[string]any)
		if !isMap {
			return ManagementConfig{}, errors.New("invalid requests config object")
		}
		proxyURL = readStringField(reqMap, "proxy-url", "proxyUrl", "proxy_url")
	}
	if proxyURL == "" {
		proxyURL = readStringField(raw, "proxy-url", "proxyUrl", "proxy_url")
	}
	verified := retentionConfigValid && (!hasUsageEnabled || usageEnabled)
	return ManagementConfig{
		UsageConfig: UsageConfig{
			UsageStatisticsEnabled:          usageEnabled,
			HasUsageStatisticsEnabled:       hasUsageEnabled,
			RedisUsageQueueRetentionSeconds: retention,
			RetentionSourceDefault:          !hasRetention,
			RetentionConfigValid:            retentionConfigValid,
			RetentionVerified:               verified,
		},
		ProxyURL: proxyURL,
	}, nil
}

const (
	managementUsageStatisticsV8Path     = "/v8/management/config/observability/usage/usage-statistics-enabled"
	managementUsageStatisticsLegacyPath = "/v0/management/usage-statistics-enabled"
)

func SetUsageStatisticsEnabled(ctx context.Context, baseURL string, key string, enabled bool) error {
	client := managementHTTPClient(ctx, 30*time.Second, false)
	result, err := putManagementUsageStatistics(ctx, client, NormalizeBaseURL(baseURL)+managementUsageStatisticsV8Path, key, enabled)
	if err != nil {
		return err
	}
	if result.legacyFallback {
		// The legacy endpoint uses the {"value": bool} envelope.
		legacyPayload, err := json.Marshal(map[string]bool{"value": enabled})
		if err != nil {
			return err
		}
		result, err = putManagementUsageStatisticsBody(ctx, client, NormalizeBaseURL(baseURL)+managementUsageStatisticsLegacyPath, key, legacyPayload)
		if err != nil {
			return err
		}
	}
	if result.status >= 200 && result.status < 300 {
		return nil
	}
	return errors.New("enable CPA usage statistics failed: " + result.statusText)
}

type usageWriteResult struct {
	status         int
	statusText     string
	legacyFallback bool
}

func putManagementUsageStatistics(ctx context.Context, client *http.Client, endpoint, key string, enabled bool) (usageWriteResult, error) {
	body, err := json.Marshal(enabled)
	if err != nil {
		return usageWriteResult{}, err
	}
	return putManagementUsageStatisticsBody(ctx, client, endpoint, key, body)
}

func putManagementUsageStatisticsBody(ctx context.Context, client *http.Client, endpoint, key string, body []byte) (usageWriteResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint, bytes.NewReader(body))
	if err != nil {
		return usageWriteResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return usageWriteResult{}, err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, maxResponseBytes))
		_ = res.Body.Close()
	}()
	return usageWriteResult{status: res.StatusCode, statusText: res.Status, legacyFallback: CanFallbackToLegacyManagement(res)}, nil
}

func ValidateCollectorConfig(ctx context.Context, baseURL string, key string, pollIntervalMS int) error {
	usageCfg, err := FetchUsageConfig(ctx, baseURL, key)
	if err != nil {
		return err
	}
	return usageCfg.ValidatePollInterval(pollIntervalMS)
}

// ValidatePollInterval checks a previously observed queue without reading CPA again.
func (usageCfg UsageConfig) ValidatePollInterval(pollIntervalMS int) error {
	if usageCfg.RedisUsageQueueRetentionSeconds <= 0 {
		return errors.New("CPA redis-usage-queue-retention-seconds must be greater than 0")
	}
	retentionMS := math.MaxInt
	if usageCfg.RedisUsageQueueRetentionSeconds <= math.MaxInt/1000 {
		retentionMS = usageCfg.RedisUsageQueueRetentionSeconds * 1000
	}
	if pollIntervalMS > retentionMS {
		return fmt.Errorf(
			"pollIntervalMs must be less than or equal to CPA redis-usage-queue-retention-seconds (%d seconds)",
			usageCfg.RedisUsageQueueRetentionSeconds,
		)
	}
	return nil
}

func NormalizeBaseURL(raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return ""
	}
	lower := strings.ToLower(value)
	switch {
	case strings.HasPrefix(lower, "http://"):
		value = "http://" + value[len("http://"):]
	case strings.HasPrefix(lower, "https://"):
		value = "https://" + value[len("https://"):]
	case !strings.Contains(value, "://"):
		value = "http://" + value
	}
	value = strings.TrimRight(value, "/")
	if prefix, ok := strings.CutSuffix(value, "/v8/management"); ok {
		return prefix
	}
	value = strings.TrimSuffix(value, "/v0/management")
	value = strings.TrimSuffix(value, "/v0")
	return value
}

// ErrInvalidBaseURL reports a CPA BaseURL that is structurally unsafe: it must
// be an http(s) URL with a clean path prefix, without embedded credentials,
// query string, fragment or a scheme CPAMP never speaks. Loopback and RFC1918
// addresses stay allowed because local and Docker CPA deployments legitimately
// use them.
var ErrInvalidBaseURL = errors.New("cpaBaseUrl must be an http(s) URL without credentials, query, fragment or path traversal")

// ValidateBaseURL returns the canonical, normalized CPA BaseURL or
// ErrInvalidBaseURL. NormalizeBaseURL stays permissive for display and legacy
// comparison; every write path and outbound request builder calls this strict
// validator first so a URL carrying credentials, a query, a fragment or a
// traversal segment can never be persisted or concatenated into an outbound
// request. Clean reverse-proxied subpath prefixes (for example
// https://example.com/cpa or that prefix with /v0/management or /v8/management) are
// allowed and normalized to their prefix (https://example.com/cpa).
func ValidateBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ErrInvalidBaseURL
	}
	normalized := NormalizeBaseURL(trimmed)
	if normalized == "" {
		return "", ErrInvalidBaseURL
	}
	if strings.ContainsAny(trimmed, "?#\\%") || strings.IndexFunc(trimmed, func(r rune) bool {
		return r <= 0x20 || r == 0x7f || unicode.IsSpace(r) || unicode.IsControl(r)
	}) >= 0 {
		return "", ErrInvalidBaseURL
	}
	parsed, err := url.Parse(normalized)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || parsed.Hostname() == "" {
		return "", ErrInvalidBaseURL
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", ErrInvalidBaseURL
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || parsed.Opaque != "" {
		return "", ErrInvalidBaseURL
	}
	// A percent-encoded path or a raw-path mismatch (for example /cpa%2fadmin)
	// is refused outright: only plain, already-canonical path prefixes are
	// accepted.
	if parsed.RawPath != "" {
		return "", ErrInvalidBaseURL
	}
	path := parsed.Path
	if strings.Contains(path, "\\") {
		return "", ErrInvalidBaseURL
	}
	if path != "" {
		if !strings.HasPrefix(path, "/") {
			return "", ErrInvalidBaseURL
		}
		for _, segment := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
			if segment == "" || segment == "." || segment == ".." {
				return "", ErrInvalidBaseURL
			}
		}
	}
	return normalized, nil
}

func decodeJSONObject(data []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var raw map[string]any
	if err := dec.Decode(&raw); err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, errors.New("expected JSON object")
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.New("unexpected trailing JSON data")
	}
	return raw, nil
}

func inspectBoolCandidates(maps []map[string]any, keys ...string) (bool, bool, error) {
	seen := false
	seenVal := false
	for _, m := range maps {
		if m == nil {
			continue
		}
		for _, key := range keys {
			value, ok := m[key]
			if !ok {
				continue
			}
			parsed, valid := parseStrictBool(value)
			if !valid {
				return false, true, fmt.Errorf("invalid boolean field %q", key)
			}
			if seen && parsed != seenVal {
				return false, true, fmt.Errorf("conflicting boolean field %q", key)
			}
			seen = true
			seenVal = parsed
		}
	}
	return seenVal, seen, nil
}

func inspectIntCandidates(maps []map[string]any, keys ...string) (int, bool, error) {
	seen := false
	seenVal := 0
	for _, m := range maps {
		if m == nil {
			continue
		}
		for _, key := range keys {
			value, ok := m[key]
			if !ok {
				continue
			}
			parsed, valid := parseStrictInt(value)
			if !valid {
				return 0, true, fmt.Errorf("invalid integer field %q", key)
			}
			if seen && parsed != seenVal {
				return 0, true, fmt.Errorf("conflicting integer field %q", key)
			}
			seen = true
			seenVal = parsed
		}
	}
	return seenVal, seen, nil
}

func parseStrictBool(value any) (bool, bool) {
	switch typed := value.(type) {
	case bool:
		return typed, true
	case string:
		switch strings.ToLower(strings.TrimSpace(typed)) {
		case "1", "true", "yes", "on":
			return true, true
		case "0", "false", "no", "off":
			return false, true
		default:
			return false, false
		}
	default:
		return false, false
	}
}

// hasV8ConfigVersion reports whether a decoded management config carries the
// exact integer "config-version": 8 marker that pins the CPA v8 layout. A
// missing, null, string, fractional, boolean, or foreign-version value fails
// closed.
func hasV8ConfigVersion(raw map[string]any) bool {
	value, ok := raw["config-version"]
	if !ok {
		return false
	}
	num, ok := value.(json.Number)
	if !ok {
		return false
	}
	version, err := num.Int64()
	return err == nil && version == 8
}

func parseStrictInt(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		if typed < math.MinInt || typed > math.MaxInt {
			return 0, false
		}
		return int(typed), true
	case json.Number:
		return parseStrictIntString(typed.String(), true)
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) || math.Trunc(typed) != typed {
			return 0, false
		}
		return parseStrictIntString(strconv.FormatFloat(typed, 'f', 0, 64), false)
	case string:
		return parseStrictIntString(typed, false)
	default:
		return 0, false
	}
}

func parseStrictIntString(raw string, allowRat bool) (int, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false
	}
	if n, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		if n < math.MinInt || n > math.MaxInt {
			return 0, false
		}
		return int(n), true
	}
	if !allowRat || len(trimmed) > 32 || strings.Contains(trimmed, "/") {
		return 0, false
	}
	rat, ok := new(big.Rat).SetString(trimmed)
	if !ok || !rat.IsInt() || !rat.Num().IsInt64() {
		return 0, false
	}
	n := rat.Num().Int64()
	if n < math.MinInt || n > math.MaxInt {
		return 0, false
	}
	return int(n), true
}

func readStringField(raw map[string]any, keys ...string) string {
	for _, key := range keys {
		value, ok := raw[key]
		if !ok || value == nil {
			continue
		}
		return strings.TrimSpace(fmt.Sprint(value))
	}
	return ""
}

// FetchAPIKeys reads CPA client API keys using the management credential.
// It queries CPA v8's /v8/management/config/access/api-keys first and falls
// back to /v0/management/api-keys only on 404 Not Found for older CPA v6/v7
// servers. Authentication refusals (401/403) are returned immediately without
// fallback so External credential refusal tracking stays fail-closed.
func FetchAPIKeys(ctx context.Context, baseURL string, managementKey string) ([]string, error) {
	_, keys, err := FetchAPIKeysWithResolvedBaseURL(ctx, baseURL, managementKey)
	return keys, err
}

// FetchAPIKeysWithResolvedBaseURL is like FetchAPIKeys and also returns the
// normalized CPA base URL queried (including the authoritative post-gate
// BaseURL resolved under ExternalSavedCredentialGate).
func FetchAPIKeysWithResolvedBaseURL(ctx context.Context, baseURL string, managementKey string) (string, []string, error) {
	if gate := ExternalSavedCredentialGateFromContext(ctx); gate != nil {
		var resolvedBaseURL string
		var keys []string
		err := gate(ctx, func(requestCtx context.Context, target ExternalSavedCredentialTarget) error {
			resolvedBaseURL = NormalizeBaseURL(target.BaseURL)
			var fetchErr error
			keys, fetchErr = fetchAPIKeysDirect(requestCtx, target.BaseURL, target.ManagementKey)
			return fetchErr
		})
		return resolvedBaseURL, keys, err
	}
	keys, err := fetchAPIKeysDirect(ctx, baseURL, managementKey)
	return NormalizeBaseURL(baseURL), keys, err
}

func fetchAPIKeysDirect(ctx context.Context, baseURL string, managementKey string) ([]string, error) {
	normalizedURL := NormalizeBaseURL(baseURL)
	if normalizedURL == "" {
		return nil, errors.New("CPA base URL cannot be empty")
	}
	trimmedKey := strings.TrimSpace(managementKey)
	client := *managementHTTPClient(ctx, 30*time.Second, false)
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	v8Req, err := http.NewRequestWithContext(ctx, http.MethodGet, normalizedURL+"/v8/management/config/access/api-keys", nil)
	if err != nil {
		return nil, err
	}
	v8Req.Header.Set("Authorization", "Bearer "+trimmedKey)
	v8Res, err := client.Do(v8Req)
	if err != nil {
		return nil, err
	}
	if isLegacyManagementFallbackStatus(v8Res.StatusCode) {
		v8Body, _ := io.ReadAll(io.LimitReader(v8Res.Body, 4096))
		_, _ = io.Copy(io.Discard, io.LimitReader(v8Res.Body, maxResponseBytes))
		_ = v8Res.Body.Close()
		omitted := v8Res.StatusCode == http.StatusNotFound && isV8ConfigLeafNotFound(v8Body)
		allowLegacy := CanFallbackToLegacyManagement(v8Res)
		if !omitted && !allowLegacy {
			ObserveExternalResponseStatus(ctx, v8Res.StatusCode)
			return nil, &managementStatusError{what: "management API api-keys request failed", code: v8Res.StatusCode, status: v8Res.Status}
		}
		// Keep the External credential gate held across the v8 404/405 probe into
		// corroboration or the legacy v0 fallback so another caller cannot race it.
		ObserveExternalResponseStatus(WithoutExternalHeaderRelease(ctx), v8Res.StatusCode)

		if omitted {
			cfgReq, err := http.NewRequestWithContext(ctx, http.MethodGet, normalizedURL+managementConfigV8Path, nil)
			if err != nil {
				return nil, err
			}
			cfgReq.Header.Set("Authorization", "Bearer "+trimmedKey)
			cfgRes, err := client.Do(cfgReq)
			if err != nil {
				return nil, err
			}
			if !allowLegacy || !CanFallbackToLegacyManagement(cfgRes) {
				defer cfgRes.Body.Close()
				ObserveExternalResponseStatus(ctx, cfgRes.StatusCode)
				if cfgRes.StatusCode < 200 || cfgRes.StatusCode >= 300 {
					_, _ = io.Copy(io.Discard, io.LimitReader(cfgRes.Body, maxResponseBytes))
					return nil, &managementStatusError{what: "management API api-keys request failed", code: cfgRes.StatusCode, status: cfgRes.Status}
				}
				if hasPreV8CPAVersionHeader(cfgRes) {
					return nil, errors.New("management API config response invalid")
				}
				limited, err := io.ReadAll(io.LimitReader(cfgRes.Body, maxResponseBytes+1))
				if err != nil || len(limited) > maxResponseBytes {
					return nil, errors.New("management API config response invalid")
				}
				return parseAPIKeysFromV8Config(limited)
			}
			ObserveExternalResponseStatus(WithoutExternalHeaderRelease(ctx), cfgRes.StatusCode)
			_, _ = io.Copy(io.Discard, io.LimitReader(cfgRes.Body, maxResponseBytes))
			_ = cfgRes.Body.Close()
		}
		v0Req, err := http.NewRequestWithContext(ctx, http.MethodGet, normalizedURL+"/v0/management/api-keys", nil)
		if err != nil {
			return nil, err
		}
		v0Req.Header.Set("Authorization", "Bearer "+trimmedKey)
		v0Res, err := client.Do(v0Req)
		if err != nil {
			return nil, err
		}
		defer v0Res.Body.Close()
		ObserveExternalResponseStatus(ctx, v0Res.StatusCode)
		if v0Res.StatusCode < 200 || v0Res.StatusCode >= 300 {
			_, _ = io.Copy(io.Discard, io.LimitReader(v0Res.Body, maxResponseBytes))
			return nil, &managementStatusError{what: "management API api-keys request failed", code: v0Res.StatusCode, status: v0Res.Status}
		}
		limited, err := io.ReadAll(io.LimitReader(v0Res.Body, maxResponseBytes+1))
		if err != nil || len(limited) > maxResponseBytes {
			return nil, errors.New("management API api-keys response invalid")
		}
		return parseAPIKeysPayload(limited)
	}

	defer v8Res.Body.Close()
	ObserveExternalResponseStatus(ctx, v8Res.StatusCode)
	if v8Res.StatusCode < 200 || v8Res.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(v8Res.Body, maxResponseBytes))
		return nil, &managementStatusError{what: "management API api-keys request failed", code: v8Res.StatusCode, status: v8Res.Status}
	}
	limited, err := io.ReadAll(io.LimitReader(v8Res.Body, maxResponseBytes+1))
	if err != nil || len(limited) > maxResponseBytes {
		return nil, errors.New("management API api-keys response invalid")
	}
	return parseAPIKeysPayload(limited)
}

func parseAPIKeysPayload(data []byte) ([]string, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, errors.New("management API api-keys response invalid")
	}
	var rawKeys []string
	switch trimmed[0] {
	case '[':
		if err := json.Unmarshal(trimmed, &rawKeys); err != nil {
			return nil, err
		}
	case '{':
		var payload struct {
			APIKeys []string `json:"api-keys"`
		}
		if err := json.Unmarshal(trimmed, &payload); err != nil {
			return nil, err
		}
		rawKeys = payload.APIKeys
	default:
		if bytes.Equal(trimmed, []byte("null")) {
			return []string{}, nil
		}
		return nil, errors.New("management API api-keys response invalid")
	}
	return normalizeAPIKeys(rawKeys), nil
}

func isV8ConfigLeafNotFound(body []byte) bool {
	raw, err := decodeJSONObject(bytes.TrimSpace(body))
	if err != nil {
		return false
	}
	errMsg, ok := raw["error"].(string)
	return ok && strings.TrimSpace(errMsg) == "not_found"
}

func hasPreV8CPAVersionHeader(res *http.Response) bool {
	if res == nil {
		return false
	}
	ver := managementVersionHeader(res)
	if ver == "" {
		return false
	}
	major, ok := majorVersion(ver)
	return ok && major < 8
}

func parseAPIKeysFromV8Config(data []byte) ([]string, error) {
	raw, err := decodeJSONObject(data)
	if err != nil {
		return nil, errors.New("management API config response invalid")
	}
	if _, hasErr := raw["error"]; hasErr {
		return nil, errors.New("management API config response invalid")
	}
	if !hasV8ConfigVersion(raw) {
		return nil, errors.New("management API config response invalid")
	}
	accessRaw, hasAccess := raw["access"]
	if !hasAccess || accessRaw == nil {
		return []string{}, nil
	}
	accessMap, ok := accessRaw.(map[string]any)
	if !ok {
		return nil, errors.New("management API api-keys response invalid")
	}
	keysRaw, hasKeys := accessMap["api-keys"]
	if !hasKeys || keysRaw == nil {
		return []string{}, nil
	}
	items, ok := keysRaw.([]any)
	if !ok {
		return nil, errors.New("management API api-keys response invalid")
	}
	rawKeys := make([]string, 0, len(items))
	for _, item := range items {
		keyStr, ok := item.(string)
		if !ok {
			return nil, errors.New("management API api-keys response invalid")
		}
		rawKeys = append(rawKeys, keyStr)
	}
	return normalizeAPIKeys(rawKeys), nil
}

func normalizeAPIKeys(rawKeys []string) []string {
	keys := make([]string, 0, len(rawKeys))
	seen := make(map[string]struct{}, len(rawKeys))
	for _, rawKey := range rawKeys {
		trimmed := strings.TrimSpace(rawKey)
		if trimmed == "" {
			continue
		}
		if _, exists := seen[trimmed]; exists {
			continue
		}
		seen[trimmed] = struct{}{}
		keys = append(keys, trimmed)
	}
	return keys
}

// FetchModels queries CPA's client /v1/models endpoint and returns sorted,
// deduplicated model IDs. External management-credential hooks are always
// detached from ctx so a client-key 401 never trips the management refusal
// latch.
func FetchModels(ctx context.Context, baseURL string, apiKey string) ([]string, error) {
	normalizedURL := NormalizeBaseURL(baseURL)
	if normalizedURL == "" {
		return nil, errors.New("CPA base URL cannot be empty")
	}
	cleanCtx := withoutExternalCredentialHooks(ctx)
	req, err := http.NewRequestWithContext(cleanCtx, http.MethodGet, normalizedURL+"/v1/models", nil)
	if err != nil {
		return nil, err
	}
	trimmedKey := strings.TrimSpace(apiKey)
	if trimmedKey != "" {
		req.Header.Set("Authorization", "Bearer "+trimmedKey)
	}
	client := *managementHTTPClient(cleanCtx, 30*time.Second, false)
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, maxResponseBytes))
		return nil, fmt.Errorf("runtime models request failed: %s", res.Status)
	}
	limited, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes+1))
	if err != nil || len(limited) > maxResponseBytes {
		return nil, errors.New("runtime models response invalid")
	}

	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(limited, &payload); err != nil {
		return nil, err
	}

	seen := make(map[string]struct{}, len(payload.Data))
	models := make([]string, 0, len(payload.Data))
	for _, item := range payload.Data {
		trimmedID := strings.TrimSpace(item.ID)
		if trimmedID == "" {
			continue
		}
		if _, exists := seen[trimmedID]; exists {
			continue
		}
		seen[trimmedID] = struct{}{}
		models = append(models, trimmedID)
	}
	sort.Strings(models)
	return models, nil
}
