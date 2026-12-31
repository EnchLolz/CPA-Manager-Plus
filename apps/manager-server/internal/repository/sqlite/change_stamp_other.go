//go:build !unix && !windows

package sqlite

import "os"

func fileChangeStampForPath(_ string, _ os.FileInfo) (string, bool) {
	return "", false
}

func fileChangeStampForFile(_ *os.File, _ os.FileInfo) (string, bool) {
	return "", false
}
