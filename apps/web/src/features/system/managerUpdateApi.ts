import axios from 'axios';
import { normalizeUsageServiceBase } from '@/services/api/usageService';
import {
  cpaUpdateApi,
  isValidHttpsCDNPrefix,
  type CPABaselineAdoptResult,
} from './cpaUpdateApi';
import { withSameOriginEdgeAuthAxiosConfig } from '@/utils/edgeAuthCookies';
import { isSafeGuideUrl } from './updateErrorClassifier';

function managerAxiosConfig<T>(config: Parameters<typeof axios.request<T>>[0]) {
  return withSameOriginEdgeAuthAxiosConfig(config.url ?? '', config)!;
}

export type UpdateChannel = 'auto' | 'stable' | 'rc' | 'beta';
export type DeploymentVariant = 'docker-full' | 'docker-slim' | 'native' | 'unknown';
export type DockerImageRole = 'full' | 'slim';

export const MANAGER_SLOT_MAX_UPLOAD_BYTES = 192 * 1024 * 1024;
export const DEFAULT_SLOT_CDN_PRESETS = ['https://ghfast.top/', 'https://gh-proxy.com/'] as const;
export const CPAMP_RELEASES_URL = 'https://github.com/cpamp-hq/cpamp/releases';

export interface DockerImageSpec {
  role: DockerImageRole;
  name: string;
  tag: string;
  digest: string;
  platforms: string[];
}

export interface SlotAsset {
  name: string;
  platform: 'linux/amd64' | 'linux/arm64' | string;
  sha256: string;
  size: number;
  min_base_epoch: number;
  schema_generation: number;
}

export interface SlotDistribution {
  assets: SlotAsset[];
}

export interface SlotPrepareOperation {
  id: string;
  target_version: string;
  phase: 'downloading' | 'verifying' | 'staging' | 'succeeded' | 'failed';
  received_bytes: number;
  total_bytes: number;
  error_code: string;
  error_detail?: string;
}

export type SlotActivationPhase =
  | 'accepted'
  | 'quiescing'
  | 'snapshotting'
  | 'verifying_snapshot'
  | 'activating'
  | 'trial'
  | 'committed'
  | 'rolled_back'
  | 'failed'
  | 'unknown'
  | 'recovery_required';

export interface SlotActivationOperation {
  attempt_id: string;
  source_version?: string;
  target_version: string;
  phase: SlotActivationPhase | string;
  revision: number;
  started_at: string;
  phase_started_at: string;
  updated_at: string;
  finished_at?: string;
  error_code?: string;
  error_message?: string;
  snapshot_duration_ms?: number;
  fence_duration_ms?: number;
  collector_mode?: string;
  collector_retention_ms?: number;
  collector_retention_known?: boolean;
  collector_risk?: '' | 'low' | 'may_exceed_retention' | 'unknown' | string;
  handoff_confirmed?: boolean;
  write_hold_active?: boolean;
}

export interface SelfUpdateStatus {
  supported: boolean;
  state: 'none' | 'trial' | 'committed' | 'rolled_back' | 'recovery_required' | string;
  active_slot: string;
  base_version: string;
  base_epoch?: number;
  running_version?: string;
  rollback_available: boolean;
  rollback_target_version: string;
  rollback_same_schema: boolean;
  rollback_blocked_reason: string;
  staged_slots: string[];
  prepare_operation: SlotPrepareOperation | null;
  last_failure_code: string;
  last_rolled_back_slot: string;
  active_attempt_id?: string;
  last_attempt_id?: string;
  cdn_presets: string[];
  trial_deadline_at?: string;
  capabilities?: string[];
  activation_operation?: SlotActivationOperation | null;
  observation_error?: string;
}

export interface SlotActionAccepted {
  accepted: boolean;
  target_version: string;
  trial_timeout_seconds?: number;
  attempt_id?: string;
  legacy_fallback?: boolean;
  activation_mode?: string;
  phase?: string;
  operation?: SlotActivationOperation;
}

