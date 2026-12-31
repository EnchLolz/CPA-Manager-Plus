package upgrade

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/maintenancebundle"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade/copyinmarker"
)

const (
	// ThinReferenceManifestFormat identifies the B1 thin upgrade reference
	// manifest used by --history-mode=deferred upgrades.
	ThinReferenceManifestFormat = "cpamp-upgrade-thin-reference-v1"
	// ThinReferenceManifestFilename is the manifest filename inside a thin
	// upgrade reference directory. It is deliberately distinct from
	// maintenancebundle's manifest.json so standalone restore commands never
	// mistake a thin reference for a full self-contained database bundle.
	ThinReferenceManifestFilename = "thin-reference-manifest.json"

	fullBundleManifestFilename = "manifest.json"
	thinDataKeyMemberName      = "data-key"
)

// ThinDatabaseRef records the source 1.x SQLite identity and retained counts
// captured when a deferred upgrade creates a thin reference backup. The actual
// source database bytes remain untouched on the preserved 1.x volume.
type ThinDatabaseRef struct {
	SizeBytes      int64            `json:"sizeBytes"`
	SHA256         string           `json:"sha256"`
	MinEventID     int64            `json:"minEventId"`
	MaxEventID     int64            `json:"maxEventId"`
	TotalEvents    int64            `json:"totalEvents"`
	RetainedCounts map[string]int64 `json:"retainedCounts"`
}

// ThinFileEntry records the size and SHA-256 of one file copied into the thin
// reference directory (data-key or a member under usage-archives/).
type ThinFileEntry struct {
	SizeBytes int64  `json:"sizeBytes"`
	SHA256    string `json:"sha256"`
}

// ThinReferenceManifest is the serialized content of thin-reference-manifest.json.
type ThinReferenceManifest struct {
	Format         string                   `json:"format"`
	CreatedAt      string                   `json:"createdAt"`
	SourceDatabase ThinDatabaseRef          `json:"sourceDatabase"`
	Files          map[string]ThinFileEntry `json:"files"`
}

// VerifiedUpgradeBackup holds the verified backup metadata for either a full
// self-contained maintenancebundle or a thin deferred-upgrade reference bundle.
type VerifiedUpgradeBackup struct {
	IsThin         bool
	FullManifest   maintenancebundle.Manifest
	ThinManifest   ThinReferenceManifest
	ManifestSHA256 string
}

// IsThinReferenceBundle reports whether bundleDir holds a thin upgrade
// reference manifest without a full maintenancebundle manifest.json.
func IsThinReferenceBundle(bundleDir string) bool {
	trimmed := strings.TrimSpace(bundleDir)
	if trimmed == "" {
		return false
	}
	dirInfo, err := os.Lstat(trimmed)
	if err != nil || dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
		return false
	}
	if _, err := os.Lstat(filepath.Join(trimmed, fullBundleManifestFilename)); !os.IsNotExist(err) {
		return false
	}
	thinInfo, err := os.Lstat(filepath.Join(trimmed, ThinReferenceManifestFilename))
	return err == nil && thinInfo.Mode()&os.ModeSymlink == 0 && thinInfo.Mode().IsRegular()
}

