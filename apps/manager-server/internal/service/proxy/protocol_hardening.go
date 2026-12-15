package proxy

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	callerAuthMaxFailures         = 3
	callerAuthFailureWindow       = 3*time.Hour + 15*time.Minute
	maxAuthFileFieldsRequestBytes = int64(10 * 1024 * 1024)
)

var (
	errUnexpectedUpstreamInformationalResponse = errors.New("unexpected upstream informational response")
	errUnsupportedAuthFileContentEncoding      = errors.New("unsupported auth file content encoding")
)

// noInformationalResponseWriter buffers response headers until a final (>= 200)
// status is committed, silently dropping 1xx informational responses without
// clearing outer headers or exposing Hijack/Unwrap for protocol switching.
type noInformationalResponseWriter struct {
	dst       http.ResponseWriter
	staged    http.Header
	committed bool
}

func newNoInformationalResponseWriter(dst http.ResponseWriter) *noInformationalResponseWriter {
	return &noInformationalResponseWriter{
		dst:    dst,
		staged: make(http.Header),
	}
}

func (w *noInformationalResponseWriter) Header() http.Header {
	if w.committed {
		return w.dst.Header()
	}
	return w.staged
}

func (w *noInformationalResponseWriter) WriteHeader(statusCode int) {
	if statusCode >= 100 && statusCode < 200 {
		clear(w.staged)
		return
	}
	if w.committed {
		return
	}
	w.committed = true
	dstHeader := w.dst.Header()
	for key, values := range w.staged {
		if strings.EqualFold(key, "Vary") {
			for _, value := range values {
				if !headerContainsValue(dstHeader.Values("Vary"), value) {
					dstHeader.Add("Vary", value)
				}
			}
			continue
		}
		if values == nil {
			dstHeader[key] = nil
			continue
		}
		dstHeader[key] = append([]string(nil), values...)
	}
	clear(w.staged)
	w.dst.WriteHeader(statusCode)
}

func (w *noInformationalResponseWriter) Write(p []byte) (int, error) {
	if !w.committed {
		w.WriteHeader(http.StatusOK)
	}
	return w.dst.Write(p)
}

func (w *noInformationalResponseWriter) Flush() {
	if !w.committed {
		w.WriteHeader(http.StatusOK)
	}
	_ = http.NewResponseController(w.dst).Flush()
}

func (w *noInformationalResponseWriter) SetReadDeadline(deadline time.Time) error {
	return http.NewResponseController(w.dst).SetReadDeadline(deadline)
}

func (w *noInformationalResponseWriter) SetWriteDeadline(deadline time.Time) error {
	return http.NewResponseController(w.dst).SetWriteDeadline(deadline)
}

func (w *noInformationalResponseWriter) EnableFullDuplex() error {
	return http.NewResponseController(w.dst).EnableFullDuplex()
}

func headerContainsValue(existing []string, candidate string) bool {
	trimmedCandidate := strings.TrimSpace(candidate)
	for _, value := range existing {
		if strings.EqualFold(strings.TrimSpace(value), trimmedCandidate) {
			return true
		}
	}
	return false
}

func hasHeaderCaseInsensitive(header http.Header, name string) bool {
	for key := range header {
		if strings.EqualFold(key, name) {
			return true
		}
	}
	return false
}

// sanitizeInboundProxyRequest clears inbound Te headers and Trailers on a
// shallow copy before httputil.ReverseProxy inspects the original request
// headers (avoiding stdlib Te: trailers re-propagation).
func sanitizeInboundProxyRequest(r *http.Request) *http.Request {
	if r == nil {
		return nil
	}
	if !hasHeaderCaseInsensitive(r.Header, "Te") && len(r.Trailer) == 0 {
		return r
	}
	cloned := *r
	cloned.Header = r.Header.Clone()
	deleteHeaderCaseInsensitive(cloned.Header, "Te")
	cloned.Trailer = nil
	return &cloned
}

func stripUpstreamCORSHeaders(header http.Header) {
	if header == nil {
		return
	}
	for _, name := range []string{
		"Access-Control-Allow-Origin",
		"Access-Control-Allow-Credentials",
		"Access-Control-Allow-Headers",
		"Access-Control-Allow-Methods",
		"Access-Control-Expose-Headers",
		"Access-Control-Max-Age",
	} {
		deleteHeaderCaseInsensitive(header, name)
	}
}

