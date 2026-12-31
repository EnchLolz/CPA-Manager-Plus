package proxy

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	callerAuthMaxFailures         = 3
	callerAuthBlockDuration       = 3*time.Hour + 15*time.Minute
	maxAuthFileFieldsRequestBytes = int64(10 * 1024 * 1024)
)

var (
	errUpstreamInformationalStatus = errors.New("upstream returned unexpected informational status")
	errCallerAuthThrottled         = errors.New("too many failed plugin management authentication attempts")
	errUnsupportedContentEncoding  = errors.New("unsupported Content-Encoding on guarded mutation request")
)

// noInformationalResponseWriter buffers response headers until a final (>= 200)
// status code is written, dropping any 1xx informational responses (such as
// 100/102/103 emitted via httputil.ReverseProxy's Got1xxResponse hook) without
// mutating or clearing headers already staged on dst. It intentionally does not
// implement http.Hijacker or Unwrap so protocol upgrades cannot hijack the
// downstream connection.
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

func (w *noInformationalResponseWriter) WriteHeader(code int) {
	if w.committed {
		return
	}
	if code >= 100 && code < 200 {
		clear(w.staged)
		return
	}
	mergeStagedResponseHeaders(w.dst.Header(), w.staged)
	w.committed = true
	w.dst.WriteHeader(code)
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

func mergeStagedResponseHeaders(dst, staged http.Header) {
	if dst == nil || len(staged) == 0 {
		return
	}
	seenVary := make(map[string]struct{})
	for _, raw := range dst.Values("Vary") {
		for _, part := range strings.Split(raw, ",") {
			token := strings.ToLower(strings.TrimSpace(part))
			if token != "" {
				seenVary[token] = struct{}{}
			}
		}
	}
	for k, vals := range staged {
		if strings.EqualFold(k, "Vary") {
			for _, raw := range vals {
				var kept []string
				for _, part := range strings.Split(raw, ",") {
					trimmed := strings.TrimSpace(part)
					if trimmed == "" {
						continue
					}
					lower := strings.ToLower(trimmed)
					if _, exists := seenVary[lower]; exists {
						continue
					}
					seenVary[lower] = struct{}{}
					kept = append(kept, trimmed)
				}
				if len(kept) > 0 {
					dst.Add("Vary", strings.Join(kept, ", "))
				}
			}
			continue
		}
		dst[k] = append([]string(nil), vals...)
	}
}

type trailerClearingBody struct {
	io.ReadCloser
	res *http.Response
}

func (b *trailerClearingBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && b.res != nil {
		b.res.Trailer = nil
	}
	return n, err
}

func (b *trailerClearingBody) Close() error {
	err := b.ReadCloser.Close()
	if b.res != nil {
		b.res.Trailer = nil
	}
	return err
}

func clearResponseTrailers(response *http.Response) {
	if response == nil {
		return
	}
	deleteProxyHeaderCaseInsensitive(response.Header, "Trailer")
	deleteProxyHeaderCaseInsensitive(response.Header, "X-Robots-Tag")
	response.Trailer = nil
	if response.Body != nil {
		response.Body = &trailerClearingBody{
			ReadCloser: response.Body,
			res:        response,
		}
	}
}

// stripInboundTeForReverseProxy removes any inbound Te header on a cloned
// request so httputil.ReverseProxy in Director mode does not re-advertise
// "Te: trailers" to the upstream server.
func stripInboundTeForReverseProxy(r *http.Request) *http.Request {
	if r == nil || r.Header == nil {
		return r
	}
	hasTe := false
	for k := range r.Header {
		if strings.EqualFold(k, "Te") {
			hasTe = true
			break
		}
	}
	if !hasTe {
		return r
	}
	cloned := r.Clone(r.Context())
	deleteProxyHeaderCaseInsensitive(cloned.Header, "Te")
	return cloned
}

// closeUnreadBodyOnReject instructs the server not to keep reading an unread
// request body after an early local rejection. HTTP/1.x responses add
// Connection: close; HTTP/2 streams rely on the expired read deadline alone.
func closeUnreadBodyOnReject(w http.ResponseWriter, r *http.Request) {
	if w == nil || r == nil || r.Body == nil || r.Body == http.NoBody {
		return
	}
	if !r.ProtoAtLeast(2, 0) {
		w.Header().Set("Connection", "close")
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Unix(1, 0))
}

// callerAuthGuard serializes and bounds unverified caller-auth plugin
// management attempts so repeated invalid credentials fail closed locally
// before triggering upstream loopback authentication lockouts.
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
		g.windowUntil = now.Add(callerAuthBlockDuration)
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

func headerNominatedByConnection(header http.Header, name string) bool {
	if header == nil {
		return false
	}
	for k, vals := range header {
		if !strings.EqualFold(k, "Connection") {
			continue
		}
		for _, value := range vals {
			for _, rawToken := range strings.Split(value, ",") {
				if strings.EqualFold(strings.TrimSpace(rawToken), name) {
					return true
				}
			}
		}
	}
	return false
}

func extractCallerManagementToken(header http.Header) string {
	if header == nil {
		return ""
	}
	var provided string
	if !headerNominatedByConnection(header, "Authorization") {
		if ah := strings.TrimSpace(header.Get("Authorization")); ah != "" {
			if strings.EqualFold(ah, "bearer") {
				provided = ""
			} else if len(ah) > len("bearer") && strings.EqualFold(ah[:len("bearer")], "bearer") && (ah[len("bearer")] == ' ' || ah[len("bearer")] == '\t') {
				provided = strings.TrimSpace(ah[len("bearer")+1:])
			} else {
				provided = ah
			}
		}
	}
	if provided == "" && !headerNominatedByConnection(header, "X-Management-Key") {
		provided = strings.TrimSpace(header.Get("X-Management-Key"))
	}
	return provided
}

func callerTokenMatchesSavedKey(token, savedKey string) bool {
	if token == "" || savedKey == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(token), []byte(savedKey)) == 1
}

