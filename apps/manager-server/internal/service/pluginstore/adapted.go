package pluginstore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	defaultAdaptedHTTPTimeout = 3 * time.Second
	defaultAdaptedTTL         = 5 * time.Minute
	defaultAdaptedErrBackoff  = 30 * time.Second
	defaultAdaptedMaxBytes    = 256 << 10
	maxAdaptedRedirects       = 3
	maxAdaptedNotesRunes      = 240
)

var adaptedPluginIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

var allowedAdaptedTiers = map[string]struct{}{
	"native":     {},
	"compatible": {},
}

var allowedAdaptedCapabilities = map[string]struct{}{
	"manifest-v1":          {},
	"host-bridge-v1":       {},
	"native-kit":           {},
	"drawer-tabs":          {},
	"oauth-grid":           {},
	"dark-logo":            {},
	"same-origin-verified": {},
}

var nativeTierRequiredCapabilities = map[string]struct{}{
	"manifest-v1":    {},
	"host-bridge-v1": {},
	"native-kit":     {},
}

// AdaptedEntry describes one verified CPAMP adaptation record in adapted.json.
type AdaptedEntry struct {
	ID              string   `json:"id"`
	Repository      string   `json:"repository"`
	Tier            string   `json:"tier"`
	Capabilities    []string `json:"capabilities"`
	VerifiedVersion string   `json:"verified_version,omitempty"`
	MinCPAMPVersion string   `json:"min_cpamp_version,omitempty"`
	MinCPAVersion   string   `json:"min_cpa_version,omitempty"`
	VerifiedAt      string   `json:"verified_at,omitempty"`
	Notes           string   `json:"notes,omitempty"`
}

// AdaptedDocument is the top-level schema of adapted.json.
type AdaptedDocument struct {
	SchemaVersion int            `json:"schema_version"`
	Plugins       []AdaptedEntry `json:"plugins"`
}

type adaptedKey struct {
	id         string
	repository string
}

// AdaptedIndex is an immutable lookup table of validated CPAMP adaptation
// entries keyed strictly by (pluginID, canonicalGitHubRepository).
type AdaptedIndex struct {
	entries map[adaptedKey]AdaptedEntry
}

// EmptyAdaptedIndex returns an empty immutable AdaptedIndex.
func EmptyAdaptedIndex() *AdaptedIndex {
	return &AdaptedIndex{}
}

// ParseAdaptedDocument parses and validates adapted.json into an AdaptedIndex.
// Document-level schema violations return an error; individual entries must
// satisfy strict plugin ID, canonical GitHub repository, tier, and capability
// whitelists (including requiring at least one Tier 2 capability for "native").
func ParseAdaptedDocument(raw []byte) (*AdaptedIndex, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var doc AdaptedDocument
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("decode adapted index: %w", err)
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return nil, errors.New("adapted index has trailing content")
	}
	if doc.SchemaVersion != 1 {
		return nil, fmt.Errorf("unsupported adapted index schema_version %d", doc.SchemaVersion)
	}
	if doc.Plugins == nil {
		return nil, errors.New("adapted index plugins must be a JSON array")
	}

	entries := make(map[adaptedKey]AdaptedEntry, len(doc.Plugins))
	seenIDs := make(map[string]struct{}, len(doc.Plugins))

	for _, rawEntry := range doc.Plugins {
		id := strings.TrimSpace(rawEntry.ID)
		if !adaptedPluginIDPattern.MatchString(id) {
			continue
		}
		if _, dup := seenIDs[id]; dup {
			continue
		}

		_, _, canonRepo, ok := CanonicalGitHubRepository(rawEntry.Repository)
		if !ok {
			continue
		}

		tier := strings.TrimSpace(rawEntry.Tier)
		if _, ok := allowedAdaptedTiers[tier]; !ok {
			continue
		}

		validCaps := make([]string, 0, len(rawEntry.Capabilities))
		seenCaps := make(map[string]struct{}, len(rawEntry.Capabilities))
		hasNativeCap := false
		for _, capName := range rawEntry.Capabilities {
			capName = strings.TrimSpace(capName)
			if _, allowed := allowedAdaptedCapabilities[capName]; !allowed {
				continue
			}
			if _, dup := seenCaps[capName]; dup {
				continue
			}
			seenCaps[capName] = struct{}{}
			validCaps = append(validCaps, capName)
			if _, isNative := nativeTierRequiredCapabilities[capName]; isNative {
				hasNativeCap = true
			}
		}
		if len(validCaps) == 0 {
			continue
		}
		if tier == "native" && !hasNativeCap {
			continue
		}

		seenIDs[id] = struct{}{}
		entries[adaptedKey{id: id, repository: canonRepo}] = AdaptedEntry{
			ID:              id,
			Repository:      canonRepo,
			Tier:            tier,
			Capabilities:    validCaps,
			VerifiedVersion: strings.TrimSpace(rawEntry.VerifiedVersion),
			MinCPAMPVersion: strings.TrimSpace(rawEntry.MinCPAMPVersion),
			MinCPAVersion:   strings.TrimSpace(rawEntry.MinCPAVersion),
			VerifiedAt:      strings.TrimSpace(rawEntry.VerifiedAt),
			Notes:           truncateRunes(strings.TrimSpace(rawEntry.Notes), maxAdaptedNotesRunes),
		}
	}

	return &AdaptedIndex{entries: entries}, nil
}

