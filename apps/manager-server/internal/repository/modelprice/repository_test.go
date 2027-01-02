package modelprice_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"slices"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/modelprice"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/pricing"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usagemonitoring"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/testutil"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

func openTestDB(t *testing.T) (*sql.DB, modelprice.Repository) {
	t.Helper()
	db, err := sqliterepo.Open(filepath.Join(t.TempDir(), "modelprice.sqlite"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, modelprice.New(db)
}

func insertArchiveRef(t *testing.T, db *sql.DB, rawDeletedAt any) {
	t.Helper()
	if _, err := db.Exec(`pragma foreign_keys = off`); err != nil {
		t.Fatalf("disable foreign keys: %v", err)
	}
	hash := "hash-1"
	if rawDeletedAt != nil {
		hash = "hash-deleted"
	}
	if _, err := db.Exec(`insert or replace into usage_archive_event_refs(
		event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms, raw_deleted_at_ms
	) values(?, 'run-1', 1, 1, 1000, 1000, ?)`, hash, rawDeletedAt); err != nil {
		t.Fatalf("insert archive ref: %v", err)
	}
}

func markRawDeleted(t *testing.T, db *sql.DB) {
	t.Helper()
	insertArchiveRef(t, db, 2000)
}

func markRawDeletedWithRetainedProjection(t *testing.T, db *sql.DB) {
	t.Helper()
	ctx := context.Background()
	const eventHash = "hash-retained"
	if _, err := db.Exec(`insert into usage_events(
		id, event_hash, timestamp_ms, timestamp, model, created_at_ms
	) values(1, ?, 1000, '1970-01-01T00:00:01Z', 'model-a', 1000)`, eventHash); err != nil {
		t.Fatalf("insert retained raw event: %v", err)
	}
	projection := usagemonitoring.New(db)
	result, err := projection.CatchUpProjection(ctx, 10, 1500)
	if err != nil {
		t.Fatalf("build retained projection: %v", err)
	}
	if result.CoverageEventID != 1 || result.Pending {
		t.Fatalf("unexpected retained projection result: %#v", result)
	}
	if _, err := db.Exec(`pragma foreign_keys = off`); err != nil {
		t.Fatalf("disable foreign keys: %v", err)
	}
	if _, err := db.Exec(`insert into usage_archive_event_refs(
		event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms, raw_deleted_at_ms
	) values(?, 'run-retained', 1, 1, 1000, 1600, 1700)`, eventHash); err != nil {
		t.Fatalf("insert retained archive ref: %v", err)
	}
	if _, err := db.Exec(`delete from usage_events where id = 1`); err != nil {
		t.Fatalf("delete retained raw event: %v", err)
	}
}

// Test P1-1：没有 raw deletion，structure change 允许
func TestModelPriceStructureChangeAllowedWithoutRawDeletion(t *testing.T) {
	ctx := context.Background()
	_, repo := openTestDB(t)

	initialPrices := map[string]model.ModelPrice{
		"model-a": {Prompt: 1.0, Completion: 2.0},
	}
	if err := repo.ReplaceAll(ctx, initialPrices); err != nil {
		t.Fatalf("initial ReplaceAll: %v", err)
	}

	updatedPrices := map[string]model.ModelPrice{
		"model-a": {Prompt: 1.0, Completion: 2.0},
		"model-b": {Prompt: 3.0, Completion: 4.0},
	}
	if err := repo.ReplaceAll(ctx, updatedPrices); err != nil {
		t.Fatalf("updated ReplaceAll: %v", err)
	}

	persisted, err := repo.LoadAll(ctx)
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	if len(persisted) != 2 {
		t.Fatalf("expected 2 models persisted, got %d", len(persisted))
	}
	if _, ok := persisted["model-b"]; !ok {
		t.Fatalf("expected model-b to be persisted")
	}
}

// Test P1-2：archive metadata 存在但没有 raw deletion
func TestModelPriceStructureChangeAllowedWhenArchiveRefsExistWithoutDeletion(t *testing.T) {
	ctx := context.Background()
	db, repo := openTestDB(t)

	insertArchiveRef(t, db, nil)

	initialPrices := map[string]model.ModelPrice{
		"model-a": {Prompt: 1.0, Completion: 2.0},
	}
	if err := repo.ReplaceAll(ctx, initialPrices); err != nil {
		t.Fatalf("initial ReplaceAll: %v", err)
	}

	updatedPrices := map[string]model.ModelPrice{
		"model-a": {
			Prompt:     1.0,
			Completion: 2.0,
			ContextTiers: []model.ModelPriceContextTier{
				{ThresholdTokens: 200000, Prompt: 0.5, PromptConfigured: true},
			},
		},
	}
	if err := repo.ReplaceAll(ctx, updatedPrices); err != nil {
		t.Fatalf("updated ReplaceAll with context tier: %v", err)
	}

	persisted, err := repo.LoadAll(ctx)
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	if len(persisted["model-a"].ContextTiers) != 1 {
		t.Fatalf("expected 1 context tier persisted, got %d", len(persisted["model-a"].ContextTiers))
	}
}

// Test P1-3：raw deletion 后 rate-only manual ReplaceAll
func TestModelPriceRateOnlyUpdateAllowedAfterRawDeletion(t *testing.T) {
	ctx := context.Background()
	db, repo := openTestDB(t)

	initialPrices := map[string]model.ModelPrice{
		"model-a": {Prompt: 1.0, Completion: 2.0, Cache: 0.5},
	}
	if err := repo.ReplaceAll(ctx, initialPrices); err != nil {
		t.Fatalf("initial ReplaceAll: %v", err)
	}

	markRawDeleted(t, db)

	beforeRev := model.ModelPriceStructureRevision(initialPrices)
	updatedPrices := map[string]model.ModelPrice{
		"model-a": {Prompt: 1.5, Completion: 2.5, Cache: 0.8},
	}
	afterRev := model.ModelPriceStructureRevision(updatedPrices)
	if beforeRev != afterRev {
		t.Fatalf("revisions must match for rate-only update: %q vs %q", beforeRev, afterRev)
	}

	if err := repo.ReplaceAll(ctx, updatedPrices); err != nil {
		t.Fatalf("rate-only ReplaceAll failed: %v", err)
	}

	persisted, err := repo.LoadAll(ctx)
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	if persisted["model-a"].Prompt != 1.5 || persisted["model-a"].Completion != 2.5 || persisted["model-a"].Cache != 0.8 {
		t.Fatalf("unexpected persisted prices: %+v", persisted["model-a"])
	}
}

// Test P1-4：raw deletion 后 service-tier price update
func TestModelPriceServiceTierUpdateAllowedAfterRawDeletion(t *testing.T) {
	ctx := context.Background()
	db, repo := openTestDB(t)

	initialPrices := map[string]model.ModelPrice{
		"model-a": {
			Prompt:     1.0,
			Completion: 2.0,
			ServiceTiers: []model.ModelPriceServiceTier{
				{Mode: "fast", ServiceTier: "priority", Prompt: 1.2, PromptConfigured: true},
			},
		},
	}
	if err := repo.ReplaceAll(ctx, initialPrices); err != nil {
		t.Fatalf("initial ReplaceAll: %v", err)
	}

	markRawDeleted(t, db)

	// Updating rates inside service tiers doesn't change structure revision
	updatedPrices := map[string]model.ModelPrice{
		"model-a": {
			Prompt:     1.0,
			Completion: 2.0,
			ServiceTiers: []model.ModelPriceServiceTier{
				{Mode: "fast", ServiceTier: "priority", Prompt: 1.8, PromptConfigured: true},
			},
		},
	}
	if model.ModelPriceStructureRevision(initialPrices) != model.ModelPriceStructureRevision(updatedPrices) {
		t.Fatal("expected service-tier rate change not to change structure revision")
	}

	if err := repo.ReplaceAll(ctx, updatedPrices); err != nil {
		t.Fatalf("service-tier rate ReplaceAll failed: %v", err)
	}

	persisted, err := repo.LoadAll(ctx)
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	if len(persisted["model-a"].ServiceTiers) != 1 || persisted["model-a"].ServiceTiers[0].Prompt != 1.8 {
		t.Fatalf("unexpected service tier prices: %+v", persisted["model-a"].ServiceTiers)
	}
}

// Test P1-5：raw deletion 后新增 model
func TestModelPriceAddModelRejectedAfterRawDeletion(t *testing.T) {
	ctx := context.Background()
	db, repo := openTestDB(t)

	initialPrices := map[string]model.ModelPrice{
		"model-a": {Prompt: 1.0, Completion: 2.0},
	}
	if err := repo.ReplaceAll(ctx, initialPrices); err != nil {
		t.Fatalf("initial ReplaceAll: %v", err)
	}

	markRawDeleted(t, db)

	candidatePrices := map[string]model.ModelPrice{
		"model-a": {Prompt: 1.0, Completion: 2.0},
		"model-b": {Prompt: 3.0, Completion: 4.0},
	}
	err := repo.ReplaceAll(ctx, candidatePrices)
	if !errors.Is(err, modelprice.ErrStructureChangeAfterRawDeletion) {
		t.Fatalf("expected ErrStructureChangeAfterRawDeletion, got %v", err)
	}

	persisted, err := repo.LoadAll(ctx)
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	if len(persisted) != 1 {
		t.Fatalf("expected only 1 model persisted, got %d", len(persisted))
	}
	if _, ok := persisted["model-a"]; !ok {
		t.Fatalf("expected model-a to remain persisted")
	}
}

// Test P1-6：raw deletion 后删除 model
func TestModelPriceDeleteModelRejectedAfterRawDeletion(t *testing.T) {
	ctx := context.Background()
	db, repo := openTestDB(t)

	initialPrices := map[string]model.ModelPrice{
		"model-a": {Prompt: 1.0, Completion: 2.0},
		"model-b": {Prompt: 3.0, Completion: 4.0},
	}
	if err := repo.ReplaceAll(ctx, initialPrices); err != nil {
		t.Fatalf("initial ReplaceAll: %v", err)
	}

	markRawDeleted(t, db)

	candidatePrices := map[string]model.ModelPrice{
		"model-a": {Prompt: 1.0, Completion: 2.0},
	}
	err := repo.ReplaceAll(ctx, candidatePrices)
	if !errors.Is(err, modelprice.ErrStructureChangeAfterRawDeletion) {
		t.Fatalf("expected ErrStructureChangeAfterRawDeletion, got %v", err)
	}

	persisted, err := repo.LoadAll(ctx)
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	if len(persisted) != 2 {
		t.Fatalf("expected 2 models persisted, got %d", len(persisted))
	}
}

// Test P1-7：raw deletion 后修改 context threshold
func TestModelPriceContextTierChangeRejectedAfterRawDeletion(t *testing.T) {
	ctx := context.Background()
	db, repo := openTestDB(t)

	initialPrices := map[string]model.ModelPrice{
		"model-a": {
			Prompt:     1.0,
			Completion: 2.0,
			ContextTiers: []model.ModelPriceContextTier{
				{ThresholdTokens: 200000, Prompt: 0.8, PromptConfigured: true},
			},
		},
	}
	if err := repo.ReplaceAll(ctx, initialPrices); err != nil {
		t.Fatalf("initial ReplaceAll: %v", err)
	}

	markRawDeleted(t, db)

	candidatePrices := map[string]model.ModelPrice{
		"model-a": {
			Prompt:     1.0,
			Completion: 2.0,
			ContextTiers: []model.ModelPriceContextTier{
				{ThresholdTokens: 272000, Prompt: 0.8, PromptConfigured: true},
			},
		},
	}
	err := repo.ReplaceAll(ctx, candidatePrices)
	if !errors.Is(err, modelprice.ErrStructureChangeAfterRawDeletion) {
		t.Fatalf("expected ErrStructureChangeAfterRawDeletion, got %v", err)
	}

	persisted, err := repo.LoadAll(ctx)
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	if len(persisted["model-a"].ContextTiers) != 1 || persisted["model-a"].ContextTiers[0].ThresholdTokens != 200000 {
		t.Fatalf("expected context tier threshold 200000 unchanged, got %+v", persisted["model-a"].ContextTiers)
	}
}

// Test P1-8：sync rate-only update
func TestModelPriceUpsertSyncedRateOnlyAllowedAfterRawDeletion(t *testing.T) {
	ctx := context.Background()
	db, repo := openTestDB(t)

	initialPrices := map[string]model.ModelPrice{
		"model-a": {Prompt: 1.0, Completion: 2.0},
	}
	if err := repo.ReplaceAll(ctx, initialPrices); err != nil {
		t.Fatalf("initial ReplaceAll: %v", err)
	}

	markRawDeleted(t, db)

	syncCandidate := map[string]model.ModelPrice{
		"model-a": {Prompt: 1.6, Completion: 2.6},
	}
	result, err := repo.UpsertSynced(ctx, syncCandidate)
	if err != nil {
		t.Fatalf("UpsertSynced rate-only: %v", err)
	}
	if result.Imported != 1 || result.Skipped != 0 {
		t.Fatalf("unexpected sync result: %+v", result)
	}

	persisted, err := repo.LoadAll(ctx)
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	if persisted["model-a"].Prompt != 1.6 || persisted["model-a"].Completion != 2.6 {
		t.Fatalf("unexpected synced prices: %+v", persisted["model-a"])
	}
}

// Test P1-9：sync 新 model
func TestModelPriceUpsertSyncedNewModelRejectedAfterRawDeletion(t *testing.T) {
	ctx := context.Background()
	db, repo := openTestDB(t)

	initialPrices := map[string]model.ModelPrice{
		"model-a": {Prompt: 1.0, Completion: 2.0},
	}
	if err := repo.ReplaceAll(ctx, initialPrices); err != nil {
		t.Fatalf("initial ReplaceAll: %v", err)
	}

	markRawDeleted(t, db)

	syncCandidate := map[string]model.ModelPrice{
		"model-b": {Prompt: 3.0, Completion: 4.0},
	}
	result, err := repo.UpsertSynced(ctx, syncCandidate)
	if !errors.Is(err, modelprice.ErrStructureChangeAfterRawDeletion) {
		t.Fatalf("expected ErrStructureChangeAfterRawDeletion, got result=%+v err=%v", result, err)
	}

	persisted, err := repo.LoadAll(ctx)
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	if len(persisted) != 1 {
		t.Fatalf("expected only 1 model persisted after rollback, got %d", len(persisted))
	}
	if _, ok := persisted["model-a"]; !ok {
		t.Fatalf("expected model-a to remain persisted")
	}
	if _, ok := persisted["model-b"]; ok {
		t.Fatalf("model-b should not exist after rollback")
	}
}

// Test P1-10：sync context-tier structure change
func TestModelPriceUpsertSyncedContextTierStructureChangeRejectedAfterRawDeletion(t *testing.T) {
	ctx := context.Background()
	db, repo := openTestDB(t)

	initialPrices := map[string]model.ModelPrice{
		"model-a": {
			Prompt:     1.0,
			Completion: 2.0,
			ContextTiers: []model.ModelPriceContextTier{
				{ThresholdTokens: 200000, Prompt: 0.8, PromptConfigured: true},
			},
			ServiceTiers: []model.ModelPriceServiceTier{
				{Mode: "fast", ServiceTier: "priority", Prompt: 1.5, PromptConfigured: true},
			},
		},
	}
	if err := repo.ReplaceAll(ctx, initialPrices); err != nil {
		t.Fatalf("initial ReplaceAll: %v", err)
	}

	markRawDeleted(t, db)

	syncCandidate := map[string]model.ModelPrice{
		"model-a": {
			Prompt:     1.0,
			Completion: 2.0,
			ContextTiers: []model.ModelPriceContextTier{
				{ThresholdTokens: 300000, Prompt: 0.9, PromptConfigured: true},
			},
			ServiceTiers: []model.ModelPriceServiceTier{
				{Mode: "fast", ServiceTier: "priority", Prompt: 2.0, PromptConfigured: true},
			},
		},
	}
	result, err := repo.UpsertSynced(ctx, syncCandidate)
	if !errors.Is(err, modelprice.ErrStructureChangeAfterRawDeletion) {
		t.Fatalf("expected ErrStructureChangeAfterRawDeletion, got result=%+v err=%v", result, err)
	}

	persisted, err := repo.LoadAll(ctx)
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	priceA := persisted["model-a"]
	if len(priceA.ContextTiers) != 1 || priceA.ContextTiers[0].ThresholdTokens != 200000 {
		t.Fatalf("context tiers modified despite rollback: %+v", priceA.ContextTiers)
	}
	if len(priceA.ServiceTiers) != 1 || priceA.ServiceTiers[0].Prompt != 1.5 {
		t.Fatalf("service tiers modified despite rollback: %+v", priceA.ServiceTiers)
	}
}

// Case A: manual price + raw deletion + sync
func TestModelPriceUpsertSyncedManualPricePreservedWithRawDeletion(t *testing.T) {
	ctx := context.Background()
	db, repo := openTestDB(t)

	initialPrices := map[string]model.ModelPrice{
		"model-a": {
			Prompt:           10.0,
			Completion:       20.0,
			PromptConfigured: true,
			Source:           "manual",
		},
	}
	if err := repo.ReplaceAll(ctx, initialPrices); err != nil {
		t.Fatalf("initial ReplaceAll: %v", err)
	}

	markRawDeleted(t, db)

	// Sync contains model-a with different candidate prices
	syncCandidate := map[string]model.ModelPrice{
		"model-a": {Prompt: 5.0, Completion: 10.0, Source: "sync"},
	}
	result, err := repo.UpsertSynced(ctx, syncCandidate)
	if err != nil {
		t.Fatalf("UpsertSynced with manual price and raw deletion: %v", err)
	}
	if result.Imported != 0 {
		t.Fatalf("expected Imported == 0, got %d", result.Imported)
	}
	if len(result.Preserved) != 1 || result.Preserved[0] != "model-a" {
		t.Fatalf("expected Preserved == ['model-a'], got %+v", result.Preserved)
	}

	persisted, err := repo.LoadAll(ctx)
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	if persisted["model-a"].Prompt != 10.0 || persisted["model-a"].Completion != 20.0 || persisted["model-a"].Source != "manual" {
		t.Fatalf("manual price overwritten: %+v", persisted["model-a"])
	}
}

// Case B: manual price + raw deletion + new model (rejected and transaction rolled back)
func TestModelPriceUpsertSyncedManualPriceAndNewModelRejectedWithRawDeletion(t *testing.T) {
	ctx := context.Background()
	db, repo := openTestDB(t)

	initialPrices := map[string]model.ModelPrice{
		"model-a": {
			Prompt:           10.0,
			Completion:       20.0,
			PromptConfigured: true,
			Source:           "manual",
		},
	}
	if err := repo.ReplaceAll(ctx, initialPrices); err != nil {
		t.Fatalf("initial ReplaceAll: %v", err)
	}

	markRawDeleted(t, db)

	// Sync contains model-a (manual) and model-b (new)
	syncCandidate := map[string]model.ModelPrice{
		"model-a": {Prompt: 5.0, Completion: 10.0, Source: "sync"},
		"model-b": {Prompt: 3.0, Completion: 4.0, Source: "sync"},
	}
	result, err := repo.UpsertSynced(ctx, syncCandidate)
	if !errors.Is(err, modelprice.ErrStructureChangeAfterRawDeletion) {
		t.Fatalf("expected ErrStructureChangeAfterRawDeletion, got result=%+v err=%v", result, err)
	}

	persisted, err := repo.LoadAll(ctx)
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	if len(persisted) != 1 {
		t.Fatalf("expected 1 model persisted after rollback, got %d", len(persisted))
	}
	if persisted["model-a"].Prompt != 10.0 || persisted["model-a"].Completion != 20.0 || persisted["model-a"].Source != "manual" {
		t.Fatalf("manual price altered: %+v", persisted["model-a"])
	}
	if _, ok := persisted["model-b"]; ok {
		t.Fatalf("model-b should not exist after rollback")
	}
}


func TestModelPriceStructureChangeAllowedAfterRawDeletionWithRetainedProjection(t *testing.T) {
	ctx := context.Background()
	db, repo := openTestDB(t)

	if err := repo.ReplaceAll(ctx, map[string]model.ModelPrice{
		"model-a": {Prompt: 1.0, Completion: 2.0},
	}); err != nil {
		t.Fatalf("initial ReplaceAll: %v", err)
	}
	markRawDeletedWithRetainedProjection(t, db)

	if err := repo.ReplaceAll(ctx, map[string]model.ModelPrice{
		"model-a": {Prompt: 1.0, Completion: 2.0},
		"model-b": {Prompt: 3.0, Completion: 4.0},
	}); err != nil {
		t.Fatalf("structure change with retained projection: %v", err)
	}

	persisted, err := repo.LoadAll(ctx)
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	if _, ok := persisted["model-b"]; !ok {
		t.Fatalf("expected model-b to be persisted")
	}
}

func TestModelPriceUpsertSyncedStructureChangeAllowedAfterRawDeletionWithRetainedProjection(t *testing.T) {
	ctx := context.Background()
	db, repo := openTestDB(t)

	if err := repo.ReplaceAll(ctx, map[string]model.ModelPrice{
		"model-a": {Prompt: 1.0, Completion: 2.0},
	}); err != nil {
		t.Fatalf("initial ReplaceAll: %v", err)
	}
	markRawDeletedWithRetainedProjection(t, db)

	result, err := repo.UpsertSynced(ctx, map[string]model.ModelPrice{
		"model-b": {Prompt: 3.0, Completion: 4.0, Source: "sync"},
	})
	if err != nil {
		t.Fatalf("UpsertSynced with retained projection: %v", err)
	}
	if result.Imported != 1 {
		t.Fatalf("unexpected sync result: %+v", result)
	}
	persisted, err := repo.LoadAll(ctx)
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	if _, ok := persisted["model-b"]; !ok {
		t.Fatalf("expected model-b to be persisted")
	}
}


func TestModelPriceStructureChangePreservesRetainedVerifierSystemError(t *testing.T) {
	ctx := context.Background()
	db, repo := openTestDB(t)

	if err := repo.ReplaceAll(ctx, map[string]model.ModelPrice{
		"model-a": {Prompt: 1.0, Completion: 2.0},
	}); err != nil {
		t.Fatalf("initial ReplaceAll: %v", err)
	}
	markRawDeleted(t, db)
	if _, err := db.Exec(`drop table usage_monitoring_rollup_state`); err != nil {
		t.Fatalf("drop monitoring rollup state: %v", err)
	}

	err := repo.ReplaceAll(ctx, map[string]model.ModelPrice{
		"model-a": {Prompt: 1.0, Completion: 2.0},
		"model-b": {Prompt: 3.0, Completion: 4.0},
	})
	if err == nil {
		t.Fatal("expected retained verifier system error")
	}
	if errors.Is(err, modelprice.ErrStructureChangeAfterRawDeletion) {
		t.Fatalf("system error was misclassified as structure conflict: %v", err)
	}

	persisted, loadErr := repo.LoadAll(ctx)
	if loadErr != nil {
		t.Fatalf("LoadAll: %v", loadErr)
	}
	if len(persisted) != 1 {
		t.Fatalf("expected mutation rollback, got %d models", len(persisted))
	}
	if _, ok := persisted["model-b"]; ok {
		t.Fatal("model-b should not exist after verifier system error")
	}
}

func TestModelPriceUpsertSyncedPreservesRetainedVerifierSystemError(t *testing.T) {
	ctx := context.Background()
	db, repo := openTestDB(t)

	if err := repo.ReplaceAll(ctx, map[string]model.ModelPrice{
		"model-a": {Prompt: 1.0, Completion: 2.0},
	}); err != nil {
		t.Fatalf("initial ReplaceAll: %v", err)
	}
	markRawDeleted(t, db)
	if _, err := db.Exec(`drop table usage_monitoring_rollup_state`); err != nil {
		t.Fatalf("drop monitoring rollup state: %v", err)
	}

	result, err := repo.UpsertSynced(ctx, map[string]model.ModelPrice{
		"model-b": {Prompt: 3.0, Completion: 4.0, Source: "sync"},
	})
	if err == nil {
		t.Fatalf("expected retained verifier system error, got result=%+v", result)
	}
	if errors.Is(err, modelprice.ErrStructureChangeAfterRawDeletion) {
		t.Fatalf("system error was misclassified as structure conflict: %v", err)
	}

	persisted, loadErr := repo.LoadAll(ctx)
	if loadErr != nil {
		t.Fatalf("LoadAll: %v", loadErr)
	}
	if len(persisted) != 1 {
		t.Fatalf("expected sync rollback, got %d models", len(persisted))
	}
	if _, ok := persisted["model-b"]; ok {
		t.Fatal("model-b should not exist after verifier system error")
	}
}

func testEventHash(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return hex.EncodeToString(sum[:])
}

func openStoreTestFixture(t *testing.T) (context.Context, *store.Store, *sql.DB) {
	t.Helper()
	ctx := context.Background()
	cfg := testutil.NewConfig(t)
	st := testutil.NewStore(t, cfg)
	rawDB, err := sqliterepo.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	t.Cleanup(func() { _ = rawDB.Close() })
	return ctx, st, rawDB
}

func catchUpCorePricingAndStats(t *testing.T, ctx context.Context, st *store.Store) {
	t.Helper()
	if res, err := st.CatchUpUsageHourlyAggregate(ctx, 100, 10_000); err != nil || res.Pending {
		t.Fatalf("CatchUpUsageHourlyAggregate = %#v, %v", res, err)
	}
	if res, err := st.CatchUpUsagePricing(ctx, 100, 10_000); err != nil || res.Pending {
		t.Fatalf("CatchUpUsagePricing = %#v, %v", res, err)
	}
	if res, err := st.CatchUpUsageMonitoringStats(ctx, 100, 10_000); err != nil || res.Pending {
		t.Fatalf("CatchUpUsageMonitoringStats = %#v, %v", res, err)
	}
}

func archiveAndDeleteEventWithoutRetainedProjection(t *testing.T, rawDB *sql.DB, eventID int64, eventHash string, tsMS int64) {
	t.Helper()
	if _, err := rawDB.Exec(`pragma foreign_keys = off`); err != nil {
		t.Fatalf("disable foreign keys: %v", err)
	}
	if _, err := rawDB.Exec(`insert into usage_archive_event_refs(
		event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms, raw_deleted_at_ms
	) values(?, 'run-incomplete', 1, ?, ?, 11000, 12000)`, eventHash, eventID, tsMS); err != nil {
		t.Fatalf("insert archive ref: %v", err)
	}
	if _, err := rawDB.Exec(`delete from usage_events where id = ?`, eventID); err != nil {
		t.Fatalf("delete raw event %d: %v", eventID, err)
	}
	if _, err := rawDB.Exec(`delete from usage_monitoring_event_projection_v1 where event_id = ?`, eventID); err != nil {
		t.Fatalf("delete projection row %d: %v", eventID, err)
	}
}

func TestModelPriceUnusedStructuralChangesAllowedWithoutRetainedProjectionAndAdvanceInPlace(t *testing.T) {
	ctx, st, rawDB := openStoreTestFixture(t)
	initialPrices := map[string]model.ModelPrice{
		"model-a": {Prompt: 1.0, Completion: 2.0, PromptConfigured: true, CompletionConfigured: true},
		"unused-del": {
			Prompt:     3.0,
			Completion: 4.0,
			ContextTiers: []model.ModelPriceContextTier{
				{ThresholdTokens: 100_000, Prompt: 6.0, PromptConfigured: true},
			},
		},
		"unused-tier": {
			Prompt:     2.0,
			Completion: 3.0,
			ContextTiers: []model.ModelPriceContextTier{
				{ThresholdTokens: 64_000, Prompt: 4.0, PromptConfigured: true},
			},
		},
	}
	if err := st.ModelPrices.ReplaceAll(ctx, initialPrices); err != nil {
		t.Fatalf("initial ReplaceAll: %v", err)
	}
	if _, err := st.UsageEvents.InsertBatch(ctx, []usage.Event{
		{
			EventHash:      testEventHash("hash-used-model-a"),
			TimestampMS:    3_600_001,
			Timestamp:      "2026-01-01T01:00:00Z",
			Model:          "model-a",
			RequestedModel: "model-a",
			InputTokens:    1000,
			OutputTokens:   500,
			TotalTokens:    1500,
			CreatedAtMS:    3_600_001,
		},
	}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}
	catchUpCorePricingAndStats(t, ctx, st)
	archiveAndDeleteEventWithoutRetainedProjection(t, rawDB, 1, testEventHash("hash-used-model-a"), 3_600_001)

	// 1. ReplaceAll: add unused-new, delete unused-del, change context threshold on unused-tier.
	step1Prices := map[string]model.ModelPrice{
		"model-a": {Prompt: 1.0, Completion: 2.0, PromptConfigured: true, CompletionConfigured: true},
		"unused-tier": {
			Prompt:     2.0,
			Completion: 3.0,
			ContextTiers: []model.ModelPriceContextTier{
				{ThresholdTokens: 128_000, Prompt: 4.0, PromptConfigured: true},
			},
		},
		"unused-new": {Prompt: 5.0, Completion: 6.0},
	}
	if err := st.ModelPrices.ReplaceAll(ctx, step1Prices); err != nil {
		t.Fatalf("ReplaceAll unused changes after raw deletion: %v", err)
	}
	step1FullRev := usageidentity.PricingStructureRevision(model.ModelPriceStructureRevision(step1Prices))
	pricingState, err := st.UsagePricingState(ctx)
	if err != nil {
		t.Fatalf("UsagePricingState: %v", err)
	}
	statsState, err := st.UsageMonitoringState(ctx, usagemonitoring.StatsRollupName)
	if err != nil {
		t.Fatalf("UsageMonitoringState: %v", err)
	}
	if pricingState.Status != "ready" || pricingState.StructureRevision != step1FullRev || pricingState.CoverageEventID != 1 {
		t.Fatalf("pricingState = %#v, want ready at %q cov=1", pricingState, step1FullRev)
	}
	if statsState.Status != "ready" || statsState.StructureRevision != step1FullRev || statsState.CoverageEventID != 1 {
		t.Fatalf("statsState = %#v, want ready at %q cov=1", statsState, step1FullRev)
	}

	// 2. UpsertSynced: add another unused synced model while keeping model-a untouched.
	syncResult, err := st.ModelPrices.UpsertSynced(ctx, map[string]model.ModelPrice{
		"unused-synced": {Prompt: 7.0, Completion: 8.0, Source: "sync"},
	})
	if err != nil || syncResult.Imported != 1 {
		t.Fatalf("UpsertSynced unused model = %+v, %v", syncResult, err)
	}
	allPrices, err := st.ModelPrices.LoadAll(ctx)
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	step2FullRev := usageidentity.PricingStructureRevision(model.ModelPriceStructureRevision(allPrices))
	pricingState, _ = st.UsagePricingState(ctx)
	statsState, _ = st.UsageMonitoringState(ctx, usagemonitoring.StatsRollupName)
	if pricingState.Status != "ready" || pricingState.StructureRevision != step2FullRev || pricingState.CoverageEventID != 1 {
		t.Fatalf("pricingState after sync = %#v, want ready at %q cov=1", pricingState, step2FullRev)
	}
	if statsState.Status != "ready" || statsState.StructureRevision != step2FullRev || statsState.CoverageEventID != 1 {
		t.Fatalf("statsState after sync = %#v, want ready at %q cov=1", statsState, step2FullRev)
	}

	// 3. Empty-map ReplaceAll deleting the last unused model runs re-stamp before early commit.
	ctx2, st2, rawDB2 := openStoreTestFixture(t)
	if err := st2.ModelPrices.ReplaceAll(ctx2, map[string]model.ModelPrice{
		"only-unused": {Prompt: 1.0, Completion: 2.0},
	}); err != nil {
		t.Fatalf("ReplaceAll seed: %v", err)
	}
	if _, err := st2.UsageEvents.InsertBatch(ctx2, []usage.Event{
		{
			EventHash:      testEventHash("hash-unpriced-other"),
			TimestampMS:    3_600_001,
			Timestamp:      "2026-01-01T01:00:00Z",
			Model:          "some-other-model",
			RequestedModel: "some-other-model",
			InputTokens:    100,
			OutputTokens:   50,
			TotalTokens:    150,
			CreatedAtMS:    3_600_001,
		},
	}); err != nil {
		t.Fatalf("InsertBatch st2: %v", err)
	}
	catchUpCorePricingAndStats(t, ctx2, st2)
	archiveAndDeleteEventWithoutRetainedProjection(t, rawDB2, 1, testEventHash("hash-unpriced-other"), 3_600_001)
	if err := st2.ModelPrices.ReplaceAll(ctx2, map[string]model.ModelPrice{}); err != nil {
		t.Fatalf("ReplaceAll empty map deleting only unused model: %v", err)
	}
	emptyFullRev := usageidentity.PricingStructureRevision(model.ModelPriceStructureRevision(map[string]model.ModelPrice{}))
	pState2, _ := st2.UsagePricingState(ctx2)
	sState2, _ := st2.UsageMonitoringState(ctx2, usagemonitoring.StatsRollupName)
	if pState2.Status != "ready" || pState2.StructureRevision != emptyFullRev {
		t.Fatalf("pState2 = %#v, want ready at %q", pState2, emptyFullRev)
	}
	if sState2.Status != "ready" || sState2.StructureRevision != emptyFullRev {
		t.Fatalf("sState2 = %#v, want ready at %q", sState2, emptyFullRev)
	}

	t.Run("upsert synced preserves used manual model with conflicting tiers alongside unused model in state C", func(t *testing.T) {
		ctx3, st3, rawDB3 := openStoreTestFixture(t)
		manualPrices := map[string]model.ModelPrice{
			"model-a": {
				Prompt:           10.0,
				Completion:       20.0,
				PromptConfigured: true,
				Source:           "manual",
				ContextTiers: []model.ModelPriceContextTier{
					{ThresholdTokens: 50_000, Prompt: 15.0, PromptConfigured: true},
				},
			},
		}
		if err := st3.ModelPrices.ReplaceAll(ctx3, manualPrices); err != nil {
			t.Fatalf("ReplaceAll manual seed: %v", err)
		}
		if _, err := st3.UsageEvents.InsertBatch(ctx3, []usage.Event{
			{
				EventHash:      testEventHash("hash-manual-state-c"),
				TimestampMS:    3_600_001,
				Timestamp:      "2026-01-01T01:00:00Z",
				Model:          "model-a",
				RequestedModel: "model-a",
				InputTokens:    100,
				OutputTokens:   50,
				TotalTokens:    150,
				CreatedAtMS:    3_600_001,
			},
		}); err != nil {
			t.Fatalf("InsertBatch st3: %v", err)
		}
		catchUpCorePricingAndStats(t, ctx3, st3)
		archiveAndDeleteEventWithoutRetainedProjection(t, rawDB3, 1, testEventHash("hash-manual-state-c"), 3_600_001)

		syncRes, err := st3.ModelPrices.UpsertSynced(ctx3, map[string]model.ModelPrice{
			"model-a": {
				Prompt:     5.0,
				Completion: 10.0,
				Source:     "sync",
				ContextTiers: []model.ModelPriceContextTier{
					{ThresholdTokens: 200_000, Prompt: 9.0, PromptConfigured: true},
				},
			},
			"unused-synced": {Prompt: 3.0, Completion: 4.0, Source: "sync"},
		})
		if err != nil {
			t.Fatalf("UpsertSynced with used manual model and new unused model: %v", err)
		}
		if syncRes.Imported != 1 || !slices.Equal(syncRes.Preserved, []string{"model-a"}) {
			t.Fatalf("unexpected syncRes = %+v", syncRes)
		}
		persisted, err := st3.ModelPrices.LoadAll(ctx3)
		if err != nil {
			t.Fatalf("LoadAll: %v", err)
		}
		manualAfter := persisted["model-a"]
		if manualAfter.Prompt != 10.0 || manualAfter.Completion != 20.0 || manualAfter.Source != "manual" ||
			len(manualAfter.ContextTiers) != 1 || manualAfter.ContextTiers[0].ThresholdTokens != 50_000 {
			t.Fatalf("manual model altered: %+v", manualAfter)
		}
		if _, ok := persisted["unused-synced"]; !ok {
			t.Fatal("expected unused-synced to be imported")
		}
		wantRev := usageidentity.PricingStructureRevision(model.ModelPriceStructureRevision(persisted))
		pState3, _ := st3.UsagePricingState(ctx3)
		sState3, _ := st3.UsageMonitoringState(ctx3, usagemonitoring.StatsRollupName)
		if pState3.Status != "ready" || pState3.StructureRevision != wantRev || pState3.CoverageEventID != 1 {
			t.Fatalf("pState3 = %#v, want ready at %q cov=1", pState3, wantRev)
		}
		if sState3.Status != "ready" || sState3.StructureRevision != wantRev || sState3.CoverageEventID != 1 {
			t.Fatalf("sState3 = %#v, want ready at %q cov=1", sState3, wantRev)
		}
	})
}

func TestModelPriceUsedModelRejectedWithoutRetainedProjectionAcrossAllLookupPaths(t *testing.T) {
	cases := []struct {
		name           string
		initialPrices  map[string]model.ModelPrice
		archivedEvents []usage.Event
		liveEvents     []usage.Event
		mutateDB       func(t *testing.T, db *sql.DB)
		candidate      map[string]model.ModelPrice
	}{
		{
			name:          "usage_hourly_aggregate_v1 model match",
			initialPrices: map[string]model.ModelPrice{"other": {Prompt: 1}},
			archivedEvents: []usage.Event{{
				EventHash: testEventHash("ev-agg-model"), TimestampMS: 3_600_001, Timestamp: "2026-01-01T01:00:00Z",
				Model: "used-agg", RequestedModel: "used-agg", InputTokens: 10, OutputTokens: 5, TotalTokens: 15, CreatedAtMS: 3_600_001,
			}},
			candidate: map[string]model.ModelPrice{"other": {Prompt: 1}, "used-agg": {Prompt: 2}},
		},
		{
			name:          "usage_hourly_aggregate_v1 billing_model match",
			initialPrices: map[string]model.ModelPrice{"other": {Prompt: 1}},
			archivedEvents: []usage.Event{{
				EventHash: testEventHash("ev-agg-billing"), TimestampMS: 3_600_001, Timestamp: "2026-01-01T01:00:00Z",
				Model: "display-m", RequestedModel: "display-m", ResolvedModel: "used-billing",
				InputTokens: 10, OutputTokens: 5, TotalTokens: 15, CreatedAtMS: 3_600_001,
			}},
			candidate: map[string]model.ModelPrice{"other": {Prompt: 1}, "used-billing": {Prompt: 2}},
		},
		{
			name:          "usage_pricing_hourly_rollups_v1 pricing_model match",
			initialPrices: map[string]model.ModelPrice{"other": {Prompt: 1}, "used-pricing": {Prompt: 2}},
			archivedEvents: []usage.Event{{
				EventHash: testEventHash("ev-pricing-col"), TimestampMS: 3_600_001, Timestamp: "2026-01-01T01:00:00Z",
				Model: "used-pricing", RequestedModel: "used-pricing",
				InputTokens: 10, OutputTokens: 5, TotalTokens: 15, CreatedAtMS: 3_600_001,
			}},
			mutateDB: func(t *testing.T, db *sql.DB) {
				t.Helper()
				// Simulate synthetic pricing_model match even if model/billing_model differed.
				if _, err := db.Exec(`update usage_hourly_aggregate_v1 set model = 'masked', billing_model = 'masked'`); err != nil {
					t.Fatalf("mask aggregate: %v", err)
				}
				if _, err := db.Exec(`update usage_pricing_hourly_rollups_v1 set model = 'masked', billing_model = 'masked'`); err != nil {
					t.Fatalf("mask pricing rollup: %v", err)
				}
			},
			candidate: map[string]model.ModelPrice{"other": {Prompt: 1}},
		},
		{
			name:          "AnalyticsModel closure match adding gpt-5.4(high) when deleted history has gpt-5.4",
			initialPrices: map[string]model.ModelPrice{"other": {Prompt: 1}},
			archivedEvents: []usage.Event{{
				EventHash: testEventHash("ev-closure-hist"), TimestampMS: 3_600_001, Timestamp: "2026-01-01T01:00:00Z",
				Model: "gpt-5.4", RequestedModel: "gpt-5.4",
				InputTokens: 10, OutputTokens: 5, TotalTokens: 15, CreatedAtMS: 3_600_001,
			}},
			candidate: map[string]model.ModelPrice{"other": {Prompt: 1}, "gpt-5.4(high)": {Prompt: 3}},
		},
		{
			name:          "live usage_events requested_model gpt-5.4(high) rejects adding gpt-5.4 via R2",
			initialPrices: map[string]model.ModelPrice{"other": {Prompt: 1}},
			archivedEvents: []usage.Event{{
				EventHash: testEventHash("ev-arch-base"), TimestampMS: 3_600_001, Timestamp: "2026-01-01T01:00:00Z",
				Model: "other", RequestedModel: "other",
				InputTokens: 10, OutputTokens: 5, TotalTokens: 15, CreatedAtMS: 3_600_001,
			}},
			liveEvents: []usage.Event{{
				EventHash: testEventHash("ev-live-r2"), TimestampMS: 3_600_002, Timestamp: "2026-01-01T01:00:01Z",
				Model: "display-only", RequestedModel: "gpt-5.4(high)",
				InputTokens: 10, OutputTokens: 5, TotalTokens: 15, CreatedAtMS: 3_600_002,
			}},
			candidate: map[string]model.ModelPrice{"other": {Prompt: 1}, "gpt-5.4": {Prompt: 3}},
		},
		{
			name:          "live usage_events resolved_model rejects adding alias via R1",
			initialPrices: map[string]model.ModelPrice{"other": {Prompt: 1}},
			archivedEvents: []usage.Event{{
				EventHash: testEventHash("ev-arch-base-2"), TimestampMS: 3_600_001, Timestamp: "2026-01-01T01:00:00Z",
				Model: "other", RequestedModel: "other",
				InputTokens: 10, OutputTokens: 5, TotalTokens: 15, CreatedAtMS: 3_600_001,
			}},
			liveEvents: []usage.Event{{
				EventHash: testEventHash("ev-live-r1"), TimestampMS: 3_600_002, Timestamp: "2026-01-01T01:00:01Z",
				Model: "other", RequestedModel: "other", ResolvedModel: "alias-in-live",
				InputTokens: 10, OutputTokens: 5, TotalTokens: 15, CreatedAtMS: 3_600_002,
			}},
			candidate: map[string]model.ModelPrice{"other": {Prompt: 1}, "alias-in-live": {Prompt: 3}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, st, rawDB := openStoreTestFixture(t)
			if err := st.ModelPrices.ReplaceAll(ctx, tc.initialPrices); err != nil {
				t.Fatalf("initial ReplaceAll: %v", err)
			}
			if _, err := st.UsageEvents.InsertBatch(ctx, tc.archivedEvents); err != nil {
				t.Fatalf("InsertBatch archived: %v", err)
			}
			catchUpCorePricingAndStats(t, ctx, st)
			archiveAndDeleteEventWithoutRetainedProjection(t, rawDB, 1, tc.archivedEvents[0].EventHash, tc.archivedEvents[0].TimestampMS)

			if len(tc.liveEvents) > 0 {
				if _, err := st.UsageEvents.InsertBatch(ctx, tc.liveEvents); err != nil {
					t.Fatalf("InsertBatch live: %v", err)
				}
			}
			if tc.mutateDB != nil {
				tc.mutateDB(t, rawDB)
			}

			err := st.ModelPrices.ReplaceAll(ctx, tc.candidate)
			if !errors.Is(err, modelprice.ErrStructureChangeAfterRawDeletion) {
				t.Fatalf("expected ErrStructureChangeAfterRawDeletion, got %v", err)
			}
		})
	}
}

func TestModelPriceUnusedChangeSkipsRebuildAndPricesFutureEvents(t *testing.T) {
	for _, retainedMode := range []bool{false, true} {
		name := "raw-intact"
		if retainedMode {
			name = "retained-projection-complete"
		}
		t.Run(name, func(t *testing.T) {
			ctx, st, rawDB := openStoreTestFixture(t)
			initialPrices := map[string]model.ModelPrice{
				"model-a": {
					Prompt: 2.0, Completion: 4.0,
					PromptConfigured: true, CompletionConfigured: true,
				},
			}
			if err := st.ModelPrices.ReplaceAll(ctx, initialPrices); err != nil {
				t.Fatalf("initial ReplaceAll: %v", err)
			}
			if _, err := st.UsageEvents.InsertBatch(ctx, []usage.Event{
				{
					EventHash:        testEventHash("ev-a-1"),
					TimestampMS:      3_600_001,
					Timestamp:        "2026-01-01T01:00:00Z",
					Provider:         "codex",
					AuthFileSnapshot: "auth-a.json",
					AuthIndex:        "idx-a",
					Model:            "model-a",
					RequestedModel:   "model-a",
					InputTokens:      1_000_000,
					OutputTokens:     500_000,
					TotalTokens:      1_500_000,
					CreatedAtMS:      3_600_001,
				},
			}); err != nil {
				t.Fatalf("InsertBatch model-a: %v", err)
			}
			catchUpCorePricingAndStats(t, ctx, st)
			if retainedMode {
				if res, err := st.CatchUpUsageMonitoringProjection(ctx, 100, 10_000); err != nil || res.Pending || res.CoverageEventID != 1 {
					t.Fatalf("CatchUpUsageMonitoringProjection = %#v, %v", res, err)
				}
				if _, err := rawDB.Exec(`pragma foreign_keys = off`); err != nil {
					t.Fatalf("disable foreign keys: %v", err)
				}
				if _, err := rawDB.Exec(`insert into usage_archive_event_refs(
					event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms, raw_deleted_at_ms
				) values(?, 'run-ret', 1, 1, 3600001, 11000, 12000)`, testEventHash("ev-a-1")); err != nil {
					t.Fatalf("insert archive ref: %v", err)
				}
				if _, err := rawDB.Exec(`delete from usage_events where id = 1`); err != nil {
					t.Fatalf("delete raw event 1: %v", err)
				}
			}

			// Seed stale rows at target revision (simulating a previously-added-and-removed model)
			// to prove re-stamp cleans stale rows without hitting UNIQUE constraint failure.
			pricesWithB := map[string]model.ModelPrice{
				"model-a": initialPrices["model-a"],
				"model-b": {
					Prompt: 10.0, Completion: 20.0,
					PromptConfigured: true, CompletionConfigured: true,
					ContextTiers: []model.ModelPriceContextTier{
						{ThresholdTokens: 100_000, Prompt: 30.0, Completion: 40.0, PromptConfigured: true, CompletionConfigured: true},
					},
				},
			}
			revWithB := usageidentity.PricingStructureRevision(model.ModelPriceStructureRevision(pricesWithB))
			for _, stmt := range []string{
				`insert into usage_pricing_hourly_rollups_v1(
					structure_revision, bucket_ms, model, billing_model, pricing_model,
					service_tier, context_threshold_tokens, failed, calls, updated_at_ms
				) select ?, bucket_ms, model, billing_model, pricing_model,
					service_tier, context_threshold_tokens, failed, 99, updated_at_ms
					from usage_pricing_hourly_rollups_v1`,
				`insert into usage_pricing_account_rollups_v1(
					structure_revision, account_key, model, billing_model, pricing_model,
					service_tier, context_threshold_tokens, calls, first_seen_ms, last_seen_ms, updated_at_ms
				) select ?, account_key, model, billing_model, pricing_model,
					service_tier, context_threshold_tokens, 99, first_seen_ms, last_seen_ms, updated_at_ms
					from usage_pricing_account_rollups_v1`,
				`insert into usage_monitoring_account_daily_rollups_v1(
					structure_revision, bucket_ms, account_snapshot, auth_label_snapshot, provider,
					auth_provider_snapshot, auth_account_id_snapshot, auth_index, source, source_hash,
					auth_file_snapshot, api_key_hash, executor_type, model, billing_model, pricing_model,
					service_tier, context_threshold_tokens, failed, calls, last_seen_ms, updated_at_ms
				) select ?, bucket_ms, account_snapshot, auth_label_snapshot, provider,
					auth_provider_snapshot, auth_account_id_snapshot, auth_index, source, source_hash,
					auth_file_snapshot, api_key_hash, executor_type, model, billing_model, pricing_model,
					service_tier, context_threshold_tokens, failed, 99, last_seen_ms, updated_at_ms
					from usage_monitoring_account_daily_rollups_v1`,
				`insert into usage_monitoring_api_key_daily_rollups_v1(
					structure_revision, bucket_ms, api_key_hash, account_snapshot, auth_label_snapshot,
					provider, auth_provider_snapshot, auth_account_id_snapshot, auth_index, source,
					source_hash, auth_file_snapshot, executor_type, model, billing_model, pricing_model,
					service_tier, context_threshold_tokens, failed, calls, last_seen_ms, updated_at_ms
				) select ?, bucket_ms, api_key_hash, account_snapshot, auth_label_snapshot,
					provider, auth_provider_snapshot, auth_account_id_snapshot, auth_index, source,
					source_hash, auth_file_snapshot, executor_type, model, billing_model, pricing_model,
					service_tier, context_threshold_tokens, failed, 99, last_seen_ms, updated_at_ms
					from usage_monitoring_api_key_daily_rollups_v1`,
			} {
				if _, err := rawDB.Exec(stmt, revWithB); err != nil {
					t.Fatalf("seed stale target rev row (%s): %v", stmt, err)
				}
			}

			// Add unused model-b via ReplaceAll.
			if err := st.ModelPrices.ReplaceAll(ctx, pricesWithB); err != nil {
				t.Fatalf("ReplaceAll add unused model-b: %v", err)
			}
			pState, _ := st.UsagePricingState(ctx)
			sState, _ := st.UsageMonitoringState(ctx, usagemonitoring.StatsRollupName)
			if pState.Status != "ready" || pState.StructureRevision != revWithB || pState.CoverageEventID != 1 {
				t.Fatalf("after ReplaceAll pricingState = %#v, want ready rev=%q cov=1", pState, revWithB)
			}
			if sState.Status != "ready" || sState.StructureRevision != revWithB || sState.CoverageEventID != 1 {
				t.Fatalf("after ReplaceAll statsState = %#v, want ready rev=%q cov=1", sState, revWithB)
			}

			// CatchUpUsagePricing and CatchUpUsageMonitoringStats must be complete no-ops (0 rebuilds).
			pCatch, err := st.CatchUpUsagePricing(ctx, 100, 20_000)
			if err != nil {
				t.Fatalf("CatchUpUsagePricing no-op: %v", err)
			}
			if pCatch.Processed != 0 || pCatch.Rebuilt || pCatch.Pending {
				t.Fatalf("expected 0 processed and no rebuild for pricing, got %#v", pCatch)
			}
			sCatch, err := st.CatchUpUsageMonitoringStats(ctx, 100, 20_000)
			if err != nil {
				t.Fatalf("CatchUpUsageMonitoringStats no-op: %v", err)
			}
			if sCatch.Processed != 0 || sCatch.Rebuilt || sCatch.Pending {
				t.Fatalf("expected 0 processed and no rebuild for stats, got %#v", sCatch)
			}

			// Add another unused model-c via UpsertSynced -> also skips rebuild.
			syncRes, err := st.ModelPrices.UpsertSynced(ctx, map[string]model.ModelPrice{
				"model-c": {Prompt: 1.5, Completion: 3.0, Source: "sync"},
			})
			if err != nil || syncRes.Imported != 1 {
				t.Fatalf("UpsertSynced model-c = %+v, %v", syncRes, err)
			}
			pricesAfterC, err := st.ModelPrices.LoadAll(ctx)
			if err != nil {
				t.Fatalf("LoadAll: %v", err)
			}
			revWithC := usageidentity.PricingStructureRevision(model.ModelPriceStructureRevision(pricesAfterC))
			pCatch2, err := st.CatchUpUsagePricing(ctx, 100, 30_000)
			if err != nil || pCatch2.Processed != 0 || pCatch2.Rebuilt || pCatch2.Pending {
				t.Fatalf("CatchUpUsagePricing after sync = %#v, %v", pCatch2, err)
			}
			sCatch2, err := st.CatchUpUsageMonitoringStats(ctx, 100, 30_000)
			if err != nil || sCatch2.Processed != 0 || sCatch2.Rebuilt || sCatch2.Pending {
				t.Fatalf("CatchUpUsageMonitoringStats after sync = %#v, %v", sCatch2, err)
			}
			pState, _ = st.UsagePricingState(ctx)
			sState, _ = st.UsageMonitoringState(ctx, usagemonitoring.StatsRollupName)
			if pState.StructureRevision != revWithC || sState.StructureRevision != revWithC {
				t.Fatalf("revisions mismatch: pricing=%q stats=%q want=%q", pState.StructureRevision, sState.StructureRevision, revWithC)
			}

			// Insert a new event for model-b (above context tier 100_000 -> uses tier rates 30/40)
			// and catch up incrementally -> must price model-b accurately in LoadUsageHourlyPricingSnapshot.
			if _, err := st.UsageEvents.InsertBatch(ctx, []usage.Event{
				{
					EventHash:        testEventHash("ev-b-2"),
					TimestampMS:      7_200_001,
					Timestamp:        "2026-01-01T02:00:00Z",
					Provider:         "codex",
					AuthFileSnapshot: "auth-a.json",
					AuthIndex:        "idx-a",
					Model:            "model-b",
					RequestedModel:   "model-b",
					InputTokens:      200_000, // > 100_000 threshold -> tier rate $30/1M
					OutputTokens:     100_000, // tier rate $40/1M
					TotalTokens:      300_000,
					CreatedAtMS:      7_200_001,
				},
			}); err != nil {
				t.Fatalf("InsertBatch model-b: %v", err)
			}
			catchUpCorePricingAndStats(t, ctx, st)

			snap, err := st.LoadUsageHourlyPricingSnapshot(
				ctx,
				store.UsageHourlyAggregateFilter{FromMS: 3_600_000, ToMS: 10_800_000, IncludeFailed: true},
				store.UsagePricingHourlyFilter{FromMS: 3_600_000, ToMS: 10_800_000, IncludeFailed: true},
			)
			if err != nil {
				t.Fatalf("LoadUsageHourlyPricingSnapshot: %v", err)
			}
			if !snap.AggregateAvailable || !snap.PricingAvailable || len(snap.PricingRows) != 2 {
				t.Fatalf("unexpected snapshot: %#v", snap)
			}
			// model-a: 1M * $2 + 0.5M * $4 = $4.0
			// model-b (tier 100k): 0.2M * $30 + 0.1M * $40 = $6.0 + $4.0 = $10.0
			var totalCost float64
			for _, row := range snap.PricingRows {
				price, ok := snap.Prices[row.PricingModel]
				if !ok {
					t.Fatalf("missing price for %q", row.PricingModel)
				}
				effectivePrice, _ := model.ModelPriceForContext(price, row.ContextThresholdTokens+1)
				if row.ContextThresholdTokens == model.ModelPriceBaseContextThreshold {
					effectivePrice = price
				} else if tiered, ok := model.ModelPriceForContextThreshold(price, row.ContextThresholdTokens); ok {
					effectivePrice = tiered
				}
				totalCost += float64(row.InputTokens)/1_000_000*effectivePrice.Prompt +
					float64(row.OutputTokens)/1_000_000*effectivePrice.Completion
			}
			if math.Abs(totalCost-14.0) > 1e-9 {
				t.Fatalf("totalCost = %v, want 14.0 (rows=%#v)", totalCost, snap.PricingRows)
			}
		})
	}
}


// #1352: both real repository mutations must persist a structural price change
// even when the optional zero-usage proof cannot exhaust intact raw history.
func TestModelPriceStateABudgetFallbackSavesAndRebuilds(t *testing.T) {
	for _, sync := range []bool{false, true} {
		name := "replace-unused"
		if sync {
			name = "sync-tail-match"
		}
		t.Run(name, func(t *testing.T) {
			ctx, st, rawDB := openStoreTestFixture(t)
			initial := map[string]model.ModelPrice{
				"model-a": {Prompt: 1, Completion: 2},
			}
			if err := st.ModelPrices.ReplaceAll(ctx, initial); err != nil {
				t.Fatal(err)
			}
			// Use the migrated product schema and put the matching model
			// beyond the candidate State A proof budget in the sync case.
			tail := "model-a"
			if sync {
				tail = "target"
			}
			if _, err := rawDB.Exec(`with recursive seq(n) as (
				select 1 union all select n+1 from seq where n<1025
			) insert into usage_events(id, event_hash, timestamp_ms, timestamp,
				model, requested_model, input_tokens, output_tokens, total_tokens, created_at_ms)
			select n, printf('%064x',n), 3600001, '2026-01-01T01:00:00Z',
				case when n=1025 then ? else 'model-a' end,
				case when n=1025 then ? else 'model-a' end,
				100, 50, 150, 3600001 from seq`, tail, tail); err != nil {
				t.Fatal(err)
			}
			catchUp := func(now int64) {
				t.Helper()
				for i := 0; i < 10; i++ {
					p, err := st.CatchUpUsagePricing(ctx, 2048, now+int64(i))
					if err != nil {
						t.Fatal(err)
					}
					s, err := st.CatchUpUsageMonitoringStats(ctx, 2048, now+int64(i))
					if err != nil {
						t.Fatal(err)
					}
					if !p.Pending && !s.Pending {
						return
					}
				}
				t.Fatal("pricing/stats failed to finish bounded fixture")
			}
			catchUp(10_000)
			before := usageidentity.PricingStructureRevision(model.ModelPriceStructureRevision(initial))
			newPrice := model.ModelPrice{Prompt: 3, Completion: 4, Source: "sync"}
			if sync {
				result, err := st.ModelPrices.UpsertSynced(ctx, map[string]model.ModelPrice{"target": newPrice})
				if err != nil || result.Imported != 1 {
					t.Fatalf("sync result=%+v err=%v", result, err)
				}
			} else {
				initial["target"] = newPrice
				if err := st.ModelPrices.ReplaceAll(ctx, initial); err != nil {
					t.Fatal(err)
				}
			}
			prices, err := st.ModelPrices.LoadAll(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := prices["target"]; !ok {
				t.Fatal("price not persisted")
			}
			after := usageidentity.PricingStructureRevision(model.ModelPriceStructureRevision(prices))
			if after == before {
				t.Fatal("expected structural revision change")
			}
			pState, err := st.UsagePricingState(ctx)
			if err != nil {
				t.Fatal(err)
			}
			sState, err := st.UsageMonitoringState(ctx, usagemonitoring.StatsRollupName)
			if err != nil {
				t.Fatal(err)
			}
			if pState.StructureRevision != before || sState.StructureRevision != before {
				t.Fatalf("fallback partially restamped pricing=%q stats=%q", pState.StructureRevision, sState.StructureRevision)
			}
			catchUp(20_000)
			pState, err = st.UsagePricingState(ctx)
			if err != nil {
				t.Fatal(err)
			}
			sState, err = st.UsageMonitoringState(ctx, usagemonitoring.StatsRollupName)
			if err != nil {
				t.Fatal(err)
			}
			if pState.StructureRevision != after || sState.StructureRevision != after ||
				pState.Status != "ready" || sState.Status != "ready" ||
				pState.CoverageEventID != 1025 || sState.CoverageEventID != 1025 {
				t.Fatalf("rebuilt states pricing=%+v stats=%+v", pState, sState)
			}
			var calls, tokens, targetCalls int64
			if err := rawDB.QueryRow(`select coalesce(sum(calls),0), coalesce(sum(total_tokens),0),
				coalesce(sum(case when pricing_model='target' then calls else 0 end),0)
				from usage_pricing_hourly_rollups_v1 where structure_revision=?`, after).Scan(&calls, &tokens, &targetCalls); err != nil {
				t.Fatal(err)
			}
			var wantTarget int64
			if sync {
				wantTarget = 1
			}
			if calls != 1025 || tokens != 1025*150 || targetCalls != wantTarget {
				t.Fatalf("rebuilt calls=%d tokens=%d target=%d, want 1025/%d/%d", calls, tokens, targetCalls, 1025*150, wantTarget)
			}
		})
	}
}

func TestExplicitZeroModelPricesPersistAcrossSaveLoadAndJSONRoundTrip(t *testing.T) {
	ctx := context.Background()
	_, repo := openTestDB(t)
	input := map[string]model.ModelPrice{
		"zero-cache-read": {
			Prompt:                  10,
			Completion:              20,
			Cache:                   0,
			CacheRead:               0,
			CacheCreation:           0,
			PromptConfigured:        true,
			CompletionConfigured:    true,
			CacheReadConfigured:     true,
			CacheCreationConfigured: false,
			ContextTiers: []model.ModelPriceContextTier{
				{
					ThresholdTokens:         200_000,
					Prompt:                  8,
					Cache:                   0,
					CacheRead:               0,
					PromptConfigured:        true,
					CacheConfigured:         true,
					CacheReadConfigured:     true,
					CompletionConfigured:    false,
					CacheCreationConfigured: false,
				},
			},
			ServiceTiers: []model.ModelPriceServiceTier{
				{
					Mode:                    "fast",
					ServiceTier:             "priority",
					Prompt:                  0,
					Completion:              15,
					Cache:                   0,
					PromptConfigured:        true,
					CompletionConfigured:    true,
					CacheConfigured:         true,
					CacheReadConfigured:     false,
					CacheCreationConfigured: false,
				},
			},
		},
		"free-all": {
			Prompt:                  0,
			Completion:              0,
			CacheRead:               0,
			CacheCreation:           0,
			PromptConfigured:        true,
			CompletionConfigured:    true,
			CacheReadConfigured:     true,
			CacheCreationConfigured: true,
		},
	}

	if err := repo.ReplaceAll(ctx, input); err != nil {
		t.Fatalf("ReplaceAll: %v", err)
	}
	loaded, err := repo.LoadAll(ctx)
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}

	// Simulate API JSON round-trip after SQLite reload.
	wire, err := json.Marshal(loaded)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var decoded map[string]model.ModelPrice
	if err := json.Unmarshal(wire, &decoded); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}

	zcr := decoded["zero-cache-read"]
	if !zcr.PromptConfigured || zcr.Prompt != 10 {
		t.Fatalf("zero-cache-read prompt = (%v, %v), want (10, true)", zcr.Prompt, zcr.PromptConfigured)
	}
	if !zcr.CacheReadConfigured || zcr.CacheRead != 0 {
		t.Fatalf("zero-cache-read cacheRead = (%v, %v), want (0, true)", zcr.CacheRead, zcr.CacheReadConfigured)
	}
	if zcr.CacheCreationConfigured {
		t.Fatalf("zero-cache-read cacheCreationConfigured = true, want false")
	}
	if len(zcr.ContextTiers) != 1 || !zcr.ContextTiers[0].CacheConfigured || !zcr.ContextTiers[0].CacheReadConfigured {
		t.Fatalf("zero-cache-read context tier flags lost: %+v", zcr.ContextTiers)
	}
	if len(zcr.ServiceTiers) != 1 || !zcr.ServiceTiers[0].PromptConfigured || zcr.ServiceTiers[0].Prompt != 0 || !zcr.ServiceTiers[0].CacheConfigured {
		t.Fatalf("zero-cache-read service tier flags lost: %+v", zcr.ServiceTiers)
	}

	freeAll := decoded["free-all"]
	if !freeAll.PromptConfigured || !freeAll.CompletionConfigured || !freeAll.CacheReadConfigured || !freeAll.CacheCreationConfigured {
		t.Fatalf("free-all explicit zero flags lost: %+v", freeAll)
	}

	// Verify evaluated costs match identically before save and after SQLite + JSON reload.
	tokensCacheRead := pricing.ModelTokens{InputTokens: 1_000_000, CacheReadTokens: 1_000_000}
	beforeZCR := pricing.EvaluateCostForModel("zero-cache-read", tokensCacheRead, input)
	afterZCR := pricing.EvaluateCostForModel("zero-cache-read", tokensCacheRead, decoded)
	if beforeZCR.Cost != 0 || afterZCR.Cost != 0 || beforeZCR.Status != pricing.CostStatusConfiguredZero || afterZCR.Status != pricing.CostStatusConfiguredZero {
		t.Fatalf("zero-cache-read eval drift: before=%+v after=%+v", beforeZCR, afterZCR)
	}

	tokensTierCache := pricing.ModelTokens{InputTokens: 1_000_000, CachedTokens: 1_000_000}
	beforeTier := pricing.EvaluateCostForModelWithServiceTier("zero-cache-read", "priority", tokensTierCache, input)
	afterTier := pricing.EvaluateCostForModelWithServiceTier("zero-cache-read", "priority", tokensTierCache, decoded)
	if beforeTier.Cost != 0 || afterTier.Cost != 0 || beforeTier.Status != pricing.CostStatusConfiguredZero || afterTier.Status != pricing.CostStatusConfiguredZero {
		t.Fatalf("service-tier explicit zero cache eval drift: before=%+v after=%+v", beforeTier, afterTier)
	}

	// Base CacheConfigured is not part of the JSON wire contract (no DB column in Stage 1).
	var rawBase model.ModelPrice
	if err := json.Unmarshal([]byte(`{"prompt":10,"promptConfigured":true,"cache":0,"cacheConfigured":true}`), &rawBase); err != nil {
		t.Fatalf("unmarshal base cacheConfigured: %v", err)
	}
	if rawBase.CacheConfigured {
		t.Fatalf("base wire JSON must not set unpersisted CacheConfigured=true")
	}
}
