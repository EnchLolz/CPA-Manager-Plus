package proxy

import (
	"bytes"
	_ "embed"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
)

//go:embed assets/plugin_route_shim.js
var pluginRouteShimJS string

const (
	pluginResourceShimMarkerAttr   = "data-cpamp-plugin-route-shim"
	pluginResourceShimMarkerValue  = "1"
	maxPluginResourceShimHTMLBytes = 4 * 1024 * 1024
)

var pluginRouteShimScriptTag = []byte(
	`<script ` + pluginResourceShimMarkerAttr + `="` + pluginResourceShimMarkerValue + `">` +
		pluginRouteShimJS +
		`</script>`,
)

type restoredReadCloser struct {
	io.Reader
	io.Closer
}

// pluginResourceSubresourceDestinations lists the Fetch Metadata destinations
// that never request an HTML document. Requests with one of these destinations
// keep their range/conditional/encoding headers and their HTML response bytes
// untouched even when the upstream answers `text/html`.
var pluginResourceSubresourceDestinations = map[string]struct{}{
	"empty":         {},
	"script":        {},
	"style":         {},
	"image":         {},
	"font":          {},
	"audio":         {},
	"video":         {},
	"track":         {},
	"worker":        {},
	"sharedworker":  {},
	"serviceworker": {},
	"manifest":      {},
}

func isPluginResourceSubresourceDest(dest string) bool {
	_, ok := pluginResourceSubresourceDestinations[dest]
	return ok
}

// shouldPreparePluginResourceShimRequest reports whether r is a GET plugin
// resource request that may return an HTML document eligible for early-boot
// route shim insertion. Range requests and explicit non-document subresource
// destinations keep their original headers so partial content, embedded
// documents, and fetched HTML fragments are never rewritten.
func shouldPreparePluginResourceShimRequest(r *http.Request) bool {
	if r == nil || r.Method != http.MethodGet {
		return false
	}
	if strings.TrimSpace(r.Header.Get("Range")) != "" {
		return false
	}
	dest := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Dest")))
	if dest != "" && isPluginResourceSubresourceDest(dest) {
		return false
	}
	return requestAcceptAllowsHTML(r.Header.Get("Accept"))
}

// requestAcceptAllowsHTML reports whether the Accept header admits an HTML
// document response. An absent or empty Accept header admits one; otherwise
// every media range is inspected with its optional q parameter. Per RFC 9110
// media-range specificity, the most specific matching range decides: exact
// text/html overrides text/* and */*, and text/* overrides */*. Only when no
// more specific range is present does a wildcard admit HTML.
func requestAcceptAllowsHTML(accept string) bool {
	hasHTML, hasTextWild, hasAnyWild := false, false, false
	htmlQ, textWildQ, anyWildQ := 0.0, 0.0, 0.0
	sawEntry := false
	for _, part := range strings.Split(accept, ",") {
		mediaRange := strings.TrimSpace(part)
		if mediaRange == "" {
			continue
		}
		sawEntry = true
		mediaType := mediaRange
		q := 1.0
		if semi := strings.IndexByte(mediaRange, ';'); semi >= 0 {
			mediaType = mediaRange[:semi]
			for _, param := range strings.Split(mediaRange[semi+1:], ";") {
				key, value, hasValue := strings.Cut(param, "=")
				if !hasValue || !strings.EqualFold(strings.TrimSpace(key), "q") {
					continue
				}
				q = acceptQuality(value)
			}
		}
		switch strings.ToLower(strings.TrimSpace(mediaType)) {
		case "text/html":
			if !hasHTML || q > htmlQ {
				hasHTML = true
				htmlQ = q
			}
		case "text/*":
			if !hasTextWild || q > textWildQ {
				hasTextWild = true
				textWildQ = q
			}
		case "*/*":
			if !hasAnyWild || q > anyWildQ {
				hasAnyWild = true
				anyWildQ = q
			}
		}
	}
	if !sawEntry {
		return true
	}
	switch {
	case hasHTML:
		return htmlQ > 0
	case hasTextWild:
		return textWildQ > 0
	case hasAnyWild:
		return anyWildQ > 0
	default:
		return false
	}
}

