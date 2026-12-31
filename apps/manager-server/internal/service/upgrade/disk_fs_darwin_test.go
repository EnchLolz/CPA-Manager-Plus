//go:build darwin

package upgrade

import (
	"strings"
	"syscall"
	"testing"
)

func TestStatfsTypeNameDarwin(t *testing.T) {
	if got := statfsTypeName(nil); got != "" {
		t.Fatalf("statfsTypeName(nil) = %q, want empty", got)
	}

	var synthetic syscall.Statfs_t
	for i, ch := range []byte("APFS") {
		synthetic.Fstypename[i] = int8(ch)
	}
	if got := statfsTypeName(&synthetic); got != "apfs" {
		t.Fatalf("statfsTypeName(synthetic) = %q, want %q", got, "apfs")
	}

	var stat syscall.Statfs_t
	if err := syscall.Statfs(t.TempDir(), &stat); err != nil {
		t.Fatalf("syscall.Statfs(TempDir): %v", err)
	}
	got := statfsTypeName(&stat)
	if got == "" {
		t.Fatalf("statfsTypeName(TempDir) returned empty string")
	}
	if got != strings.ToLower(got) {
		t.Fatalf("statfsTypeName(TempDir) = %q, want lowercase", got)
	}
}
