//go:build unix

package main

import (
	"runtime"
	"strings"
	"testing"
)

func TestCheckLauncherExecutionPrivilegeDarwinNativeVsDocker(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin-specific privilege behavior")
	}
	if err := checkLauncherExecutionPrivilege(LauncherModeNative, launcherRuntimeHooks{}); err != nil {
		t.Fatalf("darwin native mode should permit non-root execution, got: %v", err)
	}
	err := checkLauncherExecutionPrivilege(LauncherModeDocker, launcherRuntimeHooks{})
	if err == nil || !strings.Contains(err.Error(), "only supported on linux") {
		t.Fatalf("darwin docker mode should fail closed, got: %v", err)
	}
}

func TestSupervisorEnvOmitsUIDGIDWhenUnset(t *testing.T) {
	p := &PreparedRuntime{
		RuntimeAddr:       DefaultNativeRuntimeAddr,
		RuntimeIdentity:   DefaultRuntimeIdentity,
		RuntimeToken:      strings.Repeat("a", 32),
		JournalPath:       "/tmp/operations.sqlite",
		CPAExecutablePath: "/tmp/cli-proxy-api",
		RuntimeCPAAddr:    DefaultNativeCPAAddr,
		CPAUID:            0,
		CPAGID:            0,
	}
	envMap := environSliceToMap(p.SupervisorEnv())
	if _, ok := envMap["CPAMP_RUNTIME_CPA_UID"]; ok {
		t.Fatalf("expected CPAMP_RUNTIME_CPA_UID to be omitted when CPAUID=0")
	}
	if _, ok := envMap["CPAMP_RUNTIME_CPA_GID"]; ok {
		t.Fatalf("expected CPAMP_RUNTIME_CPA_GID to be omitted when CPAGID=0")
	}

	p.CPAUID = CPAUID
	p.CPAGID = CPAGID
	envMapWithID := environSliceToMap(p.SupervisorEnv())
	if envMapWithID["CPAMP_RUNTIME_CPA_UID"] != "10001" || envMapWithID["CPAMP_RUNTIME_CPA_GID"] != "10001" {
		t.Fatalf("expected CPAMP_RUNTIME_CPA_UID/GID=10001 when set, got uid=%q gid=%q",
			envMapWithID["CPAMP_RUNTIME_CPA_UID"], envMapWithID["CPAMP_RUNTIME_CPA_GID"])
	}
}

func TestBuildManagerChildEnvSlotControlDisabled(t *testing.T) {
	baseEnv := map[string]string{
		"CPAMP_LAUNCHER_CONTROL_URL": "http://127.0.0.1:9083",
		"CPAMP_LAUNCHER_TOKEN_FILE":  "/tmp/launcher-token",
	}
	p := &PreparedRuntime{
		TokenFile:           "/tmp/runtime-token",
		LauncherTokenFile:   "/tmp/launcher-token",
		LauncherControlAddr: "127.0.0.1:9083",
		RuntimeAddr:         DefaultNativeRuntimeAddr,
		RunningSlot:         "v2.0.0",
		SlotControlDisabled: true,
	}
	disabledEnv := environSliceToMap(BuildManagerChildEnvWithPublicAddr(
		p,
		DefaultNativeManagerAddr,
		DefaultNativeRuntimeAddr,
		DefaultNativeIngressControlAddr,
		DefaultNativeIngressPublicAddr,
		baseEnv,
	))
	if _, ok := disabledEnv["CPAMP_LAUNCHER_CONTROL_URL"]; ok {
		t.Fatalf("expected CPAMP_LAUNCHER_CONTROL_URL to be omitted when SlotControlDisabled=true")
	}
	if _, ok := disabledEnv["CPAMP_LAUNCHER_TOKEN_FILE"]; ok {
		t.Fatalf("expected CPAMP_LAUNCHER_TOKEN_FILE to be omitted when SlotControlDisabled=true")
	}
	if disabledEnv["CPAMP_RUNNING_SLOT"] != "" {
		t.Fatalf("expected CPAMP_RUNNING_SLOT to be empty when SlotControlDisabled=true, got %q", disabledEnv["CPAMP_RUNNING_SLOT"])
	}

	p.SlotControlDisabled = false
	enabledEnv := environSliceToMap(BuildManagerChildEnvWithPublicAddr(
		p,
		DefaultNativeManagerAddr,
		DefaultNativeRuntimeAddr,
		DefaultNativeIngressControlAddr,
		DefaultNativeIngressPublicAddr,
		baseEnv,
	))
	if enabledEnv["CPAMP_LAUNCHER_CONTROL_URL"] != "http://127.0.0.1:9083" {
		t.Fatalf("expected CPAMP_LAUNCHER_CONTROL_URL when SlotControlDisabled=false, got %q", enabledEnv["CPAMP_LAUNCHER_CONTROL_URL"])
	}
	if enabledEnv["CPAMP_LAUNCHER_TOKEN_FILE"] != "/tmp/launcher-token" {
		t.Fatalf("expected CPAMP_LAUNCHER_TOKEN_FILE when SlotControlDisabled=false, got %q", enabledEnv["CPAMP_LAUNCHER_TOKEN_FILE"])
	}
	if enabledEnv["CPAMP_RUNNING_SLOT"] != "v2.0.0" {
		t.Fatalf("expected CPAMP_RUNNING_SLOT=v2.0.0 when SlotControlDisabled=false, got %q", enabledEnv["CPAMP_RUNNING_SLOT"])
	}
}
