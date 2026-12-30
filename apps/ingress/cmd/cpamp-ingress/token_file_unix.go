//go:build unix

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
)

const maxControlTokenFileBytes = 4096

func readPrivateControlTokenFile(tokenFile string) (string, error) {
	f, err := os.OpenFile(tokenFile, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", fmt.Errorf("read CPAMP_INGRESS_CONTROL_TOKEN_FILE: %w", err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("stat CPAMP_INGRESS_CONTROL_TOKEN_FILE: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("CPAMP_INGRESS_CONTROL_TOKEN_FILE must be a regular non-symlink file")
	}
	if info.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("CPAMP_INGRESS_CONTROL_TOKEN_FILE must not be accessible by group or others (mode %04o)", info.Mode().Perm())
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok && int(stat.Uid) != os.Geteuid() {
		return "", fmt.Errorf("CPAMP_INGRESS_CONTROL_TOKEN_FILE must be owned by euid %d (got uid %d)", os.Geteuid(), stat.Uid)
	}
	if info.Size() > maxControlTokenFileBytes {
		return "", fmt.Errorf("CPAMP_INGRESS_CONTROL_TOKEN_FILE exceeds %d bytes", maxControlTokenFileBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxControlTokenFileBytes+1))
	if err != nil {
		return "", fmt.Errorf("read CPAMP_INGRESS_CONTROL_TOKEN_FILE: %w", err)
	}
	if len(data) > maxControlTokenFileBytes {
		return "", fmt.Errorf("CPAMP_INGRESS_CONTROL_TOKEN_FILE exceeds %d bytes", maxControlTokenFileBytes)
	}
	token := strings.TrimSpace(string(data))
	if token == "" {
		return "", errors.New("CPAMP_INGRESS_CONTROL_TOKEN_FILE is empty")
	}
	return token, nil
}
