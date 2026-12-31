import type { TFunction } from 'i18next';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import {
  ANTIGRAVITY_CONFIG,
  CLAUDE_CONFIG,
  CODEX_CONFIG,
  KIMI_CONFIG,
  XAI_CONFIG,
} from '@/components/quota';
import {
  fetchAntigravityQuota,
  fetchClaudeQuota,
  fetchCodexQuota,
  fetchKimiQuota,
  fetchXaiQuota,
  parseGenericQuotaResponse,
} from '@/utils/quota';
import zhCN from '@/i18n/locales/zh-CN.json';
import zhTW from '@/i18n/locales/zh-TW.json';
import type {
  AntigravityQuotaState,
  AuthFileItem,
  ClaudeQuotaState,
  CodexQuotaState,
  XaiBillingSummary,
} from '@/types';
import { getQuotaCredentialStoreKey } from '@/utils/quota/credentialScope';
import type { MonitoringAccountQuotaTarget } from '@/features/monitoring/accountOverviewQuotaTargets';
import type {
  AccountQuotaEntry,
  AccountQuotaState,
} from '@/features/monitoring/components/accountOverviewPresentation';
import type {
  MonitoringAccountRow,
  MonitoringApiKeyRow,
  MonitoringEventRow,
} from '@/features/monitoring/hooks/useMonitoringData';
import {
  buildAccountOptions,
  buildAccountOverviewColumns,
  buildPrimarySummaryCards,
  getAccountQuotaProviderLabel,
  buildAccountQuotaEntryFromProviderState,
  buildCachedAccountQuotaEntry,
  buildApiKeyOptionsFromRows,
  buildChannelOptionsFromValues,
  buildAccountQuotaRefreshFailureEntry,
  buildObservedCodexAccountQuotaEntry,
  buildMonitoringInitialStateFromQuery,
  buildModelOptionsFromValues,
  buildProviderOptionsFromValues,
  buildSyncPriceModels,
  mergeObservedAccountQuotaEntry,
  mergeObservedAccountQuotaState,
  mergeSharedAccountQuotaState,
  updateMonitoringAccountQuotaStateByRowId,
  type MonitoringQuotaStores,
} from './monitoringCenterPageModel';
import { getDefaultMonitoringCenterUiState } from '@/features/monitoring/monitoringCenterUiState';

vi.mock('@/utils/quota', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/utils/quota')>();
  return {
    ...actual,
    fetchAntigravityQuota: vi.fn(),
    fetchClaudeQuota: vi.fn(),
    fetchCodexQuota: vi.fn(),
    fetchKimiQuota: vi.fn(),
    fetchXaiQuota: vi.fn(),
  };
});

const t = ((key: string, options?: Record<string, unknown>) => {
  const copy: Record<string, string> = {
    'antigravity_quota.title': 'Antigravity Quota',
    'claude_quota.title': 'Claude Quota',
    'plans.label': 'Plan',
    'plans.claude.pro': 'Pro',
    'claude_quota.extra_usage_label': 'Extra Usage',
    'claude_quota.empty_windows': 'No Claude quota data',
    'claude_quota.five_hour': '5-hour limit',
    'codex_quota.title': 'Codex Quota',
    'codex_quota.empty_windows': 'No Codex quota data',
    'plans.codex.free': 'Free',
    'codex_quota.monthly_window': 'Monthly limit',
    'codex_quota.window_usage_duration': '{{used}} / {{total}} used',
    'kimi_quota.title': 'Kimi Quota',
    'kimi_quota.empty_data': 'No Kimi quota data',
    'xai_quota.title': 'xAI Quota',
    'xai_quota.empty_data': 'No xAI quota data',
    'xai_quota.monthly_limit': 'Monthly billing limit',
    'xai_quota.monthly_credits': 'Monthly credits',
    'xai_quota.weekly_limit': 'Weekly limit',
    'xai_quota.used_percent': 'Used {{percent}}',
    'xai_quota.product_usage': '{{product}} usage',
    'xai_quota.pay_as_you_go_label': 'Pay-as-you-go',
    'xai_quota.on_demand_cap': 'On-demand cap',
    'xai_quota.usage_amount': '{{remaining}} / {{limit}} remaining',
    'xai_quota.partial_data': 'Some billing data is unavailable. Reason: {{details}}',
    'xai_quota.partial_unknown': 'The cause could not be determined',
    'xai_quota.official_api_health':
      'Official xAI API identity is reachable. Billing and remaining quota are unavailable for this OAuth credential.',
    'xai_quota.diagnostic_protocol_changed':
      'The billing endpoint returned data that cannot currently be recognized',
  };
  let value = copy[key] ?? key;
  Object.entries(options ?? {}).forEach(([name, replacement]) => {
    value = value.replace(`{{${name}}}`, String(replacement));
  });
  return value;
}) as TFunction;

describe('monitoringCenterPageModel price sync', () => {
  it('syncs canonical and resolved identities while preserving saved suffix prices', () => {
    const rows = [
      {
        model: 'deepseek-v4-flash',
        requestedModel: 'deepseek-v4-flash(max)',
        resolvedModel: 'resolved-deepseek-v4-flash',
      },
    ] as MonitoringEventRow[];

    expect(
      buildSyncPriceModels(rows, {
        'deepseek-v4-flash(low)': { prompt: 1, completion: 2, cache: 0.5 },
      })
    ).toEqual(['deepseek-v4-flash', 'deepseek-v4-flash(low)', 'resolved-deepseek-v4-flash']);
  });
});

const createTarget = (
  overrides: Partial<MonitoringAccountQuotaTarget>
): MonitoringAccountQuotaTarget => ({
  key: overrides.key ?? 'claude::1::auth.json',
  provider: overrides.provider ?? 'claude',
  ...(overrides.pluginId ? { pluginId: overrides.pluginId } : {}),
  ...(overrides.quotaProvider ? { quotaProvider: overrides.quotaProvider } : {}),
  authIndex: overrides.authIndex ?? '1',
  authLabel: overrides.authLabel ?? 'Auth',
  fileName: overrides.fileName ?? 'auth.json',
  file: overrides.file ?? {
    name: overrides.fileName ?? 'auth.json',
    type: overrides.provider ?? 'claude',
    authIndex: overrides.authIndex ?? '1',
  },
  accountId: overrides.accountId ?? null,
  planType: overrides.planType ?? null,
});

const buildEntryFromMockedProviderFetch = async (
  target: MonitoringAccountQuotaTarget,
  translate: TFunction
): Promise<AccountQuotaEntry> => {
  let entry: AccountQuotaEntry | null = null;
  switch (target.provider) {
    case 'antigravity': {
      const data = await fetchAntigravityQuota(target.file, translate);
      entry = buildAccountQuotaEntryFromProviderState(
        target,
        ANTIGRAVITY_CONFIG.buildSuccessState(data, target.file),
        translate
      );
      break;
    }
    case 'claude': {
      const data = await fetchClaudeQuota(target.file, translate);
      entry = buildAccountQuotaEntryFromProviderState(
        target,
        CLAUDE_CONFIG.buildSuccessState(data, target.file),
        translate
      );
      break;
    }
    case 'codex': {
      const data = await fetchCodexQuota(target.file, translate);
      entry = buildAccountQuotaEntryFromProviderState(
        target,
        CODEX_CONFIG.buildSuccessState(data, target.file),
        translate
      );
      break;
    }
    case 'kimi': {
      const data = await fetchKimiQuota(target.file, translate);
      entry = buildAccountQuotaEntryFromProviderState(
        target,
        KIMI_CONFIG.buildSuccessState(data, target.file),
        translate
      );
      break;
    }
    case 'xai': {
      const data = await fetchXaiQuota(target.file, translate);
      entry = buildAccountQuotaEntryFromProviderState(
        target,
        XAI_CONFIG.buildSuccessState(data, target.file),
        translate
      );
      break;
    }
  }
  if (!entry) throw new Error(`No quota entry for ${target.provider}`);
  return entry;
};

const emptyQuotaStores = (): MonitoringQuotaStores => ({
  antigravityQuota: {},
  claudeQuota: {},
  codexQuota: {},
  kimiQuota: {},
  xaiQuota: {},
});

const codexState = (
  file: MonitoringAccountQuotaTarget['file'],
  usedPercent: number,
  fetchedAtMs = 1_000
): CodexQuotaState => ({
  status: 'success',
  authFileKey: getQuotaCredentialStoreKey(file),
  authFileName: file.name,
  authIndex: String(file.authIndex ?? file['auth_index'] ?? ''),
  authFileIdentityVerified: true,
  fetchedAtMs,
  quotaInventoryObserved: true,
  windows: [
    {
      id: 'weekly',
      label: 'Weekly',
      usedPercent,
      resetLabel: 'tomorrow',
    },
  ],
});

const claudeState = (
  file: MonitoringAccountQuotaTarget['file'],
  usedPercent: number,
  status: ClaudeQuotaState['status'] = 'success'
): ClaudeQuotaState => ({
  status,
  authFileKey: getQuotaCredentialStoreKey(file),
  authFileName: file.name,
  authIndex: String(file.authIndex ?? file['auth_index'] ?? ''),
  authFileIdentityVerified: true,
  fetchedAtMs: 1_000,
  windows: [
    {
      id: 'five-hour',
      label: '5-hour',
      usedPercent,
      resetLabel: 'tomorrow',
    },
  ],
  ...(status === 'error'
    ? { error: 'temporary failure', errorStatus: 503, failedAtMs: 2_000 }
    : {}),
});

const createMergeAccountQuotaEntry = (
  resetLabel: string,
  resetAtMs: number | null,
  resetAccuracy: AccountQuotaEntry['windows'][number]['resetAccuracy'] = 'unknown'
): AccountQuotaEntry => ({
  key: 'codex::merge::codex.json',
  provider: 'codex',
  providerLabel: 'Codex Quota',
  authLabel: 'Auth',
  fileName: 'codex.json',
  planType: 'plus',
  windows: [
    {
      id: 'monthly',
      label: 'Monthly limit',
      remainingPercent: 50,
      resetLabel,
      resetAtMs,
      resetAccuracy,
      usageLabel: 'Used 50%',
    },
  ],
});

const createAccountRow = (
  account: string,
  overrides: Partial<MonitoringAccountRow> = {}
): MonitoringAccountRow => ({
  id: account,
  account,
  displayAccount: account,
  accountMasked: account,
  authLabels: [],
  authIndices: [],
  channels: [],
  totalCalls: 1,
  successCalls: 1,
  failureCalls: 0,
  successRate: 1,
  inputTokens: 1,
  outputTokens: 1,
  cachedTokens: 0,
  cacheReadTokens: 0,
  cacheCreationTokens: 0,
  totalTokens: 2,
  totalCost: 0,
  averageLatencyMs: null,
  lastSeenAt: 1,
  recentPattern: [],
  models: [],
  ...overrides,
});

