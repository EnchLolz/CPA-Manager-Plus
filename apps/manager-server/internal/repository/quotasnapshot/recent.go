package quotasnapshot

import (
	"context"
	"strings"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
)

const recentObservationLimit = 200

// ListRecentCandidates returns what ListCandidates would for the account's
// newest observations, plus the last one of every window it ever reported. An
// account that serves requests all day collects over 100,000 observations, and
// ranking them all to find the current limits takes seconds.
// Personal fork addition.
func (r *repository) ListRecentCandidates(ctx context.Context, accountKey, provider string, limit int) ([]model.AccountQuotaSnapshot, error) {
	key, name := strings.TrimSpace(accountKey), strings.TrimSpace(provider)
	// "not indexed" keeps the planner on the few row ids below. It would
	// otherwise prefer the account index and visit the whole history anyway.
	items, err := r.listCandidates(ctx, accountKey, provider, limit, "not indexed", `
		and id in (
			select recent.id from account_quota_snapshots recent where recent.observation_id in (
				select last_observation_id from account_quota_windows
				where account_key = ? and provider = ? and last_observation_id is not null
				union
				select id from (
					select id from account_quota_observations
					where account_key = ? and provider = ?
					order by observed_at_ms desc limit ?
				)
			)
		)`, key, name, key, name, recentObservationLimit)
	if err != nil || len(items) > 0 {
		return items, err
	}
	// Accounts last seen before observations were recorded have only old rows.
	return r.ListCandidates(ctx, accountKey, provider, limit)
}