// Lookup looks up a verified adaptation record strictly by exact plugin ID and
// canonical GitHub repository URL.
func (idx *AdaptedIndex) Lookup(pluginID, repository string) (AdaptedEntry, bool) {
	if idx == nil || len(idx.entries) == 0 {
		return AdaptedEntry{}, false
	}
	id := strings.TrimSpace(pluginID)
	if id == "" {
		return AdaptedEntry{}, false
	}
	_, _, canonRepo, ok := CanonicalGitHubRepository(repository)
	if !ok {
		return AdaptedEntry{}, false
	}
	entry, found := idx.entries[adaptedKey{id: id, repository: canonRepo}]
	if !found {
		return AdaptedEntry{}, false
	}
	clonedCaps := make([]string, len(entry.Capabilities))
	copy(clonedCaps, entry.Capabilities)
	entry.Capabilities = clonedCaps
	return entry, true
}

// AdaptedCacheOptions configures an AdaptedCache instance.
type AdaptedCacheOptions struct {
	URL          string
	Client       *http.Client
	TTL          time.Duration
	ErrorBackoff time.Duration
	MaxBodyBytes int64
	Now          func() time.Time
}

// AdaptedCache caches the remote CPAMP adapted.json verification index with TTL,
// error retry backoff, single-flight refresh, and graceful degradation to the
// last known good index.
type AdaptedCache struct {
	url          string
	client       *http.Client
	ttl          time.Duration
	errorBackoff time.Duration
	maxBodyBytes int64
	now          func() time.Time

	mu            sync.Mutex
	index         *AdaptedIndex
	nextRefreshAt time.Time
	inFlight      chan struct{}
}

// NewAdaptedCache constructs an AdaptedCache with production defaults.
func NewAdaptedCache() *AdaptedCache {
	return NewAdaptedCacheWithOptions(AdaptedCacheOptions{})
}

// NewAdaptedCacheWithOptions constructs an AdaptedCache applying default values
// for any unset option.
func NewAdaptedCacheWithOptions(opts AdaptedCacheOptions) *AdaptedCache {
	targetURL := strings.TrimSpace(opts.URL)
	if targetURL == "" {
		targetURL = CPAMPAdaptedIndexURL
	}
	client := opts.Client
	if client == nil {
		client = defaultAdaptedHTTPClient()
	}
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = defaultAdaptedTTL
	}
	backoff := opts.ErrorBackoff
	if backoff <= 0 {
		backoff = defaultAdaptedErrBackoff
	}
	maxBytes := opts.MaxBodyBytes
	if maxBytes <= 0 {
		maxBytes = defaultAdaptedMaxBytes
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &AdaptedCache{
		url:          targetURL,
		client:       client,
		ttl:          ttl,
		errorBackoff: backoff,
		maxBodyBytes: maxBytes,
		now:          nowFn,
		index:        EmptyAdaptedIndex(),
	}
}

