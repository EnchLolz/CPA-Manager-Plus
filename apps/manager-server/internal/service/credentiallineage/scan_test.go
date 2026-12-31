package credentiallineage

import (
	"context"
	"path/filepath"
	"testing"

	r "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
)

func TestEvaluateHistoryCandidatePHXAndBoundaries(t *testing.T) {
	const file = "antigravity-alice@example.net.json"
	for _, tt := range []struct {
		name, state, reason string
		alter               func(*r.ActiveCredentialBinding, *r.HistoryUsageGroup, *r.HistoryUsageGroup, *int, *[]r.UsageEventIdentityGroup)
	}{
		{name: "same-file real email and unchanged project", state: "auto_eligible", reason: "stable_account_match"},
		{name: "project alone", state: "needs_review", reason: "insufficient_identity_evidence", alter: func(b *r.ActiveCredentialBinding, old, next *r.HistoryUsageGroup, _ *int, _ *[]r.UsageEventIdentityGroup) {
			b.AccountSnapshot, old.AccountSnapshots, next.AccountSnapshots = "", nil, nil
		}},
		{name: "display alone", state: "needs_review", reason: "insufficient_identity_evidence", alter: func(b *r.ActiveCredentialBinding, old, next *r.HistoryUsageGroup, _ *int, _ *[]r.UsageEventIdentityGroup) {
			b.AccountSnapshot = "Display Name"
			old.AccountSnapshots, next.AccountSnapshots = []string{"Display Name"}, []string{"Display Name"}
		}},
		{name: "same file different account", state: "blocked", reason: "identity_conflict", alter: func(b *r.ActiveCredentialBinding, old, next *r.HistoryUsageGroup, _ *int, _ *[]r.UsageEventIdentityGroup) {
			b.AccountSnapshot = "mallory@example.net"
			next.AccountSnapshots = []string{b.AccountSnapshot}
		}},
		{name: "exact old boundary excluded", state: "blocked", reason: "overlapping_activity_window", alter: func(_ *r.ActiveCredentialBinding, old, _ *r.HistoryUsageGroup, _ *int, _ *[]r.UsageEventIdentityGroup) {
			old.MaxTimestampMS = 100
		}},
		{name: "exact new boundary accepted", state: "auto_eligible", reason: "stable_account_match", alter: func(b *r.ActiveCredentialBinding, _, next *r.HistoryUsageGroup, _ *int, _ *[]r.UsageEventIdentityGroup) {
			b.FirstSeenAtMS, next.MinTimestampMS = 100, 100
		}},
		{name: "multiple bindings", state: "needs_review", reason: "multiple_active_bindings", alter: func(_ *r.ActiveCredentialBinding, _, _ *r.HistoryUsageGroup, active *int, _ *[]r.UsageEventIdentityGroup) {
			*active = 2
		}},
		{name: "three distinct eras", state: "needs_review", reason: "ambiguous_generations", alter: func(_ *r.ActiveCredentialBinding, _, _ *r.HistoryUsageGroup, _ *int, groups *[]r.UsageEventIdentityGroup) {
			*groups = append(*groups, r.UsageEventIdentityGroup{AuthIndex: "third", MinTimestampMS: 40, MaxTimestampMS: 45})
		}},
		{name: "warning cannot auto-link", state: "needs_review", reason: "evidence_warning", alter: func(_ *r.ActiveCredentialBinding, _, next *r.HistoryUsageGroup, _ *int, _ *[]r.UsageEventIdentityGroup) {
			next.MalformedRawJSONCount = 1
		}},
		{name: "explicit API key excluded", state: "blocked", reason: "identity_conflict", alter: func(_ *r.ActiveCredentialBinding, old, _ *r.HistoryUsageGroup, _ *int, _ *[]r.UsageEventIdentityGroup) {
			old.NonOAuth = true
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := r.ActiveCredentialBinding{Provider: "antigravity", PhysicalName: file, SourceAuthID: file, AuthIndex: "current", AccountSnapshot: "Alice@Example.net", AccountIDSnapshot: "project-1", FirstSeenAtMS: 105}
			old := r.HistoryUsageGroup{UsageEventIdentityGroup: r.UsageEventIdentityGroup{
				Provider: b.Provider, AuthFileSnapshot: file, AuthIndex: "previous", AccountSnapshots: []string{"alice@example.net"},
				ProjectIDSnapshots: []string{"project-1"}, RawAuthIDs: []string{file}, MinTimestampMS: 10, MaxTimestampMS: 20, EventCount: 2,
			}, Tokens: 12}
			next := old
			next.AuthIndex, next.MinTimestampMS, next.MaxTimestampMS, next.Tokens = b.AuthIndex, 110, 120, 18
			active := 1
			groups := []r.UsageEventIdentityGroup{old.UsageEventIdentityGroup, next.UsageEventIdentityGroup}
			if tt.alter != nil {
				tt.alter(&b, &old, &next, &active, &groups)
			}
			h := evaluateHistoryCandidate(100, b, active, groups, &old, &next, false)
			if h.State != tt.state || h.Reason != tt.reason || h.OldTokens != 12 || h.NewTokens != 18 {
				t.Fatalf("state/reason/tokens = %s/%s/%d/%d; want %s/%s/12/18", h.State, h.Reason, h.OldTokens, h.NewTokens, tt.state, tt.reason)
			}
		})
	}
}

