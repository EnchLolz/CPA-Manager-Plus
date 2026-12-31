package upgrade

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade/copyinmarker"
)

const handoffWALStatement = `insert into settings (key, value, updated_at_ms) values ('handoff_wal', 'preserved', 1)`

func TestStandalonePreflightSharesTheSourceFence(t *testing.T) {
	for _, wal := range []bool{false, true} {
		name := "WAL-free"
		if wal {
			name = "non-empty-WAL"
		}
		t.Run(name, func(t *testing.T) {
			source := newLegacyVolume(t)
			if wal {
				writeUncheckpointedWALFixtures(t, source.databasePath(), handoffWALStatement)
			}
			before := fingerprintTree(t, source.root)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			type outcome struct {
				report Report
				err    error
			}
			entered, release := make(chan struct{}, 2), make(chan struct{})
			results := make(chan outcome, 2)
			var workers sync.WaitGroup
			releaseOnce := sync.OnceFunc(func() { close(release) })
			defer func() { releaseOnce(); workers.Wait() }()
			for range 2 {
				workers.Go(func() {
					report, err := Preflight(ctx, Options{LegacyRoot: source.root, observe: func(event string) {
						if event == observationFingerprint {
							entered <- struct{}{}
							<-release
						}
					}})
					results <- outcome{report, err}
				})
			}
			for range 2 {
				select {
				case <-entered:
				case result := <-results:
					t.Fatalf("preflight returned before both readers held the fence: %v %v", result.report.Blocked, result.err)
				case <-ctx.Done():
					t.Fatal("both preflights did not reach the fingerprint barrier")
				}
			}
			if lock, err := processlock.AcquireExistingReadOnly(source.databasePath()); !errors.Is(err, processlock.ErrLocked) {
				_ = lock.Close()
				t.Fatalf("exclusive acquisition during shared preflight = %v, want ErrLocked", err)
			}
			releaseOnce()
			workers.Wait()
			for range 2 {
				result := <-results
				if result.err != nil || !result.report.Ready || result.report.Fingerprint == "" {
					t.Fatalf("preflight ready=%t, fingerprint=%q, blocked=%v, err=%v", result.report.Ready, result.report.Fingerprint, result.report.Blocked, result.err)
				}
			}
			assertTreeUnchanged(t, "overlapping preflights", before, fingerprintTree(t, source.root))
		})
	}
}

func TestStandalonePreflightRefusesBothExclusiveAcquirers(t *testing.T) {
	for _, tc := range []struct {
		name    string
		acquire func(string) (*processlock.Lock, error)
	}{
		{"read-write descriptor", processlock.AcquireExisting},
		{"read-only descriptor", processlock.AcquireExistingReadOnly},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := newSourceFixture(t, nil)
			lock, err := tc.acquire(source.dbPath)
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()
			var events []string
			report := preflight(t, source.root, Options{observe: func(event string) { events = append(events, event) }})
			requireBlocked(t, report, CodeSourceBusy)
			if !slices.Equal(events, []string{observationLock}) || report.Fingerprint != "" {
				t.Fatalf("busy source inspected: events=%v, fingerprint=%q", events, report.Fingerprint)
			}
		})
	}
}

type handoffSourceCase struct {
	name string
	mode model.UpgradeHistoryMode
	wal  bool
}

var handoffSourceCases = []handoffSourceCase{
	{"full-WAL-free", model.UpgradeHistoryModeFull, false},
	{"full-with-WAL", model.UpgradeHistoryModeFull, true},
	{"deferred-WAL-clean", model.UpgradeHistoryModeDeferred, false},
}

func newHandoffOptions(t *testing.T, tc handoffSourceCase) Options {
	t.Helper()
	source := newLegacyVolume(t)
	if tc.wal {
		writeUncheckpointedWALFixtures(t, source.databasePath(), handoffWALStatement)
	}
	options := copyInOptions(source, filepath.Join(canonicalTempDir(t), "target"))
	options.Lock = source.lock(t)
	options.HistoryMode = tc.mode
	options.TargetDir = options.TargetRoot
	options.ScratchDir = canonicalTempDir(t)
	options.AvailableBytes = func(string) (int64, error) { return 1 << 40, nil }
	return options
}

