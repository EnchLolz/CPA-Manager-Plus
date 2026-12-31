/**
 * Signing an account in again from the Overview (personal fork).
 *
 * CPA saves the login under whichever account was used in the browser, so a
 * finished sign-in does not prove the intended credential was renewed. These
 * helpers compare the credential list from before and after.
 */
import type { AuthFileItem } from '@/types/authFile';
import {
  readAuthFileCredentialRefreshAtMs,
  readAuthFileUpdatedAtMs,
} from '@/features/accounts/model/accountQuotaSummary';

// Providers whose sign-in ends on a local callback address that can be pasted.
const SIGN_IN_PROVIDERS: Record<string, string> = {
  claude: 'anthropic',
  codex: 'codex',
  antigravity: 'antigravity',
};

export const signInProvider = (provider: string): string | null =>
  SIGN_IN_PROVIDERS[provider] ?? null;

const renewedAt = (file: AuthFileItem): number =>
  Math.max(readAuthFileCredentialRefreshAtMs(file) ?? 0, readAuthFileUpdatedAtMs(file) ?? 0);

export type SignInSnapshot = ReadonlyMap<string, number>;

export const snapshotCredentials = (files: readonly AuthFileItem[]): SignInSnapshot =>
  new Map(files.map((file) => [file.name, renewedAt(file)]));

export type SignInOutcome =
  | { status: 'renewed' }
  | { status: 'other'; fileName: string }
  | { status: 'pending' };

export const compareSignIn = (
  before: SignInSnapshot,
  files: readonly AuthFileItem[],
  targetFileName: string,
  provider: string
): SignInOutcome => {
  const changed = files.filter((file) => renewedAt(file) > (before.get(file.name) ?? -1));
  if (changed.some((file) => file.name === targetFileName)) return { status: 'renewed' };
  // CPA renews other logins in the background, so only a new file is evidence
  // that a different account was used.
  const added = changed.find(
    (file) => !before.has(file.name) && (file.provider ?? file.type) === provider
  );
  return added ? { status: 'other', fileName: added.name } : { status: 'pending' };
};

/** Null when the text can be submitted; otherwise what is wrong with it. */
export const checkCallbackUrl = (value: string, state: string): string | null => {
  let url: URL;
  try {
    url = new URL(value.trim());
  } catch {
    return 'Paste the full address, starting with http://localhost.';
  }
  const params = new URLSearchParams(url.search);
  new URLSearchParams(url.hash.replace(/^#/, '')).forEach((v, k) => params.append(k, v));
  if (params.get('error')) {
    return `The provider refused the sign-in: ${params.get('error_description') || params.get('error')}.`;
  }
  if (!params.get('code')) {
    return 'That address has no sign-in code. Copy it from the page you land on after approving.';
  }
  if (state && params.get('state') && params.get('state') !== state) {
    return 'That address is from an earlier attempt. Open the sign-in page again.';
  }
  return null;
};
