import type { AuthFileItem } from '@/types';
import { getAuthFileStatusMessage } from '@/features/authFiles/constants';
import {
  readAuthFileCredentialRefreshAtMs,
  readAuthFileUpdatedAtMs,
} from '@/features/accounts/model/accountQuotaSummary';
import {
  readAuthFileStatusAccountId,
  readAuthFileStatusAuthIndex,
  readAuthFileStatusPhysicalName,
  readAuthFileStatusProvider,
  readAuthFileStatusRuntimeId,
} from '@/utils/authFileCredentialIdentity';

const STORAGE_KEY = 'cpa.accounts.credential-mutation-markers.v3';
const STORAGE_VERSION = 3;
const MAX_MARKERS = 32;
const MAX_MARKER_AGE_MS = 24 * 60 * 60 * 1000;

export interface AccountCredentialMutationMarker {
  id: string;
  connectionFingerprint: string;
  provider: string;
  providers?: string[];
  createdAtMs: number;
  requireObservedMutation: boolean;
  baseline?: AccountCredentialMutationBaseline;
}

export interface AccountCredentialMutationEvidence {
  identityKey: string;
  credentialRefreshAtMs: number;
  updatedAtMs: number;
  statusMessage: string;
}

export interface AccountCredentialMutationBaseline {
  provider: string;
  providers?: string[];
  credentials: AccountCredentialMutationEvidence[];
}
interface StoredAccountCredentialMutationMarkers {
  version: number;
  markers: AccountCredentialMutationMarker[];
}

let memoryMarkers: AccountCredentialMutationMarker[] = [];
let markerSequence = 0;

const hasControlCharacter = (value: string): boolean => {
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i);
    if (code <= 0x1f || code === 0x7f) return true;
  }
  return false;
};

const normalizeProvider = (value: string): string => {
  if (typeof value !== 'string') return '';
  const provider = value.trim().toLowerCase().replace(/_/g, '-');
  if (!provider || hasControlCharacter(provider)) return '';
  if (provider === 'x-ai' || provider === 'grok') return 'xai';
  if (provider === 'anthropic') return 'claude';
  return provider;
};

const normalizeProviders = (
  primaryProvider: string,
  matchProviders?: readonly string[]
): string[] => {
  const seen = new Set<string>();
  const normalizedPrimary = normalizeProvider(primaryProvider);
  if (normalizedPrimary) seen.add(normalizedPrimary);
  (matchProviders ?? []).forEach((candidate) => {
    const normalized = normalizeProvider(candidate);
    if (normalized) seen.add(normalized);
  });
  return Array.from(seen);
};
const readTimestamp = (value: unknown): number =>
  typeof value === 'number' && Number.isFinite(value) && value > 0 ? Math.trunc(value) : 0;

const buildCredentialIdentityKey = (file: AuthFileItem): string =>
  JSON.stringify([
    readAuthFileStatusProvider(file),
    readAuthFileStatusAccountId(file),
    readAuthFileStatusPhysicalName(file),
    readAuthFileStatusRuntimeId(file),
    readAuthFileStatusAuthIndex(file) ?? '',
  ]);

const buildCredentialEvidence = (file: AuthFileItem): AccountCredentialMutationEvidence => ({
  identityKey: buildCredentialIdentityKey(file),
  credentialRefreshAtMs: readAuthFileCredentialRefreshAtMs(file) ?? 0,
  updatedAtMs: readAuthFileUpdatedAtMs(file) ?? 0,
  statusMessage: getAuthFileStatusMessage(file),
});

const normalizeEvidence = (value: unknown): AccountCredentialMutationEvidence | null => {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return null;
  const record = value as Record<string, unknown>;
  const identityKey = typeof record.identityKey === 'string' ? record.identityKey.trim() : '';
  if (!identityKey) return null;
  return {
    identityKey,
    credentialRefreshAtMs: readTimestamp(record.credentialRefreshAtMs),
    updatedAtMs: readTimestamp(record.updatedAtMs),
    statusMessage: typeof record.statusMessage === 'string' ? record.statusMessage.trim() : '',
  };
};

