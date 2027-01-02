import type { AuthFileItem, CredentialScopedQuotaState, GenericQuotaState } from '@/types';
import { normalizeAuthIndex } from '@/utils/authIndex';
import { isCredentialIdentityVerified } from '@/utils/authFileCredentialIdentity';
import { getAuthFileStatusIdentityKey } from '@/utils/authFileStatusMutation';
import {
  normalizeQuotaProviderKey,
  resolveCredentialQuotaCapability,
} from '@/utils/quota/capability';
export interface GenericQuotaPluginRevisionEntry {
  id: string;
  runtimeGeneration?: number;
  artifactSha256?: string;
}

export interface GenericQuotaPluginCatalogSnapshot {
  plugins: readonly GenericQuotaPluginRevisionEntry[];
}

export interface QuotaCredentialIdentity {
  authFileKey: string;
  authFileName: string;
  authIndex: string | null;
  authFileIdentityVerified: boolean;
}

export interface GenericQuotaSourceBinding extends QuotaCredentialIdentity {
  pluginId: string;
  provider: string;
  credentialProvider: string;
  pluginInstanceRevision?: string;
}

export interface ResolveGenericQuotaBindingOptions {
  pluginCatalog?: GenericQuotaPluginCatalogSnapshot | null;
  pluginInstanceRevision?: string;
}

let livePluginCatalogReader: (() => GenericQuotaPluginCatalogSnapshot | null) | null = null;

export const registerGenericQuotaPluginCatalogReader = (
  reader: (() => GenericQuotaPluginCatalogSnapshot | null) | null
): void => {
  livePluginCatalogReader = reader;
};

export const buildQuotaCredentialIdentity = (
  file: AuthFileItem | undefined
): Partial<QuotaCredentialIdentity> => {
  if (!file?.name) return {};
  return {
    authFileKey: getAuthFileStatusIdentityKey(file),
    authFileName: file.name,
    authIndex: normalizeAuthIndex(file.authIndex ?? file['auth_index'] ?? file['auth-index']),
    authFileIdentityVerified: isCredentialIdentityVerified(file),
  };
};

export const getQuotaCredentialStoreKey = (file: AuthFileItem): string =>
  buildQuotaCredentialIdentity(file).authFileKey ?? file.name;

export const scopeQuotaStateToCredential = <TState extends CredentialScopedQuotaState>(
  file: AuthFileItem,
  state: TState | undefined
): TState | undefined => {
  if (!state?.authFileKey) return undefined;
  return state.authFileKey === getQuotaCredentialStoreKey(file) ? state : undefined;
};

export const getCredentialScopedQuotaState = <TState extends CredentialScopedQuotaState>(
  states: Record<string, TState>,
  file: AuthFileItem
): TState | undefined => {
  const storeKey = getQuotaCredentialStoreKey(file);
  const scopedState = scopeQuotaStateToCredential(file, states[storeKey]);
  if (scopedState || storeKey === file.name) return scopedState;
  return scopeQuotaStateToCredential(file, states[file.name]);
};

const readLivePluginCatalog = (
  pluginCatalog?: GenericQuotaPluginCatalogSnapshot | null
): GenericQuotaPluginCatalogSnapshot | null => {
  if (pluginCatalog) return pluginCatalog;
  return livePluginCatalogReader ? livePluginCatalogReader() : null;
};

export const resolveGenericQuotaPluginInstanceRevision = (
  pluginId: string | null | undefined,
  pluginCatalog?: GenericQuotaPluginCatalogSnapshot | null
): string | undefined => {
  const trimmedId = typeof pluginId === 'string' ? pluginId.trim() : '';
  if (!trimmedId) return undefined;
  const catalog = readLivePluginCatalog(pluginCatalog);
  const plugin = catalog?.plugins?.find((item) => item.id === trimmedId);
  if (!plugin) return undefined;
  const hasGen =
    typeof plugin.runtimeGeneration === 'number' && Number.isFinite(plugin.runtimeGeneration);
  const sha =
    typeof plugin.artifactSha256 === 'string' ? plugin.artifactSha256.trim().toLowerCase() : '';
  if (!hasGen && !sha) return undefined;
  return `gen:${hasGen ? Math.trunc(plugin.runtimeGeneration!) : ''}|sha:${sha}`;
};

