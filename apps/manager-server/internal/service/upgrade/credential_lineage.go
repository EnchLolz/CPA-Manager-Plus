package upgrade

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	domain "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	lineagerepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/setting"
	managersqlite "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpa"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpaauthfiles"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/managerconfig"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// testCPAImportAuthFilesClient is a package-private test seam allowing unit
// tests to inject a configured cpaauthfiles.Client when reconciling credential
// lineage during ImportCPA without modifying protected packages.
var testCPAImportAuthFilesClient *cpaauthfiles.Client

// CaptureSourceInventoryOptions configures a pre-stop live capture of 1.x CPA
// credential runtime observations.
type CaptureSourceInventoryOptions struct {
	SourceURL           string
	SourceManagementKey string
	OutputPath          string
	TargetRoot          string
	UpgradeOperationID  int64
	Client              *cpaauthfiles.Client
	Now                 func() time.Time
}

// CaptureSourceInventoryResult summarizes a completed non-secret source
// inventory capture.
type CaptureSourceInventoryResult struct {
	CaptureID                string `json:"captureId"`
	CapturedAtMS             int64  `json:"capturedAtMs"`
	SourceBaseURL            string `json:"sourceBaseUrl"`
	TotalItems               int    `json:"totalItems"`
	OAuthFileCount           int    `json:"oauthFileCount"`
	PluginVirtualCount       int    `json:"pluginVirtualCount"`
	SkippedCount             int    `json:"skippedCount"`
	SkippedConfigAPIKeyCount int    `json:"skippedConfigApiKeyCount"`
	OutputPath               string `json:"outputPath,omitempty"`
	SHA256                   string `json:"sha256"`
	PersistedToDB            bool   `json:"persistedToDb"`
}

type lineageReconcileSummary struct {
	Status                string
	LinkedCount           int
	UnchangedCount        int
	UnresolvedCount       int
	PreservedRevokedCount int
	UnresolvedReasons     map[string]int
	RuntimeRebindStatus   string
	RuntimeReboundCount   int
	RuntimeMergedCount    int
	RuntimeSkippedCount   int
	RuntimeRebindWarning  string
}

