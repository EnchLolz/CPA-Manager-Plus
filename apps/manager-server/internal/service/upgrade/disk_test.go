package upgrade

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/maintenancebundle"
)

func TestDiskCheckSinglePoolStagePeakWithoutAndWithWAL(t *testing.T) {
	oldFSProbe := platformFSProbe
	t.Cleanup(func() { platformFSProbe = oldFSProbe })

	// Realistic 8.94 GB source (Linux.do #51 scenario).
	const sourceBytes int64 = 8_940_000_000
	margin := walHeadroomBytes(sourceBytes) // ceil(8.94 GB * 0.2) = 1_788_000_000
	wantNoWAL := 2*sourceBytes + margin     // 19_668_000_000 (~19.67 GB)
	wantWithWAL := 3*sourceBytes + margin   // 28_608_000_000 (~28.61 GB)
	targetDir := canonicalTempDir(t)
	bundleDir := filepath.Join(canonicalTempDir(t), "bundle")
	scratchDir := canonicalTempDir(t)

	var avail int64
	platformFSProbe = func(string) (fsInfo, error) {
		return fsInfo{devID: 42, hasDevID: true, available: avail, total: 64 << 30}, nil
	}

	// Without WAL: 19.67 GB - 1 fails closed; exact 19.67 GB passes.
	avail = wantNoWAL - 1
	chk, blocked := diskCheck(sourceBytes, "", targetDir, bundleDir, Options{ScratchDir: scratchDir}, nil, false)
	if !blocked || chk.Code != CodeDiskInsufficient {
		t.Fatalf("no-WAL single pool below 2D+M = %+v (blocked=%t), want %s", chk, blocked, CodeDiskInsufficient)
	}
	if !strings.Contains(chk.Detail, "pool[target,bundle,scratch]") || !strings.Contains(chk.Detail, "short=1") {
		t.Fatalf("unexpected pool breakdown detail: %s", chk.Detail)
	}

	avail = wantNoWAL
	chk, blocked = diskCheck(sourceBytes, "", targetDir, bundleDir, Options{ScratchDir: scratchDir}, nil, false)
	if blocked || chk.Status != StatusPass {
		t.Fatalf("no-WAL single pool at exact 2D+M = %+v (blocked=%t), want pass", chk, blocked)
	}

	// With non-empty WAL: reconcile stage needs 3D+M (~28.61 GB) on a single disk.
	avail = wantWithWAL - 1
	chk, blocked = diskCheck(sourceBytes, "", targetDir, bundleDir, Options{ScratchDir: scratchDir}, nil, true)
	if !blocked || chk.Code != CodeDiskInsufficient {
		t.Fatalf("WAL single pool below 3D+M = %+v (blocked=%t), want %s", chk, blocked, CodeDiskInsufficient)
	}
	if !strings.Contains(chk.Detail, "peakStage=reconcile") {
		t.Fatalf("WAL peak stage detail = %s, want peakStage=reconcile", chk.Detail)
	}

	avail = wantWithWAL
	chk, blocked = diskCheck(sourceBytes, "", targetDir, bundleDir, Options{ScratchDir: scratchDir}, nil, true)
	if blocked || chk.Status != StatusPass {
		t.Fatalf("WAL single pool at exact 3D+M = %+v (blocked=%t), want pass", chk, blocked)
	}
}

