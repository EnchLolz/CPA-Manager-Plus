package usage

import (
	"regexp"
	"strings"
)

// ClientClassifierVersion versions the deterministic User-Agent category mapping.
const ClientClassifierVersion = 2

var canonicalClientCategories = map[string]struct{}{
	"claude-code":   {},
	"codex-cli":     {},
	"omp":           {},
	"workbuddy":     {},
	"opencode":      {},
	"cursor":        {},
	"cline":         {},
	"gemini-cli":    {},
	"aider":         {},
	"continue":      {},
	"windsurf":      {},
	"cherry-studio": {},
	"vscode":        {},
	"sdk-python":    {},
	"sdk-js":        {},
	"sdk-go":        {},
	"cli-http":      {},
	"browser":       {},
	"other":         {},
	"unknown":       {},
}

var userAgentVersionPattern = regexp.MustCompile(`^[0-9]{1,4}(\.[0-9]{1,4}){0,3}$`)

func isPublicUserAgentProduct(product string) bool {
	lower := strings.ToLower(product)
	if len(lower) != len(product) {
		return false
	}
	switch lower {
	case "omp", "omp-eval-probe", "omp-eval-mt", "workbuddy", "claude-cli", "claude-code",
		"codex-cli", "codex-tui", "codex_tui", "codex_cli_rs", "opencode", "cursor", "cline", "roo-code",
		"gemini-cli", "aider", "continue", "windsurf", "cherry-studio", "openwebui", "chatbox", "lobe-chat",
		"go-resty", "go-http-client", "openai-python", "anthropic-python", "python-httpx", "python-requests",
		"aiohttp", "openai-js", "openai-node", "anthropic-sdk", "anthropic-typescript", "axios", "node-fetch",
		"undici", "bun", "curl", "httpie", "wget", "mozilla", "chrome", "safari", "firefox", "edg", "edge",
		"postman", "insomnia":
		return true
	default:
		return false
	}
}

type clientCategoryRule struct {
	category string
	match    func(lower string) bool
}

