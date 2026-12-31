package upgrade

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	bootstrap "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/bootstrap"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	upgradeservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade"
)

func handoffRunArgs(source, target string) []string {
	return []string{"run", "--json", "--legacy", source, "--target", target, "--source-version", bootstrap.PlannedDirectRelease}
}

type handoffProgressSink struct {
	mu      sync.Mutex
	output  bytes.Buffer
	onWrite func(string)
}

func (s *handoffProgressSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onWrite(string(p))
	return s.output.Write(p)
}

func TestRunHandoffKeepsExclusiveSourceFenceAndSkipsEntryWork(t *testing.T) {
	for _, tc := range []struct {
		name string
		wal  bool
		mode model.UpgradeHistoryMode
	}{
		{"full-WAL-free", false, model.UpgradeHistoryModeFull},
		{"full-with-WAL", true, model.UpgradeHistoryModeFull},
		{"deferred-WAL-clean", false, model.UpgradeHistoryModeDeferred},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source, target := copyReadyRunSource(t), canonicalFixtureRoot(t)
			if tc.wal {
				startLiveWalWriter(t, source)
			}
			sourceDB := upgradeservice.SourceDatabasePath(source)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			// Wait for early preflight labels to be drained before copy-in adds
			// more: the progress writer intentionally bounds its pending queue.
			schemaReported := make(chan struct{})
			markSchema := sync.OnceFunc(func() { close(schemaReported) })
			stderr := &handoffProgressSink{onWrite: func(line string) {
				if strings.Contains(line, "Preflight: checking source schema and integrity") {
					markSchema()
				}
			}}
			oldProbe, oldHandoff := availableBytesForCLI, afterRunPreflight
			t.Cleanup(func() { availableBytesForCLI, afterRunPreflight = oldProbe, oldHandoff })
			var probed, crossed bool
			availableBytesForCLI = func(string) (int64, error) {
				probed = true
				for _, acquire := range []func(string) (*processlock.Lock, error){processlock.AcquireExistingShared, processlock.AcquireExistingReadOnly} {
					lock, err := acquire(sourceDB)
					if !errors.Is(err, processlock.ErrLocked) {
						_ = lock.Close()
						return 0, fmt.Errorf("source fence did not exclude another reader or writer during preflight: %v", err)
					}
				}
				select {
				case <-schemaReported:
					return 1 << 40, nil
				case <-ctx.Done():
					return 0, ctx.Err()
				}
			}
			afterRunPreflight = func() {
				crossed = true
				if err := processlock.ProbeExisting(sourceDB); !errors.Is(err, processlock.ErrLocked) {
					t.Errorf("source fence was not held at the preflight-to-copy-in handoff: %v", err)
				}
			}
			var stdout bytes.Buffer
			args := append(handoffRunArgs(source, target), "--history-mode", string(tc.mode))
			err := Run(ctx, args, &stdout, stderr)
			progress := stderr.output.String()
			if exit := ExitCode(err); exit != 0 || !probed || !crossed {
				t.Fatalf("run exit=%d (err=%v), preflight probe=%t, handoff probe=%t; stdout=%s stderr=%s", exit, err, probed, crossed, &stdout, progress)
			}
			requireReleasedSourceFence(t, sourceDB)
			var output runOutput
			if err := json.Unmarshal(stdout.Bytes(), &output); err != nil || output.Preflight == nil || !output.Preflight.Ready ||
				output.Result == nil || output.Result.Stage != model.UpgradeStageCopyIn || output.Next == "" {
				t.Fatalf("run JSON did not include ready preflight, committed copy-in, and next step: %s (decode err=%v)", &stdout, err)
			}
			for _, label := range []string{"Preflight: fingerprinting source data", "Preflight: checking source schema and integrity", "Copy-in: verifying source unchanged"} {
				if !strings.Contains(progress, label) {
					t.Errorf("stderr is missing stage %q:\n%s", label, progress)
				}
			}
			for _, label := range []string{"Copy-in: fingerprinting source data", "Copy-in: validating source compatibility", "Copy-in: checking source schema and integrity"} {
				if strings.Contains(progress, label) {
					t.Errorf("stderr includes repeated stage %q:\n%s", label, progress)
				}
			}
		})
	}
}

