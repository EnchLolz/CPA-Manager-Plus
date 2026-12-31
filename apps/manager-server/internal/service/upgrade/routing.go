package upgrade

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/bootstrap"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/identity"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/routing"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	managersqlite "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/upgradeoperation"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpa"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/freshkeyapply"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/managerconfig"
)

// AccessRoutingOptions configures Upgrade access prefixes on the single
// upgrade_operations row before completion.
type AccessRoutingOptions struct {
	TargetRoot        string
	ControlBasePath   string
	InferenceBasePath string
	SharedEntry       bool
}

// AccessRoutingResult reports the persisted Upgrade routing configuration and
// the derived target mode ("managed", "external", or "" before target selection).
type AccessRoutingResult struct {
	Operation       model.UpgradeOperation
	TargetMode      string
	ExternalBaseURL string
}

// ObserveTargetMode derives the Upgrade target mode from a recorded operation
// and optional External binding without trusting caller claims.
func ObserveTargetMode(op model.UpgradeOperation, hasExternalBinding bool) string {
	if op.Stage == model.UpgradeStageComplete {
		if evidence, err := op.VerificationEvidence(); err == nil && (evidence.TargetMode == model.UpgradeTargetExternal || evidence.TargetMode == model.UpgradeTargetManaged) {
			return evidence.TargetMode
		}
	}
	if hasExternalBinding || op.Stage == model.UpgradeStageExternalConnect || op.HasDomain(model.UpgradeDomainIdentity) {
		return model.UpgradeTargetExternal
	}
	if op.Stage == model.UpgradeStageCPAImport || op.HasDomain(model.UpgradeDomainCPAConfig) {
		return model.UpgradeTargetManaged
	}
	return ""
}

// FencedExternalBaseURL validates and normalizes the External CPA base URL from
// upgrade_external_connect, failing closed whenever the binding is absent,
// lacks a sealed management-key envelope, has a normalized address whose
// canonical identity diverges from binding.Identity, or diverges from recorded
// verification evidence identity/generation/observation time.
func FencedExternalBaseURL(op model.UpgradeOperation, binding upgradeoperation.ExternalBinding, hasBinding bool) string {
	if !hasBinding {
		return ""
	}
	if strings.TrimSpace(binding.Identity) == "" ||
		strings.TrimSpace(binding.Generation) == "" ||
		binding.Identity != binding.Generation ||
		binding.ObservedAtMS <= 0 ||
		!security.IsValidProtectedEnvelope(strings.TrimSpace(binding.ManagementKey)) {
		return ""
	}
	normalized, err := cpa.NormalizeV8BaseURL(strings.TrimSpace(binding.BaseURL))
	if err != nil {
		return ""
	}
	canonical, err := identity.CanonicalExternalURL(normalized)
	if err != nil || freshkeyapply.ExternalIdentity(canonical) != binding.Identity {
		return ""
	}
	if op.Stage == model.UpgradeStageComplete {
		evidence, err := op.VerificationEvidence()
		if err != nil ||
			!evidence.Complete() ||
			evidence.TargetMode != model.UpgradeTargetExternal ||
			evidence.BindingIdentity != binding.Identity ||
			evidence.BindingGeneration != binding.Generation ||
			evidence.BindingObservedAtMS != binding.ObservedAtMS {
			return ""
		}
		return canonical
	}
	trimmed := bytes.TrimSpace(op.Verification)
	if len(trimmed) > 0 && string(trimmed) != "{}" {
		evidence, err := op.VerificationEvidence()
		if err != nil ||
			evidence.TargetMode != model.UpgradeTargetExternal ||
			evidence.BindingIdentity != binding.Identity ||
			evidence.BindingGeneration != binding.Generation ||
			(evidence.BindingObservedAtMS != 0 && evidence.BindingObservedAtMS != binding.ObservedAtMS) {
			return ""
		}
	}
	return canonical
}

