import { describe, expect, it } from 'vitest';
import { buildRealtimeSourceDisplay } from '@/features/monitoring/realtimeSourceDisplay';
import { resolveAccountDisplayText } from '@/features/monitoring/accountOverviewState';
import type { MonitoringAuthMeta } from './types';
import type { ModelPrice, UsageDetailWithEndpoint } from '@/utils/usage';
import { buildSourceInfoMap } from '@/utils/sourceResolver';
import { sha256Hex } from '@/utils/apiKeyHash';
import { buildEventRows } from './eventRows';
import { buildAccountRows, buildApiKeyRows, buildMonitoringSummary } from './rowBuilders';

const buildRows = (
  overrides: Partial<UsageDetailWithEndpoint> = {},
  modelPrices: Record<string, ModelPrice> = {}
) =>
  buildEventRows(
    [
      {
        timestamp: '2026-05-19T10:00:00Z',
        source: 'alice@example.com',
        auth_index: 'auth-1',
        latency_ms: 1500,
        ttft_ms: 500,
        tokens: {
          input_tokens: 10,
          output_tokens: 20,
          total_tokens: 30,
        },
        failed: false,
        __modelName: 'gpt-5.4',
        __endpoint: 'POST /v1/chat/completions',
        __endpointMethod: 'POST',
        __endpointPath: '/v1/chat/completions',
        __timestampMs: Date.parse('2026-05-19T10:00:00Z'),
        ...overrides,
      },
    ],
    new Map(),
    new Map(),
    { byAuthIndex: new Map(), bySource: new Map(), byIdentityKey: new Map() },
    new Map(),
    modelPrices,
    new Map()
  );