// acceptQuality parses an Accept q parameter. An absent or malformed q is
// treated as its default value of 1 so a malformed parameter never excludes
// the media range.
func acceptQuality(raw string) float64 {
	trimmed := strings.Trim(strings.TrimSpace(raw), `"`)
	if trimmed == "" {
		return 1
	}
	q, err := strconv.ParseFloat(trimmed, 64)
	if err != nil {
		return 1
	}
	return q
}

// appendVaryValues appends missing Vary field values case-insensitively while
// preserving existing tokens. When Vary already contains `*`, the wildcard is
// left untouched.
func appendVaryValues(header http.Header, values ...string) {
	if header == nil || len(values) == 0 {
		return
	}
	seen := make(map[string]struct{})
	existingKey := ""
	for k, vals := range header {
		if !strings.EqualFold(k, "Vary") {
			continue
		}
		if existingKey == "" {
			existingKey = k
		}
		for _, raw := range vals {
			for _, part := range strings.Split(raw, ",") {
				token := strings.TrimSpace(part)
				if token == "" {
					continue
				}
				if token == "*" {
					return
				}
				seen[strings.ToLower(token)] = struct{}{}
			}
		}
	}
	var missing []string
	for _, raw := range values {
		token := strings.TrimSpace(raw)
		if token == "" {
			continue
		}
		if token == "*" {
			for k := range header {
				if strings.EqualFold(k, "Vary") {
					delete(header, k)
				}
			}
			header.Set("Vary", "*")
			return
		}
		lower := strings.ToLower(token)
		if _, exists := seen[lower]; exists {
			continue
		}
		seen[lower] = struct{}{}
		missing = append(missing, token)
	}
	if len(missing) == 0 {
		return
	}
	joined := strings.Join(missing, ", ")
	if existingKey == "" {
		header.Add("Vary", joined)
		return
	}
	vals := header[existingKey]
	if len(vals) == 0 {
		header[existingKey] = []string{joined}
		return
	}
	if last := strings.TrimSpace(vals[len(vals)-1]); last != "" {
		vals[len(vals)-1] = last + ", " + joined
	} else {
		vals[len(vals)-1] = joined
	}
	header[existingKey] = vals
}

// preparePluginResourceShimRequest returns a cloned request with identity
// encoding and without conditional/range validators when the request is an HTML
// shim candidate. Non-HTML static asset requests are returned unchanged.
func preparePluginResourceShimRequest(r *http.Request) *http.Request {
	if !shouldPreparePluginResourceShimRequest(r) {
		return r
	}
	cloned := r.Clone(r.Context())
	deleteProxyHeaderCaseInsensitive(cloned.Header, "Accept-Encoding")
	cloned.Header.Set("Accept-Encoding", "identity")
	deleteProxyHeaderCaseInsensitive(cloned.Header, "If-None-Match")
	deleteProxyHeaderCaseInsensitive(cloned.Header, "If-Modified-Since")
	deleteProxyHeaderCaseInsensitive(cloned.Header, "Range")
	deleteProxyHeaderCaseInsensitive(cloned.Header, "If-Range")
	return cloned
}

// passthroughPluginResourceShimBody restores the buffered bytes as the response
// body without rewriting headers, length, or caching metadata.
func passthroughPluginResourceShimBody(response *http.Response, buf []byte) {
	response.Body = io.NopCloser(bytes.NewReader(buf))
}

// injectPluginResourceRouteShim inserts the embedded early-boot route shim into
// eligible HTML responses while leaving non-HTML, compressed, non-UTF-8,
// incompatible-charset, attachment, subresource, partial, non-200, or oversized
// responses untouched.
func injectPluginResourceRouteShim(reqMethod string, response *http.Response) error {
	return injectPluginResourceRouteShimForRequest(reqMethod, nil, response)
}

