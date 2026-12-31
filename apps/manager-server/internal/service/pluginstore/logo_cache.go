package pluginstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxLogoURLBytes         = 512
	maxLogoBytes            = 256 << 10
	maxLogoAllowlistEntries = 1024
	maxLogoAssetEntries     = 128
	maxLogoTotalAssetBytes  = 16 << 20
	maxLogoRedirects        = 3
	maxLogoSVGDepth         = 128
	logoTokenHexLen         = 32

	defaultLogoAllowlistTTL = 30 * time.Minute
	defaultLogoPositiveTTL  = 30 * time.Minute
	defaultLogoNegativeTTL  = 2 * time.Minute
	defaultLogoHTTPTimeout  = 5 * time.Second

	logoMimePNG  = "image/png"
	logoMimeJPEG = "image/jpeg"
	logoMimeGIF  = "image/gif"
	logoMimeWebP = "image/webp"
	logoMimeICO  = "image/x-icon"
	logoMimeSVG  = "image/svg+xml"
)

var (
	prefixIPv4ThisNetwork    = netip.MustParsePrefix("0.0.0.0/8")
	prefixIPv4CGNAT          = netip.MustParsePrefix("100.64.0.0/10")
	prefixIPv4DocTestNet1    = netip.MustParsePrefix("192.0.2.0/24")
	prefixIPv4Benchmark      = netip.MustParsePrefix("198.18.0.0/15")
	prefixIPv4DocTestNet2    = netip.MustParsePrefix("198.51.100.0/24")
	prefixIPv4DocTestNet3    = netip.MustParsePrefix("203.0.113.0/24")
	prefixIPv4Reserved       = netip.MustParsePrefix("240.0.0.0/4")
	prefixIPv6DeprecatedV4   = netip.MustParsePrefix("::/96")
	prefixIPv6NAT64WellKnown = netip.MustParsePrefix("64:ff9b::/96")
	prefixIPv6NAT64Local     = netip.MustParsePrefix("64:ff9b:1::/48")
	prefixIPv6Teredo         = netip.MustParsePrefix("2001::/32")
	prefixIPv6Doc            = netip.MustParsePrefix("2001:db8::/32")
	prefixIPv6SixToFour      = netip.MustParsePrefix("2002::/16")
	blockedLogoHostSuffixes = []string{
		".localhost",
		".local",
		".internal",
		".localdomain",
	}

	svgAllowedMediaTypes = map[string]struct{}{
		"image/svg+xml":   {},
		"text/plain":      {},
		"application/xml": {},
		"text/xml":        {},
	}

	rejectedRasterMediaTypes = map[string]struct{}{
		"text/html":              {},
		"application/xhtml+xml":  {},
		"text/javascript":        {},
		"application/javascript": {},
		"application/json":       {},
	}

	forbiddenSVGElements = map[string]struct{}{
		"script":           {},
		"foreignobject":    {},
		"iframe":           {},
		"object":           {},
		"embed":            {},
		"audio":            {},
		"video":            {},
		"animate":          {},
		"animatemotion":    {},
		"animatetransform": {},
		"set":              {},
		"handler":          {},
		"listener":         {},
	}

	svgURLRefAttributes = map[string]struct{}{
		"fill":             {},
		"stroke":           {},
		"filter":           {},
		"clip-path":        {},
		"mask":             {},
		"marker-start":     {},
		"marker-mid":       {},
		"marker-end":       {},
		"background":       {},
		"background-image": {},
		"cursor":           {},
	}
)

// LogoAsset holds one validated plugin store logo image fetched from upstream.
// Callers must treat Data as immutable.
type LogoAsset struct {
	ContentType string
	Data        []byte
}

// LogoCacheOptions configures a LogoCache instance.
type LogoCacheOptions struct {
	Client        *http.Client
	AllowlistTTL  time.Duration
	TTL           time.Duration
	ErrorBackoff  time.Duration
	MaxAllowlist  int
	MaxEntries    int
	MaxTotalBytes int64
	MaxBodyBytes  int64
	Now           func() time.Time
}

