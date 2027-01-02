/**
 * QuotaWindowCard
 * 统一的“配额窗口卡片”——在凭证详情额度 Tab 中承载标准、模型和其他额度项。
 *
 * compact 变体仍供列表型调用方使用；drawer 变体按详情抽屉的三列额度方案渲染。
 */
import { useTranslation } from 'react-i18next';
import { InfoTooltip } from '@/components/ui/InfoTooltip';
import { getQuotaWindowHeading } from '../model/quotaWindowHeading';
import type { JSX } from 'react';
import {
  IconCalendar,
  IconCircleHelp,
  IconClock,
  IconDatabaseZap,
  IconDollarSign,
  IconModelCluster,
  IconShield,
  IconShieldCheck,
  IconSidebarQuota,
  IconTimer,
  IconTrendingUp,
  IconTriangleAlert,
  IconBinary,
  IconChartLine,
  IconCheck,
} from '@/components/ui/icons';
import {
  getAccountQuotaSemanticGroup,
  type AccountQuotaWindowKind,
} from '@/features/accounts/model/accountQuotaDisplayWindows';
import {
  isValidAccountingCycle,
  isValidAccountingPreviousPeriod,
  resolveAccountingPreviousUsageRange,
  type AccountQuotaBoundaryAccuracy,
} from '@/features/accounts/model/accountQuotaWindowDefinitions';
import type {
  AccountDetailQuotaWindow,
  AccountDetailWindowUsageSummary,
} from '@/features/accounts/model/accountDetailViewModel';
import { formatQuotaResetDisplay } from '@/features/accounts/model/accountsPagePresentation';
import { formatCompactNumber, formatUsd, UNAVAILABLE_COST_DISPLAY } from '@/utils/usage';
import { QuotaProgressBar } from './QuotaProgressBar';
import styles from './QuotaWindowCard.module.scss';

export type QuotaWindowCardMode = 'standard' | 'model' | 'other';

interface QuotaWindowCardProps {
  window: AccountDetailQuotaWindow;
  /** 详情抽屉中的额度分组；未传入时根据窗口类型兼容推断。 */
  mode?: QuotaWindowCardMode;
  /** 渲染风格：抽屉用 drawer（更紧凑），列表用 compact（单行）。 */
  variant?: 'drawer' | 'compact';
  locale?: string;
  nowMs?: number;
}

type MetricTone = 'blue' | 'green' | 'teal' | 'amber';

type WindowWarningReason =
  | 'scope_unknown'
  | 'boundary_incomplete'
  | 'scope_incomplete'
  | 'stale'
  | 'usage_unavailable'
  | null;

const QUOTA_PROGRESS_HIGH_THRESHOLD = 70;
const QUOTA_PROGRESS_MEDIUM_THRESHOLD = 30;

const formatPercent = (value: number | null | undefined, digits = 0): string => {
  if (typeof value !== 'number' || !Number.isFinite(value)) return '-';
  return `${value.toFixed(digits)}%`;
};

const formatOptionalCompactNumber = (value: number | null | undefined): string =>
  typeof value !== 'number' || !Number.isFinite(value) ? '-' : formatCompactNumber(value);

const formatMoney = (value: number | null | undefined): string => {
  if (typeof value !== 'number' || !Number.isFinite(value)) return '-';
  return formatUsd(value);
};

const formatRange = (
  fromMs: number | null | undefined,
  toMs: number | null | undefined,
  locale: string
): string => {
  if (!fromMs || !toMs || fromMs >= toMs) return '-';
  const formatter = new Intl.DateTimeFormat(locale, {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  });
  return `${formatter.format(fromMs)} — ${formatter.format(toMs)}`;
};

const isReliableBoundary = (accuracy: AccountQuotaBoundaryAccuracy | null | undefined) =>
  accuracy === 'exact' || accuracy === 'derived';

const hasLifecycleEvidence = (window: AccountDetailQuotaWindow): boolean =>
  (window.logicalWindowId !== undefined && window.logicalWindowId > 0) ||
  window.currentCycle != null ||
  window.previousCycle != null ||
  (window.availability !== undefined &&
    window.availability !== 'unknown' &&
    !isReliableBoundary(window.boundaryAccuracy));

const formatCurrentWindowRange = (
  window: AccountDetailQuotaWindow,
  usage: AccountDetailWindowUsageSummary | null | undefined,
  locale: string,
  unconfirmedLabel: string
): string => {
  if (window.snapshotUnavailable === true) {
    return unconfirmedLabel;
  }
  if (
    (window.windowMode === 'fixed' || window.windowMode === 'calendar') &&
    hasLifecycleEvidence(window) &&
    (!window.currentCycle ||
      window.currentCycle.state === 'provisional' ||
      !isReliableBoundary(window.currentCycle.boundaryAccuracy))
  ) {
    return unconfirmedLabel;
  }

  const cycleStartMs = window.accountingCycle?.complete
    ? window.accountingCycle.startMs
    : window.cycleStartMs;
  const cycleEndMs = window.accountingCycle?.endMs ?? window.cycleEndMs;
  if (
    (window.windowMode === 'fixed' || window.windowMode === 'calendar') &&
    typeof cycleStartMs === 'number' &&
    Number.isFinite(cycleStartMs) &&
    typeof cycleEndMs === 'number' &&
    Number.isFinite(cycleEndMs) &&
    cycleStartMs < cycleEndMs
  ) {
    return formatRange(cycleStartMs, cycleEndMs, locale);
  }
  return formatRange(usage?.fromMs, usage?.toMs, locale);
};