// injectPluginResourceRouteShimForRequest is the request-aware form of
// injectPluginResourceRouteShim: when req carries a Fetch Metadata destination
// for a non-document subresource, or an Accept header that does not admit an
// HTML document, the HTML bytes are passed through losslessly.
func injectPluginResourceRouteShimForRequest(reqMethod string, req *http.Request, response *http.Response) error {
	if !isEligiblePluginResourceShimResponse(reqMethod, response) {
		return nil
	}
	if req != nil {
		dest := strings.ToLower(strings.TrimSpace(req.Header.Get("Sec-Fetch-Dest")))
		if isPluginResourceSubresourceDest(dest) ||
			!requestAcceptAllowsHTML(req.Header.Get("Accept")) ||
			strings.TrimSpace(req.Header.Get("Range")) != "" {
			// The response body stays unmodified for request-header reasons, so
			// downstream caches must key on those request selectors.
			appendVaryValues(response.Header, "Sec-Fetch-Dest", "Accept")
			return nil
		}
	}

	origBody := response.Body
	buf, err := io.ReadAll(io.LimitReader(origBody, maxPluginResourceShimHTMLBytes+1))
	if err != nil {
		return err
	}
	if len(buf) > maxPluginResourceShimHTMLBytes {
		response.Body = &restoredReadCloser{
			Reader: io.MultiReader(bytes.NewReader(buf), origBody),
			Closer: origBody,
		}
		return nil
	}
	if err := origBody.Close(); err != nil {
		return err
	}

	// A UTF-16/UTF-32 BOM cannot be read as UTF-8 HTML: never inject a UTF-8
	// script element into it, and pass the buffered bytes through losslessly.
	if hasPluginShimIncompatibleBOM(buf) {
		passthroughPluginResourceShimBody(response, buf)
		return nil
	}

	scan := scanPluginShimInsertion(buf)
	if scan.alreadyInjected {
		passthroughPluginResourceShimBody(response, buf)
		return nil
	}
	if scan.metaCharset != "" && !isShimCompatibleCharset(scan.metaCharset) {
		passthroughPluginResourceShimBody(response, buf)
		return nil
	}

	offset := scan.offset
	injected := make([]byte, 0, len(buf)+len(pluginRouteShimScriptTag))
	injected = append(injected, buf[:offset]...)
	injected = append(injected, pluginRouteShimScriptTag...)
	injected = append(injected, buf[offset:]...)

	response.Body = io.NopCloser(bytes.NewReader(injected))
	response.ContentLength = int64(len(injected))
	response.TransferEncoding = nil

	deleteProxyHeaderCaseInsensitive(response.Header, "Transfer-Encoding")
	deleteProxyHeaderCaseInsensitive(response.Header, "ETag")
	deleteProxyHeaderCaseInsensitive(response.Header, "Last-Modified")
	deleteProxyHeaderCaseInsensitive(response.Header, "Expires")
	deleteProxyHeaderCaseInsensitive(response.Header, "Accept-Ranges")
	deleteProxyHeaderCaseInsensitive(response.Header, "Content-Range")
	deleteProxyHeaderCaseInsensitive(response.Header, "Content-Length")
	deleteProxyHeaderCaseInsensitive(response.Header, "Cache-Control")

	response.Header.Set("Content-Length", strconv.Itoa(len(injected)))
	response.Header.Set("Cache-Control", "no-store")
	return nil
}

// hasPluginShimIncompatibleBOM reports whether buf starts with a UTF-16 or
// UTF-32 byte-order mark, which cannot be read as UTF-8 HTML and must never
// receive an injected UTF-8 script element.
func hasPluginShimIncompatibleBOM(buf []byte) bool {
	if len(buf) >= 2 && buf[0] == 0xFF && buf[1] == 0xFE {
		return true // UTF-16 LE, and UTF-32 LE (`FF FE 00 00`)
	}
	if len(buf) >= 2 && buf[0] == 0xFE && buf[1] == 0xFF {
		return true // UTF-16 BE
	}
	if len(buf) >= 4 && buf[0] == 0x00 && buf[1] == 0x00 && buf[2] == 0xFE && buf[3] == 0xFF {
		return true // UTF-32 BE
	}
	return false
}

func isEligiblePluginResourceShimResponse(reqMethod string, response *http.Response) bool {
	if reqMethod != http.MethodGet || response == nil || response.Body == nil {
		return false
	}
	if response.StatusCode != http.StatusOK {
		return false
	}
	if response.ContentLength >= 0 && response.ContentLength > maxPluginResourceShimHTMLBytes {
		return false
	}
	mediaType, params, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || !strings.EqualFold(mediaType, "text/html") {
		return false
	}
	if !isShimCompatibleCharset(params["charset"]) {
		return false
	}
	if hasAttachmentContentDisposition(response.Header) {
		return false
	}
	if !isIdentityOrEmptyContentEncoding(response.Header) {
		return false
	}
	if hasNonEmptyHeaderValue(response.Header, "Content-Range") {
		return false
	}
	return true
}

