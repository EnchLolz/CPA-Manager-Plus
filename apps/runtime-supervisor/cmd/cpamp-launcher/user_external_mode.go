//go:build unix

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	userModeConfigFilename        = ".cpamp-user-mode.json"
	userModeMarkerFilename        = ".cpamp-user-mode-instance"
	userModeRunOwnerFilename      = ".cpamp-instance-home"
	userModeSchemaVersion         = 1
	userModeDeploymentExternal    = "user-external"
	userModeProfileEnvValue       = "linux-user-external"
	defaultUserHTTPAddr           = "127.0.0.1:18317"
	defaultUserManagerAddr        = "127.0.0.1:18319"
	defaultUserIngressControlAddr = "127.0.0.1:18320"
	defaultUserDrainTimeoutSec    = 30
	defaultUserStartupTimeoutSec  = 30
	defaultUserMaxRestarts        = 3
)

type userExternalInstanceConfig struct {
	SchemaVersion      int    `json:"schema_version"`
	DeploymentMode     string `json:"deployment_mode"`
	OwnerUID           int    `json:"owner_uid"`
	OwnerGID           int    `json:"owner_gid"`
	HomeDir            string `json:"home_dir"`
	DataDir            string `json:"data_dir"`
	RunDir             string `json:"run_dir"`
	LogDir             string `json:"log_dir"`
	BackupDir          string `json:"backup_dir"`
	HTTPAddr           string `json:"http_addr"`
	ManagerAddr        string `json:"manager_addr"`
	IngressControlAddr string `json:"ingress_control_addr"`
	PublicOrigin       string `json:"public_origin"`
	DrainTimeoutSec    int    `json:"drain_timeout_sec,omitempty"`
}

func runUserConfigCheckCommand(args []string, environ []string, hooks launcherRuntimeHooks) error {
	envMap := environSliceToMap(environ)
	if err := checkLauncherExecutionPrivilege(LauncherModeNativeUser, hooks); err != nil {
		return err
	}
	opts, err := ParseLauncherCLIArgs(append([]string{"--mode=" + LauncherModeNativeUser}, args...), func(k string) string { return envMap[k] })
	if err != nil {
		return err
	}
	_, err = loadAndValidateUserExternalConfig(opts.HomeDir, envMap)
	return err
}

func parseExplicitPort(label, addr string) (int, error) {
	_, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return 0, fmt.Errorf("invalid %s %q: %w", label, addr, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("invalid port in %s %q (want 1..65535)", label, addr)
	}
	return port, nil
}