// CreateThinReferenceBackup creates a B1 thin upgrade reference bundle inside
// bundleDir: copies sourceRoot/data.key to bundleDir/data-key (0600), copies
// any sourceRoot/usage-archives/** files if present, and publishes
// thin-reference-manifest.json atomically with fsync. It refuses if bundleDir
// already holds a full manifest.json or an existing thin manifest.
func CreateThinReferenceBackup(ctx context.Context, sourceRoot, bundleDir string, sourceDBRef ThinDatabaseRef) (ThinReferenceManifest, string, error) {
	if err := ctx.Err(); err != nil {
		return ThinReferenceManifest{}, "", err
	}
	sourceRoot = strings.TrimSpace(sourceRoot)
	bundleDir = strings.TrimSpace(bundleDir)
	if sourceRoot == "" || bundleDir == "" {
		return ThinReferenceManifest{}, "", errors.New("source root and bundle directory are required for thin reference backup")
	}
	srcInfo, err := os.Lstat(sourceRoot)
	if err != nil {
		return ThinReferenceManifest{}, "", fmt.Errorf("inspect source root for thin reference backup: %w", err)
	}
	if srcInfo.Mode()&os.ModeSymlink != 0 || !srcInfo.IsDir() {
		return ThinReferenceManifest{}, "", errors.New("source root for thin reference backup must be a real directory")
	}

	normalizedRef := cloneThinDatabaseRef(sourceDBRef)
	if err := validateThinDatabaseRef(normalizedRef); err != nil {
		return ThinReferenceManifest{}, "", err
	}

	createdDir := false
	dirInfo, statErr := os.Lstat(bundleDir)
	switch {
	case statErr == nil:
		if dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
			return ThinReferenceManifest{}, "", errors.New("thin reference backup destination must be a real directory")
		}
		if _, err := os.Lstat(filepath.Join(bundleDir, fullBundleManifestFilename)); err == nil || !os.IsNotExist(err) {
			return ThinReferenceManifest{}, "", errors.New("cannot create thin reference backup in a directory containing full manifest.json")
		}
		if _, err := os.Lstat(filepath.Join(bundleDir, ThinReferenceManifestFilename)); err == nil || !os.IsNotExist(err) {
			return ThinReferenceManifest{}, "", errors.New("thin reference backup manifest already exists in bundle directory")
		}
		existingEntries, err := os.ReadDir(bundleDir)
		if err != nil {
			return ThinReferenceManifest{}, "", fmt.Errorf("inspect bundle directory: %w", err)
		}
		if len(existingEntries) != 0 {
			return ThinReferenceManifest{}, "", errors.New("thin reference backup destination directory must be empty")
		}
	case os.IsNotExist(statErr):
		if err := os.MkdirAll(bundleDir, 0o700); err != nil {
			return ThinReferenceManifest{}, "", fmt.Errorf("create thin reference backup directory: %w", err)
		}
		createdDir = true
	default:
		return ThinReferenceManifest{}, "", fmt.Errorf("inspect thin reference backup directory: %w", statErr)
	}

	createdPaths := make([]string, 0, 8)
	cleanupOnErr := func() {
		if createdDir {
			_ = os.RemoveAll(bundleDir)
			return
		}
		for i := len(createdPaths) - 1; i >= 0; i-- {
			_ = os.RemoveAll(createdPaths[i])
		}
	}

	files := make(map[string]ThinFileEntry, 4)

	srcKeyPath := filepath.Join(sourceRoot, dataKeyFileName)
	dstKeyPath := filepath.Join(bundleDir, thinDataKeyMemberName)
	keyEntry, err := copyRegularFileWithDigest(ctx, srcKeyPath, dstKeyPath, 0o600)
	if err != nil {
		cleanupOnErr()
		return ThinReferenceManifest{}, "", fmt.Errorf("copy data key into thin reference backup: %w", err)
	}
	if keyEntry.SizeBytes <= 0 {
		cleanupOnErr()
		return ThinReferenceManifest{}, "", errors.New("source data key is empty")
	}
	createdPaths = append(createdPaths, dstKeyPath)
	files[thinDataKeyMemberName] = keyEntry

	archiveEntries, err := collectArchiveEntries(ctx, sourceRoot, filepath.Join(sourceRoot, archivesDirName))
	if err != nil {
		cleanupOnErr()
		return ThinReferenceManifest{}, "", fmt.Errorf("collect usage archives for thin reference backup: %w", err)
	}
	sort.Slice(archiveEntries, func(i, j int) bool { return archiveEntries[i].relative < archiveEntries[j].relative })

	archiveDirsToSync := make(map[string]struct{})
	if len(archiveEntries) > 0 {
		dstArchivesRoot := filepath.Join(bundleDir, archivesDirName)
		if err := os.MkdirAll(dstArchivesRoot, 0o700); err != nil {
			cleanupOnErr()
			return ThinReferenceManifest{}, "", fmt.Errorf("create thin backup archives directory: %w", err)
		}
		createdPaths = append(createdPaths, dstArchivesRoot)
		archiveDirsToSync[dstArchivesRoot] = struct{}{}
	}
	for _, entry := range archiveEntries {
		if entry.directory {
			continue
		}
		if err := validateThinFileKey(entry.relative); err != nil {
			cleanupOnErr()
			return ThinReferenceManifest{}, "", err
		}
		srcArchivePath := filepath.Join(sourceRoot, filepath.FromSlash(entry.relative))
		dstArchivePath := filepath.Join(bundleDir, filepath.FromSlash(entry.relative))
		dstParent := filepath.Dir(dstArchivePath)
		if err := os.MkdirAll(dstParent, 0o700); err != nil {
			cleanupOnErr()
			return ThinReferenceManifest{}, "", fmt.Errorf("create thin backup archive subdirectory: %w", err)
		}
		archiveDirsToSync[dstParent] = struct{}{}
		fileEntry, copyErr := copyRegularFileWithDigest(ctx, srcArchivePath, dstArchivePath, 0o600)
		if copyErr != nil {
			cleanupOnErr()
			return ThinReferenceManifest{}, "", fmt.Errorf("copy archive %s into thin reference backup: %w", entry.relative, copyErr)
		}
		files[entry.relative] = fileEntry
	}

	syncDirs := make([]string, 0, len(archiveDirsToSync))
	for dir := range archiveDirsToSync {
		syncDirs = append(syncDirs, dir)
	}
	sort.Strings(syncDirs)
	for _, dir := range syncDirs {
		if err := copyinmarker.SyncDirectory(dir); err != nil {
			cleanupOnErr()
			return ThinReferenceManifest{}, "", fmt.Errorf("sync thin backup directory: %w", err)
		}
	}

	manifest := ThinReferenceManifest{
		Format:         ThinReferenceManifestFormat,
		CreatedAt:      time.Now().UTC().Format(time.RFC3339Nano),
		SourceDatabase: normalizedRef,
		Files:          files,
	}
	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		cleanupOnErr()
		return ThinReferenceManifest{}, "", fmt.Errorf("encode thin reference manifest: %w", err)
	}
	encoded = append(encoded, '\n')

	manifestPath := filepath.Join(bundleDir, ThinReferenceManifestFilename)
	if err := writeFileAtomically(bundleDir, manifestPath, encoded, 0o600); err != nil {
		cleanupOnErr()
		return ThinReferenceManifest{}, "", fmt.Errorf("write thin reference manifest: %w", err)
	}
	if err := copyinmarker.SyncDirectory(bundleDir); err != nil {
		return ThinReferenceManifest{}, "", fmt.Errorf("sync thin reference backup directory: %w", err)
	}

	sum := sha256.Sum256(encoded)
	return manifest, hex.EncodeToString(sum[:]), nil
}