interface PreviousDisplayMeta {
  rangeMatchedUsage: AccountDetailWindowUsageSummary | null | undefined;
  rangeStartMs: number | null;
  rangeEndMs: number | null;
  scheduledStartMs: number | null;
  scheduledEndMs: number | null;
  endReason: string;
  refillCount: number;
}

const matchesRange = (
  startMs: number | null | undefined,
  endMs: number | null | undefined,
  targetStartMs: number,
  targetEndMs: number
): boolean => startMs === targetStartMs && endMs === targetEndMs;

const resolvePreviousDisplayMeta = (
  window: AccountDetailQuotaWindow,
  usage: AccountDetailWindowUsageSummary | null | undefined
): PreviousDisplayMeta => {
  if (window.windowMode === 'rolling') {
    return {
      rangeMatchedUsage: usage,
      rangeStartMs: usage?.fromMs ?? null,
      rangeEndMs: usage?.toMs ?? null,
      scheduledStartMs: null,
      scheduledEndMs: null,
      endReason: '',
      refillCount: 0,
    };
  }

  const accounting = window.accountingCycle;
  if (accounting === undefined) {
    const cycle = window.previousCycle;
    if (cycle?.endReason === 'early_reset' || cycle?.endReason === 'provider_reset') {
      return {
        rangeMatchedUsage: usage,
        rangeStartMs: usage?.fromMs ?? cycle.actualStartMs,
        rangeEndMs: usage?.toMs ?? cycle.actualEndMs,
        scheduledStartMs: cycle.scheduledStartMs ?? null,
        scheduledEndMs: cycle.scheduledEndMs ?? null,
        endReason: cycle.endReason,
        refillCount: 0,
      };
    }
    const hasPlannedRange =
      typeof cycle?.scheduledStartMs === 'number' &&
      typeof cycle?.scheduledEndMs === 'number' &&
      cycle.scheduledStartMs < cycle.scheduledEndMs;
    return {
      rangeMatchedUsage: usage,
      rangeStartMs: hasPlannedRange ? cycle!.scheduledStartMs : (usage?.fromMs ?? null),
      rangeEndMs: hasPlannedRange ? cycle!.scheduledEndMs : (usage?.toMs ?? null),
      scheduledStartMs: cycle?.scheduledStartMs ?? null,
      scheduledEndMs: cycle?.scheduledEndMs ?? null,
      endReason: cycle?.endReason ?? '',
      refillCount: 0,
    };
  }

  const accountingObj = isValidAccountingCycle(accounting) ? accounting : null;
  const resolved = resolveAccountingPreviousUsageRange(
    accounting,
    window.currentCycle,
    window.previousCycle
  );
  if (!resolved) {
    return {
      rangeMatchedUsage: null,
      rangeStartMs: null,
      rangeEndMs: null,
      scheduledStartMs: null,
      scheduledEndMs: null,
      endReason: '',
      refillCount: 0,
    };
  }

  const rangeMatchedUsage =
    usage && matchesRange(usage.fromMs, usage.toMs, resolved.fromMs, resolved.toMs) ? usage : null;
  const matchingPreviousPeriod =
    accountingObj &&
    isValidAccountingPreviousPeriod(accountingObj.previousPeriod, accountingObj.startMs) &&
    matchesRange(
      accountingObj.previousPeriod.startMs,
      accountingObj.previousPeriod.endMs,
      resolved.fromMs,
      resolved.toMs
    )
      ? accountingObj.previousPeriod
      : null;

  if (matchingPreviousPeriod) {
    return {
      rangeMatchedUsage,
      rangeStartMs: rangeMatchedUsage?.fromMs ?? matchingPreviousPeriod.startMs,
      rangeEndMs: rangeMatchedUsage?.toMs ?? matchingPreviousPeriod.endMs,
      scheduledStartMs: matchingPreviousPeriod.scheduledStartMs ?? null,
      scheduledEndMs: matchingPreviousPeriod.scheduledEndMs ?? null,
      endReason: matchingPreviousPeriod.endReason,
      refillCount: matchingPreviousPeriod.refillCount,
    };
  }

  if (resolved.source === 'history_only' && window.previousCycle) {
    return {
      rangeMatchedUsage,
      rangeStartMs: rangeMatchedUsage?.fromMs ?? window.previousCycle.actualStartMs,
      rangeEndMs: rangeMatchedUsage?.toMs ?? window.previousCycle.actualEndMs,
      scheduledStartMs: window.previousCycle.scheduledStartMs ?? null,
      scheduledEndMs: window.previousCycle.scheduledEndMs ?? null,
      endReason: window.previousCycle.endReason ?? '',
      refillCount: 0,
    };
  }

  const matchingPreviousCycle =
    !accountingObj?.refillCount &&
    window.previousCycle?.historyOnly !== true &&
    window.previousCycle &&
    matchesRange(
      window.previousCycle.actualStartMs,
      window.previousCycle.actualEndMs,
      resolved.fromMs,
      resolved.toMs
    )
      ? window.previousCycle
      : null;

  return {
    rangeMatchedUsage,
    rangeStartMs: rangeMatchedUsage?.fromMs ?? null,
    rangeEndMs: rangeMatchedUsage?.toMs ?? null,
    scheduledStartMs: matchingPreviousCycle?.scheduledStartMs ?? null,
    scheduledEndMs: matchingPreviousCycle?.scheduledEndMs ?? null,
    endReason: matchingPreviousCycle?.endReason ?? '',
    refillCount: 0,
  };
};

