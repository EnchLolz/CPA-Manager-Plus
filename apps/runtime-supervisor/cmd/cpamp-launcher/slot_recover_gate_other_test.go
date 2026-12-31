//go:build unix && !linux

package main

import (
	"strings"
	"testing"
)

func TestColdRecoveryGateNativeProcessNames(t *testing.T) {
	names := recoveryProcessNames(BaseInstallationInfo{CPAExecutable: "/custom/custom cpa"}, nil)
	const clean = "     0 (kernel)\n   123 /opt/app/cpamp-launcher\n   456 /bin/ps\n"
	if err := checkRecoveryProcessNames(clean, 123, names); err != nil {
		t.Fatalf("no residual processes: %v", err)
	}
	if err := checkRecoveryProcessNames(clean+"   789 /custom/custom cpa\n", 123, names); err == nil || !strings.Contains(err.Error(), "PID 789") {
		t.Fatalf("configured CPA process accepted: %v", err)
	}
	if err := checkRecoveryProcessNames(clean, 999, names); err == nil {
		t.Fatal("process view without self accepted")
	}
}