// VerifyThinReferenceBackup validates the structure, format, source database
// metadata, and file digests of a B1 thin upgrade reference bundle. It refuses
// if a full manifest.json exists alongside thin-reference-manifest.json.
func VerifyThinReferenceBackup(ctx context.Context, bundleDir string) (ThinReferenceManifest, string, error) {
	if err := ctx.Err(); err != nil {
		return ThinReferenceManifest{}, "", err
	}
	bundleDir = strings.TrimSpace(bundleDir)
	if bundleDir == "" {
		return ThinReferenceManifest{}, "", errors.New("thin reference backup directory is required")
	}
	dirInfo, err := os.Lstat(bundleDir)
	if err != nil {
		return ThinReferenceManifest{}, "", fmt.Errorf("inspect thin reference backup directory: %w", err)
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
		return ThinReferenceManifest{}, "", errors.New("thin reference backup path must be a real directory")
	}
	if _, err := os.Lstat(filepath.Join(bundleDir, fullBundleManifestFilename)); err == nil || !os.IsNotExist(err) {
		return ThinReferenceManifest{}, "", errors.New("bundle directory contains both manifest.json and thin-reference-manifest.json; mixed backup formats are refused")
	}

	manifestPath := filepath.Join(bundleDir, ThinReferenceManifestFilename)
	raw, info, err := readRegularFileNoFollow(manifestPath, maxBackupManifestBytes)
	if err != nil {
		return ThinReferenceManifest{}, "", fmt.Errorf("read thin reference manifest: %w", err)
	}
	if info.Size() <= 0 || len(raw) == 0 {
		return ThinReferenceManifest{}, "", errors.New("thin reference manifest is empty")
	}
	manifestSum := sha256.Sum256(raw)
	manifestSHA256 := hex.EncodeToString(manifestSum[:])

	manifest, err := decodeThinReferenceManifest(raw)
	if err != nil {
		return ThinReferenceManifest{}, "", err
	}

	keys := make([]string, 0, len(manifest.Files))
	hasArchives := false
	for k := range manifest.Files {
		keys = append(keys, k)
		if strings.HasPrefix(k, archivesDirName+"/") {
			hasArchives = true
		}
	}
	sort.Strings(keys)

	for _, key := range keys {
		if err := ctx.Err(); err != nil {
			return ThinReferenceManifest{}, "", err
		}
		entry := manifest.Files[key]
		if err := ensureNoSymlinkUnder(bundleDir, key); err != nil {
			return ThinReferenceManifest{}, "", err
		}
		memberPath := filepath.Join(bundleDir, filepath.FromSlash(key))
		matching, err := thinFileEntryMatches(ctx, memberPath, entry)
		if err != nil {
			return ThinReferenceManifest{}, "", fmt.Errorf("verify thin backup member %s: %w", key, err)
		}
		if !matching {
			return ThinReferenceManifest{}, "", fmt.Errorf("thin backup member %s does not match manifest size or sha256", key)
		}
	}

	if err := rejectUnexpectedThinBundleEntries(bundleDir, manifest.Files, hasArchives); err != nil {
		return ThinReferenceManifest{}, "", err
	}

	return manifest, manifestSHA256, nil
}

