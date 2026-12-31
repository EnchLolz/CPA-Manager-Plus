package update

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	proxyDialTimeout   = 15 * time.Second
	proxyDialKeepAlive = 30 * time.Second
)

var embeddedProxyAndHTTPURLSchemePattern = regexp.MustCompile(`(?i)(?:https?|socks5h?)://`)

// HasProxyEnv reports whether any HTTP or HTTPS proxy environment variable is non-empty.
func HasProxyEnv(getenv func(string) string) bool {
	return lookupEnvFirstNonEmpty(getenv, "HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy") != ""
}

// ProxyFromEnvironment resolves the proxy URL for req from the current process
// environment without global sync.Once caching, failing closed on malformed or
// unsupported proxy URLs.
func ProxyFromEnvironment(req *http.Request) (*url.URL, error) {
	return ProxyFuncFromEnv(os.Getenv)(req)
}

// ProxyFuncFromEnv returns a proxy resolution function reading HTTPS_PROXY/https_proxy,
// HTTP_PROXY/http_proxy, and NO_PROXY/no_proxy from getenv on each invocation.
// Uppercase variables take precedence over lowercase variables.
func ProxyFuncFromEnv(getenv func(string) string) func(*http.Request) (*url.URL, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	return func(req *http.Request) (*url.URL, error) {
		if req == nil || req.URL == nil {
			return nil, errors.New("proxy evaluation requires a request URL")
		}
		var rawProxy string
		switch strings.ToLower(req.URL.Scheme) {
		case "https":
			rawProxy = lookupEnvFirstNonEmpty(getenv, "HTTPS_PROXY", "https_proxy")
		case "http":
			rawProxy = lookupEnvFirstNonEmpty(getenv, "HTTP_PROXY", "http_proxy")
		default:
			return nil, nil
		}
		if rawProxy == "" {
			return nil, nil
		}
		proxyURL, _, err := parseProxyEnvValue(rawProxy)
		if err != nil {
			return nil, err
		}
		noProxy := lookupEnvFirstNonEmpty(getenv, "NO_PROXY", "no_proxy")
		if matchesNoProxy(req.URL, noProxy) {
			return nil, nil
		}
		return proxyURL, nil
	}
}

func lookupEnvFirstNonEmpty(getenv func(string) string, names ...string) string {
	if getenv == nil {
		return ""
	}
	for _, name := range names {
		if val := strings.TrimSpace(getenv(name)); val != "" {
			return val
		}
	}
	return ""
}

func parseProxyEnvValue(raw string) (*url.URL, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, "", nil
	}
	for _, r := range trimmed {
		if r <= 0x20 || r == 0x7f || unicode.IsSpace(r) || unicode.IsControl(r) {
			return nil, "", errors.New("invalid proxy configuration: disallowed whitespace or control character")
		}
	}
	var candidate string
	if strings.Contains(trimmed, "://") {
		if strings.HasPrefix(trimmed, "://") {
			return nil, "", errors.New("invalid proxy configuration: missing URL scheme")
		}
		candidate = trimmed
	} else {
		bare := strings.TrimSuffix(trimmed, "/")
		if bare == "" || strings.ContainsAny(bare, "/?#@\\") {
			return nil, "", errors.New("invalid proxy configuration: malformed host or missing URL scheme")
		}
		candidate = "http://" + bare
	}
	parsed, err := url.Parse(candidate)
	if err != nil || parsed == nil {
		return nil, "", errors.New("invalid proxy configuration: malformed URL")
	}
	return normalizeValidatedProxyURL(parsed)
}

