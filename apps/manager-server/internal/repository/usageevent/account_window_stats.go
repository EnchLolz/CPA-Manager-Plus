package usageevent

import (
	"database/sql"
	"sort"
)

// AccountWindowTargetBatchSize bounds the number of SQLite parameters per query.
const AccountWindowTargetBatchSize = 100

// AccountWindowStatsAccumulator combines daily and event batches for a request.
type AccountWindowStatsAccumulator map[accountWindowStatKey]*AccountWindowModelStat

type accountWindowStatKey struct {
	requestIndex     int
	model            string
	billingModel     string
	pricingModel     string
	contextThreshold int64
	serviceTier      string
}

// Scan merges one query batch into the logical requests accumulated so far.
func (grouped AccountWindowStatsAccumulator) Scan(rows *sql.Rows) error {
	for rows.Next() {
		var stat AccountWindowModelStat
		if err := rows.Scan(&stat.RequestIndex, &stat.Model, &stat.BillingModel, &stat.PricingModel, &stat.ContextThresholdTokens, &stat.ServiceTier, &stat.Calls, &stat.SuccessCalls, &stat.FailureCalls, &stat.InputTokens, &stat.OutputTokens, &stat.ReasoningTokens, &stat.CachedTokens, &stat.CacheReadTokens, &stat.CacheCreationTokens, &stat.LongInputTokens, &stat.LongOutputTokens, &stat.LongCachedTokens, &stat.LongCacheReadTokens, &stat.LongCacheCreationTokens, &stat.TotalTokens, &stat.FirstSeenMS, &stat.LastSeenMS); err != nil {
			return err
		}
		key := accountWindowStatKey{requestIndex: stat.RequestIndex, model: stat.Model, billingModel: stat.BillingModel, pricingModel: stat.PricingModel, contextThreshold: stat.ContextThresholdTokens, serviceTier: stat.ServiceTier}
		current := grouped[key]
		if current == nil {
			copy := stat
			grouped[key] = &copy
			continue
		}
		current.Calls += stat.Calls
		current.SuccessCalls += stat.SuccessCalls
		current.FailureCalls += stat.FailureCalls
		current.InputTokens += stat.InputTokens
		current.OutputTokens += stat.OutputTokens
		current.ReasoningTokens += stat.ReasoningTokens
		current.CachedTokens += stat.CachedTokens
		current.CacheReadTokens += stat.CacheReadTokens
		current.CacheCreationTokens += stat.CacheCreationTokens
		current.LongInputTokens += stat.LongInputTokens
		current.LongOutputTokens += stat.LongOutputTokens
		current.LongCachedTokens += stat.LongCachedTokens
		current.LongCacheReadTokens += stat.LongCacheReadTokens
		current.LongCacheCreationTokens += stat.LongCacheCreationTokens
		current.TotalTokens += stat.TotalTokens
		if current.FirstSeenMS == 0 || (stat.FirstSeenMS > 0 && stat.FirstSeenMS < current.FirstSeenMS) {
			current.FirstSeenMS = stat.FirstSeenMS
		}
		current.LastSeenMS = max(current.LastSeenMS, stat.LastSeenMS)
	}
	return rows.Err()
}

// Rows returns one row per request and pricing/model band in stable order.
func (grouped AccountWindowStatsAccumulator) Rows() []AccountWindowModelStat {
	stats := make([]AccountWindowModelStat, 0, len(grouped))
	for _, stat := range grouped {
		stats = append(stats, *stat)
	}
	sort.Slice(stats, func(i, j int) bool {
		if stats[i].RequestIndex != stats[j].RequestIndex {
			return stats[i].RequestIndex < stats[j].RequestIndex
		}
		if stats[i].LastSeenMS != stats[j].LastSeenMS {
			return stats[i].LastSeenMS > stats[j].LastSeenMS
		}
		if stats[i].Model != stats[j].Model {
			return stats[i].Model < stats[j].Model
		}
		if stats[i].BillingModel != stats[j].BillingModel {
			return stats[i].BillingModel < stats[j].BillingModel
		}
		if stats[i].PricingModel != stats[j].PricingModel {
			return stats[i].PricingModel < stats[j].PricingModel
		}
		if stats[i].ContextThresholdTokens != stats[j].ContextThresholdTokens {
			return stats[i].ContextThresholdTokens < stats[j].ContextThresholdTokens
		}
		return stats[i].ServiceTier < stats[j].ServiceTier
	})
	return stats
}

// CoalesceLineageAccountWindows expands resolved legacy keys into independent
// branches, then unions the half-open intervals for each request/account key.
// Do this before batching so overlaps cannot be counted in separate batches.
func CoalesceLineageAccountWindows(windows []AccountWindowUsageQuery) []AccountWindowUsageQuery {
	lineageRequests := make(map[int]bool)
	for _, window := range windows {
		if window.Lineage {
			lineageRequests[window.RequestIndex] = true
		}
	}
	if len(lineageRequests) == 0 {
		return windows
	}
	type groupKey struct {
		request int
		account string
	}
	byKey := make(map[groupKey][]AccountWindowUsageQuery)
	var order []groupKey
	add := func(window AccountWindowUsageQuery, account string) {
		if account == "" || window.FromMS >= window.ToMS {
			return
		}
		key := groupKey{window.RequestIndex, account}
		if _, seen := byKey[key]; !seen {
			order = append(order, key)
		}
		byKey[key] = append(byKey[key], window)
	}
	result := make([]AccountWindowUsageQuery, 0, len(windows))
	for _, window := range windows {
		if !lineageRequests[window.RequestIndex] {
			result = append(result, window)
			continue
		}
		key, legacy := accountWindowQueryKeys(window)
		window.LegacyAccountKey = ""
		add(window, key)
		if legacy != key {
			// A resolved legacy key is already an exact selector. Clear the
			// identity snapshots so it cannot re-expand to its member key.
			add(AccountWindowUsageQuery{RequestIndex: window.RequestIndex,
				FromMS: window.FromMS, ToMS: window.ToMS, AccountKey: legacy, Lineage: true}, legacy)
		}
	}
	for _, key := range order {
		intervals := byKey[key]
		sort.SliceStable(intervals, func(i, j int) bool {
			if intervals[i].FromMS == intervals[j].FromMS {
				return !intervals[i].Lineage && intervals[j].Lineage
			}
			return intervals[i].FromMS < intervals[j].FromMS
		})
		merged := intervals[0]
		for _, next := range intervals[1:] {
			if next.FromMS > merged.ToMS {
				result = append(result, merged)
				merged = next
				continue
			}
			if merged.Lineage && !next.Lineage {
				next.FromMS, next.ToMS = merged.FromMS, max(merged.ToMS, next.ToMS)
				merged = next
			} else {
				merged.ToMS = max(merged.ToMS, next.ToMS)
			}
		}
		result = append(result, merged)
	}
	return result
}
