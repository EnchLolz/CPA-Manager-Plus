package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpa"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpaauthfiles"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

const (
	// A cooldown about to end on its own is left alone.
	staleCooldownMinRemaining = 10 * time.Minute
	// If the provider rejects an account again right after a clear, its usage
	// endpoint and its limiter disagree. Believe the limiter for a while.
	staleCooldownRetryAfter = 30 * time.Minute
)

// cpaManagementCall sends one CPA management request and returns its body.
// Errors never contain CPA or provider response text.
func cpaManagementCall(ctx context.Context, client *http.Client, setup store.Setup, method, path string, payload any) ([]byte, error) {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, cpa.NormalizeBaseURL(setup.CPAUpstreamURL)+path, body)
	if err != nil {
		return nil, fmt.Errorf("invalid endpoint")
	}
	req.Header.Set("Authorization", "Bearer "+setup.ManagementKey)
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("CPA unavailable")
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1024*1024))
	if err != nil {
		return nil, fmt.Errorf("CPA response interrupted")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	return raw, nil
}

// quotaCooldownUntil reports when CPA will use a credential again that it
// stopped using for a spent account-wide limit. Model cooldowns are ignored: an
// account with weekly quota left can still have used up one model's allowance.
func quotaCooldownUntil(file cpaauthfiles.File, now time.Time) (time.Time, bool) {
	views, _ := file.Raw["cooldowns"].([]any)
	for _, item := range views {
		view, _ := item.(map[string]any)
		if view["scope"] != "credential" || (view["reason"] != "credential_quota" && view["reason"] != "quota") {
			continue
		}
		raw, _ := view["retry_at"].(string)
		if until, err := time.Parse(time.RFC3339Nano, raw); err == nil && until.After(now) {
			return until, true
		}
	}
	return time.Time{}, false
}

// cooldownClearer ends CPA quota cooldowns the provider has already lifted. CPA
// takes the retry time from the rejection, often days away, and does not look
// again, so a limit that is reset early would leave the account idle until then.
type cooldownClearer struct {
	tried map[string]time.Time
}

// due reports whether an account's cooldown is worth checking against the
// provider's current usage.
func (c *cooldownClearer) due(file cpaauthfiles.File, now time.Time) bool {
	if file.Disabled || file.AuthIndex == "" {
		return false
	}
	until, cooling := quotaCooldownUntil(file, now)
	if !cooling || until.Sub(now) < staleCooldownMinRemaining {
		return false
	}
	last, seen := c.tried[file.AuthIndex]
	return !seen || now.Sub(last) >= staleCooldownRetryAfter
}

func (c *cooldownClearer) clear(ctx context.Context, client *http.Client, setup store.Setup, file cpaauthfiles.File, now time.Time) error {
	if c.tried == nil {
		c.tried = map[string]time.Time{}
	}
	c.tried[file.AuthIndex] = now
	if _, err := cpaManagementCall(ctx, client, setup, http.MethodPost, "/v8/management/routing/cooldown/reset", map[string]string{"auth_index": file.AuthIndex}); err != nil {
		return fmt.Errorf("cooldown reset: %w", err)
	}
	log.Printf("[routing] cleared the quota cooldown of %s: the provider reports quota left", file.Name)
	return nil
}

// releaseSessions drops a credential's session bindings, so its sessions choose
// an account by the current order on their next request.
func releaseSessions(ctx context.Context, client *http.Client, setup store.Setup, file cpaauthfiles.File) error {
	_, err := cpaManagementCall(ctx, client, setup, http.MethodDelete, "/v8/management/routing/session-affinity?auth_index="+url.QueryEscape(file.AuthIndex), nil)
	if err != nil {
		return fmt.Errorf("session release: %w", err)
	}
	log.Printf("[routing] released sessions of %s", file.Name)
	return nil
}

// codexHasQuota asks OpenAI whether an account may send requests now. CPA fills
// in the token, which never reaches this server.
func codexHasQuota(ctx context.Context, client *http.Client, setup store.Setup, file cpaauthfiles.File) (bool, error) {
	header := map[string]string{"Authorization": "Bearer $TOKEN$", "Content-Type": "application/json", "User-Agent": "codex_cli_rs"}
	if id := strings.TrimSpace(file.AccountID); id != "" {
		header["Chatgpt-Account-Id"] = id
	}
	raw, err := cpaManagementCall(ctx, client, setup, http.MethodPost, "/v8/management/requests/api-call", map[string]any{
		"authIndex": file.AuthIndex, "method": http.MethodGet, "url": "https://chatgpt.com/backend-api/wham/usage", "header": header,
	})
	if err != nil {
		return false, fmt.Errorf("Codex usage: %w", err)
	}
	var envelope struct {
		Status int             `json:"status_code"`
		Body   json.RawMessage `json:"body"`
	}
	if json.Unmarshal(raw, &envelope) != nil {
		return false, fmt.Errorf("invalid Codex usage response")
	}
	if envelope.Status < 200 || envelope.Status >= 300 {
		return false, fmt.Errorf("Codex usage: provider HTTP %d", envelope.Status)
	}
	var text string
	if json.Unmarshal(envelope.Body, &text) == nil {
		envelope.Body = json.RawMessage(text)
	}
	return parseCodexHasQuota(envelope.Body)
}

func parseCodexHasQuota(raw json.RawMessage) (bool, error) {
	type window struct {
		UsedPercent *float64 `json:"used_percent"`
	}
	var usage struct {
		RateLimit *struct {
			Allowed      *bool   `json:"allowed"`
			LimitReached bool    `json:"limit_reached"`
			Primary      *window `json:"primary_window"`
			Secondary    *window `json:"secondary_window"`
		} `json:"rate_limit"`
	}
	if json.Unmarshal(raw, &usage) != nil || usage.RateLimit == nil || usage.RateLimit.Allowed == nil {
		return false, fmt.Errorf("unsupported Codex usage payload")
	}
	limit := usage.RateLimit
	if !*limit.Allowed || limit.LimitReached {
		return false, nil
	}
	known := false
	for _, w := range []*window{limit.Primary, limit.Secondary} {
		if w == nil || w.UsedPercent == nil {
			continue
		}
		if *w.UsedPercent >= 100 {
			return false, nil
		}
		known = true
	}
	return known, nil
}