const createApiKeyRow = (
  apiKeyHash: string,
  label: string,
  overrides: Partial<MonitoringApiKeyRow> = {}
): MonitoringApiKeyRow => ({
  id: apiKeyHash,
  apiKeyHash,
  apiKeyLabel: label,
  apiKeyMasked: label,
  isUnknown: false,
  authLabels: [],
  sourceLabels: [],
  channels: [],
  totalCalls: 1,
  successCalls: 1,
  failureCalls: 0,
  successRate: 1,
  inputTokens: 1,
  outputTokens: 1,
  cachedTokens: 0,
  cacheReadTokens: 0,
  cacheCreationTokens: 0,
  totalTokens: 2,
  totalCost: 0,
  averageLatencyMs: null,
  lastSeenAt: 1,
  models: [],
  ...overrides,
});

describe('monitoringCenterPageModel filter options', () => {
  it('keeps Chinese compact all-filter labels contextual', () => {
    const keys = [
      'filter_all_accounts_short',
      'filter_all_providers_short',
      'filter_all_models_short',
      'filter_all_channels_short',
      'filter_all_api_keys_short',
      'filter_all_statuses_short',
    ] as const;

    expect(keys.map((key) => zhCN.monitoring[key])).toEqual([
      '全部账号',
      '全部提供方',
      '全部模型',
      '全部渠道',
      '全部调用方密钥',
      '全部状态',
    ]);
    expect(keys.map((key) => zhTW.monitoring[key])).toEqual([
      '全部帳號',
      '全部提供方',
      '全部模型',
      '全部渠道',
      '全部呼叫方密鑰',
      '全部狀態',
    ]);
    expect(new Set(keys.map((key) => zhCN.monitoring[key])).size).toBe(keys.length);
    expect(new Set(keys.map((key) => zhTW.monitoring[key])).size).toBe(keys.length);
  });

  it('maps usage analytics drilldown query into initial realtime filters', () => {
    const initialState = {
      ...getDefaultMonitoringCenterUiState(),
      searchInput: 'retained search',
    };
    const state = buildMonitoringInitialStateFromQuery(
      '?from_ms=1780000000000&to_ms=1780003600000&model=gpt-4o&api_key_hash=abcdef1234&status=failed&provider=OpenAI&auth_file=codex-auth.json&project_id=project-1&request_type=codex&search=req-42&min_latency_ms=10000&cache_status=hit',
      initialState
    );

    expect(state).toMatchObject({
      activeDataTab: 'realtime',
      timeRange: 'custom',
      selectedModel: 'gpt-4o',
      selectedApiKeyHash: 'abcdef1234',
      selectedStatus: 'failed',
      selectedProvider: 'OpenAI',
      searchInput: 'req-42',
    });
    expect(state.customStartInput).toBeTruthy();
    expect(state.customEndInput).toBeTruthy();
  });

  it('keeps sub-minute drilldown ranges valid after minute-precision formatting', () => {
    const fromMs = new Date(2026, 7, 28, 10, 5, 10, 0).getTime();
    const toMs = new Date(2026, 7, 28, 10, 5, 50, 0).getTime();
    const state = buildMonitoringInitialStateFromQuery(
      `?from_ms=${fromMs}&to_ms=${toMs}`,
      getDefaultMonitoringCenterUiState()
    );
    expect(state.timeRange).toBe('custom');
    expect(state.customStartInput).toBe('2026-08-28T10:05');
    expect(new Date(state.customEndInput).getTime()).toBeGreaterThan(
      new Date(state.customStartInput).getTime()
    );
  });

  it('keeps alternate candidates when a dynamic filter already has a selected value', () => {
    expect(
      buildProviderOptionsFromValues(['codex', 'gemini'], 'codex', t).map((item) => item.value)
    ).toEqual(['all', 'codex', 'gemini']);
    expect(
      buildAccountOptions(
        [createAccountRow('alice@example.com'), createAccountRow('bob@example.com')],
        'alice@example.com',
        t
      ).map((item) => item.value)
    ).toEqual(['all', 'alice@example.com', 'bob@example.com']);
    expect(
      buildModelOptionsFromValues(['gpt-a', 'gpt-b'], 'gpt-a', t).map((item) => item.value)
    ).toEqual(['all', 'gpt-a', 'gpt-b']);
    expect(
      buildChannelOptionsFromValues(['Primary', 'Backup'], 'Primary', t).map((item) => item.value)
    ).toEqual(['all', 'Backup', 'Primary']);
    expect(
      buildApiKeyOptionsFromRows(
        [createApiKeyRow('key-a', 'Key A'), createApiKeyRow('key-b', 'Key B')],
        'key-a',
        t
      ).map((item) => item.value)
    ).toEqual(['all', 'key-a', 'key-b']);
  });

  it('uses account row filter values for account options', () => {
    expect(
      buildAccountOptions(
        [
          createAccountRow('OpenAI Compatible', {
            filterValue: 'auth:openai-auth',
          }),
        ],
        'auth:openai-auth',
        t
      ).map((item) => item.value)
    ).toEqual(['all', 'auth:openai-auth']);
  });

  it('renders same-email provider account options as distinct selectable scopes', () => {
    const options = buildAccountOptions(
      [
        createAccountRow('same@example.com', {
          id: 'codex-row',
          provider: 'codex',
          channels: ['Codex'],
          filterValue: 'auth:codex-auth',
        }),
        createAccountRow('same@example.com', {
          id: 'antigravity-row',
          provider: 'antigravity',
          channels: ['Antigravity'],
          filterValue: 'auth:antigravity-auth',
        }),
      ],
      'all',
      t,
      'full'
    );

    expect(options).toMatchObject([
      { value: 'all' },
      { value: 'auth:antigravity-auth', label: 'same@example.com / Antigravity' },
      { value: 'auth:codex-auth', label: 'same@example.com / Codex' },
    ]);
  });
  it('formats apiKey options with displayName and resolves apiKeyDisplayMap fallback for selected zero-traffic key', () => {
    const displayMap = new Map([
      [
        'hash-selected',
        {
          label: 'Production',
          masked: 'cpamp_sk_…2f85',
          displayName: 'Production (cpamp_sk_…2f85)',
          apiKeyId: 'key_prod',
          maskedPreview: 'cpamp_sk_…2f85',
        },
      ],
    ]);
    const options = buildApiKeyOptionsFromRows(
      [
        createApiKeyRow('hash-revoked', 'Old Key', {
          apiKeyMasked: 'cpamp_sk_…old1',
          apiKeyDisplayName: 'Old Key (cpamp_sk_…old1) · Revoked',
          apiKeyIsRevoked: true,
        }),
      ],
      'hash-selected',
      t,
      displayMap
    );
    expect(options).toEqual([
      { value: 'all', label: 'monitoring.filter_all_api_keys' },
      { value: 'hash-revoked', label: 'Old Key (cpamp_sk_…old1) · Revoked' },
      { value: 'hash-selected', label: 'Production (cpamp_sk_…2f85)' },
    ]);

    const initialFromApiKeyId = buildMonitoringInitialStateFromQuery(
      '?apiKeyId=key_prod',
      {
        ...getDefaultMonitoringCenterUiState(),
        selectedApiKeyHash: 'stale-hash',
        activeDataTab: 'accounts',
      }
    );
    expect(initialFromApiKeyId.selectedApiKeyHash).toBe('all');
    expect(initialFromApiKeyId.activeDataTab).toBe('realtime');

    const initialFromTabAndAccount = buildMonitoringInitialStateFromQuery(
      '?tab=accounts&account=acct-1&channel=ch-1',
      {
        ...getDefaultMonitoringCenterUiState(),
        activeDataTab: 'realtime',
      }
    );
    expect(initialFromTabAndAccount.activeDataTab).toBe('accounts');
    expect(initialFromTabAndAccount.selectedAccount).toBe('acct-1');
    expect(initialFromTabAndAccount.selectedChannel).toBe('ch-1');

    const initialFromProviderUnknown = buildMonitoringInitialStateFromQuery(
      '?from_ms=1700000000000&to_ms=1700003600000&provider=unknown',
      getDefaultMonitoringCenterUiState()
    );
    expect(initialFromProviderUnknown.selectedProvider).toBe('unknown');
    expect(initialFromProviderUnknown.activeDataTab).toBe('realtime');
  });

  it('parses repeated api_key_hashes, keeps legacy single-key compatibility, and preserves multi-selected options', () => {
    const previousState = {
      ...getDefaultMonitoringCenterUiState(),
      selectedApiKeyHash: 'hash-old-a',
      selectedApiKeyHashes: ['hash-old-a', 'hash-old-b'],
    };
    const multiState = buildMonitoringInitialStateFromQuery(
      '?api_key_hashes=HASH-A&api_key_hashes=hash-b&api_key_hashes=hash-a&model=gpt-4o',
      previousState
    );
    expect(multiState.selectedApiKeyHash).toBe('hash-a');
    expect(multiState.selectedApiKeyHashes).toEqual(['hash-a', 'hash-b']);
    expect(multiState.selectedModel).toBe('gpt-4o');
    expect(multiState.activeDataTab).toBe('realtime');

    const clearedState = buildMonitoringInitialStateFromQuery('?api_key_hashes=', previousState);
    expect(clearedState.selectedApiKeyHash).toBe('all');
    expect(clearedState.selectedApiKeyHashes).toBeUndefined();

    for (const legacyKey of ['api_key_hash', 'apiKey']) {
      const legacyState = buildMonitoringInitialStateFromQuery(
        `?${legacyKey}=hash-legacy`,
        previousState
      );
      expect(legacyState.selectedApiKeyHash).toBe('hash-legacy');
      expect(legacyState.selectedApiKeyHashes).toBeUndefined();
    }

    const sentinelState = buildMonitoringInitialStateFromQuery(
      '?api_key_hashes=hash-a&api_key_hashes=__no_matching_api_key_id__',
      previousState
    );
    expect(sentinelState.selectedApiKeyHash).toBe('__no_matching_api_key_id__');
    expect(sentinelState.selectedApiKeyHashes).toBeUndefined();

    const displayMap = new Map([
      [
        'hash-zero-a',
        {
          label: 'Zero A',
          masked: 'cpamp_sk_…000a',
          displayName: 'Zero A (cpamp_sk_…000a)',
          apiKeyId: 'key_a',
          maskedPreview: 'cpamp_sk_…000a',
        },
      ],
      [
        'hash-zero-b',
        {
          label: 'Zero B',
          masked: 'cpamp_sk_…000b',
          displayName: 'Zero B (cpamp_sk_…000b)',
          apiKeyId: 'key_b',
          maskedPreview: 'cpamp_sk_…000b',
        },
      ],
    ]);
    const options = buildApiKeyOptionsFromRows(
      [createApiKeyRow('hash-active', 'Active Key')],
      'hash-zero-a',
      t,
      displayMap,
      undefined,
      ['hash-zero-a', 'hash-zero-b']
    );
    expect(options).toEqual([
      { value: 'all', label: 'monitoring.filter_all_api_keys' },
      { value: 'hash-active', label: 'Active Key' },
      { value: 'hash-zero-a', label: 'Zero A (cpamp_sk_…000a)' },
      { value: 'hash-zero-b', label: 'Zero B (cpamp_sk_…000b)' },
    ]);
  });
});

