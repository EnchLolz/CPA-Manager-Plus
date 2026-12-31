package credentiallineage

import (
	"context"
	"errors"

	domain "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
)

// RebindRuntimeState previews or applies the fenced credential cutover.
func (s *Service) RebindRuntimeState(ctx context.Context, opts domain.RebindRuntimeStateOptions) (domain.RebindRuntimeStateReport, error) {
	if s == nil || s.repo == nil {
		return domain.RebindRuntimeStateReport{}, errors.New("credential lineage service is not initialized")
	}
	if opts.NowMS == 0 {
		opts.NowMS = s.nowMS()
	}
	return s.repo.RebindRuntimeState(ctx, opts)
}

// SummarizeRuntimeRebindsForOperation reads the recorded outcomes for a cutover.
func (s *Service) SummarizeRuntimeRebindsForOperation(ctx context.Context, upgradeOpID int64, upgradeAttempt, destGen string) (domain.RebindRuntimeStateReport, error) {
	if s == nil || s.repo == nil {
		return domain.RebindRuntimeStateReport{}, errors.New("credential lineage service is not initialized")
	}
	return s.repo.SummarizeRuntimeRebindsForOperation(ctx, upgradeOpID, upgradeAttempt, destGen)
}

// MaterializeLegacyRuntimeRebindCheckpoint records the baseline for an unversioned completed cutover.
func (s *Service) MaterializeLegacyRuntimeRebindCheckpoint(ctx context.Context, upgradeOpID int64, upgradeAttempt, destGen string, baselineVersions map[string]string) error {
	if s == nil || s.repo == nil {
		return errors.New("credential lineage service is not initialized")
	}
	return s.repo.MaterializeLegacyRuntimeRebindCheckpoint(ctx, upgradeOpID, upgradeAttempt, destGen, baselineVersions)
}

// RecordRuntimeRebindRunFailure records a failed cutover after its transaction has rolled back.
func (s *Service) RecordRuntimeRebindRunFailure(ctx context.Context, upgradeOpID int64, upgradeAttempt, destGen string, nowMS int64) error {
	if s == nil || s.repo == nil {
		return errors.New("credential lineage service is not initialized")
	}
	if nowMS == 0 {
		nowMS = s.nowMS()
	}
	return s.repo.RecordRuntimeRebindRunFailure(ctx, upgradeOpID, upgradeAttempt, destGen, nowMS)
}
