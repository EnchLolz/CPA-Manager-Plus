package upgrade

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
)

// RequireReconcileTargetPresent refuses an absent target before the CLI can
// create its directory or lock marker. This is not the admission check: the
// target's contents are inspected only after acquiring both locks.
func RequireReconcileTargetPresent(databasePath string) error {
	if _, err := os.Lstat(databasePath); !os.IsNotExist(err) {
		return err
	}
	if err := requireRecoveredCopyIn(databasePath); err != nil {
		return err
	}
	return RequireReconcileStage(model.UpgradeOperation{}, false)
}

// ReconcileWithAdmission runs the offline CLI step under the caller's existing
// source and target locks. It reports the entry checks in the preflight shape,
// using the very same fingerprint, source snapshot and parity observations as
// reconciliation instead of inspecting either database a second time.
func ReconcileWithAdmission(ctx context.Context, options Options) (Report, ReconcileReport, error) {
	admission := &reconcileAdmission{Report: newPreflightReport(), options: options}
	result, err := reconcile(ctx, options, admission)
	if code, ok := UpgradeErrorCodeOf(err); ok {
		if code == UpgradeErrorSourceChanged {
			admission.refuseFingerprint(err)
		}
		if !admission.Ready && !slices.Contains(admission.Blocked, string(code)) {
			admission.Blocked = append(admission.Blocked, string(code))
		}
	}
	return admission.Report, result, err
}

type reconcileAdmission struct {
	Report
	options Options
	mode    model.UpgradeHistoryMode
	source  sourceFingerprint
}

func (a *reconcileAdmission) refuseFingerprint(err error) {
	a.Ready = false
	code, _ := UpgradeErrorCodeOf(err)
	for i := range a.Checks {
		if check := &a.Checks[i]; check.Name == CheckFingerprint {
			check.Status, check.Code, check.Detail = StatusBlocked, string(code), err.Error()
			break
		}
	}
}

func (a *reconcileAdmission) add(check Check) error {
	a.Checks = append(a.Checks, check)
	if check.Status == StatusBlocked {
		return newUpgradeError(UpgradeErrorCode(check.Code), check.Detail, nil)
	}
	return nil
}

func (a *reconcileAdmission) qualifySource(ctx context.Context, sourceRoot string, db *sql.DB, schema sourceSchema) error {
	a.SourceKind = schema.sourceKind()
	a.MissingTables = schema.missingTables(requiredLegacyTables)
	if a.SourceKind == SourceKindLegacyManager {
		a.UnexpectedTables = schema.unexpectedTables()
	}
	version, check, err := evaluateSourceCompatibility(a.SourceKind, schema, a.options.DeclaredVersion)
	if err != nil {
		return fmt.Errorf("upgrade reconcile: %w", err)
	}
	a.SourceVersion = version
	if err := a.add(check); err != nil {
		return err
	}

	check = Check{Name: CheckFingerprint, Status: StatusPass,
		Detail: fmt.Sprintf("sha256 over source manifest; sourceBytes=%d", a.source.Bytes)}
	if schema.requiresArchives {
		if _, err := os.Lstat(filepath.Join(sourceRoot, archivesDirName)); err != nil {
			check.Status = StatusBlocked
			if os.IsNotExist(err) {
				check.Code = CodeSourceMissing
				check.Detail = "source usage-archives directory is missing while archive records exist"
			} else {
				check.Code, check.Detail = fingerprintFailure(err, "source files could not be read: ")
			}
		}
	}
	if err := a.add(check); err != nil {
		return err
	}

	a.options.observed(observationCPA)
	if err := a.add(classifyCPA(sourceRoot, a.options.CPADir)); err != nil {
		return err
	}

	// The bundle format was checked against the locked target before reading
	// the source. Apply the remaining history constraints to this snapshot.
	check, codes, include, err := evaluateHistoryModePreflight(ctx, a.mode, DefaultDeferredHotWindow,
		SourceDatabasePath(sourceRoot), "", true, false, true, true, a.source.Bytes, db, schema)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return a.add(Check{Name: CheckHistoryMode, Status: StatusBlocked, Code: CodeSourceUnreadable,
			Detail: fmt.Sprintf("history mode inspection failed: %v", err)})
	}
	if include {
		a.Blocked = append(a.Blocked, codes...)
		return a.add(check)
	}
	return nil
}
