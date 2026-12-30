package usagearchive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	identityprojection "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/adapters/sqlite/identityprojection"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/coverageincomplete"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/datamigration"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/upgradebackfill"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usageaggregate"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usagecube"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usageevent"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usagemonitoring"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usagepricing"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usagerollup"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

func TestRepositoryArchiveVerifyResumeAndBoundedDelete(t *testing.T) {
	db := openArchiveTestDB(t)
	ctx := context.Background()
	events := archiveTestEvents()
	generate := true
	stream := false
	events[0].ResponseModel = "grok-archive-response"
	events[0].SessionID = "archive-session"
	events[0].ParentSessionID = "archive-parent-session"
	events[0].AccessTokenSHA256 = "archive-access-token-sha256"
	events[0].Generate = &generate
	events[0].Stream = &stream
	events[0].FailCode = "rate_limit_exceeded"
	events[0].ClientCategory = "cursor"
	inserted, err := usageevent.New(db).InsertBatch(ctx, events)
	if err != nil {
		t.Fatalf("insert usage events: %v", err)
	}
	if inserted.Inserted != len(events) {
		t.Fatalf("insert result = %#v", inserted)
	}

	repository := New(db)
	preview, err := repository.Preview(ctx, 2_500)
	if err != nil {
		t.Fatalf("preview archive: %v", err)
	}
	if preview.EventCount != 2 || preview.TargetEventID != 2 ||
		preview.MinTimestampMS != 1_000 || preview.MaxTimestampMS != 2_000 ||
		preview.EstimatedBytes <= 0 {
		t.Fatalf("preview = %#v", preview)
	}
	run, err := repository.CreateRun(ctx, "archive-delete", 2_500, 10_000)
	if err != nil {
		t.Fatalf("create archive run: %v", err)
	}
	if _, err := repository.CreateRun(ctx, "replacement", 2_500, 10_001); !errors.Is(err, ErrMaintenanceLocked) {
		t.Fatalf("replacement run error = %v, want maintenance lock", err)
	}
	active, found, err := repository.ActiveRun(ctx)
	if err != nil || !found || active.ID != run.ID {
		t.Fatalf("active run = %#v found=%v err=%v", active, found, err)
	}

	run, err = repository.BeginArchive(ctx, run.ID, 10_002)
	if err != nil {
		t.Fatalf("begin archive: %v", err)
	}
	if run.ProgressPhase != ProgressArchivingRecords || run.ProgressCurrent != 0 || run.ProgressTotal != 2 || run.ProgressUpdatedAtMS != 10_002 {
		t.Fatalf("initial archive progress = %#v", run)
	}
	records, err := repository.Records(ctx, run.ID, 0, 100, 1<<30)
	if err != nil {
		t.Fatalf("read archive records: %v", err)
	}
	if len(records) != 2 || records[0].EventID != 1 || records[1].EventID != 2 {
		t.Fatalf("archive records = %#v", records)
	}
	bounded, err := repository.Records(ctx, run.ID, 0, 100, int64(len(records[0].Payload)+1))
	if err != nil {
		t.Fatalf("read byte-bounded records: %v", err)
	}
	if len(bounded) != 1 || bounded[0].EventID != records[0].EventID {
		t.Fatalf("byte-bounded records = %#v", bounded)
	}

	var archivedPayload map[string]any
	if err := json.Unmarshal(records[0].Payload, &archivedPayload); err != nil {
		t.Fatalf("decode archive record: %v", err)
	}
	for key, want := range map[string]any{
		"client_ip":           events[0].ClientIP,
		"x_forwarded_for":     events[0].XForwardedFor,
		"user_agent":          events[0].UserAgent,
		"response_model":      events[0].ResponseModel,
		"fail_code":           events[0].FailCode,
		"client_category":     events[0].ClientCategory,
		"session_id":          events[0].SessionID,
		"parent_session_id":   events[0].ParentSessionID,
		"access_token_sha256": events[0].AccessTokenSHA256,
		"generate":            generate,
		"stream":              stream,
		"fail_body":           events[0].FailBody,
		"raw_json":            events[0].RawJSON,
	} {
		if archivedPayload[key] != want {
			t.Fatalf("archive payload %s = %#v, want %#v", key, archivedPayload[key], want)
		}
	}
	var restored []usage.Event
	result, err := usage.StreamImportPayload(bytes.NewReader(append(records[0].Payload, '\n')), 1, func(batch []usage.Event) error {
		restored = append(restored, batch...)
		return nil
	})
	if err != nil {
		t.Fatalf("restore archive record: %v", err)
	}
	if result.Total != 1 || len(restored) != 1 ||
		restored[0].EventHash != events[0].EventHash ||
		restored[0].ClientIP != events[0].ClientIP ||
		restored[0].XForwardedFor != events[0].XForwardedFor ||
		restored[0].UserAgent != events[0].UserAgent ||
		restored[0].ResponseModel != events[0].ResponseModel ||
		restored[0].FailCode != events[0].FailCode ||
		restored[0].ClientCategory != events[0].ClientCategory ||
		restored[0].SessionID != events[0].SessionID ||
		restored[0].ParentSessionID != events[0].ParentSessionID ||
		restored[0].AccessTokenSHA256 != events[0].AccessTokenSHA256 ||
		restored[0].Generate == nil || *restored[0].Generate != generate ||
		restored[0].Stream == nil || *restored[0].Stream != stream ||
		restored[0].FailBody != events[0].FailBody {
		t.Fatalf("restored result=%#v events=%#v", result, restored)
	}

	segment := archiveTestSegment(run.ID, records)
	run, err = repository.RecordSegment(ctx, run.ID, segment, archiveRecordRefs(records), 10_003)
	if err != nil {
		t.Fatalf("record archive segment: %v", err)
	}
	if run.ArchivedEventCount != 2 || run.LastArchivedEventID != 2 {
		t.Fatalf("run after segment = %#v", run)
	}
	if run.ProgressPhase != ProgressArchivingRecords || run.ProgressCurrent != 2 || run.ProgressTotal != 2 || run.ProgressUpdatedAtMS != 10_003 {
		t.Fatalf("segment progress = %#v", run)
	}
	if err := repository.SetProgress(ctx, run.ID, StatusArchiving, ProgressArchiveFinalizing, 1, 2, "segments", 10_003); err != nil {
		t.Fatal(err)
	}
	if err := repository.SetProgress(ctx, run.ID, StatusArchiving, "private-path", 1, 2, "segments", 10_003); err == nil {
		t.Fatal("accepted unknown progress phase")
	}
	listed, err := repository.ListRuns(ctx, RunListFilter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Runs) != 1 || listed.Runs[0].ProgressPhase != ProgressArchiveFinalizing || listed.Runs[0].ProgressCurrent != 1 {
		t.Fatalf("list progress = %#v", listed.Runs)
	}
	rows, err := db.Query(`select
		event_hash, raw_event_id, timestamp_ms, segment_sequence, raw_deleted_at_ms
		from usage_archive_event_refs where run_id = ? order by raw_event_id`, run.ID)
	if err != nil {
		t.Fatalf("query archive event references: %v", err)
	}
	for index := 0; rows.Next(); index++ {
		var hash string
		var rawID, timestampMS int64
		var sequence int
		var deletedAt sql.NullInt64
		if err := rows.Scan(&hash, &rawID, &timestampMS, &sequence, &deletedAt); err != nil {
			_ = rows.Close()
			t.Fatalf("scan archive event reference: %v", err)
		}
		if index >= len(records) || hash != records[index].EventHash ||
			rawID != records[index].EventID || timestampMS != records[index].TimestampMS ||
			sequence != 1 || deletedAt.Valid {
			_ = rows.Close()
			t.Fatalf(
				"archive event reference %d = %q/%d/%d/%d/%v",
				index,
				hash,
				rawID,
				timestampMS,
				sequence,
				deletedAt,
			)
		}
	}
	if err := rows.Close(); err != nil {
		t.Fatalf("close archive event references: %v", err)
	}

	run, err = repository.MarkArchived(ctx, run.ID, "archive-digest", run.ID+"/manifest.json", "manifest-sha256", 10_004)
	if err != nil {
		t.Fatalf("mark archived: %v", err)
	}
	if run.ProgressPhase != "" {
		t.Fatalf("archived progress = %#v", run)
	}
	if err := repository.SetProgress(ctx, run.ID, StatusArchiving, ProgressArchivePublishing, 0, 0, "", 10_005); err != nil {
		t.Fatal(err)
	}
	if latest, err := repository.Run(ctx, run.ID); err != nil || latest.ProgressPhase != "" {
		t.Fatalf("stale progress changed archived run: %#v %v", latest, err)
	}
	if _, found, err := repository.ActiveRun(ctx); err != nil || found {
		t.Fatalf("static manual archived run found=%v err=%v", found, err)
	}
	followup, err := repository.CreateRun(ctx, "after-archived", 4_000, 10_005)
	if err != nil {
		t.Fatalf("create run after manual archive: %v", err)
	}
	if followup.EventCount != 1 || followup.TargetEventID != 3 {
		t.Fatalf("follow-up after archived = %#v", followup)
	}
	if _, err := db.Exec(`delete from usage_archive_runs where id = ?`, followup.ID); err != nil {
		t.Fatalf("remove archived follow-up fixture: %v", err)
	}
	catchUpHourlyAggregate(t, ctx, db, 10_005)
	run, err = repository.BeginVerification(ctx, run.ID, 10_006)
	if err != nil {
		t.Fatalf("begin verification: %v", err)
	}
	run, err = repository.MarkVerified(ctx, run.ID, 10_007)
	if err != nil {
		t.Fatalf("mark verified: %v", err)
	}
	if run.ProgressPhase != "" {
		t.Fatalf("verified progress = %#v", run)
	}
	if _, found, err := repository.ActiveRun(ctx); err != nil || found {
		t.Fatalf("static manual verified run found=%v err=%v", found, err)
	}
	followup, err = repository.CreateRun(ctx, "after-verified", 4_000, 10_008)
	if err != nil {
		t.Fatalf("create run after manual verification: %v", err)
	}
	if followup.EventCount != 1 || followup.TargetEventID != 3 {
		t.Fatalf("follow-up after verified = %#v", followup)
	}
	if _, err := db.Exec(`delete from usage_archive_runs where id = ?`, followup.ID); err != nil {
		t.Fatalf("remove verified follow-up fixture: %v", err)
	}
	archivedCounts, err := repository.MaintenanceCounts(ctx)
	if err != nil {
		t.Fatalf("read archived maintenance counts: %v", err)
	}
	if archivedCounts.RawArchivedEventCount != 2 || archivedCounts.RawDeletedEventCount != 0 {
		t.Fatalf("archived maintenance counts = %#v", archivedCounts)
	}
	catchUpDeleteReadiness(t, ctx, db, 10_008)
	if _, err := repository.BeginDelete(ctx, run.ID, 10_009); err != nil {
		t.Fatalf("begin delete: %v", err)
	}

	firstDelete, err := repository.DeleteBatch(ctx, run.ID, 1, 10_010, archiveTestFileVerifier)
	if err != nil {
		t.Fatalf("first delete batch: %v", err)
	}
	if firstDelete.Deleted != 1 || firstDelete.Completed || firstDelete.Run.DeletedEventCount != 1 {
		t.Fatalf("first delete = %#v", firstDelete)
	}
	if firstDelete.Run.ProgressPhase != ProgressDeletingRecords || firstDelete.Run.ProgressCurrent != 1 || firstDelete.Run.ProgressTotal != 2 {
		t.Fatalf("first delete progress = %#v", firstDelete.Run)
	}
	var firstRawID, firstDeletedAt sql.NullInt64
	if err := db.QueryRow(`select ledger.raw_event_id, archived.raw_deleted_at_ms
		from usage_archive_event_refs archived
		join usage_event_identity_ledger ledger on ledger.event_hash = archived.event_hash
		where archived.run_id = ? and archived.event_hash = ?`,
		run.ID,
		events[0].EventHash,
	).Scan(&firstRawID, &firstDeletedAt); err != nil {
		t.Fatalf("read first deleted reference: %v", err)
	}
	if firstRawID.Valid || !firstDeletedAt.Valid || firstDeletedAt.Int64 != 10_010 {
		t.Fatalf("first deleted mapping raw=%v deleted=%v", firstRawID, firstDeletedAt)
	}

	failed, err := repository.RecordFailure(ctx, run.ID, StatusDeleting, errors.New("simulated restart"), 10_011)
	if err != nil {
		t.Fatalf("record delete interruption: %v", err)
	}
	if failed.Status != StatusFailed || failed.ResumeStatus != StatusDeleting || failed.DeletedEventCount != 1 {
		t.Fatalf("failed delete run = %#v", failed)
	}
	if failed.ProgressPhase != ProgressDeletingRecords || failed.ProgressCurrent != 1 {
		t.Fatalf("failure lost progress = %#v", failed)
	}
	if _, err := repository.BeginDelete(ctx, run.ID, 10_012); err != nil {
		t.Fatalf("resume delete: %v", err)
	}
	secondDelete, err := repository.DeleteBatch(ctx, run.ID, 1, 10_013, archiveTestFileVerifier)
	if err != nil {
		t.Fatalf("second delete batch: %v", err)
	}
	if secondDelete.Deleted != 1 || !secondDelete.Completed ||
		secondDelete.Run.Status != StatusCompleted || secondDelete.Run.DeletedEventCount != 2 {
		t.Fatalf("second delete = %#v", secondDelete)
	}
	if secondDelete.Run.ProgressPhase != "" {
		t.Fatalf("completed progress = %#v", secondDelete.Run)
	}

	coverage, err := repository.RawCoverage(ctx, 1, 2_500)
	if err != nil {
		t.Fatalf("read raw coverage: %v", err)
	}
	if coverage.RawDeletedEventCount != 2 || coverage.RawEventCount != 0 ||
		coverage.MinDeletedTimestampMS != 1_000 || coverage.MaxDeletedTimestampMS != 2_000 {
		t.Fatalf("raw coverage = %#v", coverage)
	}
	var dailyCount, dailyMin, dailyMax int64
	if err := db.QueryRow(`select deleted_event_count, min_timestamp_ms, max_timestamp_ms
		from usage_archive_deleted_coverage_daily where utc_day = 0`).Scan(&dailyCount, &dailyMin, &dailyMax); err != nil {
		t.Fatalf("read daily deleted coverage: %v", err)
	}
	if dailyCount != 2 || dailyMin != 1_000 || dailyMax != 2_000 {
		t.Fatalf("daily deleted coverage = (%d,%d,%d)", dailyCount, dailyMin, dailyMax)
	}
	counts, err := repository.MaintenanceCounts(ctx)
	if err != nil {
		t.Fatalf("read maintenance counts: %v", err)
	}
	if counts.RawEventCount != 1 || counts.RawMinTimestampMS != 3_000 || counts.RawMaxTimestampMS != 3_000 ||
		counts.RawArchivedEventCount != 0 || counts.RawDeletedEventCount != 2 {
		t.Fatalf("maintenance counts = %#v", counts)
	}
	if _, found, err := repository.ActiveRun(ctx); err != nil || found {
		t.Fatalf("completed active run found=%v err=%v", found, err)
	}
	reimported, err := usageevent.New(db).InsertBatch(ctx, []model.UsageEvent{events[0]})
	if err != nil {
		t.Fatalf("reimport archived event: %v", err)
	}
	if reimported.Inserted != 0 || reimported.Skipped != 1 {
		t.Fatalf("reimport result = %#v", reimported)
	}
}

func TestRepositoryCancelRunIsIdempotentAndReleasesActiveRun(t *testing.T) {
	db := openArchiveTestDB(t)
	ctx := context.Background()
	if _, err := usageevent.New(db).InsertBatch(ctx, archiveTestEvents()); err != nil {
		t.Fatalf("insert usage events: %v", err)
	}
	repository := New(db)
	run, err := repository.CreateRun(ctx, "cancel-previewed", 2_500, 30_000)
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	cancelled, err := repository.CancelRun(ctx, run.ID, 30_001)
	if err != nil || cancelled.Status != StatusCancelled || cancelled.ResumeStatus != "" || cancelled.RequestedStage != "" {
		t.Fatalf("cancelled run = %#v error = %v", cancelled, err)
	}
	if _, found, err := repository.ActiveRun(ctx); err != nil || found {
		t.Fatalf("cancelled run active=%v error=%v", found, err)
	}
	again, err := repository.CancelRun(ctx, run.ID, 30_002)
	if err != nil || again.Status != StatusCancelled {
		t.Fatalf("idempotent cancel = %#v error = %v", again, err)
	}
	if _, err := repository.CreateRun(ctx, "after-cancel", 2_500, 30_003); err != nil {
		t.Fatalf("create after cancel: %v", err)
	}
	// The follow-up previewed run intentionally remains active, so remove it
	// before checking that the cancelled run itself does not block retention.
	if _, err := db.Exec(`delete from usage_archive_runs where id = ?`, "after-cancel"); err != nil {
		t.Fatalf("remove follow-up preview: %v", err)
	}
	if _, err := repository.CreateRetentionRun(ctx, "retention-after-cancel", 2_500, 30_004); err != nil {
		t.Fatalf("retention create after cancel: %v", err)
	}
}

func TestRepositoryCancelFailedRunWithoutDeletionReleasesRetentionLock(t *testing.T) {
	db := openArchiveTestDB(t)
	ctx := context.Background()
	if _, err := usageevent.New(db).InsertBatch(ctx, archiveTestEvents()); err != nil {
		t.Fatalf("insert usage events: %v", err)
	}
	repository := New(db)
	run, err := repository.CreateRun(ctx, "cancel-failed-safe", 2_500, 30_100)
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	if _, err := db.Exec(`update usage_archive_runs set status = ?, resume_status = ?, last_error = ? where id = ?`, StatusFailed, StatusArchiving, "temporary archive failure", run.ID); err != nil {
		t.Fatalf("prepare failed run: %v", err)
	}
	cancelled, err := repository.CancelRun(ctx, run.ID, 30_101)
	if err != nil || cancelled.Status != StatusCancelled {
		t.Fatalf("cancel failed run = %#v error=%v", cancelled, err)
	}
	if _, err := repository.CreateRetentionRun(ctx, "retention-after-failed-cancel", 2_500, 30_102); err != nil {
		t.Fatalf("retention create after failed cancel: %v", err)
	}
}

func TestRepositoryCancelFailedArchivingRunWithPublishedSegmentReleasesRefs(t *testing.T) {
	db := openArchiveTestDB(t)
	ctx := context.Background()
	events := archiveTestEvents()[:1]
	if _, err := usageevent.New(db).InsertBatch(ctx, events); err != nil {
		t.Fatalf("insert usage events: %v", err)
	}
	repository := New(db)
	run, err := repository.CreateRun(ctx, "cancel-published-segment", 2_000, 30_200)
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	run, err = repository.BeginArchive(ctx, run.ID, 30_201)
	if err != nil {
		t.Fatalf("begin archive: %v", err)
	}
	records, err := repository.Records(ctx, run.ID, 0, 10, 1<<20)
	if err != nil {
		t.Fatalf("read archive records: %v", err)
	}
	if _, err := repository.RecordSegment(ctx, run.ID, archiveTestSegment(run.ID, records), archiveRecordRefs(records), 30_202); err != nil {
		t.Fatalf("record published segment: %v", err)
	}
	if _, err := repository.RecordFailure(ctx, run.ID, StatusArchiving, errors.New("simulated archive interruption"), 30_203); err != nil {
		t.Fatalf("record archive failure: %v", err)
	}
	failed, err := repository.Run(ctx, run.ID)
	if err != nil || failed.Status != StatusFailed || failed.ResumeStatus != StatusArchiving || failed.ArchivedEventCount != 1 {
		t.Fatalf("failed archive = %#v error=%v", failed, err)
	}

	// Verify refs exist before cancel
	var refCountBefore int
	if err := db.QueryRowContext(ctx, `select count(*) from usage_archive_event_refs where run_id = ?`, run.ID).Scan(&refCountBefore); err != nil {
		t.Fatalf("count refs before cancel: %v", err)
	}
	if refCountBefore != 1 {
		t.Fatalf("ref count before cancel = %d, want 1", refCountBefore)
	}

	cancelled, err := repository.CancelRun(ctx, run.ID, 30_204)
	if err != nil {
		t.Fatalf("cancel failed archiving run error = %v", err)
	}
	if cancelled.Status != StatusCancelled || cancelled.ResumeStatus != "" {
		t.Fatalf("cancelled run = %#v", cancelled)
	}

	// Verify refs are released
	var refCountAfter int
	if err := db.QueryRowContext(ctx, `select count(*) from usage_archive_event_refs where run_id = ?`, run.ID).Scan(&refCountAfter); err != nil {
		t.Fatalf("count refs after cancel: %v", err)
	}
	if refCountAfter != 0 {
		t.Fatalf("ref count after cancel = %d, want 0", refCountAfter)
	}

	// Segments are preserved
	segments, err := repository.Segments(ctx, run.ID)
	if err != nil || len(segments) != 1 {
		t.Fatalf("segments after cancel: len=%d err=%v", len(segments), err)
	}

	// Raw event is eligible for archive again
	preview, err := repository.Preview(ctx, 2_000)
	if err != nil {
		t.Fatalf("preview after cancel: %v", err)
	}
	if preview.EventCount != 1 {
		t.Fatalf("published event did not become eligible after cancel: %#v", preview)
	}
}

func TestRepositoryCancelArchivedRunWithPublishedSegmentIsRejected(t *testing.T) {
	db := openArchiveTestDB(t)
	ctx := context.Background()
	events := archiveTestEvents()[:1]
	if _, err := usageevent.New(db).InsertBatch(ctx, events); err != nil {
		t.Fatalf("insert usage events: %v", err)
	}
	repository := New(db)
	run, err := repository.CreateRun(ctx, "cancel-archived-segment", 2_000, 30_300)
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	run, err = repository.BeginArchive(ctx, run.ID, 30_301)
	if err != nil {
		t.Fatalf("begin archive: %v", err)
	}
	records, err := repository.Records(ctx, run.ID, 0, 10, 1<<20)
	if err != nil {
		t.Fatalf("read archive records: %v", err)
	}
	if _, err := repository.RecordSegment(ctx, run.ID, archiveTestSegment(run.ID, records), archiveRecordRefs(records), 30_302); err != nil {
		t.Fatalf("record published segment: %v", err)
	}
	run, err = repository.MarkArchived(ctx, run.ID, "test-digest", "manifest.json", "test-manifest-sha", 30_303)
	if err != nil || run.Status != StatusArchived {
		t.Fatalf("mark archived: %v", err)
	}

	if _, err := repository.CancelRun(ctx, run.ID, 30_304); !errors.Is(err, ErrCancelPublished) {
		t.Fatalf("cancel archived run error = %v, want ErrCancelPublished", err)
	}

	segments, err := repository.Segments(ctx, run.ID)
	if err != nil || len(segments) != 1 {
		t.Fatalf("segments after rejected cancel: len=%d err=%v", len(segments), err)
	}

	preview, err := repository.Preview(ctx, 2_000)
	if err != nil {
		t.Fatalf("preview after rejected cancel: %v", err)
	}
	if preview.EventCount != 0 {
		t.Fatalf("published event became eligible for preview: %#v", preview)
	}
}

func TestRepositoryCancelVerifiedRunIsRejectedAndCanDelete(t *testing.T) {
	db := openArchiveTestDB(t)
	ctx := context.Background()
	events := archiveTestEvents()[:1]
	if _, err := usageevent.New(db).InsertBatch(ctx, events); err != nil {
		t.Fatalf("insert usage events: %v", err)
	}
	repository := New(db)
	run, err := repository.CreateRun(ctx, "cancel-verified-run", 2_000, 30_400)
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	run, err = repository.BeginArchive(ctx, run.ID, 30_401)
	if err != nil {
		t.Fatalf("begin archive: %v", err)
	}
	records, err := repository.Records(ctx, run.ID, 0, 10, 1<<20)
	if err != nil {
		t.Fatalf("read archive records: %v", err)
	}
	if _, err := repository.RecordSegment(ctx, run.ID, archiveTestSegment(run.ID, records), archiveRecordRefs(records), 30_402); err != nil {
		t.Fatalf("record published segment: %v", err)
	}
	if _, err := repository.MarkArchived(ctx, run.ID, "test-digest", "manifest.json", "test-manifest-sha", 30_403); err != nil {
		t.Fatalf("mark archived: %v", err)
	}
	catchUpHourlyAggregate(t, ctx, db, 30_403)
	if _, err := repository.BeginVerification(ctx, run.ID, 30_404); err != nil {
		t.Fatalf("begin verification: %v", err)
	}
	run, err = repository.MarkVerified(ctx, run.ID, 30_405)
	if err != nil || run.Status != StatusVerified {
		t.Fatalf("mark verified: %v", err)
	}

	if _, err := repository.CancelRun(ctx, run.ID, 30_406); !errors.Is(err, ErrCancelPublished) {
		t.Fatalf("cancel verified run error = %v, want ErrCancelPublished", err)
	}

	catchUpDeleteReadiness(t, ctx, db, 30_406)
	deleting, err := repository.BeginDelete(ctx, run.ID, 30_407)
	if err != nil || deleting.Status != StatusDeleting {
		t.Fatalf("begin delete after rejected cancel: %v", err)
	}
	result, err := repository.DeleteBatch(ctx, run.ID, 10, 30_408, archiveTestFileVerifier)
	if err != nil || result.Deleted != 1 || result.Run.Status != StatusCompleted {
		t.Fatalf("delete batch after rejected cancel: result=%#v err=%v", result, err)
	}
}

func TestRepositoryCancelFailedVerificationRunWithPublishedSegmentReleasesRefs(t *testing.T) {
	db := openArchiveTestDB(t)
	ctx := context.Background()
	events := archiveTestEvents()[:1]
	if _, err := usageevent.New(db).InsertBatch(ctx, events); err != nil {
		t.Fatalf("insert usage events: %v", err)
	}
	repository := New(db)
	run, err := repository.CreateRun(ctx, "cancel-failed-verify", 2_000, 30_500)
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	run, err = repository.BeginArchive(ctx, run.ID, 30_501)
	if err != nil {
		t.Fatalf("begin archive: %v", err)
	}
	records, err := repository.Records(ctx, run.ID, 0, 10, 1<<20)
	if err != nil {
		t.Fatalf("read archive records: %v", err)
	}
	if _, err := repository.RecordSegment(ctx, run.ID, archiveTestSegment(run.ID, records), archiveRecordRefs(records), 30_502); err != nil {
		t.Fatalf("record published segment: %v", err)
	}
	if _, err := repository.MarkArchived(ctx, run.ID, "test-digest", "manifest.json", "test-manifest-sha", 30_503); err != nil {
		t.Fatalf("mark archived: %v", err)
	}
	if _, err := repository.BeginVerification(ctx, run.ID, 30_504); err != nil {
		t.Fatalf("begin verification: %v", err)
	}
	if _, err := repository.RecordFailure(ctx, run.ID, StatusVerifying, errors.New("simulated verify failure"), 30_505); err != nil {
		t.Fatalf("record failure: %v", err)
	}

	failed, err := repository.Run(ctx, run.ID)
	if err != nil || failed.Status != StatusFailed || failed.ResumeStatus != StatusVerifying || failed.ArchivedEventCount != 1 {
		t.Fatalf("failed run = %#v error=%v", failed, err)
	}

	// Verify refs exist before cancel
	var refCountBefore int
	if err := db.QueryRowContext(ctx, `select count(*) from usage_archive_event_refs where run_id = ?`, run.ID).Scan(&refCountBefore); err != nil {
		t.Fatalf("count refs before cancel: %v", err)
	}
	if refCountBefore != 1 {
		t.Fatalf("ref count before cancel = %d, want 1", refCountBefore)
	}

	cancelled, err := repository.CancelRun(ctx, run.ID, 30_506)
	if err != nil {
		t.Fatalf("cancel failed verify error = %v", err)
	}
	if cancelled.Status != StatusCancelled || cancelled.ResumeStatus != "" {
		t.Fatalf("cancelled run = %#v", cancelled)
	}

	var refCountAfter int
	if err := db.QueryRowContext(ctx, `select count(*) from usage_archive_event_refs where run_id = ?`, run.ID).Scan(&refCountAfter); err != nil {
		t.Fatalf("count refs after cancel: %v", err)
	}
	if refCountAfter != 0 {
		t.Fatalf("ref count after cancel = %d, want 0", refCountAfter)
	}

	segments, err := repository.Segments(ctx, run.ID)
	if err != nil || len(segments) != 1 {
		t.Fatalf("segments after cancel: len=%d err=%v", len(segments), err)
	}

	preview, err := repository.Preview(ctx, 2_000)
	if err != nil {
		t.Fatalf("preview after cancel: %v", err)
	}
	if preview.EventCount != 1 {
		t.Fatalf("published event did not become eligible after cancel: %#v", preview)
	}
}

func TestRepositoryCancelFailsWhenRawEventIsMissing(t *testing.T) {
	db := openArchiveTestDB(t)
	ctx := context.Background()
	events := archiveTestEvents()[:1]
	if _, err := usageevent.New(db).InsertBatch(ctx, events); err != nil {
		t.Fatalf("insert usage events: %v", err)
	}
	repository := New(db)
	run, err := repository.CreateRun(ctx, "cancel-missing-raw", 2_000, 30_600)
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	run, err = repository.BeginArchive(ctx, run.ID, 30_601)
	if err != nil {
		t.Fatalf("begin archive: %v", err)
	}
	records, err := repository.Records(ctx, run.ID, 0, 10, 1<<20)
	if err != nil {
		t.Fatalf("read archive records: %v", err)
	}
	if _, err := repository.RecordSegment(ctx, run.ID, archiveTestSegment(run.ID, records), archiveRecordRefs(records), 30_602); err != nil {
		t.Fatalf("record published segment: %v", err)
	}
	if _, err := repository.MarkArchived(ctx, run.ID, "test-digest", "manifest.json", "test-manifest-sha", 30_603); err != nil {
		t.Fatalf("mark archived: %v", err)
	}
	if _, err := repository.BeginVerification(ctx, run.ID, 30_604); err != nil {
		t.Fatalf("begin verification: %v", err)
	}
	if _, err := repository.RecordFailure(ctx, run.ID, StatusVerifying, errors.New("simulated verify failure"), 30_605); err != nil {
		t.Fatalf("record failure: %v", err)
	}

	// External data loss: raw usage event is deleted
	archiveTestExec(t, db, `delete from usage_events where event_hash = ?`, events[0].EventHash)

	// CancelRun must fail closed with ErrCoverageIncomplete
	if _, err := repository.CancelRun(ctx, run.ID, 30_606); !errors.Is(err, ErrCoverageIncomplete) {
		t.Fatalf("cancel run with missing raw event error = %v, want ErrCoverageIncomplete", err)
	}

	// Status must remain failed/verifying
	runAfter, err := repository.Run(ctx, run.ID)
	if err != nil || runAfter.Status != StatusFailed || runAfter.ResumeStatus != StatusVerifying {
		t.Fatalf("run after failed cancel = %#v, err = %v", runAfter, err)
	}

	// Refs must still exist
	var refCount int
	if err := db.QueryRowContext(ctx, `select count(*) from usage_archive_event_refs where run_id = ?`, run.ID).Scan(&refCount); err != nil {
		t.Fatalf("count refs after rejected cancel: %v", err)
	}
	if refCount != 1 {
		t.Fatalf("ref count after rejected cancel = %d, want 1", refCount)
	}
}