const normalizeBaseline = (value: unknown): AccountCredentialMutationBaseline | null => {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return null;
  const record = value as Record<string, unknown>;
  const provider = typeof record.provider === 'string' ? normalizeProvider(record.provider) : '';
  if (!provider || !Array.isArray(record.credentials)) return null;
  const providers = normalizeProviders(
    provider,
    Array.isArray(record.providers)
      ? record.providers.filter((item): item is string => typeof item === 'string')
      : undefined
  );
  return {
    provider,
    ...(providers.length > 1 ? { providers } : {}),
    credentials: record.credentials
      .map(normalizeEvidence)
      .filter((item): item is AccountCredentialMutationEvidence => item !== null),
  };
};

const normalizeMarker = (value: unknown): AccountCredentialMutationMarker | null => {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return null;
  const record = value as Record<string, unknown>;
  const id = typeof record.id === 'string' ? record.id.trim() : '';
  const connectionFingerprint =
    typeof record.connectionFingerprint === 'string' ? record.connectionFingerprint.trim() : '';
  const provider = typeof record.provider === 'string' ? normalizeProvider(record.provider) : '';
  const createdAtMs = readTimestamp(record.createdAtMs);
  const requireObservedMutation = record.requireObservedMutation === true;
  const baseline = normalizeBaseline(record.baseline);
  if (!id || !connectionFingerprint || !provider || createdAtMs <= 0) return null;
  const providers = normalizeProviders(
    provider,
    Array.isArray(record.providers)
      ? record.providers.filter((item): item is string => typeof item === 'string')
      : undefined
  );
  if (requireObservedMutation) {
    if (!baseline) return null;
    const baselineProviderSet = new Set(normalizeProviders(baseline.provider, baseline.providers));
    if (!providers.every((candidate) => baselineProviderSet.has(candidate))) return null;
  }
  return {
    id,
    connectionFingerprint,
    provider,
    ...(providers.length > 1 ? { providers } : {}),
    createdAtMs,
    requireObservedMutation,
    ...(baseline ? { baseline } : {}),
  };
};

const getStorage = (): Storage | null => {
  try {
    return typeof window !== 'undefined' && window.sessionStorage ? window.sessionStorage : null;
  } catch {
    return null;
  }
};

const pruneMarkers = (
  markers: readonly AccountCredentialMutationMarker[],
  nowMs = Date.now()
): AccountCredentialMutationMarker[] => {
  const oldestAllowedAtMs = nowMs - MAX_MARKER_AGE_MS;
  const unique = new Map<string, AccountCredentialMutationMarker>();
  markers.forEach((marker) => {
    if (marker.createdAtMs < oldestAllowedAtMs) return;
    unique.set(marker.id, marker);
  });
  return Array.from(unique.values())
    .sort((left, right) => left.createdAtMs - right.createdAtMs || left.id.localeCompare(right.id))
    .slice(-MAX_MARKERS);
};

const readStoredMarkers = (): AccountCredentialMutationMarker[] => {
  const storage = getStorage();
  if (!storage) return [];
  try {
    const raw = storage.getItem(STORAGE_KEY);
    if (!raw) return [];
    const parsed = JSON.parse(raw) as Partial<StoredAccountCredentialMutationMarkers>;
    if (parsed.version !== STORAGE_VERSION || !Array.isArray(parsed.markers)) return [];
    return pruneMarkers(
      parsed.markers
        .map(normalizeMarker)
        .filter((marker): marker is AccountCredentialMutationMarker => marker !== null)
    );
  } catch {
    return [];
  }
};

const loadMarkers = (): AccountCredentialMutationMarker[] =>
  pruneMarkers([...readStoredMarkers(), ...memoryMarkers]);

const saveMarkers = (markers: readonly AccountCredentialMutationMarker[]): void => {
  const next = pruneMarkers(markers);
  memoryMarkers = next;
  const storage = getStorage();
  if (!storage) return;
  try {
    storage.setItem(STORAGE_KEY, JSON.stringify({ version: STORAGE_VERSION, markers: next }));
  } catch {
    // Mutation markers are an in-session synchronization aid; storage failures remain non-fatal.
  }
};

