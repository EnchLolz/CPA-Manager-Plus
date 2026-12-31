import { describe, expect, it } from 'vitest';
import { buildUsageDetailsFromAnalyticsEvents, buildMonitoringAccountFilterValue } from './analyticsAdapters';
import { buildEventRows } from './eventRows';
import type { MonitoringAnalyticsEventRow } from '@/services/api/usageService';
import { buildAccountRows, buildScopeFilteredRows } from './rowBuilders';
import type { MonitoringEventRow } from './types';

const eventRow = (overrides: Partial<MonitoringEventRow> = {}): MonitoringEventRow =>
  ({
    id: 'event-1',
    timestamp: '2026-08-24T00:00:00.000Z',
    timestampMs: Date.parse('2026-08-24T00:00:00.000Z'),
    dayKey: '2026-08-24',
    hourLabel: '00:00',
    model: 'gpt-5.4',
    endpoint: 'POST /v1/responses',
    endpointMethod: 'POST',
    endpointPath: '/v1/responses',
    sourceKey: 'source:key',
    source: 'source.json',
    sourceIdentity: 'source.json',
    sourceMasked: 'source.json',
    account: 'same@example.com',
    accountIdentity: 'same@example.com',
    accountMasked: 'sam***@example.com',
    authIndex: '-',
    authIndexIdentity: '',
    authIndexMasked: '-',
    authLabel: '-',
    authLabelIdentity: '',
    projectId: '-',
    apiKeyHash: '',
    apiKeyLabel: '-',
    apiKeyMasked: '-',
    provider: 'codex',
    providerIdentity: 'codex',
    planType: '-',
    channel: 'codex',
    channelHost: '-',
    channelDisabled: false,
    failed: false,
    statsIncluded: true,
    latencyMs: 100,
    ttftMs: null,
    tokensPerSecond: null,
    inputTokens: 1,
    outputTokens: 1,
    reasoningTokens: 0,
    cachedTokens: 0,
    cacheReadTokens: 0,
    cacheCreationTokens: 0,
    totalTokens: 2,
    totalCost: 0,
    taskKey: 'task-1',
    searchText: 'same@example.com',
    ...overrides,
  }) as MonitoringEventRow;

describe('buildAccountRows opaque source display fallback', () => {
  const validLowerHash = '0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef';
  const validMixedHash = '0123456789ABCDEF0123456789abcdef0123456789ABCDEF0123456789abcdef';

  it.each([
    `h:${validLowerHash}`,
    `h:${validMixedHash}`,
    'k:0123456789abcdef',
    'k:0123456789ABCDEF',
    'm:sk-1...cdef',
  ])('prefers single effective channel label over opaque usage source %s', (opaqueAccount) => {
    const [row] = buildAccountRows([
      eventRow({
        account: opaqueAccount,
        accountIdentity: opaqueAccount,
        accountMasked: opaqueAccount,
        source: opaqueAccount,
        sourceIdentity: opaqueAccount,
        sourceMasked: opaqueAccount,
        channel: 'OpenRouter Team',
      }),
    ]);

    expect(row.displayAccount).toBe('OpenRouter Team');
  });

  it('keeps the h:<sha256> account label when multiple distinct channels or no effective channel exist', () => {
    const hashedAccount = `h:${validLowerHash}`;

    const [multiChannelRow] = buildAccountRows([
      eventRow({
        id: 'event-1',
        account: hashedAccount,
        accountIdentity: hashedAccount,
        accountMasked: hashedAccount,
        source: hashedAccount,
        sourceIdentity: hashedAccount,
        sourceMasked: hashedAccount,
        channel: 'Relay Alpha',
      }),
      eventRow({
        id: 'event-2',
        account: hashedAccount,
        accountIdentity: hashedAccount,
        accountMasked: hashedAccount,
        source: hashedAccount,
        sourceIdentity: hashedAccount,
        sourceMasked: hashedAccount,
        channel: 'Relay Beta',
      }),
    ]);
    expect(multiChannelRow.displayAccount).toBe(hashedAccount);

    const [noChannelRow] = buildAccountRows([
      eventRow({
        account: hashedAccount,
        accountIdentity: hashedAccount,
        accountMasked: hashedAccount,
        source: hashedAccount,
        sourceIdentity: hashedAccount,
        sourceMasked: hashedAccount,
        channel: '-',
      }),
    ]);
    expect(noChannelRow.displayAccount).toBe(hashedAccount);
  });

  it('keeps non-opaque, malformed h:, and non-standard historical k: account labels even when a single channel exists', () => {
    const [emailRow] = buildAccountRows([
      eventRow({
        account: 'alice@example.com',
        accountIdentity: 'alice@example.com',
        channel: 'OpenRouter Team',
      }),
    ]);
    expect(emailRow.displayAccount).toBe('alice@example.com');

    const [malformedHashRow] = buildAccountRows([
      eventRow({
        account: 'h:not-a-64-char-hex',
        accountIdentity: 'h:not-a-64-char-hex',
        channel: 'OpenRouter Team',
      }),
    ]);
    expect(malformedHashRow.displayAccount).toBe('h:not-a-64-char-hex');

    const [nonStandardKeyRow] = buildAccountRows([
      eventRow({
        account: 'k:legacy-short',
        accountIdentity: 'k:legacy-short',
        channel: 'OpenRouter Team',
      }),
    ]);
    expect(nonStandardKeyRow.displayAccount).toBe('k:legacy-short');
  });
});

