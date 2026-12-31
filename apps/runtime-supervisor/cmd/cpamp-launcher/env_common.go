package main

import (
	"os"
	"sort"
	"strings"
	"time"
)

const (
	DefaultRuntimeIdentity     = "embedded-default"
	DefaultRuntimeAddr         = "127.0.0.1:9081"
	DefaultManagerAddr         = "127.0.0.1:18319"
	DefaultIngressPublicAddr   = "0.0.0.0:18317"
	DefaultIngressAdminAddr    = "127.0.0.1:9082"
	DefaultRuntimeCPAAddr      = "127.0.0.1:8317"
	DefaultLauncherControlAddr = "127.0.0.1:9083"

	InitialRestartBackoff                 = 1 * time.Second
	MaxRestartBackoff                     = 30 * time.Second
	HealthyUptimeResetThreshold           = 60 * time.Second
	SupervisorShortRunWindow              = 10 * time.Second
	SupervisorMaxConsecutiveShortFailures = 5

	DefaultDrainTimeout              = 90 * time.Second
	IngressDrainGraceExtra           = 5 * time.Second
	ManagerShutdownTimeout           = 15 * time.Second
	SupervisorShutdownTimeout        = 15 * time.Second
	ProcessGroupKillGrace            = 5 * time.Second
	SIGKILLReapWait                  = 500 * time.Millisecond
	ChildIODrainTimeout              = 1 * time.Second
	DefaultReadinessPollInterval     = 100 * time.Millisecond
	ReadinessLogInterval             = 15 * time.Second
	UpgradeWorkerReadyTimeout        = 30 * time.Second
	UpgradeWorkerMaxInitialFailures  = 3
	BackfillReaderReadyTimeout       = 30 * time.Second
	CPAQuiescenceTimeout             = 5 * time.Second
	CPAQuiescencePollInterval        = 10 * time.Millisecond
	DefaultTrialWatchdogTimeout      = 60 * time.Second
	DefaultTrialStabilizationWindow  = 5 * time.Second
	DefaultTrialEmbeddedReadyTimeout = 30 * time.Second
	DefaultTrialEmbeddedReadyPoll    = 250 * time.Millisecond

	DefaultTrialProbeTimeout                = 1500 * time.Millisecond
	DefaultTrialPreCommitRecheckBudget      = 5 * time.Second
	DefaultTrialProbeMaxConsecutiveTimeouts = 2
)

// TimingConfig holds tunable supervision durations. Zero values fall back to
// the production package constants.
type TimingConfig struct {
	InitialBackoff                        time.Duration
	MaxBackoff                            time.Duration
	HealthyUptimeReset                    time.Duration
	SupervisorShortRunWindow              time.Duration
	SupervisorMaxConsecutiveShortFailures int
	DrainTimeout                          time.Duration
	IngressDrainGraceExtra                time.Duration
	ManagerShutdownTimeout                time.Duration
	SupervisorShutdownTimeout             time.Duration
	ProcessGroupKillGrace                 time.Duration
	SIGKILLReapWait                       time.Duration
	ChildIODrainTimeout                   time.Duration
	ReadinessPollInterval                 time.Duration
	UpgradeWorkerReadyTimeout             time.Duration
	UpgradeWorkerMaxInitialFailures       int
	BackfillReaderReadyTimeout            time.Duration
	TrialWatchdogTimeout                  time.Duration
	TrialStabilizationWindow              time.Duration
	TrialEmbeddedReadyTimeout             time.Duration
	TrialEmbeddedReadyPollInterval        time.Duration
	TrialProbeTimeout                     time.Duration
	TrialProbeMaxConsecutiveTimeouts      int
}