func normalizeValidatedProxyURL(u *url.URL) (*url.URL, string, error) {
	if u == nil {
		return nil, "", errors.New("invalid proxy configuration: nil URL")
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	defaultPort := defaultProxySchemePort(scheme)
	if defaultPort == "" {
		return nil, "", fmt.Errorf("unsupported proxy URL scheme %q", u.Scheme)
	}
	if u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" {
		return nil, "", errors.New("invalid proxy configuration: query, fragment, and opaque forms are not permitted")
	}
	if u.Path != "" && u.Path != "/" {
		return nil, "", errors.New("invalid proxy configuration: non-root path is not permitted")
	}
	if u.Host == "" {
		return nil, "", errors.New("invalid proxy configuration: missing host")
	}
	for _, r := range u.Host {
		if r <= 0x20 || r >= 0x7f {
			return nil, "", errors.New("invalid proxy configuration: host must be printable ASCII")
		}
	}

	var host, portStr string
	if strings.HasPrefix(u.Host, "[") {
		closeIdx := strings.IndexByte(u.Host, ']')
		if closeIdx <= 1 {
			return nil, "", errors.New("invalid proxy configuration: malformed IPv6 host literal")
		}
		host = u.Host[1:closeIdx]
		rest := u.Host[closeIdx+1:]
		if rest != "" {
			if !strings.HasPrefix(rest, ":") || len(rest) == 1 {
				return nil, "", errors.New("invalid proxy configuration: invalid port suffix")
			}
			portStr = rest[1:]
		}
		addr, err := netip.ParseAddr(host)
		if err != nil || addr.Zone() != "" {
			return nil, "", errors.New("invalid proxy configuration: invalid IPv6 host address")
		}
	} else if strings.Contains(u.Host, ":") {
		h, p, err := net.SplitHostPort(u.Host)
		if err != nil || h == "" || p == "" {
			return nil, "", errors.New("invalid proxy configuration: malformed host:port")
		}
		host = h
		portStr = p
	} else {
		host = u.Host
	}

	if host == "" {
		return nil, "", errors.New("invalid proxy configuration: missing host")
	}
	if strings.Contains(host, ":") {
		addr, err := netip.ParseAddr(host)
		if err != nil || addr.Zone() != "" {
			return nil, "", errors.New("invalid proxy configuration: invalid IPv6 host address")
		}
	}

	if portStr == "" {
		portStr = defaultPort
	} else {
		if !isAllDigits(portStr) {
			return nil, "", errors.New("invalid proxy configuration: invalid port")
		}
		portNum, err := strconv.Atoi(portStr)
		if err != nil || portNum < 1 || portNum > 65535 {
			return nil, "", errors.New("invalid proxy configuration: port out of range")
		}
	}

	canonicalAddr := net.JoinHostPort(host, portStr)
	normalized := &url.URL{
		Scheme: scheme,
		User:   u.User,
		Host:   canonicalAddr,
	}
	return normalized, canonicalAddr, nil
}

func defaultProxySchemePort(scheme string) string {
	switch scheme {
	case "http":
		return "80"
	case "https":
		return "443"
	case "socks5", "socks5h":
		return "1080"
	default:
		return ""
	}
}

func matchesNoProxy(reqURL *url.URL, noProxy string) bool {
	if reqURL == nil {
		return false
	}
	rawHost := strings.TrimSpace(reqURL.Hostname())
	reqHost := strings.ToLower(strings.TrimSuffix(rawHost, "."))
	if reqHost == "" {
		return false
	}
	if reqHost == "localhost" || strings.HasSuffix(reqHost, ".localhost") {
		return true
	}

	var reqAddr netip.Addr
	var isReqIP bool
	if addr, err := netip.ParseAddr(rawHost); err == nil {
		if addr.Zone() == "" {
			reqAddr = addr.Unmap()
			isReqIP = true
		}
	} else if parsedIP := net.ParseIP(rawHost); parsedIP != nil {
		if addr, ok := netip.AddrFromSlice(parsedIP); ok {
			reqAddr = addr.Unmap()
			isReqIP = true
		}
	}
	if isReqIP && reqAddr.IsLoopback() {
		return true
	}

	if strings.TrimSpace(noProxy) == "" {
		return false
	}

	reqPort := reqURL.Port()
	if reqPort == "" {
		reqPort = defaultProxySchemePort(strings.ToLower(reqURL.Scheme))
	}

	for _, rawEntry := range strings.Split(noProxy, ",") {
		entry := strings.ToLower(strings.TrimSpace(rawEntry))
		if entry == "" {
			continue
		}
		if entry == "*" {
			return true
		}
		if prefix, err := netip.ParsePrefix(entry); err == nil {
			if isReqIP && prefix.Masked().Contains(reqAddr) {
				return true
			}
			continue
		}

		phost := entry
		pport := ""
		if h, p, err := net.SplitHostPort(entry); err == nil {
			if h == "" || p == "" {
				continue
			}
			phost = h
			pport = p
		}
		if strings.HasPrefix(phost, "[") && strings.HasSuffix(phost, "]") {
			phost = phost[1 : len(phost)-1]
		}
		if phost == "" {
			continue
		}
		if pport != "" && pport != reqPort {
			continue
		}

		if pAddr, err := netip.ParseAddr(phost); err == nil {
			if isReqIP && pAddr.Zone() == "" && reqAddr == pAddr.Unmap() {
				return true
			}
			continue
		}
		if isReqIP {
			continue
		}

		phost = strings.TrimSuffix(phost, ".")
		if phost == "*" {
			return true
		}
		if strings.HasPrefix(phost, "*.") {
			suffix := phost[1:]
			if len(suffix) > 1 && strings.HasSuffix(reqHost, suffix) {
				return true
			}
			continue
		}
		if strings.HasPrefix(phost, ".") {
			if len(phost) > 1 && strings.HasSuffix(reqHost, phost) {
				return true
			}
			continue
		}
		if phost != "" && (reqHost == phost || strings.HasSuffix(reqHost, "."+phost)) {
			return true
		}
	}
	return false
}