type logoAllowEntry struct {
	url       string
	expiresAt time.Time
	seq       uint64
}

type logoCacheEntry struct {
	asset     LogoAsset
	ok        bool
	expiresAt time.Time
	size      int64
	seq       uint64
}

// LogoCache maintains a bounded allowlist of store-projected logo URLs and a
// bounded in-memory cache of validated image bytes with single-flight fetches.
type LogoCache struct {
	client        *http.Client
	allowlistTTL  time.Duration
	ttl           time.Duration
	errorBackoff  time.Duration
	maxAllowlist  int
	maxEntries    int
	maxTotalBytes int64
	maxBodyBytes  int64
	now           func() time.Time

	mu         sync.Mutex
	seq        uint64
	allowlist  map[string]logoAllowEntry
	assets     map[string]logoCacheEntry
	totalBytes int64
	inFlight   map[string]chan struct{}
}

// NewLogoCache constructs a LogoCache with production defaults.
func NewLogoCache() *LogoCache {
	return NewLogoCacheWithOptions(LogoCacheOptions{})
}

// NewLogoCacheWithOptions constructs a LogoCache applying default values for
// any unset option.
func NewLogoCacheWithOptions(opts LogoCacheOptions) *LogoCache {
	client := opts.Client
	if client == nil {
		client = defaultLogoHTTPClient()
	}
	allowlistTTL := opts.AllowlistTTL
	if allowlistTTL <= 0 {
		allowlistTTL = defaultLogoAllowlistTTL
	}
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = defaultLogoPositiveTTL
	}
	backoff := opts.ErrorBackoff
	if backoff <= 0 {
		backoff = defaultLogoNegativeTTL
	}
	maxAllowlist := opts.MaxAllowlist
	if maxAllowlist <= 0 {
		maxAllowlist = maxLogoAllowlistEntries
	}
	maxEntries := opts.MaxEntries
	if maxEntries <= 0 {
		maxEntries = maxLogoAssetEntries
	}
	maxTotalBytes := opts.MaxTotalBytes
	if maxTotalBytes <= 0 {
		maxTotalBytes = maxLogoTotalAssetBytes
	}
	maxBodyBytes := opts.MaxBodyBytes
	if maxBodyBytes <= 0 {
		maxBodyBytes = maxLogoBytes
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &LogoCache{
		client:        client,
		allowlistTTL:  allowlistTTL,
		ttl:           ttl,
		errorBackoff:  backoff,
		maxAllowlist:  maxAllowlist,
		maxEntries:    maxEntries,
		maxTotalBytes: maxTotalBytes,
		maxBodyBytes:  maxBodyBytes,
		now:           nowFn,
		allowlist:     make(map[string]logoAllowEntry),
		assets:        make(map[string]logoCacheEntry),
		inFlight:      make(map[string]chan struct{}),
	}
}

// ValidateLogoURL validates that rawURL is a canonical public HTTPS URL without
// credentials, explicit port, backslashes, control characters, whitespace, IP
// literals, or local/internal DNS suffixes.
func ValidateLogoURL(rawURL string) (string, bool) {
	trimmed := strings.TrimSpace(rawURL)
	if len(trimmed) == 0 || len(trimmed) > maxLogoURLBytes || !utf8.ValidString(trimmed) {
		return "", false
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) || unicode.IsSpace(r) || r == '\\' {
			return "", false
		}
	}

	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Opaque != "" {
		return "", false
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return "", false
	}
	if parsed.User != nil {
		return "", false
	}
	if parsed.Port() != "" || strings.Contains(parsed.Host, ":") {
		return "", false
	}

	host := strings.ToLower(parsed.Hostname())
	if !isAllowedLogoHostname(host) {
		return "", false
	}

	parsed.Scheme = "https"
	parsed.Host = host
	parsed.Fragment = ""
	canonical := parsed.String()
	if len(canonical) == 0 || len(canonical) > maxLogoURLBytes {
		return "", false
	}
	return canonical, true
}