func isShimCompatibleCharset(charset string) bool {
	normalized := strings.ToLower(strings.TrimSpace(charset))
	switch normalized {
	case "", "utf-8", "utf8", "us-ascii", "ascii", "iso-8859-1", "latin1":
		return true
	default:
		return false
	}
}

func hasAttachmentContentDisposition(header http.Header) bool {
	if header == nil {
		return false
	}
	for k, vals := range header {
		if !strings.EqualFold(k, "Content-Disposition") {
			continue
		}
		for _, raw := range vals {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" {
				continue
			}
			dispType, _, err := mime.ParseMediaType(trimmed)
			if err != nil {
				return true
			}
			if strings.EqualFold(dispType, "attachment") {
				return true
			}
		}
	}
	return false
}

func isIdentityOrEmptyContentEncoding(header http.Header) bool {
	if header == nil {
		return true
	}
	for k, vals := range header {
		if !strings.EqualFold(k, "Content-Encoding") {
			continue
		}
		for _, raw := range vals {
			trimmedRaw := strings.TrimSpace(raw)
			if trimmedRaw == "" {
				continue
			}
			for _, part := range strings.Split(trimmedRaw, ",") {
				token := strings.TrimSpace(part)
				if token == "" || !strings.EqualFold(token, "identity") {
					return false
				}
			}
		}
	}
	return true
}

// pluginShimInsertionScan is the result of scanning a raw HTML document for the
// route shim insertion point.
type pluginShimInsertionScan struct {
	// offset is the exact byte offset where the route shim script tag is
	// inserted, always strictly before the first executable <script>.
	offset int
	// alreadyInjected reports that a real marker script element is present
	// outside comments, rawtext elements, and inert template contents.
	alreadyInjected bool
	// metaCharset is the charset declared by the first <meta charset> or
	// <meta http-equiv="content-type"> element inside <head> or the implicit
	// head of a <head>-less document, if any.
	metaCharset string
}

// findPluginShimInsertionOffset scans raw HTML bytes without mutating any
// existing bytes and returns the exact byte offset where the route shim script
// tag should be inserted, plus whether a real <script data-cpamp-plugin-route-shim="1">
// element is already present.
func findPluginShimInsertionOffset(raw []byte) (offset int, alreadyInjected bool) {
	scan := scanPluginShimInsertion(raw)
	return scan.offset, scan.alreadyInjected
}

