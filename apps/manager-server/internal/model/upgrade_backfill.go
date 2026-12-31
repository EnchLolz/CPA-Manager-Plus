package model

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// UpgradeHistoryMode selects how usage_events history is copied during a v1->v2
// upgrade cutover.
type UpgradeHistoryMode string

const (
	// UpgradeHistoryModeFull copies the complete legacy database synchronously
	// during cutover using the self-contained maintenance bundle flow.
	UpgradeHistoryModeFull UpgradeHistoryMode = "full"
	// UpgradeHistoryModeDeferred copies only the recent hot window synchronously
	// during cutover and backfills older usage_events asynchronously afterwards.
	UpgradeHistoryModeDeferred UpgradeHistoryMode = "deferred"
)

// Valid reports whether m is a supported upgrade history mode.
func (m UpgradeHistoryMode) Valid() bool {
	return m == UpgradeHistoryModeFull || m == UpgradeHistoryModeDeferred
}

// Effective returns the normalized mode, defaulting an unset value to full.
func (m UpgradeHistoryMode) Effective() UpgradeHistoryMode {
	if strings.TrimSpace(string(m)) == "" {
		return UpgradeHistoryModeFull
	}
	return m
}

// ParseUpgradeHistoryMode parses a CLI/config history mode string. An empty
// value defaults to UpgradeHistoryModeFull.
func ParseUpgradeHistoryMode(raw string) (UpgradeHistoryMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(UpgradeHistoryModeFull):
		return UpgradeHistoryModeFull, nil
	case string(UpgradeHistoryModeDeferred):
		return UpgradeHistoryModeDeferred, nil
	default:
		return "", fmt.Errorf("unsupported upgrade history mode %q (expected %q or %q)",
			raw, UpgradeHistoryModeFull, UpgradeHistoryModeDeferred)
	}
}

// UpgradeBackfillStatus tracks the lifecycle of deferred historical backfill
// after a deferred cutover.
type UpgradeBackfillStatus string

const (
	UpgradeBackfillStatusPending   UpgradeBackfillStatus = "pending"
	UpgradeBackfillStatusRunning   UpgradeBackfillStatus = "running"
	UpgradeBackfillStatusPaused    UpgradeBackfillStatus = "paused"
	UpgradeBackfillStatusVerifying UpgradeBackfillStatus = "verifying"
	UpgradeBackfillStatusCompleted UpgradeBackfillStatus = "completed"
	UpgradeBackfillStatusFailed    UpgradeBackfillStatus = "failed"
)

// Valid reports whether s is one of the persisted backfill statuses.
func (s UpgradeBackfillStatus) Valid() bool {
	switch s {
	case UpgradeBackfillStatusPending,
		UpgradeBackfillStatusRunning,
		UpgradeBackfillStatusPaused,
		UpgradeBackfillStatusVerifying,
		UpgradeBackfillStatusCompleted,
		UpgradeBackfillStatusFailed:
		return true
	default:
		return false
	}
}

// IsTerminal reports whether the background backfill worker has stopped making
// automatic progress (completed or permanently failed).
func (s UpgradeBackfillStatus) IsTerminal() bool {
	return s == UpgradeBackfillStatusCompleted || s == UpgradeBackfillStatusFailed
}

// IsPending reports whether historical backfill has not yet completed and
// operations that depend on complete history (such as usage archiving or source
// mount removal) must wait.
func (s UpgradeBackfillStatus) IsPending() bool {
	return s.Valid() && s != UpgradeBackfillStatusCompleted
}

// UpgradeHistoricalBackfill is the persisted singleton state (id = 1) of a
// deferred historical usage_events backfill from the preserved 1.x source DB.
type UpgradeHistoricalBackfill struct {
	Status                 UpgradeBackfillStatus `json:"status"`
	SourcePath             string                `json:"sourcePath"`
	SourceDBSHA256         string                `json:"sourceDbSha256"`
	SourceFingerprint      string                `json:"sourceFingerprint"`
	HotWindowMS            int64                 `json:"hotWindowMs"`
	HotCutoffTimestampMS   int64                 `json:"hotCutoffTimestampMs"`
	SourceMinEventID       int64                 `json:"sourceMinEventId"`
	SourceMaxEventID       int64                 `json:"sourceMaxEventId"`
	CursorSourceEventID    int64                 `json:"cursorSourceEventId"`
	TotalSourceEvents      int64                 `json:"totalSourceEvents"`
	HotCopiedEvents        int64                 `json:"hotCopiedEvents"`
	BackfilledEvents       int64                 `json:"backfilledEvents"`
	SkippedDuplicateEvents int64                 `json:"skippedDuplicateEvents"`
	FailedAttempts         int                   `json:"failedAttempts"`
	LastError              string                `json:"lastError,omitempty"`
	StartedAtMS            *int64                `json:"startedAtMs,omitempty"`
	UpdatedAtMS            int64                 `json:"updatedAtMs"`
	CompletedAtMS          *int64                `json:"completedAtMs,omitempty"`
	VerifiedAtMS           *int64                `json:"verifiedAtMs,omitempty"`
}

