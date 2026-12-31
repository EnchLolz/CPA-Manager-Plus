package upgradebackfill

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	_ "modernc.org/sqlite"
)

func openMigratedDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "manager.sqlite"))
	if err != nil {
		t.Fatalf("open migrated sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func sampleBackfillRecord() model.UpgradeHistoricalBackfill {
	return model.UpgradeHistoricalBackfill{
		Status:               model.UpgradeBackfillStatusPending,
		SourcePath:           "/legacy/usage.sqlite",
		SourceDBSHA256:       "1111111111111111111111111111111111111111111111111111111111111111",
		SourceFingerprint:    "2222222222222222222222222222222222222222222222222222222222222222",
		HotWindowMS:          7 * 24 * 60 * 60 * 1000,
		HotCutoffTimestampMS: 1_700_000_000_000,
		SourceMinEventID:     1,
		SourceMaxEventID:     1000,
		CursorSourceEventID:  0,
		TotalSourceEvents:    1000,
		HotCopiedEvents:      250,
		UpdatedAtMS:          10_000,
	}
}

func TestGetAndIsPendingWhenTableAbsentOrEmpty(t *testing.T) {
	ctx := context.Background()

	// Legacy/pre-migration database without upgrade_historical_backfill table.
	rawDB, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "legacy.sqlite"))
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	defer func() { _ = rawDB.Close() }()
	if _, err := rawDB.Exec(`create table settings (key text primary key, value text not null)`); err != nil {
		t.Fatalf("seed legacy table: %v", err)
	}

	repo := New(rawDB)
	rec, found, err := repo.Get(ctx)
	if err != nil || found || rec.Status != "" {
		t.Fatalf("missing table Get = (%+v, %t, %v), want (zero, false, nil)", rec, found, err)
	}
	pending, err := repo.IsPending(ctx)
	if err != nil || pending {
		t.Fatalf("missing table IsPending = (%t, %v), want (false, nil)", pending, err)
	}

	// Migrated database with empty table.
	db := openMigratedDB(t)
	migratedRepo := New(db)
	rec, found, err = migratedRepo.Get(ctx)
	if err != nil || found {
		t.Fatalf("empty table Get = (%+v, %t, %v), want (zero, false, nil)", rec, found, err)
	}
	pending, err = migratedRepo.IsPending(ctx)
	if err != nil || pending {
		t.Fatalf("empty table IsPending = (%t, %v), want (false, nil)", pending, err)
	}
}