export interface SlotActivateAccepted extends SlotActionAccepted {
  attempt_id: string;
}

export type SlotRollbackAccepted = SlotActionAccepted;

export interface ReleaseInfo {
  schema_version: 2;
  release: { version: string; stage: string; source_commit: string };
  content: { summary: Record<string, string>; notes: Record<string, string> };
  update: {
    breaking: boolean;
    migration_required: boolean;
    minimum_direct_upgrade_version: string | null;
    upgrade_guide_url: string;
  };
  distribution: {
    docker: {
      version_tag: string;
      images: DockerImageSpec[];
    };
    native: { assets: string[] };
    compose?: { filename: string; sha256: string };
    slot?: SlotDistribution;
  };
  compatibility: { minimum_cpa_version: string | null };
  supported_modes?: string[];
  supported_platforms?: Record<string, string[]>;
  pairing?: {
    filename: string;
    source_commit: string;
    fullweb_manifest_sha256: string;
    api_contract_sha256: string;
    compose_sha256: string;
  };
}

export interface UpdateStatus {
  current_version: string;
  source_commit: string;
  deployment_variant?: DeploymentVariant;
  host_platform?: string;
  base_image_version?: string;
  active_slot?: string;
  channel_preference: UpdateChannel;
  channel: string;
  automatic: boolean;
  state:
    | 'unknown_version'
    | 'never_checked'
    | 'up_to_date'
    | 'update_available'
    | 'ahead_of_channel'
    | 'no_candidate';
  last_error_code?: string;
  stale: boolean;
  last_error?: string;
  last_success_at: string;
  target?: ReleaseInfo;
  upgrade_action?: 'direct' | 'migration_guide';
  self_update?: SelfUpdateStatus;
}

export class ManagerSelfUpdateError extends Error {
  constructor(
    readonly code: string,
    readonly messageText: string,
    readonly httpStatus?: number
  ) {
    super(messageText || code);
  }
}

function parseSelfUpdateError(error: unknown): ManagerSelfUpdateError {
  if (error instanceof ManagerSelfUpdateError) return error;
  if (axios.isAxiosError(error)) {
    const status = error.response?.status;
    let data = error.response?.data as
      | { code?: unknown; message?: unknown; error?: unknown }
      | string
      | undefined;
    if (typeof data === 'string') {
      try {
        const parsed = JSON.parse(data) as unknown;
        data =
          parsed && typeof parsed === 'object'
            ? (parsed as { code?: unknown; message?: unknown; error?: unknown })
            : undefined;
      } catch {
        data = undefined;
      }
    }
    const code = typeof data?.code === 'string' && data.code.trim() ? data.code.trim() : '';
    const message =
      typeof data?.message === 'string' && data.message.trim()
        ? data.message.trim()
        : typeof data?.error === 'string' && data.error.trim()
          ? data.error.trim()
          : '';
    if (code) {
      return new ManagerSelfUpdateError(code, message || code, status);
    }
    if (status === 413) {
      return new ManagerSelfUpdateError(
        'archive_too_large',
        'Slot archive exceeds 192 MiB upload limit',
        413
      );
    }
    if (status === 504) {
      return new ManagerSelfUpdateError('gateway_timeout', error.message, status);
    }
    if (status === 502 || status === 503) {
      return new ManagerSelfUpdateError('launcher_unavailable', error.message, status);
    }
    return new ManagerSelfUpdateError('request_failed', error.message, status);
  }
  return new ManagerSelfUpdateError(
    'request_failed',
    error instanceof Error ? error.message : 'Unknown error'
  );
}

export async function managerUpdateRequest<T>(
  base: string,
  key: string,
  suffix = '',
  method = 'GET',
  data?: unknown,
  signal?: AbortSignal
): Promise<T> {
  if (__PANEL_LITE__) throw new Error('Manager API is unavailable in Panel Lite');
  const response = await axios.request<T>(managerAxiosConfig({
    url: `${normalizeUsageServiceBase(base).replace(/\/+$/, '')}/usage-service/updates${suffix}`,
    method,
    data,
    timeout: 30_000,
    signal,
    headers: { Authorization: `Bearer ${key}` },
  }));
  return response.data;
}

