import { describe, expect, it } from 'vitest';
import type {
  MonitoringAnalyticsChannelShareRow,
  MonitoringAnalyticsEventRow,
} from '@/services/api/usageService';
import { buildSourceInfoMap } from '@/utils/sourceResolver';
import { sha256Hex } from '@/utils/apiKeyHash';
import { resolveAccountDisplayText } from '../accountOverviewState';
import {
  buildAnalyticsFilters,
  buildAccountRowsFromAnalytics,
  buildApiKeyRowsFromAnalytics,
  buildMonitoringAccountFilterValue,
  buildChannelRowsFromAnalytics,
  buildFailureRowsFromAnalytics,
  buildFailureSourceRowsFromAnalytics,
  buildFilterOptionsFromAnalytics,
  buildUsageDetailsFromAnalyticsEvents,
  parseMonitoringAccountFilterValue,
} from './analyticsAdapters';
import { buildEventRows } from './eventRows';

describe('buildUsageDetailsFromAnalyticsEvents', () => {
  it('maps resolved model and auth project snapshots into usage details', () => {
    const events: MonitoringAnalyticsEventRow[] = [
      {
        event_hash: 'event-1',
        timestamp_ms: Date.UTC(2026, 4, 20, 1, 2, 3),
        model: 'alias-model(max)',
        analytics_model: 'alias-model',
        requested_model: 'original-alias-model(max)',
        resolved_model: 'upstream-model',
        endpoint: 'POST /v1/chat/completions',
        method: 'POST',
        path: '/v1/chat/completions',
        client_ip: '192.0.2.10',
        x_forwarded_for: '203.0.113.5, 198.51.100.8',
        user_agent: 'test-client/1.0',
        auth_index: 'auth-1',
        source: 'source.json',
        source_hash: 'source-hash',
        api_key_hash: 'api-key-hash',
        account_snapshot: 'account@example.com',
        auth_label_snapshot: 'label',
        auth_provider_snapshot: 'codex',
        auth_project_id_snapshot: 'project-1',
        reasoning_effort: 'medium',
        input_tokens: 10,
        output_tokens: 5,
        cached_tokens: 0,
        cache_read_tokens: 4,
        cache_creation_tokens: 1,
        reasoning_tokens: 1,
        total_tokens: 18,
        latency_ms: 123,
        ttft_ms: 45,
        failed: true,
        fail_status_code: 429,
        fail_summary: 'rate limit exceeded',
      },
    ];

    const details = buildUsageDetailsFromAnalyticsEvents(events);

    expect(details[0]).toMatchObject({
      __modelName: 'alias-model',
      __requestedModel: 'original-alias-model(max)',
      __resolvedModel: 'upstream-model',
      analytics_model: 'alias-model',
      requested_model: 'original-alias-model(max)',
      auth_project_id_snapshot: 'project-1',
      client_ip: '192.0.2.10',
      x_forwarded_for: '203.0.113.5, 198.51.100.8',
      user_agent: 'test-client/1.0',
      reasoning_effort: 'medium',
      latency_ms: 123,
      ttft_ms: 45,
      tokens: {
        cached_tokens: 0,
        cache_read_tokens: 4,
        cache_creation_tokens: 1,
      },
      failed: true,
      fail_status_code: 429,
      fail_summary: 'rate limit exceeded',
    });
  });

  it('maps response model into realtime usage details', () => {
    const events: MonitoringAnalyticsEventRow[] = [
      {
        event_hash: 'event-response-model',
        timestamp_ms: Date.UTC(2026, 11, 12, 1, 2, 3),
        model: 'gemini-4-neon-high',
        requested_model: 'gemini-4-neon-high',
        resolved_model: 'gemini-4-neon-high',
        response_model: 'gemini-4-neon',
        endpoint: 'POST /v1/chat/completions',
        method: 'POST',
        path: '/v1/chat/completions',
        auth_index: '',
        source: '',
        source_hash: '',
        api_key_hash: '',
        account_snapshot: '',
        auth_label_snapshot: '',
        auth_provider_snapshot: 'antigravity',
        reasoning_effort: 'high',
        input_tokens: 1,
        output_tokens: 1,
        cached_tokens: 0,
        cache_read_tokens: 0,
        cache_creation_tokens: 0,
        reasoning_tokens: 0,
        total_tokens: 2,
        latency_ms: null,
        failed: false,
      },
    ];

    expect(buildUsageDetailsFromAnalyticsEvents(events)[0]).toMatchObject({
      __responseModel: 'gemini-4-neon',
      response_model: 'gemini-4-neon',
    });
  });

  it('derives analytics model when the backend field is absent', () => {
    const events: MonitoringAnalyticsEventRow[] = [
      {
        event_hash: 'event-legacy-model',
        timestamp_ms: Date.UTC(2026, 4, 20, 1, 2, 3),
        model: 'deepseek-v4-flash(max)',
        requested_model: 'deepseek-v4-flash(max)',
        endpoint: 'POST /v1/chat/completions',
        method: 'POST',
        path: '/v1/chat/completions',
        auth_index: '',
        source: '',
        source_hash: '',
        api_key_hash: '',
        account_snapshot: '',
        auth_label_snapshot: '',
        auth_provider_snapshot: '',
        input_tokens: 1,
        output_tokens: 0,
        cached_tokens: 0,
        cache_read_tokens: 0,
        cache_creation_tokens: 0,
        reasoning_tokens: 0,
        total_tokens: 1,
        latency_ms: null,
        failed: false,
      },
    ];

    expect(buildUsageDetailsFromAnalyticsEvents(events)[0]).toMatchObject({
      __modelName: 'deepseek-v4-flash',
      __requestedModel: 'deepseek-v4-flash(max)',
      analytics_model: 'deepseek-v4-flash',
    });
  });

  it('trusts backend-deduped cached tokens from analytics events', () => {
    const events: MonitoringAnalyticsEventRow[] = [
      {
        event_hash: 'event-cache',
        timestamp_ms: Date.UTC(2026, 4, 20, 1, 2, 3),
        model: 'mixed-cache-model',
        endpoint: 'POST /v1/chat/completions',
        method: 'POST',
        path: '/v1/chat/completions',
        auth_index: 'auth-1',
        source: 'source.json',
        source_hash: 'source-hash',
        api_key_hash: 'api-key-hash',
        account_snapshot: '',
        auth_label_snapshot: '',
        auth_provider_snapshot: '',
        input_tokens: 100,
        output_tokens: 20,
        cached_tokens: 5,
        cache_read_tokens: 4,
        cache_creation_tokens: 1,
        reasoning_tokens: 0,
        total_tokens: 130,
        latency_ms: null,
        failed: false,
      },
    ];

    const details = buildUsageDetailsFromAnalyticsEvents(events);

    expect(details[0].tokens.cached_tokens).toBe(5);
    expect(details[0].tokens.cache_read_tokens).toBe(4);
    expect(details[0].tokens.cache_creation_tokens).toBe(1);
  });

  it('passes auth_type through into usage details and preserves Gemini cost and total parity', () => {
    const events: MonitoringAnalyticsEventRow[] = [
      {
        event_hash: 'event-gemini-auth-type',
        timestamp_ms: Date.UTC(2026, 4, 20, 1, 2, 3),
        model: 'my-alias',
        requested_model: 'my-alias',
        resolved_model: 'gemini-2.5-pro',
        endpoint: 'POST /v1/chat/completions',
        method: 'POST',
        path: '/v1/chat/completions',
        auth_index: 'auth-1',
        source: 'source.json',
        source_hash: 'source-hash',
        api_key_hash: 'api-key-hash',
        account_snapshot: '',
        auth_label_snapshot: '',
        auth_provider_snapshot: '',
        auth_type: 'gemini',
        input_tokens: 100,
        output_tokens: 10,
        cached_tokens: 0,
        cache_read_tokens: 0,
        cache_creation_tokens: 0,
        reasoning_tokens: 10,
        total_tokens: 0,
        latency_ms: null,
        failed: false,
      },
    ];

    const details = buildUsageDetailsFromAnalyticsEvents(events);

    expect(details[0].auth_type).toBe('gemini');
    expect(details[0].__modelName).toBe('my-alias');

    const [row] = buildEventRows(
      details,
      new Map(),
      new Map(),
      buildSourceInfoMap({}),
      new Map(),
      {
        'my-alias': { prompt: 1.25, completion: 10, cache: 0.3125 },
        'gemini-2.5-pro': { prompt: 1.25, completion: 10, cache: 0.3125 },
      },
      new Map()
    );

    // Gemini resolved alias: 100 input * 1.25 + (10 + 10) output * 10 = 325 micros;
    // derived total includes reasoning: 100 + 10 + 10 = 120.
    expect(Math.round(row.totalCost * 1_000_000)).toBe(325);
    expect(row.totalTokens).toBe(120);

    // Unresolved custom alias with auth_type='gemini': derived total still includes
    // reasoning via auth_type (120), while cost matches Go pricing.CostForModel (225 micros).
    const unresolvedDetails = buildUsageDetailsFromAnalyticsEvents([
      { ...events[0], resolved_model: '' },
    ]);
    const [unresolvedRow] = buildEventRows(
      unresolvedDetails,
      new Map(),
      new Map(),
      buildSourceInfoMap({}),
      new Map(),
      { 'my-alias': { prompt: 1.25, completion: 10, cache: 0.3125 } },
      new Map()
    );
    expect(Math.round(unresolvedRow.totalCost * 1_000_000)).toBe(225);
    expect(unresolvedRow.totalTokens).toBe(120);
  });

  it('matches #162 Gemini 242-micros and Claude normalized-input parity through analytics events', () => {
    const fixturePrice = {
      prompt: 1,
      cache: 0.1,
      cacheRead: 0.1,
      cacheReadConfigured: true,
      cacheCreation: 1.25,
      cacheCreationConfigured: true,
      completion: 4,
    };
    const events: MonitoringAnalyticsEventRow[] = [
      {
        event_hash: 'event-ta2-gemini-242',
        timestamp_ms: Date.UTC(2026, 11, 20, 1, 0, 0),
        model: 'gemini-2.5-pro',
        requested_model: 'gemini-2.5-pro',
        resolved_model: 'gemini-2.5-pro',
        endpoint: 'POST /v1beta/models:generateContent',
        method: 'POST',
        path: '/v1beta/models:generateContent',
        auth_index: 'auth-g',
        source: 'gemini.json',
        source_hash: 'hash-g',
        api_key_hash: 'key-g',
        account_snapshot: '',
        auth_label_snapshot: '',
        auth_provider_snapshot: 'gemini',
        auth_type: 'gemini',
        input_tokens: 100,
        output_tokens: 30,
        cached_tokens: 0,
        cache_read_tokens: 20,
        cache_creation_tokens: 0,
        reasoning_tokens: 10,
        total_tokens: 0,
        latency_ms: null,
        failed: false,
      },
      {
        event_hash: 'event-ta2-claude-242',
        timestamp_ms: Date.UTC(2026, 11, 20, 1, 0, 1),
        model: 'claude-sonnet-4-5',
        requested_model: 'claude-sonnet-4-5',
        resolved_model: 'claude-sonnet-4-5',
        endpoint: 'POST /v1/messages',
        method: 'POST',
        path: '/v1/messages',
        auth_index: 'auth-c',
        source: 'claude.json',
        source_hash: 'hash-c',
        api_key_hash: 'key-c',
        account_snapshot: '',
        auth_label_snapshot: '',
        auth_provider_snapshot: 'anthropic',
        auth_type: 'claude',
        // Backend event page already projects normalized_total_input_tokens = 100 (80 uncached + 20 cache_read).
        input_tokens: 100,
        output_tokens: 40,
        cached_tokens: 0,
        cache_read_tokens: 20,
        cache_creation_tokens: 0,
        reasoning_tokens: 10,
        total_tokens: 0,
        latency_ms: null,
        failed: false,
      },
    ];

    const rows = buildEventRows(
      buildUsageDetailsFromAnalyticsEvents(events),
      new Map(),
      new Map(),
      buildSourceInfoMap({}),
      new Map(),
      {
        'gemini-2.5-pro': fixturePrice,
        'claude-sonnet-4-5': fixturePrice,
      },
      new Map()
    );
    const byModel = new Map(rows.map((r) => [r.model, r]));
    const geminiRow = byModel.get('gemini-2.5-pro')!;
    const claudeRow = byModel.get('claude-sonnet-4-5')!;

    // Gemini thoughts: U=80*1 + R=20*0.1 + (V=30 + Q=10)*4 = 242 micros (not 202); T = 100 + 30 + 10 = 140.
    expect(geminiRow.totalTokens).toBe(140);
    expect(Math.round(geminiRow.totalCost * 1_000_000)).toBe(242);
    // Claude included reasoning: U=80*1 + R=20*0.1 + O=40*4 = 242 micros; T = 100 + 40 = 140.
    expect(claudeRow.totalTokens).toBe(140);
    expect(Math.round(claudeRow.totalCost * 1_000_000)).toBe(242);
  });

  it('forwards client_category and fail_code into usage details and normalized event rows', () => {
    const events: MonitoringAnalyticsEventRow[] = [
      {
        event_hash: 'event-client-fail-1',
        request_id: 'req-client-fail-1',
        timestamp_ms: 1_797_901_200_000,
        model: 'gpt-5.4',
        auth_index: 'auth-1',
        api_key_hash: 'hash-1',
        source: 'auth-1',
        source_hash: 'source-hash-1',
        account_snapshot: '',
        auth_label_snapshot: '',
        auth_provider_snapshot: '',
        endpoint: 'POST /v1/responses',
        method: 'POST',
        path: '/v1/responses',
        input_tokens: 100,
        output_tokens: 20,
        reasoning_tokens: 0,
        cached_tokens: 0,
        cache_read_tokens: 0,
        cache_creation_tokens: 0,
        total_tokens: 120,
        latency_ms: null,
        failed: true,
        fail_status_code: 500,
        fail_code: 'stream_truncated',
        client_category: 'claude-code',
      },
    ];
    const details = buildUsageDetailsFromAnalyticsEvents(events);

    expect(details[0].client_category).toBe('claude-code');
    expect(details[0].fail_code).toBe('stream_truncated');

    const [row] = buildEventRows(
      details,
      new Map(),
      new Map(),
      buildSourceInfoMap({}),
      new Map(),
      {},
      new Map()
    );
    expect(row.clientCategory).toBe('claude-code');
    expect(row.failCode).toBe('stream_truncated');
    expect(row.searchText).toContain('claude-code');
    expect(row.searchText).toContain('stream_truncated');
  });
});

