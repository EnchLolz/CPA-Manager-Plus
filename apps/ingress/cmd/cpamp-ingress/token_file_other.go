//go:build !unix

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const maxControlTokenFileBytes = 4096

func readPrivateControlTokenFile(tokenFile string) (string, error) {
	info, err := os.Lstat(tokenFile)
	if err != nil {
		return "", fmt.Errorf("read CPAMP_INGRESS_CONTROL_TOKEN_FILE: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("CPAMP_INGRESS_CONTROL_TOKEN_FILE must be a regular non-symlink file")
	}
	f, err := os.Open(tokenFile)
	if err != nil {
		return "", fmt.Errorf("read CPAMP_INGRESS_CONTROL_TOKEN_FILE: %w", err)
	}
	defer f.Close()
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
