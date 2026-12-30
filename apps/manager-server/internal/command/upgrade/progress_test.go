package upgrade

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	bootstrap "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/bootstrap"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	upgradeservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade"
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestUpgradeProgressHeartbeatAndCleanShutdown(t *testing.T) {
	prev := progressHeartbeatInterval
	progressHeartbeatInterval = 15 * time.Millisecond
	t.Cleanup(func() { progressHeartbeatInterval = prev })

	stderr := &lockedBuffer{}
	p := startUpgradeProgress(stderr, "run")
	rep := p.Reporter()

	rep(upgradeservice.ProgressEvent{
		Stage:      upgradeservice.StageCopyInBackup,
		BytesDone:  0,
		BytesTotal: 10 * 1024 * 1024,
	})
	rep(upgradeservice.ProgressEvent{
		Stage:      upgradeservice.StageCopyInBackup,
		BytesDone:  5 * 1024 * 1024,
		BytesTotal: 10 * 1024 * 1024,
	})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(stderr.String(), "50.0%") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(stderr.String(), "50.0%") {
		t.Fatalf("expected periodic heartbeat with 50.0%% on stderr, got:\n%s", stderr.String())
	}

	rep(upgradeservice.ProgressEvent{
		Stage:     upgradeservice.StageCopyInCopyHotEvents,
		RowsDone:  250,
		RowsTotal: 1000,
	})
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(stderr.String(), "250 / 1000 rows (25.0%)") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(stderr.String(), "250 / 1000 rows (25.0%)") {
		t.Fatalf("expected row-based heartbeat on stderr, got:\n%s", stderr.String())
	}

	p.Finish(nil)
	snapshotAfterFinish := stderr.String()
	// Late events or waiting past multiple heartbeat intervals must not write after Finish.
	rep(upgradeservice.ProgressEvent{Stage: upgradeservice.StageCopyInPublish})
	time.Sleep(50 * time.Millisecond)
	if got := stderr.String(); got != snapshotAfterFinish {
		t.Fatalf("expected zero stderr writes after Finish; before=%q after=%q", snapshotAfterFinish, got)
	}
	if strings.Contains(snapshotAfterFinish, "\r") {
		t.Fatalf("progress lines must use plain newlines without CR: %q", snapshotAfterFinish)
	}
}

func TestUpgradeProgressFullUnixPipeDoesNotBlockOrMutateStderr(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix pipe poll test only runs on Unix")
	}
	prevInterval := progressHeartbeatInterval
	progressHeartbeatInterval = 10 * time.Millisecond
	t.Cleanup(func() { progressHeartbeatInterval = prevInterval })

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer func() { _ = r.Close() }()
	defer func() { _ = w.Close() }()

	// Fill the real OS pipe buffer until poll(POLLOUT) reports full, without
	// ever mutating w's flags or deadlines.
	chunk := bytes.Repeat([]byte("x"), 512)
	filled := 0
	for filled < 16*1024*1024 && progressSinkWritable(w) {
		n, writeErr := w.Write(chunk)
		if writeErr != nil {
			t.Fatalf("fill pipe: %v", writeErr)
		}
		filled += n
	}
	if progressSinkWritable(w) {
		t.Fatal("failed to fill OS pipe buffer to non-writable state")
	}

	legacyRoot := readySource(t)
	targetRoot := filepath.Join(t.TempDir(), "v2-target")
	var stdout bytes.Buffer

	done := make(chan error, 1)
	go func() {
		done <- Run(context.Background(), []string{
			"preflight",
			"--legacy", legacyRoot,
			"--target-dir", targetRoot,
			"--source-version", bootstrap.PlannedDirectRelease,
			"--json",
		}, &stdout, w)
	}()

	select {
	case runErr := <-done:
		if runErr != nil {
			t.Fatalf("preflight under full stderr pipe failed: %v", runErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("preflight wedged on full stderr pipe")
	}

	var report upgradeservice.Report
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("stdout JSON corrupted under full stderr pipe: %v\nstdout=%s", err, stdout.String())
	}
	if !report.Ready {
		t.Fatalf("expected ready=true, got %+v", report)
	}

	// Source lock must be released immediately on return.
	lock, err := processlock.AcquireExistingReadOnly(upgradeservice.SourceDatabasePath(legacyRoot))
	if err != nil {
		t.Fatalf("source lock remained held after preflight returned with full stderr pipe: %v", err)
	}
	_ = lock.Close()

	// Drain the pipe and confirm: (1) no detached post-return progress writes
	// occurred; (2) w remains cleanly writable for subsequent error reporting
	// with no lingering write deadline.
	drained := make([]byte, filled)
	if _, err := io.ReadFull(r, drained); err != nil {
		t.Fatalf("drain pipe: %v", err)
	}
	const sentinel = "subsequent-diagnostic\n"
	if _, err := io.WriteString(w, sentinel); err != nil {
		t.Fatalf("shared stderr became unwritable after Finish: %v", err)
	}
	_ = w.Close()
	rest, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read remaining pipe: %v", err)
	}
	if string(rest) != sentinel {
		t.Fatalf("unexpected post-return stderr output: got %q, want %q", string(rest), sentinel)
	}
}

