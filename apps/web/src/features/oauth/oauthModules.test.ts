import { describe, expect, it, vi } from 'vitest';
import { normalizePluginList, parsePluginExtensionManifest } from '@/services/api/plugins';
import type { PluginListEntry } from '@/types';
import { resolveCallbackUrl, validateDevinCallback, XAI_CALLBACK_URL } from './callbackUrl';
import { isDeviceFlowSession, resolveFlowView, splitAuthUrl } from './flowView';
import { createOAuthAttempts } from './oauthAttempts';
import {
  buildPluginOAuthProviderCards,
  resolveCredentialProviderForEntry,
  resolveCredentialProvidersForEntry,
} from './providers';

describe('oauthAttempts', () => {
  it('aborts the previous attempt and suppresses stale callbacks when restarted', async () => {
    const callbacks: Array<() => void> = [];
    const manager = createOAuthAttempts({
      setTimeout: (cb) => {
        callbacks.push(cb);
        return callbacks.length;
      },
      clearTimeout: vi.fn(),
    });

    const first = manager.begin('codex');
    const onResult = vi.fn(() => true);
    const onError = vi.fn();
    let resolveFirst!: (val: { status: 'ok' }) => void;
    first.poll(
      () =>
        new Promise<{ status: 'ok' }>((resolve) => {
          resolveFirst = resolve;
        }),
      onResult,
      onError,
      3000
    );

    expect(first.isPolling()).toBe(true);
    callbacks[0]();

    const second = manager.begin('codex');
    expect(first.signal.aborted).toBe(true);
    expect(first.isCurrent()).toBe(false);
    expect(second.isCurrent()).toBe(true);

    resolveFirst({ status: 'ok' });
    await Promise.resolve();
    await Promise.resolve();
    expect(onResult).not.toHaveBeenCalled();
    expect(onError).not.toHaveBeenCalled();
  });
});

describe('callbackUrl', () => {
  it('resolves raw xAI code, query string, and full callback URLs cleanly', () => {
    expect(resolveCallbackUrl('xai', 'ABC123', 'st-1')).toBe(
      `${XAI_CALLBACK_URL}?code=ABC123&state=st-1`
    );
    expect(resolveCallbackUrl('xai', 'code: XYZ789', 'st-1')).toBe(
      `${XAI_CALLBACK_URL}?code=XYZ789&state=st-1`
    );
    expect(resolveCallbackUrl('xai', '?code=Q1&state=st-2', 'st-1')).toBe(
      `${XAI_CALLBACK_URL}?state=st-2&code=Q1`
    );
    expect(resolveCallbackUrl('xai', 'https://example.com/cb?code=1&state=2', 'st-1')).toBe(
      'https://example.com/cb?code=1&state=2'
    );
    expect(resolveCallbackUrl('xai', 'ONLY_CODE', undefined)).toBeNull();
  });

  it('validates Devin callback URL structure and state match', () => {
    expect(validateDevinCallback('not-a-url', 'st-1')).toBe('invalid');
    expect(validateDevinCallback('http://localhost/cb?state=st-1', 'st-1')).toBe('invalid');
    expect(validateDevinCallback('http://localhost/cb?code=1&state=other', 'st-1')).toBe(
      'state_mismatch'
    );
    expect(validateDevinCallback('http://localhost/cb?code=1&state=st-1', 'st-1')).toBeUndefined();
    expect(
      validateDevinCallback('http://localhost/cb?error=access_denied&state=st-1', 'st-1')
    ).toBeUndefined();
  });
});

describe('flowView', () => {
  it('keeps flow view active when URL exists even if a transient polling error occurred', () => {
    expect(resolveFlowView({})).toBe('idle');
    expect(resolveFlowView({ status: 'error', error: 'start failed' })).toBe('failed');
    expect(
      resolveFlowView({
        url: 'https://auth.openai.com/oauth',
        state: 's1',
        status: 'waiting',
        pollingError: 'timeout',
      })
    ).toBe('flow');
    expect(resolveFlowView({ status: 'success' })).toBe('success');
  });

  it('detects device flow dynamically from backend response metadata', () => {
    expect(isDeviceFlowSession({ flow: 'device', userCode: 'ABCD-1234' }, 'browser')).toBe(true);
    expect(isDeviceFlowSession({ userCode: 'ABCD-1234' }, 'browser')).toBe(true);
    expect(isDeviceFlowSession({ flow: 'browser' }, 'device')).toBe(false);
    expect(isDeviceFlowSession({}, 'device')).toBe(true);
    expect(isDeviceFlowSession({}, 'browser')).toBe(false);
  });

  it('splits authorization URLs into host and trailing path', () => {
    expect(splitAuthUrl('https://auth.openai.com/oauth/authorize?foo=1')).toEqual({
      host: 'auth.openai.com',
      rest: '/oauth/authorize?foo=1',
    });
    expect(splitAuthUrl('invalid-url')).toEqual({
      host: '',
      rest: 'invalid-url',
    });
  });
});