func hasUnsupportedContentEncoding(header http.Header) bool {
	if header == nil {
		return false
	}
	for k, vals := range header {
		if !strings.EqualFold(k, "Content-Encoding") {
			continue
		}
		if len(vals) == 0 {
			return true
		}
		for _, raw := range vals {
			for _, part := range strings.Split(raw, ",") {
				token := strings.TrimSpace(part)
				if token == "" || !strings.EqualFold(token, "identity") {
					return true
				}
			}
		}
	}
	return false
}

func isValidUTF8(raw []byte) bool {
	return utf8.Valid(raw)
}

func isGlobalAuthFileWriteRoute(method, requestPath string) bool {
	if method != http.MethodPost {
		return false
	}
	switch strings.ToLower(strings.TrimRight(requestPath, "/")) {
	case "/v0/management/auth-files/refresh",
		"/v0/management/vertex/import",
		"/v0/management/oauth-callback",
		cpaV8OAuthSIWCBindPath,
		cpaV8OAuthCallbackPath,
		cpaV8OAuthImportPath,
		cpaV8CredentialsRefreshPath:
		return true
	default:
		return false
	}
}

func parseStrictAuthFileFieldsPayload(raw []byte) (string, bool, error) {
	if !utf8.Valid(raw) {
		return "", false, errors.New("invalid auth file fields mutation body")
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return "", false, errors.New("invalid auth file fields mutation body")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return "", false, errors.New("invalid auth file fields mutation body")
	}
	seenKeys := make(map[string]struct{})
	var (
		hasExactName    bool
		rawName         json.RawMessage
		touchesDisabled bool
	)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return "", false, errors.New("invalid auth file fields mutation body")
		}
		key, ok := keyTok.(string)
		if !ok {
			return "", false, errors.New("invalid auth file fields mutation body")
		}
		if _, dup := seenKeys[key]; dup {
			return "", false, errors.New("duplicate field in auth file fields mutation")
		}
		seenKeys[key] = struct{}{}

		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return "", false, errors.New("invalid auth file fields mutation body")
		}
		if key == "name" {
			hasExactName = true
			rawName = val
		} else if strings.EqualFold(key, "name") {
			return "", false, errors.New("ambiguous name field in auth file fields mutation")
		}
		firstSegment := strings.TrimSpace(strings.Split(key, ".")[0])
		if strings.EqualFold(firstSegment, "disabled") {
			touchesDisabled = true
		}
	}
	endTok, err := dec.Token()
	if err != nil || endTok != json.Delim('}') {
		return "", false, errors.New("invalid auth file fields mutation body")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return "", false, errors.New("invalid auth file fields mutation body")
	}
	if !hasExactName {
		return "", false, errors.New("auth file fields selector is required")
	}
	trimmedName := bytes.TrimSpace(rawName)
	if len(trimmedName) == 0 || trimmedName[0] != '"' {
		return "", false, errors.New("auth file fields selector is required")
	}
	var nameValue string
	if err := json.Unmarshal(trimmedName, &nameValue); err != nil {
		return "", false, errors.New("auth file fields selector is required")
	}
	selector := strings.TrimSpace(nameValue)
	if selector == "" {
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

func extractAuthFileWriteUploadPayload(r *http.Request) ([]byte, bool) {
	if r == nil || r.Body == nil {
		return nil, false
	}
	raw, err := readAndRestoreRequestBody(r, maxAuthFileMutationRequestBytes)
	if err != nil {
		return nil, false
	}
	isMultipart, boundary, err := classifyAuthFileUpload(r)
	if err != nil {
		return nil, false
	}
	if !isMultipart {
		return raw, true
	}
	reader := multipart.NewReader(bytes.NewReader(raw), boundary)
	var (
		fileCount int
		uploaded  []byte
	)
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, false
		}
		if part.FileName() != "" {
			if part.FormName() == "" {
				_ = part.Close()
				return nil, false
			}
			fileCount++
			if fileCount > 1 {
				_ = part.Close()
				return nil, false
			}
			partBytes, readErr := io.ReadAll(io.LimitReader(part, maxAuthFileMutationRequestBytes+1))
			_ = part.Close()
			if readErr != nil || int64(len(partBytes)) > maxAuthFileMutationRequestBytes {
				return nil, false
			}
			uploaded = partBytes
			continue
		}
		_ = part.Close()
	}
	if fileCount != 1 {
		return nil, false
	}
	return uploaded, true
}

func authFileDisabledFingerprintsMatch(current, uploaded []byte) bool {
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
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		if err := dec.Decode(&rawElems); err != nil {
			return authFileDisabledFingerprint{}, false
		}
		if _, err := dec.Token(); !errors.Is(err, io.EOF) {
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
		if strings.EqualFold(strings.TrimSpace(key), "disabled") {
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
		if strings.EqualFold(strings.TrimSpace(key), "auth_index") {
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
