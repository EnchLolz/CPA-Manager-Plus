import { IconRefreshCw } from '@/components/ui/icons';
import {
  formatPlanType,
  formatResetParts,
  hasReading,
  type AccountState,
  type OverviewCredential,
} from '../model/overviewModel';
import { IconPin } from './OverviewIcons';
import { WindowCell } from './WindowCell';
import styles from '../OverviewPage.module.scss';

interface AccountRowProps {
  credential: OverviewCredential;
  state: AccountState;
  name: string;
  /** Window ids shared by the provider's rows; null when each row has its own. */
  columns: string[] | null;
  nowMs: number;
  locale: string;
  /** Stored limits are still on their way. */
  loading: boolean;
  refreshing: boolean;
  canRefresh: boolean;
  canSignIn: boolean;
  pinBusy: boolean;
  onRefresh: () => void;
  onSignIn: () => void;
  onPin: (authIndex: string | null) => void;
}

export function AccountRow({
  credential,
  state,
  name,
  columns,
  nowMs,
  locale,
  loading,
  refreshing,
  canRefresh,
  canSignIn,
  pinBusy,
  onRefresh,
  onSignIn,
  onPin,
}: AccountRowProps) {
  const { live, routing, issue } = state;
  const pinned = routing?.account.pinned === true;
  const pinEnds = pinned ? formatResetParts(routing?.pinUntilMs ?? null, nowMs, locale) : null;
  const windows = loading ? [] : credential.windows.filter(hasReading);
  const plan = formatPlanType(credential.planType);
  const waitSeconds = Math.max(0, Math.ceil(((credential.refreshAtMs ?? 0) - nowMs) / 1000));

  // An account with nothing left cannot serve requests, pinned or not.
  const canPin = routing !== null && (pinned || (routing.account.used_percent ?? 0) < 100);
  const pinTitle = pinned
    ? `Used first${pinEnds ? ` until it resets, ${pinEnds.absolute}` : ''}. Click to unpin.`
    : canPin
      ? `Pin: use this account first${routing.account.cycle_end_ms ? ' until its weekly reset' : ''}`
      : 'Nothing left to use first';
  const refreshTitle = refreshing
    ? 'Refreshing limits'
    : waitSeconds > 0
      ? `Limits can be refreshed again in ${waitSeconds}s`
      : 'Refresh limits';

  const status = credential.disabled
    ? { text: 'Disabled', title: 'CPA does not send requests to this account.' }
    : live
      ? { text: 'In use', title: `${live.calls} requests in the last 30 minutes` }
      : pinned
        ? { text: 'Pinned', title: 'New sessions start on this account.' }
        : routing?.rank === 1 && !routing.account.share
          ? { text: 'Next', title: 'New sessions start on this account.' }
          : null;

  const share = credential.disabled ? 0 : (routing?.account.share ?? 0);

  return (
    <li
      className={styles.row}
      data-live={live !== null || undefined}
      data-disabled={credential.disabled || undefined}
    >
      <div className={styles.identity}>
        <span className={styles.accountName} title={credential.fileName}>
          {name}
        </span>
        <span className={styles.accountMeta}>
          {plan && <span>{plan}</span>}
          {status && (
            <span className={styles.status} title={status.title}>
              {status.text}
            </span>
          )}
          {share > 0 && (
            <span
              title={`New sessions are spread over the accounts with quota left. About ${share}% of requests go to this one.`}
            >
              {share}% share
            </span>
          )}
        </span>
      </div>
      {issue?.signIn ? (
        <div className={styles.signIn} title={issue.title}>
          <span>{issue.label}</span>
          {canSignIn && (
            <button type="button" className={styles.signInButton} onClick={onSignIn}>
              Sign in again
            </button>
          )}
        </div>
      ) : (
        <div className={styles.windows}>
          {issue && (
            <span className={styles.issue} title={issue.title}>
              {issue.label}
              {issue.mayNeedSignIn && canSignIn && (
                <button type="button" onClick={onSignIn}>
                  Sign in again
                </button>
              )}
            </span>
          )}
          {windows.length === 0 ? (
            <span className={styles.noData}>{issue || loading ? '' : 'No limits read yet'}</span>
          ) : columns ? (
            columns.map((id) => {
              const window = windows.find((w) => w.id === id);
              return window ? (
                <WindowCell key={id} window={window} nowMs={nowMs} locale={locale} />
              ) : (
                <span key={id} className={styles.windowMissing} aria-hidden="true" />
              );
            })
          ) : (
            windows.map((window) => (
              <WindowCell key={window.id} window={window} nowMs={nowMs} locale={locale} />
            ))
          )}
        </div>
      )}
      <div className={styles.actions}>
        {routing && (
          <button
            type="button"
            className={styles.iconButton}
            aria-pressed={pinned}
            aria-label={`Pin ${name}`}
            title={pinTitle}
            disabled={pinBusy || !canPin}
            onClick={() => onPin(pinned ? null : routing.account.auth_index)}
          >
            <IconPin size={16} fill={pinned ? 'currentColor' : 'none'} />
          </button>
        )}
        {canRefresh && (
          <button
            type="button"
            className={styles.iconButton}
            aria-label={`Refresh limits of ${name}`}
            title={refreshTitle}
            disabled={refreshing || waitSeconds > 0}
            onClick={onRefresh}
          >
            {waitSeconds > 0 && !refreshing ? (
              <span className={styles.wait}>{waitSeconds}s</span>
            ) : (
              <IconRefreshCw size={16} className={refreshing ? styles.spin : undefined} />
            )}
          </button>
        )}
      </div>
    </li>
  );
}
