//go:build !unix && !windows

package upgrade

import (
	"io"
	"os"
)

func prepareProgressSink(_ io.Writer) {}

func progressSinkWritable(w io.Writer) bool {
	_, isFile := w.(*os.File)
	return !isFile
}
