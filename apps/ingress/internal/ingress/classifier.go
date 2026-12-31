package ingress

import (
	"net/http"
	"net/url"
	"path"
	"strings"
)

// FixedBootstrapDiscoveryPath is the only fixed unauthenticated Bootstrap
// carrier. It is intentionally duplicated at the module boundary because the
// Ingress module must remain stdlib-only; repo contract tests assert the value
// against the Manager routing contract and fixture.
const FixedBootstrapDiscoveryPath = "/.well-known/cpamp-bootstrap"

// FixedBootstrapUIPath is the fixed Bootstrap browser entry shell under FixedBootstrapDiscoveryPath.
const FixedBootstrapUIPath = FixedBootstrapDiscoveryPath + "/ui"

// Route identifies the internal owner of a public request.
type Route uint8

const (
	RouteGateway Route = iota
	RouteManager
	RouteDeny
)

// ControlMatcher is the single replacement seam for control route ownership.
// Runtime 12 supplies transitional path evidence. A later configuration slice
// can replace it with an effective controlBasePath matcher without changing the
// transport proxies or Compose topology.
type ControlMatcher interface {
	Matches(path string) bool
}

type ControlMatcherFunc func(path string) bool

func (f ControlMatcherFunc) Matches(path string) bool {
	return f(path)
}

type Classifier struct {
	control ControlMatcher
	retired ControlMatcher
}

func NewClassifier(control ControlMatcher) Classifier {
	if control == nil {
		panic("ingress: control matcher is required")
	}
	return Classifier{control: control}
}

// NewOwnershipClassifier adds a deny-only matcher for previous verified
// Control namespaces. Retired paths are rejected in Ingress, before any
// Manager or Gateway proxy can receive Manager/Admin credentials.
func NewOwnershipClassifier(control ControlMatcher, retired ControlMatcher) Classifier {
	if control == nil {
		panic("ingress: control matcher is required")
	}
	return Classifier{control: control, retired: retired}
}

func (c Classifier) Classify(path string) Route {
	if isCanonicalControlIngressPath(path) && !privateRoutingExactPath(path) && !pluginResourceExactPath(path) && c.control != nil && c.control.Matches(path) {
		return resolveOwnership(fixedDiscoveryCandidate(path), true, c.retired != nil && c.retired.Matches(path))
	}
	if pluginResourceCandidate(path) {
		return RouteDeny // A path-only query cannot prove the request method.
	}
	candidates := routeCandidates(path)
	if privateRoutingCandidate(candidates) {
		return RouteDeny
	}
	fixed, active, retired := c.candidateOwnership(candidates)
	return resolveOwnership(fixed, active, retired)
}

// ClassifyRequest inspects URL.Path, RawPath/EscapedPath, and RequestURI
// candidates before ownership is selected. Bounded multi-pass unescaping (up to
// 8 passes, failing closed with RouteDeny on non-convergence) and segment
// matrix-parameter stripping are considered so encoded separators/dot segments
// cannot turn a Control-owned request into Gateway traffic after an
// intermediary normalizes it. Credential headers are deliberately not read here.
func (c Classifier) ClassifyRequest(r *http.Request) Route {
	if r == nil || r.URL == nil {
		return RouteGateway
	}
	if exactBrandResource(r) {
		return RouteManager
	}
	pathValue := r.URL.Path
	if pathValue == "" {
		pathValue = "/"
	}
	if isCanonicalControlIngressRequest(r, pathValue) && !privateRoutingExactPath(pathValue) && !pluginResourceExactPath(pathValue) && c.control != nil && c.control.Matches(pathValue) {
		return resolveOwnership(fixedDiscoveryCandidate(pathValue), true, c.retired != nil && c.retired.Matches(pathValue))
	}
	if route, handled := classifyPluginResource(r); handled {
		return route
	}
	values := []string{pathValue, r.URL.RawPath, r.URL.EscapedPath(), r.RequestURI}
	fixed, active, retired := false, false, false
	for _, value := range values {
		if value == "" {
			continue
		}
		if index := strings.IndexByte(value, '?'); index >= 0 {
			value = value[:index]
		}
		candidates, converged := routeCandidatesBounded(value)
		if !converged || privateRoutingCandidate(candidates) {
			return RouteDeny
		}
		candidateFixed, candidateActive, candidateRetired := c.candidateOwnership(candidates)
		fixed = fixed || candidateFixed
		active = active || candidateActive
		retired = retired || candidateRetired
	}
	return resolveOwnership(fixed, active, retired)
}