const formatObservedAt = (value: number, locale: string): string =>
  new Intl.DateTimeFormat(locale, {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  }).format(value);

const inferCardMode = (window: AccountDetailQuotaWindow): QuotaWindowCardMode => {
  return getAccountQuotaSemanticGroup(window);
};

const windowIconForKind = (
  kind: AccountQuotaWindowKind | undefined,
  mode: QuotaWindowCardMode
): JSX.Element => {
  if (mode === 'model') return <IconModelCluster size={18} />;

  switch (kind) {
    case 'five_hour':
      return <IconTimer size={18} />;
    case 'daily':
      return <IconClock size={18} />;
    case 'weekly':
    case 'monthly':
    case 'billing':
      return <IconCalendar size={18} />;
    case 'payg':
      return <IconDollarSign size={18} />;
    case 'product':
      return <IconModelCluster size={18} />;
    case 'summary':
      return <IconSidebarQuota size={18} />;
    case 'unknown':
    default:
      return <IconCircleHelp size={18} />;
  }
};

const metricIconClass = (tone: MetricTone): string => {
  switch (tone) {
    case 'blue':
      return `${styles.rowIcon} ${styles.rowIconBlue}`;
    case 'green':
      return `${styles.rowIcon} ${styles.rowIconGreen}`;
    case 'teal':
      return `${styles.rowIcon} ${styles.rowIconTeal}`;
    case 'amber':
      return `${styles.rowIcon} ${styles.rowIconAmber}`;
    default:
      return styles.rowIcon;
  }
};

interface MetricItemProps {
  icon: JSX.Element;
  tone: MetricTone;
  label: string;
  value: string;
}

const MetricItem = ({ icon, tone, label, value }: MetricItemProps): JSX.Element => (
  <div className={styles.compareItem}>
    <span className={metricIconClass(tone)} aria-hidden="true">
      {icon}
    </span>
    <span className={styles.metricLabel}>{label}</span>
    <strong className={styles.metricValue}>{value}</strong>
  </div>
);

interface UsageLabels {
  requests: string;
  tokens: string;
  cost: string;
  successRate: string;
}

const UsageMetricList = ({
  usage,
  labels,
}: {
  usage: AccountDetailWindowUsageSummary;
  labels: UsageLabels;
}): JSX.Element => (
  <div className={styles.compareList}>
    <MetricItem
      icon={<IconChartLine size={16} />}
      tone="blue"
      label={labels.requests}
      value={formatOptionalCompactNumber(usage.totalRequests)}
    />
    <MetricItem
      icon={<IconBinary size={16} />}
      tone="teal"
      label={labels.tokens}
      value={formatOptionalCompactNumber(usage.totalTokens)}
    />
    <MetricItem
      icon={<IconDollarSign size={16} />}
      tone="amber"
      label={labels.cost}
      value={
        usage.pricingUnavailable
          ? UNAVAILABLE_COST_DISPLAY
          : usage.pricingPartial
            ? `≈${formatMoney(usage.totalCost)}`
            : formatMoney(usage.totalCost)
      }
    />
    <MetricItem
      icon={<IconCheck size={16} />}
      tone="green"
      label={labels.successRate}
      value={formatPercent(usage.successRate, 2)}
    />
  </div>
);

const EmptyUsage = ({ message }: { message: string }): JSX.Element => (
  <div className={styles.emptyState}>{message}</div>
);

const QuotaProgress = ({
  percent,
  className,
}: {
  percent: number | null | undefined;
  className: string;
}): JSX.Element => (
  <div className={className} data-quota-progress="shared">
    <QuotaProgressBar
      percent={percent ?? null}
      highThreshold={QUOTA_PROGRESS_HIGH_THRESHOLD}
      mediumThreshold={QUOTA_PROGRESS_MEDIUM_THRESHOLD}
    />
  </div>
);