// Get returns the cached AdaptedIndex, refreshing it if expired. Any upstream
// network, HTTP, size, or schema failure degrades gracefully to the last known
// good index (or an empty index) and never fails the caller.
func (c *AdaptedCache) Get(ctx context.Context) *AdaptedIndex {
	if c == nil {
		return EmptyAdaptedIndex()
	}
	if ctx == nil {
		ctx = context.Background()
	}

	c.mu.Lock()
	now := c.now()
	if !c.nextRefreshAt.IsZero() && now.Before(c.nextRefreshAt) {
		idx := c.index
		c.mu.Unlock()
		return nonNilAdaptedIndex(idx)
	}
	stale := c.index
	if ctx.Err() != nil {
		c.mu.Unlock()
		return nonNilAdaptedIndex(stale)
	}
	waitCh := c.inFlight
	if waitCh == nil {
		doneCh := make(chan struct{})
		c.inFlight = doneCh
		waitCh = doneCh
		go c.runRefresh(doneCh)
	}
	c.mu.Unlock()

	select {
	case <-waitCh:
		c.mu.Lock()
		idx := c.index
		c.mu.Unlock()
		return nonNilAdaptedIndex(idx)
	case <-ctx.Done():
		return nonNilAdaptedIndex(stale)
	}
}

func (c *AdaptedCache) fetchTimeout() time.Duration {
	if c != nil && c.client != nil && c.client.Timeout > 0 {
		return c.client.Timeout
	}
	return defaultAdaptedHTTPTimeout
}

func (c *AdaptedCache) runRefresh(doneCh chan struct{}) {
	var (
		fetched   *AdaptedIndex
		err       error
		fetchedOK bool
	)
	defer func() {
		if recover() != nil {
			fetchedOK = false
		}
		c.mu.Lock()
		refreshNow := c.now()
		if fetchedOK && err == nil && fetched != nil {
			c.index = fetched
			c.nextRefreshAt = refreshNow.Add(c.ttl)
		} else {
			c.nextRefreshAt = refreshNow.Add(c.errorBackoff)
		}
		if c.inFlight == doneCh {
			c.inFlight = nil
		}
		close(doneCh)
		c.mu.Unlock()
	}()

	fetchCtx, cancel := context.WithTimeout(context.Background(), c.fetchTimeout())
	defer cancel()
	fetched, err = c.fetch(fetchCtx)
	fetchedOK = true
}

func nonNilAdaptedIndex(idx *AdaptedIndex) *AdaptedIndex {
	if idx == nil {
		return EmptyAdaptedIndex()
	}
	return idx
}

func (c *AdaptedCache) fetch(ctx context.Context) (*AdaptedIndex, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "CPA-Manager-Plus/plugin-store")

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("adapted index returned status %d", resp.StatusCode)
	}
	if resp.ContentLength > c.maxBodyBytes {
		return nil, fmt.Errorf("adapted index exceeds max body size %d", c.maxBodyBytes)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, c.maxBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > c.maxBodyBytes {
		return nil, fmt.Errorf("adapted index body exceeds max size %d", c.maxBodyBytes)
	}

	return ParseAdaptedDocument(body)
}

func defaultAdaptedHTTPClient() *http.Client {
	var transport http.RoundTripper
	if dt, ok := http.DefaultTransport.(*http.Transport); ok && dt != nil {
		transport = dt.Clone()
	} else {
		transport = http.DefaultTransport
	}
	return &http.Client{
		Timeout:       defaultAdaptedHTTPTimeout,
		Transport:     transport,
		CheckRedirect: adaptedCheckRedirect,
	}
}

func adaptedCheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > maxAdaptedRedirects {
		return errors.New("adapted index exceeded maximum redirects")
	}
	if req == nil || req.URL == nil {
		return errors.New("adapted index redirect missing target URL")
	}
	if !strings.EqualFold(req.URL.Scheme, "https") || req.URL.User != nil || req.URL.Port() != "" {
		return errors.New("adapted index redirect must target trusted HTTPS host")
	}
	host := strings.ToLower(req.URL.Hostname())
	if host != "raw.githubusercontent.com" && host != "github.com" {
		return fmt.Errorf("adapted index redirect host %q is not allowed", host)
	}
	req.Header.Del("Authorization")
	req.Header.Del("Cookie")
	return nil
}

func truncateRunes(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}
