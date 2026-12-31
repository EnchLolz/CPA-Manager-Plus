import { describe, expect, it } from 'vitest';
import type { PluginListEntry } from '@/types';
import { resolveEffectivePluginOAuthEntryOwners } from '@/stores/usePluginCatalogStore';
import {
  arePluginFieldValuesEqual,
  buildPluginDisplay,
  buildPluginOAuthDeepLink,
  canUseStringArrayEditor,
  getPluginStatusDisplay,
  isLikelySecretFieldName,
} from './pluginDisplay';

const basePlugin: PluginListEntry = {
  id: 'codex-invite',
  path: 'plugins/linux/amd64/codex-invite.so',
  configured: true,
  registered: true,
  enabled: true,
  effectiveEnabled: true,
  supportsOAuth: false,
  logo: '',
  configFields: [],
  menus: [
    {
      path: '/v0/resource/plugins/codex-invite/invite',
      menu: 'Codex Invite',
      description: 'Send Codex invite emails with a selected Codex credential.',
    },
  ],
  metadata: {
    name: 'Codex Invite',
    version: '0.1.4',
    author: 'router-for-me',
    githubRepository: 'https://github.com/router-for-me/cpa-plugin-codex-invite',
    logo: '',
    configFields: [],
  },
};

describe('plugin display helpers', () => {
  it('builds installed-list display data from plugin metadata and menus', () => {
    const display = buildPluginDisplay(basePlugin);

    expect(display.title).toBe('Codex Invite');
    expect(display.subtitleParts).toEqual(['codex-invite', 'v0.1.4', 'router-for-me']);
    expect(display.status).toMatchObject({
      key: 'effective',
      labelKey: 'plugin_management.status_effective',
      tone: 'success',
    });
    expect(display.menuCount).toBe(1);
    expect(display.primaryMenuLabel).toBe('Codex Invite');
    expect(display.primaryMenuDescription).toBe(
      'Send Codex invite emails with a selected Codex credential.'
    );
    expect(display.oauthEntries).toEqual([]);
  });

  it('uses actionable inactive status priority', () => {
    expect(
      getPluginStatusDisplay({
        ...basePlugin,
        effectiveEnabled: false,
        enabled: false,
      })
    ).toMatchObject({ key: 'disabled', tone: 'muted' });

    expect(
      getPluginStatusDisplay({
        ...basePlugin,
        effectiveEnabled: false,
        registered: false,
      })
    ).toMatchObject({ key: 'not_registered', tone: 'warning' });

    expect(
      getPluginStatusDisplay(
        {
          ...basePlugin,
          effectiveEnabled: false,
        },
        { pluginsEnabled: false }
      )
    ).toMatchObject({ key: 'global_disabled', tone: 'warning' });
  });

  it('decodes plain HTML entities once in displayed metadata and never in paths or URLs', () => {
    const display = buildPluginDisplay({
      ...basePlugin,
      id: 'html-plugin',
      metadata: {
        ...basePlugin.metadata!,
        name: 'R&amp;D &lt;Tool&gt;',
        author: 'A&amp;B',
      },
      menus: [
        {
          path: '/v0/resource/plugins/html-plugin/&amp;page',
          menu: 'Menu &amp; item',
          description: 'Desc &#38; more',
        },
      ],
    });

    expect(display.title).toBe('R&D <Tool>');
    expect(display.author).toBe('A&B');
    expect(display.primaryMenuLabel).toBe('Menu & item');
    expect(display.primaryMenuDescription).toBe('Desc & more');
    // Paths are never entity-decoded; only display labels are.
    expect(display.subtitleParts[0]).toBe('html-plugin');
  });

  it('surfaces OAuth entries with direct deep links when OAuth is supported', () => {
    const display = buildPluginDisplay({
      ...basePlugin,
      supportsOAuth: true,
      oauthProviderEntries: [
        { identifier: 'workbuddy', name: 'WorkBuddy &amp; CN' },
        { identifier: 'workbuddy-ai', name: 'WorkBuddy International' },
      ],
    });

    expect(display.oauthEntries).toEqual([
      { identifier: 'workbuddy', name: 'WorkBuddy & CN', href: '/oauth#oauth-provider-workbuddy' },
      {
        identifier: 'workbuddy-ai',
        name: 'WorkBuddy International',
        href: '/oauth#oauth-provider-workbuddy-ai',
      },
    ]);
    expect(buildPluginOAuthDeepLink('  WorkBuddy ')).toBe('/oauth#oauth-provider-workbuddy');
    expect(buildPluginOAuthDeepLink('')).toBe('/oauth');
  });

  it('detects likely secret string fields while excluding non-secret metadata suffixes', () => {
    for (const name of [
      'client_secret',
      'api_key',
      'access_token',
      'password',
      'cookie',
      'private-key',
      'signing_key',
      'authorization',
      'dsn',
    ]) {
      expect(isLikelySecretFieldName(name), name).toBe(true);
    }
    for (const name of [
      'secret_url',
      'token_endpoint',
      'password_header',
      'api_key_name',
      'jwt_ttl',
      'client_secret_id',
      'username',
      'region',
    ]) {
      expect(isLikelySecretFieldName(name), name).toBe(false);
    }
  });

  it('filters OAuth entries by enabled state, non-fused, reserved built-ins, and winning CPA owner', () => {
    const winner: PluginListEntry = {
      ...basePlugin,
      id: 'winner-plugin',
      priority: 20,
      supportsOAuth: true,
      oauthProviderEntries: [
        { identifier: 'codex', name: 'Shadowed Builtin' },
        { identifier: 'workbuddy', name: 'Winner WorkBuddy' },
        { identifier: 'custom_only', name: 'Custom Only' },
      ],
    };
    const loser: PluginListEntry = {
      ...basePlugin,
      id: 'loser-plugin',
      priority: 5,
      supportsOAuth: true,
      oauthProviderEntries: [
        { identifier: 'workbuddy', name: 'Loser WorkBuddy' },
        { identifier: 'loser-own', name: 'Loser Own' },
      ],
    };
    const fused: PluginListEntry = {
      ...basePlugin,
      id: 'fused-plugin',
      fused: true,
      supportsOAuth: true,
      oauthProviderEntries: [{ identifier: 'fused-only', name: 'Fused' }],
    };
    const disabled: PluginListEntry = {
      ...basePlugin,
      id: 'disabled-plugin',
      effectiveEnabled: false,
      supportsOAuth: true,
      oauthProviderEntries: [{ identifier: 'disabled-only', name: 'Disabled' }],
    };

    const oauthEntryOwners = resolveEffectivePluginOAuthEntryOwners([
      loser,
      winner,
      fused,
      disabled,
    ]);

    expect(buildPluginDisplay(winner, { oauthEntryOwners }).oauthEntries).toEqual([
      {
        identifier: 'workbuddy',
        name: 'Winner WorkBuddy',
        href: '/oauth#oauth-provider-workbuddy',
      },
      {
        identifier: 'custom-only',
        name: 'Custom Only',
        href: '/oauth#oauth-provider-custom-only',
      },
    ]);
    expect(buildPluginDisplay(loser, { oauthEntryOwners }).oauthEntries).toEqual([
      {
        identifier: 'loser-own',
        name: 'Loser Own',
        href: '/oauth#oauth-provider-loser-own',
      },
    ]);
    expect(buildPluginDisplay(fused, { oauthEntryOwners }).oauthEntries).toEqual([]);
    expect(buildPluginDisplay(disabled, { oauthEntryOwners }).oauthEntries).toEqual([]);
    expect(
      buildPluginDisplay(winner, { pluginsEnabled: false, oauthEntryOwners }).oauthEntries
    ).toEqual([]);
  });

  it('anchors string-array editor eligibility to non-empty initial/default values and compares JSON semantically', () => {
    expect(canUseStringArrayEditor('[]', [1, 2], '[\n  1,\n  2\n]')).toBe(false);
    expect(canUseStringArrayEditor('[]', undefined, '[\n  1,\n  2\n]')).toBe(false);
    expect(canUseStringArrayEditor('["a"]', [1, 2], '[]')).toBe(false);
    expect(canUseStringArrayEditor('[]', ['a', 'b'], '[\n  "a",\n  "b"\n]')).toBe(true);
    expect(canUseStringArrayEditor('["a"]', undefined, '')).toBe(true);

    expect(
      arePluginFieldValuesEqual({ type: 'array' }, '["x","y"]', '[\n  "x",\n  "y"\n]')
    ).toBe(true);
    expect(
      arePluginFieldValuesEqual({ type: 'array' }, '["x","z"]', '[\n  "x",\n  "y"\n]')
    ).toBe(false);
    expect(
      arePluginFieldValuesEqual({ type: 'object' }, '{"b":2,"a":1}', '{\n  "a": 1,\n  "b": 2\n}')
    ).toBe(true);
    expect(arePluginFieldValuesEqual({ type: 'array' }, '[]', '')).toBe(false);
  });
});