// scanPluginShimInsertion scans raw HTML bytes without mutating any existing
// bytes. It tracks the first <head> start tag, or the implicit head of a
// <head>-less HTML5 document, and advances the insertion point past
// document-level declarations the loader must observe before any script runs
// (<meta charset>, <meta http-equiv="content-type">, and <base>). The insertion
// point always stays strictly before the first executable script element and
// before the first <meta http-equiv="Content-Security-Policy"> element;
// non-executable script data blocks, <template> contents, and marker scripts
// inside them never count as an executable script or suppress insertion.
func scanPluginShimInsertion(raw []byte) pluginShimInsertionScan {
	start := 0
	if len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF {
		start = 3
	}

	firstHeadEnd := -1
	firstHTMLEnd := -1
	firstDoctypeEnd := -1
	firstScriptStart := -1
	headInsertOffset := -1
	implicitHeadInsertOffset := -1
	metaCSPStart := -1
	inHead := false
	inImplicitHead := true
	metaCharset := ""

	i := start
	for i < len(raw) {
		rel := bytes.IndexByte(raw[i:], '<')
		if rel < 0 {
			break
		}
		tagStart := i + rel
		if tagStart+1 >= len(raw) {
			break
		}
		next := raw[tagStart+1]

		if next == '!' {
			if bytes.HasPrefix(raw[tagStart:], []byte("<!--")) {
				i = skipHTMLComment(raw, tagStart)
				continue
			}
			if bytes.HasPrefix(raw[tagStart:], []byte("<![CDATA[")) {
				if endRel := bytes.Index(raw[tagStart+9:], []byte("]]>")); endRel >= 0 {
					i = tagStart + 9 + endRel + 3
					continue
				}
				break
			}
			if isDoctypeStart(raw, tagStart) {
				closeRel := bytes.IndexByte(raw[tagStart+9:], '>')
				if closeRel < 0 {
					break
				}
				closeEnd := tagStart + 9 + closeRel + 1
				if firstDoctypeEnd < 0 {
					firstDoctypeEnd = closeEnd
				}
				i = closeEnd
				continue
			}
			closeRel := bytes.IndexByte(raw[tagStart+2:], '>')
			if closeRel < 0 {
				break
			}
			i = tagStart + 2 + closeRel + 1
			continue
		}

		if next == '?' {
			closeRel := bytes.IndexByte(raw[tagStart+2:], '>')
			if closeRel < 0 {
				break
			}
			i = tagStart + 2 + closeRel + 1
			continue
		}

		if next == '/' {
			closeRel := bytes.IndexByte(raw[tagStart+2:], '>')
			if closeRel < 0 {
				break
			}
			closeEnd := tagStart + 2 + closeRel + 1
			closeName := htmlEndTagName(raw, tagStart, closeEnd)
			if inHead && (equalFoldASCII(closeName, "head") || equalFoldASCII(closeName, "body")) {
				inHead = false
			}
			if equalFoldASCII(closeName, "head") {
				inImplicitHead = false
			}
			i = closeEnd
			continue
		}

		if !isASCIIAlpha(next) {
			i = tagStart + 1
			continue
		}

		tag, closed := scanHTMLStartTag(raw, tagStart)
		if !closed {
			break
		}
		tagEnd := tag.end

		if !isHeadAllowedStartTag(tag.name) {
			inImplicitHead = false
		}

		if equalFoldASCII(tag.name, "script") {
			if tag.hasShimMarker {
				return pluginShimInsertionScan{alreadyInjected: true, metaCharset: metaCharset}
			}
			if isExecutableScriptTag(tag.attrs) && firstScriptStart < 0 {
				firstScriptStart = tagStart
			}
			i = skipRawTextElement(raw, tagEnd, tag.name)
			continue
		}

		if equalFoldASCII(tag.name, "plaintext") {
			// <plaintext> has no end tag: the rest of the document is raw text.
			break
		}

		if equalFoldASCII(tag.name, "template") {
			// <template> contents are inert: neither marker scripts nor the
			// first script inside a template run or block the shim.
			i = skipTemplateElement(raw, tagEnd)
			continue
		}

		if equalFoldASCII(tag.name, "head") {
			if firstHeadEnd < 0 {
				firstHeadEnd = tagEnd
				inHead = true
			}
			inImplicitHead = false
			i = tagEnd
			continue
		}

		if equalFoldASCII(tag.name, "html") {
			if firstHTMLEnd < 0 {
				firstHTMLEnd = tagEnd
			}
			i = tagEnd
			continue
		}

		if equalFoldASCII(tag.name, "body") || equalFoldASCII(tag.name, "frameset") {
			inHead = false
			inImplicitHead = false
			i = tagEnd
			continue
		}

		if (inHead || inImplicitHead) && equalFoldASCII(tag.name, "meta") {
			if metaCSPStart < 0 && strings.EqualFold(pluginMetaHTTPEquiv(tag.attrs), "content-security-policy") {
				metaCSPStart = tagStart
			}
			if metaCharset == "" {
				if charset := pluginMetaCharset(tag.attrs); charset != "" {
					metaCharset = charset
					if metaCSPStart < 0 {
						if inHead {
							headInsertOffset = tagEnd
						}
						if inImplicitHead {
							implicitHeadInsertOffset = tagEnd
						}
					}
				}
			}
			i = tagEnd
			continue
		}

		if (inHead || inImplicitHead) && equalFoldASCII(tag.name, "base") {
			if metaCSPStart < 0 {
				if inHead {
					headInsertOffset = tagEnd
				}
				if inImplicitHead {
					implicitHeadInsertOffset = tagEnd
				}
			}
			i = tagEnd
			continue
		}

		if isRawTextElement(tag.name) {
			i = skipRawTextElement(raw, tagEnd, tag.name)
			continue
		}

		i = tagEnd
	}

	scan := pluginShimInsertionScan{metaCharset: metaCharset}
	candidate := start
	if firstHeadEnd >= 0 {
		candidate = firstHeadEnd
		if headInsertOffset > candidate {
			candidate = headInsertOffset
		}
	} else {
		if firstHTMLEnd >= 0 {
			candidate = firstHTMLEnd
		} else if firstDoctypeEnd >= 0 {
			candidate = firstDoctypeEnd
		}
		if implicitHeadInsertOffset > candidate {
			candidate = implicitHeadInsertOffset
		}
	}
	if firstScriptStart >= 0 && firstScriptStart < candidate {
		candidate = firstScriptStart
	}
	if metaCSPStart >= 0 && candidate > metaCSPStart {
		candidate = metaCSPStart
	}
	scan.offset = candidate
	return scan
}