export async function fetchManagerUpdateStatus(
  base: string,
  key: string,
  signal?: AbortSignal,
  attemptId?: string
): Promise<UpdateStatus> {
  const trimmedAttemptId = typeof attemptId === 'string' ? attemptId.trim() : '';
  const suffix = trimmedAttemptId
    ? `?attempt_id=${encodeURIComponent(trimmedAttemptId)}`
    : '';
  return managerUpdateRequest<UpdateStatus>(base, key, suffix, 'GET', undefined, signal);
}

export async function prepareManagerSlot(
  base: string,
  key: string,
  input: { version: string; source: 'github' | 'cdn'; cdn_prefix?: string },
  signal?: AbortSignal
): Promise<SelfUpdateStatus> {
  if (__PANEL_LITE__) throw new Error('Manager API is unavailable in Panel Lite');
  try {
    const response = await axios.request<SelfUpdateStatus>(managerAxiosConfig({
      url: `${normalizeUsageServiceBase(base).replace(/\/+$/, '')}/usage-service/updates/slot/prepare`,
      method: 'POST',
      data: input,
      timeout: 900_000,
      signal,
      headers: { Authorization: `Bearer ${key}` },
    }));
    return response.data;
  } catch (error) {
    throw parseSelfUpdateError(error);
  }
}

export async function uploadManagerSlot(
  base: string,
  key: string,
  version: string,
  file: Blob,
  onProgress?: (loaded: number, total: number) => void,
  signal?: AbortSignal
): Promise<SelfUpdateStatus> {
  if (__PANEL_LITE__) throw new Error('Manager API is unavailable in Panel Lite');
  if (!file || file.size <= 0) {
    throw new ManagerSelfUpdateError('invalid_request', 'Slot archive is empty', 400);
  }
  if (file.size > MANAGER_SLOT_MAX_UPLOAD_BYTES) {
    throw new ManagerSelfUpdateError(
      'archive_too_large',
      'Slot archive exceeds 192 MiB upload limit',
      413
    );
  }
  try {
    const response = await axios.request<SelfUpdateStatus>(managerAxiosConfig({
      url: `${normalizeUsageServiceBase(base).replace(/\/+$/, '')}/usage-service/updates/slot/prepare-upload`,
      method: 'PUT',
      params: { version },
      data: file,
      timeout: 900_000,
      signal,
      headers: {
        Authorization: `Bearer ${key}`,
        'Content-Type': 'application/octet-stream',
      },
      onUploadProgress: onProgress
        ? (event) => {
            onProgress(event.loaded ?? 0, event.total ?? file.size ?? 0);
          }
        : undefined,
    }));
    return response.data;
  } catch (error) {
    throw parseSelfUpdateError(error);
  }
}

export function createSlotAttemptId(): string {
  const bytes = new Uint8Array(8);
  if (typeof globalThis.crypto?.getRandomValues === 'function') {
    globalThis.crypto.getRandomValues(bytes);
  } else {
    for (let i = 0; i < bytes.length; i += 1) {
      bytes[i] = Math.floor(Math.random() * 256);
    }
  }
  let hex = '';
  for (let i = 0; i < bytes.length; i += 1) {
    hex += bytes[i].toString(16).padStart(2, '0');
  }
  return `attempt-${hex}`;
}

function isLegacyUnknownFieldRejection(err: ManagerSelfUpdateError): boolean {
  return (
    err.httpStatus === 400 &&
    err.code === 'invalid_request' &&
    err.messageText.toLowerCase().includes('invalid json request body')
  );
}