func (t TimingConfig) withDefaults(getenv func(string) string) TimingConfig {
	if t.InitialBackoff <= 0 {
		t.InitialBackoff = InitialRestartBackoff
	}
	if t.MaxBackoff <= 0 {
		t.MaxBackoff = MaxRestartBackoff
	}
	if t.HealthyUptimeReset <= 0 {
		t.HealthyUptimeReset = HealthyUptimeResetThreshold
	}
	if t.SupervisorShortRunWindow <= 0 {
		t.SupervisorShortRunWindow = SupervisorShortRunWindow
	}
	if t.SupervisorMaxConsecutiveShortFailures <= 0 {
		t.SupervisorMaxConsecutiveShortFailures = SupervisorMaxConsecutiveShortFailures
	}
	if t.DrainTimeout <= 0 {
		t.DrainTimeout = parseDrainTimeoutEnv(getenv)
	}
	if t.IngressDrainGraceExtra <= 0 {
		t.IngressDrainGraceExtra = IngressDrainGraceExtra
	}
	if t.ManagerShutdownTimeout <= 0 {
		t.ManagerShutdownTimeout = ManagerShutdownTimeout
	}
	if t.SupervisorShutdownTimeout <= 0 {
		t.SupervisorShutdownTimeout = SupervisorShutdownTimeout
	}
	if t.ProcessGroupKillGrace <= 0 {
		t.ProcessGroupKillGrace = ProcessGroupKillGrace
	}
	if t.SIGKILLReapWait <= 0 {
		t.SIGKILLReapWait = SIGKILLReapWait
	}
	if t.ChildIODrainTimeout <= 0 {
		t.ChildIODrainTimeout = ChildIODrainTimeout
	}
	if t.ReadinessPollInterval <= 0 {
		t.ReadinessPollInterval = DefaultReadinessPollInterval
	}
	if t.UpgradeWorkerReadyTimeout <= 0 {
		t.UpgradeWorkerReadyTimeout = UpgradeWorkerReadyTimeout
	}
	if t.UpgradeWorkerMaxInitialFailures <= 0 {
		t.UpgradeWorkerMaxInitialFailures = UpgradeWorkerMaxInitialFailures
	}
	if t.BackfillReaderReadyTimeout <= 0 {
		t.BackfillReaderReadyTimeout = BackfillReaderReadyTimeout
	}
	if t.TrialWatchdogTimeout <= 0 {
		t.TrialWatchdogTimeout = DefaultTrialWatchdogTimeout
	}
	if t.TrialProbeTimeout <= 0 {
		t.TrialProbeTimeout = DefaultTrialProbeTimeout
	}
	if t.TrialProbeMaxConsecutiveTimeouts <= 0 {
		t.TrialProbeMaxConsecutiveTimeouts = DefaultTrialProbeMaxConsecutiveTimeouts
	}
	if t.TrialStabilizationWindow <= 0 {
		t.TrialStabilizationWindow = parseTrialStabilizationWindowEnv(getenv)
	}
	if t.TrialWatchdogTimeout > 0 && t.TrialWatchdogTimeout < 15*time.Second {
		maxSoak := min(DefaultTrialStabilizationWindow, t.TrialWatchdogTimeout/3)
		if maxSoak > 0 && t.TrialStabilizationWindow > maxSoak {
			t.TrialStabilizationWindow = maxSoak
		}
	}
	return t
}

func parseTrialStabilizationWindowEnv(getenv func(string) string) time.Duration {
	if getenv == nil {
		return DefaultTrialStabilizationWindow
	}
	raw := strings.TrimSpace(getenv("CPAMP_TRIAL_STABILIZATION_WINDOW"))
	if raw == "" {
		return DefaultTrialStabilizationWindow
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return DefaultTrialStabilizationWindow
	}
	return d
}

func parseDrainTimeoutEnv(getenv func(string) string) time.Duration {
	if getenv == nil {
		return DefaultDrainTimeout
	}
	raw := strings.TrimSpace(getenv("CPAMP_DRAIN_TIMEOUT"))
	if raw == "" {
		return DefaultDrainTimeout
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return DefaultDrainTimeout
	}
	return d
}

