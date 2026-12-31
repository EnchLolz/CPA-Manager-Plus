//go:build windows

package lifecycle

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/seakee/cpa-manager-plus/apps/runtime-supervisor/internal/cpaprocess"
	"golang.org/x/sys/windows"
)

func rejectWindowsReparsePoint(path string) error {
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

func ensurePluginDir(name string, _ *cpaprocess.ChildIdentity) error {
	clean := filepath.Clean(name)
	parent := filepath.Dir(clean)
	if err := rejectWindowsReparsePoint(parent); err != nil {
		return err
	}
	if err := rejectWindowsReparsePoint(clean); err != nil {
		return err
	}
	if err := os.MkdirAll(clean, 0o700); err != nil {
		return err
	}
	if err := rejectWindowsReparsePoint(clean); err != nil {
		return err
	}
	st, err := os.Lstat(clean)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("plugin path %s is not a directory", clean)
	}
	return nil
}

func (d *destination) migrateLegacyPluginsIfNeeded() error {
	cfgPath := filepath.Join(d.root, "config.yaml")
	if err := rejectWindowsReparsePoint(d.root); err != nil {
		return err
	}
	if err := rejectWindowsReparsePoint(cfgPath); err != nil {
		return err
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	fromDir := d.legacyPluginDir()
	toDir := d.pluginDir()
	rewritten, changed, err := rewriteLegacyPluginDirConfig(raw, fromDir, toDir)
	if err != nil || !changed {
		return err
	}
	if err := ensurePluginDir(toDir, nil); err != nil {
		return err
	}
	if err := copyLegacyPluginTreeWindows(fromDir, toDir, 0); err != nil {
		return err
	}
	tmpPath := cfgPath + ".tmp.migrate"
	if err := os.WriteFile(tmpPath, rewritten, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, cfgPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func copyLegacyPluginTreeWindows(srcDir, dstDir string, depth int) error {
	const maxDepth = 16
	if depth > maxDepth {
		return fmt.Errorf("legacy plugin directory depth exceeds %d", maxDepth)
	}
	if err := rejectWindowsReparsePoint(srcDir); err != nil {
		return err
	}
	st, err := os.Lstat(srcDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("legacy plugin path %s is not a directory", srcDir)
	}
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == ".shadow" {
			continue
		}
		srcPath := filepath.Join(srcDir, name)
		dstPath := filepath.Join(dstDir, name)
		if err := rejectWindowsReparsePoint(srcPath); err != nil {
			return err
		}
		if err := rejectWindowsReparsePoint(dstPath); err != nil {
			return err
		}
		info, err := os.Lstat(srcPath)
		if err != nil {
			return err
		}
		if info.IsDir() {
			if err := os.MkdirAll(dstPath, 0o700); err != nil {
				return err
			}
			if err := copyLegacyPluginTreeWindows(srcPath, dstPath, depth+1); err != nil {
				return err
			}
			continue
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("refusing non-regular plugin entry %s", srcPath)
		}
		if err := copyPluginFileWindows(srcPath, dstPath); err != nil {
			return err
		}
	}
	return nil
}

func copyPluginFileWindows(srcPath, dstPath string) error {
	srcData, err := os.ReadFile(srcPath)
	if err != nil {
		return err
	}
	srcSum := sha256Hex(srcData)
	if existing, err := os.ReadFile(dstPath); err == nil {
		if sha256Hex(existing) != srcSum {
			return fmt.Errorf("plugin migration conflict at %s", dstPath)
		}
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	tmpPath := dstPath + ".tmp.migrate"
	if err := os.WriteFile(tmpPath, srcData, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// DestinationUsesGatewayPluginDir reports whether destination/config.yaml sets
// plugins.dir to <gatewayDir>/plugins on Windows.
func DestinationUsesGatewayPluginDir(destinationRoot, gatewayAuth string) (bool, error) {
	cfgPath := filepath.Join(destinationRoot, "config.yaml")
	if err := rejectWindowsReparsePoint(destinationRoot); err != nil {
		return false, err
	}
	if err := rejectWindowsReparsePoint(cfgPath); err != nil {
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
	raw, err := io.ReadAll(io.LimitReader(f, 4*1024*1024))
	if err != nil {
		return false, err
	}
	dir, ok, err := effectiveConfigPluginDir(raw)
	if err != nil || !ok {
		return false, err
	}
	want := filepath.Clean(filepath.Join(filepath.Dir(gatewayAuth), "plugins"))
	return filepath.Clean(dir) == want, nil
}
