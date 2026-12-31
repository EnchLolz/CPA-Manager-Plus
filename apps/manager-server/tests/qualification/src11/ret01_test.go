package src11

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/maintenancebundle"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/monitoring"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

const (
	ret01CaseID     = "RET-01"
	ret01PlanCommit = "2719d8466951da1ea457bd1a00dca3fa6f09dc43"
)

// RET-01 uses its own controlled generation by the exact producer already
// independently accepted for SRC-11. No SRC-11 database or bundle is reused.
func TestReplayRET01(t *testing.T) {
	root := os.Getenv("CPAMP_RET01_SOURCE_EVIDENCE")
	if root == "" {
		t.Skip("opt-in RET-01 exact-source retention/pricing replay")
	}
	ctx := context.Background()
	archive := envRequired(t, "CPAMP_RET01_ARCHIVE")
	anchor := revalidateCase(t, root, archive, ret01CaseID, ret01PlanCommit, "ret-01-full-raw-revision2-v1")
	if anchor.SourceRelease != "v1.14.4" || anchor.SourceCommit != sourceCommit ||
		anchor.SourceProducerBuildCodeCommit != sourceCommit {
		t.Fatal("RET-01 source generation does not match exact v1.14.4 producer provenance")
	}

	p, _ := loadProfile(t, filepath.Join(root, "source-generation", "controlled-input.json"))
	output := envRequired(t, "CPAMP_RET01_REPLAY_OUTPUT")
	if _, err := os.Lstat(output); !os.IsNotExist(err) {
		t.Fatal("RET-01 output must be absent")
	}
	must(t, os.MkdirAll(output, 0700))
	sealed := inventory(t, filepath.Join(root, "bundle"))
	if sealed.SourceRevision != anchor.GeneratedBundleSHA256 {
		t.Fatalf("RET-01 input bundle digest %s != RET-01 generated digest %s", sealed.SourceRevision, anchor.GeneratedBundleSHA256)
	}

	replayRoot := taskScratch(t, output, "replay-")
	restored, err := maintenancebundle.RestoreNew(ctx, filepath.Join(root, "bundle"), replayRoot)
	must(t, err)
	restoredBefore, err := maintenancebundle.Inspect(ctx, restored)
	must(t, err)
	sameInventory(t, sealed, restoredBefore)
	if restoredBefore.SourceRevision != anchor.GeneratedBundleSHA256 {
		t.Fatal("RET-01 restored input bundle digest changed")
	}

	db := openDB(t, restored.DatabasePath, true)
	before := snapshot(t, db)
	var generated map[string][]map[string]any
	must(t, json.Unmarshal(read(t, filepath.Join(root, "source-generation", "source-snapshot.json")), &generated))
	if ret01SnapshotDigest(before) != ret01SnapshotDigest(generated) {
		t.Fatal("RET-01 generated/restored authoritative snapshot mismatch")
	}
	checkFullRaw(t, db)
	if scalar(t, db, "select count(*) from usage_events") != 4 {
		t.Fatal("RET-01 input is not the case-generated four-event full-raw fixture")
	}
	must(t, db.Close())

	key, created, err := security.LoadOrCreateDataKey("", restored.DataKeyPath)
	must(t, err)
	if created {
		t.Fatal("RET-01 replay must use the case-generated source data.key")
	}
	protector, err := security.NewProtector(key)
	must(t, err)
	st, err := store.Open(restored.DatabasePath, protector)
	must(t, err)

	// Execute the existing production migration/projection primitives in bounded
	// batches. No Upgrade API, hop receipt or writable admission is involved.
	migrationStates := qualificationRetentionCatchUp(t, ctx, st, p)

	db = openDB(t, restored.DatabasePath, true)
	after := snapshot(t, db)
	assertPreserved(t, before, after)
	checkFullRaw(t, db)
	if scalar(t, db, "select count(*) from usage_events") != scalar(t, db, "select count(distinct event_hash) from usage_events") {
		t.Fatal("RET-01 event dedupe is not stable")
	}
	devin := query(t, db, `select input_tokens,cache_read_tokens,cache_creation_tokens,total_tokens,
 cache_input_mode,normalized_uncached_input_tokens,normalized_total_input_tokens,
 normalized_cache_read_tokens,normalized_cache_creation_tokens from usage_events
 where request_id='ret01-devin-mixed'`)
	if len(devin) != 1 {
		t.Fatal("RET-01 Devin revision 2 evidence is missing")
	}
	for key, want := range map[string]any{
		"input_tokens": int64(1000), "cache_read_tokens": int64(900), "cache_creation_tokens": int64(50),
		"total_tokens": int64(1150), "cache_input_mode": "read_included_creation_separate",
		"normalized_uncached_input_tokens": int64(100), "normalized_total_input_tokens": int64(1050),
		"normalized_cache_read_tokens": int64(900), "normalized_cache_creation_tokens": int64(50),
	} {
		if devin[0][key] != want {
			t.Fatalf("RET-01 Devin revision 2 %s=%v != %v", key, devin[0][key], want)
		}
	}
	metadataRows := query(t, db, `select request_id,response_model,session_id,parent_session_id,
 response_metadata_json,generate,stream from usage_events order by rowid`)
	sessionRows := int64(0)
	for _, row := range metadataRows {
		if row["session_id"] == "ret01-session" {
			sessionRows++
		}
	}
	if scalar(t, db, "select count(*) from usage_events where session_id='ret01-session'") < 2 ||
		scalar(t, db, "select count(*) from usage_events where response_metadata_json is not null and response_metadata_json != ''") < 2 {
		t.Fatal("RET-01 request/response/session metadata fixture is vacuous")
	}
	quotaCounts := map[string]int64{}
	for _, table := range []string{"account_quota_snapshots", "account_quota_windows", "account_quota_window_activations", "account_quota_cycles", "quota_cooldowns"} {
		quotaCounts[table] = scalar(t, db, "select count(*) from "+table)
	}
	if quotaCounts["account_quota_snapshots"] < 2 || quotaCounts["quota_cooldowns"] < 1 {
		t.Fatal("RET-01 quota/reset evidence is vacuous")
	}
	archiveRuns := scalar(t, db, "select count(*) from usage_archive_runs")
	archiveSegments := scalar(t, db, "select count(*) from usage_archive_segments")
	rawEvents := scalar(t, db, "select count(*) from usage_events")
	if archiveRuns != 0 || archiveSegments != 0 || rawEvents != 4 {
		t.Fatalf("RET-01 full-raw retention state changed: runs=%d segments=%d raw=%d", archiveRuns, archiveSegments, rawEvents)
	}
	must(t, db.Close())

	var v1 map[string]monitoring.Response
	must(t, json.Unmarshal(read(t, filepath.Join(root, "source-generation", "v1-analytics.json")), &v1))
	svc := monitoring.New(st, true)
	v2 := map[string]monitoring.Response{}
	for _, name := range sortedModels(p) {
		response, err := svc.Analytics(ctx, analyticsRequest(p, name))
		must(t, err)
		if response.Summary == nil || response.Summary.TotalCalls != 1 || v1[name].Summary == nil {
			t.Fatalf("RET-01 historical pricing projection missing for %s", name)
		}
		assertClose(t, name, response.Summary.TotalCost, p.ExpectedUSD[name])
		assertClose(t, name, response.Summary.TotalCost, v1[name].Summary.TotalCost)
		v2[name] = response
	}

	prices, err := st.LoadModelPrices(ctx)
	must(t, err)
	free, ok := prices["fixture-free"]
	if !ok || free.Prompt != 0 || free.Completion != 0 || free.Cache != 0 || free.CacheRead != 0 || free.CacheCreation != 0 ||
		!free.PromptConfigured || !free.CompletionConfigured || !free.CacheReadConfigured || !free.CacheCreationConfigured {
		t.Fatalf("RET-01 explicit zero price lost its configured authority: %#v", free)
	}
	candidates := map[string]store.ModelPrice{}
	for name := range prices {
		candidates[name] = store.ModelPrice{Prompt: 999, Completion: 999, Source: "ret-01-sync-candidate"}
	}
	syncResult, err := st.UpsertSyncedModelPrices(ctx, candidates)
	must(t, err)
	pricesAfter, err := st.LoadModelPrices(ctx)
	must(t, err)
	oldPrices, err := json.Marshal(prices)
	must(t, err)
	newPrices, err := json.Marshal(pricesAfter)
	must(t, err)
	if !bytes.Equal(oldPrices, newPrices) || syncResult.Imported != 0 {
		t.Fatal("RET-01 migration/sync candidate overrode manual or explicit-zero pricing")
	}
	if v2["fixture-free"].Summary == nil || v2["fixture-free"].Summary.TotalCost != 0 {
		t.Fatal("RET-01 explicit zero cost was not preserved")
	}

	// Keep the full-raw RET-01 variant separate from RET-03. The raw-deleted
	// online-coverage assertion is recorded as not applicable here and is not
	// executed under this case, so no RET-03 evidence is smuggled into RET-01.
	retention := map[string]any{
		"variant":              "full raw",
		"archiveRuns":          archiveRuns,
		"archiveSegments":      archiveSegments,
		"rawEventCount":        rawEvents,
		"rawDeletedEventCount": 0,
		"onlineRawComplete":    true,
		"rawDeletedAssertion": map[string]any{
			"status": "not-applicable", "case": "RET-03", "sem": "SEM-09",
			"reason": "RET-01 exact Plan variant has no archive/raw deletion dependency",
		},
	}

	afterDB := openDB(t, restored.DatabasePath, false)
	sqliteAfter := sqliteChecks(t, afterDB, true)
	must(t, afterDB.Close())
	afterBundle, err := maintenancebundle.Inspect(ctx, restored)
	must(t, err)
	if afterBundle.SourceRevision == sealed.SourceRevision {
		t.Fatal("RET-01 after digest did not reflect the executed v2 migration")
	}

	// Recovery is real: create a complete task-owned backup and restore it to a
	// new root, then compare inventory, SQLite checks and authoritative history.
	must(t, st.Close())
	must(t, os.MkdirAll(filepath.Join(output, "backup-restore"), 0700))
	lock, err := processlock.Acquire(restored.DatabasePath)
	must(t, err)
	backup, err := maintenancebundle.Create(ctx, restored, filepath.Join(output, "backup-restore", "bundle"), lock)
	must(t, err)
	must(t, lock.Close())
	restoreRoot := taskScratch(t, output, "backup-restore-")
	restoredBackup, err := maintenancebundle.RestoreNew(ctx, filepath.Join(output, "backup-restore", "bundle"), restoreRoot)
	must(t, err)
	restoredBackupManifest, err := maintenancebundle.Inspect(ctx, restoredBackup)
	must(t, err)
	sameInventory(t, backup, restoredBackupManifest)
	restoredDB := openDB(t, restoredBackup.DatabasePath, false)
	restoredBackupSQLite := sqliteChecks(t, restoredDB, true)
	restoredSnapshot := snapshot(t, restoredDB)
	if ret01SnapshotDigest(after) != ret01SnapshotDigest(restoredSnapshot) {
		t.Fatal("RET-01 backup/restore changed authoritative history")
	}
	must(t, restoredDB.Close())
	backupEvidence := save(t, output, "backup-restore.json", map[string]any{
		"backupManifestDigest":   backup.SourceRevision,
		"restoredManifestDigest": restoredBackupManifest.SourceRevision,
		"inventoryMatched":       true,
		"authoritativeDigest":    ret01SnapshotDigest(after),
		"sqlite":                 restoredBackupSQLite,
	})

	code := codeIdentity(t)
	inputEvidence := save(t, output, "input-bundle.json", map[string]any{
		"caseID":              ret01CaseID,
		"inputBundleIdentity": ret01CaseID + "/input-bundle@" + sealed.SourceRevision,
		"provenanceRole":      "RET-01 controlled generation using the independently accepted exact v1.14.4 producer identity",
		"sourceAnchor": map[string]any{
			"caseID": ret01CaseID, "acceptance": "pending",
			"sourceRecord":  "ret-01/source-generation",
			"sourceRelease": anchor.SourceRelease, "sourceCommit": anchor.SourceCommit,
			"sourceGenerationRecordSHA256": fileDigest(t, filepath.Join(root, "source-generation", "record.json")),
			"sourceBundleDigest":           sealed.SourceRevision,
			"producerArchiveSHA256":        anchor.SourceProducerArchiveSHA256,
			"producerExecutableSHA256":     anchor.SourceProducerExecutableSHA256,
		},
		"inputBundle": map[string]any{
			"manifestDigest":   sealed.SourceRevision,
			"inventory":        sealed.Entries,
			"materializedFrom": "RET-01 controlled generation; complete case bundle verified before replay",
		},
	})
	assertionsEvidence := save(t, output, "semantic-assertions.json", map[string]any{
		"caseID":        ret01CaseID,
		"applicableSEM": []string{"SEM-01", "SEM-02", "SEM-03", "SEM-06", "SEM-08"},
		"assertions": map[string]any{
			"SEM-01": map[string]any{"status": "runtime-pass", "authoritativeBeforeDigest": ret01SnapshotDigest(before), "authoritativeAfterDigest": ret01SnapshotDigest(after), "authoritativeFieldsPreserved": true},
			"SEM-02": map[string]any{"status": "runtime-pass", "eventCount": rawEvents, "distinctEventHashes": rawEvents},
			"SEM-03": map[string]any{"status": "runtime-pass", "v1Costs": v1, "v2Costs": v2, "historicalProjectionStable": true},
			"SEM-06": map[string]any{"status": "runtime-pass", "metadataRows": len(metadataRows), "sessionRows": sessionRows, "metadataContinuity": true},
			"SEM-08": map[string]any{"status": "runtime-pass", "devinRevision": 2, "record": devin[0]},
		},
		"additionalRequiredAssertions": map[string]any{
			"retainedHistoricalPricing": map[string]any{"status": "runtime-pass", "manualPriceAuthority": true, "explicitZeroPreserved": true, "syncImported": syncResult.Imported},
			"quotaResetEvidence":        map[string]any{"status": "runtime-pass", "counts": quotaCounts},
			"retentionArchiveState":     retention,
		},
	})
	executionEvidence := save(t, output, "execution-record.json", map[string]any{
		"caseID":                 ret01CaseID,
		"executionCommit":        code,
		"verifierCodeCommit":     code,
		"sourceGenerationCaseID": ret01CaseID,
		"steps": []map[string]any{
			{"step": "verify-ret01-source-generation-and-bundle", "status": "pass"},
			{"step": "restore-input-to-new-root", "status": "pass", "manifestDigest": sealed.SourceRevision},
			{"step": "run-bounded-v2-migration-and-derived-rebuild", "status": "pass", "states": len(migrationStates)},
			{"step": "verify-pricing-accounting-metadata-quota", "status": "pass"},
			{"step": "create-and-restore-complete-backup", "status": "pass", "backupManifestDigest": backup.SourceRevision},
		},
		"authority": map[string]any{"UpgradeAuthorized": false, "TrustedHopReceipt": false},
	})
	result := map[string]any{
		"caseID":                ret01CaseID,
		"runtimeEvidence":       "pass",
		"casePass":              false,
		"independentAcceptance": "pending",
		"UpgradeAuthorized":     false,
		"TrustedHopReceipt":     false,
		"Phase4A07Complete":     false,
		"Phase4AComplete":       false,
		"remainingCases":        map[string]any{"count": 48, "status": "pending"},
		"sourceProvenance": map[string]any{
			"caseID": ret01CaseID, "sourceRecord": "ret-01/source-generation", "sourceRelease": anchor.SourceRelease, "sourceCommit": anchor.SourceCommit,
			"sourceBundleDigest": sealed.SourceRevision, "sourceGenerationRecordSHA256": fileDigest(t, filepath.Join(root, "source-generation", "record.json")),
			"acceptance": "pending", "producerIdentityDependency": "SRC-11 accepted; no fixture reuse",
		},
		"inputBundleIdentity":          ret01CaseID + "/input-bundle@" + sealed.SourceRevision,
		"inputBundleDigest":            sealed.SourceRevision,
		"beforeDigest":                 restoredBefore.SourceRevision,
		"afterDigest":                  afterBundle.SourceRevision,
		"authoritativeBeforeDigest":    ret01SnapshotDigest(before),
		"authoritativeAfterDigest":     ret01SnapshotDigest(after),
		"executionCommit":              code,
		"sourceGenerationRecordSHA256": fileDigest(t, filepath.Join(root, "source-generation", "record.json")),
		"applicableSEM":                []string{"SEM-01", "SEM-02", "SEM-03", "SEM-06", "SEM-08"},
		"evidence":                     map[string]any{"inputBundle": inputEvidence, "semanticAssertions": assertionsEvidence, "executionRecord": executionEvidence, "backupRestore": backupEvidence},
		"migrationStates":              migrationStates,
		"retentionArchiveState":        retention,
		"pricing":                      map[string]any{"v1Costs": v1, "v2Costs": v2, "manualPriceSync": syncResult, "explicitZero": true},
		"accounting":                   map[string]any{"devinRevision": 2, "devin": devin[0]},
		"metadata":                     map[string]any{"rows": len(metadataRows), "digest": ret01Digest(t, metadataRows)},
		"quota":                        quotaCounts,
		"SQLite":                       sqliteAfter,
		"backupRestore":                map[string]any{"manifestDigest": backup.SourceRevision, "restoredManifestDigest": restoredBackupManifest.SourceRevision, "inventoryMatched": true, "sqlite": restoredBackupSQLite},
	}
	save(t, output, "result.json", result)
	t.Log("RET-01 runtime assertions passed; independent acceptance remains pending")
}