func loadAndValidateUserExternalConfig(homeDir string, envMap map[string]string) (userExternalInstanceConfig, error) {
	if os.Geteuid() == RootUID || os.Getuid() == RootUID {
		return userExternalInstanceConfig{}, errors.New("user-external mode refuses to run as root (uid/euid 0); run as the owning non-root user")
	}
	if err := rejectConflictingEmbeddedEnv(envMap); err != nil {
		return userExternalInstanceConfig{}, err
	}
	if err := ensureOwnedNoSymlinkDir(homeDir, os.Getuid()); err != nil {
		return userExternalInstanceConfig{}, fmt.Errorf("validate user-mode home directory %q: %w", homeDir, err)
	}
	cfgPath := filepath.Join(homeDir, userModeConfigFilename)
	f, err := os.OpenFile(cfgPath, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if _, markerErr := os.Lstat(filepath.Join(homeDir, userModeMarkerFilename)); markerErr == nil {
				return userExternalInstanceConfig{}, fmt.Errorf("user-mode configuration %s is missing while user-mode marker exists; restore %s or inspect the instance directory before starting", cfgPath, userModeConfigFilename)
			}
			return userExternalInstanceConfig{}, fmt.Errorf("user-mode configuration %s not found; initialize a user-mode instance explicitly with cpampctl install --user-mode or migrate-from-v1 --user-mode", cfgPath)
		}
		return userExternalInstanceConfig{}, fmt.Errorf("open user-mode configuration %s: %w", cfgPath, err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return userExternalInstanceConfig{}, fmt.Errorf("stat user-mode configuration %s: %w", cfgPath, err)
	}
	if !info.Mode().IsRegular() {
		return userExternalInstanceConfig{}, fmt.Errorf("user-mode configuration %s must be a regular non-symlink file", cfgPath)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return userExternalInstanceConfig{}, fmt.Errorf("user-mode configuration %s has unsafe permissions %04o (expected 0600)", cfgPath, info.Mode().Perm())
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok && int(stat.Uid) != os.Getuid() {
		return userExternalInstanceConfig{}, fmt.Errorf("user-mode configuration %s is owned by uid %d, refusing to run as uid %d", cfgPath, stat.Uid, os.Getuid())
	}

	raw, err := io.ReadAll(io.LimitReader(f, 64*1024))
	if err != nil {
		return userExternalInstanceConfig{}, fmt.Errorf("read user-mode configuration %s: %w", cfgPath, err)
	}
	var cfg userExternalInstanceConfig
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return userExternalInstanceConfig{}, fmt.Errorf("parse user-mode configuration %s: %w", cfgPath, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return userExternalInstanceConfig{}, fmt.Errorf("user-mode configuration %s contains trailing data", cfgPath)
	}
	if cfg.SchemaVersion != userModeSchemaVersion {
		return userExternalInstanceConfig{}, fmt.Errorf("unsupported user-mode schema_version %d (want %d)", cfg.SchemaVersion, userModeSchemaVersion)
	}
	if cfg.DeploymentMode != userModeDeploymentExternal {
		return userExternalInstanceConfig{}, fmt.Errorf("unsupported user-mode deployment_mode %q (want %q)", cfg.DeploymentMode, userModeDeploymentExternal)
	}
	if cfg.OwnerUID <= 0 || cfg.OwnerUID != os.Getuid() {
		return userExternalInstanceConfig{}, fmt.Errorf("user-mode instance owner_uid=%d does not match current uid=%d", cfg.OwnerUID, os.Getuid())
	}
	if cfg.OwnerGID < 0 || cfg.OwnerGID != os.Getgid() {
		return userExternalInstanceConfig{}, fmt.Errorf("user-mode instance owner_gid=%d does not match current gid=%d", cfg.OwnerGID, os.Getgid())
	}

	canonHome := filepath.Clean(homeDir)
	if resolved, evalErr := filepath.EvalSymlinks(canonHome); evalErr == nil {
		canonHome = filepath.Clean(resolved)
	}
	cfgHome := filepath.Clean(strings.TrimSpace(cfg.HomeDir))
	if resolved, evalErr := filepath.EvalSymlinks(cfgHome); evalErr == nil {
		cfgHome = filepath.Clean(resolved)
	}
	if cfgHome == "" || cfgHome != canonHome {
		return userExternalInstanceConfig{}, fmt.Errorf("user-mode configuration home_dir %q does not match target home %q", cfg.HomeDir, canonHome)
	}
	cfg.HomeDir = canonHome

	for name, dirPtr := range map[string]*string{
		"data_dir":   &cfg.DataDir,
		"run_dir":    &cfg.RunDir,
		"log_dir":    &cfg.LogDir,
		"backup_dir": &cfg.BackupDir,
	} {
		val := strings.TrimSpace(*dirPtr)
		if val == "" || !filepath.IsAbs(val) {
			return userExternalInstanceConfig{}, fmt.Errorf("user-mode configuration %s must be an absolute path", name)
		}
		*dirPtr = filepath.Clean(val)
	}

	cfg.HTTPAddr = firstNonEmptyString(strings.TrimSpace(cfg.HTTPAddr), defaultUserHTTPAddr)
	if _, err := parseExplicitPort("user-mode http_addr", cfg.HTTPAddr); err != nil {
		return userExternalInstanceConfig{}, err
	}
	cfg.ManagerAddr, err = ValidateLoopbackListenAddr(firstNonEmptyString(strings.TrimSpace(cfg.ManagerAddr), defaultUserManagerAddr))
	if err != nil {
		return userExternalInstanceConfig{}, fmt.Errorf("invalid user-mode manager_addr: %w", err)
	}
	if _, err := parseExplicitPort("user-mode manager_addr", cfg.ManagerAddr); err != nil {
		return userExternalInstanceConfig{}, err
	}
	cfg.IngressControlAddr, err = ValidateLoopbackListenAddr(firstNonEmptyString(strings.TrimSpace(cfg.IngressControlAddr), defaultUserIngressControlAddr))
	if err != nil {
		return userExternalInstanceConfig{}, fmt.Errorf("invalid user-mode ingress_control_addr: %w", err)
	}
	if _, err := parseExplicitPort("user-mode ingress_control_addr", cfg.IngressControlAddr); err != nil {
		return userExternalInstanceConfig{}, err
	}
	if err := checkDistinctPorts(map[string]string{
		"ingress":         cfg.HTTPAddr,
		"manager":         cfg.ManagerAddr,
		"ingress-control": cfg.IngressControlAddr,
	}); err != nil {
		return userExternalInstanceConfig{}, err
	}

	cfg.PublicOrigin = strings.TrimSpace(cfg.PublicOrigin)
	if cfg.PublicOrigin == "" {
		cfg.PublicOrigin = "http://" + loopbackProbeAddr(cfg.HTTPAddr)
	}
	parsedOrigin, err := url.Parse(cfg.PublicOrigin)
	if err != nil || (parsedOrigin.Scheme != "http" && parsedOrigin.Scheme != "https") || parsedOrigin.Host == "" || parsedOrigin.User != nil || (parsedOrigin.Path != "" && parsedOrigin.Path != "/") || parsedOrigin.RawQuery != "" || parsedOrigin.Fragment != "" {
		return userExternalInstanceConfig{}, fmt.Errorf("invalid user-mode public_origin %q", cfg.PublicOrigin)
	}
	cfg.PublicOrigin = strings.TrimRight(cfg.PublicOrigin, "/")

	if cfg.DrainTimeoutSec <= 0 {
		cfg.DrainTimeoutSec = defaultUserDrainTimeoutSec
	}
	if cfg.DrainTimeoutSec > 90 {
		cfg.DrainTimeoutSec = 90
	}
	return cfg, nil
}

func rejectConflictingEmbeddedEnv(envMap map[string]string) error {
	for _, key := range []string{
		"CPAMP_RUNTIME_URL",
		"CPAMP_RUNTIME_TOKEN_FILE",
		"CPAMP_RUNTIME_TOKEN",
		"CPAMP_RUNTIME_CPA_UID",
		"CPAMP_RUNTIME_CPA_GID",
		"CPAMP_LAUNCHER_CONTROL_URL",
		"CPAMP_LAUNCHER_TOKEN_FILE",
	} {
		if strings.TrimSpace(envMap[key]) != "" {
			return fmt.Errorf("refusing to start user-external mode with conflicting embedded/slot variable %s set", key)
		}
	}
	return nil
}

func ensureOwnedNoSymlinkDir(dir string, expectedUID int) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%q must be a real non-symlink directory", dir)
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok && int(stat.Uid) != expectedUID {
		return fmt.Errorf("%q is owned by uid %d (expected %d)", dir, stat.Uid, expectedUID)
	}
	return nil
}