func isAllowedLogoHostname(host string) bool {
	if host == "" || !strings.Contains(host, ".") {
		return false
	}
	if strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") || strings.Contains(host, "..") {
		return false
	}
	if host == "localhost" {
		return false
	}
	for _, suffix := range blockedLogoHostSuffixes {
		if strings.HasSuffix(host, suffix) {
			return false
		}
	}
	if net.ParseIP(host) != nil {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}
	if idx := strings.LastIndexByte(host, '.'); idx >= 0 && isNumericHostLabel(host[idx+1:]) {
		return false
	}
	return true
}

func isNumericHostLabel(label string) bool {
	if label == "" {
		return false
	}
	if strings.HasPrefix(label, "0x") && len(label) > 2 {
		allHex := true
		for i := 2; i < len(label); i++ {
			b := label[i]
			if !((b >= '0' && b <= '9') || (b >= 'a' && b <= 'f')) {
				allHex = false
				break
			}
		}
		if allHex {
			return true
		}
	}
	for i := range len(label) {
		if label[i] < '0' || label[i] > '9' {
			return false
		}
	}
	return true
}

// IsValidLogoToken reports whether token consists of exactly 32 lowercase hex characters.
func IsValidLogoToken(token string) bool {
	if len(token) != logoTokenHexLen {
		return false
	}
	for i := range len(token) {
		b := token[i]
		if !((b >= '0' && b <= '9') || (b >= 'a' && b <= 'f')) {
			return false
		}
	}
	return true
}

// Register validates rawURL and records a deterministic 32-char lowercase hex
// token in the bounded allowlist.
func (c *LogoCache) Register(rawURL string) (string, bool) {
	if c == nil {
		return "", false
	}
	canonURL, ok := ValidateLogoURL(rawURL)
	if !ok {
		return "", false
	}
	sum := sha256.Sum256([]byte(canonURL))
	token := hex.EncodeToString(sum[:16])

	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()
	if _, exists := c.allowlist[token]; !exists && len(c.allowlist) >= c.maxAllowlist {
		c.purgeExpiredAllowlistLocked(now)
		for len(c.allowlist) >= c.maxAllowlist {
			c.evictOldestAllowlistLocked()
		}
	}
	c.allowlist[token] = logoAllowEntry{
		url:       canonURL,
		expiresAt: now.Add(c.allowlistTTL),
		seq:       c.nextSeqLocked(),
	}
	return token, true
}

// Get returns the validated LogoAsset associated with token, fetching it once
// per token on cache miss. Unknown, expired, rejected, or oversized targets
// return (LogoAsset{}, false).
func (c *LogoCache) Get(ctx context.Context, token string) (LogoAsset, bool) {
	if c == nil || !IsValidLogoToken(token) {
		return LogoAsset{}, false
	}
	if ctx == nil {
		ctx = context.Background()
	}

	c.mu.Lock()
	now := c.now()
	allow, exists := c.allowlist[token]
	if !exists || !now.Before(allow.expiresAt) {
		if exists {
			delete(c.allowlist, token)
			c.deleteAssetLocked(token)
		}
		c.mu.Unlock()
		return LogoAsset{}, false
	}
	targetURL := allow.url

	if entry, ok := c.assets[token]; ok {
		if now.Before(entry.expiresAt) {
			asset := entry.asset
			entryOK := entry.ok
			c.mu.Unlock()
			if !entryOK {
				return LogoAsset{}, false
			}
			return asset, true
		}
		c.deleteAssetLocked(token)
	}

	if ctx.Err() != nil {
		c.mu.Unlock()
		return LogoAsset{}, false
	}

	waitCh := c.inFlight[token]
	if waitCh == nil {
		doneCh := make(chan struct{})
		c.inFlight[token] = doneCh
		waitCh = doneCh
		go c.runFetch(token, targetURL, doneCh)
	}
	c.mu.Unlock()

	select {
	case <-waitCh:
		c.mu.Lock()
		entry, ok := c.assets[token]
		now = c.now()
		if !ok || !entry.ok || !now.Before(entry.expiresAt) {
			c.mu.Unlock()
			return LogoAsset{}, false
		}
		asset := entry.asset
		c.mu.Unlock()
		return asset, true
	case <-ctx.Done():
		return LogoAsset{}, false
	}
}

