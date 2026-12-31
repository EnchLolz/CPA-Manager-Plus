package adoptlegacy

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestEmptyDatabaseIsNativeAndAdoptingItAgainChangesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "usage.sqlite")
	run := func(args ...string) (string, error) {
		var out, errOut bytes.Buffer
		err := Run(context.Background(), append(args, "--db-path", path), &out, &errOut)
		return out.String(), err
	}
	if _, err := run("--create-empty"); err != nil {
		t.Fatal(err)
	}
	out, err := run()
	if err != nil || !strings.Contains(out, "Already a 2.x database") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	if _, err := run("--create-empty"); err == nil {
		t.Fatal("overwrote an existing database")
	}
}

func TestRefusesWhatIsNotAManagerDatabase(t *testing.T) {
	var out bytes.Buffer
	err := Run(context.Background(), []string{"--db-path", filepath.Join(t.TempDir(), "missing.sqlite")}, &out, &out)
	if err == nil {
		t.Fatal("accepted a missing database")
	}
}
