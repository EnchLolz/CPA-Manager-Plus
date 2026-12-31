import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { AuthFileItem } from '@/types';
import {
  acknowledgeAccountCredentialMutationMarkers,
  clearAccountCredentialMutationMarkersForTests,
  createAccountCredentialMutationBaseline,
  hasAccountCredentialMutationEvidence,
  listAccountCredentialMutationMarkers,
  recordAccountCredentialMutationMarker,
  resolveAccountCredentialMutationFiles,
} from './accountCredentialMutationMarker';

const createMemoryStorage = (): Storage => {
  const values = new Map<string, string>();
  return {
    get length() {
      return values.size;
    },
    clear: () => values.clear(),
    getItem: (key) => values.get(key) ?? null,
    key: (index) => Array.from(values.keys())[index] ?? null,
    removeItem: (key) => values.delete(key),
    setItem: (key, value) => values.set(key, value),
  };
};

describe('account credential mutation markers', () => {
  beforeEach(() => {
    vi.stubGlobal('window', { sessionStorage: createMemoryStorage() });
    clearAccountCredentialMutationMarkersForTests();
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('stores only opaque connection fingerprints and normalized provider metadata', () => {
    const createdAtMs = Date.now();
    const marker = recordAccountCredentialMutationMarker({
      connectionFingerprint: 'v1:opaque-connection',
      provider: 'Grok',
      createdAtMs,
    });

    expect(marker).toMatchObject({
      connectionFingerprint: 'v1:opaque-connection',
      provider: 'xai',
      createdAtMs,
    });
    const rawStorage = window.sessionStorage.getItem('cpa.accounts.credential-mutation-markers.v3');
    expect(rawStorage).toContain('v1:opaque-connection');
    expect(rawStorage).not.toContain('http://');
    expect(rawStorage).not.toContain('management-key');
  });

  it('maps OAuth endpoint names to the Accounts provider identity', () => {
    recordAccountCredentialMutationMarker({
      connectionFingerprint: 'connection-a',
      provider: 'anthropic',
      createdAtMs: Date.now(),
    });

    expect(listAccountCredentialMutationMarkers('connection-a')[0]?.provider).toBe('claude');
  });

  it('isolates markers by connection and acknowledges only consumed ids', () => {
    const first = recordAccountCredentialMutationMarker({
      connectionFingerprint: 'connection-a',
      provider: 'codex',
      createdAtMs: Date.now(),
    });
    recordAccountCredentialMutationMarker({
      connectionFingerprint: 'connection-b',
      provider: 'codex',
      createdAtMs: Date.now(),
    });

    expect(listAccountCredentialMutationMarkers('connection-a')).toEqual([first]);
    acknowledgeAccountCredentialMutationMarkers(first ? [first.id] : []);
    expect(listAccountCredentialMutationMarkers('connection-a')).toEqual([]);
    expect(listAccountCredentialMutationMarkers('connection-b')).toHaveLength(1);
  });

  it('requires post-baseline credential evidence for OAuth markers', () => {
    const existing = [
      {
        id: 'runtime-a',
        name: 'codex-a.json',
        provider: 'codex',
        authIndex: 'auth-a',
        account_id: 'account-a',
        modified: 1_000,
      },
      {
        id: 'runtime-b',
        name: 'codex-b.json',
        provider: 'codex',
        authIndex: 'auth-b',
        account_id: 'account-b',
        modified: 1_000,
      },
    ] as AuthFileItem[];
    const baseline = createAccountCredentialMutationBaseline(existing, 'codex');
    const marker = recordAccountCredentialMutationMarker({
      connectionFingerprint: 'connection-a',
      provider: 'codex',
      baseline,
      requireObservedMutation: true,
      createdAtMs: Date.now(),
    });
    expect(marker).not.toBeNull();
    expect(hasAccountCredentialMutationEvidence(marker!, existing)).toBe(false);
    expect(resolveAccountCredentialMutationFiles(marker!, existing)).toEqual([]);
    expect(
      hasAccountCredentialMutationEvidence(marker!, [
        { ...existing[0], status_message: 'token_expired' },
        existing[1],
      ])
    ).toBe(false);

    const created = {
      id: 'runtime-c',
      name: 'codex-c.json',
      provider: 'codex',
      authIndex: 'auth-c',
      account_id: 'account-c',
      modified: 2_000,
    } as AuthFileItem;
    expect(hasAccountCredentialMutationEvidence(marker!, [...existing, created])).toBe(true);
    expect(resolveAccountCredentialMutationFiles(marker!, [...existing, created])).toEqual([
      created,
    ]);
  });

  it('resolves new credentials by stable identity instead of file name', () => {
    const baselineFiles = [
      {
        id: 'runtime-a',
        name: 'shared.json',
        provider: 'codex',
        authIndex: 'auth-a',
        account_id: 'account-a',
      },
      {
        id: 'runtime-b',
        name: 'codex-b.json',
        provider: 'codex',
        authIndex: 'auth-b',
        account_id: 'account-b',
      },
    ] as AuthFileItem[];
    const baseline = createAccountCredentialMutationBaseline(baselineFiles, 'codex');
    const marker = recordAccountCredentialMutationMarker({
      connectionFingerprint: 'connection-a',
      provider: 'codex',
      baseline,
      requireObservedMutation: true,
      createdAtMs: Date.now(),
    });
    const currentFiles = [
      ...baselineFiles,
      {
        id: 'runtime-c',
        name: 'shared.json',
        provider: 'codex',
        authIndex: 'auth-c',
        account_id: 'account-c',
      },
    ] as AuthFileItem[];

    expect(resolveAccountCredentialMutationFiles(marker!, currentFiles)).toEqual([currentFiles[2]]);
    expect(hasAccountCredentialMutationEvidence(marker!, currentFiles)).toBe(true);
    expect(
      resolveAccountCredentialMutationFiles(marker!, [
        ...baselineFiles,
        {
          id: 'runtime-claude',
          name: 'claude.json',
          provider: 'claude',
          authIndex: 'auth-claude',
          account_id: 'account-claude',
        } as AuthFileItem,
      ])
    ).toEqual([]);
  });

  it('fails closed when an OAuth marker has no captured baseline', () => {
    expect(
      recordAccountCredentialMutationMarker({
        connectionFingerprint: 'connection-a',
        provider: 'codex',
        requireObservedMutation: true,
        createdAtMs: Date.now(),
      })
    ).toBeNull();
  });

  it('does not treat a missing Codex member snapshot as a new credential', () => {
    const baselineFile = {
      name: 'alice.json',
      id: 'runtime-alice',
      provider: 'codex',
      account_id: 'workspace-1',
      account: 'alice@example.com',
      authIndex: 'auth-a',
    } as AuthFileItem;
    const baseline = createAccountCredentialMutationBaseline([baselineFile], 'codex');
    const marker = recordAccountCredentialMutationMarker({
      connectionFingerprint: 'connection-a',
      provider: 'codex',
      baseline,
      requireObservedMutation: true,
      createdAtMs: Date.now(),
    });

    expect(
      hasAccountCredentialMutationEvidence(marker!, [
        { ...baselineFile, account: undefined } as AuthFileItem,
      ])
    ).toBe(false);
  });

  it('matches credentials across multi-entry plugin candidate providers when baseline covers all candidates', () => {
    const baselineFiles = [
      {
        id: 'runtime-wb-old',
        name: 'workbuddy-old.json',
        provider: 'workbuddy',
        authIndex: 'auth-wb-old',
        account_id: 'wb-account-1',
      },
    ] as AuthFileItem[];
    const baseline = createAccountCredentialMutationBaseline(
      baselineFiles,
      'workbuddy',
      ['workbuddy', 'workbuddy-ai']
    );
    expect(baseline).toEqual({
      provider: 'workbuddy',
      providers: ['workbuddy', 'workbuddy-ai'],
      credentials: [
        {
          identityKey: JSON.stringify(['workbuddy', 'wb-account-1', 'workbuddy-old.json', 'runtime-wb-old', 'auth-wb-old']),
          credentialRefreshAtMs: 0,
          updatedAtMs: 0,
          statusMessage: '',
        },
      ],
    });

    const marker = recordAccountCredentialMutationMarker({
      connectionFingerprint: 'connection-a',
      provider: 'workbuddy',
      matchProviders: ['workbuddy', 'workbuddy-ai'],
      baseline,
      requireObservedMutation: true,
      createdAtMs: Date.now(),
    });
    expect(marker?.providers).toEqual(['workbuddy', 'workbuddy-ai']);

    // Existing baseline workbuddy credential alone is not a new mutation.
    expect(hasAccountCredentialMutationEvidence(marker!, baselineFiles)).toBe(false);

    // A new credential saved under primary 'workbuddy' after workbuddy-ai OAuth matches.
    const newPrimaryFile = {
      id: 'runtime-wb-new',
      name: 'workbuddy-new.json',
      provider: 'workbuddy',
      authIndex: 'auth-wb-new',
      account_id: 'wb-account-2',
    } as AuthFileItem;
    expect(resolveAccountCredentialMutationFiles(marker!, [...baselineFiles, newPrimaryFile])).toEqual([
      newPrimaryFile,
    ]);

    // A new credential saved directly under 'workbuddy-ai' also matches.
    const newEntryFile = {
      id: 'runtime-wb-ai-new',
      name: 'workbuddy-ai-new.json',
      provider: 'workbuddy-ai',
      authIndex: 'auth-wb-ai-new',
      account_id: 'wb-ai-account-1',
    } as AuthFileItem;
    expect(resolveAccountCredentialMutationFiles(marker!, [...baselineFiles, newEntryFile])).toEqual([
      newEntryFile,
    ]);

    // Fails closed if baseline did not cover every candidate provider in matchProviders.
    const singleBaseline = createAccountCredentialMutationBaseline(baselineFiles, 'workbuddy-ai');
    expect(
      recordAccountCredentialMutationMarker({
        connectionFingerprint: 'connection-a',
        provider: 'workbuddy',
        matchProviders: ['workbuddy', 'workbuddy-ai'],
        baseline: singleBaseline,
        requireObservedMutation: true,
        createdAtMs: Date.now(),
      })
    ).toBeNull();
  });

  it('normalizes mixed-case provider candidates case-insensitively and rejects control characters', () => {
    const baseline = createAccountCredentialMutationBaseline(
      [],
      '  ZCode-Zai  ',
      ['ZCODE-ZAI', 'ZCode-Quota', 'zcode-zai']
    );
    expect(baseline).toEqual({
      provider: 'zcode-zai',
      providers: ['zcode-zai', 'zcode-quota'],
      credentials: [],
    });

    const marker = recordAccountCredentialMutationMarker({
      connectionFingerprint: 'connection-a',
      provider: '  ZCODE-ZAI ',
      matchProviders: ['zcode-zai', 'ZCODE-QUOTA'],
      baseline,
      requireObservedMutation: true,
      createdAtMs: Date.now(),
    });
    expect(marker?.provider).toBe('zcode-zai');
    expect(marker?.providers).toEqual(['zcode-zai', 'zcode-quota']);

    expect(
      recordAccountCredentialMutationMarker({
        connectionFingerprint: 'connection-a',
        provider: 'bad\nprovider',
        createdAtMs: Date.now(),
      })
    ).toBeNull();
  });
});
