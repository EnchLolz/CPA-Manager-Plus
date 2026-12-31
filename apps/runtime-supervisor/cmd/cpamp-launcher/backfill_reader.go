//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	backfillReaderSocket       = "/run/cpamp-backfill/reader.sock"
	backfillDockerSourcePrefix = "/upgrade/source/"
)

type backfillReaderCheckResult struct {
	Required       bool
	SourcePath     string
	SourceDBSHA256 string
}

// configureBackfillReader inspects whether a completed deferred upgrade still
// has pending historical backfill work and, if so, wires the root-executed
// read-only backfill-reader helper while keeping Manager unprivileged.
//
// It runs before the central child reaper starts, so exec.Cmd.Output cannot
// race Wait4(-1). When CPAMP_BACKFILL_READER_SOCKET is unset, it returns
// immediately with zero overhead on normal boots.
func configureBackfillReader(ctx context.Context, cfg *SupervisorConfig) error {
	env := parseEnvironMap(cfg.ManagerSpec.Env)
	socket := strings.TrimSpace(env["CPAMP_BACKFILL_READER_SOCKET"])
	if socket == "" {
		return nil
	}
	if err := validateBackfillReaderSocket(socket, cfg.NativeMode, cfg.NativeRunDir); err != nil {
		return err
	}

	// While an upgrade wizard is still active (stage != complete), historical
	// backfill never runs; strip backfill env vars from Manager for this boot.
	if cfg.UpgradeSpec != nil {
		cfg.ManagerSpec.Env = stripBackfillEnvVars(cfg.ManagerSpec.Env)
		return nil
	}

	checkCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(checkCtx, cfg.ManagerSpec.Executable, "upgrade", "backfill-reader", "--check")
	cmd.Dir = cfg.ManagerSpec.Dir
	cmd.Env = cfg.ManagerSpec.Env
	cmd.SysProcAttr = buildBackfillCheckSysProcAttr(cfg.ManagerSpec, cfg.SetCredentials)

	output, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("cannot inspect deferred historical backfill state: %w", err)
	}
	checkRes, err := decodeBackfillReaderCheck(output)
	if err != nil {
		return err
	}
	if !checkRes.Required {
		cfg.ManagerSpec.Env = stripBackfillEnvVars(cfg.ManagerSpec.Env)
		return nil
	}

	sourcePath, err := validateBackfillSourcePath(checkRes.SourcePath, cfg.NativeMode)
	if err != nil {
		return err
	}
	if !isBackfillLowerHex64(checkRes.SourceDBSHA256) {
		return errors.New("deferred historical backfill check returned invalid sourceDbSha256")
	}

	// Ensure Manager sees only CPAMP_BACKFILL_READER_SOCKET and no other CPAMP_BACKFILL_* vars.
	cfg.ManagerSpec.Env = withBackfillEnvOverrides(stripBackfillEnvVars(cfg.ManagerSpec.Env), map[string]string{
		"CPAMP_BACKFILL_READER_SOCKET": socket,
	})

	forbiddenTargetDir := "/data"
	if trimmedDir := strings.TrimSpace(cfg.ManagerSpec.Dir); trimmedDir != "" {
		forbiddenTargetDir = filepath.Clean(trimmedDir)
	}

	readerEnvMap := baseScratchEnv(env)
	readerEnvMap["CPAMP_BACKFILL_READER_SOCKET"] = socket
	readerEnvMap["CPAMP_BACKFILL_SOURCE_PATH"] = sourcePath
	readerEnvMap["CPAMP_BACKFILL_SOURCE_SHA256"] = checkRes.SourceDBSHA256
	readerEnvMap["CPAMP_BACKFILL_FORBIDDEN_TARGET_DIR"] = forbiddenTargetDir
	if !cfg.NativeMode {
		readerEnvMap["CPAMP_BACKFILL_ALLOWED_SOURCE_ROOT"] = filepath.Clean(backfillDockerSourcePrefix)
	}
	readerEnvMap["CPAMP_BACKFILL_MANAGER_UID"] = strconv.Itoa(cfg.ManagerSpec.UID)
	readerEnvMap["CPAMP_BACKFILL_MANAGER_GID"] = strconv.Itoa(cfg.ManagerSpec.GID)
	readerEnv := formatEnvMap(readerEnvMap)
	workerUID := RootUID
	workerGID := RootGID
	clearSupp := true
	if cfg.NativeMode {
		clearSupp = false
		if os.Geteuid() != RootUID {
			workerUID = cfg.ManagerSpec.UID
			workerGID = cfg.ManagerSpec.GID
		}
	}

	cfg.BackfillReaderSocket = socket
	cfg.BackfillReaderSpec = &ChildSpec{
		Name:       "backfill-reader",
		Prefix:     "[backfill-reader] ",
		Executable: cfg.ManagerSpec.Executable,
		Args:       []string{"upgrade", "backfill-reader"},
		Dir:        cfg.ManagerSpec.Dir,
		Env:        readerEnv,
		UID:        workerUID,
		GID:        workerGID,
		ClearSupp:  clearSupp,
		HasUmask:   true,
		Umask:      0o077,
	}
	return nil
}