func TestRunHandoffBlockedReportsAndSourceFenceCleanup(t *testing.T) {
	for _, tc := range []struct{ name, code string }{
		{"busy source", upgradeservice.CodeSourceBusy},
		{"missing marker", upgradeservice.CodeSourceLockUnavailable},
		{"preflight blocks under held fence", upgradeservice.CodeDiskInsufficient},
		{"copy-in error under held fence", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source, target := copyReadyRunSource(t), canonicalFixtureRoot(t)
			sourceDB := upgradeservice.SourceDatabasePath(source)
			oldProbe := availableBytesForCLI
			t.Cleanup(func() { availableBytesForCLI = oldProbe })
			availableBytesForCLI = func(string) (int64, error) { return 1 << 40, nil }
			var externalHolder *processlock.Lock
			switch tc.code {
			case upgradeservice.CodeSourceBusy:
				lock, err := processlock.AcquireExisting(sourceDB)
				if err != nil {
					t.Fatal(err)
				}
				externalHolder = lock
				defer externalHolder.Close()
			case upgradeservice.CodeSourceLockUnavailable:
				if err := os.Remove(upgradeservice.LockFilePath(sourceDB)); err != nil {
					t.Fatal(err)
				}
			case upgradeservice.CodeDiskInsufficient:
				availableBytesForCLI = func(string) (int64, error) {
					if err := processlock.ProbeExisting(sourceDB); !errors.Is(err, processlock.ErrLocked) {
						t.Errorf("source not held during blocked preflight: %v", err)
					}
					return 0, nil
				}
			case "":
				held, err := processlock.Acquire(upgradeservice.TargetDatabasePath(target))
				if err != nil {
					t.Fatal(err)
				}
				defer held.Close()
			}
			err, stdout, stderr := runError(t, handoffRunArgs(source, target)...)
			if exit := ExitCode(err); exit != 1 {
				t.Fatalf("run exit=%d (err=%v), want 1; stdout=%s stderr=%s", exit, err, stdout, stderr)
			}
			if tc.code == "" {
				if !errors.Is(err, upgradeservice.ErrV2Running) || stdout != "" {
					t.Fatalf("copy-in failure changed CLI output: err=%v stdout=%s", err, stdout)
				}
			} else {
				var output runOutput
				if err := json.Unmarshal([]byte(stdout), &output); err != nil || output.Preflight == nil || output.Preflight.Ready ||
					!slices.Contains(output.Preflight.Blocked, tc.code) || output.Result != nil {
					t.Fatalf("expected a structured blocked preflight (%s) without a copy-in result: %s (decode err=%v)", tc.code, stdout, err)
				}
			}
			if _, err := os.Lstat(upgradeservice.TargetDatabasePath(target)); !os.IsNotExist(err) {
				t.Fatalf("failed run published a target database: %v", err)
			}
			if externalHolder != nil {
				if err := externalHolder.Validate(); err != nil {
					t.Fatalf("run lost external owner's fence: %v", err)
				}
				if err := externalHolder.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if tc.code == upgradeservice.CodeSourceLockUnavailable {
				if err := processlock.ProbeExisting(sourceDB); !errors.Is(err, processlock.ErrNoExistingLock) {
					t.Fatalf("failed run created the missing source marker: %v", err)
				}
			} else {
				requireReleasedSourceFence(t, sourceDB)
			}
		})
	}
}

