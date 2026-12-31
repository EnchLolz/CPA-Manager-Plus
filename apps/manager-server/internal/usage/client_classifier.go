package usage

import (
	"regexp"
	"strings"
)

// ClientClassifierVersion versions the deterministic User-Agent category mapping.
const ClientClassifierVersion = 3

const maxUserAgentPrefixBytes = 64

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

var (
	userAgentVersionPattern     = regexp.MustCompile(`^v?[0-9]{1,6}(\.[0-9]{1,6}){0,3}(?:-(?:alpha|beta|rc)(?:\.[0-9]{1,4})?)?$`)
	userAgentProductWordPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._-]{0,30}$`)
	userAgentScopePattern       = regexp.MustCompile(`^@[A-Za-z0-9][A-Za-z0-9._-]{0,30}$`)
	userAgentTitleWordPattern   = regexp.MustCompile(`^[A-Z][A-Za-z0-9]{0,15}$`)
	userAgentSubProductPattern  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._-]{0,15}$`)
	userAgentSecretPrefixRegex  = regexp.MustCompile(`(?i)^(?:sk-|aiza|gh[pousr]_|github_pat_|xox[abprse]-|eyj|hf_|glpat-|ya29\.|cpamp_|sess-|pk_(?:live|test)_|rk_(?:live|test)_|akia[0-9a-z]{12,})`)
)

func isGenericUserAgentProduct(product string) bool {
	switch strings.ToLower(product) {
	case "mozilla", "chrome", "chromium", "safari", "firefox", "edg", "edge",
		"opr", "opera", "crios", "fxios", "applewebkit", "webkit", "gecko", "khtml",
		"electron", "mobile", "version",
		"bun", "node", "deno", "axios", "undici", "node-fetch", "got", "superagent",
		"python-httpx", "python-requests", "aiohttp", "urllib3", "httpx",
		"go-http-client", "go-resty", "okhttp", "reqwest",
		"curl", "wget", "httpie":
		return true
	default:
		return false
	}
}

func isAuthOrCredentialKeyword(word string) bool {
	switch strings.ToLower(word) {
	case "bearer", "basic", "digest", "hoba", "mutual", "negotiate", "ntlm",
		"oauth", "scram-sha-1", "scram-sha-256", "vapid",
		"authorization", "cookie", "set-cookie", "token", "secret", "password", "passwd",
		"apikey", "api_key", "api-key", "access_token", "access-token",
		"refresh_token", "refresh-token", "auth_token", "auth-token",
		"session_token", "session-token", "client_secret", "client-secret",
		"management_key", "management-key", "private_key", "private-key":
		return true
	default:
		return false
	}
}

// isAuthOrCredentialLabelToken matches standalone or separator-terminated auth/credential
// markers (e.g. "Bearer", "Bearer:", "Token", "Authorization:", "token=") whose value
// follows in the next token.
func isAuthHeaderKeyword(word string) bool {
	switch strings.ToLower(word) {
	case "authorization", "cookie", "set-cookie":
		return true
	default:
		return false
	}
}

func isAuthOrCredentialLabelToken(token string) bool {
	trimmed := strings.TrimRight(token, ":=")
	return trimmed != "" && isAuthOrCredentialKeyword(trimmed)
}

// splitInlineAuthLabel parses inline "key:value" / "key=value" tokens
// (e.g. "Bearer:secret", "Authorization:[redacted]", "token=[redacted]").
func splitInlineAuthLabel(token string) (key string, val string, ok bool) {
	idx := strings.IndexAny(token, ":=")
	if idx <= 0 || idx == len(token)-1 {
		return "", "", false
	}
	key = token[:idx]
	if !isAuthOrCredentialKeyword(key) {
		return "", "", false
	}
	return key, token[idx+1:], true
}

func isDisallowedUserAgentProduct(product string) bool {
	lower := strings.ToLower(product)
	if isAuthOrCredentialKeyword(lower) {
		return true
	}
	switch lower {
	case "unknown", "null", "none", "nil", "undefined", "n/a":
		return true
	default:
		return false
	}
}

