//go:build windows

package upgrade

import (
	"io"
	"os"

	"golang.org/x/sys/windows"
)

func prepareProgressSink(_ io.Writer) {}

// progressSinkWritable enables best-effort observational progress on Windows
// only for sinks that cannot block on an undrained anonymous pipe reader:
// non-*os.File writers (in-memory test buffers), consoles (FILE_TYPE_CHAR),
// and regular files (FILE_TYPE_DISK). Blocking pipes (FILE_TYPE_PIPE) are
// skipped so a stalled reader can never wedge upgrade fences or shutdown.
func progressSinkWritable(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return true
	}
	rawConn, err := f.SyscallConn()
	if err != nil {
		return false
	}
	writable := false
	controlErr := rawConn.Control(func(fd uintptr) {
		fileType, typeErr := windows.GetFileType(windows.Handle(fd))
		if typeErr != nil {
			writable = false
			return
		}
		writable = fileType == windows.FILE_TYPE_CHAR || fileType == windows.FILE_TYPE_DISK
	})
	return controlErr == nil && writable
}