func ret01SnapshotDigest(snapshot map[string][]map[string]any) string {
	return digestBytes(mustJSON(snapshotWithoutDerived(snapshot)))
}

func snapshotWithoutDerived(snapshot map[string][]map[string]any) map[string][]map[string]any {
	derived := map[string]bool{
		"cache_input_mode": true, "normalized_uncached_input_tokens": true,
		"normalized_total_input_tokens": true, "normalized_cache_read_tokens": true,
		"normalized_cache_creation_tokens": true,
	}
	copy := map[string][]map[string]any{}
	for table, rows := range snapshot {
		copy[table] = make([]map[string]any, len(rows))
		for i, row := range rows {
			copy[table][i] = map[string]any{}
			for column, value := range row {
				if table == "usage_events" && derived[column] {
					continue
				}
				if table == "account_quota_snapshots" && (column == "window_label" || column == "description") && value == nil {
					continue
				}
				copy[table][i][column] = value
			}
		}
	}
	return copy
}

func mustJSON(value any) []byte {
	b, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return b
}

func ret01Digest(t *testing.T, value any) string {
	t.Helper()
	b, err := json.Marshal(value)
	must(t, err)
	return digestBytes(b)
}

func TestSnapshotWithoutDerivedIgnoresAdditiveNilWindowLabel(t *testing.T) {
	before := map[string][]map[string]any{
		"account_quota_snapshots": {
			{"id": int64(1), "provider": "codex", "plan_type": "plus"},
		},
		"usage_events": {
			{"id": int64(1), "model": "gpt-5"},
		},
	}
	afterMigrated := map[string][]map[string]any{
		"account_quota_snapshots": {
			{"id": int64(1), "provider": "codex", "plan_type": "plus", "window_label": nil, "description": nil},
		},
		"usage_events": {
			{"id": int64(1), "model": "gpt-5", "cache_input_mode": "derived"},
		},
	}
	if ret01SnapshotDigest(before) != ret01SnapshotDigest(afterMigrated) {
		t.Fatalf("digest mismatch for additive nil window_label: before=%s after=%s", ret01SnapshotDigest(before), ret01SnapshotDigest(afterMigrated))
	}

	for _, mutatedValue := range []any{"", "weekly"} {
		mutated := map[string][]map[string]any{
			"account_quota_snapshots": {
				{"id": int64(1), "provider": "codex", "plan_type": "plus", "window_label": mutatedValue},
			},
			"usage_events": {
				{"id": int64(1), "model": "gpt-5"},
			},
		}
		if ret01SnapshotDigest(before) == ret01SnapshotDigest(mutated) {
			t.Fatalf("non-nil window_label %q must change authoritative digest", mutatedValue)
		}
	}

	for _, mutatedValue := range []any{"", "745 / 838 积分"} {
		mutated := map[string][]map[string]any{
			"account_quota_snapshots": {
				{"id": int64(1), "provider": "codex", "plan_type": "plus", "description": mutatedValue},
			},
			"usage_events": {
				{"id": int64(1), "model": "gpt-5"},
			},
		}
		if ret01SnapshotDigest(before) == ret01SnapshotDigest(mutated) {
			t.Fatalf("non-nil description %q must change authoritative digest", mutatedValue)
		}
	}
}