describe('monitoringCenterPageModel account quota', () => {
  beforeEach(() => {
    vi.mocked(fetchAntigravityQuota).mockReset();
    vi.mocked(fetchClaudeQuota).mockReset();
    vi.mocked(fetchCodexQuota).mockReset();
    vi.mocked(fetchKimiQuota).mockReset();
    vi.mocked(fetchXaiQuota).mockReset();
  });

  it('updates quota refresh state only for the selected provider-scoped row id', () => {
    const antigravityState: AccountQuotaState = {
      status: 'error',
      targetKey: 'antigravity-target',
      entries: [],
      error: 'antigravity-error',
      failedAtMs: 100,
      lastRefreshedAt: 90,
    };
    const states: Record<string, AccountQuotaState> = {
      'codex-row': {
        status: 'success',
        targetKey: 'codex-target',
        entries: [],
        error: '',
        lastRefreshedAt: 80,
      },
      'antigravity-row': antigravityState,
    };
    const codexLoadingState: AccountQuotaState = {
      status: 'loading',
      targetKey: 'codex-target',
      entries: [],
      error: '',
    };

    const next = updateMonitoringAccountQuotaStateByRowId(states, 'codex-row', codexLoadingState);

    expect(next['codex-row']).toBe(codexLoadingState);
    expect(next['antigravity-row']).toBe(antigravityState);
    expect(next['antigravity-row']).toMatchObject({
      status: 'error',
      error: 'antigravity-error',
      failedAtMs: 100,
      lastRefreshedAt: 90,
    });
  });

  it('derives a Monitoring entry from the credential-scoped shared Provider state', () => {
    const file = {
      name: 'codex-shared.json',
      type: 'codex',
      provider: 'codex',
      authIndex: '1',
      account: 'same@example.com',
    };
    const target = createTarget({
      key: 'codex::1::codex-shared.json',
      provider: 'codex',
      authIndex: '1',
      fileName: file.name,
      file,
    });
    const stores = emptyQuotaStores();
    stores.codexQuota[getQuotaCredentialStoreKey(file)] = codexState(file, 25, 2_000);

    const entry = buildCachedAccountQuotaEntry(target, stores, t);

    expect(fetchCodexQuota).not.toHaveBeenCalled();
    expect(entry).toMatchObject({
      key: target.key,
      provider: 'codex',
      fetchedAtMs: 2_000,
      windows: [{ id: 'weekly', remainingPercent: 75 }],
    });
  });

  it('isolates same-email credentials across providers and same-provider files', () => {
    const codexFile = {
      name: 'codex.json',
      type: 'codex',
      provider: 'codex',
      authIndex: '1',
      account: 'same@example.com',
    };
    const antigravityFile = {
      name: 'antigravity.json',
      type: 'antigravity',
      provider: 'antigravity',
      authIndex: '1',
      account: 'same@example.com',
    };
    const firstCodexFile = { ...codexFile, name: 'shared.json', authIndex: '1' };
    const secondCodexFile = { ...codexFile, name: 'shared.json', authIndex: '2' };
    const stores = emptyQuotaStores();
    stores.codexQuota[getQuotaCredentialStoreKey(firstCodexFile)] = codexState(firstCodexFile, 10);
    stores.codexQuota[getQuotaCredentialStoreKey(secondCodexFile)] = codexState(
      secondCodexFile,
      80
    );
    const antigravityState: AntigravityQuotaState = {
      status: 'success',
      authFileKey: getQuotaCredentialStoreKey(antigravityFile),
      authFileName: antigravityFile.name,
      authIndex: '1',
      authFileIdentityVerified: true,
      groups: [
        {
          id: 'agent',
          label: 'Agent',
          buckets: [{ id: 'daily', label: 'Daily', remainingFraction: 0.4 }],
        },
      ],
    };
    stores.antigravityQuota[getQuotaCredentialStoreKey(antigravityFile)] = antigravityState;

    const firstCodexEntry = buildCachedAccountQuotaEntry(
      createTarget({
        key: 'codex::1::shared.json',
        provider: 'codex',
        authIndex: '1',
        fileName: firstCodexFile.name,
        file: firstCodexFile,
      }),
      stores,
      t
    );
    const secondCodexEntry = buildCachedAccountQuotaEntry(
      createTarget({
        key: 'codex::2::shared.json',
        provider: 'codex',
        authIndex: '2',
        fileName: secondCodexFile.name,
        file: secondCodexFile,
      }),
      stores,
      t
    );
    const antigravityEntry = buildCachedAccountQuotaEntry(
      createTarget({
        key: 'antigravity::1::antigravity.json',
        provider: 'antigravity',
        authIndex: '1',
        fileName: antigravityFile.name,
        file: antigravityFile,
      }),
      stores,
      t
    );

    expect(firstCodexEntry?.windows[0]?.remainingPercent).toBe(90);
    expect(secondCodexEntry?.windows[0]?.remainingPercent).toBe(20);
    expect(antigravityEntry?.windows[0]?.remainingPercent).toBe(40);
  });

  it('uses shared Provider quota as the base while preserving partial Header evidence', () => {
    const file = {
      name: 'codex-header.json',
      type: 'codex',
      provider: 'codex',
      authIndex: '1',
    };
    const target = createTarget({
      key: 'codex::1::codex-header.json',
      provider: 'codex',
      authIndex: '1',
      fileName: file.name,
      file,
    });
    const stores = emptyQuotaStores();
    stores.codexQuota[getQuotaCredentialStoreKey(file)] = {
      ...codexState(file, 20),
      windows: [
        {
          id: 'weekly',
          label: 'Weekly',
          usedPercent: 20,
          resetLabel: 'tomorrow',
          limitWindowSeconds: 604_800,
        },
        {
          id: 'monthly',
          label: 'Monthly',
          usedPercent: 10,
          resetLabel: 'next month',
          limitWindowSeconds: 2_592_000,
        },
      ],
    };
    const sharedEntry = buildCachedAccountQuotaEntry(target, stores, t);
    if (!sharedEntry) throw new Error('expected cached Provider entry');
    const sharedState = mergeSharedAccountQuotaState(undefined, [target], [sharedEntry]);
    const observedEntry: AccountQuotaEntry = {
      ...sharedEntry,
      planType: 'plus',
      observedAtMs: 2_000,
      observedFromUsageHeaders: true,
      windows: [
        {
          id: 'weekly',
          label: 'Weekly',
          remainingPercent: 50,
          resetLabel: 'later today',
          resetAtMs: 2_500,
          resetAccuracy: 'exact',
          usageLabel: null,
        },
      ],
    };

    const finalState = mergeObservedAccountQuotaState(sharedState, [target], [observedEntry]);
    const finalWindows = finalState?.entries[0]?.windows ?? [];

    expect(finalState?.entries[0]).toMatchObject({
      fetchedAtMs: 1_000,
      observedAtMs: 2_000,
      observedFromUsageHeaders: true,
    });
    expect(finalWindows).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ id: 'weekly', remainingPercent: 50 }),
        expect.objectContaining({ id: 'monthly', remainingPercent: 90 }),
      ])
    );
    expect(stores.codexQuota[getQuotaCredentialStoreKey(file)]?.windows).toHaveLength(2);
  });

  it('does not let an older Header overwrite a newer Provider quota', () => {
    const activeEntry: AccountQuotaEntry = {
      ...createMergeAccountQuotaEntry('-', null),
      fetchedAtMs: 2_000,
      windows: [
        {
          id: 'weekly',
          label: 'Weekly limit',
          remainingPercent: 50,
          resetLabel: 'tomorrow',
          usageLabel: 'Used 50%',
        },
        {
          id: 'monthly',
          label: 'Monthly limit',
          remainingPercent: 80,
          resetLabel: 'next month',
          usageLabel: 'Used 20%',
        },
      ],
    };
    const observedEntry: AccountQuotaEntry = {
      ...activeEntry,
      observedAtMs: 1_000,
      observedFromUsageHeaders: true,
      windows: [
        {
          id: 'weekly',
          label: 'Weekly limit',
          remainingPercent: 80,
          resetLabel: 'later today',
          usageLabel: 'Used 20%',
        },
      ],
    };

    const merged = mergeObservedAccountQuotaEntry(activeEntry, observedEntry);

    expect(merged).toBe(activeEntry);
    expect(merged?.windows).toEqual(activeEntry.windows);
  });

  it('keeps a shared refresh failure visible with the previous Provider quota', () => {
    const file = {
      name: 'claude-failure.json',
      type: 'claude',
      provider: 'claude',
      authIndex: '1',
    };
    const target = createTarget({
      key: 'claude::1::claude-failure.json',
      provider: 'claude',
      authIndex: '1',
      fileName: file.name,
      file,
    });
    const stores = emptyQuotaStores();
    const failedState = claudeState(file, 25, 'error');
    stores.claudeQuota[getQuotaCredentialStoreKey(file)] = failedState;

    const entry = buildCachedAccountQuotaEntry(target, stores, t);
    const state = mergeSharedAccountQuotaState(undefined, [target], entry ? [entry] : []);

    expect(entry).toMatchObject({
      error: 'temporary failure',
      errorStatus: 503,
      windows: [{ id: 'five-hour', remainingPercent: 75 }],
      failedAtMs: 2_000,
    });
    expect(state).toMatchObject({
      status: 'error',
      entries: [{ windows: [{ remainingPercent: 75 }] }],
    });
  });

  it('maps Claude usage windows into account quota entries', async () => {
    vi.mocked(fetchClaudeQuota).mockResolvedValue({
      quotaInventoryObserved: true,
      windows: [
        {
          id: 'five-hour',
          label: '5-hour limit',
          labelKey: 'claude_quota.five_hour',
          usedPercent: 40,
          resetLabel: '05/20 12:00',
          resetAtMs: Date.parse('2026-05-20T12:00:00Z'),
          resetAccuracy: 'exact',
        },
        {
          id: 'weekly-scoped-fable%205%20max',
          label: 'Fable 5 Max',
          usedPercent: 100,
          resetLabel: '05/27 12:00',
        },
      ],
      planType: 'plan_pro',
      extraUsage: {
        is_enabled: true,
        used_credits: 150,
        monthly_limit: 500,
        utilization: null,
      },
    });

    const entry = await buildEntryFromMockedProviderFetch(createTarget({ provider: 'claude' }), t);

    expect(entry).toMatchObject({
      provider: 'claude',
      providerLabel: 'Claude Quota',
      metaLabels: ['Claude Quota', 'Plan: Pro', 'Extra Usage: $1.50 / $5.00'],
      windows: [
        {
          id: 'five-hour',
          label: '5-hour limit',
          remainingPercent: 60,
          resetLabel: '05/20 12:00',
          resetAtMs: Date.parse('2026-05-20T12:00:00Z'),
          resetAccuracy: 'exact',
        },
        {
          id: 'weekly-scoped-fable%205%20max',
          label: 'Fable 5 Max',
          remainingPercent: 0,
          resetLabel: '05/27 12:00',
        },
      ],
    });
  });

  it('maps Codex monthly quota windows into account quota entries', async () => {
    vi.mocked(fetchCodexQuota).mockResolvedValue({
      quotaInventoryObserved: true,
      planType: 'free',
      subscriptionActiveUntil: null,
      rateLimitResetCreditsAvailableCount: null,
      rateLimitResetCredits: [],
      rateLimitResetCreditsError: null,
      windows: [
        {
          id: 'monthly',
          label: 'Monthly limit',
          labelKey: 'codex_quota.monthly_window',
          usedPercent: 5,
          resetLabel: '06/30 12:00',
          resetAtMs: Date.parse('2026-06-30T12:00:00Z'),
          resetAccuracy: 'exact',
          limitWindowSeconds: 2_592_000,
        },
      ],
    });

    const entry = await buildEntryFromMockedProviderFetch(
      createTarget({
        provider: 'codex',
        authIndex: '2',
        fileName: 'codex.json',
      }),
      t
    );

    expect(entry).toMatchObject({
      provider: 'codex',
      providerLabel: 'Codex Quota',
      metaLabels: ['Codex Quota', 'Plan: Free'],
      planType: 'free',
      windows: [
        {
          id: 'monthly',
          label: 'Monthly limit',
          remainingPercent: 95,
          resetLabel: '06/30 12:00',
          resetAtMs: Date.parse('2026-06-30T12:00:00Z'),
          resetAccuracy: 'exact',
          usageLabel: '1.5d / 30d used',
        },
      ],
    });
  });

  it('merges observed Codex account quota without dropping existing API-only windows', () => {
    const activeEntry: AccountQuotaEntry = {
      key: 'codex::2::codex.json',
      provider: 'codex' as const,
      providerLabel: 'Codex Quota',
      authLabel: 'Auth',
      fileName: 'codex.json',
      planType: 'free',
      metaLabels: ['Codex Quota', 'Plan: Free'],
      windows: [
        {
          id: 'monthly',
          label: 'Monthly limit',
          remainingPercent: 95,
          resetLabel: '06/30 12:00',
          resetAtMs: Date.parse('2026-06-30T12:00:00Z'),
          resetAccuracy: 'exact',
          usageLabel: '1.5d / 30d used',
        },
        {
          id: 'spark-five-hour-0',
          label: 'spark 5-hour limit',
          remainingPercent: 70,
          resetLabel: '07/01 01:00',
          resetAtMs: Date.parse('2026-07-01T01:00:00Z'),
          resetAccuracy: 'exact',
          usageLabel: '1.5h / 5h used',
        },
      ],
    };
    const observedEntry: AccountQuotaEntry = {
      key: 'codex::2::codex.json',
      provider: 'codex' as const,
      providerLabel: 'Codex Quota',
      authLabel: 'Auth',
      fileName: 'codex.json',
      planType: 'plus',
      metaLabels: ['Codex Quota', 'Plan: Plus', 'Observed from latest usage response headers'],
      windows: [
        {
          id: 'monthly',
          label: 'Monthly limit',
          remainingPercent: 55,
          resetLabel: '07/01 02:00',
          resetAtMs: Date.parse('2026-07-01T02:00:00Z'),
          resetAccuracy: 'estimated',
          usageLabel: '13.5d / 30d used',
        },
      ],
    };

    const merged = mergeObservedAccountQuotaEntry(activeEntry, observedEntry);

    expect(merged).toMatchObject({
      planType: 'plus',
      metaLabels: ['Codex Quota', 'Plan: Plus', 'Observed from latest usage response headers'],
      windows: [
        {
          id: 'monthly',
          remainingPercent: 55,
          resetLabel: '07/01 02:00',
          resetAtMs: Date.parse('2026-07-01T02:00:00Z'),
          resetAccuracy: 'estimated',
          usageLabel: '13.5d / 30d used',
        },
        {
          id: 'spark-five-hour-0',
          remainingPercent: 70,
          resetLabel: '07/01 01:00',
          resetAtMs: Date.parse('2026-07-01T01:00:00Z'),
          resetAccuracy: 'exact',
          usageLabel: '1.5h / 5h used',
        },
      ],
    });
  });

  it('does not retain an active canonical reset when observed data only has a legacy label', () => {
    const activeEntry = createMergeAccountQuotaEntry(
      '06/30 12:00',
      Date.parse('2026-06-30T12:00:00Z'),
      'exact'
    );
    const observedEntry = createMergeAccountQuotaEntry('2h 18m', null, 'unknown');

    expect(mergeObservedAccountQuotaEntry(activeEntry, observedEntry)).toMatchObject({
      windows: [
        {
          id: 'monthly',
          resetLabel: '2h 18m',
          resetAtMs: null,
          resetAccuracy: 'unknown',
        },
      ],
    });
  });

  it('preserves active reset metadata when observed data has no reset information', () => {
    const resetAtMs = Date.parse('2026-06-30T12:00:00Z');
    const activeEntry = createMergeAccountQuotaEntry('06/30 12:00', resetAtMs, 'exact');
    const observedEntry = createMergeAccountQuotaEntry('-', null, 'unknown');

    expect(mergeObservedAccountQuotaEntry(activeEntry, observedEntry)).toMatchObject({
      windows: [
        {
          id: 'monthly',
          resetLabel: '06/30 12:00',
          resetAtMs,
          resetAccuracy: 'exact',
        },
      ],
    });
  });

  it('does not let the ambiguous secondary alias move monthly data onto weekly', () => {
    const activeEntry = {
      key: 'codex::2::codex.json',
      provider: 'codex' as const,
      providerLabel: 'Codex Quota',
      authLabel: 'Auth',
      fileName: 'codex.json',
      planType: 'team',
      windows: [
        {
          id: 'weekly',
          label: 'Weekly limit',
          remainingPercent: 64,
          resetLabel: '07/01 02:00',
          usageLabel: '2.5d / 7d used',
          providerWindowAliases: ['secondary'],
        },
        {
          id: 'monthly',
          label: 'Monthly limit',
          remainingPercent: 90,
          resetLabel: '07/15 02:00',
          usageLabel: '3d / 30d used',
          providerWindowAliases: ['secondary'],
        },
      ],
    };
    const observedEntry = {
      ...activeEntry,
      windows: [
        {
          id: 'monthly',
          label: 'Monthly limit',
          remainingPercent: 55,
          resetLabel: '07/20 02:00',
          usageLabel: '13.5d / 30d used',
          providerWindowAliases: ['secondary'],
        },
      ],
    };

    const merged = mergeObservedAccountQuotaEntry(activeEntry, observedEntry);

    expect(merged?.windows).toEqual([
      expect.objectContaining({ id: 'weekly', remainingPercent: 64 }),
      expect.objectContaining({ id: 'monthly', remainingPercent: 55 }),
    ]);
  });

  it('keeps Spark header quota separate from the active Main weekly quota', () => {
    const target = createTarget({
      provider: 'codex',
      authIndex: '2',
      fileName: 'codex.json',
    });
    const activeEntry = {
      key: target.key,
      provider: 'codex' as const,
      providerLabel: 'Codex Quota',
      authLabel: target.authLabel,
      fileName: target.fileName,
      planType: 'plus',
      windows: [
        {
          id: 'weekly',
          label: 'Weekly limit',
          remainingPercent: 64,
          resetLabel: '07/01 02:00',
          usageLabel: '2.5d / 7d used',
        },
      ],
    };
    const observedEntry = buildObservedCodexAccountQuotaEntry(
      target,
      {
        event_hash: 'spark-header',
        timestamp_ms: 1_700_000_000_000,
        requested_model: 'my-spark',
        resolved_model: 'gpt-5.3-codex-spark',
        response_metadata: {
          quota: {
            plan_type: 'plus',
            secondary: {
              used_percent: 0,
              window_minutes: 10_080,
              reset_at_ms: 1_700_604_800_000,
            },
          },
        },
      },
      t,
      1_700_000_000_000
    );

    expect(observedEntry?.windows).toEqual([
      expect.objectContaining({
        id: 'spark-weekly-0',
        remainingPercent: 100,
        modelScope: {
          kind: 'models',
          models: ['gpt-5.3-codex-spark'],
          complete: true,
        },
      }),
    ]);
    const merged = mergeObservedAccountQuotaEntry(activeEntry, observedEntry!);
    expect(merged).not.toBeNull();
    expect(merged!.windows).toEqual([
      expect.objectContaining({ id: 'weekly', remainingPercent: 64 }),
      expect.objectContaining({ id: 'spark-weekly-0', remainingPercent: 100 }),
    ]);
  });

  it('does not duplicate a legacy Spark window when merging header evidence', () => {
    const target = createTarget({ provider: 'codex', authIndex: '2', fileName: 'codex.json' });
    const sparkScope = {
      kind: 'models' as const,
      models: ['gpt-5.3-codex-spark'],
      complete: true,
    };
    const activeEntry = {
      key: target.key,
      provider: 'codex' as const,
      providerLabel: 'Codex Quota',
      authLabel: target.authLabel,
      fileName: target.fileName,
      planType: 'plus',
      windows: [
        {
          id: 'fast-coding-weekly-0',
          label: 'Fast coding',
          remainingPercent: 50,
          resetLabel: '-',
          usageLabel: '3.5d / 7d used',
          modelScope: sparkScope,
        },
      ],
    };
    const observedEntry = {
      ...activeEntry,
      observedAtMs: 2_000,
      observedFromUsageHeaders: true,
      windows: [
        {
          id: 'spark-weekly-0',
          label: 'Spark weekly',
          remainingPercent: 100,
          resetLabel: '-',
          usageLabel: '0d / 7d used',
          modelScope: sparkScope,
          providerWindowAliases: ['fast-coding-weekly-0'],
        },
      ],
    };

    const merged = mergeObservedAccountQuotaEntry(activeEntry, observedEntry);
    expect(merged?.windows).toHaveLength(1);
    expect(merged?.windows[0]).toMatchObject({
      id: 'spark-weekly-0',
      remainingPercent: 100,
      providerWindowAliases: expect.arrayContaining(['fast-coding-weekly-0']),
    });
  });

  it('keeps a scoped header fallback separate when only provider usage metadata exists', () => {
    const target = createTarget({
      provider: 'codex',
      authIndex: '2',
      fileName: 'codex.json',
    });
    const observedEntry = buildObservedCodexAccountQuotaEntry(
      target,
      {
        event_hash: 'spark-provider-usage-only',
        timestamp_ms: 1_700_000_000_000,
        requested_model: 'my-spark',
        resolved_model: 'gpt-5.3-codex-spark',
        header_quota_used_percent: 0,
        header_quota_recover_at_ms: 1_700_604_800_000,
        response_metadata: {
          provider_usage: {
            provider: 'codex',
            state: 'available',
            actual: 0,
            limit: 100,
            recover_at_ms: 1_700_604_800_000,
          },
        },
      },
      t,
      1_700_000_000_000
    );

    expect(observedEntry?.windows).toEqual([
      expect.objectContaining({
        id: 'spark-observed',
        modelScope: {
          kind: 'models',
          models: ['gpt-5.3-codex-spark'],
          complete: true,
        },
      }),
    ]);
  });

  it('marks manual quota refresh failures instead of treating cached entries as success', () => {
    const target = createTarget({
      provider: 'codex',
      key: 'codex::2::codex.json',
      authIndex: '2',
      fileName: 'codex.json',
    });
    const activeEntry = {
      key: 'codex::2::codex.json',
      provider: 'codex' as const,
      providerLabel: 'Codex Quota',
      authLabel: 'Auth',
      fileName: 'codex.json',
      planType: 'free',
      metaLabels: ['Codex Quota', 'Plan: Free'],
      windows: [
        {
          id: 'monthly',
          label: 'Monthly limit',
          remainingPercent: 95,
          resetLabel: '06/30 12:00',
          usageLabel: '1.5d / 30d used',
        },
      ],
    };

    const failedEntry = buildAccountQuotaRefreshFailureEntry(
      target,
      '502 bad gateway',
      t,
      activeEntry,
      null
    );

    expect(failedEntry).toMatchObject({
      key: 'codex::2::codex.json',
      error: '502 bad gateway',
      windows: [
        {
          id: 'monthly',
          remainingPercent: 95,
        },
      ],
    });
  });

  it('keeps header-updated fields on manual quota refresh failures', () => {
    const target = createTarget({
      provider: 'codex',
      key: 'codex::2::codex.json',
      authIndex: '2',
      fileName: 'codex.json',
    });
    const activeEntry = {
      key: 'codex::2::codex.json',
      provider: 'codex' as const,
      providerLabel: 'Codex Quota',
      authLabel: 'Auth',
      fileName: 'codex.json',
      planType: 'free',
      metaLabels: ['Codex Quota', 'Plan: Free'],
      windows: [
        {
          id: 'monthly',
          label: 'Monthly limit',
          remainingPercent: 95,
          resetLabel: '06/30 12:00',
          usageLabel: '1.5d / 30d used',
        },
        {
          id: 'spark-five-hour-0',
          label: 'spark 5-hour limit',
          remainingPercent: 70,
          resetLabel: '07/01 01:00',
          usageLabel: '1.5h / 5h used',
        },
      ],
    };
    const observedEntry = {
      key: 'codex::2::codex.json',
      provider: 'codex' as const,
      providerLabel: 'Codex Quota',
      authLabel: 'Auth',
      fileName: 'codex.json',
      planType: 'plus',
      metaLabels: ['Codex Quota', 'Plan: Plus', 'Observed from latest usage response headers'],
      windows: [
        {
          id: 'monthly',
          label: 'Monthly limit',
          remainingPercent: 55,
          resetLabel: '07/01 02:00',
          usageLabel: '13.5d / 30d used',
        },
      ],
    };

    const failedEntry = buildAccountQuotaRefreshFailureEntry(
      target,
      '502 bad gateway',
      t,
      activeEntry,
      observedEntry
    );

    expect(failedEntry).toMatchObject({
      planType: 'plus',
      error: '502 bad gateway',
      windows: [
        {
          id: 'monthly',
          remainingPercent: 55,
          resetLabel: '07/01 02:00',
        },
        {
          id: 'spark-five-hour-0',
          remainingPercent: 70,
          resetLabel: '07/01 01:00',
        },
      ],
    });
  });

  it('keeps API-only windows across repeated manual quota refresh failures', () => {
    const target = createTarget({
      provider: 'codex',
      key: 'codex::2::codex.json',
      authIndex: '2',
      fileName: 'codex.json',
    });
    const activeEntry = {
      key: 'codex::2::codex.json',
      provider: 'codex' as const,
      providerLabel: 'Codex Quota',
      authLabel: 'Auth',
      fileName: 'codex.json',
      planType: 'free',
      metaLabels: ['Codex Quota', 'Plan: Free'],
      windows: [
        {
          id: 'monthly',
          label: 'Monthly limit',
          remainingPercent: 95,
          resetLabel: '06/30 12:00',
          usageLabel: '1.5d / 30d used',
        },
        {
          id: 'spark-five-hour-0',
          label: 'spark 5-hour limit',
          remainingPercent: 70,
          resetLabel: '07/01 01:00',
          usageLabel: '1.5h / 5h used',
        },
      ],
    };
    const firstFailedEntry = buildAccountQuotaRefreshFailureEntry(
      target,
      '502 bad gateway',
      t,
      activeEntry,
      null
    );
    const observedEntry = {
      key: 'codex::2::codex.json',
      provider: 'codex' as const,
      providerLabel: 'Codex Quota',
      authLabel: 'Auth',
      fileName: 'codex.json',
      planType: 'plus',
      metaLabels: ['Codex Quota', 'Plan: Plus', 'Observed from latest usage response headers'],
      windows: [
        {
          id: 'monthly',
          label: 'Monthly limit',
          remainingPercent: 55,
          resetLabel: '07/01 02:00',
          usageLabel: '13.5d / 30d used',
        },
      ],
    };

    const secondFailedEntry = buildAccountQuotaRefreshFailureEntry(
      target,
      '504 timeout',
      t,
      firstFailedEntry,
      observedEntry
    );

    expect(secondFailedEntry.error).toBe('504 timeout');
    expect(secondFailedEntry.windows.map((window) => window.id)).toEqual([
      'monthly',
      'spark-five-hour-0',
    ]);
    expect(secondFailedEntry).toMatchObject({
      planType: 'plus',
      windows: [
        {
          id: 'monthly',
          remainingPercent: 55,
          resetLabel: '07/01 02:00',
        },
        {
          id: 'spark-five-hour-0',
          remainingPercent: 70,
          resetLabel: '07/01 01:00',
        },
      ],
    });
  });

  it('does not let older Header evidence overwrite a newer Provider failure', () => {
    const target = createTarget({
      provider: 'codex',
      key: 'codex::2::codex.json',
      authIndex: '2',
      fileName: 'codex.json',
    });
    const state = {
      status: 'error' as const,
      targetKey: 'codex::2::codex.json',
      error: '502 bad gateway',
      failedAtMs: 2_000,
      entries: [
        {
          key: 'codex::2::codex.json',
          provider: 'codex' as const,
          providerLabel: 'Codex Quota',
          authLabel: 'Auth',
          fileName: 'codex.json',
          planType: 'free',
          metaLabels: ['Codex Quota', 'Plan: Free'],
          error: '502 bad gateway',
          failedAtMs: 2_000,
          windows: [
            {
              id: 'monthly',
              label: 'Monthly limit',
              remainingPercent: 95,
              resetLabel: '06/30 12:00',
              usageLabel: '1.5d / 30d used',
            },
            {
              id: 'spark-five-hour-0',
              label: 'spark 5-hour limit',
              remainingPercent: 70,
              resetLabel: '07/01 01:00',
              usageLabel: '1.5h / 5h used',
            },
          ],
        },
      ],
    };
    const observedEntry = {
      key: 'codex::2::codex.json',
      provider: 'codex' as const,
      providerLabel: 'Codex Quota',
      authLabel: 'Auth',
      fileName: 'codex.json',
      planType: 'plus',
      metaLabels: ['Codex Quota', 'Plan: Plus', 'Observed from latest usage response headers'],
      observedAtMs: 1_000,
      observedFromUsageHeaders: true,
      windows: [
        {
          id: 'monthly',
          label: 'Monthly limit',
          remainingPercent: 55,
          resetLabel: '07/01 02:00',
          usageLabel: '13.5d / 30d used',
        },
      ],
    };

    const merged = mergeObservedAccountQuotaState(state, [target], [observedEntry]);

    expect(merged).not.toBe(state);
    expect(merged).toMatchObject({
      status: 'error',
      error: '502 bad gateway',
      failedAtMs: 2_000,
      entries: [
        {
          planType: 'free',
          error: '502 bad gateway',
          failedAtMs: 2_000,
          windows: [
            {
              id: 'monthly',
              remainingPercent: 95,
              resetLabel: '06/30 12:00',
            },
            {
              id: 'spark-five-hour-0',
              remainingPercent: 70,
              resetLabel: '07/01 01:00',
            },
          ],
        },
      ],
    });
  });

  it('recovers failed account quota state with newer header entries', () => {
    const target = createTarget({
      provider: 'codex',
      key: 'codex::2::codex.json',
      authIndex: '2',
      fileName: 'codex.json',
    });
    const state = {
      status: 'error' as const,
      targetKey: 'codex::2::codex.json',
      error: '502 bad gateway',
      failedAtMs: 1_000,
      entries: [
        {
          key: 'codex::2::codex.json',
          provider: 'codex' as const,
          providerLabel: 'Codex Quota',
          authLabel: 'Auth',
          fileName: 'codex.json',
          planType: 'free',
          metaLabels: ['Codex Quota', 'Plan: Free'],
          error: '502 bad gateway',
          failedAtMs: 1_000,
          windows: [
            {
              id: 'monthly',
              label: 'Monthly limit',
              remainingPercent: 95,
              resetLabel: '06/30 12:00',
              usageLabel: '1.5d / 30d used',
            },
            {
              id: 'spark-five-hour-0',
              label: 'spark 5-hour limit',
              remainingPercent: 70,
              resetLabel: '07/01 01:00',
              usageLabel: '1.5h / 5h used',
            },
          ],
        },
      ],
    };
    const observedEntry = {
      key: 'codex::2::codex.json',
      provider: 'codex' as const,
      providerLabel: 'Codex Quota',
      authLabel: 'Auth',
      fileName: 'codex.json',
      planType: 'plus',
      metaLabels: ['Codex Quota', 'Plan: Plus', 'Observed from latest usage response headers'],
      observedAtMs: 2_000,
      observedFromUsageHeaders: true,
      windows: [
        {
          id: 'monthly',
          label: 'Monthly limit',
          remainingPercent: 55,
          resetLabel: '07/01 02:00',
          usageLabel: '13.5d / 30d used',
        },
      ],
    };

    const merged = mergeObservedAccountQuotaState(state, [target], [observedEntry]);

    expect(merged).not.toBe(state);
    expect(merged).toMatchObject({
      status: 'success',
      error: '',
      failedAtMs: undefined,
      entries: [
        {
          planType: 'plus',
          observedAtMs: 2_000,
          observedFromUsageHeaders: true,
          windows: [
            {
              id: 'monthly',
              remainingPercent: 55,
              resetLabel: '07/01 02:00',
            },
            {
              id: 'spark-five-hour-0',
              remainingPercent: 70,
              resetLabel: '07/01 01:00',
            },
          ],
        },
      ],
    });
    expect(merged?.entries[0].error).toBeUndefined();
    expect(merged?.entries[0].failedAtMs).toBeUndefined();
  });

  it('creates a successful account quota state from header evidence alone', () => {
    const target = createTarget({
      provider: 'codex',
      key: 'codex::2::codex.json',
      authIndex: '2',
      fileName: 'codex.json',
    });
    const observedEntry = {
      key: target.key,
      provider: 'codex' as const,
      providerLabel: 'Codex Quota',
      authLabel: 'Auth',
      fileName: 'codex.json',
      planType: 'plus',
      metaLabels: ['Codex Quota', 'Observed from latest usage response headers'],
      observedAtMs: 2_000,
      observedFromUsageHeaders: true,
      windows: [
        {
          id: 'monthly',
          label: 'Monthly limit',
          remainingPercent: 55,
          resetLabel: '07/01 02:00',
          usageLabel: '13.5d / 30d used',
        },
      ],
    };

    expect(mergeObservedAccountQuotaState(undefined, [target], [observedEntry])).toEqual({
      status: 'success',
      targetKey: target.key,
      entries: [observedEntry],
      error: '',
    });
  });

  it('does not merge later header entries when the account quota target set changed', () => {
    const target = createTarget({
      provider: 'codex',
      key: 'codex::2::codex.json',
      authIndex: '2',
      fileName: 'codex.json',
    });
    const state = {
      status: 'error' as const,
      targetKey: 'codex::1::old.json',
      error: '502 bad gateway',
      entries: [],
    };
    const observedEntry = {
      key: 'codex::2::codex.json',
      provider: 'codex' as const,
      providerLabel: 'Codex Quota',
      authLabel: 'Auth',
      fileName: 'codex.json',
      planType: 'plus',
      metaLabels: ['Codex Quota', 'Plan: Plus'],
      windows: [
        {
          id: 'monthly',
          label: 'Monthly limit',
          remainingPercent: 55,
          resetLabel: '07/01 02:00',
          usageLabel: '13.5d / 30d used',
        },
      ],
    };

    expect(mergeObservedAccountQuotaState(state, [target], [observedEntry])).toBe(state);
  });

  it('maps Antigravity grouped buckets into account quota entries', async () => {
    vi.mocked(fetchAntigravityQuota).mockResolvedValue({
      quotaInventoryObserved: true,
      serverTimeOffsetMs: null,
      subscription: {
        plan: 'pro',
        tierName: 'Antigravity Pro',
        tierId: 'g1-pro-tier',
      },
      groups: [
        {
          id: 'agent',
          label: 'Agent',
          buckets: [
            {
              id: 'daily',
              label: 'Daily',
              window: '24h',
              remainingFraction: 0.25,
              resetTime: undefined,
            },
            {
              id: 'weekly',
              label: 'Weekly',
              window: '7d',
              remainingFraction: 0.5,
              resetTime: undefined,
            },
          ],
        },
      ],
    });

    const entry = await buildEntryFromMockedProviderFetch(
      createTarget({
        provider: 'antigravity',
        authIndex: '2',
        fileName: 'antigravity.json',
      }),
      t
    );

    expect(entry.planType).toBe('pro');
    expect(entry.metaLabels).toEqual(['Antigravity Quota']);
    expect(entry.windows).toMatchObject([
      {
        id: 'agent:daily',
        label: 'Agent · Daily',
        remainingPercent: 25,
        resetLabel: '-',
        usageLabel: null,
      },
      {
        id: 'agent:weekly',
        label: 'Agent · Weekly',
        remainingPercent: 50,
        resetLabel: '-',
        usageLabel: null,
      },
    ]);
  });

  it('falls back to Antigravity tier metadata when the normalized plan is unknown', async () => {
    vi.mocked(fetchAntigravityQuota).mockResolvedValue({
      quotaInventoryObserved: true,
      serverTimeOffsetMs: null,
      subscription: {
        plan: 'unknown',
        tierName: 'Antigravity Future',
        tierId: 'future-tier',
      },
      groups: [],
    });

    const entry = await buildEntryFromMockedProviderFetch(
      createTarget({
        provider: 'antigravity',
        authIndex: '2',
        fileName: 'antigravity.json',
      }),
      t
    );

    expect(entry.planType).toBe('Antigravity Future');
  });

  it('maps Kimi quota rows without amount labels in account quota entries', async () => {
    vi.mocked(fetchKimiQuota).mockResolvedValue({
      quotaInventoryObserved: true,
      rows: [
        {
          id: 'daily',
          label: 'Daily',
          used: 25,
          limit: 100,
          resetHint: '2026-07-31T00:00:00Z',
          resetAtMs: Date.parse('2026-07-31T00:00:00Z'),
          resetAccuracy: 'exact',
        },
      ],
    });

    const entry = await buildEntryFromMockedProviderFetch(
      createTarget({
        provider: 'kimi',
        authIndex: '4',
        fileName: 'kimi.json',
      }),
      t
    );

    expect(entry).toMatchObject({
      provider: 'kimi',
      providerLabel: 'Kimi Quota',
      windows: [
        {
          id: 'daily',
          label: 'Daily',
          remainingPercent: 75,
          resetAtMs: Date.parse('2026-07-31T00:00:00Z'),
          resetAccuracy: 'exact',
          usageLabel: null,
        },
      ],
    });
  });

  it('maps xAI billing into account quota entries', async () => {
    vi.mocked(fetchXaiQuota).mockResolvedValue({
      periodType: 'monthly',
      usagePercent: 100,
      productUsage: [],
      monthlyLimitCents: 10000,
      usedCents: 12500,
      includedUsedCents: 10000,
      onDemandCapCents: 5000,
      onDemandUsedCents: 2500,
      onDemandUsedPercent: 50,
      billingPeriodStart: '2026-05-01T00:00:00Z',
      billingPeriodEnd: '2026-06-01T00:00:00Z',
      usedPercent: 100,
    });

    const entry = await buildEntryFromMockedProviderFetch(
      createTarget({
        provider: 'xai',
        authIndex: '3',
        fileName: 'xai.json',
      }),
      t
    );

    expect(entry).toMatchObject({
      provider: 'xai',
      providerLabel: 'xAI Quota',
      metaLabels: ['xAI Quota', 'On-demand cap: $50.00'],
      windows: [
        {
          id: 'monthly-limit',
          label: 'Monthly credits',
          remainingPercent: 0,
          resetAtMs: Date.parse('2026-06-01T00:00:00Z'),
          resetAccuracy: 'exact',
          usageLabel: '$0.00 / $100.00 remaining',
        },
        {
          id: 'pay-as-you-go',
          label: 'Pay-as-you-go',
          remainingPercent: 50,
          resetAtMs: Date.parse('2026-06-01T00:00:00Z'),
          resetAccuracy: 'exact',
          usageLabel: '$25.00 / $50.00 remaining',
        },
      ],
    });
  });

  it.each([
    { limit: 0, usedPercent: null, hasMonthly: false },
    { limit: null, usedPercent: null, hasMonthly: false },
    { limit: NaN, usedPercent: NaN, hasMonthly: false },
    { limit: 0, usedPercent: 0, hasMonthly: true },
    { limit: 100, usedPercent: null, hasMonthly: true },
  ])(
    'uses actual monthly evidence instead of zero/missing limits ($limit, $usedPercent)',
    ({ limit, usedPercent, hasMonthly }) => {
      const billing: XaiBillingSummary = {
        periodType: 'weekly',
        usagePercent: 0,
        productUsage: [],
        monthlyLimitCents: limit,
        usedCents: null,
        includedUsedCents: null,
        onDemandCapCents: null,
        onDemandUsedCents: null,
        onDemandUsedPercent: null,
        usedPercent,
      };
      const target = createTarget({ provider: 'xai', fileName: 'xai-observed.json' });
      const entry = buildAccountQuotaEntryFromProviderState(
        target,
        XAI_CONFIG.buildSuccessState(billing, target.file),
        t
      );
      expect(entry?.windows?.map((window) => window.id)).toEqual(
        hasMonthly ? ['weekly-limit', 'monthly-limit'] : ['weekly-limit']
      );
      if (usedPercent === 0)
        expect(
          entry?.windows?.find((window) => window.id === 'monthly-limit')?.remainingPercent
        ).toBe(100);
    }
  );

  it('shows a weekly period with only a valid period start and leaves reset unknown', () => {
    const billing: XaiBillingSummary = {
      periodType: 'weekly',
      usagePercent: null,
      periodStart: '2026-07-01T00:00:00Z',
      productUsage: [],
      monthlyLimitCents: 0,
      usedCents: null,
      includedUsedCents: null,
      onDemandCapCents: null,
      onDemandUsedCents: null,
      onDemandUsedPercent: null,
      billingPeriodEnd: '2026-08-01T00:00:00Z',
      usedPercent: null,
    };
    const target = createTarget({ provider: 'xai', fileName: 'xai-start-only.json' });
    const entry = buildAccountQuotaEntryFromProviderState(
      target,
      XAI_CONFIG.buildSuccessState(billing, target.file),
      t
    );
    expect(entry?.windows).toHaveLength(1);
    expect(entry?.windows?.[0]).toMatchObject({
      id: 'weekly-limit',
      remainingPercent: null,
      resetLabel: '-',
      resetAtMs: null,
      resetAccuracy: 'unknown',
    });
    const invalid = buildAccountQuotaEntryFromProviderState(
      target,
      XAI_CONFIG.buildSuccessState(
        { ...billing, periodStart: 'invalid', usagePercent: NaN },
        target.file
      ),
      t
    );
    expect(invalid?.windows).toEqual([]);
  });

  it('maps xAI weekly and product usage into account quota entries', async () => {
    vi.mocked(fetchXaiQuota).mockResolvedValue({
      periodType: 'weekly',
      usagePercent: 40,
      periodStart: '2026-07-01T00:00:00Z',
      periodEnd: '2026-07-08T00:00:00Z',
      productUsage: [{ product: 'Grok 4', usagePercent: 25 }],
      monthlyLimitCents: 10000,
      usedCents: 2500,
      includedUsedCents: 2500,
      onDemandCapCents: null,
      onDemandUsedCents: null,
      onDemandUsedPercent: null,
      billingPeriodStart: '2026-07-01T00:00:00Z',
      billingPeriodEnd: '2026-08-01T00:00:00Z',
      usedPercent: 25,
    });

    const entry = await buildEntryFromMockedProviderFetch(
      createTarget({
        provider: 'xai',
        authIndex: '3',
        fileName: 'xai.json',
      }),
      t
    );

    expect(entry).toMatchObject({
      provider: 'xai',
      providerLabel: 'xAI Quota',
      windows: [
        {
          id: 'weekly-limit',
          label: 'Weekly limit',
          remainingPercent: 60,
          resetAtMs: Date.parse('2026-07-08T00:00:00Z'),
          resetAccuracy: 'exact',
          usageLabel: 'Used 40%',
        },
        {
          id: 'product-0-Grok 4',
          label: 'Grok 4 usage',
          remainingPercent: 75,
          resetAtMs: Date.parse('2026-07-08T00:00:00Z'),
          resetAccuracy: 'exact',
          usageLabel: 'Used 25%',
        },
        {
          id: 'monthly-limit',
          label: 'Monthly credits',
          remainingPercent: 75,
          resetAtMs: Date.parse('2026-08-01T00:00:00Z'),
          resetAccuracy: 'exact',
          usageLabel: '$75.00 / $100.00 remaining',
        },
      ],
    });
  });

  it('does not use the monthly billing period as a product usage reset fallback', async () => {
    vi.mocked(fetchXaiQuota).mockResolvedValue({
      periodType: 'weekly',
      usagePercent: null,
      productUsage: [{ product: 'Grok 4', usagePercent: 25 }],
      periodStart: undefined,
      periodEnd: undefined,
      monthlyLimitCents: 10000,
      usedCents: 2500,
      includedUsedCents: 2500,
      onDemandCapCents: null,
      onDemandUsedCents: null,
      onDemandUsedPercent: null,
      billingPeriodStart: '2026-08-01T00:00:00Z',
      billingPeriodEnd: '2026-09-01T00:00:00Z',
      usedPercent: 25,
    });

    const entry = await buildEntryFromMockedProviderFetch(
      createTarget({
        provider: 'xai',
        authIndex: '3',
        fileName: 'xai.json',
      }),
      t
    );

    expect(entry.windows).toContainEqual(
      expect.objectContaining({
        id: 'product-0-Grok 4',
        remainingPercent: 75,
        resetLabel: '-',
        resetAtMs: null,
        resetAccuracy: 'unknown',
      })
    );
  });

  it('does not synthesize monthly credits from an on-demand reset timestamp', async () => {
    vi.mocked(fetchXaiQuota).mockResolvedValue({
      periodType: 'weekly',
      usagePercent: 0,
      periodStart: '2026-08-13T00:00:00Z',
      periodEnd: '2026-08-20T00:00:00Z',
      productUsage: [],
      monthlyLimitCents: null,
      usedCents: null,
      includedUsedCents: null,
      onDemandCapCents: 5_000,
      onDemandUsedCents: 0,
      onDemandUsedPercent: 0,
      billingPeriodEnd: '2026-09-01T00:00:00Z',
      usedPercent: null,
    });

    const entry = await buildEntryFromMockedProviderFetch(
      createTarget({ provider: 'xai', authIndex: '3', fileName: 'xai.json' }),
      t
    );

    expect(entry.windows?.map((window) => window.id)).toEqual(['weekly-limit', 'pay-as-you-go']);
  });

  it('does not synthesize monthly credits from weekly protobuf zero placeholders', async () => {
    vi.mocked(fetchXaiQuota).mockResolvedValue({
      periodType: 'weekly',
      usagePercent: 0,
      periodStart: '2026-08-13T00:00:00Z',
      periodEnd: '2026-08-20T00:00:00Z',
      productUsage: [],
      monthlyLimitCents: null,
      usedCents: 0,
      includedUsedCents: 0,
      onDemandCapCents: 0,
      onDemandUsedCents: 0,
      onDemandUsedPercent: null,
      billingPeriodEnd: '2026-09-01T00:00:00Z',
      usedPercent: null,
    });

    const entry = await buildEntryFromMockedProviderFetch(
      createTarget({ provider: 'xai', authIndex: '3', fileName: 'xai.json' }),
      t
    );

    expect(entry.windows?.map((window) => window.id)).toEqual(['weekly-limit']);
  });

  it('does not synthesize monthly credits from usage without limit evidence', async () => {
    vi.mocked(fetchXaiQuota).mockResolvedValue({
      periodType: 'monthly',
      usagePercent: null,
      productUsage: [],
      monthlyLimitCents: null,
      usedCents: 500,
      includedUsedCents: 500,
      onDemandCapCents: null,
      onDemandUsedCents: null,
      onDemandUsedPercent: null,
      billingPeriodEnd: '2026-09-01T00:00:00Z',
      usedPercent: null,
    });

    const entry = await buildEntryFromMockedProviderFetch(
      createTarget({ provider: 'xai', authIndex: '3', fileName: 'xai.json' }),
      t
    );

    expect(entry.windows).toEqual([]);
  });

  it('maps official API health without synthesizing quota windows', async () => {
    vi.mocked(fetchXaiQuota).mockResolvedValue({
      periodType: 'unknown',
      usagePercent: null,
      productUsage: [],
      monthlyLimitCents: null,
      usedCents: null,
      includedUsedCents: null,
      onDemandCapCents: null,
      onDemandUsedCents: null,
      onDemandUsedPercent: null,
      usedPercent: null,
      officialApiHealth: {
        source: 'api.x.ai/v1/me',
        userId: 'user-1',
        teamId: 'team-1',
        teamBlocked: false,
      },
    });

    const entry = await buildEntryFromMockedProviderFetch(
      createTarget({ provider: 'xai', authIndex: '3', fileName: 'paid-xai.json' }),
      t
    );

    expect(entry).toMatchObject({
      provider: 'xai',
      metaLabels: [
        'xAI Quota',
        'Official xAI API identity is reachable. Billing and remaining quota are unavailable for this OAuth credential.',
      ],
      windows: [],
    });
  });

  it('maps partial xAI billing diagnostics to user-facing explanations', async () => {
    vi.mocked(fetchXaiQuota).mockResolvedValue({
      periodType: 'monthly',
      usagePercent: null,
      productUsage: [],
      monthlyLimitCents: 10_000,
      usedCents: 2_500,
      includedUsedCents: 2_500,
      onDemandCapCents: null,
      onDemandUsedCents: null,
      onDemandUsedPercent: null,
      usedPercent: 25,
      partial: true,
      diagnostics: [
        {
          classification: 'protocol_changed',
          statusCode: 200,
          message: 'xAI billing response schema changed',
        },
      ],
    });

    const entry = await buildEntryFromMockedProviderFetch(
      createTarget({
        provider: 'xai',
        authIndex: '3',
        fileName: 'xai.json',
      }),
      t
    );

    const metaLabels = entry.metaLabels ?? [];
    expect(metaLabels).toContain(
      'Some billing data is unavailable. Reason: The billing endpoint returned data that cannot currently be recognized'
    );
    expect(metaLabels.join(' ')).not.toContain('protocol_changed');
    expect(metaLabels.join(' ')).not.toContain('HTTP 200');
  });

  it('maps generic plugin quota targets and cached buckets/summary metrics', () => {
    const pluginFile = {
      name: 'acme.json',
      type: 'acme-ai',
      auth_index: 'auth-acme-1',
      supports_quota: true,
      quota_provider: 'acme-ai',
      quota_plugin_id: 'acme-quota',
    };
    const target = createTarget({
      provider: 'generic',
      pluginId: 'acme-quota',
      quotaProvider: 'acme-ai',
      authIndex: 'auth-acme-1',
      fileName: 'acme.json',
      file: pluginFile,
    });
    const entry = buildCachedAccountQuotaEntry(
      target,
      {
        antigravityQuota: {},
        claudeQuota: {},
        codexQuota: {},
        kimiQuota: {},
        xaiQuota: {},
        genericQuota: {
          [getQuotaCredentialStoreKey(pluginFile)]: {
            authFileKey: getQuotaCredentialStoreKey(pluginFile),
            authFileName: pluginFile.name,
            authIndex: 'auth-acme-1',
            status: 'success',
            pluginId: 'acme-quota',
            provider: 'acme-ai',
            fetchedAtMs: Date.parse('2026-12-08T10:00:00Z'),
            subscription: { plan: 'pro', tierName: 'Pro', tierId: 'pro-1' },
            groups: [
              {
                displayName: 'Chat',
                buckets: [
                  {
                    window: '5h',
                    remainingFraction: 0.8,
                    resetTime: '2026-12-08T15:00:00Z',
                    description: '5-hour rolling',
                  },
                ],
              },
            ],
            summary: [
              {
                key: 'balance',
                label: 'Balance',
                value: 12.5,
                format: 'currency',
                currency: 'USD',
              },
            ],
          },
        },
      },
      t
    );

    expect(entry).not.toBeNull();
    expect(entry?.providerLabel).toBe('acme-ai');
    expect(entry?.planType).toBe('Pro');
    expect(entry?.windows).toHaveLength(2);
    expect(entry?.windows[0]).toMatchObject({
      label: 'Chat 5h',
      remainingPercent: 80,
      usageLabel: '5-hour rolling',
    });
    expect(entry?.windows[1]).toMatchObject({
      label: 'Balance',
      remainingPercent: null,
    });
    expect(entry?.windows[1]?.usageLabel).toMatch(/12\.50/);
  });

  it('assigns order-independent ids to distinguishable duplicate generic buckets and summary metrics', () => {
    const pluginFile: AuthFileItem = {
      name: 'dup.json',
      type: 'acme-ai',
      provider: 'acme-ai',
      auth_index: 'acme-dup',
      supports_quota: true,
      quota_provider: 'acme-ai',
      quota_plugin_id: 'acme-quota',
    };
    const target = {
      key: 'row-dup',
      provider: 'generic' as const,
      credentialProvider: 'acme-ai',
      pluginId: 'acme-quota',
      quotaProvider: 'acme-ai',
      authIndex: 'acme-dup',
      authLabel: 'dup@example.com',
      fileName: 'dup.json',
      file: pluginFile,
      accountId: null,
      planType: null,
    };
    const bucketA = { window: '5h', remainingFraction: 0.8, description: 'Fast tier' };
    const bucketB = { window: '5h', remainingFraction: 0.3, description: 'Slow tier' };
    const metricA = { key: 'balance', label: 'Balance', value: 10, currency: 'USD' };
    const metricB = { key: 'balance', label: 'Balance', value: 25, currency: 'EUR' };
    const storeKey = getQuotaCredentialStoreKey(pluginFile);
    const buildEntry = (buckets: typeof bucketA[], summary: typeof metricA[]) =>
      buildCachedAccountQuotaEntry(
        target,
        {
          antigravityQuota: {},
          claudeQuota: {},
          codexQuota: {},
          kimiQuota: {},
          xaiQuota: {},
          genericQuota: {
            [storeKey]: {
              status: 'success',
              pluginId: 'acme-quota',
              provider: 'acme-ai',
              authFileKey: storeKey,
              authFileName: pluginFile.name,
              authIndex: 'acme-dup',
              authFileIdentityVerified: true,
              fetchedAtMs: 1_773_000_000_000,
              groups: [{ displayName: 'Chat', buckets }],
              summary,
            },
          },
        },
        t
      );

    const forward = buildEntry([bucketA, bucketB], [metricA, metricB]);
    const reversed = buildEntry([bucketB, bucketA], [metricB, metricA]);
    expect(forward?.windows).toHaveLength(4);
    expect(reversed?.windows).toHaveLength(4);
    const byDescForward = new Map(forward?.windows.map((w) => [w.usageLabel, w.id]));
    const byDescReversed = new Map(reversed?.windows.map((w) => [w.usageLabel, w.id]));
    expect(byDescForward.get('Fast tier')).toBeDefined();
    expect(byDescForward.get('Slow tier')).toBeDefined();
    expect(byDescForward.get('Fast tier')).toBe(byDescReversed.get('Fast tier'));
    expect(byDescForward.get('Slow tier')).toBe(byDescReversed.get('Slow tier'));
    expect(byDescForward.get('Fast tier')).not.toBe(byDescForward.get('Slow tier'));
    const summaryForward = forward?.windows.filter((w) => w.remainingPercent === null) ?? [];
    const summaryReversed = reversed?.windows.filter((w) => w.remainingPercent === null) ?? [];
    const summaryByLabelForward = new Map(summaryForward.map((w) => [w.usageLabel, w.id]));
    const summaryByLabelReversed = new Map(summaryReversed.map((w) => [w.usageLabel, w.id]));
    expect(summaryByLabelForward.size).toBe(2);
    summaryByLabelForward.forEach((id, usageLabel) => {
      expect(summaryByLabelReversed.get(usageLabel)).toBe(id);
    });
  });

  it('preserves HEAD duplicate key ranking through parseGenericQuotaResponse while sanitizing monitoring usageLabel', () => {
    const resetIso = '2026-12-08T15:00:00Z';
    const pluginFile: AuthFileItem = {
      name: 'acme-newline.json',
      type: 'acme-ai',
      provider: 'acme-ai',
      auth_index: 'acme-newline',
      email: 'newline@example.com',
      supports_quota: true,
      quota_provider: 'acme-ai',
      quota_plugin_id: 'acme-quota',
    };
    const storeKey = getQuotaCredentialStoreKey(pluginFile);
    const parsed = parseGenericQuotaResponse({
      groups: [
        {
          displayName: 'Chat',
          buckets: [
            { window: '5h', remainingFraction: 0.5, resetTime: resetIso, description: 'A\nB' },
            { window: '5h', remainingFraction: 0.5, resetTime: resetIso, description: 'A Z' },
          ],
        },
      ],
    });
    expect(parsed.ok).toBe(true);
    const target: MonitoringAccountQuotaTarget = {
      key: 'row-newline',
      provider: 'generic',
      credentialProvider: 'acme-ai',
      pluginId: 'acme-quota',
      quotaProvider: 'acme-ai',
      authIndex: 'acme-newline',
      authLabel: 'newline@example.com',
      fileName: 'acme-newline.json',
      file: pluginFile,
      accountId: null,
      planType: null,
    };
    const entry = buildCachedAccountQuotaEntry(
      target,
      {
        antigravityQuota: {},
        claudeQuota: {},
        codexQuota: {},
        kimiQuota: {},
        xaiQuota: {},
        genericQuota: {
          [storeKey]: {
            status: 'success',
            pluginId: 'acme-quota',
            provider: 'acme-ai',
            authFileKey: storeKey,
            authFileName: pluginFile.name,
            authIndex: 'acme-newline',
            authFileIdentityVerified: true,
            fetchedAtMs: 1_773_000_000_000,
            groups: parsed.data.groups,
            summary: parsed.data.summary,
          },
        },
      },
      t
    );
    const byLabel = new Map((entry?.windows ?? []).map((w) => [w.usageLabel, w.id]));
    expect(byLabel.get('A Z')).toBe('generic:bucket:Chat:5h');
    expect(byLabel.get('A B')).toBe('generic:bucket:Chat:5h#2');
  });
});

