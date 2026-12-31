package upgradewizard

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	upgradeservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade"
)

const (
	preservedStatusCacheEntries = 16
	preservedStatusFlightLimit  = 4
)

var (
	openPreservedStatusSnapshot = upgradeservice.OpenSnapshot
	defaultPreservedStatusCache = newPreservedStatusSnapshotCache()
	errStatusSnapshotAborted    = errors.New("preserved status snapshot read did not complete")
)

func (h *Handler) statusTimeout() time.Duration {
	if h != nil && h.StatusTimeout > 0 {
		return h.StatusTimeout
	}
	return upgradeservice.CredentialVerifyMaxBudget
}

// Caveat: metadata-keyed snapshot caching relies on device, inode, size,
// mtimeNS, and kernel ctime. On filesystems with coarse timestamp granularity,
// a same-size in-place rewrite landing within the same clock tick shares
// identical stat metadata; that coarse-tick window is an accepted boundary of
// stat-based cache reuse (filesystems lacking ctime altogether are marked
// uncacheable and skip persistent cache entries).
func (id preservedDatabaseIdentity) cacheKey(databasePath string) string {
	member := func(m preservedMemberIdentity) string {
		if !m.present {
			return "absent"
		}
		return fmt.Sprintf("%d:%d:%d:%d:%s", m.device, m.inode, m.size, m.modifiedNS, m.changeStamp)
	}
	resolved := strings.TrimSpace(databasePath)
	if abs, err := filepath.Abs(resolved); err == nil {
		resolved = abs
	}
	if eval, err := filepath.EvalSymlinks(resolved); err == nil {
		resolved = eval
	}
	return resolved + "@" + member(id.database) + "|" + member(id.wal) + "|" + member(id.shm) + "|" + member(id.journal)
}

type recordedStatusOverlay struct {
	recorded       bool
	usedSnapshot   bool
	evidence       string
	stage          string
	stageKnown     bool
	nextAction     string
	targetMode     string
	domainsDone    []string
	sourceKind     string
	sourceVersion  string
	reconciliation reconciliationDocument
	manualItems    []string
	errorCode      string
	errorDetail    string
	routing        *upgradeRoutingDocument
	accessInfo     *upgradeAccessInfoDocument
	updatedAtMS    int64
}

func cloneSlicePreservingEmpty[T any](in []T) []T {
	if in == nil {
		return nil
	}
	out := make([]T, len(in))
	copy(out, in)
	return out
}

func cloneRoutingDocument(in *upgradeRoutingDocument) *upgradeRoutingDocument {
	if in == nil {
		return nil
	}
	copied := *in
	return &copied
}

func cloneAccessInfoDocument(in *upgradeAccessInfoDocument) *upgradeAccessInfoDocument {
	if in == nil {
		return nil
	}
	copied := *in
	copied.Protocols = cloneSlicePreservingEmpty(in.Protocols)
	return &copied
}

func extractRecordedStatusOverlay(loaded statusDocument, recorded bool, usedSnapshot bool) recordedStatusOverlay {
	if !recorded {
		return recordedStatusOverlay{
			recorded:     false,
			usedSnapshot: usedSnapshot,
		}
	}
	return recordedStatusOverlay{
		recorded:      true,
		usedSnapshot:  usedSnapshot,
		evidence:      loaded.Evidence,
		stage:         loaded.Stage,
		stageKnown:    loaded.StageKnown,
		nextAction:    loaded.NextAction,
		targetMode:    loaded.TargetMode,
		domainsDone:   cloneSlicePreservingEmpty(loaded.DomainsDone),
		sourceKind:    loaded.SourceKind,
		sourceVersion: loaded.SourceVersion,
		reconciliation: reconciliationDocument{
			HasParityGaps: loaded.Reconciliation.HasParityGaps,
			MismatchDays:  cloneSlicePreservingEmpty(loaded.Reconciliation.MismatchDays),
		},
		manualItems: cloneSlicePreservingEmpty(loaded.ManualItems),
		errorCode:   loaded.ErrorCode,
		errorDetail: loaded.ErrorDetail,
		routing:     cloneRoutingDocument(loaded.Routing),
		accessInfo:  cloneAccessInfoDocument(loaded.AccessInfo),
		updatedAtMS: loaded.UpdatedAtMS,
	}
}

func (o recordedStatusOverlay) applyTo(document statusDocument) statusDocument {
	if !o.recorded {
		return document
	}
	document.Recorded = true
	document.Evidence = o.evidence
	document.Stage = o.stage
	document.StageKnown = o.stageKnown
	document.NextAction = o.nextAction
	document.TargetMode = o.targetMode
	document.DomainsDone = cloneSlicePreservingEmpty(o.domainsDone)
	document.SourceKind = o.sourceKind
	document.SourceVersion = o.sourceVersion
	document.Reconciliation = reconciliationDocument{
		HasParityGaps: o.reconciliation.HasParityGaps,
		MismatchDays:  cloneSlicePreservingEmpty(o.reconciliation.MismatchDays),
	}
	document.ManualItems = cloneSlicePreservingEmpty(o.manualItems)
	document.ErrorCode = o.errorCode
	document.ErrorDetail = o.errorDetail
	document.Routing = cloneRoutingDocument(o.routing)
	document.AccessInfo = cloneAccessInfoDocument(o.accessInfo)
	document.UpdatedAtMS = o.updatedAtMS
	return document
}

type preservedStatusFlight struct {
	done    chan struct{}
	overlay recordedStatusOverlay
	err     error
}