func TestDiskCheckOverlayConservativeMerge(t *testing.T) {
	oldFSProbe := platformFSProbe
	t.Cleanup(func() { platformFSProbe = oldFSProbe })

	const sourceBytes int64 = 8_940_000_000
	const hostTotal int64 = 59_000_000_000
	margin := walHeadroomBytes(sourceBytes)
	singlePoolNeed := 2*sourceBytes + margin

	targetDir := canonicalTempDir(t)
	bundleDir := filepath.Join(canonicalTempDir(t), "bundle")
	scratchDir := canonicalTempDir(t)

	t.Run("overlay scratch with matching total and close available merges with host volume", func(t *testing.T) {
		platformFSProbe = func(dir string) (fsInfo, error) {
			cleaned := canonicalPath(dir)
			if within(scratchDir, cleaned) {
				// Docker container /tmp on overlayfs: different st_dev, same host total,
				// available within 10 MiB (<= 256 MiB and <= 1%).
				return fsInfo{devID: 999, hasDevID: true, available: 18_000_000_000, total: hostTotal, fsType: "overlay"}, nil
			}
			// Host bind/volume for target and bundle.
			return fsInfo{devID: 100, hasDevID: true, available: 18_010_000_000, total: hostTotal, fsType: "0xef53"}, nil
		}

		chk, blocked := diskCheck(sourceBytes, "", targetDir, bundleDir, Options{ScratchDir: scratchDir}, nil, false)
		if !blocked || chk.Code != CodeDiskInsufficient {
			t.Fatalf("overlay-merged pool at 18 GB should block (need %d), got %+v blocked=%t", singlePoolNeed, chk, blocked)
		}
		if !strings.Contains(chk.Detail, "pool[target,bundle,scratch]") || !strings.Contains(chk.Detail, "merged=overlay") {
			t.Fatalf("expected merged overlay pool detail, got: %s", chk.Detail)
		}
	})

	t.Run("overlay scratch on truly distinct filesystem (different total) stays separate", func(t *testing.T) {
		platformFSProbe = func(dir string) (fsInfo, error) {
			cleaned := canonicalPath(dir)
			if within(scratchDir, cleaned) {
				// Distinct backing volume: different total capacity.
				return fsInfo{devID: 999, hasDevID: true, available: sourceBytes + margin, total: 200_000_000_000, fsType: "overlay"}, nil
			}
			if within(targetDir, cleaned) {
				return fsInfo{devID: 100, hasDevID: true, available: sourceBytes + margin, total: hostTotal, fsType: "0xef53"}, nil
			}
			return fsInfo{devID: 200, hasDevID: true, available: sourceBytes, total: 100_000_000_000, fsType: "0xef53"}, nil
		}

		chk, blocked := diskCheck(sourceBytes, "", targetDir, bundleDir, Options{ScratchDir: scratchDir}, nil, false)
		if blocked || chk.Status != StatusPass {
			t.Fatalf("distinct overlay volume should not falsely merge: %+v blocked=%t", chk, blocked)
		}
		if strings.Contains(chk.Detail, "merged=overlay") {
			t.Fatalf("unexpected overlay merge on distinct totals: %s", chk.Detail)
		}
	})
}

func TestDiskCheckSeparateScratchAndThreeWayPools(t *testing.T) {
	oldFSProbe := platformFSProbe
	t.Cleanup(func() { platformFSProbe = oldFSProbe })

	const sourceBytes int64 = 1_000_000_000 // 1 GB; margin = 200 MB
	margin := walHeadroomBytes(sourceBytes)
	targetDir := canonicalTempDir(t)
	bundleDir := filepath.Join(canonicalTempDir(t), "bundle")
	scratchDir := canonicalTempDir(t)

	// Target (dev 1), Bundle (dev 2), Scratch (dev 3) all separate:
	// target needs D+M, bundle needs D, scratch needs D+M.
	platformFSProbe = func(dir string) (fsInfo, error) {
		cleaned := canonicalPath(dir)
		if within(targetDir, cleaned) {
			return fsInfo{devID: 1, hasDevID: true, available: sourceBytes + margin, total: 10 << 30}, nil
		}
		if within(scratchDir, cleaned) {
			return fsInfo{devID: 3, hasDevID: true, available: sourceBytes + margin, total: 20 << 30}, nil
		}
		return fsInfo{devID: 2, hasDevID: true, available: sourceBytes, total: 30 << 30}, nil
	}
	chk, blocked := diskCheck(sourceBytes, "", targetDir, bundleDir, Options{ScratchDir: scratchDir}, nil, false)
	if blocked || chk.Status != StatusPass {
		t.Fatalf("3-way exact capacities should pass, got %+v blocked=%t", chk, blocked)
	}
	for _, want := range []string{"pool[target]", "pool[bundle]", "pool[scratch]"} {
		if !strings.Contains(chk.Detail, want) {
			t.Fatalf("3-way detail missing %q: %s", want, chk.Detail)
		}
	}

	// Dropping bundle volume by 1 byte must fail closed even though target & scratch have plenty.
	platformFSProbe = func(dir string) (fsInfo, error) {
		cleaned := canonicalPath(dir)
		if within(targetDir, cleaned) {
			return fsInfo{devID: 1, hasDevID: true, available: 5 * sourceBytes, total: 10 << 30}, nil
		}
		if within(scratchDir, cleaned) {
			return fsInfo{devID: 3, hasDevID: true, available: 5 * sourceBytes, total: 20 << 30}, nil
		}
		return fsInfo{devID: 2, hasDevID: true, available: sourceBytes - 1, total: 30 << 30}, nil
	}
	chk, blocked = diskCheck(sourceBytes, "", targetDir, bundleDir, Options{ScratchDir: scratchDir}, nil, false)
	if !blocked || chk.Code != CodeDiskInsufficient {
		t.Fatalf("short bundle pool should block with %s, got %+v blocked=%t", CodeDiskInsufficient, chk, blocked)
	}
}

