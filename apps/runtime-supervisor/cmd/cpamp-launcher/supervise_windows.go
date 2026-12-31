//go:build windows

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	windowsMaxIngressShutdownBudget    = 8 * time.Second
	windowsMaxManagerShutdownBudget    = 8 * time.Second
	windowsMaxSupervisorShutdownBudget = 8 * time.Second
)

func boundedWindowsShutdownBudget(requested, capDur time.Duration) time.Duration {
	if requested <= 0 || requested > capDur {
		return capDur
	}
	return requested
}

type windowsSupervisorConfig struct {
	Paths               nativePathsAndAddrs
	Bins                windowsNativeBinaries
	GatewayDir          string
	RuntimeToken        string
	IngressControlToken string
	EnvMap              map[string]string
	Timings             TimingConfig
	Stdout              io.Writer
	Stderr              io.Writer
}

type windowsChildSpec struct {
	Name       string
	Prefix     string
	Executable string
	Dir        string
	Env        []string
	PIDFile    string
}

type windowsJobObject struct {
	handle windows.Handle
}

func newWindowsKillOnCloseJob() (*windowsJobObject, error) {
	h, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("CreateJobObject: %w", err)
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(
		h,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	if err != nil {
		_ = windows.CloseHandle(h)
		return nil, fmt.Errorf("SetInformationJobObject: %w", err)
	}
	return &windowsJobObject{handle: h}, nil
}

func (j *windowsJobObject) AssignPID(pid int) error {
	if j == nil || j.handle == 0 || pid <= 0 {
		return nil
	}
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(proc) }()
	return windows.AssignProcessToJobObject(j.handle, proc)
}

func (j *windowsJobObject) Close() error {
	if j == nil || j.handle == 0 {
		return nil
	}
	err := windows.CloseHandle(j.handle)
	j.handle = 0
	return err
}

type windowsManagedService struct {
	spec windowsChildSpec

	mu         sync.Mutex
	cmd        *exec.Cmd
	pid        int
	generation uint64
	doneCh     chan struct{}
	stopping   bool
}

func (s *windowsManagedService) currentPID() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pid
}

func (s *windowsManagedService) currentGeneration() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.generation
}

func (s *windowsManagedService) stop(timeout time.Duration, drainFn func(context.Context) bool) {
	s.mu.Lock()
	s.stopping = true
	cmd := s.cmd
	pid := s.pid
	s.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		return
	}

	deadline := time.Now().Add(timeout)
	gracefulRequested := false
	if drainFn != nil {
		if rem := time.Until(deadline); rem > 0 {
			drainCtx, cancel := context.WithTimeout(context.Background(), min(rem, 2*time.Second))
			if drainFn(drainCtx) {
				gracefulRequested = true
			}
			cancel()
		}
	}
	if pid > 0 {
		if err := windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(pid)); err == nil {
			gracefulRequested = true
		}
	}

	reapReserve := min(timeout/4, 1*time.Second)
	waitBudget := time.Until(deadline) - reapReserve
	if waitBudget < 0 {
		waitBudget = 0
	}
	if !gracefulRequested && waitBudget > 500*time.Millisecond {
		waitBudget = 500 * time.Millisecond
	}
	if waitBudget > 0 {
		select {
		case <-s.doneCh:
			return
		case <-time.After(waitBudget):
		}
	}

	_ = cmd.Process.Kill()
	reapWait := time.Until(deadline)
	if reapWait < 200*time.Millisecond {
		reapWait = 200 * time.Millisecond
	}
	select {
	case <-s.doneCh:
	case <-time.After(reapWait):
	}
}

type windowsReadinessTracker struct {
	mu           sync.Mutex
	initialReady bool
	ready        map[string]bool
	generation   map[string]uint64
	live         map[string]uint64
	onSync       func(allReady bool)
}

func newWindowsReadinessTracker(onSync func(allReady bool)) *windowsReadinessTracker {
	return &windowsReadinessTracker{
		ready: map[string]bool{
			"supervisor": false,
			"manager":    false,
			"ingress":    false,
		},
		generation: make(map[string]uint64, 3),
		live:       make(map[string]uint64, 3),
		onSync:     onSync,
	}
}