describe('buildAnalyticsFilters', () => {
  it.each([
    ['grok', 'xai'], ['gemini-interactions', 'interactions'],
    ['vertex-compat', 'vertex'], ['openai', 'openai-compatibility'],
    ['openai-compatible-custom', 'openai'], [' X_AI ', 'grok'],
  ])('intersects equivalent account provider %s and provider %s', (accountProvider, provider) => {
    const account = buildMonitoringAccountFilterValue({ account: 'account', provider: accountProvider });
    expect(buildAnalyticsFilters({ account, provider }, new Map(), [])).toEqual({
      accounts: ['account'], providers: [accountProvider.trim().toLowerCase()],
    });
  });

  it('maps client_category and fail_code drilldown filters into analytics filters', () => {
    const filters = buildAnalyticsFilters(
      {
        clientCategory: '  claude_code ',
        failCode: ' rate_limit ',
      },
      new Map(),
      []
    );

    expect(filters).toEqual({
      client_category: 'claude_code',
      fail_code: 'rate_limit',
    });
  });

  it('omits inactive client_category and fail_code filters', () => {
    const filters = buildAnalyticsFilters(
      {
        clientCategory: 'all',
        failCode: '   ',
      },
      new Map(),
      []
    );

    expect(filters).not.toHaveProperty('client_category');
    expect(filters).not.toHaveProperty('fail_code');
  });

  it('maps failed-only status and known accounts into backend filters', () => {
    const filters = buildAnalyticsFilters(
      {
        account: 'alice@example.com',
        status: 'failed',
      },
      new Map([
        [
          'auth-1',
          {
            authIndex: 'auth-1',
            label: 'Alice',
            account: 'alice@example.com',
            provider: 'codex',
            status: 'active',
            disabled: false,
            unavailable: false,
            runtimeOnly: false,
            planType: 'pro',
            updatedAt: '',
          },
        ],
      ]),
      []
    );

    expect(filters).toMatchObject({
      auth_indices: ['auth-1'],
      failed_only: true,
    });
    expect(filters.accounts).toBeUndefined();
  });

  it('falls back to account snapshot filters when auth metadata cannot resolve an account', () => {
    const filters = buildAnalyticsFilters(
      {
        account: 'legacy@example.com',
      },
      new Map(),
      []
    );

    expect(filters).toEqual({
      accounts: ['legacy@example.com'],
    });
  });

  it('maps account filter tokens into exact backend identity filters', () => {
    expect(
      buildAnalyticsFilters(
        {
          account: buildMonitoringAccountFilterValue({
            account: 'OpenAI Compatible',
            authIndices: ['openai-auth'],
          }),
        },
        new Map(),
        []
      )
    ).toEqual({
      auth_indices: ['openai-auth'],
    });

    expect(
      buildAnalyticsFilters(
        {
          account: buildMonitoringAccountFilterValue({
            account: 'OpenAI Compatible',
            sourceHashes: ['source-hash'],
          }),
        },
        new Map(),
        []
      )
    ).toEqual({
      source_hashes: ['source-hash'],
    });

    expect(
      buildAnalyticsFilters(
        {
          account: buildMonitoringAccountFilterValue({
            account: 'OpenAI Compatible',
            apiKeyHashes: ['API-Key-Hash'],
          }),
        },
        new Map(),
        []
      )
    ).toEqual({
      api_key_hashes: ['api-key-hash'],
    });
  });

  it('maps provider filters directly to backend providers without auth-metadata expansion', () => {
    const filters = buildAnalyticsFilters(
      {
        provider: 'legacy-provider',
      },
      new Map([
        [
          'auth-stale',
          {
            authIndex: 'auth-stale',
            provider: 'legacy-provider',
            label: 'Stale Auth',
            account: 'stale@example.com',
            status: 'active',
            disabled: false,
            unavailable: false,
            runtimeOnly: false,
            planType: 'pro',
            updatedAt: '',
          },
        ],
      ]),
      []
    );

    expect(filters).toEqual({
      providers: ['legacy-provider'],
    });
  });

  it('intersects provider and unresolved channel filters case-insensitively instead of appending', () => {
    expect(
      buildAnalyticsFilters(
        {
          provider: 'codex',
          channel: 'Codex',
        },
        new Map(),
        []
      )
    ).toEqual({
      providers: ['codex'],
    });

    expect(
      buildAnalyticsFilters(
        {
          provider: 'Codex',
          channel: 'codex',
        },
        new Map(),
        []
      )
    ).toEqual({
      providers: ['Codex'],
    });

    expect(
      buildAnalyticsFilters(
        {
          provider: 'codex',
          channel: 'antigravity',
        },
        new Map(),
        []
      )
    ).toEqual({
      providers: ['__no_matching_filter_value__'],
    });
  });

  it('maps usage analytics drilldown dimensions into backend filters', () => {
    const filters = buildAnalyticsFilters(
      {
        authFile: 'codex-auth.json',
        authIndex: 'auth-1',
        projectId: 'project-1',
        requestType: 'codex',
        minLatencyMs: 10_000,
        cacheStatus: 'hit',
      },
      new Map(),
      []
    );

    expect(filters).toEqual({
      auth_files: ['codex-auth.json'],
      auth_indices: ['auth-1'],
      project_ids: ['project-1'],
      request_types: ['codex'],
      min_latency_ms: 10_000,
      cache_status: 'hit',
    });
  });

  it('scopes account fallback filterValue by provider so same-email rows do not collide', () => {
    const codexFilter = buildMonitoringAccountFilterValue({
      provider: 'codex',
      account: 'same@example.com',
    });
    const antigravityFilter = buildMonitoringAccountFilterValue({
      provider: 'antigravity',
      account: 'same@example.com',
    });

    expect(codexFilter).not.toBe(antigravityFilter);
    expect(codexFilter.startsWith('account-provider:')).toBe(true);

    const codexCriteria = parseMonitoringAccountFilterValue(codexFilter);
    expect(codexCriteria.provider).toBe('codex');
    expect(codexCriteria.accounts).toEqual(['same@example.com']);

    const antigravityCriteria = parseMonitoringAccountFilterValue(antigravityFilter);
    expect(antigravityCriteria.provider).toBe('antigravity');
    expect(antigravityCriteria.accounts).toEqual(['same@example.com']);
  });

  it('still parses legacy account: selectors without a provider', () => {
    const criteria = parseMonitoringAccountFilterValue('account:same@example.com');
    expect(criteria.accounts).toEqual(['same@example.com']);
    expect(criteria.provider).toBeUndefined();
  });

  it('emits provider-scoped account AND provider backend filters when no exact selector matches', () => {
    const codexFilter = buildMonitoringAccountFilterValue({
      provider: 'codex',
      account: 'same@example.com',
    });
    const filters = buildAnalyticsFilters({ account: codexFilter }, new Map(), []);

    expect(filters.accounts).toEqual(['same@example.com']);
    expect(filters.providers).toEqual(['codex']);
  });

  it('bypasses authMeta expansion for account-provider selectors to avoid excluding historical events', () => {
    const codexFilter = buildMonitoringAccountFilterValue({
      provider: 'codex',
      account: 'same@example.com',
    });
    const authMetaMap = new Map([
      [
        'current-auth',
        {
          authIndex: 'current-auth',
          label: 'Current',
          account: 'same@example.com',
          provider: 'codex',
          status: 'active',
          disabled: false,
          unavailable: false,
          runtimeOnly: false,
          planType: 'pro',
          updatedAt: '',
        },
      ],
    ]);

    const filters = buildAnalyticsFilters({ account: codexFilter }, authMetaMap, []);

    expect(filters.accounts).toEqual(['same@example.com']);
    expect(filters.providers).toEqual(['codex']);
    expect(filters.auth_indices).toBeUndefined();
  });

  it('keeps legacy account: authMeta expansion for backward compatibility', () => {
    const authMetaMap = new Map([
      [
        'auth-1',
        {
          authIndex: 'auth-1',
          label: 'Legacy',
          account: 'legacy@example.com',
          provider: 'codex',
          status: 'active',
          disabled: false,
          unavailable: false,
          runtimeOnly: false,
          planType: 'pro',
          updatedAt: '',
        },
      ],
    ]);

    const filters = buildAnalyticsFilters({ account: 'account:legacy@example.com' }, authMetaMap, []);

    expect(filters.auth_indices).toEqual(['auth-1']);
  });

  it('intersects account-provider provider with explicit scopeFilters.provider', () => {
    const codexFilter = buildMonitoringAccountFilterValue({
      provider: 'codex',
      account: 'same@example.com',
    });

    expect(
      buildAnalyticsFilters(
        { account: codexFilter, provider: 'Codex' },
        new Map(),
        []
      )
    ).toEqual({
      accounts: ['same@example.com'],
      providers: ['codex'],
    });

    expect(
      buildAnalyticsFilters(
        { account: codexFilter, provider: 'antigravity' },
        new Map(),
        []
      )
    ).toEqual({
      accounts: ['same@example.com'],
      providers: ['__no_matching_filter_value__'],
    });
  });

  it('preserves NO_MATCH when unresolved channel follows a disjoint account-provider and provider intersection', () => {
    const codexFilter = buildMonitoringAccountFilterValue({
      provider: 'codex',
      account: 'same@example.com',
    });

    expect(
      buildAnalyticsFilters(
        {
          account: codexFilter,
          provider: 'antigravity',
          channel: 'codex',
        },
        new Map(),
        []
      )
    ).toEqual({
      accounts: ['same@example.com'],
      providers: ['__no_matching_filter_value__'],
    });
  });
});

