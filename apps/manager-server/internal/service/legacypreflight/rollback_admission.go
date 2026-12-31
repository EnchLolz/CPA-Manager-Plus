// Package legacypreflight: the rollback half of the Upgrade admission seam.
//
// A rolled-back operation is not a completed one. The v2 root was abandoned and
// the 1.x stack was put back in charge, so the process that starts against that
// root must stay on the Upgrade surface: serving the console, the key workspace
// or gateway traffic would present an abandoned install as a working one. The
// stage mapping in admission.go is the blocking half; the reason below is what
// the console can show, so the operator learns why the normal surfaces are
// closed instead of reading a generic "in progress".
package legacypreflight

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
)

// UpgradeReason is the typed, operator-facing explanation attached to an
// admission that restricts the surface. An empty reason means the restriction,
// if any, has no more specific explanation.
type UpgradeReason string

const (
	// ReasonUpgradeRolledBack reports that the recorded operation was rolled
	// back to 1.x. It is not an error and not a completion: the v2 root stays
	// closed until an operator resolves it.
	ReasonUpgradeRolledBack UpgradeReason = "upgrade_rolled_back"
)

// UpgradeReasonAdmission is the optional extension of UpgradeAdmission: a reader
// that can also explain its restriction. It is optional so an existing reader
// keeps compiling and keeps its exact behavior; a reader that omits it simply
// produces no reason.
type UpgradeReasonAdmission interface {
	UpgradeAdmission
	AdmittedReason(ctx context.Context) (UpgradeStage, UpgradeReason, error)
}

// AdmittedReason reports the admission stage and, when it restricts the
// surface, the typed reason. A rolled-back row is read as in-progress plus
// ReasonUpgradeRolledBack, so it never reaches the normal surfaces.
func (a DatabaseUpgradeAdmission) AdmittedReason(ctx context.Context) (UpgradeStage, UpgradeReason, error) {
	stage, reason, _, err := a.admittedReasonWithLock(ctx, nil)
	return stage, reason, err
}

func (a DatabaseUpgradeAdmission) admittedReasonWithLock(ctx context.Context, lock *processlock.Lock) (UpgradeStage, UpgradeReason, upgradeReadEvidence, error) {
	rawPath := strings.TrimSpace(a.DatabasePath)
	if rawPath == "" {
		return UpgradeStageNone, "", upgradeReadEvidence{}, errors.New("upgrade admission requires the Manager database path")
	}
	path, err := canonicalAdmissionDatabasePath(rawPath)
	if err != nil {
		return UpgradeStageNone, "", upgradeReadEvidence{}, err
	}
	lockMatches := lockMatchesDatabasePath(lock, path)
	a.DatabasePath = path
	// Do not open an unpublished target or any foreign database sidecars.
	marker, inFlight, err := readCopyInMarker(path)
	if err != nil {
		return UpgradeStageNone, "", upgradeReadEvidence{}, err
	}
	if inFlight && marker.AwaitingCommit(path) {
		return UpgradeStageInProgress, "", upgradeReadEvidence{}, nil
	}
	record, found, evidence, err := readRecordedUpgradeWithOptions(ctx, a, lock)
	if err != nil {
		return UpgradeStageNone, "", upgradeReadEvidence{}, err
	}
	evidence.inPlaceOwned = evidence.inPlaceOwned && lockMatches
	if !evidence.inPlaceOwned {
		evidence.walWitness = nil
	}
	if found {
		stage, err := upgradeStageFromRecord(record)
		if err != nil {
			return UpgradeStageNone, "", upgradeReadEvidence{inPlaceOwned: evidence.inPlaceOwned}, err
		}
		if stage != UpgradeStageComplete {
			evidence.sourceVersion = nil
		}
		return stage, upgradeReasonFromRecord(record), evidence, nil
	}
	evidence.sourceVersion = nil
	// No row: an unfinished copy-in may still be described by its marker, and a
	// marker never carries a rollback. The marker is read again because the
	// record read above may have raced a first copy-in writing it.
	if _, inFlight, err := readCopyInMarker(path); err != nil {
		return UpgradeStageNone, "", upgradeReadEvidence{}, err
	} else if inFlight {
		return UpgradeStageInProgress, "", evidence, nil
	}
	return UpgradeStageNone, "", evidence, nil
}

// upgradeReasonFromRecord is the reason half of the same decision
// upgradeStageFromRecord makes. It is derived from the durable stage alone.
func upgradeReasonFromRecord(record upgradeRecord) UpgradeReason {
	return ReasonForStage(record.Stage)
}

// ReasonForStage reports the console reason an admission attaches to a durable
// stage. Startup admission and `upgrade status` both call it, so the two can
// never describe the same row differently.
func ReasonForStage(stage model.UpgradeStage) UpgradeReason {
	if stage == model.UpgradeStageRolledBack {
		return ReasonUpgradeRolledBack
	}
	return ""
}

// upgradeAdmissionStageAndReason resolves the injected reader once per
// admission, preferring the reason-aware form. Both halves come from the same
// read, so a stage and a reason can never describe different records.
func upgradeAdmissionStageAndReason(ctx context.Context, reader UpgradeAdmission) (UpgradeStage, UpgradeReason, error) {
	stage, reason, _, err := upgradeAdmissionStageAndReasonWithLock(ctx, reader, nil)
	return stage, reason, err
}

func upgradeAdmissionStageAndReasonWithLock(ctx context.Context, reader UpgradeAdmission, lock *processlock.Lock) (UpgradeStage, UpgradeReason, upgradeReadEvidence, error) {
	if reader == nil {
		return UpgradeStageNone, "", upgradeReadEvidence{}, nil
	}
	dbAdmission, isDB, unwrapErr := unwrapDatabaseUpgradeAdmission(reader)
	if unwrapErr != nil {
		return UpgradeStageNone, "", upgradeReadEvidence{}, fmt.Errorf("read the Upgrade operation: %w", unwrapErr)
	}
	if isDB {
		stage, reason, evidence, err := dbAdmission.admittedReasonWithLock(ctx, lock)
		if err != nil {
			return UpgradeStageNone, "", upgradeReadEvidence{}, fmt.Errorf("read the Upgrade operation: %w", err)
		}
		if !stage.valid() {
			return UpgradeStageNone, "", upgradeReadEvidence{}, fmt.Errorf("Upgrade admission %q is not supported", string(stage))
		}
		return stage.normalized(), reason, evidence, nil
	}
	if reasoned, ok := reader.(UpgradeReasonAdmission); ok {
		stage, reason, err := reasoned.AdmittedReason(ctx)
		if err != nil {
			return UpgradeStageNone, "", upgradeReadEvidence{}, fmt.Errorf("read the Upgrade operation: %w", err)
		}
		if !stage.valid() {
			return UpgradeStageNone, "", upgradeReadEvidence{}, fmt.Errorf("Upgrade admission %q is not supported", string(stage))
		}
		return stage.normalized(), reason, upgradeReadEvidence{}, nil
	}
	stage, err := upgradeAdmissionStage(ctx, reader)
	return stage, "", upgradeReadEvidence{}, err
}

func unwrapDatabaseUpgradeAdmission(reader UpgradeAdmission) (DatabaseUpgradeAdmission, bool, error) {
	switch value := reader.(type) {
	case DatabaseUpgradeAdmission:
		return value, true, nil
	case *DatabaseUpgradeAdmission:
		if value == nil {
			return DatabaseUpgradeAdmission{}, false, errors.New("Upgrade admission reader is nil")
		}
		return *value, true, nil
	default:
		return DatabaseUpgradeAdmission{}, false, nil
	}
}
