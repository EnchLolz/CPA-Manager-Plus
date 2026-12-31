package ingress

import (
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// outerForwardingConsistentWithPlainHTTP reports whether incoming reverse-proxy
// forwarding headers are strictly consistent with an outer plain-HTTP request
// targeting rawHost. Any TLS indicator, host mismatch, or malformed forwarding
// header fails closed so Ingress can mark Manager-leg requests as non-plain-HTTP.
func outerForwardingConsistentWithPlainHTTP(header http.Header, rawHost string) bool {
	if header == nil {
		return true
	}
	for _, protoHeader := range []string{"X-Forwarded-Proto", "X-Forwarded-Scheme", "X-Url-Scheme"} {
		for _, raw := range header.Values(protoHeader) {
			for _, part := range strings.Split(raw, ",") {
				if !strings.EqualFold(strings.TrimSpace(part), "http") {
					return false
				}
			}
		}
	}
	for _, tlsFlagHeader := range []string{"Front-End-Https", "X-Forwarded-Ssl"} {
		for _, raw := range header.Values(tlsFlagHeader) {
			for _, part := range strings.Split(raw, ",") {
				token := strings.TrimSpace(part)
				if token == "" || strings.EqualFold(token, "on") || !strings.EqualFold(token, "off") {
					return false
				}
			}
		}
	}

	var (
		reqOriginResolved bool
		reqOrigin         string
		reqOriginOK       bool
	)
	resolveReqOrigin := func() (string, bool) {
		if !reqOriginResolved {
			reqOriginResolved = true
			trimmedHost := strings.TrimSpace(rawHost)
			if trimmedHost != "" {
				origin, scheme, ok := normalizeBareHTTPOrigin("http://" + trimmedHost)
				if ok && scheme == "http" {
					reqOrigin = origin
					reqOriginOK = true
				}
			}
		}
		return reqOrigin, reqOriginOK
	}

	for _, raw := range header.Values("X-Forwarded-Host") {
		expectedOrigin, ok := resolveReqOrigin()
		if !ok {
			return false
		}
		for _, part := range strings.Split(raw, ",") {
			fwdHost := strings.TrimSpace(part)
			if fwdHost == "" {
				return false
			}
			fwdOrigin, fwdScheme, ok := normalizeBareHTTPOrigin("http://" + fwdHost)
			if !ok || fwdScheme != "http" || fwdOrigin != expectedOrigin {
				return false
			}
		}
	}

	for _, raw := range header.Values("Forwarded") {
		if strings.TrimSpace(raw) == "" {
			return false
		}
		elements, ok := splitHTTPHeaderList(raw, ',')
		if !ok || len(elements) == 0 {
			return false
		}
		for _, rawElem := range elements {
			elem := strings.TrimSpace(rawElem)
			if elem == "" {
				return false
			}
			pairs, ok := splitHTTPHeaderList(elem, ';')
			if !ok || len(pairs) == 0 {
				return false
			}
			seenParams := make(map[string]bool, len(pairs))
			for _, rawPair := range pairs {
				pair := strings.TrimSpace(rawPair)
				if pair == "" {
					return false
				}
				eq := strings.IndexByte(pair, '=')
				if eq <= 0 {
					return false
				}
				paramName := strings.ToLower(strings.TrimSpace(pair[:eq]))
				rawVal := strings.TrimSpace(pair[eq+1:])
				if !isHTTPToken(paramName) || rawVal == "" || seenParams[paramName] {
					return false
				}
				seenParams[paramName] = true
				val, ok := parseForwardedParamValue(rawVal)
				if !ok {
					return false
				}
				switch paramName {
				case "proto":
					if !strings.EqualFold(val, "http") {
						return false
					}
				case "host":
					expectedOrigin, ok := resolveReqOrigin()
					if !ok {
						return false
					}
					fwdOrigin, fwdScheme, ok := normalizeBareHTTPOrigin("http://" + val)
					if !ok || fwdScheme != "http" || fwdOrigin != expectedOrigin {
						return false
					}
				}
			}
		}
	}

	return true
}

func parseForwardedParamValue(raw string) (string, bool) {
	if raw == "" {
		return "", false
	}
	if strings.HasPrefix(raw, "\"") {
		if len(raw) < 2 || !strings.HasSuffix(raw, "\"") {
			return "", false
		}
		var out strings.Builder
		out.Grow(len(raw) - 2)
		escaped := false
		for index := 1; index < len(raw)-1; index++ {
			ch := raw[index]
			if (ch < 0x20 && ch != '\t') || ch >= 0x7f {
				return "", false
			}
			if escaped {
				out.WriteByte(ch)
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				return "", false
			}
			out.WriteByte(ch)
		}
		if escaped {
			return "", false
		}
		return out.String(), true
	}
	if !isHTTPToken(raw) {
		return "", false
	}
	return raw, true
}

func splitHTTPHeaderList(input string, sep byte) ([]string, bool) {
	var items []string
	start := 0
	inQuotes := false
	escaped := false
	for index := range len(input) {
		ch := input[index]
		if (ch < 0x20 && ch != '\t') || ch >= 0x7f {
			return nil, false
		}
		if inQuotes {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inQuotes = false
			}
			continue
		}
		if ch == '"' {
			inQuotes = true
			continue
		}
		if ch == sep {
			items = append(items, input[start:index])
			start = index + 1
		}
	}
	if inQuotes {
		return nil, false
	}
	items = append(items, input[start:])
	return items, true
}

