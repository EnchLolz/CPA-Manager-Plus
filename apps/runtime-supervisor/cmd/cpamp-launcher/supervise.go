//go:build unix

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// ChildSpec defines how a supervised process is launched.
type ChildSpec struct {
	Name       string
	Prefix     string
	Executable string
	Args       []string
	Dir        string
	Env        []string
	UID        int
	GID        int
	ClearSupp  bool
	HasUmask   bool
	Umask      int
}

// SupervisorConfig configures the process supervisor for the three child services.
type SupervisorConfig struct {
	SupervisorSpec            ChildSpec
	ManagerSpec               ChildSpec
	UpgradeSpec               *ChildSpec
	UpgradeSocket             string
	BackfillReaderSpec        *ChildSpec
	BackfillReaderSocket      string
	NativeMode                bool
	NativeRunDir              string
	IngressSpec               ChildSpec
	SupervisorTCPAddr         string
	SupervisorReadyFunc       func(ctx context.Context) bool
	SupervisorReadyCheckFunc  func(ctx context.Context) error
	nativeListener            *nativeRuntimeListenerConfig
	ManagerHealthURL          string
	IngressPublicTCPAddr      string
	IngressAdminTCPAddr       string
	Timings                   TimingConfig
	Stdout                    io.Writer
	Stderr                    io.Writer
	SetCredentials            bool
	BeforeSupervisorStart     func(context.Context, ChildSpec) (ChildSpec, error)
	SlotControl               *SlotControlServer
	SlotStore                 *SlotStore
	DestinationRoot           string
	GatewayAuthDir            string
	BaseInstallRoot           string
	BaseVersion               string
	ActiveSlot                string
	CurrentLauncherPath       string
	LauncherArgs              []string
	BaseEnviron               []string
	Trial                     *TrialWatchdogConfig
	OnChildStart              func(name string, pid int)
	OnAllReady                func()
	OnBeforeExec              func()
	beforeTrialCommit         func()
	beforeTrialFailurePublish func()
}

type nativeRuntimeListenerConfig struct {
	bind  func(context.Context) (*os.File, nativeListenerIdentity, error)
	probe func(context.Context, *managedService) error
}

type nativeListenerIdentity struct {
	addr  netip.AddrPort
	inode uint64
	uid   uint32
}

// NewSupervisorConfig builds the production SupervisorConfig from PreparedRuntime
// and the launcher's environment.
func NewSupervisorConfig(prepared *PreparedRuntime, environ []string) SupervisorConfig {
	envMap := parseEnvironMap(environ)
	getenv := func(k string) string { return envMap[k] }
	timings := (TimingConfig{}).withDefaults(getenv)
	var preparedCopy PreparedRuntime
	if prepared != nil {
		preparedCopy = *prepared
	}
	mgrEnv, ingEnv := applyAdaptiveMemoryBudget(&preparedCopy, envMap, DetectEffectiveMemoryLimitBytes())

	return SupervisorConfig{
		SupervisorSpec: ChildSpec{
			Name:       "supervisor",
			Prefix:     "[supervisor] ",
			Executable: DefaultSupervisorExecutablePath,
			Dir:        preparedCopy.GatewayDir,
			Env:        BuildSupervisorChildEnv(&preparedCopy, envMap),
			UID:        RootUID,
			GID:        RootGID,
			ClearSupp:  false,
		},
		ManagerSpec: ChildSpec{
			Name:       "manager",
			Prefix:     "[manager] ",
			Executable: DefaultManagerExecutablePath,
			Dir:        preparedCopy.DataDir,
			Env:        BuildManagerChildEnv(&preparedCopy, mgrEnv),
			UID:        preparedCopy.ManagerUID,
			GID:        preparedCopy.ManagerGID,
			ClearSupp:  true,
			HasUmask:   true,
			Umask:      0o077,
		},
		IngressSpec: ChildSpec{
			Name:       "ingress",
			Prefix:     "[ingress] ",
			Executable: DefaultIngressExecutablePath,
			Dir:        "/",
			Env:        BuildIngressChildEnv(timings.DrainTimeout, ingEnv),
			UID:        preparedCopy.IngressUID,
			GID:        preparedCopy.IngressGID,
			ClearSupp:  true,
		},
		SupervisorTCPAddr:     preparedCopy.RuntimeAddr,
		ManagerHealthURL:      "http://" + DefaultManagerAddr + "/health",
		IngressPublicTCPAddr:  NormalizeTCPProbeAddr(DefaultIngressPublicAddr),
		IngressAdminTCPAddr:   DefaultIngressAdminAddr,
		Timings:               timings,
		Stdout:                os.Stdout,
		Stderr:                os.Stderr,
		SetCredentials:        os.Geteuid() == 0,
		DestinationRoot:       filepath.Join(preparedCopy.SupervisorDir, "destination"),
		GatewayAuthDir:        preparedCopy.GatewayAuthDir,
		BeforeSupervisorStart: supervisorPreparation(&preparedCopy, envMap, DefaultSystem()),
	}
}

// BuildSupervisorChildEnv builds the clean environment for cpamp-runtime-supervisor,
// forwarding only explicit non-empty standard proxy variables from containerEnv.
func BuildSupervisorChildEnv(prepared *PreparedRuntime, containerEnv map[string]string) []string {
	env := baseScratchEnv(containerEnv)
	for _, key := range supervisorForwardedProxyEnvKeys {
		if val := strings.TrimSpace(containerEnv[key]); val != "" {
			env[key] = val
		}
	}
	for _, key := range []string{"GOMEMLIMIT", "CPAMP_RUNTIME_CPA_GOMEMLIMIT"} {
		if val := strings.TrimSpace(containerEnv[key]); val != "" {
			env[key] = val
		}
	}
	for _, kv := range prepared.SupervisorEnv() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	stripLauncherOnlyEnvVars(env)
	return formatEnvMap(env)
}

// BuildManagerChildEnv builds the environment for cpamp by passing
// through the container environment (which carries image ENV defaults and user
// overrides), stripping launcher/Supervisor-only secrets, and forcing the
// single-container loopback addresses and token file paths.
func BuildManagerChildEnv(prepared *PreparedRuntime, containerEnv map[string]string) []string {
	return BuildManagerChildEnvWithAddrs(
		prepared,
		DefaultManagerAddr,
		DefaultRuntimeAddr,
		DefaultIngressAdminAddr,
		containerEnv,
	)
}

// BuildManagerChildEnvWithAddrs builds Manager environment variables with explicit service addresses.
func BuildManagerChildEnvWithAddrs(
	prepared *PreparedRuntime,
	managerAddr string,
	runtimeAddr string,
	ingressControlAddr string,
	containerEnv map[string]string,
) []string {
	return BuildManagerChildEnvWithPublicAddr(
		prepared,
		managerAddr,
		runtimeAddr,
		ingressControlAddr,
		DefaultIngressPublicAddr,
		containerEnv,
	)
}

// BuildManagerChildEnvWithPublicAddr builds Manager environment variables with
// explicit service addresses and Ingress public bind address.
func BuildManagerChildEnvWithPublicAddr(
	prepared *PreparedRuntime,
	managerAddr string,
	runtimeAddr string,
	ingressControlAddr string,
	ingressPublicAddr string,
	containerEnv map[string]string,
) []string {
	env := baseScratchEnv(containerEnv)
	for k, v := range containerEnv {
		if k != "" {
			env[k] = v
		}
	}

	tokenFile := prepared.TokenFile
	if tokenFile == "" {
		tokenFile = DefaultRuntimeTokenFile
	}
	launcherTokenFile := prepared.LauncherTokenFile
	if launcherTokenFile == "" {
		launcherTokenFile = filepath.Join(filepath.Dir(tokenFile), "launcher-token")
	}
	launcherControlAddr := prepared.LauncherControlAddr
	if launcherControlAddr == "" {
		launcherControlAddr = DefaultLauncherControlAddr
	}
	baseVersion := prepared.BaseVersion
	if baseVersion == "" {
		baseVersion = NormalizeVersionOrRaw(Version)
	}
	if managerAddr == "" {
		managerAddr = DefaultManagerAddr
	}
	if runtimeAddr == "" {
		runtimeAddr = prepared.RuntimeAddr
	}
	if runtimeAddr == "" {
		runtimeAddr = DefaultRuntimeAddr
	}
	if ingressControlAddr == "" {
		ingressControlAddr = DefaultIngressAdminAddr
	}
	if ingressPublicAddr == "" {
		ingressPublicAddr = DefaultIngressPublicAddr
	}
	ingressPublicLoopbackAddr := NormalizeTCPProbeAddr(ingressPublicAddr)
	gatewayAddr := strings.TrimSpace(prepared.RuntimeCPAAddr)
	if gatewayAddr == "" {
		gatewayAddr = DefaultRuntimeCPAAddr
	}

	env["HTTP_ADDR"] = managerAddr
	env["CPAMP_RUNTIME_URL"] = "http://" + runtimeAddr
	env["CPAMP_RUNTIME_TOKEN_FILE"] = tokenFile
	env["CPAMP_GATEWAY_URL"] = "http://" + NormalizeTCPProbeAddr(gatewayAddr)
	env["CPAMP_INGRESS_CONTROL_URL"] = "http://" + ingressControlAddr
	env["CPAMP_INGRESS_PUBLIC_URL"] = "http://" + ingressPublicLoopbackAddr
	if prepared.SlotControlDisabled {
		delete(env, "CPAMP_LAUNCHER_CONTROL_URL")
		delete(env, "CPAMP_LAUNCHER_TOKEN_FILE")
		env["CPAMP_RUNNING_SLOT"] = ""
	} else {
		env["CPAMP_LAUNCHER_CONTROL_URL"] = "http://" + launcherControlAddr
		env["CPAMP_LAUNCHER_TOKEN_FILE"] = launcherTokenFile
		env["CPAMP_RUNNING_SLOT"] = prepared.RunningSlot
	}
	env["CPAMP_BASE_VERSION"] = baseVersion
	if prepared.TrialHold {
		env["CPAMP_TRIAL_HOLD"] = "1"
	} else {
		delete(env, "CPAMP_TRIAL_HOLD")
	}

	baseInstallRoot := strings.TrimSpace(prepared.BaseInstallRoot)
	if baseInstallRoot != "" {
		env["CPAMP_BASE_INSTALL_ROOT"] = baseInstallRoot
	} else {
		delete(env, "CPAMP_BASE_INSTALL_ROOT")
	}

	delete(env, "CPAMP_RUNTIME_TOKEN")
	delete(env, runtimeListenFDEnv)
	delete(env, "CPAMP_LAUNCHER_TOKEN")
	delete(env, "CPAMP_LAUNCHER_CONTROL_ADDR")
	delete(env, "CPAMP_STORAGE_ID")
	delete(env, "CPAMP_ACTIVE_SLOT")
	for k := range env {
		if strings.HasPrefix(k, "CPAMP_BACKFILL_") && k != "CPAMP_BACKFILL_READER_SOCKET" {
			delete(env, k)
		}
	}
	return formatEnvMap(env)
}

// BuildIngressChildEnv builds the clean environment for cpamp-ingress.
// CPAMP_RUNTIME_TOKEN and CPAMP_LAUNCHER_* are never included.
func BuildIngressChildEnv(drainTimeout time.Duration, containerEnv map[string]string) []string {
	return BuildIngressChildEnvWithAddrs(
		drainTimeout,
		DefaultIngressPublicAddr,
		DefaultManagerAddr,
		DefaultRuntimeCPAAddr,
		DefaultIngressAdminAddr,
		containerEnv,
	)
}

// BuildIngressChildEnvWithAddrs builds Ingress environment variables with explicit addresses.
func BuildIngressChildEnvWithAddrs(
	drainTimeout time.Duration,
	ingressPublicAddr string,
	managerAddr string,
	gatewayAddr string,
	ingressControlAddr string,
	containerEnv map[string]string,
) []string {
	if drainTimeout <= 0 {
		drainTimeout = DefaultDrainTimeout
	}
	if ingressPublicAddr == "" {
		ingressPublicAddr = DefaultIngressPublicAddr
	}
	if managerAddr == "" {
		managerAddr = DefaultManagerAddr
	}
	if gatewayAddr == "" {
		gatewayAddr = DefaultRuntimeCPAAddr
	}
	if ingressControlAddr == "" {
		ingressControlAddr = DefaultIngressAdminAddr
	}
	env := baseScratchEnv(containerEnv)
	if val := strings.TrimSpace(containerEnv["GOMEMLIMIT"]); val != "" {
		env["GOMEMLIMIT"] = val
	}
	stripLauncherOnlyEnvVars(env)
	env["CPAMP_INGRESS_ADDR"] = ingressPublicAddr
	env["CPAMP_MANAGER_URL"] = "http://" + managerAddr
	env["CPAMP_GATEWAY_URL"] = "http://" + gatewayAddr
	env["CPAMP_INGRESS_CONTROL_ADDR"] = ingressControlAddr
	env["CPAMP_INGRESS_SHUTDOWN_TIMEOUT"] = drainTimeout.String()
	return formatEnvMap(env)
}

type lineWriteReq struct {
	dst     io.Writer
	line    string
	flushCh chan struct{}
}

// lineSink decouples child and launcher log writes from potentially blocked
// stdout/stderr sinks so a stalled consumer cannot hold up child pipe draining
// or ordered shutdown.
type lineSink struct {
	ch       chan lineWriteReq
	stopCh   chan struct{}
	stopOnce sync.Once
	flushed  bool
}

func newLineSink() *lineSink {
	s := &lineSink{
		ch:     make(chan lineWriteReq, 4096),
		stopCh: make(chan struct{}),
	}
	go func() {
		for {
			var req lineWriteReq
			select {
			case <-s.stopCh:
				return
			case req = <-s.ch:
			}
			// If flushing timed out, do not resume writing queued child logs
			// when a stalled writer unblocks during rollback.
			select {
			case <-s.stopCh:
				return
			default:
			}
			if req.flushCh != nil {
				close(req.flushCh)
				return
			}
			if req.dst != nil {
				_, _ = io.WriteString(req.dst, req.line)
			}
		}
	}()
	return s
}

func (s *lineSink) flushAndStop(timeout time.Duration) bool {
	if s == nil {
		return true
	}
	s.stopOnce.Do(func() {
		if timeout <= 0 {
			timeout = 50 * time.Millisecond
		}
		flushCh := make(chan struct{})
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case s.ch <- lineWriteReq{flushCh: flushCh}:
			select {
			case <-flushCh:
				s.flushed = true
			case <-timer.C:
			}
		case <-timer.C:
		}
		close(s.stopCh)
	})
	return s.flushed
}

