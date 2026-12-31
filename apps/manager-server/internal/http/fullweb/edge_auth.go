package fullweb

import (
	"regexp"
)

const EdgeAuthSameOriginCookiesMetaName = "cpamp-edge-auth-same-origin-cookies"

var (
	edgeAuthMetaTagLiteral = []byte(`<meta name="cpamp-edge-auth-same-origin-cookies" content="true">`)
	edgeAuthMetaTagPattern = regexp.MustCompile(`(?is)<meta\b[^>]*\bname\s*=\s*(?:"cpamp-edge-auth-same-origin-cookies"|'cpamp-edge-auth-same-origin-cookies'|cpamp-edge-auth-same-origin-cookies)[^>]*>`)
	headCloseTagPattern    = regexp.MustCompile(`(?i)</head\s*>`)
	headOpenTagPattern     = regexp.MustCompile(`(?i)<head(?:\s[^>]*)?>`)
	htmlOpenTagPattern     = regexp.MustCompile(`(?i)<html(?:\s[^>]*)?>`)
)

func applyEdgeAuthSameOriginCookiesMeta(document []byte, enabled bool) []byte {
	if !enabled {
		if !edgeAuthMetaTagPattern.Match(document) {
			return document
		}
		return edgeAuthMetaTagPattern.ReplaceAll(document, nil)
	}
	cleaned := edgeAuthMetaTagPattern.ReplaceAll(document, nil)
	if loc := headCloseTagPattern.FindIndex(cleaned); loc != nil {
		return insertBytesAt(cleaned, loc[0], edgeAuthMetaTagLiteral)
	}
	if loc := headOpenTagPattern.FindIndex(cleaned); loc != nil {
		return insertBytesAt(cleaned, loc[1], edgeAuthMetaTagLiteral)
	}
	if loc := htmlOpenTagPattern.FindIndex(cleaned); loc != nil {
		return insertBytesAt(cleaned, loc[1], edgeAuthMetaTagLiteral)
	}
	return insertBytesAt(cleaned, 0, edgeAuthMetaTagLiteral)
}

func insertBytesAt(src []byte, index int, inserted []byte) []byte {
	out := make([]byte, 0, len(src)+len(inserted))
	out = append(out, src[:index]...)
	out = append(out, inserted...)
	out = append(out, src[index:]...)
	return out
}