// isHeadAllowedStartTag reports whether the start tag is permitted in the
// implicit head of a <head>-less HTML5 document.
func isHeadAllowedStartTag(tagName []byte) bool {
	switch {
	case equalFoldASCII(tagName, "html"),
		equalFoldASCII(tagName, "head"),
		equalFoldASCII(tagName, "meta"),
		equalFoldASCII(tagName, "base"),
		equalFoldASCII(tagName, "link"),
		equalFoldASCII(tagName, "title"),
		equalFoldASCII(tagName, "style"),
		equalFoldASCII(tagName, "script"),
		equalFoldASCII(tagName, "noscript"),
		equalFoldASCII(tagName, "template"):
		return true
	default:
		return false
	}
}

// htmlEndTagName returns the tag name bytes of the `</...>` end tag beginning
// at tagStart and closing at closeEnd.
func htmlEndTagName(raw []byte, tagStart, closeEnd int) []byte {
	nameStart := tagStart + 2
	nameEnd := nameStart
	for nameEnd < closeEnd-1 && !isHTMLSpace(raw[nameEnd]) && raw[nameEnd] != '>' && raw[nameEnd] != '/' {
		nameEnd++
	}
	return raw[nameStart:nameEnd]
}

// skipHTMLComment returns the offset just past the HTML comment beginning at
// tagStart. Per WHATWG HTML5 the comment closes at the earliest `-->` or the
// abrupt `--!>` closer, and `<!-->` / `<!--->` close immediately.
func skipHTMLComment(raw []byte, tagStart int) int {
	contentStart := tagStart + 4
	// Per HTML5 abrupt comment parsing, <!--> and <!---> close abruptly.
	if contentStart < len(raw) && raw[contentStart] == '>' {
		return contentStart + 1
	}
	if contentStart+1 < len(raw) && raw[contentStart] == '-' && raw[contentStart+1] == '>' {
		return contentStart + 2
	}
	normalRel := bytes.Index(raw[contentStart:], []byte("-->"))
	abruptRel := bytes.Index(raw[contentStart:], []byte("--!>"))
	switch {
	case normalRel < 0 && abruptRel < 0:
		return len(raw)
	case abruptRel < 0 || (normalRel >= 0 && normalRel < abruptRel):
		return contentStart + normalRel + 3
	default:
		return contentStart + abruptRel + 4
	}
}

func isDoctypeStart(raw []byte, tagStart int) bool {
	if len(raw)-tagStart < 9 {
		return false
	}
	if !equalFoldASCII(raw[tagStart+2:tagStart+9], "doctype") {
		return false
	}
	if tagStart+9 == len(raw) {
		return true
	}
	b := raw[tagStart+9]
	return isHTMLSpace(b) || b == '>' || b == '/'
}

// htmlStartTag is the parsed shape of one `<tag ...>` start tag.
type htmlStartTag struct {
	name          []byte
	attrs         []htmlAttribute
	end           int
	hasShimMarker bool
}

type htmlAttribute struct {
	name  []byte
	value []byte
}

