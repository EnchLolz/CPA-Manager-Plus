package proxy

import (
	"errors"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"strings"
	"time"
)

var errNonCanonicalProxyRequestPath = errors.New("proxy request path must be canonical")

// IsCanonicalProxyRequest enforces the unified Proxy Path Canonicalization
// contract before route classification, auth/permission dispatch, body
// rewriting, mutation guards, saved management-key injection, or upstream
// forwarding.
//
// A request is canonical only when:
//  1. r and r.URL are non-nil and r.URL.Path is a rooted, non-empty ASCII path
//     with no percent-escaped differences (RawPath == "" and EscapedPath() == Path).
//  2. The decoded path contains no repeated slashes ("//"), dot segments ("."
//     or ".."), backslashes, literal percent signs (left behind by double/multi
//     encoding such as "%252e"), query/fragment delimiters ("?"/"#"), matrix
//     parameters (";"), spaces, or ASCII control/non-ASCII bytes.
//  3. When r.RequestURI is populated by net/http or httptest, its wire path
//     prior to "?" matches r.URL.Path byte-for-byte (supporting both origin-form
//     "/path" and RFC 7230 / httptest absolute-form "scheme://host/path").
func IsCanonicalProxyRequest(r *http.Request) bool {
	if r == nil || r.URL == nil || !isCanonicalRequestPath(r.URL) {
		return false
	}
	if r.RequestURI != "" {
		if strings.Contains(r.RequestURI, "#") {
			return false
		}
		rawTarget, _, _ := strings.Cut(r.RequestURI, "?")
		if !matchesCanonicalRequestTarget(rawTarget, r.URL) {
			return false
		}
	}
	return true
}

func matchesCanonicalRequestTarget(rawTarget string, u *url.URL) bool {
	if u == nil || rawTarget == "" {
		return false
	}
	if rawTarget == u.Path {
		return true
	}
	if u.Scheme != "" && u.Host != "" {
		prefix := u.Scheme + "://" + u.Host
		if strings.HasPrefix(rawTarget, prefix) {
			return strings.TrimPrefix(rawTarget, prefix) == u.Path
		}
	}
	return false
}

func isCanonicalRequestPath(u *url.URL) bool {
	if u == nil || u.Path == "" || u.RawPath != "" || u.Opaque != "" || u.Fragment != "" {
		return false
	}
	if u.EscapedPath() != u.Path {
		return false
	}
	return isCanonicalDecodedProxyPath(u.Path)
}

// CloseUnreadRequestBody aborts post-handler keep-alive draining on early
// rejection paths. Over HTTP/1.x it also marks the response Connection: close;
// over HTTP/2+ it avoids Connection: close so Go's HTTP/2 server resets only
// the rejected stream without retiring the multiplexed TCP connection.
func CloseUnreadRequestBody(w http.ResponseWriter, r *http.Request) {
	if r == nil || r.Body == nil || r.Body == http.NoBody || (r.ContentLength == 0 && len(r.TransferEncoding) == 0) {
		return
	}
	if w == nil {
		return
	}
	if !r.ProtoAtLeast(2, 0) {
		w.Header().Set("Connection", "close")
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Unix(1, 0))
}

func wrapWriteErrorClosingUnreadBody(r *http.Request, writeError func(http.ResponseWriter, int, error)) func(http.ResponseWriter, int, error) {
	if writeError == nil {
		return nil
	}
	return func(w http.ResponseWriter, status int, err error) {
		CloseUnreadRequestBody(w, r)
		writeError(w, status, err)
	}
}

func wrapMethodNotAllowedClosingUnreadBody(r *http.Request, methodNotAllowed func(http.ResponseWriter)) func(http.ResponseWriter) {
	if methodNotAllowed == nil {
		return nil
	}
	return func(w http.ResponseWriter) {
		CloseUnreadRequestBody(w, r)
		methodNotAllowed(w)
	}
}

func rejectNonCanonicalRequest(w http.ResponseWriter, r *http.Request, writeError func(http.ResponseWriter, int, error), err error) {
	CloseUnreadRequestBody(w, r)
	if w != nil {
		w.Header().Set("Cache-Control", "no-store")
	}
	writeError(w, http.StatusNotFound, err)
}