describe('buildScopeFilteredRows client_category and fail_code', () => {
  it('matches client_category strictly with case-insensitive normalized comparison', () => {
    const rows = [
      eventRow({ id: 'ide-row', clientCategory: 'claude_code' }),
      eventRow({ id: 'other-row', clientCategory: 'codex_cli' }),
      eventRow({ id: 'missing-row' }),
    ];

    const filtered = buildScopeFilteredRows(rows, { clientCategory: ' CLAUDE_CODE ' });
    expect(filtered.map((row) => row.id)).toEqual(['ide-row']);

    const unmatched = buildScopeFilteredRows(rows, { clientCategory: 'claude' });
    expect(unmatched).toEqual([]);
  });

  it('matches fail_code against row.failCode with status/header fallbacks', () => {
    const rows = [
      eventRow({ id: 'code-row', failCode: 'rate_limit' }),
      eventRow({ id: 'status-row', failStatusCode: 429 }),
      eventRow({ id: 'header-row', headerErrorCode: 'insufficient_quota' }),
      eventRow({ id: 'no-code-row' }),
    ];

    expect(buildScopeFilteredRows(rows, { failCode: 'RATE_LIMIT' }).map((row) => row.id)).toEqual([
      'code-row',
    ]);
    expect(buildScopeFilteredRows(rows, { failCode: '429' }).map((row) => row.id)).toEqual([
      'status-row',
    ]);
    expect(
      buildScopeFilteredRows(rows, { failCode: 'insufficient_quota' }).map((row) => row.id)
    ).toEqual(['header-row']);
    expect(buildScopeFilteredRows(rows, { failCode: 'not-present' })).toEqual([]);
  });

  it('applies client_category and fail_code together with other scope filters', () => {
    const rows = [
      eventRow({
        id: 'match',
        clientCategory: 'claude_code',
        failCode: 'rate_limit',
        model: 'gpt-4o',
      }),
      eventRow({
        id: 'wrong-category',
        clientCategory: 'codex_cli',
        failCode: 'rate_limit',
        model: 'gpt-4o',
      }),
      eventRow({
        id: 'wrong-fail-code',
        clientCategory: 'claude_code',
        failCode: 'timeout',
        model: 'gpt-4o',
      }),
    ];

    expect(
      buildScopeFilteredRows(rows, {
        clientCategory: 'claude_code',
        failCode: 'rate_limit',
        model: 'gpt-4o',
      }).map((row) => row.id)
    ).toEqual(['match']);
  });
});

describe('buildScopeFilteredRows lineage aliases', () => {
  const rows = [
    eventRow({ id: 'current', authIndex: 'new', source: 'new.json' }),
    eventRow({ id: 'old', authIndex: 'OLD', source: 'old.json' }),
    eventRow({ id: 'masked', authIndex: 'old', source: '-', sourceMasked: 'old.json' }),
    eventRow({ id: 'identity', authIndex: 'old', source: '-', sourceMasked: '-', sourceIdentity: 'old.json' }),
    eventRow({ id: 'unrelated', authIndex: 'other', source: 'other.json' }),
    eventRow({ id: 'other-provider', authIndex: 'old', source: 'old.json', provider: 'other', providerIdentity: 'other' }),
    eventRow({ id: 'other-model', authIndex: 'old', source: 'old.json', model: 'other' }),
    eventRow({ id: 'failed', authIndex: 'old', source: 'old.json', failed: true }),
  ];
  const aliases = { auth_indices: [' OLD ', ''], auth_files: [' OLD.JSON ', ''] };

  it('preserves original index and file filtering without aliases', () => {
    expect(buildScopeFilteredRows(rows, { authIndex: 'new' }).map((row) => row.id)).toEqual(['current']);
    expect(buildScopeFilteredRows(rows, { authFile: 'new.json' }).map((row) => row.id)).toEqual(['current']);
    expect(buildScopeFilteredRows(rows, { account: 'auth:new' }).map((row) => row.id)).toEqual(['current']);
  });

  it('bridges indices and all file identity fields while retaining other filters', () => {
    const filters = { authIndex: 'new', authFile: 'new.json', provider: 'codex', model: 'gpt-5.4', status: 'success' as const };
    expect(buildScopeFilteredRows(rows, filters, aliases).map((row) => row.id)).toEqual([
      'current', 'old', 'masked', 'identity',
    ]);
    expect(buildScopeFilteredRows(rows, { ...filters, account: 'auth:new' }, aliases).map((row) => row.id)).toEqual([
      'current', 'old', 'masked', 'identity',
    ]);
    expect(buildScopeFilteredRows(rows, { ...filters, account: 'auth:new' }, {}).map((row) => row.id)).toEqual(['current']);
  });
});