// CaptureSourceCredentialInventory queries a running 1.x CPA before shutdown,
// extracts strictly non-secret credential observations (including container
// auth_index and runtime_only plugin virtual members), writes an integrity-hashed
// capture file outside the v2 target, and optionally mirrors it to an existing, unlocked v2 database.
func CaptureSourceCredentialInventory(ctx context.Context, opts CaptureSourceInventoryOptions) (CaptureSourceInventoryResult, error) {
	if err := ctx.Err(); err != nil {
		return CaptureSourceInventoryResult{}, err
	}

	rawURL := strings.TrimSpace(opts.SourceURL)
	if rawURL == "" {
		return CaptureSourceInventoryResult{}, errors.New("source CPA URL is required")
	}
	if !strings.HasPrefix(strings.ToLower(rawURL), "http://") && !strings.HasPrefix(strings.ToLower(rawURL), "https://") {
		return CaptureSourceInventoryResult{}, errors.New("invalid source CPA URL: must start with http:// or https://")
	}
	sanitizedURL, err := cpa.ValidateBaseURL(rawURL)
	if err != nil || !domain.ValidateBaseURLText(sanitizedURL) {
		return CaptureSourceInventoryResult{}, fmt.Errorf("invalid source CPA URL: %w", cpa.ErrInvalidBaseURL)
	}

	managementKey := strings.TrimSpace(opts.SourceManagementKey)
	if managementKey == "" {
		return CaptureSourceInventoryResult{}, errors.New("source CPA management key is required")
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	opID := opts.UpgradeOperationID
	if opID <= 0 {
		opID = 1
	}

	var targetRoot string
	if trimmedTarget := strings.TrimSpace(opts.TargetRoot); trimmedTarget != "" {
		resolvedTarget, resolveErr := resolveTargetRoot(trimmedTarget)
		if resolveErr != nil {
			return CaptureSourceInventoryResult{}, resolveErr
		}
		targetRoot = resolvedTarget
	}

	outputPath := strings.TrimSpace(opts.OutputPath)
	if outputPath == "" {
		return CaptureSourceInventoryResult{}, errors.New("--out <path> is required")
	}
	outputPath = filepath.Clean(outputPath)
	if err := ensureCaptureOutputPathSafe(outputPath, targetRoot); err != nil {
		return CaptureSourceInventoryResult{}, err
	}

	client := opts.Client
	if client == nil {
		client = cpaauthfiles.New(nil)
	}
	files, err := fetchLineageInventory(ctx, client, sanitizedURL, managementKey)
	if err != nil {
		return CaptureSourceInventoryResult{}, fmt.Errorf("fetch live source CPA credential inventory: %w", err)
	}
	nowMS := nowFn().UnixMilli()
	if nowMS <= 0 {
		return CaptureSourceInventoryResult{}, errors.New("capture clock must be positive")
	}

	items, blocked, skippedCount, skippedConfigAPIKeyCount := extractLineageInventory(files, nowMS)
	oauthFileCount := 0
	pluginVirtualCount := 0
	// The capture format stores only valid observations. Omit entire blocked
	// source groups so a later reconciliation cannot match an isolated sibling.
	valid := items[:0]
	for _, obs := range items {
		_, blockedFile := blocked[obs.Provider+"\x00"+obs.PhysicalName]
		_, blockedName := blocked["\x00"+obs.PhysicalName]
		if blockedFile || blockedName {
			skippedCount++
			continue
		}
		obs.UpgradeOperationID = opID
		obs.SourceBaseURL = sanitizedURL
		valid = append(valid, obs)
		if obs.CredentialKind == domain.CredentialKindPluginVirtual || obs.RuntimeOnly {
			pluginVirtualCount++
		} else {
			oauthFileCount++
		}
	}
	items = valid

	prelim := domain.InventoryCapture{
		UpgradeOperationID: opID,
		SourceBaseURL:      sanitizedURL,
		CapturedAtMS:       nowMS,
		Items:              items,
	}.Normalize()
	captureID, err := buildSourceInventoryCaptureID(nowMS, opID, sanitizedURL, prelim.Items)
	if err != nil {
		return CaptureSourceInventoryResult{}, fmt.Errorf("build source inventory capture ID: %w", err)
	}

	capture := domain.InventoryCapture{
		CaptureID:          captureID,
		UpgradeOperationID: opID,
		SourceBaseURL:      sanitizedURL,
		CapturedAtMS:       nowMS,
		Items:              items,
	}.Normalize()
	if err := capture.Validate(); err != nil {
		return CaptureSourceInventoryResult{}, fmt.Errorf("validate source inventory capture: %w", err)
	}

	captureFile, err := domain.BuildInventoryCaptureFile(capture)
	if err != nil {
		return CaptureSourceInventoryResult{}, fmt.Errorf("build source inventory capture file: %w", err)
	}

	if err := ensureCaptureOutputPathSafe(outputPath, targetRoot); err != nil {
		return CaptureSourceInventoryResult{}, err
	}
	if err := domain.WriteInventoryCaptureFile(outputPath, capture); err != nil {
		return CaptureSourceInventoryResult{}, fmt.Errorf("write source inventory capture file: %w", err)
	}

	persistedToDB := false
	if targetRoot != "" {
		persistedToDB, err = tryPersistSourceInventoryCaptureToDB(ctx, canonicalPath(targetRoot), capture, nowFn)
		if err != nil {
			return CaptureSourceInventoryResult{}, err
		}
	}

	return CaptureSourceInventoryResult{
		CaptureID:                capture.CaptureID,
		CapturedAtMS:             capture.CapturedAtMS,
		SourceBaseURL:            sanitizedURL,
		TotalItems:               len(capture.Items),
		OAuthFileCount:           oauthFileCount,
		PluginVirtualCount:       pluginVirtualCount,
		SkippedCount:             skippedCount,
		SkippedConfigAPIKeyCount: skippedConfigAPIKeyCount,
		OutputPath:               outputPath,
		SHA256:                   captureFile.SHA256,
		PersistedToDB:            persistedToDB,
	}, nil
}

func reconcileCPAImportCredentialLineage(
	ctx context.Context,
	databasePath string,
	explicitCapture *domain.InventoryCapture,
	destURL string,
	destManagementKey string,
	buildReceipts func() []domain.SettledImportReceipt,
	destinationGeneration string,
	attemptID string,
	sourceOptions CPAImportOptions,
	copyInAtMS int64,
	authFilesClient *cpaauthfiles.Client,
	verifyGenerationAfterReadback func(ctx context.Context) error,
	isReplay bool,
) (lineageReconcileSummary, error) {
	if err := ctx.Err(); err != nil {
		return lineageReconcileSummary{}, err
	}

	const opID = 1 // The Manager upgrade operation is a singleton.
	capture := explicitCapture

	if strings.TrimSpace(databasePath) == "" {
		return lineageReconcileSummary{}, errors.New("v2 database path is required for credential lineage reconciliation")
	}
	db, err := managersqlite.OpenUpgradeOperations(databasePath)
	if err != nil {
		return lineageReconcileSummary{}, fmt.Errorf("open v2 database for credential lineage reconciliation: %w", err)
	}
	defer func() { _ = db.Close() }()

	svc := credentiallineage.New(lineagerepo.New(db), nil)

	if capture == nil {
		capture, err = svc.LatestSourceInventoryCapture(ctx, opID)
		if err != nil {
			return lineageReconcileSummary{}, fmt.Errorf("load persisted source inventory capture: %w", err)
		}
	}
	if capture == nil {
		return lineageReconcileSummary{Status: "skipped_no_source_inventory"}, nil
	}
	nowMS := time.Now().UnixMilli()
	if err := verifySourceCaptureProvenance(ctx, *capture, sourceOptions, copyInAtMS, nowMS); err != nil {
		return lineageReconcileSummary{Status: "skipped_capture_provenance_unverified"}, err
	}

	client := authFilesClient
	if client == nil {
		client = testCPAImportAuthFilesClient
	}
	if client == nil {
		client = cpaauthfiles.New(nil)
	}

	var destItems []domain.InventoryObservation
	var blockedDestination map[string]string
	if len(capture.Items) > 0 {
		destFiles, err := fetchLineageInventory(ctx, client, destURL, destManagementKey)
		if err != nil {
			return lineageReconcileSummary{Status: "skipped_destination_inventory_unavailable"}, fmt.Errorf("fetch settled destination CPA credential inventory: %w", err)
		}
		destItems, blockedDestination, _, _ = extractLineageInventory(destFiles, nowMS)
		for i := range destItems {
			destItems[i].SourceBaseURL = redactURLUserinfo(destURL)
		}
	}
	var settledReceipts []domain.SettledImportReceipt
	if len(capture.Items) > 0 && buildReceipts != nil {
		settledReceipts = buildReceipts()
	}

	generationChangedStatus := "skipped_runtime_generation_changed"
	if isReplay {
		generationChangedStatus = "skipped_replay_generation_changed"
	}
	if verifyGenerationAfterReadback != nil {
		if err := verifyGenerationAfterReadback(ctx); err != nil {
			return lineageReconcileSummary{Status: generationChangedStatus}, nil
		}
	}

	trimmedAttempt := strings.TrimSpace(attemptID)
	trimmedDestGen := strings.TrimSpace(destinationGeneration)
	var existingRebind domain.RebindRuntimeStateReport
	var hasCompletedCheckpoint bool
	var checkpointLoadErr error
	if isReplay {
		existing, sumErr := svc.SummarizeRuntimeRebindsForOperation(ctx, opID, trimmedAttempt, trimmedDestGen)
		if sumErr != nil {
			checkpointLoadErr = sumErr
		} else if existing.Recorded {
			existingRebind = existing
			hasCompletedCheckpoint = existing.RecordedStatus != "failed_nonblocking" || len(existing.CompletedLineageVersions) > 0 || existing.LegacyCheckpoint
			if existing.LegacyCheckpoint {
				priorLinkDigests, loadErr := loadPriorActiveLineageLinks(ctx, db, opID, trimmedAttempt, trimmedDestGen)
				if loadErr != nil {
					return lineageReconcileSummary{Status: "failed_nonblocking", RuntimeRebindStatus: "failed_nonblocking"}, nil
				}
				if matErr := svc.MaterializeLegacyRuntimeRebindCheckpoint(ctx, opID, trimmedAttempt, trimmedDestGen, priorLinkDigests); matErr != nil {
					return lineageReconcileSummary{Status: "failed_nonblocking", RuntimeRebindStatus: "failed_nonblocking"}, nil
				}
				existingRebind.CompletedLineageVersions = priorLinkDigests
				existingRebind.LegacyCheckpoint = false
			}
		}
	}

	report, err := svc.ReconcileUpgradeLineage(ctx, domain.ReconcileUpgradeRequest{
		UpgradeOperationID:           opID,
		SourceCapture:                capture,
		BlockedDestinationFiles:      blockedDestination,
		DestinationInventory:         destItems,
		SettledReceipts:              settledReceipts,
		DestinationRuntimeGeneration: trimmedDestGen,
		UpgradeAttempt:               trimmedAttempt,
	})
	if err != nil {
		return lineageReconcileSummary{}, fmt.Errorf("reconcile credential lineage: %w", err)
	}

	var unresolvedReasons map[string]int
	if len(report.Unresolved) > 0 {
		unresolvedReasons = make(map[string]int)
		for _, item := range report.Unresolved {
			reason := strings.TrimSpace(item.Reason)
			if reason == "" {
				reason = "unresolved"
			}
			unresolvedReasons[reason]++
		}
	}

	summary := lineageReconcileSummary{
		Status:                report.Status,
		LinkedCount:           report.CreatedCount + report.UpdatedCount,
		UnchangedCount:        report.UnchangedCount,
		UnresolvedCount:       report.UnresolvedCount,
		PreservedRevokedCount: report.PreservedRevokedCount,
		UnresolvedReasons:     unresolvedReasons,
	}

	if verifyGenerationAfterReadback != nil {
		if err := verifyGenerationAfterReadback(ctx); err != nil {
			summary.RuntimeRebindStatus = generationChangedStatus
			return summary, nil
		}
	}

	if checkpointLoadErr != nil {
		summary.RuntimeRebindStatus = "failed_nonblocking"
		return summary, nil
	}

	var allowedKeys []string
	if hasCompletedCheckpoint {
		allowedKeys = changedOrNewVerifiedLineageKeys(report, existingRebind.CompletedLineageVersions)
	} else {
		allowedKeys = activeVerifiedLineageKeys(report)
	}
	if hasCompletedCheckpoint && existingRebind.RecordedStatus != "failed_nonblocking" && len(allowedKeys) == 0 {
		summary.RuntimeRebindStatus = existingRebind.Status()
		summary.RuntimeReboundCount = existingRebind.ReboundCount
		summary.RuntimeMergedCount = existingRebind.MergedCount
		summary.RuntimeSkippedCount = existingRebind.SkippedCount
		return summary, nil
	}

	rebindReport, err := svc.RebindRuntimeState(ctx, domain.RebindRuntimeStateOptions{
		DryRun:                       false,
		ProvenanceFilter:             domain.ProvenanceUpgradeVerified,
		UpgradeOperationID:           opID,
		UpgradeAttempt:               trimmedAttempt,
		DestinationRuntimeGeneration: trimmedDestGen,
		RestrictToLineageKeys:        true,
		AllowedLineageKeys:           allowedKeys,
		NowMS:                        nowMS,
	})
	if err != nil {
		failCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		recordErr := svc.RecordRuntimeRebindRunFailure(failCtx, opID, trimmedAttempt, trimmedDestGen, nowMS)
		summary.RuntimeRebindStatus = "failed_nonblocking"
		if recordErr != nil {
			summary.RuntimeRebindWarning = "runtime_rebind_failure_not_recorded"
		}
		return summary, nil
	}
	if hasCompletedCheckpoint {
		if cumulative, sumErr := svc.SummarizeRuntimeRebindsForOperation(ctx, opID, trimmedAttempt, trimmedDestGen); sumErr == nil && cumulative.Recorded {
			rebindReport = cumulative
		}
	}
	summary.RuntimeRebindStatus = rebindReport.Status()
	summary.RuntimeReboundCount = rebindReport.ReboundCount
	summary.RuntimeMergedCount = rebindReport.MergedCount
	summary.RuntimeSkippedCount = rebindReport.SkippedCount

	return summary, nil
}

func loadPriorActiveLineageLinks(ctx context.Context, db *sql.DB, opID int64, attemptID, destGen string) (map[string]string, error) {
	found, err := tablePresent(ctx, db, "upgrade_credential_lineage_links")
	if err != nil || !found {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `select lineage_key, old_source_auth_id, new_source_auth_id,
		account_snapshot, account_id_snapshot, project_id_snapshot, provenance_kind,
		upgrade_operation_id, upgrade_attempt, destination_runtime_generation
		from upgrade_credential_lineage_links
		where status = 'active' and provenance_kind = ? and upgrade_operation_id = ? and upgrade_attempt = ? and destination_runtime_generation = ?`,
		string(domain.ProvenanceUpgradeVerified), opID, attemptID, destGen)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	prior := make(map[string]string)
	for rows.Next() {
		var key, provenance string
		var link domain.LineageLink
		if err := rows.Scan(&key, &link.OldSourceAuthID, &link.NewSourceAuthID,
			&link.AccountSnapshot, &link.AccountIDSnapshot, &link.ProjectIDSnapshot, &provenance,
			&link.UpgradeOperationID, &link.UpgradeAttempt, &link.DestinationRuntimeGeneration); err != nil {
			return nil, err
		}
		link.ProvenanceKind = domain.ProvenanceKind(provenance)
		prior[key] = domain.RuntimeRebindLinkSemanticDigest(link)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return prior, nil
}

func activeVerifiedLineageKeys(report domain.ReconcileUpgradeReport) []string {
	if len(report.Links) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(report.Links))
	keys := make([]string, 0, len(report.Links))
	for _, link := range report.Links {
		if link.Status != domain.LinkStatusActive {
			continue
		}
		if _, exists := seen[link.LineageKey]; exists {
			continue
		}
		seen[link.LineageKey] = struct{}{}
		keys = append(keys, link.LineageKey)
	}
	return keys
}

func changedOrNewVerifiedLineageKeys(report domain.ReconcileUpgradeReport, appliedDigests map[string]string) []string {
	if len(report.Links) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(report.Links))
	keys := make([]string, 0, len(report.Links))
	for _, link := range report.Links {
		if link.Status != domain.LinkStatusActive {
			continue
		}
		if _, exists := seen[link.LineageKey]; exists {
			continue
		}
		if appliedDigest, ok := appliedDigests[link.LineageKey]; ok && appliedDigest == domain.RuntimeRebindLinkSemanticDigest(link) {
			continue
		}
		seen[link.LineageKey] = struct{}{}
		keys = append(keys, link.LineageKey)
	}
	return keys
}

