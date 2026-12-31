//go:build !unix

package credentiallineage

import (
	"fmt"
	"os"
)

func openCaptureNoFollow(parent *os.Root, name string) (*os.File, error) {
	before, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: capture input is not a regular file", ErrInvalidLineage)
	}
	f, err := parent.Open(name)
	if err != nil {
		return nil, err
	}
	after, err := f.Stat()
	if err != nil || !os.SameFile(before, after) {
		_ = f.Close()
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%w: capture input changed during open", ErrInvalidLineage)
	}
	return f, nil
}
