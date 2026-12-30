package upgrade

import (
	"context"
	"sync/atomic"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/maintenancebundle"
)

// Progress stage identifiers reported by Preflight, CopyIn, and Reconcile.
const (
	StagePreflightFingerprint  = "preflight_fingerprint"
	StagePreflightSnapshot     = "preflight_snapshot"
	StagePreflightVerifySource = "preflight_verify_source"
	StagePreflightSchema       = "preflight_schema"
	StagePreflightParity       = "preflight_parity"

	StageCopyInFingerprint     = "copyin_fingerprint"
	StageCopyInValidateSource  = "copyin_validate_source"
	StageCopyInSnapshot        = "copyin_snapshot"
	StageCopyInSchema          = "copyin_schema"
	StageCopyInInspectDeferred = "copyin_inspect_deferred"
	StageCopyInBackup          = "copyin_backup"
	StageCopyInThinBackup      = "copyin_thin_backup"
	StageCopyInRestore         = "copyin_restore"
	StageCopyInCopyHotEvents   = "copyin_copy_hot_events"
	StageCopyInVerifySource    = "copyin_verify_source"
	StageCopyInValidateStaged  = "copyin_validate_staged"
	StageCopyInMigrate         = "copyin_migrate"
	StageCopyInPublish         = "copyin_publish"

	StageReconcilePrepare       = "reconcile_prepare"
	StageReconcileVerifyBackup  = "reconcile_verify_backup"
	StageReconcileFingerprint   = "reconcile_fingerprint"
	StageReconcileReadTarget    = "reconcile_read_target"
	StageReconcileCompareSource = "reconcile_compare_source"
	StageReconcileVerifySource  = "reconcile_verify_source"
	StageReconcileRecord        = "reconcile_record"
)

// ProgressEvent reports observational stage, byte, or row progress during an
// offline upgrade operation.
type ProgressEvent struct {
	Stage      string
	BytesDone  int64
	BytesTotal int64
	RowsDone   int64
	RowsTotal  int64
}

// ProgressReporter receives optional observational progress updates.
type ProgressReporter func(ProgressEvent)

type byteProgressKey struct{}

type byteProgressTracker struct {
	reporter   ProgressReporter
	stage      string
	bytesDone  atomic.Int64
	bytesTotal int64
}

func reportProgress(reporter ProgressReporter, ev ProgressEvent) {
	if reporter == nil {
		return
	}
	reporter(ev)
}

func reportProgressStage(reporter ProgressReporter, stage string) {
	if reporter == nil {
		return
	}
	reporter(ProgressEvent{Stage: stage})
}

func withByteProgress(ctx context.Context, reporter ProgressReporter, stage string, totalBytes int64) context.Context {
	if reporter == nil {
		return ctx
	}
	reporter(ProgressEvent{Stage: stage, BytesTotal: totalBytes})
	return context.WithValue(ctx, byteProgressKey{}, &byteProgressTracker{
		reporter:   reporter,
		stage:      stage,
		bytesTotal: totalBytes,
	})
}

func byteProgressFromContext(ctx context.Context) *byteProgressTracker {
	if ctx == nil {
		return nil
	}
	tracker, _ := ctx.Value(byteProgressKey{}).(*byteProgressTracker)
	return tracker
}

func (p *byteProgressTracker) addBytes(n int64) {
	if p == nil || p.reporter == nil || n <= 0 {
		return
	}
	done := p.bytesDone.Add(n)
	p.reporter(ProgressEvent{
		Stage:      p.stage,
		BytesDone:  done,
		BytesTotal: p.bytesTotal,
	})
}

func withBundleProgress(ctx context.Context, reporter ProgressReporter) context.Context {
	if reporter == nil {
		return ctx
	}
	return maintenancebundle.WithProgress(ctx, func(ev maintenancebundle.ProgressEvent) {
		reporter(ProgressEvent{
			Stage:      ev.Stage,
			BytesDone:  ev.BytesDone,
			BytesTotal: ev.BytesTotal,
		})
	})
}
