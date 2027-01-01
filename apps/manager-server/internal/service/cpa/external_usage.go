package cpa

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// The usage statistics switch of an External CPA is the one setting this Manager
// may write on a CPA it does not own. It is read and written through the v8
// configuration path, which serves the switch as a direct JSON boolean. Only a
// CPA that predates that path (404/405) falls back to the legacy v0 endpoint,
// which carries the same switch in the legacy {"value": bool} envelope.
const externalUsageStatisticsPath = "/v8/management/config/observability/usage/usage-statistics-enabled"

const externalUsageStatisticsLegacyPath = "/v0/management/usage-statistics-enabled"

// externalUsageStatisticsMaxBytes bounds the direct leaf switch exchange
// (GET/PUT /v8/management/config/observability/usage/usage-statistics-enabled or
// its legacy v0 fallback). Full-config corroboration uses maxResponseBytes.
const externalUsageStatisticsMaxBytes int64 = 64 << 10

// ErrManagementRejected stays the one typed refusal of a management credential:
// these helpers return it instead of a formatted status so a caller can stop
// collecting rather than report an unknown failure.

// FetchExternalUsageStatistics reports whether the user's CPA records usage. The
// authenticated read is also the first proof that the credential this Manager
// holds still authenticates.
func FetchExternalUsageStatistics(ctx context.Context, baseURL string, key string) (bool, error) {
	if !validManagementKey(key) {
		return false, ErrProofUnavailable
	}
	resp, err := externalUsageRequest(ctx, http.MethodGet, baseURL, key, externalUsageStatisticsPath, nil, true, externalUsageStatisticsMaxBytes)
	if err != nil {
		return false, err
	}
	if resp.statusCode == http.StatusNotFound && isV8ConfigLeafNotFound(resp.body) {
		// Upstream CPA v8 returns 404 {"error":"not_found"} when the usage leaf
		// is omitted from config.yaml (default disabled=false). Corroborate via
		// GET /v8/management/config before accepting the omitted default.
		cfgResp, cfgErr := externalUsageRequest(ctx, http.MethodGet, baseURL, key, managementConfigV8Path, nil, true, maxResponseBytes)
		if cfgErr != nil {
			return false, cfgErr
		}
		if !resp.legacyFallback || !cfgResp.legacyFallback {
			if cfgResp.statusCode != http.StatusOK {
				return false, fmt.Errorf("%w (HTTP %d)", ErrProofUnavailable, cfgResp.statusCode)
			}
			if cfgResp.preV8 {
				return false, ErrProofUnavailable
			}
			rawCfg, decErr := decodeJSONObject(cfgResp.body)
			if decErr != nil {
				return false, ErrProofUnavailable
			}
			if _, hasErr := rawCfg["error"]; hasErr {
				return false, ErrProofUnavailable
			}
			if !hasV8ConfigVersion(rawCfg) {
				return false, ErrProofUnavailable
			}
			cfg, parseErr := parseManagementConfigPayload(cfgResp.body)
			if parseErr != nil {
				return false, ErrProofUnavailable
			}
			return cfg.UsageStatisticsEnabled, nil
		}
		resp = cfgResp
	}
	if resp.legacyFallback {
		resp, err = externalUsageRequest(ctx, http.MethodGet, baseURL, key, externalUsageStatisticsLegacyPath, nil, false, externalUsageStatisticsMaxBytes)
		if err != nil {
			return false, err
		}
	}
	switch resp.statusCode {
	case http.StatusUnauthorized:
		return false, ErrManagementRejected
	case http.StatusForbidden:
		return false, ErrManagementClientForbidden
	case http.StatusOK:
	default:
		return false, fmt.Errorf("%w (HTTP %d)", ErrProofUnavailable, resp.statusCode)
	}
	return parseExternalUsageStatisticsPayload(resp.body)
}

