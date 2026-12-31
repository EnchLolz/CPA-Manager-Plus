package cpaexport

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/bootstrap"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/identity"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/freshstore"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/upgradeoperation"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpa"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/freshstrategy"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/legacypreflight"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/managerconfig"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

const (
	upgradeImportDestinationSettingKey = "upgrade_cpa_import_destination_v1"
	upgradeDestinationSettingKey       = "upgrade_cpa_destination"
	upgradeManagedDestinationClass     = "legacy_managed"
	managedKeyHexLen                   = 64
)

type upgradeDestinationIntent struct {
	ExpectedRuntimeIdentity   model.RuntimeIdentity   `json:"expectedRuntimeIdentity"`
	ExpectedRuntimeGeneration model.RuntimeGeneration `json:"expectedRuntimeGeneration"`
	ExpectedActiveArtifactID  model.RuntimeArtifactID `json:"expectedActiveArtifactId"`
	SourceIdentity            string                  `json:"sourceIdentity"`
	SourceClass               string                  `json:"sourceClass"`
	APIKeys                   []string                `json:"apiKeys"`
	PluginsEnabled            *bool                   `json:"pluginsEnabled,omitempty"`
}

type upgradeDestinationRecord struct {
	BaseURL           string                   `json:"baseUrl"`
	CanonicalURL      string                   `json:"-"`
	URLProved         bool                     `json:"urlProved"`
	ManagementKey     string                   `json:"managementKey"`
	ServerFingerprint string                   `json:"serverFingerprint"`
	OperationID       string                   `json:"operationId"`
	Attempt           int                      `json:"attempt"`
	TerminalFailure   bool                     `json:"terminalFailure,omitempty"`
	Intent            upgradeDestinationIntent `json:"intent"`
}

// extractManagedKey inspects a read-only SQLite handle and returns the decrypted
// Managed CPA Management Key only when the database proves a consistent v2
// Managed installation (Fresh NewManaged, Fresh AdoptExisting, or completed
// 1.x -> v2 Managed Upgrade). Every other state fails closed.
func extractManagedKey(
	ctx context.Context,
	db *sql.DB,
	loadProtector func() (*security.Protector, error),
) (string, error) {
	if db == nil {
		return "", errors.New("SQLite snapshot handle is unavailable")
	}

	hasSettings, err := tableExists(ctx, db, "settings")
	if err != nil {
		return "", fmt.Errorf("inspect database schema: %w", err)
	}
	if !hasSettings {
		return "", errors.New("database does not contain CPAMP settings table")
	}

	hasFreshOp, err := settingExists(ctx, db, freshstore.OperationKey)
	if err != nil {
		return "", fmt.Errorf("inspect Fresh installation record: %w", err)
	}

	hasUpgradeTable, err := tableExists(ctx, db, "upgrade_operations")
	if err != nil {
		return "", fmt.Errorf("inspect upgrade_operations table: %w", err)
	}
	hasUpgradeOp := false
	if hasUpgradeTable {
		var count int
		if err := db.QueryRowContext(ctx, `select count(*) from upgrade_operations`).Scan(&count); err != nil {
			return "", fmt.Errorf("inspect upgrade_operations rows: %w", err)
		}
		hasUpgradeOp = count > 0
	}

	hasExtBindTable, err := tableExists(ctx, db, "upgrade_external_connect")
	if err != nil {
		return "", fmt.Errorf("inspect upgrade_external_connect table: %w", err)
	}
	hasExtBind := false
	if hasExtBindTable {
		var count int
		if err := db.QueryRowContext(ctx, `select count(*) from upgrade_external_connect`).Scan(&count); err != nil {
			return "", fmt.Errorf("inspect upgrade_external_connect rows: %w", err)
		}
		hasExtBind = count > 0
	}

	hasImportDest, err := settingExists(ctx, db, upgradeImportDestinationSettingKey)
	if err != nil {
		return "", fmt.Errorf("inspect upgrade destination record: %w", err)
	}
	hasLegacyDest, err := settingExists(ctx, db, upgradeDestinationSettingKey)
	if err != nil {
		return "", fmt.Errorf("inspect legacy upgrade destination record: %w", err)
	}
	hasAnyUpgradeArtifact := hasUpgradeOp || hasExtBind || hasImportDest || hasLegacyDest

	if hasFreshOp && hasAnyUpgradeArtifact {
		return "", errors.New("inconsistent database state: both Fresh and Upgrade installation records exist")
	}
	if hasFreshOp {
		return extractFreshManagedKey(ctx, db, loadProtector)
	}
	if hasAnyUpgradeArtifact {
		if !hasUpgradeOp {
			return "", errors.New("inconsistent database state: upgrade destination or binding exists without upgrade_operations record")
		}
		return extractUpgradeManagedKey(ctx, db, hasExtBindTable, loadProtector)
	}
	return "", errors.New("database is not an initialized v2 Managed installation (no Fresh or Managed Upgrade record found)")
}