type trailerClearingBody struct {
	io.ReadCloser
	response *http.Response
}

func (b *trailerClearingBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && b.response != nil {
		b.response.Trailer = nil
	}
	return n, err
}

func (b *trailerClearingBody) Close() error {
	err := b.ReadCloser.Close()
	if b.response != nil {
		b.response.Trailer = nil
	}
	return err
}

func clearUpstreamResponseTrailers(response *http.Response) {
	if response == nil {
		return
	}
	deleteHeaderCaseInsensitive(response.Header, "Trailer")
	deleteHeaderCaseInsensitive(response.Header, "X-Robots-Tag")
	response.Trailer = nil
	if response.Body != nil {
		if _, alreadyWrapped := response.Body.(*trailerClearingBody); !alreadyWrapped {
			response.Body = &trailerClearingBody{
				ReadCloser: response.Body,
				response:   response,
			}
		}
	}
}

// callerAuthGuard serializes caller-authenticated plugin management requests
// whose credential differs from the saved CPA management key and enforces a
// local failure cap strictly below CPA's per-IP lockout threshold.
type callerAuthGuard struct {
	inFlightMu  sync.Mutex
	stateMu     sync.Mutex
	failures    int
	windowUntil time.Time
	now         func() time.Time
}

func (g *callerAuthGuard) currentTime() time.Time {
	if g != nil && g.now != nil {
		return g.now()
	}
	return time.Now()
}

func (g *callerAuthGuard) isBlocked(now time.Time) bool {
	if g == nil {
		return false
	}
	g.stateMu.Lock()
	defer g.stateMu.Unlock()
	if !g.windowUntil.IsZero() && !now.Before(g.windowUntil) {
		g.failures = 0
		g.windowUntil = time.Time{}
		return false
	}
	return g.failures >= callerAuthMaxFailures && now.Before(g.windowUntil)
}

func (g *callerAuthGuard) recordOutcome(statusCode int, now time.Time) {
	if g == nil {
		return
	}
	g.stateMu.Lock()
	defer g.stateMu.Unlock()
	if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
		if !g.windowUntil.IsZero() && !now.Before(g.windowUntil) {
			g.failures = 0
		}
		g.failures++
		g.windowUntil = now.Add(callerAuthFailureWindow)
		return
	}
	if statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices {
		g.failures = 0
		g.windowUntil = time.Time{}
	}
}

func (g *callerAuthGuard) reset() {
	if g == nil {
		return
	}
	g.stateMu.Lock()
	g.failures = 0
	g.windowUntil = time.Time{}
	g.stateMu.Unlock()
}

func headerTokenListedInConnection(header http.Header, name string) bool {
	for _, rawConnection := range headerValuesCaseInsensitive(header, "Connection") {
		for _, token := range strings.Split(rawConnection, ",") {
			if strings.EqualFold(strings.TrimSpace(token), name) {
				return true
			}
		}
	}
	return false
}

func firstHeaderValueCaseInsensitive(header http.Header, canonicalName string) string {
	if len(header) == 0 {
		return ""
	}
	if vals, ok := header[canonicalName]; ok && len(vals) > 0 {
		return vals[0]
	}
	for _, raw := range headerValuesCaseInsensitive(header, canonicalName) {
		if raw != "" {
			return raw
		}
	}
	return ""
}

func extractCallerManagementKey(header http.Header) string {
	if len(header) == 0 {
		return ""
	}
	if !headerTokenListedInConnection(header, "Authorization") {
		if raw := firstHeaderValueCaseInsensitive(header, "Authorization"); raw != "" {
			trimmed := strings.TrimSpace(raw)
			if trimmed != "" {
				parts := strings.SplitN(trimmed, " ", 2)
				if strings.EqualFold(parts[0], "bearer") {
					if len(parts) == 2 {
						return strings.TrimSpace(parts[1])
					}
					return ""
				}
				return trimmed
			}
		}
	}
	if !headerTokenListedInConnection(header, "X-Management-Key") {
		if raw := firstHeaderValueCaseInsensitive(header, "X-Management-Key"); raw != "" {
			return strings.TrimSpace(raw)
		}
	}
	return ""
}

