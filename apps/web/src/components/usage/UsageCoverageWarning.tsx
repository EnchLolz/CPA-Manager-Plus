import { useCallback, useState } from 'react';
import type { TFunction } from 'i18next';
import { Button } from '@/components/ui/Button';
import type {
  MonitoringAnalyticsCoverage,
  MonitoringAnalyticsCoverageIncompleteDay,
} from '@/services/api/usageService';
import styles from './UsageCoverageWarning.module.scss';

export const USAGE_COVERAGE_WARNING_DISMISSED_KEY = 'usage.coverage_warning_dismissed';

interface UsageCoverageWarningProps {
  coverage?: MonitoringAnalyticsCoverage;
  t: TFunction;
  dismissible?: boolean;
  storageKey?: string;
  onDismiss?: () => void;
}

export function UsageCoverageWarning({
  coverage,
  t,
  dismissible = true,
  storageKey = USAGE_COVERAGE_WARNING_DISMISSED_KEY,
  onDismiss,
}: UsageCoverageWarningProps) {
  const [dismissed, setDismissed] = useState<boolean>(() => {
    if (!dismissible || typeof window === 'undefined') return false;
    try {
      return window.localStorage.getItem(storageKey) === 'true';
    } catch {
      return false;
    }
  });

  const handleDismiss = useCallback(() => {
    setDismissed(true);
    if (typeof window !== 'undefined') {
      try {
        window.localStorage.setItem(storageKey, 'true');
      } catch (error) {
        console.error(`Error setting localStorage key "${storageKey}":`, error);
      }
    }
    onDismiss?.();
  }, [storageKey, onDismiss]);

  const currentDeleted = coverage?.raw_deleted_event_count ?? 0;
  const comparisonDeleted = coverage?.comparison_raw_deleted_event_count ?? 0;
  const auxiliaryRanges = (coverage?.auxiliary_ranges ?? []).filter(
    (range) => range.raw_deleted_event_count > 0
  );
  const auxiliaryDeleted = auxiliaryRanges.reduce(
    (total, range) => total + range.raw_deleted_event_count,
    0
  );
  const primaryIncompleteDays = coverage?.incomplete_days ?? [];
  const primaryIncomplete = Boolean(coverage?.incomplete) || primaryIncompleteDays.length > 0;
  const comparisonIncompleteDays = coverage?.comparison_incomplete_days ?? [];
  const comparisonIncomplete =
    Boolean(coverage?.comparison_incomplete) || comparisonIncompleteDays.length > 0;
  const auxiliaryIncompleteRanges = (coverage?.auxiliary_ranges ?? []).filter(
    (range) => Boolean(range.incomplete) || (range.incomplete_days?.length ?? 0) > 0
  );
  const hasIncompleteDays =
    primaryIncomplete || comparisonIncomplete || auxiliaryIncompleteRanges.length > 0;
  const pricingUnavailable = Boolean(coverage?.pricing_unavailable);
  const comparisonPricingUnavailable = Boolean(coverage?.comparison_pricing_unavailable);
  const showDeletedBanner =
    !dismissed && Boolean(coverage) && currentDeleted + comparisonDeleted + auxiliaryDeleted > 0;
  const showIncompleteBanner = Boolean(coverage && hasIncompleteDays);
  const showPricingBanner = Boolean(
    coverage && (pricingUnavailable || comparisonPricingUnavailable)
  );
  if (!showDeletedBanner && !showIncompleteBanner && !showPricingBanner) {
    return null;
  }

  const hasLimitations = (coverage?.fidelity_limitations?.length ?? 0) > 0 || hasIncompleteDays;
  const deletedBanner =
    showDeletedBanner && coverage ? (
      <section
        className={styles.notice}
        role="status"
        aria-live="polite"
        data-coverage-mode={coverage.mode}
      >
        <div className={styles.body}>
          <strong>{t('monitoring.coverage_warning_title')}</strong>
          {currentDeleted > 0 ? (
            <span>{t('monitoring.coverage_warning_current', { deleted: currentDeleted })}</span>
          ) : null}
          {comparisonDeleted > 0 ? (
            <span>
              {t('monitoring.coverage_warning_comparison', { deleted: comparisonDeleted })}
            </span>
          ) : null}
          {auxiliaryRanges.map((range) => {
            const translationKey =
              range.scope === 'rolling_30m'
                ? 'monitoring.coverage_warning_rolling'
                : range.scope === 'drilldown_preview'
                  ? 'monitoring.coverage_warning_drilldown'
                  : 'monitoring.coverage_warning_auxiliary';
            return (
              <span key={`${range.scope}:${range.from_ms}:${range.to_ms}`}>
                {t(translationKey, { deleted: range.raw_deleted_event_count })}
              </span>
            );
          })}
          <span>
            {t(
              hasLimitations
                ? 'monitoring.coverage_warning_limited'
                : 'monitoring.coverage_warning_derived'
            )}
          </span>
        </div>
        {dismissible ? (
          <div className={styles.actions}>
            <Button
              type="button"
              size="sm"
              variant="ghost"
              className={styles.dismissButton}
              onClick={handleDismiss}
            >
              {t('monitoring.coverage_warning_dismiss', {
                defaultValue: '我知道了，不再显示',
              })}
            </Button>
          </div>
        ) : null}
      </section>
    ) : null;

  const primaryDiagnostic = pricingUnavailable
    ? buildPricingDiagnosticSummary(
        t,
        coverage?.pricing_degraded_reason,
        coverage?.pricing_degraded_detail,
        coverage?.pricing_affected_models,
        coverage?.pricing_affected_from_ms,
        coverage?.pricing_affected_to_ms
      )
    : '';
  const comparisonDiagnostic =
    comparisonPricingUnavailable && !pricingUnavailable
      ? buildPricingDiagnosticSummary(
          t,
          coverage?.comparison_degraded_reason,
          coverage?.comparison_degraded_detail,
          undefined,
          coverage?.comparison_affected_from_ms,
          coverage?.comparison_affected_to_ms
        )
      : '';

  const pricingBanner =
    showPricingBanner && coverage ? (
      <section
        className={styles.notice}
        role="status"
        aria-live="polite"
        data-coverage-mode={coverage.mode}
        data-pricing-degraded={pricingUnavailable ? 'true' : undefined}
        data-comparison-degraded={comparisonPricingUnavailable ? 'true' : undefined}
      >
        <div className={styles.body}>
          {pricingUnavailable ? (
            <>
              <strong>{t('monitoring.pricing_degraded_title')}</strong>
              <span>{t('monitoring.pricing_degraded_body')}</span>
              {primaryDiagnostic ? (
                <span>
                  {t('monitoring.pricing_degraded_diagnostic', { summary: primaryDiagnostic })}
                </span>
              ) : null}
            </>
          ) : null}
          {comparisonPricingUnavailable && !pricingUnavailable ? (
            <>
              <strong>{t('monitoring.comparison_degraded_title')}</strong>
              <span>{t('monitoring.comparison_degraded_body')}</span>
              {comparisonDiagnostic ? (
                <span>
                  {t('monitoring.pricing_degraded_diagnostic', {
                    summary: comparisonDiagnostic,
                  })}
                </span>
              ) : null}
            </>
          ) : null}
        </div>
      </section>
    ) : null;

  const primaryIncompleteSummary = primaryIncomplete
    ? formatIncompleteDaysSummary(primaryIncompleteDays)
    : '';
  const comparisonIncompleteSummary = comparisonIncomplete
    ? formatIncompleteDaysSummary(comparisonIncompleteDays)
    : '';
  const incompleteBanner =
    showIncompleteBanner && coverage ? (
      <section
        className={styles.notice}
        role="status"
        aria-live="polite"
        data-coverage-mode={coverage.mode}
        data-incomplete-days="true"
      >
        <div className={styles.body}>
          <strong>{t('monitoring.coverage_incomplete_title')}</strong>
          {primaryIncomplete ? (
            <>
              <span>{t('monitoring.coverage_incomplete_current')}</span>
              {primaryIncompleteSummary ? (
                <span>
                  {t('monitoring.coverage_incomplete_days', { days: primaryIncompleteSummary })}
                </span>
              ) : null}
            </>
          ) : null}
          {comparisonIncomplete ? (
            <>
              <span>{t('monitoring.coverage_incomplete_comparison')}</span>
              {comparisonIncompleteSummary ? (
                <span>
                  {t('monitoring.coverage_incomplete_days', { days: comparisonIncompleteSummary })}
                </span>
              ) : null}
            </>
          ) : null}
          {auxiliaryIncompleteRanges.map((range) => {
            const translationKey =
              range.scope === 'rolling_30m'
                ? 'monitoring.coverage_incomplete_rolling'
                : range.scope === 'drilldown_preview'
                  ? 'monitoring.coverage_incomplete_drilldown'
                  : 'monitoring.coverage_incomplete_auxiliary';
            const rangeDaysSummary = formatIncompleteDaysSummary(range.incomplete_days ?? []);
            return (
              <span key={`incomplete:${range.scope}:${range.from_ms}:${range.to_ms}`}>
                {t(translationKey)}
                {rangeDaysSummary
                  ? ` (${t('monitoring.coverage_incomplete_days', { days: rangeDaysSummary })})`
                  : ''}
              </span>
            );
          })}
          <span>{t('monitoring.coverage_incomplete_lower_bound')}</span>
        </div>
      </section>
    ) : null;

  const banners = [deletedBanner, incompleteBanner, pricingBanner].filter(Boolean);
  if (banners.length === 1) {
    return banners[0];
  }
  return (
    <>
      {deletedBanner}
      {incompleteBanner}
      {pricingBanner}
    </>
  );
}