func TestHistoryScanStepSettlesMalformedLocatorAndArchiveGap(t *testing.T) {
	for _, tc := range []struct {
		name, file, provider, archiveState string
		wantBlocked                        bool
	}{
		{name: "unsafe provider", file: "sample.json", provider: "custom.provider"},
		{name: "filename trim would change locator", file: " sample.json", provider: "antigravity"},
		{name: "missing raw archive evidence", file: "sample.json", provider: "antigravity", archiveState: "sealed", wantBlocked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			db, err := sqlite.Open(filepath.Join(t.TempDir(), "history.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			exec := func(query string, args ...any) {
				t.Helper()
				if _, err := db.ExecContext(ctx, query, args...); err != nil {
					t.Fatal(err)
				}
			}
			exec(`insert into upgrade_operations(id,stage,domains_done,source_kind,source_version,source_fingerprint_before,
				source_fingerprint_after,backup_manifest_sha256,created_at_ms,updated_at_ms,legacy_archive_gap_state)
				values(1,'complete','["source_copy"]','upgraded-legacy','unknown','before','after','manifest',100,150,?)`, tc.archiveState)
			exec(`update upgrade_operations set domains_done='["source_copy","cpa_config"]',verification='{"targetMode":"managed","sourceFingerprint":"after","domains":["source_copy","cpa_config"],"observedAtMs":135}' where id=1`)
			exec(`insert into gateway_credential_identities(id,revision,lifecycle,created_at_ms,updated_at_ms) values('sample',1,'active',105,106)`)
			exec(`insert into gateway_credential_source_bindings(credential_id,runtime_identity,source_auth_id,auth_index,
				provider,physical_name,account_snapshot,first_seen_at_ms,last_seen_at_ms)
				values('sample','managed',?,'current',?,?,'alice@example.net',105,106)`, tc.file, tc.provider, tc.file)
			for _, event := range []struct {
				index string
				ms    int64
			}{{"prior", 90}, {"current", 120}} {
				exec(`insert into usage_events(event_hash,timestamp_ms,timestamp,model,provider,auth_index,auth_file_snapshot,
					account_snapshot,auth_type,created_at_ms) values(?,?,'t','m',?,?,?,'alice@example.net','oauth',?)`,
					event.index, event.ms, tc.provider, event.index, tc.file, event.ms)
			}
			svc := New(r.New(db), nil)
			for range 4 {
				more, err := svc.scanStep(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if !more {
					break
				}
			}
			status, err := svc.HistoryStatus(ctx)
			if err != nil || status.State != "complete" {
				t.Fatalf("scan never settled: %+v %v", status, err)
			}
			if tc.wantBlocked {
				if len(status.Items) != 1 || status.Items[0].State != "blocked" || status.Items[0].Reason != "evidence_warning" {
					t.Fatalf("incomplete archive evidence must not be confirmed: %+v", status.Items)
				}
			} else if len(status.Items) != 0 {
				t.Fatalf("malformed pair leaked into candidate storage: %+v", status.Items)
			}
		})
	}
}