func (t *windowsReadinessTracker) nextGeneration(name string) uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.generation[name]++
	if t.live == nil {
		t.live = map[string]uint64{}
	}
	t.live[name] = t.generation[name]
	t.ready[name] = false
	t.syncLocked()
	return t.generation[name]
}

func (t *windowsReadinessTracker) retireGeneration(name string, gen uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if gen == 0 || t.live[name] != gen {
		return
	}
	delete(t.live, name)
	t.ready[name] = false
	t.syncLocked()
}

func (t *windowsReadinessTracker) setReady(name string, gen uint64, ready bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if gen == 0 || t.live[name] != gen {
		return false
	}
	t.ready[name] = ready
	t.syncLocked()
	return true
}

func (t *windowsReadinessTracker) markInitialReady() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.initialReady = true
	t.syncLocked()
}

func (t *windowsReadinessTracker) syncLocked() {
	allReady := t.initialReady && t.ready["supervisor"] && t.ready["manager"] && t.ready["ingress"]
	if t.onSync != nil {
		t.onSync(allReady)
	}
}

func resumeWindowsProcessThreads(pid int) error {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return fmt.Errorf("CreateToolhelp32Snapshot: %w", err)
	}
	defer func() { _ = windows.CloseHandle(snap) }()

	var te windows.ThreadEntry32
	te.Size = uint32(unsafe.Sizeof(te))
	if err := windows.Thread32First(snap, &te); err != nil {
		return fmt.Errorf("Thread32First: %w", err)
	}
	resumed := 0
	for {
		if te.OwnerProcessID == uint32(pid) {
			th, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, te.ThreadID)
			if err != nil {
				return fmt.Errorf("OpenThread(%d): %w", te.ThreadID, err)
			}
			_, rErr := windows.ResumeThread(th)
			_ = windows.CloseHandle(th)
			if rErr != nil {
				return fmt.Errorf("ResumeThread(%d): %w", te.ThreadID, rErr)
			}
			resumed++
		}
		if err := windows.Thread32Next(snap, &te); err != nil {
			if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
				break
			}
			return fmt.Errorf("Thread32Next: %w", err)
		}
	}
	if resumed == 0 {
		return fmt.Errorf("no suspended thread found for pid %d", pid)
	}
	return nil
}

