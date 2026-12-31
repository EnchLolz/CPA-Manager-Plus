//go:build darwin

package upgrade

import (
	"strings"
	"syscall"
)

func statfsTypeName(stat *syscall.Statfs_t) string {
	if stat == nil {
		return ""
	}
	buf := make([]byte, 0, len(stat.Fstypename))
	for _, b := range stat.Fstypename {
		if b == 0 {
			break
		}
		buf = append(buf, byte(b))
	}
	return strings.ToLower(strings.TrimSpace(string(buf)))
}