func isHTTPToken(value string) bool {
	if value == "" {
		return false
	}
	for index := range len(value) {
		ch := value[index]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') {
			continue
		}
		switch ch {
		case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
			continue
		default:
			return false
		}
	}
	return true
}

func normalizeBareHTTPOrigin(raw string) (origin string, scheme string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", false
	}
	for index := range len(trimmed) {
		ch := trimmed[index]
		if ch <= 0x20 || ch >= 0x7f {
			return "", "", false
		}
	}
	if strings.ContainsAny(trimmed, "%@?#\\") {
		return "", "", false
	}
	schemeSep := strings.Index(trimmed, "://")
	if schemeSep <= 0 {
		return "", "", false
	}
	scheme = strings.ToLower(trimmed[:schemeSep])
	if scheme != "http" && scheme != "https" {
		return "", "", false
	}
	hostport := trimmed[schemeSep+3:]
	if hostport == "" || strings.ContainsRune(hostport, '/') {
		return "", "", false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.User != nil || parsed.Opaque != "" || parsed.Host == "" ||
		parsed.Path != "" || parsed.RawPath != "" || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return "", "", false
	}

	var formattedHost string
	var rawPort string
	if strings.HasPrefix(hostport, "[") {
		closeBracket := strings.IndexByte(hostport, ']')
		if closeBracket <= 1 {
			return "", "", false
		}
		rawIPv6 := hostport[1:closeBracket]
		if strings.ContainsAny(rawIPv6, "[]") {
			return "", "", false
		}
		rest := hostport[closeBracket+1:]
		if rest != "" {
			if !strings.HasPrefix(rest, ":") || len(rest) == 1 {
				return "", "", false
			}
			rawPort = rest[1:]
		}
		addr, addrErr := netip.ParseAddr(rawIPv6)
		if addrErr != nil || !addr.Is6() || addr.Zone() != "" {
			return "", "", false
		}
		formattedHost = "[" + addr.String() + "]"
	} else {
		if strings.ContainsAny(hostport, "[]") {
			return "", "", false
		}
		hostPart := hostport
		if colon := strings.IndexByte(hostport, ':'); colon >= 0 {
			if strings.IndexByte(hostport[colon+1:], ':') >= 0 {
				return "", "", false
			}
			hostPart = hostport[:colon]
			rawPort = hostport[colon+1:]
			if rawPort == "" {
				return "", "", false
			}
		}
		if hostPart == "" {
			return "", "", false
		}
		lowerHost := strings.ToLower(hostPart)
		if addr, addrErr := netip.ParseAddr(lowerHost); addrErr == nil {
			if !addr.Is4() {
				return "", "", false
			}
			formattedHost = addr.String()
		} else {
			if !isValidOriginRegName(lowerHost) {
				return "", "", false
			}
			formattedHost = lowerHost
		}
	}

	if rawPort != "" {
		portNum, portOK := parseValidOriginPort(rawPort)
		if !portOK {
			return "", "", false
		}
		if (scheme == "http" && portNum == 80) || (scheme == "https" && portNum == 443) {
			rawPort = ""
		} else {
			rawPort = strconv.Itoa(portNum)
		}
	}

	if rawPort != "" {
		return scheme + "://" + formattedHost + ":" + rawPort, scheme, true
	}
	return scheme + "://" + formattedHost, scheme, true
}

func isValidOriginRegName(host string) bool {
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	withoutTrailingDot := strings.TrimSuffix(host, ".")
	if withoutTrailingDot == "" || strings.HasSuffix(withoutTrailingDot, ".") {
		return false
	}
	labels := strings.Split(withoutTrailingDot, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for index := range len(label) {
			ch := label[index]
			if !((ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-') {
				return false
			}
		}
	}
	lastLabel := labels[len(labels)-1]
	if isAllDigits(lastLabel) || isHexNumberLabel(lastLabel) {
		return false
	}
	return true
}

func isAllDigits(value string) bool {
	if value == "" {
		return false
	}
	for index := range len(value) {
		if value[index] < '0' || value[index] > '9' {
			return false
		}
	}
	return true
}

func isHexNumberLabel(value string) bool {
	if !strings.HasPrefix(value, "0x") {
		return false
	}
	rest := value[2:]
	for index := range len(rest) {
		ch := rest[index]
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f')) {
			return false
		}
	}
	return true
}

func parseValidOriginPort(port string) (int, bool) {
	if len(port) == 0 || len(port) > 5 || port[0] == '0' {
		return 0, false
	}
	for index := range len(port) {
		if port[index] < '0' || port[index] > '9' {
			return 0, false
		}
	}
	portNum, err := strconv.Atoi(port)
	if err != nil || portNum < 1 || portNum > 65535 {
		return 0, false
	}
	return portNum, true
}