func ensurePrivateOwnedDirUnder(homeDir, targetDir string, expectedUID int, allowCreate bool) error {
	cleanHome := filepath.Clean(homeDir)
	cleanTarget := filepath.Clean(targetDir)
	rel, err := filepath.Rel(cleanHome, cleanTarget)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		// Walk every path component under homeDir to prevent intermediate symlinks.
		cur := cleanHome
		if rel != "." {
			for _, part := range strings.Split(rel, string(filepath.Separator)) {
				cur = filepath.Join(cur, part)
				info, statErr := os.Lstat(cur)
				if errors.Is(statErr, os.ErrNotExist) {
					if !allowCreate {
						return fmt.Errorf("%q does not exist", cur)
					}
					if mkErr := os.Mkdir(cur, 0o700); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
						return mkErr
					}
					info, statErr = os.Lstat(cur)
				}
				if statErr != nil {
					return statErr
				}
				if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
					return fmt.Errorf("%q must be a real non-symlink directory", cur)
				}
				if stat, ok := info.Sys().(*syscall.Stat_t); ok && int(stat.Uid) != expectedUID {
					return fmt.Errorf("%q is owned by uid %d (expected %d)", cur, stat.Uid, expectedUID)
				}
			}
		}
	} else {
		// Outside homeDir: must already exist (or parent exists & owned) with no symlink leaf and owned by expectedUID.
		info, statErr := os.Lstat(cleanTarget)
		if errors.Is(statErr, os.ErrNotExist) && allowCreate {
			parent := filepath.Dir(cleanTarget)
			if err := ensureOwnedNoSymlinkDir(parent, expectedUID); err != nil {
				return fmt.Errorf("parent directory %q invalid: %w", parent, err)
			}
			if mkErr := os.Mkdir(cleanTarget, 0o700); mkErr != nil {
				return mkErr
			}
			info, statErr = os.Lstat(cleanTarget)
		}
		if statErr != nil {
			return statErr
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("%q must be a real non-symlink directory", cleanTarget)
		}
		if stat, ok := info.Sys().(*syscall.Stat_t); ok && int(stat.Uid) != expectedUID {
			return fmt.Errorf("%q is owned by uid %d (expected %d)", cleanTarget, stat.Uid, expectedUID)
		}
	}
	if err := os.Chmod(cleanTarget, 0o700); err != nil {
		return err
	}
	return nil
}

func bindUserRunDirOwner(runDir, canonHome string) error {
	ownerFile := filepath.Join(runDir, userModeRunOwnerFilename)
	// Atomic O_CREAT|O_EXCL claim prevents two instances with distinct data locks from
	// concurrently claiming and overwriting an unused shared run_dir.
	f, err := os.OpenFile(ownerFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err == nil {
		_, writeErr := io.WriteString(f, canonHome+"\n")
		closeErr := f.Close()
		if writeErr != nil {
			_ = os.Remove(ownerFile)
			return fmt.Errorf("write run-dir owner marker %s: %w", ownerFile, writeErr)
		}
		if closeErr != nil {
			_ = os.Remove(ownerFile)
			return fmt.Errorf("close run-dir owner marker %s: %w", ownerFile, closeErr)
		}
		return nil
	}
	if !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("claim run-dir owner marker %s: %w", ownerFile, err)
	}
	rf, readOpenErr := os.OpenFile(ownerFile, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if readOpenErr != nil {
		return fmt.Errorf("inspect run-dir owner marker %s: %w", ownerFile, readOpenErr)
	}
	defer rf.Close()
	info, statErr := rf.Stat()
	if statErr != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("invalid run-dir owner marker %s", ownerFile)
	}
	raw, readErr := io.ReadAll(io.LimitReader(rf, 4096))
	if readErr != nil {
		return fmt.Errorf("read run-dir owner marker %s: %w", ownerFile, readErr)
	}
	recorded := filepath.Clean(strings.TrimSpace(string(raw)))
	if recorded == "" || recorded != canonHome {
		return fmt.Errorf("run_dir %q is already bound to another instance (%q); configure a dedicated run_dir per instance", runDir, recorded)
	}
	return nil
}

