package upgrade

import (
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/maintenancebundle"
	upgradeservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade"
)

const (
	maxPendingProgressLines = 16
	// maxProgressLineBytes keeps each observational line short (<= 512 bytes)
	// for best-effort single-writer Unix pipe writes after poll(POLLOUT).
	maxProgressLineBytes = 512
)

// progressHeartbeatInterval controls how often long-running upgrade CLI
// commands emit a periodic stderr heartbeat. Tests may override this seam.
var progressHeartbeatInterval = 10 * time.Second

type upgradeProgress struct {
	stderr    io.Writer
	action    string
	startTime time.Time

	mu           sync.Mutex
	stage        string
	stageStart   time.Time
	bytesDone    int64
	bytesTotal   int64
	rowsDone     int64
	rowsTotal    int64
	pendingLines []string
	finished     bool
	sinkFailed   bool

	stopOnce   sync.Once
	notify     chan struct{}
	done       chan struct{}
	writerDone chan struct{}
}

func startUpgradeProgress(stderr io.Writer, action string) *upgradeProgress {
	if stderr == nil {
		return &upgradeProgress{}
	}
	prepareProgressSink(stderr)
	now := time.Now()
	p := &upgradeProgress{
		stderr:     stderr,
		action:     action,
		startTime:  now,
		stageStart: now,
		notify:     make(chan struct{}, 1),
		done:       make(chan struct{}),
		writerDone: make(chan struct{}),
	}
	interval := progressHeartbeatInterval
	if interval <= 0 {
		interval = 10 * time.Second
	}
	go p.writerLoop(interval)
	return p
}

func (p *upgradeProgress) Reporter() upgradeservice.ProgressReporter {
	if p == nil || p.stderr == nil {
		return nil
	}
	return p.onEvent
}

// ReportStage records a stage transition when progress reporting is active and
// safely no-ops when stderr is nil.
func (p *upgradeProgress) ReportStage(stage string) {
	if p == nil || p.stderr == nil || stage == "" {
		return
	}
	p.onEvent(upgradeservice.ProgressEvent{Stage: stage})
}

// onEvent never performs blocking I/O. It updates in-memory state under p.mu
// and signals the dedicated writer goroutine via a non-blocking channel send.
func (p *upgradeProgress) onEvent(ev upgradeservice.ProgressEvent) {
	if ev.Stage == "" {
		return
	}
	p.mu.Lock()
	if p.finished {
		p.mu.Unlock()
		return
	}
	if p.stage == ev.Stage {
		p.bytesDone = ev.BytesDone
		p.bytesTotal = ev.BytesTotal
		p.rowsDone = ev.RowsDone
		p.rowsTotal = ev.RowsTotal
		p.mu.Unlock()
		return
	}
	now := time.Now()
	if p.stage != "" {
		stageElapsed := formatProgressDuration(now.Sub(p.stageStart))
		p.enqueueLocked(fmt.Sprintf("[Upgrade] %s completed in %s\n", progressStageLabel(p.stage), stageElapsed))
	}
	p.stage = ev.Stage
	p.stageStart = now
	p.bytesDone = ev.BytesDone
	p.bytesTotal = ev.BytesTotal
	p.rowsDone = ev.RowsDone
	p.rowsTotal = ev.RowsTotal
	p.enqueueLocked(fmt.Sprintf("[Upgrade] %s...\n", progressStageLabel(ev.Stage)))
	p.mu.Unlock()
	p.signalWriter()
}

func (p *upgradeProgress) enqueueLocked(line string) {
	line = capProgressLine(line)
	if len(p.pendingLines) >= maxPendingProgressLines {
		copy(p.pendingLines, p.pendingLines[1:])
		p.pendingLines[len(p.pendingLines)-1] = line
		return
	}
	p.pendingLines = append(p.pendingLines, line)
}

func capProgressLine(line string) string {
	if len(line) <= maxProgressLineBytes {
		return line
	}
	return line[:maxProgressLineBytes-1] + "\n"
}

func (p *upgradeProgress) signalWriter() {
	select {
	case p.notify <- struct{}{}:
	default:
	}
}

