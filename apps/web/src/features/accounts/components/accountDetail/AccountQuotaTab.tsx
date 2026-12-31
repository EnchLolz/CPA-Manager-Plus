import { useId, useState } from 'react';
import { useTranslation } from 'react-i18next';
import type { JSX, ReactNode } from 'react';
import type { ClaudeResetStatus } from '@/types';
import { getClaudeResetsRemaining, listClaudeResetGrants } from '@/utils/quota/claudeReset';
import { Button } from '@/components/ui/Button';
import { ErrorActionLink } from '@/components/common/ErrorActionLink';
import {
  DrawerEmptyBox,
  DrawerNotice,
  DrawerSectionCard,
} from '@/components/common/WorkspaceDrawer';
import {
  IconBinary,
  IconChartLine,
  IconCheck,
  IconDatabaseZap,
  IconDollarSign,
  IconModelCluster,
  IconRefreshCw,
} from '@/components/ui/icons';
import type { AccountDetailViewModel } from '@/features/accounts/model/accountDetailViewModel';
import {
  formatPercent,
  formatQuotaResetTimestamp,
  getQuotaResetRemainingDays,
} from '@/features/accounts/model/accountsPagePresentation';
import {
  getAccountQuotaSemanticGroup,
} from '@/features/accounts/model/accountQuotaDisplayWindows';
import { CLAUDE_COOLDOWN_OWNER } from '@/features/accounts/model/claudeCooldownSync';
import { useInterval } from '@/hooks/useInterval';
import { formatCompactNumber, formatUsd } from '@/utils/usage';
import { QuotaWindowCard } from '../QuotaWindowCard';
import { getQuotaWindowHeading } from '../../model/quotaWindowHeading';
import styles from '@/features/accounts/AccountsPage.module.scss';
import claudeResetStyles from '../ClaudeQuotaReset.module.scss';

type MetricTone = 'blue' | 'green' | 'teal' | 'amber';

interface MetricCellProps {
  icon: JSX.Element;
  tone: MetricTone;
  label: string;
  value: string;
  valueTitle?: string;
}

const metricIconClass = (tone: MetricTone): string => {
  switch (tone) {
    case 'blue':
      return `${styles.metricIcon} ${styles.metricIconBlue}`;
    case 'green':
      return `${styles.metricIcon} ${styles.metricIconGreen}`;
    case 'teal':
      return `${styles.metricIcon} ${styles.metricIconTeal}`;
    case 'amber':
      return `${styles.metricIcon} ${styles.metricIconAmber}`;
    default:
      return styles.metricIcon;
  }
};

const metricCardClass = (tone: MetricTone): string => {
  switch (tone) {
    case 'blue':
      return styles.quotaSummaryMetricBlue;
    case 'green':
      return styles.quotaSummaryMetricGreen;
    case 'teal':
      return styles.quotaSummaryMetricTeal;
    case 'amber':
      return styles.quotaSummaryMetricAmber;
    default:
      return '';
  }
};

const MetricCell = ({ icon, tone, label, value, valueTitle }: MetricCellProps): JSX.Element => {
  const tooltipId = useId();
  const hasValueTooltip = valueTitle !== undefined && valueTitle !== value;

  return (
    <div className={`${styles.quotaSummaryMetric} ${metricCardClass(tone)}`}>
      <div className={styles.quotaSummaryMetricHeader} data-account-quota-metric-header="true">
        <span className={metricIconClass(tone)} aria-hidden="true">
          {icon}
        </span>
        <span className={styles.quotaSummaryMetricLabel}>{label}</span>
      </div>
      <span className={styles.quotaSummaryValueWrap} data-account-quota-metric-value="true">
        <strong
          className={styles.quotaSummaryValue}
          tabIndex={hasValueTooltip ? 0 : undefined}
          aria-describedby={hasValueTooltip ? tooltipId : undefined}
        >
          {value}
        </strong>
        {hasValueTooltip ? (
          <span id={tooltipId} className={styles.quotaSummaryValueTooltip} role="tooltip">
            <span className={styles.quotaSummaryValueTooltipLabel}>{label}</span>
            <span className={styles.quotaSummaryValueTooltipValue}>{valueTitle}</span>
          </span>
        ) : null}
      </span>
    </div>
  );
};