const UsageColumn = ({
  title,
  subtitle,
  plannedRange,
  period,
  usage,
  labels,
  emptyMessage,
  unavailableMessage,
  incompleteMessage,
}: {
  title: string;
  subtitle: string;
  plannedRange?: string;
  period: 'current' | 'previous';
  usage: AccountDetailWindowUsageSummary | null | undefined;
  labels: UsageLabels;
  emptyMessage: string;
  unavailableMessage?: string;
  incompleteMessage?: string;
}): JSX.Element => {
  const explicitEmpty = usage?.matched === false && usage.syncStatus === 'empty';
  const scopeIncomplete =
    period === 'previous' &&
    (usage?.scopeMatchStatus === 'partial' || usage?.scopeMatchStatus === 'unmatched');
  const columnMessage =
    usage?.matched === false && (usage.coverageIncomplete === true || scopeIncomplete)
      ? (incompleteMessage ?? unavailableMessage ?? emptyMessage)
      : explicitEmpty
        ? emptyMessage
        : (unavailableMessage ?? emptyMessage);
  return (
    <div className={styles.compareColumn} data-quota-usage-period={period}>
      <div className={styles.compareColumnTitle}>
        {title}
        {plannedRange && <InfoTooltip ariaLabel={plannedRange} content={plannedRange} />}
      </div>
      <div className={styles.compareColumnSubtitle}>{subtitle || '\u00a0'}</div>
      {usage?.matched ? (
        <UsageMetricList usage={usage} labels={labels} />
      ) : (
        <EmptyUsage message={columnMessage} />
      )}
    </div>
  );
};

const ForecastColumn = ({
  forecast,
  forecastState,
  title,
  subtitle,
  labels,
  unavailableMessage,
  emptyMessage,
}: {
  forecast: NonNullable<AccountDetailQuotaWindow['forecast']> | null | undefined;
  forecastState?: AccountDetailQuotaWindow['forecastState'];
  title: string;
  subtitle: string;
  labels: {
    requests: string;
    tokens: string;
    cost: string;
  };
  unavailableMessage: string;
  emptyMessage: string;
}): JSX.Element => (
  <div
    className={`${styles.compareColumn} ${styles.compareColumnPrediction}`}
    {...(forecast ? { 'data-quota-usage-forecast': 'true' } : {})}
    {...(forecastState ? { 'data-quota-forecast-state': forecastState } : {})}
  >
    <div className={styles.compareColumnTitle}>
      <IconTrendingUp size={18} />
      {title}
    </div>
    <div className={styles.compareColumnSubtitle}>{subtitle || '\u00a0'}</div>
    {forecast ? (
      <div className={styles.compareList}>
        <MetricItem
          icon={<IconChartLine size={16} />}
          tone="blue"
          label={labels.requests}
          value={formatOptionalCompactNumber(forecast.requests)}
        />
        <MetricItem
          icon={<IconBinary size={16} />}
          tone="teal"
          label={labels.tokens}
          value={formatOptionalCompactNumber(forecast.tokens)}
        />
        <MetricItem
          icon={<IconDollarSign size={16} />}
          tone="amber"
          label={labels.cost}
          value={
            forecast.costUnavailable
              ? UNAVAILABLE_COST_DISPLAY
              : formatMoney(forecast.cost)
          }
        />
        <div
          className={styles.forecastNotice}
          data-quota-forecast-success-rate="unavailable"
          role="note"
        >
          {unavailableMessage}
        </div>
      </div>
    ) : (
      <EmptyUsage message={emptyMessage} />
    )}
  </div>
);