func checkNoConflictingSlotState(cfg userExternalInstanceConfig) error {
	candidates := []string{
		filepath.Join(cfg.DataDir, "runtime", "cpamp", "slot-state.json"),
		filepath.Join(cfg.DataDir, "runtime", "slot-state.json"),
		filepath.Join(cfg.DataDir, "slot-state.json"),
		filepath.Join(cfg.RunDir, "slot-state.json"),
	}
	for _, candidate := range candidates {
		raw, err := os.ReadFile(candidate)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return fmt.Errorf("read existing slot state %s: %w", candidate, err)
		}
		var doc struct {
			State      string `json:"state"`
			ActiveSlot string `json:"active_slot"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return fmt.Errorf("refusing to start user-external instance with unreadable slot state at %s; resolve or recover the system slot state first", candidate)
		}
		state := strings.TrimSpace(strings.ToLower(doc.State))
		if (state != "" && state != "none") || strings.TrimSpace(doc.ActiveSlot) != "" {
			return fmt.Errorf("refusing to start user-external instance: conflicting slot state (%s) found at %s", doc.State, candidate)
		}
	}
	return nil
}

func checkUserPortsAvailable(addrs map[string]string) error {
	for name, addr := range addrs {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return fmt.Errorf("%s address %s is unavailable: %w", name, addr, err)
		}
		_ = ln.Close()
	}
	return nil
}

func loopbackProbeAddr(listenAddr string) string {
	host, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return listenAddr
	}
	switch strings.Trim(strings.TrimSpace(host), "[]") {
	case "", "0.0.0.0", "*":
		return net.JoinHostPort("127.0.0.1", port)
	case "::":
		return net.JoinHostPort("::1", port)
	default:
		return listenAddr
	}
}

func generateUserControlTokenFile(tokenFile string) (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate ingress control token: %w", err)
	}
	token := hex.EncodeToString(buf)
	if err := writeAtomicPrivateFile(tokenFile, []byte(token+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("write ingress control token file: %w", err)
	}
	return token, nil
}

func resolveUserExecutable(override, defaultPath string) (string, error) {
	target := strings.TrimSpace(override)
	if target == "" {
		target = defaultPath
	}
	info, err := os.Lstat(target)
	if err != nil {
		return "", fmt.Errorf("executable %s unavailable: %w", target, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("executable %s must be a regular non-symlink file", target)
	}
	if info.Mode().Perm()&0o111 == 0 {
		return "", fmt.Errorf("executable %s is not executable", target)
	}
	return target, nil
}

func buildUserSafeBaseEnv(envMap map[string]string) []string {
	allowed := []string{
		"PATH", "HOME", "TMPDIR", "TZ", "LANG", "LC_ALL",
		"SSL_CERT_FILE", "SSL_CERT_DIR",
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY",
		"http_proxy", "https_proxy", "no_proxy",
		"GOMEMLIMIT", "GOGC",
	}
	out := make([]string, 0, len(allowed)+16)
	for _, k := range allowed {
		if v := strings.TrimSpace(envMap[k]); v != "" {
			out = append(out, k+"="+v)
		}
	}
	return out
}

func buildUserManagerEnv(cfg userExternalInstanceConfig, tokenFile string, inheritedListenFD int, envMap map[string]string) []string {
	env := buildUserSafeBaseEnv(envMap)
	for _, passthrough := range []string{
		"USAGE_COLLECTOR_MODE",
		"USAGE_POLL_INTERVAL_MS",
		"USAGE_BATCH_SIZE",
		"USAGE_QUERY_LIMIT",
		"USAGE_CORS_ORIGINS",
		"USAGE_RESP_TLS_SKIP_VERIFY",
	} {
		if v := strings.TrimSpace(envMap[passthrough]); v != "" {
			env = append(env, passthrough+"="+v)
		}
	}
	env = append(env,
		"HTTP_ADDR="+cfg.ManagerAddr,
		"CPAMP_DATA_DIR="+cfg.DataDir,
		"USAGE_DB_PATH="+filepath.Join(cfg.DataDir, "usage.sqlite"),
		"CPA_MANAGER_DATA_KEY_PATH="+filepath.Join(cfg.DataDir, "data.key"),
		"CPAMP_INGRESS_CONTROL_URL=http://"+cfg.IngressControlAddr,
		"CPAMP_INGRESS_CONTROL_TOKEN_FILE="+tokenFile,
		"CPAMP_INGRESS_CONTROL_REQUIRE_TOKEN=1",
		"CPAMP_DEPLOYMENT_PROFILE="+userModeProfileEnvValue,
		"CPAMP_PUBLIC_ORIGIN="+cfg.PublicOrigin,
	)
	if inheritedListenFD >= 3 {
		env = append(env, fmt.Sprintf("CPAMP_MANAGER_LISTEN_FD=%d", inheritedListenFD))
	}
	return env
}

func buildUserIngressEnv(cfg userExternalInstanceConfig, tokenFile string, inheritedControlFD int, envMap map[string]string) []string {
	env := buildUserSafeBaseEnv(envMap)
	env = append(env,
		"CPAMP_INGRESS_ADDR="+cfg.HTTPAddr,
		"CPAMP_MANAGER_URL=http://"+cfg.ManagerAddr,
		"CPAMP_GATEWAY_URL=http://127.0.0.1:1",
		"CPAMP_INGRESS_CONTROL_ADDR="+cfg.IngressControlAddr,
		"CPAMP_INGRESS_CONTROL_TOKEN_FILE="+tokenFile,
		"CPAMP_INGRESS_CONTROL_REQUIRE_TOKEN=1",
		"CPAMP_INGRESS_DISABLE_GATEWAY=1",
		fmt.Sprintf("CPAMP_INGRESS_SHUTDOWN_TIMEOUT=%ds", cfg.DrainTimeoutSec),
	)
	if inheritedControlFD >= 3 {
		env = append(env, fmt.Sprintf("CPAMP_INGRESS_CONTROL_LISTEN_FD=%d", inheritedControlFD))
	}
	return env
}

type managedUserChild struct {
	name           string
	bin            string
	dir            string
	env            []string
	pidFile        string
	extraFilesFunc func() ([]*os.File, func(), error)

	mu     sync.Mutex
	cmd    *exec.Cmd
	pid    int
	exited bool
	done   chan error
}

func (c *managedUserChild) start() error {
	c.mu.Lock()
	var extraFiles []*os.File
	var closeExtra func()
	if c.extraFilesFunc != nil {
		var err error
		extraFiles, closeExtra, err = c.extraFilesFunc()
		if err != nil {
			c.mu.Unlock()
			return fmt.Errorf("prepare %s listener fd: %w", c.name, err)
		}
	}
	cmd := exec.Command(c.bin)
	cmd.Dir = c.dir
	cmd.Env = c.env
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.ExtraFiles = extraFiles
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		if closeExtra != nil {
			closeExtra()
		}
		c.mu.Unlock()
		return fmt.Errorf("start %s: %w", c.name, err)
	}
	// Parent closes its duplicate FD immediately after child inherits it.
	if closeExtra != nil {
		closeExtra()
	}
	pid := cmd.Process.Pid
	done := make(chan error, 1)
	c.cmd = cmd
	c.pid = pid
	c.exited = false
	c.done = done
	c.mu.Unlock()

	go func(childCmd *exec.Cmd, childPID int, ch chan error) {
		waitErr := childCmd.Wait()
		c.mu.Lock()
		if c.pid == childPID {
			c.exited = true
			c.pid = 0
			c.cmd = nil
		}
		c.mu.Unlock()
		ch <- waitErr
		close(ch)
	}(cmd, pid, done)

	if err := writeNativePIDRecord(c.pidFile, pid); err != nil {
		c.stop(5 * time.Second)
		return fmt.Errorf("write %s pid record: %w", c.name, err)
	}
	return nil
}

func (c *managedUserChild) currentPID() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.exited {
		return 0
	}
	return c.pid
}

func (c *managedUserChild) doneChan() <-chan error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.done
}

func (c *managedUserChild) stop(timeout time.Duration) {
	c.mu.Lock()
	pid := c.pid
	exited := c.exited
	done := c.done
	c.mu.Unlock()

	defer func() {
		_ = os.Remove(c.pidFile)
	}()

	if pid <= 0 || exited || done == nil {
		return
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		c.mu.Lock()
		stillAlive := !c.exited && c.pid == pid
		c.mu.Unlock()
		if stillAlive {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			killTimer := time.NewTimer(5 * time.Second)
			select {
			case <-done:
			case <-killTimer.C:
			}
			killTimer.Stop()
		}
	}
	// Ensure no descendant lingers inside the process group before returning.
	// Only signal the group while it is confirmed alive (Kill(-pid, 0) == nil);
	// since the leader was just reaped by us and we never reuse exited PIDs,
	// any surviving group member belongs to this child.
	if err := syscall.Kill(-pid, 0); err == nil {
		_ = syscall.Kill(-pid, syscall.SIGTERM)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if errors.Is(syscall.Kill(-pid, 0), syscall.ESRCH) {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if err := syscall.Kill(-pid, 0); err == nil {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
	}
}

func waitForUserManagerReady(ctx context.Context, client *http.Client, managerAddr string, childDone <-chan error, timeout time.Duration) (bool, error) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()

	check := func() (ready bool, committed bool) {
		// Pre-commit Fresh serves /.well-known/cpamp-bootstrap == 200 (while /health may be 200 or 503).
		// Committed Fresh and completed Upgrade retire /.well-known/cpamp-bootstrap to 404 and serve /health == 200.
		status := probeHTTPStatusCode(ctx, client, "http://"+managerAddr+"/health", "")
		if status != http.StatusOK && status != http.StatusServiceUnavailable {
			return false, false
		}
		bootstrapStatus := probeHTTPStatusCode(ctx, client, "http://"+managerAddr+"/.well-known/cpamp-bootstrap", "")
		if bootstrapStatus == http.StatusOK {
			return true, false
		}
		if status == http.StatusOK && bootstrapStatus == http.StatusNotFound {
			return true, true
		}
		return false, false
	}
	if ready, committed := check(); ready {
		return committed, nil
	}
	for {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case err := <-childDone:
			if err != nil {
				return false, fmt.Errorf("manager exited during startup: %w", err)
			}
			return false, errors.New("manager exited during startup")
		case <-deadline.C:
			return false, fmt.Errorf("timed out waiting for manager readiness on %s", managerAddr)
		case <-ticker.C:
			if ready, committed := check(); ready {
				return committed, nil
			}
		}
	}
}

func waitForUserIngressReady(ctx context.Context, client *http.Client, httpAddr, controlAddr, controlToken string, managerCommitted bool, ingressDone, managerDone <-chan error, timeout time.Duration) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()

	publicProbe := loopbackProbeAddr(httpAddr)
	check := func() bool {
		pubCode := probeHTTPStatusCode(ctx, client, "http://"+publicProbe+"/health", "")
		if managerCommitted {
			if pubCode != http.StatusOK {
				return false
			}
		} else if pubCode != http.StatusOK && pubCode != http.StatusServiceUnavailable {
			return false
		}
		ctrlCode, ctrlBody := probeHTTPStatusAndBody(ctx, client, "http://"+controlAddr+"/internal/routing/fresh", controlToken)
		if ctrlCode != http.StatusOK {
			return false
		}
		var routeState struct {
			Committed bool   `json:"committed"`
			Target    string `json:"target"`
		}
		if err := json.Unmarshal(ctrlBody, &routeState); err != nil {
			return false
		}
		if managerCommitted {
			return routeState.Committed && strings.TrimSpace(routeState.Target) != ""
		}
		return true
	}
	if check() {
		return nil
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-ingressDone:
			if err != nil {
				return fmt.Errorf("ingress exited during startup: %w", err)
			}
			return errors.New("ingress exited during startup")
		case err := <-managerDone:
			if err != nil {
				return fmt.Errorf("manager exited while waiting for ingress: %w", err)
			}
			return errors.New("manager exited while waiting for ingress")
		case <-deadline.C:
			return fmt.Errorf("timed out waiting for ingress readiness on %s (control %s)", httpAddr, controlAddr)
		case <-ticker.C:
			if check() {
				return nil
			}
		}
	}
}

func probeHTTPStatusCode(ctx context.Context, client *http.Client, rawURL, bearerToken string) int {
	code, _ := probeHTTPStatusAndBody(ctx, client, rawURL, bearerToken)
	return code
}

func probeHTTPStatusAndBody(ctx context.Context, client *http.Client, rawURL, bearerToken string) (int, []byte) {
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, nil
	}
	if bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+bearerToken)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
	_ = resp.Body.Close()
	return resp.StatusCode, body
}

func triggerUserIngressDrain(client *http.Client, controlAddr, controlToken string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+controlAddr+"/internal/drain", nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+controlToken)
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	_ = resp.Body.Close()
}

func writeUserReadyFile(path string, cfg userExternalInstanceConfig, managerPID, ingressPID int, tokenFile string) error {
	body := fmt.Sprintf(
		"mode=%s\nlauncher_pid=%d\nmanager_pid=%d\ningress_pid=%d\nhttp_addr=%s\nmanager_addr=%s\ningress_control_addr=%s\npublic_origin=%s\ncontrol_token_file=%s\ndrain_timeout_sec=%d\n",
		userModeDeploymentExternal,
		os.Getpid(),
		managerPID,
		ingressPID,
		cfg.HTTPAddr,
		cfg.ManagerAddr,
		cfg.IngressControlAddr,
		cfg.PublicOrigin,
		tokenFile,
		cfg.DrainTimeoutSec,
	)
	return writeAtomicPrivateFile(path, []byte(body), 0o600)
}

func parsePositiveIntEnv(raw string, fallback int) int {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fallback
	}
	v, err := strconv.Atoi(trimmed)
	if err != nil || v <= 0 {
		return fallback
	}
	return v
}

func checkUserModeUpgradeLock(homeDir string, envMap map[string]string) error {
	lockDir := filepath.Join(homeDir, ".upgrade.lock")
	info, err := os.Lstat(lockDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("inspect upgrade lock %s: %w", lockDir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("unexpected non-directory upgrade lock %s", lockDir)
	}
	// Never admit any launch while binaries are actively being swapped.
	if _, swapErr := os.Lstat(filepath.Join(lockDir, "swapping")); swapErr == nil {
		return checkNativeUpgradeSwapLock(homeDir)
	}
	// During post-swap candidate startup inside user-mode upgrade, admit ONLY the
	// caller that holds the per-upgrade 0600 candidate token while blocking all other starts.
	supplied := strings.TrimSpace(envMap["CPAMP_USER_UPGRADE_CANDIDATE_TOKEN"])
	if supplied != "" {
		tokFile := filepath.Join(lockDir, "candidate.token")
		f, openErr := os.OpenFile(tokFile, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
		if openErr == nil {
			defer f.Close()
			if st, statErr := f.Stat(); statErr == nil && st.Mode().IsRegular() && st.Mode().Perm()&0o077 == 0 {
				if raw, readErr := io.ReadAll(io.LimitReader(f, 512)); readErr == nil {
					expected := strings.TrimSpace(string(raw))
					if expected != "" && len(supplied) == len(expected) && subtle.ConstantTimeCompare([]byte(supplied), []byte(expected)) == 1 {
						return nil
					}
				}
			}
		}
	}
	return checkNativeUpgradeSwapLock(homeDir)
}

func runNativeUserLauncher(opts LauncherCLIOptions, environ []string, _ launcherRuntimeHooks) error {
	envMap := environSliceToMap(environ)

	if err := checkUserModeUpgradeLock(opts.HomeDir, envMap); err != nil {
		return err
	}
	cfg, err := loadAndValidateUserExternalConfig(opts.HomeDir, envMap)
	if err != nil {
		return err
	}

	// Data directory must already exist and belong to the current user; never
	// silently synthesize an empty database directory on start.
	if err := ensurePrivateOwnedDirUnder(cfg.HomeDir, cfg.DataDir, os.Getuid(), false); err != nil {
		return fmt.Errorf("user-mode data directory %q is missing or invalid (run cpampctl install --user-mode or migrate-from-v1 --user-mode first): %w", cfg.DataDir, err)
	}
	if err := ensurePrivateOwnedDirUnder(cfg.HomeDir, cfg.RunDir, os.Getuid(), true); err != nil {
		return fmt.Errorf("prepare user-mode run directory %q: %w", cfg.RunDir, err)
	}
	if err := ensurePrivateOwnedDirUnder(cfg.HomeDir, cfg.LogDir, os.Getuid(), true); err != nil {
		return fmt.Errorf("prepare user-mode log directory %q: %w", cfg.LogDir, err)
	}
	if err := bindUserRunDirOwner(cfg.RunDir, cfg.HomeDir); err != nil {
		return err
	}

	unlock, err := lockSlotInstance(cfg.DataDir)
	if err != nil {
		return fmt.Errorf("acquire user-mode instance lock on %s: %w", cfg.DataDir, err)
	}
	defer unlock()

	// Check slot state strictly under the instance lock to avoid TOCTOU races.
	if err := checkNoConflictingSlotState(cfg); err != nil {
		return err
	}

	// Bind BOTH private loopback listeners (Manager + Ingress control) exclusively in
	// the launcher BEFORE starting children so neither bearer-authenticated endpoint
	// can be hijacked on a shared host across startup or child restarts.
	mgrTCPListener, err := net.Listen("tcp", cfg.ManagerAddr)
	if err != nil {
		return fmt.Errorf("manager address %s is unavailable: %w", cfg.ManagerAddr, err)
	}
	defer mgrTCPListener.Close()
	mgrLn, ok := mgrTCPListener.(*net.TCPListener)
	if !ok {
		return fmt.Errorf("unexpected non-TCP listener for %s", cfg.ManagerAddr)
	}

	ctrlTCPListener, err := net.Listen("tcp", cfg.IngressControlAddr)
	if err != nil {
		return fmt.Errorf("ingress-control address %s is unavailable: %w", cfg.IngressControlAddr, err)
	}
	defer ctrlTCPListener.Close()
	tcpLn, ok := ctrlTCPListener.(*net.TCPListener)
	if !ok {
		return fmt.Errorf("unexpected non-TCP listener for %s", cfg.IngressControlAddr)
	}

	if err := checkUserPortsAvailable(map[string]string{
		"ingress": cfg.HTTPAddr,
	}); err != nil {
		return err
	}

	binDir := filepath.Join(cfg.HomeDir, "bin")
	managerBin, err := resolveUserExecutable(envMap["CPAMP_MANAGER_BIN"], filepath.Join(binDir, "cpamp"))
	if err != nil {
		return err
	}
	ingressBin, err := resolveUserExecutable(envMap["CPAMP_INGRESS_BIN"], filepath.Join(binDir, "cpamp-ingress"))
	if err != nil {
		return err
	}

	tokenFile := filepath.Join(cfg.RunDir, "ingress-control.token")
	controlToken, err := generateUserControlTokenFile(tokenFile)
	if err != nil {
		return err
	}

	launcherPIDFile := filepath.Join(cfg.RunDir, "cpamp.pid")
	managerPIDFile := filepath.Join(cfg.RunDir, "manager.pid")
	ingressPIDFile := filepath.Join(cfg.RunDir, "ingress.pid")
	readyFile := filepath.Join(cfg.RunDir, "launcher.ready")
	drainFile := filepath.Join(cfg.RunDir, "launcher.drain")

	_ = os.Remove(readyFile)
	if err := writeAtomicPrivateFile(drainFile, []byte(fmt.Sprintf("%d\n", cfg.DrainTimeoutSec)), 0o600); err != nil {
		_ = os.Remove(tokenFile)
		return fmt.Errorf("write drain file: %w", err)
	}
	if err := writeNativePIDRecord(launcherPIDFile, os.Getpid()); err != nil {
		_ = os.Remove(drainFile)
		_ = os.Remove(tokenFile)
		return fmt.Errorf("write launcher pid record: %w", err)
	}

	startupTimeout := time.Duration(parsePositiveIntEnv(envMap["CPAMP_STARTUP_TIMEOUT_SEC"], defaultUserStartupTimeoutSec)) * time.Second
	maxRestarts := parsePositiveIntEnv(envMap["CPAMP_MAX_RESTARTS"], defaultUserMaxRestarts)
	probeClient := newLoopbackNoProxyHTTPClient(2 * time.Second)

	ctx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stopSignals()

	managerChild := &managedUserChild{
		name:    "manager",
		bin:     managerBin,
		dir:     cfg.DataDir,
		env:     buildUserManagerEnv(cfg, tokenFile, 3, envMap),
		pidFile: managerPIDFile,
		extraFilesFunc: func() ([]*os.File, func(), error) {
			dupFile, err := mgrLn.File()
			if err != nil {
				return nil, nil, err
			}
			return []*os.File{dupFile}, func() { _ = dupFile.Close() }, nil
		},
	}
	ingressChild := &managedUserChild{
		name:    "ingress",
		bin:     ingressBin,
		dir:     cfg.HomeDir,
		env:     buildUserIngressEnv(cfg, tokenFile, 3, envMap),
		pidFile: ingressPIDFile,
		extraFilesFunc: func() ([]*os.File, func(), error) {
			dupFile, err := tcpLn.File()
			if err != nil {
				return nil, nil, err
			}
			return []*os.File{dupFile}, func() { _ = dupFile.Close() }, nil
		},
	}

	cleanupAll := func() {
		_ = os.Remove(readyFile)
		if ingressChild.currentPID() > 0 {
			triggerUserIngressDrain(probeClient, cfg.IngressControlAddr, controlToken)
			ingressChild.stop(time.Duration(cfg.DrainTimeoutSec+5) * time.Second)
		}
		if managerChild.currentPID() > 0 {
			managerChild.stop(15 * time.Second)
		}
		_ = os.Remove(managerPIDFile)
		_ = os.Remove(ingressPIDFile)
		_ = os.Remove(launcherPIDFile)
		_ = os.Remove(drainFile)
		_ = os.Remove(tokenFile)
	}
	defer cleanupAll()

	if err := managerChild.start(); err != nil {
		return err
	}
	mgrCommitted, err := waitForUserManagerReady(ctx, probeClient, cfg.ManagerAddr, managerChild.doneChan(), startupTimeout)
	if err != nil {
		return err
	}

	if err := ingressChild.start(); err != nil {
		return err
	}
	if err := waitForUserIngressReady(ctx, probeClient, cfg.HTTPAddr, cfg.IngressControlAddr, controlToken, mgrCommitted, ingressChild.doneChan(), managerChild.doneChan(), startupTimeout); err != nil {
		return err
	}

	if err := writeUserReadyFile(readyFile, cfg, managerChild.currentPID(), ingressChild.currentPID(), tokenFile); err != nil {
		return fmt.Errorf("write ready file: %w", err)
	}

	restarts := 0
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-managerChild.doneChan():
			_ = os.Remove(readyFile)
			if ctx.Err() != nil {
				return nil
			}
			restarts++
			if restarts > maxRestarts {
				if err != nil {
					return fmt.Errorf("manager exited (%v) and exceeded max restarts (%d)", err, maxRestarts)
				}
				return fmt.Errorf("manager exited unexpectedly and exceeded max restarts (%d)", maxRestarts)
			}
			if startErr := managerChild.start(); startErr != nil {
				return startErr
			}
			var readyErr error
			mgrCommitted, readyErr = waitForUserManagerReady(ctx, probeClient, cfg.ManagerAddr, managerChild.doneChan(), startupTimeout)
			if readyErr != nil {
				return readyErr
			}
			if readyErr = waitForUserIngressReady(ctx, probeClient, cfg.HTTPAddr, cfg.IngressControlAddr, controlToken, mgrCommitted, ingressChild.doneChan(), managerChild.doneChan(), startupTimeout); readyErr != nil {
				return readyErr
			}
			if writeErr := writeUserReadyFile(readyFile, cfg, managerChild.currentPID(), ingressChild.currentPID(), tokenFile); writeErr != nil {
				return writeErr
			}
		case err := <-ingressChild.doneChan():
			_ = os.Remove(readyFile)
			if ctx.Err() != nil {
				return nil
			}
			restarts++
			if restarts > maxRestarts {
				if err != nil {
					return fmt.Errorf("ingress exited (%v) and exceeded max restarts (%d)", err, maxRestarts)
				}
				return fmt.Errorf("ingress exited unexpectedly and exceeded max restarts (%d)", maxRestarts)
			}
			if startErr := ingressChild.start(); startErr != nil {
				return startErr
			}
			// Re-check Manager commit state in case Fresh committed before Ingress restarted.
			var mgrErr error
			mgrCommitted, mgrErr = waitForUserManagerReady(ctx, probeClient, cfg.ManagerAddr, managerChild.doneChan(), startupTimeout)
			if mgrErr != nil {
				return mgrErr
			}
			if readyErr := waitForUserIngressReady(ctx, probeClient, cfg.HTTPAddr, cfg.IngressControlAddr, controlToken, mgrCommitted, ingressChild.doneChan(), managerChild.doneChan(), startupTimeout); readyErr != nil {
				return readyErr
			}
			if writeErr := writeUserReadyFile(readyFile, cfg, managerChild.currentPID(), ingressChild.currentPID(), tokenFile); writeErr != nil {
				return writeErr
			}
		}
	}
}