// The two brand exceptions are method-aware and intentionally do not use
// routeCandidates: encoded/subpath/lookalike requests keep normal ownership.
// Manager and fixture parity is checked across the stdlib module boundary.
func exactBrandResource(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	if r.URL.Path != "/favicon.ico" && r.URL.Path != "/apple-touch-icon.png" {
		return false
	}
	if r.URL.EscapedPath() != r.URL.Path {
		return false
	}
	return r.RequestURI == "" || strings.SplitN(r.RequestURI, "?", 2)[0] == r.URL.Path
}

func (c Classifier) candidateOwnership(candidates []string) (fixed, active, retired bool) {
	for _, candidate := range candidates {
		fixed = fixed || fixedDiscoveryCandidate(candidate)
		active = active || c.control.Matches(candidate)
		retired = retired || c.retired != nil && c.retired.Matches(candidate)
	}
	return fixed, active, retired
}

func resolveOwnership(fixed, active, retired bool) Route {
	if fixed {
		return RouteManager
	}
	if retired {
		return RouteDeny
	}
	if active {
		return RouteManager
	}
	return RouteGateway
}

func routeCandidates(value string) []string {
	candidates, _ := routeCandidatesBounded(value)
	return candidates
}

func routeCandidatesBounded(value string) ([]string, bool) {
	if value == "" {
		value = "/"
	}
	seen := make(map[string]struct{}, 16)
	result := make([]string, 0, 16)
	add := func(candidate string) {
		if candidate == "" {
			return
		}
		for _, variant := range []string{candidate, stripIngressMatrixParams(candidate)} {
			if _, ok := seen[variant]; !ok {
				seen[variant] = struct{}{}
				result = append(result, variant)
			}
			normalized := path.Clean(strings.ReplaceAll(variant, "\\", "/"))
			if _, ok := seen[normalized]; !ok {
				seen[normalized] = struct{}{}
				result = append(result, normalized)
			}
		}
	}
	const maxUnescapePasses = 8
	current := value
	converged := false
	for range maxUnescapePasses + 1 {
		add(current)
		decoded, err := url.PathUnescape(current)
		if err != nil {
			return result, false
		}
		if decoded == current {
			converged = true
			break
		}
		current = decoded
	}
	return result, converged
}