func (c *LogoCache) nextSeqLocked() uint64 {
	c.seq++
	return c.seq
}

func (c *LogoCache) deleteAssetLocked(token string) {
	entry, ok := c.assets[token]
	if !ok {
		return
	}
	delete(c.assets, token)
	c.totalBytes -= entry.size
	if c.totalBytes < 0 {
		c.totalBytes = 0
	}
}

func (c *LogoCache) purgeExpiredAllowlistLocked(now time.Time) {
	for token, entry := range c.allowlist {
		if !now.Before(entry.expiresAt) {
			delete(c.allowlist, token)
			c.deleteAssetLocked(token)
		}
	}
}

func (c *LogoCache) evictOldestAllowlistLocked() {
	var (
		oldestToken string
		oldestSeq   uint64
		found       bool
	)
	for token, entry := range c.allowlist {
		if !found || entry.seq < oldestSeq {
			oldestToken = token
			oldestSeq = entry.seq
			found = true
		}
	}
	if found {
		delete(c.allowlist, oldestToken)
		c.deleteAssetLocked(oldestToken)
	}
}

func (c *LogoCache) purgeExpiredAssetsLocked(now time.Time) {
	for token, entry := range c.assets {
		if !now.Before(entry.expiresAt) {
			delete(c.assets, token)
			c.totalBytes -= entry.size
		}
	}
	if c.totalBytes < 0 {
		c.totalBytes = 0
	}
}

func (c *LogoCache) evictOldestAssetLocked() {
	var (
		oldestToken string
		oldestSeq   uint64
		found       bool
	)
	for token, entry := range c.assets {
		if !found || entry.seq < oldestSeq {
			oldestToken = token
			oldestSeq = entry.seq
			found = true
		}
	}
	if found {
		c.deleteAssetLocked(oldestToken)
	}
}

func (c *LogoCache) fetchTimeout() time.Duration {
	if c != nil && c.client != nil && c.client.Timeout > 0 {
		return c.client.Timeout
	}
	return defaultLogoHTTPTimeout
}

func (c *LogoCache) runFetch(token, targetURL string, doneCh chan struct{}) {
	var (
		asset     LogoAsset
		ok        bool
		fetchedOK bool
	)
	defer func() {
		if recover() != nil {
			fetchedOK = false
			ok = false
		}
		c.mu.Lock()
		now := c.now()
		if allow, exists := c.allowlist[token]; exists && now.Before(allow.expiresAt) {
			c.deleteAssetLocked(token)
			if fetchedOK && ok {
				size := int64(len(asset.Data))
				if size <= c.maxTotalBytes {
					if len(c.assets) >= c.maxEntries || c.totalBytes+size > c.maxTotalBytes {
						c.purgeExpiredAssetsLocked(now)
					}
					for len(c.assets) > 0 && (len(c.assets) >= c.maxEntries || c.totalBytes+size > c.maxTotalBytes) {
						c.evictOldestAssetLocked()
					}
					if len(c.assets) < c.maxEntries && c.totalBytes+size <= c.maxTotalBytes {
						c.assets[token] = logoCacheEntry{
							asset:     asset,
							ok:        true,
							expiresAt: now.Add(c.ttl),
							size:      size,
							seq:       c.nextSeqLocked(),
						}
						c.totalBytes += size
					}
				}
			} else {
				if len(c.assets) >= c.maxEntries {
					c.purgeExpiredAssetsLocked(now)
				}
				for len(c.assets) > 0 && len(c.assets) >= c.maxEntries {
					c.evictOldestAssetLocked()
				}
				if len(c.assets) < c.maxEntries {
					c.assets[token] = logoCacheEntry{
						ok:        false,
						expiresAt: now.Add(c.errorBackoff),
						size:      0,
						seq:       c.nextSeqLocked(),
					}
				}
			}
		}
		if c.inFlight[token] == doneCh {
			delete(c.inFlight, token)
		}
		close(doneCh)
		c.mu.Unlock()
	}()

	fetchCtx, cancel := context.WithTimeout(context.Background(), c.fetchTimeout())
	defer cancel()
	asset, ok = c.fetch(fetchCtx, targetURL)
	fetchedOK = true
}