describe('buildEventRows', () => {
  it('preserves persisted account identity fields before display enrichment', () => {
    const [row] = buildRows({
      account_snapshot: '',
      auth_label_snapshot: 'Shared Label',
      auth_provider_snapshot: '',
      provider: 'antigravity',
    });

    expect(row.accountIdentity).toBe('');
    expect(row.authLabelIdentity).toBe('Shared Label');
    expect(row.authIndexIdentity).toBe('auth-1');
    expect(row.sourceIdentity).toBe('alice@example.com');
    expect(row.providerIdentity).toBe('antigravity');
    expect(row.provider).toBe('antigravity');
  });

  it('keeps providerIdentity empty when only display metadata has a provider', () => {
    const authMetaMap = new Map<string, MonitoringAuthMeta>([
      [
        'auth-1',
        {
          authIndex: 'auth-1',
          label: 'Codex Label',
          account: 'codex@example.com',
          provider: 'codex',
          status: 'active',
          disabled: false,
          unavailable: false,
          runtimeOnly: false,
          planType: '',
          updatedAt: '',
        },
      ],
    ]);

    const [row] = buildEventRows(
      [
        {
          timestamp: '2026-05-19T10:00:00Z',
          source: 'alice@example.com',
          auth_index: 'auth-1',
          latency_ms: 1500,
          ttft_ms: 500,
          tokens: { input_tokens: 10, output_tokens: 20, total_tokens: 30 },
          failed: false,
          __modelName: 'gpt-5.4',
          __endpoint: 'POST /v1/chat/completions',
          __endpointMethod: 'POST',
          __endpointPath: '/v1/chat/completions',
          __timestampMs: Date.parse('2026-05-19T10:00:00Z'),
          account_snapshot: '',
          auth_provider_snapshot: '',
          provider: '',
        },
      ],
      authMetaMap,
      new Map(),
      { byAuthIndex: new Map(), bySource: new Map(), byIdentityKey: new Map() },
      new Map(),
      {},
      new Map()
    );

    expect(row.providerIdentity).toBe('');
    expect(row.provider).toBe('codex');
  });

  it('uses event provider for providerIdentity when snapshot is empty', () => {
    const [row] = buildRows({
      account_snapshot: '',
      auth_provider_snapshot: '',
      provider: 'antigravity',
    });

    expect(row.providerIdentity).toBe('antigravity');
  });

  it('calculates tokens per second from total latency', () => {
    const [row] = buildRows();

    expect(row.latencyMs).toBe(1500);
    expect(row.ttftMs).toBe(500);
    expect(row.tokensPerSecond).toBeCloseTo(20 / 1.5);
  });

  it('does not use TTFT to calculate tokens per second', () => {
    const [withoutTTFT] = buildRows({ ttft_ms: undefined });
    const [smallTTFT] = buildRows({ ttft_ms: 100 });
    const [invalidTTFT] = buildRows({ ttft_ms: 2000 });

    expect(withoutTTFT.tokensPerSecond).toBeCloseTo(20 / 1.5);
    expect(smallTTFT.tokensPerSecond).toBeCloseTo(20 / 1.5);
    expect(invalidTTFT.tokensPerSecond).toBeCloseTo(20 / 1.5);
  });

  it('does not calculate TPS without output tokens or total latency', () => {
    const [noOutput] = buildRows({ tokens: { output_tokens: 0 } });
    const [noLatency] = buildRows({ latency_ms: undefined });
    const [zeroLatency] = buildRows({ latency_ms: 0 });

    expect(noOutput.tokensPerSecond).toBeNull();
    expect(noLatency.tokensPerSecond).toBeNull();
    expect(zeroLatency.tokensPerSecond).toBeNull();
  });

  it('derives missing total from normalized input without adding cache twice', () => {
    const [row] = buildRows(
      {
        tokens: {
          input_tokens: 100,
          output_tokens: 20,
          cache_read_tokens: 40,
        },
      },
      {
        'gpt-5.4': { prompt: 1, completion: 2, cache: 0.1, cacheRead: 0.1 },
      }
    );

    expect(row.totalTokens).toBe(120);
    expect(row.totalCost).toBeCloseTo(0.000104);
  });

  it('keeps CPA executor and service tier metadata searchable', () => {
    const [row] = buildRows({
      executor_type: 'codex',
      service_tier: 'priority',
      request_service_tier: 'priority',
      response_service_tier: 'default',
      reasoning_effort: 'medium',
    });

    expect(row.executorType).toBe('codex');
    expect(row.serviceTier).toBe('priority');
    expect(row.requestServiceTier).toBe('priority');
    expect(row.responseServiceTier).toBe('default');
    expect(row.searchText).toContain('codex');
    expect(row.searchText).toContain('priority');
    expect(row.searchText).toContain('default');
    expect(row.searchText).toContain('medium');
  });

  it('uses the analytics model as primary identity while keeping requested and resolved models searchable', () => {
    const [row] = buildRows({
      __modelName: 'deepseek-v4-flash',
      __requestedModel: 'deepseek-v4-flash(max)',
      __resolvedModel: 'resolved-deepseek-v4-flash',
    });

    expect(row.model).toBe('deepseek-v4-flash');
    expect(row.requestedModel).toBe('deepseek-v4-flash(max)');
    expect(row.resolvedModel).toBe('resolved-deepseek-v4-flash');
    expect(row.searchText).toContain('deepseek-v4-flash(max)');
    expect(row.searchText).toContain('resolved-deepseek-v4-flash');
  });

  it('preserves response model on the realtime row without adding it to search text', () => {
    const [row] = buildRows({
      __modelName: 'gemini-4-neon',
      __requestedModel: 'gemini-4-neon-high',
      __resolvedModel: 'gemini-4-neon-high',
      __responseModel: 'gemini-4-neon',
    });

    expect(row.responseModel).toBe('gemini-4-neon');
    expect(row.searchText).toContain('gemini-4-neon-high');
  });

  it('keeps downstream request metadata searchable', () => {
    const [row] = buildRows({
      client_ip: '192.0.2.10',
      x_forwarded_for: '203.0.113.5, 198.51.100.8',
      user_agent: 'test-client/1.0',
    });

    expect(row.clientIp).toBe('192.0.2.10');
    expect(row.xForwardedFor).toBe('203.0.113.5, 198.51.100.8');
    expect(row.userAgent).toBe('test-client/1.0');
    expect(row.searchText).toContain('192.0.2.10');
    expect(row.searchText).toContain('198.51.100.8');
    expect(row.searchText).toContain('test-client/1.0');
  });

  it('keeps response header diagnostics searchable', () => {
    const [row] = buildRows({
      failed: true,
      fail_status_code: 429,
      response_metadata: {
        quota: {
          plan_type: 'plus',
          used_percent: 87,
          recover_at_ms: 1780000060000,
        },
        errors: {
          kind: 'rate_limit',
          code: 'retry_after',
        },
        trace: {
          primary_trace_id: 'req-header',
        },
      },
      header_quota_recover_at_ms: 1780000060000,
      header_quota_used_percent: 87,
      header_quota_plan_type: 'plus',
      header_error_kind: 'rate_limit',
      header_error_code: 'retry_after',
      header_trace_id: 'req-header',
    });

    expect(row.responseMetadata?.quota?.plan_type).toBe('plus');
    expect(row.headerQuotaUsedPercent).toBe(87);
    expect(row.headerTraceId).toBe('req-header');
    expect(row.searchText).toContain('rate_limit');
    expect(row.searchText).toContain('retry_after');
    expect(row.searchText).toContain('req-header');
    expect(row.searchText).toContain('plus');
  });

  it('derives response header diagnostics from metadata-only usage details', () => {
    const [row] = buildRows({
      failed: true,
      fail_status_code: 429,
      response_metadata: {
        quota: {
          active_limit: 'premium',
          used_percent: 92,
          recover_at_ms: 1780000120000,
        },
        errors: {
          kind: 'rate_limit',
          ide_error_code: 'usage_limit_reached',
        },
        trace: {
          primary_trace_id: 'req-metadata-only',
        },
      },
    });

    expect(row.headerQuotaPlanType).toBe('premium');
    expect(row.headerQuotaUsedPercent).toBe(92);
    expect(row.headerQuotaRecoverAtMs).toBe(1780000120000);
    expect(row.headerErrorKind).toBe('rate_limit');
    expect(row.headerErrorCode).toBe('usage_limit_reached');
    expect(row.headerTraceId).toBe('req-metadata-only');
    expect(row.searchText).toContain('usage_limit_reached');
    expect(row.searchText).toContain('req-metadata-only');
    expect(row.searchText).toContain('premium');
  });

  it('keeps shared display names while distinguishing known providers in realtime cells', () => {
    const sharedKey = 'sk-shared1234567890abcdef';
    const sourceInfoMap = buildSourceInfoMap({
      codexApiKeys: [
        {
          apiKey: sharedKey,
          prefix: 'Shared Relay',
          baseUrl: 'https://api.shared.example/v1',
        },
      ],
      claudeApiKeys: [
        {
          apiKey: sharedKey,
          prefix: 'Shared Relay',
          baseUrl: 'https://api.shared.example/v1',
        },
      ],
    });
    const [row] = buildEventRows(
      [
        {
          timestamp: '2026-05-19T10:00:00Z',
          source: 'm:sk-s...cdef',
          auth_index: null,
          auth_provider_snapshot: 'codex',
          latency_ms: 1500,
          tokens: {
            input_tokens: 10,
            output_tokens: 20,
            total_tokens: 30,
          },
          failed: false,
          __modelName: 'gpt-5.4',
          __endpoint: 'POST /v1/chat/completions',
          __endpointMethod: 'POST',
          __endpointPath: '/v1/chat/completions',
          __timestampMs: Date.parse('2026-05-19T10:00:00Z'),
        },
      ],
      new Map(),
      new Map(),
      sourceInfoMap,
      new Map(),
      {},
      new Map()
    );

    const t = ((key: string) => key) as Parameters<typeof buildRealtimeSourceDisplay>[1];
    const display = buildRealtimeSourceDisplay(row, t);

    expect(row.source).toBe('Shared Relay');
    expect(row.sourceKey).toBe('codex:0');
    expect(row.provider).toBe('codex');
    expect(display.primary).toBe('Shared Relay');
  });

  it('shows the correct upstream for reordered Codex/Claude shared keys (#1013)', () => {
    const keys = [
      'sk-1000000000000001',
      'sk-2000000000000002',
      'sk-3000000000000003',
      'sk-4000000000000004',
    ];
    const sourceInfoMap = buildSourceInfoMap({
      codexApiKeys: keys.map((apiKey) => ({
        apiKey,
        baseUrl: 'https://relay-a.example/v1',
      })),
      claudeApiKeys: [keys[1], keys[0], keys[3]].map((apiKey) => ({
        apiKey,
        baseUrl: 'https://relay-a.example',
        excludedModels: ['*'],
      })),
    });
    const timestamp = '2026-05-19T10:00:00Z';
    const events = keys.map((_, index) => ({
      timestamp,
      source: `m:sk-${index + 1}...000${index + 1}`,
      auth_index: null,
      auth_label_snapshot: 'codex',
      auth_provider_snapshot: index === 0 ? 'codex' : '',
      provider: 'codex',
      latency_ms: 1000,
      tokens: { input_tokens: 10, output_tokens: 20, total_tokens: 30 },
      failed: false,
      __modelName: 'gpt-5.4',
      __endpoint: 'POST /v1/chat/completions',
      __timestampMs: Date.parse(timestamp) + index,
    }));
    const rows = buildEventRows(
      events,
      new Map(),
      new Map(),
      sourceInfoMap,
      new Map(),
      {},
      new Map()
    );
    const t = ((key: string) => key) as Parameters<typeof buildRealtimeSourceDisplay>[1];

    expect(rows).toHaveLength(4);
    rows.forEach((row, index) => {
      expect(row.source).toBe(`relay-a.example #${index + 1}`);
      expect(row.sourceKey).toBe(`codex:${index}`);
      expect(buildRealtimeSourceDisplay(row, t).primary).toBe(`relay-a.example #${index + 1}`);
    });

    const [claudeRow] = buildEventRows(
      [
        {
          ...events[0],
          auth_label_snapshot: 'claude',
          auth_provider_snapshot: 'claude',
          provider: 'claude',
        },
      ],
      new Map(),
      new Map(),
      sourceInfoMap,
      new Map(),
      {},
      new Map()
    );
    expect(claudeRow.source).toBe('relay-a.example #2');
    expect(claudeRow.sourceKey).toBe('claude:1');
    expect(buildRealtimeSourceDisplay(claudeRow, t).primary).toBe('relay-a.example #2');

    const [unknownRow] = buildEventRows(
      [{ ...events[0], auth_label_snapshot: '', auth_provider_snapshot: '', provider: '' }],
      new Map(),
      new Map(),
      sourceInfoMap,
      new Map(),
      {},
      new Map()
    );
    expect(unknownRow.source).toBe('m:sk-1...0001');
    expect(unknownRow.sourceKey).toBe('source:m:sk-1...0001');

    const [customLabelRow] = buildEventRows(
      [{ ...events[0], auth_label_snapshot: 'Human-readable Relay' }],
      new Map(),
      new Map(),
      sourceInfoMap,
      new Map(),
      {},
      new Map()
    );
    expect(customLabelRow.source).toBe('Human-readable Relay');
  });

  it('prefers multi-key OpenAI-compatible disambiguation in realtime source cells', () => {
    const sourceInfoMap = buildSourceInfoMap({
      openaiCompatibility: [
        {
          name: 'kuaileshifu',
          baseUrl: 'https://api.kuaileshifu.example/v1',
          apiKeyEntries: [
            { apiKey: 'sk-openai111111aaaa', authIndex: 'kuai-auth-1' },
            { apiKey: 'sk-openai222222bbbb', authIndex: 'kuai-auth-2' },
          ],
        },
      ],
    });
    const authMetaMap = new Map([
      [
        'kuai-auth-1',
        {
          authIndex: 'kuai-auth-1',
          label: 'kuaileshifu',
          account: 'kuaileshifu',
          provider: 'openai',
          status: 'active',
          disabled: false,
          unavailable: false,
          runtimeOnly: false,
          planType: '-',
          updatedAt: '',
        },
      ],
    ]);
    const channelByAuthIndex = new Map([
      [
        'kuai-auth-1',
        {
          key: 'openai:0',
          name: 'kuaileshifu',
          baseUrl: 'https://api.kuaileshifu.example/v1',
          host: 'api.kuaileshifu.example',
          disabled: false,
          authIndices: ['kuai-auth-1', 'kuai-auth-2'],
          modelNames: [],
        },
      ],
    ]);

    const [row] = buildEventRows(
      [
        {
          timestamp: '2026-05-19T10:00:00Z',
          source: 'm:sk-o...aaaa',
          auth_index: 'kuai-auth-1',
          account_snapshot: 'kuaileshifu',
          auth_label_snapshot: 'kuaileshifu',
          auth_provider_snapshot: 'openai',
          latency_ms: 1500,
          tokens: {
            input_tokens: 10,
            output_tokens: 20,
            total_tokens: 30,
          },
          failed: false,
          __modelName: 'gpt-4.1-mini',
          __endpoint: 'POST /v1/chat/completions',
          __endpointMethod: 'POST',
          __endpointPath: '/v1/chat/completions',
          __timestampMs: Date.parse('2026-05-19T10:00:00Z'),
        },
      ],
      authMetaMap,
      new Map(),
      sourceInfoMap,
      channelByAuthIndex,
      {},
      new Map()
    );

    const t = ((key: string) => {
      if (key === 'monitoring.filter_provider') return 'Provider';
      if (key === 'monitoring.column_host') return 'Host';
      if (key === 'monitoring.source') return 'Source';
      return key;
    }) as Parameters<typeof buildRealtimeSourceDisplay>[1];
    const display = buildRealtimeSourceDisplay(row, t);

    expect(row.source).toBe('kuaileshifu #1');
    expect(row.sourceMasked).toBe('kuaileshifu #1');
    expect(row.channel).toBe('kuaileshifu');
    expect(display.primary).toBe('kuaileshifu #1');
    expect(display.meta).toBe('Provider: openai');
  });

  it('resolves canonical h:<sha256> usage source to configured provider display name and identityKey (#781)', () => {
    const apiKey = 'sk-proj-codex-event-row-test-credential-secret-key';
    const hashedKey = sha256Hex(apiKey);
    const sourceInfoMap = buildSourceInfoMap({
      codexApiKeys: [
        {
          apiKey,
          baseUrl: 'https://api.codex-row.example/v1',
        },
      ],
    });

    const [row] = buildEventRows(
      [
        {
          timestamp: '2026-05-19T10:00:00Z',
          source: `h:${hashedKey}`,
          source_hash: hashedKey,
          auth_index: '',
          provider: 'codex',
          latency_ms: 1000,
          tokens: {
            input_tokens: 10,
            output_tokens: 20,
            total_tokens: 30,
          },
          failed: false,
          __modelName: 'gpt-5.4',
          __endpoint: 'POST /v1/chat/completions',
          __endpointMethod: 'POST',
          __endpointPath: '/v1/chat/completions',
          __timestampMs: Date.parse('2026-05-19T10:00:00Z'),
        },
      ],
      new Map(),
      new Map(),
      sourceInfoMap,
      new Map(),
      {},
      new Map()
    );

    expect(row.source).toBe('api.codex-row.example');
    expect(row.sourceKey).toBe('codex:0');
    expect(row.source).not.toContain('k:');
    expect(row.source).not.toContain('h:');
  });

  it('outputs the same sourceKey for legacy masked and new hashed source representations', () => {
    const apiKey = 'sk-proj-same-key-across-versions-0987654321';
    const hashedKey = sha256Hex(apiKey);
    const sourceInfoMap = buildSourceInfoMap({
      codexApiKeys: [
        {
          apiKey,
          baseUrl: 'https://api.same-key.example/v1',
        },
      ],
    });

    const buildSingle = (source: string) =>
      buildEventRows(
        [
          {
            timestamp: '2026-05-19T10:00:00Z',
            source,
            auth_index: '',
            provider: 'codex',
            latency_ms: 1000,
            tokens: { input_tokens: 10 },
            failed: false,
            __modelName: 'gpt-5.4',
            __endpoint: 'POST /v1/chat/completions',
            __endpointMethod: 'POST',
            __endpointPath: '/v1/chat/completions',
            __timestampMs: Date.parse('2026-05-19T10:00:00Z'),
          },
        ],
        new Map(),
        new Map(),
        sourceInfoMap,
        new Map(),
        {},
        new Map()
      )[0];

    const legacyRow = buildSingle('m:sk-p...4321');
    const hashedRow = buildSingle(`h:${hashedKey}`);

    expect(legacyRow.sourceKey).toBe('codex:0');
    expect(hashedRow.sourceKey).toBe('codex:0');
    expect(hashedRow.sourceKey).toBe(legacyRow.sourceKey);
    expect(hashedRow.source).toBe(legacyRow.source);
  });

  it('prefers configured resolvedSourceName over opaque historical snapshots across realtime and account views while preserving real human snapshots and multi-key disambiguation', () => {
    const singleKey = 'sk-proj-codex-opaque-snapshot-test-key-1234567890';
    const singleHashedKey = sha256Hex(singleKey);
    const multiKeyOne = 'sk-proj-codex-multi-opaque-key-one-11111111aaaa';
    const multiKeyTwo = 'sk-proj-codex-multi-opaque-key-two-22222222bbbb';
    const multiHashedKeyOne = sha256Hex(multiKeyOne);

    const sourceInfoMap = buildSourceInfoMap({
      codexApiKeys: [
        {
          name: 'Configured Codex Pool',
          prefix: 'shared-prefix',
          apiKey: singleKey,
          baseUrl: 'https://api.codex-pool.example/v1',
          authIndex: 'live-codex-idx',
        },
        {
          apiKey: multiKeyOne,
          baseUrl: 'https://relay.example.com/v1',
          authIndex: 'live-multi-1',
        },
        {
          apiKey: multiKeyTwo,
          baseUrl: 'https://relay.example.com/v1',
          authIndex: 'live-multi-2',
        },
      ],
    });

    const t = ((key: string) => {
      if (key === 'monitoring.filter_provider') return 'Provider';
      if (key === 'monitoring.column_host') return 'Host';
      if (key === 'monitoring.source') return 'Source';
      return key;
    }) as Parameters<typeof buildRealtimeSourceDisplay>[1];

    for (const opaqueSnapshot of [
      `h:${'1234567890abcdef'.repeat(4)}`,
      'k:0123456789abcdef',
      'm:sk-p...7890',
    ]) {
      const [row] = buildEventRows(
        [
          {
            timestamp: '2026-05-19T10:00:00Z',
            source: `h:${singleHashedKey}`,
            source_hash: singleHashedKey,
            auth_index: 'stale-missing-auth-idx',
            account_snapshot: opaqueSnapshot,
            auth_label_snapshot: opaqueSnapshot,
            auth_provider_snapshot: 'codex',
            latency_ms: 1000,
            tokens: { input_tokens: 10, output_tokens: 20, total_tokens: 30 },
            failed: false,
            __modelName: 'gpt-5.4',
            __endpoint: 'POST /v1/chat/completions',
            __endpointMethod: 'POST',
            __endpointPath: '/v1/chat/completions',
            __timestampMs: Date.parse('2026-05-19T10:00:00Z'),
          },
        ],
        new Map(),
        new Map(),
        sourceInfoMap,
        new Map(),
        {},
        new Map()
      );

      expect(row.source).toBe('Configured Codex Pool');
      expect(row.sourceMasked).toBe('Configured Codex Pool');
      expect(row.account).toBe('Configured Codex Pool');
      expect(row.accountMasked).toBe('Configured Codex Pool');
      expect(row.authLabel).toBe('Configured Codex Pool');
      expect(row.accountIdentity).toBe(opaqueSnapshot);
      expect(row.authLabelIdentity).toBe(opaqueSnapshot);

      const realtimeDisplay = buildRealtimeSourceDisplay(row, t, 'masked');
      expect(realtimeDisplay.primary).toBe('Configured Codex Pool');
      expect(realtimeDisplay.meta).toBe('Provider: codex');

      const [accountRow] = buildAccountRows([row]);
      const accountDisplay = resolveAccountDisplayText(accountRow, 'masked');
      expect(accountDisplay.primary).toBe('Configured Codex Pool');
      expect(accountDisplay.secondary).toBe('codex');
    }

    const [multiKeyRow] = buildEventRows(
      [
        {
          timestamp: '2026-05-19T10:00:00Z',
          source: `h:${multiHashedKeyOne}`,
          source_hash: multiHashedKeyOne,
          auth_index: '',
          account_snapshot: 'k:0123456789abcdef',
          auth_label_snapshot: 'm:sk-p...aaaa',
          auth_provider_snapshot: 'codex',
          latency_ms: 1000,
          tokens: { input_tokens: 10, output_tokens: 20, total_tokens: 30 },
          failed: false,
          __modelName: 'gpt-5.4',
          __endpoint: 'POST /v1/chat/completions',
          __endpointMethod: 'POST',
          __endpointPath: '/v1/chat/completions',
          __timestampMs: Date.parse('2026-05-19T10:00:00Z'),
        },
      ],
      new Map(),
      new Map(),
      sourceInfoMap,
      new Map(),
      {},
      new Map()
    );
    expect(multiKeyRow.source).toBe('relay.example.com #1');
    expect(buildRealtimeSourceDisplay(multiKeyRow, t, 'masked').primary).toBe(
      'relay.example.com #1'
    );

    const [humanSnapshotRow] = buildEventRows(
      [
        {
          timestamp: '2026-05-19T10:00:00Z',
          source: 't:shared-prefix',
          auth_index: 'rotated-out-idx',
          account_snapshot: 'Legacy Dedicated Relay',
          auth_label_snapshot: 'Legacy Dedicated Relay',
          auth_provider_snapshot: 'codex',
          latency_ms: 1000,
          tokens: { input_tokens: 10, output_tokens: 20, total_tokens: 30 },
          failed: false,
          __modelName: 'gpt-5.4',
          __endpoint: 'POST /v1/chat/completions',
          __endpointMethod: 'POST',
          __endpointPath: '/v1/chat/completions',
          __timestampMs: Date.parse('2026-05-19T10:00:00Z'),
        },
      ],
      new Map(),
      new Map(),
      sourceInfoMap,
      new Map(),
      {},
      new Map()
    );
    expect(humanSnapshotRow.source).toBe('Legacy Dedicated Relay');
    expect(humanSnapshotRow.account).toBe('Legacy Dedicated Relay');
    expect(buildRealtimeSourceDisplay(humanSnapshotRow, t, 'masked').primary).toBe(
      'Legacy Dedicated Relay'
    );
  });

  it('adds Gemini reasoning tokens to the derived total when the model is a custom alias with auth_type', () => {
    const [row] = buildRows({
      __modelName: 'my-alias',
      auth_type: 'gemini',
      tokens: {
        input_tokens: 100,
        output_tokens: 50,
        reasoning_tokens: 30,
      },
    });

    expect(row.totalTokens).toBe(180);
  });

  it('does not add reasoning tokens to the derived total for included models', () => {
    const [openaiRow] = buildRows({
      __modelName: 'gpt-5',
      tokens: { input_tokens: 100, output_tokens: 50, reasoning_tokens: 30 },
    });
    const [claudeRow] = buildRows({
      __modelName: 'claude-sonnet-4-5',
      tokens: { input_tokens: 100, output_tokens: 50, reasoning_tokens: 30 },
    });

    expect(openaiRow.totalTokens).toBe(150);
    expect(claudeRow.totalTokens).toBe(150);
  });

  it('includes Gemini reasoning tokens in totalCost without double-charging Claude or OpenAI', () => {
    const prices = {
      'gemini-2.5-pro': { prompt: 1.25, completion: 10, cache: 0.3125 },
      'my-alias': { prompt: 1.25, completion: 10, cache: 0.3125 },
      'gpt-5': { prompt: 1.25, completion: 10, cache: 0.3125 },
      'claude-sonnet-4-5': { prompt: 1.25, completion: 10, cache: 0.3125 },
    };

    const [geminiByName] = buildRows(
      {
        __modelName: 'gemini-2.5-pro',
        tokens: { input_tokens: 100, output_tokens: 10, reasoning_tokens: 10 },
      },
      prices
    );
    const [geminiByResolvedModel] = buildRows(
      {
        __modelName: 'my-alias',
        __resolvedModel: 'gemini-2.5-pro',
        auth_type: 'gemini',
        tokens: { input_tokens: 100, output_tokens: 10, reasoning_tokens: 10 },
      },
      prices
    );
    const [unresolvedAlias] = buildRows(
      {
        __modelName: 'my-alias',
        auth_type: 'gemini',
        tokens: { input_tokens: 100, output_tokens: 10, reasoning_tokens: 10 },
      },
      prices
    );
    const [openaiRow] = buildRows(
      {
        __modelName: 'gpt-5',
        auth_type: 'gemini',
        tokens: { input_tokens: 100, output_tokens: 10, reasoning_tokens: 10 },
      },
      prices
    );
    const [claudeRow] = buildRows(
      {
        __modelName: 'claude-sonnet-4-5',
        tokens: { input_tokens: 100, output_tokens: 10, reasoning_tokens: 10 },
      },
      prices
    );

    // 100 input * 1.25 + 20 output/reasoning * 10 -> 325 micros.
    expect(Math.round(geminiByName.totalCost * 1_000_000)).toBe(325);
    expect(Math.round(geminiByResolvedModel.totalCost * 1_000_000)).toBe(325);
    // Unresolved non-gemini alias matches Go pricing.CostForModel (225 micros) while derived total still uses auth_type.
    expect(Math.round(unresolvedAlias.totalCost * 1_000_000)).toBe(225);
    // Reasoning already inside output for OpenAI/Claude: 100 * 1.25 + 10 * 10 = 225 micros.
    expect(Math.round(openaiRow.totalCost * 1_000_000)).toBe(225);
    expect(Math.round(claudeRow.totalCost * 1_000_000)).toBe(225);
  });

  it('propagates costStatus, fallback reasons, and missing components for parity cases', () => {
    const [fallbackRow] = buildRows(
      {
        __modelName: 'custom-model',
        tokens: { input_tokens: 1_000_000, output_tokens: 0, cache_read_tokens: 1_000_000 },
      },
      {
        'custom-model': {
          prompt: 10,
          completion: 0,
          cache: 0,
          promptConfigured: true,
          cacheReadConfigured: false,
        },
      }
    );
    expect(fallbackRow.totalCost).toBeCloseTo(1.0, 9);
    expect(fallbackRow.costStatus).toBe('estimated_fallback');
    expect(fallbackRow.costFallbackReasons).toEqual(['cache_read_prompt_ratio_fallback']);

    const [explicitZeroRow] = buildRows(
      {
        __modelName: 'custom-model',
        tokens: { input_tokens: 1_000_000, output_tokens: 0, cache_read_tokens: 1_000_000 },
      },
      {
        'custom-model': {
          prompt: 10,
          completion: 0,
          cache: 0,
          cacheRead: 0,
          promptConfigured: true,
          cacheReadConfigured: true,
        },
      }
    );
    expect(explicitZeroRow.totalCost).toBe(0);
    expect(explicitZeroRow.costStatus).toBe('configured_zero');
    expect(explicitZeroRow.costFallbackReasons).toBeUndefined();

    const [unpricedRow] = buildRows(
      {
        __modelName: 'unknown-model',
        tokens: { input_tokens: 1_000_000, output_tokens: 0 },
      },
      {
        'other-model': { prompt: 10, completion: 20, cache: 1, promptConfigured: true, completionConfigured: true },
      }
    );
    expect(unpricedRow.totalCost).toBe(0);
    expect(unpricedRow.costStatus).toBe('unpriced');
    expect(unpricedRow.costMissingComponents).toEqual(['model']);

    const [partialRow] = buildRows(
      {
        __modelName: 'custom-model',
        tokens: { input_tokens: 1_000_000, output_tokens: 500_000 },
      },
      {
        'custom-model': {
          prompt: 0,
          completion: 20,
          cache: 0,
          promptConfigured: false,
          completionConfigured: true,
        },
      }
    );
    expect(partialRow.totalCost).toBeCloseTo(10.0, 9);
    expect(partialRow.costStatus).toBe('partial');
    expect(partialRow.costMissingComponents).toEqual(['prompt']);
  });

  it('reconciles the 5-event mixed dataset ($1.50 complete+fallback, $1.80 all-known subtotal, all 5 events retained)', () => {
    const prices: Record<string, ModelPrice> = {
      'model-complete': { prompt: 10, completion: 0, cache: 0, promptConfigured: true },
      'model-fallback': { prompt: 5, completion: 0, cache: 0, promptConfigured: true, cacheReadConfigured: false },
      'model-partial': { prompt: 0, completion: 30, cache: 0, promptConfigured: false, completionConfigured: true },
      'model-free': {
        prompt: 0,
        completion: 0,
        cache: 0,
        cacheRead: 0,
        promptConfigured: true,
        cacheReadConfigured: true,
      },
    };
    const rows = buildEventRows(
      [
        {
          timestamp: '2026-12-20T10:01:00Z',
          __timestampMs: Date.parse('2026-12-20T10:01:00Z'),
          __endpoint: 'POST /v1/chat/completions',
          source: 'acct-mix',
          auth_index: 'auth-mix',
          failed: false,
          __modelName: 'model-complete',
          tokens: { input_tokens: 100_000, output_tokens: 0, total_tokens: 100_000 },
        },
        {
          timestamp: '2026-12-20T10:02:00Z',
          __timestampMs: Date.parse('2026-12-20T10:02:00Z'),
          __endpoint: 'POST /v1/chat/completions',
          source: 'acct-mix',
          auth_index: 'auth-mix',
          failed: false,
          __modelName: 'model-fallback',
          tokens: { input_tokens: 1_000_000, cache_read_tokens: 1_000_000, output_tokens: 0, total_tokens: 1_000_000 },
        },
        {
          timestamp: '2026-12-20T10:03:00Z',
          __timestampMs: Date.parse('2026-12-20T10:03:00Z'),
          __endpoint: 'POST /v1/chat/completions',
          source: 'acct-mix',
          auth_index: 'auth-mix',
          failed: false,
          __modelName: 'model-partial',
          tokens: { input_tokens: 100_000, output_tokens: 10_000, total_tokens: 110_000 },
        },
        {
          timestamp: '2026-12-20T10:04:00Z',
          __timestampMs: Date.parse('2026-12-20T10:04:00Z'),
          __endpoint: 'POST /v1/chat/completions',
          source: 'acct-mix',
          auth_index: 'auth-mix',
          failed: false,
          __modelName: 'model-unpriced',
          tokens: { input_tokens: 100_000, output_tokens: 0, total_tokens: 100_000 },
        },
        {
          timestamp: '2026-12-20T10:05:00Z',
          __timestampMs: Date.parse('2026-12-20T10:05:00Z'),
          __endpoint: 'POST /v1/chat/completions',
          source: 'acct-mix',
          auth_index: 'auth-mix',
          failed: false,
          __modelName: 'model-free',
          tokens: { input_tokens: 100_000, cache_read_tokens: 100_000, output_tokens: 0, total_tokens: 100_000 },
        },
      ],
      new Map(),
      new Map(),
      { byAuthIndex: new Map(), bySource: new Map(), byIdentityKey: new Map() },
      new Map(),
      prices,
      new Map()
    );

    expect(rows).toHaveLength(5);
    const byModel = new Map(rows.map((r) => [r.model, r]));
    expect(byModel.get('model-complete')).toMatchObject({ totalCost: 1.0, costStatus: 'complete' });
    expect(byModel.get('model-fallback')).toMatchObject({
      totalCost: 0.5,
      costStatus: 'estimated_fallback',
      costFallbackReasons: ['cache_read_prompt_ratio_fallback'],
    });
    expect(byModel.get('model-partial')).toMatchObject({
      totalCost: 0.3,
      costStatus: 'partial',
      costMissingComponents: ['prompt'],
    });
    expect(byModel.get('model-unpriced')).toMatchObject({
      totalCost: 0,
      costStatus: 'unpriced',
      costMissingComponents: ['model'],
    });
    expect(byModel.get('model-free')).toMatchObject({ totalCost: 0, costStatus: 'configured_zero' });

    const completePlusFallback = rows
      .filter((r) => r.costStatus === 'complete' || r.costStatus === 'estimated_fallback' || r.costStatus === 'configured_zero')
      .reduce((acc, r) => acc + r.totalCost, 0);
    const allKnownSubtotal = rows.reduce((acc, r) => acc + r.totalCost, 0);
    const totalTokens = rows.reduce((acc, r) => acc + r.totalTokens, 0);

    expect(completePlusFallback).toBeCloseTo(1.5, 9);
    expect(allKnownSubtotal).toBeCloseTo(1.8, 9);
    expect(totalTokens).toBe(1_410_000);

    // Browser fallback summary matches server complete-only contract ($1.50, pricingPartial=true).
    const summary = buildMonitoringSummary(rows);
    expect(summary.totalCalls).toBe(5);
    expect(summary.totalTokens).toBe(1_410_000);
    expect(summary.totalCost).toBeCloseTo(1.5, 9);
    expect(summary.pricingPartial).toBe(true);
    expect(summary.pricingUnavailable).toBeUndefined();

    const accountRows = buildAccountRows(rows);
    expect(accountRows).toHaveLength(1);
    expect(accountRows[0].totalCost).toBeCloseTo(1.5, 9);
    expect(accountRows[0].pricingPartial).toBe(true);
    expect(accountRows[0].pricingUnavailable).toBeUndefined();

    const apiKeyRows = buildApiKeyRows(rows);
    expect(apiKeyRows).toHaveLength(1);
    expect(apiKeyRows[0].totalCost).toBeCloseTo(1.5, 9);
    expect(apiKeyRows[0].pricingPartial).toBe(true);
    expect(apiKeyRows[0].pricingUnavailable).toBeUndefined();

    // All-partial slice preserves both pricingUnavailable=true and pricingPartial=true (matching Go server).
    const allPartialRows = rows.filter((r) => r.model === 'model-partial');
    const partialSummary = buildMonitoringSummary(allPartialRows);
    expect(partialSummary.totalCost).toBe(0);
    expect(partialSummary.pricingUnavailable).toBe(true);
    expect(partialSummary.pricingPartial).toBe(true);

    const partialAccountRows = buildAccountRows(allPartialRows);
    expect(partialAccountRows[0].totalCost).toBe(0);
    expect(partialAccountRows[0].pricingUnavailable).toBe(true);
    expect(partialAccountRows[0].pricingPartial).toBe(true);
    expect(partialAccountRows[0].models[0].pricingUnavailable).toBe(true);
    expect(partialAccountRows[0].models[0].pricingPartial).toBe(true);

    const partialApiKeyRows = buildApiKeyRows(allPartialRows);
    expect(partialApiKeyRows[0].totalCost).toBe(0);
    expect(partialApiKeyRows[0].pricingUnavailable).toBe(true);
    expect(partialApiKeyRows[0].pricingPartial).toBe(true);
    expect(partialApiKeyRows[0].models[0].pricingUnavailable).toBe(true);
    expect(partialApiKeyRows[0].models[0].pricingPartial).toBe(true);
  });
});
