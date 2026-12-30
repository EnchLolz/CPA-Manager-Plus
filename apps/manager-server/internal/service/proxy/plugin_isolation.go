package proxy

import (
	"errors"
	"net/http"
	"net/url"
	"path"
	"strings"
)

// Plugin resource pages under /v0/resource/plugins/<id>/* are served
// same-origin with the Control document (aligned with official CPAMC).
// Manager preserves non-sandbox response hardening:
//
//   - response headers confined to an allowlist, dropping Set-Cookie and
//     origin-wide directives (Clear-Site-Data, NEL, Report-To,
//     Reporting-Endpoints, Strict-Transport-Security, Alt-Svc, arbitrary
//     Access-Control-*);
//   - Referrer-Policy: no-referrer, X-Content-Type-Options: nosniff, and no
//     wildcard Access-Control-Allow-Origin;
//   - Location redirects confined to the answering plugin's own prefix;
//   - request-side Fetch Metadata admission allowing same-origin / same-site /
//     none / absent on GET & HEAD (and cross-site only on top-level GET/HEAD
//     document navigation) while rejecting cross-site subresource loads.

// pluginResourceAllowedResponseHeaders is the complete set of upstream response
// headers a plugin resource may contribute. Everything else is dropped before
// hardened response headers are written.
var pluginResourceAllowedResponseHeaders = map[string]bool{
	"Content-Type":        true,
	"Content-Length":      true,
	"Content-Encoding":    true,
	"Content-Language":    true,
	"Content-Disposition": true,
	"ETag":                true,
	"Last-Modified":       true,
	"Cache-Control":       true,
	"Expires":             true,
	"Vary":                true,
	"Accept-Ranges":       true,
	"Content-Range":       true,
	// Location is carried, but only after pluginResourceRedirectAllowed has
	// confirmed it stays inside the answering plugin's own prefix.
	"Location": true,
}

var errPluginResourceRedirectOutsidePrefix = errors.New("plugin resource redirect leaves its own plugin prefix")

// applyPluginResourceResponseHeaders replaces the upstream response headers
// with the allowlisted representation and writes non-sandbox hardening headers
// without emitting Content-Security-Policy sandbox or wildcard CORS.
func applyPluginResourceResponseHeaders(header http.Header) {
	allowed := make(http.Header, len(pluginResourceAllowedResponseHeaders)+3)
	for name := range pluginResourceAllowedResponseHeaders {
		if name == "Location" {
			continue
		}
		for _, value := range header.Values(name) {
			allowed.Add(name, value)
		}
	}
	if locations := header.Values("Location"); len(locations) == 1 && strings.TrimSpace(locations[0]) != "" {
		allowed.Set("Location", locations[0])
	}
	for name := range header {
		delete(header, name)
	}
	allowed.Set("X-Frame-Options", "SAMEORIGIN")
	allowed.Set("Referrer-Policy", "no-referrer")
	allowed.Set("X-Content-Type-Options", "nosniff")
	allowed.Del("Access-Control-Allow-Origin")
	allowed.Del("Access-Control-Allow-Credentials")
	for name, values := range allowed {
		header[name] = values
	}
}

// pluginResourceHeaderValueIsRepresentable reports whether a header value is
// safe to emit: ASCII without control characters.
func pluginResourceHeaderValueIsRepresentable(value string) bool {
	for index := range len(value) {
		character := value[index]
		if character < 0x20 || character == 0x7f || character > 0x7e {
			return false
		}
	}
	return true
}

// pluginResourceRequestPrefix derives the exact /v0/resource/plugins/<id>
// prefix that owns a request, or "" when the path has no plugin segment.
func pluginResourceRequestPrefix(requestPath string) string {
	cleaned := strings.TrimRight(requestPath, "/")
	if !strings.HasPrefix(cleaned, cpaPluginResourcePrefix+"/") {
		return ""
	}
	rest := strings.TrimPrefix(cleaned, cpaPluginResourcePrefix+"/")
	pluginID, _, _ := strings.Cut(rest, "/")
	if pluginID == "" {
		return ""
	}
	return cpaPluginResourcePrefix + "/" + pluginID
}