// RevalidateThinReferenceBackup verifies bundleDir as a valid thin reference
// bundle and confirms that both its recorded SourceDatabase metadata and the
// live sourceRoot still match expectedRef, data.key, and usage-archives/.
func RevalidateThinReferenceBackup(ctx context.Context, sourceRoot, bundleDir string, expectedRef ThinDatabaseRef) (ThinReferenceManifest, string, error) {
	normalizedExpected := cloneThinDatabaseRef(expectedRef)
	if err := validateThinDatabaseRef(normalizedExpected); err != nil {
		return ThinReferenceManifest{}, "", fmt.Errorf("invalid expected source database metadata: %w", err)
	}
	manifest, manifestSHA256, err := VerifyThinReferenceBackup(ctx, bundleDir)
	if err != nil {
		return ThinReferenceManifest{}, "", err
	}
	sourceRoot = strings.TrimSpace(sourceRoot)
	if sourceRoot == "" {
		return ThinReferenceManifest{}, "", errors.New("source root is required to revalidate thin reference backup")
	}
	srcInfo, err := os.Lstat(sourceRoot)
	if err != nil {
		return ThinReferenceManifest{}, "", fmt.Errorf("inspect source root: %w", err)
	}
	if srcInfo.Mode()&os.ModeSymlink != 0 || !srcInfo.IsDir() {
		return ThinReferenceManifest{}, "", errors.New("source root must be a real directory")
	}

	if err := matchThinDatabaseRef(manifest.SourceDatabase, normalizedExpected); err != nil {
		return ThinReferenceManifest{}, "", err
	}
	sourceDBPath := SourceDatabasePath(sourceRoot)
	dbInfo, err := os.Lstat(sourceDBPath)
	if err != nil {
		return ThinReferenceManifest{}, "", fmt.Errorf("inspect source database: %w", err)
	}
	if dbInfo.Mode()&os.ModeSymlink != 0 || !dbInfo.Mode().IsRegular() {
		return ThinReferenceManifest{}, "", errors.New("source database is not a regular file")
	}
	if dbInfo.Size() != manifest.SourceDatabase.SizeBytes {
		return ThinReferenceManifest{}, "", errors.New("source database size does not match thin reference backup")
	}
	actualDBSHA256, err := fileContentDigest(ctx, sourceDBPath)
	if err != nil {
		return ThinReferenceManifest{}, "", fmt.Errorf("hash source database: %w", err)
	}
	if actualDBSHA256 != manifest.SourceDatabase.SHA256 {
		return ThinReferenceManifest{}, "", errors.New("source database sha256 does not match thin reference backup")
	}

	keyEntry := manifest.Files[thinDataKeyMemberName]
	matchingKey, err := thinFileEntryMatches(ctx, filepath.Join(sourceRoot, dataKeyFileName), keyEntry)
	if err != nil {
		return ThinReferenceManifest{}, "", fmt.Errorf("verify source data key: %w", err)
	}
	if !matchingKey {
		return ThinReferenceManifest{}, "", errors.New("source data key does not match thin reference backup")
	}

	manifestArchives := make(map[string]ThinFileEntry)
	for k, v := range manifest.Files {
		if strings.HasPrefix(k, archivesDirName+"/") {
			manifestArchives[k] = v
		}
	}
	sourceArchives, err := collectArchiveEntries(ctx, sourceRoot, filepath.Join(sourceRoot, archivesDirName))
	if err != nil {
		return ThinReferenceManifest{}, "", fmt.Errorf("inspect source usage archives: %w", err)
	}
	sourceArchiveCount := 0
	for _, entry := range sourceArchives {
		if entry.directory {
			continue
		}
		sourceArchiveCount++
		expectedEntry, ok := manifestArchives[entry.relative]
		if !ok {
			return ThinReferenceManifest{}, "", fmt.Errorf("source usage archive %s is absent from thin reference backup", entry.relative)
		}
		matching, matchErr := thinFileEntryMatches(ctx, filepath.Join(sourceRoot, filepath.FromSlash(entry.relative)), expectedEntry)
		if matchErr != nil {
			return ThinReferenceManifest{}, "", fmt.Errorf("verify source usage archive %s: %w", entry.relative, matchErr)
		}
		if !matching {
			return ThinReferenceManifest{}, "", fmt.Errorf("source usage archive %s does not match thin reference backup", entry.relative)
		}
	}
	if sourceArchiveCount != len(manifestArchives) {
		return ThinReferenceManifest{}, "", errors.New("source usage archive file set does not match thin reference backup")
	}

	return manifest, manifestSHA256, nil
}

