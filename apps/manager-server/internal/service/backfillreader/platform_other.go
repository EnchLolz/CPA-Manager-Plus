//go:build !unix

package backfillreader

import (
	"context"
	"errors"
)

// Serve is unsupported on non-Unix platforms.
func Serve(_ context.Context, _ string, _ *Service, identity ManagerIdentity) error {
	if err := identity.Validate(); err != nil {
		return err
	}
	return errors.New("backfill_reader_requires_unix")
}
