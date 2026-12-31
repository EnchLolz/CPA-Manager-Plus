import {
  resolvePluginOAuthReauthTarget,
  type PluginCatalogSelectorState,
} from '@/stores/usePluginCatalogStore';
import type { AuthFileItem } from '@/types';
import { isReservedBuiltInProvider } from '@/utils/providerKeys';
import { normalizeAccountProvider } from './accountRows';
import { buildAccountOAuthReauthPath } from './accountReauthSession';

export type AccountReauthAction =
  | { kind: 'codex-dialog' }
  | {
      kind: 'navigate';
      oauthProvider: string;
      path: string;
      pluginId?: string;
      pluginInstanceKey?: string;
    }
  | { kind: 'navigate-ambiguous'; pluginId: string; path: string }
  | { kind: 'unsupported'; provider: string };

const OAUTH_PROVIDER_BY_ACCOUNT_PROVIDER = new Map<string, string>([
  ['anthropic', 'anthropic'],
  ['antigravity', 'antigravity'],
  ['claude', 'anthropic'],
  ['devin', 'devin'],
  ['kimi', 'kimi'],
  ['kimi-ai', 'kimi-ai'],
  ['meta', 'meta'],
  ['xai', 'xai'],
]);

export const resolveAccountReauthAction = (
  file: AuthFileItem,
  pluginCatalog?: PluginCatalogSelectorState | null
): AccountReauthAction => {
  const provider = normalizeAccountProvider(file);
  if (provider === 'codex') return { kind: 'codex-dialog' };

  const oauthProvider = OAUTH_PROVIDER_BY_ACCOUNT_PROVIDER.get(provider);
  if (oauthProvider) {
    return {
      kind: 'navigate',
      oauthProvider,
      path: buildAccountOAuthReauthPath(oauthProvider),
    };
  }

  if (!provider || isReservedBuiltInProvider(provider)) {
    return { kind: 'unsupported', provider };
  }

  if (pluginCatalog) {
    const pluginTarget = resolvePluginOAuthReauthTarget(pluginCatalog, provider);
    if (pluginTarget?.kind === 'unique') {
      return {
        kind: 'navigate',
        oauthProvider: pluginTarget.oauthProvider,
        path: buildAccountOAuthReauthPath(pluginTarget.oauthProvider),
        pluginId: pluginTarget.pluginId,
        pluginInstanceKey: pluginTarget.pluginInstanceKey,
      };
    }
    if (pluginTarget?.kind === 'ambiguous') {
      return {
        kind: 'navigate-ambiguous',
        pluginId: pluginTarget.pluginIds[0] ?? '',
        path: '/oauth',
      };
    }
  }

  return { kind: 'unsupported', provider };
};
