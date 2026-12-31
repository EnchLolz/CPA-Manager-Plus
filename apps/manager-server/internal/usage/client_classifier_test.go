package usage

import (
	"strings"
	"testing"
)

func TestClassifyUserAgent(t *testing.T) {
	tests := []struct {
		name string
		ua   string
		want string
	}{
		{name: "empty", ua: "", want: "unknown"},
		{name: "whitespace", ua: "   \t\n ", want: "unknown"},
		{name: "omp slash", ua: "omp/19.4.10", want: "omp"},
		{name: "omp hyphen", ua: "omp-agent/1.0.0", want: "omp"},
		{name: "omp embedded over bun", ua: "Bun/1.1.38 omp/19.4.10", want: "omp"},
		{name: "omp embedded hyphen over axios", ua: "axios/1.7.7 omp-cli/2.0", want: "omp"},
		{name: "omp exact", ua: "omp", want: "omp"},
		{name: "oh-my-pi over browser", ua: "Mozilla/5.0 oh-my-pi/1.2.0", want: "omp"},
		{name: "omp no false positive compose", ua: "compose-client/1.0", want: "other"},
		{name: "omp no false positive company", ua: "company-bot/2.0", want: "other"},
		{name: "omp no false positive prompt", ua: "prompt-engine/1.0", want: "other"},
		{name: "omp no false positive compatible browser", ua: "Mozilla/5.0 (compatible; CustomBot/1.0)", want: "browser"},
		{name: "workbuddy direct", ua: "WorkBuddy/1.4.2", want: "workbuddy"},
		{name: "workbuddy over browser", ua: "Mozilla/5.0 WorkBuddy/1.4.2 Chrome/130.0", want: "workbuddy"},
		{name: "claude cli", ua: "claude-cli/1.0.23 (external, cli) axios/1.7", want: "claude-code"},
		{name: "claude code npm", ua: "@anthropic-ai/claude-code/1.2.3", want: "claude-code"},
		{name: "codex rust", ua: "codex_cli_rs/0.32.0 (Mac OS 14)", want: "codex-cli"},
		{name: "codex hyphen", ua: "codex-cli/0.4.0", want: "codex-cli"},
		{name: "codex tui hyphen", ua: "codex-tui/0.166.0", want: "codex-cli"},
		{name: "codex tui underscore", ua: "codex_tui/0.166.0", want: "codex-cli"},
		{name: "codex desktop", ua: "Codex Desktop/0.146.0-alpha.3 (Mac OS 26.5.2; arm64) unknown (Codex Desktop; 26.721.30844)", want: "codex-cli"},
		{name: "codex desktop build", ua: "Codex Desktop/26.803.41515", want: "codex-cli"},
		{name: "codex exec", ua: "codex_exec/0.153.2 (Mac OS 26.6.2; arm64)", want: "codex-cli"},
		{name: "codex acp scoped", ua: "@agentclientprotocol/codex-acp/0.166.0 (Mac OS 27.2.0; arm64)", want: "codex-cli"},
		{name: "codex vscode over vscode", ua: "codex_vscode/0.153.4 (Ubuntu 22.4.0; x86_64)", want: "codex-cli"},
		{name: "openai codex", ua: "openai-codex/1.0", want: "codex-cli"},
		{name: "opencode", ua: "opencode/0.9.1", want: "opencode"},
		{name: "cursor over browser", ua: "Mozilla/5.0 Cursor/0.45 Chrome/130.0 Safari/537.36", want: "cursor"},
		{name: "cline", ua: "Cline/3.2.1 axios/1.7", want: "cline"},
		{name: "roo-code", ua: "Roo-Code/3.1", want: "cline"},
		{name: "roo code", ua: "Roo Code/3.1", want: "cline"},
		{name: "kilo-code", ua: "Kilo-Code/4.0.0", want: "cline"},
		{name: "gemini cli", ua: "google-gemini-cli/0.1.0", want: "gemini-cli"},
		{name: "gemini cli short", ua: "gemini-cli/0.2.0", want: "gemini-cli"},
		{name: "gemini cli camel", ua: "GeminiCLI/0.1.22/gemini-2.5-pro (darwin; arm64)", want: "gemini-cli"},
		{name: "aider", ua: "aider/0.50.1 python-httpx/0.27", want: "aider"},
		{name: "continue", ua: "Continue/0.9.0", want: "continue"},
		{name: "windsurf over browser", ua: "Windsurf/1.2 Chrome/128.0", want: "windsurf"},
		{name: "codeium", ua: "codeium-language-server/1.0", want: "windsurf"},
		{name: "cherry-studio", ua: "Cherry-Studio/0.9 Chrome/130.0", want: "cherry-studio"},
		{name: "cherrystudio", ua: "CherryStudio/1.0 Mozilla/5.0", want: "cherry-studio"},
		{name: "cherry studio space", ua: "Cherry Studio/0.9 Chrome/130.0", want: "cherry-studio"},
		{name: "vscode over browser", ua: "Visual Studio Code/1.95 Chrome/128.0", want: "vscode"},
		{name: "copilot", ua: "GitHub-Copilot/1.200", want: "vscode"},
		{name: "sdk python openai", ua: "OpenAI/Python 1.55.0", want: "sdk-python"},
		{name: "sdk python openai hyphen", ua: "openai-python/1.55.0", want: "sdk-python"},
		{name: "sdk python anthropic", ua: "anthropic-python/0.40", want: "sdk-python"},
		{name: "sdk python anthropic sdk", ua: "anthropic-sdk-python/0.40", want: "sdk-python"},
		{name: "sdk python httpx", ua: "python-httpx/0.27.2", want: "sdk-python"},
		{name: "sdk python bare httpx", ua: "httpx/0.27.2", want: "sdk-python"},
		{name: "sdk python requests", ua: "python-requests/2.32.3", want: "sdk-python"},
		{name: "sdk python aiohttp", ua: "aiohttp/3.10.0", want: "sdk-python"},
		{name: "sdk python litellm", ua: "litellm/1.50.0", want: "sdk-python"},
		{name: "sdk js openai", ua: "OpenAI/JS 4.70.0", want: "sdk-js"},
		{name: "sdk js openai over httpx", ua: "OpenAI/JS 4.70.0 httpx/0.27.2", want: "sdk-js"},
		{name: "sdk js openai hyphen", ua: "openai-js/4.70.0", want: "sdk-js"},
		{name: "sdk js node", ua: "OpenAI/Node 4.70.0", want: "sdk-js"},
		{name: "sdk js node hyphen", ua: "openai-node/4.70.0", want: "sdk-js"},
		{name: "sdk js anthropic", ua: "anthropic-typescript/0.32.0", want: "sdk-js"},
		{name: "sdk js anthropic sdk", ua: "anthropic-sdk/0.32.0", want: "sdk-js"},
		{name: "sdk js node-fetch", ua: "node-fetch/3.3.2", want: "sdk-js"},
		{name: "sdk js undici", ua: "undici", want: "sdk-js"},
		{name: "sdk js axios", ua: "axios/1.7.7", want: "sdk-js"},
		{name: "sdk js bun", ua: "Bun/1.1.38", want: "sdk-js"},
		{name: "sdk go http", ua: "Go-http-client/2.0", want: "sdk-go"},
		{name: "sdk go openai", ua: "openai-go/0.1.0", want: "sdk-go"},
		{name: "sdk go openai over axios", ua: "openai-go/0.1.0 axios/1.7.7", want: "sdk-go"},
		{name: "sdk go anthropic", ua: "anthropic-sdk-go/0.2.0", want: "sdk-go"},
		{name: "sdk go resty", ua: "go-resty/2.16.5 (https://github.com/go-resty/resty)", want: "sdk-go"},
		{name: "cli curl", ua: "curl/8.7.1", want: "cli-http"},
		{name: "cli httpie", ua: "HTTPie/3.2.2", want: "cli-http"},
		{name: "cli wget", ua: "Wget/1.24.5", want: "cli-http"},
		{name: "browser mozilla", ua: "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_0)", want: "browser"},
		{name: "browser ignores comment codex", ua: "Mozilla/5.0 (Codex Preview)", want: "browser"},
		{name: "browser edge", ua: "Edg/131.0.0.0", want: "browser"},
		{name: "credential text does not classify as codex", ua: "MyClient/1.0 Bearer sk-codex-1234567890abcdef", want: "other"},
		{name: "basic cross-comment credential does not classify as codex", ua: "Basic (comment) codex", want: "other"},
		{name: "comment-only nested basic credential does not classify as codex", ua: "(Basic (comment) codex)", want: "other"},
		{name: "double-wrapped nested basic credential does not classify as codex", ua: "((Basic (comment) codex))", want: "other"},
		{name: "comment-only codex desktop classifies", ua: "(Codex Desktop/26.803.41515)", want: "codex-cli"},
		{name: "double-wrapped codex desktop classifies", ua: "((Codex Desktop/26.803.41515))", want: "codex-cli"},
		{name: "compact auth header cross-comment credential does not classify as codex", ua: "Authorization:Bearer (comment) codex", want: "other"},
		{name: "inline bearer credential does not classify as codex", ua: "Bearer:codex", want: "other"},
		{name: "bearer colon credential does not classify as codex", ua: "Bearer: codex", want: "other"},
		{name: "token label credential does not classify as codex", ua: "Token codex", want: "other"},
		{name: "quoted credential spanning comment does not classify", ua: `token="(note) Codex/1.0"`, want: "other"},
		{name: "token before comment does not classify comment", ua: "token=(note Codex/1.0)", want: "other"},
		{name: "token before unclosed comment does not classify trailing codex", ua: "token=(note Codex/1.0", want: "other"},
		{name: "token parenthesized value does not classify", ua: "token=(ci-staging-token)", want: "other"},
		{name: "legacy unmatched close paren fails closed", ua: "token=[redacted] Codex/1.0)", want: "other"},
		{name: "other", ua: "MyCustomClient/2.0", want: "other"},
		{name: "token boundary codex false positive", ua: "mycodexapp/1.0", want: "other"},
		{name: "token boundary discontinue", ua: "discontinue-app/1.0", want: "other"},
		{name: "token boundary incline", ua: "incline-proxy/1.0", want: "other"},
		{name: "token boundary raider", ua: "raider-bot/1.0", want: "other"},
		{name: "token boundary recursor", ua: "recursor/1.0", want: "other"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyUserAgent(tc.ua); got != tc.want {
				t.Fatalf("ClassifyUserAgent(%q) = %q, want %q", tc.ua, got, tc.want)
			}
		})
	}
	if ClientClassifierVersion != 3 {
		t.Fatalf("ClientClassifierVersion = %d, want 3", ClientClassifierVersion)
	}
	if len(canonicalClientCategories) != 20 {
		t.Fatalf("len(canonicalClientCategories) = %d, want 20", len(canonicalClientCategories))
	}
	for _, cat := range []string{"omp", "workbuddy"} {
		if NormalizeClientCategory(cat) != cat {
			t.Fatalf("NormalizeClientCategory(%q) = %q, want %q", cat, NormalizeClientCategory(cat), cat)
		}
	}
}