const MAX_DIAGNOSTIC_DETAIL_LENGTH = 160;
const MAX_INCOMPLETE_DAYS_DISPLAY = 5;

function formatIncompleteDaysSummary(days: MonitoringAnalyticsCoverageIncompleteDay[]): string {
  const uniqueDays = Array.from(
    new Set(days.map((entry) => entry.day.trim()).filter(Boolean))
  ).sort();
  if (uniqueDays.length === 0) {
    return '';
  }
  if (uniqueDays.length <= MAX_INCOMPLETE_DAYS_DISPLAY) {
    return uniqueDays.join(', ');
  }
  const remaining = uniqueDays.length - MAX_INCOMPLETE_DAYS_DISPLAY;
  return `${uniqueDays.slice(0, MAX_INCOMPLETE_DAYS_DISPLAY).join(', ')} (+${remaining})`;
}

function truncateDiagnosticDetail(
  value: string,
  maxLength = MAX_DIAGNOSTIC_DETAIL_LENGTH
): string {
  const trimmed = value.trim();
  if (trimmed.length <= maxLength) {
    return trimmed;
  }
  return `${trimmed.slice(0, Math.max(0, maxLength - 1)).trimEnd()}…`;
}

function formatIsoMinute(value: number): string {
  if (!Number.isFinite(value)) {
    return '';
  }
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) {
    return '';
  }
  return `${date.toISOString().slice(0, 16)}Z`;
}