describe('buildPluginOAuthProviderCards', () => {
  it('filters disabled plugins, skips built-in duplicates, and expands multi-entry plugins', () => {
    const makePlugin = (overrides: Partial<PluginListEntry> & { id: string }): PluginListEntry => ({
      path: `/plugins/${overrides.id}`,
      configured: true,
      registered: true,
      enabled: true,
      effectiveEnabled: true,
      supportsOAuth: true,
      logo: '',
      configFields: [],
      menus: [],
      metadata: null,
      ...overrides,
    });
    const plugins: PluginListEntry[] = [
      makePlugin({
        id: 'disabled-one',
        oauthProvider: 'disabled-prov',
        enabled: false,
        effectiveEnabled: false,
      }),
      makePlugin({
        id: 'builtin-clash',
        oauthProvider: 'devin',
      }),
      makePlugin({
        id: 'suite-plugin',
        oauthProvider: 'one',
        oauthProviders: ['one', 'two', 'codex'],
        oauthProviderEntries: [
          { identifier: 'one', name: 'Provider One' },
          { identifier: 'two', name: 'Provider Two' },
        ],
      }),
    ];

    const cards = buildPluginOAuthProviderCards(plugins, 'http://127.0.0.1:8317');
    expect(cards.map((card) => ({ id: card.id, title: card.title, cb: card.supportsCallback }))).toEqual(
      [
        { id: 'one', title: 'Provider One', cb: true },
        { id: 'two', title: 'Provider Two', cb: true },
      ]
    );
  });

  it('excludes reserved built-in provider collisions, skips fused plugins, respects priority, and enriches manifest metadata', () => {
    const makePlugin = (overrides: Partial<PluginListEntry> & { id: string }): PluginListEntry => ({
      path: `/plugins/${overrides.id}`,
      configured: true,
      registered: true,
      enabled: true,
      effectiveEnabled: true,
      supportsOAuth: true,
      logo: '',
      configFields: [],
      menus: [],
      metadata: null,
      ...overrides,
    });
    const fakeReserved: PluginListEntry & { oauthProvider?: string } = makePlugin({
      id: 'collision-plugin',
      oauthProvider: 'gemini',
    });
    const lowPriority = makePlugin({
      id: 'low-plugin',
      oauthProvider: 'low-provider',
      oauthProviderEntries: [{ identifier: 'low-provider', name: 'Low &amp; Provider' }],
      priority: 5,
    });
    const highPriority = makePlugin({
      id: 'high-plugin',
      oauthProvider: 'high-provider',
      oauthProviderEntries: [
        { identifier: 'high-provider', name: 'High &lt;Provider&gt;' },
      ],
      priority: 20,
    });
    const fused = makePlugin({ id: 'fused-plugin', oauthProvider: 'fused-provider', fused: true });

    const normalizedManifest = parsePluginExtensionManifest(
      highPriority,
      JSON.stringify({
        schemaVersion: 1,
        providers: {
          'high-provider': {
            name: 'High Manifest &amp; Name',
            locales: { 'zh-CN': { name: '高级提供商' } },
            logo: '/v0/resource/plugins/high-plugin/logo.svg',
            logoDark: '/v0/resource/plugins/high-plugin/logo-dark.svg',
            oauth: {
              flow: 'device',
              region: 'CN',
              supportsCallback: false,
              description: { en: 'High manifest &amp; description' },
              callbackHint: 'Paste &amp; submit',
              callbackPlaceholder: 'https://example/cb',
            },
          },
        },
      })
    );
    expect(normalizedManifest).not.toBeNull();

    const cards = buildPluginOAuthProviderCards(
      [fakeReserved, lowPriority, highPriority, fused],
      'http://127.0.0.1:8317',
      normalizedManifest ? { 'high-plugin': normalizedManifest } : {},
      'zh-CN'
    );

    expect(cards.map((card) => card.id)).toEqual(['high-provider', 'low-provider']);
    const [highCard, lowCard] = cards;
    expect(highCard.title).toBe('高级提供商');
    expect(highCard.flow).toBe('device');
    expect(highCard.supportsCallback).toBe(false);
    expect(highCard.region).toBe('CN');
    expect(highCard.description).toBe('High manifest & description');
    expect(highCard.callbackHint).toBe('Paste & submit');
    expect(highCard.callbackPlaceholder).toBe('https://example/cb');
    expect(highCard.icon).toBe('');
    // Disallowed owned paths resolve to empty string, never another plugin's resource.
    expect(lowCard.title).toBe('Low & Provider');
    expect(lowCard.flow).toBe('browser');
    expect(lowCard.supportsCallback).toBe(true);
  });

  it('applies single-pass entity decoding end-to-end from pluginsApi normalization so &amp;lt; stays &lt;', () => {
    const listResponse = normalizePluginList({
      plugins_enabled: true,
      plugins: [
        {
          id: 'single-pass-plugin',
          path: '/plugins/single-pass-plugin',
          configured: true,
          registered: true,
          enabled: true,
          effective_enabled: true,
          supports_oauth: true,
          oauth_provider: 'single-pass',
          oauth_provider_entries: [
            {
              identifier: 'single-pass',
              name: 'Entry &amp;lt;One&amp;gt;',
              region: 'US &amp;lt;East&amp;gt;',
              description: 'Desc &amp;lt;tag&amp;gt;',
              callback_hint: 'Hint &amp;lt;cb&amp;gt;',
              callback_placeholder: 'https://cb.local/?q=&amp;lt;code&amp;gt;',
            },
          ],
          metadata: {
            name: 'Plugin &amp;lt;Meta&amp;gt;',
          },
        },
      ],
    });
    const [plugin] = listResponse.plugins;
    const manifest = parsePluginExtensionManifest(
      plugin,
      JSON.stringify({
        schemaVersion: 1,
        providers: {
          'single-pass': {
            name: 'Provider &amp;lt;Manifest&amp;gt;',
            locales: {
              en: { name: 'Locale &amp;lt;Name&amp;gt;' },
            },
            oauth: {
              region: 'EU &amp;lt;West&amp;gt;',
              description: { en: 'Manifest Desc &amp;lt;safe&amp;gt;' },
              callbackHint: 'Manifest Hint &amp;lt;url&amp;gt;',
              callbackPlaceholder: 'Placeholder &amp;lt;input&amp;gt;',
            },
          },
        },
      })
    );
    expect(manifest).not.toBeNull();

    const [withManifest] = buildPluginOAuthProviderCards(
      [plugin],
      'http://127.0.0.1:8317',
      manifest ? { [plugin.id]: manifest } : {},
      'en'
    );
    expect(withManifest.title).toBe('Locale &lt;Name&gt;');
    expect(withManifest.region).toBe('EU &lt;West&gt;');
    expect(withManifest.description).toBe('Manifest Desc &lt;safe&gt;');
    expect(withManifest.callbackHint).toBe('Manifest Hint &lt;url&gt;');
    expect(withManifest.callbackPlaceholder).toBe('Placeholder &lt;input&gt;');

    const [withoutManifest] = buildPluginOAuthProviderCards([plugin], 'http://127.0.0.1:8317', {}, 'en');
    expect(withoutManifest.title).toBe('Entry &lt;One&gt;');
    expect(withoutManifest.region).toBe('US &lt;East&gt;');
    expect(withoutManifest.description).toBe('Desc &lt;tag&gt;');
    expect(withoutManifest.callbackHint).toBe('Hint &lt;cb&gt;');
    expect(withoutManifest.callbackPlaceholder).toBe('https://cb.local/?q=&lt;code&gt;');

    // Plugin title fallback also decodes exactly once
    const fallbackTitleList = normalizePluginList({
      plugins_enabled: true,
      plugins: [
        {
          id: 'meta-title-plugin',
          path: '/plugins/meta-title-plugin',
          configured: true,
          registered: true,
          enabled: true,
          effective_enabled: true,
          supports_oauth: true,
          metadata: { name: 'Meta &amp;lt;Title&amp;gt;' },
        },
      ],
    });
    const [metaTitleCard] = buildPluginOAuthProviderCards(
      fallbackTitleList.plugins,
      'http://127.0.0.1:8317',
      {},
      'en'
    );
    expect(metaTitleCard.title).toBe('Meta &lt;Title&gt;');
  });

  it('merges oauthProviders, oauthProvider, and oauthProviderEntries, and falls back to plugin.id only when empty', () => {
    const makePlugin = (overrides: Partial<PluginListEntry> & { id: string }): PluginListEntry => ({
      path: `/plugins/${overrides.id}`,
      configured: true,
      registered: true,
      enabled: true,
      effectiveEnabled: true,
      supportsOAuth: true,
      logo: '',
      configFields: [],
      menus: [],
      metadata: null,
      ...overrides,
    });

    const entriesOnly = buildPluginOAuthProviderCards(
      [
        makePlugin({
          id: 'entries-only-plugin',
          oauthProviderEntries: [
            { identifier: ' entry-one ', name: 'Entry One' },
            { identifier: 'entry-two', name: 'Entry Two' },
          ],
        }),
      ],
      'http://127.0.0.1:8317'
    );
    expect(entriesOnly.map((card) => ({ id: card.id, title: card.title }))).toEqual([
      { id: 'entry-one', title: 'Entry One' },
      { id: 'entry-two', title: 'Entry Two' },
    ]);

    const superset = buildPluginOAuthProviderCards(
      [
        makePlugin({
          id: 'workbuddy',
          oauthProvider: 'workbuddy',
          oauthProviders: ['workbuddy', 'codex'],
          oauthProviderEntries: [
            { identifier: 'workbuddy', name: 'WorkBuddy CN' },
            { identifier: 'workbuddy-ai', name: 'WorkBuddy International' },
            { identifier: 'codex', name: 'Codex Clash' },
          ],
        }),
      ],
      'http://127.0.0.1:8317'
    );
    expect(superset.map((card) => ({ id: card.id, title: card.title }))).toEqual([
      { id: 'workbuddy', title: 'WorkBuddy CN' },
      { id: 'workbuddy-ai', title: 'WorkBuddy International' },
    ]);

    const explicitEmptySuppression = buildPluginOAuthProviderCards(
      [
        makePlugin({
          id: 'fused-no-provider',
          oauthProviderExplicitlyEmpty: true,
        }),
        makePlugin({
          id: 'explicit-empty-string',
          oauthProvider: '',
        }),
        makePlugin({
          id: 'explicit-empty-array',
          oauthProviders: [],
          oauthProviderEntries: [],
        }),
      ],
      'http://127.0.0.1:8317'
    );
    expect(explicitEmptySuppression).toEqual([]);

    const omittedDeclarationFallback = buildPluginOAuthProviderCards(
      [
        makePlugin({
          id: 'fallback-plugin',
        }),
      ],
      'http://127.0.0.1:8317'
    );
    expect(omittedDeclarationFallback.map((card) => card.id)).toEqual(['fallback-plugin']);
    const disabledAndUnsupported = buildPluginOAuthProviderCards(
      [
        makePlugin({ id: 'disabled-entries', effectiveEnabled: false }),
        makePlugin({ id: 'no-oauth', supportsOAuth: false }),
      ],
      'http://127.0.0.1:8317'
    );
    expect(disabledAndUnsupported).toEqual([]);
  });

  it('normalizes mixed-case oauthProviders and oauthProviderEntries before deduplication and metadata matching', () => {
    const makePlugin = (overrides: Partial<PluginListEntry> & { id: string }): PluginListEntry => ({
      path: `/plugins/${overrides.id}`,
      configured: true,
      registered: true,
      enabled: true,
      effectiveEnabled: true,
      supportsOAuth: true,
      logo: '',
      configFields: [],
      menus: [],
      metadata: null,
      ...overrides,
    });

    const cards = buildPluginOAuthProviderCards(
      [
        makePlugin({
          id: 'MixedCase-Plugin',
          oauthProvider: 'WORKBUDDY',
          oauthProviders: [' WorkBuddy ', 'WORKBUDDY', 'WorkBuddy-AI'],
          oauthProviderEntries: [
            {
              identifier: 'workbuddy',
              name: 'WorkBuddy CN',
              logo: '/v0/resource/plugins/wb/cn.svg',
              credentialProvider: '  WB-Main  ',
            },
            {
              identifier: '  WORKBUDDY-AI ',
              name: 'WorkBuddy Global',
            },
          ],
        }),
        makePlugin({
          id: 'duplicate-across-plugins',
          oauthProviders: ['workbuddy', 'Unique-Entry'],
        }),
      ],
      ''
    );

    expect(cards.map((card) => ({
      id: card.id,
      title: card.title,
      credentialProvider: card.credentialProvider,
      credentialProviders: card.credentialProviders,
    }))).toEqual([
      {
        id: 'workbuddy',
        title: 'WorkBuddy CN',
        credentialProvider: 'wb-main',
        credentialProviders: ['wb-main', 'workbuddy'],
      },
      {
        id: 'workbuddy-ai',
        title: 'WorkBuddy Global',
        credentialProvider: 'workbuddy',
        credentialProviders: ['workbuddy', 'mixedcase-plugin', 'workbuddy-ai'],
      },
      {
        id: 'unique-entry',
        title: 'duplicate-across-plugins',
        credentialProvider: 'unique-entry',
        credentialProviders: ['unique-entry'],
      },
    ]);

    const legacyFallback = buildPluginOAuthProviderCards(
      [makePlugin({ id: 'Mixed-Legacy-Id' })],
      ''
    );
    expect(legacyFallback.map((card) => card.id)).toEqual(['mixed-legacy-id']);
  });

  it('rejects plugin OAuth entry IDs with path traversal, query, fragment, whitespace, or non-alphanumeric characters', () => {
    const makePlugin = (overrides: Partial<PluginListEntry> & { id: string }): PluginListEntry => ({
      path: `/plugins/${overrides.id}`,
      configured: true,
      registered: true,
      enabled: true,
      effectiveEnabled: true,
      supportsOAuth: true,
      logo: '',
      configFields: [],
      menus: [],
      metadata: null,
      ...overrides,
    });

    const filtered = buildPluginOAuthProviderCards(
      [
        makePlugin({
          id: 'untrusted-entry-plugin',
          oauthProviders: [
            '../admin',
            'foo/bar',
            'a?b=1',
            'a#frag',
            'bad space',
            'bad.dot',
            'valid-entry-1',
          ],
          oauthProviderEntries: [
            { identifier: '../admin', name: 'Bad One' },
            { identifier: 'valid-entry-1', name: 'Valid Entry' },
          ],
        }),
        makePlugin({
          id: 'all-invalid-plugin',
          oauthProviders: ['../admin', 'foo/bar', 'a?b=1'],
        }),
        makePlugin({
          id: '../invalid-fallback-id',
        }),
      ],
      ''
    );

    expect(filtered.map((card) => ({ id: card.id, title: card.title }))).toEqual([
      { id: 'valid-entry-1', title: 'Valid Entry' },
    ]);

    // Underscore slugs normalize to hyphens consistently with CPA and resolveEffectivePluginOAuthEntryOwners,
    // while whitespace-padded or dot-dot plugin IDs fail isValidPluginId, and ASCII priority ties stay deterministic.
    const unifiedOwnership = buildPluginOAuthProviderCards(
      [
        makePlugin({ id: '  spaced-id  ', oauthProvider: 'spaced-entry' }),
        makePlugin({ id: 'bad..plugin', oauthProvider: 'dotdot-entry' }),
        makePlugin({ id: 'a-plugin', priority: 10, oauthProvider: 'shared-tie' }),
        makePlugin({ id: 'Z-plugin', priority: 10, oauthProviders: ['shared-tie', 'foo_bar'] }),
      ],
      ''
    );
    expect(unifiedOwnership.map((card) => ({ id: card.id, pluginId: card.pluginId }))).toEqual([
      { id: 'shared-tie', pluginId: 'Z-plugin' },
      { id: 'foo-bar', pluginId: 'Z-plugin' },
    ]);
  });
});