// SQLQueryer is the read-only query interface satisfied by *sql.DB, *sql.Tx,
// and *sql.Conn.
type SQLQueryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// StoredSettingsConnection holds the raw settings connection rows observed in a
// single database read snapshot (without unprotecting stored credentials).
type StoredSettingsConnection struct {
	SettingsTablePresent bool
	ManagerConfig        model.ManagerConfig
	ManagerConfigPresent bool
	ManagerConfigInvalid bool
	Setup                model.Setup
	SetupPresent         bool
	SetupInvalid         bool
}

// IsSettingsJSONDecodeError reports whether err is a JSON syntax or type
// decoding error returned while unmarshaling stored settings JSON.
func IsSettingsJSONDecodeError(err error) bool {
	var syntaxErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	return errors.As(err, &syntaxErr) || errors.As(err, &typeErr)
}

var upgradeOperationRequiredColumns = []string{
	"stage", "domains_done", "source_kind", "source_version", "source_root",
	"source_fingerprint_before", "source_fingerprint_after", "backup_manifest_sha256",
	"reconciliation", "verification", "manual_items", "error_code", "error_detail",
	"rollback_image", "rollback_image_source", "rollback_image_form",
	"rollback_status_url", "rollback_source_fingerprint", "rollback_observed_at_ms",
	"created_at_ms", "updated_at_ms",
}

func tablePresentOn(ctx context.Context, q SQLQueryer, name string) (bool, error) {
	var count int
	if err := q.QueryRowContext(ctx, `select count(*) from sqlite_master
		where type = 'table' and name = ?`, name).Scan(&count); err != nil {
		return false, err
	}
	return count == 1, nil
}

