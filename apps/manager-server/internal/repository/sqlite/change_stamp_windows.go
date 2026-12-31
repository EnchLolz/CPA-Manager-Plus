//go:build windows

package sqlite

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func fileChangeStampFromHandle(handle windows.Handle) (string, bool) {
	var basic struct {
		CreationTime, LastAccessTime, LastWriteTime, ChangeTime int64
		FileAttributes                                          uint32
	}
	if err := windows.GetFileInformationByHandleEx(handle, windows.FileBasicInfo,
		(*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic))); err != nil {
		return "", false
	}
	if basic.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return "", false
	}
	if basic.ChangeTime == 0 {
		return "", false
	}
	return strconv.FormatInt(basic.ChangeTime, 10), true
}

func normalizeWindowsAPIPath(path string) string {
	if strings.HasPrefix(path, `\\?\`) || strings.HasPrefix(path, `\??\`) || strings.HasPrefix(path, `\\.\`) {
		return path
	}
	apiPath := filepath.Clean(path)
	if !filepath.IsAbs(apiPath) {
		if abs, err := filepath.Abs(apiPath); err == nil {
			apiPath = abs
		}
	}
	if len(apiPath) >= 248 {
		if strings.HasPrefix(apiPath, `\\`) {
			return `\\?\UNC\` + apiPath[2:]
		}
		return `\\?\` + apiPath
	}
	return apiPath
}

func fileChangeStampForPath(path string, _ os.FileInfo) (string, bool) {
	pointer, err := windows.UTF16PtrFromString(normalizeWindowsAPIPath(path))
	if err != nil {
		return "", false
	}
	handle, err := windows.CreateFile(pointer, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return "", false
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	return fileChangeStampFromHandle(handle)
}

func fileChangeStampForFile(file *os.File, _ os.FileInfo) (string, bool) {
	if file == nil {
		return "", false
	}
	stamp, ok := fileChangeStampFromHandle(windows.Handle(file.Fd()))
	runtime.KeepAlive(file)
	return stamp, ok
}
