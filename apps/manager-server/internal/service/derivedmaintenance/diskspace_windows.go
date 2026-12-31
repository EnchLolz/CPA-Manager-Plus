package derivedmaintenance

import "golang.org/x/sys/windows"

func availableBytes(path string) (uint64, error) {
	dir, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var available uint64
	err = windows.GetDiskFreeSpaceEx(dir, &available, nil, nil)
	return available, err
}