func TestConcurrentCLIPreflightsShareSourceFence(t *testing.T) {
	source := readySource(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	entered, release := make(chan struct{}, 2), make(chan struct{})
	releaseOnce := sync.OnceFunc(func() { close(release) })
	oldProbe := availableBytesForCLI
	t.Cleanup(func() { availableBytesForCLI = oldProbe })
	var calls atomic.Int32
	availableBytesForCLI = func(string) (int64, error) {
		if calls.Add(1) <= 2 {
			entered <- struct{}{}
			<-release
		}
		return 1 << 40, nil
	}
	type outcome struct {
		err            error
		stdout, stderr string
	}
	results := make(chan outcome, 2)
	var workers sync.WaitGroup
	defer func() { releaseOnce(); workers.Wait() }()
	for range 2 {
		target := t.TempDir()
		workers.Go(func() {
			var stdout, stderr bytes.Buffer
			err := Run(ctx, []string{"preflight", "--json", "--legacy", source, "--target-dir", target}, &stdout, &stderr)
			results <- outcome{err, stdout.String(), stderr.String()}
		})
	}
	for range 2 {
		select {
		case <-entered:
		case result := <-results:
			t.Fatalf("CLI preflight returned before both readers held the lock: %+v", result)
		case <-ctx.Done():
			t.Fatal("concurrent CLI preflights failed to reach the disk-probe barrier")
		}
	}
	releaseOnce()
	workers.Wait()
	for range 2 {
		result := <-results
		var report upgradeservice.Report
		if err := json.Unmarshal([]byte(result.stdout), &report); err != nil || !report.Ready || ExitCode(result.err) != 0 {
			t.Fatalf("concurrent preflight did not report ready: %+v (decode err=%v)", result, err)
		}
	}
	requireReleasedSourceFence(t, upgradeservice.SourceDatabasePath(source))
}

func TestRunHandoffFailsClosedOnOutOfBandMutationBetweenPreflightAndCopyIn(t *testing.T) {
	source, target := copyReadyRunSource(t), canonicalFixtureRoot(t)
	sourceDB := upgradeservice.SourceDatabasePath(source)
	oldHandoff := afterRunPreflight
	t.Cleanup(func() { afterRunPreflight = oldHandoff })
	afterRunPreflight = func() {
		if err := os.WriteFile(filepath.Join(source, "out-of-band-mutation"), []byte("mutated"), 0o600); err != nil {
			t.Errorf("mutate source after preflight: %v", err)
		}
	}
	err, _, stderr := runError(t, handoffRunArgs(source, target)...)
	if exit := ExitCode(err); exit != 2 {
		t.Fatalf("run exit=%d (err=%v), want 2; stderr=%s", exit, err, stderr)
	}
	if code, ok := upgradeservice.UpgradeErrorCodeOf(err); !ok || code != upgradeservice.UpgradeErrorSourceChanged {
		t.Fatalf("error = %v (code=%q/%t), want %s", err, code, ok, upgradeservice.UpgradeErrorSourceChanged)
	}
	if _, statErr := os.Lstat(upgradeservice.TargetDatabasePath(target)); !os.IsNotExist(statErr) {
		t.Fatalf("target database should not exist after out-of-band source drift: %v", statErr)
	}
	requireReleasedSourceFence(t, sourceDB)
}

func TestRunHandoffPreservesTypedRefusalWhenSourceLockMarkerDisappears(t *testing.T) {
	source, target := copyReadyRunSource(t), canonicalFixtureRoot(t)
	sourceDB := upgradeservice.SourceDatabasePath(source)
	oldHandoff := afterRunPreflight
	t.Cleanup(func() { afterRunPreflight = oldHandoff })
	afterRunPreflight = func() {
		if err := os.Remove(upgradeservice.LockFilePath(sourceDB)); err != nil {
			t.Errorf("remove source lock marker at handoff: %v", err)
		}
	}
	err, _, stderr := runError(t, handoffRunArgs(source, target)...)
	if exit := ExitCode(err); exit != 1 {
		t.Fatalf("run exit=%d (err=%v), want 1; stderr=%s", exit, err, stderr)
	}
	if code, ok := upgradeservice.UpgradeErrorCodeOf(err); !ok || code != upgradeservice.UpgradeErrorCode(upgradeservice.CodeSourceLockUnavailable) {
		t.Fatalf("error = %v (code=%q/%t), want %s", err, code, ok, upgradeservice.CodeSourceLockUnavailable)
	}
	if _, statErr := os.Lstat(upgradeservice.TargetDatabasePath(target)); !os.IsNotExist(statErr) {
		t.Fatalf("target database should not exist after marker loss at handoff: %v", statErr)
	}
}

func requireReleasedSourceFence(t *testing.T, sourceDB string) {
	t.Helper()
	lock, err := processlock.AcquireExistingReadOnly(sourceDB)
	if err != nil {
		t.Fatalf("source fence not released after command return: %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
}