describe('resolveCredentialProviderForEntry', () => {
  const makePlugin = (overrides: Partial<PluginListEntry> & { id: string }): PluginListEntry => ({
    path: `/plugins/${overrides.id}`,
    configured: true,
    registered: true,
    enabled: true,
    effectiveEnabled: true,
    supportsOAuth: true,
    logo: '',
    configFields: [],
    menus: [],
    metadata: null,
    ...overrides,
  });

  it('returns the entry id for built-in or missing cards and resolves multi-entry plugins without breaking single-entry aliases', () => {
    expect(resolveCredentialProviderForEntry(undefined, 'codex')).toBe('codex');
    expect(
      resolveCredentialProviderForEntry(
        {
          kind: 'builtin',
          id: 'anthropic',
          label: 'Claude',
          titleKey: 't',
          hintKey: 'h',
          urlLabelKey: 'u',
          icon: '',
          flow: 'browser',
          supportsCallback: true,
        },
        'anthropic'
      )
    ).toBe('anthropic');

    const [workbuddyCard, workbuddyAiCard] = buildPluginOAuthProviderCards(
      [
        makePlugin({
          id: 'workbuddy',
          oauthProvider: 'workbuddy',
          oauthProviders: ['workbuddy', 'workbuddy-ai'],
          oauthProviderEntries: [
            { identifier: 'workbuddy', name: 'WorkBuddy' },
            { identifier: 'workbuddy-ai', name: 'WorkBuddy International' },
          ],
        }),
      ],
      'http://127.0.0.1:8317'
    );
    expect(resolveCredentialProviderForEntry(workbuddyCard, 'workbuddy')).toBe('workbuddy');
    expect(resolveCredentialProviderForEntry(workbuddyAiCard, 'workbuddy-ai')).toBe('workbuddy');
    expect(resolveCredentialProvidersForEntry(workbuddyAiCard, 'workbuddy-ai')).toEqual([
      'workbuddy',
      'workbuddy-ai',
    ]);

    const [singleAliasCard] = buildPluginOAuthProviderCards(
      [
        makePlugin({
          id: 'my-plugin-pkg',
          oauthProvider: 'my-provider',
        }),
      ],
      'http://127.0.0.1:8317'
    );
    expect(resolveCredentialProviderForEntry(singleAliasCard, 'my-provider')).toBe('my-provider');
    expect(resolveCredentialProvidersForEntry(singleAliasCard, 'my-provider')).toEqual([
      'my-provider',
    ]);

    const [explicitMetadataCard] = buildPluginOAuthProviderCards(
      [
        makePlugin({
          id: 'omc-zcode-oauth',
          oauthProvider: 'zcode-zai',
          oauthProviders: ['zcode-zai', 'zcode-bigmodel'],
          credentialProvider: 'zcode',
        }),
      ],
      'http://127.0.0.1:8317'
    );
    expect(resolveCredentialProviderForEntry(explicitMetadataCard, 'zcode-zai')).toBe('zcode');
    expect(resolveCredentialProvidersForEntry(explicitMetadataCard, 'zcode-zai')).toEqual([
      'zcode',
      'zcode-zai',
      'omc-zcode-oauth',
    ]);
  });

  it('prevents built-in and alias collisions from leaking into inferred credential providers', () => {
    const collidingPrimary = buildPluginOAuthProviderCards(
      [
        makePlugin({
          id: 'Codex',
          oauthProvider: 'codex',
          oauthProviders: ['codex', 'custom-entry'],
        }),
      ],
      'http://127.0.0.1:8317'
    );
    expect(collidingPrimary).toHaveLength(1);
    expect(resolveCredentialProviderForEntry(collidingPrimary[0], 'custom-entry')).toBe(
      'custom-entry'
    );
    expect(resolveCredentialProvidersForEntry(collidingPrimary[0], 'custom-entry')).toEqual([
      'custom-entry',
    ]);

    for (const aliasId of ['Codex', 'claude', 'grok', 'x-ai']) {
      const cards = buildPluginOAuthProviderCards(
        [
          makePlugin({
            id: aliasId,
            oauthProviders: ['custom-a', 'custom-b'],
          }),
        ],
        'http://127.0.0.1:8317'
      );
      expect(cards.map((card) => card.id)).toEqual(['custom-a', 'custom-b']);
      expect(resolveCredentialProviderForEntry(cards[1], 'custom-b')).toBe('custom-a');
      expect(resolveCredentialProvidersForEntry(cards[1], 'custom-b')).toEqual([
        'custom-a',
        'custom-b',
      ]);
    }

    const directEntriesOnly = buildPluginOAuthProviderCards(
      [
        makePlugin({
          id: 'cpa-workbuddy',
          oauthProviderEntries: [
            { identifier: 'workbuddy', name: 'WorkBuddy CN' },
            { identifier: 'workbuddy-ai', name: 'WorkBuddy International' },
          ],
        }),
      ],
      'http://127.0.0.1:8317'
    );
    expect(resolveCredentialProviderForEntry(directEntriesOnly[1], 'workbuddy-ai')).toBe(
      'workbuddy'
    );
    expect(resolveCredentialProvidersForEntry(directEntriesOnly[1], 'workbuddy-ai')).toEqual([
      'workbuddy',
      'cpa-workbuddy',
      'workbuddy-ai',
    ]);
  });

  it('uses explicit credentialProviders plural primary and isolates per-entry credentialProvider overrides', () => {
    const [zaiCard, bigmodelCard] = buildPluginOAuthProviderCards(
      [
        makePlugin({
          id: 'omc-zcode-oauth',
          oauthProvider: 'zcode-zai',
          oauthProviders: ['zcode-zai', 'zcode-bigmodel'],
          credentialProviders: ['zcode', 'zcode-alt'],
          oauthProviderEntries: [
            { identifier: 'zcode-zai', name: 'Z.ai' },
            { identifier: 'zcode-bigmodel', name: 'BigModel', credentialProvider: 'zcode-cn' },
          ],
        }),
      ],
      'http://127.0.0.1:8317'
    );

    expect(resolveCredentialProviderForEntry(zaiCard, 'zcode-zai')).toBe('zcode');
    expect(resolveCredentialProvidersForEntry(zaiCard, 'zcode-zai')).toEqual([
      'zcode',
      'zcode-alt',
      'zcode-zai',
      'omc-zcode-oauth',
    ]);
    expect(resolveCredentialProviderForEntry(bigmodelCard, 'zcode-bigmodel')).toBe('zcode-cn');
    expect(resolveCredentialProvidersForEntry(bigmodelCard, 'zcode-bigmodel')).toEqual([
      'zcode-cn',
      'zcode-bigmodel',
    ]);
  });

  it('enforces built-in and alias isolation across all explicit credentialProvider metadata sources', () => {
    const collidingIdentifiers = [
      'codex',
      'claude',
      'anthropic',
      'x-ai',
      'x.ai',
      'anti-gravity',
      'muse',
      'vertex',
      'siwc',
      ' Anti-Gravity ',
      'X.AI',
      'MUSE',
      'VERTEX',
      'SIWC',
    ];

    for (const colliding of collidingIdentifiers) {
      const entryCards = buildPluginOAuthProviderCards(
        [
          makePlugin({
            id: 'collision-test-plugin',
            oauthProvider: colliding,
            oauthProviders: [colliding, 'safe-entry'],
          }),
        ],
        'http://127.0.0.1:8317'
      );
      expect(entryCards.map((card) => card.id)).toEqual(['safe-entry']);

      const [topLevelCard] = buildPluginOAuthProviderCards(
        [
          makePlugin({
            id: 'safe-plugin-a',
            oauthProvider: 'safe-entry-a',
            oauthProviders: ['safe-entry-a', 'safe-entry-b'],
            credentialProvider: colliding,
          }),
        ],
        'http://127.0.0.1:8317'
      );
      expect(topLevelCard.credentialProvider).toBe('safe-entry-a');
      expect(topLevelCard.credentialProviders).toEqual(['safe-entry-a', 'safe-plugin-a']);
      expect(resolveCredentialProviderForEntry(topLevelCard, 'safe-entry-a')).toBe('safe-entry-a');
      expect(resolveCredentialProvidersForEntry(topLevelCard, 'safe-entry-a')).toEqual([
        'safe-entry-a',
        'safe-plugin-a',
      ]);

      const [metadataCard] = buildPluginOAuthProviderCards(
        [
          makePlugin({
            id: 'safe-plugin-b',
            oauthProvider: 'safe-meta-entry',
            metadata: {
              name: 'Safe Meta',
              version: '1.0.0',
              author: '',
              githubRepository: '',
              logo: '',
              configFields: [],
              credentialProvider: colliding,
            },
          }),
        ],
        'http://127.0.0.1:8317'
      );
      expect(metadataCard.credentialProvider).toBe('safe-meta-entry');
      expect(metadataCard.credentialProviders).toEqual(['safe-meta-entry']);

      const [pluralCard] = buildPluginOAuthProviderCards(
        [
          makePlugin({
            id: 'safe-plugin-c',
            oauthProvider: 'safe-plural-entry',
            credentialProviders: [colliding, 'safe-plural-fallback'],
          }),
        ],
        'http://127.0.0.1:8317'
      );
      expect(pluralCard.credentialProvider).toBe('safe-plural-fallback');
      expect(pluralCard.credentialProviders).toEqual([
        'safe-plural-fallback',
        'safe-plural-entry',
      ]);

      const [entryOverrideFallbackCard] = buildPluginOAuthProviderCards(
        [
          makePlugin({
            id: 'safe-plugin-d',
            oauthProvider: 'safe-entry-1',
            oauthProviders: ['safe-entry-1', 'safe-entry-2'],
            oauthProviderEntries: [
              { identifier: 'safe-entry-1', name: 'Entry 1' },
              { identifier: 'safe-entry-2', name: 'Entry 2', credentialProvider: colliding },
            ],
          }),
        ],
        'http://127.0.0.1:8317'
      ).slice(1);
      expect(entryOverrideFallbackCard.credentialProvider).toBe('safe-entry-1');
      expect(entryOverrideFallbackCard.credentialProviders).toEqual([
        'safe-entry-1',
        'safe-plugin-d',
        'safe-entry-2',
      ]);
    }

    const manuallyConstructedUnsafeCard = {
      kind: 'plugin' as const,
      id: 'safe-entry',
      pluginId: 'safe-plugin',
      credentialProvider: 'codex',
      credentialProviders: ['x.ai', 'anti-gravity', 'safe-candidate'],
      title: 'Manual',
      icon: '',
      flow: 'browser' as const,
      supportsCallback: true,
    };
    expect(resolveCredentialProviderForEntry(manuallyConstructedUnsafeCard, 'safe-entry')).toBe(
      'safe-entry'
    );
    expect(resolveCredentialProvidersForEntry(manuallyConstructedUnsafeCard, 'safe-entry')).toEqual(
      ['safe-entry', 'safe-candidate']
    );
  });

  it('includes non-conflicting quotaProvider as a lower-priority candidate in credentialProviders and rejects colliding quotaProvider', () => {
    const [firstMulti, secondMulti] = buildPluginOAuthProviderCards(
      [
        makePlugin({
          id: 'omc-zcode-oauth',
          oauthProvider: 'zcode-zai',
          oauthProviders: ['zcode-zai', 'zcode-bigmodel'],
          quotaProvider: '  ZCode  ',
        }),
      ],
      'http://127.0.0.1:8317'
    );
    expect(firstMulti.credentialProvider).toBe('zcode-zai');
    expect(firstMulti.credentialProviders).toEqual(['zcode-zai', 'omc-zcode-oauth', 'zcode']);
    expect(secondMulti.credentialProvider).toBe('zcode-zai');
    expect(secondMulti.credentialProviders).toEqual([
      'zcode-zai',
      'omc-zcode-oauth',
      'zcode-bigmodel',
      'zcode',
    ]);

    const [explicitWins] = buildPluginOAuthProviderCards(
      [
        makePlugin({
          id: 'explicit-priority-plugin',
          oauthProvider: 'entry-a',
          credentialProvider: 'Explicit-Cred',
          quotaProvider: 'Quota-Cred',
        }),
      ],
      'http://127.0.0.1:8317'
    );
    expect(explicitWins.credentialProvider).toBe('explicit-cred');
    expect(explicitWins.credentialProviders).toEqual(['explicit-cred', 'entry-a', 'quota-cred']);

    const [collidingQuotaCard] = buildPluginOAuthProviderCards(
      [
        makePlugin({
          id: 'colliding-quota-plugin',
          oauthProvider: 'safe-oauth',
          quotaProvider: 'anti-gravity',
        }),
      ],
      'http://127.0.0.1:8317'
    );
    expect(collidingQuotaCard.credentialProviders).toEqual(['safe-oauth']);

    const [invalidQuotaCard] = buildPluginOAuthProviderCards(
      [
        makePlugin({
          id: 'invalid-quota-plugin',
          oauthProvider: 'safe-oauth',
          quotaProvider: '../admin',
        }),
      ],
      'http://127.0.0.1:8317'
    );
    expect(invalidQuotaCard.credentialProviders).toEqual(['safe-oauth']);
  });
});