func TestDiskCheckExistingValidBackupReducesPeak(t *testing.T) {
	fixture := newLegacyVolume(t)
	sourceBytes := coveredBytes(t, fixture.root)
	margin := walHeadroomBytes(sourceBytes)

	targetDir := canonicalTempDir(t)
	bundleDir := filepath.Join(canonicalTempDir(t), "bundle")
	scratchDir := canonicalTempDir(t)
	srcRoot := canonicalPath(fixture.root)
	// Create an existing verified backup bundle matching the source.
	lock, err := processlock.AcquireExisting(filepath.Join(srcRoot, databaseFileName))
	if err != nil {
		t.Fatalf("AcquireExisting: %v", err)
	}
	layout := maintenancebundle.Layout{
		DatabasePath: filepath.Join(srcRoot, databaseFileName),
		DataKeyPath:  filepath.Join(srcRoot, dataKeyFileName),
		ConfigPath:   filepath.Join(srcRoot, "config.yaml"),
		ArchivesPath: filepath.Join(srcRoot, archivesDirName),
	}
	if _, err := maintenancebundle.CreateWithScratch(context.Background(), layout, bundleDir, lock, scratchDir); err != nil {
		_ = lock.Close()
		t.Fatalf("CreateWithScratch: %v", err)
	}
	_ = lock.Close()
	oldFSProbe := platformFSProbe
	t.Cleanup(func() { platformFSProbe = oldFSProbe })
	// Single pool with only D + M free (less than 2D + M) passes because backupDelta == 0!
	platformFSProbe = func(string) (fsInfo, error) {
		return fsInfo{devID: 77, hasDevID: true, available: sourceBytes + margin, total: 10 << 30}, nil
	}

	chk, blocked := diskCheck(sourceBytes, fixture.root, targetDir, bundleDir, Options{ScratchDir: scratchDir}, nil, false)
	if blocked || chk.Status != StatusPass {
		t.Fatalf("existing valid backup should reduce single-pool peak to D+M (%d), got %+v blocked=%t",
			sourceBytes+margin, chk, blocked)
	}
}

func TestDiskCheckProbesAllThreeRolesRegardlessOfTargetReady(t *testing.T) {
	oldFSProbe := platformFSProbe
	t.Cleanup(func() { platformFSProbe = oldFSProbe })

	targetDir := canonicalTempDir(t)
	bundleDir := filepath.Join(canonicalTempDir(t), "bundle")
	scratchDir := canonicalTempDir(t)
	if err := os.WriteFile(TargetDatabasePath(targetDir), []byte("copied-db"), 0o600); err != nil {
		t.Fatalf("seed target db: %v", err)
	}

	for _, failingRole := range []string{"target", "bundle", "scratch"} {
		t.Run("probe failure on "+failingRole+" blocks even when targetReady", func(t *testing.T) {
			platformFSProbe = func(dir string) (fsInfo, error) {
				cleaned := canonicalPath(dir)
				switch failingRole {
				case "target":
					if within(targetDir, cleaned) {
						return fsInfo{}, os.ErrPermission
					}
				case "bundle":
					if within(filepath.Dir(bundleDir), cleaned) {
						return fsInfo{}, os.ErrPermission
					}
				case "scratch":
					if within(scratchDir, cleaned) {
						return fsInfo{}, os.ErrPermission
					}
				}
				return fsInfo{devID: 1, hasDevID: true, available: 10 << 30, total: 20 << 30}, nil
			}
			chk, blocked := diskCheck(1024*1024, "", targetDir, bundleDir, Options{
				ScratchDir:           scratchDir,
				ReconcileTargetReady: true,
			}, nil, false)
			if !blocked || chk.Code != CodeDiskProbeFailed {
				t.Fatalf("failing %s probe with targetReady = %+v (blocked=%t), want %s",
					failingRole, chk, blocked, CodeDiskProbeFailed)
			}
		})
	}
}