func TestInitAdvanceBatchAndLifecycleTransitions(t *testing.T) {
	ctx := context.Background()
	db := openMigratedDB(t)
	repo := New(db)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin init tx: %v", err)
	}
	initRec := sampleBackfillRecord()
	if err := repo.InitTx(ctx, tx, initRec); err != nil {
		_ = tx.Rollback()
		t.Fatalf("InitTx: %v", err)
	}
	// Verify GetTx & IsPendingTx inside the same transaction before commit.
	gotTx, foundTx, err := repo.GetTx(ctx, tx)
	if err != nil || !foundTx || gotTx.Status != model.UpgradeBackfillStatusPending {
		_ = tx.Rollback()
		t.Fatalf("GetTx inside init tx = (%+v, %t, %v)", gotTx, foundTx, err)
	}
	pendingTx, err := IsPendingTx(ctx, tx)
	if err != nil || !pendingTx {
		_ = tx.Rollback()
		t.Fatalf("IsPendingTx inside init tx = (%t, %v), want (true, nil)", pendingTx, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit init tx: %v", err)
	}

	// MarkPaused with transient error increments failed_attempts.
	if err := repo.MarkPaused(ctx, "source mount unavailable", 11_000); err != nil {
		t.Fatalf("MarkPaused with error: %v", err)
	}
	got, found, err := repo.Get(ctx)
	if err != nil || !found {
		t.Fatalf("Get after MarkPaused: found=%t err=%v", found, err)
	}
	if got.Status != model.UpgradeBackfillStatusPaused || got.FailedAttempts != 1 || got.LastError != "source mount unavailable" || got.UpdatedAtMS != 11_000 {
		t.Fatalf("unexpected row after MarkPaused: %+v", got)
	}

	// MarkPaused without error preserves failed_attempts and clears last_error.
	if err := repo.MarkPaused(ctx, "", 11_500); err != nil {
		t.Fatalf("MarkPaused operator pause: %v", err)
	}
	got, _, err = repo.Get(ctx)
	if err != nil {
		t.Fatalf("Get after operator pause: %v", err)
	}
	if got.FailedAttempts != 1 || got.LastError != "" {
		t.Fatalf("unexpected row after operator pause: %+v", got)
	}

	// MarkRunning sets started_at_ms once and clears last_error.
	if err := repo.MarkRunning(ctx, 12_000); err != nil {
		t.Fatalf("MarkRunning: %v", err)
	}
	got, _, err = repo.Get(ctx)
	if err != nil {
		t.Fatalf("Get after MarkRunning: %v", err)
	}
	if got.Status != model.UpgradeBackfillStatusRunning || got.StartedAtMS == nil || *got.StartedAtMS != 12_000 {
		t.Fatalf("unexpected row after MarkRunning: %+v", got)
	}

	// AdvanceBatchTx updates cursor, accumulates counters, resets failed_attempts,
	// clears last_error, and preserves original started_at_ms.
	tx, err = db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin batch 1 tx: %v", err)
	}
	if err := repo.AdvanceBatchTx(ctx, tx, 400, 300, 50, 13_000); err != nil {
		_ = tx.Rollback()
		t.Fatalf("AdvanceBatchTx batch 1: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit batch 1: %v", err)
	}
	got, _, err = repo.Get(ctx)
	if err != nil {
		t.Fatalf("Get after batch 1: %v", err)
	}
	if got.Status != model.UpgradeBackfillStatusRunning ||
		got.CursorSourceEventID != 400 ||
		got.BackfilledEvents != 300 ||
		got.SkippedDuplicateEvents != 50 ||
		got.FailedAttempts != 0 ||
		got.LastError != "" ||
		got.StartedAtMS == nil || *got.StartedAtMS != 12_000 ||
		got.UpdatedAtMS != 13_000 {
		t.Fatalf("unexpected row after batch 1: %+v", got)
	}

	// Second batch accumulates deltas.
	tx, err = db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin batch 2 tx: %v", err)
	}
	if err := AdvanceBatchTx(ctx, tx, 1000, 450, 200, 14_000); err != nil {
		_ = tx.Rollback()
		t.Fatalf("AdvanceBatchTx batch 2: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit batch 2: %v", err)
	}
	got, _, err = repo.Get(ctx)
	if err != nil {
		t.Fatalf("Get after batch 2: %v", err)
	}
	if got.CursorSourceEventID != 1000 || got.BackfilledEvents != 750 || got.SkippedDuplicateEvents != 250 {
		t.Fatalf("unexpected row after batch 2: %+v", got)
	}

	// MarkVerifying stays pending.
	if err := repo.MarkVerifying(ctx, 15_000); err != nil {
		t.Fatalf("MarkVerifying: %v", err)
	}
	pending, err := repo.IsPending(ctx)
	if err != nil || !pending {
		t.Fatalf("IsPending during verifying = (%t, %v), want (true, nil)", pending, err)
	}

	// MarkCompleted completes and verifies, clearing pending and errors.
	if err := repo.MarkCompleted(ctx, 16_000, 15_900); err != nil {
		t.Fatalf("MarkCompleted: %v", err)
	}
	got, _, err = repo.Get(ctx)
	if err != nil {
		t.Fatalf("Get after MarkCompleted: %v", err)
	}
	if got.Status != model.UpgradeBackfillStatusCompleted ||
		got.FailedAttempts != 0 ||
		got.LastError != "" ||
		got.CompletedAtMS == nil || *got.CompletedAtMS != 16_000 ||
		got.VerifiedAtMS == nil || *got.VerifiedAtMS != 15_900 {
		t.Fatalf("unexpected row after MarkCompleted: %+v", got)
	}
	pending, err = repo.IsPending(ctx)
	if err != nil || pending {
		t.Fatalf("IsPending after completed = (%t, %v), want (false, nil)", pending, err)
	}

	// Completed state refuses every subsequent transition (including repeat MarkCompleted).
	if err := repo.MarkRunning(ctx, 17_000); !errors.Is(err, ErrAlreadyCompleted) {
		t.Fatalf("MarkRunning after completed = %v, want ErrAlreadyCompleted", err)
	}
	if err := repo.MarkPaused(ctx, "retry", 17_000); !errors.Is(err, ErrAlreadyCompleted) {
		t.Fatalf("MarkPaused after completed = %v, want ErrAlreadyCompleted", err)
	}
	if err := repo.MarkVerifying(ctx, 17_000); !errors.Is(err, ErrAlreadyCompleted) {
		t.Fatalf("MarkVerifying after completed = %v, want ErrAlreadyCompleted", err)
	}
	if err := repo.MarkCompleted(ctx, 17_000, 17_000); !errors.Is(err, ErrAlreadyCompleted) {
		t.Fatalf("MarkCompleted after completed = %v, want ErrAlreadyCompleted", err)
	}
	if err := repo.MarkFailed(ctx, "late error", 17_000); !errors.Is(err, ErrAlreadyCompleted) {
		t.Fatalf("MarkFailed after completed = %v, want ErrAlreadyCompleted", err)
	}
	tx, err = db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin post-complete batch tx: %v", err)
	}
	if err := repo.AdvanceBatchTx(ctx, tx, 1001, 1, 0, 17_000); !errors.Is(err, ErrAlreadyCompleted) {
		_ = tx.Rollback()
		t.Fatalf("AdvanceBatchTx after completed = %v, want ErrAlreadyCompleted", err)
	}
	_ = tx.Rollback()
}