func extractFreshManagedKey(
	ctx context.Context,
	db *sql.DB,
	loadProtector func() (*security.Protector, error),
) (string, error) {
	record, err := freshstore.New(db).Load(ctx)
	if err != nil {
		return "", fmt.Errorf("load Fresh installation state: %w", err)
	}

	checkpoint := record.Operation.Strategy
	switch checkpoint.Strategy {
	case bootstrap.ConnectExternal:
		return "", errors.New("export-cpa-management-key only supports Managed (built-in CPA) installations; this store uses Connect External mode")
	case "":
		return "", errors.New("Fresh installation strategy is not configured yet; complete Managed setup before exporting")
	case bootstrap.NewManaged, bootstrap.AdoptExisting:
		// Manager-owned built-in CPA strategies.
	default:
		return "", fmt.Errorf("unsupported Fresh installation strategy %q", checkpoint.Strategy)
	}

	if checkpoint.Stage != "committed" {
		return "", fmt.Errorf("Managed CPA installation is not committed yet (stage: %q)", checkpoint.Stage)
	}
	if record.Connection == nil {
		return "", errors.New("Managed installation has no stored CPA connection record in manager_config_v1")
	}

	baseURL, err := cpa.NormalizeV8BaseURL(strings.TrimSpace(record.Connection.CPABaseURL))
	if err != nil || baseURL == "" {
		return "", errors.New("stored Managed CPA base URL is missing or invalid")
	}

	var expectedIdentity string
	switch checkpoint.Strategy {
	case bootstrap.NewManaged:
		expectedIdentity = freshstrategy.ManagedDestinationIdentity(baseURL)
	case bootstrap.AdoptExisting:
		expectedIdentity = freshstrategy.AdoptedDestinationIdentity(baseURL)
		if checkpoint.SourceIdentity != "" && checkpoint.DestinationConnectionIdentity == checkpoint.SourceIdentity {
			return "", errors.New("inconsistent Adopt installation: destination connection identity equals source identity")
		}
	}
	if strings.TrimSpace(checkpoint.DestinationConnectionIdentity) == "" {
		return "", errors.New("Managed installation identity is missing DestinationConnectionIdentity; complete managed migration before exporting")
	}
	if checkpoint.DestinationConnectionIdentity != expectedIdentity {
		return "", errors.New("inconsistent Managed installation: stored CPA connection URL does not match checkpoint DestinationConnectionIdentity")
	}
	rawEnvelope := strings.TrimSpace(record.Connection.ManagementKey)
	if !security.IsValidProtectedEnvelope(rawEnvelope) {
		return "", errors.New("stored Managed CPA management key is missing or not a valid encrypted envelope")
	}

	protector, err := loadProtector()
	if err != nil {
		return "", err
	}
	plainKey, err := decryptValidatedManagedKey(protector, rawEnvelope, "manager_config_v1")
	if err != nil {
		return "", err
	}
	return plainKey, nil
}

