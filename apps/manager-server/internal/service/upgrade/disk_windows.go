//go:build windows

package upgrade

import (
	"math"
	"syscall"
	"unsafe"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade/copyinmarker"
)

var (
	kernel32Disk             = syscall.NewLazyDLL("kernel32.dll")
	procGetDiskFreeSpaceExW  = kernel32Disk.NewProc("GetDiskFreeSpaceExW")
)

func probeFSInfo(dir string) (fsInfo, error) {
	pointer, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return fsInfo{}, err
	}
	var freeBytesAvailable, totalNumberOfBytes, totalNumberOfFreeBytes uint64
	r1, _, callErr := procGetDiskFreeSpaceExW.Call(
		uintptr(unsafe.Pointer(pointer)),
		uintptr(unsafe.Pointer(&freeBytesAvailable)),
		uintptr(unsafe.Pointer(&totalNumberOfBytes)),
		uintptr(unsafe.Pointer(&totalNumberOfFreeBytes)),
	)
	if r1 == 0 {
		if callErr != nil && callErr != syscall.Errno(0) {
			return fsInfo{}, callErr
		}
		return fsInfo{}, syscall.EINVAL
	}
	avail := int64(math.MaxInt64)
	if freeBytesAvailable < math.MaxInt64 {
		avail = int64(freeBytesAvailable)
	}
	total := int64(math.MaxInt64)
	if totalNumberOfBytes < math.MaxInt64 {
		total = int64(totalNumberOfBytes)
	}
	info := fsInfo{
		available: avail,
		total:     total,
	}
	if id, idErr := copyinmarker.Identity(canonicalPath(dir)); idErr == nil && id.Device != 0 {
		info.devID = id.Device
		info.hasDevID = true
	}
	return info, nil
}

func availableBytes(dir string) (int64, error) {
	info, err := probeFSInfo(dir)
	if err != nil {
		return 0, err
	}
	return info.available, nil
}
