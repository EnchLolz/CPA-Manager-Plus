package upgrade

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/maintenancebundle"
)

func thinDatabaseRefForVolume(t *testing.T, v legacyVolume) ThinDatabaseRef {
	t.Helper()
	dbPath := v.databasePath()
	info, err := os.Lstat(dbPath)
	if err != nil {
		t.Fatalf("stat source db: %v", err)
	}
	digest, err := fileContentDigest(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("digest source db: %v", err)
	}
	return ThinDatabaseRef{
		SizeBytes:   info.Size(),
		SHA256:      digest,
		MinEventID:  1,
		MaxEventID:  2,
		TotalEvents: 2,
		RetainedCounts: map[string]int64{
			"usage event": 2,
		},
	}
}

func TestCreateVerifyAndRevalidateThinReferenceBackup(t *testing.T) {
	ctx := context.Background()
	volume := newLegacyVolume(t)
	bundleDir := filepath.Join(canonicalTempDir(t), "thin-bundle")
	ref := thinDatabaseRefForVolume(t, volume)

	manifest, manifestSHA, err := CreateThinReferenceBackup(ctx, volume.root, bundleDir, ref)
	if err != nil {
		t.Fatalf("CreateThinReferenceBackup: %v", err)
	}
	if manifest.Format != ThinReferenceManifestFormat {
		t.Fatalf("manifest.Format = %q, want %q", manifest.Format, ThinReferenceManifestFormat)
	}
	if !isValidSHA256Hex(manifestSHA) {
		t.Fatalf("manifestSHA = %q, want 64 hex chars", manifestSHA)
	}
	if !IsThinReferenceBundle(bundleDir) {
		t.Fatal("IsThinReferenceBundle = false, want true")
	}

	// Verify 0600 permissions on data-key and manifest.
	keyInfo, err := os.Lstat(filepath.Join(bundleDir, thinDataKeyMemberName))
	if err != nil {
		t.Fatalf("stat bundle data-key: %v", err)
	}
	if keyInfo.Mode().Perm() != 0o600 {
		t.Fatalf("data-key perm = %#o, want 0600", keyInfo.Mode().Perm())
	}
	if _, err := os.Lstat(filepath.Join(bundleDir, fullBundleManifestFilename)); !os.IsNotExist(err) {
		t.Fatalf("thin backup should not write manifest.json, got err=%v", err)
	}

	// VerifyThinReferenceBackup succeeds and produces identical manifest + digest.
	verifiedManifest, verifiedSHA, err := VerifyThinReferenceBackup(ctx, bundleDir)
	if err != nil {
		t.Fatalf("VerifyThinReferenceBackup: %v", err)
	}
	if verifiedSHA != manifestSHA || verifiedManifest.SourceDatabase.SHA256 != ref.SHA256 {
		t.Fatalf("verified mismatch: sha=%q/%q db=%q/%q", verifiedSHA, manifestSHA, verifiedManifest.SourceDatabase.SHA256, ref.SHA256)
	}

	// RevalidateThinReferenceBackup checks sourceRoot DB + data-key + archives.
	revalManifest, revalSHA, err := RevalidateThinReferenceBackup(ctx, volume.root, bundleDir, ref)
	if err != nil {
		t.Fatalf("RevalidateThinReferenceBackup: %v", err)
	}
	if revalSHA != manifestSHA || revalManifest.Format != ThinReferenceManifestFormat {
		t.Fatalf("revalidated mismatch: sha=%q format=%q", revalSHA, revalManifest.Format)
	}

	// Unified verifyUpgradeBackup dispatches to thin path cleanly.
	unified, err := verifyUpgradeBackup(ctx, bundleDir)
	if err != nil {
		t.Fatalf("verifyUpgradeBackup: %v", err)
	}
	if !unified.IsThin || unified.ManifestSHA256 != manifestSHA {
		t.Fatalf("unified = %+v, want IsThin=true sha=%q", unified, manifestSHA)
	}
}

