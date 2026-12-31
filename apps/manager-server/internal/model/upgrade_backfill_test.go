package model

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseUpgradeHistoryMode(t *testing.T) {
	tests := []struct {
		raw     string
		want    UpgradeHistoryMode
		wantErr bool
	}{
		{raw: "", want: UpgradeHistoryModeFull},
		{raw: "   ", want: UpgradeHistoryModeFull},
		{raw: "full", want: UpgradeHistoryModeFull},
		{raw: " FULL ", want: UpgradeHistoryModeFull},
		{raw: "deferred", want: UpgradeHistoryModeDeferred},
		{raw: " Deferred ", want: UpgradeHistoryModeDeferred},
		{raw: "partial", wantErr: true},
		{raw: "thin", wantErr: true},
	}
	for _, tc := range tests {
		got, err := ParseUpgradeHistoryMode(tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("ParseUpgradeHistoryMode(%q) = %q, want error", tc.raw, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("ParseUpgradeHistoryMode(%q) error = %v", tc.raw, err)
		}
		if got != tc.want {
			t.Fatalf("ParseUpgradeHistoryMode(%q) = %q, want %q", tc.raw, got, tc.want)
		}
		if !got.Valid() {
			t.Fatalf("mode %q should be valid", got)
		}
	}
}

func TestUpgradeBackfillStatusPredicates(t *testing.T) {
	tests := []struct {
		status   UpgradeBackfillStatus
		valid    bool
		terminal bool
		pending  bool
	}{
		{status: UpgradeBackfillStatusPending, valid: true, terminal: false, pending: true},
		{status: UpgradeBackfillStatusRunning, valid: true, terminal: false, pending: true},
		{status: UpgradeBackfillStatusPaused, valid: true, terminal: false, pending: true},
		{status: UpgradeBackfillStatusVerifying, valid: true, terminal: false, pending: true},
		{status: UpgradeBackfillStatusCompleted, valid: true, terminal: true, pending: false},
		{status: UpgradeBackfillStatusFailed, valid: true, terminal: true, pending: true},
		{status: "", valid: false, terminal: false, pending: false},
		{status: "unknown", valid: false, terminal: false, pending: false},
	}
	for _, tc := range tests {
		if got := tc.status.Valid(); got != tc.valid {
			t.Fatalf("%q.Valid() = %t, want %t", tc.status, got, tc.valid)
		}
		if got := tc.status.IsTerminal(); got != tc.terminal {
			t.Fatalf("%q.IsTerminal() = %t, want %t", tc.status, got, tc.terminal)
		}
		if got := tc.status.IsPending(); got != tc.pending {
			t.Fatalf("%q.IsPending() = %t, want %t", tc.status, got, tc.pending)
		}
	}
}

func TestUpgradeHistoricalBackfillToStatusViewAndJSON(t *testing.T) {
	started := int64(1_000)
	completed := int64(5_000)
	verified := int64(4_900)

	running := UpgradeHistoricalBackfill{
		Status:                 UpgradeBackfillStatusRunning,
		SourcePath:             "/private/legacy/usage.sqlite",
		SourceDBSHA256:         "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		SourceFingerprint:      "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		HotWindowMS:            7 * 24 * 60 * 60 * 1000,
		HotCutoffTimestampMS:   1_700_000_000_000,
		TotalSourceEvents:      1000,
		HotCopiedEvents:        200,
		BackfilledEvents:       300,
		SkippedDuplicateEvents: 15,
		StartedAtMS:            &started,
		UpdatedAtMS:            2_500,
	}
	view := running.ToStatusView()
	if view.CopiedEvents != 500 || view.Percent != 50 || view.CanRemoveSourceMount {
		t.Fatalf("running view = %+v", view)
	}
	*view.StartedAtMS = 9_999
	if *running.StartedAtMS != 1_000 {
		t.Fatalf("ToStatusView aliased StartedAtMS pointer")
	}

	verifying := running
	verifying.Status = UpgradeBackfillStatusVerifying
	verifying.BackfilledEvents = 800
	vView := verifying.ToStatusView()
	if vView.Percent != 99.9 || vView.CanRemoveSourceMount {
		t.Fatalf("verifying view = %+v, want percent=99.9 canRemoveSourceMount=false", vView)
	}

	done := verifying
	done.Status = UpgradeBackfillStatusCompleted
	done.CompletedAtMS = &completed
	done.VerifiedAtMS = &verified
	doneView := done.ToStatusView()
	if doneView.Percent != 100 || !doneView.CanRemoveSourceMount {
		t.Fatalf("completed view = %+v, want percent=100 canRemoveSourceMount=true", doneView)
	}

	raw, err := json.Marshal(doneView)
	if err != nil {
		t.Fatalf("marshal status view: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal status view: %v", err)
	}
	if _, leaked := payload["sourcePath"]; leaked {
		t.Fatalf("status view unexpectedly included sourcePath: %s", raw)
	}
	for _, key := range []string{
		"status", "totalEvents", "hotCopiedEvents", "copiedEvents",
		"skippedDuplicates", "percent", "hotCutoffTimestampMs",
		"startedAtMs", "updatedAtMs", "completedAtMs", "verifiedAtMs",
		"canRemoveSourceMount",
	} {
		if _, ok := payload[key]; !ok {
			t.Fatalf("status view JSON missing key %q: %s", key, raw)
		}
	}
}

func TestUpgradeHistoricalBackfillValidateRejectsCursorPastMax(t *testing.T) {
	valid := UpgradeHistoricalBackfill{
		Status:               UpgradeBackfillStatusRunning,
		SourcePath:           "/private/legacy/usage.sqlite",
		SourceDBSHA256:       strings.Repeat("a", 64),
		SourceFingerprint:    strings.Repeat("b", 64),
		HotWindowMS:          7 * 24 * 60 * 60 * 1000,
		HotCutoffTimestampMS: 1_700_000_000_000,
		SourceMinEventID:     1,
		SourceMaxEventID:     500,
		CursorSourceEventID:  500,
		TotalSourceEvents:    500,
		UpdatedAtMS:          1_000,
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("cursor == sourceMaxEventId should be valid, got %v", err)
	}

	pastMax := valid
	pastMax.CursorSourceEventID = 501
	if err := pastMax.Validate(); err == nil {
		t.Fatal("Validate accepted cursorSourceEventId > sourceMaxEventId")
	}
}

func TestUpgradeHistoricalBackfillToStatusViewRedactsHostPaths(t *testing.T) {
	tests := []struct {
		name           string
		sourcePath     string
		lastError      string
		wantSubstrings []string
		forbid         []string
	}{
		{
			name:       "exact source path and sidecar redacted",
			sourcePath: "/private/legacy-v1/usage.sqlite",
			lastError:  "open /private/legacy-v1/usage.sqlite: permission denied (wal /private/legacy-v1/usage.sqlite-wal)",
			wantSubstrings: []string{
				"open <source>: permission denied",
				"<source>-wal",
			},
			forbid: []string{"/private/legacy-v1", "usage.sqlite"},
		},
		{
			name:       "source parent directory redacted",
			sourcePath: "/srv/cpamp/v1-data/usage.sqlite",
			lastError:  "readdir /srv/cpamp/v1-data: input/output error",
			wantSubstrings: []string{
				"readdir <source>: input/output error",
			},
			forbid: []string{"/srv/cpamp/v1-data", "/srv/cpamp"},
		},
		{
			name:       "unrelated host unix and windows paths redacted",
			sourcePath: "/data/legacy/usage.sqlite",
			lastError:  `copy failed: open /var/tmp/scratch-42/snap.db: no space; fallback C:\Users\ops\legacy\usage.sqlite denied`,
			wantSubstrings: []string{
				"open <source>: no space",
				"fallback <source> denied",
			},
			forbid: []string{"/var/tmp/scratch-42", "snap.db", `C:\Users\ops`},
		},
		{
			name:       "root and relative source parent dirs do not corrupt non-path text",
			sourcePath: "/usage.sqlite",
			lastError:  "source mount unavailable: 1/2 retries failed on /usage.sqlite",
			wantSubstrings: []string{
				"1/2 retries failed on <source>",
			},
			forbid: []string{"/usage.sqlite"},
		},
		{
			name:       "plain error message preserved verbatim",
			sourcePath: "/private/legacy/usage.sqlite",
			lastError:  "source mount temporarily unavailable",
			wantSubstrings: []string{
				"source mount temporarily unavailable",
			},
			forbid: []string{"<source>"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := UpgradeHistoricalBackfill{
				Status:               UpgradeBackfillStatusPaused,
				SourcePath:           tc.sourcePath,
				SourceDBSHA256:       strings.Repeat("a", 64),
				SourceFingerprint:    strings.Repeat("b", 64),
				HotCutoffTimestampMS: 1_700_000_000_000,
				LastError:            tc.lastError,
				UpdatedAtMS:          2_000,
			}
			view := rec.ToStatusView()
			for _, want := range tc.wantSubstrings {
				if !strings.Contains(view.LastError, want) {
					t.Fatalf("LastError = %q, want substring %q", view.LastError, want)
				}
			}
			for _, bad := range tc.forbid {
				if strings.Contains(view.LastError, bad) {
					t.Fatalf("LastError = %q unexpectedly leaked %q", view.LastError, bad)
				}
			}
		})
	}
}