type syncLineWriter struct {
	sink *lineSink
	dst  io.Writer
}

func (w *syncLineWriter) writePrefixedLine(prefix, line string) {
	if w == nil || w.dst == nil || w.sink == nil {
		return
	}
	if !strings.HasSuffix(line, "\n") {
		line += "\n"
	}
	msg := prefix + line
	select {
	case <-w.sink.stopCh:
		return
	default:
	}
	select {
	case w.sink.ch <- lineWriteReq{dst: w.dst, line: msg}:
	case <-w.sink.stopCh:
	default:
	}
}

// Reaping design justification:
// A single central reaper goroutine owns all child and orphan reaping via
// syscall.Wait4(-1, &wstatus, syscall.WNOHANG, nil), triggered by SIGCHLD and a
// low-frequency fallback poll (centralReaperFallbackInterval). We never call
// exec.Cmd.Wait(). Instead, child.Start()
// and registration of the child's PID in reaper.children[pid] happen while
// holding reaper.mu, and the reaper loop also holds reaper.mu around Wait4(-1).
// This guarantees Wait4(-1) can never reap a freshly spawned supervised child
// before its PID is registered, while any reparented orphan zombie (such as a
// residual grandchild) is automatically reaped without stealing supervised PIDs.
// centralReaperFallbackInterval is the safety-net poll interval for reaping.
// Child exits normally wake the loop immediately via SIGCHLD; this fallback
// exists only for missed/deduped signals and orphaned zombies. Keeping it at
// 500ms avoids burning a low-spec CPU with 15ms polling.
const centralReaperFallbackInterval = 500 * time.Millisecond

type centralReaper struct {
	mu       sync.Mutex
	children map[int]*runningChild
	sigchld  chan os.Signal
	stopCh   chan struct{}
	doneCh   chan struct{}
	stopOnce sync.Once
}

var shouldHoldReapForTest func(spec ChildSpec, pid int, release func()) bool

func newCentralReaper() *centralReaper {
	sigchld := make(chan os.Signal, 8)
	signal.Notify(sigchld, syscall.SIGCHLD)
	r := &centralReaper{
		children: make(map[int]*runningChild),
		sigchld:  sigchld,
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
	}
	go r.loop()
	return r
}

func (r *centralReaper) stop() {
	r.stopOnce.Do(func() {
		signal.Stop(r.sigchld)
		close(r.stopCh)
		<-r.doneCh
	})
}

func (r *centralReaper) loop() {
	defer close(r.doneCh)
	ticker := time.NewTicker(centralReaperFallbackInterval)
	defer ticker.Stop()
	for {
		r.reapAvailable()
		select {
		case <-r.stopCh:
			r.reapAvailable()
			return
		case <-r.sigchld:
		case <-ticker.C:
		}
	}
}

func (r *centralReaper) reapAvailable() {
	for {
		r.mu.Lock()
		var status syscall.WaitStatus
		wpid, err := syscall.Wait4(-1, &status, syscall.WNOHANG, nil)
		if wpid > 0 {
			reapedChild, ok := r.children[wpid]
			held := false
			if ok && reapedChild != nil && shouldHoldReapForTest != nil {
				child := reapedChild
				st := status
				held = shouldHoldReapForTest(child.spec, wpid, func() {
					r.mu.Lock()
					if r.children[wpid] == child {
						delete(r.children, wpid)
						child.waitStatus = st
						child.reaped = true
						close(child.exitCh)
					}
					r.mu.Unlock()
					if child.onReap != nil {
						child.onReap(st)
					}
				})
			}
			if ok && !held {
				delete(r.children, wpid)
				reapedChild.waitStatus = status
				reapedChild.reaped = true
				close(reapedChild.exitCh)
			}
			r.mu.Unlock()
			if ok && !held && reapedChild != nil && reapedChild.onReap != nil {
				reapedChild.onReap(status)
			}
			continue
		}
		r.mu.Unlock()
		if err == nil || errors.Is(err, syscall.ECHILD) || errors.Is(err, syscall.EINTR) {
			return
		}
		return
	}
}

type runningChild struct {
	spec           ChildSpec
	pid            int
	pgid           int
	startedAt      time.Time
	exitCh         chan struct{}
	waitStatus     syscall.WaitStatus
	reaped         bool
	onReap         func(syscall.WaitStatus)
	ioDone         chan struct{}
	closePipesOnce sync.Once
	outR           *os.File
	errR           *os.File
	nativeListener nativeListenerIdentity
	generation     int
	groupStopOnce  sync.Once
	groupStopped   bool
}

func (c *runningChild) closeOutputPipes() {
	if c == nil {
		return
	}
	c.closePipesOnce.Do(func() {
		for _, pipeReader := range []*os.File{c.outR, c.errR} {
			if pipeReader == nil {
				continue
			}
			_ = pipeReader.SetReadDeadline(time.Now())
			go func(f *os.File) {
				_ = f.Close()
			}(pipeReader)
		}
	})
}

func (r *centralReaper) startChild(
	startCtx context.Context,
	spec ChildSpec,
	setCreds bool,
	stdoutWriter, stderrWriter *syncLineWriter,
	onReap func(syscall.WaitStatus),
	handoff *nativeRuntimeListenerConfig,
) (*runningChild, error) {
	var listenerFile *os.File
	var listener nativeListenerIdentity
	if handoff != nil {
		var err error
		listenerFile, listener, err = handoff.bind(startCtx)
		if err != nil {
			return nil, err
		}
		defer func() {
			if listenerFile != nil {
				_ = listenerFile.Close()
			}
		}()
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		_ = outR.Close()
		_ = outW.Close()
		return nil, err
	}

	cmd := exec.Command(spec.Executable, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = spec.Env
	cmd.Stdout = outW
	cmd.Stderr = errW
	cmd.SysProcAttr = buildSysProcAttr(spec, setCreds)
	if listenerFile != nil {
		env := parseEnvironMap(spec.Env)
		env["CPAMP_RUNTIME_ADDR"] = listener.addr.String()
		env[runtimeListenFDEnv] = "3"
		cmd.Env = formatEnvMap(env)
		cmd.ExtraFiles = []*os.File{listenerFile}
	}

	ioDone := make(chan struct{})
	child := &runningChild{
		spec:           spec,
		exitCh:         make(chan struct{}),
		onReap:         onReap,
		ioDone:         ioDone,
		outR:           outR,
		errR:           errR,
		nativeListener: listener,
	}

	r.mu.Lock()
	var oldUmask int
	if spec.HasUmask {
		oldUmask = syscall.Umask(spec.Umask)
	}
	var startErr error
	if handoff != nil {
		startErr = startCtx.Err()
	}
	if startErr == nil {
		startErr = cmd.Start()
	}
	if listenerFile != nil {
		_ = listenerFile.Close()
		listenerFile = nil
	}
	if spec.HasUmask {
		syscall.Umask(oldUmask)
	}
	if startErr == nil && cmd.Process != nil {
		pid := cmd.Process.Pid
		child.pid = pid
		child.pgid = pid
		child.startedAt = time.Now()
		r.children[pid] = child
		_ = cmd.Process.Release()
	}
	r.mu.Unlock()

	_ = outW.Close()
	_ = errW.Close()

	if startErr != nil {
		_ = outR.Close()
		_ = errR.Close()
		return nil, startErr
	}

	var ioWG sync.WaitGroup
	ioWG.Add(2)
	go func() {
		defer ioWG.Done()
		copyPrefixedLines(outR, stdoutWriter, spec.Prefix)
		_ = outR.Close()
	}()
	go func() {
		defer ioWG.Done()
		copyPrefixedLines(errR, stderrWriter, spec.Prefix)
		_ = errR.Close()
	}()
	go func() {
		ioWG.Wait()
		close(ioDone)
	}()

	return child, nil
}

func copyPrefixedLines(r io.Reader, dst *syncLineWriter, prefix string) {
	reader := bufio.NewReader(r)
	for {
		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			dst.writePrefixedLine(prefix, line)
		}
		if err != nil {
			return
		}
	}
}

type managedService struct {
	spec              ChildSpec
	mu                sync.Mutex
	current           *runningChild
	stopped           bool
	starts            int
	reapedCount       int
	nonZeroExits      int
	lastExitStatus    syscall.WaitStatus
	lastExitReaped    bool
	lastExitPID       int
	exitNotify        chan struct{}
	doneCh            chan struct{}
	retireOnCleanExit bool
	unconfirmedPGID   int
	readyForRetire    bool
	retired           bool
}

func newManagedService(spec ChildSpec) *managedService {
	return &managedService{
		spec:       spec,
		exitNotify: make(chan struct{}, 1),
		doneCh:     make(chan struct{}),
	}
}

func (s *managedService) isRetired() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.retired
}

func (s *managedService) markReadyForRetire(gen int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if gen <= 0 || s.stopped || s.starts != gen || s.current == nil || s.reapedCount >= s.starts {
		return false
	}
	select {
	case <-s.current.exitCh:
		return false
	default:
	}
	s.readyForRetire = true
	return true
}

func (s *managedService) totalExitCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reapedCount
}

func (s *managedService) notifyExit() {
	if s.exitNotify != nil {
		select {
		case s.exitNotify <- struct{}{}:
		default:
		}
	}
}

func (s *managedService) recordNonZeroExit() {
	s.mu.Lock()
	s.nonZeroExits++
	s.mu.Unlock()
	s.notifyExit()
}

// currentPID reports the pid of the child the service last started, or 0 when
// none is running. A service whose supervision loop is slow to return but whose
// child was already terminated reports no live owner of an upgrade socket.
func (s *managedService) currentPID() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current == nil {
		return 0
	}
	return s.current.pid
}

// waitReaped waits until the service has no live child and reports whether that
// was observed before ctx ended.
func (s *managedService) waitReaped(ctx context.Context) bool {
	for {
		s.mu.Lock()
		gone := s.current == nil
		s.mu.Unlock()
		if gone {
			return true
		}
		select {
		case <-s.exitNotify:
		case <-ctx.Done():
			return false
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func (s *managedService) startCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.starts
}

func (s *managedService) nonZeroFailureCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nonZeroExits
}

func (s *managedService) diagnosticSnapshot() trialFailureRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := trialFailureRecord{
		PID:          s.lastExitPID,
		ExitPID:      s.lastExitPID,
		Starts:       s.starts,
		NonZeroExits: s.nonZeroExits,
		HasExit:      s.lastExitReaped,
		ExitCode:     -1,
	}
	status := s.lastExitStatus
	if cur := s.current; cur != nil {
		rec.PID = cur.pid
		rec.Running = s.reapedCount < s.starts
		select {
		case <-cur.exitCh:
			rec.Running = false
			// The reaper publishes the status before closing exitCh, which
			// can precede recordChildExit acquiring svc.mu.
			if s.reapedCount < s.starts {
				status, rec.HasExit, rec.ExitPID = cur.waitStatus, cur.reaped, cur.pid
				if !cur.reaped || !status.Exited() || status.ExitStatus() != 0 {
					rec.NonZeroExits++
				}
			}
		default:
		}
	}
	if rec.HasExit {
		rec.ExitCode = status.ExitStatus()
		if status.Signaled() {
			rec.Signal = status.Signal()
		}
	}
	return rec
}

func (s *managedService) stripEnvKey(key string) {
	prefix := key + "="
	s.mu.Lock()
	defer s.mu.Unlock()
	filtered := s.spec.Env[:0]
	for _, entry := range s.spec.Env {
		if !strings.HasPrefix(entry, prefix) {
			filtered = append(filtered, entry)
		}
	}
	s.spec.Env = filtered
}

func (s *managedService) terminateCurrentForReload() {
	s.mu.Lock()
	cur := s.current
	s.mu.Unlock()
	if cur != nil && cur.pid > 0 {
		_ = syscall.Kill(cur.pid, syscall.SIGTERM)
	}
}

type syncLineIoWriter struct {
	w *syncLineWriter
}

func (s syncLineIoWriter) Write(p []byte) (int, error) {
	if s.w != nil {
		s.w.writePrefixedLine("", string(p))
	}
	return len(p), nil
}

// RunSupervisor starts Supervisor, Manager, and Ingress in order with readiness
// gating, supervises and restarts crashed children with exponential backoff,
// and performs ordered drain on ctx cancellation.
func RunSupervisor(ctx context.Context, cfg SupervisorConfig) error {
	tr, err := RunSupervisorWithSlotTransition(ctx, cfg)
	if err != nil {
		return err
	}
	if tr != nil {
		return ExecuteProcessReplacement(tr)
	}
	return nil
}

