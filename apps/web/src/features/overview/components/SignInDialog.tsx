import { useCallback, useEffect, useRef, useState, type FormEvent } from 'react';
import { Button } from '@/components/ui/Button';
import { Modal } from '@/components/ui/Modal';
import { IconCheck, IconCopy, IconExternalLink } from '@/components/ui/icons';
import { authFilesApi, oauthApi } from '@/services/api';
import { copyToClipboard } from '@/utils/clipboard';
import {
  checkCallbackUrl,
  compareSignIn,
  signInProvider,
  snapshotCredentials,
  type SignInSnapshot,
} from '../model/signIn';
import type { OverviewCredential } from '../model/overviewModel';
import styles from './SignInDialog.module.scss';

const STATUS_POLL_MS = 2000;
const CONFIRM_ATTEMPTS = 6;
const CONFIRM_DELAY_MS = 1000;

type Phase = 'preparing' | 'ready' | 'finishing' | 'done' | 'failed';

interface SignInDialogProps {
  credential: OverviewCredential;
  name: string;
  providerLabel: string;
  onClose: () => void;
  onSignedIn: () => Promise<void>;
}

const wait = (ms: number) => new Promise((resolve) => window.setTimeout(resolve, ms));

const messageOf = (error: unknown): string =>
  error instanceof Error && error.message ? error.message : 'CPA did not answer. Try again.';

const statusOf = (error: unknown): number | undefined =>
  (error as { status?: number } | null)?.status;