// verifyUpgradeBackup dispatches backup verification between a full
// maintenancebundle (manifest.json) and a B1 thin reference backup
// (thin-reference-manifest.json). It fails closed if both manifests exist or
// if neither exists.
func verifyUpgradeBackup(ctx context.Context, bundleDir string) (VerifiedUpgradeBackup, error) {
	if err := ctx.Err(); err != nil {
		return VerifiedUpgradeBackup{}, err
	}
	bundleDir = strings.TrimSpace(bundleDir)
	if bundleDir == "" {
		return VerifiedUpgradeBackup{}, errors.New("backup directory is required")
	}
	dirInfo, err := os.Lstat(bundleDir)
	if err != nil {
		return VerifiedUpgradeBackup{}, fmt.Errorf("inspect backup directory: %w", err)
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
		return VerifiedUpgradeBackup{}, errors.New("backup path must be a real directory")
	}

	_, fullErr := os.Lstat(filepath.Join(bundleDir, fullBundleManifestFilename))
	if fullErr != nil && !os.IsNotExist(fullErr) {
		return VerifiedUpgradeBackup{}, fmt.Errorf("inspect full backup manifest: %w", fullErr)
	}
	_, thinErr := os.Lstat(filepath.Join(bundleDir, ThinReferenceManifestFilename))
	if thinErr != nil && !os.IsNotExist(thinErr) {
		return VerifiedUpgradeBackup{}, fmt.Errorf("inspect thin backup manifest: %w", thinErr)
	}

	hasFull := fullErr == nil
	hasThin := thinErr == nil
	switch {
	case hasFull && hasThin:
		return VerifiedUpgradeBackup{}, errors.New("backup directory contains both manifest.json and thin-reference-manifest.json; mixed backup formats are refused")
	case hasThin:
		thinManifest, digest, verifyErr := VerifyThinReferenceBackup(ctx, bundleDir)
		if verifyErr != nil {
			return VerifiedUpgradeBackup{}, verifyErr
		}
		return VerifiedUpgradeBackup{
			IsThin:         true,
			ThinManifest:   thinManifest,
			ManifestSHA256: digest,
		}, nil
	case hasFull:
		fullManifest, digest, verifyErr := verifyRecordedBackup(ctx, bundleDir)
		if verifyErr != nil {
			return VerifiedUpgradeBackup{}, verifyErr
		}
		return VerifiedUpgradeBackup{
			IsThin:         false,
			FullManifest:   fullManifest,
			ManifestSHA256: digest,
		}, nil
	default:
		return VerifiedUpgradeBackup{}, errors.New("backup directory contains neither manifest.json nor thin-reference-manifest.json")
	}
}

