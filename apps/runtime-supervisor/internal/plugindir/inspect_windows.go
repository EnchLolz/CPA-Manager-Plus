//go:build windows

package plugindir

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// RejectWindowsReparsePoint fails closed when path exists and is a reparse point.
func RejectWindowsReparsePoint(path string) error {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	attrs, err := windows.GetFileAttributes(ptr)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return nil
		}
		return fmt.Errorf("stat attributes %s: %w", path, err)
	}
	if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fmt.Errorf("refusing reparse point %s", path)
	}
	return nil
}

// DestinationUsesGatewayPluginDir reports whether destination/config.yaml sets
// plugins.dir to <gatewayDir>/plugins on Windows.
func DestinationUsesGatewayPluginDir(destinationRoot, gatewayAuth string) (bool, error) {
	cfgPath := filepath.Join(destinationRoot, "config.yaml")
	if err := RejectWindowsReparsePoint(destinationRoot); err != nil {
		return false, err
	}
	if err := RejectWindowsReparsePoint(cfgPath); err != nil {
		return false, err
	}
	f, err := os.Open(cfgPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, MaxDestinationConfigBytes))
	if err != nil {
		return false, err
	}
	dir, ok, err := EffectiveConfigPluginDir(raw)
	if err != nil || !ok {
		return false, err
	}
	want := filepath.Clean(filepath.Join(filepath.Dir(gatewayAuth), "plugins"))
	return filepath.Clean(dir) == want, nil
}