func readVerifiedCaptureFileStrict(path string, label string) (domain.InventoryCapture, error) {
	capture, err := domain.ReadInventoryCaptureFile(path)
	if errors.Is(err, domain.ErrInvalidLineage) {
		return domain.InventoryCapture{}, fmt.Errorf("verify %s: invalid format, size, or integrity: %w", label, domain.ErrInvalidLineage)
	}
	if err != nil {
		return domain.InventoryCapture{}, fmt.Errorf("verify %s: %w", label, err)
	}
	return capture, nil
}

func ensureCaptureOutputPathSafe(outputPath, targetRoot string) error {
	out := canonicalPath(outputPath)
	if targetRoot != "" && captureOutputWithin(canonicalPath(targetRoot), out) {
		return fmt.Errorf("%w: --out must be outside --target", domain.ErrInvalidLineage)
	}
	cfg, err := config.LoadWithoutCreatingDefault()
	if err != nil {
		return fmt.Errorf("resolve configured Manager paths: %w", err)
	}
	reserved := []string{cfg.DataKeyPath, cfg.DataKeySourceFile, os.Getenv("CPAMP_DATA_KEY_FILE"),
		os.Getenv("CPA_MANAGER_DATA_KEY_FILE"), os.Getenv("CPAMP_DATA_KEY_PATH"), os.Getenv("CPA_MANAGER_DATA_KEY_PATH")}
	for _, dbPath := range []string{cfg.DBPath, os.Getenv("USAGE_DB_PATH")} {
		if dbPath = strings.TrimSpace(dbPath); dbPath == "" {
			continue
		}
		for _, suffix := range []string{"", "-wal", "-shm", "-journal", ".manager.lock"} {
			reserved = append(reserved, dbPath+suffix, canonicalPath(dbPath)+suffix)
		}
		reserved = append(reserved, SourceDataKeyPath(dbPath), SourceDataKeyPath(canonicalPath(dbPath)))
	}
	for _, p := range reserved {
		if strings.TrimSpace(p) != "" && captureOutputWithin(canonicalPath(p), out) {
			return fmt.Errorf("%w: capture output overlaps a configured Manager database or key path", domain.ErrInvalidLineage)
		}
	}
	return domain.ValidateInventoryCaptureOutput(outputPath)
}