// pluginResourceRedirectAllowed reports whether a redirect target stays inside
// the plugin resource prefix that answered the request.
func pluginResourceRedirectAllowed(location, requestPath, pluginPrefix string) bool {
	value := strings.TrimSpace(location)
	if value == "" || pluginPrefix == "" {
		return false
	}
	if strings.ContainsRune(value, '\\') || !pluginResourceHeaderValueIsRepresentable(value) {
		return false
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "" || parsed.Host != "" || parsed.Opaque != "" {
		return false
	}
	if parsed.Path == "" {
		return false
	}
	target := parsed.Path
	if !strings.HasPrefix(target, "/") {
		base := requestPath
		if base == "" {
			base = pluginPrefix
		}
		target = path.Dir(base) + "/" + target
	}
	if path.Clean(target) != target {
		return false
	}
	return target == pluginPrefix || strings.HasPrefix(target, pluginPrefix+"/")
}

func singleNormalizedHeaderToken(header http.Header, name string) (string, bool) {
	values := header.Values(name)
	if len(values) == 0 {
		return "", true
	}
	if len(values) > 1 {
		return "", false
	}
	trimmed := strings.ToLower(strings.TrimSpace(values[0]))
	if strings.ContainsAny(trimmed, ", \t\r\n") {
		return "", false
	}
	return trimmed, true
}

// pluginResourceRequestAllowed evaluates request-side Fetch Metadata admission
// for canonical /v0/resource/plugins/<id>/* requests under same-origin CPAMC
// plugin hosting:
//
//   - GET and HEAD are admitted when Sec-Fetch-Site is same-origin, same-site,
//     none, or absent (non-HTTPS LAN HTTP / non-browser clients);
//   - Sec-Fetch-Site: cross-site is admitted ONLY for top-level GET/HEAD
//     document navigation (Sec-Fetch-Dest: document), rejecting cross-site
//     iframe/script/style/fetch/image loads and all cross-site writes;
//   - same-origin writes (POST/PUT/PATCH/DELETE) remain bounded by body caps
//     and caller-auth invariants without borrowing the saved CPA key.
func pluginResourceRequestAllowed(r *http.Request) bool {
	if r == nil || r.Header == nil || r.URL == nil || !IsCanonicalPluginResourceRequest(r) {
		return false
	}
	site, siteOK := singleNormalizedHeaderToken(r.Header, "Sec-Fetch-Site")
	if !siteOK {
		return false
	}
	dest, destOK := singleNormalizedHeaderToken(r.Header, "Sec-Fetch-Dest")
	if !destOK {
		return false
	}
	isReadMethod := r.Method == http.MethodGet || r.Method == http.MethodHead
	switch site {
	case "same-origin":
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			return true
		default:
			return false
		}
	case "same-site", "none", "":
		return isReadMethod
	case "cross-site":
		return isReadMethod && dest == "document"
	default:
		return false
	}
}

// IsCanonicalPluginResourcePath reports whether p addresses one plugin
// resource under /v0/resource/plugins/<id> in canonical form without trailing
// slashes, dot segments, duplicate separators, or empty/invalid plugin ID
// segments.
func IsCanonicalPluginResourcePath(p string) bool {
	if !isCanonicalDecodedProxyPath(p) || !IsCPAPluginResourcePath(p) {
		return false
	}
	if path.Clean(p) != p {
		return false
	}
	prefix := pluginResourceRequestPrefix(p)
	if prefix == "" {
		return false
	}
	pluginID := strings.TrimPrefix(prefix, cpaPluginResourcePrefix+"/")
	return isValidCPAV8PluginID(pluginID)
}

// IsCanonicalPluginResourceRequest reports whether a request addresses
// exactly one plugin resource under /v0/resource/plugins/<id>/* in canonical
// form. It is the predicate used by RejectCrossSiteAdmin and Fetch Metadata
// admission so non-canonical paths cannot skip cross-site checks.
func IsCanonicalPluginResourceRequest(r *http.Request) bool {
	return IsCanonicalProxyRequest(r) && IsCanonicalPluginResourcePath(r.URL.Path)
}