interface ClaudeResetGrantRowsProps {
  status: ClaudeResetStatus;
  count: number | null;
  nowMs: number;
  locale: string;
}

const ClaudeResetGrantRows = ({
  status,
  count,
  nowMs,
  locale,
}: ClaudeResetGrantRowsProps): JSX.Element => {
  const { t } = useTranslation();
  const grants = listClaudeResetGrants(status, nowMs);
  const cooldownUntilMs = status.cooldownUntil ? Date.parse(status.cooldownUntil) : null;
  return (
    <>
      {!status.eligible || count === 0 ? (
        <div className={styles.quotaResetAvailabilityNote} role="status">
          {t(status.eligible ? 'claude_reset.empty' : 'claude_reset.ineligible')}
        </div>
      ) : null}
      {cooldownUntilMs !== null && cooldownUntilMs > nowMs ? (
        <div
          className={styles.quotaResetAvailabilityNote}
          role="status"
          data-claude-reset-cooldown="true"
        >
          {t('claude_reset.cooldown_until', {
            date: formatQuotaResetTimestamp(cooldownUntilMs, locale),
          })}
        </div>
      ) : null}
      {grants.length > 0 ? (
        <div className={styles.quotaResetExpirySection}>
          <span className={styles.quotaResetExpiryLabel}>
            {t('codex_quota.reset_credits_expected_expiry_label')}
          </span>
          <div className={styles.quotaResetExpiryList}>
            {grants.map((grant) => (
              <div
                key={grant.id}
                className={styles.quotaResetExpiryItem}
                data-claude-reset-grant={grant.id}
              >
                <span className={styles.quotaResetExpiryLabelGroup}>
                  <span className={styles.quotaResetExpiryItemName}>{grant.label}</span>
                  <span className={claudeResetStyles.grantCount}>
                    {t('claude_reset.count', { left: grant.resetsLeft, total: grant.resetsTotal })}
                  </span>
                  {grant.paused ? (
                    <span className={styles.quotaResetFefoTag} data-claude-reset-paused="true">
                      {t('claude_reset.paused_badge')}
                    </span>
                  ) : null}
                </span>
                <strong data-quota-reset-credit-expiry={grant.id}>
                  {grant.endsAtMs === null
                    ? t('claude_reset.no_expiry')
                    : `${t('codex_quota.reset_credit_expiry_remaining_days', {
                        days: getQuotaResetRemainingDays(grant.endsAtMs, nowMs) ?? 0,
                      })} · ${formatQuotaResetTimestamp(grant.endsAtMs, locale)}`}
                </strong>
              </div>
            ))}
          </div>
        </div>
      ) : null}
    </>
  );
};

interface AccountQuotaTabProps {
  detailView: AccountDetailViewModel;
  windowUsageError: string;
  historyAvailable: boolean;
  historyRefreshing: boolean;
  onRefreshHistory: () => void;
  onResetQuota: (preferredCreditId?: string) => void;
  resetQuotaDisabled: boolean;
  hasPendingResetIntent?: boolean;
  gatewayCooldown?: {
    recoverAtMs?: number;
  };
  clearCooldown?: {
    onClick: () => void;
    loading: boolean;
    disabled: boolean;
    disabledReason?: string;
  };
  proxyCooldown?: {
    recoverAtMs?: number;
  };
  clearProxyCooldown?: {
    onClick: () => void;
    loading: boolean;
    disabled: boolean;
  };
  claudeResetControl?: ReactNode;
  claudeResetStatus?: ClaudeResetStatus | null;
}

