//go:build !windows

package lifecycle

import (
	"errors"
	"os"
)

func syncDestinationDirectory(name string) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
