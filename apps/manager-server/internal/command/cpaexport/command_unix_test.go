//go:build !windows

package cpaexport

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/bootstrap"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
)

func TestRunUnixOutputRefusesSymlinkHardlinkAndFIFO(t *testing.T) {
	f := newTestFixture(t, true)
	seedFreshManagedDB(t, f, bootstrap.NewManaged, "committed", testManagedURL, testManagedKeyA, "", "")

	t.Run("refuses valid symlink target", func(t *testing.T) {
		dir := t.TempDir()
		realTarget := filepath.Join(dir, "real.txt")
		if err := os.WriteFile(realTarget, []byte("original\n"), 0o600); err != nil {
			t.Fatalf("write target: %v", err)
		}
		linkPath := filepath.Join(dir, "link.txt")
		if err := os.Symlink(realTarget, linkPath); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--db-path", f.dbPath, "--output", linkPath}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "symbolic link") {
			t.Fatalf("expected symlink refusal, got %v", err)
		}
		got, _ := os.ReadFile(realTarget)
		if string(got) != "original\n" {
			t.Fatalf("symlink target was altered: %q", string(got))
		}
	})

	t.Run("refuses dangling symlink target", func(t *testing.T) {
		dir := t.TempDir()
		missingTarget := filepath.Join(dir, "does-not-exist.txt")
		linkPath := filepath.Join(dir, "dangling.txt")
		if err := os.Symlink(missingTarget, linkPath); err != nil {
			t.Fatalf("dangling symlink: %v", err)
		}
		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--db-path", f.dbPath, "--output", linkPath}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "symbolic link") {
			t.Fatalf("expected dangling symlink refusal, got %v", err)
		}
		if _, statErr := os.Lstat(missingTarget); !os.IsNotExist(statErr) {
			t.Fatalf("dangling symlink target was created")
		}
	})

	t.Run("refuses hard-linked output target", func(t *testing.T) {
		dir := t.TempDir()
		orig := filepath.Join(dir, "orig.txt")
		if err := os.WriteFile(orig, []byte("keep\n"), 0o600); err != nil {
			t.Fatalf("write orig: %v", err)
		}
		hardLink := filepath.Join(dir, "hardlink.txt")
		if err := os.Link(orig, hardLink); err != nil {
			t.Fatalf("hard link: %v", err)
		}
		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--db-path", f.dbPath, "--output", hardLink}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "hard-linked") {
			t.Fatalf("expected hard-link refusal, got %v", err)
		}
	})

	t.Run("refuses FIFO named pipe without blocking", func(t *testing.T) {
		dir := t.TempDir()
		fifo := filepath.Join(dir, "export.pipe")
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Fatalf("mkfifo: %v", err)
		}
		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--db-path", f.dbPath, "--output", fifo}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "non-regular file") {
			t.Fatalf("expected non-regular file refusal for FIFO, got %v", err)
		}
	})
}

func TestRunUnixLockErrorClassificationAndReadOnlyDir(t *testing.T) {
	t.Run("symlinked lock file classified as invalid, not running service", func(t *testing.T) {
		f := newTestFixture(t, true)
		seedFreshManagedDB(t, f, bootstrap.NewManaged, "committed", testManagedURL, testManagedKeyA, "", "")

		lockPath := f.dbPath + ".manager.lock"
		if err := os.Remove(lockPath); err != nil {
			t.Fatalf("remove lock: %v", err)
		}
		other := filepath.Join(t.TempDir(), "decoy.lock")
		if err := os.WriteFile(other, nil, 0o600); err != nil {
			t.Fatalf("write decoy: %v", err)
		}
		if err := os.Symlink(other, lockPath); err != nil {
			t.Fatalf("symlink lock: %v", err)
		}

		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--db-path", f.dbPath, "--stdout"}, &stdout, &stderr)
		if err == nil {
			t.Fatal("expected symlinked lock failure")
		}
		if strings.Contains(err.Error(), "stop Manager Server") {
			t.Fatalf("symlink lock misclassified as running service: %v", err)
		}
		if !strings.Contains(err.Error(), "symlink, hardlink, or regular-file validation") {
			t.Fatalf("expected invalid lock classification, got %v", err)
		}
	})

	t.Run("hard-linked lock file classified as invalid, not running service", func(t *testing.T) {
		f := newTestFixture(t, true)
		seedFreshManagedDB(t, f, bootstrap.NewManaged, "committed", testManagedURL, testManagedKeyA, "", "")

		lockPath := f.dbPath + ".manager.lock"
		extraLink := filepath.Join(f.dataDir, "extra.lock")
		if err := os.Link(lockPath, extraLink); err != nil {
			t.Fatalf("hardlink lock: %v", err)
		}

		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--db-path", f.dbPath, "--stdout"}, &stdout, &stderr)
		if err == nil {
			t.Fatal("expected hard-linked lock failure")
		}
		if strings.Contains(err.Error(), "stop Manager Server") {
			t.Fatalf("hard-linked lock misclassified as running service: %v", err)
		}
		if !strings.Contains(err.Error(), "symlink, hardlink, or regular-file validation") {
			t.Fatalf("expected invalid lock classification, got %v", err)
		}
	})

	t.Run("unreadable lock file classified as permission denied (non-root)", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root bypasses chmod 0000 permission checks")
		}
		f := newTestFixture(t, true)
		seedFreshManagedDB(t, f, bootstrap.NewManaged, "committed", testManagedURL, testManagedKeyA, "", "")

		lockPath := f.dbPath + ".manager.lock"
		if err := os.Chmod(lockPath, 0o000); err != nil {
			t.Fatalf("chmod lock 0000: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(lockPath, 0o600) })

		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--db-path", f.dbPath, "--stdout"}, &stdout, &stderr)
		if err == nil {
			t.Fatal("expected permission denied failure")
		}
		if strings.Contains(err.Error(), "stop Manager Server") {
			t.Fatalf("permission error misclassified as running service: %v", err)
		}
		if !strings.Contains(err.Error(), "permission denied") {
			t.Fatalf("expected permission denied classification, got %v", err)
		}
	})

	t.Run("read-only data dir with existing lock marker succeeds without writing", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root ignores directory 0500 permissions")
		}
		f := newTestFixture(t, true)
		seedFreshManagedDB(t, f, bootstrap.NewManaged, "committed", testManagedURL, testManagedKeyA, "", "")

		if err := os.Chmod(f.dataDir, 0o500); err != nil {
			t.Fatalf("chmod dataDir 0500: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(f.dataDir, 0o700) })

		var stdout, stderr bytes.Buffer
		if err := Run(context.Background(), []string{"--db-path", f.dbPath, "--stdout"}, &stdout, &stderr); err != nil {
			t.Fatalf("expected export to succeed on read-only dir with existing lock marker: %v", err)
		}
		if stdout.String() != testManagedKeyA+"\n" {
			t.Fatalf("got %q, want %q", stdout.String(), testManagedKeyA+"\n")
		}
	})

	t.Run("classifyLockError distinguishes EROFS, EACCES, ENOTSUP, invalid, and busy", func(t *testing.T) {
		cases := []struct {
			name string
			err  error
			want string
		}{
			{"busy", processlock.ErrLocked, "stop Manager Server and retry"},
			{"read-only", syscall.EROFS, "the data filesystem is read-only"},
			{"permission", syscall.EACCES, "permission denied"},
			{"invalid", processlock.ErrInvalidLockFile, "symlink, hardlink, or regular-file validation"},
			{"unsupported", syscall.ENOSYS, "does not support advisory file locking"},
			{"missing", processlock.ErrNoExistingLock, "ownership lock file is missing"},
		}
		for _, tc := range cases {
			got := classifyLockError(tc.err).Error()
			if !strings.Contains(got, tc.want) {
				t.Errorf("%s: classifyLockError(%v) = %q, want substring %q", tc.name, tc.err, got, tc.want)
			}
			if tc.name != "busy" && strings.Contains(got, "stop Manager Server") {
				t.Errorf("%s: non-busy lock error must not say stop Manager Server: %q", tc.name, got)
			}
		}
	})
}