func TestUpgradeCLIJSONStdoutCleanWithStderrProgressAndNilStderr(t *testing.T) {
	prev := progressHeartbeatInterval
	progressHeartbeatInterval = 20 * time.Millisecond
	t.Cleanup(func() { progressHeartbeatInterval = prev })

	legacyRoot := copyReadyRunSource(t)
	targetRoot, bundleDir := reconcileRoots(t)

	// 1. preflight --json
	code, out, errOut := run(t, "preflight", "--legacy", legacyRoot, "--target-dir", targetRoot, "--bundle", bundleDir, "--source-version", bootstrap.PlannedDirectRelease, "--json")
	if code != 0 {
		t.Fatalf("preflight exit=%d, want 0; stderr=%s", code, errOut)
	}
	var preflightReport upgradeservice.Report
	if err := json.Unmarshal([]byte(out), &preflightReport); err != nil {
		t.Fatalf("preflight --json stdout is not pure JSON: %v\nstdout=%s", err, out)
	}
	if !preflightReport.Ready {
		t.Fatalf("preflight ready=false: %+v", preflightReport)
	}
	if !strings.Contains(errOut, "[Upgrade]") {
		t.Fatalf("expected [Upgrade] stage progress on stderr during preflight, got:\n%s", errOut)
	}

	// 2. run --json
	code, out, errOut = run(t, "run", "--legacy", legacyRoot, "--target", targetRoot, "--bundle", bundleDir, "--source-version", bootstrap.PlannedDirectRelease, "--json")
	if code != 0 {
		t.Fatalf("run exit=%d, want 0; stderr=%s", code, errOut)
	}
	var runResp runOutput
	if err := json.Unmarshal([]byte(out), &runResp); err != nil {
		t.Fatalf("run --json stdout is not pure JSON: %v\nstdout=%s", err, out)
	}
	if runResp.Result == nil || runResp.Result.Stage == "" {
		t.Fatalf("run result missing: %+v", runResp)
	}
	if !strings.Contains(errOut, "[Upgrade] Backup: copying source files into bundle") {
		t.Fatalf("expected maintenancebundle progress stages on stderr during run, got:\n%s", errOut)
	}

	// 3. reconcile --json with nil stderr must not panic.
	var nilStderrOut bytes.Buffer
	if err := Run(context.Background(), []string{
		"reconcile", "--legacy", legacyRoot, "--target", targetRoot, "--bundle", bundleDir, "--source-version", bootstrap.PlannedDirectRelease, "--json",
	}, &nilStderrOut, nil); err != nil {
		t.Fatalf("reconcile with nil stderr failed: %v", err)
	}
	var recNilResp reconcileOutput
	if err := json.Unmarshal(nilStderrOut.Bytes(), &recNilResp); err != nil {
		t.Fatalf("reconcile nil-stderr stdout is not pure JSON: %v\nstdout=%s", err, nilStderrOut.String())
	}
	if recNilResp.Preflight == nil || !recNilResp.Preflight.Ready || recNilResp.Report == nil || !recNilResp.Report.Recorded {
		t.Fatalf("reconcile nil-stderr report not recorded: %+v", recNilResp)
	}

	// 4. reconcile --json with stderr emits pre-gate progress stage and pure JSON stdout.
	code, out, errOut = run(t, "reconcile", "--legacy", legacyRoot, "--target", targetRoot, "--bundle", bundleDir, "--source-version", bootstrap.PlannedDirectRelease, "--json")
	if code != 0 {
		t.Fatalf("reconcile exit=%d, want 0; stderr=%s", code, errOut)
	}
	var recResp reconcileOutput
	if err := json.Unmarshal([]byte(out), &recResp); err != nil {
		t.Fatalf("reconcile --json stdout is not pure JSON: %v\nstdout=%s", err, out)
	}
	if !strings.Contains(errOut, "[Upgrade] Reconcile: checking copied v2 database stage") {
		t.Fatalf("expected pre-gate Reconcile progress stage on stderr, got:\n%s", errOut)
	}
}