func isCanonicalDecodedProxyPath(p string) bool {
	if p == "" || !strings.HasPrefix(p, "/") {
		return false
	}
	if isTrailingSlashFencedManagementPath(p) {
		return false
	}
	if strings.Contains(p, "//") || strings.ContainsAny(p, "\\%?#;") {
		return false
	}
	for i := range len(p) {
		if p[i] <= 0x20 || p[i] >= 0x7f {
			return false
		}
	}
	for _, segment := range strings.Split(p, "/") {
		if segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

// IsNonCanonicalProxyNamespaceRequest reports whether r is non-canonical while
// addressing or traversing any CPAMP-proxied CPA namespace (/v0/management,
// /v0/resource, /v8/management, /v1/models, /models), including trailing-slash
// variants on exact-match v8 routes and fenced v0 management routes. Router
// middleware uses this predicate to fail closed with 404 before http.ServeMux
// can emit 301/307 clean-path redirects or dispatch non-canonical paths.
func IsNonCanonicalProxyNamespaceRequest(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	if isTrailingSlashFencedManagementPath(r.URL.Path) {
		return true
	}
	if IsCanonicalProxyRequest(r) {
		return isTrailingSlashV8ManagementPath(r.URL.Path)
	}
	for _, raw := range rawProxyRequestCandidates(r) {
		if candidateTouchesProxiedNamespace(raw) {
			return true
		}
	}
	return false
}

func isTrailingSlashV8ManagementPath(p string) bool {
	return strings.HasPrefix(p, "/v8/management/") && strings.HasSuffix(p, "/")
}

func isTrailingSlashFencedManagementPath(p string) bool {
	switch strings.ToLower(p) {
	case "/v0/management/api-keys/",
		"/v0/management/auth-files/",
		"/v0/management/auth-files/status/",
		"/v0/management/auth-files/fields/",
		"/v0/management/auth-files/download/",
		"/v0/management/auth-files/models/",
		"/v0/management/auth-files/refresh/":
		return true
	default:
		return false
	}
}

func rawProxyRequestCandidates(r *http.Request) []string {
	out := make([]string, 0, 4)
	if r.URL != nil {
		if r.URL.Path != "" {
			out = append(out, r.URL.Path)
		}
		if r.URL.RawPath != "" {
			out = append(out, r.URL.RawPath)
		}
		if esc := r.URL.EscapedPath(); esc != "" {
			out = append(out, esc)
		}
	}
	if r.RequestURI != "" {
		rawTarget, _, _ := strings.Cut(r.RequestURI, "?")
		if rawTarget != "" {
			if r.URL != nil && r.URL.Scheme != "" && r.URL.Host != "" {
				prefix := r.URL.Scheme + "://" + r.URL.Host
				if strings.HasPrefix(rawTarget, prefix) {
					rawTarget = strings.TrimPrefix(rawTarget, prefix)
				}
			}
			out = append(out, rawTarget)
		}
	}
	return out
}

func candidateTouchesProxiedNamespace(raw string) bool {
	if raw == "" {
		return false
	}
	const maxUnescapePasses = 8
	current := raw
	converged := false
	for pass := 0; pass <= maxUnescapePasses; pass++ {
		normalized := strings.ReplaceAll(current, "\\", "/")
		if !strings.HasPrefix(normalized, "/") {
			normalized = "/" + normalized
		}
		for _, variant := range []string{normalized, stripMatrixParameters(normalized)} {
			if matchesProxiedNamespacePrefix(variant) || matchesProxiedNamespacePrefix(path.Clean(variant)) {
				return true
			}
		}
		decoded, err := url.PathUnescape(current)
		if err != nil {
			return true
		}
		if decoded == current {
			converged = true
			break
		}
		current = decoded
	}
	return !converged
}

func stripMatrixParameters(p string) string {
	if !strings.Contains(p, ";") {
		return p
	}
	segments := strings.Split(p, "/")
	for i, seg := range segments {
		if idx := strings.IndexByte(seg, ';'); idx >= 0 {
			segments[i] = seg[:idx]
		}
	}
	return strings.Join(segments, "/")
}

func matchesProxiedNamespacePrefix(p string) bool {
	return hasBoundaryPrefix(p, "/v0/management") ||
		hasBoundaryPrefix(p, "/v0/resource") ||
		hasBoundaryPrefix(p, "/v8/management") ||
		hasBoundaryPrefix(p, "/v1/models") ||
		hasBoundaryPrefix(p, "/models")
}

func hasBoundaryPrefix(p, prefix string) bool {
	if p == prefix {
		return true
	}
	if !strings.HasPrefix(p, prefix) || len(p) <= len(prefix) {
		return false
	}
	return strings.ContainsRune("/%?#;", rune(p[len(prefix)]))
}

var cpaCompleteBuiltinManagementPathHeads = map[string]struct{}{
	"account-action-candidates":   {},
	"accounts":                    {},
	"api-call":                    {},
	"api-key-aliases":             {},
	"api-key-usage":               {},
	"api-keys":                    {},
	"auth-files":                  {},
	"claude-api-key":              {},
	"codex-api-key":               {},
	"codex-inspection":            {},
	"config":                      {},
	"config.yaml":                 {},
	"cpa-connection":              {},
	"dashboard":                   {},
	"debug":                       {},
	"error-logs-max-files":        {},
	"force-model-prefix":          {},
	"gemini-api-key":              {},
	"get-auth-status":             {},
	"interactions-api-key":        {},
	"latest-version":              {},
	"logging-to-file":             {},
	"logs":                        {},
	"logs-max-total-size-mb":      {},
	"max-retry-credentials":       {},
	"max-retry-interval":          {},
	"meta-api-key":                {},
	"model-definitions":           {},
	"model-prices":                {},
	"monitoring":                  {},
	"oauth-callback":              {},
	"oauth-excluded-models":       {},
	"oauth-model-alias":           {},
	"oauth-request-scoped-errors": {},
	"oauth-session":               {},
	"openai-compatibility":        {},
	"plugin-store":                {},
	"plugins":                     {},
	"proxy-url":                   {},
	"quota":                       {},
	"quota-exceeded":              {},
	"quota-snapshots":             {},
	"reload":                      {},
	"request-error-logs":          {},
	"request-log":                 {},
	"request-log-by-id":           {},
	"request-retry":               {},
	"reset-quota":                 {},
	"routing":                     {},
	"usage":                       {},
	"usage-queue":                 {},
	"usage-statistics-enabled":    {},
	"vertex":                      {},
	"vertex-api-key":              {},
	"ws-auth":                     {},
	"xai-api-key":                 {},
}

func isCPABuiltinManagementHead(head, rest string) bool {
	lowerHead := strings.ToLower(head)
	if lowerHead == "" {
		return false
	}
	if _, reserved := cpaBuiltinManagementPathHeads[lowerHead]; reserved {
		return true
	}
	if _, reserved := cpaCompleteBuiltinManagementPathHeads[lowerHead]; reserved {
		return true
	}
	if !strings.Contains(rest, "/") && strings.HasSuffix(lowerHead, "-auth-url") && len(lowerHead) > len("-auth-url") {
		return true
	}
	return false
}

// sanitizeUpstreamProxyHeaders removes client-supplied hop-by-hop headers,
// upgrade and forwarding headers, cookies, and X-Management-Key when
// substituting the saved CPA management key.
func sanitizeUpstreamProxyHeaders(header http.Header, useSavedManagementKey bool) {
	if header == nil {
		return
	}
	var connectionValues []string
	for k, vals := range header {
		if strings.EqualFold(k, "Connection") {
			connectionValues = append(connectionValues, vals...)
		}
	}
	for _, rawConnection := range connectionValues {
		for _, token := range strings.Split(rawConnection, ",") {
			token = strings.TrimSpace(token)
			if token == "" {
				continue
			}
			deleteHeaderCaseInsensitive(header, token)
		}
	}
	for _, name := range []string{
		"Upgrade",
		"Connection",
		"Proxy-Connection",
		"Keep-Alive",
		"Te",
		"Trailer",
		"Transfer-Encoding",
		"Expect",
		"Cookie",
		"Cookie2",
		"Forwarded",
		"X-Real-IP",
		"X-Url-Scheme",
		"Front-End-Https",
	} {
		deleteHeaderCaseInsensitive(header, name)
	}
	for k := range header {
		if strings.HasPrefix(strings.ToLower(k), "x-forwarded-") {
			delete(header, k)
		}
	}
	// Setting X-Forwarded-For to nil tells httputil.ReverseProxy (Director mode)
	// not to synthesize or append X-Forwarded-For headers.
	header["X-Forwarded-For"] = nil
	if useSavedManagementKey {
		deleteHeaderCaseInsensitive(header, "X-Management-Key")
	}
}

func deleteHeaderCaseInsensitive(header http.Header, name string) {
	header.Del(name)
	for k := range header {
		if strings.EqualFold(k, name) {
			delete(header, k)
		}
	}
}

func headerValuesCaseInsensitive(header http.Header, key string) []string {
	if len(header) == 0 {
		return nil
	}
	var values []string
	for k, vals := range header {
		if strings.EqualFold(k, key) {
			values = append(values, vals...)
		}
	}
	return values
}

func hasNonEmptyHeaderValue(header http.Header, key string) bool {
	for _, value := range headerValuesCaseInsensitive(header, key) {
		if strings.TrimSpace(value) != "" {
			return true
		}
	}
	return false
}

func normalizeRawUploadAuthFileName(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" ||
		trimmed == "." ||
		trimmed == ".." ||
		strings.ContainsAny(trimmed, "/\\") ||
		filepath.VolumeName(trimmed) != "" {
		return "", errors.New("invalid auth file name")
	}
	base := filepath.Base(trimmed)
	if base == "" || base == "." || base == ".." {
		return "", errors.New("invalid auth file name")
	}
	if !strings.HasSuffix(strings.ToLower(base), ".json") {
		return "", errors.New("auth file name must end with .json")
	}
	return base, nil
}

func normalizeMultipartAuthFileName(rawName string) (string, error) {
	base := filepath.Base(strings.TrimSpace(rawName))
	if base == "" || base == "." || base == ".." || base == string(filepath.Separator) {
		return "", errors.New("invalid uploaded auth file name")
	}
	return base, nil
}