func (c *LogoCache) fetch(ctx context.Context, targetURL string) (LogoAsset, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return LogoAsset{}, false
	}
	req.Header.Set("Accept", "image/png,image/webp,image/jpeg,image/gif,image/x-icon,image/svg+xml;q=0.9,*/*;q=0.5")
	req.Header.Set("User-Agent", "CPA-Manager-Plus/plugin-store-logo")

	resp, err := c.client.Do(req)
	if err != nil {
		return LogoAsset{}, false
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		return LogoAsset{}, false
	}
	if resp.ContentLength > c.maxBodyBytes {
		return LogoAsset{}, false
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, c.maxBodyBytes+1))
	if err != nil || len(body) == 0 || int64(len(body)) > c.maxBodyBytes {
		return LogoAsset{}, false
	}

	mimeType, ok := validateLogoPayload(resp.Header.Get("Content-Type"), body)
	if !ok {
		return LogoAsset{}, false
	}
	return LogoAsset{
		ContentType: mimeType,
		Data:        body,
	}, true
}

func validateLogoPayload(rawContentType string, body []byte) (string, bool) {
	mediaType := parseLogoMediaType(rawContentType)
	if rasterMIME, ok := sniffRasterLogoMIME(body); ok {
		if _, rejected := rejectedRasterMediaTypes[mediaType]; rejected {
			return "", false
		}
		return rasterMIME, true
	}
	if _, allowed := svgAllowedMediaTypes[mediaType]; !allowed {
		return "", false
	}
	if !utf8.Valid(body) {
		return "", false
	}
	if !validateSVGLogo(body) {
		return "", false
	}
	return logoMimeSVG, true
}

func parseLogoMediaType(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	mediaType, _, err := mime.ParseMediaType(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(mediaType))
}

func sniffRasterLogoMIME(data []byte) (string, bool) {
	switch {
	case len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return logoMimePNG, true
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		return logoMimeJPEG, true
	case len(data) >= 6 && (bytes.Equal(data[:6], []byte("GIF87a")) || bytes.Equal(data[:6], []byte("GIF89a"))):
		return logoMimeGIF, true
	case len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return logoMimeWebP, true
	case len(data) >= 4 && data[0] == 0x00 && data[1] == 0x00 && data[2] == 0x01 && data[3] == 0x00:
		return logoMimeICO, true
	default:
		return "", false
	}
}

func validateSVGLogo(data []byte) bool {
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	dec := xml.NewDecoder(bytes.NewReader(data))

	var (
		sawRoot    bool
		depth      int
		styleDepth int
		styleBuf   strings.Builder
	)

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return false
		}
		switch t := tok.(type) {
		case xml.Directive:
			return false
		case xml.ProcInst:
			if !strings.EqualFold(t.Target, "xml") {
				return false
			}
		case xml.CharData:
			if !sawRoot || depth == 0 {
				if len(bytes.TrimSpace(t)) != 0 {
					return false
				}
				continue
			}
			if styleDepth > 0 {
				styleBuf.Write(t)
			}
		case xml.StartElement:
			localName := strings.ToLower(t.Name.Local)
			if !sawRoot {
				if localName != "svg" {
					return false
				}
				sawRoot = true
			} else if depth == 0 {
				return false
			}
			if _, forbidden := forbiddenSVGElements[localName]; forbidden {
				return false
			}
			if !validateSVGAttributes(t.Attr) {
				return false
			}
			depth++
			if depth > maxLogoSVGDepth {
				return false
			}
			if localName == "style" {
				if styleDepth == 0 {
					styleBuf.Reset()
				}
				styleDepth++
			}
		case xml.EndElement:
			localName := strings.ToLower(t.Name.Local)
			if localName == "style" && styleDepth > 0 {
				if styleDepth == 1 && !isSafeSVGStyle(styleBuf.String()) {
					return false
				}
				styleDepth--
				if styleDepth == 0 {
					styleBuf.Reset()
				}
			}
			depth--
			if depth < 0 {
				return false
			}
		case xml.Comment:
			continue
		}
	}

	return sawRoot && depth == 0 && styleDepth == 0
}