func withPreflightEvidence(t *testing.T, options Options) (Options, Report) {
	t.Helper()
	report, evidence, err := PreflightWithExclusiveLock(context.Background(), options, options.Lock, nil)
	if err != nil || !report.Ready || evidence == nil {
		t.Fatalf("exclusive preflight ready=%t blocked=%v, evidence present=%t, err=%v", report.Ready, report.Blocked, evidence != nil, err)
	}
	options.PreflightEvidence = evidence
	return options, report
}

func TestCopyInReusesBoundPreflightEvidence(t *testing.T) {
	for _, tc := range handoffSourceCases {
		t.Run(tc.name, func(t *testing.T) {
			options := newHandoffOptions(t, tc)
			// Count actual source snapshot directories during the entry phase.
			// Backup and staged validation may still use their own snapshots.
			scratchCopies, beforeBackup := 0, true
			if tc.wal {
				old := afterSnapshotCopy
				t.Cleanup(func() { afterSnapshotCopy = old })
				afterSnapshotCopy = func() {
					if beforeBackup {
						matches, err := filepath.Glob(filepath.Join(options.ScratchDir, snapshotDirPrefix+"*", databaseFileName))
						if err != nil {
							t.Fatal(err)
						}
						scratchCopies += len(matches)
					}
				}
			}
			options.Progress = func(ev ProgressEvent) {
				if ev.Stage == StageCopyInBackup || ev.Stage == StageCopyInThinBackup {
					beforeBackup = false
				}
			}
			// The preflight and copy-in may express the same declaration with
			// different spellings; evidence binds to the canonical release.
			options.DeclaredVersion = " " + strings.TrimPrefix(options.DeclaredVersion, "v") + " "
			options, report := withPreflightEvidence(t, options)
			options.DeclaredVersion = pinnedSourceVersion()
			if tc.wal && scratchCopies != 1 {
				t.Fatalf("preflight made %d source scratch snapshots, want 1", scratchCopies)
			}
			var events []string
			options.observe = func(event string) { events = append(events, event) }
			scratchCopies = 0
			result, err := CopyIn(context.Background(), options)
			if err != nil {
				t.Fatalf("copy-in with evidence: %v", err)
			}
			if !slices.Equal(events, []string{observationCopyInPreflightReuse, observationCopyInVerifyAfter}) || scratchCopies != 0 {
				t.Fatalf("reused copy-in events=%v, entry scratch copies=%d", events, scratchCopies)
			}
			if result.Stage != model.UpgradeStageCopyIn || result.SourceFingerprintBefore != report.Fingerprint || result.SourceFingerprintAfter != report.Fingerprint {
				t.Fatalf("copy-in result did not bind the verified preflight state: %+v", result)
			}
			if tc.wal {
				db, err := sql.Open("sqlite", immutableSnapshotDataSourceName(result.TargetDatabase))
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				var value string
				if err := db.QueryRow(`select value from settings where key = 'handoff_wal'`).Scan(&value); err != nil || value != "preserved" {
					t.Fatalf("target setting from WAL = %q, %v", value, err)
				}
			}

			options.TargetRoot = filepath.Join(canonicalTempDir(t), "standalone")
			options.BundleDir = DefaultBundleDirectory(options.TargetRoot)
			options.PreflightEvidence = nil
			events, scratchCopies, beforeBackup = nil, 0, true
			standalone, err := CopyIn(context.Background(), options)
			if err != nil {
				t.Fatalf("standalone copy-in: %v", err)
			}
			if !slices.Equal(events, []string{observationCopyInEntryFingerprint, observationCopyInEntryCompat, observationCopyInVerifyAfter}) {
				t.Fatalf("standalone copy-in events=%v, want entry fingerprint, entry compatibility, and final verification", events)
			}
			if tc.wal && scratchCopies != 1 {
				t.Fatalf("standalone copy-in made %d entry scratch snapshots, want 1", scratchCopies)
			}
			if standalone.Stage != result.Stage || standalone.SourceVersion != result.SourceVersion ||
				standalone.SourceFingerprintBefore != result.SourceFingerprintBefore || standalone.SourceFingerprintAfter != result.SourceFingerprintAfter ||
				(tc.mode == model.UpgradeHistoryModeDeferred && standalone.BackupSourceRevision != result.BackupSourceRevision) {
				t.Fatalf("standalone result differs on source identity or committed stage: standalone=%+v reused=%+v", standalone, result)
			}
		})
	}
}

