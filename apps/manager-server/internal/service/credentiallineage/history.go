package credentiallineage

import (
	"context"
	d "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
)

func (s *Service) HistoryStatus(ctx context.Context) (d.HistoryStatus, error) {
	return s.historyStatus(ctx, false)
}

func (s *Service) HistoryStatusFull(ctx context.Context) (d.HistoryStatus, error) {
	return s.historyStatus(ctx, true)
}

func (s *Service) historyStatus(ctx context.Context, includeFull bool) (d.HistoryStatus, error) {
	state, waitingReason, gateReason, summary, err := s.repo.HistoryRunSnapshot(ctx)
	if err != nil {
		return d.HistoryStatus{}, err
	}
	var items []d.HistoryItem
	if includeFull {
		items, err = s.repo.HistoryItemsFull(ctx)
	} else {
		items, err = s.repo.HistoryItems(ctx)
	}
	if err != nil {
		return d.HistoryStatus{}, err
	}
	if items == nil {
		items = []d.HistoryItem{}
	}
	status := d.HistoryStatus{
		State:         state,
		WaitingReason: waitingReason,
		GateReason:    gateReason,
		Summary:       summary,
		Items:         items,
	}
	for _, item := range items {
		status.Revision = max(status.Revision, item.Revision)
	}
	return status, nil
}

func (s *Service) HistoryAction(ctx context.Context, action, id string, revision int64) error {
	switch action {
	case "rescan":
		if id == "" && revision == 0 {
			return s.repo.RequestHistoryScan(ctx)
		}
	case "confirm", "revoke":
		if id != "" && revision > 0 {
			return s.repo.DecideHistory(ctx, action, id, revision, s.nowMS())
		}
	}
	return d.ErrHistoryStale
}

func (s *Service) HistoryStep(ctx context.Context) (bool, error) { return s.scanStep(ctx) }