func buildBackfillCheckSysProcAttr(spec ChildSpec, setCreds bool) *syscall.SysProcAttr {
	attr := &syscall.SysProcAttr{
		Setpgid: true,
	}
	if setCreds {
		attr.Credential = &syscall.Credential{
			Uid:    uint32(spec.UID),
			Gid:    uint32(spec.GID),
			Groups: []uint32{},
		}
	}
	return attr
}

func validateBackfillReaderSocket(socket string, nativeMode bool, nativeRunDir string) error {
	if !nativeMode {
		if socket != backfillReaderSocket {
			return errors.New("CPAMP_BACKFILL_READER_SOCKET must use the image-owned backfill socket")
		}
		return nil
	}
	if socket == backfillReaderSocket {
		return nil
	}
	if trimmed := strings.TrimSpace(nativeRunDir); trimmed != "" {
		cleanedRunDir := filepath.Clean(trimmed)
		expected := filepath.Join(cleanedRunDir, "cpamp-backfill", "reader.sock")
		if filepath.IsAbs(cleanedRunDir) && socket == expected {
			return nil
		}
	}
	return errors.New("CPAMP_BACKFILL_READER_SOCKET must use the runtime-owned backfill socket")
}

func validateBackfillSourcePath(raw string, nativeMode bool) (string, error) {
	if raw == "" || strings.TrimSpace(raw) != raw || strings.ContainsRune(raw, 0) {
		return "", errors.New("deferred historical backfill check returned invalid sourcePath")
	}
	if !filepath.IsAbs(raw) || filepath.Clean(raw) != raw || raw == "/" {
		return "", errors.New("deferred historical backfill check sourcePath must be a clean absolute path")
	}
	if !nativeMode {
		if !strings.HasPrefix(raw, backfillDockerSourcePrefix) || len(raw) <= len(backfillDockerSourcePrefix) {
			return "", errors.New("deferred historical backfill sourcePath must reside under /upgrade/source/")
		}
	}
	return raw, nil
}

func decodeBackfillReaderCheck(data []byte) (backfillReaderCheckResult, error) {
	var doc struct {
		Required       *bool  `json:"required"`
		SourcePath     string `json:"sourcePath"`
		SourceDBSHA256 string `json:"sourceDbSha256"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&doc); err != nil || doc.Required == nil {
		return backfillReaderCheckResult{}, errors.New("invalid deferred historical backfill check response")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return backfillReaderCheckResult{}, errors.New("invalid trailing deferred historical backfill check response")
	}
	return backfillReaderCheckResult{
		Required:       *doc.Required,
		SourcePath:     doc.SourcePath,
		SourceDBSHA256: doc.SourceDBSHA256,
	}, nil
}

func stripBackfillEnvVars(env []string) []string {
	clean := make([]string, 0, len(env))
	for _, item := range env {
		if !strings.HasPrefix(item, "CPAMP_BACKFILL_") {
			clean = append(clean, item)
		}
	}
	return clean
}

func withBackfillEnvOverrides(base []string, overrides map[string]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	for _, item := range base {
		key, _, ok := strings.Cut(item, "=")
		if ok {
			if _, replaced := overrides[key]; replaced {
				continue
			}
		}
		out = append(out, item)
	}
	for _, key := range []string{
		"CPAMP_BACKFILL_ALLOWED_SOURCE_ROOT",
		"CPAMP_BACKFILL_FORBIDDEN_TARGET_DIR",
		"CPAMP_BACKFILL_MANAGER_GID",
		"CPAMP_BACKFILL_MANAGER_UID",
		"CPAMP_BACKFILL_READER_SOCKET",
		"CPAMP_BACKFILL_SOURCE_PATH",
		"CPAMP_BACKFILL_SOURCE_SHA256",
	} {
		if val, ok := overrides[key]; ok && val != "" {
			out = append(out, key+"="+val)
		}
	}
	return out
}

func isBackfillLowerHex64(raw string) bool {
	if len(raw) != 64 {
		return false
	}
	for i := range len(raw) {
		ch := raw[i]
		if (ch < '0' || ch > '9') && (ch < 'a' || ch > 'f') {
			return false
		}
	}
	return true
}

func backfillReaderHealthOK(ctx context.Context, socketPath string, timeout time.Duration) bool {
	if timeout <= 0 {
		timeout = 250 * time.Millisecond
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	transport := &http.Transport{
		DialContext: func(dCtx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			d.Timeout = timeout
			return d.DialContext(dCtx, "unix", socketPath)
		},
		DisableKeepAlives: true,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, "http://backfill-reader/healthz", nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var respBody struct {
		OK bool `json:"ok"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&respBody); err != nil {
		return false
	}
	return respBody.OK
}

func removeStaleBackfillReaderSocket(socketPath string) error {
	cleaned := strings.TrimSpace(socketPath)
	if cleaned == "" {
		return nil
	}
	info, err := os.Lstat(cleaned)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSocket == 0 {
		return nil
	}
	if conn, dialErr := net.DialTimeout("unix", cleaned, 100*time.Millisecond); dialErr == nil {
		_ = conn.Close()
		return nil
	}
	if err := os.Remove(cleaned); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