export const recordAccountCredentialMutationMarker = ({
  connectionFingerprint,
  provider,
  matchProviders,
  createdAtMs = Date.now(),
  baseline,
  requireObservedMutation = false,
}: {
  connectionFingerprint: string;
  provider: string;
  matchProviders?: readonly string[];
  createdAtMs?: number;
  baseline?: AccountCredentialMutationBaseline | null;
  requireObservedMutation?: boolean;
}): AccountCredentialMutationMarker | null => {
  const normalizedConnectionFingerprint = connectionFingerprint.trim();
  const normalizedProvider = normalizeProvider(provider);
  const normalizedCreatedAtMs = readTimestamp(createdAtMs);
  if (!normalizedConnectionFingerprint || !normalizedProvider || normalizedCreatedAtMs <= 0) {
    return null;
  }
  const normalizedBaseline = normalizeBaseline(baseline);
  const providers = normalizeProviders(
    normalizedProvider,
    matchProviders ?? normalizedBaseline?.providers
  );
  if (requireObservedMutation) {
    if (!normalizedBaseline) return null;
    const baselineProviderSet = new Set(
      normalizeProviders(normalizedBaseline.provider, normalizedBaseline.providers)
    );
    if (!providers.every((candidate) => baselineProviderSet.has(candidate))) {
      return null;
    }
  }
  markerSequence += 1;
  const marker: AccountCredentialMutationMarker = {
    id: `${normalizedCreatedAtMs.toString(36)}-${markerSequence.toString(36)}`,
    connectionFingerprint: normalizedConnectionFingerprint,
    provider: normalizedProvider,
    ...(providers.length > 1 ? { providers } : {}),
    createdAtMs: normalizedCreatedAtMs,
    requireObservedMutation,
    ...(normalizedBaseline ? { baseline: normalizedBaseline } : {}),
  };
  saveMarkers([...loadMarkers(), marker]);
  return marker;
};

export const createAccountCredentialMutationBaseline = (
  files: readonly AuthFileItem[],
  provider: string,
  matchProviders?: readonly string[]
): AccountCredentialMutationBaseline | null => {
  const normalizedProvider = normalizeProvider(provider);
  if (!normalizedProvider) return null;
  const providers = normalizeProviders(normalizedProvider, matchProviders);
  const providerSet = new Set(providers);
  return {
    provider: normalizedProvider,
    ...(providers.length > 1 ? { providers } : {}),
    credentials: files
      .filter((file) => providerSet.has(normalizeProvider(readAuthFileStatusProvider(file))))
      .map(buildCredentialEvidence),
  };
};

export const resolveAccountCredentialMutationFiles = (
  marker: AccountCredentialMutationMarker,
  files: readonly AuthFileItem[]
): AuthFileItem[] => {
  if (!marker.requireObservedMutation) return [];
  if (!marker.baseline) return [];
  const markerProviders = normalizeProviders(marker.provider, marker.providers);
  const markerProviderSet = new Set(markerProviders);
  const baselineProviderSet = new Set(
    normalizeProviders(marker.baseline.provider, marker.baseline.providers)
  );
  if (!markerProviders.every((candidate) => baselineProviderSet.has(candidate))) return [];
  const baselineIdentityKeys = new Set(
    marker.baseline.credentials.map((credential) => credential.identityKey)
  );
  return files
    .filter((file) => markerProviderSet.has(normalizeProvider(readAuthFileStatusProvider(file))))
    .filter((file) => !baselineIdentityKeys.has(buildCredentialIdentityKey(file)));
};
export const hasAccountCredentialMutationEvidence = (
  marker: AccountCredentialMutationMarker,
  files: readonly AuthFileItem[]
): boolean => {
  if (!marker.requireObservedMutation) return true;
  // A provider-wide timestamp/status change is not attributable to the OAuth
  // operation that created this marker. Only a newly observed credential
  // identity is causal evidence without a target key.
  return resolveAccountCredentialMutationFiles(marker, files).length > 0;
};

export const listAccountCredentialMutationMarkers = (
  connectionFingerprint: string
): AccountCredentialMutationMarker[] => {
  const normalizedConnectionFingerprint = connectionFingerprint.trim();
  if (!normalizedConnectionFingerprint) return [];
  return loadMarkers().filter(
    (marker) => marker.connectionFingerprint === normalizedConnectionFingerprint
  );
};

export const acknowledgeAccountCredentialMutationMarkers = (ids: readonly string[]): void => {
  const acknowledgedIds = new Set(ids.map((id) => id.trim()).filter(Boolean));
  if (acknowledgedIds.size === 0) return;
  saveMarkers(loadMarkers().filter((marker) => !acknowledgedIds.has(marker.id)));
};

export const clearAccountCredentialMutationMarkersForTests = (): void => {
  memoryMarkers = [];
  markerSequence = 0;
  try {
    getStorage()?.removeItem(STORAGE_KEY);
  } catch {
    // Ignore unavailable or blocked session storage.
  }
};
