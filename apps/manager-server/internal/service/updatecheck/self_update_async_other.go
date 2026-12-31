//go:build !unix

package updatecheck

import (
	"fmt"
	"os"
)

func openRegularStateFileNoFollow(path string) (*os.File, os.FileInfo, error) {
	linfo, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("activation state %s is not a regular file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	finfo, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if !os.SameFile(linfo, finfo) || !finfo.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, fmt.Errorf("activation state %s changed during open", path)
	}
	return f, finfo, nil
}

func verifyOwnedByCurrentUser(os.FileInfo, string) error {
	return nil
}

func verifyOwnedAndSingleLink(os.FileInfo, string) error {
	return nil
}

func verifyExistingPrivateDir(string, os.FileInfo, bool) error {
	return nil
}

func syncActivationStateDir(string) error {
	return nil
}
