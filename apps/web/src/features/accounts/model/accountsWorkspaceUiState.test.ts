import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import {
  DEFAULT_ACCOUNTS_WORKSPACE_UI_STATE,
  normalizeAccountsWorkspaceUiState,
  readAccountsWorkspaceUiState,
  writeAccountsWorkspaceUiState,
} from './accountsWorkspaceUiState';

type StorageLike = {
  getItem: (key: string) => string | null;
  setItem: (key: string, value: string) => void;
};

const createMemoryStorage = (): StorageLike => {
  const values = new Map<string, string>();
  return {
    getItem: (key) => values.get(key) ?? null,
    setItem: (key, value) => values.set(key, value),
  };
};

const originalWindow = (globalThis as { window?: unknown }).window;

describe('accountsWorkspaceUiState', () => {
  beforeEach(() => {
    (globalThis as { window?: unknown }).window = { localStorage: createMemoryStorage() };
  });

  afterEach(() => {
    if (originalWindow === undefined) delete (globalThis as { window?: unknown }).window;
    else (globalThis as { window?: unknown }).window = originalWindow;
  });

  it('persists safe workspace preferences', () => {
    const state = {
      ...DEFAULT_ACCOUNTS_WORKSPACE_UI_STATE,
      search: 'team-*',
      statusFilter: 'weekly_limited' as const,
      operationalFilter: 'cooldown' as const,
      accountSort: { key: 'name' as const, direction: 'asc' as const },
      pageSize: 20,
      accountDisplayMode: 'full' as const,
      layoutMode: 'grid' as const,
      oauthViewMode: 'diagram' as const,
    };
    writeAccountsWorkspaceUiState(state);
    expect(readAccountsWorkspaceUiState()).toEqual(state);
  });

  it('reads legacy preferences until the next save writes the CPAMP key', () => {
    const legacyKey = 'cpa_manager_accounts_workspace_ui_v1';
    const currentKey = 'cpamp_accounts_workspace_ui_v1';
    const legacy = JSON.stringify({ pageSize: 50, layoutMode: 'grid' });
    window.localStorage.setItem(legacyKey, legacy);

    const state = readAccountsWorkspaceUiState();
    expect(state).toMatchObject({ pageSize: 50, layoutMode: 'grid' });
    expect(window.localStorage.getItem(currentKey)).toBeNull();

    writeAccountsWorkspaceUiState({ ...state, pageSize: 20 });
    expect(window.localStorage.getItem(legacyKey)).toBe(legacy);
    expect(JSON.parse(window.localStorage.getItem(currentKey) ?? 'null')).toMatchObject({
      pageSize: 20,
      layoutMode: 'grid',
    });
    expect(readAccountsWorkspaceUiState().pageSize).toBe(20);
  });

  it('drops unsupported persisted values', () => {
    expect(
      normalizeAccountsWorkspaceUiState({
        statusFilter: 'secret',
        operationalFilter: 'unknown',
        accountSort: { key: 'bad', direction: 'sideways' },
        pageSize: 999,
        quotaFocused: true,
        layoutMode: 'invalid-mode',
        oauthViewMode: 'invalid-mode',
      })
    ).toEqual(DEFAULT_ACCOUNTS_WORKSPACE_UI_STATE);
  });

  it('defaults oauthViewMode for legacy stored preferences and normalizes before writing', () => {
    window.localStorage.setItem(
      'cpamp_accounts_workspace_ui_v1',
      JSON.stringify({ layoutMode: 'grid', oauthViewMode: 'diagram' })
    );
    expect(readAccountsWorkspaceUiState()).toMatchObject({
      layoutMode: 'grid',
      oauthViewMode: 'diagram',
    });

    window.localStorage.setItem(
      'cpamp_accounts_workspace_ui_v1',
      JSON.stringify({ layoutMode: 'grid' })
    );
    expect(readAccountsWorkspaceUiState()).toMatchObject({
      layoutMode: 'grid',
      oauthViewMode: 'list',
    });

    expect(normalizeAccountsWorkspaceUiState({ oauthViewMode: 'unknown' }).oauthViewMode).toBe(
      'list'
    );

    writeAccountsWorkspaceUiState({
      ...DEFAULT_ACCOUNTS_WORKSPACE_UI_STATE,
      oauthViewMode: 'diagram',
    });
    expect(
      JSON.parse(window.localStorage.getItem('cpamp_accounts_workspace_ui_v1') ?? '{}')
        .oauthViewMode
    ).toBe('diagram');
  });

  it('persists and normalizes remaining-time sort preferences', () => {
    const state = {
      ...DEFAULT_ACCOUNTS_WORKSPACE_UI_STATE,
      accountSort: { key: 'remaining' as const, direction: 'asc' as const },
    };
    writeAccountsWorkspaceUiState(state);
    expect(readAccountsWorkspaceUiState().accountSort).toEqual({
      key: 'remaining',
      direction: 'asc',
    });
    expect(
      normalizeAccountsWorkspaceUiState({
        accountSort: { key: 'remaining', direction: 'desc' },
      }).accountSort
    ).toEqual({ key: 'remaining', direction: 'desc' });
  });

  it('normalizes legacy single-value and multi-value plan filters', () => {
    expect(normalizeAccountsWorkspaceUiState({ planFilter: 'pro' }).planFilter).toEqual(['pro']);
    expect(normalizeAccountsWorkspaceUiState({ planFilter: 'all' }).planFilter).toEqual([]);
    expect(normalizeAccountsWorkspaceUiState({ planFilter: 'pro, plus , pro' }).planFilter).toEqual([
      'pro',
      'plus',
    ]);
    expect(
      normalizeAccountsWorkspaceUiState({ planFilter: ['pro', 'all', 'plus', 'pro', ''] }).planFilter
    ).toEqual(['pro', 'plus']);
  });
});