func extractUpgradeManagedKey(
	ctx context.Context,
	db *sql.DB,
	hasExtBindTable bool,
	loadProtector func() (*security.Protector, error),
) (string, error) {
	upgradeRepo := upgradeoperation.New(db)
	op, found, err := upgradeRepo.Get(ctx)
	if err != nil {
		return "", fmt.Errorf("load upgrade operation record: %w", err)
	}
	if !found {
		return "", errors.New("upgrade operation record is missing")
	}

	hasBinding := false
	if hasExtBindTable {
		var bindErr error
		_, hasBinding, bindErr = upgradeRepo.ExternalBinding(ctx)
		if bindErr != nil {
			return "", fmt.Errorf("inspect upgrade external binding: %w", bindErr)
		}
	}
	// Refuse External CPA upgrade stores explicitly before checking completion details.
	if hasBinding || op.Stage == model.UpgradeStageExternalConnect || op.HasDomain(model.UpgradeDomainIdentity) {
		return "", errors.New("export-cpa-management-key only supports Managed (built-in CPA) installations; this upgraded store uses External CPA mode")
	}
	if ev, evErr := op.VerificationEvidence(); evErr == nil && ev.TargetMode == model.UpgradeTargetExternal {
		return "", errors.New("export-cpa-management-key only supports Managed (built-in CPA) installations; this upgraded store uses External CPA mode")
	}

	if op.Stage != model.UpgradeStageComplete {
		return "", fmt.Errorf("Managed upgrade operation is not complete (stage: %q)", op.Stage)
	}
	if op.SourceKind != legacypreflight.SourceKindUpgradedLegacy ||
		strings.TrimSpace(op.SourceFingerprintBefore) == "" ||
		strings.TrimSpace(op.SourceFingerprintAfter) == "" ||
		strings.TrimSpace(op.BackupManifestSHA256) == "" ||
		len(op.DomainsDone) == 0 {
		return "", errors.New("upgrade operation record is incomplete or invalid")
	}

	ev, err := op.VerificationEvidence()
	if err != nil {
		return "", fmt.Errorf("decode upgrade verification evidence: %w", err)
	}
	if !ev.Complete() {
		return "", errors.New("upgrade verification evidence is incomplete")
	}
	if ev.TargetMode != model.UpgradeTargetManaged {
		return "", fmt.Errorf("upgrade verification target mode %q is not Managed", ev.TargetMode)
	}
	if strings.TrimSpace(ev.SourceFingerprint) != strings.TrimSpace(op.SourceFingerprintAfter) {
		return "", errors.New("upgrade verification fingerprint does not match recorded source fingerprint")
	}
	for _, domain := range ev.Domains {
		if !op.HasDomain(domain) {
			return "", fmt.Errorf("upgrade verification claims unrecorded domain %q", domain)
		}
	}
	if !slices.Contains(ev.Domains, model.UpgradeDomainSourceCopy) ||
		!slices.Contains(ev.Domains, model.UpgradeDomainCPAConfig) {
		return "", errors.New("upgrade verification is missing required Managed domains")
	}

	protector, err := loadProtector()
	if err != nil {
		return "", err
	}

	destRec, destSecret, err := loadVerifiedUpgradeManagedDestination(ctx, db, protector)
	if err != nil {
		return "", err
	}

	// Cross-check manager_config_v1 raw encrypted envelope, decrypted key, and canonical URL.
	rawMgr, mgrFound, err := readSettingRaw(ctx, db, "manager_config_v1")
	if err != nil {
		return "", fmt.Errorf("read manager_config_v1: %w", err)
	}
	if !mgrFound {
		return "", errors.New("completed Managed upgrade has no stored CPA connection in manager_config_v1")
	}
	var storedMgr model.ManagerConfig
	if err := json.Unmarshal([]byte(rawMgr), &storedMgr); err != nil {
		return "", fmt.Errorf("decode manager_config_v1: %w", err)
	}
	rawMgrEnvelope := strings.TrimSpace(storedMgr.CPAConnection.ManagementKey)
	if !security.IsValidProtectedEnvelope(rawMgrEnvelope) {
		return "", errors.New("manager_config_v1 CPA management key is missing or not a valid encrypted envelope")
	}
	mgrSecret, err := decryptValidatedManagedKey(protector, rawMgrEnvelope, "manager_config_v1")
	if err != nil {
		return "", err
	}
	if !security.EqualHMAC(mgrSecret, destSecret) {
		return "", errors.New("inconsistent Managed upgrade: manager_config_v1 management key does not match upgrade destination record")
	}
	mgrCanonURL, err := canonicalManagedAddress(storedMgr.CPAConnection.CPABaseURL)
	if err != nil || mgrCanonURL == "" {
		return "", errors.New("manager_config_v1 CPA base URL is missing or invalid")
	}
	if mgrCanonURL != destRec.CanonicalURL {
		return "", errors.New("inconsistent Managed upgrade: manager_config_v1 CPA base URL does not match upgrade destination record")
	}

	// Verify effective legacy connection authority agrees with the sealed Managed connection.
	st := store.New(db, protector)
	managerCfg, managerOK, err := st.LoadManagerConfig(ctx)
	if err != nil {
		return "", fmt.Errorf("load Manager configuration: %w", err)
	}
	setupCfg, setupOK, err := st.LoadSetup(ctx)
	if err != nil {
		return "", fmt.Errorf("load Manager setup configuration: %w", err)
	}
	resolution, err := managerconfig.ResolveLegacyConnectionAuthority(managerCfg, managerOK, setupCfg, setupOK)
	if err != nil {
		return "", fmt.Errorf("resolve Manager CPA connection authority: %w", err)
	}
	if resolution.Authority == managerconfig.LegacyConnectionAuthorityNone {
		return "", errors.New("completed Managed upgrade resolves no Manager CPA connection authority")
	}
	resolvedCanonURL, err := canonicalManagedAddress(resolution.Connection.BaseURL)
	if err != nil || resolvedCanonURL != destRec.CanonicalURL {
		return "", errors.New("inconsistent Managed upgrade: resolved CPA connection URL does not match upgrade destination record")
	}
	if !security.EqualHMAC(strings.TrimSpace(resolution.Connection.ManagementKey), destSecret) {
		return "", errors.New("inconsistent Managed upgrade: resolved CPA management key does not match upgrade destination record")
	}

	return mgrSecret, nil
}