func TestThinReferenceBackupRejectsCrossModeMixingAndCorruption(t *testing.T) {
	ctx := context.Background()
	volume := newLegacyVolume(t)
	ref := thinDatabaseRefForVolume(t, volume)

	t.Run("Create refuses directory with manifest.json", func(t *testing.T) {
		bundleDir := filepath.Join(canonicalTempDir(t), "full-bundle")
		if err := os.MkdirAll(bundleDir, 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(bundleDir, fullBundleManifestFilename), []byte(`{"version":2}`), 0o600); err != nil {
			t.Fatalf("write manifest.json: %v", err)
		}
		if _, _, err := CreateThinReferenceBackup(ctx, volume.root, bundleDir, ref); err == nil {
			t.Fatal("expected CreateThinReferenceBackup to refuse directory containing manifest.json")
		}
	})

	t.Run("Verify and verifyUpgradeBackup refuse mixed manifest.json + thin-reference-manifest.json", func(t *testing.T) {
		bundleDir := filepath.Join(canonicalTempDir(t), "mixed-bundle")
		if _, _, err := CreateThinReferenceBackup(ctx, volume.root, bundleDir, ref); err != nil {
			t.Fatalf("CreateThinReferenceBackup: %v", err)
		}
		if err := os.WriteFile(filepath.Join(bundleDir, fullBundleManifestFilename), []byte(`{"version":2}`), 0o600); err != nil {
			t.Fatalf("write manifest.json: %v", err)
		}
		if IsThinReferenceBundle(bundleDir) {
			t.Fatal("IsThinReferenceBundle must return false when manifest.json is also present")
		}
		if _, _, err := VerifyThinReferenceBackup(ctx, bundleDir); err == nil {
			t.Fatal("VerifyThinReferenceBackup must refuse mixed bundle")
		}
		if _, err := verifyUpgradeBackup(ctx, bundleDir); err == nil {
			t.Fatal("verifyUpgradeBackup must fail closed when both manifests exist")
		}
	})

	t.Run("Verify rejects tampered data-key, archive, unknown fields, and extra files", func(t *testing.T) {
		bundleDir := filepath.Join(canonicalTempDir(t), "tamper-bundle")
		if _, _, err := CreateThinReferenceBackup(ctx, volume.root, bundleDir, ref); err != nil {
			t.Fatalf("CreateThinReferenceBackup: %v", err)
		}
		origKey, err := os.ReadFile(filepath.Join(bundleDir, thinDataKeyMemberName))
		if err != nil {
			t.Fatalf("read key: %v", err)
		}
		if err := os.WriteFile(filepath.Join(bundleDir, thinDataKeyMemberName), []byte(strings.Repeat("x", len(origKey))), 0o600); err != nil {
			t.Fatalf("tamper key: %v", err)
		}
		if _, _, err := VerifyThinReferenceBackup(ctx, bundleDir); err == nil {
			t.Fatal("VerifyThinReferenceBackup accepted tampered data-key")
		}
		if err := os.WriteFile(filepath.Join(bundleDir, thinDataKeyMemberName), origKey, 0o600); err != nil {
			t.Fatalf("restore key: %v", err)
		}

		// Extra unrecorded file must be refused.
		extraPath := filepath.Join(bundleDir, "extra.bin")
		if err := os.WriteFile(extraPath, []byte("extra"), 0o600); err != nil {
			t.Fatalf("write extra file: %v", err)
		}
		if _, _, err := VerifyThinReferenceBackup(ctx, bundleDir); err == nil {
			t.Fatal("VerifyThinReferenceBackup accepted extra file")
		}
		_ = os.Remove(extraPath)

		// Negative retained count in manifest must be refused.
		manifestPath := filepath.Join(bundleDir, ThinReferenceManifestFilename)
		rawManifest, err := os.ReadFile(manifestPath)
		if err != nil {
			t.Fatalf("read manifest: %v", err)
		}
		var m ThinReferenceManifest
		if err := json.Unmarshal(rawManifest, &m); err != nil {
			t.Fatalf("unmarshal manifest: %v", err)
		}
		m.SourceDatabase.RetainedCounts["usage event"] = -1
		badBytes, _ := json.MarshalIndent(m, "", "  ")
		if err := os.WriteFile(manifestPath, badBytes, 0o600); err != nil {
			t.Fatalf("write negative count manifest: %v", err)
		}
		if _, _, err := VerifyThinReferenceBackup(ctx, bundleDir); err == nil {
			t.Fatal("VerifyThinReferenceBackup accepted negative retainedCount")
		}
	})

	t.Run("Revalidate detects source DB digest mismatch and changed source data.key", func(t *testing.T) {
		bundleDir := filepath.Join(canonicalTempDir(t), "reval-bundle")
		if _, _, err := CreateThinReferenceBackup(ctx, volume.root, bundleDir, ref); err != nil {
			t.Fatalf("CreateThinReferenceBackup: %v", err)
		}
		wrongDigestRef := cloneThinDatabaseRef(ref)
		wrongDigestRef.SHA256 = strings.Repeat("f", 64)
		if _, _, err := RevalidateThinReferenceBackup(ctx, volume.root, bundleDir, wrongDigestRef); err == nil {
			t.Fatal("expected RevalidateThinReferenceBackup to reject expectedRef SHA256 mismatch")
		}

		wrongRetainedRef := cloneThinDatabaseRef(ref)
		wrongRetainedRef.RetainedCounts["usage event"] = ref.RetainedCounts["usage event"] + 1
		if _, _, err := RevalidateThinReferenceBackup(ctx, volume.root, bundleDir, wrongRetainedRef); err == nil {
			t.Fatal("expected RevalidateThinReferenceBackup to reject expectedRef retainedCounts mismatch")
		}

		wrongRangeRef := cloneThinDatabaseRef(ref)
		wrongRangeRef.MaxEventID = ref.MaxEventID + 1
		if _, _, err := RevalidateThinReferenceBackup(ctx, volume.root, bundleDir, wrongRangeRef); err == nil {
			t.Fatal("expected RevalidateThinReferenceBackup to reject expectedRef event range mismatch")
		}

		// Mutate source data.key keeping same size.
		srcKeyPath := filepath.Join(volume.root, dataKeyFileName)
		origSrcKey, err := os.ReadFile(srcKeyPath)
		if err != nil {
			t.Fatalf("read source key: %v", err)
		}
		mutated := append([]byte(nil), origSrcKey...)
		mutated[0] ^= 0xff
		if err := os.WriteFile(srcKeyPath, mutated, 0o600); err != nil {
			t.Fatalf("mutate source key: %v", err)
		}
		if _, _, err := RevalidateThinReferenceBackup(ctx, volume.root, bundleDir, ref); err == nil {
			t.Fatal("expected RevalidateThinReferenceBackup to reject modified source data.key")
		}
	})

	t.Run("verifyUpgradeBackup dispatches full maintenancebundle cleanly", func(t *testing.T) {
		fullVol := newLegacyVolume(t)
		bundleDir := filepath.Join(canonicalTempDir(t), "full-verify-bundle")
		lock := fullVol.lock(t)
		layout := maintenancebundle.Layout{
			DatabasePath: fullVol.databasePath(),
			DataKeyPath:  filepath.Join(fullVol.root, dataKeyFileName),
			ConfigPath:   filepath.Join(fullVol.root, "config.yaml"),
			ArchivesPath: filepath.Join(fullVol.root, archivesDirName),
		}
		if _, err := maintenancebundle.CreateWithScratch(ctx, layout, bundleDir, lock, canonicalTempDir(t)); err != nil {
			_ = lock.Close()
			t.Fatalf("CreateWithScratch: %v", err)
		}
		_ = lock.Close()

		verified, err := verifyUpgradeBackup(ctx, bundleDir)
		if err != nil {
			t.Fatalf("verifyUpgradeBackup full: %v", err)
		}
		if verified.IsThin || verified.ManifestSHA256 == "" || !verified.FullManifest.Entries["database"].Present {
			t.Fatalf("unexpected full verification result: %+v", verified)
		}
	})
}