// RedactEmbeddedURLs strips userinfo credentials, query parameters, and fragments
// from embedded http, https, socks5, and socks5h URLs while keeping scheme, host,
// path, and trailing punctuation intact.
func RedactEmbeddedURLs(msg string) string {
	if msg == "" {
		return ""
	}
	var out strings.Builder
	out.Grow(len(msg))
	pos := 0
	for pos < len(msg) {
		loc := embeddedProxyAndHTTPURLSchemePattern.FindStringIndex(msg[pos:])
		if loc == nil {
			out.WriteString(msg[pos:])
			break
		}
		start := pos + loc[0]
		schemeEnd := pos + loc[1]
		out.WriteString(msg[pos:start])

		end := schemeEnd
		for end < len(msg) {
			c := msg[end]
			if c <= ' ' || c == '"' || c == '<' || c == '>' {
				break
			}
			end++
		}
		searchEnd := end
		if qf := strings.IndexAny(msg[schemeEnd:end], "?#"); qf >= 0 {
			searchEnd = schemeEnd + qf
		}
		if nextScheme := embeddedProxyAndHTTPURLSchemePattern.FindStringIndex(msg[schemeEnd:searchEnd]); nextScheme != nil {
			end = schemeEnd + nextScheme[0]
		}
		out.WriteString(redactSingleEmbeddedURL(msg[start:end]))
		pos = end
	}
	return out.String()
}

func redactSingleEmbeddedURL(raw string) string {
	suffix := ""
	cleaned := raw
	for len(cleaned) > 0 {
		last := cleaned[len(cleaned)-1]
		switch {
		case last == '.' || last == ',' || last == ';' || last == ':' || last == '\'':
			suffix = string(last) + suffix
			cleaned = cleaned[:len(cleaned)-1]
			continue
		case last == ']' && strings.Count(cleaned, "]") > strings.Count(cleaned, "["):
			suffix = "]" + suffix
			cleaned = cleaned[:len(cleaned)-1]
			continue
		case last == ')' && strings.Count(cleaned, ")") > strings.Count(cleaned, "("):
			suffix = ")" + suffix
			cleaned = cleaned[:len(cleaned)-1]
			continue
		}
		break
	}
	parsed, err := url.Parse(cleaned)
	if (err != nil || parsed == nil || parsed.Host == "") && strings.HasSuffix(cleaned, ")") {
		trimmed := strings.TrimSuffix(cleaned, ")")
		if retryParsed, retryErr := url.Parse(trimmed); retryErr == nil && retryParsed != nil && retryParsed.Host != "" {
			parsed = retryParsed
			err = nil
			suffix = ")" + suffix
		}
	}
	if err != nil || parsed == nil || parsed.Host == "" {
		return "<redacted-url>" + suffix
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.Fragment = ""
	parsed.RawFragment = ""
	parsed.ForceQuery = false
	return parsed.String() + suffix
}

// ProxyTransportConfig configures a per-hop proxy-aware RoundTripper that validates
// every hop URL, delegates unproxied hops to a hardened DirectTransport, and pins
// proxied TCP connections strictly to the configured proxy endpoint.
type ProxyTransportConfig struct {
	ProxyFunc             func(*http.Request) (*url.URL, error)
	DirectTransport       *http.Transport
	BaseTransportTemplate *http.Transport
	ValidateHopURL        func(*http.Request) error
	ProxyDialContext      func(ctx context.Context, network, addr string) (net.Conn, error)
}

type proxyAwareRoundTripper struct {
	proxyFunc             func(*http.Request) (*url.URL, error)
	directTransport       *http.Transport
	baseTransportTemplate *http.Transport
	validateHopURL        func(*http.Request) error
	proxyDialContext      func(ctx context.Context, network, addr string) (net.Conn, error)

	mu                sync.Mutex
	proxiedTransports map[string]*http.Transport
}

// NewProxyAwareRoundTripper returns an http.RoundTripper that enforces hop URL
// invariants before each request, routes unproxied requests through DirectTransport,
// and pins proxied requests strictly to the canonical proxy host:port.
func NewProxyAwareRoundTripper(cfg ProxyTransportConfig) http.RoundTripper {
	proxyFn := cfg.ProxyFunc
	if proxyFn == nil {
		proxyFn = ProxyFromEnvironment
	}
	return &proxyAwareRoundTripper{
		proxyFunc:             proxyFn,
		directTransport:       cfg.DirectTransport,
		baseTransportTemplate: cfg.BaseTransportTemplate,
		validateHopURL:        cfg.ValidateHopURL,
		proxyDialContext:      cfg.ProxyDialContext,
		proxiedTransports:     make(map[string]*http.Transport),
	}
}

func (rt *proxyAwareRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, errors.New("HTTP request URL is required")
	}
	if rt.validateHopURL != nil {
		if err := rt.validateHopURL(req); err != nil {
			return nil, err
		}
	}
	proxyURL, err := rt.proxyFunc(req)
	if err != nil {
		return nil, err
	}
	if proxyURL == nil {
		if rt.directTransport == nil {
			return nil, errors.New("direct HTTP transport is not configured")
		}
		return rt.directTransport.RoundTrip(req)
	}
	cleanProxyURL, expectedProxyAddr, err := normalizeValidatedProxyURL(proxyURL)
	if err != nil {
		return nil, err
	}
	proxiedTransport := rt.proxiedTransportFor(cleanProxyURL, expectedProxyAddr)
	return proxiedTransport.RoundTrip(req)
}

