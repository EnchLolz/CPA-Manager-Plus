package upgrade

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	upgradeservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade"
)

// TestOwnershipGuardNeverRunsForHelpOrRefusals is the CLI arming contract from
// review finding P1-3, in two halves:
//
//   - --help and an unknown subcommand never reach a target, so the guard cannot
//     be armed for them;
//   - a subcommand that refuses before its target is in hand (here a --target that
//     is a relative path into a missing directory) leaves stderr free of any
//     ownership warning, because the warning is only produced once a target was
//     reached.
//
// Below the guard's root-only gate a non-root process cannot observe a repair, so
// this test asserts the observable contract: no ownership line is written for a
// run that never reached a target.
func TestOwnershipGuardNeverRunsForHelpOrRefusals(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the ownership guard is a Linux-only repair")
	}
	t.Setenv("CPAMP_UPGRADE_MANAGER_UID", "")
	t.Setenv("CPAMP_UPGRADE_MANAGER_GID", "")

	missing := filepath.Join(t.TempDir(), "absent-target")
	for _, args := range [][]string{
		{"verify", "--help"},
		{"external-connect", "--help"},
		{"rollback", "--help"},
		{"run", "--help"},
		{"cpa-import", "--help"},
		{"migrate", "--help"},
		{"not-a-subcommand"},
		{"verify", "--legacy", missing, "--target", missing},
		{"external-connect", "--cpa-base-url", "http://127.0.0.1:1", "--management-key-file", filepath.Join(missing, "key"), "--target", missing},
	} {
		name := strings.Join(args, "_")
		name = strings.ReplaceAll(name, string(filepath.Separator), "_")
		t.Run(name, func(t *testing.T) {
			var stdout, stderr strings.Builder
			_ = Run(context.Background(), args, &stdout, &stderr)
			if strings.Contains(stderr.String(), "restore target ownership") {
				t.Fatalf("Run(%v) armed the ownership guard before it reached a target: %s", args, stderr.String())
			}
			if strings.Contains(stdout.String(), "restore target ownership") {
				t.Fatalf("Run(%v) wrote an ownership repair line to stdout: %s", args, stdout.String())
			}
		})
	}
}

// TestOwnershipGuardOutcomeJoinsRepairFailureWithThePrimaryError pins the defer
// contract that P1-3 requires: a repair failure is a surfaced error that is
// joined with the command's own result, not swallowed by a bare `defer`.
func TestOwnershipGuardOutcomeJoinsRepairFailureWithThePrimaryError(t *testing.T) {
	primary := upgradeservice.CodedError(upgradeservice.UpgradeErrorStoreLocked, "primary refusal", nil)
	repair := errors.New("restore target ownership for /data: simulated failure")

	var got error = primary
	deferOwnershipRepair(&got, nil, func() error { return repair })
	if !errors.Is(got, repair) {
		t.Fatalf("repair failure was swallowed: %v", got)
	}
	if !errors.Is(got, upgradeservice.ErrStoreLocked) {
		t.Fatalf("joined error lost the primary typed failure: %v", got)
	}
	if code, ok := upgradeservice.UpgradeErrorCodeOf(got); !ok || code != upgradeservice.UpgradeErrorStoreLocked {
		t.Fatalf("joined error code = %q/%t, want %q so the exit table still reads the primary", code, ok, upgradeservice.UpgradeErrorStoreLocked)
	}

	var clean error
	var stderr strings.Builder
	deferOwnershipRepair(&clean, &stderr, func() error { return repair })
	if !errors.Is(clean, repair) {
		t.Fatalf("a clean run with a failed repair reported success: %v", clean)
	}
	if !strings.Contains(stderr.String(), "simulated failure") {
		t.Fatalf("repair failure was not written to the command's stderr: %q", stderr.String())
	}

	var unchanged error
	deferOwnershipRepair(&unchanged, nil, func() error { return nil })
	if unchanged != nil {
		t.Fatalf("a successful repair changed the result: %v", unchanged)
	}
}