function formatDiagnosticWindow(fromMs?: number, toMs?: number): string {
  if (
    typeof fromMs !== 'number' ||
    typeof toMs !== 'number' ||
    !Number.isFinite(fromMs) ||
    !Number.isFinite(toMs) ||
    toMs <= fromMs
  ) {
    return '';
  }
  const fromLabel = formatIsoMinute(fromMs);
  const toLabel = formatIsoMinute(toMs);
  if (!fromLabel || !toLabel) {
    return '';
  }
  return `${fromLabel}..${toLabel}`;
}

function buildPricingDiagnosticSummary(
  t: TFunction,
  reason?: string,
  detail?: string,
  models?: string[],
  fromMs?: number,
  toMs?: number
): string {
  const parts: string[] = [];
  if (reason) {
    parts.push(
      t(`monitoring.pricing_degraded_reason_${reason}`, {
        defaultValue: reason,
      })
    );
  }
  const windowLabel = formatDiagnosticWindow(fromMs, toMs);
  if (windowLabel) {
    parts.push(windowLabel);
  }
  if (models && models.length > 0) {
    parts.push(truncateDiagnosticDetail(models.join(', ')));
  } else if (detail) {
    parts.push(truncateDiagnosticDetail(detail));
  }
  return parts.join(' · ');
}