func validateSVGAttributes(attrs []xml.Attr) bool {
	for _, attr := range attrs {
		localName := strings.ToLower(attr.Name.Local)
		if strings.HasPrefix(localName, "on") {
			return false
		}
		if localName == "href" || localName == "src" {
			trimmed := strings.TrimSpace(attr.Value)
			if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
				return false
			}
			continue
		}
		if localName == "style" {
			if !isSafeSVGStyle(attr.Value) {
				return false
			}
			continue
		}
		if _, checkURLRef := svgURLRefAttributes[localName]; checkURLRef {
			if !isSafeSVGStyle(attr.Value) {
				return false
			}
		}
	}
	return true
}

func isSafeSVGStyle(raw string) bool {
	if strings.ContainsRune(raw, '\\') {
		return false
	}
	cleaned, ok := stripCSSComments(raw)
	if !ok {
		return false
	}
	lower := strings.ToLower(cleaned)
	if strings.Contains(lower, "@import") || strings.Contains(lower, "javascript:") {
		return false
	}
	if containsCSSFunctionCall(lower, "expression") {
		return false
	}
	return validateCSSURLFragments(cleaned, lower)
}

func stripCSSComments(s string) (string, bool) {
	if !strings.Contains(s, "/*") {
		return s, true
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if i+1 < len(s) && s[i] == '/' && s[i+1] == '*' {
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				return "", false
			}
			i += end + 4
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String(), true
}

func containsCSSFunctionCall(lower, name string) bool {
	pos := 0
	for pos < len(lower) {
		rel := strings.Index(lower[pos:], name)
		if rel < 0 {
			return false
		}
		abs := pos + rel
		if abs > 0 && isCSSIdentByte(lower[abs-1]) {
			pos = abs + len(name)
			continue
		}
		j := abs + len(name)
		for j < len(lower) && isCSSWhitespace(lower[j]) {
			j++
		}
		if j < len(lower) && lower[j] == '(' {
			return true
		}
		pos = abs + len(name)
	}
	return false
}

func validateCSSURLFragments(cleaned, lower string) bool {
	pos := 0
	for pos < len(lower) {
		rel := strings.Index(lower[pos:], "url")
		if rel < 0 {
			return true
		}
		abs := pos + rel
		if abs > 0 && isCSSIdentByte(lower[abs-1]) {
			pos = abs + 3
			continue
		}
		j := abs + 3
		for j < len(lower) && isCSSWhitespace(lower[j]) {
			j++
		}
		if j >= len(lower) || lower[j] != '(' {
			pos = abs + 3
			continue
		}
		closeRel := strings.IndexByte(cleaned[j+1:], ')')
		if closeRel < 0 {
			return false
		}
		closeIdx := j + 1 + closeRel
		inner := strings.TrimSpace(cleaned[j+1 : closeIdx])
		if len(inner) >= 2 &&
			((inner[0] == '"' && inner[len(inner)-1] == '"') ||
				(inner[0] == '\'' && inner[len(inner)-1] == '\'')) {
			inner = strings.TrimSpace(inner[1 : len(inner)-1])
		}
		if inner == "" || !strings.HasPrefix(inner, "#") || strings.ContainsAny(inner, " \t\r\n\f\"'()") {
			return false
		}
		pos = closeIdx + 1
	}
	return true
}

func isCSSIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

func isCSSWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == '\f'
}

