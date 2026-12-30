package maintenancebundle

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
)

func TestWithProgressReportsStagesMonotonicBytesAndStandaloneVerify(t *testing.T) {
	source, _, lock := fixture(t)
	outRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bundleDir := filepath.Join(outRoot, "bundle")
	restoreDir := filepath.Join(outRoot, "restored")

	var (
		mu       sync.Mutex
		stages   []string
		lastDone = map[string]int64{}
		maxBy    = map[string]int64{}
		totBy    = map[string]int64{}
	)
	record := func(ev ProgressEvent) {
		mu.Lock()
		defer mu.Unlock()
		if len(stages) == 0 || stages[len(stages)-1] != ev.Stage {
			stages = append(stages, ev.Stage)
			lastDone[ev.Stage] = 0
		}
		if ev.BytesDone < lastDone[ev.Stage] {
			t.Errorf("stage %s bytesDone regressed: %d -> %d", ev.Stage, lastDone[ev.Stage], ev.BytesDone)
		}
		lastDone[ev.Stage] = ev.BytesDone
		if ev.BytesTotal > 0 && ev.BytesDone > ev.BytesTotal {
			t.Errorf("stage %s bytesDone=%d exceeded bytesTotal=%d", ev.Stage, ev.BytesDone, ev.BytesTotal)
		}
		if ev.BytesDone > maxBy[ev.Stage] {
			maxBy[ev.Stage] = ev.BytesDone
		}
		if ev.BytesTotal > totBy[ev.Stage] {
			totBy[ev.Stage] = ev.BytesTotal
		}
	}

	ctx := WithProgress(context.Background(), record)
	manifest, err := CreateWithScratch(ctx, source, bundleDir, lock, "")
	if err != nil {
		t.Fatalf("CreateWithScratch: %v", err)
	}
	// Standalone Verify on the same progress context must enter StageBundleVerify
	// rather than inheriting StageBackupPublish.
	if _, err := Verify(ctx, bundleDir); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if _, err := RestoreNewWithScratch(ctx, bundleDir, restoreDir, ""); err != nil {
		t.Fatalf("RestoreNewWithScratch: %v", err)
	}

	wantStages := []string{
		StageBackupInspect,
		StageBackupValidate,
		StageBackupCopy,
		StageBackupVerifySource,
		StageBackupVerifyStaged,
		StageBackupPublish,
		StageBundleVerify,
		StageRestoreVerify,
		StageRestoreValidate,
		StageRestoreCopy,
		StageRestoreVerifyStaged,
		StageRestorePublish,
	}
	seen := make(map[string]bool, len(stages))
	for _, s := range stages {
		seen[s] = true
	}
	for _, want := range wantStages {
		if !seen[want] {
			t.Fatalf("missing progress stage %q in observed sequence %v", want, stages)
		}
	}
	expectedBytes := manifestTotalBytes(manifest)
	if expectedBytes <= 0 {
		t.Fatalf("expected positive manifest total bytes, got %d", expectedBytes)
	}
	for _, singlePassStage := range []string{
		StageBackupCopy,
		StageBackupVerifySource,
		StageBackupVerifyStaged,
		StageBundleVerify,
		StageRestoreCopy,
		StageRestoreVerifyStaged,
	} {
		if maxBy[singlePassStage] != expectedBytes {
			t.Fatalf("stage %s bytesDone=%d, want exact manifest total %d", singlePassStage, maxBy[singlePassStage], expectedBytes)
		}
		if totBy[singlePassStage] != expectedBytes {
			t.Fatalf("stage %s bytesTotal=%d, want %d", singlePassStage, totBy[singlePassStage], expectedBytes)
		}
	}
}
