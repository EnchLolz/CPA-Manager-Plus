//go:build !windows

package sqlite

import (
	"fmt"
	"os"
	"testing"
	"time"
)

// Mirrors internal/testutil/changestamp_unix.go without introducing a
// sqlite -> testutil -> store -> sqlite test import cycle.
const detectableRewriteDeadline = 2 * time.Second

func prepareDetectableRewrite(t testing.TB, path string, stamp func(string) (string, error)) error {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("stat %s: %w", path, err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		return fmt.Errorf("normalize stored mtime of %s: %w", path, err)
	}
	if _, err := stamp(path); err != nil {
		return fmt.Errorf("read baseline change stamp of %s: %w", path, err)
	}
	return nil
}

func applyDetectableRewrite(t testing.TB, path string, before string, write func() error, stamp func(string) (string, error)) error {
	t.Helper()
	deadline := time.Now().Add(detectableRewriteDeadline)
	var attempts int
	for {
		attempts++
		if err := write(); err != nil {
			return err
		}
		after, err := stamp(path)
		if err != nil {
			return err
		}
		if after != before {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("change stamp of %s stayed %q across %d mtime-restored rewrites within %s", path, before, attempts, detectableRewriteDeadline)
		}
	}
}
