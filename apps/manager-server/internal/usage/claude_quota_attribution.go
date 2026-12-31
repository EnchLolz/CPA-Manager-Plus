package usage

import (
	"encoding/json"
	"strings"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

// IsNativeClaudeOAuthEvent checks usage attribution; the worker additionally
// validates the current CPA credential before it makes any status change.
func IsNativeClaudeOAuthEvent(event Event) bool {
	if !strings.EqualFold(strings.TrimSpace(event.Provider), "claude") || event.ClaudeCredentialMismatch {
		return false
	}
	if provider := strings.TrimSpace(event.AuthProviderSnapshot); provider != "" && !strings.EqualFold(provider, "claude") {
		return false
	}
	authType := strings.TrimSpace(event.AuthType)
	if authType != "" && !strings.EqualFold(authType, "oauth") {
		return false
	}
	if strings.TrimSpace(event.RawJSON) == "" {
		return authType != ""
	}
	var raw map[string]any
	if json.Unmarshal([]byte(event.RawJSON), &raw) != nil || usageidentity.HasNonAnthropicBaseURL(raw) {
		return false
	}
	// Top-level API keys in a CPA usage record describe the downstream caller,
	// not the upstream Claude credential.
	for key := range raw {
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "api_key", "apikey", "api-key":
			delete(raw, key)
		}
	}
	present, compatible := usageidentity.ClaudeOAuthEvidence(raw)
	return compatible && (authType != "" || present)
}
