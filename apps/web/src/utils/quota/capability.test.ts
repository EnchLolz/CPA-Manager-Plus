import { describe, expect, it } from 'vitest';
import {
  isCredentialQuotaSupported,
  isNativeQuotaProvider,
  isValidQuotaSnapshotProvider,
  normalizeQuotaProviderKey,
  resolveCredentialQuotaCapability,
} from './capability';

describe('credential quota capability resolver', () => {
  it.each(['codex', 'claude', 'antigravity', 'kimi', 'xai', 'X-AI', 'grok'])(
    'resolves native provider %s to native mode',
    (provider) => {
      const capability = resolveCredentialQuotaCapability({ provider });
      expect(capability).toEqual({
        supported: true,
        mode: 'native',
        provider: normalizeQuotaProviderKey(provider),
      });
      expect(isCredentialQuotaSupported({ provider })).toBe(true);
      expect(isNativeQuotaProvider(provider)).toBe(true);
    }
  );

  it('resolves plugin-backed credential with supportsQuota and quotaPluginId', () => {
    const camel = resolveCredentialQuotaCapability({
      provider: 'acme_ai',
      supportsQuota: true,
      quotaPluginId: '  acme-quota-plugin  ',
      quotaProvider: 'Acme_AI',
    });
    expect(camel).toEqual({
      supported: true,
      mode: 'plugin',
      provider: 'acme-ai',
      pluginId: 'acme-quota-plugin',
      quotaProvider: 'acme-ai',
    });
    expect(
      isCredentialQuotaSupported({
        provider: 'acme_ai',
        supportsQuota: true,
        quotaPluginId: 'acme-quota-plugin',
      })
    ).toBe(true);

    const snake = resolveCredentialQuotaCapability({
      type: 'custom-provider',
      supports_quota: true,
      quota_plugin_id: 'custom-quota',
    });
    expect(snake).toEqual({
      supported: true,
      mode: 'plugin',
      provider: 'custom-provider',
      pluginId: 'custom-quota',
      quotaProvider: 'custom-provider',
    });

    const viaRaw = resolveCredentialQuotaCapability({
      provider: 'zcode',
      raw: {
        supports_quota: true,
        quota_plugin_id: 'zcode-plugin',
        quota_provider: 'zcode-quota',
      },
    });
    expect(viaRaw).toEqual({
      supported: true,
      mode: 'plugin',
      provider: 'zcode',
      pluginId: 'zcode-plugin',
      quotaProvider: 'zcode-quota',
    });
  });

  it('rejects plugin credentials without authoritative quotaPluginId or supportsQuota', () => {
    expect(
      resolveCredentialQuotaCapability({
        provider: 'acme-ai',
        supportsQuota: true,
        quotaPluginId: '',
      })
    ).toEqual({ supported: false, mode: 'none' });

    expect(
      resolveCredentialQuotaCapability({
        provider: 'acme-ai',
        supportsQuota: true,
        quotaPluginId: '   ',
      })
    ).toEqual({ supported: false, mode: 'none' });

    expect(
      resolveCredentialQuotaCapability({
        provider: 'acme-ai',
        supportsQuota: true,
      })
    ).toEqual({ supported: false, mode: 'none' });

    expect(
      resolveCredentialQuotaCapability({
        provider: 'acme-ai',
        supportsQuota: false,
        quotaPluginId: 'acme-quota',
      })
    ).toEqual({ supported: false, mode: 'none' });
  });

  it('rejects runtimeOnly credentials for both native and plugin providers', () => {
    expect(
      resolveCredentialQuotaCapability({
        provider: 'codex',
        runtimeOnly: true,
      })
    ).toEqual({ supported: false, mode: 'none' });

    expect(
      resolveCredentialQuotaCapability({
        provider: 'claude',
        runtime_only: 'true',
      })
    ).toEqual({ supported: false, mode: 'none' });

    expect(
      resolveCredentialQuotaCapability({
        provider: 'acme-ai',
        supportsQuota: true,
        quotaPluginId: 'acme-quota',
        raw: { runtime_only: true },
      })
    ).toEqual({ supported: false, mode: 'none' });
  });

  it('rejects ordinary non-quota credentials', () => {
    expect(resolveCredentialQuotaCapability({ provider: 'gemini' })).toEqual({
      supported: false,
      mode: 'none',
    });
    expect(resolveCredentialQuotaCapability({ provider: 'qwen' })).toEqual({
      supported: false,
      mode: 'none',
    });
    expect(isCredentialQuotaSupported(null)).toBe(false);
    expect(isCredentialQuotaSupported(undefined)).toBe(false);
  });

  it('validates snapshot provider keys against native, custom, and reserved rules', () => {
    expect(isValidQuotaSnapshotProvider('codex')).toBe(true);
    expect(isValidQuotaSnapshotProvider('acme-ai')).toBe(true);
    expect(isValidQuotaSnapshotProvider('z.ai')).toBe(true);
    expect(isValidQuotaSnapshotProvider('OpenCode_Go')).toBe(true);

    expect(isValidQuotaSnapshotProvider('summary')).toBe(false);
    expect(isValidQuotaSnapshotProvider('generic')).toBe(false);
    expect(isValidQuotaSnapshotProvider('unknown')).toBe(false);
    expect(isValidQuotaSnapshotProvider('all')).toBe(false);
    expect(isValidQuotaSnapshotProvider('bad/provider')).toBe(false);
    expect(isValidQuotaSnapshotProvider('')).toBe(false);
  });
});