describe('event lineage and provider scope', () => {
  it('uses metadata provider when an event has no provider snapshot', () => {
    const event: MonitoringAnalyticsEventRow = {
      event_hash: 'legacy', timestamp_ms: Date.parse('2026-08-24T00:00:00Z'),
      model: 'model', endpoint: '/v1/chat', method: 'POST', path: '/v1/chat',
      auth_index: 'auth-1', source: 'account', source_hash: '', api_key_hash: '',
      account_snapshot: '', auth_label_snapshot: '', auth_provider_snapshot: '',
      input_tokens: 1, output_tokens: 1, cached_tokens: 0, cache_read_tokens: 0,
      cache_creation_tokens: 0, reasoning_tokens: 0, total_tokens: 2, latency_ms: 100, failed: false,
    };
    const rows = buildEventRows(
      buildUsageDetailsFromAnalyticsEvents([event]),
      new Map([['auth-1', { authIndex: 'auth-1', label: 'Account', account: 'account', provider: 'codex', status: 'active', disabled: false, unavailable: false, runtimeOnly: false, planType: '', updatedAt: '' }]]),
      new Map(), { byAuthIndex: new Map(), bySource: new Map(), byIdentityKey: new Map() },
      new Map(), {}, new Map()
    );
    expect(rows[0].providerIdentity).toBe('');
    expect(rows[0].provider).toBe('codex');
    expect(buildScopeFilteredRows(rows, { provider: 'codex' })).toEqual(rows);
    const account = buildMonitoringAccountFilterValue({ account: 'account', provider: 'codex' });
    expect(buildScopeFilteredRows(rows, { account })).toEqual(rows);
  });

  it.each([
    ['gemini-interactions', 'interactions'], ['vertex-compat', 'vertex'],
    ['openai', 'openai-compatibility'], ['openai-compatible-custom', 'openai'],
    ['grok', 'xai'], ['X_AI', 'xai'],
  ])('matches provider aliases %s and %s in both filters', (identity, selector) => {
    const rows = [eventRow({ provider: identity, providerIdentity: identity })];
    expect(buildScopeFilteredRows(rows, { provider: selector })).toEqual(rows);
    const account = buildMonitoringAccountFilterValue({ account: 'same@example.com', provider: selector });
    expect(buildScopeFilteredRows(rows, { account })).toEqual(rows);
  });

  it('retains snapshots belonging to a confirmed lineage through analytics conversion', () => {
    const event: MonitoringAnalyticsEventRow = {
      event_hash: 'old', timestamp_ms: Date.parse('2026-08-24T00:00:00Z'),
      model: 'model', endpoint: '/v1/chat', method: 'POST', path: '/v1/chat',
      auth_index: 'old-idx', auth_file_snapshot: 'old.json', source: 'user@example.com',
      source_hash: '', api_key_hash: '', account_snapshot: '', auth_label_snapshot: 'Friendly Label',
      auth_provider_snapshot: 'antigravity', input_tokens: 1, output_tokens: 1,
      cached_tokens: 0, cache_read_tokens: 0, cache_creation_tokens: 0, reasoning_tokens: 0,
      total_tokens: 2, latency_ms: 100, failed: false,
    };
    const rows = buildEventRows(
      buildUsageDetailsFromAnalyticsEvents([event, { ...event, event_hash: 'other', auth_file_snapshot: 'other.json' }]),
      new Map(), new Map(), { byAuthIndex: new Map(), bySource: new Map(), byIdentityKey: new Map() },
      new Map(), {}, new Map()
    );
    const filters = { authFile: 'new.json', authIndex: 'new-idx', provider: 'antigravity' };
    expect(rows.map((row) => row.authFileIdentity)).toEqual(['old.json', 'other.json']);
    expect(buildScopeFilteredRows(rows, filters, { auth_files: ['old.json'], auth_indices: ['old-idx'] }))
      .toEqual([rows[0]]);
    expect(buildScopeFilteredRows(rows, filters)).toEqual([]);
    expect(buildScopeFilteredRows(rows, { authFile: 'old.json' })).toEqual([rows[0]]);
  });

  it('normalizes provider aliases for direct and account-scoped filters', () => {
    const rows = ['grok', 'x-ai', 'x_ai', 'gemini_cli', 'claude'].map((provider) =>
      eventRow({ id: provider, provider, providerIdentity: provider })
    );
    expect(buildScopeFilteredRows(rows, { provider: 'xai' }).map((row) => row.id))
      .toEqual(['grok', 'x-ai', 'x_ai']);
    expect(buildScopeFilteredRows(rows, { provider: 'gemini-cli' }).map((row) => row.id))
      .toEqual(['gemini_cli']);
    const account = buildMonitoringAccountFilterValue({ account: 'same@example.com', provider: 'xai' });
    expect(buildScopeFilteredRows(rows, { account }).map((row) => row.id))
      .toEqual(['grok', 'x-ai', 'x_ai']);
  });
});