// Canonical paths cover symlinks and missing suffixes. Compare existing
// directory identities too, including aliases on case-insensitive volumes.
func captureOutputWithin(parent, child string) bool {
	if within(parent, child) {
		return true
	}
	parentInfo, err := os.Stat(parent)
	if err != nil {
		return within(strings.ToLower(parent), strings.ToLower(child))
	}
	for name := child; ; name = filepath.Dir(name) {
		if info, err := os.Stat(name); err == nil && os.SameFile(parentInfo, info) {
			return true
		}
		if filepath.Dir(name) == name {
			return false
		}
	}
}

func buildSourceInventoryCaptureID(nowMS int64, opID int64, sourceBaseURL string, items []domain.InventoryObservation) (string, error) {
	payload, err := json.Marshal(struct {
		UpgradeOperationID int64                         `json:"upgradeOperationId"`
		SourceBaseURL      string                        `json:"sourceBaseUrl"`
		CapturedAtMS       int64                         `json:"capturedAtMs"`
		Items              []domain.InventoryObservation `json:"items"`
	}{
		UpgradeOperationID: opID,
		SourceBaseURL:      sourceBaseURL,
		CapturedAtMS:       nowMS,
		Items:              items,
	})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(payload)
	shortHash := hex.EncodeToString(sum[:])[:12]
	return fmt.Sprintf("src-inv-%d-%s", nowMS, shortHash), nil
}

