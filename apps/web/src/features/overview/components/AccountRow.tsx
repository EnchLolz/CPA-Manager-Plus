import { DropdownMenu, type DropdownMenuItem } from '@/components/ui/DropdownMenu';
import { IconKey, IconRefreshCw } from '@/components/ui/icons';
import {
  formatPlanType,
  formatResetParts,
  hasReading,
  type AccountState,
  type OverviewCredential,
} from '../model/overviewModel';
import { IconMore, IconPin, IconPinOff } from './OverviewIcons';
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

  const menu: DropdownMenuItem[] = [];
  if (pinned) {
    menu.push({
      key: 'unpin',
      label: 'Stop using first',
      icon: <IconPinOff size={14} />,
      disabled: pinBusy,
      onClick: () => onPin(null),
    });
  } else if (routing && routing.rank > 1 && (routing.account.used_percent ?? 0) < 100) {
    menu.push({
      key: 'pin',
      label: 'Use first',
      icon: <IconPin size={14} />,
      disabled: pinBusy,
      onClick: () => onPin(routing.account.auth_index),
    });
  }
  if (canRefresh) {
    menu.push({
      key: 'refresh',
      label: waitSeconds > 0 ? `Refresh limits (in ${waitSeconds}s)` : 'Refresh limits',
      icon: <IconRefreshCw size={14} />,
      disabled: refreshing || waitSeconds > 0,
      onClick: onRefresh,
    });
  }
  if (canSignIn) {
    menu.push({
      key: 'sign-in',
      label: 'Sign in again',
      icon: <IconKey size={14} />,
      onClick: onSignIn,
    });
  }

  const status = credential.disabled
    ? { text: 'Disabled', title: 'CPA does not send requests to this account.' }
    : live
      ? { text: 'In use', title: `${live.calls} requests in the last 30 minutes` }
      : pinned
        ? {
            text: 'Pinned',
            title: pinEnds ? `Used first until it resets, ${pinEnds.absolute}` : 'Used first',
          }
        : routing?.rank === 1
          ? { text: 'Next', title: 'New sessions start on this account.' }
          : null;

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
          {live && pinned && (
            <span className={styles.pinned} title="Used first">
              <IconPin size={11} />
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
      {menu.length > 0 ? (
        <DropdownMenu
          items={menu}
          ariaLabel={`Actions for ${name}`}
          triggerIcon={
            refreshing ? (
              <IconRefreshCw size={14} className={styles.spin} />
            ) : (
              <IconMore size={16} />
            )
          }
          triggerClassName={styles.menuTrigger}
        />
      ) : (
        <span />
      )}
    </li>
  );
}