// RunSupervisorWithSlotTransition runs child supervision and returns a non-nil
// *ExecTransition when an online slot activate, rollback, 60s trial rollback,
// or Native upgrade activation restart (SIGUSR1) requests an in-place
// unix.Exec replacement of cpamp-launcher.
func RunSupervisorWithSlotTransition(ctx context.Context, cfg SupervisorConfig) (*ExecTransition, error) {
	cfg.Timings = cfg.Timings.withDefaults(os.Getenv)
	if cfg.Stdout == nil {
		cfg.Stdout = os.Stdout
	}
	if cfg.Stderr == nil {
		cfg.Stderr = os.Stderr
	}

	var initialTrialState SlotState
	if cfg.Trial != nil {
		trial := *cfg.Trial
		if trial.Store == nil {
			trial.Store = cfg.SlotStore
		}
		if trial.Store == nil {
			return nil, errors.New("slot store is required before starting a trial")
		}
		trial.ActiveSlot = firstNonEmptyString(trial.ActiveSlot, cfg.ActiveSlot)
		state, exists, err := trial.Store.ReadSlotStateIfExists()
		if err != nil {
			return nil, fmt.Errorf("read slot-state before starting trial children: %w", err)
		}
		if !exists || state.State != SlotStateTrial || state.ActiveSlot != trial.ActiveSlot {
			return nil, errors.New("no matching trial before starting trial children")
		}
		if state.SchemaVersion != 2 || state.TrialBootCount == 0 {
			if err := syncTrialSnapshot(trial, state.SnapshotDir, false); err != nil {
				return nil, fmt.Errorf("sync snapshot before starting trial children: %w", err)
			}
			next := state
			next.SchemaVersion = 2
			next.TrialBootCount = 1
			if err := trial.Store.replaceSlotState(state, next, nil); err != nil {
				return nil, fmt.Errorf("persist protected state before starting trial children: %w", err)
			}
			state = next
		}
		initialTrialState = state
		trial.trialAttemptID = slotTrialAttemptID(state)
		cfg.Trial = &trial
		cfg.SlotControl.setTrialPublicationPending(true)
	}
	sink := newLineSink()
	defer sink.flushAndStop(cfg.Timings.SIGKILLReapWait)
	stdoutW := &syncLineWriter{sink: sink, dst: cfg.Stdout}
	stderrW := &syncLineWriter{sink: sink, dst: cfg.Stderr}
	fixedBudget := ShutdownFixedBudget()
	stderrW.writePrefixedLine("[launcher] ", fmt.Sprintf(
		"shutdown budget: drain=%s fixed=%s worst-case=%s; container stop grace must be >= drain+%s (>= %s)",
		cfg.Timings.DrainTimeout,
		fixedBudget,
		cfg.Timings.DrainTimeout+fixedBudget,
		ShutdownFixedBudgetLimit,
		cfg.Timings.DrainTimeout+ShutdownFixedBudgetLimit,
	))

	reaper := newCentralReaper()
	defer reaper.stop()

	shutdownCtx, beginShutdown := context.WithCancel(context.Background())
	defer beginShutdown()

	var activationRequested atomic.Bool
	opCtx, cancelOp := context.WithCancel(ctx)
	defer cancelOp()
	if cfg.NativeMode && cfg.UpgradeSpec != nil {
		activationSigCh := make(chan os.Signal, 1)
		signal.Notify(activationSigCh, syscall.SIGUSR1)
		sigDone := make(chan struct{})
		go func() {
			defer close(sigDone)
			select {
			case <-activationSigCh:
				activationRequested.Store(true)
				cancelOp()
			case <-opCtx.Done():
			}
		}()
		defer func() {
			cancelOp()
			<-sigDone
			signal.Stop(activationSigCh)
		}()
	}
	fatalErrCh := make(chan error, 1)

	supSvc := newManagedService(cfg.SupervisorSpec)
	mgrSvc := newManagedService(cfg.ManagerSpec)
	ingSvc := newManagedService(cfg.IngressSpec)
	var upgradeSvc *managedService
	if cfg.UpgradeSpec != nil {
		upgradeSvc = newManagedService(*cfg.UpgradeSpec)
	}
	var backfillReaderSvc *managedService
	if cfg.BackfillReaderSpec != nil {
		backfillReaderSvc = newManagedService(*cfg.BackfillReaderSpec)
		backfillReaderSvc.retireOnCleanExit = true
	}

	var (
		trialMu        sync.Mutex
		trialFailure   trialFailureRecord
		trialCommitted bool
		trialDoneCh    = make(chan struct{})
		trialStopOnce  sync.Once
	)
	stopTrialWatchdog := func() {
		trialStopOnce.Do(func() {
			close(trialDoneCh)
		})
	}
	defer stopTrialWatchdog()

	// Asynchronous observers are disarmed by commit or caller cancellation.
	recordAsyncTrialFailure := func(rec trialFailureRecord) trialFailureRecord {
		trialMu.Lock()
		defer trialMu.Unlock()
		if trialFailure.Code == "" && !trialCommitted && !trialContextCanceledOrExpired(opCtx) && shutdownCtx.Err() == nil {
			trialFailure = rec
			beginShutdown()
		}
		return trialFailure
	}
	getTrialFailure := func() string {
		trialMu.Lock()
		defer trialMu.Unlock()
		return trialFailure.Code
	}

	var trialDeadline time.Time
	trialStarted := time.Now()
	publishSyncTrialFailure := func(rec trialFailureRecord) (trialFailureRecord, bool) {
		trialMu.Lock()
		defer trialMu.Unlock()
		if trialFailure.Code != "" {
			return trialFailure, true
		}
		if trialContextCanceledOrExpired(opCtx) || shutdownCtx.Err() != nil {
			return trialFailureRecord{Code: "canceled"}, false
		}
		if !trialDeadline.IsZero() && !time.Now().Before(trialDeadline) {
			rec = trialPhaseFailure(FailureCodeTrialTimeout, rec.Stage, time.Since(trialStarted))
		}
		trialFailure = rec
		beginShutdown()
		return trialFailure, true
	}

	coreChildren := trialCoreChildren(supSvc, mgrSvc, ingSvc)
	trialChildren := [...]trialChild{
		coreChildren[0],
		{svc: upgradeSvc, component: "upgrade_worker", code: FailureCodeManagerStartupFailed, optional: true},
		{svc: backfillReaderSvc, component: "backfill_reader", code: FailureCodeManagerStartupFailed, optional: true},
		coreChildren[1], coreChildren[2],
	}
	checkTrialProcessesHealthy := func() trialFailureRecord {
		reaper.reapAvailable()
		return trialChildFailure(trialChildren[:], false)
	}
	if cfg.Trial != nil {
		var upgradeExitCh <-chan struct{}
		if upgradeSvc != nil {
			upgradeExitCh = upgradeSvc.exitNotify
		}
		var backfillReaderExitCh <-chan struct{}
		if backfillReaderSvc != nil {
			backfillReaderExitCh = backfillReaderSvc.exitNotify
		}
		trialDeadline = trialStarted.Add(cfg.Timings.TrialWatchdogTimeout)
		if cfg.SlotControl != nil {
			cfg.SlotControl.SetTrialDeadline(trialDeadline)
			defer cfg.SlotControl.ClearTrialDeadline()
		}
		go func() {
			timer := time.NewTimer(time.Until(trialDeadline))
			defer timer.Stop()
			defer func() {
				if cfg.SlotControl != nil {
					cfg.SlotControl.ClearTrialDeadline()
				}
			}()
			for {
				if rec := trialChildFailure(trialChildren[:], true); rec.Code != "" {
					rec.Stage, rec.Elapsed = "watchdog", time.Since(trialStarted)
					recordAsyncTrialFailure(rec)
					return
				}
				select {
				case <-trialDoneCh:
					return
				case <-shutdownCtx.Done():
					return
				case <-opCtx.Done():
					return
				case <-supSvc.exitNotify:
				case <-upgradeExitCh:
				case <-backfillReaderExitCh:
				case <-mgrSvc.exitNotify:
				case <-ingSvc.exitNotify:
				case <-timer.C:
					recordAsyncTrialFailure(trialPhaseFailure(FailureCodeTrialTimeout, "watchdog", time.Since(trialStarted)))
					return
				}
			}
		}()
	}

	shutdownControlServer := func() {
		if cfg.SlotControl != nil {
			ctrlCtx, ctrlCancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = cfg.SlotControl.Shutdown(ctrlCtx)
			ctrlCancel()
		}
	}
	defer shutdownControlServer()

	var (
		upgradeCtx         context.Context
		cancelUpgrade      context.CancelFunc
		upgradeSupervision sync.WaitGroup
	)
	if upgradeSvc != nil {
		// The worker's supervision loop runs until this launcher decides it is
		// stopped. It is not derived from shutdownCtx: a degraded hand-off cancels
		// only that loop's own context, and a request to shut the launcher down
		// must still let the stop path terminate and reap the child first.
		upgradeCtx, cancelUpgrade = context.WithCancel(context.Background())
		defer cancelUpgrade()
	}

	// startUpgradeWorker runs the worker's supervision loop under a WaitGroup so
	// the stop below can bound its exit wait instead of reading doneCh alone.
	startUpgradeWorker := func(firstStart chan struct{}) {
		upgradeSupervision.Add(1)
		go func() {
			defer upgradeSupervision.Done()
			superviseService(upgradeCtx, upgradeSvc, reaper, cfg, stdoutW, stderrW, false, firstStart, nil)
		}()
	}

	stopUpgradeWorker := func(loopDone <-chan struct{}, ctx context.Context) error {
		return stopUpgradeWorkerService(ctx, upgradeSvc, cancelUpgrade, loopDone, reaper, cfg.Timings, stderrW)
	}

	waitUpgradeSupervision := func(ctx context.Context) {
		exited := make(chan struct{})
		go func() {
			defer close(exited)
			upgradeSupervision.Wait()
		}()
		reapTimer := time.NewTimer(upgradeWorkerReapTimeout(cfg.Timings))
		defer reapTimer.Stop()
		select {
		case <-exited:
		case <-reapTimer.C:
		case <-ctx.Done():
		}
	}

	var (
		backfillReaderCtx         context.Context
		cancelBackfillReader      context.CancelFunc
		backfillReaderSupervision sync.WaitGroup
	)
	if backfillReaderSvc != nil {
		backfillReaderCtx, cancelBackfillReader = context.WithCancel(context.Background())
		defer cancelBackfillReader()
	}

	startBackfillReader := func(firstStart chan struct{}) {
		backfillReaderSupervision.Add(1)
		go func() {
			defer backfillReaderSupervision.Done()
			superviseService(backfillReaderCtx, backfillReaderSvc, reaper, cfg, stdoutW, stderrW, false, firstStart, nil)
		}()
	}

	stopBackfillReader := func(loopDone <-chan struct{}, stopCtx context.Context) error {
		return stopUpgradeWorkerService(stopCtx, backfillReaderSvc, cancelBackfillReader, loopDone, reaper, cfg.Timings, stderrW)
	}

	waitBackfillReaderSupervision := func() {
		exited := make(chan struct{})
		go func() {
			defer close(exited)
			backfillReaderSupervision.Wait()
		}()
		reapTimer := time.NewTimer(upgradeWorkerReapTimeout(cfg.Timings))
		defer reapTimer.Stop()
		select {
		case <-exited:
		case <-reapTimer.C:
		}
	}

	shutdownAll := func() error {
		beginShutdown()
		if cancelBackfillReader != nil {
			cancelBackfillReader()
		}
		var upgradeStopped chan struct{}
		if upgradeSvc != nil {
			upgradeSvc.mu.Lock()
			alreadyStopped := upgradeSvc.stopped
			upgradeSvc.mu.Unlock()
			upgradeStopped = make(chan struct{})
			go func() {
				defer close(upgradeStopped)
				if !alreadyStopped {
					_ = stopUpgradeWorker(nil, shutdownCtx)
				}
				waitUpgradeSupervision(shutdownCtx)
			}()
		}
		var backfillReaderStopped chan struct{}
		startStopBackfillReader := func() {
			if backfillReaderSvc == nil {
				return
			}
			backfillReaderSvc.mu.Lock()
			alreadyStopped := backfillReaderSvc.stopped
			backfillReaderSvc.mu.Unlock()
			backfillReaderStopped = make(chan struct{})
			go func() {
				defer close(backfillReaderStopped)
				if !alreadyStopped {
					_ = stopBackfillReader(nil, shutdownCtx)
				}
				waitBackfillReaderSupervision()
			}()
		}
		groupStopped := shutdownServices(ingSvc, mgrSvc, supSvc, reaper, cfg.Timings, stderrW, startStopBackfillReader)
		if upgradeStopped != nil {
			<-upgradeStopped
		}
		if backfillReaderStopped != nil {
			<-backfillReaderStopped
		}
		if !groupStopped {
			supSvc.mu.Lock()
			pgid := supSvc.unconfirmedPGID
			supSvc.mu.Unlock()
			if pgid > 1 {
				return &pendingSupervisorGroup{pgid: pgid}
			}
			return errors.New("cannot confirm launcher services stopped")
		}
		if cfg.Trial != nil {
			for _, svc := range []*managedService{upgradeSvc, backfillReaderSvc} {
				if svc == nil {
					continue
				}
				svc.mu.Lock()
				unconfirmed := svc.unconfirmedPGID != 0
				svc.mu.Unlock()
				if unconfirmed {
					return errors.New("cannot confirm trial helper processes stopped")
				}
			}
		}
		return nil
	}

	var shutdownAndReturn func() (*ExecTransition, error)
	rollbackTrialFailureAndReturn := func(rec trialFailureRecord) (*ExecTransition, error) {
		if cfg.beforeTrialFailurePublish != nil {
			cfg.beforeTrialFailurePublish()
		}
		published, shouldRollback := publishSyncTrialFailure(rec)
		if !shouldRollback {
			return shutdownAndReturn()
		}
		rec = published
		stopTrialWatchdog()
		if cfg.SlotControl != nil {
			cfg.SlotControl.ClearTrialDeadline()
		}
		shutdownControlServer()
		beginShutdown()
		if err := shutdownAll(); err != nil {
			_, _, recoveryErr := rollbackAfterShutdown(*cfg.Trial, initialTrialState, rec.Code, io.Discard, err)
			return nil, recoveryErr
		}
		reaper.stop()
		if cfg.OnBeforeExec != nil {
			cfg.OnBeforeExec()
		}
		flushed := sink.flushAndStop(cfg.Timings.SIGKILLReapWait)
		rollbackLog := newBoundedRollbackLogWriter(cfg.Stderr, rollbackLogWriteBudget)
		if !flushed {
			// The sink goroutine could not relinquish cfg.Stderr within the
			// flush budget; suppress direct rollback writes so recovery never
			// races or stalls on a blocked writer.
			rollbackLog.markStalled()
		}
		failedSlot := firstNonEmptyString(initialTrialState.ActiveSlot, cfg.ActiveSlot, cfg.Trial.ActiveSlot)
		rec.log(rollbackLog, failedSlot, 0, 0)
		// A failed first bind or exec leaves no group for shutdownAll to drain.
		// Require the same proof as an error before entering supervision.
		if supSvc.startCount() == 0 {
			trial := cfg.Trial
			if err := checkColdRecovery(ColdStartArbitrationInput{
				Base: trial.baseInstallation, Store: trial.Store, DataDir: trial.DataDir,
				ManagerUID: trial.ManagerUID, ManagerGID: trial.ManagerGID, Environ: trial.BaseEnviron,
			}, initialTrialState); err != nil {
				return nil, fmt.Errorf("supervisor never started (%s); rollback deferred: %w", rec.Code, err)
			}
		}
		tr, _, rbErr := ExecuteTrialRollback(*cfg.Trial, initialTrialState, rec.Code, rollbackLog)
		if rbErr != nil {
			return nil, rbErr
		}
		return tr, nil
	}
	rollbackTrialAndReturn := func(code string) (*ExecTransition, error) {
		rec := trialPhaseFailure(code, "startup", time.Since(trialStarted))
		if code != FailureCodeTrialTimeout {
			rec.Category = "startup_failed"
		}
		for _, child := range coreChildren {
			if code == child.code {
				rec = child.failure(child.svc.diagnosticSnapshot())
				rec.Stage, rec.Elapsed = "startup", time.Since(trialStarted)
				break
			}
		}
		return rollbackTrialFailureAndReturn(rec)
	}

	relaunchForActivation := func() (*ExecTransition, error) {
		stopTrialWatchdog()
		if cfg.SlotControl != nil {
			cfg.SlotControl.ClearTrialDeadline()
		}
		shutdownControlServer()
		beginShutdown()
		if err := shutdownAll(); err != nil {
			return nil, err
		}
		reaper.stop()
		if ctx.Err() != nil {
			return nil, nil
		}
		select {
		case err := <-fatalErrCh:
			return nil, err
		default:
		}
		relaunchPath := resolveCurrentLauncherPath(cfg)
		if relaunchPath == "" {
			return nil, errors.New("native activation relaunch failed: current launcher executable path is unavailable")
		}
		if cfg.OnBeforeExec != nil {
			cfg.OnBeforeExec()
		}
		stderrW.writePrefixedLine("[launcher] ", fmt.Sprintf(
			"native upgrade activation requested restart; re-executing %s",
			relaunchPath,
		))
		sink.flushAndStop(cfg.Timings.SIGKILLReapWait)
		return &ExecTransition{
			Path: relaunchPath,
			Args: cloneArgsOrDefault(cfg.LauncherArgs, relaunchPath),
			Env:  buildLauncherExecEnv(cfg.BaseEnviron, cfg.BaseInstallRoot, cfg.BaseVersion, cfg.ActiveSlot),
		}, nil
	}

	shutdownAndReturn = func() (*ExecTransition, error) {
		if cfg.Trial != nil {
			if failCode := getTrialFailure(); failCode != "" {
				return rollbackTrialAndReturn(failCode)
			}
		}
		if activationRequested.Load() && ctx.Err() == nil {
			return relaunchForActivation()
		}
		beginShutdown()
		shutdownControlServer()
		if err := shutdownAll(); err != nil {
			return nil, err
		}
		select {
		case err := <-fatalErrCh:
			return nil, err
		default:
			return nil, nil
		}
	}

	supCtx := shutdownCtx
	if cfg.nativeListener != nil {
		var cancel context.CancelFunc
		supCtx, cancel = newTrialPhaseContext(opCtx, shutdownCtx, time.Time{})
		defer cancel()
	}
	supFirstStart := make(chan struct{})
	go superviseService(
		supCtx,
		supSvc,
		reaper,
		cfg,
		stdoutW,
		stderrW,
		true,
		supFirstStart,
		func(err error) {
			if cfg.Trial != nil {
				rec := coreChildren[0].failure(supSvc.diagnosticSnapshot())
				rec.Stage, rec.Elapsed = "watchdog", time.Since(trialStarted)
				recordAsyncTrialFailure(rec)
			}
			select {
			case fatalErrCh <- err:
			default:
			}
			beginShutdown()
		},
	)

	select {
	case <-supFirstStart:
	case <-shutdownCtx.Done():
		return shutdownAndReturn()
	case err := <-fatalErrCh:
		if cfg.Trial != nil {
			return rollbackTrialAndReturn(FailureCodeSupervisorStartupFailed)
		}
		shutdownAll()
		return nil, err
	case <-opCtx.Done():
		return shutdownAndReturn()
	}

	if cfg.nativeListener != nil {
		startupCtx, cancel := newTrialPhaseContext(opCtx, shutdownCtx, trialDeadline)
		err := waitForReadiness(startupCtx, shutdownCtx, "runtime supervisor", stderrW, func(checkCtx context.Context) bool {
			return runTrialProbeAttempt(checkCtx, min(trialProbeTimeout(cfg), DefaultTrialProbeTimeout), func(attemptCtx context.Context) error {
				return cfg.nativeListener.probe(attemptCtx, supSvc)
			}) == nil
		}, cfg.Timings.ReadinessPollInterval)
		if err == nil && trialContextCanceledOrExpired(startupCtx) {
			err = context.DeadlineExceeded
		}
		cancel()
		if err != nil {
			if cfg.Trial != nil && trialPhaseInterruption(opCtx, shutdownCtx, trialDeadline, getTrialFailure) == FailureCodeTrialTimeout {
				return rollbackTrialAndReturn(FailureCodeTrialTimeout)
			}
			return shutdownAndReturn()
		}
	} else if cfg.SupervisorReadyFunc != nil || cfg.SupervisorTCPAddr != "" {
		supReadyCheck := cfg.SupervisorReadyFunc
		if supReadyCheck == nil {
			supReadyCheck = func(checkCtx context.Context) bool {
				return tcpProbeReady(checkCtx, cfg.SupervisorTCPAddr, cfg.Timings.ReadinessPollInterval)
			}
		}
		if err := waitForReadiness(opCtx, shutdownCtx, "runtime supervisor", stderrW, supReadyCheck, cfg.Timings.ReadinessPollInterval); err != nil {
			return shutdownAndReturn()
		}
	}

	if cfg.Trial != nil && getTrialFailure() != "" {
		return rollbackTrialAndReturn(getTrialFailure())
	}

	select {
	case err := <-fatalErrCh:
		if cfg.Trial != nil {
			return rollbackTrialAndReturn(FailureCodeSupervisorStartupFailed)
		}
		shutdownAll()
		return nil, err
	case <-opCtx.Done():
		return shutdownAndReturn()
	default:
	}

	if upgradeSvc != nil {
		upgradeFirstStart := make(chan struct{})
		startUpgradeWorker(upgradeFirstStart)

		ready, warnReason, fatalErr, canceled := waitUpgradeWorkerStartup(
			opCtx,
			shutdownCtx,
			upgradeSvc,
			upgradeFirstStart,
			fatalErrCh,
			cfg.UpgradeSocket,
			cfg.Timings,
		)
		if fatalErr != nil {
			if cfg.Trial != nil {
				return rollbackTrialAndReturn(FailureCodeSupervisorStartupFailed)
			}
			shutdownAll()
			return nil, fatalErr
		}
		if canceled {
			return shutdownAndReturn()
		}
		if !ready {
			if cfg.Trial != nil {
				return rollbackTrialFailureAndReturn(trialHelperStartupFailure(trialChildren[1], time.Since(trialStarted)))
			}
			// Stop the upgrade worker and wait, bounded by an explicit reap
			// deadline, for its supervision loop and child exit to settle before
			// starting Manager so an alive or unreaped worker cannot race Manager
			// startup or stall startup indefinitely when opCtx remains active.
			stopErr := stopUpgradeWorker(upgradeSvc.doneCh, opCtx)
			if shutdownCtx.Err() != nil || opCtx.Err() != nil || getTrialFailure() != "" {
				return shutdownAndReturn()
			}
			if stopErr != nil {
				shutdownAll()
				return nil, stopErr
			}
			stderrW.writePrefixedLine("[launcher] ", fmt.Sprintf(
				"upgrade worker not ready (%s); stopped upgrade worker and proceeding to start manager and ingress in degraded recovery mode",
				warnReason,
			))
		}
	}

	if backfillReaderSvc != nil {
		backfillFirstStart := make(chan struct{})
		startBackfillReader(backfillFirstStart)

		ready, warnReason, fatalErr, canceled := waitBackfillReaderStartup(
			opCtx,
			shutdownCtx,
			backfillReaderSvc,
			backfillFirstStart,
			fatalErrCh,
			cfg.BackfillReaderSocket,
			cfg.Timings,
		)
		if fatalErr != nil {
			if cfg.Trial != nil {
				return rollbackTrialAndReturn(FailureCodeSupervisorStartupFailed)
			}
			shutdownAll()
			return nil, fatalErr
		}
		if canceled || shutdownCtx.Err() != nil || opCtx.Err() != nil {
			return shutdownAndReturn()
		}
		if !ready {
			if cfg.Trial != nil {
				return rollbackTrialFailureAndReturn(trialHelperStartupFailure(trialChildren[2], time.Since(trialStarted)))
			}
			stopErr := stopBackfillReader(backfillReaderSvc.doneCh, opCtx)
			waitBackfillReaderSupervision()
			if shutdownCtx.Err() != nil || opCtx.Err() != nil || getTrialFailure() != "" {
				return shutdownAndReturn()
			}
			if stopErr != nil {
				shutdownAll()
				return nil, stopErr
			}
			if rmErr := removeStaleBackfillReaderSocket(cfg.BackfillReaderSocket); rmErr != nil {
				stderrW.writePrefixedLine("[launcher] ", fmt.Sprintf(
					"warning: failed removing stale backfill reader socket (%v)",
					rmErr,
				))
			}
			stderrW.writePrefixedLine("[launcher] ", fmt.Sprintf(
				"warning: backfill reader not ready (%s); stopped backfill reader and proceeding to start manager and ingress with historical backfill paused",
				warnReason,
			))
		}
	}

	switch {
	case shutdownCtx.Err() != nil, opCtx.Err() != nil:
		return shutdownAndReturn()
	case getTrialFailure() != "":
		return rollbackTrialAndReturn(getTrialFailure())
	}
	select {
	case err := <-fatalErrCh:
		if cfg.Trial != nil {
			return rollbackTrialAndReturn(FailureCodeSupervisorStartupFailed)
		}
		shutdownAll()
		return nil, err
	default:
	}

	mgrFirstStart := make(chan struct{})
	go superviseService(
		shutdownCtx,
		mgrSvc,
		reaper,
		cfg,
		stdoutW,
		stderrW,
		false,
		mgrFirstStart,
		nil,
	)

	select {
	case <-mgrFirstStart:
	case <-shutdownCtx.Done():
		return shutdownAndReturn()
	case err := <-fatalErrCh:
		if cfg.Trial != nil {
			return rollbackTrialAndReturn(FailureCodeSupervisorStartupFailed)
		}
		shutdownAll()
		return nil, err
	case <-opCtx.Done():
		return shutdownAndReturn()
	}

	if cfg.ManagerHealthURL != "" {
		bootstrapURL := managerBootstrapURL(cfg.ManagerHealthURL)
		if cfg.Trial != nil {
			bootstrapURL = ""
		}
		if err := waitForReadiness(opCtx, shutdownCtx, "manager", stderrW, func(checkCtx context.Context) bool {
			if cfg.Trial != nil {
				return trialManagerHealthOK(checkCtx, trialReadinessHTTPClient(max(cfg.Timings.ReadinessPollInterval*2, 500*time.Millisecond)), cfg.ManagerHealthURL)
			}
			return httpEndpointStatusOK(checkCtx, readinessHTTPClient(cfg.Timings.ReadinessPollInterval), cfg.ManagerHealthURL, bootstrapURL)
		}, cfg.Timings.ReadinessPollInterval); err != nil {
			return shutdownAndReturn()
		}
	}

	if cfg.Trial != nil && getTrialFailure() != "" {
		return rollbackTrialAndReturn(getTrialFailure())
	}

	select {
	case err := <-fatalErrCh:
		if cfg.Trial != nil {
			return rollbackTrialAndReturn(FailureCodeSupervisorStartupFailed)
		}
		shutdownAll()
		return nil, err
	case <-opCtx.Done():
		return shutdownAndReturn()
	default:
	}

	ingFirstStart := make(chan struct{})
	go superviseService(
		shutdownCtx,
		ingSvc,
		reaper,
		cfg,
		stdoutW,
		stderrW,
		false,
		ingFirstStart,
		nil,
	)

	if cfg.Trial != nil || cfg.OnAllReady != nil {
		select {
		case <-ingFirstStart:
		case <-shutdownCtx.Done():
			return shutdownAndReturn()
		case err := <-fatalErrCh:
			if cfg.Trial != nil {
				return rollbackTrialAndReturn(FailureCodeSupervisorStartupFailed)
			}
			shutdownAll()
			return nil, err
		case <-opCtx.Done():
			return shutdownAndReturn()
		}

		pubProbeAddr := NormalizeTCPProbeAddr(cfg.IngressPublicTCPAddr)
		if pubProbeAddr != "" {
			if err := waitForReadiness(opCtx, shutdownCtx, "ingress public", stderrW, func(checkCtx context.Context) bool {
				return tcpProbeReady(checkCtx, pubProbeAddr, cfg.Timings.ReadinessPollInterval)
			}, cfg.Timings.ReadinessPollInterval); err != nil {
				return shutdownAndReturn()
			}
		}
		adminProbeAddr := NormalizeTCPProbeAddr(cfg.IngressAdminTCPAddr)
		if adminProbeAddr != "" {
			if err := waitForReadiness(opCtx, shutdownCtx, "ingress admin", stderrW, func(checkCtx context.Context) bool {
				return tcpProbeReady(checkCtx, adminProbeAddr, cfg.Timings.ReadinessPollInterval)
			}, cfg.Timings.ReadinessPollInterval); err != nil {
				return shutdownAndReturn()
			}
		}
	}

	if cfg.Trial != nil {
		var trialRequiredGateObserved atomic.Bool
		if rec := waitForTrialEmbeddedReadinessWithGate(opCtx, shutdownCtx, cfg, trialDeadline, reaper, supSvc, mgrSvc, ingSvc, fatalErrCh, getTrialFailure, syncLineIoWriter{w: stderrW}, &trialRequiredGateObserved); rec.Code != "" {
			if rec.Code == "canceled" {
				return shutdownAndReturn()
			}
			return rollbackTrialFailureAndReturn(rec)
		}
		if rec := runTrialStabilizationSoakWithGate(opCtx, shutdownCtx, cfg, trialDeadline, reaper, supSvc, mgrSvc, ingSvc, fatalErrCh, getTrialFailure, &trialRequiredGateObserved, syncLineIoWriter{w: stderrW}); rec.Code != "" {
			if rec.Code == "canceled" {
				return shutdownAndReturn()
			}
			return rollbackTrialFailureAndReturn(rec)
		}
		if cfg.beforeTrialCommit != nil {
			cfg.beforeTrialCommit()
		}
		var preCommitFailure trialFailureRecord
		var preCommitCanceled, writeLocked bool
		committedState, commitErr := persistCommittedTrialState(*cfg.Trial, func() error {
			rec := checkTrialChildrenReadyForCommit(opCtx, shutdownCtx, cfg, trialDeadline, coreChildren, checkTrialProcessesHealthy, getTrialFailure, &trialRequiredGateObserved)
			if rec.Code == "" {
				// No post-decision rollback: sample all child exits again before
				// crossing the decision rename boundary.
				rec = checkTrialProcessesHealthy()
				if rec.Code != "" {
					rec.Stage, rec.Elapsed = "pre_commit", time.Since(trialStarted)
				}
			}
			// Linearize the durable write against the watchdog only after the
			// probes finish. Never hold trialMu during a probe or process check.
			trialMu.Lock()
			switch {
			case trialFailure.Code != "":
				rec = trialFailure
			case trialContextCanceledOrExpired(opCtx) || shutdownCtx.Err() != nil:
				rec.Code = "canceled"
			case !trialDeadline.IsZero() && !time.Now().Before(trialDeadline):
				rec = trialPhaseFailure(FailureCodeTrialTimeout, "pre_commit", time.Since(trialStarted))
			}
			if rec.Code == "" {
				writeLocked = true
				return nil // Keep observers out through decision and publication.
			}
			trialMu.Unlock()
			if rec.Code == "canceled" {
				preCommitCanceled = true
				if err := opCtx.Err(); err != nil {
					return err
				}
				return context.Canceled
			}
			preCommitFailure = rec
			return fmt.Errorf("trial child readiness lost before commit: %s", rec.Code)
		})
		if writeLocked {
			trialCommitted = true // Even a decision write error cannot choose rollback.
			trialMu.Unlock()
		}
		if commitErr != nil {
			var decisionErr *slotDecisionError
			if errors.As(commitErr, &decisionErr) || !preCommitCanceled && preCommitFailure.Code == "" {
				stopTrialWatchdog()
				shutdownControlServer()
				return nil, errors.Join(commitErr, shutdownAll())
			}
			if preCommitCanceled {
				return shutdownAndReturn()
			}
			return rollbackTrialFailureAndReturn(preCommitFailure)
		}
		stopTrialWatchdog()
		if cfg.SlotControl != nil {
			cfg.SlotControl.ClearTrialDeadline()
		}
		mgrSvc.stripEnvKey("CPAMP_TRIAL_HOLD")
		released := finalizeCommittedTrialRelease(opCtx, *cfg.Trial, committedState, syncLineIoWriter{w: stderrW})
		if !released {
			mgrSvc.terminateCurrentForReload()
		}
		cfg.SlotControl.setTrialPublicationPending(false)
	}

	if cfg.OnAllReady != nil {
		cfg.OnAllReady()
	}

	var switchCh <-chan SlotSwitchAction
	if cfg.SlotControl != nil {
		switchCh = cfg.SlotControl.SwitchChan()
	}

	select {
	case action := <-switchCh:
		shutdownControlServer()
		beginShutdown()
		if err := shutdownAll(); err != nil {
			return nil, err
		}
		reaper.stop()
		if cfg.OnBeforeExec != nil {
			cfg.OnBeforeExec()
		}
		if cfg.SlotStore != nil {
			if action.Kind == SlotSwitchActivate && cfg.SlotControl != nil {
				if err := syncSlotSnapshot(action.SnapshotDir, cfg.SlotControl.cfg.DataDir, cfg.SlotControl.cfg.ManagerUID, false); err != nil {
					return nil, fmt.Errorf("sync snapshot before activating slot: %w", err)
				}
			}
			if action.Kind == SlotSwitchRollback && isPluginDirRollbackBlocked(cfg.SlotStore, cfg.BaseVersion, action.RollbackTargetSlot, cfg.DestinationRoot, cfg.GatewayAuthDir) {
				relaunchPath := resolveCurrentLauncherPath(cfg)
				_, _ = fmt.Fprintf(
					syncLineIoWriter{w: stderrW},
					"[launcher] WARN: aborting rollback (%s): destination plugins.dir migrated to <gatewayDir>/plugins while rollback was in flight; relaunching active slot %q via %s\n",
					SlotCodePluginDirRollbackIncompatible,
					cfg.ActiveSlot,
					relaunchPath,
				)
				sink.flushAndStop(cfg.Timings.SIGKILLReapWait)
				if relaunchPath == "" {
					return nil, fmt.Errorf("%s: destination plugins.dir migrated to <gatewayDir>/plugins while rollback was in flight and current launcher path is unavailable", SlotCodePluginDirRollbackIncompatible)
				}
				return &ExecTransition{
					Path: relaunchPath,
					Args: cloneArgsOrDefault(cfg.LauncherArgs, relaunchPath),
					Env:  buildLauncherExecEnv(cfg.BaseEnviron, cfg.BaseInstallRoot, cfg.BaseVersion, cfg.ActiveSlot),
				}, nil
			}
			if err := WriteSwitchSlotState(cfg.SlotStore, cfg.BaseVersion, cfg.ActiveSlot, action); err != nil {
				return nil, fmt.Errorf("failed writing slot-state for transition: %w", err)
			}
		}
		var nextActiveSlot string
		if action.Kind == SlotSwitchActivate {
			nextActiveSlot = action.TargetVersion
		} else {
			nextActiveSlot = action.RollbackTargetSlot
		}
		sink.flushAndStop(cfg.Timings.SIGKILLReapWait)
		return &ExecTransition{
			Path: action.TargetLauncherPath,
			Args: cloneArgsOrDefault(cfg.LauncherArgs, action.TargetLauncherPath),
			Env:  buildLauncherExecEnv(cfg.BaseEnviron, cfg.BaseInstallRoot, cfg.BaseVersion, nextActiveSlot),
		}, nil
	case err := <-fatalErrCh:
		beginShutdown()
		shutdownControlServer()
		shutdownAll()
		return nil, err
	case <-opCtx.Done():
		return shutdownAndReturn()
	}
}