function requireAcceptedSlotTarget(
  status: number,
  data: Partial<SlotActionAccepted> | undefined,
  operation: string
): string {
  const targetVersion =
    typeof data?.target_version === 'string' ? data.target_version.trim() : '';
  if (status !== 202 || data?.accepted !== true || !targetVersion) {
    throw new ManagerSelfUpdateError(
      'invalid_response',
      `${operation} did not return a valid 202 acceptance response`,
      status
    );
  }
  return targetVersion;
}

export async function activateManagerSlot(
  base: string,
  key: string,
  version: string,
  attemptId?: string,
  signal?: AbortSignal,
  options?: { asyncMode?: boolean }
): Promise<SlotActivateAccepted> {
  if (__PANEL_LITE__) throw new Error('Manager API is unavailable in Panel Lite');
  const url = `${normalizeUsageServiceBase(base).replace(/\/+$/, '')}/usage-service/updates/slot/activate`;
  if (options?.asyncMode === true) {
    const resolvedAttemptId = typeof attemptId === 'string' ? attemptId.trim() : '';
    const asyncAttemptId = resolvedAttemptId || createSlotAttemptId();
    try {
      const response = await axios.request<SlotActivateAccepted>(managerAxiosConfig({
        url,
        method: 'POST',
        data: {
          version,
          attempt_id: asyncAttemptId,
          activation_mode: 'async_v1',
        },
        timeout: 60_000,
        signal,
        headers: { Authorization: `Bearer ${key}` },
      }));
      const data = response.data;
      const targetVersion = requireAcceptedSlotTarget(response.status, data, 'Slot activation');
      const submittedVersion = typeof version === 'string' ? version.trim() : '';
      if (!submittedVersion || targetVersion !== submittedVersion) {
        throw new ManagerSelfUpdateError(
          'invalid_response',
          'Slot activation response target_version did not match submitted version',
          response.status
        );
      }
      const responseAttemptId =
        typeof data?.attempt_id === 'string' ? data.attempt_id.trim() : '';
      if (!responseAttemptId || responseAttemptId !== asyncAttemptId) {
        throw new ManagerSelfUpdateError(
          'invalid_response',
          !responseAttemptId
            ? 'Slot activation response is missing attempt_id'
            : 'Slot activation response attempt_id did not match submitted request',
          response.status
        );
      }
      if (data?.activation_mode !== 'async_v1') {
        throw new ManagerSelfUpdateError(
          'invalid_response',
          'Slot activation response did not confirm async_v1 activation_mode',
          response.status
        );
      }
      const operation = data?.operation;
      if (operation) {
        const operationAttemptId =
          typeof operation.attempt_id === 'string' ? operation.attempt_id.trim() : '';
        const operationTargetVersion =
          typeof operation.target_version === 'string'
            ? operation.target_version.trim()
            : '';
        if (
          operationAttemptId !== asyncAttemptId ||
          operationTargetVersion !== targetVersion
        ) {
          throw new ManagerSelfUpdateError(
            'invalid_response',
            'Slot activation response operation did not match submitted request',
            response.status
          );
        }
      }
      return {
        ...data,
        target_version: targetVersion,
        attempt_id: responseAttemptId,
        activation_mode: 'async_v1',
      };
    } catch (error) {
      throw parseSelfUpdateError(error);
    }
  }
  try {
    const response = await axios.request<SlotActivateAccepted>(managerAxiosConfig({
      url,
      method: 'POST',
      data: attemptId ? { version, attempt_id: attemptId } : { version },
      timeout: 180_000,
      signal,
      headers: { Authorization: `Bearer ${key}` },
    }));
    const data = response.data;
    const targetVersion = requireAcceptedSlotTarget(response.status, data, 'Slot activation');
    const resolvedAttemptId = typeof data?.attempt_id === 'string' ? data.attempt_id.trim() : '';
    if (!resolvedAttemptId || (attemptId && resolvedAttemptId !== attemptId)) {
      throw new ManagerSelfUpdateError(
        'invalid_response',
        !resolvedAttemptId
          ? 'Slot activation response is missing attempt_id'
          : 'Slot activation response attempt_id did not match submitted request',
        response.status
      );
    }
    return {
      ...data,
      target_version: targetVersion,
      attempt_id: resolvedAttemptId,
    };
  } catch (error) {
    const parsed = parseSelfUpdateError(error);
    if (attemptId && isLegacyUnknownFieldRejection(parsed)) {
      try {
        const retry = await axios.request<SlotActivateAccepted>(managerAxiosConfig({
          url,
          method: 'POST',
          data: { version },
          timeout: 180_000,
          signal,
          headers: { Authorization: `Bearer ${key}` },
        }));
        const retryData = retry.data;
        const retryTargetVersion = requireAcceptedSlotTarget(
          retry.status,
          retryData,
          'Slot activation retry'
        );
        const retryAttemptId =
          typeof retryData?.attempt_id === 'string' ? retryData.attempt_id.trim() : '';
        if (!retryAttemptId) {
          throw new ManagerSelfUpdateError(
            'invalid_response',
            'Slot activation response is missing attempt_id',
            retry.status
          );
        }
        return {
          ...retryData,
          target_version: retryTargetVersion,
          attempt_id: retryAttemptId,
          legacy_fallback: true,
        };
      } catch (retryError) {
        throw parseSelfUpdateError(retryError);
      }
    }
    throw parsed;
  }
}