func TestCopyInEvidenceRejectsSourceChangeBeforeTargetWrites(t *testing.T) {
	for _, tc := range handoffSourceCases {
		t.Run(tc.name, func(t *testing.T) {
			options, _ := withPreflightEvidence(t, newHandoffOptions(t, tc))
			writeFixtureFile(t, filepath.Join(options.LegacyRoot, "after-preflight"), "new source member")
			_, err := CopyIn(context.Background(), options)
			requireHandoffError(t, err, UpgradeErrorSourceChanged)
			requireHandoffAbsent(t, options.TargetRoot)
		})
	}
}

func TestCopyInEvidenceStillRollsBackOnFinalSourceDrift(t *testing.T) {
	for _, tc := range []handoffSourceCase{handoffSourceCases[0], handoffSourceCases[2]} {
		t.Run(tc.name, func(t *testing.T) {
			for _, phase := range []string{"backup-verified", "target-restored"} {
				t.Run(phase, func(t *testing.T) {
					options, _ := withPreflightEvidence(t, newHandoffOptions(t, tc))
					mutateSource := func() {
						// A non-DB member changes the manifest without tripping the
						// immutable database's separate Close validation.
						writeFixtureFile(t, filepath.Join(options.LegacyRoot, "out-of-band"), "new source member")
					}
					var moved, verified bool
					options.checkpoint = func(got string) error {
						if got == "target-restored" {
							_, err := os.Stat(filepath.Join(options.TargetRoot, dataKeyFileName))
							moved = err == nil
						}
						if got == phase {
							mutateSource()
						}
						return nil
					}
					options.observe = func(event string) { verified = verified || event == observationCopyInVerifyAfter }
					_, err := CopyIn(context.Background(), options)
					requireHandoffError(t, err, UpgradeErrorSourceChanged)
					if !moved || !verified {
						t.Fatalf("did not exercise rollback after final verification: moved=%t, verified=%t", moved, verified)
					}
					for _, name := range []string{databaseFileName, dataKeyFileName, archivesDirName, copyInWorkDirectoryName} {
						requireHandoffAbsent(t, filepath.Join(options.TargetRoot, name))
					}
					if _, err := os.Stat(options.BundleDir); err != nil {
						t.Fatalf("verified backup lost during rollback: %v", err)
					}
				})
			}
		})
	}
}

func TestCopyInRejectsPreflightEvidenceNotBoundToThisRun(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*testing.T, *Options)
	}{
		{"empty evidence", func(_ *testing.T, o *Options) { o.PreflightEvidence = &PreflightEvidence{} }},
		{"reacquired lock", func(t *testing.T, o *Options) {
			if err := o.Lock.Close(); err != nil {
				t.Fatal(err)
			}
			o.Lock = (legacyVolume{root: o.LegacyRoot}).lock(t)
		}},
		{"different source", func(t *testing.T, o *Options) {
			other := newLegacyVolume(t)
			o.LegacyRoot, o.Lock = other.root, other.lock(t)
		}},
		{"different release", func(_ *testing.T, o *Options) { o.DeclaredVersion = "v1.14.9" }},
		{"different history mode", func(_ *testing.T, o *Options) { o.HistoryMode = model.UpgradeHistoryModeDeferred }},
		{"uncacheable metadata", func(_ *testing.T, o *Options) { o.PreflightEvidence.sourceMeta = SourceTreeMetadata{Uncacheable: true} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options, _ := withPreflightEvidence(t, newHandoffOptions(t, handoffSourceCases[0]))
			tc.change(t, &options)
			_, err := CopyIn(context.Background(), options)
			requireHandoffError(t, err, UpgradeErrorSourceChanged)
			requireHandoffAbsent(t, options.TargetRoot)
		})
	}
}