// nextRestartBackoff computes the wait duration before the next restart and the
// subsequent exponential backoff state. If the exited process ran for at least
// timings.HealthyUptimeReset, the backoff resets to timings.InitialBackoff first.
func nextRestartBackoff(currentBackoff, uptime time.Duration, timings TimingConfig) (waitDur, nextBackoff time.Duration) {
	if uptime >= timings.HealthyUptimeReset || currentBackoff <= 0 {
		currentBackoff = timings.InitialBackoff
	}
	waitDur = currentBackoff
	nextBackoff = currentBackoff * 2
	if nextBackoff > timings.MaxBackoff {
		nextBackoff = timings.MaxBackoff
	}
	return waitDur, nextBackoff
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envOrDefaultFromMap(env map[string]string, key, def string) string {
	if v := strings.TrimSpace(env[key]); v != "" {
		return v
	}
	return def
}

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func environSliceToMap(environ []string) map[string]string {
	out := make(map[string]string, len(environ))
	for _, entry := range environ {
		k, v, ok := strings.Cut(entry, "=")
		if ok && k != "" {
			out[k] = v
		}
	}
	return out
}

func parseEnvironMap(environ []string) map[string]string {
	out := make(map[string]string, len(environ))
	for _, entry := range environ {
		k, v, ok := strings.Cut(entry, "=")
		if ok {
			out[k] = v
		}
	}
	return out
}

func baseScratchEnv(containerEnv map[string]string) map[string]string {
	pathVal := containerEnv["PATH"]
	if pathVal == "" {
		pathVal = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	}
	env := map[string]string{
		"PATH": pathVal,
		"HOME": "/",
	}
	if tz := containerEnv["TZ"]; tz != "" {
		env["TZ"] = tz
	}
	return env
}

func formatEnvMap(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+env[k])
	}
	return out
}

var supervisorForwardedProxyEnvKeys = [...]string{
	"HTTP_PROXY",
	"HTTPS_PROXY",
	"NO_PROXY",
	"http_proxy",
	"https_proxy",
	"no_proxy",
}

const runtimeListenFDEnv = "CPAMP_RUNTIME_LISTEN_FD"

var launcherOnlyExactEnvKeys = [...]string{
	runtimeListenFDEnv,
	"CPAMP_TRIAL_HOLD",
	"CPAMP_ACTIVE_SLOT",
	"CPAMP_BASE_INSTALL_ROOT",
	"CPAMP_BASE_VERSION",
	"CPAMP_RUNNING_SLOT",
	"CPAMP_STORAGE_ID",
	"CPAMP_INGRESS_PUBLIC_URL",
}

func deleteEnvCaseInsensitive(env map[string]string, names ...string) {
	for k := range env {
		for _, name := range names {
			if strings.EqualFold(k, name) {
				delete(env, k)
				break
			}
		}
	}
}

func deleteEnvPrefixesCaseInsensitive(env map[string]string, prefixes ...string) {
	for k := range env {
		upper := strings.ToUpper(k)
		for _, prefix := range prefixes {
			if strings.HasPrefix(upper, prefix) {
				delete(env, k)
				break
			}
		}
	}
}

func lookupEnvCaseInsensitive(env map[string]string, name string) (string, string, bool) {
	if v, ok := env[name]; ok {
		return name, v, true
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		if strings.EqualFold(k, name) {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return "", "", false
	}
	sort.Strings(keys)
	return keys[0], env[keys[0]], true
}

func stripLauncherOnlyEnvVars(env map[string]string) {
	deleteEnvPrefixesCaseInsensitive(env, "CPAMP_LAUNCHER_", "CPAMP_BACKFILL_")
	deleteEnvCaseInsensitive(env, launcherOnlyExactEnvKeys[:]...)
}

func stripBackfillEnvMap(env map[string]string) {
	deleteEnvPrefixesCaseInsensitive(env, "CPAMP_BACKFILL_")
}
