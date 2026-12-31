//go:build !windows

package upgrade

import (
	"fmt"
	"syscall"
)

func probeFSInfo(dir string) (fsInfo, error) {
	var st syscall.Stat_t
	if err := syscall.Stat(dir, &st); err != nil {
		return fsInfo{}, err
	}
	var stat syscall.Statfs_t
	if err := syscall.Statfs(dir, &stat); err != nil {
		return fsInfo{}, err
	}
	if stat.Bsize <= 0 {
		return fsInfo{}, fmt.Errorf("unexpected filesystem block size %d", stat.Bsize)
	}
	bsize := uint64(stat.Bsize)
	return fsInfo{
		devID:     uint64(st.Dev),
		available: mulClampInt64(uint64(stat.Bavail), bsize),
		total:     mulClampInt64(uint64(stat.Blocks), bsize),
		fsType:    statfsTypeName(&stat),
		hasDevID:  true,
	}, nil
}

func availableBytes(dir string) (int64, error) {
	info, err := probeFSInfo(dir)
	if err != nil {
		return 0, err
	}
	return info.available, nil
}