describe('buildFilterOptionsFromAnalytics', () => {
  it('maps backend option aggregates into stable dropdown candidates', () => {
    const options = buildFilterOptionsFromAnalytics(
      {
        account_stats: [
          {
            id: 'alice@example.com',
            account_snapshot: 'alice@example.com',
            auth_label_snapshot: 'Alice Auth',
            auth_provider_snapshot: 'codex',
            auth_indices: ['auth-1'],
            sources: ['alice.json'],
            source_hashes: ['source-a'],
            calls: 1,
            success_calls: 1,
            failure_calls: 0,
            success_rate: 1,
            input_tokens: 1,
            output_tokens: 1,
            cached_tokens: 0,
            cache_read_tokens: 0,
            cache_creation_tokens: 0,
            total_tokens: 2,
            cost: 0,
            average_latency_ms: null,
            last_seen_ms: 1,
            models: [],
          },
          {
            id: 'bob@example.com',
            account_snapshot: 'bob@example.com',
            auth_label_snapshot: 'Bob Auth',
            auth_provider_snapshot: 'gemini',
            auth_indices: ['auth-2'],
            sources: ['bob.json'],
            source_hashes: ['source-b'],
            calls: 1,
            success_calls: 1,
            failure_calls: 0,
            success_rate: 1,
            input_tokens: 1,
            output_tokens: 1,
            cached_tokens: 0,
            cache_read_tokens: 0,
            cache_creation_tokens: 0,
            total_tokens: 2,
            cost: 0,
            average_latency_ms: null,
            last_seen_ms: 2,
            models: [],
          },
        ],
        api_key_stats: [
          {
            id: 'key-a',
            api_key_hash: 'key-a',
            account_snapshot: 'alice@example.com',
            auth_label_snapshot: 'Alice Auth',
            auth_provider_snapshot: 'codex',
            auth_indices: ['auth-1'],
            sources: ['alice.json'],
            source_hashes: ['source-a'],
            calls: 1,
            success_calls: 1,
            failure_calls: 0,
            success_rate: 1,
            input_tokens: 1,
            output_tokens: 1,
            cached_tokens: 0,
            cache_read_tokens: 0,
            cache_creation_tokens: 0,
            total_tokens: 2,
            cost: 0,
            average_latency_ms: null,
            last_seen_ms: 1,
            models: [],
          },
        ],
        channel_share: [
          {
            auth_index: 'auth-1',
            auth_provider_snapshot: 'codex',
            calls: 1,
            success: 1,
            failure: 0,
            tokens: 2,
            cost: 0,
            average_latency_ms: null,
          },
          {
            auth_index: 'auth-2',
            auth_provider_snapshot: 'gemini',
            calls: 1,
            success: 1,
            failure: 0,
            tokens: 2,
            cost: 0,
            average_latency_ms: null,
          },
        ],
        model_stats: [
          {
            model: 'gpt-a',
            calls: 1,
            success_calls: 1,
            failure_calls: 0,
            success_rate: 1,
            input_tokens: 1,
            output_tokens: 1,
            cached_tokens: 0,
            cache_read_tokens: 0,
            cache_creation_tokens: 0,
            total_tokens: 2,
            cost: 0,
          },
          {
            model: 'gpt-b',
            calls: 1,
            success_calls: 1,
            failure_calls: 0,
            success_rate: 1,
            input_tokens: 1,
            output_tokens: 1,
            cached_tokens: 0,
            cache_read_tokens: 0,
            cache_creation_tokens: 0,
            total_tokens: 2,
            cost: 0,
          },
        ],
      },
      new Map([
        [
          'auth-1',
          {
            authIndex: 'auth-1',
            label: 'Alice Auth',
            account: 'alice@example.com',
            provider: 'codex',
            status: 'active',
            disabled: false,
            unavailable: false,
            runtimeOnly: false,
            planType: 'pro',
            updatedAt: '',
          },
        ],
      ]),
      new Map(),
      buildSourceInfoMap({}),
      new Map([
        [
          'auth-1',
          {
            key: 'primary:0',
            name: 'Primary Channel',
            baseUrl: 'https://primary.example.com',
            host: 'primary.example.com',
            disabled: false,
            authIndices: ['auth-1'],
            modelNames: [],
          },
        ],
      ]),
      new Map([['key-a', { label: 'Key A', masked: 'sk********aa' }]])
    );

    expect(options.accountRows.map((row) => row.account).sort()).toEqual([
      'alice@example.com',
      'bob@example.com',
    ]);
    expect(options.apiKeyRows.map((row) => row.apiKeyLabel)).toEqual(['Key A']);
    expect(options.providers).toEqual(['codex', 'gemini']);
    expect(options.models).toEqual(['gpt-a', 'gpt-b']);
    expect(options.channels).toEqual(['Primary Channel', 'gemini']);
  });

  it('maps lightweight selector values without requiring aggregate rows', () => {
    const options = buildFilterOptionsFromAnalytics(
      {
        accounts: ['alice@example.com', 'bob@example.com'],
        api_key_hashes: ['key-a'],
        providers: ['codex'],
        models: ['gpt-a'],
      },
      new Map(),
      new Map(),
      buildSourceInfoMap({}),
      new Map([
        [
          'auth-1',
          {
            key: 'primary:0',
            name: 'Primary Channel',
            baseUrl: 'https://primary.example.com',
            host: 'primary.example.com',
            disabled: false,
            authIndices: ['auth-1'],
            modelNames: [],
          },
        ],
      ]),
      new Map([['key-a', { label: 'Key A', masked: 'sk********aa' }]])
    );

    expect(options.accountRows.map((row) => row.account)).toEqual([
      'alice@example.com',
      'bob@example.com',
    ]);
    expect(options.accountRows.map((row) => row.filterValue)).toEqual([
      'account:alice%40example.com',
      'account:bob%40example.com',
    ]);
    expect(options.apiKeyRows.map((row) => row.apiKeyLabel)).toEqual(['Key A']);
    expect(options.providers).toEqual(['codex']);
    expect(options.models).toEqual(['gpt-a']);
    expect(options.channels).toEqual(['Primary Channel', 'codex']);
  });

  it('uses auth or source identities for OpenAI-compatible account option rows', () => {
    const options = buildFilterOptionsFromAnalytics(
      {
        account_stats: [
          {
            id: 'openai-provider',
            account_snapshot: '',
            auth_label_snapshot: '',
            auth_provider_snapshot: 'openai',
            auth_indices: ['openai-auth'],
            sources: ['k:upstream-key'],
            source_hashes: ['source-a'],
            calls: 1,
            success_calls: 1,
            failure_calls: 0,
            success_rate: 1,
            input_tokens: 1,
            output_tokens: 1,
            cached_tokens: 0,
            cache_read_tokens: 0,
            cache_creation_tokens: 0,
            total_tokens: 2,
            cost: 0,
            average_latency_ms: null,
            last_seen_ms: 2,
            models: [],
          },
          {
            id: 'openai-provider-without-auth',
            account_snapshot: '',
            auth_label_snapshot: '',
            auth_provider_snapshot: 'openai',
            auth_indices: [],
            sources: ['k:upstream-key-2'],
            source_hashes: ['source-b'],
            calls: 1,
            success_calls: 1,
            failure_calls: 0,
            success_rate: 1,
            input_tokens: 1,
            output_tokens: 1,
            cached_tokens: 0,
            cache_read_tokens: 0,
            cache_creation_tokens: 0,
            total_tokens: 2,
            cost: 0,
            average_latency_ms: null,
            last_seen_ms: 1,
            models: [],
          },
        ],
      },
      new Map(),
      new Map(),
      buildSourceInfoMap({
        openaiCompatibility: [
          {
            name: 'OpenAI Compatible',
            baseUrl: 'https://compat.example.com',
            apiKeyEntries: [{ apiKey: 'upstream-key', authIndex: 'openai-auth' }],
          },
        ],
      }),
      new Map([
        [
          'openai-auth',
          {
            key: 'openai:0',
            name: 'OpenAI Compatible',
            baseUrl: 'https://compat.example.com',
            host: 'compat.example.com',
            disabled: false,
            authIndices: ['openai-auth'],
            modelNames: [],
          },
        ],
      ]),
      new Map()
    );

    expect(options.accountRows.map((row) => row.filterValue)).toEqual([
      'auth:openai-auth',
      'source:source-b',
    ]);
    expect(options.accountRows[0].sourceKeys).toContain('openai:0:0');
  });

  it('uses persisted identity for filterValue when display fallback would differ from snapshots', () => {
    const options = buildFilterOptionsFromAnalytics(
      {
        account_stats: [
          {
            id: 'backend-row-id',
            account_snapshot: '',
            auth_label_snapshot: 'Shared Label',
            auth_provider_snapshot: 'codex',
            auth_indices: [],
            sources: [],
            source_hashes: [],
            calls: 1,
            success_calls: 1,
            failure_calls: 0,
            success_rate: 1,
            input_tokens: 1,
            output_tokens: 1,
            cached_tokens: 0,
            cache_read_tokens: 0,
            cache_creation_tokens: 0,
            total_tokens: 2,
            cost: 0,
            average_latency_ms: null,
            last_seen_ms: 1,
            models: [],
          },
        ],
      },
      new Map(),
      new Map(),
      buildSourceInfoMap({}),
      new Map(),
      new Map()
    );

    const row = options.accountRows[0];
    expect(row.filterValue).toBe('account-provider:codex|Shared%20Label');
  });
});