// isPublicLogoIP reports whether ip represents a globally routable public
// unicast IP address (after unmapping IPv4-mapped IPv6 addresses).
func isPublicLogoIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	return isPublicLogoAddr(addr)
}

func isPublicLogoAddr(addr netip.Addr) bool {
	if !addr.IsValid() || addr.Zone() != "" {
		return false
	}
	addr = addr.Unmap()
	if addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() ||
		!addr.IsGlobalUnicast() {
		return false
	}
	if addr.Is4() {
		if prefixIPv4ThisNetwork.Contains(addr) ||
			prefixIPv4CGNAT.Contains(addr) ||
			prefixIPv4DocTestNet1.Contains(addr) ||
			prefixIPv4Benchmark.Contains(addr) ||
			prefixIPv4DocTestNet2.Contains(addr) ||
			prefixIPv4DocTestNet3.Contains(addr) ||
			prefixIPv4Reserved.Contains(addr) {
			return false
		}
		return true
	}
	if prefixIPv6DeprecatedV4.Contains(addr) ||
		prefixIPv6NAT64WellKnown.Contains(addr) ||
		prefixIPv6NAT64Local.Contains(addr) ||
		prefixIPv6Teredo.Contains(addr) ||
		prefixIPv6Doc.Contains(addr) ||
		prefixIPv6SixToFour.Contains(addr) {
		return false
	}
	return true
}

type logoRoundTripper struct {
	proxy  *http.Transport
	direct *http.Transport
}

func (rt *logoRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if rt.proxy != nil {
		proxyURL, err := http.ProxyFromEnvironment(req)
		if err != nil {
			return nil, err
		}
		if proxyURL != nil {
			return rt.proxy.RoundTrip(req)
		}
	}
	return rt.direct.RoundTrip(req)
}

func logoDirectDialContext(dialer *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, errors.New("logo host resolved to no addresses")
		}
		targets := make([]string, 0, len(ips))
		for _, ipAddr := range ips {
			addrVal, ok := netip.AddrFromSlice(ipAddr.IP)
			if !ok || ipAddr.Zone != "" {
				return nil, errors.New("logo host resolved to disallowed address")
			}
			if !isPublicLogoAddr(addrVal) {
				return nil, errors.New("logo host resolved to disallowed address")
			}
			targets = append(targets, net.JoinHostPort(addrVal.Unmap().String(), port))
		}
		var lastErr error
		for _, target := range targets {
			conn, dialErr := dialer.DialContext(ctx, network, target)
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		return nil, lastErr
	}
}

func defaultLogoHTTPClient() *http.Client {
	dialer := &net.Dialer{
		Timeout:   defaultLogoHTTPTimeout,
		KeepAlive: 30 * time.Second,
	}

	var proxyTransport *http.Transport
	var directTransport *http.Transport
	if dt, ok := http.DefaultTransport.(*http.Transport); ok && dt != nil {
		proxyTransport = dt.Clone()
		proxyTransport.Proxy = http.ProxyFromEnvironment

		directTransport = dt.Clone()
		directTransport.Proxy = nil
		directTransport.DialContext = logoDirectDialContext(dialer)
	} else {
		proxyTransport = &http.Transport{
			Proxy: http.ProxyFromEnvironment,
		}
		directTransport = &http.Transport{
			Proxy:       nil,
			DialContext: logoDirectDialContext(dialer),
		}
	}

	return &http.Client{
		Timeout: defaultLogoHTTPTimeout,
		Transport: &logoRoundTripper{
			proxy:  proxyTransport,
			direct: directTransport,
		},
		CheckRedirect: logoCheckRedirect,
	}
}

func logoCheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > maxLogoRedirects {
		return errors.New("logo exceeded maximum redirects")
	}
	if req == nil || req.URL == nil {
		return errors.New("logo redirect missing target URL")
	}
	if _, ok := ValidateLogoURL(req.URL.String()); !ok {
		return errors.New("logo redirect target rejected")
	}
	req.Header.Del("Authorization")
	req.Header.Del("Cookie")
	return nil
}