func (p *upgradeProgress) writerLoop(interval time.Duration) {
	defer close(p.writerDone)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-p.done:
			p.drainPending()
			return
		case <-p.notify:
			p.drainPending()
		case now := <-ticker.C:
			p.drainPending()
			line := p.buildHeartbeatLine(now)
			if line != "" {
				p.writeLine(line)
			}
		}
	}
}

func (p *upgradeProgress) drainPending() {
	for {
		p.mu.Lock()
		if len(p.pendingLines) == 0 {
			p.mu.Unlock()
			return
		}
		lines := p.pendingLines
		p.pendingLines = nil
		p.mu.Unlock()
		for _, line := range lines {
			if !p.writeLine(line) {
				return
			}
		}
	}
}

func (p *upgradeProgress) buildHeartbeatLine(now time.Time) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.finished {
		return ""
	}
	label := progressStageLabel(p.stage)
	if label == "" {
		label = p.actionLabel()
	}
	stageElapsed := formatProgressDuration(now.Sub(p.stageStart))
	totalElapsed := formatProgressDuration(now.Sub(p.startTime))
	bytesDone := p.bytesDone
	bytesTotal := p.bytesTotal
	rowsDone := p.rowsDone
	rowsTotal := p.rowsTotal

	var metric string
	switch {
	case rowsDone > 0 && rowsTotal > 0 && rowsDone <= rowsTotal:
		pct := float64(rowsDone) * 100 / float64(rowsTotal)
		metric = fmt.Sprintf(": %d / %d rows (%.1f%%)", rowsDone, rowsTotal, pct)
	case rowsDone > 0:
		metric = fmt.Sprintf(": %d rows processed", rowsDone)
	case bytesDone > 0 && bytesTotal > 0 && bytesDone <= bytesTotal:
		pct := float64(bytesDone) * 100 / float64(bytesTotal)
		metric = fmt.Sprintf(": %s / %s (%.1f%%)", formatProgressBytes(bytesDone), formatProgressBytes(bytesTotal), pct)
	case bytesDone > 0:
		metric = fmt.Sprintf(": %s processed", formatProgressBytes(bytesDone))
	}
	return capProgressLine(fmt.Sprintf("[Upgrade] %s%s · stage %s · total %s\n", label, metric, stageElapsed, totalElapsed))
}

func (p *upgradeProgress) writeLine(line string) bool {
	if p.sinkFailed {
		return false
	}
	if !progressSinkWritable(p.stderr) {
		return false
	}
	if _, err := io.WriteString(p.stderr, line); err != nil {
		p.sinkFailed = true
		return false
	}
	return true
}

func (p *upgradeProgress) Finish(err error) {
	if p == nil || p.stderr == nil {
		return
	}
	p.stopOnce.Do(func() {
		p.mu.Lock()
		p.finished = true
		now := time.Now()
		totalElapsed := formatProgressDuration(now.Sub(p.startTime))
		if p.stage != "" {
			stageElapsed := formatProgressDuration(now.Sub(p.stageStart))
			if err == nil {
				p.enqueueLocked(fmt.Sprintf("[Upgrade] %s completed in %s (total %s)\n", progressStageLabel(p.stage), stageElapsed, totalElapsed))
			} else {
				p.enqueueLocked(fmt.Sprintf("[Upgrade] %s stopped after %s (total %s)\n", progressStageLabel(p.stage), stageElapsed, totalElapsed))
			}
		}
		p.mu.Unlock()
		close(p.done)
		<-p.writerDone
	})
}

func (p *upgradeProgress) Close() {
	p.Finish(nil)
}

func (p *upgradeProgress) actionLabel() string {
	switch p.action {
	case "preflight":
		return "Running upgrade preflight"
	case "run":
		return "Running upgrade copy-in"
	case "reconcile":
		return "Reconciling upgraded database"
	default:
		return "Running upgrade step"
	}
}