func TestDiskCheckTwoStepSinglePool22GBWith894GBWALFreeAndWALFallback(t *testing.T) {
	oldFSProbe := platformFSProbe
	t.Cleanup(func() { platformFSProbe = oldFSProbe })

	// Exact 2-step sequence on a single 22.00 GB pool with an 8.94 GB WAL-free DB:
	// Step 1 (targetReady=false): 22.00 GB free >= 19.67 GB (2D + 0.2D) -> PASS.
	// Step 2 (targetReady=true after CopyIn wrote bundle + target = 17.88 GB):
	//   4.12 GB free >= 1.79 GB (0.2D headroom, scratch=0) -> PASS.
	const (
		sourceBytes int64 = 8_940_000_000
		poolTotal   int64 = 22_000_000_000
	)
	afterCopyInFree := poolTotal - 2*sourceBytes // 4_120_000_000 (4.12 GB)
	headroom := ceilFifth(sourceBytes)           // 1_788_000_000 (1.79 GB)

	sourceRoot := canonicalTempDir(t)
	targetDir := canonicalTempDir(t)
	bundleDir := filepath.Join(canonicalTempDir(t), "bundle")
	scratchDir := canonicalTempDir(t)
	if err := os.WriteFile(SourceDatabasePath(sourceRoot), []byte("non-empty-source-db"), 0o600); err != nil {
		t.Fatalf("seed source db: %v", err)
	}

	avail := poolTotal
	platformFSProbe = func(string) (fsInfo, error) {
		return fsInfo{devID: 88, hasDevID: true, available: avail, total: 64 << 30}, nil
	}

	// Step 1: initial preflight before CopyIn.
	chk, blocked := diskCheck(sourceBytes, sourceRoot, targetDir, bundleDir, Options{ScratchDir: scratchDir}, nil, false)
	if blocked || chk.Status != StatusPass {
		t.Fatalf("step 1 (22.00 GB free, 8.94 GB WAL-free DB) = %+v blocked=%t, want pass", chk, blocked)
	}

	// Step 2: CopyIn materialized target DB (WAL-free) and bundle; 4.12 GB remains.
	if err := os.WriteFile(TargetDatabasePath(targetDir), []byte("materialized-target-db"), 0o600); err != nil {
		t.Fatalf("seed target db: %v", err)
	}
	avail = afterCopyInFree
	chk, blocked = diskCheck(sourceBytes, sourceRoot, targetDir, bundleDir, Options{
		ScratchDir:           scratchDir,
		ReconcileTargetReady: true,
	}, nil, false)
	if blocked || chk.Status != StatusPass {
		t.Fatalf("step 2 WAL-free reconcile (4.12 GB free >= 1.79 GB headroom) = %+v blocked=%t, want pass", chk, blocked)
	}
	if !strings.Contains(chk.Detail, "scratchRequiredBytes=0") {
		t.Fatalf("step 2 WAL-free detail = %s, want scratchRequiredBytes=0", chk.Detail)
	}
	if !strings.Contains(chk.Detail, "requiredBytes=1788000000") {
		t.Fatalf("step 2 WAL-free detail = %s, want requiredBytes=%d", chk.Detail, headroom)
	}

	// When source has a non-empty -wal, reconcile-only MUST reserve 1x scratch (D + headroom = 10.73 GB > 4.12 GB).
	sourceWAL := SourceDatabasePath(sourceRoot) + "-wal"
	if err := os.WriteFile(sourceWAL, []byte("uncheckpointed-source-wal"), 0o600); err != nil {
		t.Fatalf("seed source wal: %v", err)
	}
	chk, blocked = diskCheck(sourceBytes, sourceRoot, targetDir, bundleDir, Options{
		ScratchDir:           scratchDir,
		ReconcileTargetReady: true,
	}, nil, true)
	if !blocked || chk.Code != CodeDiskInsufficient {
		t.Fatalf("step 2 with non-empty source WAL = %+v blocked=%t, want %s", chk, blocked, CodeDiskInsufficient)
	}
	if !strings.Contains(chk.Detail, "scratchRequiredBytes=8940000000") {
		t.Fatalf("step 2 source WAL detail = %s, want scratchRequiredBytes=%d", chk.Detail, sourceBytes)
	}
	_ = os.Remove(sourceWAL)

	// When target has a non-empty -wal (source WAL-free), reconcile-only MUST also reserve 1x scratch.
	targetWAL := TargetDatabasePath(targetDir) + "-wal"
	if err := os.WriteFile(targetWAL, []byte("uncheckpointed-target-wal"), 0o600); err != nil {
		t.Fatalf("seed target wal: %v", err)
	}
	chk, blocked = diskCheck(sourceBytes, sourceRoot, targetDir, bundleDir, Options{
		ScratchDir:           scratchDir,
		ReconcileTargetReady: true,
	}, nil, false)
	if !blocked || chk.Code != CodeDiskInsufficient {
		t.Fatalf("step 2 with non-empty target WAL = %+v blocked=%t, want %s", chk, blocked, CodeDiskInsufficient)
	}
	if !strings.Contains(chk.Detail, "scratchRequiredBytes=8940000000") {
		t.Fatalf("step 2 target WAL detail = %s, want scratchRequiredBytes=%d", chk.Detail, sourceBytes)
	}
}