func matchesSavedManagementKey(callerKey, savedKey string) bool {
	if callerKey == "" || savedKey == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(callerKey), []byte(savedKey)) == 1
}

func hasUnsupportedContentEncoding(header http.Header) bool {
	if len(header) == 0 {
		return false
	}
	for key, values := range header {
		if !strings.EqualFold(key, "Content-Encoding") {
			continue
		}
		if len(values) == 0 {
			return true
		}
		for _, raw := range values {
			if strings.TrimSpace(raw) == "" {
				return true
			}
			for _, token := range strings.Split(raw, ",") {
				trimmed := strings.TrimSpace(token)
				if trimmed == "" || !strings.EqualFold(trimmed, "identity") {
					return true
				}
			}
		}
	}
	return false
}

func parseAuthFileFieldsRequest(raw []byte) (selector string, touchesDisabled bool, err error) {
	if !utf8.Valid(raw) {
		return "", false, errors.New("invalid auth file fields request body")
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", false, errors.New("auth file fields mutation body is required")
	}
	if trimmed[0] != '{' {
		return "", false, errors.New("invalid auth file fields request body")
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	tok, err := decoder.Token()
	if err != nil {
		return "", false, errors.New("invalid auth file fields request body")
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return "", false, errors.New("invalid auth file fields request body")
	}

	sawName := false
	for decoder.More() {
		keyTok, err := decoder.Token()
		if err != nil {
			return "", false, errors.New("invalid auth file fields request body")
		}
		key, ok := keyTok.(string)
		if !ok {
			return "", false, errors.New("invalid auth file fields request body")
		}
		var rawValue json.RawMessage
		if err := decoder.Decode(&rawValue); err != nil {
			return "", false, errors.New("invalid auth file fields request body")
		}
		if strings.EqualFold(key, "name") {
			if key != "name" {
				return "", false, errors.New("auth file fields selector key must be exact name")
			}
			if sawName {
				return "", false, errors.New("duplicate auth file fields selector")
			}
			sawName = true
			valTrimmed := bytes.TrimSpace(rawValue)
			if len(valTrimmed) == 0 || valTrimmed[0] != '"' {
				return "", false, errors.New("auth file fields selector must be a string")
			}
			var nameValue string
			if err := json.Unmarshal(valTrimmed, &nameValue); err != nil {
				return "", false, errors.New("auth file fields selector must be a string")
			}
			selector = strings.TrimSpace(nameValue)
			continue
		}
		root := strings.TrimSpace(strings.Split(key, ".")[0])
		if strings.EqualFold(root, "disabled") {
			touchesDisabled = true
		}
	}

	endTok, err := decoder.Token()
	if err != nil {
		return "", false, errors.New("invalid auth file fields request body")
	}
	if delim, ok := endTok.(json.Delim); !ok || delim != '}' {
		return "", false, errors.New("invalid auth file fields request body")
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return "", false, errors.New("unexpected trailing JSON token")
	}
	if !sawName || selector == "" {
		return "", false, errors.New("auth file fields selector is required")
	}
	return selector, touchesDisabled, nil
}

type authFileDisabledEntry struct {
	authIndex string
	disabled  bool
}

type authFileDisabledFingerprint struct {
	isArray        bool
	objectDisabled bool
	entries        []authFileDisabledEntry
}

func parseCredentialDisabledValue(raw json.RawMessage) (bool, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return false, false
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return false, true
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return false, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return false, false
	}
	switch typed := value.(type) {
	case bool:
		return typed, true
	case string:
		s := strings.TrimSpace(typed)
		if s == "" {
			return false, false
		}
		parsed, err := strconv.ParseBool(s)
		if err != nil {
			return false, false
		}
		return parsed, true
	default:
		return false, false
	}
}