func TestRepositoryCancelRunRejectsArchivedCountMismatchWithRefs(t *testing.T) {
	db := openArchiveTestDB(t)
	ctx := context.Background()
	events := archiveTestEvents()[:1]
	if _, err := usageevent.New(db).InsertBatch(ctx, events); err != nil {
		t.Fatalf("insert usage events: %v", err)
	}
	repository := New(db)
	run, err := repository.CreateRun(ctx, "cancel-count-mismatch", 2_000, 30_650)
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	run, err = repository.BeginArchive(ctx, run.ID, 30_651)
	if err != nil {
		t.Fatalf("begin archive: %v", err)
	}
	records, err := repository.Records(ctx, run.ID, 0, 10, 1<<20)
	if err != nil {
		t.Fatalf("read archive records: %v", err)
	}
	if _, err := repository.RecordSegment(ctx, run.ID, archiveTestSegment(run.ID, records), archiveRecordRefs(records), 30_652); err != nil {
		t.Fatalf("record published segment: %v", err)
	}
	if _, err := repository.MarkArchived(ctx, run.ID, "test-digest", "manifest.json", "test-manifest-sha", 30_653); err != nil {
		t.Fatalf("mark archived: %v", err)
	}
	if _, err := repository.BeginVerification(ctx, run.ID, 30_654); err != nil {
		t.Fatalf("begin verification: %v", err)
	}
	if _, err := repository.RecordFailure(ctx, run.ID, StatusVerifying, errors.New("simulated verify failure"), 30_655); err != nil {
		t.Fatalf("record failure: %v", err)
	}

	// Corrupt run metadata: archived_event_count is set to 0 while 1 ref exists in usage_archive_event_refs
	archiveTestExec(t, db, `update usage_archive_runs set archived_event_count = 0 where id = ?`, run.ID)

	// CancelRun must fail closed with ErrCoverageIncomplete
	if _, err := repository.CancelRun(ctx, run.ID, 30_656); !errors.Is(err, ErrCoverageIncomplete) {
		t.Fatalf("cancel run with count mismatch error = %v, want ErrCoverageIncomplete", err)
	}

	// Status must remain failed/verifying
	runAfter, err := repository.Run(ctx, run.ID)
	if err != nil || runAfter.Status != StatusFailed || runAfter.ResumeStatus != StatusVerifying {
		t.Fatalf("run after failed cancel = %#v, err = %v", runAfter, err)
	}

	// Ref must not be deleted
	var refCount int
	if err := db.QueryRowContext(ctx, `select count(*) from usage_archive_event_refs where run_id = ?`, run.ID).Scan(&refCount); err != nil {
		t.Fatalf("count refs after rejected cancel: %v", err)
	}
	if refCount != 1 {
		t.Fatalf("ref count after rejected cancel = %d, want 1", refCount)
	}
}

func TestRepositoryCancelRejectsFailedDeletingRun(t *testing.T) {
	db := openArchiveTestDB(t)
	ctx := context.Background()
	events := archiveTestEvents()[:1]
	if _, err := usageevent.New(db).InsertBatch(ctx, events); err != nil {
		t.Fatalf("insert usage events: %v", err)
	}
	repository := New(db)
	run, err := repository.CreateRun(ctx, "cancel-failed-deleting", 2_000, 30_700)
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	archiveTestExec(t, db, `update usage_archive_runs set status = ?, resume_status = ?, archived_event_count = 1 where id = ?`,
		StatusFailed, StatusDeleting, run.ID)

	if _, err := repository.CancelRun(ctx, run.ID, 30_701); !errors.Is(err, ErrCancelUnsafe) {
		t.Fatalf("cancel failed deleting run error = %v, want ErrCancelUnsafe", err)
	}
}

func TestUsageArchiveSchemaContractCoversAllUsageEventColumns(t *testing.T) {
	db := openArchiveTestDB(t)
	ctx := context.Background()

	rows, err := db.QueryContext(ctx, `pragma table_info(usage_events)`)
	if err != nil {
		t.Fatalf("query table_info: %v", err)
	}
	defer rows.Close()

	var expectedColumns []string
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull, pk int
		var dfltValue any
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dfltValue, &pk); err != nil {
			t.Fatalf("scan table_info: %v", err)
		}
		expectedColumns = append(expectedColumns, name)
	}
	if len(expectedColumns) == 0 {
		t.Fatal("expected columns from usage_events table_info, got 0")
	}

	latency := int64(120)
	ttft := int64(30)
	quotaPct := 42.5
	event := archiveTestEvents()[0]
	event.LatencyMS = &latency
	event.TTFTMS = &ttft
	event.HeaderQuotaUsedPercent = &quotaPct
	if _, err := usageevent.New(db).InsertBatch(ctx, []model.UsageEvent{event}); err != nil {
		t.Fatalf("insert usage events: %v", err)
	}

	repository := New(db)
	run, err := repository.CreateRun(ctx, "contract-test-run", 2_000, 40_000)
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	run, err = repository.BeginArchive(ctx, run.ID, 40_001)
	if err != nil {
		t.Fatalf("begin archive: %v", err)
	}

	records, err := repository.Records(ctx, run.ID, 0, 10, 1<<20)
	if err != nil {
		t.Fatalf("read records: %v", err)
	}
	if len(records) == 0 {
		t.Fatal("expected at least 1 record")
	}

	var payload map[string]json.RawMessage
	if err := json.Unmarshal(records[0].Payload, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}

	for _, col := range expectedColumns {
		key := col
		if col == "id" {
			key = "_cpamp_archive_event_id"
		}
		if _, ok := payload[key]; !ok {
			t.Errorf("usage_events column %q (archive key %q) missing from archived payload", col, key)
		}
	}
}

func TestRepositoryCancelRunRejectsPartialDeletion(t *testing.T) {
	db := openArchiveTestDB(t)
	ctx := context.Background()
	if _, err := usageevent.New(db).InsertBatch(ctx, archiveTestEvents()); err != nil {
		t.Fatalf("insert usage events: %v", err)
	}
	repository := New(db)
	for _, fixture := range []struct {
		name   string
		status string
		resume string
		count  int64
	}{
		{name: "deleting", status: StatusDeleting, count: 0},
		{name: "failed-delete", status: StatusFailed, resume: StatusDeleting, count: 1},
	} {
		run, err := repository.CreateRun(ctx, "unsafe-"+fixture.name, 2_500, 31_000)
		if err != nil {
			t.Fatalf("create %s: %v", fixture.name, err)
		}
		if _, err := db.Exec(`update usage_archive_runs set status = ?, resume_status = ?, delete_started_at_ms = ?, deleted_event_count = ? where id = ?`, fixture.status, fixture.resume, 31_001, fixture.count, run.ID); err != nil {
			t.Fatalf("prepare %s: %v", fixture.name, err)
		}
		if _, err := repository.CancelRun(ctx, run.ID, 31_002); !errors.Is(err, ErrCancelUnsafe) {
			t.Fatalf("cancel %s error = %v, want ErrCancelUnsafe", fixture.name, err)
		}
		if _, err := db.Exec(`delete from usage_archive_runs where id = ?`, run.ID); err != nil {
			t.Fatalf("remove %s fixture: %v", fixture.name, err)
		}
	}
}

func TestRepositoryCancelRunRejectsInconsistentCancelledPartialDeletion(t *testing.T) {
	db := openArchiveTestDB(t)
	ctx := context.Background()
	if _, err := usageevent.New(db).InsertBatch(ctx, archiveTestEvents()); err != nil {
		t.Fatalf("insert usage events: %v", err)
	}
	repository := New(db)
	run, err := repository.CreateRun(ctx, "cancelled-partial-delete", 2_500, 31_100)
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	if _, err := db.Exec(`update usage_archive_runs set status = ?, delete_started_at_ms = ?, deleted_event_count = ? where id = ?`, StatusCancelled, 31_101, 1, run.ID); err != nil {
		t.Fatalf("prepare inconsistent cancelled run: %v", err)
	}
	if _, err := repository.CancelRun(ctx, run.ID, 31_102); !errors.Is(err, ErrCancelUnsafe) {
		t.Fatalf("cancel inconsistent cancelled run error = %v, want ErrCancelUnsafe", err)
	}
}

func TestRepositoryPersistsAndRecoversRequestedArchiveStages(t *testing.T) {
	db := openArchiveTestDB(t)
	ctx := context.Background()
	if _, err := usageevent.New(db).InsertBatch(ctx, archiveTestEvents()[:1]); err != nil {
		t.Fatalf("insert usage event: %v", err)
	}
	repository := New(db)
	run, err := repository.CreateRun(ctx, "requested-stage", 2_000, 10_000)
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	requested, newlyRequested, err := repository.RequestStage(ctx, run.ID, StatusArchiving, 10_001)
	if err != nil || !newlyRequested || requested.RequestedStage != StatusArchiving {
		t.Fatalf("request archive stage = %#v new=%t err=%v", requested, newlyRequested, err)
	}
	requestedAgain, newlyRequested, err := repository.RequestStage(ctx, run.ID, StatusArchiving, 10_002)
	if err != nil || newlyRequested || requestedAgain.UpdatedAtMS != requested.UpdatedAtMS {
		t.Fatalf("repeat archive request = %#v new=%t err=%v", requestedAgain, newlyRequested, err)
	}
	if _, _, err := repository.RequestStage(ctx, run.ID, StatusVerifying, 10_003); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("request future stage error = %v, want invalid state", err)
	}
	if err := repository.ClearRequestedStage(ctx, run.ID, StatusArchiving); err != nil {
		t.Fatalf("clear requested stage: %v", err)
	}
	if _, err := repository.BeginArchive(ctx, run.ID, 10_003); err != nil {
		t.Fatalf("begin archive: %v", err)
	}
	if err := repository.RecoverRequestedStages(ctx); err != nil {
		t.Fatalf("recover requested stages: %v", err)
	}
	recovered, err := repository.Run(ctx, run.ID)
	if err != nil || recovered.RequestedStage != StatusArchiving {
		t.Fatalf("recovered run = %#v err=%v", recovered, err)
	}
	if _, err := db.Exec(`update usage_archive_runs set
		status = ?, resume_status = ?, requested_stage = null
		where id = ?`, StatusFailed, StatusDeleting, run.ID); err != nil {
		t.Fatalf("set failed fixture: %v", err)
	}
	if err := repository.RecoverRequestedStages(ctx); err != nil {
		t.Fatalf("recover failed stage: %v", err)
	}
	failed, err := repository.Run(ctx, run.ID)
	if err != nil || failed.RequestedStage != "" {
		t.Fatalf("failed run was automatically requested: %#v err=%v", failed, err)
	}
	if _, err := db.Exec(`update usage_archive_runs set requested_stage = ? where id = ?`, StatusDeleting, run.ID); err != nil {
		t.Fatalf("persist failed request fixture: %v", err)
	}
	if err := repository.RecoverRequestedStages(ctx); err != nil {
		t.Fatalf("retain failed requested stage: %v", err)
	}
	failedRequested, err := repository.Run(ctx, run.ID)
	if err != nil || failedRequested.RequestedStage != StatusDeleting {
		t.Fatalf("persisted failed request was lost: %#v err=%v", failedRequested, err)
	}
	if _, err := db.Exec(`update usage_archive_runs set status = ?, requested_stage = null where id = ?`, StatusArchived, run.ID); err != nil {
		t.Fatalf("set archived fixture: %v", err)
	}
	if err := repository.RecoverRequestedStages(ctx); err != nil {
		t.Fatalf("recover archived stage: %v", err)
	}
	archived, err := repository.Run(ctx, run.ID)
	if err != nil || archived.RequestedStage != "" {
		t.Fatalf("archived run unexpectedly requested a next stage: %#v err=%v", archived, err)
	}
}

func TestRepositorySerializesDuplicateRequestedArchiveStages(t *testing.T) {
	db := openArchiveTestDB(t)
	ctx := context.Background()
	if _, err := usageevent.New(db).InsertBatch(ctx, archiveTestEvents()[:1]); err != nil {
		t.Fatalf("insert usage event: %v", err)
	}
	repository := New(db)
	run, err := repository.CreateRun(ctx, "concurrent-requested-stage", 2_000, 10_000)
	if err != nil {
		t.Fatalf("create run: %v", err)
	}

	type result struct {
		run       Run
		requested bool
		err       error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	var ready sync.WaitGroup
	ready.Add(2)
	for index := 0; index < 2; index++ {
		go func(nowMS int64) {
			ready.Done()
			<-start
			requestedRun, newlyRequested, requestErr := repository.RequestStage(
				ctx,
				run.ID,
				StatusArchiving,
				nowMS,
			)
			results <- result{run: requestedRun, requested: newlyRequested, err: requestErr}
		}(10_001 + int64(index))
	}
	ready.Wait()
	close(start)

	newRequestCount := 0
	for index := 0; index < 2; index++ {
		requestResult := <-results
		if requestResult.err != nil {
			t.Fatalf("concurrent stage request %d: %v", index, requestResult.err)
		}
		if requestResult.run.RequestedStage != StatusArchiving {
			t.Fatalf("concurrent stage request %d = %#v", index, requestResult.run)
		}
		if requestResult.requested {
			newRequestCount++
		}
	}
	if newRequestCount != 1 {
		t.Fatalf("new request count = %d, want 1", newRequestCount)
	}
}

func TestRepositoryListsArchiveRunsWithFiltersCountsAndKeysetCursor(t *testing.T) {
	db := openArchiveTestDB(t)
	ctx := context.Background()
	fixtures := []struct {
		id        string
		mode      string
		status    string
		createdAt int64
	}{
		{id: fmt.Sprintf("%032x", 4), mode: RunModeManual, status: StatusCompleted, createdAt: 400},
		{id: fmt.Sprintf("%032x", 3), mode: RunModeManual, status: StatusFailed, createdAt: 300},
		{id: fmt.Sprintf("%032x", 2), mode: RunModeRetention, status: StatusCompleted, createdAt: 200},
		{id: fmt.Sprintf("%032x", 1), mode: RunModeManual, status: StatusCompleted, createdAt: 100},
	}
	for _, fixture := range fixtures {
		if _, err := db.ExecContext(ctx, `insert into usage_archive_runs (
			id, mode, schema_version, format, status, cutoff_timestamp_ms,
			target_event_id, event_count, estimated_bytes, created_at_ms, updated_at_ms
		) values (?, ?, ?, ?, ?, 1, 1, 1, 1, ?, ?)`,
			fixture.id,
			fixture.mode,
			SchemaVersion,
			FormatGzipJSONLV1,
			fixture.status,
			fixture.createdAt,
			fixture.createdAt,
		); err != nil {
			t.Fatalf("insert run %s: %v", fixture.id, err)
		}
	}
	repository := New(db)
	first, err := repository.ListRuns(ctx, RunListFilter{Mode: RunModeManual, Limit: 2})
	if err != nil {
		t.Fatalf("list first page: %v", err)
	}
	if first.Total != 3 || !first.HasMore || len(first.Runs) != 2 ||
		first.Runs[0].ID != fixtures[0].id || first.Runs[1].ID != fixtures[1].id ||
		first.StatusCounts[StatusCompleted] != 2 || first.StatusCounts[StatusFailed] != 1 {
		t.Fatalf("first page = %#v", first)
	}
	second, err := repository.ListRuns(ctx, RunListFilter{
		Mode:              RunModeManual,
		Limit:             2,
		BeforeCreatedAtMS: first.Runs[1].CreatedAtMS,
		BeforeID:          first.Runs[1].ID,
	})
	if err != nil {
		t.Fatalf("list second page: %v", err)
	}
	if second.Total != 3 || second.HasMore || len(second.Runs) != 1 || second.Runs[0].ID != fixtures[3].id {
		t.Fatalf("second page = %#v", second)
	}
	completed, err := repository.ListRuns(ctx, RunListFilter{Status: StatusCompleted, Limit: 10})
	if err != nil || completed.Total != 3 || len(completed.Runs) != 3 {
		t.Fatalf("completed filter = %#v err=%v", completed, err)
	}
}

func TestRepositoryMaintenanceCountsReturnsZeroRangeWhenEmpty(t *testing.T) {
	repository := New(openArchiveTestDB(t))

	counts, err := repository.MaintenanceCounts(context.Background())
	if err != nil {
		t.Fatalf("read empty maintenance counts: %v", err)
	}
	if counts.RawEventCount != 0 || counts.RawMinTimestampMS != 0 || counts.RawMaxTimestampMS != 0 ||
		counts.RawArchivedEventCount != 0 || counts.RawDeletedEventCount != 0 {
		t.Fatalf("empty maintenance counts = %#v", counts)
	}
}

func TestRepositoryRetentionRunRemainsActiveUntilDeleteCompletes(t *testing.T) {
	db := openArchiveTestDB(t)
	ctx := context.Background()
	events := archiveTestEvents()
	if _, err := usageevent.New(db).InsertBatch(ctx, events); err != nil {
		t.Fatalf("insert usage events: %v", err)
	}

	repository := New(db)
	run, err := repository.CreateRetentionRun(ctx, "retention-run", 2_500, 20_000)
	if err != nil {
		t.Fatalf("create retention run: %v", err)
	}
	for _, status := range []string{StatusArchived, StatusVerified} {
		if _, err := db.Exec(`update usage_archive_runs set status = ? where id = ?`, status, run.ID); err != nil {
			t.Fatalf("set retention status %s: %v", status, err)
		}
		active, found, err := repository.ActiveRun(ctx)
		if err != nil || !found || active.ID != run.ID {
			t.Fatalf("active retention %s = %#v found=%v err=%v", status, active, found, err)
		}
		if _, err := repository.CreateRun(ctx, "manual-after-"+status, 4_000, 20_001); !errors.Is(err, ErrMaintenanceLocked) {
			t.Fatalf("manual create with %s retention run error = %v, want maintenance lock", status, err)
		}
	}
}

func TestRepositoryRecordSegmentRollsBackPartialReferenceBinding(t *testing.T) {
	db := openArchiveTestDB(t)
	ctx := context.Background()
	if _, err := usageevent.New(db).InsertBatch(ctx, archiveTestEvents()[:2]); err != nil {
		t.Fatalf("insert usage events: %v", err)
	}
	repository := New(db)
	run, err := repository.CreateRun(ctx, "segment-atomicity", 2_500, 20_000)
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	if _, err := repository.BeginArchive(ctx, run.ID, 20_001); err != nil {
		t.Fatalf("begin archive: %v", err)
	}
	records, err := repository.Records(ctx, run.ID, 0, 10, 1<<30)
	if err != nil {
		t.Fatalf("read records: %v", err)
	}
	if _, err := db.Exec(`update usage_event_identity_ledger set raw_event_id = 999
		where event_hash = ?`, records[1].EventHash); err != nil {
		t.Fatalf("break second identity mapping: %v", err)
	}
	if _, err := repository.RecordSegment(
		ctx,
		run.ID,
		archiveTestSegment(run.ID, records),
		archiveRecordRefs(records),
		20_002,
	); !errors.Is(err, ErrCoverageIncomplete) {
		t.Fatalf("record inconsistent segment error = %v, want coverage incomplete", err)
	}

	var segmentCount, refCount int64
	if err := db.QueryRow(`select count(*) from usage_archive_segments where run_id = ?`, run.ID).Scan(&segmentCount); err != nil {
		t.Fatalf("count rolled-back segments: %v", err)
	}
	if err := db.QueryRow(`select count(*) from usage_archive_event_refs where run_id = ?`, run.ID).Scan(&refCount); err != nil {
		t.Fatalf("count rolled-back references: %v", err)
	}
	stored, err := repository.Run(ctx, run.ID)
	if err != nil {
		t.Fatalf("read rolled-back run: %v", err)
	}
	if segmentCount != 0 || refCount != 0 || stored.LastArchivedEventID != 0 ||
		stored.ArchivedEventCount != 0 || stored.ArchivedUncompressedBytes != 0 ||
		stored.ArchivedCompressedBytes != 0 {
		t.Fatalf("partial segment mutation persisted: segments=%d refs=%d run=%#v", segmentCount, refCount, stored)
	}
}

func TestRepositoryRecordsRejectsPayloadTooLargeForImporterRestore(t *testing.T) {
	db := openArchiveTestDB(t)
	ctx := context.Background()
	event := archiveTestEvents()[0]
	if _, err := usageevent.New(db).InsertBatch(ctx, []model.UsageEvent{event}); err != nil {
		t.Fatalf("insert usage event: %v", err)
	}
	oversizedRawJSON := "{\"payload\":\"" + strings.Repeat("x", usage.MaxJSONLRecordBytes) + "\"}"
	if _, err := db.Exec(
		"update usage_events set raw_json = ? where event_hash = ?",
		oversizedRawJSON,
		event.EventHash,
	); err != nil {
		t.Fatalf("store oversized raw JSON fixture: %v", err)
	}
	repository := New(db)
	run, err := repository.CreateRun(ctx, "oversized-record", 2_000, 25_000)
	if err != nil {
		t.Fatalf("create archive run: %v", err)
	}
	if _, err := repository.BeginArchive(ctx, run.ID, 25_001); err != nil {
		t.Fatalf("begin archive: %v", err)
	}
	if _, err := repository.Records(ctx, run.ID, 0, 10, 64*1024*1024); !errors.Is(err, usage.ErrJSONLRecordTooLarge) {
		t.Fatalf("oversized archive record error = %v, want JSONL record limit", err)
	}
	stored, err := repository.Run(ctx, run.ID)
	if err != nil {
		t.Fatalf("read oversized archive run: %v", err)
	}
	if stored.ArchivedEventCount != 0 || stored.LastArchivedEventID != 0 {
		t.Fatalf("oversized archive record advanced run = %#v", stored)
	}
}

func TestRepositoryRecordsRejectsUnsupportedRunContract(t *testing.T) {
	tests := []struct {
		name       string
		assignment string
		value      any
	}{
		{name: "schema version", assignment: "schema_version = ?", value: SchemaVersion + 1},
		{name: "format", assignment: "format = ?", value: "future-format"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := openArchiveTestDB(t)
			ctx := context.Background()
			event := archiveTestEvents()[0]
			if _, err := usageevent.New(db).InsertBatch(ctx, []model.UsageEvent{event}); err != nil {
				t.Fatalf("insert usage event: %v", err)
			}
			repository := New(db)
			run, err := repository.CreateRun(ctx, "unsupported-contract-"+strings.ReplaceAll(tt.name, " ", "-"), 2_000, 26_000)
			if err != nil {
				t.Fatalf("create archive run: %v", err)
			}
			if _, err := repository.BeginArchive(ctx, run.ID, 26_001); err != nil {
				t.Fatalf("begin archive: %v", err)
			}
			if _, err := db.Exec("update usage_archive_runs set "+tt.assignment+" where id = ?", tt.value, run.ID); err != nil {
				t.Fatalf("mutate archive contract: %v", err)
			}
			if _, err := repository.Records(ctx, run.ID, 0, 10, 1<<20); !errors.Is(err, ErrInvalidState) {
				t.Fatalf("records error = %v, want invalid state", err)
			}
		})
	}
}

func TestRepositoryStageEntryRejectsUnsupportedRunContract(t *testing.T) {
	tests := []struct {
		name       string
		assignment string
		value      any
	}{
		{name: "schema version", assignment: "schema_version = ?", value: SchemaVersion + 1},
		{name: "format", assignment: "format = ?", value: "future-format"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := openArchiveTestDB(t)
			ctx := context.Background()
			event := archiveTestEvents()[0]
			if _, err := usageevent.New(db).InsertBatch(ctx, []model.UsageEvent{event}); err != nil {
				t.Fatalf("insert usage event: %v", err)
			}
			repository := New(db)
			run, err := repository.CreateRun(ctx, "stage-unsupported-"+strings.ReplaceAll(tt.name, " ", "-"), 2_000, 27_000)
			if err != nil {
				t.Fatalf("create archive run: %v", err)
			}
			if _, err := db.Exec("update usage_archive_runs set "+tt.assignment+" where id = ?", tt.value, run.ID); err != nil {
				t.Fatalf("mutate archive contract: %v", err)
			}
			if _, err := repository.BeginArchive(ctx, run.ID, 27_001); !errors.Is(err, ErrInvalidState) {
				t.Fatalf("begin archive error = %v, want invalid state", err)
			}
			stored, err := repository.Run(ctx, run.ID)
			if err != nil {
				t.Fatalf("read archive run: %v", err)
			}
			if stored.Status != StatusPreviewed {
				t.Fatalf("archive status = %q, want %q", stored.Status, StatusPreviewed)
			}
		})
	}
}

func TestRepositoryDeleteRejectsUnsupportedRunContractWithoutDeletingRawEvents(t *testing.T) {
	tests := []struct {
		name       string
		assignment string
		value      any
	}{
		{name: "schema version", assignment: "schema_version = ?", value: SchemaVersion + 1},
		{name: "format", assignment: "format = ?", value: "future-format"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, repository, run := prepareVerifiedArchiveRun(t, "delete-unsupported-"+strings.ReplaceAll(tt.name, " ", "-"))
			ctx := context.Background()
			if _, err := db.Exec("update usage_archive_runs set "+tt.assignment+" where id = ?", tt.value, run.ID); err != nil {
				t.Fatalf("mutate archive contract: %v", err)
			}
			if _, err := repository.BeginDelete(ctx, run.ID, 30_000); !errors.Is(err, ErrInvalidState) {
				t.Fatalf("begin delete error = %v, want invalid state", err)
			}
			var rawCount int64
			if err := db.QueryRow("select count(*) from usage_events").Scan(&rawCount); err != nil {
				t.Fatalf("count raw usage events: %v", err)
			}
			if rawCount != run.EventCount {
				t.Fatalf("raw event count = %d, want %d", rawCount, run.EventCount)
			}
		})
	}
}

func TestRepositoryDeleteRejectsRawRowsRemovedOutsideMaintenance(t *testing.T) {
	db, repository, run := prepareVerifiedArchiveRun(t, "missing-raw")
	ctx := context.Background()
	if _, err := repository.BeginDelete(ctx, run.ID, 30_000); err != nil {
		t.Fatalf("begin delete: %v", err)
	}
	if _, err := db.Exec(`delete from usage_events where id = 1`); err != nil {
		t.Fatalf("remove archived raw event outside maintenance: %v", err)
	}
	if _, err := repository.DeleteBatch(ctx, run.ID, 10, 30_001, archiveTestFileVerifier); !errors.Is(err, ErrCoverageIncomplete) {
		t.Fatalf("delete missing raw error = %v, want coverage incomplete", err)
	}
	var rawCount, deletedCount, deletedRefCount int64
	if err := db.QueryRow(`select count(*) from usage_events`).Scan(&rawCount); err != nil {
		t.Fatalf("count remaining raw events: %v", err)
	}
	if err := db.QueryRow(`select deleted_event_count from usage_archive_runs where id = ?`, run.ID).Scan(&deletedCount); err != nil {
		t.Fatalf("read recorded delete count: %v", err)
	}
	if err := db.QueryRow(`select count(*) from usage_archive_event_refs
		where run_id = ? and raw_deleted_at_ms is not null`, run.ID).Scan(&deletedRefCount); err != nil {
		t.Fatalf("count deleted archive references: %v", err)
	}
	if rawCount != 1 || deletedCount != 0 || deletedRefCount != 0 {
		t.Fatalf("failed delete changed state raw=%d deleted=%d refs=%d", rawCount, deletedCount, deletedRefCount)
	}
}

func TestRepositoryDeleteDoesNotRewriteHealthyRetainedProjection(t *testing.T) {
	db, repository, run := prepareVerifiedArchiveRun(t, "healthy-retained-projection-no-rewrite")
	ctx := context.Background()
	const sentinelUpdatedAtMS int64 = 12_345
	if _, err := db.Exec(`update usage_monitoring_event_projection_v1
		set updated_at_ms = ? where event_id = 1`, sentinelUpdatedAtMS); err != nil {
		t.Fatalf("mark retained projection fixture: %v", err)
	}
	if _, err := repository.BeginDelete(ctx, run.ID, 69_000); err != nil {
		t.Fatalf("begin delete: %v", err)
	}
	result, err := repository.DeleteBatch(ctx, run.ID, 1, 69_001, archiveTestFileVerifier)
	if err != nil {
		t.Fatalf("delete healthy retained batch: %v", err)
	}
	if result.Deleted != 1 || result.Run.DeletedEventCount != 1 {
		t.Fatalf("delete result = %#v", result)
	}
	var updatedAtMS int64
	if err := db.QueryRow(`select updated_at_ms
		from usage_monitoring_event_projection_v1 where event_id = 1`).Scan(&updatedAtMS); err != nil {
		t.Fatalf("read retained projection after delete: %v", err)
	}
	if updatedAtMS != sentinelUpdatedAtMS {
		t.Fatalf("healthy retained projection was rewritten: updated_at_ms=%d want=%d", updatedAtMS, sentinelUpdatedAtMS)
	}
}

func TestRepositoryDeleteRepairsMissingRetainedProjectionBeforeRawDelete(t *testing.T) {
	db, repository, run := prepareVerifiedArchiveRun(t, "repair-missing-retained-projection")
	ctx := context.Background()
	if _, err := db.Exec(`delete from usage_monitoring_event_projection_v1 where event_id = 1`); err != nil {
		t.Fatalf("remove retained projection fixture: %v", err)
	}
	var status string
	var coverage int64
	if err := db.QueryRow(`select status, coverage_event_id
		from usage_monitoring_rollup_state where rollup_name = 'projection_v1'`).Scan(&status, &coverage); err != nil {
		t.Fatalf("read projection state: %v", err)
	}
	if status != "ready" || coverage < run.TargetEventID {
		t.Fatalf("projection state no longer reproduces healthy watermark: status=%s coverage=%d target=%d", status, coverage, run.TargetEventID)
	}
	if _, err := repository.BeginDelete(ctx, run.ID, 70_000); err != nil {
		t.Fatalf("begin delete with missing material projection: %v", err)
	}
	result, err := repository.DeleteBatch(ctx, run.ID, 1, 70_001, archiveTestFileVerifier)
	if err != nil {
		t.Fatalf("delete batch after retained projection repair: %v", err)
	}
	if result.Deleted != 1 || result.Run.DeletedEventCount != 1 {
		t.Fatalf("delete result = %#v", result)
	}
	var rawCount, projectionCount int64
	if err := db.QueryRow(`select
		(select count(*) from usage_events where id = 1),
		(select count(*) from usage_monitoring_event_projection_v1 where event_id = 1 and timestamp_ms = 1000)`).Scan(&rawCount, &projectionCount); err != nil {
		t.Fatalf("inspect repaired retained projection: %v", err)
	}
	if rawCount != 0 || projectionCount != 1 {
		t.Fatalf("retained handoff raw=%d projection=%d, want raw=0 projection=1", rawCount, projectionCount)
	}
}