describe('monitoringCenterPageModel pricing unavailability', () => {
  it('replaces estimated cost with unavailable display and hides cost sorting when pricing is unavailable', () => {
    const cards = buildPrimarySummaryCards({
      summary: {
        totalCalls: 10,
        successCalls: 10,
        failureCalls: 0,
        successRate: 1,
        inputTokens: 100,
        outputTokens: 50,
        reasoningTokens: 0,
        cachedTokens: 0,
        cacheReadTokens: 0,
        cacheCreationTokens: 0,
        totalTokens: 150,
        totalCost: 0,
        averageLatencyMs: 120,
        rpm30m: 0,
        tpm30m: 0,
        avgDailyRequests: 0,
        avgDailyTokens: 0,
        approxTasks: 0,
        approxTaskFailures: 0,
        approxTaskSuccessRate: 0,
        zeroTokenCalls: 0,
        zeroTokenModels: [],
      },
      accountCount: 1,
      failedGroupCount: 0,
      hasPrices: true,
      pricingUnavailable: true,
      locale: 'en',
      t,
    });

    const costCard = cards.find((card) => card.icon === 'cost');
    expect(costCard).toMatchObject({
      value: '—',
      valueTitle: 'usage_analytics.pricing_unavailable_short',
      meta: 'usage_analytics.pricing_unavailable_short',
      tone: 'warn',
    });
    expect(costCard?.meta).not.toBe('monitoring.estimated_cost_missing');

    const columns = buildAccountOverviewColumns(t, true);
    const costColumn = columns.find((col) => col.key === 'estimated-cost');
    expect(costColumn?.sortKey).toBeUndefined();
  });
});