export async function rollbackManagerSlot(
  base: string,
  key: string,
  expectedActiveSlot: string,
  attemptId?: string,
  signal?: AbortSignal
): Promise<SlotRollbackAccepted> {
  if (__PANEL_LITE__) throw new Error('Manager API is unavailable in Panel Lite');
  const url = `${normalizeUsageServiceBase(base).replace(/\/+$/, '')}/usage-service/updates/slot/rollback`;
  try {
    const response = await axios.request<SlotRollbackAccepted>(managerAxiosConfig({
      url,
      method: 'POST',
      data: attemptId
        ? { expected_active_slot: expectedActiveSlot, attempt_id: attemptId }
        : { expected_active_slot: expectedActiveSlot },
      timeout: 180_000,
      signal,
      headers: { Authorization: `Bearer ${key}` },
    }));
    const data = response.data;
    const targetVersion = requireAcceptedSlotTarget(response.status, data, 'Slot rollback');
    const resolvedAttemptId = typeof data?.attempt_id === 'string' ? data.attempt_id.trim() : '';
    if (!resolvedAttemptId || (attemptId && resolvedAttemptId !== attemptId)) {
      throw new ManagerSelfUpdateError(
        'invalid_response',
        !resolvedAttemptId
          ? 'rollback accepted response missing attempt_id'
          : 'rollback accepted response attempt_id did not match submitted request',
        response.status
      );
    }
    return {
      ...data,
      target_version: targetVersion,
      attempt_id: resolvedAttemptId,
    };
  } catch (error) {
    const parsed = parseSelfUpdateError(error);
    if (attemptId && isLegacyUnknownFieldRejection(parsed)) {
      try {
        const retry = await axios.request<SlotRollbackAccepted>(managerAxiosConfig({
          url,
          method: 'POST',
          data: { expected_active_slot: expectedActiveSlot },
          timeout: 180_000,
          signal,
          headers: { Authorization: `Bearer ${key}` },
        }));
        const retryData = retry.data;
        const retryTargetVersion = requireAcceptedSlotTarget(
          retry.status,
          retryData,
          'Slot rollback retry'
        );
        const retryAttemptId =
          typeof retryData?.attempt_id === 'string' ? retryData.attempt_id.trim() : '';
        return {
          ...retryData,
          target_version: retryTargetVersion,
          attempt_id: retryAttemptId,
          legacy_fallback: true,
        };
      } catch (retryError) {
        throw parseSelfUpdateError(retryError);
      }
    }
    throw parsed;
  }
}
export async function deleteManagerStagedSlot(
  base: string,
  key: string,
  version: string,
  signal?: AbortSignal
): Promise<SelfUpdateStatus> {
  if (__PANEL_LITE__) throw new Error('Manager API is unavailable in Panel Lite');
  try {
    const response = await axios.request<SelfUpdateStatus>(managerAxiosConfig({
      url: `${normalizeUsageServiceBase(base).replace(/\/+$/, '')}/usage-service/updates/slot/staged`,
      method: 'DELETE',
      params: { version },
      timeout: 30_000,
      signal,
      headers: { Authorization: `Bearer ${key}` },
    }));
    return response.data;
  } catch (error) {
    throw parseSelfUpdateError(error);
  }
}

