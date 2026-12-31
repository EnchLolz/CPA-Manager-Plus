import { describe, expect, it } from 'vitest';
import type { AuthFileItem } from '@/types/authFile';
import { checkCallbackUrl, compareSignIn, signInProvider, snapshotCredentials } from './signIn';

const file = (name: string, last_refresh: string, provider = 'claude') =>
  ({ name, provider, type: provider, last_refresh }) as unknown as AuthFileItem;

describe('sign-in from the Overview', () => {
  const before = [
    file('claude-a.json', '2026-12-28T10:00:00Z'),
    file('claude-b.json', '2026-12-31T09:00:00Z'),
  ];
  const snapshot = snapshotCredentials(before);
  const compare = (files: AuthFileItem[]) =>
    compareSignIn(snapshot, files, 'claude-a.json', 'claude');

  it('confirms only a renewed target', () => {
    expect(compare([file('claude-a.json', '2026-12-31T12:00:00Z'), before[1]])).toEqual({
      status: 'renewed',
    });
    expect(compare(before)).toEqual({ status: 'pending' });
  });

  it('ignores background renewals and names a different account that was added', () => {
    const refreshed = file('claude-b.json', '2026-12-31T12:00:00Z');
    expect(compare([before[0], refreshed])).toEqual({ status: 'pending' });
    const added = file('claude-c.json', '2026-12-31T12:00:00Z');
    expect(compare([before[0], refreshed, added])).toEqual({
      status: 'other',
      fileName: 'claude-c.json',
    });
    expect(compare([...before, file('codex-c.json', '2026-12-31T12:00:00Z', 'codex')])).toEqual({
      status: 'pending',
    });
  });

  it('explains what is wrong with a pasted address', () => {
    const base = 'http://localhost:54545/callback';
    expect(checkCallbackUrl(` ${base}?code=abc&state=s1 `, 's1')).toBeNull();
    expect(checkCallbackUrl(`${base}#code=abc&state=s1`, 's1')).toBeNull();
    expect(checkCallbackUrl('abc', 's1')).toContain('full address');
    expect(checkCallbackUrl('https://claude.ai/oauth/authorize?state=s1', 's1')).toContain(
      'no sign-in code'
    );
    expect(checkCallbackUrl(`${base}?code=abc&state=old`, 's1')).toContain('earlier attempt');
    expect(
      checkCallbackUrl(`${base}?error=access_denied&error_description=Denied+by+user`, 's1')
    ).toContain('Denied by user');
  });

  it('maps account providers to their OAuth names', () => {
    expect(['claude', 'codex', 'kimi'].map(signInProvider)).toEqual(['anthropic', 'codex', null]);
  });
});