var clientCategoryRules = []clientCategoryRule{
	{
		category: "claude-code",
		match: func(lower string) bool {
			return strings.Contains(lower, "claude-cli") ||
				strings.Contains(lower, "claude-code") ||
				strings.Contains(lower, "@anthropic-ai/claude-code")
		},
	},
	{
		category: "omp",
		match: func(lower string) bool {
			return lower == "omp" ||
				strings.HasPrefix(lower, "omp/") ||
				strings.HasPrefix(lower, "omp-") ||
				strings.Contains(lower, " omp/") ||
				strings.Contains(lower, " omp-") ||
				strings.Contains(lower, "oh-my-pi")
		},
	},
	{
		category: "workbuddy",
		match: func(lower string) bool {
			return strings.Contains(lower, "workbuddy")
		},
	},
	{
		category: "codex-cli",
		match: func(lower string) bool {
			return strings.Contains(lower, "codex_cli_rs") ||
				strings.Contains(lower, "codex-cli") ||
				strings.Contains(lower, "codex-tui") ||
				strings.Contains(lower, "codex_tui") ||
				strings.Contains(lower, "openai-codex")
		},
	},
	{
		category: "opencode",
		match: func(lower string) bool {
			return strings.Contains(lower, "opencode")
		},
	},
	{
		category: "cursor",
		match: func(lower string) bool {
			return containsToken(lower, "cursor")
		},
	},
	{
		category: "cline",
		match: func(lower string) bool {
			return containsToken(lower, "cline") ||
				strings.Contains(lower, "roo-code") ||
				strings.Contains(lower, "roo code")
		},
	},
	{
		category: "gemini-cli",
		match: func(lower string) bool {
			return strings.Contains(lower, "gemini-cli") ||
				strings.Contains(lower, "google-gemini-cli")
		},
	},
	{
		category: "aider",
		match: func(lower string) bool {
			return containsToken(lower, "aider")
		},
	},
	{
		category: "continue",
		match: func(lower string) bool {
			return containsToken(lower, "continue")
		},
	},
	{
		category: "windsurf",
		match: func(lower string) bool {
			return strings.Contains(lower, "windsurf") ||
				strings.Contains(lower, "codeium")
		},
	},
	{
		category: "cherry-studio",
		match: func(lower string) bool {
			return strings.Contains(lower, "cherry-studio") ||
				strings.Contains(lower, "cherrystudio")
		},
	},
	{
		category: "vscode",
		match: func(lower string) bool {
			return strings.Contains(lower, "vscode") ||
				strings.Contains(lower, "visual studio code") ||
				containsToken(lower, "copilot")
		},
	},
	{
		category: "sdk-python",
		match: func(lower string) bool {
			return strings.Contains(lower, "openai/python") ||
				strings.Contains(lower, "anthropic-python") ||
				strings.Contains(lower, "python-httpx") ||
				strings.Contains(lower, "python-requests") ||
				strings.Contains(lower, "aiohttp") ||
				strings.Contains(lower, "litellm")
		},
	},
	{
		category: "sdk-js",
		match: func(lower string) bool {
			return strings.Contains(lower, "openai/js") ||
				strings.Contains(lower, "openai/node") ||
				strings.Contains(lower, "anthropic-typescript") ||
				strings.Contains(lower, "node-fetch") ||
				strings.Contains(lower, "undici") ||
				strings.Contains(lower, "axios") ||
				strings.Contains(lower, "bun/")
		},
	},
	{
		category: "sdk-go",
		match: func(lower string) bool {
			return strings.Contains(lower, "go-http-client") ||
				strings.Contains(lower, "go-resty") ||
				strings.Contains(lower, "openai-go") ||
				strings.Contains(lower, "anthropic-sdk-go")
		},
	},
	{
		category: "cli-http",
		match: func(lower string) bool {
			return strings.Contains(lower, "curl/") ||
				strings.Contains(lower, "httpie") ||
				strings.Contains(lower, "wget/")
		},
	},
	{
		category: "browser",
		match: func(lower string) bool {
			return strings.Contains(lower, "mozilla/") ||
				strings.Contains(lower, "chrome/") ||
				strings.Contains(lower, "safari/") ||
				strings.Contains(lower, "firefox/") ||
				strings.Contains(lower, "edg/")
		},
	},
}

// ClassifyUserAgent maps a raw or sanitized User-Agent header into a fixed,
// low-cardinality client category using deterministic precedence rules.
func ClassifyUserAgent(ua string) string {
	trimmed := strings.TrimSpace(ua)
	if trimmed == "" {
		return "unknown"
	}
	lower := strings.ToLower(trimmed)
	for _, rule := range clientCategoryRules {
		if rule.match(lower) {
			return rule.category
		}
	}
	return "other"
}

// NormalizeClientCategory returns the lowercased canonical category when valid,
// or an empty string for unknown/invalid values.
func NormalizeClientCategory(category string) string {
	normalized := strings.ToLower(strings.TrimSpace(category))
	if _, ok := canonicalClientCategories[normalized]; ok {
		return normalized
	}
	return ""
}

// SanitizeUserAgentPrefix exposes only the first allowlisted product and, if
// present, a short numeric version. Comments and all other fields are private.
func SanitizeUserAgentPrefix(ua string) string {
	for field := range strings.FieldsSeq(ua) {
		product, version, _ := strings.Cut(field, "/")
		if !isPublicUserAgentProduct(product) {
			return ""
		}
		if userAgentVersionPattern.MatchString(version) {
			return field
		}
		return product
	}
	return ""
}

// RedactUserAgentForOutput returns a public product prefix or a canonical client
// category. Absent User-Agents remain absent.
func RedactUserAgentForOutput(raw string) string {
	if raw == "" {
		return ""
	}
	if prefix := SanitizeUserAgentPrefix(raw); prefix != "" {
		return prefix
	}
	return ClassifyUserAgent(raw)
}

func containsToken(haystack, needle string) bool {
	if needle == "" {
		return false
	}
	offset := 0
	for {
		idx := strings.Index(haystack[offset:], needle)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(needle)
		leftOK := start == 0 || !isASCIILetter(haystack[start-1])
		rightOK := end == len(haystack) || !isASCIILetter(haystack[end])
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}