func parseAuthFileObjectDisabled(raw []byte) (authFileDisabledEntry, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return authFileDisabledEntry{}, false
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	tok, err := decoder.Token()
	if err != nil {
		return authFileDisabledEntry{}, false
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return authFileDisabledEntry{}, false
	}

	var entry authFileDisabledEntry
	sawDisabled := false
	sawAuthIndex := false
	for decoder.More() {
		keyTok, err := decoder.Token()
		if err != nil {
			return authFileDisabledEntry{}, false
		}
		key, ok := keyTok.(string)
		if !ok {
			return authFileDisabledEntry{}, false
		}
		var rawValue json.RawMessage
		if err := decoder.Decode(&rawValue); err != nil {
			return authFileDisabledEntry{}, false
		}
		if strings.EqualFold(key, "disabled") {
			if sawDisabled {
				return authFileDisabledEntry{}, false
			}
			sawDisabled = true
			disabled, valid := parseCredentialDisabledValue(rawValue)
			if !valid {
				return authFileDisabledEntry{}, false
			}
			entry.disabled = disabled
			continue
		}
		if strings.EqualFold(key, "auth_index") {
			if sawAuthIndex {
				return authFileDisabledEntry{}, false
			}
			sawAuthIndex = true
			entry.authIndex = normalizeJSONScalarString(rawValue)
		}
	}

	endTok, err := decoder.Token()
	if err != nil {
		return authFileDisabledEntry{}, false
	}
	if delim, ok := endTok.(json.Delim); !ok || delim != '}' {
		return authFileDisabledEntry{}, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return authFileDisabledEntry{}, false
	}
	return entry, true
}

func parseAuthFileDisabledFingerprint(raw []byte) (authFileDisabledFingerprint, bool) {
	if !utf8.Valid(raw) {
		return authFileDisabledFingerprint{}, false
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return authFileDisabledFingerprint{}, false
	}
	switch trimmed[0] {
	case '{':
		entry, ok := parseAuthFileObjectDisabled(trimmed)
		if !ok {
			return authFileDisabledFingerprint{}, false
		}
		return authFileDisabledFingerprint{
			isArray:        false,
			objectDisabled: entry.disabled,
		}, true
	case '[':
		var rawElems []json.RawMessage
		if err := decodeStrictSingleJSON(trimmed, &rawElems); err != nil {
			return authFileDisabledFingerprint{}, false
		}
		entries := make([]authFileDisabledEntry, 0, len(rawElems))
		for _, elem := range rawElems {
			entry, ok := parseAuthFileObjectDisabled(elem)
			if !ok {
				return authFileDisabledFingerprint{}, false
			}
			entries = append(entries, entry)
		}
		return authFileDisabledFingerprint{
			isArray: true,
			entries: entries,
		}, true
	default:
		return authFileDisabledFingerprint{}, false
	}
}

func authFileDisabledFingerprintEqual(current, uploaded []byte) bool {
	curFP, curOK := parseAuthFileDisabledFingerprint(current)
	upFP, upOK := parseAuthFileDisabledFingerprint(uploaded)
	if !curOK || !upOK || curFP.isArray != upFP.isArray {
		return false
	}
	if !curFP.isArray {
		return curFP.objectDisabled == upFP.objectDisabled
	}
	if len(curFP.entries) != len(upFP.entries) {
		return false
	}
	curByIndex, curUnique := indexAuthFileDisabledEntries(curFP.entries)
	upByIndex, upUnique := indexAuthFileDisabledEntries(upFP.entries)
	if curUnique && upUnique {
		if len(curByIndex) != len(upByIndex) {
			return false
		}
		for authIndex, curDisabled := range curByIndex {
			upDisabled, exists := upByIndex[authIndex]
			if !exists || upDisabled != curDisabled {
				return false
			}
		}
		return true
	}
	for i := range curFP.entries {
		if curFP.entries[i] != upFP.entries[i] {
			return false
		}
	}
	return true
}

func indexAuthFileDisabledEntries(entries []authFileDisabledEntry) (map[string]bool, bool) {
	indexed := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if entry.authIndex == "" {
			return nil, false
		}
		if _, duplicate := indexed[entry.authIndex]; duplicate {
			return nil, false
		}
		indexed[entry.authIndex] = entry.disabled
	}
	return indexed, true
}
