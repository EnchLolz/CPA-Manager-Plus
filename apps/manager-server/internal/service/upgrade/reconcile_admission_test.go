package upgrade

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
)

func TestReconcileAdmissionReusesSourceVerification(t *testing.T) {
	for _, mode := range []model.UpgradeHistoryMode{model.UpgradeHistoryModeFull, model.UpgradeHistoryModeDeferred} {
		t.Run(string(mode), func(t *testing.T) {
			ctx := context.Background()
			var volume legacyVolume
			if mode == model.UpgradeHistoryModeDeferred {
				volume, _, _ = newDeferredLegacyVolume(t, true, true)
			} else {
				volume = newLegacyVolume(t)
			}
			target := canonicalTempDir(t)
			scratch := canonicalTempDir(t)
			options := copyInOptions(volume, target)
			options.HistoryMode = mode
			options.ScratchDir = scratch
			options.AvailableBytes = func(string) (int64, error) { return 10 << 30, nil }
			cpa := canonicalTempDir(t)
			if err := os.WriteFile(filepath.Join(cpa, "config.yaml"), []byte("version: 8.0.55\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			options.CPADir = cpa
			counts := map[string]int{}
			options.observe = func(event string) { counts[event]++ }
			baseline := options
			baseline.TargetDir = target
			preflight, err := Preflight(ctx, baseline)
			if err != nil || !preflight.Ready {
				t.Fatalf("preflight: %+v, err=%v", preflight, err)
			}
			if counts[observationFingerprint]+counts[observationFingerprintAfter] != 2 || counts[observationQuickCheck] != 1 {
				t.Fatalf("baseline source reads: %v", counts)
			}

			options.Lock = volume.lock(t)
			result, err := CopyIn(ctx, options)
			if err != nil {
				t.Fatalf("copy in: %v", err)
			}
			options.TargetLock, err = processlock.Acquire(TargetDatabasePath(target))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = options.TargetLock.Close() })
			clear(counts)
			options.observe = func(event string) {
				counts[event]++
				if event != observationQuickCheck {
					return
				}
				for _, path := range []string{volume.databasePath(), TargetDatabasePath(target)} {
					other, err := processlock.AcquireExistingReadOnly(path)
					if other != nil {
						_ = other.Close()
					}
					if !errors.Is(err, processlock.ErrLocked) {
						t.Errorf("source inspection did not exclude another owner of %s: %v", path, err)
					}
				}
			}
			var probed []string
			options.AvailableBytes = func(dir string) (int64, error) {
				probed = append(probed, dir)
				if dir != target {
					return 0, errors.New("unexpected volume probe")
				}
				return 10 << 30, nil
			}
			admission, reconciliation, err := ReconcileWithAdmission(ctx, options)
			if err != nil || !admission.Ready || !reconciliation.Recorded {
				t.Fatalf("reconcile: admission=%+v result=%+v err=%v", admission, reconciliation, err)
			}
			if counts[observationFingerprint] != 1 || counts[observationFingerprintAfter] != 1 || counts[observationQuickCheck] != 1 {
				t.Fatalf("reconcile source reads: %v; want just the two reconciliation fingerprints and one quick_check", counts)
			}
			if !reflect.DeepEqual(probed, []string{target}) {
				t.Fatalf("probed volumes = %v, want only the target (no WAL scratch or backup sizing)", probed)
			}
			if admission.Fingerprint != result.SourceFingerprintAfter || admission.Fingerprint != reconciliation.SourceFingerprint ||
				admission.SourceKind != preflight.SourceKind || admission.SourceVersion != preflight.SourceVersion ||
				!reflect.DeepEqual(admission.ParityGaps, preflight.ParityGaps) {
				t.Fatalf("lost preflight summary: admission=%+v baseline=%+v", admission, preflight)
			}
			for _, name := range []string{CheckCPAClassification, CheckSourceVersion, CheckParity} {
				got, ok := checkByName(admission, name)
				want, _ := checkByName(preflight, name)
				if !ok || got != want {
					t.Errorf("%s = %+v, want %+v", name, got, want)
				}
			}
			if mode == model.UpgradeHistoryModeDeferred && reconciliation.HistoryMode != string(mode) {
				t.Errorf("reconcile used history mode %q instead of the recorded deferred handoff", reconciliation.HistoryMode)
			}
		})
	}
}

