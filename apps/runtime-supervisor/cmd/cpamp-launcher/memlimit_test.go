//go:build unix

package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestComputeAdaptiveMemoryBudget(t *testing.T) {
	if got := ComputeAdaptiveMemoryBudget(0); got != (AdaptiveMemoryBudget{}) {
		t.Fatalf("zero limit budget = %+v, want zero", got)
	}

	got956 := ComputeAdaptiveMemoryBudget(956 * memMiB)
	if got956.CPA != "382MiB" || got956.Manager != "286MiB" || got956.Supervisor != "66MiB" || got956.Ingress != "66MiB" {
		t.Fatalf("956MiB budget = %+v, want CPA=382MiB Manager=286MiB Supervisor=66MiB Ingress=66MiB", got956)
	}

	gotTiny := ComputeAdaptiveMemoryBudget(128 * memMiB)
	if gotTiny.CPA != "64MiB" || gotTiny.Manager != "64MiB" || gotTiny.Supervisor != "32MiB" || gotTiny.Ingress != "32MiB" {
		t.Fatalf("128MiB floor budget = %+v", gotTiny)
	}

	gotLarge := ComputeAdaptiveMemoryBudget(4 * memGiB)
	if gotLarge.CPA != "1638MiB" || gotLarge.Manager != "1228MiB" || gotLarge.Supervisor != "128MiB" || gotLarge.Ingress != "128MiB" {
		t.Fatalf("4GiB cap budget = %+v", gotLarge)
	}
}

func TestDetectEffectiveMemoryLimitBytesWithReader(t *testing.T) {
	makeReader := func(files map[string]string) func(string) ([]byte, error) {
		return func(path string) ([]byte, error) {
			content, ok := files[path]
			if !ok {
				return nil, os.ErrNotExist
			}
			return []byte(content), nil
		}
	}

	t.Run("cgroup_v2_finite_under_host_ram", func(t *testing.T) {
		got := detectEffectiveMemoryLimitBytesWithReader(makeReader(map[string]string{
			"/sys/fs/cgroup/memory.max": "1002438656\n", // 956 MiB
			"/proc/meminfo":             "MemTotal:        8388608 kB\n",
		}))
		if got != 956*memMiB {
			t.Fatalf("got = %d, want %d", got, 956*memMiB)
		}
	})

	t.Run("cgroup_v2_sub_path_takes_tighter_limit", func(t *testing.T) {
		got := detectEffectiveMemoryLimitBytesWithReader(makeReader(map[string]string{
			"/sys/fs/cgroup/memory.max":              "max\n",
			"/proc/self/cgroup":                      "0::/docker/abc123\n",
			"/sys/fs/cgroup/docker/abc123/memory.max": "536870912\n",
			"/proc/meminfo":                          "MemTotal:        8388608 kB\n",
		}))
		if got != 512*memMiB {
			t.Fatalf("got = %d, want %d", got, 512*memMiB)
		}
	})

	t.Run("cgroup_v1_fallback_and_ignores_sentinel", func(t *testing.T) {
		got := detectEffectiveMemoryLimitBytesWithReader(makeReader(map[string]string{
			"/sys/fs/cgroup/memory.max":                  "max\n",
			"/sys/fs/cgroup/memory/memory.limit_in_bytes": "1073741824\n",
			"/proc/meminfo":                              "MemTotal:        8388608 kB\n",
		}))
		if got != 1*memGiB {
			t.Fatalf("got = %d, want %d", got, 1*memGiB)
		}

		gotSentinel := detectEffectiveMemoryLimitBytesWithReader(makeReader(map[string]string{
			"/sys/fs/cgroup/memory/memory.limit_in_bytes": "9223372036854771712\n",
			"/proc/meminfo": "MemTotal:        8388608 kB\n",
		}))
		if gotSentinel != 0 {
			t.Fatalf("sentinel + 8GiB host got = %d, want 0", gotSentinel)
		}
	})

	t.Run("small_host_2gib_vs_large_unconstrained_host", func(t *testing.T) {
		small := detectEffectiveMemoryLimitBytesWithReader(makeReader(map[string]string{
			"/sys/fs/cgroup/memory.max": "max\n",
			"/proc/meminfo":             "MemTotal:        2097152 kB\n", // 2 GiB
		}))
		if small != 2*memGiB {
			t.Fatalf("2GiB host got = %d, want %d", small, 2*memGiB)
		}

		large := detectEffectiveMemoryLimitBytesWithReader(makeReader(map[string]string{
			"/sys/fs/cgroup/memory.max": "max\n",
			"/proc/meminfo":             "MemTotal:        4194304 kB\n", // 4 GiB
		}))
		if large != 0 {
			t.Fatalf("4GiB unconstrained host got = %d, want 0", large)
		}
	})
}