func planCurrentLauncherPath(plan *ArbitratedExecutionPlan) string {
	if plan == nil {
		return ""
	}
	if plan.ActiveSlot != "" && strings.TrimSpace(plan.SlotRoot) != "" {
		return filepath.Join(plan.SlotRoot, "bin", "cpamp-launcher")
	}
	return strings.TrimSpace(plan.Base.LauncherExecutable)
}

func resolveCurrentLauncherPath(cfg SupervisorConfig) string {
	if p := strings.TrimSpace(cfg.CurrentLauncherPath); p != "" {
		return p
	}
	if cfg.SlotStore != nil && strings.TrimSpace(cfg.ActiveSlot) != "" && strings.TrimSpace(cfg.SlotStore.SlotsDir) != "" {
		cand := filepath.Join(cfg.SlotStore.SlotsDir, cfg.ActiveSlot, "bin", "cpamp-launcher")
		if fileExistsRegular(cand) {
			return cand
		}
	}
	if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
		return exe
	}
	if len(cfg.LauncherArgs) > 0 && strings.TrimSpace(cfg.LauncherArgs[0]) != "" {
		return cfg.LauncherArgs[0]
	}
	return ""
}

func superviseService(
	shutdownCtx context.Context,
	svc *managedService,
	reaper *centralReaper,
	cfg SupervisorConfig,
	stdoutW, stderrW *syncLineWriter,
	isSupervisor bool,
	firstStart chan struct{},
	onFatal func(error),
) {
	defer close(svc.doneCh)
	var firstStartOnce sync.Once
	notifyStarted := func() {
		if firstStart != nil {
			firstStartOnce.Do(func() { close(firstStart) })
		}
	}

	backoff := cfg.Timings.InitialBackoff
	consecutiveShortFailures := 0

	for {
		if shutdownCtx.Err() != nil {
			notifyStarted()
			return
		}

		svc.mu.Lock()
		if svc.stopped {
			svc.mu.Unlock()
			notifyStarted()
			return
		}
		spec := svc.spec
		var err error
		if isSupervisor && cfg.BeforeSupervisorStart != nil {
			spec, err = cfg.BeforeSupervisorStart(withChildReaper(shutdownCtx, reaper.reapAvailable), spec)
		}
		var recordExitOnce sync.Once
		recordChildExit := func(status syscall.WaitStatus, reaped bool) {
			recordExitOnce.Do(func() {
				svc.mu.Lock()
				svc.reapedCount++
				svc.lastExitStatus = status
				svc.lastExitReaped = reaped
				if svc.current != nil {
					svc.lastExitPID = svc.current.pid
				}
				if !reaped || !status.Exited() || status.ExitStatus() != 0 {
					svc.nonZeroExits++
				}
				svc.mu.Unlock()
				svc.notifyExit()
			})
		}
		var child *runningChild
		var handoff *nativeRuntimeListenerConfig
		if isSupervisor {
			handoff = cfg.nativeListener
		}
		if err == nil && shutdownCtx.Err() == nil {
			child, err = reaper.startChild(shutdownCtx, spec, cfg.SetCredentials, stdoutW, stderrW, func(st syscall.WaitStatus) {
				recordChildExit(st, true)
			}, handoff)
		} else if err == nil {
			err = shutdownCtx.Err()
		}
		if err == nil {
			svc.starts++
			child.generation = svc.starts
			svc.current = child
		} else {
			svc.current = nil
		}
		svc.mu.Unlock()
		var uptime time.Duration
		if err != nil {
			stderrW.writePrefixedLine("[launcher] ", fmt.Sprintf("failed to start %s: %v", svc.spec.Name, err))
			uptime = 0
			svc.recordNonZeroExit()
			svc.mu.Lock()
			prematureStop := svc.retireOnCleanExit && !svc.readyForRetire
			if prematureStop {
				svc.stopped = true
			}
			svc.mu.Unlock()
			if prematureStop {
				notifyStarted()
				return
			}
		} else {
			if cfg.OnChildStart != nil {
				cfg.OnChildStart(svc.spec.Name, child.pid)
			}
			notifyStarted()
			<-child.exitCh
			uptime = time.Since(child.startedAt)
			recordChildExit(child.waitStatus, child.reaped)
			groupStopped := true
			if isSupervisor {
				groupStopped = child.stopProcessGroup(reaper, cfg.Timings.ProcessGroupKillGrace, cfg.Timings.SIGKILLReapWait)
			}
			waitChildIODone(child, svc.spec.Name, cfg.Timings.ChildIODrainTimeout, stderrW)
			svc.mu.Lock()
			if isSupervisor && (child.nativeListener.inode != 0 || cfg.Trial != nil) && !groupStopped {
				svc.unconfirmedPGID = child.pgid
			}
			if svc.current == child {
				svc.current = nil
			}
			cleanRetired := svc.retireOnCleanExit && svc.readyForRetire && child.reaped && child.waitStatus.Exited() && child.waitStatus.ExitStatus() == 0
			prematureStop := svc.retireOnCleanExit && !svc.readyForRetire
			if cleanRetired {
				svc.stopped = true
				svc.retired = true
			} else if prematureStop {
				svc.stopped = true
			}
			svc.mu.Unlock()
			if isSupervisor && (child.nativeListener.inode != 0 || cfg.Trial != nil) && !groupStopped {
				if onFatal != nil {
					onFatal(errors.New("runtime supervisor process group did not stop"))
				}
				return
			}
			if cleanRetired {
				svc.notifyExit()
				stderrW.writePrefixedLine("[launcher] ", fmt.Sprintf("%s exited cleanly (status 0); retired without restart", svc.spec.Name))
				return
			}
			if prematureStop {
				svc.notifyExit()
				return
			}
		}

		svc.mu.Lock()
		stopped := svc.stopped
		svc.mu.Unlock()
		if stopped || shutdownCtx.Err() != nil {
			return
		}

		if isSupervisor {
			if uptime < cfg.Timings.SupervisorShortRunWindow {
				consecutiveShortFailures++
				if consecutiveShortFailures >= cfg.Timings.SupervisorMaxConsecutiveShortFailures {
					if onFatal != nil {
						onFatal(fmt.Errorf(
							"supervisor failed %d consecutive starts under %s",
							consecutiveShortFailures,
							cfg.Timings.SupervisorShortRunWindow,
						))
					}
					return
				}
			} else {
				consecutiveShortFailures = 0
			}
		}

		var waitDur time.Duration
		waitDur, backoff = nextRestartBackoff(backoff, uptime, cfg.Timings)
		timer := time.NewTimer(waitDur)
		select {
		case <-shutdownCtx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func shutdownServices(
	ingSvc, mgrSvc, supSvc *managedService,
	reaper *centralReaper,
	timings TimingConfig,
	stderrW *syncLineWriter,
	afterManagerStopped func(),
) bool {
	for _, svc := range []*managedService{ingSvc, mgrSvc, supSvc} {
		if svc == nil {
			continue
		}
		svc.mu.Lock()
		svc.stopped = true
		svc.mu.Unlock()
	}

	// 1. SIGTERM Ingress; wait up to drain timeout + 5s; SIGKILL if still alive.
	ingressStopped := stopSingleService(ingSvc, reaper, timings.DrainTimeout+timings.IngressDrainGraceExtra, false, 0, timings.SIGKILLReapWait, timings.ChildIODrainTimeout, stderrW)
	// 2. SIGTERM Manager; wait up to 15s; then SIGKILL.
	managerStopped := stopSingleService(mgrSvc, reaper, timings.ManagerShutdownTimeout, false, 0, timings.SIGKILLReapWait, timings.ChildIODrainTimeout, stderrW)
	if afterManagerStopped != nil {
		afterManagerStopped()
	}
	// 3. SIGTERM Supervisor; wait up to 15s; then kill and reap its process group (CPA).
	supervisorStopped := stopSingleService(supSvc, reaper, timings.SupervisorShutdownTimeout, true, timings.ProcessGroupKillGrace, timings.SIGKILLReapWait, timings.ChildIODrainTimeout, stderrW)
	return ingressStopped && managerStopped && supervisorStopped
}

func stopSingleService(
	svc *managedService,
	reaper *centralReaper,
	timeout time.Duration,
	killProcessGroupAfter bool,
	pgKillGrace time.Duration,
	sigkillReapWait time.Duration,
	ioDrainTimeout time.Duration,
	stderrW *syncLineWriter,
) bool {
	if svc == nil {
		return true
	}
	svc.mu.Lock()
	child := svc.current
	groupStopFailed := svc.unconfirmedPGID != 0
	svc.mu.Unlock()
	if child == nil {
		return !groupStopFailed
	}

	if child.nativeListener.inode != 0 {
		reaper.mu.Lock()
		if reaper.children[child.pid] == child {
			_ = syscall.Kill(child.pid, syscall.SIGTERM)
		}
		reaper.mu.Unlock()
	} else if child.pid > 0 {
		_ = syscall.Kill(child.pid, syscall.SIGTERM)
	}

	exited := true
	timer := time.NewTimer(timeout)
	select {
	case <-child.exitCh:
		timer.Stop()
	case <-timer.C:
		if child.pgid > 0 {
			_ = syscall.Kill(-child.pgid, syscall.SIGKILL)
		}
		if child.pid > 0 {
			_ = syscall.Kill(child.pid, syscall.SIGKILL)
		}
		if !waitChildExitAfterSIGKILL(child, reaper, sigkillReapWait) {
			exited = false
			stderrW.writePrefixedLine("[launcher] ", fmt.Sprintf(
				"%s (pid %d) did not exit within %s after SIGKILL; continuing shutdown",
				svc.spec.Name,
				child.pid,
				sigkillReapWait,
			))
		}
	}

	groupStopped := true
	if killProcessGroupAfter {
		groupStopped = child.stopProcessGroup(reaper, pgKillGrace, sigkillReapWait)
	}
	waitChildIODone(child, svc.spec.Name, ioDrainTimeout, stderrW)
	if !exited || !groupStopped {
		svc.mu.Lock()
		svc.unconfirmedPGID = child.pgid
		svc.mu.Unlock()
		return false
	}
	return true
}

func upgradeWorkerReapTimeout(timings TimingConfig) time.Duration {
	wait := timings.SIGKILLReapWait + timings.ChildIODrainTimeout
	if wait <= 0 {
		wait = SIGKILLReapWait + ChildIODrainTimeout
	}
	return wait
}

// stopUpgradeWorkerService terminates the upgrade worker child, bounds the
// supervision-loop and reaper waits by an explicit reap deadline independent of
// long-lived opCtx, and fails closed with an error if the child survives or
// remains unreaped when degraded Manager hand-off is requested (loopDone != nil).
func stopUpgradeWorkerService(
	ctx context.Context,
	upgradeSvc *managedService,
	cancelUpgrade context.CancelFunc,
	loopDone <-chan struct{},
	reaper *centralReaper,
	timings TimingConfig,
	stderrW *syncLineWriter,
) error {
	if upgradeSvc == nil {
		return nil
	}
	upgradeSvc.mu.Lock()
	upgradeSvc.stopped = true
	upgradeSvc.mu.Unlock()
	if cancelUpgrade != nil {
		cancelUpgrade()
	}
	stopSingleService(upgradeSvc, reaper, timings.ManagerShutdownTimeout, false, 0, timings.SIGKILLReapWait, timings.ChildIODrainTimeout, stderrW)
	if loopDone == nil {
		return nil
	}

	reapBudget := upgradeWorkerReapTimeout(timings)
	reapDeadlineTime := time.Now().Add(reapBudget)
	reapDeadline := time.NewTimer(reapBudget)
	defer reapDeadline.Stop()

	select {
	case <-loopDone:
	case <-reapDeadline.C:
		stderrW.writePrefixedLine("[launcher] ", fmt.Sprintf(
			"upgrade worker supervision did not exit within bounded reap deadline (%s)",
			reapBudget,
		))
	case <-ctx.Done():
		stderrW.writePrefixedLine("[launcher] ", "upgrade worker supervision did not exit before shutdown; continuing")
		return ctx.Err()
	}

	if ctx.Err() != nil {
		return ctx.Err()
	}
	if pid := upgradeSvc.currentPID(); pid > 0 && childPidAlive(pid) {
		return fmt.Errorf("upgrade worker process %d survived the bounded shutdown wait; refusing to start Manager while it may still own the upgrade socket", pid)
	}
	reapCtx, cancelReap := context.WithDeadline(ctx, reapDeadlineTime)
	reaped := upgradeSvc.waitReaped(reapCtx)
	cancelReap()
	if !reaped {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("upgrade worker was not reaped within the bounded shutdown wait; refusing to start Manager while its exit is unobserved")
	}
	return nil
}

func waitChildExitAfterSIGKILL(child *runningChild, reaper *centralReaper, wait time.Duration) bool {
	if wait <= 0 {
		wait = SIGKILLReapWait
	}
	deadline := time.Now().Add(wait)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if reaper != nil {
			reaper.reapAvailable()
		}
		select {
		case <-child.exitCh:
			return true
		default:
		}
		if !time.Now().Before(deadline) {
			return false
		}
		select {
		case <-child.exitCh:
			return true
		case <-ticker.C:
		}
	}
}

func waitChildIODone(child *runningChild, name string, timeout time.Duration, stderrW *syncLineWriter) {
	if child == nil {
		return
	}
	if timeout <= 0 {
		timeout = ChildIODrainTimeout
	}
	timer := time.NewTimer(timeout)
	select {
	case <-child.ioDone:
		timer.Stop()
	case <-timer.C:
		stderrW.writePrefixedLine("[launcher] ", fmt.Sprintf(
			"%s (pid %d) stdio did not close within %s; detaching output pipes and continuing",
			name,
			child.pid,
			timeout,
		))
		child.closeOutputPipes()
	}
}

func (c *runningChild) stopProcessGroup(reaper *centralReaper, grace, sigkillWait time.Duration) bool {
	if c.nativeListener.inode == 0 {
		return terminateAndReapProcessGroup(c.pgid, reaper, grace, sigkillWait)
	}
	// The restart and shutdown paths can meet here. Only one should signal
	// the old group, and both must observe its result before proceeding.
	c.groupStopOnce.Do(func() {
		c.groupStopped = terminateAndReapProcessGroup(c.pgid, reaper, grace, sigkillWait)
	})
	return c.groupStopped
}

func terminateAndReapProcessGroup(pgid int, reaper *centralReaper, grace, sigkillWait time.Duration) bool {
	if pgid <= 0 {
		return true
	}
	if err := syscall.Kill(-pgid, syscall.SIGTERM); err != nil && errors.Is(err, syscall.ESRCH) {
		reaper.reapAvailable()
		return true
	}
	if grace <= 0 {
		grace = 100 * time.Millisecond
	}
	if sigkillWait <= 0 {
		sigkillWait = SIGKILLReapWait
	}
	deadline := time.Now().Add(grace)
	for time.Now().Before(deadline) {
		reaper.reapAvailable()
		if err := syscall.Kill(-pgid, 0); errors.Is(err, syscall.ESRCH) {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = syscall.Kill(-pgid, syscall.SIGKILL)
	killDeadline := time.Now().Add(sigkillWait)
	for time.Now().Before(killDeadline) {
		reaper.reapAvailable()
		if err := syscall.Kill(-pgid, 0); errors.Is(err, syscall.ESRCH) {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH)
}

// waitForReadiness blocks until check succeeds, logging periodically. It returns
// only when the launcher is shutting down, so a downstream service never starts
// before its upstream is ready.
func waitForReadiness(ctx, shutdownCtx context.Context, label string, stderrW *syncLineWriter, check func(context.Context) bool, interval time.Duration) error {
	if interval <= 0 {
		interval = DefaultReadinessPollInterval
	}
	start := time.Now()
	nextLog := start.Add(ReadinessLogInterval)
	for {
		if check(ctx) {
			return nil
		}
		select {
		case <-shutdownCtx.Done():
			return shutdownCtx.Err()
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
		if !time.Now().Before(nextLog) {
			stderrW.writePrefixedLine("[launcher] ", fmt.Sprintf("%s is not ready after %s; still waiting", label, time.Since(start).Round(time.Second)))
			nextLog = time.Now().Add(ReadinessLogInterval)
		}
	}
}

func waitUpgradeWorkerStartup(
	ctx, shutdownCtx context.Context,
	svc *managedService,
	firstStart <-chan struct{},
	fatalErrCh <-chan error,
	socketPath string,
	timings TimingConfig,
) (ready bool, reason string, fatalErr error, canceled bool) {
	timeout := timings.UpgradeWorkerReadyTimeout
	if timeout <= 0 {
		timeout = UpgradeWorkerReadyTimeout
	}
	maxFailures := timings.UpgradeWorkerMaxInitialFailures
	if maxFailures <= 0 {
		maxFailures = UpgradeWorkerMaxInitialFailures
	}
	pollInterval := timings.ReadinessPollInterval
	if pollInterval <= 0 {
		pollInterval = DefaultReadinessPollInterval
	}

	deadlineTimer := time.NewTimer(timeout)
	defer deadlineTimer.Stop()

	started := false
	for {
		if !started {
			select {
			case <-firstStart:
				started = true
			default:
			}
		}
		if !started {
			if failures := svc.nonZeroFailureCount(); failures >= maxFailures {
				return false, fmt.Sprintf("exited non-zero %d times before starting", failures), nil, false
			}
			select {
			case <-firstStart:
				started = true
				continue
			case <-svc.exitNotify:
				continue
			case <-deadlineTimer.C:
				return false, fmt.Sprintf("did not start within %s", timeout), nil, false
			case err := <-fatalErrCh:
				return false, "", err, false
			case <-shutdownCtx.Done():
				return false, "", nil, true
			case <-ctx.Done():
				return false, "", nil, true
			}
		}

		if socketPath == "" {
			return true, "", nil, false
		}
		dialer := net.Dialer{Timeout: pollInterval * 2}
		if conn, err := dialer.DialContext(ctx, "unix", socketPath); err == nil {
			_ = conn.Close()
			return true, "", nil, false
		}
		if failures := svc.nonZeroFailureCount(); failures >= maxFailures {
			return false, fmt.Sprintf("exited non-zero %d times before socket readiness", failures), nil, false
		}

		pollTimer := time.NewTimer(pollInterval)
		select {
		case <-pollTimer.C:
		case <-svc.exitNotify:
			pollTimer.Stop()
		case <-deadlineTimer.C:
			pollTimer.Stop()
			return false, fmt.Sprintf("socket not ready after %s", timeout), nil, false
		case err := <-fatalErrCh:
			pollTimer.Stop()
			return false, "", err, false
		case <-shutdownCtx.Done():
			pollTimer.Stop()
			return false, "", nil, true
		case <-ctx.Done():
			pollTimer.Stop()
			return false, "", nil, true
		}
	}
}

func waitBackfillReaderStartup(
	ctx, shutdownCtx context.Context,
	svc *managedService,
	firstStart <-chan struct{},
	fatalErrCh <-chan error,
	socketPath string,
	timings TimingConfig,
) (ready bool, reason string, fatalErr error, canceled bool) {
	timeout := timings.BackfillReaderReadyTimeout
	if timeout <= 0 {
		timeout = BackfillReaderReadyTimeout
	}
	pollInterval := timings.ReadinessPollInterval
	if pollInterval <= 0 {
		pollInterval = DefaultReadinessPollInterval
	}

	deadlineTimer := time.NewTimer(timeout)
	defer deadlineTimer.Stop()

	prematureExitReason := func() (string, bool) {
		if failures := svc.nonZeroFailureCount(); failures > 0 {
			return "exited non-zero before becoming ready", true
		}
		if exits := svc.totalExitCount(); exits > 0 {
			return "exited cleanly before becoming ready", true
		}
		select {
		case <-svc.doneCh:
			return "supervision exited before becoming ready", true
		default:
		}
		return "", false
	}

	started := false
	for {
		if shutdownCtx.Err() != nil || ctx.Err() != nil {
			return false, "", nil, true
		}
		if reason, exited := prematureExitReason(); exited {
			return false, reason, nil, false
		}
		if !started {
			select {
			case <-firstStart:
				started = true
			default:
			}
		}
		if !started {
			select {
			case <-firstStart:
				started = true
				continue
			case <-svc.exitNotify:
				continue
			case <-svc.doneCh:
				continue
			case <-deadlineTimer.C:
				if shutdownCtx.Err() != nil || ctx.Err() != nil {
					return false, "", nil, true
				}
				return false, fmt.Sprintf("did not start within %s", timeout), nil, false
			case err := <-fatalErrCh:
				return false, "", err, false
			case <-shutdownCtx.Done():
				return false, "", nil, true
			case <-ctx.Done():
				return false, "", nil, true
			}
		}

		startGen := svc.startCount()
		if socketPath == "" {
			if svc.markReadyForRetire(startGen) {
				return true, "", nil, false
			}
			if reason, exited := prematureExitReason(); exited {
				return false, reason, nil, false
			}
			return false, "exited before becoming ready", nil, false
		}
		if backfillReaderHealthOK(ctx, socketPath, max(pollInterval*2, 250*time.Millisecond)) {
			if svc.markReadyForRetire(startGen) {
				return true, "", nil, false
			}
			if reason, exited := prematureExitReason(); exited {
				return false, reason, nil, false
			}
			return false, "exited before becoming ready", nil, false
		}
		if shutdownCtx.Err() != nil || ctx.Err() != nil {
			return false, "", nil, true
		}
		if reason, exited := prematureExitReason(); exited {
			return false, reason, nil, false
		}

		pollTimer := time.NewTimer(pollInterval)
		select {
		case <-pollTimer.C:
		case <-svc.exitNotify:
			pollTimer.Stop()
		case <-svc.doneCh:
			pollTimer.Stop()
		case <-deadlineTimer.C:
			pollTimer.Stop()
			if shutdownCtx.Err() != nil || ctx.Err() != nil {
				return false, "", nil, true
			}
			return false, fmt.Sprintf("socket not ready after %s", timeout), nil, false
		case err := <-fatalErrCh:
			pollTimer.Stop()
			return false, "", err, false
		case <-shutdownCtx.Done():
			pollTimer.Stop()
			return false, "", nil, true
		case <-ctx.Done():
			pollTimer.Stop()
			return false, "", nil, true
		}
	}
}

func trialReadinessHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DisableKeepAlives: true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func trialManagerHealthOK(ctx context.Context, client *http.Client, healthURL string) bool {
	return trialManagerHealthErr(ctx, client, healthURL) == nil
}

func trialManagerHealthErr(ctx context.Context, client *http.Client, healthURL string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, healthURL, nil)
	if err != nil {
		return httpProbeRequestError(healthProbePath, err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return httpProbeRequestError(healthProbePath, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return httpProbeStatusError(healthProbePath, resp.StatusCode)
	}
	var payload struct {
		OK bool `json:"ok"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&payload); err != nil {
		return httpProbeDecodeError(healthProbePath, err)
	}
	if !payload.OK {
		return &probeError{Category: "ready_false", Path: healthProbePath, StatusCode: http.StatusOK}
	}
	return nil
}

func httpProbeDecodeError(path string, err error) *probeError {
	if isProbeTimeout(err) || errors.Is(err, context.Canceled) {
		return httpProbeRequestError(path, err)
	}
	return &probeError{Category: "http_decode", Path: path, StatusCode: http.StatusOK}
}

type trialEmbeddedReadinessResponse struct {
	Supported bool
	Required  bool `json:"required"`
	Ready     bool `json:"ready"`
	Failed    bool `json:"failed"`
}

func trialEmbeddedReadinessURL(cfg SupervisorConfig) string {
	if cfg.Trial != nil {
		if addr := strings.TrimSpace(cfg.Trial.ManagerAddr); addr != "" {
			return "http://" + addr + "/internal/v1/trial/readiness"
		}
	}
	if healthURL := strings.TrimSpace(cfg.ManagerHealthURL); healthURL != "" {
		if parsed, err := url.Parse(healthURL); err == nil && parsed.Host != "" {
			parsed.Path = "/internal/v1/trial/readiness"
			parsed.RawPath = ""
			parsed.RawQuery = ""
			parsed.Fragment = ""
			return parsed.String()
		}
	}
	return ""
}

func queryTrialEmbeddedReadiness(ctx context.Context, client *http.Client, readinessURL, token string) (trialEmbeddedReadinessResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, readinessURL, nil)
	if err != nil {
		return trialEmbeddedReadinessResponse{}, httpProbeRequestError(trialReadinessProbePath, err)
	}
	if strings.TrimSpace(token) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
	}
	resp, err := client.Do(req)
	if err != nil {
		return trialEmbeddedReadinessResponse{}, httpProbeRequestError(trialReadinessProbePath, err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusNotFound:
		return trialEmbeddedReadinessResponse{Supported: false, Ready: true}, nil
	case http.StatusOK:
		var wire struct {
			Required *bool   `json:"required"`
			Ready    *bool   `json:"ready"`
			Failed   *bool   `json:"failed"`
			Reason   *string `json:"reason"` // validate the wire type; never log it
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&wire); err != nil {
			return trialEmbeddedReadinessResponse{}, httpProbeDecodeError(trialReadinessProbePath, err)
		}
		if wire.Required == nil || wire.Ready == nil || wire.Failed == nil {
			return trialEmbeddedReadinessResponse{}, &probeError{Category: "http_decode", Path: trialReadinessProbePath, StatusCode: http.StatusOK}
		}
		return trialEmbeddedReadinessResponse{
			Supported: true,
			Required:  *wire.Required,
			Ready:     *wire.Ready,
			Failed:    *wire.Failed,
		}, nil
	default:
		return trialEmbeddedReadinessResponse{}, httpProbeStatusError(trialReadinessProbePath, resp.StatusCode)
	}
}

func evaluateTrialReadinessDecision(res trialEmbeddedReadinessResponse, requiredGateObserved *atomic.Bool) (ready bool, terminalFail bool) {
	if !res.Supported {
		if requiredGateObserved != nil && requiredGateObserved.Load() {
			return false, true
		}
		return true, false
	}
	if res.Required && requiredGateObserved != nil {
		requiredGateObserved.Store(true)
	}
	if res.Failed {
		return false, true
	}
	if !res.Ready {
		return false, false
	}
	return true, false
}

func trialEmbeddedReadinessErr(res trialEmbeddedReadinessResponse, observed *atomic.Bool) error {
	ready, terminal := evaluateTrialReadinessDecision(res, observed)
	if ready {
		return nil
	}
	detail := &probeError{Category: "ready_false", Path: trialReadinessProbePath, StatusCode: http.StatusOK}
	if !res.Supported {
		detail.Category, detail.StatusCode = "readiness_gate_missing", http.StatusNotFound
	} else if terminal {
		detail.Category = "ready_failed"
	}
	return detail
}

// trialFailureRecord is a value snapshot captured before child teardown.
type trialFailureRecord struct {
	Code, Stage, Category, Component, Addr, Path             string
	StatusCode, PID, ExitPID, Starts, NonZeroExits, ExitCode int
	Running, HasExit                                         bool
	Signal                                                   syscall.Signal
	Elapsed                                                  time.Duration
}

func trialProbeDetail(err error) probeError {
	var probe *probeError
	if !errors.As(err, &probe) {
		if isProbeTimeout(err) {
			return probeError{Category: "http_timeout"}
		}
		return probeError{Category: "ready_check_error"}
	}
	detail := *probe
	switch detail.Category {
	case "tcp_timeout", "tcp_refused", "tcp_error", "http_timeout", "http_transport", "http_status", "auth_rejected", "http_decode",
		"proc_timeout", "proc_canceled", "proc_pid_invalid", "proc_generation_changed", "proc_tables_unreadable", "proc_parse_error",
		"proc_foreign_listener", "proc_listen_missing", "ready_false", "ready_failed", "readiness_gate_missing", "ready_check_false":
	default:
		detail.Category = "ready_check_error"
	}
	switch detail.Path {
	case runtimeHandshakeProbePath, runtimeStatusProbePath, healthProbePath, trialReadinessProbePath:
	default:
		detail.Path = ""
	}
	if detail.StatusCode < 100 || detail.StatusCode > 599 {
		detail.StatusCode = 0
	}
	return detail
}

func trialDiagnosticAddr(addr string) string {
	if parsed, err := netip.ParseAddrPort(addr); err == nil && parsed.Addr().Zone() == "" {
		return parsed.String()
	}
	host, port, err := net.SplitHostPort(addr)
	if err == nil && strings.EqualFold(host, "localhost") {
		if port, err := strconv.ParseUint(port, 10, 16); err == nil {
			return fmt.Sprintf("localhost:%d", port)
		}
	}
	return ""
}

func trialDiagnosticURLAddr(targetURL string) string {
	if parsed, err := url.Parse(targetURL); err == nil {
		return trialDiagnosticAddr(parsed.Host)
	}
	return ""
}

func (rec trialFailureRecord) log(w io.Writer, slot string, consecutive, limit int) {
	if w == nil {
		return
	}
	if slot != "base" && (len(slot) > 128 || ValidateCanonicalSlotVersion(slot) != nil) {
		slot = "unknown"
	}
	// Submit the whole line at once, including when w is a line sink adapter.
	var line strings.Builder
	if consecutive > 0 {
		_, _ = fmt.Fprintf(&line, "[launcher] trial %s soak probe transient timeout (stage=%s, component=%s, category=%s, consecutive=%d/%d", slot, rec.Stage, rec.Component, rec.Category, consecutive, limit)
	} else {
		_, _ = fmt.Fprintf(&line, "[launcher] trial %s failure detail (stage=%s, code=%s, component=%s, category=%s", slot, rec.Stage, rec.Code, rec.Component, rec.Category)
	}
	_, _ = fmt.Fprintf(&line, ", elapsed=%s", rec.Elapsed.Round(time.Millisecond))
	if rec.Addr != "" {
		_, _ = fmt.Fprintf(&line, ", addr=%s", rec.Addr)
	}
	if rec.Path != "" {
		_, _ = fmt.Fprintf(&line, ", path=%s", rec.Path)
	}
	if rec.StatusCode != 0 {
		_, _ = fmt.Fprintf(&line, ", status=%d", rec.StatusCode)
	}
	if rec.PID != 0 || rec.ExitPID != 0 || rec.Starts != 0 || rec.NonZeroExits != 0 || rec.HasExit {
		_, _ = fmt.Fprintf(&line, ", pid=%d, starts=%d, non_zero_exits=%d, running=%t, has_exit=%t", rec.PID, rec.Starts, rec.NonZeroExits, rec.Running, rec.HasExit)
		if rec.HasExit {
			if rec.ExitPID > 0 && rec.ExitPID != rec.PID {
				_, _ = fmt.Fprintf(&line, ", exit_pid=%d", rec.ExitPID)
			}
			_, _ = fmt.Fprintf(&line, ", exit_code=%d, signal=%d", rec.ExitCode, rec.Signal)
		}
	}
	line.WriteString(")\n")
	_, _ = io.WriteString(w, line.String())
}

type trialChild struct {
	svc             *managedService
	component, code string
	optional        bool // workers may exit cleanly after their startup work
}

func (c trialChild) failure(rec trialFailureRecord) trialFailureRecord {
	rec.Code, rec.Component, rec.Category = c.code, c.component, "child_not_running"
	switch {
	case rec.Starts > 1:
		rec.Category = "child_restarted"
	case rec.HasExit:
		rec.Category = "child_exit"
	case rec.NonZeroExits > 0 && rec.Starts == 0:
		rec.Category = "child_start_failed"
	}
	return rec
}

func trialHelperStartupFailure(child trialChild, elapsed time.Duration) trialFailureRecord {
	snap := child.svc.diagnosticSnapshot()
	rec := child.failure(snap)
	if snap.Running && snap.Starts <= 1 && snap.NonZeroExits == 0 && !snap.HasExit {
		rec.Category = "startup_failed"
	}
	rec.Stage, rec.Elapsed = "startup", elapsed
	return rec
}

func trialChildFailure(children []trialChild, starting bool) trialFailureRecord {
	for _, child := range children {
		if child.svc == nil {
			continue
		}
		rec := child.svc.diagnosticSnapshot()
		if rec.NonZeroExits > 0 || rec.Starts > 1 || (!child.optional && (!starting || rec.Starts > 0) && !rec.Running) {
			return child.failure(rec)
		}
	}
	return trialFailureRecord{}
}

func trialCoreChildren(sup, mgr, ing *managedService) [3]trialChild {
	return [3]trialChild{
		{svc: sup, component: "supervisor", code: FailureCodeSupervisorStartupFailed},
		{svc: mgr, component: "manager", code: FailureCodeManagerStartupFailed},
		{svc: ing, component: "ingress", code: FailureCodeIngressStartupFailed},
	}
}

func trialContextCanceledOrExpired(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	if ctx.Err() != nil {
		return true
	}
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return true
	}
	return false
}

func trialPhaseInterruption(opCtx, shutdownCtx context.Context, trialDeadline time.Time, getTrialFailure func() string) string {
	if code := getTrialFailure(); code != "" {
		return code
	}
	if trialContextCanceledOrExpired(opCtx) {
		return "canceled"
	}
	if shutdownCtx.Err() != nil {
		// The watchdog publishes before canceling shutdownCtx.
		return firstNonEmptyString(getTrialFailure(), "canceled")
	}
	if !trialDeadline.IsZero() && !time.Now().Before(trialDeadline) {
		return FailureCodeTrialTimeout
	}
	return ""
}

func newTrialPhaseContext(opCtx, shutdownCtx context.Context, deadline time.Time) (context.Context, context.CancelFunc) {
	var phaseCtx context.Context
	var cancel context.CancelFunc
	if deadline.IsZero() {
		phaseCtx, cancel = context.WithCancel(opCtx)
	} else {
		phaseCtx, cancel = context.WithDeadline(opCtx, deadline)
	}
	stop := context.AfterFunc(shutdownCtx, cancel)
	if shutdownCtx.Err() != nil {
		cancel()
	}
	return phaseCtx, func() {
		stop()
		cancel()
	}
}

func trialPhaseFailure(code, stage string, elapsed time.Duration) trialFailureRecord {
	rec := trialFailureRecord{Code: code, Stage: stage, Elapsed: elapsed, Component: "launcher", Category: "phase_interrupted"}
	if code == FailureCodeTrialTimeout {
		rec.Category = "trial_deadline"
	}
	return rec
}

func waitForTrialEmbeddedReadiness(
	ctx context.Context,
	shutdownCtx context.Context,
	cfg SupervisorConfig,
	trialDeadline time.Time,
	reaper *centralReaper,
	supSvc, mgrSvc, ingSvc *managedService,
	fatalErrCh <-chan error,
	getTrialFailure func() string,
	stderr io.Writer,
) string {
	var observed atomic.Bool
	return waitForTrialEmbeddedReadinessWithGate(ctx, shutdownCtx, cfg, trialDeadline, reaper, supSvc, mgrSvc, ingSvc, fatalErrCh, getTrialFailure, stderr, &observed).Code
}

func waitForTrialEmbeddedReadinessWithGate(
	ctx context.Context,
	shutdownCtx context.Context,
	cfg SupervisorConfig,
	trialDeadline time.Time,
	reaper *centralReaper,
	supSvc, mgrSvc, ingSvc *managedService,
	fatalErrCh <-chan error,
	getTrialFailure func() string,
	stderr io.Writer,
	requiredGateObserved *atomic.Bool,
) trialFailureRecord {
	readinessURL := trialEmbeddedReadinessURL(cfg)
	if readinessURL == "" {
		return trialFailureRecord{}
	}
	const stage = "embedded_wait"
	started := time.Now()
	token := ""
	if cfg.Trial != nil {
		token = cfg.Trial.LauncherToken
	}
	timeout := cfg.Timings.TrialEmbeddedReadyTimeout
	if timeout <= 0 {
		timeout = DefaultTrialEmbeddedReadyTimeout
	}
	deadline := started.Add(timeout)
	if !trialDeadline.IsZero() && trialDeadline.Before(deadline) {
		deadline = trialDeadline
	}
	pollInterval := cfg.Timings.TrialEmbeddedReadyPollInterval
	if pollInterval <= 0 {
		pollInterval = DefaultTrialEmbeddedReadyPoll
	}
	client := trialReadinessHTTPClient(max(pollInterval, 500*time.Millisecond) * 2)
	waitCtx, cancel := newTrialPhaseContext(ctx, shutdownCtx, deadline)
	defer cancel()
	children := trialCoreChildren(supSvc, mgrSvc, ingSvc)
	interrupt := func() trialFailureRecord {
		if code := trialPhaseInterruption(ctx, shutdownCtx, trialDeadline, getTrialFailure); code != "" {
			return trialPhaseFailure(code, stage, time.Since(started))
		}
		if waitCtx.Err() != nil {
			if code := trialPhaseInterruption(ctx, shutdownCtx, trialDeadline, getTrialFailure); code != "" {
				return trialPhaseFailure(code, stage, time.Since(started))
			}
			return trialFailureRecord{Code: FailureCodeTrialTimeout, Stage: stage, Component: "embedded", Category: "readiness_wait_timeout", Elapsed: time.Since(started)}
		}
		return trialFailureRecord{}
	}
	pollTimer := time.NewTimer(0)
	defer pollTimer.Stop()
	waitLogged := false
	for {
		if rec := interrupt(); rec.Code != "" {
			return rec
		}
		if reaper != nil {
			reaper.reapAvailable()
		}
		if rec := trialChildFailure(children[:], false); rec.Code != "" {
			rec.Stage, rec.Elapsed = stage, time.Since(started)
			return rec
		}
		select {
		case <-pollTimer.C:
			res, err := queryTrialEmbeddedReadiness(waitCtx, client, readinessURL, token)
			if rec := interrupt(); rec.Code != "" {
				return rec
			}
			if err == nil {
				err = trialEmbeddedReadinessErr(res, requiredGateObserved)
				if err == nil {
					return trialFailureRecord{}
				}
			}
			detail := trialProbeDetail(err)
			switch detail.Category {
			case "auth_rejected", "ready_failed", "readiness_gate_missing":
				rec := mgrSvc.diagnosticSnapshot()
				rec.Code, rec.Stage, rec.Component, rec.Category = FailureCodeEmbeddedRuntimeFailed, stage, "embedded", detail.Category
				if detail.Category == "auth_rejected" {
					rec.Code = FailureCodeManagerStartupFailed
				}
				rec.Addr, rec.Path, rec.StatusCode, rec.Elapsed = trialDiagnosticURLAddr(readinessURL), detail.Path, detail.StatusCode, time.Since(started)
				return rec
			}
			if !waitLogged && stderr != nil {
				_, _ = fmt.Fprintf(stderr, "[launcher] waiting up to %s for embedded runtime readiness (category=%s)\n", time.Until(deadline).Round(time.Millisecond), detail.Category)
				waitLogged = true
			}
			pollTimer.Reset(pollInterval)
		case <-supSvc.exitNotify:
		case <-mgrSvc.exitNotify:
		case <-ingSvc.exitNotify:
		case <-fatalErrCh:
			if rec := interrupt(); rec.Code != "" {
				return rec
			}
			rec := children[0].failure(supSvc.diagnosticSnapshot())
			rec.Stage, rec.Elapsed = stage, time.Since(started)
			return rec
		case <-waitCtx.Done():
		}
	}
}

// trialAttemptTimeout is set only while the attempt's context is still in scope;
// checking after cancel would confuse attempt cancellation with its timeout.
type trialAttemptTimeout struct{ error }

func (e trialAttemptTimeout) Unwrap() error { return e.error }

func isAttemptLocalTimeout(phaseCtx, attemptCtx context.Context, err error) bool {
	return phaseCtx.Err() == nil && attemptCtx.Err() != context.Canceled && isProbeTimeout(err)
}

func runTrialProbeAttempt(phaseCtx context.Context, timeout time.Duration, probe func(context.Context) error) error {
	attemptCtx, cancel := context.WithTimeout(phaseCtx, timeout)
	defer cancel()
	err := probe(attemptCtx)
	if err == nil {
		err = attemptCtx.Err()
	}
	if isAttemptLocalTimeout(phaseCtx, attemptCtx, err) {
		return trialAttemptTimeout{err}
	}
	return err
}

func checkTrialSupervisorReadyErr(ctx context.Context, cfg SupervisorConfig, sup *managedService, attemptTimeout time.Duration) error {
	if cfg.nativeListener != nil {
		return runTrialProbeAttempt(ctx, min(attemptTimeout, DefaultTrialProbeTimeout), func(attemptCtx context.Context) error {
			return cfg.nativeListener.probe(attemptCtx, sup)
		})
	}
	return runTrialProbeAttempt(ctx, attemptTimeout, func(attemptCtx context.Context) error {
		if cfg.SupervisorTCPAddr != "" {
			if err := tcpProbeReadyErr(attemptCtx, cfg.SupervisorTCPAddr, attemptTimeout); err != nil {
				return err
			}
		}
		if cfg.SupervisorReadyCheckFunc != nil {
			return cfg.SupervisorReadyCheckFunc(attemptCtx)
		}
		if cfg.SupervisorReadyFunc != nil && !cfg.SupervisorReadyFunc(attemptCtx) {
			return &probeError{Category: "ready_check_false"}
		}
		return nil
	})
}

type trialProbePhase struct {
	opCtx, shutdownCtx, ctx context.Context
	trialDeadline           time.Time
	budgetDeadline          time.Time
	getTrialFailure         func() string
	checkProcesses          func() trialFailureRecord
	started                 time.Time
}

func (p trialProbePhase) interruption(stage string) trialFailureRecord {
	if code := trialPhaseInterruption(p.opCtx, p.shutdownCtx, p.trialDeadline, p.getTrialFailure); code != "" {
		return trialPhaseFailure(code, stage, time.Since(p.started))
	}
	if !p.budgetDeadline.IsZero() && !time.Now().Before(p.budgetDeadline) {
		if code := trialPhaseInterruption(p.opCtx, p.shutdownCtx, p.trialDeadline, p.getTrialFailure); code != "" {
			return trialPhaseFailure(code, stage, time.Since(p.started))
		}
		return trialFailureRecord{Code: FailureCodeTrialTimeout, Stage: stage, Component: "launcher", Category: "pre_commit_budget", Elapsed: time.Since(p.started)}
	}
	if p.ctx.Err() != nil {
		// Cancellation and the watchdog can race the first status read.
		if code := trialPhaseInterruption(p.opCtx, p.shutdownCtx, p.trialDeadline, p.getTrialFailure); code != "" {
			return trialPhaseFailure(code, stage, time.Since(p.started))
		}
		if !p.budgetDeadline.IsZero() {
			return trialFailureRecord{Code: FailureCodeTrialTimeout, Stage: stage, Component: "launcher", Category: "pre_commit_budget", Elapsed: time.Since(p.started)}
		}
		return trialPhaseFailure("canceled", stage, time.Since(p.started))
	}
	return trialFailureRecord{}
}

func (p trialProbePhase) processFailure(stage string) trialFailureRecord {
	if rec := p.interruption(stage); rec.Code != "" {
		return rec
	}
	rec := p.checkProcesses()
	if interrupted := p.interruption(stage); interrupted.Code != "" {
		return interrupted
	}
	rec.Stage, rec.Elapsed = stage, time.Since(p.started)
	return rec
}

func trialProbeTimeout(cfg SupervisorConfig) time.Duration {
	if cfg.Timings.TrialProbeTimeout > 0 {
		return cfg.Timings.TrialProbeTimeout
	}
	return DefaultTrialProbeTimeout
}

// sample runs the same ordered, positive checks for all soak stages and the
// pre-commit recheck. The caller alone decides whether to tolerate a timeout.
func (p trialProbePhase) sample(stage string, cfg SupervisorConfig, children [3]trialChild, client *http.Client, requiredGateObserved *atomic.Bool) (trialFailureRecord, bool) {
	if rec := p.processFailure(stage); rec.Code != "" {
		return rec, false
	}
	timeout := client.Timeout
	result := func(err error, child trialChild, component, addr string) (trialFailureRecord, bool) {
		if rec := p.interruption(stage); rec.Code != "" {
			return rec, false
		}
		if err == nil {
			return trialFailureRecord{}, false
		}
		if rec := p.processFailure(stage); rec.Code != "" {
			return rec, false
		}
		detail := trialProbeDetail(err)
		rec := child.svc.diagnosticSnapshot()
		rec.Code, rec.Stage, rec.Category, rec.Component = child.code, stage, detail.Category, component
		rec.Addr, rec.Path, rec.StatusCode, rec.Elapsed = addr, detail.Path, detail.StatusCode, time.Since(p.started)
		var localTimeout trialAttemptTimeout
		return rec, errors.As(err, &localTimeout)
	}
	if rec, retry := result(checkTrialSupervisorReadyErr(p.ctx, cfg, children[0].svc, timeout), children[0], "supervisor", trialDiagnosticAddr(cfg.SupervisorTCPAddr)); rec.Code != "" {
		return rec, retry
	}
	if cfg.ManagerHealthURL != "" {
		err := runTrialProbeAttempt(p.ctx, timeout, func(ctx context.Context) error {
			return trialManagerHealthErr(ctx, client, cfg.ManagerHealthURL)
		})
		if rec, retry := result(err, children[1], "manager", trialDiagnosticURLAddr(cfg.ManagerHealthURL)); rec.Code != "" {
			return rec, retry
		}
	}
	if readinessURL := trialEmbeddedReadinessURL(cfg); readinessURL != "" {
		token := ""
		if cfg.Trial != nil {
			token = cfg.Trial.LauncherToken
		}
		err := runTrialProbeAttempt(p.ctx, timeout, func(ctx context.Context) error {
			res, err := queryTrialEmbeddedReadiness(ctx, client, readinessURL, token)
			if err != nil {
				return err
			}
			return trialEmbeddedReadinessErr(res, requiredGateObserved)
		})
		if rec, retry := result(err, children[1], "embedded", trialDiagnosticURLAddr(readinessURL)); rec.Code != "" {
			if rec.Component == "embedded" && rec.Category != "auth_rejected" {
				rec.Code = FailureCodeEmbeddedRuntimeFailed
			}
			return rec, retry
		}
	}
	for _, ingress := range [...]struct{ addr, component string }{
		{cfg.IngressPublicTCPAddr, "ingress_public"}, {cfg.IngressAdminTCPAddr, "ingress_admin"},
	} {
		if addr := NormalizeTCPProbeAddr(ingress.addr); addr != "" {
			err := runTrialProbeAttempt(p.ctx, timeout, func(ctx context.Context) error {
				return tcpProbeReadyErr(ctx, addr, timeout)
			})
			if rec, retry := result(err, children[2], ingress.component, trialDiagnosticAddr(addr)); rec.Code != "" {
				return rec, retry
			}
		}
	}
	return p.processFailure(stage), false
}

func checkTrialChildrenReadyForCommit(
	opCtx, shutdownCtx context.Context,
	cfg SupervisorConfig,
	trialDeadline time.Time,
	children [3]trialChild,
	checkProcesses func() trialFailureRecord,
	getTrialFailure func() string,
	requiredGateObserved *atomic.Bool,
) trialFailureRecord {
	started := time.Now()
	budgetDeadline := started.Add(DefaultTrialPreCommitRecheckBudget)
	deadline := budgetDeadline
	if !trialDeadline.IsZero() && trialDeadline.Before(deadline) {
		deadline = trialDeadline
	}
	phaseCtx, cancel := newTrialPhaseContext(opCtx, shutdownCtx, deadline)
	defer cancel()
	phase := trialProbePhase{
		opCtx:           opCtx,
		shutdownCtx:     shutdownCtx,
		ctx:             phaseCtx,
		trialDeadline:   trialDeadline,
		budgetDeadline:  budgetDeadline,
		getTrialFailure: getTrialFailure,
		checkProcesses:  checkProcesses,
		started:         started,
	}
	rec, _ := phase.sample("pre_commit", cfg, children, trialReadinessHTTPClient(trialProbeTimeout(cfg)), requiredGateObserved)
	return rec
}

func runTrialStabilizationSoak(
	ctx context.Context,
	shutdownCtx context.Context,
	cfg SupervisorConfig,
	reaper *centralReaper,
	supSvc, mgrSvc, ingSvc *managedService,
	fatalErrCh <-chan error,
	getTrialFailure func() string,
) string {
	var observed atomic.Bool
	return runTrialStabilizationSoakWithGate(ctx, shutdownCtx, cfg, time.Time{}, reaper, supSvc, mgrSvc, ingSvc, fatalErrCh, getTrialFailure, &observed, nil).Code
}

func runTrialStabilizationSoakWithGate(
	opCtx, shutdownCtx context.Context,
	cfg SupervisorConfig,
	trialDeadline time.Time,
	reaper *centralReaper,
	supSvc, mgrSvc, ingSvc *managedService,
	fatalErrCh <-chan error,
	getTrialFailure func() string,
	requiredGateObserved *atomic.Bool,
	stderrW io.Writer,
) trialFailureRecord {
	started := time.Now()
	phaseCtx, cancel := newTrialPhaseContext(opCtx, shutdownCtx, trialDeadline)
	defer cancel()
	children := trialCoreChildren(supSvc, mgrSvc, ingSvc)
	checkProcesses := func() trialFailureRecord {
		if reaper != nil {
			reaper.reapAvailable()
		}
		return trialChildFailure(children[:], false)
	}
	phase := trialProbePhase{
		opCtx:           opCtx,
		shutdownCtx:     shutdownCtx,
		ctx:             phaseCtx,
		trialDeadline:   trialDeadline,
		getTrialFailure: getTrialFailure,
		checkProcesses:  checkProcesses,
		started:         started,
	}
	client := trialReadinessHTTPClient(trialProbeTimeout(cfg))
	pollInterval := cfg.Timings.ReadinessPollInterval
	if pollInterval <= 0 {
		pollInterval = DefaultReadinessPollInterval
	}
	limit := cfg.Timings.TrialProbeMaxConsecutiveTimeouts
	if limit <= 0 {
		limit = DefaultTrialProbeMaxConsecutiveTimeouts
	}
	slot := cfg.ActiveSlot
	if cfg.Trial != nil && slot == "" {
		slot = cfg.Trial.ActiveSlot
	}
	consecutive := 0
	check := func(stage string, allowTransientTimeout bool) (trialFailureRecord, bool) {
		rec, localTimeout := phase.sample(stage, cfg, children, client, requiredGateObserved)
		if rec.Code == "" {
			consecutive = 0
			return rec, true
		}
		if interrupted := phase.interruption(stage); interrupted.Code != "" {
			return interrupted, false
		}
		if !allowTransientTimeout || !localTimeout {
			return rec, false
		}
		consecutive++
		if consecutive > limit {
			return rec, false
		}
		rec.log(stderrW, slot, consecutive, limit)
		return trialFailureRecord{}, false
	}

	// An incomplete initial sample cannot start the stabilization clock.
	stage := "soak_initial"
	var soakTimer *time.Timer
	var soakDone <-chan time.Time
	pollTimer := time.NewTimer(0)
	defer pollTimer.Stop()
	pollDone := pollTimer.C
	for {
		if rec := phase.interruption(stage); rec.Code != "" {
			return rec
		}
		select {
		case <-soakDone:
			rec, _ := check("soak_closing", false)
			return rec
		case <-pollDone:
			// If both timers fired, prefer the strict closing sample.
			select {
			case <-soakDone:
				rec, _ := check("soak_closing", false)
				return rec
			default:
			}
			rec, healthy := check(stage, true)
			if rec.Code != "" {
				return rec
			}
			if healthy && soakTimer == nil {
				if cfg.Timings.TrialStabilizationWindow <= 0 {
					return trialFailureRecord{}
				}
				soakTimer = time.NewTimer(cfg.Timings.TrialStabilizationWindow)
				defer soakTimer.Stop()
				soakDone = soakTimer.C
				stage = "soak_poll"
				pollTicker := time.NewTicker(pollInterval)
				defer pollTicker.Stop()
				pollDone = pollTicker.C
			} else if soakTimer == nil {
				pollTimer.Reset(pollInterval)
			}
			continue
		case <-supSvc.exitNotify:
		case <-mgrSvc.exitNotify:
		case <-ingSvc.exitNotify:
		case <-fatalErrCh:
			if rec := phase.processFailure(stage); rec.Code != "" {
				return rec
			}
			rec := children[0].failure(supSvc.diagnosticSnapshot())
			rec.Stage, rec.Category, rec.Elapsed = stage, "child_fatal", time.Since(started)
			return rec
		case <-phaseCtx.Done():
		case <-shutdownCtx.Done():
		case <-opCtx.Done():
		}
		if rec := phase.processFailure(stage); rec.Code != "" {
			return rec
		}
	}
}

func buildSysProcAttr(spec ChildSpec, setCreds bool) *syscall.SysProcAttr {
	attr := &syscall.SysProcAttr{
		Setpgid: true,
	}
	if setCreds {
		cred := &syscall.Credential{
			Uid: uint32(spec.UID),
			Gid: uint32(spec.GID),
		}
		if spec.ClearSupp {
			cred.Groups = []uint32{}
		}
		attr.Credential = cred
	}
	return attr
}

// childPidAlive reports whether pid is still a live (possibly reaped-by-init but
// not yet gone) process. An unknown permission result counts as alive so the
// refusal stays fail-closed.
func childPidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