func looksLikeSecretUserAgentToken(token string) bool {
	if token == "" || len(token) >= 32 {
		return true
	}
	if userAgentSecretPrefixRegex.MatchString(token) {
		return true
	}
	var upper, lower, digits, transitions int
	allHex := len(token) >= 16
	prevClass := byte(0) // 1=lower, 2=upper, 3=digit, 4=sep
	for i := range len(token) {
		b := token[i]
		var cls byte
		switch {
		case b >= '0' && b <= '9':
			digits++
			cls = 3
		case b >= 'a' && b <= 'z':
			lower++
			cls = 1
			if b > 'f' {
				allHex = false
			}
		case b >= 'A' && b <= 'Z':
			upper++
			cls = 2
			if b > 'F' {
				allHex = false
			}
		default:
			cls = 4
			allHex = false
		}
		if prevClass != 0 && cls != prevClass {
			transitions++
		}
		prevClass = cls
	}
	if allHex && digits > 0 {
		return true
	}
	// Reject Base64/Base64URL-style and high-entropy alphanumeric random tokens.
	if len(token) >= 12 && digits >= 2 && upper > 0 && lower > 0 && transitions >= 6 {
		return true
	}
	if len(token) >= 16 && digits >= 4 && (upper > 0 || lower > 0) && transitions >= 6 {
		return true
	}
	if len(token) >= 12 && upper >= 4 && lower >= 4 {
		startsLower := token[0] >= 'a' && token[0] <= 'z'
		if (startsLower && transitions >= 4) || transitions >= 7 {
			return true
		}
	}
	return false
}