func loadVerifiedUpgradeManagedDestination(
	ctx context.Context,
	db *sql.DB,
	protector *security.Protector,
) (upgradeDestinationRecord, string, error) {
	rawImport, importFound, err := readSettingRaw(ctx, db, upgradeImportDestinationSettingKey)
	if err != nil {
		return upgradeDestinationRecord{}, "", fmt.Errorf("read %s: %w", upgradeImportDestinationSettingKey, err)
	}
	rawLegacy, legacyFound, err := readSettingRaw(ctx, db, upgradeDestinationSettingKey)
	if err != nil {
		return upgradeDestinationRecord{}, "", fmt.Errorf("read %s: %w", upgradeDestinationSettingKey, err)
	}
	switch {
	case importFound && legacyFound:
		rec, secret, err := parseUpgradeManagedDestination(rawImport, protector, upgradeImportDestinationSettingKey)
		if err != nil {
			return upgradeDestinationRecord{}, "", err
		}
		if err := verifyLegacyUpgradeDestinationAlignment(rec, secret, rawLegacy, protector); err != nil {
			return upgradeDestinationRecord{}, "", err
		}
		return rec, secret, nil
	case importFound:
		return parseUpgradeManagedDestination(rawImport, protector, upgradeImportDestinationSettingKey)
	case legacyFound:
		return parseUpgradeManagedDestination(rawLegacy, protector, upgradeDestinationSettingKey)
	default:
		return upgradeDestinationRecord{}, "", errors.New("completed Managed upgrade has no recorded CPA import destination")
	}
}

