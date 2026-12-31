package cpaexport

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func validateOutputTargetPreFlight(outputPath string) error {
	if err := validateOutputPathShape(outputPath); err != nil {
		return err
	}
	absPath, err := filepath.Abs(outputPath)
	if err != nil {
		return fmt.Errorf("resolve output path: %w", err)
	}
	if err := refuseExistingOutputTarget(absPath); err != nil {
		return err
	}
	parentDir := filepath.Dir(absPath)
	if parentInfo, err := os.Stat(parentDir); err == nil {
		if !parentInfo.IsDir() {
			return fmt.Errorf("output parent path %s is not a directory", parentDir)
		}
		realParent, evalErr := filepath.EvalSymlinks(parentDir)
		if evalErr != nil {
			return fmt.Errorf("resolve output parent directory %s: %w", parentDir, evalErr)
		}
		if err := refuseExistingOutputTarget(filepath.Join(realParent, filepath.Base(absPath))); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect output parent directory %s: %w", parentDir, err)
	}
	return nil
}

func validateOutputPathShape(outputPath string) error {
	trimmed := strings.TrimSpace(outputPath)
	if trimmed == "" {
		return errors.New("--output path cannot be empty")
	}
	if strings.HasSuffix(trimmed, string(filepath.Separator)) || strings.HasSuffix(trimmed, "/") {
		return errors.New("--output path must name a file, not a directory")
	}
	base := filepath.Base(trimmed)
	if base == "." || base == ".." || base == string(filepath.Separator) || base == "/" {
		return errors.New("--output path must name a regular file")
	}
	return nil
}

func refuseExistingOutputTarget(targetPath string) error {
	info, err := os.Lstat(targetPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect output path %s: %w", targetPath, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to write to symbolic link %s", targetPath)
	}
	if info.IsDir() {
		return fmt.Errorf("refusing to write to directory %s", targetPath)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("refusing to write to non-regular file %s", targetPath)
	}
	if multiple, linkErr := hasMultipleLinksTarget(targetPath, info); linkErr == nil && multiple {
		return fmt.Errorf("refusing to overwrite existing hard-linked file %s", targetPath)
	}
	return fmt.Errorf("output file %s already exists; refusing to overwrite", targetPath)
}

// writePrivateOutputFile atomically creates a new mode 0600 regular file without
// overwriting existing files or following symlinks, leaving no partial file on
// failure. Missing parent directories are created with mode 0700.
func writePrivateOutputFile(outputPath string, content []byte) error {
	if err := validateOutputPathShape(outputPath); err != nil {
		return err
	}
	absPath, err := filepath.Abs(outputPath)
	if err != nil {
		return fmt.Errorf("resolve output path: %w", err)
	}
	if err := refuseExistingOutputTarget(absPath); err != nil {
		return err
	}

	parentDir := filepath.Dir(absPath)
	if err := ensurePrivateParentDirs(parentDir); err != nil {
		return err
	}
	realParent, err := filepath.EvalSymlinks(parentDir)
	if err != nil {
		return fmt.Errorf("resolve output parent directory %s: %w", parentDir, err)
	}
	canonicalTarget := filepath.Join(realParent, filepath.Base(absPath))
	if err := refuseExistingOutputTarget(canonicalTarget); err != nil {
		return err
	}

	tmpPath, err := writePrivateTempFile(realParent, content)
	if err != nil {
		return err
	}
	defer func() {
		if tmpPath != "" {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := publishPrivateFileNoOverwrite(tmpPath, canonicalTarget, content); err != nil {
		return err
	}
	// If publish succeeded via link, remove the temporary name so the target has nlink == 1.
	if removeErr := os.Remove(tmpPath); removeErr == nil || errors.Is(removeErr, os.ErrNotExist) {
		tmpPath = ""
	} else {
		return fmt.Errorf("clean up temporary export file: %w", removeErr)
	}

	if err := verifyPublishedPrivateFile(canonicalTarget); err != nil {
		return err
	}
	syncParentDirBestEffort(realParent)
	return nil
}

// ensurePrivateParentDirs creates only missing ancestor directories with strict
// mode 0700 without modifying permissions on already-existing directories.
func ensurePrivateParentDirs(dir string) error {
	cleaned := filepath.Clean(dir)
	var missing []string
	cur := cleaned
	for {
		info, err := os.Stat(cur)
		if err == nil {
			if !info.IsDir() {
				return fmt.Errorf("output parent path %s is not a directory", cur)
			}
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("inspect output parent directory %s: %w", cur, err)
		}
		missing = append(missing, cur)
		parent := filepath.Dir(cur)
		if parent == cur {
			return fmt.Errorf("output parent directory %s has no existing root", dir)
		}
		cur = parent
	}
	for i := len(missing) - 1; i >= 0; i-- {
		err := createPrivateDir(missing[i])
		if err == nil {
			continue
		}
		if !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("create output parent directory %s: %w", missing[i], err)
		}
		info, lstatErr := os.Lstat(missing[i])
		if lstatErr != nil {
			return fmt.Errorf("inspect output parent directory %s: %w", missing[i], lstatErr)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("output parent path %s is not a real directory", missing[i])
		}
	}
	return nil
}

func writePrivateTempFile(dir string, content []byte) (string, error) {
	const maxAttempts = 8
	for range maxAttempts {
		var suffix [12]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return "", fmt.Errorf("generate temporary file suffix: %w", err)
		}
		candidate := filepath.Join(dir, ".cpamp-cpa-key-export-"+hex.EncodeToString(suffix[:])+".tmp")
		file, err := openNewPrivateFile(candidate)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("create temporary export file in %s: %w", dir, err)
		}
		if err := writeSyncAndClosePrivate(file, candidate, content); err != nil {
			_ = os.Remove(candidate)
			return "", err
		}
		return candidate, nil
	}
	return "", fmt.Errorf("create temporary export file in %s: exhausted unique names", dir)
}

func writeSyncAndClosePrivate(file *os.File, path string, content []byte) error {
	if err := enforcePrivateFileMode(file); err != nil {
		_ = file.Close()
		return fmt.Errorf("set mode 0600 on export file %s: %w", path, err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return fmt.Errorf("inspect export file %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return fmt.Errorf("export file %s is not a regular file", path)
	}
	if _, err := file.Write(content); err != nil {
		_ = file.Close()
		return fmt.Errorf("write export file %s: %w", path, err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return fmt.Errorf("sync export file %s: %w", path, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close export file %s: %w", path, err)
	}
	return nil
}

func outputInsidePreservedDir(outputPath string, preservedDirs ...string) bool {
	absOut, err := filepath.Abs(outputPath)
	if err != nil {
		return false
	}
	realParent, err := filepath.EvalSymlinks(filepath.Dir(absOut))
	if err != nil {
		realParent = filepath.Dir(absOut)
	}
	canonicalOut := filepath.Clean(filepath.Join(realParent, filepath.Base(absOut)))
	for _, dir := range preservedDirs {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		realDir, evalErr := filepath.EvalSymlinks(dir)
		if evalErr != nil {
			realDir, evalErr = filepath.Abs(dir)
			if evalErr != nil {
				continue
			}
		}
		realDir = filepath.Clean(realDir)
		if canonicalOut == realDir {
			return true
		}
		prefix := realDir
		if !strings.HasSuffix(prefix, string(filepath.Separator)) {
			prefix += string(filepath.Separator)
		}
		if strings.HasPrefix(canonicalOut, prefix) {
			return true
		}
	}
	return false
}
