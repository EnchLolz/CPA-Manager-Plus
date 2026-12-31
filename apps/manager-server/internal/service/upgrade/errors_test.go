package upgrade

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
)

func TestClassifyTargetLockErrorDistinguishesContentionFromFilesystemFaults(t *testing.T) {
	prevLogger := lockDiagnosticLogger
	lockDiagnosticLogger = func(string, ...any) {}
	t.Cleanup(func() { lockDiagnosticLogger = prevLogger })

	cases := []struct {
		name              string
		err               error
		lockedCode        UpgradeErrorCode
		wantCode          UpgradeErrorCode
		wantSentinel      error
		wantWrapped       error
		wantSubstring     string
		forbidSubstrings  []string
	}{
		{
			name:          "real lock contention uses store_locked",
			err:           fmt.Errorf("acquire: %w", processlock.ErrLocked),
			lockedCode:    UpgradeErrorStoreLocked,
			wantCode:      UpgradeErrorStoreLocked,
			wantSentinel:  ErrStoreLocked,
			wantWrapped:   processlock.ErrLocked,
			wantSubstring: "stop Manager Server",
		},
		{
			name:          "real lock contention respects target_locked caller code",
			err:           processlock.ErrLocked,
			lockedCode:    UpgradeErrorTargetLocked,
			wantCode:      UpgradeErrorTargetLocked,
			wantSentinel:  ErrTargetLocked,
			wantWrapped:   processlock.ErrLocked,
			wantSubstring: "v2 data-root lock",
		},
		{
			name:             "permission denied is never misreported as held lock",
			err:              fmt.Errorf("open lock: %w", syscall.EACCES),
			lockedCode:       UpgradeErrorStoreLocked,
			wantCode:         UpgradeErrorStorePermissionDenied,
			wantSentinel:     ErrStorePermissionDenied,
			wantWrapped:      os.ErrPermission,
			wantSubstring:    "not held by another process",
			forbidSubstrings: []string{"stop Manager Server", "stop the v2 stack"},
		},
		{
			name:             "EPERM is classified as permission denied",
			err:              fmt.Errorf("chmod lock: %w", syscall.EPERM),
			lockedCode:       UpgradeErrorTargetLocked,
			wantCode:         UpgradeErrorStorePermissionDenied,
			wantSentinel:     ErrStorePermissionDenied,
			wantWrapped:      os.ErrPermission,
			wantSubstring:    "ownership and permissions",
			forbidSubstrings: []string{"stop Manager Server"},
		},
		{
			name:             "invalid lock file reports store_lock_invalid",
			err:              fmt.Errorf("open lock: %w", processlock.ErrInvalidLockFile),
			lockedCode:       UpgradeErrorStoreLocked,
			wantCode:         UpgradeErrorStoreLockInvalid,
			wantSentinel:     ErrStoreLockInvalid,
			wantWrapped:      processlock.ErrInvalidLockFile,
			wantSubstring:    "file-identity validation",
			forbidSubstrings: []string{"stop Manager Server"},
		},
		{
			name:             "hard-linked lock reports store_lock_invalid",
			err:              processlock.ErrHardLinked,
			lockedCode:       UpgradeErrorStoreLocked,
			wantCode:         UpgradeErrorStoreLockInvalid,
			wantSentinel:     ErrStoreLockInvalid,
			wantWrapped:      processlock.ErrHardLinked,
			wantSubstring:    "hardlink",
			forbidSubstrings: []string{"stop Manager Server"},
		},
		{
			name:             "read-only filesystem reports store_lock_failed",
			err:              fmt.Errorf("open lock: %w", syscall.EROFS),
			lockedCode:       UpgradeErrorStoreLocked,
			wantCode:         UpgradeErrorStoreLockFailed,
			wantSentinel:     ErrStoreLockFailed,
			wantWrapped:      syscall.EROFS,
			wantSubstring:    "read-only",
			forbidSubstrings: []string{"stop Manager Server"},
		},
		{
			name:             "unsupported flock reports store_lock_failed",
			err:              fmt.Errorf("flock: %w", syscall.ENOSYS),
			lockedCode:       UpgradeErrorStoreLocked,
			wantCode:         UpgradeErrorStoreLockFailed,
			wantSentinel:     ErrStoreLockFailed,
			wantWrapped:      syscall.ENOSYS,
			wantSubstring:    "advisory file locking",
			forbidSubstrings: []string{"stop Manager Server"},
		},
		{
			name:             "missing path reports store_lock_failed",
			err:              fmt.Errorf("open lock: %w", os.ErrNotExist),
			lockedCode:       UpgradeErrorStoreLocked,
			wantCode:         UpgradeErrorStoreLockFailed,
			wantSentinel:     ErrStoreLockFailed,
			wantWrapped:      os.ErrNotExist,
			wantSubstring:    "environment or filesystem error",
			forbidSubstrings: []string{"stop Manager Server"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyTargetLockError(tc.err, tc.lockedCode, LockErrorDiagnostic{
				Component: "upgradeworker",
				Stage:     "cpa_import",
				Action:    "cpa-import",
				LockOp:    "acquire_target",
				Target:    "target",
			})
			code, ok := UpgradeErrorCodeOf(got)
			if !ok || code != tc.wantCode {
				t.Fatalf("UpgradeErrorCodeOf = (%q, %t), want (%q, true)", code, ok, tc.wantCode)
			}
			if !errors.Is(got, tc.wantSentinel) {
				t.Fatalf("errors.Is(%v, %v) = false, want true", got, tc.wantSentinel)
			}
			if !errors.Is(got, tc.wantWrapped) {
				t.Fatalf("wrapped error chain lost %v in %v", tc.wantWrapped, got)
			}
			var typed *UpgradeError
			if !errors.As(got, &typed) {
				t.Fatalf("errors.As(*UpgradeError) = false for %v", got)
			}
			if !strings.Contains(typed.Message, tc.wantSubstring) {
				t.Fatalf("message = %q, want substring %q", typed.Message, tc.wantSubstring)
			}
			for _, forbidden := range tc.forbidSubstrings {
				if strings.Contains(typed.Message, forbidden) {
					t.Fatalf("message %q unexpectedly contains %q", typed.Message, forbidden)
				}
			}
		})
	}
}