func parseUpgradeManagedDestination(
	raw string,
	protector *security.Protector,
	label string,
) (upgradeDestinationRecord, string, error) {
	var rec upgradeDestinationRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return upgradeDestinationRecord{}, "", fmt.Errorf("decode %s: %w", label, err)
	}
	if !rec.URLProved || rec.TerminalFailure {
		return upgradeDestinationRecord{}, "", fmt.Errorf("%s does not describe a proved active Managed destination", label)
	}
	baseURL, err := cpa.NormalizeV8BaseURL(strings.TrimSpace(rec.BaseURL))
	if err != nil || baseURL == "" {
		return upgradeDestinationRecord{}, "", fmt.Errorf("%s names an invalid CPA base URL", label)
	}
	canonicalURL, err := identity.CanonicalExternalURL(baseURL)
	if err != nil || canonicalURL == "" {
		return upgradeDestinationRecord{}, "", fmt.Errorf("%s names an uncanonicalizable CPA base URL", label)
	}

	serverFingerprint := strings.TrimSpace(rec.ServerFingerprint)
	sourceIdentity := strings.TrimSpace(rec.Intent.SourceIdentity)
	operationID := strings.TrimSpace(rec.OperationID)
	runtimeIdentity := model.RuntimeIdentity(strings.TrimSpace(string(rec.Intent.ExpectedRuntimeIdentity)))
	if !validPrefixedSHA256(serverFingerprint) ||
		!validPrefixedSHA256(sourceIdentity) ||
		strings.TrimSpace(rec.Intent.SourceClass) != upgradeManagedDestinationClass ||
		rec.Attempt < 1 ||
		operationID != upgradeManagedDestinationOperationID(sourceIdentity, rec.Attempt) ||
		runtimeIdentity == "" ||
		rec.Intent.ExpectedRuntimeGeneration == 0 ||
		len(rec.Intent.APIKeys) == 0 ||
		rec.Intent.PluginsEnabled == nil {
		return upgradeDestinationRecord{}, "", fmt.Errorf("%s failed Managed destination provenance validation", label)
	}
	for _, k := range rec.Intent.APIKeys {
		if strings.TrimSpace(k) == "" {
			return upgradeDestinationRecord{}, "", fmt.Errorf("%s contains an empty API key entry", label)
		}
	}
	admittedArtifact, err := freshstrategy.AdmittedCompletedUpgradeAdoptionArtifactID(rec.Intent.ExpectedActiveArtifactID)
	if err != nil || !admittedArtifact {
		return upgradeDestinationRecord{}, "", fmt.Errorf("%s references an unadmitted adoption artifact", label)
	}

	envelope := strings.TrimSpace(rec.ManagementKey)
	if !security.IsValidProtectedEnvelope(envelope) {
		return upgradeDestinationRecord{}, "", fmt.Errorf("%s management key is missing or not a valid encrypted envelope", label)
	}
	secret, err := decryptValidatedManagedKey(protector, envelope, label)
	if err != nil {
		return upgradeDestinationRecord{}, "", err
	}

	rec.BaseURL = baseURL
	rec.CanonicalURL = canonicalURL
	rec.ServerFingerprint = serverFingerprint
	rec.OperationID = operationID
	rec.Intent.SourceIdentity = sourceIdentity
	rec.Intent.SourceClass = upgradeManagedDestinationClass
	rec.Intent.ExpectedRuntimeIdentity = runtimeIdentity
	return rec, secret, nil
}

