package cpa

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const claudeQuotaResponseLimit = 1 << 20

// VerifyClaudeSharedQuota reads only the shared Claude usage windows for the
// exact CPA auth index. A false result is not evidence that quota is exhausted.
func VerifyClaudeSharedQuota(ctx context.Context, baseURL, managementKey, authIndex string) (bool, error) {
	if strings.TrimSpace(authIndex) == "" || strings.TrimSpace(managementKey) == "" {
		return false, errors.New("management key and auth index are required")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	payload, err := json.Marshal(map[string]any{
		"authIndex": authIndex,
		"method":    "GET",
		"url":       "https://api.anthropic.com/api/oauth/usage",
		"header": map[string]string{
			"Authorization":  "Bearer $TOKEN$",
			"Content-Type":   "application/json",
			"anthropic-beta": "oauth-2025-04-20",
		},
	})
	if err != nil {
		return false, ErrProofUnavailable
	}
	var resp externalUsageResponse
	runRequest := func(requestCtx context.Context, targetBaseURL, targetKey string) error {
		var callErr error
		resp, callErr = externalUsageRequest(requestCtx, http.MethodPost, targetBaseURL, targetKey, "/v8/management/requests/api-call", payload, true, claudeQuotaResponseLimit)
		if callErr != nil {
			return callErr
		}
		if isLegacyManagementFallbackStatus(resp.statusCode) {
			resp, callErr = externalUsageRequest(requestCtx, http.MethodPost, targetBaseURL, targetKey, "/v0/management/api-call", payload, false, claudeQuotaResponseLimit)
			if callErr != nil {
				return callErr
			}
		}
		return nil
	}
	if gate := ExternalSavedCredentialGateFromContext(ctx); gate != nil {
		err = gate(ctx, func(requestCtx context.Context, target ExternalSavedCredentialTarget) error {
			return runRequest(requestCtx, target.BaseURL, target.ManagementKey)
		})
	} else {
		err = runRequest(ctx, baseURL, managementKey)
	}
	if err != nil {
		return false, err
	}
	if resp.statusCode < 200 || resp.statusCode >= 300 {
		return false, ErrProofUnavailable
	}
	envelope, ok := claudeQuotaJSON(resp.body).(map[string]any)
	if !ok {
		return false, nil
	}
	statusValue := envelope["status_code"]
	if statusValue == nil {
		statusValue = envelope["statusCode"]
	}
	status, ok := statusValue.(json.Number)
	if !ok {
		return false, nil
	}
	code, err := status.Int64()
	if err != nil || code < 200 || code >= 300 {
		return false, nil
	}
	body := envelope["body"]
	if text, ok := body.(string); ok {
		body = claudeQuotaJSON([]byte(text))
	}
	usage, ok := body.(map[string]any)
	if !ok {
		return false, nil
	}
	return healthyClaudeSharedWindows(usage), nil
}

// claudeQuotaJSON rejects duplicate keys at every level, including within an
// encoded upstream body, instead of accepting the last ambiguous value.
func claudeQuotaJSON(data []byte) any {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	value, err := readClaudeQuotaJSONValue(dec, 0)
	if err != nil {
		return nil
	}
	if _, err = dec.Token(); err != io.EOF {
		return nil
	}
	return value
}

func readClaudeQuotaJSONValue(dec *json.Decoder, depth int) (any, error) {
	if depth > 64 {
		return nil, errors.New("JSON nesting limit")
	}
	token, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, isDelim := token.(json.Delim)
	if !isDelim {
		return token, nil
	}
	switch delim {
	case '{':
		obj := make(map[string]any)
		for dec.More() {
			keyToken, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key, ok := keyToken.(string)
			if !ok {
				return nil, errors.New("invalid JSON key")
			}
			if _, exists := obj[key]; exists {
				return nil, errors.New("duplicate JSON key")
			}
			value, err := readClaudeQuotaJSONValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
			obj[key] = value
		}
		if end, err := dec.Token(); err != nil || end != json.Delim('}') {
			return nil, errors.New("invalid JSON object")
		}
		return obj, nil
	case '[':
		var values []any
		for dec.More() {
			value, err := readClaudeQuotaJSONValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
			values = append(values, value)
		}
		if end, err := dec.Token(); err != nil || end != json.Delim(']') {
			return nil, errors.New("invalid JSON array")
		}
		return values, nil
	default:
		return nil, errors.New("unexpected JSON delimiter")
	}
}

func healthyClaudeSharedWindows(usage map[string]any) bool {
	var count [2]int
	var healthy [2]bool
	for i, key := range []string{"five_hour", "seven_day"} {
		if raw, exists := usage[key]; exists {
			count[i]++
			window, ok := raw.(map[string]any)
			_, hasPercent := window["percent"]
			if ok && !hasPercent {
				healthy[i] = healthyClaudePercent(window["utilization"])
			}
		}
	}
	if raw, exists := usage["limits"]; exists && raw != nil {
		limits, ok := raw.([]any)
		if !ok {
			return false
		}
		for _, item := range limits {
			limit, ok := item.(map[string]any)
			if !ok {
				return false
			}
			if limit["scope"] != nil {
				continue
			}
			kind, _ := limit["kind"].(string)
			group, groupOK := limit["group"].(string)
			if limit["group"] != nil && !groupOK {
				return false
			}
			index := -1
			switch {
			case kind == "session" && (group == "" || group == "session"):
				index = 0
			case (kind == "weekly" || kind == "weekly_all") && (group == "" || group == "weekly" || group == "weekly_all"):
				index = 1
			}
			if index < 0 {
				if kind == "session" || kind == "weekly" || kind == "weekly_all" {
					return false
				}
				continue
			}
			count[index]++
			active, hasActive := limit["is_active"]
			alternate, hasAlternate := limit["isActive"]
			if hasActive && hasAlternate {
				continue
			}
			if hasAlternate {
				active, hasActive = alternate, true
			}
			if hasActive && active != true {
				continue
			}
			percent, hasPercent := limit["percent"]
			utilization, hasUtilization := limit["utilization"]
			if hasPercent && hasUtilization {
				continue
			}
			if !hasPercent {
				percent = utilization
			}
			healthy[index] = healthyClaudePercent(percent)
		}
	}
	return count[0] == 1 && count[1] == 1 && healthy[0] && healthy[1]
}

func healthyClaudePercent(value any) bool {
	var text string
	switch v := value.(type) {
	case json.Number:
		text = string(v)
	case string:
		text = strings.TrimSpace(v)
	default:
		return false
	}
	n, err := strconv.ParseFloat(text, 64)
	return err == nil && !math.IsNaN(n) && !math.IsInf(n, 0) && n >= 0 && n < 100
}