func decodeThinReferenceManifest(raw []byte) (ThinReferenceManifest, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var manifest ThinReferenceManifest
	if err := decoder.Decode(&manifest); err != nil {
		return ThinReferenceManifest{}, fmt.Errorf("decode thin reference manifest: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return ThinReferenceManifest{}, errors.New("thin reference manifest contains trailing content")
	}
	if manifest.Format != ThinReferenceManifestFormat {
		return ThinReferenceManifest{}, fmt.Errorf("unsupported thin reference manifest format %q", manifest.Format)
	}
	if strings.TrimSpace(manifest.CreatedAt) == "" {
		return ThinReferenceManifest{}, errors.New("thin reference manifest createdAt is required")
	}
	if _, err := time.Parse(time.RFC3339Nano, manifest.CreatedAt); err != nil {
		return ThinReferenceManifest{}, fmt.Errorf("invalid thin reference manifest createdAt: %w", err)
	}
	if err := validateThinDatabaseRef(manifest.SourceDatabase); err != nil {
		return ThinReferenceManifest{}, err
	}
	if len(manifest.Files) == 0 {
		return ThinReferenceManifest{}, errors.New("thin reference manifest files map is empty")
	}
	if _, ok := manifest.Files[thinDataKeyMemberName]; !ok {
		return ThinReferenceManifest{}, errors.New("thin reference manifest is missing required data-key entry")
	}
	for key, entry := range manifest.Files {
		if err := validateThinFileEntry(key, entry); err != nil {
			return ThinReferenceManifest{}, err
		}
	}
	return manifest, nil
}

func cloneThinDatabaseRef(ref ThinDatabaseRef) ThinDatabaseRef {
	cloned := ref
	cloned.SHA256 = strings.TrimSpace(ref.SHA256)
	cloned.RetainedCounts = make(map[string]int64, len(ref.RetainedCounts))
	for k, v := range ref.RetainedCounts {
		cloned.RetainedCounts[k] = v
	}
	return cloned
}

func validateThinDatabaseRef(ref ThinDatabaseRef) error {
	if ref.SizeBytes <= 0 {
		return errors.New("thin reference sourceDatabase.sizeBytes must be positive")
	}
	if !isValidSHA256Hex(ref.SHA256) {
		return errors.New("thin reference sourceDatabase.sha256 must be a 64-character lowercase hex digest")
	}
	if ref.MinEventID < 0 || ref.MaxEventID < 0 || ref.TotalEvents < 0 {
		return errors.New("thin reference sourceDatabase event bounds and count must not be negative")
	}
	if ref.TotalEvents == 0 {
		if ref.MinEventID != 0 || ref.MaxEventID != 0 {
			return errors.New("thin reference sourceDatabase event IDs must be zero when totalEvents is zero")
		}
	} else {
		if ref.MinEventID <= 0 || ref.MaxEventID < ref.MinEventID {
			return errors.New("thin reference sourceDatabase requires positive minEventId and maxEventId >= minEventId when totalEvents is positive")
		}
	}
	if ref.RetainedCounts == nil {
		return errors.New("thin reference sourceDatabase.retainedCounts is required")
	}
	for name, count := range ref.RetainedCounts {
		if strings.TrimSpace(name) == "" {
			return errors.New("thin reference sourceDatabase.retainedCounts contains an empty key")
		}
		if count < 0 {
			return fmt.Errorf("thin reference sourceDatabase.retainedCounts[%q] must not be negative", name)
		}
	}
	for _, group := range rollbackRetainedRows {
		count, ok := ref.RetainedCounts[group.name]
		if !ok {
			return fmt.Errorf("thin reference sourceDatabase.retainedCounts is missing required group %q", group.name)
		}
		if count < 0 {
			return fmt.Errorf("thin reference sourceDatabase.retainedCounts[%q] must not be negative", group.name)
		}
	}
	if ref.TotalEvents > 0 && ref.RetainedCounts["usage event"] < ref.TotalEvents {
		return errors.New("thin reference sourceDatabase.retainedCounts[\"usage event\"] must be at least totalEvents")
	}
	return nil
}

func matchThinDatabaseRef(actual, expected ThinDatabaseRef) error {
	if actual.SizeBytes != expected.SizeBytes {
		return fmt.Errorf("thin reference backup source database size %d does not match expected %d", actual.SizeBytes, expected.SizeBytes)
	}
	if actual.SHA256 != expected.SHA256 {
		return errors.New("thin reference backup source database digest does not match expected digest")
	}
	if actual.MinEventID != expected.MinEventID || actual.MaxEventID != expected.MaxEventID || actual.TotalEvents != expected.TotalEvents {
		return fmt.Errorf("thin reference backup source database event range (%d..%d, total=%d) does not match expected (%d..%d, total=%d)",
			actual.MinEventID, actual.MaxEventID, actual.TotalEvents,
			expected.MinEventID, expected.MaxEventID, expected.TotalEvents)
	}
	if !maps.Equal(actual.RetainedCounts, expected.RetainedCounts) {
		return errors.New("thin reference backup source database retainedCounts do not match expected counts")
	}
	return nil
}

func validateThinFileKey(key string) error {
	if key == thinDataKeyMemberName {
		return nil
	}
	if !strings.HasPrefix(key, archivesDirName+"/") {
		return fmt.Errorf("unsupported thin reference file key %q", key)
	}
	if strings.ContainsAny(key, "\\\x00") {
		return fmt.Errorf("invalid thin reference file key %q", key)
	}
	if path.Clean(key) != key || strings.HasSuffix(key, "/") {
		return fmt.Errorf("non-canonical thin reference file key %q", key)
	}
	for _, seg := range strings.Split(key, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("invalid path segment in thin reference file key %q", key)
		}
	}
	return nil
}

