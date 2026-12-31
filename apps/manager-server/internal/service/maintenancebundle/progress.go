package maintenancebundle

import (
	"context"
	"sync"
	"sync/atomic"
)

// Progress stage identifiers emitted during long-running bundle operations.
const (
	StageBackupInspect       = "backup_inspect"
	StageBackupValidate      = "backup_validate"
	StageBackupCopy          = "backup_copy"
	StageBackupVerifySource  = "backup_verify_source"
	StageBackupVerifyStaged  = "backup_verify_staged"
	StageBackupPublish       = "backup_publish"
	StageBundleVerify        = "bundle_verify"
	StageRestoreVerify       = "restore_verify"
	StageRestoreValidate     = "restore_validate"
	StageRestoreCopy         = "restore_copy"
	StageRestoreVerifyStaged = "restore_verify_staged"
	StageRestorePublish      = "restore_publish"
)

// ProgressEvent describes current progress inside a maintenancebundle operation.
// Values are observational only and never affect integrity decisions.
type ProgressEvent struct {
	Stage      string
	BytesDone  int64
	BytesTotal int64
}

// ProgressFunc receives optional observational progress updates.
type ProgressFunc func(ProgressEvent)

type progressKey struct{}
type nestedVerifyKey struct{}

type progressTracker struct {
	fn         ProgressFunc
	mu         sync.RWMutex
	stage      string
	bytesDone  atomic.Int64
	bytesTotal atomic.Int64
}

// WithProgress attaches an optional progress callback to ctx for maintenancebundle
// operations. Passing a nil callback returns ctx unchanged.
func WithProgress(ctx context.Context, fn ProgressFunc) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, progressKey{}, &progressTracker{fn: fn})
}

func withNestedVerify(ctx context.Context) context.Context {
	if ctx == nil {
		return nil
	}
	return context.WithValue(ctx, nestedVerifyKey{}, true)
}

func isNestedVerify(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(nestedVerifyKey{}).(bool)
	return v
}

func progressFromContext(ctx context.Context) *progressTracker {
	if ctx == nil {
		return nil
	}
	tracker, _ := ctx.Value(progressKey{}).(*progressTracker)
	return tracker
}

func (p *progressTracker) setStage(stage string, totalBytes int64) {
	if p == nil || p.fn == nil {
		return
	}
	p.mu.Lock()
	p.stage = stage
	p.bytesDone.Store(0)
	p.bytesTotal.Store(totalBytes)
	p.mu.Unlock()
	p.fn(ProgressEvent{
		Stage:      stage,
		BytesDone:  0,
		BytesTotal: totalBytes,
	})
}

func (p *progressTracker) updateTotalIfZero(totalBytes int64) {
	if p == nil || p.fn == nil || totalBytes <= 0 {
		return
	}
	p.mu.Lock()
	if p.stage != "" && p.bytesTotal.Load() == 0 {
		p.bytesTotal.Store(totalBytes)
		curStage := p.stage
		done := p.bytesDone.Load()
		p.mu.Unlock()
		p.fn(ProgressEvent{
			Stage:      curStage,
			BytesDone:  done,
			BytesTotal: totalBytes,
		})
		return
	}
	p.mu.Unlock()
}

func (p *progressTracker) addBytes(n int64) {
	if p == nil || p.fn == nil || n <= 0 {
		return
	}
	done := p.bytesDone.Add(n)
	total := p.bytesTotal.Load()
	p.mu.RLock()
	stage := p.stage
	p.mu.RUnlock()
	if stage == "" {
		return
	}
	p.fn(ProgressEvent{
		Stage:      stage,
		BytesDone:  done,
		BytesTotal: total,
	})
}

func setProgressStage(ctx context.Context, stage string, totalBytes int64) {
	progressFromContext(ctx).setStage(stage, totalBytes)
}

func setVerifyProgressStage(ctx context.Context, totalBytes int64) {
	tracker := progressFromContext(ctx)
	if tracker == nil {
		return
	}
	if isNestedVerify(ctx) {
		tracker.mu.RLock()
		cur := tracker.stage
		tracker.mu.RUnlock()
		if cur == StageRestoreVerify {
			tracker.updateTotalIfZero(totalBytes)
		}
		return
	}
	tracker.setStage(StageBundleVerify, totalBytes)
}

func manifestTotalBytes(m Manifest) int64 {
	var total int64
	for _, entry := range m.Entries {
		if entry.Present && !entry.Directory && entry.Size > 0 {
			total += entry.Size
		}
	}
	return total
}
