package cpa

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"
)

type KeySnapshot struct {
	Keys         []string
	SourceSHA256 string
	SourceID     string
	Generation   string
	Revision     uint64
}

// KeySnapshot checks the same exact private seed, allowing only its client list
// to differ. H1 uses Runtime raw bytes; the standalone legacy path retains the
// old CPA GET serialization fingerprint and must never share H1 permits.
func (t *Transport) KeySnapshot(ctx context.Context, management string) (KeySnapshot, error) {
	var result KeySnapshot
	var authority configObservation
	if t.h1 != nil {
		v, e := t.h1.Ready(ctx, t)
		if e != nil || v.State != "persisted" {
			return result, ErrSourceConflict
		}
		authority = v
	}
	code, body, err := t.request(ctx, http.MethodGet, "/v8/management/config", management, nil)
	if err != nil || code != 200 {
		return result, ErrProofUnavailable
	}
	posture := t.postureOf()
	var root map[string]json.RawMessage
	if json.Unmarshal(body, &root) != nil || root == nil {
		if posture.managed {
			return result, recordPostureMismatch("config-version", "configuration payload is not a JSON object")
		}
		return result, ErrSourceConflict
	}
	var access map[string]json.RawMessage
	var hasValidAccessSlice bool
	if json.Unmarshal(root["access"], &access) == nil && access != nil {
		if rawKeys, exists := access["api-keys"]; exists && json.Unmarshal(rawKeys, &result.Keys) == nil && result.Keys != nil {
			hasValidAccessSlice = true
		}
	}
	// Replace only access.api-keys so benign extra access.* keys remain intact
	// for managed/adopt postures while privateProofPosture still enforces
	// len(access) == 1.
	empty := body
	if hasValidAccessSlice {
		access["api-keys"] = json.RawMessage(`[]`)
		blankedAccess, err := json.Marshal(access)
		if err != nil {
			return result, ErrSourceConflict
		}
		root["access"] = blankedAccess
		empty, _ = json.Marshal(root)
	}
	if t.h1 != nil {
		var e error
		empty, e = t.postInstallProjection(ctx, empty)
		if e != nil {
			return result, e
		}
	}
	if t.providerSeed != nil {
		seed, e := t.providerSeed()
		if e != nil || !privateProviderConfig(empty, seed, "") {
			return result, ErrSourceConflict
		}
	} else if ok, field, reason := posture.diagnose(empty); !ok {
		if posture.managed {
			return result, recordPostureMismatch(field, reason)
		}
		return result, ErrSourceConflict
	}
	if !hasValidAccessSlice {
		return result, ErrSourceConflict
	}
	// The list belongs to the destination's own strategy: a Manager-owned New
	// Managed destination starts with the install-generated key, so both canonical
	// shapes are legitimate projections; an adopted destination carries the
	// source's opaque list up to the adoption bound.
	if !posture.validKeys(result.Keys) {
		if posture.managed {
			return result, recordPostureMismatch("access.api-keys", "access.api-keys is empty or contains invalid client keys")
		}
		return result, ErrSourceConflict
	}
	code, body, err = t.request(ctx, http.MethodGet, "/v8/management/config/access/api-keys", management, nil)
	var keys []string
	if err != nil || code != 200 || json.Unmarshal(body, &keys) != nil || !slices.Equal(keys, result.Keys) {
		return result, ErrSourceConflict
	}
	if t.h1 != nil {
		v, e := t.h1.Ready(ctx, t)
		if e != nil || h1Digest(v) != h1Digest(authority) {
			return result, ErrSourceConflict
		}
		result.SourceSHA256 = v.SHA256
		result.SourceID = v.SourceID
		result.Generation = v.Generation
		result.Revision = v.Revision
		return result, nil
	}
	code, body, err = t.request(ctx, http.MethodGet, "/v8/management/config.yaml", management, nil)
	if err != nil || code != 200 {
		return result, ErrSourceConflict
	}
	h := sha256.Sum256(body)
	result.SourceSHA256 = hex.EncodeToString(h[:])
	return result, nil
}

// ValidKeySet reports whether a whole-list write of keys would be accepted by
// this destination's own posture. It is exactly the policy WriteKeySet applies
// before it sends anything, exported so the journal can refuse a step whose end
// state the destination could never hold while nothing has been attempted yet.
func (t *Transport) ValidKeySet(keys []string) bool {
	return t.postureOf().validKeys(keys)
}