func validateThinFileEntry(key string, entry ThinFileEntry) error {
	if err := validateThinFileKey(key); err != nil {
		return err
	}
	if entry.SizeBytes < 0 {
		return fmt.Errorf("thin reference file %q size must not be negative", key)
	}
	if key == thinDataKeyMemberName && entry.SizeBytes == 0 {
		return errors.New("thin reference data-key size must be positive")
	}
	if !isValidSHA256Hex(entry.SHA256) {
		return fmt.Errorf("thin reference file %q sha256 must be a 64-character lowercase hex digest", key)
	}
	return nil
}

func isValidSHA256Hex(value string) bool {
	if len(value) != 64 {
		return false
	}
	for i := range len(value) {
		c := value[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func ensureNoSymlinkUnder(root, relSlash string) error {
	parts := strings.Split(relSlash, "/")
	current := root
	for i, part := range parts {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("thin backup member %s contains a symbolic link", relSlash)
		}
		if i < len(parts)-1 && !info.IsDir() {
			return fmt.Errorf("thin backup member %s parent is not a directory", relSlash)
		}
	}
	return nil
}

func thinFileEntryMatches(ctx context.Context, path string, entry ThinFileEntry) (bool, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() != entry.SizeBytes {
		return false, nil
	}
	digest, err := fileContentDigest(ctx, path)
	if err != nil {
		return false, err
	}
	return digest == entry.SHA256, nil
}

func rejectUnexpectedThinBundleEntries(bundleDir string, files map[string]ThinFileEntry, hasArchives bool) error {
	topEntries, err := os.ReadDir(bundleDir)
	if err != nil {
		return fmt.Errorf("inspect thin reference backup directory: %w", err)
	}
	for _, entry := range topEntries {
		name := entry.Name()
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("unexpected symbolic link %s in thin reference backup", name)
		}
		switch name {
		case ThinReferenceManifestFilename, thinDataKeyMemberName:
			if !entry.Type().IsRegular() {
				return fmt.Errorf("thin reference backup entry %s must be a regular file", name)
			}
		case archivesDirName:
			if !hasArchives {
				return errors.New("unexpected usage-archives directory in thin reference backup")
			}
			if !entry.IsDir() {
				return errors.New("thin reference backup usage-archives entry must be a directory")
			}
		default:
			return fmt.Errorf("unexpected entry %s in thin reference backup", name)
		}
	}
	if !hasArchives {
		return nil
	}
	archivesRoot := filepath.Join(bundleDir, archivesDirName)
	return filepath.WalkDir(archivesRoot, func(current string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("unexpected symbolic link %s in thin reference backup archives", entry.Name())
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("unexpected non-regular entry %s in thin reference backup archives", entry.Name())
		}
		rel, err := filepath.Rel(bundleDir, current)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if _, ok := files[relSlash]; !ok {
			return fmt.Errorf("unexpected archive file %s in thin reference backup", relSlash)
		}
		return nil
	})
}