export function adoptCPABaseline(
  base: string,
  key: string,
  expectedActiveArtifactId: string,
  signal?: AbortSignal
): Promise<CPABaselineAdoptResult> {
  return cpaUpdateApi.adoptBaseline({ base, key }, expectedActiveArtifactId, signal);
}

export interface OfflineSlotDownloadGuidanceInput {
  info?: ReleaseInfo | null;
  matchedSlotAsset?: SlotAsset | null;
  hostPlatform?: string | null;
  cdnPresets?: ReadonlyArray<string> | null;
  selectedCdnPrefix?: string | null;
}

export interface OfflineSlotDownloadGuidance {
  releasesUrl: string;
  matchedFilename: string;
  matchedPlatform: string;
  matchedSize: number;
  directDownloadUrl: string;
  mirrorDownloadUrl: string;
  mirrorHost: string;
  activeMirrorPrefix: string;
  customPrefixInvalid: boolean;
  expectedPattern: string;
}

export function normalizeHostPlatform(hostPlatform?: string | null): string {
  const trimmed = hostPlatform?.trim().toLowerCase() ?? '';
  if (!trimmed) return '';
  const parts = trimmed.split('/').map((part) => part.trim());
  if (
    parts.length === 2 &&
    (parts[0] === 'linux' || parts[0] === 'darwin' || parts[0] === 'windows')
  ) {
    const os = parts[0];
    const rawArch = parts[1];
    if (rawArch === 'amd64' || rawArch === 'x86_64' || rawArch === 'x64') {
      return `${os}/amd64`;
    }
    if (rawArch === 'arm64' || rawArch === 'aarch64') {
      return `${os}/arm64`;
    }
  }
  return trimmed;
}

export function findMatchedSlotAsset(
  assets: ReadonlyArray<SlotAsset> | undefined,
  hostPlatform?: string | null
): SlotAsset | undefined {
  if (!assets?.length) return undefined;
  const normalizedHostPlatform = normalizeHostPlatform(hostPlatform);
  if (normalizedHostPlatform) {
    return assets.find((asset) => normalizeHostPlatform(asset.platform) === normalizedHostPlatform);
  }
  return assets.find((asset) => asset.platform.trim().toLowerCase().startsWith('linux/'));
}

function hasUnsafeReleaseSegmentChar(value: string): boolean {
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i);
    if (
      code <= 0x20 ||
      code === 0x7f ||
      value[i] === '/' ||
      value[i] === '\\' ||
      value[i] === '?' ||
      value[i] === '#'
    ) {
      return true;
    }
  }
  return false;
}

function extractMirrorHost(prefix: string): string {
  if (!prefix) return '';
  try {
    return new URL(prefix).host;
  } catch {
    return '';
  }
}