func TestBackupAlreadyExistsForSourceRejectsInvalidManifestHeadersAndSymlink(t *testing.T) {
	fixture := newLegacyVolume(t)
	srcRoot := canonicalPath(fixture.root)
	srcDBInfo, err := os.Lstat(SourceDatabasePath(srcRoot))
	if err != nil {
		t.Fatalf("stat source db: %v", err)
	}
	writeFakeBundle := func(t *testing.T, manifest maintenancebundle.Manifest) string {
		t.Helper()
		dir := filepath.Join(canonicalTempDir(t), "bundle")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir bundle: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "database"), make([]byte, srcDBInfo.Size()), 0o600); err != nil {
			t.Fatalf("write fake bundle db: %v", err)
		}
		raw, err := json.Marshal(manifest)
		if err != nil {
			t.Fatalf("marshal manifest: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o600); err != nil {
			t.Fatalf("write manifest: %v", err)
		}
		return dir
	}
	validManifest := func() maintenancebundle.Manifest {
		return maintenancebundle.Manifest{
			Version:        maintenancebundle.Version,
			Fence:          maintenancebundle.CooperatingFence,
			SourceRevision: "abc123",
			Entries: map[string]maintenancebundle.Entry{
				"database": {Present: true, Size: srcDBInfo.Size()},
			},
		}
	}

	badVersion := validManifest()
	badVersion.Version = 99
	if backupAlreadyExistsForSource(writeFakeBundle(t, badVersion), srcRoot) {
		t.Fatal("expected bad manifest version to be rejected")
	}

	badFence := validManifest()
	badFence.Fence = "unknown-fence"
	if backupAlreadyExistsForSource(writeFakeBundle(t, badFence), srcRoot) {
		t.Fatal("expected bad manifest fence to be rejected")
	}

	emptyRev := validManifest()
	emptyRev.SourceRevision = "   "
	if backupAlreadyExistsForSource(writeFakeBundle(t, emptyRev), srcRoot) {
		t.Fatal("expected empty sourceRevision to be rejected")
	}

	// Symlinked manifest.json must be rejected.
	symBundle := writeFakeBundle(t, validManifest())
	outsideManifest := filepath.Join(canonicalTempDir(t), "outside.json")
	rawValid, _ := json.Marshal(validManifest())
	if err := os.WriteFile(outsideManifest, rawValid, 0o600); err != nil {
		t.Fatalf("write outside manifest: %v", err)
	}
	_ = os.Remove(filepath.Join(symBundle, "manifest.json"))
	if err := os.Symlink(outsideManifest, filepath.Join(symBundle, "manifest.json")); err != nil {
		t.Fatalf("symlink manifest: %v", err)
	}
	if backupAlreadyExistsForSource(symBundle, srcRoot) {
		t.Fatal("expected symlinked manifest.json to be rejected")
	}
}

func TestBackupAlreadyExistsForSourceRejectsOversizedAndNonRegularManifest(t *testing.T) {
	fixture := newLegacyVolume(t)
	srcRoot := canonicalPath(fixture.root)
	srcDBInfo, err := os.Lstat(SourceDatabasePath(srcRoot))
	if err != nil {
		t.Fatalf("stat source db: %v", err)
	}

	newBundleDir := func(t *testing.T) string {
		t.Helper()
		dir := filepath.Join(canonicalTempDir(t), "bundle")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir bundle: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "database"), make([]byte, srcDBInfo.Size()), 0o600); err != nil {
			t.Fatalf("write fake bundle db: %v", err)
		}
		return dir
	}
	validManifestBytes, err := json.Marshal(maintenancebundle.Manifest{
		Version:        maintenancebundle.Version,
		Fence:          maintenancebundle.CooperatingFence,
		SourceRevision: "rev-bounded-check",
		Entries: map[string]maintenancebundle.Entry{
			"database": {Present: true, Size: srcDBInfo.Size()},
		},
	})
	if err != nil {
		t.Fatalf("marshal valid manifest: %v", err)
	}

	t.Run("valid regular manifest is accepted", func(t *testing.T) {
		dir := newBundleDir(t)
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), validManifestBytes, 0o600); err != nil {
			t.Fatalf("write manifest: %v", err)
		}
		if !backupAlreadyExistsForSource(dir, srcRoot) {
			t.Fatal("expected valid regular manifest to be accepted")
		}
	})

	t.Run("oversized manifest exceeding 16MiB is rejected", func(t *testing.T) {
		dir := newBundleDir(t)
		manifestPath := filepath.Join(dir, "manifest.json")
		if err := os.WriteFile(manifestPath, validManifestBytes, 0o600); err != nil {
			t.Fatalf("write manifest prefix: %v", err)
		}
		if err := os.Truncate(manifestPath, maxBackupManifestBytes+1); err != nil {
			t.Fatalf("truncate manifest to oversized length: %v", err)
		}
		if backupAlreadyExistsForSource(dir, srcRoot) {
			t.Fatal("expected oversized manifest (> 16MiB) to be rejected")
		}
	})

	t.Run("empty regular manifest is rejected", func(t *testing.T) {
		dir := newBundleDir(t)
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), nil, 0o600); err != nil {
			t.Fatalf("write empty manifest: %v", err)
		}
		if backupAlreadyExistsForSource(dir, srcRoot) {
			t.Fatal("expected empty manifest to be rejected")
		}
	})

	t.Run("non-regular manifest directory is rejected", func(t *testing.T) {
		dir := newBundleDir(t)
		if err := os.MkdirAll(filepath.Join(dir, "manifest.json"), 0o700); err != nil {
			t.Fatalf("mkdir manifest.json: %v", err)
		}
		if backupAlreadyExistsForSource(dir, srcRoot) {
			t.Fatal("expected directory manifest.json to be rejected")
		}
	})
}