func TestApplyAdaptiveMemoryBudgetAndOperatorOverride(t *testing.T) {
	t.Run("applies_adaptive_split_when_gomemlimit_unset", func(t *testing.T) {
		prep := &PreparedRuntime{
			RuntimeAddr:             "127.0.0.1:9081",
			RuntimeIdentity:         "embedded-default",
			RuntimeToken:            "tok",
			JournalPath:             "/tmp/journal",
			CPAExecutablePath:       "/tmp/cpa",
			CPAArtifactManifestPath: "/tmp/manifest.json",
			RuntimeCPAAddr:          "127.0.0.1:8317",
			GatewayDir:              "/tmp/gw",
		}
		containerEnv := map[string]string{"PATH": "/bin"}
		mgrEnv, ingEnv := applyAdaptiveMemoryBudget(prep, containerEnv, 956*memMiB)

		if prep.SupervisorGOMEMLIMIT != "66MiB" || prep.CPAGOMEMLIMIT != "382MiB" {
			t.Fatalf("prepared limits = (%q, %q)", prep.SupervisorGOMEMLIMIT, prep.CPAGOMEMLIMIT)
		}
		if mgrEnv["GOMEMLIMIT"] != "286MiB" || ingEnv["GOMEMLIMIT"] != "66MiB" {
			t.Fatalf("mgr=%q ing=%q", mgrEnv["GOMEMLIMIT"], ingEnv["GOMEMLIMIT"])
		}
		if _, exists := containerEnv["GOMEMLIMIT"]; exists {
			t.Fatal("applyAdaptiveMemoryBudget mutated caller containerEnv")
		}

		supEnv := BuildSupervisorChildEnv(prep, containerEnv)
		if !containsEnvEntry(supEnv, "GOMEMLIMIT=66MiB") || !containsEnvEntry(supEnv, "CPAMP_RUNTIME_CPA_GOMEMLIMIT=382MiB") {
			t.Fatalf("supervisor env missing adaptive limits: %v", supEnv)
		}
		ingOut := BuildIngressChildEnv(DefaultDrainTimeout, ingEnv)
		if !containsEnvEntry(ingOut, "GOMEMLIMIT=66MiB") {
			t.Fatalf("ingress env missing adaptive GOMEMLIMIT: %v", ingOut)
		}
		mgrOut := BuildManagerChildEnv(prep, mgrEnv)
		if !containsEnvEntry(mgrOut, "GOMEMLIMIT=286MiB") {
			t.Fatalf("manager env missing adaptive GOMEMLIMIT: %v", mgrOut)
		}
	})

	t.Run("respects_explicit_operator_gomemlimit", func(t *testing.T) {
		prep := &PreparedRuntime{
			RuntimeAddr:             "127.0.0.1:9081",
			RuntimeIdentity:         "embedded-default",
			RuntimeToken:            "tok",
			JournalPath:             "/tmp/journal",
			CPAExecutablePath:       "/tmp/cpa",
			CPAArtifactManifestPath: "/tmp/manifest.json",
			RuntimeCPAAddr:          "127.0.0.1:8317",
			GatewayDir:              "/tmp/gw",
		}
		containerEnv := map[string]string{"PATH": "/bin", "GOMEMLIMIT": "1GiB"}
		mgrEnv, ingEnv := applyAdaptiveMemoryBudget(prep, containerEnv, 956*memMiB)

		if prep.SupervisorGOMEMLIMIT != "" || prep.CPAGOMEMLIMIT != "" {
			t.Fatalf("explicit GOMEMLIMIT should suppress adaptive split, got (%q, %q)", prep.SupervisorGOMEMLIMIT, prep.CPAGOMEMLIMIT)
		}
		supEnv := BuildSupervisorChildEnv(prep, containerEnv)
		if !containsEnvEntry(supEnv, "GOMEMLIMIT=1GiB") || containsEnvPrefix(supEnv, "CPAMP_RUNTIME_CPA_GOMEMLIMIT=") {
			t.Fatalf("supervisor env with explicit GOMEMLIMIT = %v", supEnv)
		}
		ingOut := BuildIngressChildEnv(DefaultDrainTimeout, ingEnv)
		if !containsEnvEntry(ingOut, "GOMEMLIMIT=1GiB") {
			t.Fatalf("ingress env with explicit GOMEMLIMIT = %v", ingOut)
		}
		mgrOut := BuildManagerChildEnv(prep, mgrEnv)
		if !containsEnvEntry(mgrOut, "GOMEMLIMIT=1GiB") {
			t.Fatalf("manager env with explicit GOMEMLIMIT = %v", mgrOut)
		}
	})
}