// WriteKeySet is called only after a durable per-step claim and a current Host
// source/writer grant. It sends one request, never retries, and never clears Keys.
func (t *Transport) WriteKeySet(ctx context.Context, management string, keys []string) error {
	// The writer accepts exactly what the snapshot policy of this destination
	// accepts, so a list the read would refuse can never be written.
	if !t.ValidKeySet(keys) {
		return ErrSourceConflict
	}
	body, _ := json.Marshal(keys)
	code, _, err := t.request(ctx, http.MethodPut, "/v8/management/config/access/api-keys", management, body)
	if err != nil || code != 200 {
		return ErrApplyUnknown
	}
	return nil
}

// SampleKeySet observes the real CPA auth middleware, including the revoked
// credential. This is independent of the persisted management projection.
func (t *Transport) SampleKeySet(ctx context.Context, accepted, rejected []string) (bool, error) {
	return t.sampleClientModels(ctx, accepted, rejected)
}

const maxConcurrentAuthSamples = 8

const invalidClientProbePrefix = "cpamp_invalid_probe_"

func randomInvalidClientKeyProbe(exclude ...string) (string, error) {
	raw := make([]byte, 16)
	for {
		if _, err := rand.Read(raw); err != nil {
			return "", err
		}
		probe := invalidClientProbePrefix + hex.EncodeToString(raw)
		if !slices.Contains(exclude, probe) {
			return probe, nil
		}
	}
}

func (t *Transport) sampleClientModels(ctx context.Context, accepted, rejected []string) (bool, error) {
	if t == nil || t.client == nil {
		return false, ErrProofUnavailable
	}
	excluded := make([]string, 0, len(accepted)+len(rejected))
	excluded = append(excluded, accepted...)
	excluded = append(excluded, rejected...)
	invalidProbe, err := randomInvalidClientKeyProbe(excluded...)
	if err != nil {
		return false, err
	}
	for _, base := range []struct {
		key    string
		status int
	}{{"", http.StatusUnauthorized}, {invalidProbe, http.StatusUnauthorized}} {
		code, _, err := t.request(ctx, http.MethodGet, "/v1/models", base.key, nil)
		if err != nil {
			return false, err
		}
		if code != base.status {
			return false, nil
		}
	}
	type probeItem struct {
		key    string
		status int
	}
	items := make([]probeItem, 0, len(accepted)+len(rejected))
	for _, key := range accepted {
		items = append(items, probeItem{key: key, status: http.StatusOK})
	}
	for _, key := range rejected {
		items = append(items, probeItem{key: key, status: http.StatusUnauthorized})
	}
	if len(items) <= 2 {
		for _, sample := range items {
			code, _, err := t.request(ctx, http.MethodGet, "/v1/models", sample.key, nil)
			if err != nil {
				return false, err
			}
			if code != sample.status {
				return false, nil
			}
		}
		return true, nil
	}
	probeCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	workers := min(maxConcurrentAuthSamples, len(items))
	jobs := make(chan probeItem, len(items))
	for _, item := range items {
		jobs <- item
	}
	close(jobs)
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		firstErr error
		mismatch bool
	)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for sample := range jobs {
				if probeCtx.Err() != nil {
					return
				}
				code, _, err := t.request(probeCtx, http.MethodGet, "/v1/models", sample.key, nil)
				if err != nil {
					mu.Lock()
					if firstErr == nil && !mismatch {
						firstErr = err
						cancel()
					}
					mu.Unlock()
					return
				}
				if code != sample.status {
					mu.Lock()
					if !mismatch && firstErr == nil {
						mismatch = true
						cancel()
					}
					mu.Unlock()
					return
				}
			}
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if firstErr != nil {
		return false, firstErr
	}
	return !mismatch, nil
}

const postureMismatchWarnInterval = 60 * time.Second

var postureMismatchLogState struct {
	mu   sync.Mutex
	last map[string]time.Time
}

func recordPostureMismatch(field, reason string) error {
	warnPostureMismatch(field, reason)
	return &PostureMismatchError{Field: field, Reason: reason}
}

func warnPostureMismatch(field, reason string) {
	now := time.Now()
	key := field + "\x00" + reason
	postureMismatchLogState.mu.Lock()
	if postureMismatchLogState.last == nil {
		postureMismatchLogState.last = make(map[string]time.Time)
	}
	if prev, ok := postureMismatchLogState.last[key]; ok && now.Sub(prev) < postureMismatchWarnInterval {
		postureMismatchLogState.mu.Unlock()
		return
	}
	if len(postureMismatchLogState.last) >= 64 {
		for k, ts := range postureMismatchLogState.last {
			if now.Sub(ts) >= postureMismatchWarnInterval {
				delete(postureMismatchLogState.last, k)
			}
		}
		if len(postureMismatchLogState.last) >= 64 {
			clear(postureMismatchLogState.last)
		}
	}
	postureMismatchLogState.last[key] = now
	postureMismatchLogState.mu.Unlock()
	slog.Warn("cpa managed posture mismatch", "field", field, "reason", reason)
}