func missingUpgradeOperationColumns(ctx context.Context, q SQLQueryer) ([]string, error) {
	rows, err := q.QueryContext(ctx, `select name from pragma_table_info('upgrade_operations')`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	present := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		present[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	missing := make([]string, 0, len(upgradeOperationRequiredColumns))
	for _, column := range upgradeOperationRequiredColumns {
		if !present[column] {
			missing = append(missing, column)
		}
	}
	return missing, nil
}

// ReadRecordFromTx reads the single recorded operation inside the caller's
// transaction so read-only callers can observe upgrade_operations alongside
// related tables under one consistent WAL snapshot.
func ReadRecordFromTx(ctx context.Context, tx *sql.Tx) (model.UpgradeOperation, bool, error) {
	if tx == nil {
		return model.UpgradeOperation{}, false, errors.New("invalid upgrade operation transaction")
	}
	present, err := tablePresentOn(ctx, tx, "upgrade_operations")
	if err != nil || !present {
		return model.UpgradeOperation{}, false, err
	}
	operation, found, err := upgradeoperation.GetTx(ctx, tx)
	if errors.Is(err, upgradeoperation.ErrRollbackEvidenceMissing) {
		return model.UpgradeOperation{}, false, newUpgradeError(UpgradeErrorStoreSchemaOutdated,
			"this Manager store records a rolled_back operation without the observation that justified it, which this build refuses on every write path, so the operation cannot be read as recorded and opening the store does not repair it; copy the 1.x source into a new v2 data root with `upgrade run` and decide against that record", nil)
	}
	if err != nil && strings.Contains(err.Error(), "no such column") {
		if missing, colErr := missingUpgradeOperationColumns(ctx, tx); colErr == nil && len(missing) > 0 {
			return model.UpgradeOperation{}, false, newUpgradeError(UpgradeErrorStoreSchemaOutdated,
				fmt.Sprintf("this Manager store predates the current build's upgrade table (missing %s), so its operation cannot be read read-only; stop the v2 Manager and run `cpamp upgrade migrate`, which opens the store writable under the v2 process lock and adds them (it refuses a store that carries no recorded copy-in)",
					strings.Join(missing, ", ")), nil)
		}
	}
	return operation, found, err
}

// LoadStoredSettingsConnection reads sqlite_master (settings existence) and the
// manager_config_v1 / setup rows once from q. JSON decode errors are recorded
// on the returned value instead of masquerading as database errors.
func LoadStoredSettingsConnection(ctx context.Context, q SQLQueryer) (StoredSettingsConnection, error) {
	if q == nil {
		return StoredSettingsConnection{}, nil
	}
	present, err := tablePresentOn(ctx, q, "settings")
	if err != nil {
		return StoredSettingsConnection{}, err
	}
	if !present {
		return StoredSettingsConnection{}, nil
	}
	out := StoredSettingsConnection{SettingsTablePresent: true}

	var rawManager string
	switch err := q.QueryRowContext(ctx, `select value from settings where key = 'manager_config_v1'`).Scan(&rawManager); {
	case err == nil:
		if unmarshalErr := json.Unmarshal([]byte(rawManager), &out.ManagerConfig); unmarshalErr != nil {
			if IsSettingsJSONDecodeError(unmarshalErr) {
				out.ManagerConfigInvalid = true
			} else {
				return StoredSettingsConnection{}, unmarshalErr
			}
		} else {
			out.ManagerConfig.Retention.EnvLocked = false
			out.ManagerConfig.Retention.EnabledEnvLocked = false
			out.ManagerConfig.Retention.RetentionDaysEnvLocked = false
			out.ManagerConfigPresent = true
		}
	case !errors.Is(err, sql.ErrNoRows):
		return StoredSettingsConnection{}, err
	}

	var rawSetup string
	switch err := q.QueryRowContext(ctx, `select value from settings where key = 'setup'`).Scan(&rawSetup); {
	case err == nil:
		if unmarshalErr := json.Unmarshal([]byte(rawSetup), &out.Setup); unmarshalErr != nil {
			if IsSettingsJSONDecodeError(unmarshalErr) {
				out.SetupInvalid = true
			} else {
				return StoredSettingsConnection{}, unmarshalErr
			}
		} else {
			out.SetupPresent = true
		}
	case !errors.Is(err, sql.ErrNoRows):
		return StoredSettingsConnection{}, err
	}

	return out, nil
}

// FencedExternalBaseURLForStore extends FencedExternalBaseURL by verifying the
// sealed credential (when protector is supplied) and checking that any stored
// Manager connection rows (manager_config / setup) still agree with the
// committed External target URL and credential.
func FencedExternalBaseURLForStore(
	ctx context.Context,
	db *sql.DB,
	protector *security.Protector,
	op model.UpgradeOperation,
	binding upgradeoperation.ExternalBinding,
	hasBinding bool,
) string {
	canonical, err := FencedExternalBaseURLForStoreChecked(ctx, db, protector, op, binding, hasBinding)
	if err != nil {
		return ""
	}
	return canonical
}

// FencedExternalBaseURLForStoreChecked behaves like FencedExternalBaseURLForStore
// except database errors while reading stored settings are returned instead of
// collapsed into an empty URL.
func FencedExternalBaseURLForStoreChecked(
	ctx context.Context,
	db *sql.DB,
	protector *security.Protector,
	op model.UpgradeOperation,
	binding upgradeoperation.ExternalBinding,
	hasBinding bool,
) (string, error) {
	if db == nil {
		return FencedExternalBaseURLForQueryerChecked(ctx, nil, protector, op, binding, hasBinding)
	}
	return FencedExternalBaseURLForQueryerChecked(ctx, db, protector, op, binding, hasBinding)
}

// FencedExternalBaseURLForQueryerChecked behaves like
// FencedExternalBaseURLForStoreChecked while reading from any SQLQueryer (such
// as a read-only *sql.Tx) to stay within a single WAL snapshot.
func FencedExternalBaseURLForQueryerChecked(
	ctx context.Context,
	q SQLQueryer,
	protector *security.Protector,
	op model.UpgradeOperation,
	binding upgradeoperation.ExternalBinding,
	hasBinding bool,
) (string, error) {
	canonical := FencedExternalBaseURL(op, binding, hasBinding)
	if canonical == "" {
		return "", nil
	}
	if protector != nil {
		unprotected, err := protector.UnprotectString(strings.TrimSpace(binding.ManagementKey))
		if err != nil || !cpa.ValidV8ManagementKey(strings.TrimSpace(unprotected)) {
			return "", nil
		}
	}
	if q == nil {
		return canonical, nil
	}
	settings, err := LoadStoredSettingsConnection(ctx, q)
	if err != nil {
		return "", err
	}
	return FencedExternalBaseURLForStoredSettings(protector, op, binding, hasBinding, settings)
}

// FencedExternalBaseURLForStoredSettings evaluates External URL fencing against
// pre-loaded settings rows without issuing additional database queries.
func FencedExternalBaseURLForStoredSettings(
	protector *security.Protector,
	op model.UpgradeOperation,
	binding upgradeoperation.ExternalBinding,
	hasBinding bool,
	settings StoredSettingsConnection,
) (string, error) {
	canonical := FencedExternalBaseURL(op, binding, hasBinding)
	if canonical == "" {
		return "", nil
	}
	var secret string
	if protector != nil {
		unprotected, err := protector.UnprotectString(strings.TrimSpace(binding.ManagementKey))
		if err != nil || !cpa.ValidV8ManagementKey(strings.TrimSpace(unprotected)) {
			return "", nil
		}
		secret = strings.TrimSpace(unprotected)
	}
	if !settings.SettingsTablePresent {
		return canonical, nil
	}
	if protector != nil {
		if settings.ManagerConfigInvalid {
			return "", nil
		}
		managerCfg := settings.ManagerConfig
		managerOK := settings.ManagerConfigPresent
		if managerOK {
			unprotected, err := protector.UnprotectString(managerCfg.CPAConnection.ManagementKey)
			if err != nil {
				return "", err
			}
			managerCfg.CPAConnection.ManagementKey = unprotected
		}
		if settings.SetupInvalid {
			return "", nil
		}
		setupCfg := settings.Setup
		setupOK := settings.SetupPresent
		if setupOK {
			unprotected, err := protector.UnprotectString(setupCfg.ManagementKey)
			if err != nil {
				return "", err
			}
			setupCfg.ManagementKey = unprotected
		}
		conn, hasAuthority, err := resolveStrictStoredConnection(managerCfg, managerOK, setupCfg, setupOK)
		if err != nil {
			return "", nil
		}
		checkStrictURL := func(rawURL string) bool {
			trimmed := strings.TrimSpace(rawURL)
			if trimmed == "" {
				return true
			}
			storedCanon, err := canonicalVerifyAddress(trimmed)
			return err == nil && storedCanon == canonical
		}
		if hasAuthority {
			if !checkStrictURL(conn.BaseURL) || !security.EqualHMAC(strings.TrimSpace(conn.ManagementKey), secret) {
				return "", nil
			}
			return canonical, nil
		}
		if managerOK {
			if !checkStrictURL(managerCfg.CPAConnection.CPABaseURL) {
				return "", nil
			}
			if k := strings.TrimSpace(managerCfg.CPAConnection.ManagementKey); k != "" && !security.EqualHMAC(k, secret) {
				return "", nil
			}
		}
		if setupOK {
			if !checkStrictURL(setupCfg.CPAUpstreamURL) {
				return "", nil
			}
			if k := strings.TrimSpace(setupCfg.ManagementKey); k != "" && !security.EqualHMAC(k, secret) {
				return "", nil
			}
		}
		return canonical, nil
	}
	if !storedSettingsConnectionAddressesMatchLoaded(settings, canonical) {
		return "", nil
	}
	return canonical, nil
}

// resolveStrictStoredConnection resolves the stored CPA connection from raw
// manager_config_v1 and setup rows without applying legacy 1.x URL stripping
// (/v0, /v0/management) or schemeless http:// insertion.
func resolveStrictStoredConnection(
	managerCfg model.ManagerConfig,
	managerOK bool,
	setup model.Setup,
	setupOK bool,
) (managerconfig.LegacyConnection, bool, error) {
	var mURL, mKey string
	if managerOK {
		mURL = strings.TrimSpace(managerCfg.CPAConnection.CPABaseURL)
		mKey = strings.TrimSpace(managerCfg.CPAConnection.ManagementKey)
	}
	var sURL, sKey string
	if setupOK {
		sURL = strings.TrimSpace(setup.CPAUpstreamURL)
		sKey = strings.TrimSpace(setup.ManagementKey)
	}
	if mURL != "" && mKey != "" {
		return managerconfig.LegacyConnection{BaseURL: mURL, ManagementKey: mKey}, true, nil
	}
	strictEqual := func(u1, u2 string) bool {
		c1, err1 := canonicalVerifyAddress(u1)
		c2, err2 := canonicalVerifyAddress(u2)
		if err1 != nil || err2 != nil {
			return strings.TrimSpace(u1) == strings.TrimSpace(u2)
		}
		return c1 == c2
	}
	if sURL == "" || sKey == "" {
		if mURL != "" && sURL != "" && !strictEqual(mURL, sURL) {
			return managerconfig.LegacyConnection{}, false, errors.New(
				"manager_config_v1 contains a partial CPA connection whose URL conflicts with the legacy setup",
			)
		}
		if mKey != "" && sKey != "" && !security.EqualHMAC(mKey, sKey) {
			return managerconfig.LegacyConnection{}, false, errors.New(
				"manager_config_v1 contains a partial CPA connection whose key conflicts with the legacy setup",
			)
		}
		return managerconfig.LegacyConnection{}, false, nil
	}
	if mURL != "" && !strictEqual(mURL, sURL) {
		return managerconfig.LegacyConnection{}, false, errors.New(
			"legacy setup CPA connection conflicts with the present manager_config_v1 URL",
		)
	}
	if mKey != "" && !security.EqualHMAC(mKey, sKey) {
		return managerconfig.LegacyConnection{}, false, errors.New(
			"legacy setup CPA connection conflicts with the present manager_config_v1 key",
		)
	}
	return managerconfig.LegacyConnection{BaseURL: sURL, ManagementKey: sKey}, true, nil
}

func storedSettingsConnectionAddressesMatch(ctx context.Context, db *sql.DB, canonical string) bool {
	if db == nil {
		return true
	}
	settings, err := LoadStoredSettingsConnection(ctx, db)
	if err != nil {
		return false
	}
	return storedSettingsConnectionAddressesMatchLoaded(settings, canonical)
}

func storedSettingsConnectionAddressesMatchLoaded(settings StoredSettingsConnection, canonical string) bool {
	if !settings.SettingsTablePresent {
		return true
	}
	if settings.ManagerConfigInvalid || settings.SetupInvalid {
		return false
	}
	checkRawURL := func(rawURL string) bool {
		trimmed := strings.TrimSpace(rawURL)
		if trimmed == "" {
			return true
		}
		norm, err := cpa.NormalizeV8BaseURL(trimmed)
		if err != nil {
			return false
		}
		canon, err := identity.CanonicalExternalURL(norm)
		return err == nil && canon == canonical
	}
	// Complete manager_config_v1 is authoritative over a leftover 1.x setup.
	// Without a protector only URL consistency and credential presence can be
	// checked: ciphertext equality is not plaintext credential equality.
	if settings.ManagerConfigPresent &&
		strings.TrimSpace(settings.ManagerConfig.CPAConnection.CPABaseURL) != "" &&
		strings.TrimSpace(settings.ManagerConfig.CPAConnection.ManagementKey) != "" {
		return checkRawURL(settings.ManagerConfig.CPAConnection.CPABaseURL)
	}
	return checkRawURL(settings.ManagerConfig.CPAConnection.CPABaseURL) && checkRawURL(settings.Setup.CPAUpstreamURL)
}

// ConfigureAccessRouting persists operator-confirmed Upgrade prefixes onto the
// single upgrade_operations row behind its revision CAS and process lock.
func ConfigureAccessRouting(ctx context.Context, options AccessRoutingOptions) (AccessRoutingResult, error) {
	if err := ctx.Err(); err != nil {
		return AccessRoutingResult{}, err
	}
	targetRoot, err := resolveTargetRoot(options.TargetRoot)
	if err != nil {
		return AccessRoutingResult{}, newUpgradeError(UpgradeErrorVerifyNotApplicable,
			"the v2 data root is not usable, so there is no recorded operation to configure", err)
	}
	paths := newTargetPaths(targetRoot)
	targetLock, err := processlock.Acquire(paths.Database)
	if err != nil {
		// Only real contention is "the v2 stack is running". A permission,
		// identity, read-only or filesystem fault is classified so the operator
		// learns which condition stopped the step.
		return AccessRoutingResult{}, ClassifyTargetLockError(err, UpgradeErrorVerifyV2Running, LockErrorDiagnostic{
			Component: "upgrade",
			Stage:     "access_routing",
			Action:    "routing",
			LockOp:    "acquire_target",
			LockPath:  LockFilePath(paths.Database),
			Target:    "target",
		})
	}
	defer func() { _ = targetLock.Close() }()

	if err := requireRecoveredCopyIn(paths.Database); err != nil {
		return AccessRoutingResult{}, err
	}
	if _, err := os.Stat(paths.Database); err != nil {
		return AccessRoutingResult{}, newUpgradeError(UpgradeErrorVerifyNotApplicable,
			"the v2 data root holds no recorded copy-in yet; run copy-in before configuring access prefixes", err)
	}

	db, err := managersqlite.Open(paths.Database)
	if err != nil {
		return AccessRoutingResult{}, fmt.Errorf("open the Manager database: %w", err)
	}
	defer func() { _ = db.Close() }()

	repo := upgradeoperation.New(db)
	current, found, err := repo.Get(ctx)
	if err != nil {
		return AccessRoutingResult{}, verifyRecordReadError(err)
	}
	if !found {
		return AccessRoutingResult{}, newUpgradeError(UpgradeErrorVerifyNotApplicable,
			"no recorded upgrade operation exists yet", nil)
	}
	binding, hasBinding, err := repo.ExternalBinding(ctx)
	if err != nil {
		return AccessRoutingResult{}, fmt.Errorf("read the External binding: %w", err)
	}
	if current.Stage == model.UpgradeStageRolledBack {
		return AccessRoutingResult{}, newUpgradeError(UpgradeErrorVerifyNotApplicable,
			"the upgrade operation was rolled back and cannot be modified", nil)
	}
	if current.Stage == model.UpgradeStageComplete {
		verified, err := completedVerifyResultForStore(ctx, db, paths, current, binding, hasBinding)
		if err != nil {
			return AccessRoutingResult{}, err
		}
		return repairOrReplayCompletedRouting(ctx, repo, current, verified.TargetMode, verified.ExternalBaseURL, options.ControlBasePath, options.InferenceBasePath, options.SharedEntry)
	}
	mode := ObserveTargetMode(current, hasBinding)
	extURL := ""
	if mode == model.UpgradeTargetExternal {
		extURL = FencedExternalBaseURLForStore(ctx, db, nil, current, binding, hasBinding)
	}
	if current.RoutingCommitted {
		if current.ControlBasePath == options.ControlBasePath &&
			current.InferenceBasePath == options.InferenceBasePath &&
			current.SharedEntry == options.SharedEntry &&
			(options.InferenceBasePath == "" || current.InferenceCommitted) {
			return AccessRoutingResult{Operation: current, TargetMode: mode, ExternalBaseURL: extURL}, nil
		}
		return AccessRoutingResult{}, newUpgradeError(UpgradeErrorPrefixesAlreadyCommitted,
			"the access prefixes are already committed and preserved across upgrades", nil)
	}

	external := mode == model.UpgradeTargetExternal
	if mode == "" {
		external = options.InferenceBasePath == "" && !options.SharedEntry
	}
	if err := routing.ValidateAccessPrefixPair(options.ControlBasePath, options.InferenceBasePath, options.SharedEntry, external); err != nil {
		return AccessRoutingResult{}, mapAccessPrefixToUpgradeError(err)
	}
	if err := ensureSuggestedPrefixes(&current); err != nil {
		return AccessRoutingResult{}, err
	}
	updated, err := repo.RecordRouting(ctx, options.ControlBasePath, options.InferenceBasePath, options.SharedEntry, current.SuggestedControlBasePath, current.SuggestedInferenceBasePath)
	if err != nil {
		if errors.Is(err, upgradeoperation.ErrRoutingAlreadyCommitted) {
			return AccessRoutingResult{}, newUpgradeError(UpgradeErrorPrefixesAlreadyCommitted,
				"the access prefixes are already committed and preserved across upgrades", err)
		}
		return AccessRoutingResult{}, mapVerifyRecordError(err)
	}
	if mode == model.UpgradeTargetExternal {
		extURL = FencedExternalBaseURLForStore(ctx, db, nil, updated, binding, hasBinding)
	}
	return AccessRoutingResult{Operation: updated, TargetMode: mode, ExternalBaseURL: extURL}, nil
}

func completedOperationFullyRouted(op model.UpgradeOperation, mode string) (bool, error) {
	switch mode {
	case model.UpgradeTargetExternal:
		if !op.RoutingCommitted && strings.TrimSpace(op.ControlBasePath) == "" &&
			strings.TrimSpace(op.InferenceBasePath) == "" && !op.SharedEntry && !op.InferenceCommitted {
			return false, nil
		}
		if !op.RoutingCommitted || strings.TrimSpace(op.ControlBasePath) == "" ||
			op.InferenceBasePath != "" || op.SharedEntry || op.InferenceCommitted {
			return false, newUpgradeError(UpgradeErrorVerifyNotApplicable,
				"the recorded completed operation carries inconsistent External routing columns", nil)
		}
		if err := routing.ValidateAccessPrefixPair(op.ControlBasePath, "", false, true); err != nil {
			return false, newUpgradeError(UpgradeErrorVerifyNotApplicable,
				"the recorded completed operation carries an invalid committed control prefix", err)
		}
		return true, nil
	case model.UpgradeTargetManaged:
		if !op.RoutingCommitted && strings.TrimSpace(op.ControlBasePath) == "" &&
			!op.InferenceCommitted && strings.TrimSpace(op.InferenceBasePath) == "" && !op.SharedEntry {
			return false, nil
		}
		if !op.RoutingCommitted || strings.TrimSpace(op.ControlBasePath) == "" {
			return false, newUpgradeError(UpgradeErrorVerifyNotApplicable,
				"the recorded completed operation carries inconsistent Managed routing columns", nil)
		}
		if err := routing.ValidateAccessPrefixPair(op.ControlBasePath, "", false, true); err != nil {
			return false, newUpgradeError(UpgradeErrorVerifyNotApplicable,
				"the recorded completed operation carries an invalid committed control prefix", err)
		}
		if !op.InferenceCommitted {
			if op.InferenceBasePath != "" {
				if err := routing.ValidateAccessPrefixPair(op.ControlBasePath, op.InferenceBasePath, op.SharedEntry, false); err != nil {
					return false, newUpgradeError(UpgradeErrorVerifyNotApplicable,
						"the recorded completed operation carries an invalid staged inference prefix", err)
				}
			} else if op.SharedEntry {
				return false, newUpgradeError(UpgradeErrorVerifyNotApplicable,
					"the recorded completed Managed operation carries sharedEntry without an inference prefix", nil)
			}
			return false, nil
		}
		if strings.TrimSpace(op.InferenceBasePath) == "" {
			return false, newUpgradeError(UpgradeErrorVerifyNotApplicable,
				"the recorded completed operation claims committed inference without a prefix", nil)
		}
		if err := routing.ValidateAccessPrefixPair(op.ControlBasePath, op.InferenceBasePath, op.SharedEntry, false); err != nil {
			return false, newUpgradeError(UpgradeErrorVerifyNotApplicable,
				"the recorded completed operation carries invalid committed routing prefixes", err)
		}
		return true, nil
	default:
		return false, newUpgradeError(UpgradeErrorVerifyNotApplicable,
			"the recorded completed operation carries an unsupported target mode", nil)
	}
}

func repairOrReplayCompletedRouting(
	ctx context.Context,
	repo *upgradeoperation.Repository,
	current model.UpgradeOperation,
	mode string,
	extURL string,
	controlBasePath string,
	inferenceBasePath string,
	sharedEntry bool,
) (AccessRoutingResult, error) {
	fullyRouted, err := completedOperationFullyRouted(current, mode)
	if err != nil {
		return AccessRoutingResult{}, err
	}
	if fullyRouted {
		if controlBasePath == current.ControlBasePath &&
			inferenceBasePath == current.InferenceBasePath &&
			sharedEntry == current.SharedEntry {
			return AccessRoutingResult{Operation: current, TargetMode: mode, ExternalBaseURL: extURL}, nil
		}
		return AccessRoutingResult{}, newUpgradeError(UpgradeErrorPrefixesAlreadyCommitted,
			"the access prefixes are already committed and preserved across upgrades", nil)
	}
	if controlBasePath == "" && inferenceBasePath == "" && !sharedEntry {
		return AccessRoutingResult{}, newUpgradeError(UpgradeErrorVerifyAccessPrefixRequired,
			"the access prefixes for this target mode have not been configured yet", nil)
	}
	ctrl := controlBasePath
	if current.RoutingCommitted && strings.TrimSpace(current.ControlBasePath) != "" {
		if ctrl != "" && ctrl != current.ControlBasePath {
			return AccessRoutingResult{}, newUpgradeError(UpgradeErrorPrefixesAlreadyCommitted,
				"the control prefix is already committed and cannot be modified", nil)
		}
		ctrl = current.ControlBasePath
	}
	if !current.InferenceCommitted && current.InferenceBasePath != "" && (inferenceBasePath != "" || sharedEntry) {
		if inferenceBasePath != current.InferenceBasePath || sharedEntry != current.SharedEntry {
			return AccessRoutingResult{}, newUpgradeError(UpgradeErrorPrefixesAlreadyCommitted,
				"a different staged inference prefix is already recorded on the completed upgrade", nil)
		}
	}
	isExternal := mode == model.UpgradeTargetExternal
	if err := routing.ValidateAccessPrefixPair(ctrl, inferenceBasePath, sharedEntry, isExternal); err != nil {
		return AccessRoutingResult{}, mapAccessPrefixToUpgradeError(err)
	}
	if err := ensureSuggestedPrefixes(&current); err != nil {
		return AccessRoutingResult{}, err
	}
	updated, err := repo.RepairMissingRoutingOnCompletedUpgrade(ctx, current.Revision, ctrl, inferenceBasePath, sharedEntry, current.SuggestedControlBasePath, current.SuggestedInferenceBasePath)
	if err != nil {
		if errors.Is(err, upgradeoperation.ErrRoutingAlreadyCommitted) {
			return AccessRoutingResult{}, newUpgradeError(UpgradeErrorPrefixesAlreadyCommitted,
				"the access prefixes are already committed and preserved across upgrades", err)
		}
		return AccessRoutingResult{}, mapVerifyRecordError(err)
	}
	return AccessRoutingResult{Operation: updated, TargetMode: mode, ExternalBaseURL: extURL}, nil
}

func mapAccessPrefixToUpgradeError(err error) error {
	if code, ok := bootstrap.AccessPrefixCodeOf(err); ok {
		return newUpgradeError(UpgradeErrorCode(code), "the requested access prefix configuration is not valid", err)
	}
	return newUpgradeError(UpgradeErrorCode(bootstrap.CodeInvalidAccessPrefix), "the requested access prefix configuration is not valid", err)
}

// Suggestions are created only on a writable upgrade path and persisted with
// the operation, just like Fresh. Reads never derive or apply default routes.
func ensureSuggestedPrefixes(op *model.UpgradeOperation) error {
	if op.SuggestedControlBasePath != "" && op.SuggestedInferenceBasePath != "" {
		return nil
	}
	control, inference, err := bootstrap.GenerateSuggestedPrefixPair(func(candidate string) bool {
		if routing.ReservedNamespaceCollision(candidate) {
			return true
		}
		for _, existing := range []string{op.ControlBasePath, op.SuggestedControlBasePath, op.SuggestedInferenceBasePath} {
			if existing != "" && bootstrap.SameOrNestedBasePath(existing, candidate) {
				return true
			}
		}
		return false
	})
	if err != nil {
		return fmt.Errorf("generate upgrade access prefix suggestions: %w", err)
	}
	if op.SuggestedControlBasePath == "" {
		op.SuggestedControlBasePath = control
	}
	if op.SuggestedInferenceBasePath == "" {
		op.SuggestedInferenceBasePath = inference
	}
	return nil
}
