package ingress

import (
	"net/http"
	"path"
	"strings"
)

// PluginResourcesPathPrefix is the CPA-provided plugin resource namespace. The
// Manager serves it because every response must enforce same-origin plugin
// document proxying with response-header filtering, Fetch Metadata checks, and
// route-shim injection for CPAMC compatibility; forwarded to the model Gateway
// it would simply be unreachable.
const PluginResourcesPathPrefix = "/v0/resource/plugins"

// pluginResourceCandidate unescapes twice and normalizes so malformed path
// aliases cannot reach the Gateway under intermediary path rewriting.
func pluginResourceCandidate(value string) bool {
	if index := strings.IndexByte(value, '?'); index >= 0 {
		value = value[:index]
	}
	candidates, converged := routeCandidatesBounded(value)
	if !converged {
		return true
	}
	for _, candidate := range candidates {
		raw := strings.ToLower(strings.ReplaceAll(candidate, "\\", "/"))
		for _, normalized := range []string{raw, path.Clean(raw)} {
			if normalized == PluginResourcesPathPrefix ||
				strings.HasPrefix(normalized, PluginResourcesPathPrefix+"/") ||
				strings.HasPrefix(normalized, PluginResourcesPathPrefix+"%") ||
				strings.HasPrefix(normalized, PluginResourcesPathPrefix+";") {
				return true
			}
		}
	}
	return false
}

// canonicalPluginResource reports whether the request is a bare, unescaped
// GET/HEAD for one plugin resource. Every other shape (write method, trailing
// separator, empty segment, encoded separator, dot segment, parameter) is a
// denial instead of Gateway traffic.
func canonicalPluginResource(r *http.Request) bool {
	if r == nil || r.URL == nil || r.URL.Opaque != "" || r.URL.Fragment != "" {
		return false
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	p := r.URL.Path
	if !strings.HasPrefix(p, PluginResourcesPathPrefix+"/") {
		return false
	}
	if p == PluginResourcesPathPrefix+"/" || strings.Contains(p, "//") ||
		strings.ContainsAny(p, "\\%?#;") || path.Clean(p) != p {
		return false
	}
	for i := range len(p) {
		if p[i] <= 0x20 || p[i] >= 0x7f {
			return false
		}
	}
	if r.URL.EscapedPath() != p || r.URL.RawPath != "" {
		return false
	}
	if r.RequestURI != "" && !matchesIngressRequestTarget(r.RequestURI, r.URL, p) {
		return false
	}
	return true
}

// classifyPluginResource resolves plugin resource ownership: a canonical
// resource belongs to the Manager, a plugin-shaped non-canonical request is
// denied outright.
func classifyPluginResource(r *http.Request) (Route, bool) {
	for _, value := range []string{r.URL.Path, r.URL.RawPath, r.URL.EscapedPath(), r.RequestURI} {
		if pluginResourceCandidate(value) {
			if canonicalPluginResource(r) {
				return RouteManager, true
			}
			return RouteDeny, true
		}
	}
	return RouteGateway, false
}