func TestFailedStateIsTerminalAndRefusesTransitions(t *testing.T) {
	ctx := context.Background()
	db := openMigratedDB(t)
	repo := New(db)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin init tx: %v", err)
	}
	if err := repo.InitTx(ctx, tx, sampleBackfillRecord()); err != nil {
		_ = tx.Rollback()
		t.Fatalf("InitTx: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit init tx: %v", err)
	}

	if err := repo.MarkFailed(ctx, "checksum mismatch", 15_500); err != nil {
		t.Fatalf("MarkFailed: %v", err)
	}
	got, found, err := repo.Get(ctx)
	if err != nil || !found {
		t.Fatalf("Get after MarkFailed = (%+v, %t, %v)", got, found, err)
	}
	if got.Status != model.UpgradeBackfillStatusFailed || got.FailedAttempts != 1 || got.LastError != "checksum mismatch" {
		t.Fatalf("unexpected row after MarkFailed: %+v", got)
	}
	// Failed state still reports IsPending == true because history is incomplete.
	pending, err := repo.IsPending(ctx)
	if err != nil || !pending {
		t.Fatalf("IsPending during failed = (%t, %v), want (true, nil)", pending, err)
	}

	// Every transition out of failed must return ErrAlreadyFailed without overwriting the row.
	if err := repo.MarkRunning(ctx, 16_000); !errors.Is(err, ErrAlreadyFailed) {
		t.Fatalf("MarkRunning after failed = %v, want ErrAlreadyFailed", err)
	}
	if err := repo.MarkPaused(ctx, "retry", 16_000); !errors.Is(err, ErrAlreadyFailed) {
		t.Fatalf("MarkPaused after failed = %v, want ErrAlreadyFailed", err)
	}
	if err := repo.MarkPaused(ctx, "", 16_000); !errors.Is(err, ErrAlreadyFailed) {
		t.Fatalf("MarkPaused(empty) after failed = %v, want ErrAlreadyFailed", err)
	}
	if err := repo.MarkVerifying(ctx, 16_000); !errors.Is(err, ErrAlreadyFailed) {
		t.Fatalf("MarkVerifying after failed = %v, want ErrAlreadyFailed", err)
	}
	if err := repo.MarkCompleted(ctx, 16_000, 16_000); !errors.Is(err, ErrAlreadyFailed) {
		t.Fatalf("MarkCompleted after failed = %v, want ErrAlreadyFailed", err)
	}
	if err := repo.MarkFailed(ctx, "second error", 16_000); !errors.Is(err, ErrAlreadyFailed) {
		t.Fatalf("MarkFailed after failed = %v, want ErrAlreadyFailed", err)
	}
	tx, err = db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin post-failed batch tx: %v", err)
	}
	if err := repo.AdvanceBatchTx(ctx, tx, 100, 10, 0, 16_000); !errors.Is(err, ErrAlreadyFailed) {
		_ = tx.Rollback()
		t.Fatalf("AdvanceBatchTx after failed = %v, want ErrAlreadyFailed", err)
	}
	_ = tx.Rollback()

	after, found, err := repo.Get(ctx)
	if err != nil || !found {
		t.Fatalf("Get after refused transitions = (%+v, %t, %v)", after, found, err)
	}
	if after.Status != model.UpgradeBackfillStatusFailed || after.FailedAttempts != 1 || after.LastError != "checksum mismatch" || after.UpdatedAtMS != 15_500 {
		t.Fatalf("failed row mutated after refused transitions: %+v", after)
	}
}