func progressStageLabel(stage string) string {
	switch stage {
	case upgradeservice.StagePreflightFingerprint:
		return "Preflight: fingerprinting source data"
	case upgradeservice.StagePreflightSnapshot:
		return "Preflight: creating source snapshot"
	case upgradeservice.StagePreflightVerifySource:
		return "Preflight: verifying source stability"
	case upgradeservice.StagePreflightSchema:
		return "Preflight: checking source schema and integrity"
	case upgradeservice.StagePreflightParity:
		return "Preflight: checking historical parity"
	case upgradeservice.StageCopyInFingerprint:
		return "Copy-in: fingerprinting source data"
	case upgradeservice.StageCopyInValidateSource:
		return "Copy-in: validating source compatibility"
	case upgradeservice.StageCopyInSnapshot:
		return "Copy-in: snapshotting source database"
	case upgradeservice.StageCopyInSchema:
		return "Copy-in: checking source schema and integrity"
	case upgradeservice.StageCopyInInspectDeferred:
		return "Copy-in: inspecting deferred history window"
	case upgradeservice.StageCopyInBackup:
		return "Copy-in: preparing backup bundle"
	case upgradeservice.StageCopyInThinBackup:
		return "Copy-in: creating thin reference backup"
	case upgradeservice.StageCopyInRestore:
		return "Copy-in: restoring backup into target staging"
	case upgradeservice.StageCopyInCopyHotEvents:
		return "Copy-in: copying recent hot usage events"
	case upgradeservice.StageCopyInVerifySource:
		return "Copy-in: verifying source unchanged"
	case upgradeservice.StageCopyInValidateStaged:
		return "Copy-in: validating staged database compatibility"
	case upgradeservice.StageCopyInMigrate:
		return "Copy-in: migrating database schema"
	case upgradeservice.StageCopyInPublish:
		return "Copy-in: publishing target database"
	case upgradeservice.StageReconcilePrepare:
		return "Reconcile: checking copied v2 database stage"
	case upgradeservice.StageReconcileVerifyBackup:
		return "Reconcile: verifying backup bundle"
	case upgradeservice.StageReconcileFingerprint:
		return "Reconcile: fingerprinting source data"
	case upgradeservice.StageReconcileReadTarget:
		return "Reconcile: reading copied v2 database"
	case upgradeservice.StageReconcileCompareSource:
		return "Reconcile: comparing source and v2 databases"
	case upgradeservice.StageReconcileVerifySource:
		return "Reconcile: verifying source unchanged"
	case upgradeservice.StageReconcileRecord:
		return "Reconcile: recording reconciliation evidence"
	case maintenancebundle.StageBackupInspect:
		return "Backup: inspecting source files"
	case maintenancebundle.StageBackupValidate:
		return "Backup: validating source recoverability"
	case maintenancebundle.StageBackupCopy:
		return "Backup: copying source files into bundle"
	case maintenancebundle.StageBackupVerifySource:
		return "Backup: verifying source files unchanged"
	case maintenancebundle.StageBackupVerifyStaged:
		return "Backup: verifying staged bundle files"
	case maintenancebundle.StageBackupPublish:
		return "Backup: publishing verified backup bundle"
	case maintenancebundle.StageBundleVerify:
		return "Verifying backup bundle integrity"
	case maintenancebundle.StageRestoreVerify:
		return "Restore: verifying backup bundle"
	case maintenancebundle.StageRestoreValidate:
		return "Restore: validating backup recoverability"
	case maintenancebundle.StageRestoreCopy:
		return "Restore: copying backup into target staging"
	case maintenancebundle.StageRestoreVerifyStaged:
		return "Restore: verifying staged target files"
	case maintenancebundle.StageRestorePublish:
		return "Restore: publishing target staging files"
	default:
		return stage
	}
}

func formatProgressBytes(b int64) string {
	const (
		kib = 1024
		mib = 1024 * kib
		gib = 1024 * mib
	)
	switch {
	case b >= gib:
		return fmt.Sprintf("%.2f GiB", float64(b)/float64(gib))
	case b >= mib:
		return fmt.Sprintf("%.1f MiB", float64(b)/float64(mib))
	case b >= kib:
		return fmt.Sprintf("%.1f KiB", float64(b)/float64(kib))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func formatProgressDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	secs := int64(d.Round(time.Second) / time.Second)
	if secs < 60 {
		return fmt.Sprintf("%ds", secs)
	}
	mins := secs / 60
	rem := secs % 60
	if mins < 60 {
		return fmt.Sprintf("%dm%02ds", mins, rem)
	}
	hours := mins / 60
	remMins := mins % 60
	return fmt.Sprintf("%dh%02dm%02ds", hours, remMins, rem)
}