func verifyLegacyUpgradeDestinationAlignment(
	primary upgradeDestinationRecord,
	primarySecret string,
	rawLegacy string,
	protector *security.Protector,
) error {
	var leg upgradeDestinationRecord
	if err := json.Unmarshal([]byte(rawLegacy), &leg); err != nil || !leg.URLProved || leg.TerminalFailure {
		return errors.New("inconsistent Managed upgrade: legacy upgrade destination record is invalid")
	}
	legCanon, err := canonicalManagedAddress(leg.BaseURL)
	if err != nil || legCanon != primary.CanonicalURL {
		return errors.New("inconsistent Managed upgrade: legacy upgrade destination URL disagrees with primary destination")
	}
	if strings.TrimSpace(leg.ServerFingerprint) != primary.ServerFingerprint {
		return errors.New("inconsistent Managed upgrade: legacy upgrade destination fingerprint disagrees with primary destination")
	}
	envelope := strings.TrimSpace(leg.ManagementKey)
	if !security.IsValidProtectedEnvelope(envelope) {
		return errors.New("inconsistent Managed upgrade: legacy upgrade destination management key is not a valid encrypted envelope")
	}
	legSecret, err := decryptValidatedManagedKey(protector, envelope, upgradeDestinationSettingKey)
	if err != nil {
		return err
	}
	if !security.EqualHMAC(legSecret, primarySecret) {
		return errors.New("inconsistent Managed upgrade: legacy upgrade destination management key disagrees with primary destination")
	}
	if v := strings.TrimSpace(leg.OperationID); v != "" && v != primary.OperationID {
		return errors.New("inconsistent Managed upgrade: legacy upgrade destination operation ID disagrees with primary destination")
	}
	if leg.Attempt != 0 && leg.Attempt != primary.Attempt {
		return errors.New("inconsistent Managed upgrade: legacy upgrade destination attempt disagrees with primary destination")
	}
	if v := strings.TrimSpace(leg.Intent.SourceIdentity); v != "" && v != primary.Intent.SourceIdentity {
		return errors.New("inconsistent Managed upgrade: legacy upgrade destination source identity disagrees with primary destination")
	}
	if v := strings.TrimSpace(leg.Intent.SourceClass); v != "" && v != primary.Intent.SourceClass {
		return errors.New("inconsistent Managed upgrade: legacy upgrade destination source class disagrees with primary destination")
	}
	if v := model.RuntimeIdentity(strings.TrimSpace(string(leg.Intent.ExpectedRuntimeIdentity))); v != "" && v != primary.Intent.ExpectedRuntimeIdentity {
		return errors.New("inconsistent Managed upgrade: legacy upgrade destination runtime identity disagrees with primary destination")
	}
	if leg.Intent.ExpectedRuntimeGeneration != 0 && leg.Intent.ExpectedRuntimeGeneration != primary.Intent.ExpectedRuntimeGeneration {
		return errors.New("inconsistent Managed upgrade: legacy upgrade destination runtime generation disagrees with primary destination")
	}
	if v := model.RuntimeArtifactID(strings.TrimSpace(string(leg.Intent.ExpectedActiveArtifactID))); v != "" && v != primary.Intent.ExpectedActiveArtifactID {
		return errors.New("inconsistent Managed upgrade: legacy upgrade destination artifact ID disagrees with primary destination")
	}
	if leg.Intent.PluginsEnabled != nil && *leg.Intent.PluginsEnabled != *primary.Intent.PluginsEnabled {
		return errors.New("inconsistent Managed upgrade: legacy upgrade destination pluginsEnabled disagrees with primary destination")
	}
	if len(leg.Intent.APIKeys) > 0 && !slices.Equal(leg.Intent.APIKeys, primary.Intent.APIKeys) {
		return errors.New("inconsistent Managed upgrade: legacy upgrade destination API keys disagree with primary destination")
	}
	return nil
}

func decryptValidatedManagedKey(protector *security.Protector, envelope string, sourceLabel string) (string, error) {
	if protector == nil {
		return "", errors.New("secret protector is unavailable")
	}
	plain, err := protector.UnprotectString(envelope)
	if err != nil {
		return "", fmt.Errorf("decrypt Managed CPA management key from %s (check data.key or CPAMP_DATA_KEY): %w", sourceLabel, err)
	}
	plain = strings.TrimSpace(plain)
	if len(plain) != managedKeyHexLen || !cpa.ValidV8ManagementKey(plain) {
		return "", fmt.Errorf("decrypted Managed CPA management key from %s failed format validation", sourceLabel)
	}
	return plain, nil
}

func canonicalManagedAddress(address string) (string, error) {
	normalized, err := cpa.NormalizeV8BaseURL(strings.TrimSpace(address))
	if err != nil {
		return "", err
	}
	return identity.CanonicalExternalURL(normalized)
}

func validPrefixedSHA256(value string) bool {
	digest, ok := strings.CutPrefix(strings.TrimSpace(value), "external:sha256:")
	return ok && identity.IsValidSHA256Hex(digest)
}

func upgradeManagedDestinationOperationID(sourceIdentity string, attempt int) string {
	sum := sha256.Sum256([]byte(sourceIdentity))
	base := "upgrade-cpa-import:" + hex.EncodeToString(sum[:])[:32]
	if attempt <= 1 {
		return base
	}
	return fmt.Sprintf("%s:attempt:%d", base, attempt)
}

func tableExists(ctx context.Context, db *sql.DB, name string) (bool, error) {
	var count int
	if err := db.QueryRowContext(ctx, `select count(*) from sqlite_master where type = 'table' and name = ?`, name).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

func settingExists(ctx context.Context, db *sql.DB, key string) (bool, error) {
	var exists int
	if err := db.QueryRowContext(ctx, `select exists(select 1 from settings where key = ?)`, key).Scan(&exists); err != nil {
		return false, err
	}
	return exists != 0, nil
}

func readSettingRaw(ctx context.Context, db *sql.DB, key string) (string, bool, error) {
	var raw string
	err := db.QueryRowContext(ctx, `select value from settings where key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return raw, true, nil
}
