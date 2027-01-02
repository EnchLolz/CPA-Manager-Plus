package usage

import (
	"fmt"
	"time"
)

const analyticsHourMS = int64(time.Hour / time.Millisecond)

// AnalyticsBucketMS resolves an event timestamp to the start of its local
// analytics hour or day bucket.
func AnalyticsBucketMS(timestampMS int64, granularity string, location *time.Location) int64 {
	if location == nil {
		location = time.UTC
	}
	tm := time.UnixMilli(timestampMS).In(location)
	if granularity == "day" {
		return time.Date(tm.Year(), tm.Month(), tm.Day(), 0, 0, 0, 0, location).UnixMilli()
	}
	return time.Date(tm.Year(), tm.Month(), tm.Day(), tm.Hour(), 0, 0, 0, location).UnixMilli()
}

// AnalyticsFullUTCHourRange returns the complete UTC hours contained by the
// half-open analytics range [fromMS, toMS).
func AnalyticsFullUTCHourRange(fromMS, toMS int64) (int64, int64) {
	startMS := fromMS - fromMS%analyticsHourMS
	if fromMS%analyticsHourMS != 0 {
		startMS += analyticsHourMS
	}
	endMS := toMS - toMS%analyticsHourMS
	return startMS, endMS
}

// CanMapUTCWholeHours reports whether every complete UTC hour in the supplied
// aligned range maps to one local analytics bucket without being split.
func CanMapUTCWholeHours(fromMS, toMS int64, granularity string, location *time.Location) bool {
	if fromMS >= toMS || fromMS%analyticsHourMS != 0 || toMS%analyticsHourMS != 0 {
		return false
	}
	if location == nil {
		location = time.UTC
	}
	if granularity != "day" {
		granularity = "hour"
	}
	for hourMS := fromMS; hourMS < toMS; hourMS += analyticsHourMS {
		if AnalyticsBucketMS(hourMS, granularity, location) != AnalyticsBucketMS(hourMS+analyticsHourMS-1, granularity, location) {
			return false
		}
	}
	return true
}

// PricingComponentMask encodes the 11 independent rate-presence bits evaluated
// by pricing.EvaluateCostSummaryForModelCandidatesWithServiceTier:
//   - short-context: uncached prompt, output, legacy cached, cache_read, cache_creation, reasoning
//   - long-context:  uncached prompt, output, legacy cached, cache_read, cache_creation
//
// Grouping by this mask preserves pricing completeness and cost linearity
// without database schema changes whenever source rows still distinguish them.
func PricingComponentMask(
	inputTokens, outputTokens, reasoningTokens, cachedTokens, cacheReadTokens, cacheCreationTokens int64,
	longTokens LongContextTokens,
) uint16 {
	in := max(inputTokens, 0)
	out := max(outputTokens, 0)
	reas := max(reasoningTokens, 0)
	cached := max(cachedTokens, 0)
	read := max(cacheReadTokens, 0)
	create := max(cacheCreationTokens, 0)

	longIn := min(max(longTokens.LongInputTokens, 0), in)
	longOut := min(max(longTokens.LongOutputTokens, 0), out)
	longCached := min(max(longTokens.LongCachedTokens, 0), cached)
	longRead := min(max(longTokens.LongCacheReadTokens, 0), read)
	longCreate := min(max(longTokens.LongCacheCreationTokens, 0), create)

	shortIn := in - longIn
	shortOut := out - longOut
	shortCached := cached - longCached
	shortRead := read - longRead
	shortCreate := create - longCreate

	shortPrompt := max(shortIn-shortCached-shortRead-shortCreate, 0)
	longPrompt := max(longIn-longCached-longRead-longCreate, 0)

	var mask uint16
	if shortPrompt > 0 {
		mask |= 1 << 0
	}
	if shortOut > 0 {
		mask |= 1 << 1
	}
	if shortCached > 0 {
		mask |= 1 << 2
	}
	if shortRead > 0 {
		mask |= 1 << 3
	}
	if shortCreate > 0 {
		mask |= 1 << 4
	}
	if reas > 0 {
		mask |= 1 << 5
	}
	if longPrompt > 0 {
		mask |= 1 << 6
	}
	if longOut > 0 {
		mask |= 1 << 7
	}
	if longCached > 0 {
		mask |= 1 << 8
	}
	if longRead > 0 {
		mask |= 1 << 9
	}
	if longCreate > 0 {
		mask |= 1 << 10
	}
	return mask
}