func TestRepositoryDeleteRollsBackWhenRetainedProjectionHandoffFails(t *testing.T) {
	db, repository, run := prepareVerifiedArchiveRun(t, "retained-projection-handoff-failure")
	ctx := context.Background()
	if _, err := db.Exec(`delete from usage_monitoring_event_projection_v1 where event_id = 1`); err != nil {
		t.Fatalf("remove retained projection fixture: %v", err)
	}
	if _, err := db.Exec(`create trigger reject_retained_projection_handoff
		before insert on usage_monitoring_event_projection_v1
		when new.event_id = 1
		begin select raise(abort, 'blocked retained projection handoff'); end`); err != nil {
		t.Fatalf("create retained projection failure trigger: %v", err)
	}
	if _, err := repository.BeginDelete(ctx, run.ID, 71_000); err != nil {
		t.Fatalf("begin delete: %v", err)
	}
	if _, err := repository.DeleteBatch(ctx, run.ID, 1, 71_001, archiveTestFileVerifier); err == nil {
		t.Fatal("delete batch succeeded despite retained projection handoff failure")
	}
	var rawCount, deletedCount, deletedRefCount int64
	if err := db.QueryRow(`select
		(select count(*) from usage_events),
		(select deleted_event_count from usage_archive_runs where id = ?),
		(select count(*) from usage_archive_event_refs where run_id = ? and raw_deleted_at_ms is not null)`,
		run.ID, run.ID,
	).Scan(&rawCount, &deletedCount, &deletedRefCount); err != nil {
		t.Fatalf("inspect failed retained handoff: %v", err)
	}
	if rawCount != run.EventCount || deletedCount != 0 || deletedRefCount != 0 {
		t.Fatalf("failed retained handoff changed delete state raw=%d deleted=%d refs=%d", rawCount, deletedCount, deletedRefCount)
	}
}

func TestRepositoryDeleteResumeRejectsMissingProjectionForDeletedEvent(t *testing.T) {
	db, repository, run := prepareVerifiedArchiveRun(t, "resume-missing-retained-projection")
	ctx := context.Background()
	if _, err := repository.BeginDelete(ctx, run.ID, 72_000); err != nil {
		t.Fatalf("begin delete: %v", err)
	}
	first, err := repository.DeleteBatch(ctx, run.ID, 1, 72_001, archiveTestFileVerifier)
	if err != nil || first.Deleted != 1 || first.Run.DeletedEventCount != 1 {
		t.Fatalf("first delete batch = %#v err=%v", first, err)
	}
	if _, err := db.Exec(`delete from usage_monitoring_event_projection_v1 where event_id = 1`); err != nil {
		t.Fatalf("remove retained row after raw deletion: %v", err)
	}
	if _, err := repository.BeginDelete(ctx, run.ID, 72_002); !errors.Is(err, ErrCoverageIncomplete) {
		t.Fatalf("resume delete error = %v, want coverage incomplete", err)
	}
	var remainingRaw, deletedCount int64
	if err := db.QueryRow(`select
		(select count(*) from usage_events where id = 2),
		(select deleted_event_count from usage_archive_runs where id = ?)`, run.ID).Scan(&remainingRaw, &deletedCount); err != nil {
		t.Fatalf("inspect rejected resume: %v", err)
	}
	if remainingRaw != 1 || deletedCount != 1 {
		t.Fatalf("rejected resume changed delete state raw=%d deleted=%d", remainingRaw, deletedCount)
	}
}

func TestRepositoryDeleteBatchRejectsLostRetainedEvidenceBetweenBatches(t *testing.T) {
	for _, tc := range []struct {
		name, statement string
		wantGapMismatch bool
	}{
		{name: "missing", statement: `delete from usage_monitoring_event_projection_v1 where event_id = 1`},
		{name: "timestamp mismatch", statement: `update usage_monitoring_event_projection_v1 set timestamp_ms = timestamp_ms + 1 where event_id = 1`},
		{name: "gateway missing without seal", statement: `delete from gateway_usage_identity_projection_v1 where usage_event_id = 1`, wantGapMismatch: true},
		{name: "gateway hash under another ID", statement: `update gateway_usage_identity_projection_v1 set usage_event_id = 999 where usage_event_id = 1`},
		{name: "gateway hash changed", statement: `update gateway_usage_identity_projection_v1 set event_hash = 'other' where usage_event_id = 1`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, repo, run := prepareVerifiedArchiveRun(t, "batch-retained-loss")
			ctx := context.Background()
			if _, err := repo.BeginDelete(ctx, run.ID, 73_000); err != nil {
				t.Fatal(err)
			}
			first, err := repo.DeleteBatch(ctx, run.ID, 1, 73_001, archiveTestFileVerifier)
			if err != nil || first.Deleted != 1 {
				t.Fatalf("first=%+v err=%v", first, err)
			}
			if _, err := db.Exec(tc.statement); err != nil {
				t.Fatal(err)
			}
			// The service loops directly into DeleteBatch without another BeginDelete.
			_, err = repo.DeleteBatch(ctx, run.ID, 1, 73_002, archiveTestFileVerifier)
			if !errors.Is(err, ErrCoverageIncomplete) {
				t.Fatalf("second batch error=%v, want coverage incomplete", err)
			}
			if errors.Is(err, sqlite.ErrLegacyArchiveGapMismatch) != tc.wantGapMismatch {
				t.Fatalf("only a missing projection without a hash match should need a legacy seal: %v", err)
			}
			var rawCount, deletedCount, deletedRefs, lastDeletedID int64
			var runStatus string
			if err := db.QueryRow(`select
				(select count(*) from usage_events where id = 2), deleted_event_count, last_deleted_event_id, status,
				(select count(*) from usage_archive_event_refs where run_id = ? and raw_deleted_at_ms is not null)
				from usage_archive_runs where id = ?`, run.ID, run.ID).Scan(&rawCount, &deletedCount, &lastDeletedID, &runStatus, &deletedRefs); err != nil {
				t.Fatal(err)
			}
			if rawCount != 1 || deletedCount != 1 || deletedRefs != 1 || lastDeletedID != first.Run.LastDeletedEventID || runStatus != StatusDeleting {
				t.Fatalf("rejected batch mutated state: raw=%d deletes=%d refs=%d last=%d status=%s", rawCount, deletedCount, deletedRefs, lastDeletedID, runStatus)
			}
		})
	}
}

func TestRepositoryDeleteBatchResumesAfterGatewayProjectionRepair(t *testing.T) {
	db, repo, run := prepareVerifiedArchiveRun(t, "batch-projection-repair")
	ctx := context.Background()
	if _, err := repo.BeginDelete(ctx, run.ID, 73_000); err != nil {
		t.Fatal(err)
	}
	first, err := repo.DeleteBatch(ctx, run.ID, 1, 73_001, archiveTestFileVerifier)
	if err != nil || first.Deleted != 1 || first.Run.LastDeletedEventID != 1 {
		t.Fatalf("first=%+v err=%v", first, err)
	}

	// The first deletion must not be replayed or counted again on retry.
	checkCoverage := func(wantDeleted int) {
		t.Helper()
		var firstDeletedAt, matchingBindings, dailyCount, dailyMin, dailyMax int
		if err := db.QueryRow(`select
			(select raw_deleted_at_ms from usage_archive_event_refs where run_id = ? and raw_event_id = 1),
			(select count(*) from usage_archive_event_refs a
			 join usage_event_identity_ledger l on l.event_hash = a.event_hash
			 where a.run_id = ? and l.raw_event_id is case when a.raw_event_id > ? then a.raw_event_id end),
			deleted_event_count, min_timestamp_ms, max_timestamp_ms
			from usage_archive_deleted_coverage_daily where utc_day = 0`, run.ID, run.ID, wantDeleted).
			Scan(&firstDeletedAt, &matchingBindings, &dailyCount, &dailyMin, &dailyMax); err != nil {
			t.Fatal(err)
		}
		if firstDeletedAt != 73_001 || matchingBindings != 2 || dailyCount != wantDeleted || dailyMin != 1_000 || dailyMax != wantDeleted*1_000 {
			t.Fatalf("after %d deletions: first=%d matching bindings=%d daily=(%d,%d,%d)", wantDeleted, firstDeletedAt, matchingBindings, dailyCount, dailyMin, dailyMax)
		}
	}
	checkCoverage(1)
	if _, err := db.Exec(`update gateway_usage_identity_projection_v1 set usage_event_id = 999 where usage_event_id = 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.DeleteBatch(ctx, run.ID, 1, 73_002, archiveTestFileVerifier); !errors.Is(err, ErrCoverageIncomplete) {
		t.Fatalf("second batch error=%v, want coverage incomplete", err)
	}
	checkCoverage(1)
	if _, err := db.Exec(`update gateway_usage_identity_projection_v1 set usage_event_id = 1 where usage_event_id = 999`); err != nil {
		t.Fatal(err)
	}
	last, err := repo.DeleteBatch(ctx, run.ID, 1, 73_003, archiveTestFileVerifier)
	if err != nil || !last.Completed || last.Deleted != 1 || last.Run.DeletedEventCount != 2 || last.Run.LastDeletedEventID != 2 {
		t.Fatalf("resumed batch=%+v err=%v", last, err)
	}
	checkCoverage(2)
}

func TestRepositoryRetainedHandoffChecksPresenceAndTimestampOnly(t *testing.T) {
	db, repo, run := prepareVerifiedArchiveRun(t, "retained-handoff-contract")
	ctx := context.Background()
	// Field integrity belongs to projection writers. This gate deliberately
	// accepts an existing row with matching identity/time, even if tokens differ.
	if _, err := db.Exec(`update usage_monitoring_event_projection_v1 set total_tokens = 999999 where event_id = 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.BeginDelete(ctx, run.ID, 74_000); err != nil {
		t.Fatal(err)
	}
	result, err := repo.DeleteBatch(ctx, run.ID, 1, 74_001, archiveTestFileVerifier)
	if err != nil {
		t.Fatal(err)
	}
	var totalTokens int64
	if err := db.QueryRow(`select total_tokens from usage_monitoring_event_projection_v1 where event_id = 1`).Scan(&totalTokens); err != nil {
		t.Fatal(err)
	}
	if result.Deleted != 1 || totalTokens != 999999 {
		t.Fatalf("handoff unexpectedly validated/rewrote fields: deleted=%d tokens=%d", result.Deleted, totalTokens)
	}
}

func TestRepositoryDeleteRevalidatesOwnershipAndEvidenceBetweenBatches(t *testing.T) {
	mutations := map[string]struct {
		statement string
		want      error
	}{
		"run state":                  {`update usage_archive_runs set status = 'verified'`, ErrInvalidState},
		"run schema":                 {`update usage_archive_runs set schema_version = 99`, ErrInvalidState},
		"run mode":                   {`update usage_archive_runs set mode = 'unknown'`, ErrInvalidState},
		"delete authorization":       {`update usage_archive_runs set requested_stage = 'archiving'`, ErrInvalidState},
		"verification revoked":       {`update usage_archive_runs set verified_at_ms = null`, ErrCoverageIncomplete},
		"lock missing":               {`delete from usage_maintenance_locks`, ErrMaintenanceLocked},
		"lock owner":                 {`update usage_maintenance_locks set run_id = 'another-run'`, ErrMaintenanceLocked},
		"lock operation":             {`update usage_maintenance_locks set operation = 'verifying'`, ErrMaintenanceLocked},
		"manifest evidence":          {`update usage_archive_runs set manifest_sha256 = ''`, ErrCoverageIncomplete},
		"manifest digest changed":    {`update usage_archive_runs set manifest_sha256 = 'another-valid-digest'`, ErrCoverageIncomplete},
		"segment digest changed":     {`update usage_archive_segments set content_sha256 = 'another-valid-digest'`, ErrCoverageIncomplete},
		"verified timestamp changed": {`update usage_archive_runs set verified_at_ms = verified_at_ms + 1`, ErrCoverageIncomplete},
		"cutoff changed":             {`update usage_archive_runs set cutoff_timestamp_ms = cutoff_timestamp_ms + 1`, ErrCoverageIncomplete},
		"segment verification":       {`update usage_archive_segments set status = 'published'`, ErrCoverageIncomplete},
		"segment verification time":  {`update usage_archive_segments set verified_at_ms = null`, ErrCoverageIncomplete},
		"segment count":              {`update usage_archive_segments set event_count = event_count + 1`, ErrCoverageIncomplete},
		"deleted reference removed":  {`delete from usage_archive_event_refs where raw_deleted_at_ms is not null`, ErrCoverageIncomplete},
		"retained ledger revision":   {`update usage_event_identity_ledger set aggregate_structure_revision = 'stale' where raw_event_id is null`, ErrCoverageIncomplete},
		"retained ledger schema":     {`update usage_event_identity_ledger set aggregate_schema_version = 99 where raw_event_id is null`, ErrCoverageIncomplete},
		"retained ledger timestamp":  {`update usage_event_identity_ledger set timestamp_ms = timestamp_ms + 1 where raw_event_id is null`, ErrCoverageIncomplete},
		"retained ledger bucket":     {`update usage_event_identity_ledger set bucket_ms = bucket_ms + 1 where raw_event_id is null`, ErrCoverageIncomplete},
		"deleted canonical evidence": {`delete from gateway_usage_identity_projection_v1 where usage_event_id = 1`, ErrCoverageIncomplete},
		"deleted canonical hash":     {`update gateway_usage_identity_projection_v1 set event_hash = 'changed' where usage_event_id = 1`, ErrCoverageIncomplete},
		"binding revision":           {`update gateway_source_binding_revision set revision = revision + 1`, ErrCoverageIncomplete},
	}
	for name, mutation := range mutations {
		t.Run(name, func(t *testing.T) {
			db, repository, run := prepareVerifiedArchiveRun(t, "batch-evidence")
			ctx := context.Background()
			if name == "lock owner" {
				archiveTestExec(t, db, `insert into usage_archive_runs
					(id, mode, schema_version, format, status, cutoff_timestamp_ms, target_event_id, event_count, created_at_ms, updated_at_ms)
					select 'another-run', mode, schema_version, format, 'previewed', cutoff_timestamp_ms, target_event_id, event_count, created_at_ms, updated_at_ms
					from usage_archive_runs where id = ?`, run.ID)
			}
			if _, err := repository.BeginDelete(ctx, run.ID, 60_000); err != nil {
				t.Fatal(err)
			}
			first, err := repository.DeleteBatch(ctx, run.ID, 1, 60_001, archiveTestFileVerifier)
			if err != nil || first.Completed || first.Deleted != 1 {
				t.Fatalf("first batch=%#v err=%v", first, err)
			}
			if _, err := repository.DeleteBatch(ctx, run.ID, 1, 60_002, func(ctx context.Context, run Run, segments []Segment) (DeleteFileCheck, error) {
				// This write occurs after the next batch's snapshot was read and
				// before it can take the delete transaction's write lock.
				archiveTestExec(t, db, mutation.statement)
				return archiveTestFileVerifier(ctx, run, segments)
			}); !errors.Is(err, mutation.want) {
				t.Fatalf("next destructive batch after %s: err=%v, want %v", name, err, mutation.want)
			}
			var rawCount, deletedCount, lastDeletedID int64
			if err := db.QueryRow(`select (select count(*) from usage_events), deleted_event_count, last_deleted_event_id from usage_archive_runs where id = ?`, run.ID).Scan(&rawCount, &deletedCount, &lastDeletedID); err != nil {
				t.Fatal(err)
			}
			if rawCount != run.EventCount-1 || deletedCount != 1 || lastDeletedID != first.LastID {
				t.Fatalf("rejected batch advanced raw deletion: raw=%d deleted=%d last=%d", rawCount, deletedCount, lastDeletedID)
			}
		})
	}
}

func TestRepositoryDeleteFileVerificationDoesNotHoldWriteTransaction(t *testing.T) {
	db, repository, run := prepareVerifiedArchiveRun(t, "short-delete-transaction")
	ctx := context.Background()
	writer, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if _, err := writer.ExecContext(ctx, `pragma busy_timeout = 0`); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.ExecContext(ctx, `create table delete_concurrent_write_test (id integer primary key)`); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.BeginDelete(ctx, run.ID, 60_000); err != nil {
		t.Fatal(err)
	}
	called := false
	result, err := repository.DeleteBatch(ctx, run.ID, 1, 60_001, func(context.Context, Run, []Segment) (DeleteFileCheck, error) {
		called = true
		_, err := writer.ExecContext(ctx, `insert into delete_concurrent_write_test values (1)`)
		return func(context.Context) error { return nil }, err
	})
	if !called || err != nil || result.Deleted != 1 {
		t.Fatalf("archive verification must allow another SQLite writer: called=%v result=%#v err=%v", called, result, err)
	}
}

func TestRepositoryDeleteRejectsMissingFileVersionCheck(t *testing.T) {
	db, repository, run := prepareVerifiedArchiveRun(t, "missing-file-version-check")
	ctx := context.Background()
	if _, err := repository.BeginDelete(ctx, run.ID, 60_000); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.DeleteBatch(ctx, run.ID, 1, 60_001, func(context.Context, Run, []Segment) (DeleteFileCheck, error) {
		return nil, nil
	}); !errors.Is(err, ErrCoverageIncomplete) {
		t.Fatalf("unbound file evidence = %v, want coverage incomplete", err)
	}
	var count int64
	if err := db.QueryRow(`select count(*) from usage_events`).Scan(&count); err != nil || count != run.EventCount {
		t.Fatalf("missing file check deleted raw history: count=%d err=%v", count, err)
	}
}

func TestRepositoryDeleteRequiresFileVerifierAndRollsBackItsFailure(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint(fail), func(t *testing.T) {
			db, repository, run := prepareVerifiedArchiveRun(t, "batch-file-verifier")
			ctx := context.Background()
			if _, err := repository.BeginDelete(ctx, run.ID, 60_000); err != nil {
				t.Fatal(err)
			}
			var verifier DeleteFileVerifier
			want := error(ErrCoverageIncomplete)
			if fail {
				want = errors.New("archive file changed")
				verifier = func(_ context.Context, current Run, segments []Segment) (DeleteFileCheck, error) {
					if current.ID != run.ID || current.Status != StatusDeleting || len(segments) != 1 {
						t.Fatalf("verifier did not receive current archive snapshot: run=%#v segments=%#v", current, segments)
					}
					return nil, want
				}
			}
			if _, err := repository.DeleteBatch(ctx, run.ID, 1, 60_001, verifier); !errors.Is(err, want) {
				t.Fatalf("unverified batch error=%v want=%v", err, want)
			}
			var raw, deleted int64
			if err := db.QueryRow(`select (select count(*) from usage_events), deleted_event_count from usage_archive_runs where id = ?`, run.ID).Scan(&raw, &deleted); err != nil {
				t.Fatal(err)
			}
			if raw != run.EventCount || deleted != 0 {
				t.Fatalf("unverified batch deleted raw: raw=%d deleted=%d", raw, deleted)
			}
		})
	}
}

func TestRepositoryDeleteDoesNotRequireLegacyDashboardCheckpoint(t *testing.T) {
	for _, checkpointState := range []string{"missing", "behind"} {
		t.Run(checkpointState, func(t *testing.T) {
			db, repository, run := prepareVerifiedArchiveRun(t, "legacy-dashboard-"+checkpointState)
			ctx := context.Background()
			if checkpointState == "missing" {
				archiveTestExec(t, db, `delete from usage_rollup_checkpoints where name = ?`,
					usagerollup.DashboardHourlyCheckpointName)
			} else {
				result, err := usagerollup.New(db).CatchUpDashboardHourly(ctx, 100, 50_008)
				if err != nil || result.Pending {
					t.Fatalf("prepare legacy dashboard checkpoint: result=%#v err=%v", result, err)
				}
				archiveTestExec(t, db, `update usage_rollup_checkpoints set last_event_id = ? where name = ?`,
					run.TargetEventID-1, usagerollup.DashboardHourlyCheckpointName)
			}

			if _, err := repository.BeginDelete(ctx, run.ID, 50_009); err != nil {
				t.Fatalf("begin delete with %s legacy dashboard checkpoint: %v", checkpointState, err)
			}
			first, err := repository.DeleteBatch(ctx, run.ID, 1, 50_010, archiveTestFileVerifier)
			if err != nil {
				t.Fatalf("first bounded delete: %v", err)
			}
			if first.Completed || first.Run.Status != StatusDeleting || first.Run.DeletedEventCount != 1 {
				t.Fatalf("first bounded delete = %#v", first)
			}
			// Legacy state also remains irrelevant when a later batch rechecks readiness.
			archiveTestExec(t, db, `delete from usage_rollup_checkpoints where name = ?`,
				usagerollup.DashboardHourlyCheckpointName)
			last, err := repository.DeleteBatch(ctx, run.ID, 1, 50_011, archiveTestFileVerifier)
			if err != nil {
				t.Fatalf("last bounded delete: %v", err)
			}
			if !last.Completed || last.Run.Status != StatusCompleted || last.Run.DeletedEventCount != run.EventCount {
				t.Fatalf("completed bounded delete = %#v", last)
			}
			var rawCount, retainedIdentities, deletedReferences int64
			if err := db.QueryRowContext(ctx, `select
				(select count(*) from usage_events),
				(select count(*) from usage_event_identity_ledger where raw_event_id is null),
				(select count(*) from usage_archive_event_refs where run_id = ? and raw_deleted_at_ms is not null)`,
				run.ID,
			).Scan(&rawCount, &retainedIdentities, &deletedReferences); err != nil {
				t.Fatalf("inspect completed archive: %v", err)
			}
			if rawCount != 0 || retainedIdentities != run.EventCount || deletedReferences != run.EventCount {
				t.Fatalf("completed archive counts: raw=%d identities=%d deleted_refs=%d", rawCount, retainedIdentities, deletedReferences)
			}
		})
	}
}

func TestRepositoryDeleteRequiresCanonicalIdentityCoverage(t *testing.T) {
	mutations := map[string]string{
		"checkpoint pending":      `update gateway_usage_identity_projection_state set status = 'pending'`,
		"checkpoint incompatible": `update gateway_usage_identity_projection_state set schema_version = 99`,
		"checkpoint behind":       `update gateway_usage_identity_projection_state set last_processed_event_id = 0`,
		"binding revision stale":  `update gateway_usage_identity_projection_state set binding_revision = -1`,
		"checkpoint missing":      `delete from gateway_usage_identity_projection_state`,
		"row missing":             `delete from gateway_usage_identity_projection_v1 where usage_event_id = (select min(id) from usage_events)`,
		"row event hash mismatch": `update gateway_usage_identity_projection_v1 set event_hash = 'wrong-event' where usage_event_id = (select min(id) from usage_events)`,
		"row request ID mismatch": `update gateway_usage_identity_projection_v1 set request_id = 'wrong-request' where usage_event_id = (select min(id) from usage_events)`,
		"row timestamp mismatch":  `update gateway_usage_identity_projection_v1 set evidence_timestamp_ms = 0 where usage_event_id = (select min(id) from usage_events)`,
	}
	for name, statement := range mutations {
		for _, stage := range []string{"begin", "batch"} {
			t.Run(name+"/"+stage, func(t *testing.T) {
				db, repository, run := prepareVerifiedArchiveRun(t, "canonical-gate")
				ctx := context.Background()
				if stage == "batch" {
					if _, err := repository.BeginDelete(ctx, run.ID, 60_000); err != nil {
						t.Fatal(err)
					}
				}
				archiveTestExec(t, db, statement)
				var err error
				if stage == "begin" {
					_, err = repository.BeginDelete(ctx, run.ID, 60_001)
				} else {
					_, err = repository.DeleteBatch(ctx, run.ID, 100, 60_001, archiveTestFileVerifier)
				}
				if !errors.Is(err, ErrCoverageIncomplete) {
					t.Fatalf("incomplete canonical coverage error=%v", err)
				}
				var rawCount, deletedCount int64
				if err := db.QueryRow(`select count(*) from usage_events`).Scan(&rawCount); err != nil {
					t.Fatal(err)
				}
				if err := db.QueryRow(`select count(*) from usage_archive_event_refs where raw_deleted_at_ms is not null`).Scan(&deletedCount); err != nil {
					t.Fatal(err)
				}
				if rawCount != run.EventCount || deletedCount != 0 {
					t.Fatalf("rejected cleanup changed history: raw=%d want=%d deleted=%d", rawCount, run.EventCount, deletedCount)
				}
			})
		}
	}
}