/** Renews one account's login: open the provider's page, paste the address back. */
export function SignInDialog({
  credential,
  name,
  providerLabel,
  onClose,
  onSignedIn,
}: SignInDialogProps) {
  const provider = signInProvider(credential.provider) ?? credential.provider;
  const [phase, setPhase] = useState<Phase>('preparing');
  const [url, setUrl] = useState('');
  const [callback, setCallback] = useState('');
  const [error, setError] = useState('');
  const [copied, setCopied] = useState(false);
  // Bumped to abandon the running attempt; late answers check it and stop.
  const attempt = useRef(0);
  const oauthState = useRef('');
  const before = useRef<SignInSnapshot>(new Map());
  const onSignedInRef = useRef(onSignedIn);
  useEffect(() => {
    onSignedInRef.current = onSignedIn;
  }, [onSignedIn]);

  const email = (credential.raw.raw as { email?: unknown }).email;
  const organization = (credential.raw.raw as { organization_name?: unknown }).organization_name;
  const account = typeof email === 'string' && email ? email : name;

  /** CPA accepted a login. Make sure it was this account's. */
  const confirm = useCallback(
    async (current: number) => {
      oauthState.current = '';
      setPhase('finishing');
      for (let i = 0; i < CONFIRM_ATTEMPTS; i += 1) {
        const files = await authFilesApi.list().then(
          (response) => response.files ?? [],
          () => []
        );
        if (attempt.current !== current) return;
        const outcome = compareSignIn(
          before.current,
          files,
          credential.fileName,
          credential.provider
        );
        if (outcome.status === 'renewed') {
          setPhase('done');
          await onSignedInRef.current();
          return;
        }
        if (outcome.status === 'other') {
          setPhase('failed');
          setError(
            `You signed in to a different account, saved as ${outcome.fileName}. ${name} still needs its own sign-in.`
          );
          return;
        }
        await wait(CONFIRM_DELAY_MS);
        if (attempt.current !== current) return;
      }
      setPhase('failed');
      setError(
        `The sign-in finished, but ${name} was not renewed. Check that the browser is signed in to ${account}, then start over.`
      );
    },
    [account, credential.fileName, credential.provider, name]
  );

  const start = useCallback(async () => {
    const current = ++attempt.current;
    oauthState.current = '';
    setPhase('preparing');
    setUrl('');
    setCallback('');
    setError('');
    try {
      const [files, auth] = await Promise.all([authFilesApi.list(), oauthApi.startAuth(provider)]);
      if (attempt.current !== current) return;
      if (!auth.url || !auth.state) throw new Error('CPA returned no sign-in page. Try again.');
      before.current = snapshotCredentials(files.files ?? []);
      oauthState.current = auth.state;
      setUrl(auth.url);
      setPhase('ready');
    } catch (startError) {
      if (attempt.current !== current) return;
      setPhase('failed');
      setError(messageOf(startError));
    }
  }, [provider]);

  useEffect(() => {
    const timer = window.setTimeout(() => void start(), 0);
    return () => {
      window.clearTimeout(timer);
      attempt.current += 1;
      if (oauthState.current) void oauthApi.cancelSession(oauthState.current).catch(() => {});
    };
  }, [start]);

  // Signing in on the machine that runs CPA completes without a pasted address.
  useEffect(() => {
    if (phase !== 'ready') return;
    const current = attempt.current;
    const timer = window.setInterval(() => {
      const state = oauthState.current;
      if (!state) return;
      oauthApi.getAuthStatus(state).then(
        (response) => {
          if (attempt.current !== current || oauthState.current !== state) return;
          if (response.status === 'ok') void confirm(current);
          if (response.status === 'error') {
            oauthState.current = '';
            setPhase('failed');
            setError(response.error || 'The provider refused the sign-in. Start over.');
          }
        },
        () => {
          // A missed check is not a failure; the next one follows.
        }
      );
    }, STATUS_POLL_MS);
    return () => window.clearInterval(timer);
  }, [confirm, phase]);

  const submit = async (value: string) => {
    const problem = checkCallbackUrl(value, oauthState.current);
    if (problem) {
      setError(problem);
      return;
    }
    const current = attempt.current;
    const state = oauthState.current;
    setError('');
    setPhase('finishing');
    try {
      // 409 means CPA already received this callback.
      await oauthApi.submitCallback(provider, value.trim()).catch((submitError: unknown) => {
        if (statusOf(submitError) !== 409) throw submitError;
      });
      for (;;) {
        const response = await oauthApi.getAuthStatus(state);
        if (attempt.current !== current) return;
        if (response.status === 'ok') break;
        if (response.status === 'error') {
          throw new Error(response.error || 'The provider refused the sign-in.');
        }
        await wait(STATUS_POLL_MS / 2);
        if (attempt.current !== current) return;
      }
    } catch (submitError) {
      if (attempt.current !== current) return;
      oauthState.current = '';
      setPhase('failed');
      setError(messageOf(submitError));
      return;
    }
    await confirm(current);
  };

  const handleSubmit = (event: FormEvent) => {
    event.preventDefault();
    void submit(callback);
  };

  const copy = async () => {
    if (!(await copyToClipboard(url))) return;
    setCopied(true);
    window.setTimeout(() => setCopied(false), 1800);
  };

  const locked = phase !== 'ready';

  return (
    <Modal open onClose={onClose} title={`Sign in to ${name} again`} width={520}>
      {phase === 'done' ? (
        <div className={styles.done} role="status">
          <IconCheck size={20} />
          <p>
            <strong>{account}</strong> is signed in again.
          </p>
          <Button onClick={onClose}>Done</Button>
        </div>
      ) : (
        <form className={styles.form} onSubmit={handleSubmit}>
          <ol className={styles.steps}>
            <li>
              <p className={styles.step}>
                Open {providerLabel} and approve as <strong>{account}</strong>
                {typeof organization === 'string' &&
                  organization &&
                  !organization.includes('@') && (
                    <>
                      {' '}
                      in <strong>{organization}</strong>
                    </>
                  )}
                .
              </p>
              <div className={styles.linkActions}>
                <a
                  className={styles.open}
                  href={url || undefined}
                  target="_blank"
                  rel="noopener noreferrer"
                  aria-disabled={!url || locked}
                >
                  <IconExternalLink size={15} />
                  {phase === 'preparing' ? 'Preparing' : 'Open sign-in page'}
                </a>
                <button
                  type="button"
                  className={styles.copy}
                  onClick={() => void copy()}
                  disabled={!url || locked}
                >
                  <IconCopy size={14} />
                  {copied ? 'Copied' : 'Copy link'}
                </button>
              </div>
            </li>
            <li>
              <label className={styles.step} htmlFor="overview-sign-in-callback">
                Your browser then lands on a localhost page that may not load. Paste its address
                here.
              </label>
              <input
                id="overview-sign-in-callback"
                className={styles.input}
                value={callback}
                onChange={(event) => {
                  setCallback(event.target.value);
                  setError('');
                }}
                onPaste={(event) => {
                  const text = event.clipboardData.getData('text');
                  if (locked || checkCallbackUrl(text, oauthState.current)) return;
                  event.preventDefault();
                  setCallback(text.trim());
                  void submit(text);
                }}
                placeholder="http://localhost:…/callback?code=…"
                autoComplete="off"
                spellCheck={false}
                disabled={locked}
              />
            </li>
          </ol>
          {error && (
            <p className={styles.error} role="alert">
              {error}
            </p>
          )}
          <div className={styles.footer}>
            {phase === 'failed' ? (
              <Button type="button" onClick={() => void start()}>
                Start over
              </Button>
            ) : (
              <Button
                type="submit"
                disabled={locked || !callback.trim()}
                loading={phase === 'finishing'}
              >
                {phase === 'finishing' ? 'Signing in' : 'Finish sign-in'}
              </Button>
            )}
          </div>
        </form>
      )}
    </Modal>
  );
}