func TestReconcileAdmissionQualifiesDeclaredVersionWhenCopyInWasUnlabeled(t *testing.T) {
	ctx := context.Background()
	volume := newLegacyVolume(t)
	execSource(t, volume, `insert or replace into settings (key, value, updated_at_ms)
		values ('usage_cache_accounting_semantics_revision', '3', 1)`)
	target := canonicalTempDir(t)
	options := copyInOptions(volume, target)
	options.DeclaredVersion = ""
	options.Lock = volume.lock(t)
	if _, err := CopyIn(ctx, options); err != nil {
		t.Fatalf("copy in unlabeled source: %v", err)
	}
	if row := operationRow(t, TargetDatabasePath(target)); row.SourceVersion != VersionUnknown {
		t.Fatalf("fixture must record an unknown source version: %+v", row)
	}
	lock, err := processlock.Acquire(TargetDatabasePath(target))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	options.TargetLock = lock
	options.DeclaredVersion = "v1.14.5"
	admission, report, err := ReconcileWithAdmission(ctx, options)
	check, _ := checkByName(admission, CheckSourceVersion)
	if code, _ := UpgradeErrorCodeOf(err); code != UpgradeErrorCode(CodeSourceVersionUnsupported) || admission.Ready || report.Recorded ||
		check.Status != StatusBlocked || !strings.Contains(check.Detail, "usage_cache_accounting_semantics_revision=3 (v1.14.6)") {
		t.Fatalf("older source declaration: admission=%+v reconciliation=%+v err=%v", admission, report, err)
	}
	if row := operationRow(t, TargetDatabasePath(target)); row.Stage != model.UpgradeStageCopyIn {
		t.Fatalf("refused reconciliation advanced the ledger: %+v", row)
	}
}

func TestReconcileAdmissionRefusesFailedFinalFingerprintAfterCleanComparison(t *testing.T) {
	copied := newCopiedVolume(t)
	options := copied.reconcileOptions()
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("test"), 0o600); err != nil {
		t.Fatal(err)
	}
	options.observe = func(event string) {
		if event == observationFingerprintAfter {
			if err := os.Symlink(outside, filepath.Join(copied.volume.root, "linked-file")); err != nil {
				t.Fatal(err)
			}
		}
	}
	admission, result, err := ReconcileWithAdmission(context.Background(), options)
	check, _ := checkByName(admission, CheckFingerprint)
	if code, _ := UpgradeErrorCodeOf(err); code != UpgradeErrorCode(CodeSourceSymlinked) || admission.Ready || result.Recorded ||
		check.Status != StatusBlocked || check.Code != CodeSourceSymlinked {
		t.Fatalf("final fingerprint refusal: admission=%+v result=%+v err=%v", admission, result, err)
	}
	if row := operationRow(t, copied.databasePath()); row.Stage != model.UpgradeStageCopyIn {
		t.Fatalf("refused reconciliation advanced the ledger: %+v", row)
	}
}

func TestReconcileAdmissionRefusesUnfencedOrUnboundTargetBeforeSourceRead(t *testing.T) {
	for _, tc := range []struct {
		name string
		code UpgradeErrorCode
		edit func(*testing.T, copiedVolume, *Options)
	}{
		{"no source lock", UpgradeErrorCode(CodeSourceBusy), func(_ *testing.T, _ copiedVolume, options *Options) {
			options.Lock = nil
		}},
		{"no target lock", UpgradeErrorTargetLocked, func(_ *testing.T, _ copiedVolume, options *Options) {
			options.TargetLock = nil
		}},
		{"different target lock", UpgradeErrorTargetLocked, func(t *testing.T, _ copiedVolume, options *Options) {
			other, err := processlock.Acquire(TargetDatabasePath(canonicalTempDir(t)))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = other.Close() })
			options.TargetLock = other
		}},
		{"source fingerprint missing from copy-in record", UpgradeErrorReconcileRecordIncomplete, func(t *testing.T, copied copiedVolume, _ *Options) {
			execTarget(t, copied.databasePath(), `update upgrade_operations set source_fingerprint_after = ''`)
		}},
		{"bundle has both manifest formats", UpgradeErrorCode(CodeHistoryModeBackupConflict), func(t *testing.T, copied copiedVolume, _ *Options) {
			if err := os.WriteFile(filepath.Join(copied.options.BundleDir, ThinReferenceManifestFilename), []byte(`{}`), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"target member differs from the recorded manifest", UpgradeErrorTargetModified, func(t *testing.T, copied copiedVolume, _ *Options) {
			if err := os.WriteFile(filepath.Join(copied.target, "data.key"), []byte("different"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			copied := newCopiedVolume(t)
			options := copied.reconcileOptions()
			tc.edit(t, copied, &options)
			options.observe = func(event string) { t.Errorf("read source before admitting target: %s", event) }
			admission, result, err := ReconcileWithAdmission(context.Background(), options)
			if code, _ := UpgradeErrorCodeOf(err); code != tc.code || admission.Ready || result.Recorded {
				t.Fatalf("admission=%+v result=%+v err=%v; want refusal %q", admission, result, err, tc.code)
			}
			if row := operationRow(t, copied.databasePath()); row.Stage != model.UpgradeStageCopyIn {
				t.Fatalf("refused reconciliation advanced the ledger: %+v", row)
			}
		})
	}
}
