//go:build unix

package credentiallineage

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

func openCaptureNoFollow(parent *os.Root, name string) (*os.File, error) {
	f, err := parent.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err == nil {
		return f, nil
	}
	if errors.Is(err, unix.ELOOP) {
		return nil, fmt.Errorf("%w: capture input must be a regular non-symlink file", ErrInvalidLineage)
	}
	if info, statErr := parent.Lstat(name); statErr == nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: capture input must be a regular non-symlink file", ErrInvalidLineage)
	}
	return nil, err
}
