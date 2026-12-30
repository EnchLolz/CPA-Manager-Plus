package upgrade

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
)

func seedUsageOnlyDB(t *testing.T, dir string, tokens []int64) {
	t.Helper()
	dbPath := filepath.Join(dir, "usage.sqlite")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(`create table usage_events (id integer primary key autoincrement, total_tokens integer not null)`); err != nil {
		t.Fatalf("create usage_events: %v", err)
	}
	for _, tok := range tokens {
		if _, err := db.Exec(`insert into usage_events (total_tokens) values (?)`, tok); err != nil {
			t.Fatalf("insert usage_events: %v", err)
		}
	}
}

func TestRunRollbackCheckDetectsNewV2UsageReadOnly(t *testing.T) {
	legacyDir := t.TempDir()
	targetDir := t.TempDir()

	seedUsageOnlyDB(t, legacyDir, []int64{100, 120, 140}) // 3 events, 360 tokens
	seedUsageOnlyDB(t, targetDir, []int64{100, 120, 140, 17}) // 4 events, 377 tokens

	var stdout, stderr bytes.Buffer
	if err := Run(context.Background(), []string{
		"rollback-check",
		"--legacy", legacyDir,
		"--target", targetDir,
		"--json",
	}, &stdout, &stderr); err != nil {
		t.Fatalf("rollback-check failed: %v (stderr=%s)", err, stderr.String())
	}

	var out rollbackUsageCheckOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("decode output: %v (raw=%q)", err, stdout.String())
	}
	if out.V1Events != 3 || out.V1Tokens != 360 {
		t.Fatalf("v1 totals = (%d, %d), want (3, 360)", out.V1Events, out.V1Tokens)
	}
	if out.V2Events != 4 || out.V2Tokens != 377 {
		t.Fatalf("v2 totals = (%d, %d), want (4, 377)", out.V2Events, out.V2Tokens)
	}
	if !out.HasNewV2Usage || out.NewV2Events != 1 || out.NewV2Tokens != 17 {
		t.Fatalf("delta = (%v, %d, %d), want (true, 1, 17)", out.HasNewV2Usage, out.NewV2Events, out.NewV2Tokens)
	}
}

func TestRunRollbackCheckDetectsDeferredOrPurgedNewV2UsageViaSequence(t *testing.T) {
	legacyDir := t.TempDir()
	targetDir := t.TempDir()

	// v1 had 3 historical events (seq 3, 360 tokens).
	seedUsageOnlyDB(t, legacyDir, []int64{100, 120, 140})
	// v2 imported in deferred mode (or purged cold rows), then ingested 1 new event (seq 4, 17 tokens)
	// so live v2 count/tokens are LOWER than v1, yet sqlite_sequence advanced from 3 to 4.
	seedUsageOnlyDB(t, targetDir, []int64{100, 120, 140, 17})
	db, err := sql.Open("sqlite", filepath.Join(targetDir, "usage.sqlite"))
	if err != nil {
		t.Fatalf("open v2 db: %v", err)
	}
	if _, err := db.Exec(`DELETE FROM usage_events WHERE id <= 3`); err != nil {
		t.Fatalf("prune old v2 rows: %v", err)
	}
	_ = db.Close()

	var stdout, stderr bytes.Buffer
	if err := Run(context.Background(), []string{
		"rollback-check",
		"--legacy", legacyDir,
		"--target", targetDir,
		"--json",
	}, &stdout, &stderr); err != nil {
		t.Fatalf("rollback-check failed: %v (stderr=%s)", err, stderr.String())
	}

	var out rollbackUsageCheckOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("decode output: %v", err)
	}
	if !out.HasNewV2Usage {
		t.Fatalf("expected HasNewV2Usage=true via sqlite_sequence even when raw rows were pruned; got %+v", out)
	}
}
