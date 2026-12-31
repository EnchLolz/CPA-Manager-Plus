package usageidentity

import (
	"net/url"
	"strings"
	"unicode"
)

// NormalizeClaudeAccountSnapshot accepts account identifiers as well as emails.
func NormalizeClaudeAccountSnapshot(value string) (string, bool) {
	if strings.ContainsFunc(value, unicode.IsControl) {
		return "", false
	}
	value = strings.ToLower(strings.TrimSpace(value))
	return value, value != ""
}

// Visit only known credential envelopes, not arbitrary request data or headers.
func visitClaudeFields(raw map[string]any, visit func(string, any) bool) bool {
	return visitClaudeCredentialFields(raw, visit, 0)
}

func visitClaudeCredentialFields(raw map[string]any, visit func(string, any) bool, depth int) bool {
	for key, value := range raw {
		key = strings.ToLower(strings.TrimSpace(key))
		if !visit(key, value) {
			return false
		}
		switch key {
		case "attributes", "metadata", "fields", "credential", "auth", "auth_metadata", "credential_metadata":
			if fields, ok := value.(map[string]any); ok {
				if depth >= 8 || !visitClaudeCredentialFields(fields, visit, depth+1) {
					return false
				}
			} else if fields, ok := value.(map[string]string); ok {
				for k, v := range fields {
					if !visit(strings.ToLower(strings.TrimSpace(k)), v) {
						return false
					}
				}
			}
		}
	}
	return true
}

func HasNonAnthropicBaseURL(raw map[string]any) bool {
	return !visitClaudeFields(raw, func(key string, value any) bool {
		switch key {
		case "base_url", "base-url", "baseurl":
			if value == nil {
				return true
			}
			text, ok := value.(string)
			if !ok {
				return false
			}
			text = strings.TrimSpace(text)
			if text == "" {
				return true
			}
			u, err := url.Parse(text)
			return err == nil && strings.EqualFold(u.Scheme, "https") && u.User == nil &&
				strings.EqualFold(u.Hostname(), "api.anthropic.com") && (u.Port() == "" || u.Port() == "443")
		}
		return true
	})
}

// ClaudeOAuthEvidence distinguishes missing OAuth evidence from an explicit
// conflicting or non-OAuth assertion. API-key fields are never OAuth proof.
func ClaudeOAuthEvidence(raw map[string]any) (present, compatible bool) {
	compatible = visitClaudeFields(raw, func(key string, value any) bool {
		switch key {
		case "auth_type", "authtype", "account_type", "accounttype":
			if value == nil {
				return true
			}
			text, ok := value.(string)
			if !ok {
				return false
			}
			if strings.TrimSpace(text) == "" {
				return true
			}
			if !strings.EqualFold(strings.TrimSpace(text), "oauth") {
				return false
			}
			present = true
		case "api_key", "api-key", "apikey":
			if value != nil {
				text, ok := value.(string)
				return ok && strings.TrimSpace(text) == ""
			}
		}
		return true
	})
	return present, compatible
}