describe('monitoringCenterPageModel plugin provider label resolution', () => {
  it('resolves localized plugin display name for generic providers while keeping fallback and built-in precedence', () => {
    const pluginCatalog = {
      pluginsEnabled: true,
      plugins: [
        {
          id: 'acme-plugin',
          path: 'plugins/acme',
          configured: true,
          registered: true,
          enabled: true,
          effectiveEnabled: true,
          supportsOAuth: false,
          logo: '',
          configFields: [],
          menus: [],
          metadata: null,
          quotaProvider: 'acme-ai',
        },
      ],
      manifestsByPluginId: {
        'acme-plugin': {
          schemaVersion: 1 as const,
          providers: {
            'acme-ai': {
              locales: {
                en: { name: 'Acme Cloud AI' },
                'zh-CN': { name: 'Acme 云端 AI' },
              },
            },
          },
        },
      },
    };

    expect(
      getAccountQuotaProviderLabel('generic', t, 'acme-ai', {
        pluginCatalog,
        locale: 'en',
      })
    ).toBe('Acme Cloud AI');

    expect(
      getAccountQuotaProviderLabel('generic', t, 'acme-ai', {
        pluginCatalog,
        locale: 'zh-CN',
      })
    ).toBe('Acme 云端 AI');

    expect(
      getAccountQuotaProviderLabel('generic', t, 'unknown-provider', {
        pluginCatalog,
        locale: 'en',
      })
    ).toBe('unknown-provider');

    expect(getAccountQuotaProviderLabel('codex', t, 'acme-ai', { pluginCatalog })).toBe(
      'Codex Quota'
    );
  });
});