func TestAdvanceBatchSetsStartedAtWhenInitiallyNil(t *testing.T) {
	ctx := context.Background()
	db := openMigratedDB(t)
	repo := New(db)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	if err := repo.InitTx(ctx, tx, sampleBackfillRecord()); err != nil {
		_ = tx.Rollback()
		t.Fatalf("InitTx: %v", err)
	}
	if err := repo.AdvanceBatchTx(ctx, tx, 100, 90, 10, 20_000); err != nil {
		_ = tx.Rollback()
		t.Fatalf("AdvanceBatchTx: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit tx: %v", err)
	}
	got, found, err := repo.Get(ctx)
	if err != nil || !found {
		t.Fatalf("Get: found=%t err=%v", found, err)
	}
	if got.StartedAtMS == nil || *got.StartedAtMS != 20_000 {
		t.Fatalf("StartedAtMS = %v, want 20000", got.StartedAtMS)
	}
}

func TestTransitionMethodsReturnErrNotFoundOnEmptyTable(t *testing.T) {
	ctx := context.Background()
	db := openMigratedDB(t)
	repo := New(db)

	if err := repo.MarkRunning(ctx, 1_000); !errors.Is(err, ErrNotFound) {
		t.Fatalf("MarkRunning = %v, want ErrNotFound", err)
	}
	if err := repo.MarkPaused(ctx, "err", 1_000); !errors.Is(err, ErrNotFound) {
		t.Fatalf("MarkPaused = %v, want ErrNotFound", err)
	}
	if err := repo.MarkVerifying(ctx, 1_000); !errors.Is(err, ErrNotFound) {
		t.Fatalf("MarkVerifying = %v, want ErrNotFound", err)
	}
	if err := repo.MarkCompleted(ctx, 1_000, 1_000); !errors.Is(err, ErrNotFound) {
		t.Fatalf("MarkCompleted = %v, want ErrNotFound", err)
	}
	if err := repo.MarkFailed(ctx, "err", 1_000); !errors.Is(err, ErrNotFound) {
		t.Fatalf("MarkFailed = %v, want ErrNotFound", err)
	}
}

func TestInitTxReplacesSingletonRow(t *testing.T) {
	ctx := context.Background()
	db := openMigratedDB(t)
	repo := New(db)

	first := sampleBackfillRecord()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin tx 1: %v", err)
	}
	if err := InitTx(ctx, tx, first); err != nil {
		_ = tx.Rollback()
		t.Fatalf("InitTx 1: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit tx 1: %v", err)
	}

	second := first
	second.HotCopiedEvents = 500
	second.UpdatedAtMS = 99_000
	tx, err = db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin tx 2: %v", err)
	}
	if err := InitTx(ctx, tx, second); err != nil {
		_ = tx.Rollback()
		t.Fatalf("InitTx 2: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit tx 2: %v", err)
	}

	got, found, err := repo.Get(ctx)
	if err != nil || !found {
		t.Fatalf("Get: found=%t err=%v", found, err)
	}
	if got.HotCopiedEvents != 500 || got.UpdatedAtMS != 99_000 {
		t.Fatalf("replaced row = %+v", got)
	}
}