func parseExternalUsageStatisticsPayload(body []byte) (bool, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return false, ErrProofUnavailable
	}
	switch trimmed[0] {
	case 't', 'f':
		var enabled bool
		if err := json.Unmarshal(trimmed, &enabled); err != nil {
			return false, ErrProofUnavailable
		}
		return enabled, nil
	case '{':
		raw, err := decodeJSONObject(body)
		if err != nil {
			return false, ErrProofUnavailable
		}
		enabled, seen, err := inspectBoolCandidates([]map[string]any{raw}, "usage-statistics-enabled", "usageStatisticsEnabled")
		if err != nil || !seen {
			return false, ErrProofUnavailable
		}
		return enabled, nil
	default:
		return false, ErrProofUnavailable
	}
}

// SetExternalUsageStatistics enables or disables usage recording on the user's
// CPA. It is only called after the administrator confirmed the change, and it is
// sent exactly once: a refusal is typed and never retried.
func SetExternalUsageStatistics(ctx context.Context, baseURL string, key string, enabled bool) error {
	payload, err := json.Marshal(enabled)
	if err != nil {
		return ErrProofUnavailable
	}
	resp, err := externalUsageRequest(ctx, http.MethodPut, baseURL, key, externalUsageStatisticsPath, payload, true, externalUsageStatisticsMaxBytes)
	if err != nil {
		return err
	}
	if resp.legacyFallback {
		legacyPayload, err := json.Marshal(map[string]bool{"value": enabled})
		if err != nil {
			return ErrProofUnavailable
		}
		resp, err = externalUsageRequest(ctx, http.MethodPut, baseURL, key, externalUsageStatisticsLegacyPath, legacyPayload, false, externalUsageStatisticsMaxBytes)
		if err != nil {
			return err
		}
	}
	switch resp.statusCode {
	case http.StatusUnauthorized:
		return ErrManagementRejected
	case http.StatusForbidden:
		return ErrManagementClientForbidden
	}
	if resp.statusCode < 200 || resp.statusCode >= 300 {
		return fmt.Errorf("%w (HTTP %d)", ErrProofUnavailable, resp.statusCode)
	}
	return nil
}

type externalUsageResponse struct {
	statusCode     int
	body           []byte
	preV8          bool
	legacyFallback bool
}

// externalUsageRequest bounds one usage-statistics exchange: no proxy, no
// redirect, no compressed body, and a timeout short enough that a stopped CPA
// cannot hold a startup attempt open.
func externalUsageRequest(ctx context.Context, method, baseURL, key, path string, payload []byte, holdOnFallbackStatus bool, maxBytes int64) (externalUsageResponse, error) {
	endpoint, err := NormalizeV8BaseURL(baseURL)
	if err != nil {
		return externalUsageResponse{}, ErrProofUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint+path, bytes.NewReader(payload))
	if err != nil {
		return externalUsageResponse{}, ErrProofUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Cache-Control", "no-store")
	if len(payload) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	client := managementHTTPClient(ctx, 10*time.Second, true)
	res, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return externalUsageResponse{}, err
		}
		return externalUsageResponse{}, ErrProofUnavailable
	}
	obsCtx := ctx
	if holdOnFallbackStatus && isLegacyManagementFallbackStatus(res.StatusCode) {
		obsCtx = WithoutExternalHeaderRelease(ctx)
	}
	ObserveExternalResponseStatus(obsCtx, res.StatusCode)
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusUnauthorized:
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		return externalUsageResponse{statusCode: res.StatusCode}, ErrManagementRejected
	case http.StatusForbidden:
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		return externalUsageResponse{statusCode: res.StatusCode}, ErrManagementClientForbidden
	}
	if res.Header.Get("Content-Encoding") != "" && res.Header.Get("Content-Encoding") != "identity" {
		return externalUsageResponse{}, ErrProofUnavailable
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	if err != nil || int64(len(body)) > maxBytes {
		return externalUsageResponse{}, ErrProofUnavailable
	}
	return externalUsageResponse{
		statusCode:     res.StatusCode,
		body:           body,
		preV8:          hasPreV8CPAVersionHeader(res),
		legacyFallback: CanFallbackToLegacyManagement(res),
	}, nil
}
