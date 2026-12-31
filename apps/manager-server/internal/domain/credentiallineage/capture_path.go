package credentiallineage

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func WriteInventoryCaptureFile(path string, capture InventoryCapture) error {
	abs, err := captureOutputAbs(path)
	if err != nil {
		return err
	}
	payload, err := MarshalInventoryCaptureFile(capture)
	if err != nil {
		return err
	}
	if len(payload) > MaxCaptureFileBytes {
		return fmt.Errorf("%w: capture file exceeds %d bytes", ErrInvalidLineage, MaxCaptureFileBytes)
	}
	parent, name, err := openCaptureParent(abs, true)
	if err != nil {
		return err
	}
	defer parent.Close()
	if err := validateVacantCaptureOutput(parent, name); err != nil {
		return err
	}
	tmpName := ".capture-" + rand.Text() + ".tmp"
	tmp, err := parent.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer parent.Remove(tmpName)
	_, writeErr := tmp.Write(payload)
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		return err
	}
	// Publish without replacing a file created while we wrote the capture.
	if err := parent.Link(tmpName, name); err != nil {
		if errors.Is(err, os.ErrExist) {
			return errCaptureOutputExists
		}
		return err
	}
	return nil
}

// ValidateInventoryCaptureOutput rejects unsafe or occupied paths before a
// live inventory request, without creating missing directories.
func ValidateInventoryCaptureOutput(path string) error {
	abs, err := captureOutputAbs(path)
	if err != nil {
		return err
	}
	parent, name, err := openCaptureParent(abs, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer parent.Close()
	return validateVacantCaptureOutput(parent, name)
}

func captureOutputAbs(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("%w: capture output path is required", ErrInvalidLineage)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	for p := abs; ; p = filepath.Dir(p) {
		name := strings.ToLower(filepath.Base(p))
		if name == "usage.sqlite" || name == "data.key" || strings.HasSuffix(name, "-wal") || strings.HasSuffix(name, "-shm") || strings.HasSuffix(name, "-journal") || strings.HasSuffix(name, ".manager.lock") {
			return "", fmt.Errorf("%w: reserved Manager path cannot be used for capture output", ErrInvalidLineage)
		}
		if filepath.Dir(p) == p {
			return abs, nil
		}
	}
}

// Walk one component at a time from an anchored volume root, then operate
// relative to the same open parent for inspection, staging, and publication.
func openCaptureParent(abs string, create bool) (*os.Root, string, error) {
	if runtime.GOOS == "darwin" {
		for _, alias := range []string{"/tmp", "/var"} {
			if strings.HasPrefix(abs, alias+"/") {
				if to, _ := os.Readlink(alias); to == "private"+alias || to == "/private"+alias {
					abs = "/private" + abs
				}
				break
			}
		}
	}
	volume := filepath.VolumeName(abs) + string(filepath.Separator)
	parent, err := os.OpenRoot(volume)
	if err != nil {
		return nil, "", err
	}
	for _, name := range strings.Split(strings.TrimPrefix(filepath.Dir(abs), volume), string(filepath.Separator)) {
		if name == "" {
			continue
		}
		before, err := parent.Lstat(name)
		if create && errors.Is(err, os.ErrNotExist) {
			if err = parent.Mkdir(name, 0o755); err == nil || errors.Is(err, os.ErrExist) {
				before, err = parent.Lstat(name)
			}
		}
		if err != nil || !before.IsDir() {
			parent.Close()
			if err != nil {
				return nil, "", err
			}
			return nil, "", fmt.Errorf("%w: capture parents must be non-symlink directories", ErrInvalidLineage)
		}
		next, err := parent.OpenRoot(name)
		parent.Close()
		if err != nil {
			return nil, "", err
		}
		after, err := next.Stat(".")
		if err != nil || !os.SameFile(before, after) {
			next.Close()
			if err != nil {
				return nil, "", err
			}
			return nil, "", fmt.Errorf("%w: capture parent changed during open", ErrInvalidLineage)
		}
		parent = next
	}
	return parent, filepath.Base(abs), nil
}

var errCaptureOutputExists = fmt.Errorf("%w: capture output path already exists; choose a new --out path", ErrInvalidLineage)

func validateVacantCaptureOutput(parent *os.Root, name string) error {
	_, err := parent.Lstat(name)
	switch {
	case err == nil:
		return errCaptureOutputExists
	case errors.Is(err, os.ErrNotExist):
		return nil
	default:
		return err
	}
}
