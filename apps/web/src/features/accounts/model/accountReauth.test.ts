import { describe, expect, it } from 'vitest';
import {
  getPluginInstanceKey,
  type PluginCatalogSelectorState,
} from '@/stores/usePluginCatalogStore';
import type { PluginListEntry } from '@/types';
import { resolveAccountReauthAction } from './accountReauth';
describe('accountReauth', () => {
  it('keeps Codex on the dedicated reauth dialog', () => {
    expect(resolveAccountReauthAction({ name: 'codex.json', type: 'codex' })).toEqual({
      kind: 'codex-dialog',
    });
  });

  it('routes xAI and Claude accounts to their OAuth providers', () => {
    expect(resolveAccountReauthAction({ name: 'xai.json', type: 'xai' })).toEqual({
      kind: 'navigate',
      oauthProvider: 'xai',
      path: '/oauth#oauth-provider-xai',
    });
    expect(resolveAccountReauthAction({ name: 'claude.json', type: 'claude' })).toEqual({
      kind: 'navigate',
      oauthProvider: 'anthropic',
      path: '/oauth#oauth-provider-anthropic',
    });
    expect(resolveAccountReauthAction({ name: 'devin.json', type: 'devin' })).toEqual({
      kind: 'navigate',
      oauthProvider: 'devin',
      path: '/oauth#oauth-provider-devin',
    });
    expect(resolveAccountReauthAction({ name: 'kimi-ai.json', type: 'kimi-ai' })).toEqual({
      kind: 'navigate',
      oauthProvider: 'kimi-ai',
      path: '/oauth#oauth-provider-kimi-ai',
    });
    expect(resolveAccountReauthAction({ name: 'meta.json', type: 'meta' })).toEqual({
      kind: 'navigate',
      oauthProvider: 'meta',
      path: '/oauth#oauth-provider-meta',
    });
  });

  it('returns an explicit unsupported action for providers without OAuth login', () => {
    expect(resolveAccountReauthAction({ name: 'vertex.json', type: 'vertex' })).toEqual({
      kind: 'unsupported',
      provider: 'vertex',
    });
  });

  it('protects against prototype property names and supports unique vs ambiguous plugin OAuth reauth targets', () => {
    const baseEntry: PluginListEntry = {
      id: 'base',
      path: 'plugins/base',
      configured: true,
      registered: true,
      enabled: true,
      effectiveEnabled: true,
      supportsOAuth: true,
      logo: '',
      configFields: [],
      menus: [],
      metadata: null,
    };
    const catalog: PluginCatalogSelectorState = {
      pluginsEnabled: true,
      plugins: [
        {
          ...baseEntry,
          id: 'wb-plugin',
          runtimeGeneration: 3,
          artifactSha256: 'a'.repeat(64),
          oauthProvider: 'wb-oauth',
          oauthProviders: ['wb-oauth'],
          credentialProvider: 'wb',
        },
        {
          ...baseEntry,
          id: 'multi-plugin',
          oauthProvider: 'multi-a',
          oauthProviders: ['multi-a', 'multi-b'],
          credentialProvider: 'multi',
        },
        {
          ...baseEntry,
          id: 'codex-spoof',
          oauthProvider: 'spoof-codex',
          credentialProvider: 'codex',
        },
        {
          ...baseEntry,
          id: 'vertex-spoof',
          oauthProvider: 'spoof-vertex',
          credentialProvider: 'vertex',
        },
      ],
      manifestsByPluginId: {},
    };

    expect(resolveAccountReauthAction({ name: 'bad.json', type: 'constructor' }, catalog)).toEqual({
      kind: 'unsupported',
      provider: 'constructor',
    });
    expect(resolveAccountReauthAction({ name: 'bad2.json', type: '__proto__' }, catalog)).toEqual({
      kind: 'unsupported',
      provider: '--proto--',
    });

    // Built-ins always resolve first, cannot be overridden by plugins, and leave plugin metadata undefined
    expect(resolveAccountReauthAction({ name: 'codex.json', type: 'codex' }, catalog)).toEqual({
      kind: 'codex-dialog',
    });
    const builtinNavigate = resolveAccountReauthAction({ name: 'xai.json', type: 'xai' }, catalog);
    expect(builtinNavigate).toEqual({
      kind: 'navigate',
      oauthProvider: 'xai',
      path: '/oauth#oauth-provider-xai',
    });
    if (builtinNavigate.kind === 'navigate') {
      expect(builtinNavigate.pluginId).toBeUndefined();
      expect(builtinNavigate.pluginInstanceKey).toBeUndefined();
    }
    expect(resolveAccountReauthAction({ name: 'vertex.json', type: 'vertex' }, catalog)).toEqual({
      kind: 'unsupported',
      provider: 'vertex',
    });

    // Unique plugin OAuth target carries pluginId + pluginInstanceKey
    expect(resolveAccountReauthAction({ name: 'wb.json', type: 'wb' }, catalog)).toEqual({
      kind: 'navigate',
      oauthProvider: 'wb-oauth',
      path: '/oauth#oauth-provider-wb-oauth',
      pluginId: 'wb-plugin',
      pluginInstanceKey: getPluginInstanceKey({
        id: 'wb-plugin',
        runtimeGeneration: 3,
        artifactSha256: 'a'.repeat(64),
      }),
    });

    // Ambiguous plugin OAuth target navigates safely to /oauth without auto-starting dialog
    expect(resolveAccountReauthAction({ name: 'multi.json', type: 'multi' }, catalog)).toEqual({
      kind: 'navigate-ambiguous',
      pluginId: 'multi-plugin',
      path: '/oauth',
    });
  });
});