func requestWindowsIngressDrain(controlAddr, controlToken string) func(context.Context) bool {
	url := "http://" + controlAddr + "/internal/drain"
	client := newLoopbackNoProxyHTTPClient(2 * time.Second)
	token := strings.TrimSpace(controlToken)
	return func(ctx context.Context) bool {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
		if err != nil {
			return false
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := client.Do(req)
		if err != nil {
			return false
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode >= 200 && resp.StatusCode < 300
	}
}

func runWindowsSupervisor(ctx context.Context, cfg windowsSupervisorConfig) error {
	job, err := newWindowsKillOnCloseJob()
	if err != nil {
		return err
	}
	defer func() { _ = job.Close() }()

	if strings.TrimSpace(cfg.IngressControlToken) == "" {
		tok, err := randomHexToken(32)
		if err != nil {
			return fmt.Errorf("generate ingress control token: %w", err)
		}
		cfg.IngressControlToken = tok
	}

	ingressBudget := boundedWindowsShutdownBudget(cfg.Timings.DrainTimeout+cfg.Timings.IngressDrainGraceExtra, windowsMaxIngressShutdownBudget)
	managerBudget := boundedWindowsShutdownBudget(cfg.Timings.ManagerShutdownTimeout, windowsMaxManagerShutdownBudget)
	supervisorBudget := boundedWindowsShutdownBudget(cfg.Timings.SupervisorShutdownTimeout, windowsMaxSupervisorShutdownBudget)
	totalDrainBudget := ingressBudget + managerBudget + supervisorBudget

	runDir := cfg.Paths.RunDir
	stopFile := filepath.Join(runDir, "launcher.stop")
	_ = os.Remove(stopFile)
	removeWindowsRunStateFiles(runDir)
	_ = writeAtomicPrivateFile(filepath.Join(runDir, "cpa.address"), []byte(cfg.Paths.RuntimeCPAAddr+"\n"), 0o600)
	_ = writeAtomicPrivateFile(filepath.Join(runDir, "launcher.drain"), []byte(fmt.Sprintf("%d\n", int(totalDrainBudget.Seconds()))), 0o600)
	_ = writeAtomicPrivateFile(cfg.Paths.PIDFile, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600)
	defer func() {
		removeWindowsRunStateFiles(runDir)
		_ = os.Remove(filepath.Join(runDir, "launcher.drain"))
		_ = os.Remove(cfg.Paths.PIDFile)
		_ = os.Remove(stopFile)
	}()

	shutdownCtx, cancelShutdown := context.WithCancel(ctx)
	defer cancelShutdown()

	// Poll run\launcher.stop every 200ms for graceful stop requests.
	go func() {
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-shutdownCtx.Done():
				return
			case <-ticker.C:
				if _, err := os.Lstat(stopFile); err == nil {
					cancelShutdown()
					return
				}
			}
		}
	}()

	supEnv := buildWindowsSupervisorEnv(cfg)
	mgrEnv := buildWindowsManagerEnv(cfg)
	ingEnv := buildWindowsIngressEnv(cfg)

	supSvc := &windowsManagedService{
		spec: windowsChildSpec{
			Name:       "supervisor",
			Prefix:     "[supervisor] ",
			Executable: cfg.Bins.Supervisor,
			Dir:        cfg.GatewayDir,
			Env:        supEnv,
			PIDFile:    filepath.Join(runDir, "runtime-supervisor.pid"),
		},
		doneCh: make(chan struct{}),
	}
	mgrSvc := &windowsManagedService{
		spec: windowsChildSpec{
			Name:       "manager",
			Prefix:     "[manager] ",
			Executable: cfg.Bins.Manager,
			Dir:        cfg.Paths.DataDir,
			Env:        mgrEnv,
			PIDFile:    filepath.Join(runDir, "manager.pid"),
		},
		doneCh: make(chan struct{}),
	}
	ingSvc := &windowsManagedService{
		spec: windowsChildSpec{
			Name:       "ingress",
			Prefix:     "[ingress] ",
			Executable: cfg.Bins.Ingress,
			Dir:        cfg.Paths.HomeDir,
			Env:        ingEnv,
			PIDFile:    filepath.Join(runDir, "ingress.pid"),
		},
		doneCh: make(chan struct{}),
	}

	fatalCh := make(chan error, 1)
	onFatal := func(err error) {
		select {
		case fatalCh <- err:
		default:
		}
		cancelShutdown()
	}

	var logMu sync.Mutex
	writeLog := func(w io.Writer, prefix, line string) {
		logMu.Lock()
		_, _ = fmt.Fprintln(w, prefix+line)
		logMu.Unlock()
	}
	readyFile := filepath.Join(runDir, "launcher.ready")
	readiness := newWindowsReadinessTracker(func(allReady bool) {
		if allReady && shutdownCtx.Err() == nil {
			readyBody := fmt.Sprintf(
				"pid=%d\nruntime_supervisor_pid=%d\nmanager_pid=%d\ningress_pid=%d\n",
				os.Getpid(),
				supSvc.currentPID(),
				mgrSvc.currentPID(),
				ingSvc.currentPID(),
			)
			_ = writeAtomicPrivateFile(readyFile, []byte(readyBody), 0o600)
			return
		}
		_ = os.Remove(readyFile)
	})

	supClient := newLoopbackNoProxyHTTPClient(max(cfg.Timings.ReadinessPollInterval*2, 500*time.Millisecond))
	supReadyCheck := func(checkCtx context.Context) bool {
		return supSvc.currentPID() > 0 && probeRuntimeSupervisorHTTPReady(checkCtx, supClient, cfg.Paths.RuntimeAddr, cfg.RuntimeToken)
	}
	mgrClient := readinessHTTPClient(cfg.Timings.ReadinessPollInterval)
	mgrHealthURL := "http://" + cfg.Paths.ManagerAddr + "/health"
	mgrBootURL := managerBootstrapURL(mgrHealthURL)
	mgrReadyCheck := func(checkCtx context.Context) bool {
		return mgrSvc.currentPID() > 0 && httpEndpointStatusOK(checkCtx, mgrClient, mgrHealthURL, mgrBootURL)
	}
	pubProbe := NormalizeTCPProbeAddr(cfg.Paths.IngressPublicAddr)
	ingReadyCheck := func(checkCtx context.Context) bool {
		return ingSvc.currentPID() > 0 &&
			tcpProbeReady(checkCtx, pubProbe, cfg.Timings.ReadinessPollInterval) &&
			tcpProbeReady(checkCtx, cfg.Paths.IngressControlAddr, cfg.Timings.ReadinessPollInterval)
	}
	ingressDrainFn := requestWindowsIngressDrain(cfg.Paths.IngressControlAddr, cfg.IngressControlToken)

	waitInitial := func(svc *windowsManagedService, label, key string, check func(context.Context) bool) error {
		return waitWindowsReadiness(shutdownCtx, label, cfg.Timings.ReadinessPollInterval, func(checkCtx context.Context) bool {
			gen := svc.currentGeneration()
			if gen == 0 || !check(checkCtx) {
				return false
			}
			return readiness.setReady(key, gen, true)
		})
	}

	// 1. Start runtime-supervisor and wait for loopback HTTP readiness.
	go superviseWindowsService(shutdownCtx, supSvc, job, cfg.Timings, true, supReadyCheck, readiness, cfg.Stdout, cfg.Stderr, writeLog, onFatal)
	if err := waitInitial(supSvc, "runtime-supervisor", "supervisor", supReadyCheck); err != nil {
		supSvc.stop(supervisorBudget, nil)
		select {
		case fErr := <-fatalCh:
			return fErr
		default:
			return err
		}
	}

	// 2. Start manager and wait for HTTP health/bootstrap readiness.
	go superviseWindowsService(shutdownCtx, mgrSvc, job, cfg.Timings, false, mgrReadyCheck, readiness, cfg.Stdout, cfg.Stderr, writeLog, onFatal)
	if err := waitInitial(mgrSvc, "manager", "manager", mgrReadyCheck); err != nil {
		mgrSvc.stop(managerBudget, nil)
		supSvc.stop(supervisorBudget, nil)
		select {
		case fErr := <-fatalCh:
			return fErr
		default:
			return err
		}
	}

	// 3. Start ingress and wait for public + admin TCP readiness.
	go superviseWindowsService(shutdownCtx, ingSvc, job, cfg.Timings, false, ingReadyCheck, readiness, cfg.Stdout, cfg.Stderr, writeLog, onFatal)
	if err := waitInitial(ingSvc, "ingress", "ingress", ingReadyCheck); err != nil {
		ingSvc.stop(ingressBudget, ingressDrainFn)
		mgrSvc.stop(managerBudget, nil)
		supSvc.stop(supervisorBudget, nil)
		select {
		case fErr := <-fatalCh:
			return fErr
		default:
			return err
		}
	}

	readiness.markInitialReady()

	<-shutdownCtx.Done()
	_ = os.Remove(readyFile)

	// Graceful ordered drain: ingress (<=8s) -> manager (<=8s) -> runtime-supervisor (<=8s).
	ingSvc.stop(ingressBudget, ingressDrainFn)
	mgrSvc.stop(managerBudget, nil)
	supSvc.stop(supervisorBudget, nil)

	select {
	case fErr := <-fatalCh:
		return fErr
	default:
		return nil
	}
}