func TestClassifyTargetLockErrorLogsStructuredNonSecretDiagnostics(t *testing.T) {
	dir := t.TempDir()
	tenantDir := filepath.Join(dir, "tenant-custom-name")
	if err := os.MkdirAll(tenantDir, 0o700); err != nil {
		t.Fatalf("create tenant dir: %v", err)
	}
	lockPath := filepath.Join(tenantDir, "custom-db-name.sqlite.manager.lock")
	if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
		t.Fatalf("create lock file: %v", err)
	}

	var logged []string
	prevLogger := lockDiagnosticLogger
	lockDiagnosticLogger = func(format string, args ...any) {
		logged = append(logged, fmt.Sprintf(format, args...))
	}
	t.Cleanup(func() { lockDiagnosticLogger = prevLogger })

	_ = ClassifyTargetLockError(fmt.Errorf("open: %w", syscall.EACCES), UpgradeErrorStoreLocked, LockErrorDiagnostic{
		Component: "upgradeworker",
		Stage:     "reconcile",
		Action:    "reconcile",
		LockOp:    "acquire_target",
		LockPath:  lockPath,
		Target:    "target",
	})

	if len(logged) != 1 {
		t.Fatalf("diagnostic log lines = %d, want 1", len(logged))
	}
	line := logged[0]
	for _, want := range []string{
		"component=upgradeworker",
		"stage=reconcile",
		"action=reconcile",
		"lock_op=acquire_target",
		"error_code=upgrade_store_permission_denied",
		"lock_error_kind=permission_denied",
		fmt.Sprintf("euid=%d", os.Geteuid()),
		fmt.Sprintf("egid=%d", os.Getegid()),
		"target=target",
		"file_uid=",
		"file_gid=",
		"file_mode=0600",
		"file_type=regular",
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("diagnostic log %q missing %q", line, want)
		}
	}
	// Never log a host directory, a custom database basename, a full absolute
	// temp path, or a fabricated lock holder PID.
	for _, leak := range []string{"tenant-custom-name", "custom-db-name", "usage.sqlite.manager.lock", dir, "pid="} {
		if strings.Contains(line, leak) {
			t.Fatalf("diagnostic log %q leaked %q", line, leak)
		}
	}
}

func TestSafeLockLabelNeverEchoesHostPathSegments(t *testing.T) {
	cases := []struct {
		name     string
		lockPath string
		label    string
		want     string
	}{
		{
			name:     "target role label wins over host path",
			lockPath: "/srv/custom-tenant/custom-db.sqlite.manager.lock",
			label:    "target",
			want:     "target",
		},
		{
			name:     "source role label wins over host path",
			lockPath: "/srv/custom-tenant/custom-db.sqlite.manager.lock",
			label:    "source",
			want:     "source",
		},
		{
			name:     "unknown label falls back to a static token",
			lockPath: "/srv/custom-tenant/custom-db.sqlite.manager.lock",
			label:    "",
			want:     "lock",
		},
		{
			name:     "host path is never used even with no label",
			lockPath: "/srv/custom-tenant",
			label:    "   ",
			want:     "lock",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := safeLockLabel(tc.lockPath, tc.label)
			if got != tc.want {
				t.Fatalf("safeLockLabel(%q, %q) = %q, want %q", tc.lockPath, tc.label, got, tc.want)
			}
			for _, leak := range []string{"custom-tenant", "custom-db", "srv"} {
				if strings.Contains(got, leak) {
					t.Fatalf("safeLockLabel(%q, %q) = %q leaked %q", tc.lockPath, tc.label, got, leak)
				}
			}
		})
	}
}

