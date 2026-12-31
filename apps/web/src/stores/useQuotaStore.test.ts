import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type {
  AntigravityQuotaState,
  ClaudeQuotaState,
  CodexQuotaState,
  KimiQuotaState,
  XaiQuotaState,
} from '@/types';

type StorageLike = {
  getItem: (key: string) => string | null;
  setItem: (key: string, value: string) => void;
  removeItem: (key: string) => void;
  clear: () => void;
};

const createMemoryStorage = (): StorageLike => {
  const store = new Map<string, string>();
  return {
    getItem: (key) => (store.has(key) ? (store.get(key) as string) : null),
    setItem: (key, value) => {
      store.set(key, value);
    },
    removeItem: (key) => {
      store.delete(key);
    },
    clear: () => {
      store.clear();
    },
  };
};

const readPersistedQuotaState = async () => {
  const { STORAGE_KEY_QUOTA_CACHE } = await import('@/utils/constants');
  const { obfuscatedStorage } = await import('@/services/storage/secureStorage');
  const persisted = obfuscatedStorage.getItem<{
    state?: {
      antigravityQuota?: Record<string, AntigravityQuotaState>;
      claudeQuota?: Record<string, ClaudeQuotaState>;
      codexQuota?: Record<string, CodexQuotaState>;
      kimiQuota?: Record<string, KimiQuotaState>;
      xaiQuota?: Record<string, XaiQuotaState>;
    };
  }>(STORAGE_KEY_QUOTA_CACHE);
  return persisted?.state ?? {};
};

const readPersistedQuotaScope = async () => {
  const { STORAGE_KEY_QUOTA_CACHE } = await import('@/utils/constants');
  const { obfuscatedStorage } = await import('@/services/storage/secureStorage');
  const persisted = obfuscatedStorage.getItem<{
    state?: { cacheScope?: string };
  }>(STORAGE_KEY_QUOTA_CACHE);
  return persisted?.state?.cacheScope ?? '';
};