func superviseWindowsService(
	shutdownCtx context.Context,
	svc *windowsManagedService,
	job *windowsJobObject,
	timings TimingConfig,
	isSupervisor bool,
	readyCheck func(context.Context) bool,
	readiness *windowsReadinessTracker,
	stdout, stderr io.Writer,
	writeLog func(io.Writer, string, string),
	onFatal func(error),
) {
	defer close(svc.doneCh)

	backoff := timings.InitialBackoff
	consecutiveShort := 0
	restarting := false

	for {
		if shutdownCtx.Err() != nil {
			return
		}
		cmd := exec.Command(svc.spec.Executable)
		cmd.Dir = svc.spec.Dir
		cmd.Env = svc.spec.Env
		cmd.SysProcAttr = &syscall.SysProcAttr{
			CreationFlags: windows.CREATE_SUSPENDED | windows.CREATE_NEW_PROCESS_GROUP,
		}

		outPipe, err := cmd.StdoutPipe()
		if err != nil {
			onFatal(fmt.Errorf("%s stdout pipe: %w", svc.spec.Name, err))
			return
		}
		errPipe, err := cmd.StderrPipe()
		if err != nil {
			onFatal(fmt.Errorf("%s stderr pipe: %w", svc.spec.Name, err))
			return
		}

		startTime := time.Now()
		if err := cmd.Start(); err != nil {
			writeLog(stderr, "[launcher] ", fmt.Sprintf("failed starting %s: %v", svc.spec.Name, err))
			if isSupervisor {
				consecutiveShort++
				if consecutiveShort >= timings.SupervisorMaxConsecutiveShortFailures {
					onFatal(fmt.Errorf("runtime-supervisor failed %d consecutive times", consecutiveShort))
					return
				}
			}
			waitDur, next := nextRestartBackoff(backoff, 0, timings)
			backoff = next
			select {
			case <-shutdownCtx.Done():
				return
			case <-time.After(waitDur):
				continue
			}
		}

		pid := cmd.Process.Pid
		if err := job.AssignPID(pid); err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			onFatal(fmt.Errorf("assign %s pid %d to windows job object: %w", svc.spec.Name, pid, err))
			return
		}
		if err := resumeWindowsProcessThreads(pid); err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			onFatal(fmt.Errorf("resume %s pid %d after job assignment: %w", svc.spec.Name, pid, err))
			return
		}
		var gen uint64
		if readiness != nil {
			gen = readiness.nextGeneration(svc.spec.Name)
		}
		svc.mu.Lock()
		svc.cmd = cmd
		svc.pid = pid
		svc.generation = gen
		svc.mu.Unlock()
		_ = writeAtomicPrivateFile(svc.spec.PIDFile, []byte(strconv.Itoa(pid)+"\n"), 0o600)

		procCtx, cancelProc := context.WithCancel(shutdownCtx)
		if restarting && readyCheck != nil && readiness != nil {
			go func(expectedPID int, expectedGen uint64) {
				if err := waitWindowsReadiness(procCtx, svc.spec.Name, timings.ReadinessPollInterval, readyCheck); err == nil {
					if procCtx.Err() == nil && svc.currentPID() == expectedPID && svc.currentGeneration() == expectedGen {
						readiness.setReady(svc.spec.Name, expectedGen, true)
					}
				}
			}(pid, gen)
		}

		var ioWG sync.WaitGroup
		ioWG.Add(2)
		go func() {
			defer ioWG.Done()
			scanPrefixed(outPipe, stdout, svc.spec.Prefix, writeLog)
		}()
		go func() {
			defer ioWG.Done()
			scanPrefixed(errPipe, stderr, svc.spec.Prefix, writeLog)
		}()

		waitErr := cmd.Wait()
		cancelProc()
		ioWG.Wait()
		uptime := time.Since(startTime)

		svc.mu.Lock()
		if svc.generation == gen {
			svc.cmd = nil
			svc.pid = 0
		}
		stopping := svc.stopping
		svc.mu.Unlock()

		if readiness != nil {
			readiness.retireGeneration(svc.spec.Name, gen)
		}
		if stopping || shutdownCtx.Err() != nil {
			return
		}
		restarting = true

		writeLog(stderr, "[launcher] ", fmt.Sprintf("%s exited after %s: %v", svc.spec.Name, uptime.Round(time.Millisecond), waitErr))
		if isSupervisor {
			if uptime < timings.SupervisorShortRunWindow {
				consecutiveShort++
				if consecutiveShort >= timings.SupervisorMaxConsecutiveShortFailures {
					onFatal(fmt.Errorf("runtime-supervisor crashed %d consecutive times under %s", consecutiveShort, timings.SupervisorShortRunWindow))
					return
				}
			} else {
				consecutiveShort = 0
			}
		}

		waitDur, next := nextRestartBackoff(backoff, uptime, timings)
		backoff = next
		select {
		case <-shutdownCtx.Done():
			return
		case <-time.After(waitDur):
		}
	}
}

