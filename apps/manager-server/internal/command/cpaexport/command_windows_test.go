//go:build windows

package cpaexport

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/bootstrap"
)

func TestRunWindowsOutputEnforcesOwnerOnlyProtectedDACL(t *testing.T) {
	f := newTestFixture(t, true)
	seedFreshManagedDB(t, f, bootstrap.NewManaged, "committed", testManagedURL, testManagedKeyA, "", "")

	outDir := filepath.Join(t.TempDir(), "private-nested")
	outPath := filepath.Join(outDir, "cpa-management-key.txt")

	var stdout, stderr bytes.Buffer
	if err := Run(context.Background(), []string{"--db-path", f.dbPath, "--output", outPath}, &stdout, &stderr); err != nil {
		t.Fatalf("Windows --output export failed: %v", err)
	}
	if !strings.Contains(stdout.String(), "owner-only DACL") {
		t.Fatalf("expected owner-only DACL confirmation on Windows, got %q", stdout.String())
	}
	if strings.Contains(stdout.String(), testManagedKeyA) || strings.Contains(stderr.String(), testManagedKeyA) {
		t.Fatalf("plaintext key leaked to stdout/stderr")
	}

	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read exported file: %v", err)
	}
	if string(got) != testManagedKeyA+"\n" {
		t.Fatalf("exported content = %q, want %q", string(got), testManagedKeyA+"\n")
	}

	sidStr, err := currentUserSIDString()
	if err != nil {
		t.Fatalf("current user SID: %v", err)
	}
	sd, err := windows.GetNamedSecurityInfo(outPath, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("GetNamedSecurityInfo: %v", err)
	}
	if err := verifyProtectedOwnerOnlyDACL(sd, sidStr); err != nil {
		t.Fatalf("exported file DACL verification failed: %v", err)
	}
}
