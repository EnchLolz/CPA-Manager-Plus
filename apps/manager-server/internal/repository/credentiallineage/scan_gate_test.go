package credentiallineage

import (
	"context"
	"errors"
	"testing"

	d "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
)

func TestHistoryScanRequiresCompletedManagedVerification(t *testing.T) {
	for _, tt := range []struct {
		name, change, state string
	}{
		{"unverified", `update upgrade_operations set verification='{}'`, "waiting"},
		{"malformed verification", `update upgrade_operations set verification='{'`, "waiting"},
		{"mismatched fingerprint", `update upgrade_operations set source_fingerprint_after='different'`, "waiting"},
		{"blank fingerprint", `update upgrade_operations set source_fingerprint_before=' '`, "waiting"},
		{"missing observation time", `update upgrade_operations set verification='{"targetMode":"managed","sourceFingerprint":"after","domains":["source_copy","cpa_config"]}'`, "waiting"},
		{"missing verified CPA domain", `update upgrade_operations set verification='{"targetMode":"managed","sourceFingerprint":"after","domains":["source_copy"],"observedAtMs":150}'`, "waiting"},
		{"verified domain not done", `update upgrade_operations set domains_done='["source_copy"]'`, "waiting"},
		{"external verification", `update upgrade_operations set verification='{"targetMode":"external","sourceFingerprint":"after","domains":["source_copy","cpa_config","identity"],"observedAtMs":150,"bindingIdentity":"ext","bindingGeneration":"ext","bindingObservedAtMs":140}', domains_done='["source_copy","cpa_config","identity"]'`, "idle"},
		{"external binding contradicts managed verdict", `insert into upgrade_external_connect(id,base_url,identity,generation,observed_at_ms) values(1,'http://127.0.0.1','ext','ext',140)`, "idle"},
		{"missing operation table", `drop table upgrade_operations`, "idle"},
		{"missing operation", `delete from upgrade_operations`, "idle"},
		{"authoritative capture", `insert into upgrade_source_credential_captures(capture_id,upgrade_operation_id,captured_at_ms,source_base_url) values('rc4',1,90,'http://127.0.0.1')`, "idle"},
		{"missing verification column", `alter table upgrade_operations drop column verification`, "idle"},
		{"missing capture table", `drop table upgrade_source_credential_captures`, "idle"},
		{"missing external binding table", `drop table upgrade_external_connect`, "idle"},
		{"missing backfill table", `drop table upgrade_historical_backfill`, "idle"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			db := openHistoryScanFixture(t)
			seedHistoryScanUpgrade(t, db)
			addHistoryScanBinding(t, db, "gate.json", "current")
			execHistoryScanFixture(t, db, tt.change)
			r := New(db)
			if got, err := r.HistoryRunState(ctx); err != nil || got != tt.state {
				t.Fatalf("HistoryRunState = %q, %v; want %q", got, err, tt.state)
			}
			if file, more, err := r.HistoryScanPage(ctx); file != nil || more || err != nil {
				t.Fatalf("ineligible operation started a scan: file=%v more=%v err=%v", file != nil, more, err)
			}
			if err := r.RequestHistoryScan(ctx); !errors.Is(err, d.ErrHistoryStale) {
				t.Fatalf("RequestHistoryScan = %v; want ErrHistoryStale", err)
			}
			var rows int
			if err := db.QueryRow(`select count(*) from upgrade_credential_autolink_runs where file=''`).Scan(&rows); err != nil || rows != 0 {
				t.Fatalf("ineligible operation created a scan epoch: rows=%d err=%v", rows, err)
			}
		})
	}
}

func TestHistoryRescanPreservesCursorUntilManagedVerification(t *testing.T) {
	ctx := context.Background()
	db := openHistoryScanFixture(t)
	seedHistoryScanUpgrade(t, db)
	execHistoryScanFixture(t, db, `insert into upgrade_credential_autolink_runs(file,epoch,binding_cursor,last_file) values('',7,42,'last.json')`)
	execHistoryScanFixture(t, db, `update upgrade_operations set reconciliation='{"historyMode":"deferred","deferredHistoryBeforeMs":80}'`)
	execHistoryScanFixture(t, db, `insert into upgrade_historical_backfill(id,status,source_path,source_db_sha256,source_fingerprint,hot_cutoff_timestamp_ms,completed_at_ms)
		values(1,'completed','source','checksum','before',80,200)`)
	r := New(db)
	assertCursor := func(wantEpoch, wantCursor int, wantFile string) {
		t.Helper()
		var epoch, cursor int
		var file string
		err := db.QueryRow(`select epoch,binding_cursor,last_file from upgrade_credential_autolink_runs where file=''`).Scan(&epoch, &cursor, &file)
		if err != nil || epoch != wantEpoch || cursor != wantCursor || file != wantFile {
			t.Fatalf("cursor = %d/%d/%q, %v; want %d/%d/%q", epoch, cursor, file, err, wantEpoch, wantCursor, wantFile)
		}
	}
	if err := r.RequestHistoryScan(ctx); !errors.Is(err, d.ErrHistoryStale) {
		t.Fatalf("unverified backfill: RequestHistoryScan = %v; want ErrHistoryStale", err)
	}
	assertCursor(7, 42, "last.json")
	execHistoryScanFixture(t, db, `update upgrade_historical_backfill set verified_at_ms=199 where id=1`)
	if err := r.RequestHistoryScan(ctx); err != nil {
		t.Fatalf("verified deferred Managed upgrade: RequestHistoryScan = %v", err)
	}
	assertCursor(8, 0, "")
}
