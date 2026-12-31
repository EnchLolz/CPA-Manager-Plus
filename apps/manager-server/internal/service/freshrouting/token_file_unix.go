//go:build unix

package freshrouting

import (
	"io"
	"os"
	"strings"
	"syscall"
)

const maxControlTokenFileBytes = 4096

func readPrivateControlTokenFile(tokenFile string) string {
	f, err := os.OpenFile(tokenFile, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	if info.Mode().Perm()&0o077 != 0 {
		return ""
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok && int(stat.Uid) != os.Geteuid() {
		return ""
	}
	if info.Size() > maxControlTokenFileBytes {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(f, maxControlTokenFileBytes+1))
	if err != nil || len(data) > maxControlTokenFileBytes {
		return ""
	}
	return strings.TrimSpace(string(data))
}
