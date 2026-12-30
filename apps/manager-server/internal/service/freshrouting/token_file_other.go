//go:build !unix

package freshrouting

import (
	"io"
	"os"
	"strings"
)

const maxControlTokenFileBytes = 4096

func readPrivateControlTokenFile(tokenFile string) string {
	info, err := os.Lstat(tokenFile)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	f, err := os.Open(tokenFile)
	if err != nil {
		return ""
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxControlTokenFileBytes+1))
	if err != nil || len(data) > maxControlTokenFileBytes {
		return ""
	}
	return strings.TrimSpace(string(data))
}
