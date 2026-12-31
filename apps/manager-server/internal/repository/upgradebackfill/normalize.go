package upgradebackfill

import (
	"database/sql"
	"strings"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

// UsageEventNormalizationInput holds the mutable fields of a v1 usage_events row
// normalized inline during deferred hot copy-in and background cold backfill so
// both paths produce identical rev-3 cache accounting, service tiers, and
// derived response header metadata.
type UsageEventNormalizationInput struct {
	TimestampMS          int64
	Provider             sql.NullString
	ExecutorType         sql.NullString
	Model                string
	AuthType             sql.NullString
	AuthProviderSnapshot sql.NullString
	RequestedModel       sql.NullString
	ResolvedModel        sql.NullString
	ServiceTier          sql.NullString
	RequestServiceTier   sql.NullString
	ResponseServiceTier  sql.NullString
	CacheInputMode       sql.NullString
	InputTokens          int64
	OutputTokens         int64
	ReasoningTokens      int64
	CachedTokens         int64
	CacheTokens          int64
	CacheReadTokens      int64
	CacheCreationTokens  int64
	TotalTokens          int64
	RawJSON              sql.NullString

	NormalizedUncachedInputTokens sql.NullInt64
	NormalizedTotalInputTokens    sql.NullInt64
	NormalizedCacheReadTokens     sql.NullInt64
	NormalizedCacheCreationTokens sql.NullInt64

	ResponseMetadataJSON   sql.NullString
	HeaderQuotaRecoverAtMS sql.NullInt64
	HeaderQuotaUsedPercent sql.NullFloat64
	HeaderQuotaPlanType    sql.NullString
	HeaderErrorKind        sql.NullString
	HeaderErrorCode        sql.NullString
	HeaderTraceID          sql.NullString
}

// NormalizeUsageEventFields applies canonical rev-3 cache accounting,
// effective service tier normalization, and response header metadata derivation
// in place.
func NormalizeUsageEventFields(row *UsageEventNormalizationInput) {
	if row == nil {
		return
	}
	accounting, totalTokens := normalizeUsageEventTokenAccounting(row)
	if accounting.Mode != "" {
		row.CacheInputMode = sql.NullString{String: accounting.Mode, Valid: true}
	} else {
		row.CacheInputMode = sql.NullString{}
	}
	row.NormalizedUncachedInputTokens = sql.NullInt64{Int64: accounting.UncachedInputTokens, Valid: true}
	row.NormalizedTotalInputTokens = sql.NullInt64{Int64: accounting.TotalInputTokens, Valid: true}
	row.NormalizedCacheReadTokens = sql.NullInt64{Int64: accounting.CacheReadTokens, Valid: true}
	row.NormalizedCacheCreationTokens = sql.NullInt64{Int64: accounting.CacheCreationTokens, Valid: true}
	row.TotalTokens = totalTokens
	rawJSON := row.RawJSON.String
	if !row.RequestServiceTier.Valid || strings.TrimSpace(row.RequestServiceTier.String) == "" {
		row.RequestServiceTier = row.ServiceTier
	}
	effectiveTier := usage.EffectiveServiceTier(usage.CacheInputContext{
		ExecutorType:     row.ExecutorType.String,
		Provider:         row.Provider.String,
		ProviderSnapshot: row.AuthProviderSnapshot.String,
		AuthType:         row.AuthType.String,
	}, row.RequestServiceTier.String, row.ServiceTier.String, row.ResponseServiceTier.String)
	if effectiveTier != "" {
		row.ServiceTier = sql.NullString{String: effectiveTier, Valid: true}
	}

	mergedMeta := usage.MergeResponseHeaderMetadata(
		usage.ResponseHeaderMetadataFromJSON(row.ResponseMetadataJSON.String),
		usage.ParseResponseHeaderMetadataFromRawJSON(rawJSON, time.UnixMilli(row.TimestampMS)),
	)
	derivedMeta := usage.DeriveResponseHeaderMetadata(mergedMeta)
	if derivedMeta.MetadataJSON != "" {
		row.ResponseMetadataJSON = sql.NullString{String: derivedMeta.MetadataJSON, Valid: true}
		if derivedMeta.QuotaRecoverAtMS > 0 {
			row.HeaderQuotaRecoverAtMS = sql.NullInt64{Int64: derivedMeta.QuotaRecoverAtMS, Valid: true}
		} else {
			row.HeaderQuotaRecoverAtMS = sql.NullInt64{}
		}
		if derivedMeta.QuotaUsedPercent != nil {
			row.HeaderQuotaUsedPercent = sql.NullFloat64{Float64: *derivedMeta.QuotaUsedPercent, Valid: true}
		} else {
			row.HeaderQuotaUsedPercent = sql.NullFloat64{}
		}
		row.HeaderQuotaPlanType = nullableNonEmptyString(derivedMeta.QuotaPlanType)
		row.HeaderErrorKind = nullableNonEmptyString(derivedMeta.ErrorKind)
		row.HeaderErrorCode = nullableNonEmptyString(derivedMeta.ErrorCode)
		row.HeaderTraceID = nullableNonEmptyString(derivedMeta.TraceID)
	} else if strings.TrimSpace(row.ResponseMetadataJSON.String) == "" && strings.TrimSpace(rawJSON) != "" {
		row.ResponseMetadataJSON = sql.NullString{String: "{}", Valid: true}
	}
}

// NormalizedTotalTokens computes the canonical post-normalization total_tokens
// for a legacy usage_events row without parsing response-header metadata or
// mutating row. Used by hot-window reconciliation and cold-day summary checks
// so verification matches NormalizeUsageEventFields with minimal overhead.
func NormalizedTotalTokens(row *UsageEventNormalizationInput) int64 {
	if row == nil {
		return 0
	}
	_, totalTokens := normalizeUsageEventTokenAccounting(row)
	return totalTokens
}

func normalizeUsageEventTokenAccounting(row *UsageEventNormalizationInput) (usage.CacheAccounting, int64) {
	prevStoredMode := row.CacheInputMode.String
	prevNormalizedTotalInput := row.NormalizedTotalInputTokens
	rawJSON := row.RawJSON.String
	rawHints := usage.RawCacheAccountingHintsFromJSON(rawJSON)
	explicitMode := rawHints.ExplicitMode
	if explicitMode == "" && strings.TrimSpace(rawJSON) == "" {
		candidate := strings.ToLower(strings.TrimSpace(row.CacheInputMode.String))
		if candidate == usage.CacheInputModeIncluded ||
			candidate == usage.CacheInputModeSeparate ||
			candidate == usage.CacheInputModeReadIncludedCreationSeparate {
			explicitMode = candidate
		}
	}
	accountingCtx := usage.CacheInputContext{
		ExplicitMode:     explicitMode,
		ExecutorType:     row.ExecutorType.String,
		Provider:         row.Provider.String,
		ProviderSnapshot: row.AuthProviderSnapshot.String,
		AuthType:         row.AuthType.String,
		ResolvedModel:    row.ResolvedModel.String,
		RequestedModel:   row.RequestedModel.String,
		DisplayModel:     row.Model,
	}
	accounting := usage.NormalizeCacheAccountingWithRawJSON(
		accountingCtx,
		rawJSON,
		row.InputTokens,
		row.OutputTokens,
		row.ReasoningTokens,
		row.TotalTokens,
		row.CachedTokens,
		row.CacheTokens,
		row.CacheReadTokens,
		row.CacheCreationTokens,
	)
	totalTokens := correctedBackfillDerivedTotal(
		row,
		prevStoredMode,
		prevNormalizedTotalInput,
		accountingCtx,
		rawHints,
		accounting,
	)
	return accounting, totalTokens
}

func correctedBackfillDerivedTotal(
	row *UsageEventNormalizationInput,
	prevStoredMode string,
	prevNormalizedTotalInput sql.NullInt64,
	context usage.CacheInputContext,
	hints usage.RawCacheAccountingHints,
	accounting usage.CacheAccounting,
) int64 {
	if !hints.ValidPayload {
		return row.TotalTokens
	}
	if row.TotalTokens <= 0 {
		if hints.HasExplicitTotal && hints.ExplicitTotal > 0 {
			return hints.ExplicitTotal
		}
		derived := accounting.TotalInputTokens + max(row.OutputTokens, int64(0))
		if usage.ReasoningTokensSeparateFromOutput(context) {
			derived += max(row.ReasoningTokens, int64(0))
		}
		return derived
	}
	if hints.HasExplicitTotal {
		return row.TotalTokens
	}
	matchesOldDerived := false
	if prevNormalizedTotalInput.Valid {
		oldDerivedIncluded := prevNormalizedTotalInput.Int64 + max(row.OutputTokens, int64(0))
		oldDerivedSeparate := oldDerivedIncluded + max(row.ReasoningTokens, int64(0))
		matchesOldDerived = row.TotalTokens == oldDerivedIncluded || row.TotalTokens == oldDerivedSeparate
	} else {
		oldTotalInput := usage.NormalizeCacheAccounting(
			usage.CacheInputContext{ExplicitMode: prevStoredMode},
			row.InputTokens,
			row.CachedTokens,
			row.CacheTokens,
			row.CacheReadTokens,
			row.CacheCreationTokens,
		).TotalInputTokens
		oldDerivedIncluded := oldTotalInput + max(row.OutputTokens, int64(0))
		oldDerivedSeparate := oldDerivedIncluded + max(row.ReasoningTokens, int64(0))
		rawDerivedIncluded := max(row.InputTokens, int64(0)) + max(row.OutputTokens, int64(0))
		rawDerivedSeparate := rawDerivedIncluded + max(row.ReasoningTokens, int64(0))
		matchesOldDerived = row.TotalTokens == oldDerivedIncluded ||
			row.TotalTokens == oldDerivedSeparate ||
			row.TotalTokens == rawDerivedIncluded ||
			row.TotalTokens == rawDerivedSeparate
	}
	if !matchesOldDerived {
		return row.TotalTokens
	}
	newDerived := accounting.TotalInputTokens + max(row.OutputTokens, int64(0))
	if usage.ReasoningTokensSeparateFromOutput(context) {
		newDerived += max(row.ReasoningTokens, int64(0))
	}
	return newDerived
}

func nullableNonEmptyString(value string) sql.NullString {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: trimmed, Valid: true}
}
