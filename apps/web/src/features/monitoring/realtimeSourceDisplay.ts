import type { TFunction } from 'i18next';
import type { MonitoringEventRow } from '@/features/monitoring/hooks/useMonitoringData';
import type { AccountDisplayMode } from '@/features/monitoring/accountOverviewState';
import {
  isGenericMonitoringProviderLabel,
  isKeyDisambiguatedLabel,
  isProviderLikeMonitoringLabel,
  isRedundantMonitoringLabel,
} from '@/entities/monitoring';
import { isOpaqueUsageSourceId } from '@/utils/usage';

const hasReadableRealtimeValue = (value: string | null | undefined) => {
  const trimmed = String(value || '').trim();
  return Boolean(trimmed) && trimmed !== '-';
};

const firstReadable = (...values: Array<string | null | undefined>) =>
  values.find(hasReadableRealtimeValue)?.trim() || '';

export const buildRealtimeSourceDisplay = (
  row: Pick<
    MonitoringEventRow,
    | 'account'
    | 'accountMasked'
    | 'authLabel'
    | 'channel'
    | 'channelHost'
    | 'provider'
    | 'source'
    | 'sourceMasked'
  > &
    Partial<Pick<MonitoringEventRow, 'clientIp' | 'userAgent' | 'xForwardedFor'>>,
  t: TFunction,
  accountDisplayMode: AccountDisplayMode = 'masked'
) => {
  const channel = hasReadableRealtimeValue(row.channel) ? row.channel.trim() : '';
  const provider = hasReadableRealtimeValue(row.provider) ? row.provider.trim() : '';
  const host = hasReadableRealtimeValue(row.channelHost) ? row.channelHost.trim() : '';
  const fullAccount = firstReadable(row.account, row.authLabel, row.accountMasked);
  const maskedAccount = firstReadable(row.accountMasked);
  const account = accountDisplayMode === 'full' ? fullAccount : maskedAccount;
  const fullSource = firstReadable(row.source, row.account, row.authLabel, row.sourceMasked);
  const maskedSource = firstReadable(row.sourceMasked, row.accountMasked);
  const source = accountDisplayMode === 'full' ? fullSource : maskedSource;
  const nonGenericChannel =
    channel && !isProviderLikeMonitoringLabel(channel, provider) ? channel : '';
  const nonGenericSource =
    source && !isProviderLikeMonitoringLabel(source, provider) ? source : '';
  const readableNonGenericSource =
    nonGenericSource && !isOpaqueUsageSourceId(nonGenericSource) ? nonGenericSource : '';
  const readableSource = source && !isOpaqueUsageSourceId(source) ? source : '';
  const readableAccount = account && !isOpaqueUsageSourceId(account) ? account : '';
  const keyDisambiguatedSource =
    readableNonGenericSource &&
    (isKeyDisambiguatedLabel(readableNonGenericSource, channel) ||
      isKeyDisambiguatedLabel(readableNonGenericSource, host) ||
      isKeyDisambiguatedLabel(readableNonGenericSource, readableAccount))
      ? readableNonGenericSource
      : '';
  const opaqueSource = isOpaqueUsageSourceId(source)
    ? source
    : accountDisplayMode === 'full' && isOpaqueUsageSourceId(row.source)
      ? row.source
      : isOpaqueUsageSourceId(account)
        ? account
        : '';
  const primary =
    firstReadable(
      keyDisambiguatedSource,
      nonGenericChannel,
      host,
      readableNonGenericSource,
      readableAccount,
      provider && !isGenericMonitoringProviderLabel(provider) ? provider : '',
      channel,
      provider,
      opaqueSource
    ) || '-';
  const metaCandidate = provider
    ? { value: provider, label: t('monitoring.filter_provider') }
    : [
        { value: host, label: t('monitoring.column_host') },
        { value: readableAccount, label: '' },
        { value: readableSource, label: t('monitoring.source') },
        { value: opaqueSource, label: t('monitoring.source') },
      ].find(
        (candidate) =>
          candidate.value && !isRedundantMonitoringLabel(candidate.value, primary)
      );
  const meta =
    metaCandidate && metaCandidate.label
      ? `${metaCandidate.label}: ${metaCandidate.value}`
      : metaCandidate?.value || '';
  const clientIp = row.clientIp?.trim() || '';
  const xForwardedFor = row.xForwardedFor?.trim() || '';
  const userAgent = row.userAgent?.trim() || '';
  const requestMetadata =
    accountDisplayMode === 'full'
      ? [
          hasReadableRealtimeValue(clientIp)
            ? `${t('monitoring.client_ip')}: ${clientIp}`
            : '',
          hasReadableRealtimeValue(xForwardedFor)
            ? `${t('monitoring.x_forwarded_for_unverified')}: ${xForwardedFor}`
            : '',
          hasReadableRealtimeValue(userAgent)
            ? `${t('monitoring.user_agent')}: ${userAgent}`
            : '',
        ]
      : [];
  const requestMetadataTitle = requestMetadata.filter(hasReadableRealtimeValue).join('\n');
  const title = Array.from(
    new Set(
      [
        primary,
        meta,
        source,
        account,
        host,
        provider,
        ...requestMetadata,
      ].filter(hasReadableRealtimeValue)
    )
  ).join(' · ');

  return {
    primary,
    meta,
    title,
    requestMetadataTitle,
  };
};