func copyRegularFileWithDigest(ctx context.Context, srcPath, dstPath string, mode os.FileMode) (ThinFileEntry, error) {
	src, openedInfo, err := openRegularFileNoFollow(srcPath)
	if err != nil {
		return ThinFileEntry{}, err
	}
	defer func() { _ = src.Close() }()

	dst, err := os.OpenFile(dstPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return ThinFileEntry{}, err
	}
	removeOnErr := true
	defer func() {
		if removeOnErr {
			_ = os.Remove(dstPath)
		}
	}()

	hasher := sha256.New()
	written, copyErr := copyChunks(ctx, io.MultiWriter(dst, hasher), src)
	if copyErr != nil {
		_ = dst.Close()
		return ThinFileEntry{}, copyErr
	}
	if err := dst.Sync(); err != nil {
		_ = dst.Close()
		return ThinFileEntry{}, err
	}
	if err := dst.Close(); err != nil {
		return ThinFileEntry{}, err
	}

	afterInfo, err := src.Stat()
	if err != nil {
		return ThinFileEntry{}, err
	}
	currentInfo, err := os.Lstat(srcPath)
	if err != nil {
		return ThinFileEntry{}, err
	}
	if !os.SameFile(openedInfo, currentInfo) || afterInfo.Size() != openedInfo.Size() || written != openedInfo.Size() || !afterInfo.ModTime().Equal(openedInfo.ModTime()) {
		return ThinFileEntry{}, ErrSourceChanged
	}

	removeOnErr = false
	return ThinFileEntry{
		SizeBytes: written,
		SHA256:    hex.EncodeToString(hasher.Sum(nil)),
	}, nil
}

func writeFileAtomically(dir, finalPath string, data []byte, mode os.FileMode) error {
	tmpFile, err := os.CreateTemp(dir, ".thin-reference-manifest-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	keepTmp := false
	defer func() {
		if !keepTmp {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmpFile.Chmod(mode); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return err
	}
	keepTmp = true
	return nil
}
