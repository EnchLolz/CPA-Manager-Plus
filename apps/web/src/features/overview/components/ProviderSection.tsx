import { useMemo, useState, type CSSProperties } from 'react';
import { readAuthFileCredentialRefreshAtMs } from '@/features/accounts/model/accountQuotaSummary';
import { useThemeStore } from '@/stores';
import { canRefreshProvider, type OverviewData } from '../hooks/useOverviewData';
import { signInProvider } from '../model/signIn';
import {
  describeQuotaIssue,
  findLiveAccount,
  formatPercentValue,
  hasReading,
  isAccountRelevant,
  orderByRoutingRank,
  type AccountState,
  type OverviewCredential,
  type OverviewProvider,
  type RoutingSlot,
} from '../model/overviewModel';
import { providerColor } from '../providerColors';
import { AccountRow } from './AccountRow';
import { Gauge } from './Gauge';
import { ProviderGlyph } from './ProviderGlyph';
import styles from '../OverviewPage.module.scss';

const EXPANDED_KEY = 'overview.expanded';
const WEEK_SECONDS = 604_800;

const readExpanded = (): string[] => {
  try {
    const value: unknown = JSON.parse(localStorage.getItem(EXPANDED_KEY) ?? '[]');
    return Array.isArray(value) ? value.filter((v): v is string => typeof v === 'string') : [];
  } catch {
    return [];
  }
};

interface ProviderSectionProps {
  provider: OverviewProvider;
  label: string;
  names: ReadonlyMap<string, string>;
  slots: Map<string, RoutingSlot> | undefined;
  data: OverviewData;
  locale: string;
  onSignIn: (credential: OverviewCredential) => void;
}

export function ProviderSection({
  provider,
  label,
  names,
  slots,
  data,
  locale,
  onSignIn,
}: ProviderSectionProps) {
  const theme = useThemeStore((state) => state.resolvedTheme);
  const [expanded, setExpanded] = useState(() => readExpanded().includes(provider.provider));
  const routingStatus = data.routing[provider.provider];
  const { nowMs, live } = data;

  const accounts = useMemo(
    () =>
      orderByRoutingRank(provider.credentials, slots).map((credential) => {
        const routing = slots?.get(credential.fileName) ?? null;
        // The worker's last answer says nothing about a login renewed since then.
        const renewed =
          (readAuthFileCredentialRefreshAtMs(credential.raw.raw) ?? 0) >
          (routingStatus?.last_poll_at_ms ?? 0);
        const { status, error, errorStatus } = credential.raw.quota;
        const state: AccountState = {
          live: findLiveAccount(credential, live, nowMs),
          routing,
          issue: credential.disabled
            ? null
            : describeQuotaIssue(renewed ? null : (routing?.account ?? null), {
                error: status === 'error' ? (error ?? 'Refresh failed') : null,
                status: status === 'error' ? (errorStatus ?? null) : null,
              }),
        };
        return { credential, state };
      }),
    [live, nowMs, provider.credentials, routingStatus?.last_poll_at_ms, slots]
  );

  const relevant = accounts.filter(({ state }) => isAccountRelevant(state));
  // Without routing or traffic nothing stands out, so there is nothing to hide.
  const hiddenCount = relevant.length > 0 ? accounts.length - relevant.length : 0;
  const visible = expanded || hiddenCount === 0 ? accounts : relevant;
  // Columns nobody on screen has a reading for would only be blank space.
  const columns =
    provider.windowColumns?.filter((id) =>
      visible.some(({ credential }) => credential.windows.some((w) => w.id === id && hasReading(w)))
    ) ?? null;
  const weekly = provider.segments.every(
    ({ window }) => window === null || window.durationSeconds === WEEK_SECONDS
  );
  // Totals over limits that are still arriving would be wrong.
  const firstLoad = data.loading && !data.limitsLoaded;

  const toggle = () => {
    const next = !expanded;
    setExpanded(next);
    const others = readExpanded().filter((id) => id !== provider.provider);
    try {
      localStorage.setItem(
        EXPANDED_KEY,
        JSON.stringify(next ? [...others, provider.provider] : others)
      );
    } catch {
      // Only the remembered choice is lost.
    }
  };

  const routingTrouble = routingStatus?.enabled ? routingStatus.last_error : null;

  return (
    <section
      className={styles.provider}
      aria-label={`${label} limits`}
      style={
        {
          '--provider-color': providerColor(provider.provider, theme),
          '--window-count': Math.max(1, columns?.length ?? 3),
        } as CSSProperties
      }
    >
      <header className={styles.providerHead}>
        <h2 className={styles.providerName}>
          <ProviderGlyph provider={provider.provider} />
          {label}
        </h2>
        {provider.capacityPercent > 0 && !firstLoad && (
          <p className={styles.total}>
            <strong>{formatPercentValue(provider.remainingPercent)}</strong>
            <span>
              of {provider.capacityPercent}% left{weekly ? ' this week' : ''}
            </span>
          </p>
        )}
        {provider.segments.length > 1 && !firstLoad && (
          <div className={styles.pool}>
            {accounts
              .filter(({ credential }) => !credential.disabled)
              .map(({ credential, state }) => (
                <span
                  key={credential.key}
                  className={styles.poolSegment}
                  title={`${names.get(credential.key)}: ${formatPercentValue(credential.headline?.remainingPercent ?? null)} left`}
                >
                  <Gauge
                    window={credential.headline}
                    nowMs={nowMs}
                    size="pool"
                    outdated={state.issue !== null}
                  />
                </span>
              ))}
          </div>
        )}
      </header>
      {routingTrouble && (
        <p className={styles.routingTrouble}>Automatic account order is paused: {routingTrouble}</p>
      )}
      <ul className={styles.rows}>
        {visible.map(({ credential, state }) => (
          <AccountRow
            key={credential.key}
            credential={credential}
            state={state}
            name={names.get(credential.key) ?? credential.fileName}
            columns={columns}
            nowMs={nowMs}
            locale={locale}
            loading={firstLoad}
            refreshing={data.refreshing.has(credential.key)}
            canRefresh={!credential.disabled && canRefreshProvider(credential.provider)}
            canSignIn={signInProvider(credential.provider) !== null}
            pinBusy={data.pinningProvider === provider.provider}
            onRefresh={() => void data.refreshCredential(credential)}
            onSignIn={() => onSignIn(credential)}
            onPin={(authIndex) => void data.pinRouting(provider.provider, authIndex)}
          />
        ))}
      </ul>
      {hiddenCount > 0 && (
        <button type="button" className={styles.more} onClick={toggle} aria-expanded={expanded}>
          {expanded ? 'Show only accounts in use' : `Show ${hiddenCount} more`}
        </button>
      )}
    </section>
  );
}