func tryPersistSourceInventoryCaptureToDB(
	ctx context.Context,
	targetRoot string,
	capture domain.InventoryCapture,
	nowFn func() time.Time,
) (persisted bool, runErr error) {
	dbPath := TargetDatabasePath(targetRoot)
	info, err := processlock.InspectDatabaseFile(dbPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return false, nil
	}
	if info.Mode().Perm()&0o222 == 0 {
		return false, nil
	}
	hasV2Schema, err := databaseHasUpgradeSchemaReadOnly(ctx, dbPath, nil)
	if err != nil || !hasV2Schema {
		return false, nil
	}
	lock, err := processlock.AcquireExisting(dbPath)
	if err != nil {
		return false, nil
	}
	defer func() { _ = lock.Close() }()

	hasV2Schema, err = databaseHasUpgradeSchemaReadOnly(ctx, dbPath, lock)
	if err != nil || !hasV2Schema {
		return false, nil
	}

	db, err := managersqlite.OpenUpgradeOperations(dbPath)
	if err != nil {
		if isReadOnlyOrLockedDBError(err) {
			return false, nil
		}
		return false, fmt.Errorf("open existing v2 database to persist source inventory capture: %w", err)
	}
	defer func() { runErr = errors.Join(runErr, db.Close()) }()

	svc := credentiallineage.New(lineagerepo.New(db), nowFn)
	if err := svc.SaveSourceInventoryCapture(ctx, capture); err != nil {
		if isReadOnlyOrLockedDBError(err) {
			return false, nil
		}
		return false, fmt.Errorf("persist source inventory capture to v2 database: %w", err)
	}
	return true, nil
}