// Validate checks internal invariants before persisting a backfill record.
func (b UpgradeHistoricalBackfill) Validate() error {
	if !b.Status.Valid() {
		return fmt.Errorf("upgrade historical backfill status %q is not supported", b.Status)
	}
	if strings.TrimSpace(b.SourcePath) == "" {
		return errors.New("upgrade historical backfill sourcePath is required")
	}
	if strings.TrimSpace(b.SourceDBSHA256) == "" {
		return errors.New("upgrade historical backfill sourceDbSha256 is required")
	}
	if strings.TrimSpace(b.SourceFingerprint) == "" {
		return errors.New("upgrade historical backfill sourceFingerprint is required")
	}
	if b.HotWindowMS < 0 || b.HotCutoffTimestampMS < 0 {
		return errors.New("upgrade historical backfill hot window timestamps must not be negative")
	}
	if b.SourceMinEventID < 0 || b.SourceMaxEventID < 0 || b.CursorSourceEventID < 0 {
		return errors.New("upgrade historical backfill event IDs must not be negative")
	}
	if b.SourceMaxEventID > 0 && b.SourceMinEventID > b.SourceMaxEventID {
		return errors.New("upgrade historical backfill sourceMinEventId exceeds sourceMaxEventId")
	}
	if b.SourceMaxEventID > 0 && b.CursorSourceEventID > b.SourceMaxEventID {
		return errors.New("upgrade historical backfill cursorSourceEventId exceeds sourceMaxEventId")
	}
	if b.TotalSourceEvents < 0 || b.HotCopiedEvents < 0 || b.BackfilledEvents < 0 || b.SkippedDuplicateEvents < 0 {
		return errors.New("upgrade historical backfill event counts must not be negative")
	}
	if b.FailedAttempts < 0 {
		return errors.New("upgrade historical backfill failedAttempts must not be negative")
	}
	if b.UpdatedAtMS < 0 {
		return errors.New("upgrade historical backfill updatedAtMs must not be negative")
	}
	if b.StartedAtMS != nil && *b.StartedAtMS < 0 {
		return errors.New("upgrade historical backfill startedAtMs must not be negative")
	}
	if b.CompletedAtMS != nil && *b.CompletedAtMS < 0 {
		return errors.New("upgrade historical backfill completedAtMs must not be negative")
	}
	if b.VerifiedAtMS != nil && *b.VerifiedAtMS < 0 {
		return errors.New("upgrade historical backfill verifiedAtMs must not be negative")
	}
	if b.Status == UpgradeBackfillStatusCompleted {
		if b.CompletedAtMS == nil || *b.CompletedAtMS <= 0 || b.VerifiedAtMS == nil || *b.VerifiedAtMS <= 0 {
			return errors.New("completed upgrade historical backfill requires positive completedAtMs and verifiedAtMs")
		}
	}
	return nil
}

// HistoricalBackfillStatusView is the public status projection of deferred
// historical backfill progress (omitting host filesystem paths).
type HistoricalBackfillStatusView struct {
	Status               UpgradeBackfillStatus `json:"status"`
	TotalEvents          int64                 `json:"totalEvents"`
	HotCopiedEvents      int64                 `json:"hotCopiedEvents"`
	CopiedEvents         int64                 `json:"copiedEvents"`
	SkippedDuplicates    int64                 `json:"skippedDuplicates"`
	Percent              float64               `json:"percent"`
	HotCutoffTimestampMS int64                 `json:"hotCutoffTimestampMs"`
	StartedAtMS          *int64                `json:"startedAtMs,omitempty"`
	UpdatedAtMS          int64                 `json:"updatedAtMs"`
	CompletedAtMS        *int64                `json:"completedAtMs,omitempty"`
	VerifiedAtMS         *int64                `json:"verifiedAtMs,omitempty"`
	LastError            string                `json:"lastError,omitempty"`
	CanRemoveSourceMount bool                  `json:"canRemoveSourceMount"`
}