func TestSupervisorPreparationPreservesAdaptiveMemoryLimitsAcrossRestart(t *testing.T) {
	prep := &PreparedRuntime{
		DataDir:                 "/data",
		RuntimeRoot:             "/data/runtime",
		TokenFile:               "/data/runtime/token",
		RuntimeToken:            "tok",
		RuntimeAddr:             "127.0.0.1:9081",
		RuntimeIdentity:         "embedded-default",
		RuntimeCPAAddr:          "127.0.0.1:8317",
		CPAExecutablePath:       "/cpa",
		CPAArtifactManifestPath: "/manifest.json",
		GatewayDir:              "/data/runtime/gw",
		SupervisorGOMEMLIMIT:    "66MiB",
		CPAGOMEMLIMIT:           "382MiB",
	}
	origPrepare := prepareRuntimeContext
	prepareRuntimeContext = func(context.Context, PrepareConfig, System) (*PreparedRuntime, error) {
		return &PreparedRuntime{
			RuntimeAddr:             "127.0.0.1:9081",
			RuntimeIdentity:         "embedded-default",
			RuntimeToken:            "tok",
			JournalPath:             "/journal",
			CPAExecutablePath:       "/cpa",
			CPAArtifactManifestPath: "/manifest.json",
			RuntimeCPAAddr:          "127.0.0.1:8317",
			GatewayDir:              "/data/runtime/gw",
		}, nil
	}
	defer func() { prepareRuntimeContext = origPrepare }()

	hook := supervisorPreparationWithReaper(prep, map[string]string{"PATH": "/bin"}, nil, nil)
	spec, err := hook(context.Background(), ChildSpec{Name: "supervisor"})
	if err != nil {
		t.Fatalf("hook err = %v", err)
	}
	if !containsEnvEntry(spec.Env, "GOMEMLIMIT=66MiB") || !containsEnvEntry(spec.Env, "CPAMP_RUNTIME_CPA_GOMEMLIMIT=382MiB") {
		t.Fatalf("restarted supervisor env missing preserved limits: %v", spec.Env)
	}
	_ = errors.New
}

func containsEnvEntry(env []string, want string) bool {
	for _, entry := range env {
		if entry == want {
			return true
		}
	}
	return false
}

func containsEnvPrefix(env []string, prefix string) bool {
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			return true
		}
	}
	return false
}