func TestValidateThinDatabaseRefRejectsInvalidBoundsAndRetainedCounts(t *testing.T) {
	valid := ThinDatabaseRef{
		SizeBytes:   4096,
		SHA256:      strings.Repeat("a", 64),
		MinEventID:  1,
		MaxEventID:  10,
		TotalEvents: 10,
		RetainedCounts: map[string]int64{
			"usage event": 10,
		},
	}
	if err := validateThinDatabaseRef(valid); err != nil {
		t.Fatalf("valid ThinDatabaseRef rejected: %v", err)
	}

	emptyEvents := ThinDatabaseRef{
		SizeBytes:   4096,
		SHA256:      strings.Repeat("a", 64),
		MinEventID:  0,
		MaxEventID:  0,
		TotalEvents: 0,
		RetainedCounts: map[string]int64{
			"usage event": 0,
		},
	}
	if err := validateThinDatabaseRef(emptyEvents); err != nil {
		t.Fatalf("valid zero-event ThinDatabaseRef rejected: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*ThinDatabaseRef)
	}{
		{
			name: "empty retainedCounts map",
			mutate: func(r *ThinDatabaseRef) {
				r.RetainedCounts = map[string]int64{}
			},
		},
		{
			name: "missing required usage event key",
			mutate: func(r *ThinDatabaseRef) {
				r.RetainedCounts = map[string]int64{"other": 10}
			},
		},
		{
			name: "retained usage event smaller than totalEvents",
			mutate: func(r *ThinDatabaseRef) {
				r.RetainedCounts = map[string]int64{"usage event": 9}
			},
		},
		{
			name: "totalEvents positive with minEventId zero",
			mutate: func(r *ThinDatabaseRef) {
				r.MinEventID = 0
				r.MaxEventID = 10
				r.TotalEvents = 10
			},
		},
		{
			name: "totalEvents positive with maxEventId smaller than minEventId",
			mutate: func(r *ThinDatabaseRef) {
				r.MinEventID = 10
				r.MaxEventID = 5
				r.TotalEvents = 5
			},
		},
		{
			name: "totalEvents zero with non-zero bounds",
			mutate: func(r *ThinDatabaseRef) {
				r.TotalEvents = 0
				r.MinEventID = 1
				r.MaxEventID = 1
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			candidate := cloneThinDatabaseRef(valid)
			tc.mutate(&candidate)
			if err := validateThinDatabaseRef(candidate); err == nil {
				t.Fatalf("validateThinDatabaseRef accepted %s: %+v", tc.name, candidate)
			}
		})
	}
}

func TestRequireRecordedThinMembersRejectsIntermediateSymlink(t *testing.T) {
	ctx := context.Background()
	volume := newLegacyVolume(t)
	ref := thinDatabaseRefForVolume(t, volume)
	bundleDir := filepath.Join(canonicalTempDir(t), "symlink-check-bundle")
	manifest, _, err := CreateThinReferenceBackup(ctx, volume.root, bundleDir, ref)
	if err != nil {
		t.Fatalf("CreateThinReferenceBackup: %v", err)
	}

	// Replace usage-archives/2026-03 with a symlink pointing to a relocated copy.
	relocatedDir := filepath.Join(canonicalTempDir(t), "relocated-month")
	origMonthDir := filepath.Join(volume.root, archivesDirName, "2026-03")
	if err := os.Rename(origMonthDir, relocatedDir); err != nil {
		t.Fatalf("rename month dir: %v", err)
	}
	if err := os.Symlink(relocatedDir, origMonthDir); err != nil {
		t.Fatalf("symlink month dir: %v", err)
	}

	if err := requireRecordedThinMembers(ctx, volume.root, manifest); err == nil {
		t.Fatal("requireRecordedThinMembers accepted intermediate symlink under usage-archives")
	}
}
