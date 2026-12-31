//go:build !windows && !linux && !darwin

package cpaexport

import "golang.org/x/sys/unix"

func renameAtomicNoReplace(_, _ string) error {
	return unix.EOPNOTSUPP
}