describe('monitoringCenterPageModel analytics drilldown isolation', () => {
  it('resets omitted scope fields when a Usage Analytics drilldown query arrives instead of inheriting saved filters', () => {
    const savedState = {
      ...getDefaultMonitoringCenterUiState(),
      selectedStatus: 'failed' as const,
      selectedModel: 'claude-3-7',
      selectedProvider: 'anthropic',
      selectedAccount: 'acct-saved',
      selectedChannel: 'channel-saved',
      selectedApiKeyHash: 'saved-hash',
      selectedHeaderTraceId: 'trace-saved',
      searchInput: 'saved-search',
      activeDataTab: 'accounts' as const,
    };

    const fromRangeDrilldown = buildMonitoringInitialStateFromQuery(
      '?from_ms=1780000000000&to_ms=1780003600000&model=gpt-4o',
      savedState
    );
    expect(fromRangeDrilldown.timeRange).toBe('custom');
    expect(fromRangeDrilldown.selectedModel).toBe('gpt-4o');
    expect(fromRangeDrilldown.selectedStatus).toBe('all');
    expect(fromRangeDrilldown.selectedProvider).toBe('all');
    expect(fromRangeDrilldown.selectedAccount).toBe('all');
    expect(fromRangeDrilldown.selectedChannel).toBe('all');
    expect(fromRangeDrilldown.selectedApiKeyHash).toBe('all');
    expect(fromRangeDrilldown.selectedHeaderTraceId).toBe('all');
    expect(fromRangeDrilldown.searchInput).toBe('');
    expect(fromRangeDrilldown.activeDataTab).toBe('realtime');

    const fromSourceMarkerDrilldown = buildMonitoringInitialStateFromQuery(
      '?source=usage-analytics&provider=openai',
      savedState
    );
    expect(fromSourceMarkerDrilldown.selectedProvider).toBe('openai');
    expect(fromSourceMarkerDrilldown.selectedModel).toBe('all');
    expect(fromSourceMarkerDrilldown.selectedStatus).toBe('all');
    expect(fromSourceMarkerDrilldown.selectedAccount).toBe('all');
    expect(fromSourceMarkerDrilldown.searchInput).toBe('');
  });
});