func TestUpgradeProgressClosedStderrFD2DoesNotSIGPIPE(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("SIGPIPE fd 2 test only runs on Unix")
	}
	if os.Getenv("CPAMP_TEST_CLOSED_FD2_CHILD") == "1" {
		legacyRoot := os.Getenv("CPAMP_TEST_LEGACY_ROOT")
		targetRoot := os.Getenv("CPAMP_TEST_TARGET_ROOT")
		progressHeartbeatInterval = 5 * time.Millisecond
		err := Run(context.Background(), []string{
			"preflight",
			"--legacy", legacyRoot,
			"--target-dir", targetRoot,
			"--source-version", bootstrap.PlannedDirectRelease,
			"--json",
		}, os.Stdout, os.Stderr)
		if err != nil {
			os.Exit(ExitCode(err))
		}
		os.Exit(0)
	}

	legacyRoot := readySource(t)
	targetRoot := filepath.Join(t.TempDir(), "v2-target")
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	// Close the read end immediately so child fd 2 is a broken pipe (EPIPE / SIGPIPE).
	_ = r.Close()
	defer func() { _ = w.Close() }()

	cmd := exec.Command(os.Args[0], "-test.run=^TestUpgradeProgressClosedStderrFD2DoesNotSIGPIPE$")
	cmd.Env = append(os.Environ(),
		"CPAMP_TEST_CLOSED_FD2_CHILD=1",
		"CPAMP_TEST_LEGACY_ROOT="+legacyRoot,
		"CPAMP_TEST_TARGET_ROOT="+targetRoot,
	)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = w

	if err := cmd.Run(); err != nil {
		t.Fatalf("child with broken stderr fd 2 failed (possible SIGPIPE): %v\nstdout=%s", err, stdout.String())
	}
	var report upgradeservice.Report
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("child stdout JSON corrupted with broken fd 2: %v\nstdout=%s", err, stdout.String())
	}
	if !report.Ready {
		t.Fatalf("expected ready=true, got %+v", report)
	}
	// Source lock must be released cleanly by child process.
	lock, err := processlock.AcquireExistingReadOnly(upgradeservice.SourceDatabasePath(legacyRoot))
	if err != nil {
		t.Fatalf("source lock held after broken-fd2 child exited: %v", err)
	}
	_ = lock.Close()
}

type failingWriter struct {
	mu    sync.Mutex
	calls int
}

func (f *failingWriter) Write(_ []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return 0, io.ErrClosedPipe
}

func (f *failingWriter) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func TestUpgradeProgressLatchesOnFirstSinkWriteError(t *testing.T) {
	prev := progressHeartbeatInterval
	progressHeartbeatInterval = 10 * time.Millisecond
	t.Cleanup(func() { progressHeartbeatInterval = prev })

	sink := &failingWriter{}
	p := startUpgradeProgress(sink, "run")
	rep := p.Reporter()
	rep(upgradeservice.ProgressEvent{Stage: upgradeservice.StageCopyInFingerprint})
	rep(upgradeservice.ProgressEvent{Stage: upgradeservice.StageCopyInBackup})
	time.Sleep(40 * time.Millisecond)
	rep(upgradeservice.ProgressEvent{Stage: upgradeservice.StageCopyInPublish})
	p.Finish(nil)

	if got := sink.Calls(); got != 1 {
		t.Fatalf("expected sinkFailed latch to stop after 1 failing write, got %d calls", got)
	}
}