// scanHTMLStartTag parses one start tag beginning at tagStart without
// mutating the input. Attribute values respect single and double quotes so a
// quoted `>` never terminates the tag early.
func scanHTMLStartTag(raw []byte, tagStart int) (htmlStartTag, bool) {
	tag := htmlStartTag{}
	i := tagStart + 1
	for i < len(raw) && !isHTMLSpace(raw[i]) && raw[i] != '/' && raw[i] != '>' {
		i++
	}
	tag.name = raw[tagStart+1 : i]

	for i < len(raw) {
		for i < len(raw) && isHTMLSpace(raw[i]) {
			i++
		}
		if i >= len(raw) {
			tag.end = len(raw)
			return tag, false
		}
		if raw[i] == '>' {
			tag.end = i + 1
			return tag, true
		}
		if raw[i] == '/' {
			i++
			continue
		}

		attrStart := i
		for i < len(raw) && !isHTMLSpace(raw[i]) && raw[i] != '=' && raw[i] != '/' && raw[i] != '>' {
			i++
		}
		attrName := raw[attrStart:i]
		if len(attrName) == 0 {
			i++
			continue
		}

		for i < len(raw) && isHTMLSpace(raw[i]) {
			i++
		}
		if i >= len(raw) || raw[i] != '=' {
			tag.attrs = append(tag.attrs, htmlAttribute{name: attrName})
			continue
		}
		i++ // consume '='
		for i < len(raw) && isHTMLSpace(raw[i]) {
			i++
		}
		if i >= len(raw) {
			tag.end = len(raw)
			return tag, false
		}

		var attrVal []byte
		if raw[i] == '"' || raw[i] == '\'' {
			quote := raw[i]
			i++
			valStart := i
			closeRel := bytes.IndexByte(raw[i:], quote)
			if closeRel < 0 {
				tag.end = len(raw)
				return tag, false
			}
			attrVal = raw[valStart : i+closeRel]
			i = i + closeRel + 1
		} else {
			valStart := i
			for i < len(raw) && !isHTMLSpace(raw[i]) && raw[i] != '>' {
				i++
			}
			attrVal = raw[valStart:i]
		}

		tag.attrs = append(tag.attrs, htmlAttribute{name: attrName, value: attrVal})
		if equalFoldASCII(attrName, pluginResourceShimMarkerAttr) &&
			string(attrVal) == pluginResourceShimMarkerValue {
			tag.hasShimMarker = true
		}
	}

	tag.end = len(raw)
	return tag, false
}

// pluginMetaHTTPEquiv returns the first http-equiv attribute value of one
// <meta> element, trimmed of surrounding whitespace.
func pluginMetaHTTPEquiv(attrs []htmlAttribute) string {
	for _, attr := range attrs {
		if equalFoldASCII(attr.name, "http-equiv") {
			return strings.TrimSpace(string(attr.value))
		}
	}
	return ""
}

// pluginMetaCharset extracts the charset declared by one <meta> element from
// either its `charset` attribute or its `http-equiv="content-type"` plus
// `content` pair. It returns "" when the meta element declares no charset.
func pluginMetaCharset(attrs []htmlAttribute) string {
	var charset, content string
	hasCharset := false
	for _, attr := range attrs {
		switch {
		case equalFoldASCII(attr.name, "charset"):
			if !hasCharset {
				charset = strings.TrimSpace(string(attr.value))
				hasCharset = true
			}
		case equalFoldASCII(attr.name, "content"):
			if content == "" {
				content = strings.TrimSpace(string(attr.value))
			}
		}
	}
	if charset != "" {
		return charset
	}
	httpEquiv := pluginMetaHTTPEquiv(attrs)
	if httpEquiv == "" || !strings.EqualFold(httpEquiv, "content-type") || content == "" {
		return ""
	}
	_, params, err := mime.ParseMediaType(content)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(params["charset"])
}

// isExecutableScriptTag reports whether a <script> start tag's type attribute
// names executable JavaScript. A missing or empty type, "module", or a
// standard JavaScript MIME type (ignoring parameters) is executable; data
// blocks such as application/json or text/template are not.
func isExecutableScriptTag(attrs []htmlAttribute) bool {
	scriptType := ""
	for _, attr := range attrs {
		if equalFoldASCII(attr.name, "type") {
			scriptType = strings.TrimSpace(string(attr.value))
			break
		}
	}
	if semi := strings.IndexByte(scriptType, ';'); semi >= 0 {
		scriptType = strings.TrimSpace(scriptType[:semi])
	}
	switch strings.ToLower(scriptType) {
	case "", "module",
		"text/javascript", "application/javascript", "application/ecmascript",
		"text/ecmascript", "application/x-javascript", "text/x-javascript",
		"text/jscript", "text/livescript",
		"text/javascript1.0", "text/javascript1.1", "text/javascript1.2",
		"text/javascript1.3", "text/javascript1.4", "text/javascript1.5":
		return true
	default:
		return false
	}
}

