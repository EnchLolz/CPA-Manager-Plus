package credentiallineage

import (
	"context"
	"errors"
	"time"

	domain "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
	repository "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/credentiallineage"
)

type Service struct {
	repo *repository.Repository
	now  func() time.Time
}

func New(repo *repository.Repository, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{
		repo: repo,
		now:  now,
	}
}

func (s *Service) nowMS() int64 {
	if s == nil || s.now == nil {
		return time.Now().UnixMilli()
	}
	return s.now().UnixMilli()
}

func (s *Service) SaveSourceInventoryCapture(ctx context.Context, capture domain.InventoryCapture) error {
	if s == nil || s.repo == nil {
		return errors.New("credential lineage service is not initialized")
	}
	return s.repo.SaveSourceInventoryCapture(ctx, capture)
}

func (s *Service) LatestSourceInventoryCapture(ctx context.Context, upgradeOperationID int64) (*domain.InventoryCapture, error) {
	if s == nil || s.repo == nil {
		return nil, errors.New("credential lineage service is not initialized")
	}
	return s.repo.LatestSourceInventoryCapture(ctx, upgradeOperationID)
}

func (s *Service) List(ctx context.Context, filter domain.ListFilter) ([]domain.LineageLink, error) {
	if s == nil || s.repo == nil {
		return nil, errors.New("credential lineage service is not initialized")
	}
	return s.repo.ListLinks(ctx, filter)
}

func (s *Service) Unlink(ctx context.Context, lineageKey, reason string) (domain.LineageLink, error) {
	if s == nil || s.repo == nil {
		return domain.LineageLink{}, errors.New("credential lineage service is not initialized")
	}
	return s.repo.RevokeLink(ctx, lineageKey, reason, s.nowMS())
}

func (s *Service) ResolveAncestorsForTarget(ctx context.Context, provider, authIndex, fileName, memberDiscriminator string) ([]domain.LineageLink, bool, error) {
	if s == nil || s.repo == nil {
		return nil, false, errors.New("credential lineage service is not initialized")
	}
	return s.repo.ResolveAncestorsForTarget(ctx, provider, authIndex, fileName, memberDiscriminator)
}