func TestPublishPrivateFileAtomicNoOverwriteFallback(t *testing.T) {
	t.Run("falls back to atomic kernel no-replace rename when link is unsupported", func(t *testing.T) {
		dir := t.TempDir()
		tmpPath := filepath.Join(dir, "staged.tmp")
		targetPath := filepath.Join(dir, "key.txt")
		if err := os.WriteFile(tmpPath, []byte(testManagedKeyA+"\n"), 0o600); err != nil {
			t.Fatalf("write staged tmp: %v", err)
		}
		err := publishPrivateFileAtomicNoOverwrite(
			tmpPath,
			targetPath,
			func(_, _ string) error { return syscall.EOPNOTSUPP },
			renameAtomicNoReplace,
		)
		if err != nil {
			t.Fatalf("atomic rename fallback failed: %v", err)
		}
		got, err := os.ReadFile(targetPath)
		if err != nil {
			t.Fatalf("read target: %v", err)
		}
		if string(got) != testManagedKeyA+"\n" {
			t.Fatalf("target content = %q, want %q", string(got), testManagedKeyA+"\n")
		}
		if _, statErr := os.Lstat(tmpPath); !os.IsNotExist(statErr) {
			t.Fatalf("expected staged tmp to be moved, stat err=%v", statErr)
		}
	})

	t.Run("atomic no-replace rename refuses existing target and symlink", func(t *testing.T) {
		dir := t.TempDir()
		tmpPath := filepath.Join(dir, "staged.tmp")
		existing := filepath.Join(dir, "existing.txt")
		if err := os.WriteFile(tmpPath, []byte(testManagedKeyA+"\n"), 0o600); err != nil {
			t.Fatalf("write staged tmp: %v", err)
		}
		if err := os.WriteFile(existing, []byte("keep\n"), 0o600); err != nil {
			t.Fatalf("write existing: %v", err)
		}
		err := publishPrivateFileAtomicNoOverwrite(
			tmpPath,
			existing,
			func(_, _ string) error { return syscall.EOPNOTSUPP },
			renameAtomicNoReplace,
		)
		if err == nil || !strings.Contains(err.Error(), "already exists") {
			t.Fatalf("expected already exists refusal, got %v", err)
		}
		got, _ := os.ReadFile(existing)
		if string(got) != "keep\n" {
			t.Fatalf("existing file overwritten: %q", string(got))
		}
	})

	t.Run("fails closed when neither link nor atomic rename is supported", func(t *testing.T) {
		dir := t.TempDir()
		tmpPath := filepath.Join(dir, "staged.tmp")
		targetPath := filepath.Join(dir, "never-created.txt")
		if err := os.WriteFile(tmpPath, []byte(testManagedKeyA+"\n"), 0o600); err != nil {
			t.Fatalf("write staged tmp: %v", err)
		}
		err := publishPrivateFileAtomicNoOverwrite(
			tmpPath,
			targetPath,
			func(_, _ string) error { return syscall.EOPNOTSUPP },
			func(_, _ string) error { return syscall.ENOSYS },
		)
		if err == nil || !strings.Contains(err.Error(), "does not support atomic non-overwriting file publication") {
			t.Fatalf("expected atomic-publish unsupported error, got %v", err)
		}
		if _, statErr := os.Lstat(targetPath); !os.IsNotExist(statErr) {
			t.Fatalf("target file must not be created on unsupported atomic publish")
		}
	})
}
