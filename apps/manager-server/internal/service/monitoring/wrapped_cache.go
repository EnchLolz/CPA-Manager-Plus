package monitoring

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

const (
	wrappedCacheMaxEntries = 32
	wrappedCacheTTL        = 10 * time.Minute
	wrappedCacheLiveTTL    = 2 * time.Minute
)

type wrappedCacheEntry struct {
	key       string
	value     any
	expiresAt time.Time
	lastUsed  time.Time
}

type wrappedFlightCall struct {
	done chan struct{}
	val  any
	err  error
}

// wrappedCache provides bounded LRU caching plus per-key singleflight
// deduplication so concurrent requests for the same wrapped window share one
// query while different years or scopes never block one another.
type wrappedCache struct {
	mu      sync.Mutex
	entries map[string]*wrappedCacheEntry
	flights map[string]*wrappedFlightCall
	slots   chan struct{}
}

func newWrappedCache() *wrappedCache {
	return &wrappedCache{
		entries: make(map[string]*wrappedCacheEntry, wrappedCacheMaxEntries),
		flights: make(map[string]*wrappedFlightCall),
		slots:   make(chan struct{}, 4),
	}
}

func (c *wrappedCache) acquire(ctx context.Context) (func(), error) {
	select {
	case c.slots <- struct{}{}:
		return func() { <-c.slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

var errWrappedFlightInterrupted = errors.New("wrapped query interrupted")

func (c *wrappedCache) Do(ctx context.Context, key string, fn func(context.Context) (any, error)) (any, error) {
	return c.DoWithTTL(ctx, key, wrappedCacheTTL, fn)
}

func (c *wrappedCache) DoWithTTL(ctx context.Context, key string, ttl time.Duration, fn func(context.Context) (any, error)) (any, error) {
	if c == nil || key == "" {
		return fn(ctx)
	}
	if ttl <= 0 {
		ttl = wrappedCacheTTL
	}
	now := time.Now()

	c.mu.Lock()
	if entry, ok := c.entries[key]; ok {
		if now.Before(entry.expiresAt) {
			entry.lastUsed = now
			val := entry.value
			c.mu.Unlock()
			return val, nil
		}
		delete(c.entries, key)
	}
	if flight, ok := c.flights[key]; ok {
		c.mu.Unlock()
		select {
		case <-flight.done:
			if errors.Is(flight.err, context.Canceled) || errors.Is(flight.err, context.DeadlineExceeded) || errors.Is(flight.err, errWrappedFlightInterrupted) {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				return c.DoWithTTL(ctx, key, ttl, fn)
			}
			return flight.val, flight.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	flight := &wrappedFlightCall{done: make(chan struct{})}
	c.flights[key] = flight
	c.mu.Unlock()

	var val any
	err := errWrappedFlightInterrupted
	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		flight.val, flight.err = val, err
		delete(c.flights, key)
		close(flight.done)
		if err == nil && val != nil {
			finished := time.Now()
			if len(c.entries) >= wrappedCacheMaxEntries {
				c.evictOldestLocked(finished)
			}
			c.entries[key] = &wrappedCacheEntry{key: key, value: val, expiresAt: finished.Add(ttl), lastUsed: finished}
		}
	}()
	val, err = fn(ctx)
	return val, err
}

func (c *wrappedCache) evictOldestLocked(now time.Time) {
	var oldestKey string
	var oldestTime time.Time
	for k, entry := range c.entries {
		if !now.Before(entry.expiresAt) {
			delete(c.entries, k)
			continue
		}
		if oldestKey == "" || entry.lastUsed.Before(oldestTime) {
			oldestKey = k
			oldestTime = entry.lastUsed
		}
	}
	if len(c.entries) >= wrappedCacheMaxEntries && oldestKey != "" {
		delete(c.entries, oldestKey)
	}
}

// fingerprintModelPrices builds a short deterministic digest of the active
// price book so wrapped cache entries invalidate immediately after price edits.
func fingerprintModelPrices(prices map[string]store.ModelPrice) string {
	if len(prices) == 0 {
		return "empty"
	}
	names := make([]string, 0, len(prices))
	for name := range prices {
		names = append(names, name)
	}
	sort.Strings(names)
	h := sha256.New()
	for _, name := range names {
		price := prices[name]
		price.SyncedAtMS = nil // Metadata pointer addresses are not pricing inputs.
		_, _ = fmt.Fprintf(h, "%q:%#v;", name, price)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}
