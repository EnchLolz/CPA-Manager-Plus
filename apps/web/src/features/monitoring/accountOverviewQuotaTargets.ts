import type { AuthFileItem } from '@/types';
import {
  isDisabledAuthFile,
  normalizeAuthIndex,
  normalizeQuotaProviderKey,
  resolveCodexChatgptAccountId,
  resolveCodexPlanType,
  resolveCredentialQuotaCapability,
} from '@/utils/quota';
import { resolveGenericQuotaPluginInstanceRevision } from '@/utils/quota/credentialScope';
import type { MonitoringAccountAuthState } from './accountOverviewState';
import type { MonitoringAccountRow } from './hooks/useMonitoringData';

export type MonitoringAccountQuotaProvider =
  | 'antigravity'
  | 'claude'
  | 'codex'
  | 'kimi'
  | 'xai'
  | 'generic';

export type MonitoringAccountQuotaTarget = {
  key: string;
  provider: MonitoringAccountQuotaProvider;
  credentialProvider?: string;
  pluginId?: string;
  quotaProvider?: string;
  pluginInstanceRevision?: string;
  authIndex: string;
  authLabel: string;
  fileName: string;
  file: AuthFileItem;
  accountId: string | null;
  planType: string | null;
};

export const matchesMonitoringQuotaProviderMutation = (
  item: {
    provider: MonitoringAccountQuotaProvider;
    credentialProvider?: string;
    quotaProvider?: string;
  },
  providers: ReadonlySet<string>
): boolean => {
  const normalizedProviders = new Set<string>();
  providers.forEach((value) => {
    const normalized = normalizeQuotaProviderKey(value);
    if (normalized) normalizedProviders.add(normalized);
  });
  if (normalizedProviders.has(item.provider)) return true;
  if (item.provider !== 'generic') return false;
  const normalizedCredentialProvider = normalizeQuotaProviderKey(item.credentialProvider);
  if (normalizedCredentialProvider && normalizedProviders.has(normalizedCredentialProvider)) {
    return true;
  }
  const normalizedQuotaProvider = normalizeQuotaProviderKey(item.quotaProvider);
  if (normalizedQuotaProvider && normalizedProviders.has(normalizedQuotaProvider)) {
    return true;
  }
  return false;
};

const readAuthFileQuotaLabel = (file: AuthFileItem, authIndex: string) => {
  const candidates = [file.label, file.name, file.email, file.account, authIndex];
  for (const candidate of candidates) {
    const text =
      typeof candidate === 'string'
        ? candidate.trim()
        : candidate === null || candidate === undefined
          ? ''
          : String(candidate).trim();
    if (text) return text;
  }
  return authIndex;
};

export const resolveMonitoringAccountQuotaProvider = (
  file: AuthFileItem
): MonitoringAccountQuotaProvider | null => {
  const capability = resolveCredentialQuotaCapability(file);
  if (!capability.supported) return null;
  return capability.mode === 'native' ? capability.provider : 'generic';
};

const resolveQuotaTargetScopeKey = (file: AuthFileItem): string | null => {
  const capability = resolveCredentialQuotaCapability(file);
  if (!capability.supported) return null;
  return capability.mode === 'native'
    ? `native:${capability.provider}`
    : `plugin:${capability.pluginId}:${capability.quotaProvider}`;
};

const resolveActiveQuotaScopesForRow = (
  row: MonitoringAccountRow,
  authState: MonitoringAccountAuthState | undefined
): Set<string> => {
  const activeScopes = new Set<string>();
  if (!authState) return activeScopes;

  const rowAuthIndices = new Set(
    row.authIndices
      .map((value) => normalizeAuthIndex(value))
      .filter((value): value is string => Boolean(value))
  );
  if (rowAuthIndices.size === 0) return activeScopes;

  authState.files.forEach((file) => {
    const authIndex = normalizeAuthIndex(file['auth_index'] ?? file.authIndex);
    if (!authIndex || !rowAuthIndices.has(authIndex)) return;

    const scopeKey = resolveQuotaTargetScopeKey(file);
    if (scopeKey) activeScopes.add(scopeKey);
  });

  return activeScopes;
};

export const buildMonitoringAccountQuotaTargetsByRowId = (
  rows: MonitoringAccountRow[],
  authStateByRowId: Map<string, MonitoringAccountAuthState>
) =>
  new Map(
    rows.map((row) => {
      const bucket = new Map<string, MonitoringAccountQuotaTarget>();
      const authState = authStateByRowId.get(row.id);
      const activeScopes = resolveActiveQuotaScopesForRow(row, authState);

      authState?.files.forEach((file) => {
        const authIndex = normalizeAuthIndex(file['auth_index'] ?? file.authIndex);
        const capability = resolveCredentialQuotaCapability(file);
        const scopeKey = resolveQuotaTargetScopeKey(file);
        if (!authIndex || !capability.supported || !scopeKey || !activeScopes.has(scopeKey)) return;
        if (isDisabledAuthFile(file)) return;

        const provider: MonitoringAccountQuotaProvider =
          capability.mode === 'native' ? capability.provider : 'generic';
        const pluginInstanceRevision =
          capability.mode === 'plugin'
            ? resolveGenericQuotaPluginInstanceRevision(capability.pluginId)
            : undefined;
        const dedupeKey =
          capability.mode === 'plugin'
            ? `generic::${capability.pluginId}::${capability.quotaProvider}::${pluginInstanceRevision ?? ''}::${authIndex}::${file.name}`
            : `${provider}::${authIndex}::${file.name}`;
        if (bucket.has(dedupeKey)) return;

        bucket.set(dedupeKey, {
          key: dedupeKey,
          provider,
          ...(capability.mode === 'plugin'
            ? {
                credentialProvider: capability.provider,
                pluginId: capability.pluginId,
                quotaProvider: capability.quotaProvider,
                ...(pluginInstanceRevision ? { pluginInstanceRevision } : {}),
              }
            : {}),
          authIndex,
          authLabel: readAuthFileQuotaLabel(file, authIndex),
          fileName: file.name,
          file,
          accountId: provider === 'codex' ? resolveCodexChatgptAccountId(file) : null,
          planType: provider === 'codex' ? resolveCodexPlanType(file) : null,
        });
      });
      return [
        row.id,
        Array.from(bucket.values()).sort(
          (left, right) =>
            left.authLabel.localeCompare(right.authLabel) ||
            left.provider.localeCompare(right.provider)
        ),
      ] as const;
    })
  );