describe('useQuotaStore persistence', () => {
  let storage: StorageLike;

  beforeEach(() => {
    vi.resetModules();
    storage = createMemoryStorage();
    vi.stubGlobal('localStorage', storage);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('persists manually fetched Codex success and error states', async () => {
    const { useQuotaStore } = await import('./useQuotaStore');

    useQuotaStore.getState().setCodexQuota({
      manual: {
        status: 'success',
        windows: [],
        authFileKey: 'manual',
        authFileIdentityVerified: true,
        fetchedAtMs: 2_000,
      },
      observed: {
        status: 'success',
        windows: [],
        authFileKey: 'observed',
        authFileIdentityVerified: true,
        observedFromUsageHeaders: true,
        observedAtMs: 1_000,
      },
      failed: {
        status: 'error',
        windows: [],
        error: 'failed',
        errorStatus: 401,
        authFileKey: 'failed',
        authFileIdentityVerified: true,
      },
      loading: {
        status: 'loading',
        windows: [],
      },
    });

    const persisted = await readPersistedQuotaState();
    expect(Object.keys(persisted.codexQuota ?? {})).toEqual(['manual', 'failed']);
    expect(persisted.codexQuota?.failed).toMatchObject({
      status: 'error',
      error: 'failed',
      errorStatus: 401,
    });
  });

  it('restores a Claude retry deadline and its previous quota after a page reload', async () => {
    const { useQuotaStore } = await import('./useQuotaStore');
    useQuotaStore.getState().setClaudeQuota({
      throttled: {
        status: 'error', errorStatus: 429, error: 'Rate limited',
        authFileKey: 'throttled', authFileIdentityVerified: true,
        fetchedAtMs: 1_000, failedAtMs: 2_000, retryAtMs: 74_000,
        windows: [{ id: 'seven-day', label: 'Weekly', usedPercent: 0, resetLabel: 'tomorrow' }],
      },
    });
    vi.resetModules();
    const { useQuotaStore: hydrated } = await import('./useQuotaStore');
    expect(hydrated.getState().claudeQuota.throttled).toMatchObject({
      errorStatus: 429, retryAtMs: 74_000, fetchedAtMs: 1_000,
      windows: [{ id: 'seven-day', usedPercent: 0 }],
    });
  });

  it('persists success and error states for every quota provider', async () => {
    const { useQuotaStore } = await import('./useQuotaStore');

    useQuotaStore.getState().setClaudeQuota({
      claudeSuccess: {
        status: 'success',
        windows: [],
        authFileKey: 'claudeSuccess',
        authFileIdentityVerified: true,
      },
      claudeError: {
        status: 'error',
        windows: [],
        error: 'claude failed',
        errorStatus: 500,
        authFileKey: 'claudeError',
        authFileIdentityVerified: true,
      },
      claudeLoading: { status: 'loading', windows: [] },
    });
    useQuotaStore.getState().setAntigravityQuota({
      antigravitySuccess: {
        status: 'success',
        groups: [],
        authFileKey: 'antigravitySuccess',
        authFileIdentityVerified: true,
      },
      antigravityError: {
        status: 'error',
        groups: [],
        error: 'antigravity failed',
        authFileKey: 'antigravityError',
        authFileIdentityVerified: true,
      },
      antigravityLoading: { status: 'loading', groups: [] },
    });
    useQuotaStore.getState().setKimiQuota({
      kimiSuccess: {
        status: 'success',
        rows: [],
        authFileKey: 'kimiSuccess',
        authFileIdentityVerified: true,
      },
      kimiError: {
        status: 'error',
        rows: [],
        error: 'kimi failed',
        authFileKey: 'kimiError',
        authFileIdentityVerified: true,
      },
      kimiLoading: { status: 'loading', rows: [] },
    });
    useQuotaStore.getState().setXaiQuota({
      xaiSuccess: {
        status: 'success',
        billing: null,
        authFileKey: 'xaiSuccess',
        authFileIdentityVerified: true,
      },
      xaiError: {
        status: 'error',
        billing: null,
        error: 'xai failed',
        authFileKey: 'xaiError',
        authFileIdentityVerified: true,
      },
      xaiLoading: { status: 'loading', billing: null },
    });

    const persisted = await readPersistedQuotaState();

    expect(Object.keys(persisted.claudeQuota ?? {})).toEqual(['claudeSuccess', 'claudeError']);
    expect(Object.keys(persisted.antigravityQuota ?? {})).toEqual([
      'antigravitySuccess',
      'antigravityError',
    ]);
    expect(Object.keys(persisted.kimiQuota ?? {})).toEqual(['kimiSuccess', 'kimiError']);
    expect(Object.keys(persisted.xaiQuota ?? {})).toEqual(['xaiSuccess', 'xaiError']);
  });

  it('drops legacy and unverified quota cache entries while canonicalizing verified keys', async () => {
    const { useQuotaStore } = await import('./useQuotaStore');

    useQuotaStore.getState().setClaudeQuota({
      legacy: { status: 'success', windows: [] },
      unverified: {
        status: 'success',
        windows: [],
        authFileKey: 'unverified',
        authFileIdentityVerified: false,
      },
      oldFilenameKey: {
        status: 'success',
        windows: [],
        authFileKey: 'canonical-credential-key',
        authFileIdentityVerified: true,
      },
    });

    const persisted = await readPersistedQuotaState();
    expect(Object.keys(persisted.claudeQuota ?? {})).toEqual(['canonical-credential-key']);
  });

  it('hydrates persisted quota success and error states', async () => {
    const { useQuotaStore } = await import('./useQuotaStore');

    useQuotaStore.getState().setCodexQuota({
      failed: {
        status: 'error',
        windows: [],
        error: 'failed',
        errorStatus: 401,
        authFileKey: 'failed',
        authFileIdentityVerified: true,
      },
    });
    useQuotaStore.getState().setClaudeQuota({
      claudeSuccess: {
        status: 'success',
        windows: [],
        authFileKey: 'claudeSuccess',
        authFileIdentityVerified: true,
      },
    });

    vi.resetModules();
    const { useQuotaStore: hydratedQuotaStore } = await import('./useQuotaStore');

    expect(hydratedQuotaStore.getState().codexQuota.failed).toMatchObject({
      status: 'error',
      errorStatus: 401,
    });
    expect(hydratedQuotaStore.getState().claudeQuota.claudeSuccess).toMatchObject({
      status: 'success',
    });
  });

  it('normalizes legacy scalar Codex spend-control limits while hydrating quota cache', async () => {
    const { STORAGE_KEY_QUOTA_CACHE } = await import('@/utils/constants');
    const { obfuscatedStorage } = await import('@/services/storage/secureStorage');

    obfuscatedStorage.setItem(STORAGE_KEY_QUOTA_CACHE, {
      state: {
        cacheScope: 'legacy-scope',
        codexQuota: {
          legacyCodex: {
            status: 'success',
            windows: [],
            authFileKey: 'legacy-codex',
            authFileIdentityVerified: true,
            fetchedAtMs: 2_000,
            spendControlReached: true,
            spendControlIndividualLimit: 200,
          },
          canonicalCodex: {
            status: 'success',
            windows: [],
            authFileKey: 'canonical-codex',
            authFileIdentityVerified: true,
            fetchedAtMs: 3_000,
            spendControlReached: true,
            spendControlIndividualLimit: {
              source: 'workspace_spend_controls',
              unit: 'credit',
              limit: '100',
              used: '100',
              remaining: '0',
              usedPercent: 100,
              remainingPercent: 0,
              resetAfterSeconds: 3600,
              resetAtMs: 1_793_491_200_000,
            },
          },
        },
      },
      version: 0,
    });

    vi.resetModules();
    const { useQuotaStore: hydratedQuotaStore } = await import('./useQuotaStore');

    expect(hydratedQuotaStore.getState().codexQuota['legacy-codex']).toMatchObject({
      status: 'success',
      spendControlReached: true,
      spendControlIndividualLimit: {
        source: null,
        unit: null,
        limit: '200',
        used: null,
        remaining: null,
        usedPercent: null,
        remainingPercent: null,
        resetAfterSeconds: null,
        resetAtMs: null,
      },
    });
    expect(
      hydratedQuotaStore.getState().codexQuota['canonical-codex'].spendControlIndividualLimit
    ).toEqual({
      source: 'workspace_spend_controls',
      unit: 'credit',
      limit: '100',
      used: '100',
      remaining: '0',
      usedPercent: 100,
      remainingPercent: 0,
      resetAfterSeconds: 3600,
      resetAtMs: 1_793_491_200_000,
    });
  });

  it('clears quota state and persisted quota cache together', async () => {
    const { useQuotaStore } = await import('./useQuotaStore');

    useQuotaStore.getState().setCodexQuota({
      manual: {
        status: 'success',
        windows: [],
        authFileKey: 'manual',
        authFileIdentityVerified: true,
        fetchedAtMs: 2_000,
      },
    });

    useQuotaStore.getState().clearQuotaCache();

    expect(useQuotaStore.getState().codexQuota).toEqual({});
    expect(await readPersistedQuotaState()).toMatchObject({
      antigravityQuota: {},
      claudeQuota: {},
      codexQuota: {},
      kimiQuota: {},
      xaiQuota: {},
    });
  });

  it('keeps quota for the same connection scope and clears it when the scope changes', async () => {
    const { useQuotaStore } = await import('./useQuotaStore');

    useQuotaStore.getState().activateQuotaCacheScope('scope-a');
    useQuotaStore.getState().setCodexQuota({
      manual: {
        status: 'success',
        windows: [],
        authFileKey: 'manual',
        authFileIdentityVerified: true,
        fetchedAtMs: 2_000,
      },
    });
    const generation = useQuotaStore.getState().cacheGeneration;

    useQuotaStore.getState().activateQuotaCacheScope('scope-a');
    expect(useQuotaStore.getState().cacheGeneration).toBe(generation);
    expect(Object.keys(useQuotaStore.getState().codexQuota)).toEqual(['manual']);

    useQuotaStore.getState().activateQuotaCacheScope('scope-b');
    expect(useQuotaStore.getState().cacheGeneration).toBe(generation + 1);
    expect(useQuotaStore.getState().codexQuota).toEqual({});
    expect(await readPersistedQuotaScope()).toBe('scope-b');
  });

  it('rejects stale async commits after the connection scope changes', async () => {
    const { captureQuotaCacheGeneration, commitIfQuotaCacheCurrent, useQuotaStore } =
      await import('./useQuotaStore');

    useQuotaStore.getState().activateQuotaCacheScope('scope-a');
    const staleGeneration = captureQuotaCacheGeneration();
    useQuotaStore.getState().activateQuotaCacheScope('scope-b');

    let committed = false;
    expect(
      commitIfQuotaCacheCurrent(staleGeneration, () => {
        committed = true;
      })
    ).toBe(false);
    expect(committed).toBe(false);
  });

  it('stores, persists, and clears genericQuota across scope switches', async () => {
    const { useQuotaStore } = await import('./useQuotaStore');

    useQuotaStore.getState().activateQuotaCacheScope('scope-generic-a');
    useQuotaStore.getState().setGenericQuota({
      'acme.json': {
        status: 'success',
        pluginId: 'acme-quota',
        provider: 'acme-ai',
        subscription: { plan: 'pro', tierName: 'Pro', tierId: 'pro-1' },
        summary: [{ key: 'balance', label: 'Balance', value: 12.5, format: 'currency', currency: 'USD' }],
        groups: [],
        authFileKey: 'acme.json',
        authFileIdentityVerified: true,
        fetchedAtMs: 5_000,
      },
    });

    expect(useQuotaStore.getState().genericQuota['acme.json']?.status).toBe('success');
    useQuotaStore.getState().clearQuotaCache();
    expect(useQuotaStore.getState().genericQuota).toEqual({});
  });

  it('keeps Antigravity validation URLs transient across persist and rehydrate even when embedded in error text', async () => {
    // Re-import after vi.resetModules() to exercise persistence hydration boundary.
    const { useQuotaStore } = await import('./useQuotaStore');
    const verifyUrl = 'https://accounts.google.com/signin/continue?sarp=1&scc=1&plt=ephemeral';

    useQuotaStore.getState().activateQuotaCacheScope('scope-ag-transient');
    useQuotaStore.getState().setAntigravityQuota({
      'ag.json': {
        status: 'error',
        groups: [
          {
            id: 'gemini',
            label: 'Gemini',
            models: ['gemini-2.5-pro'],
            buckets: [
              {
                id: 'gemini-5h',
                label: '5h',
                remainingFraction: 0.7,
                resetTime: '2026-12-25T00:00:00Z',
              },
            ],
          },
        ],
        error: `Verify your account to continue: ${verifyUrl}`,
        errorStatus: 403,
        validation: {
          url: verifyUrl,
          kind: 'validation',
        },
        authFileKey: 'ag.json',
        authFileIdentityVerified: true,
        failedAtMs: 5_000,
      },
    });

    expect(useQuotaStore.getState().antigravityQuota['ag.json']?.validation?.url).toBe(verifyUrl);

    const persisted = (await readPersistedQuotaState()) as {
      antigravityQuota?: Record<string, { groups?: unknown[]; validation?: unknown; error?: string }>;
    };
    expect(persisted.antigravityQuota?.['ag.json']?.groups).toHaveLength(1);
    expect(persisted.antigravityQuota?.['ag.json']?.error).toBe('Verify your account to continue');
    expect(persisted.antigravityQuota?.['ag.json']?.error).not.toContain('accounts.google.com');
    expect(persisted.antigravityQuota?.['ag.json']?.validation).toBeUndefined();

    // Full rehydrate round trip: reload module and verify no URL returns on hydration.
    vi.resetModules();
    const { useQuotaStore: rehydratedStore } = await import('./useQuotaStore');
    await rehydratedStore.persist.rehydrate();
    const hydrated = rehydratedStore.getState().antigravityQuota['ag.json'];
    expect(hydrated?.groups).toHaveLength(1);
    expect(hydrated?.validation).toBeUndefined();
    expect(hydrated?.error).toBe('Verify your account to continue');
    expect(hydrated?.error).not.toContain('accounts.google.com');
  });

  it('strips rejected Antigravity validation URLs containing sensitive query params across persist and rehydrate', async () => {
    const { useQuotaStore } = await import('./useQuotaStore');
    const rejectedUrl =
      'https://accounts.google.com/signin/continue?sarp=1&access_token=super-secret-value';

    useQuotaStore.getState().activateQuotaCacheScope('scope-ag-rejected-url');
    useQuotaStore.getState().setAntigravityQuota({
      'ag-rejected.json': {
        status: 'error',
        groups: [
          {
            id: 'gemini',
            label: 'Gemini',
            models: ['gemini-2.5-pro'],
            buckets: [
              {
                id: 'gemini-5h',
                label: '5h',
                remainingFraction: 0.7,
                resetTime: '2026-12-25T00:00:00Z',
              },
            ],
          },
        ],
        error: `Verify your account to continue: ${rejectedUrl}`,
        errorStatus: 403,
        authFileKey: 'ag-rejected.json',
        authFileIdentityVerified: true,
        failedAtMs: 5_000,
      },
    });

    const persisted = (await readPersistedQuotaState()) as {
      antigravityQuota?: Record<string, { groups?: unknown[]; validation?: unknown; error?: string }>;
    };
    expect(persisted.antigravityQuota?.['ag-rejected.json']?.error).toBe(
      'Verify your account to continue'
    );
    expect(persisted.antigravityQuota?.['ag-rejected.json']?.error).not.toContain(
      'accounts.google.com'
    );
    expect(persisted.antigravityQuota?.['ag-rejected.json']?.error).not.toContain(
      'super-secret-value'
    );

    vi.resetModules();
    const { useQuotaStore: rehydratedStore } = await import('./useQuotaStore');
    await rehydratedStore.persist.rehydrate();
    const hydrated = rehydratedStore.getState().antigravityQuota['ag-rejected.json'];
    expect(hydrated?.groups).toHaveLength(1);
    expect(hydrated?.validation).toBeUndefined();
    expect(hydrated?.error).toBe('Verify your account to continue');
    expect(hydrated?.error).not.toContain('accounts.google.com');
    expect(hydrated?.error).not.toContain('super-secret-value');
  });

  it('strips Unicode-escaped Antigravity validation URLs in raw JSON errors across persist and rehydrate', async () => {
    const { useQuotaStore } = await import('./useQuotaStore');
    const rawJsonError =
      '{"error":{"details":[{"metadata":{"validation_url":"https\\u003a\\u002f\\u002faccounts.google.com\\u002fsignin\\u002fcontinue\\u003fsarp\\u003d1\\u0026access_token\\u003dsuper-secret-value"}}]}}';

    useQuotaStore.getState().activateQuotaCacheScope('scope-ag-unicode-escaped-url');
    useQuotaStore.getState().setAntigravityQuota({
      'ag-unicode-rejected.json': {
        status: 'error',
        groups: [
          {
            id: 'gemini',
            label: 'Gemini',
            models: ['gemini-2.5-pro'],
            buckets: [
              {
                id: 'gemini-5h',
                label: '5h',
                remainingFraction: 0.7,
                resetTime: '2026-12-25T00:00:00Z',
              },
            ],
          },
        ],
        error: rawJsonError,
        errorStatus: 403,
        authFileKey: 'ag-unicode-rejected.json',
        authFileIdentityVerified: true,
        failedAtMs: 5_000,
      },
    });

    const persisted = (await readPersistedQuotaState()) as {
      antigravityQuota?: Record<string, { groups?: unknown[]; validation?: unknown; error?: string }>;
    };
    expect(persisted.antigravityQuota?.['ag-unicode-rejected.json']?.error).not.toContain(
      'accounts.google.com'
    );
    expect(persisted.antigravityQuota?.['ag-unicode-rejected.json']?.error).not.toContain(
      'super-secret-value'
    );
    expect(persisted.antigravityQuota?.['ag-unicode-rejected.json']?.validation).toBeUndefined();

    vi.resetModules();
    const { useQuotaStore: rehydratedStore } = await import('./useQuotaStore');
    await rehydratedStore.persist.rehydrate();
    const hydrated = rehydratedStore.getState().antigravityQuota['ag-unicode-rejected.json'];
    expect(hydrated?.groups).toHaveLength(1);
    expect(hydrated?.validation).toBeUndefined();
    expect(hydrated?.error).not.toContain('accounts.google.com');
    expect(hydrated?.error).not.toContain('super-secret-value');
  });

  it('strips structured validation_url values containing embedded JSON escapes like \\n across persist and rehydrate', async () => {
    const { useQuotaStore } = await import('./useQuotaStore');
    const rawJsonError =
      '{"error":{"details":[{"metadata":{"validation_url":"https\\u003a\\u002f\\u002faccounts.google.com\\u002fsignin\\u002fcontinue\\n?sarp=1&access_token=super-secret-value"}}]}}';

    useQuotaStore.getState().activateQuotaCacheScope('scope-ag-escaped-newline-url');
    useQuotaStore.getState().setAntigravityQuota({
      'ag-escaped-newline.json': {
        status: 'error',
        groups: [
          {
            id: 'gemini',
            label: 'Gemini',
            models: ['gemini-2.5-pro'],
            buckets: [
              {
                id: 'gemini-5h',
                label: '5h',
                remainingFraction: 0.7,
                resetTime: '2026-12-25T00:00:00Z',
              },
            ],
          },
        ],
        error: rawJsonError,
        errorStatus: 403,
        authFileKey: 'ag-escaped-newline.json',
        authFileIdentityVerified: true,
        failedAtMs: 5_000,
      },
    });

    const persisted = (await readPersistedQuotaState()) as {
      antigravityQuota?: Record<string, { groups?: unknown[]; validation?: unknown; error?: string }>;
    };
    expect(persisted.antigravityQuota?.['ag-escaped-newline.json']?.error).toBe(
      '{"error":{"details":[{"metadata":{"validation_url":""}}]}}'
    );
    expect(persisted.antigravityQuota?.['ag-escaped-newline.json']?.error).not.toContain(
      'accounts.google.com'
    );
    expect(persisted.antigravityQuota?.['ag-escaped-newline.json']?.error).not.toContain(
      'super-secret-value'
    );
    expect(persisted.antigravityQuota?.['ag-escaped-newline.json']?.validation).toBeUndefined();

    vi.resetModules();
    const { useQuotaStore: rehydratedStore } = await import('./useQuotaStore');
    await rehydratedStore.persist.rehydrate();
    const hydrated = rehydratedStore.getState().antigravityQuota['ag-escaped-newline.json'];
    expect(hydrated?.groups).toHaveLength(1);
    expect(hydrated?.validation).toBeUndefined();
    expect(hydrated?.error).toBe('{"error":{"details":[{"metadata":{"validation_url":""}}]}}');
    expect(hydrated?.error).not.toContain('accounts.google.com');
    expect(hydrated?.error).not.toContain('super-secret-value');
  });

  it('strips structured JSON URL values even when the property key is Unicode-escaped across persist and rehydrate', async () => {
    const { useQuotaStore } = await import('./useQuotaStore');
    const rawJsonError =
      '{"error":{"details":[{"metadata":{"validation\\u005furl":"https\\u003a\\u002f\\u002faccounts.google.com\\u002fsignin\\u002fcontinue\\n?sarp=1&access_token=super-secret-value"}}]}}';

    useQuotaStore.getState().activateQuotaCacheScope('scope-ag-escaped-key-url');
    useQuotaStore.getState().setAntigravityQuota({
      'ag-escaped-key.json': {
        status: 'error',
        groups: [
          {
            id: 'gemini',
            label: 'Gemini',
            models: ['gemini-2.5-pro'],
            buckets: [
              {
                id: 'gemini-5h',
                label: '5h',
                remainingFraction: 0.7,
                resetTime: '2026-12-25T00:00:00Z',
              },
            ],
          },
        ],
        error: rawJsonError,
        errorStatus: 403,
        authFileKey: 'ag-escaped-key.json',
        authFileIdentityVerified: true,
        failedAtMs: 5_000,
      },
    });

    const persisted = (await readPersistedQuotaState()) as {
      antigravityQuota?: Record<string, { groups?: unknown[]; validation?: unknown; error?: string }>;
    };
    expect(persisted.antigravityQuota?.['ag-escaped-key.json']?.error).toBe(
      '{"error":{"details":[{"metadata":{"validation\\u005furl":""}}]}}'
    );
    expect(persisted.antigravityQuota?.['ag-escaped-key.json']?.error).not.toContain(
      'accounts.google.com'
    );
    expect(persisted.antigravityQuota?.['ag-escaped-key.json']?.error).not.toContain(
      'super-secret-value'
    );
    expect(persisted.antigravityQuota?.['ag-escaped-key.json']?.validation).toBeUndefined();

    vi.resetModules();
    const { useQuotaStore: rehydratedStore } = await import('./useQuotaStore');
    await rehydratedStore.persist.rehydrate();
    const hydrated = rehydratedStore.getState().antigravityQuota['ag-escaped-key.json'];
    expect(hydrated?.groups).toHaveLength(1);
    expect(hydrated?.validation).toBeUndefined();
    expect(hydrated?.error).toBe(
      '{"error":{"details":[{"metadata":{"validation\\u005furl":""}}]}}'
    );
    expect(hydrated?.error).not.toContain('accounts.google.com');
    expect(hydrated?.error).not.toContain('super-secret-value');
  });
});