func looksLikeHostnameProduct(token string) bool {
	dot := strings.IndexByte(token, '.')
	if dot < 0 {
		return false
	}
	if dot == 0 || dot == len(token)-1 || strings.LastIndexByte(token, '.') != dot {
		return true
	}
	switch strings.ToLower(token[dot:]) {
	case ".app", ".js", ".ts", ".py", ".go", ".rs", ".rb":
		return false
	default:
		return true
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
			return containsToken(lower, "codex")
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
				strings.Contains(lower, "roo code") ||
				strings.Contains(lower, "kilo-code") ||
				strings.Contains(lower, "kilocode")
		},
	},
	{
		category: "gemini-cli",
		match: func(lower string) bool {
			return strings.Contains(lower, "gemini-cli") ||
				strings.Contains(lower, "google-gemini-cli") ||
				strings.Contains(lower, "geminicli")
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
				strings.Contains(lower, "cherrystudio") ||
				strings.Contains(lower, "cherry studio")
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
	// Explicit SDK identifiers match before generic HTTP transport libraries so
	// combined User-Agents like "OpenAI/JS 4.70.0 httpx/0.27.2" keep their SDK.
	{
		category: "sdk-python",
		match: func(lower string) bool {
			return strings.Contains(lower, "openai/python") ||
				strings.Contains(lower, "openai-python") ||
				strings.Contains(lower, "anthropic-python") ||
				strings.Contains(lower, "anthropic-sdk-python") ||
				strings.Contains(lower, "litellm")
		},
	},
	{
		category: "sdk-js",
		match: func(lower string) bool {
			return strings.Contains(lower, "openai/js") ||
				strings.Contains(lower, "openai/node") ||
				strings.Contains(lower, "openai-js") ||
				strings.Contains(lower, "openai-node") ||
				strings.Contains(lower, "anthropic-typescript") ||
				strings.Contains(lower, "anthropic-sdk-typescript") ||
				strings.Contains(lower, "anthropic-sdk/") ||
				lower == "anthropic-sdk"
		},
	},
	{
		category: "sdk-go",
		match: func(lower string) bool {
			return strings.Contains(lower, "openai-go") ||
				strings.Contains(lower, "anthropic-sdk-go")
		},
	},
	{
		category: "sdk-python",
		match: func(lower string) bool {
			return strings.Contains(lower, "python-httpx") ||
				strings.Contains(lower, "httpx/") ||
				strings.Contains(lower, "python-requests") ||
				strings.Contains(lower, "aiohttp")
		},
	},
	{
		category: "sdk-js",
		match: func(lower string) bool {
			return strings.Contains(lower, "node-fetch") ||
				strings.Contains(lower, "undici") ||
				strings.Contains(lower, "axios") ||
				strings.Contains(lower, "bun/")
		},
	},
	{
		category: "sdk-go",
		match: func(lower string) bool {
			return strings.Contains(lower, "go-http-client") ||
				strings.Contains(lower, "go-resty")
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
	target := extractClassifiableUserAgentText(trimmed, 0)
	if target == "" {
		return "other"
	}
	lower := strings.ToLower(target)
	for _, rule := range clientCategoryRules {
		if rule.match(lower) {
			return rule.category
		}
	}
	return "other"
}

func extractClassifiableUserAgentText(raw string, depth int) string {
	const maxCommentUnwrapDepth = 4
	parsed := parseSanitizedUserAgent(raw)
	if parsed.hasUnmatchedClose {
		return ""
	}
	if parsed.hadOutsideContent {
		return parsed.safeOutsideText()
	}
	if depth >= maxCommentUnwrapDepth {
		return ""
	}
	comments := extractTopLevelCommentBodies(parsed.cleaned)
	if len(comments) == 0 {
		return ""
	}
	parts := make([]string, 0, len(comments))
	for _, body := range comments {
		if text := extractClassifiableUserAgentText(body, depth+1); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, " ")
}

func extractTopLevelCommentBodies(ua string) []string {
	var bodies []string
	var cur strings.Builder
	depth := 0
	escaped := false
	for i := range len(ua) {
		ch := ua[i]
		if depth == 0 {
			if ch == '(' {
				depth = 1
				escaped = false
				cur.Reset()
			}
			continue
		}
		if escaped {
			cur.WriteByte('\\')
			cur.WriteByte(ch)
			escaped = false
			continue
		}
		switch ch {
		case '\\':
			escaped = true
		case '(':
			depth++
			cur.WriteByte(ch)
		case ')':
			depth--
			if depth == 0 {
				if trimmed := strings.TrimSpace(cur.String()); trimmed != "" {
					bodies = append(bodies, trimmed)
				}
				cur.Reset()
			} else {
				cur.WriteByte(ch)
			}
		default:
			cur.WriteByte(ch)
		}
	}
	if depth > 0 {
		if trimmed := strings.TrimSpace(cur.String()); trimmed != "" {
			bodies = append(bodies, trimmed)
		}
	}
	return bodies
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

// SanitizeUserAgentPrefix extracts the most specific sanitized Product[/Version]
// prefix from a User-Agent string without requiring a closed product allowlist.
// Parenthetical comments, credentials, URLs, emails, query strings, and non-ASCII
// or high-entropy fragments are stripped.
func SanitizeUserAgentPrefix(ua string) string {
	parsed := parseSanitizedUserAgent(ua)
	if parsed.cleaned == "" || parsed.hasUnmatchedClose {
		return ""
	}
	var best string
	// Tier order (arbitrary unversioned bare tokens are never emitted):
	// 5 = specific slash/scoped/compound product with valid version
	// 4 = specific slash/scoped product without valid version
	// 3 = generic runtime/browser product with valid version
	// 2 = generic slash product without valid version
	// 1 = generic bare runtime product (e.g. "undici")
	bestTier := 0
	for segIdx, tokens := range parsed.segments {
		skipped := parsed.skipped[segIdx]
		for i := 0; i < len(tokens); i++ {
			if skipped[i] {
				continue
			}
			cand, tier, consumed := extractUserAgentCandidate(tokens, skipped, i)
			if consumed > 1 {
				i += consumed - 1
			}
			if cand == "" || len(cand) > maxUserAgentPrefixBytes {
				continue
			}
			if tier > bestTier {
				best = cand
				bestTier = tier
			}
		}
	}
	return best
}

// RedactUserAgentForOutput returns a sanitized Product[/Version] prefix or falls
// back to the canonical client category. Absent User-Agents remain absent.
func RedactUserAgentForOutput(raw string) string {
	if raw == "" {
		return ""
	}
	if prefix := SanitizeUserAgentPrefix(raw); prefix != "" {
		return prefix
	}
	return ClassifyUserAgent(raw)
}

type parsedUserAgent struct {
	cleaned           string
	segments          [][]string
	skipped           [][]bool
	hadOutsideContent bool
	hasUnmatchedClose bool
}

func (p parsedUserAgent) safeOutsideText() string {
	var parts []string
	for segIdx, tokens := range p.segments {
		skipped := p.skipped[segIdx]
		for i, tok := range tokens {
			if !skipped[i] {
				parts = append(parts, tok)
			}
		}
	}
	return strings.Join(parts, " ")
}

func parseSanitizedUserAgent(raw string) parsedUserAgent {
	cleaned := sanitizeRequestMetadata(SanitizeCredentialText(raw), 0)
	if cleaned == "" {
		return parsedUserAgent{}
	}
	rawSegments, hasUnmatchedClose := splitUserAgentOutsideComments(cleaned)
	res := parsedUserAgent{
		cleaned:           cleaned,
		hadOutsideContent: len(rawSegments) > 0,
		hasUnmatchedClose: hasUnmatchedClose,
	}
	if hasUnmatchedClose || len(rawSegments) == 0 {
		return res
	}
	res.segments = make([][]string, len(rawSegments))
	res.skipped = make([][]bool, len(rawSegments))
	skipNextToken := false
segLoop:
	for segIdx, seg := range rawSegments {
		tokens := strings.Fields(seg)
		skipped := make([]bool, len(tokens))
		for i, tok := range tokens {
			if strings.Contains(strings.ToLower(tok), "[redacted]") {
				// Fail closed on any trailing fragments after credential redaction
				// (e.g. unclosed "token=(note HiddenClient/1.0" -> "token=[redacted] HiddenClient/1.0").
				for j := i; j < len(tokens); j++ {
					skipped[j] = true
				}
				res.segments[segIdx] = tokens
				res.skipped[segIdx] = skipped
				res.segments = res.segments[:segIdx+1]
				res.skipped = res.skipped[:segIdx+1]
				break segLoop
			}
			if isAuthOrCredentialLabelToken(tok) {
				skipped[i] = true
				skipNextToken = true
				continue
			}
			if key, val, ok := splitInlineAuthLabel(tok); ok {
				skipped[i] = true
				skipNextToken = isAuthHeaderKeyword(key) && isAuthOrCredentialKeyword(val)
				continue
			}
			if skipNextToken {
				skipped[i] = true
				skipNextToken = false
				continue
			}
		}
		res.segments[segIdx] = tokens
		res.skipped[segIdx] = skipped
	}
	return res
}

func splitUserAgentOutsideComments(ua string) ([]string, bool) {
	segments := make([]string, 0, 2)
	var b strings.Builder
	depth := 0
	escaped := false
	hasUnmatchedClose := false
	flush := func() {
		if trimmed := strings.TrimSpace(b.String()); trimmed != "" {
			segments = append(segments, trimmed)
		}
		b.Reset()
	}
	for i := range len(ua) {
		ch := ua[i]
		if depth > 0 {
			if escaped {
				escaped = false
				continue
			}
			switch ch {
			case '\\':
				escaped = true
			case '(':
				depth++
			case ')':
				depth--
			}
			continue
		}
		switch ch {
		case '(':
			flush()
			depth = 1
			escaped = false
		case ')':
			hasUnmatchedClose = true
			flush()
		default:
			b.WriteByte(ch)
		}
	}
	flush()
	return segments, hasUnmatchedClose
}

func extractUserAgentCandidate(tokens []string, skipped []bool, idx int) (candidate string, tier int, consumed int) {
	tok := tokens[idx]
	if isDisallowedUserAgentProduct(tok) {
		return "", 0, 1
	}
	if strings.Contains(tok, "/") {
		product, version, ok := parseSlashUserAgentToken(tok)
		if !ok {
			return "", 0, 1
		}
		consumed = 1
		if version == "" && idx+1 < len(tokens) && isCompoundSlashSubProduct(tok) && userAgentVersionPattern.MatchString(tokens[idx+1]) {
			product = tok
			version = tokens[idx+1]
			consumed = 2
		}
		generic := isGenericUserAgentProduct(product)
		if !generic && !strings.HasPrefix(product, "@") && !strings.Contains(product, "/") && userAgentTitleWordPattern.MatchString(product) {
			if prefix := leadingTitleProductWords(tokens, skipped, idx); prefix != "" {
				product = prefix + " " + product
			}
		}
		candidate = product
		if version != "" {
			if strings.Contains(product, "/") && !strings.HasPrefix(product, "@") && consumed == 2 {
				candidate = product + " " + version
			} else {
				candidate = product + "/" + version
			}
		}
		if generic {
			if version != "" {
				return candidate, 3, consumed
			}
			return candidate, 2, consumed
		}
		if version != "" {
			return candidate, 5, consumed
		}
		return candidate, 4, consumed
	}
	if !isValidBareUserAgentProduct(tok) || !isGenericUserAgentProduct(tok) {
		return "", 0, 1
	}
	return tok, 1, 1
}

func leadingTitleProductWords(tokens []string, skipped []bool, idx int) string {
	const maxLeadingWords = 2
	start := idx
	for range maxLeadingWords {
		if start == 0 {
			break
		}
		prevIdx := start - 1
		if skipped[prevIdx] {
			break
		}
		prev := tokens[prevIdx]
		if !userAgentTitleWordPattern.MatchString(prev) ||
			isDisallowedUserAgentProduct(prev) ||
			isGenericUserAgentProduct(prev) ||
			looksLikeSecretUserAgentToken(prev) ||
			looksLikeHostnameProduct(prev) {
			break
		}
		start = prevIdx
	}
	if start == idx {
		return ""
	}
	return strings.Join(tokens[start:idx], " ")
}

func isValidBareUserAgentProduct(tok string) bool {
	if !userAgentProductWordPattern.MatchString(tok) {
		return false
	}
	if isDisallowedUserAgentProduct(tok) || looksLikeSecretUserAgentToken(tok) || looksLikeHostnameProduct(tok) {
		return false
	}
	return true
}

func isValidSubProduct(tok string) bool {
	if !userAgentSubProductPattern.MatchString(tok) {
		return false
	}
	if isDisallowedUserAgentProduct(tok) || looksLikeSecretUserAgentToken(tok) || looksLikeHostnameProduct(tok) {
		return false
	}
	return true
}

func isCompoundSlashSubProduct(tok string) bool {
	parts := strings.Split(tok, "/")
	if len(parts) != 2 {
		return false
	}
	return isValidBareUserAgentProduct(parts[0]) && isValidSubProduct(parts[1])
}

func parseSlashUserAgentToken(tok string) (product string, version string, ok bool) {
	if strings.Contains(tok, "://") {
		return "", "", false
	}
	parts := strings.Split(tok, "/")
	if len(parts) < 2 {
		return "", "", false
	}
	// Scoped package form: @scope/pkg[/version]
	if strings.HasPrefix(parts[0], "@") {
		scopeBody := strings.TrimPrefix(parts[0], "@")
		if !userAgentScopePattern.MatchString(parts[0]) ||
			isDisallowedUserAgentProduct(scopeBody) ||
			looksLikeSecretUserAgentToken(scopeBody) ||
			looksLikeHostnameProduct(scopeBody) ||
			!isValidBareUserAgentProduct(parts[1]) {
			return "", "", false
		}
		scopedProduct := parts[0] + "/" + parts[1]
		if len(parts) >= 3 && userAgentVersionPattern.MatchString(parts[2]) {
			return scopedProduct, parts[2], true
		}
		return scopedProduct, "", true
	}
	// Standard product/version or product/subproduct/version or product/version/extra
	if !isValidBareUserAgentProduct(parts[0]) {
		return "", "", false
	}
	if userAgentVersionPattern.MatchString(parts[1]) {
		return parts[0], parts[1], true
	}
	if len(parts) >= 3 &&
		isValidSubProduct(parts[1]) &&
		userAgentVersionPattern.MatchString(parts[2]) {
		return parts[0] + "/" + parts[1], parts[2], true
	}
	return parts[0], "", true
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
