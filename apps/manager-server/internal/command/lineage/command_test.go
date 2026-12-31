package lineage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	domain "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	managersqlite "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
)

func seedUpgradeFixtureDB(t *testing.T, dir string) string {
	t.Helper()
	dbPath := filepath.Join(dir, "usage.sqlite")
	db, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("managersqlite.Open: %v", err)
	}

	if _, err := db.Exec(`
		insert into gateway_credential_identities (id, revision, lifecycle, created_at_ms, updated_at_ms) values
			('cred-alice', 1, 'active', 100, 100),
			('cred-bob', 1, 'active', 100, 100),
			('cred-tom', 1, 'active', 100, 100),
			('cred-wb', 1, 'active', 100, 100),
			('cred-wb-same', 1, 'active', 100, 100),
			('cred-virt', 1, 'active', 100, 100),
			('cred-repl', 1, 'active', 100, 100);

		insert into gateway_credential_source_bindings (
			credential_id, runtime_identity, source_auth_id, auth_index, provider, physical_name,
			account_snapshot, account_id_snapshot, observed_runtime_generation, first_seen_at_ms, last_seen_at_ms
		) values
			('cred-alice', 'v2-rt', 'ag-alice@example.com.json', 'new-alice-idx', 'antigravity', 'ag-alice@example.com.json', 'alice@example.com', '', 'gen-v2', 5000000, 6000000),
			('cred-bob', 'v2-rt', 'ag-bob@example.com.json', 'new-bob-idx', 'antigravity', 'ag-bob@example.com.json', 'bob@example.com', '', 'gen-v2', 5000000, 5000000),
			('cred-tom', 'v2-rt', 'codex-tom.json', 'new-tom-idx', 'codex', 'codex-tom.json', 'tom@example.com', 'ws-tom-1', 'gen-v2', 5000000, 6000000),
			('cred-wb', 'v2-rt', 'wb-smile.json', 'new-wb-idx', 'workbuddy', 'wb-smile.json', 'DisplayA', '', 'gen-v2', 5000000, 6000000),
			('cred-wb-same', 'v2-rt', 'wb-same.json', 'new-wb-same', 'workbuddy', 'wb-same.json', 'DisplaySame', '', 'gen-v2', 5000000, 6000000),
			('cred-virt', 'v2-rt', 'virtual-pool.json', 'new-virt-idx', 'antigravity', 'virtual-pool.json', 'v@example.com', '', 'gen-v2', 5000000, 6000000),
			('cred-repl', 'v2-rt', 'shared-account.json', 'new-repl-idx', 'antigravity', 'shared-account.json', 'newowner@example.com', '', 'gen-v2', 5000000, 6000000);

		insert into usage_events (
			event_hash, timestamp_ms, timestamp, api_key_hash, provider, model, auth_index,
			auth_provider_snapshot, auth_file_snapshot, account_snapshot, auth_account_id_snapshot, raw_json, created_at_ms
		) values
			-- 1. Antigravity alice (non-overlapping old & new windows)
			('ev-alice-1', 1000000, '2026-12-20T00:00:00Z', 'sk-secret-api-key-01', 'antigravity', 'claude-sonnet', 'old-alice-idx', 'antigravity', 'ag-alice@example.com.json', 'alice@example.com', '', '{"auth_id":"ag-alice@example.com.json","access_token":"ya29.secret-token-never-print"}', 1000000),
			('ev-alice-2', 4000000, '2026-12-20T01:00:00Z', 'sk-secret-api-key-01', 'antigravity', 'claude-sonnet', 'old-alice-idx', 'antigravity', 'ag-alice@example.com.json', 'alice@example.com', '', '{"auth_id":"ag-alice@example.com.json"}', 4000000),
			('ev-alice-3', 5000100, '2026-12-20T02:00:00Z', 'sk-secret-api-key-01', 'antigravity', 'claude-sonnet', 'new-alice-idx', 'antigravity', 'ag-alice@example.com.json', 'alice@example.com', '', '{"auth_id":"ag-alice@example.com.json"}', 5000100),

			-- 2. Antigravity bob (0 new events yet; old.MaxTS < binding.FirstSeenAtMS)
			('ev-bob-1', 2000000, '2026-12-20T00:30:00Z', 'sk-secret-api-key-02', 'antigravity', 'claude-sonnet', 'old-bob-idx', 'antigravity', 'ag-bob@example.com.json', 'bob@example.com', '', '{"auth_id":"ag-bob@example.com.json"}', 2000000),
			('ev-bob-2', 4999999, '2026-12-20T01:30:00Z', 'sk-secret-api-key-02', 'antigravity', 'claude-sonnet', 'old-bob-idx', 'antigravity', 'ag-bob@example.com.json', 'bob@example.com', '', '{"auth_id":"ag-bob@example.com.json"}', 4999999),

			-- 3. Codex tom (workspace + normalized member email match)
			('ev-tom-1', 1500000, '2026-12-20T00:25:00Z', 'sk-secret-api-key-03', 'codex', 'gpt-5', 'old-tom-idx', 'codex', 'codex-tom.json', 'TOM@example.com', 'ws-tom-1', '{"auth_id":"codex-tom.json"}', 1500000),
			('ev-tom-2', 5100000, '2026-12-20T01:40:00Z', 'sk-secret-api-key-03', 'codex', 'gpt-5', 'new-tom-idx', 'codex', 'codex-tom.json', 'tom@example.com', 'ws-tom-1', '{"auth_id":"codex-tom.json"}', 5100000),

			-- 4. WorkBuddy display drift is blocked; a shared display label is eligible.
			('ev-wb-1', 1200000, '2026-12-20T00:20:00Z', 'sk-secret-api-key-04', 'workbuddy', 'wb-model', 'old-wb-idx', 'workbuddy', 'wb-smile.json', 'DisplayA [CN]', '', '{"auth_id":"wb-smile.json"}', 1200000),
			('ev-wb-2', 5200000, '2026-12-20T01:50:00Z', 'sk-secret-api-key-04', 'workbuddy', 'wb-model', 'new-wb-idx', 'workbuddy', 'wb-smile.json', 'DisplayA', '', '{"auth_id":"wb-smile.json"}', 5200000),
			('ev-wb-same', 1200000, '2026-12-20T00:20:00Z', 'sk-secret-api-key-04', 'workbuddy', 'wb-model', 'old-wb-same', 'workbuddy', 'wb-same.json', 'DisplaySame', '', '{}', 1200000),

			-- 5. Concurrent overlapping virtual multi-auth on virtual-pool.json (ineligible)
			('ev-virt-1', 1000000, '2026-12-20T00:10:00Z', 'sk-secret-api-key-05', 'antigravity', 'claude-sonnet', 'old-virt-a', 'antigravity', 'virtual-pool.json', 'v@example.com', '', '', 1000000),
			('ev-virt-2', 3000000, '2026-12-20T00:50:00Z', 'sk-secret-api-key-05', 'antigravity', 'claude-sonnet', 'old-virt-a', 'antigravity', 'virtual-pool.json', 'v@example.com', '', '', 3000000),
			('ev-virt-3', 2000000, '2026-12-20T00:30:00Z', 'sk-secret-api-key-05', 'antigravity', 'claude-sonnet', 'old-virt-b', 'antigravity', 'virtual-pool.json', 'v@example.com', '', '', 2000000),
			('ev-virt-4', 4000000, '2026-12-20T01:10:00Z', 'sk-secret-api-key-05', 'antigravity', 'claude-sonnet', 'old-virt-b', 'antigravity', 'virtual-pool.json', 'v@example.com', '', '', 4000000),

			-- 6. Replaced email on same filename (ineligible)
			('ev-repl-1', 1000000, '2026-12-20T00:15:00Z', 'sk-secret-api-key-06', 'antigravity', 'claude-sonnet', 'old-repl-idx', 'antigravity', 'shared-account.json', 'oldowner@example.com', '', '{"auth_id":"shared-account.json"}', 1000000),
			('ev-repl-2', 5300000, '2026-12-20T01:55:00Z', 'sk-secret-api-key-06', 'antigravity', 'claude-sonnet', 'new-repl-idx', 'antigravity', 'shared-account.json', 'newowner@example.com', '', '{"auth_id":"shared-account.json"}', 5300000);
	`); err != nil {
		_ = db.Close()
		t.Fatalf("seed UpgradeFixture fixture: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close seeded DB: %v", err)
	}
	return dbPath
}