export const QuotaWindowCard = ({
  window: q,
  mode,
  variant = 'drawer',
  locale,
  nowMs,
}: QuotaWindowCardProps): JSX.Element => {
  const { t, i18n } = useTranslation();
  const resolvedLocale = locale ?? i18n.language;
  const resolvedMode = mode ?? inferCardMode(q);
  const usage = q.currentUsage ?? q.usage;
  const previousUsage = q.previousUsage;
  const unconfirmedLifecycle =
    q.snapshotUnavailable !== true &&
    (q.windowMode === 'fixed' || q.windowMode === 'calendar') &&
    hasLifecycleEvidence(q) &&
    (!q.currentCycle ||
      q.currentCycle.state !== 'active' ||
      !isReliableBoundary(q.currentCycle.boundaryAccuracy));
  const resetTimestamp =
    !unconfirmedLifecycle && typeof q.resetAtMs === 'number' && Number.isFinite(q.resetAtMs)
      ? q.resetAtMs
      : null;
  const resetDisplay = formatQuotaResetDisplay(
    resetTimestamp,
    unconfirmedLifecycle ? '-' : q.resetLabel,
    resolvedLocale
  );
  const boundaryDisplay =
    q.windowMode === 'rolling' && resetTimestamp !== null
      ? t('accounts.detail_rolling_estimated_recovery', {
          defaultValue: '预计恢复：{{time}}',
          time: resetDisplay,
        })
      : resetDisplay;
  const { title } = getQuotaWindowHeading(q, t);
  const lifecycleUnavailable = q.availability === 'pending_absent' || q.availability === 'inactive';
  const expired =
    !lifecycleUnavailable &&
    (q.windowMode === 'fixed' || q.windowMode === 'calendar') &&
    resetTimestamp !== null &&
    nowMs != null &&
    resetTimestamp <= nowMs;
  const stale = (Boolean(q.stale) || expired) && !lifecycleUnavailable;
  const resetText = expired
    ? t('accounts.detail_quota_expired_at', { time: resetDisplay })
    : q.windowMode === 'rolling'
      ? boundaryDisplay
      : t('accounts.detail_quota_reset_at', { time: resetDisplay });
  const showDescriptionTip =
    q.source === 'antigravity' || (q.source === 'generic' && resolvedMode !== 'other');
  const compactTitle = [title, q.amountLabel, q.description].filter(Boolean).join(' · ');
  const usageLabels: UsageLabels = {
    requests: t('accounts.detail_usage_requests', {
      defaultValue: '请求数',
    }),
    tokens: t('accounts.detail_usage_tokens', { defaultValue: 'Token' }),
    cost: t('accounts.detail_usage_cost', { defaultValue: '预计花费' }),
    successRate: t('accounts.detail_success_rate'),
  };
  const forecastStateShortLabel =
    q.forecastState === 'recalibrating'
      ? t('accounts.quota_forecast_state_recalibrating')
      : q.forecastState === 'insufficient_evidence'
        ? t('accounts.quota_forecast_state_insufficient_evidence')
        : '';
  const forecastStateMessage =
    q.forecastState === 'recalibrating'
      ? t('accounts.detail_forecast_state_recalibrating')
      : q.forecastState === 'insufficient_evidence'
        ? t('accounts.detail_forecast_state_insufficient_evidence')
        : '';
  const forecastSubtitle =
    q.forecast?.basis === 'previous'
      ? t('accounts.detail_forecast_basis_previous', {
          defaultValue: '基于上个窗口实际值',
        })
      : q.forecast?.basis === 'quota'
        ? t('accounts.detail_forecast_basis_quota', {
            defaultValue: '基于 Provider 已用额度比例',
          })
        : q.forecast?.basis === 'segment_delta'
          ? t('accounts.detail_forecast_basis_segment')
          : !q.forecast && forecastStateShortLabel
            ? forecastStateShortLabel
            : '';
  const forecastEmptyMessage =
    forecastStateMessage ||
    t('accounts.detail_forecast_unavailable', {
      defaultValue: '暂无可用预测依据，暂不预测',
    });
  const forecastColumnTitle = t('accounts.detail_current_forecast', {
    defaultValue: '当前窗口预测',
  });
  const currentWindowBoundaryUnconfirmed = t(
    'accounts.detail_current_window_boundary_unconfirmed',
    { defaultValue: '周期边界尚未确认' }
  );
  const hasUsageScopeWarning = (item: AccountDetailWindowUsageSummary | null | undefined) =>
    item?.scopeMatchStatus === 'partial' || item?.scopeMatchStatus === 'unmatched';
  const accounting = q.accountingCycle;
  const previousMeta = resolvePreviousDisplayMeta(q, previousUsage);
  const displayedPreviousUsage = previousMeta.rangeMatchedUsage;
  const hasScopeWarning =
    q.modelScope?.complete === false ||
    hasUsageScopeWarning(usage) ||
    hasUsageScopeWarning(displayedPreviousUsage);
  const unmatchedScopeRequests = [usage, displayedPreviousUsage].reduce(
    (total, item) => (hasUsageScopeWarning(item) ? total + (item?.unmatchedRequests ?? 0) : total),
    0
  );
  const hasInterval =
    q.windowMode === 'fixed' || q.windowMode === 'calendar' || q.windowMode === 'rolling';
  const hasStats =
    q.modelScope?.complete !== false &&
    Boolean(usage?.matched || displayedPreviousUsage?.matched || (!stale && q.forecast));
  const currentConfirmed =
    usage?.matched ||
    (usage?.matched === false && usage.syncStatus === 'empty' && !hasUsageScopeWarning(usage));
  const reopened = q.availability === 'active' && (q.activationGeneration ?? 0) > 1;
  const previousEndReason = previousMeta.endReason;
  const hasEarlyReset = previousEndReason === 'early_reset';
  const hasProviderReset = previousEndReason === 'provider_reset';
  const hasLifecycleNotice = lifecycleUnavailable || reopened || hasEarlyReset || hasProviderReset;
  const empty =
    hasInterval &&
    !stale &&
    !lifecycleUnavailable &&
    !hasScopeWarning &&
    !hasStats &&
    usage?.syncStatus === 'empty' &&
    usage?.coverageIncomplete !== true &&
    (!displayedPreviousUsage ||
      (displayedPreviousUsage.syncStatus === 'empty' &&
        displayedPreviousUsage.coverageIncomplete !== true));
  const warningReason = (): WindowWarningReason => {
    if (resolvedMode === 'other' || lifecycleUnavailable || empty) return null;
    if (q.modelScope?.complete === false) return 'scope_unknown';
    if (!hasInterval) return 'boundary_incomplete';
    if (hasScopeWarning && (!hasStats || !currentConfirmed)) return 'scope_incomplete';
    if (stale) return 'stale';
    if (!hasStats || !currentConfirmed) return 'usage_unavailable';
    return null;
  };
  const reason = warningReason();
  const showStaleSourceMeta = stale && reason !== 'stale';
  const showScopeSourceMeta =
    hasScopeWarning && reason !== 'scope_unknown' && reason !== 'scope_incomplete';
  const hasSourceWarnings = showStaleSourceMeta || hasLifecycleNotice || showScopeSourceMeta;

  if (variant === 'compact') {
    return (
      <div className={styles.compactCard} title={compactTitle || q.label}>
        <span className={styles.compactLabel}>{title}</span>
        <QuotaProgress className={styles.compactBar} percent={q.remainingPercent} />
        <span className={styles.compactValue}>{formatPercent(q.remainingPercent)}</span>
        <span className={styles.compactReset}>{q.amountLabel ?? boundaryDisplay}</span>
      </div>
    );
  }

  const sourceMetaWarnings = hasSourceWarnings ? (
    <div className={styles.sourceMetaWarnings} data-quota-source-warnings="true">
      {showStaleSourceMeta ? (
        <span className={styles.sourceMetaWarn}>
          <IconTriangleAlert size={12} />
          {t('accounts.detail_quota_snapshot_stale')}
        </span>
      ) : null}
      {q.availability === 'pending_absent' ? (
        <span className={styles.sourceMetaWarn} data-quota-lifecycle-notice="pending_absent">
          <IconTriangleAlert size={12} />
          {t('accounts.detail_quota_window_pending_absent')}
        </span>
      ) : null}
      {q.availability === 'inactive' ? (
        <span className={styles.sourceMetaWarn} data-quota-lifecycle-notice="inactive">
          <IconTriangleAlert size={12} />
          {t('accounts.detail_quota_window_inactive')}
        </span>
      ) : null}
      {reopened ? (
        <span className={styles.sourceMetaWarn} data-quota-lifecycle-notice="reopened">
          <IconCircleHelp size={12} />
          {t('accounts.detail_quota_window_reopened', {
            generation: q.activationGeneration,
          })}
        </span>
      ) : null}
      {hasEarlyReset ? (
        <span className={styles.sourceMetaWarn} data-quota-lifecycle-notice="early_reset">
          <IconTriangleAlert size={12} />
          {t('accounts.detail_quota_window_early_reset')}
        </span>
      ) : null}
      {hasProviderReset ? (
        <span className={styles.sourceMetaWarn} data-quota-lifecycle-notice="provider_reset">
          <IconTriangleAlert size={12} />
          {t('accounts.detail_quota_window_provider_reset')}
        </span>
      ) : null}
      {showScopeSourceMeta && q.modelScope?.complete === false ? (
        <span className={styles.sourceMetaWarn}>
          <IconCircleHelp size={12} />
          {t('accounts.detail_scope_unknown')}
        </span>
      ) : null}
      {showScopeSourceMeta &&
      (hasUsageScopeWarning(usage) || hasUsageScopeWarning(displayedPreviousUsage)) ? (
        <span className={styles.sourceMetaWarn}>
          <IconCircleHelp size={12} />
          {t('accounts.detail_scope_incomplete', {
            defaultValue: '模型范围用量可能不完整',
            count: unmatchedScopeRequests,
          })}
        </span>
      ) : null}
    </div>
  ) : null;

  const incomplete = accounting?.complete === false || usage?.coverageIncomplete === true;
  const previousIncomplete =
    displayedPreviousUsage?.coverageIncomplete === true &&
    (displayedPreviousUsage.matched || (!stale && !hasStats));
  const showForecast = !stale && Boolean(q.forecast);
  const sourceMeta = (
    <div className={styles.sourceMeta}>
      {accounting?.refillCount ||
      previousMeta.refillCount ||
      incomplete ||
      previousIncomplete ||
      (showForecast && (q.forecastRemaining || q.forecastObservedAtMs)) ? (
        <div className={styles.meta} data-quota-accounting="true">
          {incomplete ? (
            <span>{t('accounts.detail_forecast_incomplete')}</span>
          ) : accounting?.refillCount ? (
            <span>
              {t('accounts.detail_quota_refill_count', { refills: accounting.refillCount })}
            </span>
          ) : null}
          {accounting?.lastRefillAtMs ? (
            <span>
              {t('accounts.detail_quota_refill_time', {
                time: formatObservedAt(accounting.lastRefillAtMs, resolvedLocale),
              })}
            </span>
          ) : null}
          {previousIncomplete ? (
            <span>{t('accounts.detail_quota_previous_incomplete')}</span>
          ) : null}
          {previousMeta.refillCount ? (
            <span>
              {t('accounts.detail_quota_previous_refill_count', {
                refills: previousMeta.refillCount,
              })}
            </span>
          ) : null}
          {showForecast && q.forecastRemaining ? (
            <span className={styles.amountLabel}>
              {t('accounts.detail_forecast_remaining', {
                cost: q.forecastRemaining.costUnavailable
                  ? UNAVAILABLE_COST_DISPLAY
                  : formatMoney(q.forecastRemaining.cost),
                tokens: formatCompactNumber(q.forecastRemaining.tokens),
                requests: formatCompactNumber(q.forecastRemaining.requests),
              })}
            </span>
          ) : null}
          {showForecast && q.forecastObservedAtMs ? (
            <span>
              {t('accounts.detail_forecast_observed', {
                time: formatObservedAt(q.forecastObservedAtMs, resolvedLocale),
              })}
            </span>
          ) : null}
        </div>
      ) : null}
      <div className={styles.sourceMetaMain}>
        <span className={styles.sourceMetaItem}>
          <IconDatabaseZap size={14} />
          {t(`accounts.quota_observation_source_${q.observationSource ?? 'api_query'}`, {
            defaultValue: q.observationSource ?? 'api_query',
          })}
        </span>
        <span className={styles.sourceMetaItem}>
          <IconClock size={13} />
          {q.observedAtMs !== null && q.observedAtMs !== undefined
            ? formatObservedAt(q.observedAtMs, resolvedLocale)
            : '-'}
        </span>
        <span className={styles.sourceMetaSyncLabel}>
          {t('accounts.detail_quota_latest_observation_time', {
            defaultValue: 'Most recent observation',
          })}
        </span>
        <span className={styles.sourceMetaItem}>
          {isReliableBoundary(q.boundaryAccuracy) ? (
            <IconShieldCheck size={13} />
          ) : (
            <IconShield size={13} />
          )}
          {t(`accounts.quota_boundary_${q.boundaryAccuracy ?? 'unknown'}`, {
            defaultValue: q.boundaryAccuracy ?? 'unknown',
          })}
        </span>
        {q.relationshipKind === 'concurrent_subwindow' && q.containerProviderWindowId ? (
          <span className={styles.sourceMetaItem} data-quota-window-relationship="subwindow">
            <IconTimer size={13} />
            {t('accounts.detail_quota_window_subwindow', {
              container: q.containerProviderWindowId,
            })}
          </span>
        ) : null}
      </div>
      {sourceMetaWarnings}
    </div>
  );

  const warningTitle = (() => {
    switch (reason) {
      case 'scope_unknown':
        return t('accounts.detail_scope_unknown');
      case 'boundary_incomplete':
        return t('accounts.detail_window_boundary_incomplete');
      case 'scope_incomplete':
        return t('accounts.detail_scope_incomplete', {
          defaultValue: '模型范围用量可能不完整',
          count: unmatchedScopeRequests,
        });
      case 'stale':
        return t('accounts.detail_quota_snapshot_stale');
      case 'usage_unavailable':
        return t('accounts.detail_model_window_usage_unavailable');
      case null:
      default:
        return '';
    }
  })();
  const warningDescription =
    reason === 'usage_unavailable'
      ? t('accounts.detail_model_window_usage_unavailable_desc')
      : null;
  const warning =
    reason !== null ? (
      <div
        className={styles.modelWarning}
        data-quota-model-warning={resolvedMode === 'model' ? 'true' : undefined}
        data-quota-window-warning-reason={reason}
        role="alert"
      >
        <span className={styles.warningIcon} aria-hidden="true">
          <IconTriangleAlert size={13} />
        </span>
        <div>
          <strong>{warningTitle}</strong>
          {warningDescription ? <p>{warningDescription}</p> : null}
        </div>
      </div>
    ) : null;
  const emptyUsage = empty ? (
    <div className={styles.modelEmptyUsage} data-quota-window-empty="true">
      {t('accounts.detail_model_window_empty_usage')}
      {forecastStateShortLabel && <span> · {forecastStateShortLabel}</span>}
    </div>
  ) : null;

  const isMetricOnly = q.remainingPercent === null && Boolean(q.amountLabel?.trim());

  const header = (
    <div className={styles.header}>
      <div className={styles.headerMain}>
        <span
          className={styles.windowIcon}
          data-quota-window-icon={resolvedMode === 'model' ? 'model' : (q.kind ?? 'unknown')}
        >
          {windowIconForKind(q.kind, resolvedMode)}
        </span>
        <div className={styles.headerLabel}>
          <div className={styles.titleRow}>
            <strong className={styles.titleLabel} title={title}>
              {title}
            </strong>
            {showDescriptionTip && q.description && (
              <InfoTooltip
                ariaLabel={t('accounts.detail_quota_info', { title })}
                content={
                  <>
                    {t('accounts.detail_quota_observed_note')}
                    <br />
                    {q.description}
                  </>
                }
              />
            )}
            {resetDisplay !== '-' && <span className={styles.resetBadge}>{resetText}</span>}
          </div>
          {!showDescriptionTip && q.description ? (
            <span className={styles.subtitle} title={q.description}>
              {q.description}
            </span>
          ) : null}
        </div>
      </div>
      <div className={styles.headerAside}>
        {isMetricOnly ? (
          <div className={styles.remaining} data-quota-metric-value="true">
            <strong>{q.amountLabel}</strong>
          </div>
        ) : (
          <div className={styles.remaining}>
            <span>
              {stale
                ? t('accounts.detail_quota_last_remaining')
                : t('accounts.detail_quota_remaining_label')}
            </span>
            <strong>{formatPercent(q.remainingPercent)}</strong>
          </div>
        )}
      </div>
    </div>
  );

  const progress = <QuotaProgress className={styles.bar} percent={q.remainingPercent} />;

  if (resolvedMode === 'other') {
    return (
      <div
        className={`${styles.card} ${styles.otherCard}`}
        data-quota-window-mode={q.windowMode ?? 'unknown'}
        data-quota-stale={stale || undefined}
        data-quota-window-availability={q.availability ?? 'unknown'}
        data-quota-card-mode="other"
        data-quota-metric-only={isMetricOnly ? 'true' : undefined}
      >
        {header}
        {isMetricOnly ? null : progress}
        {isMetricOnly ? null : (
          <div className={styles.meta}>
            {q.amountLabel ? <span className={styles.amountLabel}>{q.amountLabel}</span> : null}
            <span>
              {t('accounts.detail_used')}: {formatPercent(q.usedPercent)}
            </span>
            {q.windowMode === 'unknown' ? (
              <span className={styles.metaEmpty}>
                {t('accounts.detail_window_boundary_incomplete')}
              </span>
            ) : null}
          </div>
        )}
        {sourceMeta}
      </div>
    );
  }

  const previousRange = formatRange(
    previousMeta.rangeStartMs,
    previousMeta.rangeEndMs,
    resolvedLocale
  );
  const scheduledRange = formatRange(
    previousMeta.scheduledStartMs,
    previousMeta.scheduledEndMs,
    resolvedLocale
  );
  const plannedRange =
    (hasEarlyReset || hasProviderReset) &&
    scheduledRange !== '-' &&
    scheduledRange !== previousRange
      ? t('accounts.detail_quota_planned_range', { range: scheduledRange })
      : undefined;
  const columnMessages = {
    labels: usageLabels,
    emptyMessage: t('accounts.detail_model_window_empty_usage'),
    unavailableMessage: t('accounts.detail_model_window_usage_unavailable'),
  };
  const comparison =
    hasInterval && hasStats ? (
      <div
        className={styles.compareColumns}
        data-quota-model-comparison={resolvedMode === 'model' ? 'true' : undefined}
        data-quota-standard-comparison={resolvedMode === 'standard' ? 'true' : undefined}
      >
        {(!stale || displayedPreviousUsage?.matched) && (
          <UsageColumn
            {...columnMessages}
            incompleteMessage={
              displayedPreviousUsage?.coverageIncomplete !== true &&
              hasUsageScopeWarning(displayedPreviousUsage)
                ? t('accounts.detail_scope_incomplete', {
                    count: displayedPreviousUsage?.unmatchedRequests ?? 0,
                  })
                : t('accounts.detail_quota_previous_incomplete')
            }
            title={
              q.previousPeriod === 'previous_equal_range'
                ? t('accounts.detail_previous_equal_range')
                : t('accounts.detail_previous_usage')
            }
            subtitle={previousRange}
            plannedRange={plannedRange}
            period="previous"
            usage={displayedPreviousUsage}
          />
        )}
        {(!stale || usage?.matched) && (
          <UsageColumn
            {...columnMessages}
            incompleteMessage={t('accounts.detail_forecast_incomplete')}
            title={
              stale ? t('accounts.detail_quota_observed_usage') : t('accounts.detail_current_used')
            }
            subtitle={formatCurrentWindowRange(
              q,
              usage,
              resolvedLocale,
              currentWindowBoundaryUnconfirmed
            )}
            period="current"
            usage={usage}
          />
        )}
        {!stale && (
          <ForecastColumn
            forecast={q.forecast}
            forecastState={q.forecastState}
            title={forecastColumnTitle}
            subtitle={forecastSubtitle}
            labels={{
              requests: t('accounts.detail_forecast_requests'),
              tokens: t('accounts.detail_forecast_tokens'),
              cost: t('accounts.detail_forecast_cost'),
            }}
            unavailableMessage={t('accounts.detail_forecast_success_rate_unavailable')}
            emptyMessage={forecastEmptyMessage}
          />
        )}
      </div>
    ) : null;
  return (
    <div
      className={styles.card}
      data-quota-window-mode={q.windowMode ?? 'unknown'}
      data-quota-window-availability={q.availability ?? 'unknown'}
      data-quota-card-mode={resolvedMode}
      data-quota-stale={stale || undefined}
    >
      {header}
      {progress}
      {warning}
      {emptyUsage}
      {stale && comparison ? (
        <details className={styles.history}>
          <summary>{t('accounts.detail_quota_history')}</summary>
          {comparison}
        </details>
      ) : (
        comparison
      )}
      {sourceMeta}
    </div>
  );
};