// ToStatusView projects the persisted backfill record into its external status
// representation.
func (b UpgradeHistoricalBackfill) ToStatusView() HistoricalBackfillStatusView {
	copiedEvents := max(b.HotCopiedEvents+b.BackfilledEvents, 0)
	if b.TotalSourceEvents > 0 && copiedEvents > b.TotalSourceEvents {
		copiedEvents = b.TotalSourceEvents
	}
	var percent float64
	switch {
	case b.Status == UpgradeBackfillStatusCompleted:
		percent = 100
	case b.TotalSourceEvents <= 0:
		percent = 0
	case copiedEvents >= b.TotalSourceEvents:
		percent = 99.9
	default:
		percent = math.Round(float64(copiedEvents)*1000/float64(b.TotalSourceEvents)) / 10
		if percent > 99.9 {
			percent = 99.9
		}
	}
	canRemove := b.Status == UpgradeBackfillStatusCompleted &&
		b.VerifiedAtMS != nil && *b.VerifiedAtMS > 0
	return HistoricalBackfillStatusView{
		Status:               b.Status,
		TotalEvents:          b.TotalSourceEvents,
		HotCopiedEvents:      b.HotCopiedEvents,
		CopiedEvents:         copiedEvents,
		SkippedDuplicates:    b.SkippedDuplicateEvents,
		Percent:              percent,
		HotCutoffTimestampMS: b.HotCutoffTimestampMS,
		StartedAtMS:          cloneInt64Ptr(b.StartedAtMS),
		UpdatedAtMS:          b.UpdatedAtMS,
		CompletedAtMS:        cloneInt64Ptr(b.CompletedAtMS),
		VerifiedAtMS:         cloneInt64Ptr(b.VerifiedAtMS),
		LastError:            redactBackfillLastError(b.LastError, b.SourcePath),
		CanRemoveSourceMount: canRemove,
	}
}

func cloneInt64Ptr(v *int64) *int64 {
	if v == nil {
		return nil
	}
	cp := *v
	return &cp
}

var (
	unixHostPathPattern    = regexp.MustCompile(`(^|[\s'"(=:\[,;])/(?:[^\s'"<>|:,;)\]/]+/)+[^\s'"<>|:,;)\]]*`)
	windowsHostPathPattern = regexp.MustCompile(`(^|[\s'"(=:\[,;])[A-Za-z]:[\\/][^\s'"<>|:,;)\]]+`)
)

func redactBackfillLastError(lastErr, sourcePath string) string {
	redacted := strings.TrimSpace(lastErr)
	if redacted == "" {
		return ""
	}
	if src := strings.TrimSpace(sourcePath); src != "" {
		cleaned := filepath.Clean(src)
		candidates := make([]string, 0, 6)
		addCandidate := func(p string) {
			if p == "" || p == "." || p == "/" || p == string(filepath.Separator) {
				return
			}
			if vol := filepath.VolumeName(p); vol != "" && (p == vol || p == vol+string(filepath.Separator) || p == vol+"/") {
				return
			}
			for _, existing := range candidates {
				if existing == p {
					return
				}
			}
			candidates = append(candidates, p)
		}
		addCandidate(src)
		addCandidate(cleaned)
		addCandidate(filepath.ToSlash(src))
		addCandidate(filepath.ToSlash(cleaned))
		dir := filepath.Dir(cleaned)
		addCandidate(dir)
		addCandidate(filepath.ToSlash(dir))
		sort.Slice(candidates, func(i, j int) bool {
			return len(candidates[i]) > len(candidates[j])
		})
		for _, candidate := range candidates {
			redacted = strings.ReplaceAll(redacted, candidate, "<source>")
		}
	}
	redacted = windowsHostPathPattern.ReplaceAllString(redacted, "${1}<source>")
	redacted = unixHostPathPattern.ReplaceAllString(redacted, "${1}<source>")
	return redacted
}