func TestClassifySourceLockErrorDistinguishesContentionFromPermissionAndInvalid(t *testing.T) {
	prevLogger := lockDiagnosticLogger
	lockDiagnosticLogger = func(string, ...any) {}
	t.Cleanup(func() { lockDiagnosticLogger = prevLogger })

	cases := []struct {
		name       string
		err        error
		lockedCode UpgradeErrorCode
		wantCode   UpgradeErrorCode
	}{
		{
			name:       "reconcile held source lock",
			err:        processlock.ErrLocked,
			lockedCode: UpgradeErrorCode(CodeSourceBusy),
			wantCode:   UpgradeErrorCode(CodeSourceBusy),
		},
		{
			name:       "cpa-import held source lock",
			err:        processlock.ErrLocked,
			lockedCode: UpgradeErrorCPASourceLocked,
			wantCode:   UpgradeErrorCPASourceLocked,
		},
		{
			name:       "source permission denied is unreadable not busy",
			err:        fmt.Errorf("open source lock: %w", syscall.EACCES),
			lockedCode: UpgradeErrorCode(CodeSourceBusy),
			wantCode:   UpgradeErrorCode(CodeSourceUnreadable),
		},
		{
			name:       "source symlinked reports source_symlinked",
			err:        processlock.ErrSymlinkedDatabase,
			lockedCode: UpgradeErrorCPASourceLocked,
			wantCode:   UpgradeErrorCode(CodeSourceSymlinked),
		},
		{
			name:       "source invalid lock reports source_lock_unavailable",
			err:        processlock.ErrInvalidLockFile,
			lockedCode: UpgradeErrorCode(CodeSourceBusy),
			wantCode:   UpgradeErrorCode(CodeSourceLockUnavailable),
		},
		{
			name:       "cpa-import missing marker keeps cpa_source_locked",
			err:        processlock.ErrNoExistingLock,
			lockedCode: UpgradeErrorCPASourceLocked,
			wantCode:   UpgradeErrorCPASourceLocked,
		},
		{
			name:       "reconcile missing marker reports source_lock_unavailable",
			err:        processlock.ErrNoExistingLock,
			lockedCode: UpgradeErrorCode(CodeSourceBusy),
			wantCode:   UpgradeErrorCode(CodeSourceLockUnavailable),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifySourceLockError(tc.err, tc.lockedCode, LockErrorDiagnostic{
				Component: "cli",
				Stage:     "reconcile",
				Action:    "reconcile",
				LockOp:    "acquire_source_ro",
				Target:    "source",
			})
			code, ok := UpgradeErrorCodeOf(got)
			if !ok || code != tc.wantCode {
				t.Fatalf("UpgradeErrorCodeOf = (%q, %t), want (%q, true)", code, ok, tc.wantCode)
			}
			if !errors.Is(got, tc.err) {
				t.Fatalf("wrapped error chain lost %v in %v", tc.err, got)
			}
		})
	}
}

func TestReconcileClassifiesReplacedTargetLockAsStoreLockInvalid(t *testing.T) {
	prevLogger := lockDiagnosticLogger
	lockDiagnosticLogger = func(string, ...any) {}
	t.Cleanup(func() { lockDiagnosticLogger = prevLogger })

	copied := newCopiedVolume(t)
	opts := copied.reconcileOptions()
	lockPath := opts.TargetLock.Path()
	// Replace the held lock file on disk with a symlink to simulate a tampered
	// or replaced lock file caught by Lock.Validate().
	if err := os.Remove(lockPath); err != nil {
		t.Fatalf("remove target lock: %v", err)
	}
	decoy := filepath.Join(t.TempDir(), "decoy.lock")
	if err := os.WriteFile(decoy, nil, 0o600); err != nil {
		t.Fatalf("create decoy: %v", err)
	}
	if err := os.Symlink(decoy, lockPath); err != nil {
		t.Fatalf("symlink target lock: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(lockPath) })

	_, err := Reconcile(context.Background(), opts)
	if code, ok := UpgradeErrorCodeOf(err); !ok || code != UpgradeErrorStoreLockInvalid {
		t.Fatalf("Reconcile with replaced/symlinked target lock = %v (code %q/%t), want %q", err, code, ok, UpgradeErrorStoreLockInvalid)
	}
}