func stripIngressMatrixParams(p string) string {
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

// CPAManagementPaths are the CPA destination's remote management namespaces
// that no public client may reach through Ingress. `/v0/management` is the
// Manager's own public API and keeps its Control ownership; the CPA v8
// management API is reached only by the Manager's authenticated server-side
// consumers, so the transport edge refuses it instead of forwarding CPA
// management requests to the model Gateway.
var CPAManagementPaths = []string{"/v8/management"}

func hasIngressBoundaryPrefix(value, prefix string) bool {
	lowerValue := strings.ToLower(value)
	lowerPrefix := strings.ToLower(prefix)
	if lowerValue == lowerPrefix {
		return true
	}
	if !strings.HasPrefix(lowerValue, lowerPrefix) || len(lowerValue) <= len(lowerPrefix) {
		return false
	}
	return strings.ContainsRune("/%?#;", rune(lowerValue[len(lowerPrefix)]))
}

func matchesIngressRequestTarget(rawURI string, u *url.URL, expected string) bool {
	if u == nil || strings.Contains(rawURI, "#") {
		return false
	}
	rawTarget, _, _ := strings.Cut(rawURI, "?")
	if rawTarget == "" {
		return false
	}
	if rawTarget == expected {
		return true
	}
	if u.Scheme != "" && u.Host != "" {
		prefix := u.Scheme + "://" + u.Host
		if strings.HasPrefix(rawTarget, prefix) {
			return strings.TrimPrefix(rawTarget, prefix) == expected
		}
	}
	return false
}

func normalizeIngressRawTarget(raw string, u *url.URL) string {
	if raw == "" {
		return ""
	}
	if idx := strings.IndexByte(raw, '?'); idx >= 0 {
		raw = raw[:idx]
	}
	if u != nil && u.Scheme != "" && u.Host != "" {
		prefix := u.Scheme + "://" + u.Host
		if strings.HasPrefix(raw, prefix) {
			return strings.TrimPrefix(raw, prefix)
		}
	}
	return raw
}

func privateRoutingCandidate(candidates []string) bool {
	for _, value := range candidates {
		for _, private := range []string{
			IngressDrainControlPath,
			FreshRoutingControlPath,
			FreshRoutingAuthorityPath,
			"/internal/fresh-client-key-stage/probe",
			PrivateChatAdmissionPath,
			"/internal/v1/trial/release",
			"/internal/v1/trial",
		} {
			if hasIngressBoundaryPrefix(value, private) {
				return true
			}
		}
		for _, management := range CPAManagementPaths {
			if hasIngressBoundaryPrefix(value, management) {
				return true
			}
		}
	}
	return false
}

func privateRoutingExactPath(p string) bool {
	lower := strings.ToLower(p)
	for _, private := range []string{
		IngressDrainControlPath,
		FreshRoutingControlPath,
		FreshRoutingAuthorityPath,
		"/internal/fresh-client-key-stage/probe",
		PrivateChatAdmissionPath,
		"/internal/v1/trial/release",
		"/internal/v1/trial",
	} {
		target := strings.ToLower(private)
		if lower == target || strings.HasPrefix(lower, target+"/") {
			return true
		}
	}
	for _, management := range CPAManagementPaths {
		target := strings.ToLower(management)
		if lower == target || strings.HasPrefix(lower, target+"/") {
			return true
		}
	}
	return false
}

func pluginResourceExactPath(p string) bool {
	lower := strings.ToLower(p)
	return lower == PluginResourcesPathPrefix || strings.HasPrefix(lower, PluginResourcesPathPrefix+"/")
}

func isCanonicalControlIngressRequest(r *http.Request, pathValue string) bool {
	if r == nil || r.URL == nil || r.URL.RawPath != "" || r.URL.Opaque != "" || r.URL.Fragment != "" {
		return false
	}
	if r.URL.EscapedPath() != pathValue {
		return false
	}
	if r.RequestURI != "" && !matchesIngressRequestTarget(r.RequestURI, r.URL, pathValue) {
		return false
	}
	return isCanonicalControlIngressPath(pathValue)
}

func isCanonicalControlIngressPath(p string) bool {
	if p == "" || !strings.HasPrefix(p, "/") {
		return false
	}
	if strings.Contains(p, "//") || strings.ContainsAny(p, "\\%?#") {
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

func fixedDiscoveryCandidate(value string) bool {
	if value == FixedBootstrapDiscoveryPath || strings.HasPrefix(value, FixedBootstrapDiscoveryPath+"/") || strings.HasPrefix(value, FixedBootstrapDiscoveryPath+"%") {
		return true
	}
	normalized := path.Clean(strings.ReplaceAll(value, "\\", "/"))
	return normalized == FixedBootstrapDiscoveryPath || strings.HasPrefix(normalized, FixedBootstrapDiscoveryPath+"/")
}

// NewTransitionalClassifier reflects only the Manager paths proven by the
// current v2 router. These paths are deployment compatibility evidence, not
// the long-term CPAMP public contract.
func NewTransitionalClassifier() Classifier {
	exact := map[string]struct{}{
		"/":                         {},
		"/health":                   {},
		"/management.html":          {},
		"/setup":                    {},
		"/status":                   {},
		FixedBootstrapDiscoveryPath: {},
	}
	prefixes := []string{
		"/usage-service",
		"/v0/management",
	}
	return NewClassifier(ControlMatcherFunc(func(path string) bool {
		if _, ok := exact[path]; ok {
			return true
		}
		for _, prefix := range prefixes {
			if path == prefix || len(path) > len(prefix) && path[:len(prefix)] == prefix && path[len(prefix)] == '/' {
				return true
			}
		}
		return false
	}))
}