func (f *preservedStatusFlight) wait(ctx context.Context) (recordedStatusOverlay, error) {
	select {
	case <-f.done:
		if f.err == nil {
			if err := ctx.Err(); err != nil {
				return recordedStatusOverlay{}, err
			}
		}
		return f.overlay, f.err
	case <-ctx.Done():
		return recordedStatusOverlay{}, ctx.Err()
	}
}

type preservedStatusSnapshotCache struct {
	mu      sync.Mutex
	entries map[string]recordedStatusOverlay
	order   []string
	flights map[string]*preservedStatusFlight
	slots   chan struct{}
}

func newPreservedStatusSnapshotCache() *preservedStatusSnapshotCache {
	return &preservedStatusSnapshotCache{
		entries: map[string]recordedStatusOverlay{},
		flights: map[string]*preservedStatusFlight{},
		slots:   make(chan struct{}, preservedStatusFlightLimit),
	}
}

type statusFlightBudgetKey struct{}

func withStatusFlightBudget(ctx context.Context, budget time.Duration) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if budget <= 0 {
		return ctx
	}
	return context.WithValue(ctx, statusFlightBudgetKey{}, budget)
}

func statusFlightBudget(ctx context.Context) time.Duration {
	if ctx != nil {
		if configured, ok := ctx.Value(statusFlightBudgetKey{}).(time.Duration); ok && configured > 0 {
			return configured
		}
	}
	return upgradeservice.CredentialVerifyMaxBudget
}

func (c *preservedStatusSnapshotCache) lookup(
	ctx context.Context,
	key string,
	revalidate func() bool,
) (recordedStatusOverlay, bool, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return recordedStatusOverlay{}, false, err
		}
	}
	c.mu.Lock()
	overlay, hit := c.entries[key]
	c.mu.Unlock()
	if !hit {
		return recordedStatusOverlay{}, false, nil
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return recordedStatusOverlay{}, false, err
		}
	}
	if revalidate != nil && !revalidate() {
		c.forget(key)
		return recordedStatusOverlay{}, false, nil
	}
	return overlay, true, nil
}

func (c *preservedStatusSnapshotCache) read(
	ctx context.Context,
	key string,
	cacheable bool,
	revalidate func() bool,
	run func(flightCtx context.Context) (recordedStatusOverlay, bool, error),
) (recordedStatusOverlay, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return recordedStatusOverlay{}, err
	}
	c.mu.Lock()
	if overlay, hit := c.entries[key]; hit {
		c.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return recordedStatusOverlay{}, err
		}
		if revalidate != nil && !revalidate() {
			c.forget(key)
		} else {
			return overlay, nil
		}
	} else if flight, running := c.flights[key]; running {
		c.mu.Unlock()
		return flight.wait(ctx)
	} else {
		c.mu.Unlock()
	}

	select {
	case c.slots <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-c.slots
			return recordedStatusOverlay{}, err
		}
	case <-ctx.Done():
		return recordedStatusOverlay{}, ctx.Err()
	}

	c.mu.Lock()
	if overlay, hit := c.entries[key]; hit {
		c.mu.Unlock()
		if err := ctx.Err(); err != nil {
			<-c.slots
			return recordedStatusOverlay{}, err
		}
		if revalidate != nil && !revalidate() {
			c.forget(key)
			c.mu.Lock()
		} else {
			<-c.slots
			return overlay, nil
		}
	}
	if flight, running := c.flights[key]; running {
		c.mu.Unlock()
		<-c.slots
		return flight.wait(ctx)
	}
	flight := &preservedStatusFlight{done: make(chan struct{})}
	c.flights[key] = flight
	c.mu.Unlock()

	flightBudget := statusFlightBudget(ctx)
	if !cacheable {
		if deadline, ok := ctx.Deadline(); ok {
			if rem := time.Until(deadline); rem < flightBudget {
				flightBudget = max(rem, time.Nanosecond)
			}
		}
	}
	baseCtx := context.WithoutCancel(ctx)
	go c.runFlight(baseCtx, flightBudget, key, cacheable, flight, run)
	return flight.wait(ctx)
}

func (c *preservedStatusSnapshotCache) runFlight(
	baseCtx context.Context,
	budget time.Duration,
	key string,
	cacheable bool,
	flight *preservedStatusFlight,
	run func(flightCtx context.Context) (recordedStatusOverlay, bool, error),
) {
	var (
		overlay   recordedStatusOverlay
		canCache  bool
		err       error
		completed bool
	)
	defer func() {
		if recovered := recover(); recovered != nil {
			completed = false
			err = errStatusSnapshotAborted
		}
		c.mu.Lock()
		flight.overlay = overlay
		flight.err = err
		if !completed {
			flight.overlay = recordedStatusOverlay{}
			flight.err = errStatusSnapshotAborted
		} else if err == nil && cacheable && canCache {
			c.rememberLocked(key, overlay)
		}
		delete(c.flights, key)
		c.mu.Unlock()
		close(flight.done)
		<-c.slots
	}()
	flightCtx, cancel := context.WithTimeout(baseCtx, budget)
	defer cancel()
	overlay, canCache, err = run(flightCtx)
	completed = true
}

func (c *preservedStatusSnapshotCache) rememberLocked(key string, overlay recordedStatusOverlay) {
	if _, exists := c.entries[key]; exists {
		c.entries[key] = overlay
		return
	}
	c.entries[key] = overlay
	c.order = append(c.order, key)
	if len(c.order) > preservedStatusCacheEntries {
		oldest := c.order[0]
		c.order = c.order[1:]
		delete(c.entries, oldest)
	}
}

func (c *preservedStatusSnapshotCache) forget(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[key]; !exists {
		return
	}
	delete(c.entries, key)
	for i, existing := range c.order {
		if existing == key {
			c.order = append(c.order[:i], c.order[i+1:]...)
			break
		}
	}
}
