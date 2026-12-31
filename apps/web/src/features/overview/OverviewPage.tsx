/**
 * Overview (personal fork): how much is left on each subscription, which
 * accounts are serving requests, and a way to fix the ones that are signed out.
 */
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { getProviderLabel } from '@/features/accounts/model/accountsPagePresentation';
import { useOverviewData } from './hooks/useOverviewData';
import {
  buildOverviewProviders,
  buildRoutingSlots,
  maskAccountName,
  nameAccounts,
  type OverviewCredential,
} from './model/overviewModel';
import { ProviderSection } from './components/ProviderSection';
import { SignInDialog } from './components/SignInDialog';
import styles from './OverviewPage.module.scss';

const HIDE_NAMES_KEY = 'overview.hideNames';
const SHOW_DISABLED_KEY = 'overview.showDisabled';
const PROVIDER_LABELS: Record<string, string> = { openai: 'OpenAI', xai: 'xAI' };

const useStoredFlag = (key: string) => {
  const [value, setValue] = useState(() => {
    try {
      return localStorage.getItem(key) === '1';
    } catch {
      return false;
    }
  });
  const toggle = () => {
    setValue(!value);
    try {
      localStorage.setItem(key, value ? '0' : '1');
    } catch {
      // Only the remembered choice is lost.
    }
  };
  return [value, toggle] as const;
};

export function OverviewPage() {
  const { t, i18n } = useTranslation();
  const data = useOverviewData();
  const [hideNames, toggleHideNames] = useStoredFlag(HIDE_NAMES_KEY);
  const [showDisabled, toggleShowDisabled] = useStoredFlag(SHOW_DISABLED_KEY);
  const [signingIn, setSigningIn] = useState<OverviewCredential | null>(null);
  const locale = i18n.language || 'en-US';
  const labelOf = (provider: string) => PROVIDER_LABELS[provider] ?? getProviderLabel(provider, t);

  const disabledCount = data.credentials.filter((c) => c.disabled).length;
  const providers = useMemo(
    () => buildOverviewProviders(data.credentials.filter((c) => showDisabled || !c.disabled)),
    [data.credentials, showDisabled]
  );
  const slots = useMemo(() => buildRoutingSlots(data.routing), [data.routing]);
  const names = useMemo(() => {
    const full = nameAccounts(data.credentials);
    if (!hideNames) return full;
    return new Map(Array.from(full, ([key, name]) => [key, maskAccountName(name)]));
  }, [data.credentials, hideNames]);

  return (
    <div className={styles.page}>
      <h1 className={styles.srOnly}>Overview</h1>
      {data.error && (
        <p className={styles.error} role="alert">
          {data.error}
        </p>
      )}
      {providers.map((provider) => (
        <ProviderSection
          key={provider.provider}
          provider={provider}
          label={labelOf(provider.provider)}
          names={names}
          slots={slots.get(provider.provider)}
          data={data}
          locale={locale}
          onSignIn={setSigningIn}
        />
      ))}
      {providers.length === 0 && (
        <p className={styles.empty}>
          {data.loading ? 'Loading limits' : 'No accounts yet. Add one under Manage, OAuth.'}
        </p>
      )}
      {providers.length > 0 && (
        <footer className={styles.footer}>
          <p>
            <span className={styles.paceKey} aria-hidden="true" />
            Where even use would be. A bar shorter than this mark runs out before it resets.
          </p>
          <div className={styles.footerActions}>
            <button type="button" onClick={toggleHideNames}>
              {hideNames ? 'Show names' : 'Hide names'}
            </button>
            {disabledCount > 0 && (
              <button type="button" onClick={toggleShowDisabled}>
                {showDisabled ? 'Hide disabled' : `Show ${disabledCount} disabled`}
              </button>
            )}
          </div>
        </footer>
      )}
      {signingIn && (
        <SignInDialog
          key={signingIn.key}
          credential={signingIn}
          name={names.get(signingIn.key) ?? signingIn.fileName}
          providerLabel={labelOf(signingIn.provider)}
          onClose={() => setSigningIn(null)}
          onSignedIn={() => data.completeSignIn(signingIn)}
        />
      )}
    </div>
  );
}