func TestRepositoryDeleteRequiresEveryCurrentDerivedCoverageGate(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*testing.T, *sql.DB, Run) func()
	}{
		{
			name: "accounting migration completed",
			mutate: func(t *testing.T, db *sql.DB, _ Run) func() {
				archiveTestExec(t, db, `update usage_data_migrations set status = 'discovering' where name = ?`,
					datamigration.UsageCacheAccountingMigrationName)
				return func() {
					archiveTestExec(t, db, `update usage_data_migrations set status = ? where name = ?`,
						datamigration.StatusCompleted, datamigration.UsageCacheAccountingMigrationName)
				}
			},
		},
		{
			name: "hourly aggregate schema",
			mutate: func(t *testing.T, db *sql.DB, _ Run) func() {
				archiveTestExec(t, db, `update usage_hourly_aggregate_state set schema_version = 99
					where aggregate_name = ?`, usageaggregate.AggregateName)
				return func() {
					archiveTestExec(t, db, `update usage_hourly_aggregate_state set schema_version = ?
						where aggregate_name = ?`, usageaggregate.SchemaVersion, usageaggregate.AggregateName)
				}
			},
		},
		{
			name: "hourly aggregate revision",
			mutate: func(t *testing.T, db *sql.DB, _ Run) func() {
				revision := archiveTestString(t, db, `select structure_revision
					from usage_hourly_aggregate_state where aggregate_name = ?`, usageaggregate.AggregateName)
				archiveTestExec(t, db, `update usage_hourly_aggregate_state set structure_revision = 'stale'
					where aggregate_name = ?`, usageaggregate.AggregateName)
				return func() {
					archiveTestExec(t, db, `update usage_hourly_aggregate_state set structure_revision = ?
						where aggregate_name = ?`, revision, usageaggregate.AggregateName)
				}
			},
		},
		{
			name: "hourly aggregate status",
			mutate: func(t *testing.T, db *sql.DB, _ Run) func() {
				archiveTestExec(t, db, `update usage_hourly_aggregate_state set status = 'backfilling'
					where aggregate_name = ?`, usageaggregate.AggregateName)
				return func() {
					archiveTestExec(t, db, `update usage_hourly_aggregate_state set status = 'ready'
						where aggregate_name = ?`, usageaggregate.AggregateName)
				}
			},
		},
		{
			name: "hourly aggregate coverage",
			mutate: func(t *testing.T, db *sql.DB, run Run) func() {
				archiveTestExec(t, db, `update usage_hourly_aggregate_state set coverage_event_id = ?
					where aggregate_name = ?`, run.TargetEventID-1, usageaggregate.AggregateName)
				return func() {
					archiveTestExec(t, db, `update usage_hourly_aggregate_state set coverage_event_id = ?
						where aggregate_name = ?`, run.TargetEventID, usageaggregate.AggregateName)
				}
			},
		},
		{
			name: "pricing schema",
			mutate: func(t *testing.T, db *sql.DB, _ Run) func() {
				archiveTestExec(t, db, `update usage_pricing_rollup_state set schema_version = 99
					where rollup_name = ?`, usagepricing.RollupName)
				return func() {
					archiveTestExec(t, db, `update usage_pricing_rollup_state set schema_version = ?
						where rollup_name = ?`, usagepricing.SchemaVersion, usagepricing.RollupName)
				}
			},
		},
		{
			name: "pricing revision",
			mutate: func(t *testing.T, db *sql.DB, _ Run) func() {
				revision := archiveTestString(t, db, `select structure_revision
					from usage_pricing_rollup_state where rollup_name = ?`, usagepricing.RollupName)
				archiveTestExec(t, db, `update usage_pricing_rollup_state set structure_revision = 'stale'
					where rollup_name = ?`, usagepricing.RollupName)
				return func() {
					archiveTestExec(t, db, `update usage_pricing_rollup_state set structure_revision = ?
						where rollup_name = ?`, revision, usagepricing.RollupName)
				}
			},
		},
		{
			name: "pricing status",
			mutate: func(t *testing.T, db *sql.DB, _ Run) func() {
				archiveTestExec(t, db, `update usage_pricing_rollup_state set status = 'rebuilding'
					where rollup_name = ?`, usagepricing.RollupName)
				return func() {
					archiveTestExec(t, db, `update usage_pricing_rollup_state set status = 'ready'
						where rollup_name = ?`, usagepricing.RollupName)
				}
			},
		},
		{
			name: "pricing coverage",
			mutate: func(t *testing.T, db *sql.DB, run Run) func() {
				archiveTestExec(t, db, `update usage_pricing_rollup_state set coverage_event_id = ?
					where rollup_name = ?`, run.TargetEventID-1, usagepricing.RollupName)
				return func() {
					archiveTestExec(t, db, `update usage_pricing_rollup_state set coverage_event_id = ?
						where rollup_name = ?`, run.TargetEventID, usagepricing.RollupName)
				}
			},
		},
		{
			name: "analytics cube schema",
			mutate: func(t *testing.T, db *sql.DB, _ Run) func() {
				archiveTestExec(t, db, `update usage_analytics_cube_state set schema_version = 99
					where rollup_name = ?`, usagecube.RollupName)
				return func() {
					archiveTestExec(t, db, `update usage_analytics_cube_state set schema_version = ?
						where rollup_name = ?`, usagecube.SchemaVersion, usagecube.RollupName)
				}
			},
		},
		{
			name: "analytics cube revision",
			mutate: func(t *testing.T, db *sql.DB, _ Run) func() {
				revision := archiveTestString(t, db, `select structure_revision
					from usage_analytics_cube_state where rollup_name = ?`, usagecube.RollupName)
				archiveTestExec(t, db, `update usage_analytics_cube_state set structure_revision = 'stale'
					where rollup_name = ?`, usagecube.RollupName)
				return func() {
					archiveTestExec(t, db, `update usage_analytics_cube_state set structure_revision = ?
						where rollup_name = ?`, revision, usagecube.RollupName)
				}
			},
		},
		{
			name: "analytics cube status",
			mutate: func(t *testing.T, db *sql.DB, _ Run) func() {
				archiveTestExec(t, db, `update usage_analytics_cube_state set status = 'rebuilding'
					where rollup_name = ?`, usagecube.RollupName)
				return func() {
					archiveTestExec(t, db, `update usage_analytics_cube_state set status = 'ready'
						where rollup_name = ?`, usagecube.RollupName)
				}
			},
		},
		{
			name: "analytics cube coverage",
			mutate: func(t *testing.T, db *sql.DB, run Run) func() {
				archiveTestExec(t, db, `update usage_analytics_cube_state set coverage_event_id = ?
					where rollup_name = ?`, run.TargetEventID-1, usagecube.RollupName)
				return func() {
					archiveTestExec(t, db, `update usage_analytics_cube_state set coverage_event_id = ?
						where rollup_name = ?`, run.TargetEventID, usagecube.RollupName)
				}
			},
		},
		{
			name: "monitoring stats revision",
			mutate: func(t *testing.T, db *sql.DB, _ Run) func() {
				revision := archiveTestString(t, db, `select structure_revision
					from usage_monitoring_rollup_state where rollup_name = ?`, usagemonitoring.StatsRollupName)
				archiveTestExec(t, db, `update usage_monitoring_rollup_state set structure_revision = 'stale'
					where rollup_name = ?`, usagemonitoring.StatsRollupName)
				return func() {
					archiveTestExec(t, db, `update usage_monitoring_rollup_state set structure_revision = ?
						where rollup_name = ?`, revision, usagemonitoring.StatsRollupName)
				}
			},
		},
		{
			name: "monitoring stats status",
			mutate: func(t *testing.T, db *sql.DB, _ Run) func() {
				archiveTestExec(t, db, `update usage_monitoring_rollup_state set status = 'rebuilding'
					where rollup_name = ?`, usagemonitoring.StatsRollupName)
				return func() {
					archiveTestExec(t, db, `update usage_monitoring_rollup_state set status = 'ready'
						where rollup_name = ?`, usagemonitoring.StatsRollupName)
				}
			},
		},
		{
			name: "monitoring metadata coverage",
			mutate: func(t *testing.T, db *sql.DB, run Run) func() {
				archiveTestExec(t, db, `update usage_monitoring_rollup_state set coverage_event_id = ?
					where rollup_name = ?`, run.TargetEventID-1, usagemonitoring.MetadataRollupName)
				return func() {
					archiveTestExec(t, db, `update usage_monitoring_rollup_state set coverage_event_id = ?
						where rollup_name = ?`, run.TargetEventID, usagemonitoring.MetadataRollupName)
				}
			},
		},
		{
			name: "monitoring metadata status",
			mutate: func(t *testing.T, db *sql.DB, _ Run) func() {
				archiveTestExec(t, db, `update usage_monitoring_rollup_state set status = 'rebuilding'
					where rollup_name = ?`, usagemonitoring.MetadataRollupName)
				return func() {
					archiveTestExec(t, db, `update usage_monitoring_rollup_state set status = 'ready'
						where rollup_name = ?`, usagemonitoring.MetadataRollupName)
				}
			},
		},
		{
			name: "monitoring projection schema",
			mutate: func(t *testing.T, db *sql.DB, _ Run) func() {
				archiveTestExec(t, db, `update usage_monitoring_rollup_state set schema_version = 99
					where rollup_name = ?`, usagemonitoring.ProjectionRollupName)
				return func() {
					archiveTestExec(t, db, `update usage_monitoring_rollup_state set schema_version = ?
						where rollup_name = ?`, usagemonitoring.SchemaVersion, usagemonitoring.ProjectionRollupName)
				}
			},
		},
		{
			name: "monitoring projection revision",
			mutate: func(t *testing.T, db *sql.DB, _ Run) func() {
				revision := archiveTestString(t, db, `select structure_revision
					from usage_monitoring_rollup_state where rollup_name = ?`, usagemonitoring.ProjectionRollupName)
				archiveTestExec(t, db, `update usage_monitoring_rollup_state set structure_revision = 'stale'
					where rollup_name = ?`, usagemonitoring.ProjectionRollupName)
				return func() {
					archiveTestExec(t, db, `update usage_monitoring_rollup_state set structure_revision = ?
						where rollup_name = ?`, revision, usagemonitoring.ProjectionRollupName)
				}
			},
		},
		{
			name: "monitoring projection status",
			mutate: func(t *testing.T, db *sql.DB, _ Run) func() {
				archiveTestExec(t, db, `update usage_monitoring_rollup_state set status = 'rebuilding'
					where rollup_name = ?`, usagemonitoring.ProjectionRollupName)
				return func() {
					archiveTestExec(t, db, `update usage_monitoring_rollup_state set status = 'ready'
						where rollup_name = ?`, usagemonitoring.ProjectionRollupName)
				}
			},
		},
		{
			name: "codex legacy identity evidence coverage",
			mutate: func(t *testing.T, db *sql.DB, run Run) func() {
				archiveTestExec(t, db, `update usage_monitoring_rollup_state set coverage_event_id = ?
					where rollup_name = ?`, run.TargetEventID-1, usageevent.CodexLegacyIdentityRollupName)
				return func() {
					archiveTestExec(t, db, `update usage_monitoring_rollup_state set coverage_event_id = ?
						where rollup_name = ?`, run.TargetEventID, usageevent.CodexLegacyIdentityRollupName)
				}
			},
		},
		{
			name: "codex legacy identity evidence revision",
			mutate: func(t *testing.T, db *sql.DB, _ Run) func() {
				revision := archiveTestString(t, db, `select structure_revision
					from usage_monitoring_rollup_state where rollup_name = ?`, usageevent.CodexLegacyIdentityRollupName)
				archiveTestExec(t, db, `update usage_monitoring_rollup_state set structure_revision = 'stale'
					where rollup_name = ?`, usageevent.CodexLegacyIdentityRollupName)
				return func() {
					archiveTestExec(t, db, `update usage_monitoring_rollup_state set structure_revision = ?
						where rollup_name = ?`, revision, usageevent.CodexLegacyIdentityRollupName)
				}
			},
		},
		{
			name: "codex legacy identity evidence status",
			mutate: func(t *testing.T, db *sql.DB, _ Run) func() {
				archiveTestExec(t, db, `update usage_monitoring_rollup_state set status = 'clearing'
					where rollup_name = ?`, usageevent.CodexLegacyIdentityRollupName)
				return func() {
					archiveTestExec(t, db, `update usage_monitoring_rollup_state set status = 'ready'
						where rollup_name = ?`, usageevent.CodexLegacyIdentityRollupName)
				}
			},
		},
		{
			name: "codex legacy identity evidence schema version",
			mutate: func(t *testing.T, db *sql.DB, _ Run) func() {
				archiveTestExec(t, db, `update usage_monitoring_rollup_state set schema_version = 99
					where rollup_name = ?`, usageevent.CodexLegacyIdentityRollupName)
				return func() {
					archiveTestExec(t, db, `update usage_monitoring_rollup_state set schema_version = ?
						where rollup_name = ?`, usageevent.CodexLegacyIdentityEvidenceSchemaVersion, usageevent.CodexLegacyIdentityRollupName)
				}
			},
		},
		{
			name: "codex legacy identity evidence state row missing",
			mutate: func(t *testing.T, db *sql.DB, run Run) func() {
				archiveTestExec(t, db, `delete from usage_monitoring_rollup_state where rollup_name = ?`, usageevent.CodexLegacyIdentityRollupName)
				return func() {
					archiveTestExec(t, db, `insert into usage_monitoring_rollup_state(rollup_name, schema_version, structure_revision, status, coverage_event_id, updated_at_ms)
						values(?, ?, ?, 'ready', ?, 1)`, usageevent.CodexLegacyIdentityRollupName, usageevent.CodexLegacyIdentityEvidenceSchemaVersion, usageevent.CodexLegacyIdentityEvidenceRevision, run.TargetEventID)
				}
			},
		},
		{
			name: "monitoring search index",
			mutate: func(t *testing.T, db *sql.DB, _ Run) func() {
				archiveTestExec(t, db, `update usage_monitoring_search_index_state set ready = 0 where id = 1`)
				return func() {
					archiveTestExec(t, db, `update usage_monitoring_search_index_state set ready = 1 where id = 1`)
				}
			},
		},
		{
			name: "account history checkpoint",
			mutate: func(t *testing.T, db *sql.DB, run Run) func() {
				archiveTestExec(t, db, `update usage_rollup_checkpoints set last_event_id = ?
					where name = ?`, run.TargetEventID-1, usagerollup.AccountHistoryCheckpointName)
				return func() {
					archiveTestExec(t, db, `update usage_rollup_checkpoints set last_event_id = ?
						where name = ?`, run.TargetEventID, usagerollup.AccountHistoryCheckpointName)
				}
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			db, repository, run := prepareVerifiedArchiveRun(t, "gate-"+fmt.Sprint(time.Now().UnixNano()))
			restore := test.mutate(t, db, run)
			if _, err := repository.BeginDelete(context.Background(), run.ID, 40_000); !errors.Is(err, ErrCoverageIncomplete) {
				t.Fatalf("begin delete with broken %s error = %v, want coverage incomplete", test.name, err)
			}
			restore()
			if _, err := repository.BeginDelete(context.Background(), run.ID, 40_001); err != nil {
				t.Fatalf("begin delete after restoring %s: %v", test.name, err)
			}
			first, err := repository.DeleteBatch(context.Background(), run.ID, 1, 40_002, archiveTestFileVerifier)
			if err != nil || first.Deleted != 1 || first.Completed {
				t.Fatalf("first committed batch: result=%#v err=%v", first, err)
			}
			if _, err := repository.DeleteBatch(context.Background(), run.ID, 100, 40_002, func(ctx context.Context, current Run, segments []Segment) (DeleteFileCheck, error) {
				restore = test.mutate(t, db, run)
				return archiveTestFileVerifier(ctx, current, segments)
			}); !errors.Is(err, ErrCoverageIncomplete) {
				t.Fatalf("delete batch with broken %s error = %v, want coverage incomplete", test.name, err)
			}
			var rawCount int64
			if err := db.QueryRow(`select count(*) from usage_events`).Scan(&rawCount); err != nil {
				t.Fatalf("inspect raw events after rejected delete: %v", err)
			}
			if rawCount != run.EventCount-1 {
				t.Fatalf("rejected delete changed raw count: got %d, want %d", rawCount, run.EventCount-1)
			}
			persisted, err := repository.Run(context.Background(), run.ID)
			if err != nil || persisted.DeletedEventCount != 1 || persisted.LastDeletedEventID != first.LastID {
				t.Fatalf("rejected later batch changed delete checkpoint: run=%#v err=%v", persisted, err)
			}
			restore()
			result, err := repository.DeleteBatch(context.Background(), run.ID, 100, 40_003, archiveTestFileVerifier)
			if err != nil || !result.Completed || result.Run.DeletedEventCount != run.EventCount {
				t.Fatalf("delete batch after restoring %s: result=%#v err=%v", test.name, result, err)
			}
		})
	}
}

func TestRepositoryDeleteAllowsCommittedCoverageInStableRuntimeStates(t *testing.T) {
	for _, status := range []string{derivedStatusReady, "catching_up"} {
		t.Run("derived "+status, func(t *testing.T) {
			if err := validateDerivedCoverage(
				"test",
				1,
				1,
				"revision",
				"revision",
				status,
				10,
				10,
			); err != nil {
				t.Fatalf("covered derived state %q rejected: %v", status, err)
			}
		})
		t.Run("hourly "+status, func(t *testing.T) {
			err := validateHourlyAggregateCoverage(
				Run{TargetEventID: 10},
				hourlyAggregateCoverageState{
					SchemaVersion:     usageaggregate.SchemaVersion,
					StructureRevision: usageaggregate.StructureRevision,
					Status:            status,
					CoverageEventID:   10,
				},
				cacheAccountingMigrationCoverageState{},
			)
			if err != nil {
				t.Fatalf("covered hourly state %q rejected: %v", status, err)
			}
		})
	}

	for _, status := range []string{"failed", "pending", "clearing", "rebuilding", "backfilling", "unknown"} {
		t.Run("unsafe "+status, func(t *testing.T) {
			if err := validateDerivedCoverage(
				"test",
				1,
				1,
				"revision",
				"revision",
				status,
				10,
				10,
			); !errors.Is(err, ErrCoverageIncomplete) {
				t.Fatalf("unsafe derived state %q error = %v, want coverage incomplete", status, err)
			}
		})
	}
}

func TestRepositoryDeleteAllowsPricingSQLiteBusyAfterCommittedCoverage(t *testing.T) {
	ctx := context.Background()
	db, repository, run := prepareVerifiedArchiveRun(t, "pricing-busy-covered-"+fmt.Sprint(time.Now().UnixNano()))

	pricing := usagepricing.New(db)
	if err := pricing.RecordFailure(ctx, errors.New("database is locked (SQLITE_BUSY)"), 60_000); err != nil {
		t.Fatalf("record pricing sqlite busy: %v", err)
	}

	var status string
	var coverage int64
	if err := db.QueryRow(`select status, coverage_event_id
		from usage_pricing_rollup_state where rollup_name = ?`, usagepricing.RollupName).Scan(&status, &coverage); err != nil {
		t.Fatalf("read pricing state after sqlite busy: %v", err)
	}
	if status != derivedStatusReady || coverage < run.TargetEventID {
		t.Fatalf("pricing state = status:%q coverage:%d target:%d, want ready with committed coverage", status, coverage, run.TargetEventID)
	}

	if _, err := repository.BeginDelete(ctx, run.ID, 60_001); err != nil {
		t.Fatalf("begin delete after covered sqlite busy: %v", err)
	}
	result, err := repository.DeleteBatch(ctx, run.ID, 100, 60_002, archiveTestFileVerifier)
	if err != nil {
		t.Fatalf("delete after covered sqlite busy: %v", err)
	}
	if !result.Completed || result.Run.DeletedEventCount != run.EventCount {
		t.Fatalf("delete result = %#v, want completed count %d", result, run.EventCount)
	}
}

func TestRepositoryDeleteRejectsFailedPricingAfterNonTransientCatchUpError(t *testing.T) {
	ctx := context.Background()
	db, repository, run := prepareVerifiedArchiveRun(t, "pricing-hard-failure-"+fmt.Sprint(time.Now().UnixNano()))

	if _, err := usageevent.New(db).InsertBatch(ctx, archiveTestEvents()[2:]); err != nil {
		t.Fatalf("insert pricing tail event: %v", err)
	}
	archiveTestExec(t, db, `drop table usage_pricing_hourly_rollups_v1`)

	pricing := usagepricing.New(db)
	_, catchUpErr := pricing.CatchUp(ctx, 100, 61_000)
	if catchUpErr == nil {
		t.Fatal("pricing catch-up after dropping rollup table succeeded, want failure")
	}
	if err := pricing.RecordFailure(ctx, catchUpErr, 61_001); err != nil {
		t.Fatalf("record non-transient pricing failure: %v", err)
	}

	var status string
	var coverage int64
	if err := db.QueryRow(`select status, coverage_event_id
		from usage_pricing_rollup_state where rollup_name = ?`, usagepricing.RollupName).Scan(&status, &coverage); err != nil {
		t.Fatalf("read failed pricing state: %v", err)
	}
	if status != "failed" || coverage < run.TargetEventID {
		t.Fatalf("pricing state = status:%q coverage:%d target:%d, want failed with retained committed coverage", status, coverage, run.TargetEventID)
	}

	if _, err := repository.BeginDelete(ctx, run.ID, 61_002); !errors.Is(err, ErrCoverageIncomplete) {
		t.Fatalf("begin delete with failed pricing state error = %v, want coverage incomplete", err)
	}
	var rawCount int64
	if err := db.QueryRow(`select count(*) from usage_events`).Scan(&rawCount); err != nil {
		t.Fatalf("count raw events after rejected delete: %v", err)
	}
	if rawCount != 3 {
		t.Fatalf("raw events after rejected delete = %d, want 3", rawCount)
	}
}

// Repository fixtures exercise database gates without real filesystem contents.
// Service tests use the production verifier and its per-batch file-version checks.
func archiveTestFileVerifier(context.Context, Run, []Segment) (DeleteFileCheck, error) {
	return func(context.Context) error { return nil }, nil
}

func prepareVerifiedArchiveRun(t *testing.T, runID string) (*sql.DB, *Repository, Run) {
	t.Helper()
	return prepareVerifiedArchiveRunWithEvents(t, runID, archiveTestEvents()[:2], 2_500)
}

func prepareVerifiedArchiveRunWithEvents(t *testing.T, runID string, events []model.UsageEvent, cutoffMS int64) (*sql.DB, *Repository, Run) {
	t.Helper()
	db := openArchiveTestDB(t)
	ctx := context.Background()
	if _, err := usageevent.New(db).InsertBatch(ctx, events); err != nil {
		t.Fatalf("insert usage events: %v", err)
	}
	repository := New(db)
	run, err := repository.CreateRun(ctx, runID, cutoffMS, 50_000)
	if err != nil {
		t.Fatalf("create archive run: %v", err)
	}
	if _, err := repository.BeginArchive(ctx, run.ID, 50_001); err != nil {
		t.Fatalf("begin archive: %v", err)
	}
	records, err := repository.Records(ctx, run.ID, 0, 100, 1<<30)
	if err != nil {
		t.Fatalf("read archive records: %v", err)
	}
	if _, err := repository.RecordSegment(
		ctx,
		run.ID,
		archiveTestSegment(run.ID, records),
		archiveRecordRefs(records),
		50_002,
	); err != nil {
		t.Fatalf("record archive segment: %v", err)
	}
	if _, err := repository.MarkArchived(
		ctx,
		run.ID,
		"archive-digest",
		run.ID+"/manifest.json",
		"manifest-sha256",
		50_003,
	); err != nil {
		t.Fatalf("mark archived: %v", err)
	}
	catchUpHourlyAggregate(t, ctx, db, 50_004)
	if _, err := repository.BeginVerification(ctx, run.ID, 50_005); err != nil {
		t.Fatalf("begin verification: %v", err)
	}
	run, err = repository.MarkVerified(ctx, run.ID, 50_006)
	if err != nil {
		t.Fatalf("mark verified: %v", err)
	}
	catchUpDeleteReadiness(t, ctx, db, 50_007)
	return db, repository, run
}

func catchUpHourlyAggregate(t *testing.T, ctx context.Context, db *sql.DB, nowMS int64) {
	t.Helper()
	repository := usageaggregate.New(db)
	for attempt := 0; attempt < 10; attempt++ {
		result, err := repository.CatchUp(ctx, 100, nowMS+int64(attempt))
		if err != nil {
			t.Fatalf("catch up hourly aggregate: %v", err)
		}
		if !result.Pending {
			return
		}
	}
	t.Fatal("hourly aggregate catch-up remained pending")
}

func catchUpDeleteReadiness(t *testing.T, ctx context.Context, db *sql.DB, nowMS int64) {
	t.Helper()
	canonical := identityprojection.New(db)
	for attempt := 0; attempt < 10; attempt++ {
		result, err := canonical.CatchUp(ctx, 100, nowMS+int64(attempt))
		if err != nil {
			t.Fatalf("catch up canonical identity: %v", err)
		}
		if !result.Pending {
			break
		}
		if attempt == 9 {
			t.Fatal("canonical identity catch-up remained pending")
		}
	}
	pricing := usagepricing.New(db)
	for attempt := 0; attempt < 10; attempt++ {
		result, err := pricing.CatchUp(ctx, 100, nowMS+int64(attempt))
		if err != nil {
			t.Fatalf("catch up pricing: %v", err)
		}
		if !result.Pending {
			break
		}
		if attempt == 9 {
			t.Fatal("pricing catch-up remained pending")
		}
	}
	cube := usagecube.New(db)
	for attempt := range 10 {
		result, err := cube.CatchUp(ctx, 100, nowMS+50+int64(attempt))
		if err != nil {
			t.Fatalf("catch up analytics cube: %v", err)
		}
		if !result.Pending {
			break
		}
		if attempt == 9 {
			t.Fatal("analytics cube catch-up remained pending")
		}
	}

	monitoring := usagemonitoring.New(db)
	for _, catchUp := range []struct {
		name string
		run  func(context.Context, int, int64) (usagemonitoring.CatchUpResult, error)
	}{
		{name: "stats", run: monitoring.CatchUpStats},
		{name: "metadata", run: monitoring.CatchUpMetadata},
		{name: "projection", run: monitoring.CatchUpProjection},
		{name: "codex legacy identity evidence", run: monitoring.CatchUpCodexLegacyIdentityEvidence},
	} {
		completed := false
		for attempt := 0; attempt < 10; attempt++ {
			result, err := catchUp.run(ctx, 100, nowMS+100+int64(attempt))
			if err != nil {
				t.Fatalf("catch up monitoring %s: %v", catchUp.name, err)
			}
			if !result.Pending {
				completed = true
				break
			}
		}
		if !completed {
			t.Fatalf("monitoring %s catch-up remained pending", catchUp.name)
		}
	}

	rollups := usagerollup.New(db)
	for _, catchUp := range []struct {
		name string
		run  func(context.Context, int, int64) (usagerollup.CatchUpResult, error)
	}{
		{name: "account history", run: rollups.CatchUpAccountHistory},
	} {
		completed := false
		for attempt := 0; attempt < 10; attempt++ {
			result, err := catchUp.run(ctx, 100, nowMS+200+int64(attempt))
			if err != nil {
				t.Fatalf("catch up %s: %v", catchUp.name, err)
			}
			if !result.Pending {
				completed = true
				break
			}
		}
		if !completed {
			t.Fatalf("%s catch-up remained pending", catchUp.name)
		}
	}
}

// TestRawCoverageReportsThePermanentlyIncompleteDays proves the read path never
// presents a marked day as complete: the counts still describe what the store
// holds, and the mark is reported beside them.
func TestRawCoverageReportsThePermanentlyIncompleteDays(t *testing.T) {
	db := openArchiveTestDB(t)
	ctx := context.Background()
	repository := New(db)
	dayMS := int64(24 * 60 * 60 * 1000)
	markedDay := int64(2) // 1970-01-03
	cleanDay := int64(3)  // 1970-01-04
	for _, day := range []int64{markedDay, cleanDay} {
		if _, err := db.ExecContext(ctx, `insert into usage_archive_deleted_coverage_daily (
			utc_day, deleted_event_count, min_timestamp_ms, max_timestamp_ms
		) values (?, 4, ?, ?)`, day, day*dayMS, day*dayMS); err != nil {
			t.Fatalf("seed coverage day %d: %v", day, err)
		}
	}
	from, to := dayMS, dayMS*5
	clean, err := repository.RawCoverage(ctx, from, to)
	if err != nil {
		t.Fatalf("read coverage before a mark: %v", err)
	}
	if clean.Incomplete || len(clean.IncompleteDays) != 0 {
		t.Fatalf("coverage before a mark = %#v, want no incomplete report", clean)
	}
	if clean.RawDeletedEventCount != 8 {
		t.Fatalf("deleted count = %d, want the seeded 8", clean.RawDeletedEventCount)
	}

	if _, err := coverageincomplete.New(db).Mark(ctx, []coverageincomplete.Day{
		{Day: "1970-01-03", Reason: coverageincomplete.ReasonReconcileMismatch},
	}, 1); err != nil {
		t.Fatalf("mark the day: %v", err)
	}
	reported, err := repository.RawCoverage(ctx, from, to)
	if err != nil {
		t.Fatalf("read coverage after a mark: %v", err)
	}
	if !reported.Incomplete || len(reported.IncompleteDays) != 1 {
		t.Fatalf("coverage after a mark = %#v, want one incomplete day", reported)
	}
	if reported.IncompleteDays[0].Day != "1970-01-03" ||
		reported.IncompleteDays[0].Reason != coverageincomplete.ReasonReconcileMismatch {
		t.Fatalf("incomplete day = %#v, want 1970-01-03 with its reason", reported.IncompleteDays[0])
	}
	// The mark is evidence beside the numbers, not a correction of them.
	if reported.RawDeletedEventCount != clean.RawDeletedEventCount ||
		reported.MinDeletedTimestampMS != clean.MinDeletedTimestampMS ||
		reported.MaxDeletedTimestampMS != clean.MaxDeletedTimestampMS {
		t.Fatalf("counts changed with the mark: %#v vs %#v", reported, clean)
	}
	// A range that excludes the marked day stays complete.
	narrow, err := repository.RawCoverage(ctx, dayMS*4, dayMS*5)
	if err != nil {
		t.Fatalf("read the unmarked range: %v", err)
	}
	if narrow.Incomplete || len(narrow.IncompleteDays) != 0 {
		t.Fatalf("unmarked range = %#v, want no incomplete report", narrow)
	}
}

func TestRawCoverageBoundsTxSkipsUsageEvents(t *testing.T) {
	ctx := context.Background()
	// Delete the first two events, retaining the third in the same query range.
	db, repo, run := prepareVerifiedArchiveRunWithEvents(t, "bounds-tx", archiveTestEvents(), 2_500)
	if _, err := repo.BeginDelete(ctx, run.ID, 50_008); err != nil {
		t.Fatal(err)
	}
	if del, err := repo.DeleteBatch(ctx, run.ID, 10, 50_009, archiveTestFileVerifier); err != nil || !del.Completed || del.Deleted != 2 {
		t.Fatalf("delete batch = %+v, err = %v", del, err)
	}
	mark := coverageincomplete.Day{Day: "1970-01-01", Reason: coverageincomplete.ReasonReconcileMismatch}
	if _, err := coverageincomplete.New(db).Mark(ctx, []coverageincomplete.Day{mark}, 50_010); err != nil {
		t.Fatal(err)
	}
	const from, to = 500, 3_500
	exact, err := repo.RawCoverage(ctx, from, to)
	if err != nil || exact.RawEventCount != 1 {
		t.Fatalf("retained count = %d, err = %v", exact.RawEventCount, err)
	}

	// In the same snapshot only the exact path should need the raw table.
	archiveTestExec(t, db, `drop table usage_events`)
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	got, err := repo.RawCoverageBoundsTx(ctx, tx, from, to)
	if err != nil || got.RawDeletedEventCount != 2 || got.MinDeletedTimestampMS != 1_000 || got.MaxDeletedTimestampMS != 2_000 ||
		!got.Incomplete || len(got.IncompleteDays) != 1 || got.IncompleteDays[0].Day != mark.Day || got.IncompleteDays[0].Reason != mark.Reason {
		t.Fatalf("bounds without usage_events = %+v, err = %v", got, err)
	}
	if deleted, err := repo.HasDeletedRawTx(ctx, tx, 1_001, 2_000); err != nil || deleted {
		t.Fatalf("sparse gap deleted = %v, err = %v", deleted, err)
	}
	if _, err := repo.RawCoverageTx(ctx, tx, from, to); err == nil || !strings.Contains(err.Error(), "usage_events") {
		t.Fatalf("expected missing usage_events on exact read, got %v", err)
	}
}

func openArchiveTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func BenchmarkRawCoverage100k(b *testing.B) {
	for _, deleted := range []bool{false, true} {
		name := "uncleaned"
		if deleted {
			name = "deleted"
		}
		b.Run(name, func(b *testing.B) {
			db, err := sql.Open("sqlite", filepath.Join(b.TempDir(), "coverage.sqlite"))
			if err != nil {
				b.Fatal(err)
			}
			defer db.Close()
			for _, statement := range []string{
				`create table usage_events (id integer primary key, timestamp_ms integer not null)`,
				`create table usage_archive_event_refs (event_hash text primary key, timestamp_ms integer not null, raw_deleted_at_ms integer)`,
				`create index idx_usage_archive_event_refs_timestamp_deleted on usage_archive_event_refs(timestamp_ms, raw_deleted_at_ms)`,
				`create table usage_archive_deleted_coverage_daily (utc_day integer primary key, deleted_event_count integer not null, min_timestamp_ms integer not null, max_timestamp_ms integer not null)`,
			} {
				if _, err := db.Exec(statement); err != nil {
					b.Fatal(err)
				}
			}
			start := time.Date(2026, time.August, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
			tx, err := db.Begin()
			if err != nil {
				b.Fatal(err)
			}
			insert, err := tx.Prepare(`insert into usage_archive_event_refs(event_hash, timestamp_ms, raw_deleted_at_ms) values (?, ?, ?)`)
			if err != nil {
				b.Fatal(err)
			}
			insertRaw, err := tx.Prepare(`insert into usage_events(id, timestamp_ms) values (?, ?)`)
			if err != nil {
				b.Fatal(err)
			}
			for i := 0; i < 100_000; i++ {
				var deletedAt any
				if deleted {
					deletedAt = start + 31*24*time.Hour.Milliseconds()
				}
				timestampMS := start + int64(i)*30*24*time.Hour.Milliseconds()/100_000
				if _, err := insert.Exec(fmt.Sprintf("event-%d", i), timestampMS, deletedAt); err != nil {
					b.Fatal(err)
				}
				if _, err := insertRaw.Exec(i+1, timestampMS); err != nil {
					b.Fatal(err)
				}
			}
			if err := insert.Close(); err != nil {
				b.Fatal(err)
			}
			if err := insertRaw.Close(); err != nil {
				b.Fatal(err)
			}
			if err := tx.Commit(); err != nil {
				b.Fatal(err)
			}
			if deleted {
				if _, err := db.Exec(`delete from usage_events`); err != nil {
					b.Fatal(err)
				}
			}
			if _, err := db.Exec(`insert into usage_archive_deleted_coverage_daily
				select timestamp_ms / 86400000, count(*), min(timestamp_ms), max(timestamp_ms)
				from usage_archive_event_refs where raw_deleted_at_ms is not null group by timestamp_ms / 86400000`); err != nil {
				b.Fatal(err)
			}
			if _, err := db.Exec(`vacuum`); err != nil {
				b.Fatal(err)
			}
			coverage := New(db)
			fromMS, toMS := start+1_000, start+30*24*time.Hour.Milliseconds()-1_000
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := coverage.RawCoverage(context.Background(), fromMS, toMS); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestRawCoverageBoundsSkipsRetainedEvents(t *testing.T) {
	db := openArchiveTestDB(t)
	ctx := context.Background()
	repo := New(db)
	from, to := 2*utcDayMS, 3*utcDayMS
	archiveTestExec(t, db, `insert into usage_events (event_hash, timestamp_ms, timestamp, model, created_at_ms)
		values ('live', ?, '1970-01-03T00:00:00Z', 'test', 1)`, from)
	archiveTestExec(t, db, `insert into usage_archive_deleted_coverage_daily
		(utc_day, deleted_event_count, min_timestamp_ms, max_timestamp_ms) values (2, 2, ?, ?)`, from+1, to-1)
	mark := coverageincomplete.Day{Day: "1970-01-03", Reason: coverageincomplete.ReasonReconcileMismatch}
	if _, err := coverageincomplete.New(db).Mark(ctx, []coverageincomplete.Day{mark}, 1); err != nil {
		t.Fatal(err)
	}
	exact, err := repo.RawCoverage(ctx, from, to)
	if err != nil || exact.RawEventCount != 1 {
		t.Fatalf("exact coverage = %+v, err = %v", exact, err)
	}

	// Even with deletions, reading the bounds must not depend on the raw table.
	archiveTestExec(t, db, `drop table usage_events`)
	got, err := repo.RawCoverageBounds(ctx, from, to)
	if err != nil || got.FromTimestampMS != from || got.ToTimestampMS != to || got.RawEventCount != 0 ||
		got.RawDeletedEventCount != 2 || got.MinDeletedTimestampMS != from+1 ||
		got.MaxDeletedTimestampMS != to-1 || !got.Incomplete || len(got.IncompleteDays) != 1 ||
		got.IncompleteDays[0].Day != mark.Day || got.IncompleteDays[0].Reason != mark.Reason {
		t.Fatalf("coverage bounds = %+v, err = %v", got, err)
	}
}

func TestRawCoverageDailyAndPartialEdgesMatchExactRefs(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "coverage.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, statement := range []string{
		`create table usage_events (id integer primary key, timestamp_ms integer not null)`,
		`create index usage_events_timestamp on usage_events(timestamp_ms)`,
		`create table usage_archive_event_refs (event_hash text primary key, timestamp_ms integer not null, raw_deleted_at_ms integer)`,
		`create index idx_usage_archive_event_refs_timestamp_deleted on usage_archive_event_refs(timestamp_ms, raw_deleted_at_ms)`,
		`create table usage_archive_deleted_coverage_daily (utc_day integer primary key, deleted_event_count integer not null, min_timestamp_ms integer not null, max_timestamp_ms integer not null)`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Date(2026, time.August, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	day := int64(24 * time.Hour / time.Millisecond)
	assertExact := func(name string, fromMS, toMS int64) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			got, err := New(db).RawCoverage(context.Background(), fromMS, toMS)
			if err != nil {
				t.Fatal(err)
			}
			var count, minMS, maxMS int64
			if err := db.QueryRow(`select count(*), coalesce(min(timestamp_ms), 0), coalesce(max(timestamp_ms), 0)
				from usage_archive_event_refs where raw_deleted_at_ms is not null and timestamp_ms >= ? and timestamp_ms < ?`,
				fromMS, toMS).Scan(&count, &minMS, &maxMS); err != nil {
				t.Fatal(err)
			}
			if got.RawDeletedEventCount != count || got.MinDeletedTimestampMS != minMS || got.MaxDeletedTimestampMS != maxMS {
				t.Fatalf("coverage = %#v, exact=(%d,%d,%d)", got, count, minMS, maxMS)
			}
		})
	}
	assertExact("no archive", start, start+day)
	if _, err := db.Exec(`insert into usage_archive_event_refs values ('undeleted', ?, null)`, start+10); err != nil {
		t.Fatal(err)
	}
	assertExact("archive without deletion", start, start+day)
	for i, timestamp := range []int64{
		start + 20, start + day/2, start + day + 20, start + 2*day + 100,
		start + 3*day + 300, start + 3*day + day/2, start + 4*day + 50,
	} {
		if _, err := db.Exec(`insert into usage_archive_event_refs values (?, ?, 1)`, fmt.Sprintf("deleted-%d", i), timestamp); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`insert into usage_archive_deleted_coverage_daily
		select timestamp_ms / 86400000, count(*), min(timestamp_ms), max(timestamp_ms)
		from usage_archive_event_refs where raw_deleted_at_ms is not null group by timestamp_ms / 86400000`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name         string
		fromMS, toMS int64
	}{
		{"deleted raw", start, start + 5*day},
		{"one full UTC day", start + day, start + 2*day},
		{"multiple full UTC days", start + day, start + 4*day},
		{"partial first day", start + day + 10, start + 4*day},
		{"partial last day", start + day, start + 4*day + 100},
		{"both partial days", start + 10, start + 4*day + 100},
		{"daily and edge refs", start + day/2 + 1, start + 4*day + 51},
	} {
		assertExact(tc.name, tc.fromMS, tc.toMS)
	}
}

func archiveTestExec(t *testing.T, db *sql.DB, statement string, args ...any) {
	t.Helper()
	if _, err := db.Exec(statement, args...); err != nil {
		t.Fatalf("execute archive test mutation: %v", err)
	}
}

func archiveTestString(t *testing.T, db *sql.DB, query string, args ...any) string {
	t.Helper()
	var value string
	if err := db.QueryRow(query, args...).Scan(&value); err != nil {
		t.Fatalf("read archive test value: %v", err)
	}
	return value
}

func canonicalArchiveTestHash(raw string) string {
	if usage.IsCanonicalSHA256Hex(raw) {
		return raw
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func archiveTestEvents() []model.UsageEvent {
	return []model.UsageEvent{
		{
			RequestID:            "request-1",
			EventHash:            canonicalArchiveTestHash("archive-event-1"),
			TimestampMS:          1_000,
			Timestamp:            time.UnixMilli(1_000).UTC().Format(time.RFC3339Nano),
			Provider:             "xai",
			ExecutorType:         "XAIExecutor",
			Model:                "grok-test",
			Endpoint:             "POST /v1/responses",
			Method:               "POST",
			Path:                 "/v1/responses",
			ClientIP:             "198.51.100.10",
			XForwardedFor:        "203.0.113.7, 198.51.100.10",
			UserAgent:            "cpamp-archive-test/1.0",
			InputTokens:          10,
			OutputTokens:         5,
			TotalTokens:          15,
			Failed:               true,
			FailStatusCode:       429,
			FailSummary:          "rate limited",
			FailBody:             `{"error":{"code":"rate_limit"}}`,
			ResponseMetadataJSON: `{"trace":{"request_id":"trace-1"}}`,
			RawJSON:              `{"request":{"model":"grok-test"}}`,
			CreatedAtMS:          1_000,
		},
		{
			RequestID:    "request-2",
			EventHash:    canonicalArchiveTestHash("archive-event-2"),
			TimestampMS:  2_000,
			Timestamp:    time.UnixMilli(2_000).UTC().Format(time.RFC3339Nano),
			Provider:     "codex",
			ExecutorType: "CodexExecutor",
			Model:        "gpt-test",
			Endpoint:     "POST /v1/responses",
			InputTokens:  20,
			OutputTokens: 10,
			TotalTokens:  30,
			CreatedAtMS:  2_000,
		},
		{
			RequestID:    "request-3",
			EventHash:    canonicalArchiveTestHash("archive-event-3"),
			TimestampMS:  3_000,
			Timestamp:    time.UnixMilli(3_000).UTC().Format(time.RFC3339Nano),
			Provider:     "gemini",
			ExecutorType: "GeminiExecutor",
			Model:        "gemini-test",
			Endpoint:     "POST /v1/generate",
			InputTokens:  30,
			OutputTokens: 15,
			TotalTokens:  45,
			CreatedAtMS:  3_000,
		},
	}
}

func archiveTestSegment(runID string, records []Record) Segment {
	var uncompressed int64
	minTimestamp := records[0].TimestampMS
	maxTimestamp := records[0].TimestampMS
	for _, record := range records {
		uncompressed += int64(len(record.Payload) + 1)
		minTimestamp = min(minTimestamp, record.TimestampMS)
		maxTimestamp = max(maxTimestamp, record.TimestampMS)
	}
	return Segment{
		RunID:             runID,
		Sequence:          1,
		Status:            SegmentStatusPublished,
		FileName:          fmt.Sprintf("%s/segment-000001.jsonl.gz", runID),
		FirstEventID:      records[0].EventID,
		LastEventID:       records[len(records)-1].EventID,
		MinTimestampMS:    minTimestamp,
		MaxTimestampMS:    maxTimestamp,
		EventCount:        int64(len(records)),
		UncompressedBytes: uncompressed,
		CompressedBytes:   max(uncompressed/2, 1),
		ContentSHA256:     "segment-sha256",
		EventHashDigest:   "event-hash-digest",
	}
}

func archiveRecordRefs(records []Record) []RecordRef {
	refs := make([]RecordRef, 0, len(records))
	for _, record := range records {
		refs = append(refs, RecordRef{EventID: record.EventID, EventHash: record.EventHash})
	}
	return refs
}

func TestRepositoryDeleteAcceptsHourlyAggregateRebuildRevision(t *testing.T) {
	db, repository, run := prepareVerifiedArchiveRun(t, "hourly-rev-"+fmt.Sprint(time.Now().UnixNano()))
	rebuildRev := usageaggregate.StructureRevision + ":rebuild-0123456789abcdef0123456789abcdef"
	archiveTestExec(t, db, `update usage_hourly_aggregate_state set structure_revision = ?
		where aggregate_name = ?`, rebuildRev, usageaggregate.AggregateName)
	archiveTestExec(t, db, `update usage_event_identity_ledger set aggregate_structure_revision = ?`, rebuildRev)

	if _, err := repository.BeginDelete(context.Background(), run.ID, 40_000); err != nil {
		t.Fatalf("begin delete with valid rebuild revision error = %v, want nil", err)
	}

	// Now test malformed rebuild revision
	db2, repo2, run2 := prepareVerifiedArchiveRun(t, "hourly-rev-bad-"+fmt.Sprint(time.Now().UnixNano()))
	archiveTestExec(t, db2, `update usage_hourly_aggregate_state set structure_revision = ?
		where aggregate_name = ?`, usageaggregate.StructureRevision+":rebuild-short", usageaggregate.AggregateName)
	archiveTestExec(t, db2, `update usage_event_identity_ledger set aggregate_structure_revision = ?`, usageaggregate.StructureRevision+":rebuild-short")
	if _, err := repo2.BeginDelete(context.Background(), run2.ID, 40_000); !errors.Is(err, ErrCoverageIncomplete) {
		t.Fatalf("begin delete with malformed rebuild revision error = %v, want coverage incomplete", err)
	}
}

func TestRepositoryPreflightRejectsNoncanonicalEventHash(t *testing.T) {
	db := openArchiveTestDB(t)
	ctx := context.Background()
	legacyHash := "legacy-noncanonical-repo-hash"

	archiveTestExec(t, db, `insert into usage_events (
		event_hash, timestamp_ms, timestamp, model, total_tokens, created_at_ms
	) values (?, ?, ?, ?, ?, ?)`,
		legacyHash, 1_000, "1970-01-01T00:00:01Z", "gpt-test", 100, 1_000,
	)

	repository := New(db)

	// Preview must fail with ErrCoverageIncomplete and ErrUnrestorableEventHash
	_, err := repository.Preview(ctx, 2_000)
	if err == nil {
		t.Fatal("preview succeeded for noncanonical event hash, want error")
	}
	if !errors.Is(err, ErrCoverageIncomplete) {
		t.Fatalf("preview error = %v, want ErrCoverageIncomplete", err)
	}
	if !errors.Is(err, ErrUnrestorableEventHash) {
		t.Fatalf("preview error = %v, want ErrUnrestorableEventHash", err)
	}
	if !strings.Contains(err.Error(), "cannot be restored under the current persistence policy") {
		t.Fatalf("preview error = %v, want policy error message", err)
	}

	// CreateRun must fail with ErrCoverageIncomplete and ErrUnrestorableEventHash
	_, err = repository.CreateRun(ctx, "run-legacy-preflight", 2_000, 10_000)
	if err == nil {
		t.Fatal("create run succeeded for noncanonical event hash, want error")
	}
	if !errors.Is(err, ErrCoverageIncomplete) {
		t.Fatalf("create run error = %v, want ErrCoverageIncomplete", err)
	}
	if !errors.Is(err, ErrUnrestorableEventHash) {
		t.Fatalf("create run error = %v, want ErrUnrestorableEventHash", err)
	}

	// Verify no run was inserted
	active, found, err := repository.ActiveRun(ctx)
	if err != nil {
		t.Fatalf("active run check: %v", err)
	}
	if found {
		t.Fatalf("active run exists = %#v, want none", active)
	}
}

func TestRepositoryPreflightCanonicalAndNoncanonicalEventHashes(t *testing.T) {
	tests := []struct {
		name      string
		eventHash string
		wantPass  bool
	}{
		{
			name:      "64-char lowercase hex",
			eventHash: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			wantPass:  true,
		},
		{
			name:      "64-char uppercase hex",
			eventHash: "0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF",
			wantPass:  true,
		},
		{
			name:      "64-char mixed-case hex",
			eventHash: "0123456789aBcDeF0123456789AbCdEf0123456789aBcDeF0123456789AbCdEf",
			wantPass:  true,
		},
		{
			name:      "length 63 (short)",
			eventHash: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcde",
			wantPass:  false,
		},
		{
			name:      "length 65 (long)",
			eventHash: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef0",
			wantPass:  false,
		},
		{
			name:      "64-char containing g",
			eventHash: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdeg",
			wantPass:  false,
		},
		{
			name:      "64-char containing z",
			eventHash: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdez",
			wantPass:  false,
		},
		{
			name:      "64-char containing hyphen",
			eventHash: "0123456789abcdef0123456789abcdef-123456789abcdef0123456789abcdef",
			wantPass:  false,
		},
		{
			name:      "64-char containing underscore",
			eventHash: "0123456789abcdef0123456789abcdef_123456789abcdef0123456789abcdef",
			wantPass:  false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db := openArchiveTestDB(t)
			ctx := context.Background()

			archiveTestExec(t, db, `insert into usage_events (
				event_hash, timestamp_ms, timestamp, model, total_tokens, created_at_ms
			) values (?, ?, ?, ?, ?, ?)`,
				tc.eventHash, 1_000, "1970-01-01T00:00:01Z", "gpt-test", 100, 1_000,
			)

			repo := New(db)
			preview, err := repo.Preview(ctx, 2_000)
			if tc.wantPass {
				if err != nil {
					t.Fatalf("preview unexpectedly failed: %v", err)
				}
				if preview.EventCount != 1 {
					t.Fatalf("preview event count = %d, want 1", preview.EventCount)
				}
			} else {
				if err == nil {
					t.Fatal("preview succeeded, want rejection")
				}
				if !errors.Is(err, ErrCoverageIncomplete) {
					t.Fatalf("preview error = %v, want ErrCoverageIncomplete", err)
				}
				if !errors.Is(err, ErrUnrestorableEventHash) {
					t.Fatalf("preview error = %v, want ErrUnrestorableEventHash", err)
				}
			}
		})
	}

	// Also verify CreateRun succeeds with uppercase canonical hash
	t.Run("CreateRun with uppercase canonical hash", func(t *testing.T) {
		db := openArchiveTestDB(t)
		ctx := context.Background()
		upperHash := "0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF"

		archiveTestExec(t, db, `insert into usage_events (
			event_hash, timestamp_ms, timestamp, model, total_tokens, created_at_ms
		) values (?, ?, ?, ?, ?, ?)`,
			upperHash, 1_000, "1970-01-01T00:00:01Z", "gpt-test", 100, 1_000,
		)

		repo := New(db)
		run, err := repo.CreateRun(ctx, "run-upper-preflight", 2_000, 10_000)
		if err != nil {
			t.Fatalf("CreateRun failed for uppercase canonical hash: %v", err)
		}
		if run.EventCount != 1 {
			t.Fatalf("run event count = %d, want 1", run.EventCount)
		}
	})
}

func TestRepositoryPartialArchiveVerifyAndDeleteAcceptsCompletedCacheAccountingRevision(t *testing.T) {
	const rebuildHex = "0123456789abcdef0123456789abcdef"

	for _, tc := range []struct {
		name         string
		baseRevision string
	}{
		{
			name:         "base revision plus completed cache accounting migration",
			baseRevision: usageaggregate.StructureRevision,
		},
		{
			name:         "rebuild revision plus completed cache accounting migration",
			baseRevision: usageaggregate.StructureRevision + ":rebuild-" + rebuildHex,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openArchiveTestDB(t)
			ctx := context.Background()

			// Seed 3 events: cutoff at 2_500 archives events 1..2 while leaving event 3 hot,
			// so hourly aggregate coverage_event_id (3) > run.TargetEventID (2).
			events := archiveTestEvents()
			events[0].Provider = "anthropic"
			events[0].ExecutorType = "ClaudeExecutor"
			events[0].Model = "claude-sonnet-4"
			events[0].InputTokens = 100
			events[0].CacheReadTokens = 30
			events[0].CachedTokens = 30
			events[0].TotalTokens = 135
			events[0].RawJSON = `{"tokens":{"input_tokens":100,"output_tokens":5,"cache_read_tokens":30,"total_tokens":135}}`
			if _, err := usageevent.New(db).InsertBatch(ctx, events); err != nil {
				t.Fatalf("insert usage events: %v", err)
			}
			// Force event 1 into a legacy state requiring cache-accounting-v2 mutation.
			archiveTestExec(t, db, `update usage_events set
				cache_input_mode = '',
				normalized_uncached_input_tokens = null,
				normalized_total_input_tokens = null,
				normalized_cache_read_tokens = null,
				normalized_cache_creation_tokens = null
			where id = 1`)
			archiveTestExec(t, db, `update usage_hourly_aggregate_state set structure_revision = ?
				where aggregate_name = ?`, tc.baseRevision, usageaggregate.AggregateName)
			archiveTestExec(t, db, `update usage_data_migrations set
				status = 'discovering', last_event_id = 0, target_event_id = 0,
				processed_rows = 0, changed_rows = 0, applied_rows = 0,
				started_at_ms = null, updated_at_ms = 0, finished_at_ms = null, last_error = null
			where name = ?`, datamigration.UsageCacheAccountingMigrationName)

			migrations := datamigration.New(db)
			discovered, err := migrations.DiscoverUsageCacheAccounting(ctx)
			if err != nil {
				t.Fatalf("discover cache accounting migration: %v", err)
			}
			if discovered.Status != datamigration.StatusPending || discovered.StartedAtMS <= 0 || discovered.TargetEventID <= 0 {
				t.Fatalf("unexpected discovered migration state: %#v", discovered)
			}
			var migrationState datamigration.State
			for attempt := range 20 {
				result, err := migrations.RunUsageCacheAccountingBatch(ctx, 10)
				if err != nil {
					t.Fatalf("run cache accounting migration batch %d: %v", attempt+1, err)
				}
				migrationState = result.State
				if result.Completed {
					break
				}
			}
			if migrationState.Status != datamigration.StatusCompleted || migrationState.ChangedRows == 0 {
				t.Fatalf("migration did not complete with changes: %#v", migrationState)
			}

			wantRevision := tc.baseRevision + usageaggregate.CacheAccountingV2RevisionMarker(
				migrationState.StartedAtMS,
				migrationState.TargetEventID,
			)
			gotRevision := archiveTestString(t, db, `select structure_revision
				from usage_hourly_aggregate_state where aggregate_name = ?`, usageaggregate.AggregateName)
			if gotRevision != wantRevision {
				t.Fatalf("hourly aggregate structure_revision = %q, want %q", gotRevision, wantRevision)
			}

			catchUpHourlyAggregate(t, ctx, db, 50_000)
			catchUpDeleteReadiness(t, ctx, db, 50_020)

			repo := New(db)
			run, err := repo.CreateRun(ctx, "partial-v2-"+fmt.Sprint(time.Now().UnixNano()), 2_500, 50_100)
			if err != nil {
				t.Fatalf("create partial archive run: %v", err)
			}
			if run.EventCount != 2 || run.TargetEventID != 2 {
				t.Fatalf("partial archive run = %#v, want 2 events targeting id 2", run)
			}
			if _, err := repo.BeginArchive(ctx, run.ID, 50_101); err != nil {
				t.Fatalf("begin archive: %v", err)
			}
			records, err := repo.Records(ctx, run.ID, 0, 100, 1<<30)
			if err != nil {
				t.Fatalf("read archive records: %v", err)
			}
			if _, err := repo.RecordSegment(ctx, run.ID, archiveTestSegment(run.ID, records), archiveRecordRefs(records), 50_102); err != nil {
				t.Fatalf("record segment: %v", err)
			}
			if _, err := repo.MarkArchived(ctx, run.ID, "archive-digest", run.ID+"/manifest.json", "manifest-sha256", 50_103); err != nil {
				t.Fatalf("mark archived: %v", err)
			}
			if _, err := repo.BeginVerification(ctx, run.ID, 50_104); err != nil {
				t.Fatalf("begin verification: %v", err)
			}

			var aggCoverage int64
			if err := db.QueryRowContext(ctx, `select coverage_event_id
				from usage_hourly_aggregate_state where aggregate_name = ?`, usageaggregate.AggregateName).Scan(&aggCoverage); err != nil {
				t.Fatalf("read aggregate coverage: %v", err)
			}
			if aggCoverage <= run.TargetEventID {
				t.Fatalf("aggregate coverage=%d, want > run.TargetEventID=%d", aggCoverage, run.TargetEventID)
			}

			verified, err := repo.MarkVerified(ctx, run.ID, 50_105)
			if err != nil {
				t.Fatalf("MarkVerified with completed cache-accounting-v2 revision failed: %v", err)
			}
			if verified.Status != StatusVerified {
				t.Fatalf("verified status = %q, want %q", verified.Status, StatusVerified)
			}

			if _, err := repo.BeginDelete(ctx, run.ID, 50_106); err != nil {
				t.Fatalf("BeginDelete with completed cache-accounting-v2 revision failed: %v", err)
			}
			deleted, err := repo.DeleteBatch(ctx, run.ID, 10, 50_107, archiveTestFileVerifier)
			if err != nil {
				t.Fatalf("DeleteBatch with completed cache-accounting-v2 revision failed: %v", err)
			}
			if !deleted.Completed || deleted.Run.Status != StatusCompleted || deleted.Run.DeletedEventCount != 2 {
				t.Fatalf("deleted result = %#v, want completed with 2 deleted events", deleted)
			}

			var remainingRaw int64
			if err := db.QueryRowContext(ctx, `select count(*) from usage_events`).Scan(&remainingRaw); err != nil {
				t.Fatalf("count remaining raw events: %v", err)
			}
			if remainingRaw != 1 {
				t.Fatalf("remaining raw events = %d, want 1 hot event preserved", remainingRaw)
			}
		})
	}
}

func TestRepositoryVerifyAndDeleteRejectInvalidCacheAccountingRevisionAndCoverage(t *testing.T) {
	const (
		startedAtMS = int64(1700000000000)
		targetID    = int64(2)
	)
	marker := usageaggregate.CacheAccountingV2RevisionMarker(startedAtMS, targetID)
	validRev := usageaggregate.StructureRevision + marker

	setupArchivedWithMigrationRev := func(t *testing.T, suffix string) (*sql.DB, *Repository, Run) {
		t.Helper()
		db, repo, verifiedRun := prepareVerifiedArchiveRun(t, "v2-reject-"+suffix)
		ctx := context.Background()
		archiveTestExec(t, db, `update usage_data_migrations set
			status = ?, started_at_ms = ?, target_event_id = ?, last_event_id = ?
		where name = ?`, datamigration.StatusCompleted, startedAtMS, targetID, targetID, datamigration.UsageCacheAccountingMigrationName)
		archiveTestExec(t, db, `update usage_hourly_aggregate_state set structure_revision = ?
			where aggregate_name = ?`, validRev, usageaggregate.AggregateName)
		archiveTestExec(t, db, `update usage_event_identity_ledger set aggregate_structure_revision = ?`, validRev)
		// Reset run back to verifying so we can test both MarkVerified and BeginDelete gates cleanly.
		archiveTestExec(t, db, `update usage_archive_runs set status = ?, verified_at_ms = null where id = ?`, StatusVerifying, verifiedRun.ID)
		run, err := repo.Run(ctx, verifiedRun.ID)
		if err != nil {
			t.Fatalf("reload verifying run: %v", err)
		}
		return db, repo, run
	}

	tests := []struct {
		name              string
		mutate            func(*testing.T, *sql.DB, Run)
		wantVerifyErrText string
	}{
		{
			name: "mismatched migration started_at_ms",
			mutate: func(t *testing.T, db *sql.DB, _ Run) {
				archiveTestExec(t, db, `update usage_data_migrations set started_at_ms = ? where name = ?`,
					startedAtMS+1, datamigration.UsageCacheAccountingMigrationName)
			},
			wantVerifyErrText: "incompatible structure revision",
		},
		{
			name: "mismatched migration target_event_id",
			mutate: func(t *testing.T, db *sql.DB, _ Run) {
				archiveTestExec(t, db, `update usage_data_migrations set target_event_id = ? where name = ?`,
					targetID+1, datamigration.UsageCacheAccountingMigrationName)
			},
			wantVerifyErrText: "incompatible structure revision",
		},
		{
			name: "uncompleted cache accounting migration",
			mutate: func(t *testing.T, db *sql.DB, _ Run) {
				archiveTestExec(t, db, `update usage_data_migrations set status = ? where name = ?`,
					datamigration.StatusRunning, datamigration.UsageCacheAccountingMigrationName)
			},
			wantVerifyErrText: "incompatible structure revision",
		},
		{
			name: "missing cache accounting migration row",
			mutate: func(t *testing.T, db *sql.DB, _ Run) {
				archiveTestExec(t, db, `delete from usage_data_migrations where name = ?`,
					datamigration.UsageCacheAccountingMigrationName)
			},
			wantVerifyErrText: "incompatible structure revision",
		},
		{
			name: "missing identity ledger coverage for migration revision",
			mutate: func(t *testing.T, db *sql.DB, _ Run) {
				archiveTestExec(t, db, `update usage_event_identity_ledger set aggregate_structure_revision = ?`,
					usageaggregate.StructureRevision)
			},
			wantVerifyErrText: "identity coverage=0",
		},
		{
			name: "mismatched persisted aggregate revision setting",
			mutate: func(t *testing.T, db *sql.DB, _ Run) {
				archiveTestExec(t, db, `insert into settings(key, value, updated_at_ms) values (?, ?, 1)
					on conflict(key) do update set value = excluded.value, updated_at_ms = excluded.updated_at_ms`,
					datamigration.UsageCacheAccountingAggregateRevisionKey,
					usageaggregate.StructureRevision+usageaggregate.CacheAccountingV2RevisionMarker(startedAtMS+99, targetID),
				)
			},
			wantVerifyErrText: "incompatible structure revision",
		},
		{
			name: "hourly aggregate coverage below target",
			mutate: func(t *testing.T, db *sql.DB, run Run) {
				archiveTestExec(t, db, `update usage_hourly_aggregate_state set coverage_event_id = ?
					where aggregate_name = ?`, run.TargetEventID-1, usageaggregate.AggregateName)
			},
			wantVerifyErrText: "coverage watermark below run target",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			db, repo, run := setupArchivedWithMigrationRev(t, fmt.Sprint(time.Now().UnixNano()))
			tc.mutate(t, db, run)

			if _, err := repo.MarkVerified(ctx, run.ID, 60_000); !errors.Is(err, ErrCoverageIncomplete) {
				t.Fatalf("MarkVerified error = %v, want ErrCoverageIncomplete", err)
			} else if !strings.Contains(err.Error(), tc.wantVerifyErrText) {
				t.Fatalf("MarkVerified error = %q, want substring %q", err.Error(), tc.wantVerifyErrText)
			}

			// Even if the run were already marked verified, BeginDelete must still reject it.
			archiveTestExec(t, db, `update usage_archive_runs set status = ?, verified_at_ms = 60000 where id = ?`, StatusVerified, run.ID)
			if _, err := repo.BeginDelete(ctx, run.ID, 60_001); !errors.Is(err, ErrCoverageIncomplete) {
				t.Fatalf("BeginDelete error = %v, want ErrCoverageIncomplete", err)
			}
		})
	}
}

func TestValidateHourlyAggregateCoverageDiagnostics(t *testing.T) {
	validMigration := cacheAccountingMigrationCoverageState{
		Exists:        true,
		Status:        datamigration.StatusCompleted,
		StartedAtMS:   1700000000000,
		TargetEventID: 10,
	}

	tests := []struct {
		name        string
		state       hourlyAggregateCoverageState
		wantPhrase  string
		wantContext string
	}{
		{
			name: "incompatible schema version",
			state: hourlyAggregateCoverageState{
				SchemaVersion:     99,
				StructureRevision: usageaggregate.StructureRevision,
				Status:            derivedStatusReady,
				CoverageEventID:   10,
			},
			wantPhrase:  "incompatible schema version",
			wantContext: "schema=99",
		},
		{
			name: "incompatible structure revision",
			state: hourlyAggregateCoverageState{
				SchemaVersion:     usageaggregate.SchemaVersion,
				StructureRevision: "stale-revision",
				Status:            derivedStatusReady,
				CoverageEventID:   10,
			},
			wantPhrase:  "incompatible structure revision",
			wantContext: `revision="stale-revision"`,
		},
		{
			name: "status not archive-ready",
			state: hourlyAggregateCoverageState{
				SchemaVersion:     usageaggregate.SchemaVersion,
				StructureRevision: usageaggregate.StructureRevision,
				Status:            "backfilling",
				CoverageEventID:   10,
			},
			wantPhrase:  "status is not archive-ready",
			wantContext: "status=backfilling",
		},
		{
			name: "coverage watermark below run target",
			state: hourlyAggregateCoverageState{
				SchemaVersion:     usageaggregate.SchemaVersion,
				StructureRevision: usageaggregate.StructureRevision,
				Status:            derivedStatusReady,
				CoverageEventID:   9,
			},
			wantPhrase:  "coverage watermark below run target",
			wantContext: "coverage=9 target=10",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateHourlyAggregateCoverage(Run{TargetEventID: 10}, tc.state, validMigration)
			if !errors.Is(err, ErrCoverageIncomplete) {
				t.Fatalf("error = %v, want ErrCoverageIncomplete", err)
			}
			msg := err.Error()
			for _, required := range []string{tc.wantPhrase, tc.wantContext, "coverage=", "target=", "schema=", "revision=", "status="} {
				if !strings.Contains(msg, required) {
					t.Fatalf("diagnostic error %q missing %q", msg, required)
				}
			}
		})
	}
}

func TestRepositoryPartialArchiveSurvivesNoOpSemanticsRediscoveryAfterCacheAccountingMutation(t *testing.T) {
	insertNoOpSemanticsCandidate := func(t *testing.T, db *sql.DB) {
		t.Helper()
		archiveTestExec(t, db, `insert into usage_events (
			event_hash, timestamp_ms, timestamp, provider, executor_type, model,
			cache_input_mode, input_tokens, output_tokens, reasoning_tokens,
			cached_tokens, cache_tokens, cache_read_tokens, cache_creation_tokens,
			normalized_uncached_input_tokens, normalized_total_input_tokens,
			normalized_cache_read_tokens, normalized_cache_creation_tokens,
			total_tokens, raw_json, created_at_ms
		) values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			canonicalArchiveTestHash("noop-rediscovery-hot-event"),
			int64(4_000),
			"1970-01-01T00:00:04Z",
			"workbuddy",
			"executorAdapter",
			"Deepseek-V4.1-Flash",
			"separate_from_input",
			int64(233705),
			int64(1148),
			int64(458),
			int64(232576),
			int64(0),
			int64(232576),
			int64(0),
			int64(233705),
			int64(466281),
			int64(232576),
			int64(0),
			int64(234854),
			`{"tokens":{"input_tokens":233705,"output_tokens":1148,"reasoning_tokens":458,"cached_tokens":232576,"cache_read_tokens":232576,"cache_creation_tokens":0,"total_tokens":234854},"accounting_version":2,"token_breakdown":{"schema_version":2,"quality":"complete","total_tokens":234853,"input":{"total_tokens":233705,"uncached_tokens":1129,"cache_read_tokens":232576,"cache_write_tokens":0},"output":{"total_tokens":1148,"non_reasoning_tokens":690,"reasoning_tokens":458},"unclassified_tokens":0}}`,
			int64(4_000),
		)
	}

	runMigrationToCompletion := func(t *testing.T, ctx context.Context, migrations datamigration.Repository) datamigration.State {
		t.Helper()
		var state datamigration.State
		for attempt := range 20 {
			result, err := migrations.RunUsageCacheAccountingBatch(ctx, 10)
			if err != nil {
				t.Fatalf("run cache accounting migration batch %d: %v", attempt+1, err)
			}
			state = result.State
			if result.Completed {
				return state
			}
		}
		t.Fatalf("migration did not complete: %#v", state)
		return state
	}

	verifyAndDeletePartialRun := func(t *testing.T, ctx context.Context, db *sql.DB, runID string, expectedRemainingRaw int64) {
		t.Helper()
		repo := New(db)
		run, err := repo.CreateRun(ctx, runID, 2_500, 60_100)
		if err != nil {
			t.Fatalf("create partial archive run: %v", err)
		}
		if run.EventCount != 2 || run.TargetEventID != 2 {
			t.Fatalf("partial archive run = %#v, want 2 events targeting id 2", run)
		}
		if _, err := repo.BeginArchive(ctx, run.ID, 60_101); err != nil {
			t.Fatalf("begin archive: %v", err)
		}
		records, err := repo.Records(ctx, run.ID, 0, 100, 1<<30)
		if err != nil {
			t.Fatalf("read archive records: %v", err)
		}
		if _, err := repo.RecordSegment(ctx, run.ID, archiveTestSegment(run.ID, records), archiveRecordRefs(records), 60_102); err != nil {
			t.Fatalf("record segment: %v", err)
		}
		if _, err := repo.MarkArchived(ctx, run.ID, "archive-digest", run.ID+"/manifest.json", "manifest-sha256", 60_103); err != nil {
			t.Fatalf("mark archived: %v", err)
		}
		if _, err := repo.BeginVerification(ctx, run.ID, 60_104); err != nil {
			t.Fatalf("begin verification: %v", err)
		}
		verified, err := repo.MarkVerified(ctx, run.ID, 60_105)
		if err != nil {
			t.Fatalf("MarkVerified after no-op rediscovery failed: %v", err)
		}
		if verified.Status != StatusVerified {
			t.Fatalf("verified status = %q, want %q", verified.Status, StatusVerified)
		}
		if _, err := repo.BeginDelete(ctx, run.ID, 60_106); err != nil {
			t.Fatalf("BeginDelete after no-op rediscovery failed: %v", err)
		}
		deleted, err := repo.DeleteBatch(ctx, run.ID, 10, 60_107, archiveTestFileVerifier)
		if err != nil {
			t.Fatalf("DeleteBatch after no-op rediscovery failed: %v", err)
		}
		if !deleted.Completed || deleted.Run.Status != StatusCompleted || deleted.Run.DeletedEventCount != 2 {
			t.Fatalf("deleted result = %#v, want completed with 2 deleted events", deleted)
		}
		var remainingRaw int64
		if err := db.QueryRowContext(ctx, `select count(*) from usage_events`).Scan(&remainingRaw); err != nil {
			t.Fatalf("count remaining raw events: %v", err)
		}
		if remainingRaw != expectedRemainingRaw {
			t.Fatalf("remaining raw events = %d, want %d", remainingRaw, expectedRemainingRaw)
		}
	}

	t.Run("mutating pass then no-op semantics rediscovery", func(t *testing.T) {
		db := openArchiveTestDB(t)
		ctx := context.Background()

		events := archiveTestEvents()
		events[0].Provider = "anthropic"
		events[0].ExecutorType = "ClaudeExecutor"
		events[0].Model = "claude-sonnet-4"
		events[0].InputTokens = 100
		events[0].CacheReadTokens = 30
		events[0].CachedTokens = 30
		events[0].TotalTokens = 135
		events[0].RawJSON = `{"tokens":{"input_tokens":100,"output_tokens":5,"cache_read_tokens":30,"total_tokens":135}}`
		if _, err := usageevent.New(db).InsertBatch(ctx, events); err != nil {
			t.Fatalf("insert usage events: %v", err)
		}
		archiveTestExec(t, db, `update usage_events set
			cache_input_mode = '',
			normalized_uncached_input_tokens = null,
			normalized_total_input_tokens = null,
			normalized_cache_read_tokens = null,
			normalized_cache_creation_tokens = null
		where id = 1`)
		archiveTestExec(t, db, `update usage_data_migrations set
			status = 'discovering', last_event_id = 0, target_event_id = 0,
			processed_rows = 0, changed_rows = 0, applied_rows = 0,
			started_at_ms = null, updated_at_ms = 0, finished_at_ms = null, last_error = null
		where name = ?`, datamigration.UsageCacheAccountingMigrationName)

		migrations := datamigration.New(db)
		if _, err := migrations.DiscoverUsageCacheAccounting(ctx); err != nil {
			t.Fatalf("discover pass 1: %v", err)
		}
		pass1 := runMigrationToCompletion(t, ctx, migrations)
		if pass1.ChangedRows == 0 {
			t.Fatalf("pass 1 changed rows = 0, want > 0")
		}

		// Add a 4th hot event that triggers rev 2->3 rediscovery with 0 changes.
		insertNoOpSemanticsCandidate(t, db)
		archiveTestExec(t, db, `insert into settings(key, value, updated_at_ms) values (?, '2', 1)
			on conflict(key) do update set value = excluded.value, updated_at_ms = excluded.updated_at_ms`,
			datamigration.UsageCacheAccountingSemanticsRevisionKey)

		pass2Discovered, err := migrations.DiscoverUsageCacheAccounting(ctx)
		if err != nil {
			t.Fatalf("discover pass 2: %v", err)
		}
		if pass2Discovered.Status != datamigration.StatusPending || pass2Discovered.TargetEventID <= pass1.TargetEventID {
			t.Fatalf("pass 2 discovered = %#v, want pending target > %d", pass2Discovered, pass1.TargetEventID)
		}
		pass2 := runMigrationToCompletion(t, ctx, migrations)
		if pass2.ChangedRows != 0 {
			t.Fatalf("pass 2 changed rows = %d, want 0", pass2.ChangedRows)
		}

		catchUpHourlyAggregate(t, ctx, db, 60_000)
		catchUpDeleteReadiness(t, ctx, db, 60_020)
		verifyAndDeletePartialRun(t, ctx, db, "noop-rediscovery-mutated", 2)
	})

	t.Run("pre-fix marked DB then no-op semantics rediscovery", func(t *testing.T) {
		db := openArchiveTestDB(t)
		ctx := context.Background()
		if _, err := usageevent.New(db).InsertBatch(ctx, archiveTestEvents()); err != nil {
			t.Fatalf("insert usage events: %v", err)
		}
		insertNoOpSemanticsCandidate(t, db)

		const (
			legacyStartedAtMS = int64(1700000000000)
			legacyTargetID    = int64(3)
		)
		legacyRev := usageaggregate.StructureRevision + usageaggregate.CacheAccountingV2RevisionMarker(
			legacyStartedAtMS,
			legacyTargetID,
		)
		archiveTestExec(t, db, `update usage_data_migrations set
			status = ?, last_event_id = ?, target_event_id = ?,
			processed_rows = 3, changed_rows = 1, applied_rows = 1,
			started_at_ms = ?, updated_at_ms = ?, finished_at_ms = ?, last_error = null
		where name = ?`,
			datamigration.StatusCompleted, legacyTargetID, legacyTargetID,
			legacyStartedAtMS, legacyStartedAtMS, legacyStartedAtMS, datamigration.UsageCacheAccountingMigrationName,
		)
		archiveTestExec(t, db, `update usage_hourly_aggregate_state set structure_revision = ?
			where aggregate_name = ?`, legacyRev, usageaggregate.AggregateName)
		archiveTestExec(t, db, `delete from settings where key = ?`, datamigration.UsageCacheAccountingAggregateRevisionKey)
		archiveTestExec(t, db, `insert into settings(key, value, updated_at_ms) values (?, '2', 1)
			on conflict(key) do update set value = excluded.value, updated_at_ms = excluded.updated_at_ms`,
			datamigration.UsageCacheAccountingSemanticsRevisionKey)

		migrations := datamigration.New(db)
		discovered, err := migrations.DiscoverUsageCacheAccounting(ctx)
		if err != nil {
			t.Fatalf("discover pre-fix DB rediscovery: %v", err)
		}
		if discovered.Status != datamigration.StatusPending || discovered.TargetEventID != 4 {
			t.Fatalf("discovered = %#v, want pending target=4", discovered)
		}
		after := runMigrationToCompletion(t, ctx, migrations)
		if after.ChangedRows != 0 || after.AggregateRevision != legacyRev {
			t.Fatalf("after no-op rediscovery = %#v, want changed=0 and preserved revision %q", after, legacyRev)
		}

		catchUpHourlyAggregate(t, ctx, db, 60_000)
		catchUpDeleteReadiness(t, ctx, db, 60_020)
		verifyAndDeletePartialRun(t, ctx, db, "noop-rediscovery-legacy", 2)
	})
}

func TestRepositoryUnmarkedBaseRevisionAllowsVerifyButBlocksDeleteWhenMigrationRowMissing(t *testing.T) {
	db, repo, verifiedRun := prepareVerifiedArchiveRun(t, "unmarked-missing-migration")
	ctx := context.Background()

	archiveTestExec(t, db, `update usage_hourly_aggregate_state set structure_revision = ?
		where aggregate_name = ?`, usageaggregate.StructureRevision, usageaggregate.AggregateName)
	archiveTestExec(t, db, `update usage_event_identity_ledger set aggregate_structure_revision = ?`,
		usageaggregate.StructureRevision)
	archiveTestExec(t, db, `delete from usage_data_migrations where name = ?`,
		datamigration.UsageCacheAccountingMigrationName)
	archiveTestExec(t, db, `update usage_archive_runs set status = ?, verified_at_ms = null where id = ?`,
		StatusVerifying, verifiedRun.ID)

	verified, err := repo.MarkVerified(ctx, verifiedRun.ID, 70_000)
	if err != nil {
		t.Fatalf("MarkVerified with unmarked base revision and missing migration row failed: %v", err)
	}
	if verified.Status != StatusVerified {
		t.Fatalf("verified status = %q, want %q", verified.Status, StatusVerified)
	}

	_, err = repo.BeginDelete(ctx, verifiedRun.ID, 70_001)
	if !errors.Is(err, ErrCoverageIncomplete) {
		t.Fatalf("BeginDelete error = %v, want ErrCoverageIncomplete", err)
	}
	if !strings.Contains(err.Error(), "accounting migration state is missing") {
		t.Fatalf("BeginDelete error = %q, want missing accounting migration state diagnostic", err.Error())
	}
}

func TestRepositoryMigrationCoverageQueryErrorPropagates(t *testing.T) {
	db, repo, verifiedRun := prepareVerifiedArchiveRun(t, "migration-scan-err")
	ctx := context.Background()

	// Corrupt started_at_ms with non-integer text so scanning into sql.NullInt64 fails.
	archiveTestExec(t, db, `update usage_data_migrations set started_at_ms = 'corrupt-int' where name = ?`,
		datamigration.UsageCacheAccountingMigrationName)
	archiveTestExec(t, db, `update usage_archive_runs set status = ?, verified_at_ms = null where id = ?`,
		StatusVerifying, verifiedRun.ID)

	_, verifyErr := repo.MarkVerified(ctx, verifiedRun.ID, 71_000)
	if verifyErr == nil {
		t.Fatal("MarkVerified succeeded with corrupted started_at_ms, want scan error")
	}
	if errors.Is(verifyErr, ErrCoverageIncomplete) || errors.Is(verifyErr, sql.ErrNoRows) {
		t.Fatalf("MarkVerified error = %v, want raw scan error propagated instead of ErrCoverageIncomplete/ErrNoRows", verifyErr)
	}

	archiveTestExec(t, db, `update usage_archive_runs set status = ?, verified_at_ms = 71000 where id = ?`,
		StatusVerified, verifiedRun.ID)
	_, deleteErr := repo.BeginDelete(ctx, verifiedRun.ID, 71_001)
	if deleteErr == nil {
		t.Fatal("BeginDelete succeeded with corrupted started_at_ms, want scan error")
	}
	if errors.Is(deleteErr, ErrCoverageIncomplete) || errors.Is(deleteErr, sql.ErrNoRows) {
		t.Fatalf("BeginDelete error = %v, want raw scan error propagated instead of ErrCoverageIncomplete/ErrNoRows", deleteErr)
	}
}

func archiveTestQueryPlan(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, "explain query plan "+query, args...)
	if err != nil {
		t.Fatalf("explain query plan failed: %v", err)
	}
	defer rows.Close()
	var details []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatalf("scan query plan: %v", err)
		}
		details = append(details, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate query plan: %v", err)
	}
	return strings.Join(details, "\n")
}

func TestRepositoryDeleteBatchQueriesUseRefDeletedIndexWithoutTempBTree(t *testing.T) {
	db, repo, run := prepareVerifiedArchiveRunWithEvents(t, "delete-plan-check", archiveTestEvents(), 4_000)
	ctx := context.Background()

	assertPerBatchPlans := func(phase string) {
		t.Helper()
		candidatesPlan := archiveTestQueryPlan(t, ctx, db, deleteCandidatesSQL, run.ID, int64(0), 1000)
		if !strings.Contains(candidatesPlan, "idx_usage_archive_event_refs_run_deleted") {
			t.Fatalf("%s: deleteCandidatesSQL plan missing idx_usage_archive_event_refs_run_deleted:\n%s", phase, candidatesPlan)
		}
		if strings.Contains(candidatesPlan, "TEMP B-TREE") {
			t.Fatalf("%s: deleteCandidatesSQL plan uses TEMP B-TREE:\n%s", phase, candidatesPlan)
		}
		if strings.Contains(candidatesPlan, "SCAN archived") || strings.Contains(candidatesPlan, "SCAN usage_archive_event_refs") {
			t.Fatalf("%s: deleteCandidatesSQL plan scans archive refs:\n%s", phase, candidatesPlan)
		}
		if !strings.Contains(candidatesPlan, "INTEGER PRIMARY KEY") {
			t.Fatalf("%s: deleteCandidatesSQL plan missing INTEGER PRIMARY KEY lookup on usage_events:\n%s", phase, candidatesPlan)
		}

		watermarkPlan := archiveTestQueryPlan(t, ctx, db, deleteBatchWatermarkCheckQuery, run.ID, int64(1))
		if !strings.Contains(watermarkPlan, "idx_usage_archive_event_refs_run_deleted") {
			t.Fatalf("%s: deleteBatchWatermarkCheckQuery plan missing idx_usage_archive_event_refs_run_deleted:\n%s", phase, watermarkPlan)
		}
		if strings.Contains(watermarkPlan, "TEMP B-TREE") || strings.Contains(watermarkPlan, "SCAN usage_archive_event_refs") {
			t.Fatalf("%s: deleteBatchWatermarkCheckQuery plan unexpected:\n%s", phase, watermarkPlan)
		}

		remainingPlan := archiveTestQueryPlan(t, ctx, db, deleteBatchRemainingCheckQuery, run.ID)
		if !strings.Contains(remainingPlan, "idx_usage_archive_event_refs_run_deleted") {
			t.Fatalf("%s: deleteBatchRemainingCheckQuery plan missing idx_usage_archive_event_refs_run_deleted:\n%s", phase, remainingPlan)
		}
		if strings.Contains(remainingPlan, "TEMP B-TREE") || strings.Contains(remainingPlan, "SCAN usage_archive_event_refs") {
			t.Fatalf("%s: deleteBatchRemainingCheckQuery plan unexpected:\n%s", phase, remainingPlan)
		}
	}

	assertMissingRawPlan := func(phase string) {
		t.Helper()
		missingRawPlan := archiveTestQueryPlan(t, ctx, db, deleteCoverageMissingRawQuery, run.ID)
		if !strings.Contains(missingRawPlan, "idx_usage_archive_event_refs_run_deleted") {
			t.Fatalf("%s: deleteCoverageMissingRawQuery plan missing idx_usage_archive_event_refs_run_deleted:\n%s", phase, missingRawPlan)
		}
		if strings.Contains(missingRawPlan, "TEMP B-TREE") || strings.Contains(missingRawPlan, "SCAN archived") {
			t.Fatalf("%s: deleteCoverageMissingRawQuery plan unexpected:\n%s", phase, missingRawPlan)
		}
		if !strings.Contains(missingRawPlan, "INTEGER PRIMARY KEY") {
			t.Fatalf("%s: deleteCoverageMissingRawQuery plan missing INTEGER PRIMARY KEY lookup on usage_events:\n%s", phase, missingRawPlan)
		}
	}

	assertPerBatchPlans("before analyze (0% deleted)")
	assertMissingRawPlan("before analyze (0% deleted)")

	archiveTestExec(t, db, `analyze`)
	assertPerBatchPlans("after analyze (0% deleted)")

	if _, err := repo.BeginDelete(ctx, run.ID, 60_000); err != nil {
		t.Fatalf("begin delete: %v", err)
	}
	if _, err := repo.DeleteBatch(ctx, run.ID, 1, 60_001, archiveTestFileVerifier); err != nil {
		t.Fatalf("first delete batch: %v", err)
	}
	archiveTestExec(t, db, `analyze`)
	assertPerBatchPlans("after analyze (partial delete)")

	// Seed a prior completed run so sqlite_stat1 reflects realistic multi-run
	// selectivity where undeleted refs for the active run are a subset of the table.
	archiveTestExec(t, db, `insert into usage_archive_runs (
		id, mode, schema_version, format, status, cutoff_timestamp_ms, target_event_id,
		event_count, estimated_bytes, last_archived_event_id, archived_event_count,
		last_deleted_event_id, deleted_event_count, created_at_ms, updated_at_ms, completed_at_ms
	) values ('prior-completed-run', 'manual', ?, ?, ?, 1000, 100, 20, 1024, 100, 20, 100, 20, 1000, 1000, 1000)`,
		SchemaVersion, FormatGzipJSONLV1, StatusCompleted)
	archiveTestExec(t, db, `insert into usage_archive_segments (
		run_id, sequence, status, file_name, first_event_id, last_event_id,
		min_timestamp_ms, max_timestamp_ms, event_count, uncompressed_bytes,
		compressed_bytes, content_sha256, event_hash_digest, created_at_ms, verified_at_ms
	) values ('prior-completed-run', 1, ?, 'prior-completed-run/segment-000001.jsonl.gz', 81, 100, 500, 900, 20, 1024, 512, 'sha', 'digest', 1000, 1000)`,
		SegmentStatusVerified)
	for i := int64(81); i <= 100; i++ {
		hash := canonicalArchiveTestHash(fmt.Sprintf("prior-completed-%d", i))
		archiveTestExec(t, db, `insert into usage_event_identity_ledger (
			event_hash, raw_event_id, timestamp_ms, bucket_ms,
			aggregate_schema_version, aggregate_structure_revision,
			first_seen_at_ms, updated_at_ms
		) values (?, null, 500, 0, ?, ?, 500, 1000)`,
			hash, usageaggregate.SchemaVersion, usageaggregate.StructureRevision)
		archiveTestExec(t, db, `insert into usage_archive_event_refs (
			event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms, raw_deleted_at_ms
		) values (?, 'prior-completed-run', 1, ?, 500, 1000, 1000)`, hash, i)
	}
	archiveTestExec(t, db, `analyze`)
	assertPerBatchPlans("after analyze (multi-run)")
	assertMissingRawPlan("after analyze (multi-run)")
}

func TestRepositoryDeleteBatchRejectsMidRunRawGapWithoutAdvancingPastGap(t *testing.T) {
	t.Run("deleted raw row in next batch window", func(t *testing.T) {
		db, repo, run := prepareVerifiedArchiveRunWithEvents(t, "mid-run-raw-gap", archiveTestEvents(), 4_000)
		ctx := context.Background()
		if _, err := repo.BeginDelete(ctx, run.ID, 61_000); err != nil {
			t.Fatalf("begin delete: %v", err)
		}
		first, err := repo.DeleteBatch(ctx, run.ID, 1, 61_001, archiveTestFileVerifier)
		if err != nil {
			t.Fatalf("first delete batch: %v", err)
		}
		if first.Deleted != 1 || first.Completed || first.Run.DeletedEventCount != 1 || first.Run.LastDeletedEventID != 1 {
			t.Fatalf("first delete = %#v", first)
		}

		// Externally remove raw row id=2 while id=3 remains live.
		archiveTestExec(t, db, `delete from usage_events where id = 2`)

		if _, err := repo.DeleteBatch(ctx, run.ID, 1, 61_002, archiveTestFileVerifier); !errors.Is(err, ErrCoverageIncomplete) {
			t.Fatalf("batch 2 error = %v, want ErrCoverageIncomplete", err)
		}

		persisted, err := repo.Run(ctx, run.ID)
		if err != nil {
			t.Fatalf("reload run: %v", err)
		}
		if persisted.Status != StatusDeleting || persisted.DeletedEventCount != 1 || persisted.LastDeletedEventID != 1 {
			t.Fatalf("run after gap failure = status:%q deleted:%d last_id:%d, want deleting/1/1",
				persisted.Status, persisted.DeletedEventCount, persisted.LastDeletedEventID)
		}
		var row3Present, totalRaw, deletedRefs int64
		var ledger3RawID sql.NullInt64
		if err := db.QueryRowContext(ctx, `select
			(select count(*) from usage_events where id = 3),
			(select count(*) from usage_events),
			(select count(*) from usage_archive_event_refs where run_id = ? and raw_deleted_at_ms is not null),
			(select raw_event_id from usage_event_identity_ledger where event_hash = ?)`,
			run.ID, archiveTestEvents()[2].EventHash,
		).Scan(&row3Present, &totalRaw, &deletedRefs, &ledger3RawID); err != nil {
			t.Fatalf("inspect state after gap failure: %v", err)
		}
		if row3Present != 1 || totalRaw != 1 || deletedRefs != 1 || !ledger3RawID.Valid || ledger3RawID.Int64 != 3 {
			t.Fatalf("post-gap state row3=%d totalRaw=%d deletedRefs=%d ledger3RawID=%v, want 1/1/1/3",
				row3Present, totalRaw, deletedRefs, ledger3RawID)
		}
	})

	t.Run("timestamp mismatch on raw row in next batch window", func(t *testing.T) {
		db, repo, run := prepareVerifiedArchiveRunWithEvents(t, "mid-run-raw-ts-mismatch", archiveTestEvents(), 4_000)
		ctx := context.Background()
		if _, err := repo.BeginDelete(ctx, run.ID, 61_100); err != nil {
			t.Fatalf("begin delete: %v", err)
		}
		if _, err := repo.DeleteBatch(ctx, run.ID, 1, 61_101, archiveTestFileVerifier); err != nil {
			t.Fatalf("first delete batch: %v", err)
		}

		archiveTestExec(t, db, `update usage_events set timestamp_ms = timestamp_ms + 1 where id = 2`)

		if _, err := repo.DeleteBatch(ctx, run.ID, 2, 61_102, archiveTestFileVerifier); !errors.Is(err, ErrCoverageIncomplete) {
			t.Fatalf("batch 2 timestamp mismatch error = %v, want ErrCoverageIncomplete", err)
		}

		persisted, err := repo.Run(ctx, run.ID)
		if err != nil {
			t.Fatalf("reload run: %v", err)
		}
		var totalRaw, deletedRefs int64
		if err := db.QueryRowContext(ctx, `select
			(select count(*) from usage_events),
			(select count(*) from usage_archive_event_refs where run_id = ? and raw_deleted_at_ms is not null)`,
			run.ID,
		).Scan(&totalRaw, &deletedRefs); err != nil {
			t.Fatalf("inspect state after timestamp mismatch: %v", err)
		}
		if persisted.Status != StatusDeleting || persisted.DeletedEventCount != 1 || persisted.LastDeletedEventID != 1 ||
			totalRaw != 2 || deletedRefs != 1 {
			t.Fatalf("post-mismatch state run=%+v totalRaw=%d deletedRefs=%d", persisted, totalRaw, deletedRefs)
		}
	})

	t.Run("event_hash mismatch on raw row in next batch window", func(t *testing.T) {
		db, repo, run := prepareVerifiedArchiveRunWithEvents(t, "mid-run-raw-hash-mismatch", archiveTestEvents(), 4_000)
		ctx := context.Background()
		if _, err := repo.BeginDelete(ctx, run.ID, 61_200); err != nil {
			t.Fatalf("begin delete: %v", err)
		}
		if _, err := repo.DeleteBatch(ctx, run.ID, 1, 61_201, archiveTestFileVerifier); err != nil {
			t.Fatalf("first delete batch: %v", err)
		}

		archiveTestExec(t, db, `update usage_events set event_hash = ? where id = 2`, canonicalArchiveTestHash("mutated-event-2"))

		if _, err := repo.DeleteBatch(ctx, run.ID, 2, 61_202, archiveTestFileVerifier); !errors.Is(err, ErrCoverageIncomplete) {
			t.Fatalf("batch 2 event_hash mismatch error = %v, want ErrCoverageIncomplete", err)
		}

		persisted, err := repo.Run(ctx, run.ID)
		if err != nil {
			t.Fatalf("reload run: %v", err)
		}
		var row3Present, totalRaw, deletedRefs int64
		if err := db.QueryRowContext(ctx, `select
			(select count(*) from usage_events where id = 3),
			(select count(*) from usage_events),
			(select count(*) from usage_archive_event_refs where run_id = ? and raw_deleted_at_ms is not null)`,
			run.ID,
		).Scan(&row3Present, &totalRaw, &deletedRefs); err != nil {
			t.Fatalf("inspect state after event_hash mismatch: %v", err)
		}
		if persisted.Status != StatusDeleting || persisted.DeletedEventCount != 1 || persisted.LastDeletedEventID != 1 ||
			row3Present != 1 || totalRaw != 2 || deletedRefs != 1 {
			t.Fatalf("post-hash-mismatch state run=%+v row3=%d totalRaw=%d deletedRefs=%d", persisted, row3Present, totalRaw, deletedRefs)
		}
	})
}

func TestRepositoryBeginDeleteRejectsRawLossBeyondNextBatchWindow(t *testing.T) {
	t.Run("resuming deleting run after crash", func(t *testing.T) {
		db, repo, run := prepareVerifiedArchiveRunWithEvents(t, "resume-deleting-later-raw-loss", archiveTestEvents(), 4_000)
		ctx := context.Background()
		if _, err := repo.BeginDelete(ctx, run.ID, 62_000); err != nil {
			t.Fatalf("initial begin delete: %v", err)
		}
		first, err := repo.DeleteBatch(ctx, run.ID, 1, 62_001, archiveTestFileVerifier)
		if err != nil || first.Deleted != 1 || first.Run.DeletedEventCount != 1 || first.Run.Status != StatusDeleting {
			t.Fatalf("first delete batch = %#v err=%v", first, err)
		}

		// Remove raw row id=3, which is beyond batch 2's limit=1 window (id=2).
		archiveTestExec(t, db, `delete from usage_events where id = 3`)

		if _, err := repo.BeginDelete(ctx, run.ID, 62_002); !errors.Is(err, ErrCoverageIncomplete) {
			t.Fatalf("resume BeginDelete error = %v, want ErrCoverageIncomplete", err)
		}

		persisted, err := repo.Run(ctx, run.ID)
		if err != nil {
			t.Fatalf("reload run: %v", err)
		}
		var row2Present int64
		if err := db.QueryRowContext(ctx, `select count(*) from usage_events where id = 2`).Scan(&row2Present); err != nil {
			t.Fatalf("count row 2: %v", err)
		}
		if persisted.Status != StatusDeleting || persisted.DeletedEventCount != 1 || persisted.LastDeletedEventID != 1 || row2Present != 1 {
			t.Fatalf("state after rejected resume run=%+v row2Present=%d", persisted, row2Present)
		}
	})

	t.Run("resuming failed deleting run", func(t *testing.T) {
		db, repo, run := prepareVerifiedArchiveRunWithEvents(t, "resume-failed-later-raw-loss", archiveTestEvents(), 4_000)
		ctx := context.Background()
		if _, err := repo.BeginDelete(ctx, run.ID, 62_100); err != nil {
			t.Fatalf("initial begin delete: %v", err)
		}
		if _, err := repo.DeleteBatch(ctx, run.ID, 1, 62_101, archiveTestFileVerifier); err != nil {
			t.Fatalf("first delete batch: %v", err)
		}
		failed, err := repo.RecordFailure(ctx, run.ID, StatusDeleting, errors.New("simulated restart"), 62_102)
		if err != nil || failed.Status != StatusFailed || failed.ResumeStatus != StatusDeleting {
			t.Fatalf("record failure = %#v err=%v", failed, err)
		}

		// Remove raw row id=3 beyond the next batch window.
		archiveTestExec(t, db, `delete from usage_events where id = 3`)

		if _, err := repo.BeginDelete(ctx, run.ID, 62_103); !errors.Is(err, ErrCoverageIncomplete) {
			t.Fatalf("resume failed BeginDelete error = %v, want ErrCoverageIncomplete", err)
		}

		persisted, err := repo.Run(ctx, run.ID)
		if err != nil {
			t.Fatalf("reload run: %v", err)
		}
		_, locked, err := repo.MaintenanceLock(ctx)
		if err != nil {
			t.Fatalf("read maintenance lock: %v", err)
		}
		var row2Present int64
		if err := db.QueryRowContext(ctx, `select count(*) from usage_events where id = 2`).Scan(&row2Present); err != nil {
			t.Fatalf("count row 2: %v", err)
		}
		if persisted.Status != StatusFailed || persisted.ResumeStatus != StatusDeleting ||
			persisted.DeletedEventCount != 1 || persisted.LastDeletedEventID != 1 || locked || row2Present != 1 {
			t.Fatalf("state after rejected failed resume run=%+v locked=%v row2Present=%d", persisted, locked, row2Present)
		}
	})

	t.Run("starting verified run with missing raw row", func(t *testing.T) {
		db, repo, run := prepareVerifiedArchiveRunWithEvents(t, "start-verified-raw-loss", archiveTestEvents(), 4_000)
		ctx := context.Background()
		archiveTestExec(t, db, `delete from usage_events where id = 3`)

		if _, err := repo.BeginDelete(ctx, run.ID, 62_200); !errors.Is(err, ErrCoverageIncomplete) {
			t.Fatalf("BeginDelete on verified run with missing raw error = %v, want ErrCoverageIncomplete", err)
		}
		persisted, err := repo.Run(ctx, run.ID)
		if err != nil {
			t.Fatalf("reload run: %v", err)
		}
		_, locked, err := repo.MaintenanceLock(ctx)
		if err != nil {
			t.Fatalf("read maintenance lock: %v", err)
		}
		if persisted.Status != StatusVerified || locked {
			t.Fatalf("run after rejected verified BeginDelete = status:%q locked:%v, want verified/false", persisted.Status, locked)
		}
	})

	for _, tc := range []struct {
		name      string
		statement string
		args      []any
	}{
		{
			name:      "event_hash mismatch",
			statement: `update usage_events set event_hash = ? where id = 3`,
			args:      []any{canonicalArchiveTestHash("mutated-later-event-3")},
		},
		{
			name:      "timestamp_ms mismatch",
			statement: `update usage_events set timestamp_ms = timestamp_ms + 1 where id = 3`,
		},
	} {
		t.Run("resuming deleting run with "+tc.name+" beyond next batch window", func(t *testing.T) {
			db, repo, run := prepareVerifiedArchiveRunWithEvents(t, "resume-later-"+strings.ReplaceAll(tc.name, " ", "-"), archiveTestEvents(), 4_000)
			ctx := context.Background()
			if _, err := repo.BeginDelete(ctx, run.ID, 62_300); err != nil {
				t.Fatalf("initial begin delete: %v", err)
			}
			first, err := repo.DeleteBatch(ctx, run.ID, 1, 62_301, archiveTestFileVerifier)
			if err != nil || first.Deleted != 1 || first.Run.DeletedEventCount != 1 || first.Run.Status != StatusDeleting {
				t.Fatalf("first delete batch = %#v err=%v", first, err)
			}

			archiveTestExec(t, db, tc.statement, tc.args...)

			if _, err := repo.BeginDelete(ctx, run.ID, 62_302); !errors.Is(err, ErrCoverageIncomplete) {
				t.Fatalf("resume BeginDelete (%s) error = %v, want ErrCoverageIncomplete", tc.name, err)
			}
			persisted, err := repo.Run(ctx, run.ID)
			if err != nil {
				t.Fatalf("reload run: %v", err)
			}
			var row2Present int64
			if err := db.QueryRowContext(ctx, `select count(*) from usage_events where id = 2`).Scan(&row2Present); err != nil {
				t.Fatalf("count row 2: %v", err)
			}
			if persisted.Status != StatusDeleting || persisted.DeletedEventCount != 1 || persisted.LastDeletedEventID != 1 || row2Present != 1 {
				t.Fatalf("state after rejected resume (%s) run=%+v row2Present=%d", tc.name, persisted, row2Present)
			}
		})

		t.Run("starting verified run with "+tc.name+" beyond next batch window", func(t *testing.T) {
			db, repo, run := prepareVerifiedArchiveRunWithEvents(t, "start-later-"+strings.ReplaceAll(tc.name, " ", "-"), archiveTestEvents(), 4_000)
			ctx := context.Background()

			archiveTestExec(t, db, tc.statement, tc.args...)

			if _, err := repo.BeginDelete(ctx, run.ID, 62_400); !errors.Is(err, ErrCoverageIncomplete) {
				t.Fatalf("BeginDelete (%s) error = %v, want ErrCoverageIncomplete", tc.name, err)
			}
			persisted, err := repo.Run(ctx, run.ID)
			if err != nil {
				t.Fatalf("reload run: %v", err)
			}
			_, locked, err := repo.MaintenanceLock(ctx)
			if err != nil {
				t.Fatalf("read maintenance lock: %v", err)
			}
			if persisted.Status != StatusVerified || locked {
				t.Fatalf("run after rejected verified BeginDelete (%s) = status:%q locked:%v, want verified/false", tc.name, persisted.Status, locked)
			}
		})
	}
}

func TestRepositoryDeleteBatchRejectsWatermarkCorruption(t *testing.T) {
	t.Run("already-passed ref reset to undeleted", func(t *testing.T) {
		db, repo, run := prepareVerifiedArchiveRunWithEvents(t, "watermark-corrupt-ref", archiveTestEvents(), 4_000)
		ctx := context.Background()
		if _, err := repo.BeginDelete(ctx, run.ID, 63_000); err != nil {
			t.Fatalf("begin delete: %v", err)
		}
		first, err := repo.DeleteBatch(ctx, run.ID, 1, 63_001, archiveTestFileVerifier)
		if err != nil || first.Run.LastDeletedEventID != 1 || first.Run.DeletedEventCount != 1 {
			t.Fatalf("first delete batch = %#v err=%v", first, err)
		}

		// Corrupt ref below/at watermark by clearing raw_deleted_at_ms on raw_event_id=1.
		archiveTestExec(t, db, `update usage_archive_event_refs set raw_deleted_at_ms = null where run_id = ? and raw_event_id = 1`, run.ID)

		if _, err := repo.DeleteBatch(ctx, run.ID, 1, 63_002, archiveTestFileVerifier); !errors.Is(err, ErrCoverageIncomplete) {
			t.Fatalf("DeleteBatch with corrupted watermark ref error = %v, want ErrCoverageIncomplete", err)
		}

		persisted, err := repo.Run(ctx, run.ID)
		if err != nil {
			t.Fatalf("reload run: %v", err)
		}
		var remainingRaw int64
		if err := db.QueryRowContext(ctx, `select count(*) from usage_events`).Scan(&remainingRaw); err != nil {
			t.Fatalf("count remaining raw events: %v", err)
		}
		if persisted.Status != StatusDeleting || persisted.DeletedEventCount != 1 || persisted.LastDeletedEventID != 1 || remainingRaw != 2 {
			t.Fatalf("state after watermark rejection run=%+v remainingRaw=%d, want deleting/1/1/2", persisted, remainingRaw)
		}
	})

	t.Run("watermark advanced ahead of live undeleted refs", func(t *testing.T) {
		db, repo, run := prepareVerifiedArchiveRunWithEvents(t, "watermark-corrupt-run", archiveTestEvents(), 4_000)
		ctx := context.Background()
		if _, err := repo.BeginDelete(ctx, run.ID, 63_100); err != nil {
			t.Fatalf("begin delete: %v", err)
		}
		archiveTestExec(t, db, `update usage_archive_runs set last_deleted_event_id = 2 where id = ?`, run.ID)

		if _, err := repo.DeleteBatch(ctx, run.ID, 1, 63_101, archiveTestFileVerifier); !errors.Is(err, ErrCoverageIncomplete) {
			t.Fatalf("DeleteBatch with watermark ahead of undeleted ref error = %v, want ErrCoverageIncomplete", err)
		}
		if _, err := repo.BeginDelete(ctx, run.ID, 63_102); !errors.Is(err, ErrCoverageIncomplete) {
			t.Fatalf("BeginDelete with watermark ahead of undeleted ref error = %v, want ErrCoverageIncomplete", err)
		}
		var remainingRaw int64
		if err := db.QueryRowContext(ctx, `select count(*) from usage_events`).Scan(&remainingRaw); err != nil {
			t.Fatalf("count remaining raw events: %v", err)
		}
		if remainingRaw != 3 {
			t.Fatalf("remaining raw events = %d, want 3", remainingRaw)
		}
	})
}

func TestRepositoryDeleteBatchRejectsStaleLedgerAndInvalidWindowRowsAtomically(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*testing.T, *sql.DB, Run)
	}{
		{
			name: "stale aggregate_structure_revision on row in batch window",
			mutate: func(t *testing.T, db *sql.DB, _ Run) {
				archiveTestExec(t, db, `update usage_event_identity_ledger
					set aggregate_structure_revision = 'stale-revision'
					where event_hash = ?`, archiveTestEvents()[1].EventHash)
			},
		},
		{
			name: "stale aggregate_schema_version on row in batch window",
			mutate: func(t *testing.T, db *sql.DB, _ Run) {
				archiveTestExec(t, db, `update usage_event_identity_ledger
					set aggregate_schema_version = 0
					where event_hash = ?`, archiveTestEvents()[1].EventHash)
			},
		},
		{
			name: "missing ledger raw_event_id binding on row in batch window",
			mutate: func(t *testing.T, db *sql.DB, _ Run) {
				archiveTestExec(t, db, `update usage_event_identity_ledger
					set raw_event_id = null
					where event_hash = ?`, archiveTestEvents()[1].EventHash)
			},
		},
		{
			name: "ref exceeding target_event_id in batch window",
			mutate: func(t *testing.T, db *sql.DB, run Run) {
				archiveTestExec(t, db, `update usage_archive_runs
					set target_event_id = 1
					where id = ?`, run.ID)
			},
		},
		{
			name: "ref at or after cutoff_timestamp_ms in batch window",
			mutate: func(t *testing.T, db *sql.DB, run Run) {
				archiveTestExec(t, db, `update usage_archive_runs
					set cutoff_timestamp_ms = 2000
					where id = ?`, run.ID)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db, repo, run := prepareVerifiedArchiveRunWithEvents(t, "window-reject-"+fmt.Sprint(time.Now().UnixNano()), archiveTestEvents(), 4_000)
			ctx := context.Background()
			if _, err := repo.BeginDelete(ctx, run.ID, 64_000); err != nil {
				t.Fatalf("begin delete: %v", err)
			}
			tc.mutate(t, db, run)

			if _, err := repo.DeleteBatch(ctx, run.ID, 3, 64_001, archiveTestFileVerifier); !errors.Is(err, ErrCoverageIncomplete) {
				t.Fatalf("DeleteBatch (%s) error = %v, want ErrCoverageIncomplete", tc.name, err)
			}

			persisted, err := repo.Run(ctx, run.ID)
			if err != nil {
				t.Fatalf("reload run: %v", err)
			}
			var rawCount, deletedRefCount int64
			if err := db.QueryRowContext(ctx, `select
				(select count(*) from usage_events),
				(select count(*) from usage_archive_event_refs where run_id = ? and raw_deleted_at_ms is not null)`,
				run.ID,
			).Scan(&rawCount, &deletedRefCount); err != nil {
				t.Fatalf("inspect state after rejected batch: %v", err)
			}
			if rawCount != 3 || deletedRefCount != 0 || persisted.DeletedEventCount != 0 || persisted.LastDeletedEventID != 0 {
				t.Fatalf("rejected batch (%s) modified state: raw=%d deletedRefs=%d deletedCount=%d lastID=%d",
					tc.name, rawCount, deletedRefCount, persisted.DeletedEventCount, persisted.LastDeletedEventID)
			}
		})
	}
}

func TestRepositoryDeleteBatchScaleLinearTenThousandRows(t *testing.T) {
	const (
		totalRows = 10_000
		batchSize = 500
		runID     = "scale-delete-10k"
		baseTS    = int64(1_700_000_000_000)
		nowMS     = int64(1_700_100_000_000)
	)
	db := openArchiveTestDB(t)
	ctx := context.Background()
	catchUpHourlyAggregate(t, ctx, db, nowMS-100)
	catchUpDeleteReadiness(t, ctx, db, nowMS-50)

	aggregateRevision := archiveTestString(t, db, `select structure_revision
		from usage_hourly_aggregate_state where aggregate_name = ?`, usageaggregate.AggregateName)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin scale fixture tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()

	cutoffMS := baseTS + int64(totalRows+1)*1_000
	if _, err := tx.ExecContext(ctx, `insert into usage_archive_runs (
		id, mode, schema_version, format, status, cutoff_timestamp_ms, target_event_id,
		event_count, estimated_bytes, last_archived_event_id, archived_event_count,
		archived_uncompressed_bytes, archived_compressed_bytes, archive_digest,
		manifest_file, manifest_sha256, created_at_ms, updated_at_ms, started_at_ms,
		archived_at_ms, verified_at_ms
	) values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		runID, RunModeManual, SchemaVersion, FormatGzipJSONLV1, StatusVerified,
		cutoffMS, totalRows, totalRows, totalRows*512, totalRows, totalRows,
		totalRows*512, totalRows*256, "scale-digest", runID+"/manifest.json", "scale-manifest-sha",
		nowMS-10, nowMS-10, nowMS-9, nowMS-8, nowMS-7,
	); err != nil {
		t.Fatalf("insert scale run: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `insert into usage_archive_segments (
		run_id, sequence, status, file_name, first_event_id, last_event_id,
		min_timestamp_ms, max_timestamp_ms, event_count, uncompressed_bytes,
		compressed_bytes, content_sha256, event_hash_digest, created_at_ms, verified_at_ms
	) values (?, 1, ?, ?, 1, ?, ?, ?, ?, ?, ?, 'sha', 'digest', ?, ?)`,
		runID, SegmentStatusVerified, runID+"/segment-000001.jsonl.gz",
		totalRows, baseTS+1_000, baseTS+int64(totalRows)*1_000,
		totalRows, totalRows*512, totalRows*256, nowMS-8, nowMS-7,
	); err != nil {
		t.Fatalf("insert scale segment: %v", err)
	}

	insertEvent, err := tx.PrepareContext(ctx, `insert into usage_events (
		id, event_hash, timestamp_ms, timestamp, model, total_tokens, created_at_ms
	) values (?, ?, ?, ?, 'gpt-test', 10, ?)`)
	if err != nil {
		t.Fatalf("prepare insertEvent: %v", err)
	}
	insertLedger, err := tx.PrepareContext(ctx, `insert into usage_event_identity_ledger (
		event_hash, raw_event_id, timestamp_ms, bucket_ms,
		aggregate_schema_version, aggregate_structure_revision,
		first_seen_at_ms, updated_at_ms
	) values (?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		t.Fatalf("prepare insertLedger: %v", err)
	}
	insertRef, err := tx.PrepareContext(ctx, `insert into usage_archive_event_refs (
		event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms, raw_deleted_at_ms
	) values (?, ?, 1, ?, ?, ?, null)`)
	if err != nil {
		t.Fatalf("prepare insertRef: %v", err)
	}
	insertProjection, err := tx.PrepareContext(ctx, `insert into usage_monitoring_event_projection_v1 (
		event_id, timestamp_ms, search_text, account_key, provider, executor_type,
		model, requested_model, analytics_model, resolved_model, auth_index,
		source, source_hash, api_key_hash, account_snapshot, auth_label_snapshot,
		auth_file_snapshot, auth_provider_snapshot, auth_account_id_snapshot,
		auth_project_id_snapshot, reasoning_effort, service_tier, failed,
		input_tokens, output_tokens, reasoning_tokens, cached_tokens, cache_tokens,
		cache_read_tokens, cache_creation_tokens, normalized_total_input_tokens,
		total_tokens, header_quota_plan_type, header_error_kind, header_error_code,
		header_trace_id, updated_at_ms
	) values (?, ?, '', '', 'codex', '', 'gpt-test', '', 'gpt-test', '', '', '', '', '', '', '', '', '', '', '', '', '', 0, 5, 5, 0, 0, 0, 0, 0, 5, 10, '', '', '', '', ?)`)
	if err != nil {
		t.Fatalf("prepare insertProjection: %v", err)
	}
	insertCanonicalIdentity, err := tx.PrepareContext(ctx, `insert into gateway_usage_identity_projection_v1 (
		usage_event_id, event_hash, request_id, evidence_timestamp_ms,
		api_key_state, api_key_id, api_key_source_hash,
		credential_state, credential_id, credential_source_auth_id,
		schema_version, projected_at_ms
	) values (?, ?, '', ?, 'unknown', null, '', 'unknown', null, '', 1, ?)`)
	if err != nil {
		t.Fatalf("prepare insertCanonicalIdentity: %v", err)
	}

	for i := int64(1); i <= totalRows; i++ {
		hash := fmt.Sprintf("%064x", i)
		ts := baseTS + i*1_000
		bucket := ts - (ts % 3_600_000)
		if _, err := insertEvent.ExecContext(ctx, i, hash, ts, "2023-11-14T22:13:20Z", ts); err != nil {
			t.Fatalf("insert event %d: %v", i, err)
		}
		if _, err := insertLedger.ExecContext(ctx, hash, i, ts, bucket, usageaggregate.SchemaVersion, aggregateRevision, ts, ts); err != nil {
			t.Fatalf("insert ledger %d: %v", i, err)
		}
		if _, err := insertRef.ExecContext(ctx, hash, runID, i, ts, nowMS-8); err != nil {
			t.Fatalf("insert ref %d: %v", i, err)
		}
		if _, err := insertProjection.ExecContext(ctx, i, ts, nowMS-5); err != nil {
			t.Fatalf("insert projection %d: %v", i, err)
		}
		if _, err := insertCanonicalIdentity.ExecContext(ctx, i, hash, ts, nowMS-5); err != nil {
			t.Fatalf("insert canonical identity %d: %v", i, err)
		}
	}
	for _, stmt := range []*sql.Stmt{insertEvent, insertLedger, insertRef, insertProjection, insertCanonicalIdentity} {
		if err := stmt.Close(); err != nil {
			t.Fatalf("close prepared stmt: %v", err)
		}
	}

	for _, stmt := range []string{
		`update usage_hourly_aggregate_state set coverage_event_id = ? where aggregate_name = '` + usageaggregate.AggregateName + `'`,
		`update usage_pricing_rollup_state set coverage_event_id = ? where rollup_name = '` + usagepricing.RollupName + `'`,
		`update usage_analytics_cube_state set coverage_event_id = ? where rollup_name = '` + usagecube.RollupName + `'`,
		`update usage_monitoring_rollup_state set coverage_event_id = ?`,
		`update usage_rollup_checkpoints set last_event_id = ? where name = '` + usagerollup.AccountHistoryCheckpointName + `'`,
		`update usage_data_migrations set status = '` + datamigration.StatusCompleted + `', last_event_id = ?, target_event_id = ? where name = '` + datamigration.UsageCacheAccountingMigrationName + `'`,
		`update gateway_usage_identity_projection_state set last_processed_event_id = ?, target_event_id = ?, processed_events = ? where state_name = 'canonical_identity_v1'`,
	} {
		var args []any
		switch strings.Count(stmt, "?") {
		case 3:
			args = []any{totalRows, totalRows, totalRows}
		case 2:
			args = []any{totalRows, totalRows}
		default:
			args = []any{totalRows}
		}
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("update coverage state (%s): %v", stmt, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit scale fixture tx: %v", err)
	}

	archiveTestExec(t, db, `analyze`)

	repo := New(db)
	start := time.Now()
	if _, err := repo.BeginDelete(ctx, runID, nowMS); err != nil {
		t.Fatalf("BeginDelete 10k: %v", err)
	}
	batches := 0
	for {
		batches++
		res, err := repo.DeleteBatch(ctx, runID, batchSize, nowMS+int64(batches), archiveTestFileVerifier)
		if err != nil {
			t.Fatalf("DeleteBatch %d: %v", batches, err)
		}
		if res.Completed {
			if res.Run.Status != StatusCompleted || res.Run.DeletedEventCount != totalRows || res.Run.LastDeletedEventID != totalRows {
				t.Fatalf("completed scale run = %+v", res.Run)
			}
			break
		}
		if batches > totalRows/batchSize+2 {
			t.Fatalf("scale delete exceeded expected batch count (%d)", batches)
		}
	}
	elapsed := time.Since(start)
	t.Logf("deleted %d rows in %d batches of %d in %v", totalRows, batches, batchSize, elapsed)
	if batches != totalRows/batchSize {
		t.Fatalf("batches = %d, want %d", batches, totalRows/batchSize)
	}
	var rawCount, deletedRefCount, detachedLedgerCount, dailyDeletedCount int64
	if err := db.QueryRowContext(ctx, `select
		(select count(*) from usage_events),
		(select count(*) from usage_archive_event_refs where run_id = ? and raw_deleted_at_ms is not null),
		(select count(*) from usage_event_identity_ledger where raw_event_id is null),
		(select coalesce(sum(deleted_event_count), 0) from usage_archive_deleted_coverage_daily)`,
		runID,
	).Scan(&rawCount, &deletedRefCount, &detachedLedgerCount, &dailyDeletedCount); err != nil {
		t.Fatalf("inspect completed 10k state: %v", err)
	}
	if rawCount != 0 || deletedRefCount != totalRows || detachedLedgerCount != totalRows || dailyDeletedCount != totalRows {
		t.Fatalf("post-10k counts raw=%d deletedRefs=%d detachedLedger=%d daily=%d",
			rawCount, deletedRefCount, detachedLedgerCount, dailyDeletedCount)
	}
	if _, locked, err := repo.MaintenanceLock(ctx); err != nil || locked {
		t.Fatalf("maintenance lock after 10k completion: locked=%v err=%v, want false/nil", locked, err)
	}
}

func TestUpgradedArchivedDBAndStateBMigratedCubeAllowSubsequentArchiveDeletion(t *testing.T) {
	ctx := context.Background()
	db := openArchiveTestDB(t)
	nowMS := int64(1_800_000_000_000)
	hourMS := int64(3_600_000)
	bucketMS := nowMS - (nowMS % hourMS)
	catchUpHourlyAggregate(t, ctx, db, nowMS-3000)
	catchUpDeleteReadiness(t, ctx, db, nowMS-2500)
	archiveTestExec(t, db, `update usage_analytics_cube_state set structure_revision = '', status = 'pending', backfill_last_event_id = 0, coverage_event_id = 0, target_event_id = 0, processed_events = 0, baseline_floor_event_id = 0, historical_banding_partial = 0 where rollup_name = '`+usagecube.RollupName+`'`)

	hourlyRev := usageidentity.HourlyCoreStructureRevision

	// Mark cache accounting migration completed and pre-existing archive run-0 as already deleted
	// while cube state is still uninitialized (structure_revision = '').
	archiveTestExec(t, db, `update usage_data_migrations set status = '`+datamigration.StatusCompleted+`', last_event_id = 1, target_event_id = 1 where name = '`+datamigration.UsageCacheAccountingMigrationName+`'`)
	archiveTestExec(t, db, `insert into usage_archive_runs (
		id, schema_version, format, status, cutoff_timestamp_ms, target_event_id, event_count, deleted_event_count, last_deleted_event_id, created_at_ms, updated_at_ms
	) values ('run-pre-upgrade', 1, 'jsonl.gz', 'completed', ?, 1, 1, 1, 1, ?, ?)`, bucketMS-hourMS, nowMS-2000, nowMS-1000)
	archiveTestExec(t, db, `insert into usage_archive_segments (
		run_id, sequence, status, file_name, first_event_id, last_event_id,
		min_timestamp_ms, max_timestamp_ms, event_count, uncompressed_bytes, compressed_bytes,
		content_sha256, event_hash_digest, created_at_ms
	) values ('run-pre-upgrade', 1, 'verified', 'seg-pre.jsonl.gz', 1, 1, ?, ?, 1, 10, 10, 'sha', 'digest', ?)`,
		bucketMS-hourMS, bucketMS-hourMS, nowMS-2000)
	ev1Hash := fmt.Sprintf("%064x", 1)
	archiveTestExec(t, db, `insert into usage_event_identity_ledger (
		event_hash, raw_event_id, timestamp_ms, bucket_ms,
		aggregate_schema_version, aggregate_structure_revision,
		first_seen_at_ms, updated_at_ms
	) values (?, null, ?, ?, ?, ?, ?, ?)`,
		ev1Hash, bucketMS-hourMS, bucketMS-hourMS, usageaggregate.SchemaVersion, hourlyRev, nowMS-2000, nowMS-1000)
	archiveTestExec(t, db, `insert into usage_archive_event_refs (
		event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms, raw_deleted_at_ms
	) values (?, 'run-pre-upgrade', 1, 1, ?, ?, ?)`,
		ev1Hash, bucketMS-hourMS, nowMS-2000, nowMS-1000)

	// Insert live event 2 eligible for a new archive run.
	ev2Hash := fmt.Sprintf("%064x", 2)
	archiveTestExec(t, db, `insert into usage_events (
		id, event_hash, timestamp_ms, timestamp, model, provider,
		input_tokens, output_tokens, total_tokens, failed, client_category, created_at_ms
	) values (2, ?, ?, '2027-01-15T08:00:05Z', 'gpt-4o', 'openai', 100, 20, 120, 0, 'claude-code', ?)`,
		ev2Hash, bucketMS+5000, bucketMS+5000)

	// Catch up usagecube on upgraded pre-cube archived DB.
	cubeRepo := usagecube.New(db)
	if _, err := cubeRepo.CatchUp(ctx, 100, nowMS); err != nil {
		t.Fatalf("cube CatchUp on upgraded archived DB: %v", err)
	}
	cubeRes, err := cubeRepo.QueryRange(ctx, usagecube.Filter{FromMS: bucketMS, ToMS: bucketMS + hourMS, IncludeFailed: true})
	if err != nil {
		t.Fatalf("cube QueryRange: %v", err)
	}
	if !cubeRes.Coverage.Ready || !cubeRes.Coverage.PreCubeDeletedHistory || cubeRes.Coverage.BaselineFloorEventID != 1 {
		t.Fatalf("cube coverage = %#v, want Ready=true PreCubeDeletedHistory=true BaselineFloorEventID=1", cubeRes.Coverage)
	}

	// Catch up other derived states through event 2 and create a verified archive run for event 2.
	pricingRev, err := usagepricing.StructureRevision(ctx, db)
	if err != nil {
		t.Fatalf("pricing StructureRevision: %v", err)
	}
	projRev := usageidentity.MonitoringProjectionStructureRevision()
	archiveTestExec(t, db, `update usage_hourly_aggregate_state set structure_revision = ?, status = 'ready', coverage_event_id = 2, target_event_id = 2 where aggregate_name = '`+usageaggregate.AggregateName+`'`, hourlyRev)
	archiveTestExec(t, db, `update usage_pricing_rollup_state set structure_revision = ?, status = 'ready', coverage_event_id = 2, target_event_id = 2 where rollup_name = '`+usagepricing.RollupName+`'`, pricingRev)
	archiveTestExec(t, db, `update usage_monitoring_rollup_state set status = 'ready', coverage_event_id = 2, target_event_id = 2`)
	archiveTestExec(t, db, `update usage_monitoring_rollup_state set structure_revision = ? where rollup_name = 'stats_v1'`, pricingRev)
	archiveTestExec(t, db, `update usage_monitoring_rollup_state set structure_revision = ? where rollup_name = 'projection_v1'`, projRev)
	archiveTestExec(t, db, `update usage_monitoring_rollup_state set structure_revision = '1' where rollup_name = 'codex_legacy_identity_v1'`)
	archiveTestExec(t, db, `insert into usage_rollup_checkpoints (name, last_event_id, updated_at_ms) values ('`+usagerollup.AccountHistoryCheckpointName+`', 2, ?) on conflict(name) do update set last_event_id = 2`, nowMS)
	archiveTestExec(t, db, `update usage_data_migrations set status = '`+datamigration.StatusCompleted+`', last_event_id = 2, target_event_id = 2 where name = '`+datamigration.UsageCacheAccountingMigrationName+`'`)
	archiveTestExec(t, db, `update gateway_usage_identity_projection_state set status = 'ready', last_processed_event_id = 2, target_event_id = 2, processed_events = 2 where state_name = 'canonical_identity_v1'`)
	archiveTestExec(t, db, `insert into usage_event_identity_ledger (
		event_hash, raw_event_id, timestamp_ms, bucket_ms,
		aggregate_schema_version, aggregate_structure_revision,
		first_seen_at_ms, updated_at_ms
	) values (?, 2, ?, ?, ?, ?, ?, ?)`,
		ev2Hash, bucketMS+5000, bucketMS, usageaggregate.SchemaVersion, hourlyRev, nowMS, nowMS)
	archiveTestExec(t, db, `insert into usage_monitoring_event_projection_v1 (
		event_id, timestamp_ms, search_text, account_key, provider, executor_type,
		model, requested_model, analytics_model, resolved_model, auth_index,
		source, source_hash, api_key_hash, account_snapshot, auth_label_snapshot,
		auth_file_snapshot, auth_provider_snapshot, auth_account_id_snapshot,
		auth_project_id_snapshot, reasoning_effort, service_tier, failed,
		input_tokens, output_tokens, reasoning_tokens, cached_tokens, cache_tokens,
		cache_read_tokens, cache_creation_tokens, normalized_total_input_tokens,
		total_tokens, header_quota_plan_type, header_error_kind, header_error_code,
		header_trace_id, updated_at_ms
	) values (2, ?, '', '', 'openai', '', 'gpt-4o', '', 'gpt-4o', '', '', '', '', '', '', '', '', '', '', '', '', '', 0, 100, 20, 0, 0, 0, 0, 0, 100, 120, '', '', '', '', ?)`, bucketMS+5000, nowMS)
	archiveTestExec(t, db, `insert into gateway_usage_identity_projection_v1 (
		usage_event_id, event_hash, request_id, evidence_timestamp_ms,
		api_key_state, api_key_id, api_key_source_hash,
		credential_state, credential_id, credential_source_auth_id,
		schema_version, projected_at_ms
	) values (2, ?, '', ?, 'unknown', null, '', 'unknown', null, '', 1, ?)`, ev2Hash, bucketMS+5000, nowMS)
	archiveTestExec(t, db, `insert into usage_archive_runs (
		id, mode, schema_version, format, status, cutoff_timestamp_ms, target_event_id,
		event_count, estimated_bytes, last_archived_event_id, archived_event_count,
		archived_uncompressed_bytes, archived_compressed_bytes, archive_digest,
		manifest_file, manifest_sha256, created_at_ms, updated_at_ms, started_at_ms,
		archived_at_ms, verified_at_ms
	) values ('run-post-upgrade', ?, ?, ?, ?, ?, 2, 1, 10, 2, 1, 10, 10, 'digest2', 'run-post-upgrade/manifest.json', 'manifest-sha2', ?, ?, ?, ?, ?)`,
		RunModeManual, SchemaVersion, FormatGzipJSONLV1, StatusVerified, bucketMS+hourMS, nowMS, nowMS, nowMS, nowMS, nowMS)
	archiveTestExec(t, db, `insert into usage_archive_segments (
		run_id, sequence, status, file_name, first_event_id, last_event_id,
		min_timestamp_ms, max_timestamp_ms, event_count, uncompressed_bytes, compressed_bytes,
		content_sha256, event_hash_digest, created_at_ms, verified_at_ms
	) values ('run-post-upgrade', 1, ?, 'run-post-upgrade/segment-000001.jsonl.gz', 2, 2, ?, ?, 1, 10, 10, 'sha2', 'digest2', ?, ?)`,
		SegmentStatusVerified, bucketMS+5000, bucketMS+5000, nowMS, nowMS)
	archiveTestExec(t, db, `insert into usage_archive_event_refs (
		event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms
	) values (?, 'run-post-upgrade', 1, 2, ?, ?)`, ev2Hash, bucketMS+5000, nowMS)

	repo := New(db)
	if _, err := repo.BeginDelete(ctx, "run-post-upgrade", nowMS+10); err != nil {
		t.Fatalf("BeginDelete on upgraded DB failed: %v", err)
	}
	delRes, err := repo.DeleteBatch(ctx, "run-post-upgrade", 10, nowMS+20, archiveTestFileVerifier)
	if err != nil || !delRes.Completed || delRes.Run.DeletedEventCount != 1 {
		t.Fatalf("DeleteBatch on upgraded DB = %+v, err=%v", delRes, err)
	}

	// Now simulate a State B used price-tier change after raw deletion, migrate cube,
	// and verify a subsequent archive deletion for event 3 also succeeds.
	archiveTestExec(t, db, `insert into model_prices (model, prompt_per_1m, completion_per_1m, cache_per_1m, updated_at_ms) values ('gpt-4o', 1, 2, 0.5, ?)`, nowMS+30)
	archiveTestExec(t, db, `insert into model_price_context_tiers (model, threshold_tokens, prompt_per_1m, completion_per_1m, cache_per_1m) values ('gpt-4o', 50, 2, 4, 0.5)`)
	ev3Hash := fmt.Sprintf("%064x", 3)
	archiveTestExec(t, db, `insert into usage_events (
		id, event_hash, timestamp_ms, timestamp, model, provider,
		input_tokens, output_tokens, total_tokens, failed, client_category, created_at_ms
	) values (3, ?, ?, '2027-01-15T08:00:10Z', 'gpt-4o', 'openai', 100, 20, 120, 0, 'claude-code', ?)`,
		ev3Hash, bucketMS+10_000, bucketMS+10_000)
	if _, err := cubeRepo.CatchUp(ctx, 100, nowMS+40); err != nil {
		t.Fatalf("cube CatchUp after State B price change: %v", err)
	}
	afterB, err := cubeRepo.QueryRange(ctx, usagecube.Filter{FromMS: bucketMS, ToMS: bucketMS + hourMS, IncludeFailed: true})
	if err != nil {
		t.Fatalf("cube QueryRange after State B: %v", err)
	}
	if !afterB.Coverage.Ready || !afterB.Coverage.HistoricalBandingPartial {
		t.Fatalf("cube coverage after State B = %#v, want Ready=true HistoricalBandingPartial=true", afterB.Coverage)
	}
	newPricingRev, err := usagepricing.StructureRevision(ctx, db)
	if err != nil {
		t.Fatalf("new pricing StructureRevision: %v", err)
	}
	newProjRev := usageidentity.MonitoringProjectionStructureRevision()
	archiveTestExec(t, db, `update usage_hourly_aggregate_state set coverage_event_id = 3, target_event_id = 3 where aggregate_name = '`+usageaggregate.AggregateName+`'`)
	archiveTestExec(t, db, `update usage_pricing_rollup_state set structure_revision = ?, status = 'ready', coverage_event_id = 3, target_event_id = 3 where rollup_name = '`+usagepricing.RollupName+`'`, newPricingRev)
	archiveTestExec(t, db, `update usage_monitoring_rollup_state set status = 'ready', coverage_event_id = 3, target_event_id = 3`)
	archiveTestExec(t, db, `update usage_monitoring_rollup_state set structure_revision = ? where rollup_name = 'stats_v1'`, newPricingRev)
	archiveTestExec(t, db, `update usage_monitoring_rollup_state set structure_revision = ? where rollup_name = 'projection_v1'`, newProjRev)
	archiveTestExec(t, db, `update usage_rollup_checkpoints set last_event_id = 3 where name = '`+usagerollup.AccountHistoryCheckpointName+`'`)
	archiveTestExec(t, db, `update usage_data_migrations set last_event_id = 3, target_event_id = 3 where name = '`+datamigration.UsageCacheAccountingMigrationName+`'`)
	archiveTestExec(t, db, `update gateway_usage_identity_projection_state set last_processed_event_id = 3, target_event_id = 3, processed_events = 3 where state_name = 'canonical_identity_v1'`)
	archiveTestExec(t, db, `insert into usage_event_identity_ledger (
		event_hash, raw_event_id, timestamp_ms, bucket_ms,
		aggregate_schema_version, aggregate_structure_revision,
		first_seen_at_ms, updated_at_ms
	) values (?, 3, ?, ?, ?, ?, ?, ?)`,
		ev3Hash, bucketMS+10_000, bucketMS, usageaggregate.SchemaVersion, hourlyRev, nowMS+40, nowMS+40)
	archiveTestExec(t, db, `insert into usage_monitoring_event_projection_v1 (
		event_id, timestamp_ms, search_text, account_key, provider, executor_type,
		model, requested_model, analytics_model, resolved_model, auth_index,
		source, source_hash, api_key_hash, account_snapshot, auth_label_snapshot,
		auth_file_snapshot, auth_provider_snapshot, auth_account_id_snapshot,
		auth_project_id_snapshot, reasoning_effort, service_tier, failed,
		input_tokens, output_tokens, reasoning_tokens, cached_tokens, cache_tokens,
		cache_read_tokens, cache_creation_tokens, normalized_total_input_tokens,
		total_tokens, header_quota_plan_type, header_error_kind, header_error_code,
		header_trace_id, updated_at_ms
	) values (3, ?, '', '', 'openai', '', 'gpt-4o', '', 'gpt-4o', '', '', '', '', '', '', '', '', '', '', '', '', '', 0, 100, 20, 0, 0, 0, 0, 0, 100, 120, '', '', '', '', ?)`, bucketMS+10_000, nowMS+40)
	archiveTestExec(t, db, `insert into gateway_usage_identity_projection_v1 (
		usage_event_id, event_hash, request_id, evidence_timestamp_ms,
		api_key_state, api_key_id, api_key_source_hash,
		credential_state, credential_id, credential_source_auth_id,
		schema_version, projected_at_ms
	) values (3, ?, '', ?, 'unknown', null, '', 'unknown', null, '', 1, ?)`, ev3Hash, bucketMS+10_000, nowMS+40)
	archiveTestExec(t, db, `insert into usage_archive_runs (
		id, mode, schema_version, format, status, cutoff_timestamp_ms, target_event_id,
		event_count, estimated_bytes, last_archived_event_id, archived_event_count,
		archived_uncompressed_bytes, archived_compressed_bytes, archive_digest,
		manifest_file, manifest_sha256, created_at_ms, updated_at_ms, started_at_ms,
		archived_at_ms, verified_at_ms
	) values ('run-post-state-b', ?, ?, ?, ?, ?, 3, 1, 10, 3, 1, 10, 10, 'digest3', 'run-post-state-b/manifest.json', 'manifest-sha3', ?, ?, ?, ?, ?)`,
		RunModeManual, SchemaVersion, FormatGzipJSONLV1, StatusVerified, bucketMS+hourMS, nowMS+40, nowMS+40, nowMS+40, nowMS+40, nowMS+40)
	archiveTestExec(t, db, `insert into usage_archive_segments (
		run_id, sequence, status, file_name, first_event_id, last_event_id,
		min_timestamp_ms, max_timestamp_ms, event_count, uncompressed_bytes, compressed_bytes,
		content_sha256, event_hash_digest, created_at_ms, verified_at_ms
	) values ('run-post-state-b', 1, ?, 'run-post-state-b/segment-000001.jsonl.gz', 3, 3, ?, ?, 1, 10, 10, 'sha3', 'digest3', ?, ?)`,
		SegmentStatusVerified, bucketMS+10_000, bucketMS+10_000, nowMS+40, nowMS+40)
	archiveTestExec(t, db, `insert into usage_archive_event_refs (
		event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms
	) values (?, 'run-post-state-b', 1, 3, ?, ?)`, ev3Hash, bucketMS+10_000, nowMS+40)

	if _, err := repo.BeginDelete(ctx, "run-post-state-b", nowMS+50); err != nil {
		t.Fatalf("BeginDelete after State B cube migration failed: %v", err)
	}
	delRes2, err := repo.DeleteBatch(ctx, "run-post-state-b", 10, nowMS+60, archiveTestFileVerifier)
	if err != nil || !delRes2.Completed || delRes2.Run.DeletedEventCount != 1 {
		t.Fatalf("DeleteBatch after State B cube migration = %+v, err=%v", delRes2, err)
	}
}

func TestRepositoryDeferredHistoricalBackfillGate(t *testing.T) {
	ctx := context.Background()
	db := openArchiveTestDB(t)
	if _, err := usageevent.New(db).InsertBatch(ctx, archiveTestEvents()); err != nil {
		t.Fatalf("insert usage events: %v", err)
	}

	repo := New(db)
	backfillRepo := upgradebackfill.New(db)

	seedPendingBackfill := func(status model.UpgradeBackfillStatus) {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin backfill seed tx: %v", err)
		}
		rec := model.UpgradeHistoricalBackfill{
			Status:               status,
			SourcePath:           "/legacy/usage.sqlite",
			SourceDBSHA256:       strings.Repeat("a", 64),
			SourceFingerprint:    strings.Repeat("b", 64),
			HotWindowMS:          7 * 24 * 60 * 60 * 1000,
			HotCutoffTimestampMS: 1_500,
			SourceMinEventID:     1,
			SourceMaxEventID:     2,
			TotalSourceEvents:    2,
			HotCopiedEvents:      1,
			UpdatedAtMS:          5_000,
		}
		if status == model.UpgradeBackfillStatusCompleted {
			completedAt := int64(6_000)
			verifiedAt := int64(5_900)
			rec.CompletedAtMS = &completedAt
			rec.VerifiedAtMS = &verifiedAt
		}
		if err := backfillRepo.InitTx(ctx, tx, rec); err != nil {
			_ = tx.Rollback()
			t.Fatalf("InitTx: %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit backfill seed: %v", err)
		}
	}

	// Non-completed backfill statuses block CreateRun and CreateRetentionRun.
	for _, status := range []model.UpgradeBackfillStatus{
		model.UpgradeBackfillStatusPending,
		model.UpgradeBackfillStatusRunning,
		model.UpgradeBackfillStatusPaused,
		model.UpgradeBackfillStatusVerifying,
		model.UpgradeBackfillStatusFailed,
	} {
		seedPendingBackfill(status)
		if _, err := repo.CreateRun(ctx, "manual-blocked", 2_500, 10_000); !errors.Is(err, ErrHistoricalBackfillPending) {
			t.Fatalf("CreateRun(%s) = %v, want ErrHistoricalBackfillPending", status, err)
		}
		if _, err := repo.CreateRetentionRun(ctx, "retention-blocked", 2_500, 10_000); !errors.Is(err, ErrHistoricalBackfillPending) {
			t.Fatalf("CreateRetentionRun(%s) = %v, want ErrHistoricalBackfillPending", status, err)
		}
	}

	// Completing backfill lifts the gate so a run can be created.
	seedPendingBackfill(model.UpgradeBackfillStatusCompleted)
	run, err := repo.CreateRun(ctx, "manual-allowed", 2_500, 10_000)
	if err != nil {
		t.Fatalf("CreateRun after backfill completion: %v", err)
	}

	// Re-introducing a pending backfill blocks stage transition / resume / recovery / delete entry points.
	seedPendingBackfill(model.UpgradeBackfillStatusRunning)
	if _, _, err := repo.RequestStage(ctx, run.ID, StatusArchiving, 10_001); !errors.Is(err, ErrHistoricalBackfillPending) {
		t.Fatalf("RequestStage while pending = %v, want ErrHistoricalBackfillPending", err)
	}
	if err := repo.RecoverRequestedStages(ctx); !errors.Is(err, ErrHistoricalBackfillPending) {
		t.Fatalf("RecoverRequestedStages while pending = %v, want ErrHistoricalBackfillPending", err)
	}
	if _, err := repo.BeginArchive(ctx, run.ID, 10_002); !errors.Is(err, ErrHistoricalBackfillPending) {
		t.Fatalf("BeginArchive while pending = %v, want ErrHistoricalBackfillPending", err)
	}
	if _, err := repo.BeginVerification(ctx, run.ID, 10_003); !errors.Is(err, ErrHistoricalBackfillPending) {
		t.Fatalf("BeginVerification while pending = %v, want ErrHistoricalBackfillPending", err)
	}
	if _, err := repo.BeginDelete(ctx, run.ID, 10_004); !errors.Is(err, ErrHistoricalBackfillPending) {
		t.Fatalf("BeginDelete while pending = %v, want ErrHistoricalBackfillPending", err)
	}
	if _, err := repo.DeleteBatch(ctx, run.ID, 100, 10_005, archiveTestFileVerifier); !errors.Is(err, ErrHistoricalBackfillPending) {
		t.Fatalf("DeleteBatch while pending = %v, want ErrHistoricalBackfillPending", err)
	}

	// Once completed again, BeginArchive proceeds cleanly.
	seedPendingBackfill(model.UpgradeBackfillStatusCompleted)
	if _, err := repo.BeginArchive(ctx, run.ID, 10_010); err != nil {
		t.Fatalf("BeginArchive after backfill completion: %v", err)
	}
}

func TestDeleteBatchAllowsVerifiedLegacyArchiveGapOnResumedLegacyRunAndRejectsTamper(t *testing.T) {
	ctx := context.Background()
	db := openArchiveTestDB(t)
	repo := New(db)

	// Seed events 1 and 2, build normal 1.x derived read models, then simulate
	// a 1.x archive run where event 1 was already deleted in 1.x before upgrade
	// (no v2 canonical projection existed) and event 2 remained in usage_events.
	if _, err := db.Exec(`insert into usage_events (
		id, request_id, event_hash, timestamp_ms, timestamp, model,
		input_tokens, output_tokens, total_tokens, latency_ms, ttft_ms, failed, raw_json, created_at_ms
	) values
		(1, 'req-1', 'hash-1', 1000, '1970-01-01T00:00:01Z', 'gpt-4o', 1, 1, 2, 5, 1, 0, '{}', 1000),
		(2, 'req-2', 'hash-2', 2000, '1970-01-01T00:00:02Z', 'gpt-4o', 1, 1, 2, 5, 1, 0, '{}', 2000)`); err != nil {
		t.Fatalf("seed events: %v", err)
	}
	if _, err := db.Exec(`insert into usage_event_identity_ledger (
		event_hash, raw_event_id, timestamp_ms, bucket_ms, first_seen_at_ms, updated_at_ms
	) values
		('hash-1', 1, 1000, 0, 1000, 1000),
		('hash-2', 2, 2000, 0, 2000, 2000)`); err != nil {
		t.Fatalf("seed ledger: %v", err)
	}
	if _, err := db.Exec(`update usage_data_migrations set status = ?, last_event_id = 2, target_event_id = 2 where name = ?`,
		datamigration.StatusCompleted, datamigration.UsageCacheAccountingMigrationName); err != nil {
		t.Fatalf("complete cache migration: %v", err)
	}
	catchUpHourlyAggregate(t, ctx, db, 2400)
	catchUpDeleteReadiness(t, ctx, db, 2500)

	// Simulate pre-upgrade 1.x half-deleted archive run & uninitialized v2 canonical projection.
	for _, stmt := range []string{
		`delete from gateway_usage_identity_projection_v1`,
		`update gateway_usage_identity_projection_state
			set status = 'pending', last_processed_event_id = 0, target_event_id = 0,
				processed_events = 0, binding_revision = -1, finished_at_ms = null, last_error = null
			where state_name = 'canonical_identity_v1'`,
		`insert into upgrade_operations (
			id, stage, last_forward_stage, revision, domains_done, source_kind, source_version,
			source_root, source_fingerprint_before, source_fingerprint_after, backup_manifest_sha256,
			reconciliation, verification, manual_items, error_code, error_detail, created_at_ms, updated_at_ms
		) values (
			1, 'complete', 'complete', 1, '["source_copy"]', 'upgraded-legacy', 'v1.14.10',
			'/legacy', 'fp-before', 'fp-after', 'backup-sha', '{}', '{}', '[]', '', '', 1000, 1000
		)`,
		`insert into usage_archive_runs (
			id, mode, schema_version, format, status, cutoff_timestamp_ms, target_event_id,
			event_count, archived_event_count, archived_uncompressed_bytes, archived_compressed_bytes,
			deleted_event_count, last_archived_event_id, last_deleted_event_id,
			manifest_file, manifest_sha256, archive_digest,
			created_at_ms, updated_at_ms, archived_at_ms, verified_at_ms, delete_started_at_ms
		) values ('legacy-half-run', 'manual', 1, 'gzip-jsonl-v1', 'deleting', 5000, 2, 2, 2, 20, 10, 1, 2, 1, 'legacy-half-run/manifest.json', 'msha', 'adig', 1000, 1500, 1050, 1100, 1150)`,
		`insert into usage_archive_segments (
			run_id, sequence, status, file_name, first_event_id, last_event_id,
			min_timestamp_ms, max_timestamp_ms, event_count, uncompressed_bytes, compressed_bytes,
			content_sha256, event_hash_digest, created_at_ms, verified_at_ms
		) values ('legacy-half-run', 1, 'verified', 'seg-1.jsonl.gz', 1, 2, 1000, 2000, 2, 20, 10, 'sha', 'dig', 1000, 1100)`,
		`insert into usage_maintenance_locks (name, run_id, operation, acquired_at_ms, updated_at_ms)
			values ('` + MaintenanceLockName + `', 'legacy-half-run', 'deleting', 1150, 1500)
			on conflict(name) do update set run_id = excluded.run_id, operation = excluded.operation, updated_at_ms = excluded.updated_at_ms`,
		`insert into usage_archive_event_refs (
			event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms, raw_deleted_at_ms
		) values
			('hash-1', 'legacy-half-run', 1, 1, 1000, 1100, 1200),
			('hash-2', 'legacy-half-run', 1, 2, 2000, 1100, null)`,
		`update usage_event_identity_ledger set raw_event_id = null where event_hash = 'hash-1'`,
		`delete from usage_events where id = 1`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("simulate 1.x half-deleted archive (%s): %v", stmt, err)
		}
	}

	if sealed, err := sqlite.SealLegacyIdentityArchiveGapIfEligible(ctx, db, 1600); err != nil || !sealed {
		t.Fatalf("SealLegacyIdentityArchiveGapIfEligible = %t, err = %v", sealed, err)
	}
	canonical := identityprojection.New(db)
	for i := range 10 {
		res, err := canonical.CatchUp(ctx, 100, 2600+int64(i))
		if err != nil {
			t.Fatalf("canonical CatchUp after legacy gap seal: %v", err)
		}
		if !res.Pending {
			break
		}
	}
	if _, err := db.Exec(`insert into usage_rollup_checkpoints (name, last_event_id, updated_at_ms) values (?, 2, 2650)
		on conflict(name) do update set last_event_id = excluded.last_event_id, updated_at_ms = excluded.updated_at_ms`,
		usagerollup.AccountHistoryCheckpointName); err != nil {
		t.Fatalf("seed account history checkpoint: %v", err)
	}
	if _, err := db.Exec(`update usage_monitoring_search_index_state set ready = 1 where id = 1`); err != nil {
		t.Fatalf("mark search index ready: %v", err)
	}

	// Tampered provenance must fail closed with ErrCoverageIncomplete.
	if _, err := db.Exec(`update upgrade_operations set backup_manifest_sha256 = 'tampered'`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.DeleteBatch(ctx, "legacy-half-run", 10, 3000, archiveTestFileVerifier); !errors.Is(err, ErrCoverageIncomplete) {
		t.Fatalf("DeleteBatch with tampered legacy gap = %v, want ErrCoverageIncomplete", err)
	}

	// Restoring provenance and inserting a spurious unknown projection row for
	// the sealed legacy ref must STILL fail closed with ErrCoverageIncomplete.
	if _, err := db.Exec(`update upgrade_operations set backup_manifest_sha256 = 'backup-sha'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`insert into gateway_usage_identity_projection_v1 (
		usage_event_id, event_hash, request_id, evidence_timestamp_ms,
		api_key_state, api_key_source_hash, credential_state, credential_source_auth_id,
		schema_version, projected_at_ms
	) values (1, 'hash-1', '', 1000, 'unknown', '', 'unknown', '', 1, 2700)`); err != nil {
		t.Fatalf("insert spurious unknown projection: %v", err)
	}
	if _, err := repo.DeleteBatch(ctx, "legacy-half-run", 10, 3001, archiveTestFileVerifier); !errors.Is(err, ErrCoverageIncomplete) {
		t.Fatalf("DeleteBatch with spurious unknown projection on sealed ref = %v, want ErrCoverageIncomplete", err)
	}
	if _, err := db.Exec(`delete from gateway_usage_identity_projection_v1 where usage_event_id = 1`); err != nil {
		t.Fatal(err)
	}
	// Removing the singleton seal row while upgrade_operations still records
	// legacy_archive_gap_state = 'sealed' must fail closed with ErrCoverageIncomplete.
	var savedGap struct {
		schemaVersion          int
		reason                 string
		sourceKind             string
		backupManifestSHA256   string
		sourceFingerprintAfter string
		deletedRefCount        int64
		minEventID             int64
		maxEventID             int64
		minTimestampMS         int64
		maxTimestampMS         int64
		maxRawDeletedAtMS      int64
		refsDigest             string
		sealedAtMS             int64
	}
	if err := db.QueryRow(`select schema_version, reason, source_kind, backup_manifest_sha256,
		source_fingerprint_after, deleted_ref_count, min_event_id, max_event_id,
		min_timestamp_ms, max_timestamp_ms, max_raw_deleted_at_ms, refs_digest, sealed_at_ms
		from gateway_usage_identity_legacy_archive_gap where id = 1`).Scan(
		&savedGap.schemaVersion, &savedGap.reason, &savedGap.sourceKind, &savedGap.backupManifestSHA256,
		&savedGap.sourceFingerprintAfter, &savedGap.deletedRefCount, &savedGap.minEventID, &savedGap.maxEventID,
		&savedGap.minTimestampMS, &savedGap.maxTimestampMS, &savedGap.maxRawDeletedAtMS, &savedGap.refsDigest, &savedGap.sealedAtMS,
	); err != nil {
		t.Fatalf("read saved legacy archive gap: %v", err)
	}
	if _, err := db.Exec(`delete from gateway_usage_identity_legacy_archive_gap where id = 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.DeleteBatch(ctx, "legacy-half-run", 10, 3001, archiveTestFileVerifier); !errors.Is(err, ErrCoverageIncomplete) {
		t.Fatalf("DeleteBatch with sealed marker + missing seal row = %v, want ErrCoverageIncomplete", err)
	}
	if _, err := db.Exec(`insert into gateway_usage_identity_legacy_archive_gap (
		id, schema_version, reason, source_kind, backup_manifest_sha256,
		source_fingerprint_after, deleted_ref_count, min_event_id, max_event_id,
		min_timestamp_ms, max_timestamp_ms, max_raw_deleted_at_ms, refs_digest, sealed_at_ms
	) values (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		savedGap.schemaVersion, savedGap.reason, savedGap.sourceKind, savedGap.backupManifestSHA256,
		savedGap.sourceFingerprintAfter, savedGap.deletedRefCount, savedGap.minEventID, savedGap.maxEventID,
		savedGap.minTimestampMS, savedGap.maxTimestampMS, savedGap.maxRawDeletedAtMS, savedGap.refsDigest, savedGap.sealedAtMS,
	); err != nil {
		t.Fatalf("restore legacy archive gap: %v", err)
	}

	// With un-tampered seal & valid projection for retained event 2, DeleteBatch completes cleanly.
	res, err := repo.DeleteBatch(ctx, "legacy-half-run", 10, 3002, archiveTestFileVerifier)
	if err != nil || !res.Completed || res.Deleted != 1 {
		t.Fatalf("DeleteBatch on verified resumed legacy run = %+v, err = %v", res, err)
	}
}

func TestRepositoryCreateRunComputesAuthoritativeScopeAndValidatesSchema(t *testing.T) {
	ctx := context.Background()

	t.Run("insert eligible row after estimate", func(t *testing.T) {
		db := openArchiveTestDB(t)
		repo := New(db)
		if err := repo.ValidateDataPlaneSchema(ctx); err != nil {
			t.Fatalf("ValidateDataPlaneSchema: %v", err)
		}
		events := archiveTestEvents()
		if _, err := usageevent.New(db).InsertBatch(ctx, events[:1]); err != nil {
			t.Fatalf("insert initial event: %v", err)
		}
		run, err := repo.createRunWithHook(ctx, "scope-insert", RunModeManual, 2_500, 10_000, func() error {
			_, err := usageevent.New(db).InsertBatch(ctx, events[1:2])
			return err
		})
		if err != nil {
			t.Fatalf("createRunWithHook: %v", err)
		}
		if run.TargetEventID != 2 || run.EventCount != 2 {
			t.Fatalf("CreateRun scope = (target=%d, count=%d), want (2, 2)", run.TargetEventID, run.EventCount)
		}
		if run.EstimatedBytes <= 0 {
			t.Fatalf("CreateRun EstimatedBytes = %d, want > 0", run.EstimatedBytes)
		}
		if _, err := repo.CreateRun(ctx, "scope-locked", 3_500, 10_001); !errors.Is(err, ErrMaintenanceLocked) {
			t.Fatalf("locked CreateRun error = %v, want ErrMaintenanceLocked", err)
		}
	})

	t.Run("delete last eligible row after estimate", func(t *testing.T) {
		db := openArchiveTestDB(t)
		repo := New(db)
		events := archiveTestEvents()
		if _, err := usageevent.New(db).InsertBatch(ctx, events[:1]); err != nil {
			t.Fatalf("insert initial event: %v", err)
		}
		_, err := repo.createRunWithHook(ctx, "scope-empty", RunModeManual, 1_500, 10_000, func() error {
			_, err := db.ExecContext(ctx, `delete from usage_events where id = 1`)
			return err
		})
		if !errors.Is(err, ErrNoEvents) {
			t.Fatalf("createRunWithHook error = %v, want ErrNoEvents", err)
		}
	})

	t.Run("archive ref added after estimate", func(t *testing.T) {
		db := openArchiveTestDB(t)
		repo := New(db)
		events := archiveTestEvents()
		if _, err := usageevent.New(db).InsertBatch(ctx, events[:2]); err != nil {
			t.Fatalf("insert events: %v", err)
		}
		run, err := repo.createRunWithHook(ctx, "scope-ref-excluded", RunModeManual, 2_500, 10_000, func() error {
			if _, err := db.ExecContext(ctx, `insert into usage_archive_runs (
				id, mode, schema_version, format, status, cutoff_timestamp_ms, target_event_id,
				event_count, estimated_bytes, created_at_ms, updated_at_ms
			) values ('prior-done', 'manual', 1, 'gzip-jsonl-v1', 'completed', 1500, 1, 1, 0, 1000, 1000)`); err != nil {
				return err
			}
			if _, err := db.ExecContext(ctx, `insert into usage_archive_segments (
				run_id, sequence, status, file_name, first_event_id, last_event_id,
				min_timestamp_ms, max_timestamp_ms, event_count, uncompressed_bytes, compressed_bytes,
				content_sha256, event_hash_digest, created_at_ms
			) values ('prior-done', 1, 'verified', 'prior/seg.gz', 1, 1, 1000, 1000, 1, 10, 10, ?, ?, 1000)`,
				strings.Repeat("a", 64), strings.Repeat("b", 64)); err != nil {
				return err
			}
			_, err := db.ExecContext(ctx, `insert into usage_archive_event_refs (
				event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms
			) values (?, 'prior-done', 1, 1, 1000, 1000)`, events[0].EventHash)
			return err
		})
		if err != nil {
			t.Fatalf("createRunWithHook: %v", err)
		}
		if run.TargetEventID != 2 || run.EventCount != 1 {
			t.Fatalf("CreateRun scope = (target=%d, count=%d), want (2, 1)", run.TargetEventID, run.EventCount)
		}
	})

	t.Run("noncanonical hash inserted after estimate", func(t *testing.T) {
		db := openArchiveTestDB(t)
		repo := New(db)
		events := archiveTestEvents()
		if _, err := usageevent.New(db).InsertBatch(ctx, events[:1]); err != nil {
			t.Fatalf("insert event: %v", err)
		}
		_, err := repo.createRunWithHook(ctx, "scope-noncanonical", RunModeManual, 2_500, 10_000, func() error {
			bad := events[1]
			_, err := db.ExecContext(ctx, `insert into usage_events (
				id, request_id, event_hash, timestamp_ms, timestamp, provider, executor_type, model,
				cache_input_mode, input_tokens, output_tokens, total_tokens, raw_json, created_at_ms
			) values (?, ?, 'not-a-canonical-sha256', ?, ?, ?, ?, ?, 'included_in_input', 1, 1, 2, '{}', ?)`,
				2, bad.RequestID, bad.TimestampMS, bad.Timestamp, bad.Provider, bad.ExecutorType, bad.Model, bad.CreatedAtMS)
			return err
		})
		if !errors.Is(err, ErrUnrestorableEventHash) {
			t.Fatalf("createRunWithHook error = %v, want ErrUnrestorableEventHash", err)
		}
	})
}

func TestRepositoryCreateRunWaitsForConcurrentBackfillCompletion(t *testing.T) {
	ctx := context.Background()
	db := openArchiveTestDB(t)
	db.SetMaxOpenConns(4)
	if _, err := usageevent.New(db).InsertBatch(ctx, archiveTestEvents()); err != nil {
		t.Fatalf("insert usage events: %v", err)
	}
	repo := New(db)
	backfillRepo := upgradebackfill.New(db)

	// Seed pending backfill as committed state.
	seedTx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin seed tx: %v", err)
	}
	rec := model.UpgradeHistoricalBackfill{
		Status:               model.UpgradeBackfillStatusRunning,
		SourcePath:           "/legacy/usage.sqlite",
		SourceDBSHA256:       strings.Repeat("a", 64),
		SourceFingerprint:    strings.Repeat("b", 64),
		HotWindowMS:          7 * 24 * 60 * 60 * 1000,
		HotCutoffTimestampMS: 1_500,
		SourceMinEventID:     1,
		SourceMaxEventID:     2,
		TotalSourceEvents:    2,
		HotCopiedEvents:      1,
		UpdatedAtMS:          5_000,
	}
	if err := backfillRepo.InitTx(ctx, seedTx, rec); err != nil {
		_ = seedTx.Rollback()
		t.Fatalf("seed running backfill: %v", err)
	}
	if err := seedTx.Commit(); err != nil {
		t.Fatalf("commit seed backfill: %v", err)
	}

	// Hold the SQLite writer lock with an uncommitted MarkCompleted transition.
	writerTx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin writer tx: %v", err)
	}
	completedAt := int64(6_000)
	verifiedAt := int64(5_900)
	rec.Status = model.UpgradeBackfillStatusCompleted
	rec.CompletedAtMS = &completedAt
	rec.VerifiedAtMS = &verifiedAt
	if err := backfillRepo.InitTx(ctx, writerTx, rec); err != nil {
		_ = writerTx.Rollback()
		t.Fatalf("update backfill to completed: %v", err)
	}

	// Start CreateRun concurrently while WAL readers still see status=running.
	// Synchronize via afterEstimate so writerTx commits only after the read-side
	// probe ran against the pending backfill snapshot.
	type createResult struct {
		run Run
		err error
	}
	probed := make(chan struct{})
	done := make(chan createResult, 1)
	go func() {
		run, err := repo.createRunWithHook(ctx, "after-concurrent-backfill", RunModeManual, 2_500, 10_000, func() error {
			close(probed)
			return nil
		})
		done <- createResult{run: run, err: err}
	}()
	<-probed
	if err := writerTx.Commit(); err != nil {
		t.Fatalf("commit writer tx: %v", err)
	}
	res := <-done
	if res.err != nil {
		t.Fatalf("CreateRun after concurrent backfill completion = %v, want nil", res.err)
	}
	if res.run.TargetEventID != 2 || res.run.EventCount != 2 {
		t.Fatalf("CreateRun scope = (target=%d, count=%d), want (2, 2)", res.run.TargetEventID, res.run.EventCount)
	}
	if res.run.EstimatedBytes != 0 {
		t.Fatalf("CreateRun EstimatedBytes = %d, want 0 when pre-tx probe skipped payload scan", res.run.EstimatedBytes)
	}
}