func TestSanitizeUserAgentPrefix(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"", ""},
		{"  \t", ""},
		{"(curl/8.7.1)", ""},
		{"WorKBuddy/1.2", ""},
		{"Bearer sk-secret-1234567890abcdef alice@example.com", ""},
		{"Basic dXNlcjpwYXNz", ""},
		{"Basic (comment) dXNlcjpwYXNz", ""},
		{"Basic (comment) codex", ""},
		{"Basic (comment) SecretWord Desktop/1.0", "Desktop/1.0"},
		{"Bearer: ci-staging-token", ""},
		{"Authorization: Bearer ci-staging-token", ""},
		{"Authorization: Bearer (comment) ci-staging-token", ""},
		{"Authorization:Bearer (comment) ci-staging-token", ""},
		{"Authorization:Bearer (comment) HiddenClient/1.0", ""},
		{"arbitrary-bare-token", ""},
		{"Codex Desktop/1.0 Bearer sk-secret-1234567890abcdef Hidden/1.0", "Codex Desktop/1.0"},
		{"Token ci-staging-token", ""},
		{"Token: ci-staging-token Codex Desktop/1.0", ""},
		{"token=(ci-staging-token)", ""},
		{`token="(note) SecretClient/1.0"`, ""},
		{"token=(note HiddenClient/1.0)", ""},
		{"token=(note HiddenClient/1.0", ""},
		{"token=[redacted] HiddenClient/1.0)", ""},
		{"token=[redacted] HiddenClient/1.0", ""},
		{"(foo \\) bar/1.0) RealClient/2.0", "RealClient/2.0"},
		{"((nested) hidden/1.0) RealClient/2.0", "RealClient/2.0"},
		{"RealClient/2.0 (unclosed hidden/1.0", "RealClient/2.0"},
		{"aP7mQ8vZ2_kX6cJ9rT4nFw", ""},
		{"dXNlcjpwYXNz", ""},
		{"@sk-secret123456/pkg/1.0", ""},
		{"@gateway.internal/pkg/1.0", ""},
		{"gateway.internal/tenant/1.2", ""},
		{"api.example.com/v1/1.0", ""},
		{"iTerm.app/3.6.9", "iTerm.app/3.6.9"},
		{"Node.js/20.11.0", "Node.js/20.11.0"},
		{"N/A", ""},
		{"Mozilla/5.0 Build/sha Codex Desktop/1.0", "Codex Desktop/1.0"},
		{"Mozilla/5.0 Mobile Chrome/130.0 Cursor/0.45", "Cursor/0.45"},
		{"@aaaaaaaaaaaaaaaaaaaaaaaaa/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb/1.2.3", "@aaaaaaaaaaaaaaaaaaaaaaaaa/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb/1.2.3"},
		{"@aaaaaaaaaaaaaaaaaaaaaaaaa/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb/1.2.34", ""},
		{"https://upstream.example/private?token=abc", ""},
		{"sk-proj-1234567890abcdefghijklmnop", ""},
		{"0123456789abcdef0123456789abcdef", ""},
		{"unknown", ""},
		{"MyClient/1.0 user@example.com Bearer shorttok", "MyClient/1.0"},
		{"custom_tenant_slug codex-cli/1.0", "codex-cli/1.0"},
		{"Codex Desktop/0.146.0-alpha.3 (Mac OS 26.5.2; arm64) unknown (Codex Desktop; 26.721.30844)", "Codex Desktop/0.146.0-alpha.3"},
		{"Codex Desktop/26.803.41515", "Codex Desktop/26.803.41515"},
		{"proxy Codex Desktop/0.146.0", "Codex Desktop/0.146.0"},
		{"codex_exec/0.153.2 (Mac OS 26.6.2; arm64) unknown (codex_exec; 0.153.2)", "codex_exec/0.153.2"},
		{"codex_vscode/0.153.4 (Ubuntu 22.4.0; x86_64)", "codex_vscode/0.153.4"},
		{"@agentclientprotocol/codex-acp/0.166.0 (Mac OS 27.2.0; arm64)", "@agentclientprotocol/codex-acp/0.166.0"},
		{"@anthropic-ai/claude-code/1.2.3", "@anthropic-ai/claude-code/1.2.3"},
		{"GeminiCLI/0.1.22/gemini-2.5-pro (darwin; arm64)", "GeminiCLI/0.1.22"},
		{"antigravity/hub/2.24.0 (aidev_client; os_type=darwin)", "antigravity/hub/2.24.0"},
		{"OpenAI/Python 1.55.0", "OpenAI/Python 1.55.0"},
		{"OpenAI/JS 4.70.0", "OpenAI/JS 4.70.0"},
		{"Visual Studio Code/1.95 Chrome/128.0", "Visual Studio Code/1.95"},
		{"Roo Code/3.1", "Roo Code/3.1"},
		{"Cherry Studio/0.9 Chrome/130.0", "Cherry Studio/0.9"},
		{"T3 Code/0.170.0 (Mac OS 27.2.1; arm64) unknown (T3 Code; 0.1.12)", "T3 Code/0.170.0"},
		{"Mozilla/5.0 Cursor/0.45 Chrome/130.0 Safari/537.36", "Cursor/0.45"},
		{"Mozilla/5.0 WorkBuddy/1.4.2 Chrome/130.0", "WorkBuddy/1.4.2"},
		{"Bun/1.1.38 omp/19.4.10", "omp/19.4.10"},
		{"axios/1.7.7 omp-cli/2.0", "omp-cli/2.0"},
		{"aider/0.50.1 python-httpx/0.27", "aider/0.50.1"},
		{"PostmanRuntime/7.43.0", "PostmanRuntime/7.43.0"},
		{"grok-pager/1.2.3 grok-shell/1.2.3 (macos; aarch64)", "grok-pager/1.2.3"},
		{"FirstWord (comment) SecondWord/1.0", "SecondWord/1.0"},
		{"Bearer SecretWord Desktop/1.0", ""},
		{"omp-eval-probe/1.2.3 private-fragment", "omp-eval-probe/1.2.3"},
		{"omp-eval-mt/1.2.3 https://upstream.example/private", "omp-eval-mt/1.2.3"},
		{"WorkBuddy/1.4.2 (darwin; arm64)", "WorkBuddy/1.4.2"},
		{"Mozilla/5.0 (compatible; CustomBot/1.0) Chrome/130.0", "Mozilla/5.0"},
		{"claude-cli/1.0.23 (external, cli) axios/1.7", "claude-cli/1.0.23"},
		{"undici", "undici"},
		{"curl/eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjMifQ.sig", "curl"},
		{"curl/0123456789abcdef0123456789abcdef", "curl"},
		{"curl/01234567890123456789012345678901", "curl"},
		{"curl/8.7.1?tenant=private", "curl"},
		{"foo=bar/1.0", ""},
		{"@scope/pkg?token=abc", ""},
		{"curl/8.7.1 private-fragment", "curl/8.7.1"},
		{"codex-cli/1.0.0-private-agent", "codex-cli"},
	} {
		if got := SanitizeUserAgentPrefix(tc.in); got != tc.want {
			t.Errorf("SanitizeUserAgentPrefix(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestRedactUserAgentForOutput(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"", ""},
		{"  ", "unknown"},
		{"Bearer sk-secret-1234567890abcdef alice@example.com", "other"},
		{"Authorization:Bearer (comment) ci-staging-token", "other"},
		{"(Basic (comment) codex)", "other"},
		{"(Codex Desktop/26.803.41515)", "codex-cli"},
		{"private-client/1.2 private-fragment", "private-client/1.2"},
		{"private-client codex-cli/1.0", "codex-cli/1.0"},
		{"Codex Desktop/26.803.41515 (Mac OS 26.5.2; arm64)", "Codex Desktop/26.803.41515"},
		{"codex-cli/1.0 private-fragment", "codex-cli/1.0"},
	} {
		if got := RedactUserAgentForOutput(tc.in); got != tc.want {
			t.Errorf("RedactUserAgentForOutput(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestReadFailFieldsAndExtractFailCodeFromRawJSON(t *testing.T) {
	rawNested := []byte(`{
		"timestamp":"2026-12-20T00:00:00Z",
		"model":"gpt-4o",
		"user_agent":"claude-cli/1.0.23",
		"failed":true,
		"fail":{"status_code":429,"code":" Rate Limit/Exceeded ","body":"upstream limit for alice@example.com"}
	}`)
	event, err := NormalizeRaw(rawNested)
	if err != nil {
		t.Fatalf("NormalizeRaw nested fail: %v", err)
	}
	if event.FailStatusCode != 429 || event.FailCode != "rate_limit_exceeded" {
		t.Fatalf("event fail = (%d, %q), want (429, %q)", event.FailStatusCode, event.FailCode, "rate_limit_exceeded")
	}
	if event.ClientCategory != "claude-code" {
		t.Fatalf("ClientCategory = %q, want claude-code", event.ClientCategory)
	}
	if !strings.Contains(event.FailSummary, "***@example.com") {
		t.Fatalf("FailSummary did not preserve sanitization: %q", event.FailSummary)
	}
	if got := ExtractFailCodeFromRawJSON(event.RawJSON); got != "rate_limit_exceeded" {
		t.Fatalf("ExtractFailCodeFromRawJSON(nested) = %q, want rate_limit_exceeded", got)
	}

	if got := ExtractFailCodeFromRawJSON(`{"fail_code":"Context_Length_Exceeded"}`); got != "context_length_exceeded" {
		t.Fatalf("ExtractFailCodeFromRawJSON(snake) = %q", got)
	}
	if got := ExtractFailCodeFromRawJSON(`{"failCode":"upstream:timeout"}`); got != "upstream:timeout" {
		t.Fatalf("ExtractFailCodeFromRawJSON(camel) = %q", got)
	}
	if got := ExtractFailCodeFromRawJSON(`{"fail":{"code":"sk-secret12345678901234567890123456"}}`); got != "" {
		t.Fatalf("ExtractFailCodeFromRawJSON(secret) = %q, want empty", got)
	}
	if got := ExtractFailCodeFromRawJSON(`{"fail":{"code":"` + strings.Repeat("a", 120) + `"}}`); got != "" {
		// looksSecret catches opaque tokens >= 32 chars without spaces/slashes
		t.Fatalf("ExtractFailCodeFromRawJSON(long opaque) = %q, want empty", got)
	}
	if got := SanitizeFailCode(strings.Repeat("err_", 25) + "end"); len(got) > maxFailCodeBytes {
		t.Fatalf("SanitizeFailCode length = %d, want <= %d: %q", len(got), maxFailCodeBytes, got)
	}

	// Verify ClientCategory and FailCode do not change EventHash.
	baseEvent, err := NormalizeRaw([]byte(`{"timestamp":"2026-12-20T00:00:00Z","model":"gpt-4o","failed":true}`))
	if err != nil {
		t.Fatalf("NormalizeRaw base: %v", err)
	}
	taggedEvent, err := NormalizeRaw([]byte(`{"timestamp":"2026-12-20T00:00:00Z","model":"gpt-4o","failed":true,"user_agent":"curl/8.7.1","fail_code":"timeout"}`))
	if err != nil {
		t.Fatalf("NormalizeRaw tagged: %v", err)
	}
	if baseEvent.EventHash != taggedEvent.EventHash {
		t.Fatalf("EventHash changed: base=%q tagged=%q", baseEvent.EventHash, taggedEvent.EventHash)
	}

	for _, slug := range []string{
		"insufficient_quota_exceeded_tier",
		"upstream_provider_rate_limit_exceeded",
		"context_length_exceeded:max_input_tokens_reached_for_model",
		"http_429_rate_limit_exceeded",
	} {
		if got := SanitizeFailCode(slug); got != slug {
			t.Fatalf("SanitizeFailCode(%q) = %q, want %q", slug, got, slug)
		}
	}

	for _, sensitive := range []string{
		"err / eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjMifQ.sig",
		"err sk-1234567890abcdef1234567890",
		"err/xoxb-123456789012-abcdef",
		"err/ghp_1234567890abcdef1234567890abcdef1234",
		"Bearer/secret_token_value",
		"err Bearer secret_token",
		"err user@example.com",
		"err/0123456789abcdef0123456789abcdef",
		"err/aB3dE9fG2hI8jK1lM7nO",
	} {
		if got := SanitizeFailCode(sensitive); got != "" {
			t.Fatalf("SanitizeFailCode(%q) = %q, want empty", sensitive, got)
		}
	}
}

func TestDeriveFallbackFailCode(t *testing.T) {
	cases := []struct {
		name       string
		summary    string
		body       string
		statusCode int64
		want       string
	}{
		{name: "stream truncated summary", summary: "upstream stream truncated mid-response", want: "stream_truncated"},
		{name: "stream_truncated body", body: "error: stream_truncated", want: "stream_truncated"},
		{name: "force cooldown", summary: "auth entered force cooldown window", want: "force_cooldown"},
		{name: "force_cooldown", body: "force_cooldown active", want: "force_cooldown"},
		{name: "wrapped 429 credits exhausted prefers credits_exhausted", summary: "upstream 429: Credits exhausted", statusCode: 500, want: "credits_exhausted"},
		{name: "quota exhausted", summary: "Quota exhausted for project", want: "credits_exhausted"},
		{name: "insufficient_quota", body: `{"error":{"message":"insufficient_quota"}}`, want: "credits_exhausted"},
		{name: "token plan", summary: "Monthly token plan exceeded", want: "credits_exhausted"},
		{name: "zh usage limit", summary: "您的账户已达到用量上限，请稍后再试", want: "credits_exhausted"},
		{name: "rate limit", summary: "Upstream rate limit hit", want: "rate_limit_exceeded"},
		{name: "rate_limit", body: "rate_limit reached", want: "rate_limit_exceeded"},
		{name: "too many requests", summary: "429 Too Many Requests", want: "rate_limit_exceeded"},
		{name: "upstream 429", summary: "upstream 429 from relay", statusCode: 500, want: "rate_limit_exceeded"},
		{name: "context canceled", summary: "context canceled by downstream", statusCode: 499, want: "context_canceled"},
		{name: "client closed", summary: "client closed connection", want: "context_canceled"},
		{name: "request canceled", body: "request canceled before header", want: "context_canceled"},
		{name: "context deadline exceeded", summary: "context deadline exceeded", want: "timeout"},
		{name: "timed out", summary: "upstream dial timed out", want: "timeout"},
		{name: "timeout", body: "gateway timeout waiting for headers", want: "timeout"},
		{name: "no available channel", summary: "no available channel for model", want: "no_available_channel"},
		{name: "no auth available", summary: "no auth available for provider", want: "no_available_channel"},
		{name: "model_not_found", summary: "error: model_not_found", want: "model_not_found"},
		{name: "model not found", summary: "requested model not found", want: "model_not_found"},
		{name: "does not exist", body: "The model foo does not exist", want: "model_not_found"},
		{name: "not allowed", summary: "model is not allowed for key", want: "model_not_allowed"},
		{name: "model_not_allowed", body: "model_not_allowed", want: "model_not_allowed"},
		{name: "admission rejected", summary: "admission rejected by gateway", want: "admission_rejected"},
		{name: "json error.code slug", body: `{"error":{"code":"invalid_api_key","type":"invalid_request_error","message":"bad key"}}`, want: "invalid_api_key"},
		{name: "json error.type fallback", body: `{"error":{"type":"overloaded_error","message":"Overloaded"}}`, want: "overloaded_error"},
		{name: "json error.data.code private slug", body: `{"error":{"data":{"code":"custom_tenant_slug"}}}`, want: ""},
		{name: "json error.data.code private number", body: `{"error":{"data":{"code":14018}}}`, want: ""},
		{name: "json error.code private numeric string", body: `{"error":{"code":"14018"}}`, want: ""},
		{name: "json error.code private prefixed number", body: `{"error":{"code":"code_14018"}}`, want: ""},
		{name: "json error.data.code public HTTP string", body: `{"error":{"data":{"code":"429"}}}`, want: "code_429"},
		{name: "generic HTTP code does not mask credits exhaustion", body: `{"error":{"code":"429","message":"Credits exhausted"}}`, want: "credits_exhausted"},
		{name: "json rejected code does not mask public type", body: `{"error":{"code":"custom_tenant_slug","type":" SERVER_ERROR "}}`, want: "server_error"},
		{name: "json structured gateway timeout remains specific", body: `{"error":{"code":"gateway_timeout","message":"timed out"}}`, want: "gateway_timeout"},
		{name: "json structured quota remains specific", body: `{"error":{"code":"insufficient_quota"}}`, want: "insufficient_quota"},
		{name: "json top-level code int", body: `{"code":503,"message":"unavailable"}`, want: "code_503"},
		{name: "json top-level code string", body: `{"code":"bad_request","message":"oops"}`, want: "bad_request"},
		{name: "json prefixed by upstream status", summary: `upstream 503: {"error":{"type":"service_unavailable"}}`, want: "service_unavailable"},
		{name: "never leak plain prose", summary: "unexpected upstream failure from host", body: "raw body text without code", statusCode: 500, want: ""},
		{name: "do not misclassify 405 method not allowed", summary: "405 Method Not Allowed", body: "HTTP 405 method not allowed", statusCode: 405, want: ""},
		{name: "never leak credential in json code", body: `{"error":{"code":"sk-1234567890abcdef1234567890abcdef"}}`, want: ""},
		{name: "never leak email in json code", body: `{"error":{"code":"admin@example.com"}}`, want: ""},
		{name: "never leak url in json code", body: `{"error":{"code":"https://internal.local/v1/secret"}}`, want: ""},
		{name: "never leak free-form prose in json code", body: `{"error":{"code":"please retry this request later"}}`, want: ""},
		{name: "never leak jwt in json code", body: `{"error":{"code":"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjMifQ.sig"}}`, want: ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := DeriveFallbackFailCode(tc.summary, tc.body, tc.statusCode)
			if got != tc.want {
				t.Fatalf("DeriveFallbackFailCode(%q, %q, %d) = %q, want %q", tc.summary, tc.body, tc.statusCode, got, tc.want)
			}
			if got != "" && (len(got) > maxFailCodeBytes || NormalizePublicFailCode(got) != got) {
				t.Fatalf("derived fail_code %q failed sanitization invariant", got)
			}
		})
	}

	// Event ingest wiring: NormalizeRaw populates fallback fail_code when explicit fail.code is empty.
	evFallback, err := NormalizeRaw([]byte(`{
		"timestamp": "2026-12-23T00:00:00Z",
		"model": "gpt-5",
		"user_agent": "omp/19.4.10",
		"failed": true,
		"fail": {"status_code": 500, "body": "upstream 429: Credits exhausted"}
	}`))
	if err != nil {
		t.Fatalf("NormalizeRaw fallback: %v", err)
	}
	if evFallback.FailCode != "credits_exhausted" || evFallback.ClientCategory != "omp" {
		t.Fatalf("NormalizeRaw fallback = (fail_code=%q, client_category=%q), want (credits_exhausted, omp)",
			evFallback.FailCode, evFallback.ClientCategory)
	}

	// Explicit fail.code must win over fallback derivation.
	evExplicit, err := NormalizeRaw([]byte(`{
		"timestamp": "2026-12-23T00:00:01Z",
		"model": "gpt-5",
		"failed": true,
		"fail": {"status_code": 500, "code": "custom_explicit", "body": "upstream 429: Credits exhausted"}
	}`))
	if err != nil {
		t.Fatalf("NormalizeRaw explicit: %v", err)
	}
	if evExplicit.FailCode != "custom_explicit" {
		t.Fatalf("explicit FailCode = %q, want custom_explicit", evExplicit.FailCode)
	}

	// Successful events must not derive fallback fail_code.
	evOK, err := NormalizeRaw([]byte(`{
		"timestamp": "2026-12-23T00:00:02Z",
		"model": "gpt-5",
		"failed": false,
		"fail_body": "upstream 429: Credits exhausted"
	}`))
	if err != nil {
		t.Fatalf("NormalizeRaw ok: %v", err)
	}
	if evOK.FailCode != "" {
		t.Fatalf("non-failed event FailCode = %q, want empty", evOK.FailCode)
	}
}