export const resolveGenericQuotaBinding = (
  file: AuthFileItem | undefined,
  options: ResolveGenericQuotaBindingOptions = {}
): GenericQuotaSourceBinding | null => {
  if (!file?.name) return null;
  const capability = resolveCredentialQuotaCapability(file);
  if (capability.mode !== 'plugin') return null;

  const identity = buildQuotaCredentialIdentity(file);
  if (!identity.authFileKey || !identity.authFileName) return null;

  const pluginInstanceRevision =
    options.pluginInstanceRevision !== undefined
      ? options.pluginInstanceRevision.trim() || undefined
      : resolveGenericQuotaPluginInstanceRevision(capability.pluginId, options.pluginCatalog);

  return {
    authFileKey: identity.authFileKey,
    authFileName: identity.authFileName,
    authIndex: identity.authIndex ?? null,
    authFileIdentityVerified: identity.authFileIdentityVerified === true,
    pluginId: capability.pluginId,
    provider: capability.quotaProvider,
    credentialProvider: capability.provider,
    ...(pluginInstanceRevision ? { pluginInstanceRevision } : {}),
  };
};

export const areGenericQuotaBindingsEqual = (
  left: GenericQuotaSourceBinding | null | undefined,
  right: GenericQuotaSourceBinding | null | undefined
): boolean => {
  if (!left || !right) return false;
  return (
    left.authFileKey === right.authFileKey &&
    left.authFileName === right.authFileName &&
    (left.authIndex ?? null) === (right.authIndex ?? null) &&
    left.pluginId === right.pluginId &&
    left.provider === right.provider &&
    left.credentialProvider === right.credentialProvider &&
    (left.pluginInstanceRevision ?? '') === (right.pluginInstanceRevision ?? '')
  );
};

export const getGenericQuotaBindingSignature = (
  binding: GenericQuotaSourceBinding | null | undefined
): string => {
  if (!binding) return '';
  return [
    binding.authFileKey,
    binding.authIndex ?? '',
    binding.pluginId,
    binding.provider,
    binding.credentialProvider,
    binding.pluginInstanceRevision ?? '',
  ].join('\u0000');
};

export const doesGenericQuotaStateMatchBinding = (
  state: GenericQuotaState | null | undefined,
  binding: GenericQuotaSourceBinding | null | undefined
): state is GenericQuotaState => {
  if (!state || !binding) return false;
  if (!state.authFileKey || state.authFileKey !== binding.authFileKey) return false;
  const stateAuthIndex = normalizeAuthIndex(state.authIndex);
  if (binding.authIndex && stateAuthIndex && stateAuthIndex !== binding.authIndex) {
    return false;
  }
  const statePluginId = typeof state.pluginId === 'string' ? state.pluginId.trim() : '';
  if (!statePluginId || statePluginId !== binding.pluginId) return false;

  const stateProvider = normalizeQuotaProviderKey(state.provider);
  if (!stateProvider || stateProvider !== binding.provider) {
    return false;
  }
  if (state.credentialProvider) {
    const stateCredProvider = normalizeQuotaProviderKey(state.credentialProvider);
    if (stateCredProvider && stateCredProvider !== binding.credentialProvider) {
      return false;
    }
  }

  const stateRevision =
    typeof state.pluginInstanceRevision === 'string'
      ? state.pluginInstanceRevision.trim() || undefined
      : undefined;
  const expectedRevision = binding.pluginInstanceRevision?.trim() || undefined;
  if (expectedRevision !== undefined || stateRevision !== undefined) {
    if (stateRevision !== expectedRevision) return false;
  }

  return true;
};

export const getScopedGenericQuotaState = (
  states: Record<string, GenericQuotaState> | undefined,
  file: AuthFileItem | undefined,
  options: ResolveGenericQuotaBindingOptions & {
    expectedBinding?: GenericQuotaSourceBinding | null;
  } = {}
): GenericQuotaState | undefined => {
  if (!states || !file) return undefined;
  const binding =
    options.expectedBinding !== undefined
      ? options.expectedBinding
      : resolveGenericQuotaBinding(file, options);
  if (!binding) return undefined;
  const scoped = getCredentialScopedQuotaState(states, file);
  return doesGenericQuotaStateMatchBinding(scoped, binding) ? scoped : undefined;
};