func TestDiskCheckDeferredModeBudgetsAndThinBackupReuse(t *testing.T) {
	oldFSProbe := platformFSProbe
	t.Cleanup(func() { platformFSProbe = oldFSProbe })

	const sourceBytes int64 = 8_940_000_000
	margin := walHeadroomBytes(sourceBytes)
	dbWithMargin := addClampInt64(sourceBytes, margin)
	targetDir := canonicalTempDir(t)
	bundleDir := filepath.Join(canonicalTempDir(t), "thin-bundle")
	scratchDir := canonicalTempDir(t)

	t.Run("3-way pools: WAL-free scratch=0, bundle=16MiB, target=dbWithMargin", func(t *testing.T) {
		platformFSProbe = func(dir string) (fsInfo, error) {
			cleaned := canonicalPath(dir)
			switch {
			case within(targetDir, cleaned):
				return fsInfo{devID: 1, hasDevID: true, available: dbWithMargin, total: 64 << 30}, nil
			case within(scratchDir, cleaned):
				return fsInfo{devID: 3, hasDevID: true, available: 0, total: 20 << 30}, nil
			default:
				return fsInfo{devID: 2, hasDevID: true, available: minThinBackupHeadroomBytes, total: 20 << 30}, nil
			}
		}
		chk, blocked := diskCheck(sourceBytes, "", targetDir, bundleDir, Options{
			ScratchDir:  scratchDir,
			HistoryMode: model.UpgradeHistoryModeDeferred,
		}, nil, false)
		if blocked || chk.Status != StatusPass {
			t.Fatalf("deferred 3-way exact pass = %+v blocked=%t", chk, blocked)
		}
		if !strings.Contains(chk.Detail, "scratchRequiredBytes=0") {
			t.Fatalf("deferred WAL-free detail = %s, want scratchRequiredBytes=0", chk.Detail)
		}

		// Dropping target pool by 1 byte below dbWithMargin MUST fail closed so backfill cannot hit ENOSPC.
		platformFSProbe = func(dir string) (fsInfo, error) {
			cleaned := canonicalPath(dir)
			switch {
			case within(targetDir, cleaned):
				return fsInfo{devID: 1, hasDevID: true, available: dbWithMargin - 1, total: 64 << 30}, nil
			case within(scratchDir, cleaned):
				return fsInfo{devID: 3, hasDevID: true, available: 10 << 30, total: 20 << 30}, nil
			default:
				return fsInfo{devID: 2, hasDevID: true, available: 10 << 30, total: 20 << 30}, nil
			}
		}
		chk, blocked = diskCheck(sourceBytes, "", targetDir, bundleDir, Options{
			ScratchDir:  scratchDir,
			HistoryMode: model.UpgradeHistoryModeDeferred,
		}, nil, false)
		if !blocked || chk.Code != CodeDiskInsufficient {
			t.Fatalf("deferred target below dbWithMargin = %+v blocked=%t, want %s", chk, blocked, CodeDiskInsufficient)
		}

		// Dropping bundle pool by 1 byte below 16 MiB fails closed.
		platformFSProbe = func(dir string) (fsInfo, error) {
			cleaned := canonicalPath(dir)
			switch {
			case within(targetDir, cleaned):
				return fsInfo{devID: 1, hasDevID: true, available: dbWithMargin, total: 64 << 30}, nil
			case within(scratchDir, cleaned):
				return fsInfo{devID: 3, hasDevID: true, available: 10 << 30, total: 20 << 30}, nil
			default:
				return fsInfo{devID: 2, hasDevID: true, available: minThinBackupHeadroomBytes - 1, total: 20 << 30}, nil
			}
		}
		chk, blocked = diskCheck(sourceBytes, "", targetDir, bundleDir, Options{
			ScratchDir:  scratchDir,
			HistoryMode: model.UpgradeHistoryModeDeferred,
		}, nil, false)
		if !blocked || chk.Code != CodeDiskInsufficient {
			t.Fatalf("deferred bundle below 16 MiB = %+v blocked=%t, want %s", chk, blocked, CodeDiskInsufficient)
		}
	})

	t.Run("large archives reserve archiveBytes plus headroom", func(t *testing.T) {
		fixture := newLegacyVolume(t)
		const bigArchiveBytes int64 = 32 * 1024 * 1024
		bigArchivePath := filepath.Join(fixture.root, archivesDirName, "2026-03", "big-segment.jsonl.gz")
		if err := os.WriteFile(bigArchivePath, make([]byte, bigArchiveBytes), 0o600); err != nil {
			t.Fatalf("write big archive: %v", err)
		}
		totalArchives, err := thinBackupArchiveBytes(fixture.root)
		if err != nil {
			t.Fatalf("thinBackupArchiveBytes: %v", err)
		}
		if totalArchives < bigArchiveBytes {
			t.Fatalf("thinBackupArchiveBytes = %d, want >= %d", totalArchives, bigArchiveBytes)
		}
		wantBundleBudget := addClampInt64(totalArchives, minThinBackupHeadroomBytes)
		platformFSProbe = func(dir string) (fsInfo, error) {
			cleaned := canonicalPath(dir)
			switch {
			case within(targetDir, cleaned):
				return fsInfo{devID: 1, hasDevID: true, available: dbWithMargin, total: 64 << 30}, nil
			case within(scratchDir, cleaned):
				return fsInfo{devID: 3, hasDevID: true, available: 0, total: 20 << 30}, nil
			default:
				return fsInfo{devID: 2, hasDevID: true, available: wantBundleBudget - 1, total: 20 << 30}, nil
			}
		}
		chk, blocked := diskCheck(sourceBytes, fixture.root, targetDir, bundleDir, Options{
			ScratchDir:  scratchDir,
			HistoryMode: model.UpgradeHistoryModeDeferred,
		}, nil, false)
		if !blocked || chk.Code != CodeDiskInsufficient {
			t.Fatalf("bundle below archiveBytes+headroom = %+v blocked=%t, want %s", chk, blocked, CodeDiskInsufficient)
		}

		platformFSProbe = func(dir string) (fsInfo, error) {
			cleaned := canonicalPath(dir)
			switch {
			case within(targetDir, cleaned):
				return fsInfo{devID: 1, hasDevID: true, available: dbWithMargin, total: 64 << 30}, nil
			case within(scratchDir, cleaned):
				return fsInfo{devID: 3, hasDevID: true, available: 0, total: 20 << 30}, nil
			default:
				return fsInfo{devID: 2, hasDevID: true, available: wantBundleBudget, total: 20 << 30}, nil
			}
		}
		chk, blocked = diskCheck(sourceBytes, fixture.root, targetDir, bundleDir, Options{
			ScratchDir:  scratchDir,
			HistoryMode: model.UpgradeHistoryModeDeferred,
		}, nil, false)
		if blocked || chk.Status != StatusPass {
			t.Fatalf("bundle at exact archiveBytes+headroom = %+v blocked=%t, want pass", chk, blocked)
		}
	})

	t.Run("archive inspection error surfaces in diskCheck", func(t *testing.T) {
		fixture := newLegacyVolume(t)
		relocated := filepath.Join(canonicalTempDir(t), "relocated-archives")
		origArchives := filepath.Join(fixture.root, archivesDirName)
		if err := os.Rename(origArchives, relocated); err != nil {
			t.Fatalf("rename usage-archives: %v", err)
		}
		if err := os.Symlink(relocated, origArchives); err != nil {
			t.Fatalf("symlink usage-archives: %v", err)
		}
		if _, err := thinBackupArchiveBytes(fixture.root); err == nil {
			t.Fatal("thinBackupArchiveBytes succeeded on symlinked usage-archives")
		}
		chk, blocked := diskCheck(sourceBytes, fixture.root, targetDir, bundleDir, Options{
			ScratchDir:  scratchDir,
			HistoryMode: model.UpgradeHistoryModeDeferred,
		}, nil, false)
		if !blocked || chk.Code != CodeDiskProbeFailed {
			t.Fatalf("diskCheck with symlinked archives = %+v blocked=%t, want %s", chk, blocked, CodeDiskProbeFailed)
		}
	})

	t.Run("matching thin backup reuses bundleDelta=0 and rejects cross-mode mismatch", func(t *testing.T) {
		fixture := newLegacyVolume(t)
		srcRoot := canonicalPath(fixture.root)
		thinDir := filepath.Join(canonicalTempDir(t), "thin-existing")
		ref := thinDatabaseRefForVolume(t, fixture)
		if _, _, err := CreateThinReferenceBackup(context.Background(), srcRoot, thinDir, ref); err != nil {
			t.Fatalf("CreateThinReferenceBackup: %v", err)
		}
		if !backupAlreadyExistsForSourceForMode(thinDir, srcRoot, model.UpgradeHistoryModeDeferred) {
			t.Fatal("deferred mode must recognize matching thin reference backup")
		}
		if backupAlreadyExistsForSourceForMode(thinDir, srcRoot, model.UpgradeHistoryModeFull) {
			t.Fatal("full mode must reject thin reference backup")
		}

		// Create a full bundle and verify deferred mode rejects it.
		fullDir := filepath.Join(canonicalTempDir(t), "full-existing")
		lock := fixture.lock(t)
		layout := maintenancebundle.Layout{
			DatabasePath: fixture.databasePath(),
			DataKeyPath:  filepath.Join(srcRoot, dataKeyFileName),
			ConfigPath:   filepath.Join(srcRoot, "config.yaml"),
			ArchivesPath: filepath.Join(srcRoot, archivesDirName),
		}
		if _, err := maintenancebundle.CreateWithScratch(context.Background(), layout, fullDir, lock, scratchDir); err != nil {
			_ = lock.Close()
			t.Fatalf("CreateWithScratch: %v", err)
		}
		_ = lock.Close()
		if !backupAlreadyExistsForSourceForMode(fullDir, srcRoot, model.UpgradeHistoryModeFull) {
			t.Fatal("full mode must recognize matching full backup")
		}
		if backupAlreadyExistsForSourceForMode(fullDir, srcRoot, model.UpgradeHistoryModeDeferred) {
			t.Fatal("deferred mode must reject full backup bundle")
		}

		// Single pool in deferred mode with matching thin backup passes at exact dbWithMargin.
		platformFSProbe = func(string) (fsInfo, error) {
			return fsInfo{devID: 55, hasDevID: true, available: dbWithMargin, total: 64 << 30}, nil
		}
		chk, blocked := diskCheck(sourceBytes, srcRoot, targetDir, thinDir, Options{
			ScratchDir:  scratchDir,
			HistoryMode: model.UpgradeHistoryModeDeferred,
		}, nil, false)
		if blocked || chk.Status != StatusPass {
			t.Fatalf("deferred single pool with existing thin backup at exact dbWithMargin = %+v blocked=%t", chk, blocked)
		}
	})

	t.Run("thinBackupAlreadyExistsForSource rejects extra source archive or non-empty WAL/journal", func(t *testing.T) {
		fixture := newLegacyVolume(t)
		srcRoot := canonicalPath(fixture.root)
		thinDir := filepath.Join(canonicalTempDir(t), "thin-strict-reuse")
		ref := thinDatabaseRefForVolume(t, fixture)
		if _, _, err := CreateThinReferenceBackup(context.Background(), srcRoot, thinDir, ref); err != nil {
			t.Fatalf("CreateThinReferenceBackup: %v", err)
		}
		if !thinBackupAlreadyExistsForSource(thinDir, srcRoot) {
			t.Fatal("expected initial thin backup to match source")
		}

		// Extra unrecorded archive entry invalidates reuse.
		extraArchive := filepath.Join(srcRoot, archivesDirName, "2026-03", "extra.jsonl.gz")
		if err := os.WriteFile(extraArchive, []byte("extra"), 0o600); err != nil {
			t.Fatalf("write extra archive: %v", err)
		}
		if thinBackupAlreadyExistsForSource(thinDir, srcRoot) {
			t.Fatal("thinBackupAlreadyExistsForSource accepted source with extra archive not in manifest")
		}
		_ = os.Remove(extraArchive)
		if !thinBackupAlreadyExistsForSource(thinDir, srcRoot) {
			t.Fatal("expected match again after removing extra archive")
		}

		// Non-empty WAL sidecar invalidates reuse.
		walPath := SourceDatabasePath(srcRoot) + "-wal"
		if err := os.WriteFile(walPath, []byte("non-empty-wal"), 0o600); err != nil {
			t.Fatalf("write wal: %v", err)
		}
		if thinBackupAlreadyExistsForSource(thinDir, srcRoot) {
			t.Fatal("thinBackupAlreadyExistsForSource accepted source with non-empty WAL")
		}
		_ = os.Remove(walPath)

		// Non-empty rollback journal sidecar invalidates reuse.
		journalPath := SourceDatabasePath(srcRoot) + "-journal"
		if err := os.WriteFile(journalPath, []byte("non-empty-journal"), 0o600); err != nil {
			t.Fatalf("write journal: %v", err)
		}
		if thinBackupAlreadyExistsForSource(thinDir, srcRoot) {
			t.Fatal("thinBackupAlreadyExistsForSource accepted source with non-empty journal")
		}
		_ = os.Remove(journalPath)
	})
}