func databaseHasUpgradeSchemaReadOnly(ctx context.Context, dbPath string, lock *processlock.Lock) (found bool, runErr error) {
	snap, err := OpenFencedSnapshot(ctx, dbPath, "", lock)
	if err != nil {
		return false, err
	}
	defer func() { runErr = errors.Join(runErr, snap.Close()) }()
	for _, table := range []string{"upgrade_operations", "upgrade_source_credential_inventory", "upgrade_source_credential_captures"} {
		found, err := tablePresent(ctx, snap.DB(), table)
		if err != nil || !found {
			return false, err
		}
	}
	return true, nil
}

func isReadOnlyOrLockedDBError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrPermission) || errors.Is(err, processlock.ErrLocked) {
		return true
	}
	var sqliteErr *sqlite.Error
	if errors.As(err, &sqliteErr) {
		switch sqliteErr.Code() {
		case sqlite3.SQLITE_READONLY,
			sqlite3.SQLITE_PERM,
			sqlite3.SQLITE_BUSY,
			sqlite3.SQLITE_BUSY_RECOVERY,
			sqlite3.SQLITE_BUSY_SNAPSHOT,
			sqlite3.SQLITE_LOCKED,
			sqlite3.SQLITE_LOCKED_SHAREDCACHE:
			return true
		}
	}
	return false
}