func sha256File(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func runCLI(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	err := Run(context.Background(), args, &stdout, &stderr)
	return stdout.String(), stderr.String(), err
}

func TestLineageEndToEndUpgradeFixtureWorkflow(t *testing.T) {
	dir := t.TempDir()
	dbPath := seedUpgradeFixtureDB(t, dir)

	// 1. discover --json is strictly read-only and emits no secrets.
	beforeDigest := sha256File(t, dbPath)
	stdout, stderr, err := runCLI(t, "discover", "--db-path", dbPath, "--json")
	if err != nil {
		t.Fatalf("discover --json failed: %v stderr=%s", err, stderr)
	}
	afterDigest := sha256File(t, dbPath)
	if beforeDigest != afterDigest {
		t.Fatalf("discover mutated DB bytes: before=%s after=%s", beforeDigest, afterDigest)
	}
	if _, statErr := os.Stat(dbPath + ".manager.lock"); !os.IsNotExist(statErr) {
		t.Fatalf("discover unexpectedly created .manager.lock: %v", statErr)
	}
	for _, secret := range []string{"sk-secret-api-key", "ya29.secret-token"} {
		if strings.Contains(stdout, secret) || strings.Contains(stderr, secret) {
			t.Fatalf("discover output leaked secret %q", secret)
		}
	}

	var disc discoverOutput
	if err := json.Unmarshal([]byte(stdout), &disc); err != nil {
		t.Fatalf("decode discover json: %v\nraw=%s", err, stdout)
	}
	if !disc.IncludeIneligible || disc.TotalCount != 8 || disc.EligibleCount != 4 || disc.IneligibleCount != 4 || disc.AlreadyLinkedCount != 0 {
		t.Fatalf("unexpected discover summary: %+v", disc)
	}

	byOld := make(map[string]discoverCandidateJSON, len(disc.Candidates))
	for _, c := range disc.Candidates {
		byOld[c.OldAuthIndex] = c
	}
	for _, idx := range []string{"old-alice-idx", "old-bob-idx", "old-tom-idx"} {
		c, ok := byOld[idx]
		if !ok {
			t.Fatalf("missing candidate %s", idx)
		}
		if !c.Eligible || c.Confidence != domain.ConfidenceHigh || c.AlreadyLinked || len(c.BlockReasons) != 0 {
			t.Fatalf("candidate %s expected eligible high: %+v", idx, c)
		}
		if c.OldFirstSeenUTC == "" || c.OldLastSeenUTC == "" {
			t.Fatalf("candidate %s missing UTC timestamps: %+v", idx, c)
		}
	}
	if c := byOld["old-wb-idx"]; c.Eligible || c.Confidence != domain.ConfidenceNone || !slices.Contains(c.BlockReasons, "insufficient_identity_evidence") {
		t.Fatalf("WorkBuddy drift candidate mismatch: %+v", c)
	}
	if c := byOld["old-wb-same"]; !c.Eligible || len(c.BlockReasons) != 0 || len(c.Warnings) != 0 {
		t.Fatalf("WorkBuddy shared label candidate mismatch: %+v", c)
	}
	for _, idx := range []string{"old-virt-a", "old-virt-b"} {
		if c := byOld[idx]; c.Eligible || c.Confidence != domain.ConfidenceNone || !slices.Contains(c.BlockReasons, "overlapping_historical_indexes") {
			t.Fatalf("virtual candidate %s expected overlapping_historical_indexes block: %+v", idx, c)
		}
	}
	if c := byOld["old-repl-idx"]; c.Eligible || c.Confidence != domain.ConfidenceNone || !slices.Contains(c.BlockReasons, "email_mismatch") {
		t.Fatalf("replaced-email candidate expected email_mismatch block: %+v", c)
	}

	// Verify --include-ineligible=false filters out blocked items.
	onlyEligOut, _, err := runCLI(t, "discover", "--db-path", dbPath, "--include-ineligible=false", "--json")
	if err != nil {
		t.Fatalf("discover --include-ineligible=false failed: %v", err)
	}
	var onlyElig discoverOutput
	if err := json.Unmarshal([]byte(onlyEligOut), &onlyElig); err != nil {
		t.Fatalf("decode filtered discover json: %v", err)
	}
	if onlyElig.IncludeIneligible || onlyElig.TotalCount != 4 || onlyElig.IneligibleCount != 0 {
		t.Fatalf("unexpected filtered discover output: %+v", onlyElig)
	}

	// Verify --provider and --file filters and human-readable text output.
	textOut, _, err := runCLI(t, "discover", "--db-path", dbPath, "--provider", "codex", "--file", "codex-tom.json")
	if err != nil {
		t.Fatalf("discover text failed: %v", err)
	}
	if !strings.Contains(textOut, "old-tom-idx -> new-tom-idx") || !strings.Contains(textOut, "ELIGIBLE") {
		t.Fatalf("unexpected discover text output:\n%s", textOut)
	}

	// 2. Single-pair link fails closed for ineligible candidate.
	_, _, err = runCLI(t, "link", "--db-path", dbPath,
		"--provider", "antigravity",
		"--old-auth-index", "old-repl-idx",
		"--old-file", "shared-account.json",
		"--new-auth-index", "new-repl-idx",
		"--new-file", "shared-account.json",
	)
	if !errors.Is(err, domain.ErrCandidateIneligible) {
		t.Fatalf("expected ErrCandidateIneligible for replaced-email link, got %v", err)
	}

	// Single-pair link succeeds with an identical non-filename display label.
	wbOut, _, err := runCLI(t, "link", "--db-path", dbPath,
		"--provider", "workbuddy",
		"--old-auth-index", "old-wb-same",
		"--old-file", "wb-same.json",
		"--new-auth-index", "new-wb-same",
		"--new-file", "wb-same.json",
		"--reason", "operator_confirmed",
		"--json",
	)
	if err != nil {
		t.Fatalf("link workbuddy single pair failed: %v", err)
	}
	var wbRes linkSingleOutput
	if err := json.Unmarshal([]byte(wbOut), &wbRes); err != nil {
		t.Fatalf("decode single link output: %v", err)
	}
	if wbRes.Mode != "single" || !wbRes.Created || wbRes.Link.LineageKey == "" || wbRes.Link.ProvenanceKind != domain.ProvenanceOperatorConfirmed {
		t.Fatalf("unexpected single link result: %+v", wbRes)
	}

	// 3. Batch link --all-eligible without --yes must be refused.
	if _, _, err := runCLI(t, "link", "--db-path", dbPath, "--all-eligible"); !errors.Is(err, ErrUsage) {
		t.Fatalf("expected ErrUsage when --all-eligible lacks --yes, got %v", err)
	}

	// Batch link --all-eligible --yes confirms remaining 3 high-confidence candidates.
	batchOut, _, err := runCLI(t, "link", "--db-path", dbPath, "--all-eligible", "--yes", "--json")
	if err != nil {
		t.Fatalf("link --all-eligible --yes failed: %v", err)
	}
	var batchRes linkBatchOutput
	if err := json.Unmarshal([]byte(batchOut), &batchRes); err != nil {
		t.Fatalf("decode batch link output: %v", err)
	}
	if batchRes.Mode != "batch" || batchRes.MinConfidence != domain.ConfidenceHigh || batchRes.ConfirmedCount != 3 || batchRes.EligibleCount != 4 {
		t.Fatalf("unexpected batch link result: %+v", batchRes)
	}

	// Repeated --all-eligible --yes is idempotent (0 newly confirmed).
	batchRepeatOut, _, err := runCLI(t, "link", "--db-path", dbPath, "--all-eligible", "--yes", "--json")
	if err != nil {
		t.Fatalf("repeat link --all-eligible --yes failed: %v", err)
	}
	var batchRepeat linkBatchOutput
	if err := json.Unmarshal([]byte(batchRepeatOut), &batchRepeat); err != nil {
		t.Fatalf("decode repeat batch link output: %v", err)
	}
	if batchRepeat.ConfirmedCount != 0 {
		t.Fatalf("expected idempotent ConfirmedCount=0, got %+v", batchRepeat)
	}

	// 4. list --status active --json, filtered list, unlink, and list --status revoked --json.
	listActiveOut, _, err := runCLI(t, "list", "--db-path", dbPath, "--status", "active", "--json")
	if err != nil {
		t.Fatalf("list --status active failed: %v", err)
	}
	var activeList listOutput
	if err := json.Unmarshal([]byte(listActiveOut), &activeList); err != nil {
		t.Fatalf("decode active list output: %v", err)
	}
	if !activeList.SchemaInitialized || activeList.Count != 4 || len(activeList.Links) != 4 {
		t.Fatalf("unexpected active list: %+v", activeList)
	}

	listCodexOut, _, err := runCLI(t, "list", "--db-path", dbPath, "--status", "active", "--provider", "codex", "--provenance", "operator_confirmed", "--json")
	if err != nil {
		t.Fatalf("list codex failed: %v", err)
	}
	var codexList listOutput
	if err := json.Unmarshal([]byte(listCodexOut), &codexList); err != nil {
		t.Fatalf("decode codex list output: %v", err)
	}
	if codexList.Count != 1 || codexList.Links[0].OldAuthIndex != "old-tom-idx" {
		t.Fatalf("unexpected codex list: %+v", codexList)
	}

	// Unlink WorkBuddy link.
	unlinkOut, _, err := runCLI(t, "unlink", "--db-path", dbPath, "--key", wbRes.Link.LineageKey, "--json")
	if err != nil {
		t.Fatalf("unlink failed: %v", err)
	}
	var unlinked unlinkOutput
	if err := json.Unmarshal([]byte(unlinkOut), &unlinked); err != nil {
		t.Fatalf("decode unlink output: %v", err)
	}
	if unlinked.Link.Status != domain.LinkStatusRevoked || unlinked.Link.RevokeReason != "operator_revoked" || unlinked.Link.RevokedAtUTC == "" {
		t.Fatalf("unexpected unlink output: %+v", unlinked)
	}

	// Verify active list now has 3, revoked list has 1, and all list has 4.
	activeAfterOut, _, err := runCLI(t, "list", "--db-path", dbPath, "--status", "active", "--json")
	if err != nil {
		t.Fatalf("list active after unlink failed: %v", err)
	}
	var activeAfter listOutput
	if err := json.Unmarshal([]byte(activeAfterOut), &activeAfter); err != nil {
		t.Fatalf("decode activeAfter: %v", err)
	}
	if activeAfter.Count != 3 {
		t.Fatalf("activeAfter.Count = %d, want 3", activeAfter.Count)
	}

	revokedOut, _, err := runCLI(t, "list", "--db-path", dbPath, "--status", "revoked", "--json")
	if err != nil {
		t.Fatalf("list revoked failed: %v", err)
	}
	var revokedList listOutput
	if err := json.Unmarshal([]byte(revokedOut), &revokedList); err != nil {
		t.Fatalf("decode revokedList: %v", err)
	}
	if revokedList.Count != 1 || revokedList.Links[0].LineageKey != wbRes.Link.LineageKey || revokedList.Links[0].RevokeReason != "operator_revoked" {
		t.Fatalf("unexpected revoked list: %+v", revokedList)
	}

	// Human-readable list and unlink text output sanity check.
	listTextOut, _, err := runCLI(t, "list", "--db-path", dbPath)
	if err != nil {
		t.Fatalf("list text failed: %v", err)
	}
	if !strings.Contains(listTextOut, "status=all") || !strings.Contains(listTextOut, "count=4") || !strings.Contains(listTextOut, "revoke_reason=operator_revoked") {
		t.Fatalf("unexpected list text output:\n%s", listTextOut)
	}
	for _, secret := range []string{"sk-secret-api-key", "ya29.secret-token"} {
		if strings.Contains(listTextOut, secret) || strings.Contains(revokedOut, secret) {
			t.Fatalf("output leaked secret %q", secret)
		}
	}
}

func TestLinkBatchMinConfidenceMediumAndTargetFlag(t *testing.T) {
	targetDir := t.TempDir()
	_ = seedUpgradeFixtureDB(t, targetDir)

	out, _, err := runCLI(t, "link", "--target", targetDir, "--all-eligible", "--yes", "--min-confidence", "medium", "--json")
	if err != nil {
		t.Fatalf("link --target --all-eligible --yes --min-confidence medium failed: %v", err)
	}
	var batchRes linkBatchOutput
	if err := json.Unmarshal([]byte(out), &batchRes); err != nil {
		t.Fatalf("decode batch output: %v", err)
	}
	if batchRes.ConfirmedCount != 4 || batchRes.MinConfidence != domain.ConfidenceMedium {
		t.Fatalf("expected all 4 eligible candidates confirmed, got %+v", batchRes)
	}

	// Verify --target works on list and discover too.
	listOut, _, err := runCLI(t, "list", "--target", targetDir, "--status", "active", "--json")
	if err != nil {
		t.Fatalf("list --target failed: %v", err)
	}
	var activeList listOutput
	if err := json.Unmarshal([]byte(listOut), &activeList); err != nil {
		t.Fatalf("decode list output: %v", err)
	}
	if activeList.Count != 4 {
		t.Fatalf("activeList.Count = %d, want 4", activeList.Count)
	}
}

func TestReadOnlyAllowedAndWritesBlockedWhileManagerActive(t *testing.T) {
	dir := t.TempDir()
	dbPath := seedUpgradeFixtureDB(t, dir)

	// Simulate an active Manager Server holding the exclusive processlock.
	lock, err := processlock.Acquire(dbPath)
	if err != nil {
		t.Fatalf("acquire manager processlock: %v", err)
	}
	defer func() { _ = lock.Close() }()

	// Read-only discover and list MUST succeed while Manager Server lock is held.
	discOut, _, err := runCLI(t, "discover", "--db-path", dbPath, "--json")
	if err != nil {
		t.Fatalf("discover while processlock held failed: %v", err)
	}
	var disc discoverOutput
	if err := json.Unmarshal([]byte(discOut), &disc); err != nil {
		t.Fatalf("decode discover json: %v", err)
	}
	if disc.EligibleCount != 4 {
		t.Fatalf("disc.EligibleCount = %d, want 4", disc.EligibleCount)
	}

	if _, _, err := runCLI(t, "list", "--db-path", dbPath, "--json"); err != nil {
		t.Fatalf("list while processlock held failed: %v", err)
	}
	if out, _, err := runCLI(t, "history", "--db-path", dbPath, "--json"); err != nil || !json.Valid([]byte(out)) {
		t.Fatalf("read history while processlock held: %v (%s)", err, out)
	}
	if _, _, err := runCLI(t, "history", "--db-path", dbPath, "--revoke", "sample", "--revision", "1"); !errors.Is(err, processlock.ErrLocked) {
		t.Fatalf("history revoke while processlock held: %v", err)
	}

	// Write commands MUST fail closed with processlock.ErrLocked without mutating DB.
	beforeDigest := sha256File(t, dbPath)
	_, _, linkErr := runCLI(t, "link", "--db-path", dbPath, "--all-eligible", "--yes")
	if !errors.Is(linkErr, processlock.ErrLocked) || !strings.Contains(linkErr.Error(), "stop Manager Server") {
		t.Fatalf("expected processlock.ErrLocked with stop guidance for link, got %v", linkErr)
	}
	_, _, unlinkErr := runCLI(t, "unlink", "--db-path", dbPath, "--key", "nonexistent")
	if !errors.Is(unlinkErr, processlock.ErrLocked) || !strings.Contains(unlinkErr.Error(), "stop Manager Server") {
		t.Fatalf("expected processlock.ErrLocked with stop guidance for unlink, got %v", unlinkErr)
	}
	afterDigest := sha256File(t, dbPath)
	if beforeDigest != afterDigest {
		t.Fatalf("blocked write mutated DB bytes: before=%s after=%s", beforeDigest, afterDigest)
	}
}

func TestConfigFallbackWithoutCreatingDefaultConfig(t *testing.T) {
	dir := t.TempDir()
	dbPath := seedUpgradeFixtureDB(t, dir)
	configPath := filepath.Join(t.TempDir(), "missing-config.json")
	t.Setenv("CPA_MANAGER_CONFIG", configPath)
	t.Setenv("USAGE_DB_PATH", dbPath)

	out, _, err := runCLI(t, "discover", "--json")
	if err != nil {
		t.Fatalf("discover via config fallback failed: %v", err)
	}
	var disc discoverOutput
	if err := json.Unmarshal([]byte(out), &disc); err != nil {
		t.Fatalf("decode discover json: %v", err)
	}
	if disc.TotalCount != 8 {
		t.Fatalf("disc.TotalCount = %d, want 8", disc.TotalCount)
	}
	if _, statErr := os.Stat(configPath); !os.IsNotExist(statErr) {
		t.Fatalf("config fallback unexpectedly created config file: %v", statErr)
	}
}

func TestOlderDatabaseWithoutLineageTable(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "usage.sqlite")
	db, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("managersqlite.Open: %v", err)
	}
	if _, err := db.Exec(`drop table upgrade_credential_lineage_links; drop table usage_monitoring_account_daily_rollups_v1;`); err != nil {
		_ = db.Close()
		t.Fatalf("prepare older schema: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close fixture: %v", err)
	}

	beforeDigest := sha256File(t, dbPath)

	// list handles missing lineage table cleanly.
	listOut, _, err := runCLI(t, "list", "--db-path", dbPath, "--json")
	if err != nil {
		t.Fatalf("list on older DB failed: %v", err)
	}
	var listRes listOutput
	if err := json.Unmarshal([]byte(listOut), &listRes); err != nil {
		t.Fatalf("decode list output: %v", err)
	}
	if listRes.SchemaInitialized || listRes.Count != 0 || len(listRes.Links) != 0 {
		t.Fatalf("unexpected list output on older DB: %+v", listRes)
	}

	// Discovery still works before lineage schema initialization.
	discOut, _, err := runCLI(t, "discover", "--db-path", dbPath, "--json")
	var disc discoverOutput
	if err != nil || json.Unmarshal([]byte(discOut), &disc) != nil || disc.SchemaInitialized {
		t.Fatalf("pre-migration discover = %s, %v", discOut, err)
	}

	afterDigest := sha256File(t, dbPath)
	if beforeDigest != afterDigest {
		t.Fatalf("read-only commands mutated older DB: before=%s after=%s", beforeDigest, afterDigest)
	}

	// The offline write initializes only the upgrade schema.
	linkOut, _, err := runCLI(t, "link", "--db-path", dbPath, "--all-eligible", "--yes", "--json")
	if err != nil {
		t.Fatalf("link on older DB failed to initialize schema: %v", err)
	}
	var linkRes linkBatchOutput
	if err := json.Unmarshal([]byte(linkOut), &linkRes); err != nil {
		t.Fatalf("decode link output: %v", err)
	}
	if linkRes.ScannedCount != 0 || linkRes.ConfirmedCount != 0 {
		t.Fatalf("unexpected link batch output on empty older DB: %+v", linkRes)
	}
	if err := withReadOnlyDB(context.Background(), dbPath, func(db *sql.DB) error {
		found, err := tableExists(context.Background(), db, "usage_monitoring_account_daily_rollups_v1")
		if err == nil && found {
			t.Error("lineage link recreated an unrelated monitoring table")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestHelpAndInvalidFlags(t *testing.T) {
	dir := t.TempDir()
	dbPath := seedUpgradeFixtureDB(t, dir)

	// Help invocations.
	for _, args := range [][]string{
		{"--help"},
		{"-h"},
		{"discover", "--help"},
		{"link", "-h"},
		{"list", "--help"},
		{"unlink", "-h"},
	} {
		stdout, stderr, err := runCLI(t, args...)
		if !IsHelp(err) {
			t.Fatalf("args %v: expected IsHelp(err)=true, got %v", args, err)
		}
		if stdout != "" {
			t.Fatalf("args %v: expected empty stdout on --help, got %q", args, stdout)
		}
		if !strings.Contains(stderr, "Usage: cpamp lineage") {
			t.Fatalf("args %v: expected usage on stderr, got %q", args, stderr)
		}
	}

	for _, args := range [][]string{
		{"help"},
		{"help", "discover"},
		{"help", "link"},
		{"help", "list"},
		{"help", "unlink"},
	} {
		stdout, _, err := runCLI(t, args...)
		if err != nil {
			t.Fatalf("args %v failed: %v", args, err)
		}
		if !strings.Contains(stdout, "Usage: cpamp lineage") {
			t.Fatalf("args %v missing usage on stdout: %q", args, stdout)
		}
	}

	// Invalid usage / flags.
	invalidCases := []struct {
		name string
		args []string
		want error
	}{
		{name: "no args", args: nil, want: ErrUsage},
		{name: "unknown subcommand", args: []string{"bogus"}, want: ErrUsage},
		{name: "unknown top flag", args: []string{"--bogus"}},
		{name: "unknown help subcommand", args: []string{"help", "bogus"}, want: ErrUsage},
		{name: "discover positional arg", args: []string{"discover", "--db-path", dbPath, "extra"}, want: ErrUsage},
		{name: "both db-path and target", args: []string{"discover", "--db-path", dbPath, "--target", dir}, want: ErrUsage},
		{name: "empty db-path", args: []string{"discover", "--db-path", ""}, want: ErrUsage},
		{name: "empty target", args: []string{"discover", "--target", ""}, want: ErrUsage},
		{name: "target is a file", args: []string{"discover", "--target", dbPath}, want: ErrUsage},
		{name: "link missing mode", args: []string{"link", "--db-path", dbPath}, want: ErrUsage},
		{name: "link incomplete single pair", args: []string{"link", "--db-path", dbPath, "--provider", "codex"}, want: ErrUsage},
		{name: "link mix all-eligible with provider", args: []string{"link", "--db-path", dbPath, "--all-eligible", "--yes", "--provider", "codex"}, want: ErrUsage},
		{name: "link mix all-eligible with old-auth-index", args: []string{"link", "--db-path", dbPath, "--all-eligible", "--yes", "--old-auth-index", "old-tom-idx"}, want: ErrUsage},
		{name: "link all-eligible without yes", args: []string{"link", "--db-path", dbPath, "--all-eligible"}, want: ErrUsage},
		{name: "link yes without all-eligible", args: []string{"link", "--db-path", dbPath, "--yes"}, want: ErrUsage},
		{name: "link min-confidence without all-eligible", args: []string{"link", "--db-path", dbPath, "--min-confidence", "high"}, want: ErrUsage},
		{name: "link invalid min-confidence", args: []string{"link", "--db-path", dbPath, "--all-eligible", "--yes", "--min-confidence", "low"}, want: ErrUsage},
		{name: "list invalid status", args: []string{"list", "--db-path", dbPath, "--status", "bogus"}, want: ErrUsage},
		{name: "list invalid provenance", args: []string{"list", "--db-path", dbPath, "--provenance", "bogus"}, want: ErrUsage},
		{name: "unlink missing key", args: []string{"unlink", "--db-path", dbPath}, want: ErrUsage},
		{name: "unlink unknown key", args: []string{"unlink", "--db-path", dbPath, "--key", "does-not-exist"}, want: domain.ErrLineageNotFound},
		{name: "missing db", args: []string{"discover", "--db-path", filepath.Join(dir, "missing.sqlite")}},
	}
	for _, tc := range invalidCases {
		_, _, err := runCLI(t, tc.args...)
		if err == nil {
			t.Fatalf("%s: expected error for args %v, got nil", tc.name, tc.args)
		}
		if tc.want != nil && !errors.Is(err, tc.want) {
			t.Fatalf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
}

func TestDiscoverLiveUncommittedWAL(t *testing.T) {
	dbPath := seedUpgradeFixtureDB(t, t.TempDir())
	lock, err := processlock.Acquire(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	writer, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	writer.SetMaxOpenConns(1)
	if _, err := writer.Exec(`pragma journal_mode=wal; pragma wal_autocheckpoint=0; pragma cache_size=8;
		drop table upgrade_credential_lineage_links;
		create table wal_spill (value blob);`); err != nil {
		t.Fatal(err)
	}
	walPath := dbPath + "-wal"
	before, err := os.Stat(walPath)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := writer.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`delete from gateway_credential_source_bindings;
		with recursive n(i) as (values(1) union all select i+1 from n where i<128)
		insert into wal_spill select zeroblob(8192) from n;`); err != nil {
		t.Fatal(err)
	}
	if after, err := os.Stat(walPath); err != nil || after.Size() <= before.Size() {
		t.Fatalf("writer did not spill uncommitted WAL frames: %v", err)
	}
	mainDigest, walDigest := sha256File(t, dbPath), sha256File(t, walPath)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var out bytes.Buffer
	if err := Run(ctx, []string{"discover", "--db-path", dbPath, "--json"}, &out, nil); err != nil {
		t.Fatalf("live discover: %v", err)
	}
	var result discoverOutput
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.SchemaInitialized || result.EligibleCount != 4 {
		t.Fatalf("discover did not see only committed pre-migration facts: %s, %v", &out, err)
	}
	if sha256File(t, dbPath) != mainDigest || sha256File(t, walPath) != walDigest {
		t.Fatal("read-only discovery modified the database or WAL")
	}
}

func TestLineageWriteRefusesLegacyStoreBeforeLock(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "usage.sqlite")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`create table settings (key text, value text); create table usage_events (id int);`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before := sha256File(t, dbPath)
	for _, args := range [][]string{
		{"discover", "--db-path", dbPath},
		{"link", "--db-path", dbPath, "--all-eligible", "--yes"},
		{"unlink", "--db-path", dbPath, "--key", "key"},
	} {
		_, _, err := runCLI(t, args...)
		if ExitCode(err) != 1 || !strings.Contains(err.Error(), "gateway_credential_source_bindings") || strings.Contains(err.Error(), "upgrade migrate") {
			t.Fatalf("%s legacy refusal = %v", args[0], err)
		}
	}
	if _, err := os.Lstat(dbPath + ".manager.lock"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy store got a lock marker: %v", err)
	}
	if sha256File(t, dbPath) != before {
		t.Fatal("legacy store was modified")
	}
}

func TestLineageExitCodesAndPartialReport(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want int
	}{
		{nil, 0}, {domain.ErrCandidateIneligible, 1}, {domain.ErrLineageConflict, 1}, {domain.ErrLineageNotFound, 1},
		{ErrPartialFailure, 1}, {ErrUsage, 2}, {os.ErrPermission, 2},
	} {
		if code := ExitCode(tc.err); code != tc.want {
			t.Errorf("ExitCode(%v) = %d, want %d", tc.err, code, tc.want)
		}
	}
	var out bytes.Buffer
	err := writeLinkBatchReport(&out, true, linkBatchOutput{ConfirmAllReport: domain.ConfirmAllReport{FailedCount: 1}})
	if !errors.Is(err, ErrPartialFailure) || ExitCode(err) != 1 || !strings.Contains(out.String(), `"failedCount": 1`) {
		t.Fatalf("batch partial result: %s, %v", &out, err)
	}
	if err := Run(context.Background(), []string{"help"}, failingLineageWriter{}, nil); !errors.Is(err, os.ErrPermission) || ExitCode(err) != 2 {
		t.Fatalf("stdout failure did not exit 2: %v", err)
	}
}

type failingLineageWriter struct{}

func (failingLineageWriter) Write([]byte) (int, error) { return 0, os.ErrPermission }

func TestDiscoverAdditionalIdentityGuards(t *testing.T) {
	for _, tc := range []struct{ name, oldIndex, sql, reason string }{
		{"boundary without new events", "old-bob-idx", "update gateway_credential_source_bindings set first_seen_at_ms=4999999 where auth_index='new-bob-idx'", "overlapping_activity_window"},
		{"boundary with new events", "old-alice-idx", "update gateway_credential_source_bindings set first_seen_at_ms=4000000 where auth_index='new-alice-idx'", "overlapping_activity_window"},
		{"matching file ID but blank account", "old-bob-idx", "update usage_events set account_snapshot='' where auth_index='old-bob-idx'", "insufficient_identity_evidence"},
		{"matching file ID but filename account", "old-bob-idx", "update usage_events set account_snapshot=auth_file_snapshot where auth_index='old-bob-idx'", "insufficient_identity_evidence"},
		{"secret snapshots", "old-bob-idx", `update usage_events set raw_json='{"auth_id":"sk-fixture-hidden"}', account_snapshot='Bearer fixture-hidden', auth_account_id_snapshot='ya29.fixture-hidden', auth_project_id_snapshot='eyJfixture-hidden' where auth_index='old-bob-idx'`, "invalid_identity_snapshot"},
		{"member-scoped active edge", "old-bob-idx", `insert into upgrade_credential_lineage_links (
   lineage_key, provider, credential_kind, old_auth_index, old_file_name, new_auth_index, new_file_name, member_discriminator, provenance_kind, status, created_at_ms, updated_at_ms
  ) values ('member-edge','antigravity','plugin_virtual','old-bob-idx','ag-bob@example.com.json','new-bob-idx','ag-bob@example.com.json','id:member-1','upgrade_verified','active',1,1)`, "existing_member_scoped_lineage"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := seedUpgradeFixtureDB(t, t.TempDir())
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			_, err = db.Exec(tc.sql)
			if err != nil {
				db.Close()
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			stdout, _, err := runCLI(t, "discover", "--db-path", path, "--json")
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(stdout, "fixture-hidden") {
				t.Fatal("discovery output retained a secret-shaped identity field")
			}
			var out discoverOutput
			if err := json.Unmarshal([]byte(stdout), &out); err != nil {
				t.Fatal(err)
			}
			for _, c := range out.Candidates {
				if c.OldAuthIndex != tc.oldIndex {
					continue
				}
				if c.Eligible || !strings.Contains(strings.Join(c.BlockReasons, ","), tc.reason) {
					t.Fatalf("unsafe candidate: %+v", c)
				}
				if tc.reason == "existing_member_scoped_lineage" {
					_, _, err := runCLI(t, "link", "--db-path", path, "--provider", c.Provider, "--old-auth-index", c.OldAuthIndex, "--old-file", c.OldFileName, "--new-auth-index", c.NewAuthIndex, "--new-file", c.NewFileName)
					if err == nil || !strings.Contains(err.Error(), tc.reason) {
						t.Fatalf("confirm error = %v", err)
					}
				}
				return
			}
			t.Fatal("missing discovery candidate")
		})
	}
}

func TestLineageMigrateHintRequiresRecordedOperation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("create table settings (key text, value text); create table usage_events (id int); create table upgrade_operations (id integer primary key)"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int{2, 1} {
		if _, err := db.Exec("insert into upgrade_operations (id) values (?)", id); err != nil {
			t.Fatal(err)
		}
		err := validateV2ManagerDB(context.Background(), db, path)
		if err == nil || strings.Contains(err.Error(), "upgrade migrate") != (id == 1) {
			t.Fatalf("id=%d err=%v", id, err)
		}
	}
}

func TestDiscoverTextPreservesFilenameCaseChange(t *testing.T) {
	var out strings.Builder
	if err := writeDiscoverText(&out, discoverOutput{Candidates: []discoverCandidateJSON{{DiscoveryCandidate: domain.DiscoveryCandidate{OldFileName: "Team.json", NewFileName: "team.json"}}}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Team.json -> team.json") {
		t.Fatalf("case change hidden: %s", out.String())
	}
}

func seedRebindFixture(t *testing.T, mixed bool) string {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "usage.sqlite")
	db, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatalf("seed rebind: %v", err)
		}
	}
	insertLink := func(old, head string, provenance domain.ProvenanceKind) {
		link := (domain.LineageLink{Provider: "codex", CredentialKind: domain.CredentialKindOAuthFile,
			OldFileName: old + ".json", OldAuthIndex: old, NewFileName: head + ".json", NewAuthIndex: head,
			AccountSnapshot: "member@example.test", AccountIDSnapshot: "workspace", ProvenanceKind: provenance,
			UpgradeOperationID: 17, UpgradeAttempt: "attempt", DestinationRuntimeGeneration: "42",
			Status: domain.LinkStatusActive, ValidFromMS: 10, ValidUntilMS: 30, CreatedAtMS: 31, UpdatedAtMS: 31}).Normalize()
		exec(`insert into upgrade_credential_lineage_links (lineage_key, provider, credential_kind, old_auth_index, old_file_name,
			new_auth_index, new_file_name, member_discriminator, account_snapshot, account_id_snapshot, provenance_kind,
			upgrade_operation_id, upgrade_attempt, destination_runtime_generation, valid_from_ms, valid_until_ms, status, created_at_ms, updated_at_ms)
			values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, link.LineageKey, link.Provider, link.CredentialKind,
			link.OldAuthIndex, link.OldFileName, link.NewAuthIndex, link.NewFileName, link.MemberDiscriminator, link.AccountSnapshot,
			link.AccountIDSnapshot, link.ProvenanceKind, link.UpgradeOperationID, link.UpgradeAttempt, link.DestinationRuntimeGeneration,
			link.ValidFromMS, link.ValidUntilMS, link.Status, link.CreatedAtMS, link.UpdatedAtMS)
	}
	insertState := func(file, index string) {
		exec(`insert into quota_cooldowns (auth_file_name, auth_index, owner, provider, account_snapshot, evidence_json, status, recover_at_ms, disabled_at_ms, pre_disabled_state, created_at_ms, updated_at_ms)
			values (?, ?, 'rate', 'codex', 'member@example.test', '{"workspace":"workspace","member":"member@example.test"}', 'active', 80, 8, 1, 1, 20)`, file, index)
		exec(`insert into account_action_candidates (auth_file_name, auth_index, action_type, reason_code, provider, account_snapshot, account_id_snapshot, status, auto_disable_eligible, hit_count, first_seen_at_ms, last_seen_at_ms, created_at_ms, updated_at_ms)
			values (?, ?, 'disable', 'exhausted', 'codex', 'member@example.test', 'workspace', 'pending', 1, 3, 8, 80, 1, 20)`, file, index)
		exec(`insert into codex_inspection_disable_ownership (file_name, auth_index, provider, account_id, account_snapshot, disabled_at_ms, updated_at_ms)
			values (?, ?, 'codex', 'workspace', 'member@example.test', 8, 20)`, file, index)
	}
	insertLink("old", "head", domain.ProvenanceUpgradeVerified)
	insertState("old.json", "old")
	if mixed {
		insertLink("merge", "merged", domain.ProvenanceOperatorConfirmed)
		insertState("merge.json", "merge")
		insertState("merged.json", "merged")
		insertLink("blocked", "blocked-head", domain.ProvenanceOperatorConfirmed)
		insertState("blocked.json", "blocked")
		exec(`insert into gateway_credential_delete_intents (id, runtime_identity, observed_runtime_generation, physical_name, owner_instance, created_at_ms, revoked_ownership_json)
			values ('intent', 'runtime', '42', 'blocked.json', 'owner', 9, '[]')`)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return dbPath
}

func decodeRebind(t *testing.T, output string) rebindOutput {
	t.Helper()
	var report rebindOutput
	if err := json.Unmarshal([]byte(output), &report); err != nil {
		t.Fatalf("decode %q: %v", output, err)
	}
	return report
}

func TestRebindPreviewAndLock(t *testing.T) {
	dbPath := seedRebindFixture(t, true)
	before := sha256File(t, dbPath)
	entriesBefore, err := os.ReadDir(filepath.Dir(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	output, _, err := runCLI(t, "rebind", "--db-path", dbPath, "--dry-run", "--json")
	if err != nil {
		t.Fatal(err)
	}
	entriesAfter, err := os.ReadDir(filepath.Dir(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	if len(entriesBefore) != len(entriesAfter) || sha256File(t, dbPath) != before {
		t.Fatal("preview changed database or created files")
	}
	report := decodeRebind(t, output)
	if report.DatabasePath != dbPath || report.Status != "dry_run" || !report.DryRun || !report.SchemaInitialized || report.EvaluatedLinks != 3 || report.ReboundCount != 3 || report.MergedCount != 3 || report.SkippedCount != 3 || report.SkippedPendingDeleteCount != 3 || len(report.Items) != 9 {
		t.Fatalf("preview report: %+v", report)
	}
	lock, err := processlock.Acquire(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	before = sha256File(t, dbPath)
	entriesBefore, err = os.ReadDir(filepath.Dir(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	output, _, err = runCLI(t, "rebind", "--db-path", dbPath, "--dry-run", "--json")
	if err != nil {
		t.Fatalf("preview with lock: %v", err)
	}
	lockedReport := decodeRebind(t, output)
	if lockedReport.ReboundCount != 3 || lockedReport.MergedCount != 3 || lockedReport.SkippedCount != 3 {
		t.Fatalf("locked preview: %+v", lockedReport)
	}
	entriesAfter, err = os.ReadDir(filepath.Dir(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	if len(entriesBefore) != len(entriesAfter) || sha256File(t, dbPath) != before {
		t.Fatal("locked preview changed database or created files")
	}
	_, _, err = runCLI(t, "rebind", "--db-path", dbPath, "--json")
	if !errors.Is(err, processlock.ErrLocked) || ExitCode(err) != 1 || !strings.Contains(err.Error(), "stop Manager Server") {
		t.Fatalf("locked apply: %v", err)
	}
}

func TestRebindApplyAndReplay(t *testing.T) {
	dbPath := seedRebindFixture(t, false)
	text, _, err := runCLI(t, "rebind", "--db-path", dbPath, "--dry-run")
	if err != nil || !strings.Contains(text, "TABLE") || !strings.Contains(text, "quota_cooldowns") || !strings.Contains(text, "dry-run") {
		t.Fatalf("preview text %q: %v", text, err)
	}
	output, _, err := runCLI(t, "rebind", "--db-path", dbPath, "--json")
	if err != nil {
		t.Fatal(err)
	}
	report := decodeRebind(t, output)
	if report.Status != "rebound" || report.DryRun || !report.SchemaInitialized || report.EvaluatedLinks != 1 || report.ReboundCount != 3 || report.MergedCount != 0 || report.SkippedCount != 0 || len(report.Items) != 3 {
		t.Fatalf("apply report: %+v", report)
	}
	for _, item := range report.Items {
		if item.Outcome != domain.RuntimeRebindOutcomeRebound || item.LineageKey == "" || item.OldAuthIndex == "" || item.NewAuthIndex == "" || item.OldAuthIndex == "old" || item.NewAuthIndex == "head" || item.OldAuthIndex == item.NewAuthIndex || item.AffectedRows != 1 {
			t.Fatalf("item: %+v", item)
		}
	}
	if err := withReadOnlyDB(context.Background(), dbPath, func(db *sql.DB) error {
		for _, query := range []string{
			"select count(*) from quota_cooldowns where auth_file_name='head.json' and auth_index='head'",
			"select count(*) from account_action_candidates where auth_file_name='head.json' and auth_index='head' and auto_disable_eligible=0",
			"select count(*) from codex_inspection_disable_ownership where file_name='head.json' and auth_index='head'",
			"select count(*) from upgrade_credential_runtime_rebinds",
		} {
			var count int
			if err := db.QueryRow(query).Scan(&count); err != nil {
				return err
			}
			want := 1
			if strings.Contains(query, "runtime_rebinds") {
				want = 3
			}
			if count != want {
				t.Errorf("%s = %d, want %d", query, count, want)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	output, _, err = runCLI(t, "rebind", "--db-path", dbPath, "--json")
	if err != nil {
		t.Fatal(err)
	}
	report = decodeRebind(t, output)
	if report.Status != "no_op" || report.Items == nil || len(report.Items) != 0 {
		t.Fatalf("replay: %s", output)
	}
	text, _, err = runCLI(t, "rebind", "--db-path", dbPath, "--dry-run")
	if err != nil || !strings.Contains(text, "No runtime state changes.") {
		t.Fatalf("no-op text %q: %v", text, err)
	}
}

func TestRebindOlderSchemaAndUsage(t *testing.T) {
	dbPath := seedRebindFixture(t, false)
	db, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("drop table upgrade_credential_lineage_links"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before := sha256File(t, dbPath)
	output, _, err := runCLI(t, "rebind", "--db-path", dbPath, "--dry-run", "--json")
	if err != nil {
		t.Fatal(err)
	}
	report := decodeRebind(t, output)
	if report.SchemaInitialized || report.Status != "no_op" || report.Items == nil || len(report.Items) != 0 || sha256File(t, dbPath) != before {
		t.Fatalf("older schema: %s", output)
	}
	help, _, err := runCLI(t, "help", "rebind")
	if err != nil || !strings.Contains(help, "--dry-run") {
		t.Fatalf("help %q: %v", help, err)
	}
	for _, args := range [][]string{{"rebind", "--unknown"}, {"rebind", "extra"}} {
		_, _, err := runCLI(t, args...)
		if !errors.Is(err, ErrUsage) || ExitCode(err) != 2 {
			t.Fatalf("%v: %v", args, err)
		}
	}
}

func TestLineageLinkDoesNotRebindRuntimeState(t *testing.T) {
	dbPath := seedUpgradeFixtureDB(t, t.TempDir())
	db, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`insert into quota_cooldowns (auth_file_name, auth_index, owner, provider, status, recover_at_ms, disabled_at_ms, created_at_ms, updated_at_ms)
		values ('codex-tom.json', 'old-tom-idx', 'rate', 'codex', 'active', 80, 8, 1, 20);
		insert into account_action_candidates (auth_file_name, auth_index, action_type, provider, status, auto_disable_eligible, first_seen_at_ms, last_seen_at_ms, created_at_ms, updated_at_ms)
		values ('codex-tom.json', 'old-tom-idx', 'disable', 'codex', 'pending', 1, 8, 80, 1, 20);
		insert into codex_inspection_disable_ownership (file_name, auth_index, provider, account_id, account_snapshot, disabled_at_ms, updated_at_ms)
		values ('codex-tom.json', 'old-tom-idx', 'codex', 'workspace', 'member@example.test', 8, 20)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	_, _, err = runCLI(t, "link", "--db-path", dbPath, "--all-eligible", "--yes", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if err := withReadOnlyDB(context.Background(), dbPath, func(db *sql.DB) error {
		for _, query := range []string{
			`select count(*) from quota_cooldowns where auth_file_name='codex-tom.json' and auth_index='old-tom-idx'`,
			`select count(*) from account_action_candidates where auth_file_name='codex-tom.json' and auth_index='old-tom-idx' and auto_disable_eligible=1`,
			`select count(*) from codex_inspection_disable_ownership where file_name='codex-tom.json' and auth_index='old-tom-idx'`,
		} {
			var count int
			if err := db.QueryRow(query).Scan(&count); err != nil {
				return err
			}
			if count != 1 {
				t.Errorf("link mutated runtime row: %s, count = %d", query, count)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRebindApplyReportsExpectedSkips(t *testing.T) {
	dbPath := seedRebindFixture(t, true)
	output, _, err := runCLI(t, "rebind", "--db-path", dbPath, "--json")
	if err != nil || ExitCode(err) != 0 {
		t.Fatalf("apply with skips: %s, %v", output, err)
	}
	report := decodeRebind(t, output)
	if report.Status != "rebound_with_skips" || report.ReboundCount != 3 || report.MergedCount != 3 || report.SkippedCount != 3 || report.SkippedPendingDeleteCount != 3 || len(report.Items) != 9 {
		t.Fatalf("apply with skips: %+v", report)
	}
}

func TestRebindApplyRollsBackOnWriteFailure(t *testing.T) {
	dbPath := seedRebindFixture(t, false)
	db, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`create trigger fail_ownership_rebind before update on codex_inspection_disable_ownership begin select raise(abort, 'injected failure'); end`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	_, _, err = runCLI(t, "rebind", "--db-path", dbPath, "--json")
	if err == nil || ExitCode(err) != 2 {
		t.Fatalf("expected write error, got %v", err)
	}
	if err := withReadOnlyDB(context.Background(), dbPath, func(db *sql.DB) error {
		for _, query := range []string{
			`select count(*) from quota_cooldowns where auth_file_name='old.json' and auth_index='old'`,
			`select count(*) from account_action_candidates where auth_file_name='old.json' and auth_index='old' and auto_disable_eligible=1`,
			`select count(*) from codex_inspection_disable_ownership where file_name='old.json' and auth_index='old'`,
		} {
			var count int
			if err := db.QueryRow(query).Scan(&count); err != nil {
				return err
			}
			if count != 1 {
				t.Errorf("rollback did not preserve row: %s", query)
			}
		}
		var audit int
		if err := db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds`).Scan(&audit); err != nil {
			return err
		}
		if audit != 0 {
			t.Errorf("rollback retained %d audit rows", audit)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRebindTargetAndOutputPaths(t *testing.T) {
	dbPath := seedRebindFixture(t, false)
	for _, dryRun := range []bool{true, false} {
		args := []string{"rebind", "--target", filepath.Dir(dbPath), "--json"}
		if dryRun {
			args = append(args, "--dry-run")
		}
		output, _, err := runCLI(t, args...)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(output), &fields); err != nil {
			t.Fatal(err)
		}
		if _, ok := fields["databasePath"]; !ok {
			t.Fatalf("missing databasePath: %s", output)
		}
		if _, ok := fields["dbPath"]; ok {
			t.Fatalf("unexpected dbPath: %s", output)
		}
		wantPath := dbPath
		if !dryRun {
			wantPath, err = filepath.EvalSymlinks(dbPath)
			if err != nil {
				t.Fatal(err)
			}
		}
		if got := decodeRebind(t, output).DatabasePath; got != wantPath {
			t.Fatalf("database path = %q, want %q", got, wantPath)
		}
	}
	_, _, err := runCLI(t, "rebind", "--db-path", dbPath, "--target", filepath.Dir(dbPath))
	if !errors.Is(err, ErrUsage) {
		t.Fatalf("conflicting flags: %v", err)
	}
	text, _, err := runCLI(t, "rebind", "--target", filepath.Dir(dbPath), "--dry-run")
	if err != nil || !strings.HasPrefix(text, "Database: "+dbPath+"\n") {
		t.Fatalf("text header %q: %v", text, err)
	}
	for _, args := range [][]string{{"help"}, {"help", "rebind"}} {
		help, _, err := runCLI(t, args...)
		if err != nil || !strings.Contains(help, "--target DIR") {
			t.Fatalf("help %v: %q, %v", args, help, err)
		}
	}
}

func TestRebindOutputOmitsIdentityEvidence(t *testing.T) {
	dbPath := seedRebindFixture(t, false)
	db, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`update upgrade_credential_lineage_links
		set old_file_name='oauth-alice@example.com.json', new_file_name='oauth-alice@example.com.json',
		member_discriminator='member:alice@example.com|acct:12345678-1234-1234-1234-123456789abc';
		update quota_cooldowns set auth_file_name='oauth-alice@example.com.json';
		delete from account_action_candidates;
		delete from codex_inspection_disable_ownership;
		insert into gateway_credential_delete_intents (id, runtime_identity, observed_runtime_generation, physical_name, owner_instance, created_at_ms, revoked_ownership_json)
		values ('intent', 'runtime', '42', 'oauth-alice@example.com.json', 'owner', 9, '[]')`)
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, dryRun := range []bool{true, false} {
		for _, jsonMode := range []bool{true, false} {
			args := []string{"rebind", "--db-path", dbPath}
			if dryRun {
				args = append(args, "--dry-run")
			}
			if jsonMode {
				args = append(args, "--json")
			}
			output, _, err := runCLI(t, args...)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(output, "quota_cooldowns") {
				t.Fatalf("expected an item: %s", output)
			}
			for _, forbidden := range []string{"alice@example.com", "oauth-alice", "member:alice", "12345678-1234-1234-1234-123456789abc"} {
				if strings.Contains(output, forbidden) {
					t.Fatalf("output contains %q: %s", forbidden, output)
				}
			}
		}
	}
}

func TestRebindRepeatedPendingDeleteSkipDoesNotDuplicateAudit(t *testing.T) {
	dbPath := seedRebindFixture(t, false)
	db, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`delete from account_action_candidates;
		delete from codex_inspection_disable_ownership;
		insert into gateway_credential_delete_intents (id, runtime_identity, observed_runtime_generation, physical_name, owner_instance, created_at_ms, revoked_ownership_json)
		values ('intent', 'runtime', '42', 'old.json', 'owner', 9, '[]')`)
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		output, _, err := runCLI(t, "rebind", "--db-path", dbPath, "--json")
		if err != nil {
			t.Fatal(err)
		}
		if report := decodeRebind(t, output); report.SkippedPendingDeleteCount != 1 {
			t.Fatalf("run %d: %+v", i+1, report)
		}
		if err := withReadOnlyDB(context.Background(), dbPath, func(db *sql.DB) error {
			var count int
			if err := db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds`).Scan(&count); err != nil {
				return err
			}
			if count != 1 {
				t.Errorf("run %d: audit count = %d, want 1", i+1, count)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}
