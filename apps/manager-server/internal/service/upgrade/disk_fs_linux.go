//go:build linux

package upgrade

import (
	"fmt"
	"syscall"
)

const linuxOverlayFSMagic uint64 = 0x794c7630

func statfsTypeName(stat *syscall.Statfs_t) string {
	if stat == nil {
		return ""
	}
	if uint64(stat.Type) == linuxOverlayFSMagic {
		return "overlay"
	}
	return fmt.Sprintf("0x%x", uint64(stat.Type))
}