func convertSettledReceipts(settledReceipts map[string]cpaImportCredentialReceipt, source *cpaManagedSource) []domain.SettledImportReceipt {
	if len(settledReceipts) == 0 {
		return nil
	}
	keys := make([]string, 0, len(settledReceipts))
	for k := range settledReceipts {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make([]domain.SettledImportReceipt, 0, len(keys))
	for _, itemKey := range keys {
		r := settledReceipts[itemKey]
		trimmedKey := strings.TrimSpace(itemKey)
		fileName := ""
		if strings.HasPrefix(trimmedKey, "credential:") {
			fileName = strings.TrimPrefix(trimmedKey, "credential:")
		}
		receipt := domain.SettledImportReceipt{
			ItemKey:             trimmedKey,
			FileName:            fileName,
			Provider:            r.Provider,
			Outcome:             r.Outcome,
			SourceSHA256:        r.SourceSHA256,
			Refreshed:           r.Refreshed,
			RefreshTokenRotated: r.RefreshTokenRotated,
			UpdatedAtMS:         r.UpdatedAtMS,
		}
		if source != nil {
			if raw, ok := source.credentialData[fileName]; ok && digestBytes(raw) == r.SourceSHA256 {
				bindCopiedCredentialIdentity(&receipt, raw)
				receipt.ExpectedFileSizeBytes = int64(len(raw))
				// Use the same bounded descriptor read, and only associate the
				// timestamp with the receipt if the bytes still match.
				if data, info, err := readRegularFileNoFollow(filepath.Join(source.authDirectory, fileName), cpaMaxAuthFileBytes); err == nil && digestBytes(data) == r.SourceSHA256 {
					receipt.ExpectedFileModTimeMS = info.ModTime().UnixMilli()
				}
			}
		}
		out = append(out, receipt)
	}
	return out
}

// bindCopiedCredentialIdentity reads only non-secret identity fields from the
// exact credential bytes that produced the settled receipt.
func bindCopiedCredentialIdentity(r *domain.SettledImportReceipt, raw []byte) {
	var file struct {
		Type             string `json:"type"`
		Provider         string `json:"provider"`
		Email            string `json:"email"`
		Account          string `json:"account"`
		AccountID        string `json:"account_id"`
		ChatGPTAccountID string `json:"chatgpt_account_id"`
		ProjectID        string `json:"project_id"`
	}
	if json.Unmarshal(raw, &file) != nil {
		return
	}
	provider, alias := domain.NormalizeProvider(file.Type), domain.NormalizeProvider(file.Provider)
	if provider == "" {
		provider = alias
	}
	if provider == "" || (alias != "" && alias != provider) || !domain.ValidateBoundedNonSecret(provider, 64) {
		return
	}
	if !domain.ValidateAccountID(file.AccountID) || !domain.ValidateAccountID(file.ChatGPTAccountID) || !domain.ValidateProjectID(file.ProjectID) {
		return
	}
	if file.AccountID != "" && file.ChatGPTAccountID != "" && file.AccountID != file.ChatGPTAccountID {
		return
	}
	if !domain.ValidateBoundedNonSecret(file.Email, 256) || !domain.ValidateBoundedNonSecret(file.Account, 256) {
		return
	}
	email, _ := domain.ExtractPlainEmail(strings.TrimSpace(file.Email), r.FileName)
	account, _ := domain.ExtractPlainEmail(strings.TrimSpace(file.Account), r.FileName)
	if email != "" && account != "" && email != account {
		return
	}
	r.ExpectedEmail = email
	if r.ExpectedEmail == "" {
		r.ExpectedEmail = account
	}
	r.ExpectedAccountID = file.AccountID
	if r.ExpectedAccountID == "" {
		r.ExpectedAccountID = file.ChatGPTAccountID
	}
	r.ExpectedProvider = provider
	r.ExpectedProjectID = file.ProjectID
}

// FetchStrictInventory errors may contain untrusted response bodies or URLs.
// Rebuild the error from typed causes or the independently observed status.
func fetchLineageInventory(ctx context.Context, client *cpaauthfiles.Client, baseURL, key string) ([]cpaauthfiles.File, error) {
	var status int
	observe := cpa.WithExternalHeaderObserver(ctx, func(code int, _ bool) { status = code })
	files, err := client.FetchStrictInventory(observe, baseURL, key)
	if err == nil {
		return files, nil
	}
	for _, cause := range []error{
		cpa.ErrManagementRejected, cpa.ErrManagementClientForbidden,
		cpaauthfiles.ErrResponseTooLarge, cpaauthfiles.ErrMalformedAuthFilesResponse,
		context.Canceled, context.DeadlineExceeded,
	} {
		if errors.Is(err, cause) {
			return nil, cause
		}
	}
	if status >= 100 && status <= 599 && (status < 200 || status >= 300) {
		return nil, fmt.Errorf("CPA credential inventory HTTP %d", status)
	}
	var networkErr net.Error
	if errors.As(err, &networkErr) && networkErr.Timeout() {
		return nil, errors.New("CPA credential inventory request timed out")
	}
	return nil, errors.New("CPA credential inventory request failed")
}

func extractLineageInventory(files []cpaauthfiles.File, nowMS int64) (items []domain.InventoryObservation, blocked map[string]string, invalid, configAPIKeys int) {
	items = make([]domain.InventoryObservation, 0, len(files))
	blocked = make(map[string]string)
	// Count raw siblings before extraction can discard or rename an entry.
	pathCounts := make(map[string]int)
	nameCounts := make(map[string]int)
	for _, file := range files {
		provider := domain.NormalizeProvider(file.Provider)
		paths := lineageRawFilePaths(file)
		for i, path := range paths {
			if path == "" {
				continue
			}
			pathCounts[path]++
			name := filepath.Base(path)
			if i == 0 || name != filepath.Base(paths[0]) {
				nameCounts[provider+"\x00"+name]++
			}
		}
	}
	for _, file := range files {
		obs, status := domain.ExtractObservationDetailed(file, nowMS)
		for _, path := range lineageRawFilePaths(file) {
			if path == "" {
				continue
			}
			key := obs.Provider + "\x00" + filepath.Base(path)
			if pathCounts[path] > 1 || nameCounts[key] > 1 {
				blocked[key] = "ambiguous_raw_file"
				if obs.PhysicalName != "" {
					blocked[obs.Provider+"\x00"+obs.PhysicalName] = "ambiguous_raw_file"
				}
			}
		}
		switch status {
		case domain.Extracted:
			items = append(items, obs)
		case domain.SkippedConfigAPIKey:
			configAPIKeys++
		case domain.BlockedInvalid:
			invalid++
			if obs.PhysicalName != "" {
				blocked[obs.Provider+"\x00"+obs.PhysicalName] = "invalid_observation"
			}
			if name := strings.TrimSpace(file.Name); name != "" {
				blocked[obs.Provider+"\x00"+name] = "invalid_observation"
			}
		}
	}
	return items, blocked, invalid, configAPIKeys
}

func lineageRawFilePaths(file cpaauthfiles.File) [2]string {
	var paths [2]string
	if accountType, _ := file.Raw["account_type"].(string); strings.EqualFold(strings.TrimSpace(accountType), "api_key") {
		return paths
	}
	attrs, _ := file.Raw["attributes"].(map[string]any)
	for i, raw := range [2]any{file.Raw["path"], attrs["path"]} {
		if path, _ := raw.(string); strings.TrimSpace(path) != "" {
			paths[i] = filepath.Clean(strings.TrimSpace(path))
		}
	}
	if paths[0] == paths[1] {
		paths[1] = ""
	}
	return paths
}

func verifySourceCaptureProvenance(ctx context.Context, capture domain.InventoryCapture, options CPAImportOptions, copyInAtMS, nowMS int64) (runErr error) {
	if err := capture.Validate(); err != nil {
		return err
	}
	if capture.UpgradeOperationID != 1 {
		return errors.New("source credential capture does not name upgrade operation 1")
	}
	if capture.CapturedAtMS <= 0 || capture.CapturedAtMS > nowMS || copyInAtMS <= 0 || capture.CapturedAtMS > copyInAtMS {
		return errors.New("source credential capture is not dated at or before recorded copy-in")
	}
	if capture.SourceBaseURL == "" || strings.TrimSpace(options.LegacyRoot) == "" {
		return errors.New("source credential capture requires a recorded 1.x CPA URL")
	}
	dbPath := SourceDatabasePath(options.LegacyRoot)
	snap, err := OpenFencedSnapshot(ctx, dbPath, options.ScratchDir, options.SourceLock)
	if err != nil {
		return errors.New("could not inspect recorded 1.x CPA connection")
	}
	defer func() { runErr = errors.Join(runErr, snap.Close()) }()
	var protector *security.Protector
	if key, err := security.LoadExistingDataKey("", SourceDataKeyPath(dbPath)); err == nil {
		protector, err = security.NewProtector(key)
		if err != nil {
			return errors.New("could not inspect recorded 1.x CPA connection")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return errors.New("could not inspect recorded 1.x Manager data key")
	}
	settings := setting.New(snap.DB(), protector)
	manager, managerOK, err := settings.LoadManagerConfig(ctx)
	if err != nil {
		return errors.New("could not inspect recorded 1.x Manager CPA connection")
	}
	resolved, err := managerconfig.ResolveLegacyConnectionAuthority(manager, managerOK, model.Setup{}, false)
	if err == nil && resolved.Authority == managerconfig.LegacyConnectionAuthorityNone {
		setup, setupOK, loadErr := settings.LoadSetup(ctx)
		if loadErr != nil {
			return errors.New("could not inspect recorded 1.x setup CPA connection")
		}
		resolved, err = managerconfig.ResolveLegacyConnectionAuthority(manager, managerOK, setup, setupOK)
	}
	if err != nil || resolved.Authority == managerconfig.LegacyConnectionAuthorityNone ||
		cpa.NormalizeBaseURL(redactURLUserinfo(resolved.Connection.BaseURL)) != cpa.NormalizeBaseURL(capture.SourceBaseURL) {
		return errors.New("source credential capture URL does not match an authoritative recorded 1.x CPA connection")
	}
	return nil
}

func readRecordedLineageSummary(ctx context.Context, db *sql.DB, attemptID string, destGeneration string) (lineageReconcileSummary, error) {
	summary := lineageReconcileSummary{Status: "skipped_no_source_inventory"}
	attemptID = strings.TrimSpace(attemptID)
	if attemptID == "" {
		return summary, nil
	}
	found, err := tablePresent(ctx, db, "upgrade_credential_lineage_links")
	if err != nil {
		return lineageReconcileSummary{}, err
	}
	if !found {
		return summary, nil
	}
	err = db.QueryRowContext(ctx, `select
		count(case when status = 'active' then 1 end), count(case when status = 'revoked' then 1 end)
		from upgrade_credential_lineage_links
		where upgrade_operation_id = 1 and upgrade_attempt = ? and provenance_kind = ?`,
		attemptID, domain.ProvenanceUpgradeVerified).Scan(&summary.UnchangedCount, &summary.PreservedRevokedCount)
	if err != nil {
		return lineageReconcileSummary{}, err
	}
	if summary.UnchangedCount+summary.PreservedRevokedCount != 0 {
		summary.Status = "recorded"
	}
	rebindFound, err := tablePresent(ctx, db, "upgrade_credential_runtime_rebinds")
	if err != nil {
		summary.RuntimeRebindStatus = "failed_nonblocking"
		return summary, err
	}
	rebindRunsFound, err := tablePresent(ctx, db, "upgrade_credential_runtime_rebind_runs")
	if err != nil {
		summary.RuntimeRebindStatus = "failed_nonblocking"
		return summary, err
	}
	if rebindFound || rebindRunsFound {
		svc := credentiallineage.New(lineagerepo.New(db), nil)
		trimmedGen := strings.TrimSpace(destGeneration)
		rebindReport, err := svc.SummarizeRuntimeRebindsForOperation(ctx, 1, attemptID, trimmedGen)
		if err == nil && !rebindReport.Recorded && trimmedGen != "" {
			rebindReport, err = svc.SummarizeRuntimeRebindsForOperation(ctx, 1, attemptID, "")
		}
		if err != nil {
			summary.RuntimeRebindStatus = "failed_nonblocking"
			return summary, err
		}
		if rebindReport.Recorded || len(rebindReport.Items) > 0 {
			summary.RuntimeRebindStatus = rebindReport.Status()
			summary.RuntimeReboundCount = rebindReport.ReboundCount
			summary.RuntimeMergedCount = rebindReport.MergedCount
			summary.RuntimeSkippedCount = rebindReport.SkippedCount
		}
	}
	return summary, nil
}