func TestExclusivePreflightRejectsInvalidLockInputs(t *testing.T) {
	options := newHandoffOptions(t, handoffSourceCases[0])
	if err := options.Lock.Close(); err != nil {
		t.Fatal(err)
	}
	shared, err := processlock.AcquireExistingShared(SourceDatabasePath(options.LegacyRoot))
	if err != nil {
		t.Fatal(err)
	}
	defer shared.Close()
	other := newLegacyVolume(t).lock(t)
	for _, tc := range []struct {
		name    string
		lock    *processlock.Lock
		lockErr error
	}{
		{"no lock or acquisition error", nil, nil},
		{"both lock and error", other, processlock.ErrLocked},
		{"different database", other, nil},
		{"closed lock", options.Lock, nil},
		{"shared lock", shared, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var events []string
			options.observe = func(event string) { events = append(events, event) }
			report, evidence, err := PreflightWithExclusiveLock(context.Background(), options, tc.lock, tc.lockErr)
			if err == nil || report.Ready || evidence != nil || !slices.Equal(events, []string{observationLock}) {
				t.Fatalf("invalid fence accepted or source read: ready=%t evidence=%t err=%v events=%v", report.Ready, evidence != nil, err, events)
			}
		})
	}
	options.Lock = shared
	if _, err := CopyIn(context.Background(), options); !errors.Is(err, processlock.ErrLocked) {
		t.Fatalf("CopyIn under a shared lock: %v, want ErrLocked", err)
	}
	requireHandoffAbsent(t, options.TargetRoot)
}