func skipRawTextElement(raw []byte, contentStart int, tagName []byte) int {
	pos := contentStart
	for pos < len(raw) {
		rel := bytes.Index(raw[pos:], []byte("</"))
		if rel < 0 {
			return len(raw)
		}
		closeStart := pos + rel
		nameStart := closeStart + 2
		nameEnd := nameStart + len(tagName)
		if nameEnd <= len(raw) && equalFoldASCIIBytes(raw[nameStart:nameEnd], tagName) {
			if nameEnd == len(raw) {
				return len(raw)
			}
			delim := raw[nameEnd]
			if isHTMLSpace(delim) || delim == '/' || delim == '>' {
				gtRel := bytes.IndexByte(raw[nameEnd:], '>')
				if gtRel < 0 {
					return len(raw)
				}
				return nameEnd + gtRel + 1
			}
		}
		pos = closeStart + 2
	}
	return len(raw)
}

// skipTemplateElement returns the offset just past the `</template>` that
// closes the template element whose start tag ended at contentStart. Nested
// <template> elements increase the depth; comments and quoted attribute values
// inside nested start tags are skipped so a literal `</template>` in them does
// not close the element.
func skipTemplateElement(raw []byte, contentStart int) int {
	pos := contentStart
	depth := 1
	for pos < len(raw) && depth > 0 {
		rel := bytes.IndexByte(raw[pos:], '<')
		if rel < 0 {
			break
		}
		tagStart := pos + rel
		if tagStart+1 >= len(raw) {
			break
		}
		if bytes.HasPrefix(raw[tagStart:], []byte("<!--")) {
			pos = skipHTMLComment(raw, tagStart)
			continue
		}
		next := raw[tagStart+1]
		if next == '!' || next == '?' {
			closeRel := bytes.IndexByte(raw[tagStart+2:], '>')
			if closeRel < 0 {
				return len(raw)
			}
			pos = tagStart + 2 + closeRel + 1
			continue
		}
		if next == '/' {
			closeRel := bytes.IndexByte(raw[tagStart+2:], '>')
			if closeRel < 0 {
				return len(raw)
			}
			closeEnd := tagStart + 2 + closeRel + 1
			if equalFoldASCII(htmlEndTagName(raw, tagStart, closeEnd), "template") {
				depth--
			}
			pos = closeEnd
			continue
		}
		if !isASCIIAlpha(next) {
			pos = tagStart + 1
			continue
		}
		tag, closed := scanHTMLStartTag(raw, tagStart)
		if !closed {
			return len(raw)
		}
		if equalFoldASCII(tag.name, "template") {
			depth++
		}
		pos = tag.end
	}
	return pos
}

// isRawTextElement reports whether the element's content is raw text in HTML5
// parsing, so markup inside it never opens an element or ends the tag early.
func isRawTextElement(tagName []byte) bool {
	return equalFoldASCII(tagName, "script") ||
		equalFoldASCII(tagName, "style") ||
		equalFoldASCII(tagName, "textarea") ||
		equalFoldASCII(tagName, "title") ||
		equalFoldASCII(tagName, "xmp") ||
		equalFoldASCII(tagName, "iframe") ||
		equalFoldASCII(tagName, "noscript") ||
		equalFoldASCII(tagName, "noembed") ||
		equalFoldASCII(tagName, "noframes")
}

func isHTMLSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\f' || b == '\r'
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func toLowerASCII(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func equalFoldASCII(a []byte, lowerB string) bool {
	if len(a) != len(lowerB) {
		return false
	}
	for i := range len(a) {
		if toLowerASCII(a[i]) != lowerB[i] {
			return false
		}
	}
	return true
}

func equalFoldASCIIBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range len(a) {
		if toLowerASCII(a[i]) != toLowerASCII(b[i]) {
			return false
		}
	}
	return true
}