func (rt *proxyAwareRoundTripper) proxiedTransportFor(cleanProxyURL *url.URL, expectedProxyAddr string) *http.Transport {
	cacheKey := cleanProxyURL.String()
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if existing, ok := rt.proxiedTransports[cacheKey]; ok {
		return existing
	}

	var tr *http.Transport
	switch {
	case rt.baseTransportTemplate != nil:
		tr = rt.baseTransportTemplate.Clone()
	case rt.directTransport != nil:
		tr = rt.directTransport.Clone()
	default:
		tr = http.DefaultTransport.(*http.Transport).Clone()
	}

	proxyCopy := *cleanProxyURL
	tr.Proxy = http.ProxyURL(&proxyCopy)
	tr.DialTLSContext = nil
	tr.DialTLS = nil //nolint:staticcheck // clear legacy dial hook if template had one
	tr.Dial = nil    //nolint:staticcheck // clear legacy dial hook if template had one

	baseDial := rt.proxyDialContext
	if baseDial == nil {
		dialer := &net.Dialer{
			Timeout:   proxyDialTimeout,
			KeepAlive: proxyDialKeepAlive,
		}
		baseDial = dialer.DialContext
	}
	pinnedAddr := expectedProxyAddr
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if network != "tcp" && network != "tcp4" && network != "tcp6" {
			return nil, fmt.Errorf("refusing proxied dial on unsupported network %q", network)
		}
		if addr != pinnedAddr {
			return nil, fmt.Errorf("refusing proxied dial to unexpected address %q (expected %q)", addr, pinnedAddr)
		}
		return baseDial(ctx, network, addr)
	}

	rt.proxiedTransports[cacheKey] = tr
	return tr
}

// CloseIdleConnections closes idle keep-alive connections across both the direct
// transport and any cached proxied transports.
func (rt *proxyAwareRoundTripper) CloseIdleConnections() {
	if rt == nil {
		return
	}
	if rt.directTransport != nil {
		rt.directTransport.CloseIdleConnections()
	}
	rt.mu.Lock()
	transports := make([]*http.Transport, 0, len(rt.proxiedTransports))
	for _, tr := range rt.proxiedTransports {
		transports = append(transports, tr)
	}
	rt.mu.Unlock()
	for _, tr := range transports {
		tr.CloseIdleConnections()
	}
}