func TestExclusivePreflightDoesNotMintEvidenceAfterLateDrift(t *testing.T) {
	for _, tc := range []struct {
		name      string
		checkName string
		wantCode  string
		mutate    func(*testing.T, Options)
	}{
		{
			name:      "metadata drift",
			checkName: CheckFingerprint,
			wantCode:  CodeSourceChanged,
			mutate: func(t *testing.T, options Options) {
				writeFixtureFile(t, filepath.Join(options.LegacyRoot, "late-drift"), "new source member")
			},
		},
		{
			name:      "closed lock",
			checkName: CheckSourceOwnership,
			wantCode:  CodeSourceLockUnavailable,
			mutate: func(t *testing.T, options Options) {
				if err := options.Lock.Close(); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:      "removed lock marker",
			checkName: CheckSourceOwnership,
			wantCode:  CodeSourceLockUnavailable,
			mutate: func(t *testing.T, options Options) {
				if err := os.Remove(options.Lock.Path()); err != nil {
					t.Fatal(err)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := newHandoffOptions(t, handoffSourceCases[0])
			options.observe = func(event string) {
				if event == observationDisk {
					tc.mutate(t, options)
				}
			}
			report, evidence, err := PreflightWithExclusiveLock(context.Background(), options, options.Lock, nil)
			check, found := checkByName(report, tc.checkName)
			if err != nil || report.Ready || evidence != nil || !found || check.Status != StatusBlocked {
				t.Fatalf("preflight after late drift: check=%+v ready=%t evidence=%t err=%v", check, report.Ready, evidence != nil, err)
			}
			if check.Code != tc.wantCode {
				t.Fatalf("late drift code = %q, want %q", check.Code, tc.wantCode)
			}
		})
	}
}

func TestDeferredCopyInEvidenceRejectsSameSizeDBDriftBeforeThinBackupAndRetriesCleanly(t *testing.T) {
	for _, tc := range []struct {
		name              string
		sameStampMetadata bool
	}{
		{name: "between-entry-and-snapshot", sameStampMetadata: false},
		{name: "same-stamp-same-size", sameStampMetadata: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := newHandoffOptions(t, handoffSourceCases[2])
			dbPath := SourceDatabasePath(options.LegacyRoot)

			seedSameSizeRow := func(val string) {
				db, err := sql.Open("sqlite", dbPath)
				if err != nil {
					t.Fatalf("open source db: %v", err)
				}
				db.SetMaxOpenConns(1)
				if _, err := db.Exec(`pragma journal_mode = delete`); err != nil {
					_ = db.Close()
					t.Fatalf("set delete journal mode: %v", err)
				}
				if _, err := db.Exec(`insert or replace into settings (key, value, updated_at_ms) values ('same_size_drift', ?, 1)`, val); err != nil {
					_ = db.Close()
					t.Fatalf("write setting %q: %v", val, err)
				}
				if err := db.Close(); err != nil {
					t.Fatalf("close source db: %v", err)
				}
			}

			seedSameSizeRow("aaaa")
			sizeBefore, err := os.Stat(dbPath)
			if err != nil {
				t.Fatalf("stat source db before: %v", err)
			}

			options, _ = withPreflightEvidence(t, options)
			mutateSameSize := func() {
				seedSameSizeRow("bbbb")
				sizeAfter, statErr := os.Stat(dbPath)
				if statErr != nil {
					t.Fatalf("stat source db after: %v", statErr)
				}
				if sizeAfter.Size() != sizeBefore.Size() {
					t.Fatalf("source db size changed: %d -> %d; test requires same-size overwrite", sizeBefore.Size(), sizeAfter.Size())
				}
			}

			if tc.sameStampMetadata {
				mutateSameSize()
				// Simulate a coarse-timestamp filesystem where metadata stamps
				// appear unchanged despite same-size byte modification.
				meta, metaErr := IdentifySourceTree(context.Background(), options.LegacyRoot)
				if metaErr != nil {
					t.Fatalf("IdentifySourceTree: %v", metaErr)
				}
				stamp, eligible, stampErr := captureImmutableSnapshotStamp(dbPath)
				if stampErr != nil || !eligible {
					t.Fatalf("captureImmutableSnapshotStamp: eligible=%t err=%v", eligible, stampErr)
				}
				options.PreflightEvidence.sourceMeta = meta
				options.PreflightEvidence.sourceDBStamp = stamp
			} else {
				options.observe = func(event string) {
					if event == observationCopyInPreflightReuse {
						mutateSameSize()
					}
				}
			}

			_, err = CopyIn(context.Background(), options)
			requireHandoffError(t, err, UpgradeErrorSourceChanged)
			// Thin backup manifest must never be published from drifted bytes.
			requireHandoffAbsent(t, filepath.Join(options.BundleDir, ThinReferenceManifestFilename))
			for _, name := range []string{databaseFileName, dataKeyFileName, copyInWorkDirectoryName} {
				requireHandoffAbsent(t, filepath.Join(options.TargetRoot, name))
			}

			// A fresh preflight + copy-in retry against the now-stable source
			// using the exact same bundle and target paths must succeed.
			options.observe = nil
			options.PreflightEvidence = nil
			retryOpts, retryReport := withPreflightEvidence(t, options)
			retryResult, retryErr := CopyIn(context.Background(), retryOpts)
			if retryErr != nil {
				t.Fatalf("retry CopyIn with same bundle failed: %v", retryErr)
			}
			if retryResult.Stage != model.UpgradeStageCopyIn || retryResult.SourceFingerprintAfter != retryReport.Fingerprint {
				t.Fatalf("retry result = %+v, want committed copy_in matching %s", retryResult, retryReport.Fingerprint)
			}
			db, err := sql.Open("sqlite", immutableSnapshotDataSourceName(retryResult.TargetDatabase))
			if err != nil {
				t.Fatalf("open published target db: %v", err)
			}
			defer db.Close()
			var gotVal string
			if err := db.QueryRow(`select value from settings where key = 'same_size_drift'`).Scan(&gotVal); err != nil || gotVal != "bbbb" {
				t.Fatalf("target setting = %q, %v; want %q", gotVal, err, "bbbb")
			}
		})
	}
}

func TestDeferredCopyInUncacheableScratchRejectsDriftDuringStatsAndRetriesCleanly(t *testing.T) {
	prevIdentify := identifyChangeStamp
	prevSnapshot := snapshotChangeStamp
	t.Cleanup(func() {
		identifyChangeStamp = prevIdentify
		snapshotChangeStamp = prevSnapshot
	})
	unavailable := func(string) (string, error) {
		return "", copyinmarker.ErrChangeStampUnavailable
	}
	identifyChangeStamp = unavailable
	snapshotChangeStamp = unavailable

	options := newHandoffOptions(t, handoffSourceCases[2])
	dbPath := SourceDatabasePath(options.LegacyRoot)

	report, evidence, err := PreflightWithExclusiveLock(context.Background(), options, options.Lock, nil)
	if err != nil || !report.Ready {
		t.Fatalf("deferred preflight on uncacheable fs: ready=%t blocked=%v err=%v", report.Ready, report.Blocked, err)
	}
	if evidence != nil {
		t.Fatal("deferred preflight minted reusable evidence despite unavailable change stamps")
	}

	// Mutate the live source database with an additional event row AFTER the
	// private scratch snapshot of revision A has already been taken, so the
	// scratch snapshot's counts/bounds diverge from the live database bytes.
	mutated := false
	options.observe = func(event string) {
		if event == observationCopyInEntryCompat && !mutated {
			mutated = true
			db, openErr := sql.Open("sqlite", dbPath)
			if openErr != nil {
				t.Errorf("open live source db: %v", openErr)
				return
			}
			db.SetMaxOpenConns(1)
			if _, execErr := db.Exec(`pragma journal_mode = delete`); execErr != nil {
				_ = db.Close()
				t.Errorf("set delete journal mode: %v", execErr)
				return
			}
			now := time.Now().UTC()
			if _, execErr := db.Exec(`insert into usage_events (
				event_hash, timestamp_ms, timestamp, provider, executor_type, model, requested_model, resolved_model,
				api_key_hash, input_tokens, output_tokens, total_tokens, created_at_ms
			) values ('uncacheable-drift-event', ?, ?, 'openai', 'openai', 'gpt-5', 'gpt-5', 'gpt-5', 'key-a', 10, 20, 30, ?)`,
				now.UnixMilli(), now.Format(time.RFC3339), now.UnixMilli()); execErr != nil {
				_ = db.Close()
				t.Errorf("insert drifted usage_events row: %v", execErr)
				return
			}
			if closeErr := db.Close(); closeErr != nil {
				t.Errorf("close drifted source db: %v", closeErr)
			}
		}
	}

	_, err = CopyIn(context.Background(), options)
	if !mutated {
		t.Fatal("test setup error: observationCopyInEntryCompat did not fire")
	}
	requireHandoffError(t, err, UpgradeErrorSourceChanged)
	requireHandoffAbsent(t, filepath.Join(options.BundleDir, ThinReferenceManifestFilename))
	for _, name := range []string{databaseFileName, dataKeyFileName, copyInWorkDirectoryName} {
		requireHandoffAbsent(t, filepath.Join(options.TargetRoot, name))
	}

	// Retry against the now-stable revision B source using the exact same bundle
	// and target paths (still with unavailable change stamps).
	options.observe = nil
	options.PreflightEvidence = nil
	retryReport, retryEvidence, retryPreflightErr := PreflightWithExclusiveLock(context.Background(), options, options.Lock, nil)
	if retryPreflightErr != nil || !retryReport.Ready || retryEvidence != nil {
		t.Fatalf("retry preflight on uncacheable fs: ready=%t evidence=%t err=%v", retryReport.Ready, retryEvidence != nil, retryPreflightErr)
	}
	retryResult, retryErr := CopyIn(context.Background(), options)
	if retryErr != nil {
		t.Fatalf("retry deferred CopyIn on uncacheable fs failed: %v", retryErr)
	}
	if retryResult.Stage != model.UpgradeStageCopyIn || retryResult.SourceFingerprintAfter != retryReport.Fingerprint {
		t.Fatalf("retry result = %+v, want committed copy_in matching %s", retryResult, retryReport.Fingerprint)
	}
	targetDB, err := sql.Open("sqlite", immutableSnapshotDataSourceName(retryResult.TargetDatabase))
	if err != nil {
		t.Fatalf("open published target db: %v", err)
	}
	defer targetDB.Close()
	var count int
	if err := targetDB.QueryRow(`select count(*) from usage_events where event_hash = 'uncacheable-drift-event'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("target drifted event count = %d, %v; want 1", count, err)
	}
}

func TestPreflightWithholdsEvidenceWhenChangeStampUnavailable(t *testing.T) {
	prev := identifyChangeStamp
	t.Cleanup(func() { identifyChangeStamp = prev })
	identifyChangeStamp = func(string) (string, error) {
		return "", copyinmarker.ErrChangeStampUnavailable
	}

	options := newHandoffOptions(t, handoffSourceCases[0])
	report, evidence, err := PreflightWithExclusiveLock(context.Background(), options, options.Lock, nil)
	if err != nil || !report.Ready {
		t.Fatalf("preflight on uncacheable fs: ready=%t blocked=%v err=%v", report.Ready, report.Blocked, err)
	}
	if evidence != nil {
		t.Fatal("preflight minted reusable evidence despite unavailable change stamps")
	}

	var events []string
	options.observe = func(event string) { events = append(events, event) }
	result, err := CopyIn(context.Background(), options)
	if err != nil {
		t.Fatalf("fallback standalone CopyIn: %v", err)
	}
	if result.Stage != model.UpgradeStageCopyIn {
		t.Fatalf("stage = %q, want copy_in", result.Stage)
	}
	if !slices.Equal(events, []string{observationCopyInEntryFingerprint, observationCopyInEntryCompat, observationCopyInVerifyAfter}) {
		t.Fatalf("fallback events = %v, want full entry validation", events)
	}
}

func TestCopyInEvidenceSupportsUndeclaredWhitespaceAndResume(t *testing.T) {
	t.Run("whitespace-only declared version", func(t *testing.T) {
		options := newHandoffOptions(t, handoffSourceCases[0])
		options.DeclaredVersion = "   "
		options, report := withPreflightEvidence(t, options)
		result, err := CopyIn(context.Background(), options)
		if err != nil {
			t.Fatalf("copy-in with whitespace declared version: %v", err)
		}
		if result.SourceVersion != VersionUnknown || result.SourceFingerprintBefore != report.Fingerprint {
			t.Fatalf("result = %+v, want unknown version and preflight fingerprint", result)
		}
		// Idempotent second run under fresh evidence returns AlreadyComplete.
		againOpts, _ := withPreflightEvidence(t, options)
		again, err := CopyIn(context.Background(), againOpts)
		if err != nil || !again.AlreadyComplete || again.Restored {
			t.Fatalf("second run = %+v (err=%v), want AlreadyComplete without restore", again, err)
		}
	})

	t.Run("resume after interrupted materializing phase", func(t *testing.T) {
		options := newHandoffOptions(t, handoffSourceCases[0])
		interruptedOpts, _ := withPreflightEvidence(t, options)
		sentinel := errors.New("stop after target-restored")
		interruptedOpts.checkpoint = func(phase string) error {
			if phase == "target-restored" {
				return sentinel
			}
			return nil
		}
		if _, err := CopyIn(context.Background(), interruptedOpts); !errors.Is(err, sentinel) {
			t.Fatalf("interrupted copy-in = %v, want sentinel", err)
		}
		resumedOpts, report := withPreflightEvidence(t, options)
		result, err := CopyIn(context.Background(), resumedOpts)
		if err != nil {
			t.Fatalf("resumed copy-in with evidence: %v", err)
		}
		if result.Stage != model.UpgradeStageCopyIn || result.SourceFingerprintAfter != report.Fingerprint {
			t.Fatalf("resumed result = %+v, want committed copy_in", result)
		}
	})
}

func requireHandoffError(t *testing.T, err error, want UpgradeErrorCode) {
	t.Helper()
	if code, ok := UpgradeErrorCodeOf(err); !ok || code != want {
		t.Fatalf("error = %v (code=%q), want %q", err, code, want)
	}
}

func requireHandoffAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("%s should not exist: %v", path, err)
	}
}