describe('analytics failure source display', () => {
  const authMetaMap = new Map([
    [
      'auth-1',
      {
        authIndex: 'auth-1',
        label: 'Team Auth',
        account: 'alice@example.com',
        provider: 'codex',
        status: 'active',
        disabled: false,
        unavailable: false,
        runtimeOnly: false,
        planType: 'pro',
        updatedAt: '',
      },
    ],
  ]);
  const authFileMap = new Map([['auth-1', { name: 'Team Auth', type: 'codex' }]]);
  const sourceInfoMap = buildSourceInfoMap({});
  const channelByAuthIndex = new Map([
    [
      'auth-1',
      {
        key: 'relay:0',
        name: 'Production Relay',
        baseUrl: 'https://relay.example.com/v1',
        host: 'relay.example.com',
        disabled: false,
        authIndices: ['auth-1'],
        modelNames: [],
      },
    ],
  ]);

  it('uses channel metadata for channel share rows when auth metadata exists', () => {
    const rows = buildChannelRowsFromAnalytics(
      [
        {
          auth_index: 'auth-1',
          source: 'm:sk-a...zzzz',
          account_snapshot: 'snapshot@example.com',
          auth_label_snapshot: 'Snapshot Auth',
          auth_provider_snapshot: 'codex',
          calls: 10,
          success: 8,
          failure: 2,
          tokens: 1000,
          cost: 0.12,
          average_latency_ms: 120,
        },
      ],
      authMetaMap,
      authFileMap,
      sourceInfoMap,
      channelByAuthIndex
    );

    expect(rows[0].label).toBe('Production Relay');
    expect(rows[0].host).toBe('relay.example.com');
    expect(rows[0].authLabels).toEqual(['Team Auth']);
  });

  it('uses channel share snapshots when current auth metadata is missing', () => {
    const rows = buildChannelRowsFromAnalytics(
      [
        {
          auth_index: 'legacy-auth',
          source: 'm:sk-a...zzzz',
          account_snapshot: 'legacy@example.com',
          auth_label_snapshot: 'Legacy Auth',
          auth_provider_snapshot: 'codex',
          calls: 4,
          success: 3,
          failure: 1,
          tokens: 500,
          cost: 0.04,
          average_latency_ms: 200,
        } satisfies MonitoringAnalyticsChannelShareRow,
      ],
      new Map(),
      new Map(),
      sourceInfoMap,
      new Map()
    );

    expect(rows[0].label).toBe('Legacy Auth');
    expect(rows[0].provider).toBe('codex');
    expect(rows[0].label).not.toBe('legacy-auth');
  });

  it('uses readable account metadata for recent failures instead of hashes', () => {
    const rows = buildFailureRowsFromAnalytics(
      [
        {
          timestamp_ms: Date.UTC(2026, 4, 20, 1, 2, 3),
          model: 'gpt-test',
          api_key_hash: 'api-key-hash',
          source: 'm:sk-a...zzzz',
          source_hash: 'source-hash',
          auth_index: 'auth-1',
          account_snapshot: 'snapshot@example.com',
          auth_label_snapshot: 'Snapshot Auth',
          auth_provider_snapshot: 'codex',
          endpoint: 'POST /v1/chat/completions',
          duration_ms: 123,
          fail_status_code: 429,
          fail_summary: 'rate limit exceeded',
        },
      ],
      authMetaMap,
      authFileMap,
      sourceInfoMap,
      channelByAuthIndex
    );

    expect(rows[0].source).toBe('Team Auth');
    expect(rows[0].channel).toBe('Production Relay');
    expect(rows[0].source).not.toBe('source-hash');
  });

  it('uses readable source labels for failure source rows', () => {
    const rows = buildFailureSourceRowsFromAnalytics(
      [
        {
          source_hash: 'source-hash',
          auth_index: 'auth-1',
          calls: 10,
          failure: 2,
          last_seen_ms: Date.UTC(2026, 4, 20, 1, 2, 3),
          average_latency_ms: 120,
        },
      ],
      authMetaMap,
      authFileMap,
      sourceInfoMap,
      channelByAuthIndex
    );

    expect(rows[0].label).toBe('Team Auth');
    expect(rows[0].channel).toBe('Production Relay');
    expect(rows[0].label).not.toBe('source-hash');
  });
  it('preserves v2 displayName and revoked state in analytics apiKeyRows without setting copyValue', () => {
    const displayMap = new Map([
      [
        'hash-old',
        {
          label: 'Production',
          masked: 'cpamp_sk_…old1',
          displayName: 'Production (cpamp_sk_…old1) · Revoked',
          apiKeyId: 'key_prod',
          maskedPreview: 'cpamp_sk_…old1',
          lifecycle: 'superseded',
          isRevoked: true,
        },
      ],
    ]);
    const options = buildFilterOptionsFromAnalytics(
      { api_key_hashes: ['hash-old'] },
      new Map(),
      new Map(),
      buildSourceInfoMap({}),
      new Map(),
      displayMap
    );
    expect(options.apiKeyRows[0]).toMatchObject({
      apiKeyHash: 'hash-old',
      apiKeyLabel: 'Production',
      apiKeyMasked: 'cpamp_sk_…old1',
      apiKeyDisplayName: 'Production (cpamp_sk_…old1) · Revoked',
      apiKeyIsRevoked: true,
      apiKeyCopyValue: undefined,
    });
  });

  it('propagates rotated and missing lifecycles in buildApiKeyRowsFromAnalytics and buildFilterOptionsFromAnalytics', () => {
    const displayMap = new Map([
      [
        'hash-rot',
        {
          label: 'Production',
          masked: 'cpamp_sk_…old2',
          displayName: 'Production (cpamp_sk_…old2) · Rotated',
          apiKeyId: 'key_prod',
          maskedPreview: 'cpamp_sk_…old2',
          lifecycle: 'rotated',
          isRotated: true,
        },
      ],
      [
        'hash-miss',
        {
          label: 'Staged Only',
          masked: 'cpamp_sk_…stgd',
          displayName: 'Staged Only (cpamp_sk_…stgd)',
          apiKeyId: 'key_staged',
          maskedPreview: 'cpamp_sk_…stgd',
          lifecycle: 'missing',
        },
      ],
    ]);
    const summaryRows = buildApiKeyRowsFromAnalytics(
      [
        {
          id: 'hash-rot',
          api_key_hash: 'hash-rot',
          calls: 5,
          success_calls: 5,
          failure_calls: 0,
          success_rate: 1,
          input_tokens: 10,
          output_tokens: 10,
          cached_tokens: 0,
          cache_read_tokens: 0,
          cache_creation_tokens: 0,
          total_tokens: 20,
          cost: 0.1,
          average_latency_ms: null,
          last_seen_ms: 200,
        },
        {
          id: 'hash-miss',
          api_key_hash: 'hash-miss',
          calls: 1,
          success_calls: 1,
          failure_calls: 0,
          success_rate: 1,
          input_tokens: 2,
          output_tokens: 2,
          cached_tokens: 0,
          cache_read_tokens: 0,
          cache_creation_tokens: 0,
          total_tokens: 4,
          cost: 0.01,
          average_latency_ms: null,
          last_seen_ms: 100,
        },
      ],
      new Map(),
      new Map(),
      buildSourceInfoMap({}),
      new Map(),
      displayMap
    );
    expect(summaryRows[0]).toMatchObject({
      apiKeyHash: 'hash-rot',
      apiKeyIsRotated: true,
      apiKeyLifecycle: 'rotated',
    });
    expect(summaryRows[1]).toMatchObject({
      apiKeyHash: 'hash-miss',
      apiKeyLifecycle: 'missing',
    });

    const filterOptions = buildFilterOptionsFromAnalytics(
      { api_key_hashes: ['hash-rot', 'hash-miss'] },
      new Map(),
      new Map(),
      buildSourceInfoMap({}),
      new Map(),
      displayMap
    );
    expect(filterOptions.apiKeyRows.find((r) => r.apiKeyHash === 'hash-rot')).toMatchObject({
      apiKeyIsRotated: true,
      apiKeyLifecycle: 'rotated',
    });
    expect(filterOptions.apiKeyRows.find((r) => r.apiKeyHash === 'hash-miss')).toMatchObject({
      apiKeyLifecycle: 'missing',
    });
  });

  it('resolves analytics account rows with h:<sha256> sources to final display text without opaque snapshot shadowing (#781)', () => {
    const singleApiKey = 'sk-proj-analytics-codex-pool-key-1234567890';
    const singleHashedKey = sha256Hex(singleApiKey);
    const multiKeyOne = 'sk-proj-analytics-multi-one-11111111aaaa';
    const multiKeyTwo = 'sk-proj-analytics-multi-two-22222222bbbb';
    const multiHashedKeyOne = sha256Hex(multiKeyOne);
    const unconfiguredHash = `h:${'fedcba9876543210'.repeat(4)}`;

    const sourceInfoMap = buildSourceInfoMap({
      codexApiKeys: [
        {
          name: 'Codex Primary Relay',
          prefix: 'shared-codex',
          apiKey: singleApiKey,
          baseUrl: 'https://relay.example.com/v1',
          authIndex: 'live-single-idx',
        },
        {
          apiKey: multiKeyOne,
          baseUrl: 'https://multi-pool.example/v1',
          authIndex: 'live-multi-1',
        },
        {
          apiKey: multiKeyTwo,
          baseUrl: 'https://multi-pool.example/v1',
          authIndex: 'live-multi-2',
        },
      ],
    });

    const rows = buildAccountRowsFromAnalytics(
      [
        {
          id: 'configured-opaque-snapshot',
          account_snapshot: `h:${'0123456789abcdef'.repeat(4)}`,
          auth_label_snapshot: 'k:0123456789abcdef',
          auth_provider_snapshot: 'codex',
          auth_indices: ['stale-auth-idx'],
          sources: [`h:${singleHashedKey}`],
          source_hashes: [singleHashedKey],
          calls: 5,
          success_calls: 5,
          failure_calls: 0,
          success_rate: 1,
          input_tokens: 100,
          output_tokens: 50,
          cached_tokens: 0,
          cache_read_tokens: 0,
          cache_creation_tokens: 0,
          total_tokens: 150,
          cost: 0.05,
          average_latency_ms: 100,
          last_seen_ms: 500,
          models: [],
        },
        {
          id: 'multi-key-opaque-snapshot',
          account_snapshot: 'm:sk-p...aaaa',
          auth_label_snapshot: 'm:sk-p...aaaa',
          auth_provider_snapshot: 'codex',
          auth_indices: [],
          sources: [`h:${multiHashedKeyOne}`],
          source_hashes: [multiHashedKeyOne],
          calls: 4,
          success_calls: 4,
          failure_calls: 0,
          success_rate: 1,
          input_tokens: 80,
          output_tokens: 40,
          cached_tokens: 0,
          cache_read_tokens: 0,
          cache_creation_tokens: 0,
          total_tokens: 120,
          cost: 0.04,
          average_latency_ms: 90,
          last_seen_ms: 400,
          models: [],
        },
        {
          id: 'unconfigured-with-channel',
          account_snapshot: '',
          auth_label_snapshot: '',
          auth_provider_snapshot: 'codex',
          auth_indices: ['auth-1'],
          sources: [unconfiguredHash],
          source_hashes: ['fedcba9876543210'.repeat(4)],
          calls: 3,
          success_calls: 3,
          failure_calls: 0,
          success_rate: 1,
          input_tokens: 60,
          output_tokens: 30,
          cached_tokens: 0,
          cache_read_tokens: 0,
          cache_creation_tokens: 0,
          total_tokens: 90,
          cost: 0.03,
          average_latency_ms: 80,
          last_seen_ms: 300,
          models: [],
        },
        {
          id: 'unconfigured-provider-only',
          account_snapshot: '',
          auth_label_snapshot: '',
          auth_provider_snapshot: 'codex',
          auth_indices: [],
          sources: [unconfiguredHash],
          source_hashes: ['fedcba9876543210'.repeat(4)],
          calls: 2,
          success_calls: 2,
          failure_calls: 0,
          success_rate: 1,
          input_tokens: 40,
          output_tokens: 20,
          cached_tokens: 0,
          cache_read_tokens: 0,
          cache_creation_tokens: 0,
          total_tokens: 60,
          cost: 0.02,
          average_latency_ms: 70,
          last_seen_ms: 200,
          models: [],
        },
        {
          id: 'rotated-human-snapshot',
          account_snapshot: 'Legacy Dedicated Relay',
          auth_label_snapshot: 'Legacy Dedicated Relay',
          auth_provider_snapshot: 'codex',
          auth_indices: ['rotated-idx'],
          sources: ['t:shared-codex'],
          source_hashes: [],
          calls: 1,
          success_calls: 1,
          failure_calls: 0,
          success_rate: 1,
          input_tokens: 20,
          output_tokens: 10,
          cached_tokens: 0,
          cache_read_tokens: 0,
          cache_creation_tokens: 0,
          total_tokens: 30,
          cost: 0.01,
          average_latency_ms: 60,
          last_seen_ms: 100,
          models: [],
        },
      ],
      new Map(),
      new Map(),
      sourceInfoMap,
      channelByAuthIndex
    );

    const byId = new Map(rows.map((row) => [row.id, row]));

    expect(resolveAccountDisplayText(byId.get('configured-opaque-snapshot')!, 'masked')).toMatchObject({
      primary: 'Codex Primary Relay',
      secondary: 'codex',
      fullAccount: 'Codex Primary Relay',
    });
    expect(resolveAccountDisplayText(byId.get('configured-opaque-snapshot')!, 'full')).toMatchObject({
      primary: 'Codex Primary Relay',
      secondary: 'codex',
    });

    expect(resolveAccountDisplayText(byId.get('multi-key-opaque-snapshot')!, 'masked')).toMatchObject({
      primary: 'multi-pool.example #1',
      secondary: 'codex',
    });

    expect(resolveAccountDisplayText(byId.get('unconfigured-with-channel')!, 'masked')).toMatchObject({
      primary: 'Production Relay',
      secondary: unconfiguredHash,
    });

    expect(resolveAccountDisplayText(byId.get('unconfigured-provider-only')!, 'masked')).toMatchObject({
      primary: 'codex',
      secondary: unconfiguredHash,
    });

    expect(resolveAccountDisplayText(byId.get('rotated-human-snapshot')!, 'masked')).toMatchObject({
      primary: 'Legacy Dedicated Relay',
      secondary: 'codex',
    });
  });
});