function resolveMirrorPrefixSelection(
  selectedCdnPrefix?: string | null,
  cdnPresets?: ReadonlyArray<string> | null
): {
  activeMirrorPrefix: string;
  mirrorHost: string;
  customPrefixInvalid: boolean;
} {
  const selected = selectedCdnPrefix?.trim() ?? '';
  if (selected) {
    if (!isValidHttpsCDNPrefix(selected)) {
      return {
        activeMirrorPrefix: '',
        mirrorHost: '',
        customPrefixInvalid: true,
      };
    }
    const activeMirrorPrefix = `${selected.replace(/\/+$/, '')}/`;
    return {
      activeMirrorPrefix,
      mirrorHost: extractMirrorHost(activeMirrorPrefix),
      customPrefixInvalid: false,
    };
  }
  const candidates =
    cdnPresets && cdnPresets.length > 0 ? cdnPresets : DEFAULT_SLOT_CDN_PRESETS;
  for (const candidate of candidates) {
    const trimmed = typeof candidate === 'string' ? candidate.trim() : '';
    if (trimmed && isValidHttpsCDNPrefix(trimmed)) {
      const activeMirrorPrefix = `${trimmed.replace(/\/+$/, '')}/`;
      return {
        activeMirrorPrefix,
        mirrorHost: extractMirrorHost(activeMirrorPrefix),
        customPrefixInvalid: false,
      };
    }
  }
  return {
    activeMirrorPrefix: '',
    mirrorHost: '',
    customPrefixInvalid: false,
  };
}

export function buildOfflineSlotDownloadGuidance(
  input: OfflineSlotDownloadGuidanceInput
): OfflineSlotDownloadGuidance {
  const normalizedHostPlatform = normalizeHostPlatform(input.hostPlatform);
  const resolvedSlotAsset =
    input.matchedSlotAsset !== undefined
      ? (input.matchedSlotAsset ?? undefined)
      : findMatchedSlotAsset(input.info?.distribution.slot?.assets, normalizedHostPlatform);

  const version = input.info?.release.version?.trim() ?? '';
  const matchedFilename = resolvedSlotAsset?.name?.trim() ?? '';
  const matchedPlatform =
    normalizeHostPlatform(resolvedSlotAsset?.platform) || normalizedHostPlatform || '';
  const matchedSize =
    typeof resolvedSlotAsset?.size === 'number' &&
    Number.isFinite(resolvedSlotAsset.size) &&
    resolvedSlotAsset.size > 0
      ? resolvedSlotAsset.size
      : 0;

  let directDownloadUrl = '';
  if (
    version &&
    matchedFilename &&
    !hasUnsafeReleaseSegmentChar(version) &&
    !hasUnsafeReleaseSegmentChar(matchedFilename)
  ) {
    const candidate = `${CPAMP_RELEASES_URL}/download/${encodeURIComponent(version)}/${encodeURIComponent(matchedFilename)}`;
    if (isSafeGuideUrl(candidate)) {
      directDownloadUrl = candidate;
    }
  }

  const mirrorSelection = resolveMirrorPrefixSelection(
    input.selectedCdnPrefix,
    input.cdnPresets
  );
  const mirrorDownloadUrl =
    directDownloadUrl && mirrorSelection.activeMirrorPrefix
      ? `${mirrorSelection.activeMirrorPrefix}${directDownloadUrl}`
      : '';
  const activeMirrorPrefix = mirrorDownloadUrl ? mirrorSelection.activeMirrorPrefix : '';
  const mirrorHost = mirrorDownloadUrl ? mirrorSelection.mirrorHost : '';

  const expectedPattern =
    normalizedHostPlatform === 'linux/amd64'
      ? 'cpamp-slot_<version>_linux_amd64.tar.gz'
      : normalizedHostPlatform === 'linux/arm64'
        ? 'cpamp-slot_<version>_linux_arm64.tar.gz'
        : !normalizedHostPlatform
          ? 'cpamp-slot_<version>_linux_<arch>.tar.gz'
          : '';

  return {
    releasesUrl: CPAMP_RELEASES_URL,
    matchedFilename,
    matchedPlatform,
    matchedSize,
    directDownloadUrl,
    mirrorDownloadUrl,
    mirrorHost,
    activeMirrorPrefix,
    customPrefixInvalid: mirrorSelection.customPrefixInvalid,
    expectedPattern,
  };
}