func scanPrefixed(r io.Reader, dst io.Writer, prefix string, writeLog func(io.Writer, string, string)) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		writeLog(dst, prefix, sc.Text())
	}
}

func waitWindowsReadiness(ctx context.Context, label string, interval time.Duration, check func(context.Context) bool) error {
	if interval <= 0 {
		interval = DefaultReadinessPollInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if check(ctx) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func removeWindowsRunStateFiles(runDir string) {
	for _, name := range []string{
		"launcher.ready",
		"runtime-supervisor.pid",
		"manager.pid",
		"ingress.pid",
	} {
		_ = os.Remove(filepath.Join(runDir, name))
	}
}

var windowsChildBaseEnvKeys = [...]string{
	"SYSTEMROOT",
	"WINDIR",
	"COMSPEC",
	"PATHEXT",
	"PATH",
	"TEMP",
	"TMP",
	"USERPROFILE",
	"APPDATA",
	"LOCALAPPDATA",
	"PROGRAMDATA",
	"SYSTEMDRIVE",
	"HOMEDRIVE",
	"HOMEPATH",
	"OS",
	"NUMBER_OF_PROCESSORS",
	"PROCESSOR_ARCHITECTURE",
	"TZ",
	"SSL_CERT_FILE",
	"SSL_CERT_DIR",
}

func baseWindowsScratchEnv(src map[string]string) map[string]string {
	env := make(map[string]string, len(windowsChildBaseEnvKeys)+10)
	for _, name := range windowsChildBaseEnvKeys {
		if k, v, ok := lookupEnvCaseInsensitive(src, name); ok && v != "" {
			env[k] = v
		}
	}
	return env
}

func setEnvCaseInsensitive(env map[string]string, key, value string) {
	deleteEnvCaseInsensitive(env, key)
	env[key] = value
}

func buildWindowsSupervisorEnv(cfg windowsSupervisorConfig) []string {
	env := baseWindowsScratchEnv(cfg.EnvMap)
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "GOMEMLIMIT", "CPAMP_RUNTIME_CPA_GOMEMLIMIT"} {
		if k, v, ok := lookupEnvCaseInsensitive(cfg.EnvMap, name); ok && strings.TrimSpace(v) != "" {
			env[k] = strings.TrimSpace(v)
		}
	}
	_, identityVal, _ := lookupEnvCaseInsensitive(cfg.EnvMap, "CPAMP_RUNTIME_IDENTITY")
	setEnvCaseInsensitive(env, "CPAMP_RUNTIME_ADDR", cfg.Paths.RuntimeAddr)
	setEnvCaseInsensitive(env, "CPAMP_RUNTIME_IDENTITY", firstNonEmptyString(strings.TrimSpace(identityVal), DefaultRuntimeIdentity))
	setEnvCaseInsensitive(env, "CPAMP_RUNTIME_TOKEN", cfg.RuntimeToken)
	setEnvCaseInsensitive(env, "CPAMP_RUNTIME_JOURNAL_PATH", cfg.Paths.JournalPath)
	setEnvCaseInsensitive(env, "CPAMP_CPA_EXECUTABLE", cfg.Bins.CPA)
	setEnvCaseInsensitive(env, "CPAMP_CPA_ARTIFACT_MANIFEST", cfg.Bins.CPAManifest)
	setEnvCaseInsensitive(env, "CPAMP_RUNTIME_CPA_ADDR", cfg.Paths.RuntimeCPAAddr)
	setEnvCaseInsensitive(env, "CPAMP_RUNTIME_CPA_LISTEN_LOOPBACK", "1")
	deleteEnvCaseInsensitive(env, "CPAMP_RUNTIME_CPA_UID", "CPAMP_RUNTIME_CPA_GID")
	stripLauncherOnlyEnvVars(env)
	return formatEnvMap(env)
}

func buildWindowsManagerEnv(cfg windowsSupervisorConfig) []string {
	env := make(map[string]string, len(cfg.EnvMap)+12)
	for k, v := range cfg.EnvMap {
		if k != "" && !strings.EqualFold(k, runtimeListenFDEnv) {
			env[k] = v
		}
	}
	deleteEnvPrefixesCaseInsensitive(env, "CPAMP_LAUNCHER_", "CPAMP_BACKFILL_")
	deleteEnvCaseInsensitive(
		env,
		"CPAMP_RUNTIME_TOKEN",
		"CPAMP_INGRESS_CONTROL_TOKEN",
		"CPAMP_TRIAL_HOLD",
		"CPAMP_STORAGE_ID",
		"CPAMP_ACTIVE_SLOT",
	)
	setEnvCaseInsensitive(env, "CPAMP_DEPLOYMENT_VARIANT", "native")
	setEnvCaseInsensitive(env, "CPAMP_DATA_DIR", cfg.Paths.DataDir)
	setEnvCaseInsensitive(env, "HTTP_ADDR", cfg.Paths.ManagerAddr)
	setEnvCaseInsensitive(env, "CPAMP_RUNTIME_URL", "http://"+cfg.Paths.RuntimeAddr)
	setEnvCaseInsensitive(env, "CPAMP_RUNTIME_TOKEN_FILE", cfg.Paths.TokenFile)
	gatewayAddr := strings.TrimSpace(cfg.Paths.RuntimeCPAAddr)
	if gatewayAddr == "" {
		gatewayAddr = DefaultRuntimeCPAAddr
	}
	setEnvCaseInsensitive(env, "CPAMP_GATEWAY_URL", "http://"+NormalizeTCPProbeAddr(gatewayAddr))
	setEnvCaseInsensitive(env, "CPAMP_INGRESS_CONTROL_URL", "http://"+cfg.Paths.IngressControlAddr)
	setEnvCaseInsensitive(env, "CPAMP_INGRESS_PUBLIC_URL", "http://"+NormalizeTCPProbeAddr(cfg.Paths.IngressPublicAddr))
	setEnvCaseInsensitive(env, "CPAMP_BASE_VERSION", Version)
	setEnvCaseInsensitive(env, "CPAMP_BASE_INSTALL_ROOT", cfg.Paths.HomeDir)
	setEnvCaseInsensitive(env, "CPAMP_RUNNING_SLOT", "")
	return formatEnvMap(env)
}

func buildWindowsIngressEnv(cfg windowsSupervisorConfig) []string {
	env := baseWindowsScratchEnv(cfg.EnvMap)
	if k, v, ok := lookupEnvCaseInsensitive(cfg.EnvMap, "GOMEMLIMIT"); ok && strings.TrimSpace(v) != "" {
		env[k] = strings.TrimSpace(v)
	}
	setEnvCaseInsensitive(env, "CPAMP_INGRESS_ADDR", cfg.Paths.IngressPublicAddr)
	setEnvCaseInsensitive(env, "CPAMP_INGRESS_CONTROL_ADDR", cfg.Paths.IngressControlAddr)
	setEnvCaseInsensitive(env, "CPAMP_MANAGER_URL", "http://"+cfg.Paths.ManagerAddr)
	setEnvCaseInsensitive(env, "CPAMP_GATEWAY_URL", "http://"+cfg.Paths.RuntimeCPAAddr)
	setEnvCaseInsensitive(env, "CPAMP_INGRESS_SHUTDOWN_TIMEOUT", boundedWindowsShutdownBudget(cfg.Timings.DrainTimeout, windowsMaxIngressShutdownBudget).String())
	if tok := strings.TrimSpace(cfg.IngressControlToken); tok != "" {
		setEnvCaseInsensitive(env, "CPAMP_INGRESS_CONTROL_TOKEN", tok)
	} else {
		deleteEnvCaseInsensitive(env, "CPAMP_INGRESS_CONTROL_TOKEN")
	}
	deleteEnvCaseInsensitive(env, "CPAMP_RUNTIME_TOKEN")
	stripLauncherOnlyEnvVars(env)
	return formatEnvMap(env)
}

var _ = errors.Is