// SQLRawPricingComponentGroupBy returns trailing SQL GROUP BY expressions that
// preserve the exact 11-bit pricing component presence distinction on raw
// single-event queries (where each event is either short-context or long-context).
func SQLRawPricingComponentGroupBy(
	inputExpr, outputExpr, reasoningExpr, compatCachedExpr, cacheReadExpr, cacheCreationExpr string,
) string {
	return fmt.Sprintf(`,
	case when %[1]s > %[7]d then 1 else 0 end,
	case when max(%[1]s - %[4]s - max(%[5]s, 0) - max(%[6]s, 0), 0) > 0 then 1 else 0 end,
	case when %[2]s > 0 then 1 else 0 end,
	case when %[4]s > 0 then 1 else 0 end,
	case when %[5]s > 0 then 1 else 0 end,
	case when %[6]s > 0 then 1 else 0 end,
	case when %[3]s > 0 then 1 else 0 end`,
		inputExpr,
		outputExpr,
		reasoningExpr,
		compatCachedExpr,
		cacheReadExpr,
		cacheCreationExpr,
		LongContextInputTokenThreshold,
	)
}

// SQLRollupPricingComponentGroupBy returns trailing SQL GROUP BY expressions
// that preserve all 11 short- and long-context pricing component presence bits
// when collapsing persisted hourly or daily rollup rows.
func SQLRollupPricingComponentGroupBy() string {
	shortIn := "(max(input_tokens, 0) - min(max(long_input_tokens, 0), max(input_tokens, 0)))"
	shortOut := "(max(output_tokens, 0) - min(max(long_output_tokens, 0), max(output_tokens, 0)))"
	shortCached := "(max(cached_tokens, 0) - min(max(long_cached_tokens, 0), max(cached_tokens, 0)))"
	shortRead := "(max(cache_read_tokens, 0) - min(max(long_cache_read_tokens, 0), max(cache_read_tokens, 0)))"
	shortCreate := "(max(cache_creation_tokens, 0) - min(max(long_cache_creation_tokens, 0), max(cache_creation_tokens, 0)))"
	longIn := "min(max(long_input_tokens, 0), max(input_tokens, 0))"
	longOut := "min(max(long_output_tokens, 0), max(output_tokens, 0))"
	longCached := "min(max(long_cached_tokens, 0), max(cached_tokens, 0))"
	longRead := "min(max(long_cache_read_tokens, 0), max(cache_read_tokens, 0))"
	longCreate := "min(max(long_cache_creation_tokens, 0), max(cache_creation_tokens, 0))"
	return fmt.Sprintf(`,
	case when max(%s - %s - %s - %s, 0) > 0 then 1 else 0 end,
	case when %s > 0 then 1 else 0 end,
	case when %s > 0 then 1 else 0 end,
	case when %s > 0 then 1 else 0 end,
	case when %s > 0 then 1 else 0 end,
	case when reasoning_tokens > 0 then 1 else 0 end,
	case when max(%s - %s - %s - %s, 0) > 0 then 1 else 0 end,
	case when %s > 0 then 1 else 0 end,
	case when %s > 0 then 1 else 0 end,
	case when %s > 0 then 1 else 0 end,
	case when %s > 0 then 1 else 0 end`,
		shortIn, shortCached, shortRead, shortCreate,
		shortOut,
		shortCached,
		shortRead,
		shortCreate,
		longIn, longCached, longRead, longCreate,
		longOut,
		longCached,
		longRead,
		longCreate,
	)
}