export function AccountQuotaTab({
  detailView,
  windowUsageError,
  historyAvailable,
  historyRefreshing,
  onRefreshHistory,
  onResetQuota,
  resetQuotaDisabled,
  hasPendingResetIntent,
  gatewayCooldown,
  clearCooldown,
  proxyCooldown,
  clearProxyCooldown,
  claudeResetControl,
  claudeResetStatus,
}: AccountQuotaTabProps) {
  const { t, i18n } = useTranslation();
  const history = detailView.history;
  const allWindows = detailView.quota.windows;
  const activeWindows = allWindows.filter(
    (window) => window.availability !== 'pending_absent' && window.availability !== 'inactive'
  );
  const unavailableWindows = allWindows.filter(
    (window) => window.availability === 'pending_absent' || window.availability === 'inactive'
  );
  const standardWindows = activeWindows.filter(
    (window) => getAccountQuotaSemanticGroup(window) === 'standard'
  );
  // Sort the drawer only. The shared definitions also drive list priority and requests.
  const modelWindows = activeWindows
    .filter((window) => getAccountQuotaSemanticGroup(window) === 'model')
    .map((window) => ({ window, group: getQuotaWindowHeading(window, t).group }))
    .sort(
      (left, right) =>
        Number(!left.group) - Number(!right.group) ||
        left.group.localeCompare(right.group, i18n.language) ||
        (left.window.limitWindowSeconds ?? Number.MAX_SAFE_INTEGER) -
          (right.window.limitWindowSeconds ?? Number.MAX_SAFE_INTEGER)
    );
  const otherQuotaItems = activeWindows.filter(
    (window) => getAccountQuotaSemanticGroup(window) === 'other'
  );
  const rowScopeKey =
    (detailView.identity as { rowKey?: string } | undefined)?.rowKey ??
    detailView.selectionKey ??
    '';
  const [expandedUnavailableForRowKey, setExpandedUnavailableForRowKey] = useState<string | null>(
    null
  );
  const unavailableExpanded = expandedUnavailableForRowKey === rowScopeKey;

  const formatNumber = (value: number) => new Intl.NumberFormat(i18n.language).format(value);
  const formatTime = (value: number | null) =>
    value
      ? new Intl.DateTimeFormat(i18n.language, {
          year: 'numeric',
          month: '2-digit',
          day: '2-digit',
          hour: '2-digit',
          minute: '2-digit',
        }).format(value)
      : '-';

  const shouldShowCooldownSection = Boolean(
    detailView.quota.cooldown || gatewayCooldown || clearCooldown
  );
  const shouldShowProxyCooldownSection = Boolean(proxyCooldown);
  const isTruncatedResetCreditList =
    detailView.quota.resetCreditsAvailableCount !== null &&
    detailView.quota.resetCreditsAvailableCount > detailView.quota.resetCreditExpiries.length;
  const isClaude = detailView.identity.provider === 'claude';
  const [nowMs, setNowMs] = useState(() => Date.now());
  const resetCount = isClaude
    ? getClaudeResetsRemaining(claudeResetStatus, nowMs)
    : detailView.quota.resetCreditsAvailableCount;
  // Unknown Claude rights get no empty card; a stored recovery record still needs its action.
  const shouldShowResetRecords = isClaude
    ? claudeResetStatus != null || Boolean(hasPendingResetIntent)
    : resetCount !== null ||
      detailView.quota.resetCreditExpiries.length > 0 ||
      Boolean(hasPendingResetIntent);
  const hasTimedWindows = activeWindows.some(
    (window) =>
      (window.windowMode === 'fixed' || window.windowMode === 'calendar') &&
      window.resetAtMs != null &&
      window.resetAtMs > nowMs
  );
  useInterval(
    () => setNowMs(Date.now()),
    shouldShowResetRecords || hasTimedWindows ? 60_000 : null
  );

  return (
    <div
      className={styles.quotaTab}
      role="region"
      aria-label={t('accounts.detail_tab_quota')}
      data-account-quota-tab="true"
    >
      <DrawerSectionCard
        variant="highlight"
        icon={<IconChartLine size={18} />}
        title={t('accounts.detail_total_usage', { defaultValue: '凭证总体用量' })}
        headingLevel="h3"
        hint={
          <span className={styles.quotaSummaryMeta}>
            <span>{t('accounts.detail_usage_time_range', { defaultValue: '统计时间范围' })}</span>
            <strong>
              {history
                ? `${formatTime(history.firstSeenMs)} — ${formatTime(history.lastSeenMs)}`
                : t('accounts.detail_usage_time_empty', { defaultValue: '暂无使用时间范围' })}
            </strong>
          </span>
        }
        metaActions={
          <Button
            variant="secondary"
            size="xs"
            onClick={onRefreshHistory}
            disabled={!historyAvailable || historyRefreshing}
            loading={historyRefreshing}
            title={!historyAvailable ? t('accounts.history_unavailable') : undefined}
          >
            {!historyRefreshing ? <IconRefreshCw size={13} /> : null}
            {t('accounts.refresh_history')}
          </Button>
        }
        dataAttributes={{ 'data-account-quota-usage-summary': 'true' }}
      >
        <div className={styles.quotaSummaryMetrics} data-account-quota-metrics="true">
          <MetricCell
            icon={<IconChartLine size={15} />}
            tone="blue"
            label={t('accounts.detail_total_requests')}
            value={history ? formatCompactNumber(history.totalRequests) : '-'}
            valueTitle={history ? formatNumber(history.totalRequests) : undefined}
          />
          <MetricCell
            icon={<IconBinary size={15} />}
            tone="teal"
            label={t('accounts.detail_total_tokens')}
            value={history ? formatCompactNumber(history.totalTokens) : '-'}
            valueTitle={history ? formatNumber(history.totalTokens) : undefined}
          />
          <MetricCell
            icon={<IconDollarSign size={15} />}
            tone="amber"
            label={t('accounts.detail_total_cost')}
            value={history?.totalCost != null ? formatUsd(history.totalCost) : '-'}
            valueTitle={history?.totalCost != null ? formatUsd(history.totalCost) : undefined}
          />
          <MetricCell
            icon={<IconCheck size={15} />}
            tone="green"
            label={t('accounts.detail_success_rate')}
            value={formatPercent(history?.successRate, 2)}
          />
        </div>
      </DrawerSectionCard>

      {windowUsageError ? (
        <DrawerNotice tone="danger" role="alert">
          {windowUsageError}
        </DrawerNotice>
      ) : null}
      {detailView.quota.error || detailView.quota.actionLink ? (
        <DrawerNotice
          tone="danger"
          role="alert"
          testId="account-quota-error-notice"
          action={
            detailView.quota.actionLink ? (
              <ErrorActionLink link={detailView.quota.actionLink} variant="inline" />
            ) : undefined
          }
        >
          {detailView.quota.error ||
            (detailView.quota.validation
              ? t('antigravity_quota.verify_account', { defaultValue: '请验证账号以继续。' })
              : t('common.unknown_error'))}
        </DrawerNotice>
      ) : null}

      {standardWindows.length > 0 || activeWindows.length === 0 ? (
        <DrawerSectionCard
          icon={<IconDatabaseZap size={15} />}
          title={t('accounts.detail_quota_standard_title', { defaultValue: '标准额度' })}
          headingLevel="h3"
          hint={t('accounts.detail_quota_standard_desc', {
            defaultValue: '账号级配额；窗口边界可用时提供区间统计。',
          })}
          dataAttributes={{ 'data-quota-window-group': 'standard' }}
        >
          {standardWindows.length > 0 ? (
            <div className={styles.quotaCardList}>
              {standardWindows.map((window) => (
                <QuotaWindowCard
                  key={window.key}
                  window={window}
                  mode="standard"
                  nowMs={nowMs}
                  locale={i18n.language}
                />
              ))}
            </div>
          ) : (
            <DrawerEmptyBox>{t('accounts.detail_no_quota_windows')}</DrawerEmptyBox>
          )}
        </DrawerSectionCard>
      ) : null}

      {modelWindows.length > 0 ? (
        <DrawerSectionCard
          icon={<IconModelCluster size={15} />}
          title={t('accounts.detail_quota_model_title', { defaultValue: '模型额度' })}
          headingLevel="h3"
          hint={t('accounts.detail_quota_model_desc', {
            defaultValue: '模型范围配额；窗口边界可用时提供区间统计。',
          })}
          dataAttributes={{ 'data-quota-window-group': 'model' }}
        >
          <div className={styles.quotaCardList}>
            {modelWindows.map(({ window }) => (
              <QuotaWindowCard
                key={window.key}
                window={window}
                mode="model"
                nowMs={nowMs}
                locale={i18n.language}
              />
            ))}
          </div>
        </DrawerSectionCard>
      ) : null}

      {otherQuotaItems.length > 0 ? (
        <DrawerSectionCard
          icon={<IconDollarSign size={15} />}
          title={t('accounts.detail_quota_other_items', { defaultValue: '其他额度项' })}
          headingLevel="h3"
          hint={t('accounts.detail_quota_other_items_desc', {
            defaultValue: '金额、产品及其他不属于已识别标准或模型窗口的额度。',
          })}
          dataAttributes={{ 'data-quota-window-group': 'other' }}
        >
          <div className={styles.quotaCardList}>
            {otherQuotaItems.map((window) => (
              <QuotaWindowCard
                key={window.key}
                window={window}
                mode="other"
                nowMs={nowMs}
                locale={i18n.language}
              />
            ))}
          </div>
        </DrawerSectionCard>
      ) : null}

      {shouldShowResetRecords ? (
        <DrawerSectionCard
          id="quota-reset-records"
          icon={<IconRefreshCw size={15} />}
          title={t('accounts.detail_quota_reset_records', { defaultValue: '重置记录' })}
          headingLevel="h3"
          hint={t(
            isClaude ? 'claude_reset.card_subtitle' : 'codex_quota.reset_credits_card_subtitle'
          )}
          metaActions={
            <div className={styles.quotaResetHeaderActions}>
              {resetCount !== null ? (
                <div className={styles.quotaResetCount} data-quota-reset-count="true">
                  <span>{t('codex_quota.reset_credits_available_label')}</span>
                  <strong>{resetCount}</strong>
                  <span className={styles.quotaResetCountUnit}>
                    {t('codex_quota.reset_credits_unit')}
                  </span>
                </div>
              ) : null}
              {isClaude ? (
                claudeResetControl
              ) : (
                <Button
                  variant="secondary"
                  size="xs"
                  className={styles.quotaResetAction}
                  data-quota-reset-action="true"
                  onClick={() => onResetQuota()}
                  disabled={resetQuotaDisabled}
                >
                  <IconRefreshCw size={13} />
                  {t('codex_quota.reset_action_button')}
                </Button>
              )}
            </div>
          }
          dataAttributes={{
            'data-account-quota-evidence': 'true',
            'data-account-quota-reset-records': 'true',
            'data-account-detail-anchor': 'reset-records',
            ...(isClaude ? { 'data-account-claude-reset': 'true' } : {}),
          }}
        >
          <div className={styles.quotaResetCard} data-quota-evidence-panel="reset">
            {isClaude && claudeResetStatus ? (
              <ClaudeResetGrantRows
                status={claudeResetStatus}
                count={resetCount}
                nowMs={nowMs}
                locale={i18n.language}
              />
            ) : null}
            {!isClaude && resetCount === 0 ? (
              <div className={styles.quotaResetAvailabilityNote} role="status">
                {t('codex_quota.reset_credits_unavailable_label')}
              </div>
            ) : null}
            {!isClaude && detailView.quota.resetCreditExpiries.length > 0 ? (
              <div className={styles.quotaResetExpirySection}>
                <span className={styles.quotaResetExpiryLabel}>
                  {t('codex_quota.reset_credits_expected_expiry_label')}
                </span>
                <div className={styles.quotaResetExpiryList}>
                  {detailView.quota.resetCreditExpiries.map((item, index) => {
                    const itemLabel =
                      item.title?.trim() ||
                      t('codex_quota.reset_credit_expiry_item', { index: index + 1 });
                    const remainingText = t('codex_quota.reset_credit_expiry_remaining_days', {
                      days: getQuotaResetRemainingDays(item.expiresAtMs, nowMs) ?? 0,
                    });
                    const formattedTimestamp = formatQuotaResetTimestamp(
                      item.expiresAtMs,
                      i18n.language
                    );
                    const expiryLabel = `${remainingText} · ${formattedTimestamp}`;
                    const showFefoBadge =
                      index === 0 &&
                      (detailView.quota.resetCreditExpiries.length > 1 ||
                        isTruncatedResetCreditList);

                    const rowContent = (
                      <>
                        <span className={styles.quotaResetExpiryLabelGroup}>
                          <span className={styles.quotaResetExpiryItemName}>{itemLabel}</span>
                          {showFefoBadge ? (
                            <span
                              className={styles.quotaResetFefoTag}
                              data-quota-reset-fefo-tag="true"
                            >
                              {isTruncatedResetCreditList
                                ? t('codex_quota.reset_card_earliest_observed_badge')
                                : t('codex_quota.reset_credit_fefo_soonest')}
                            </span>
                          ) : null}
                        </span>
                        <strong data-quota-reset-credit-expiry={item.id}>{expiryLabel}</strong>
                      </>
                    );

                    return (
                      <button
                        key={`${item.id}:${item.expiresAtMs}`}
                        type="button"
                        disabled={resetQuotaDisabled}
                        className={`${styles.quotaResetExpiryItem} ${styles.quotaResetExpiryItemInteractive}`}
                        data-quota-reset-credit-id={item.id}
                        aria-label={t('codex_quota.reset_credit_click_aria', {
                          label: itemLabel,
                          expiry: expiryLabel,
                        })}
                        onClick={() => {
                          if (!resetQuotaDisabled) {
                            onResetQuota(item.id);
                          }
                        }}
                      >
                        {rowContent}
                      </button>
                    );
                  })}
                </div>
              </div>
            ) : null}
          </div>
        </DrawerSectionCard>
      ) : null}

      {shouldShowCooldownSection ? (
        <DrawerSectionCard
          id="quota-cooldown"
          icon={<IconRefreshCw size={15} />}
          title={t(isClaude ? 'claude_quota.cooldown_title' : 'codex_quota.cooldown_title')}
          headingLevel="h3"
          hint={
            clearCooldown?.disabledReason ||
            t(isClaude ? 'claude_quota.cooldown_description' : 'codex_quota.cooldown_description')
          }
          metaActions={
            clearCooldown ? (
              <Button
                variant="secondary"
                size="xs"
                className={styles.quotaResetAction}
                data-quota-clear-cooldown="true"
                onClick={clearCooldown.onClick}
                loading={clearCooldown.loading}
                disabled={clearCooldown.disabled}
                title={clearCooldown.disabledReason}
              >
                <IconRefreshCw size={13} />
                {t(
                  isClaude
                    ? 'claude_quota.cooldown_clear_button'
                    : 'codex_quota.cooldown_clear_button'
                )}
              </Button>
            ) : undefined
          }
          dataAttributes={{
            'data-account-quota-cooldown': 'true',
            'data-account-detail-anchor': 'cooldown',
          }}
        >
          <div className={styles.quotaResetCard} data-quota-evidence-panel="cooldown">
            {detailView.quota.cooldown ? (
              <div className={styles.quotaResetCooldown} data-quota-cooldown-source="manager">
                <span>
                  {t('codex_quota.cooldown_source_manager')} ·{' '}
                  {detailView.quota.cooldown.owner === 'cpamp_usage_429'
                    ? t('codex_quota.cooldown_reason_usage_429')
                    : detailView.quota.cooldown.owner === CLAUDE_COOLDOWN_OWNER
                      ? t('claude_quota.cooldown_reason_usage_429')
                      : t('accounts.detail_cooldown')}
                </span>
                <strong data-quota-cooldown-recover-at="true">
                  {formatQuotaResetTimestamp(detailView.quota.cooldown.recoverAtMs, i18n.language)}
                </strong>
              </div>
            ) : null}
            {gatewayCooldown ? (
              <div className={styles.quotaResetCooldown} data-quota-cooldown-source="gateway">
                <span>
                  {t('codex_quota.cooldown_source_gateway')} ·{' '}
                  {t('codex_quota.cooldown_reason_gateway_retry')}
                </span>
                {gatewayCooldown.recoverAtMs ? (
                  <strong>
                    {formatQuotaResetTimestamp(gatewayCooldown.recoverAtMs, i18n.language)}
                  </strong>
                ) : null}
              </div>
            ) : null}
          </div>
        </DrawerSectionCard>
      ) : null}

      {shouldShowProxyCooldownSection ? (
        <DrawerSectionCard
          id="proxy-cooldown"
          icon={<IconRefreshCw size={15} />}
          title={t('accounts.proxy_cooldown_title')}
          headingLevel="h3"
          hint={t('accounts.proxy_cooldown_description')}
          metaActions={
            clearProxyCooldown ? (
              <Button
                variant="secondary"
                size="xs"
                className={styles.quotaResetAction}
                data-quota-clear-proxy-cooldown="true"
                onClick={clearProxyCooldown.onClick}
                loading={clearProxyCooldown.loading}
                disabled={clearProxyCooldown.disabled}
              >
                <IconRefreshCw size={13} />
                {t('accounts.proxy_cooldown_clear_button')}
              </Button>
            ) : undefined
          }
          dataAttributes={{
            'data-account-proxy-cooldown': 'true',
            'data-account-detail-anchor': 'proxy-cooldown',
          }}
        >
          <div className={styles.quotaResetCard} data-quota-evidence-panel="proxy-cooldown">
            <div className={styles.quotaResetCooldown} data-proxy-cooldown-source="gateway">
              <span>{t('accounts.proxy_cooldown_reason_gateway_retry')}</span>
              {proxyCooldown?.recoverAtMs ? (
                <strong>
                  {formatQuotaResetTimestamp(proxyCooldown.recoverAtMs, i18n.language)}
                </strong>
              ) : null}
            </div>
          </div>
        </DrawerSectionCard>
      ) : null}

      {unavailableWindows.length > 0 ? (
        <details
          open={unavailableExpanded}
          className={styles.configurationRawDataDetails}
          data-quota-unavailable-disclosure="true"
        >
          <summary
            onClick={(event) => {
              event.preventDefault();
              setExpandedUnavailableForRowKey((current) =>
                current === rowScopeKey ? null : rowScopeKey
              );
            }}
          >
            <span className={styles.configurationRawDataSummaryLabel}>
              <span>
                {t('accounts.detail_quota_unavailable_windows', {
                  defaultValue: 'Pending removal / inactive windows',
                })}
              </span>
            </span>
            <span className={styles.configurationRawDataBadge} data-quota-unavailable-count="true">
              {unavailableWindows.length}
            </span>
          </summary>
          {unavailableExpanded ? (
            <div className={styles.configurationRawDataBody}>
              <div className={styles.quotaCardList}>
                {unavailableWindows.map((window) => (
                  <QuotaWindowCard
                    key={window.key}
                    window={window}
                    mode={getAccountQuotaSemanticGroup(window)}
                    locale={i18n.language}
                  />
                ))}
              </div>
            </div>
          ) : null}
        </details>
      ) : null}
    </div>
  );
}
