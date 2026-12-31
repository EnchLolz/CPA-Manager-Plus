//go:build windows

package sqlite

import (
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Mirrors internal/testutil/changestamp_windows.go without introducing a
// sqlite -> testutil -> store -> sqlite test import cycle.
var detectableRewriteAgedChangeTime = time.Date(2001, time.February, 3, 4, 5, 6, 0, time.UTC)

type detectableRewriteFileBasicInfo struct {
	CreationTime   int64
	LastAccessTime int64
	LastWriteTime  int64
	ChangeTime     int64
	FileAttributes uint32
}

func detectableRewriteFiletimeSince1601(ts time.Time) int64 {
	const intervalsPerSecond = int64(10_000_000)
	const unixEpochInIntervals = int64(116_444_736_000_000_000)
	return ts.UTC().Unix()*intervalsPerSecond + int64(ts.UTC().Nanosecond())/100 + unixEpochInIntervals
}

func prepareDetectableRewrite(t testing.TB, path string, stamp func(string) (string, error)) error {
	t.Helper()
	pointer, err := windows.UTF16PtrFromString(normalizeWindowsAPIPath(path))
	if err != nil {
		return fmt.Errorf("encode %s: %w", path, err)
	}
	handle, err := windows.CreateFile(pointer, windows.FILE_WRITE_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return fmt.Errorf("open %s to pin its change stamp: %w", path, err)
	}

	pinned := detectableRewriteFiletimeSince1601(detectableRewriteAgedChangeTime)
	basic := detectableRewriteFileBasicInfo{
		CreationTime:   pinned,
		LastAccessTime: pinned,
		LastWriteTime:  pinned,
		ChangeTime:     pinned,
	}
	setErr := windows.SetFileInformationByHandle(handle, windows.FileBasicInfo,
		(*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic)))
	closeErr := windows.CloseHandle(handle)
	if setErr != nil {
		return fmt.Errorf("pin the change stamp of %s: %w", path, setErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close %s after pinning its change stamp: %w", path, closeErr)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("stat %s after pinning its change stamp: %w", path, err)
	}
	if got := info.ModTime().UTC(); !got.Equal(detectableRewriteAgedChangeTime) {
		return fmt.Errorf("pinned mtime = %s, want %s", got, detectableRewriteAgedChangeTime)
	}
	pinnedStamp, err := stamp(path)
	if err != nil {
		return fmt.Errorf("read the pinned change stamp of %s: %w", path, err)
	}
	if want := strconv.FormatInt(pinned, 10); pinnedStamp != want {
		return fmt.Errorf("pinned change stamp = %q, want %q", pinnedStamp, want)
	}
	return nil
}

func applyDetectableRewrite(t testing.TB, path string, before string, write func() error, stamp func(string) (string, error)) error {
	t.Helper()
	if err := write(); err != nil {
		return err
	}
	after, err := stamp(path)
	if err != nil {
		return fmt.Errorf("read post-rewrite change stamp of %s: %w", path, err)
	}
	if after == before {
		return fmt.Errorf("change stamp of %s stayed %q across mtime-restored rewrite: ensure prepareDetectableRewrite ran before capturing baseline", path, before)
	}
	return nil
}
