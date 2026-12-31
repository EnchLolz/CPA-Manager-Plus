import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ChangeEvent,
  type ReactNode,
  type RefObject,
  type SetStateAction,
} from 'react';
import { useTranslation } from 'react-i18next';
import {
  authFilesApi,
  type AuthFileFieldsPatch,
  type AuthFileLookupTarget,
  type AuthFilesApiRequestScope,
} from '@/services/api';
import { apiClient, createScopedApiRequestConfig } from '@/services/api/client';
import { useNotificationStore } from '@/stores';
import { useAuthStore } from '@/stores/useAuthStore';
import { getAccountModelExclusionPriority } from '@/features/accounts/model/accountModelRules';
import type { AuthFileItem, AuthFilesResponse } from '@/types';
import { formatFileSize } from '@/utils/format';
import { MAX_AUTH_FILE_SIZE } from '@/utils/constants';
import { downloadBlob } from '@/utils/download';
import { parseTimestampMs } from '@/utils/timestamp';
import { getUsageServiceErrorCode } from '@/services/api/usageService';
import {
  buildAuthJsonFilePayloads,
  isSub2ApiAuthJsonInput,
  type AuthJsonFilePayload,
  type AuthJsonInputType,
} from '@/features/authFiles/sessionAuthConverter';
import { isRuntimeOnlyAuthFile } from '@/features/authFiles/constants';
import {
  getAuthFileNameFromSelectionKey,
  getAuthFilePatchTarget,
  getAuthFileSelectionKey,
  type AuthFilePatchTarget,
} from '@/features/authFiles/model/credentialStatus';
import {
  assertValidAuthFileInventoryResponse,
  assertValidAuthFileLookupList,
  getAuthFileSourceMemberKey,
  hasAuthFileSourceSnapshotCollision,
  lookupAuthFileSourceSnapshot,
  resolveAuthFileMutationSnapshot,
  type AuthFileMutationSnapshotResult,
} from '@/features/authFiles/model/authFileMutationSnapshot';
import {
  clearCodexInspectionDisableOwnership,
  clearCodexInspectionDisableOwnershipForFile,
  getCodexInspectionOwnershipIdentityForFile,
} from '@/features/monitoring/model/codexInspectionOwnership';
import {
  authFileStatusMutationLockSetsOverlap,
  getAuthFileStatusSelectionKey,
  getAuthFileStatusMutationLockKeys,
  readAuthFileStatusPhysicalName,
  readAuthFileStatusRuntimeId,
  resolveAuthFileStatusMutationTarget,
} from '@/utils/authFileStatusMutation';
import {
  buildSwrScopeKey,
  captureSwrWriteToken,
  invalidateSwr,
  readSwrSnapshot,
  trackSwrActivity,
  writeSwrSnapshot,
  type SwrSnapshot,
  type SwrWriteToken,
} from '@/services/cache/swrCache';
import { invalidateAuthInventoryCaches } from '@/services/cache/swrInvalidation';

const AUTH_FILES_SWR_QUERY_KEY = ['auth-files-list'] as const;

export type AuthFilesBatchPatchResult = {
  success: number;
  failed: number;
  failedNames: string[];
};

export type AuthFilesBatchDeleteOptions = {
  title?: string;
  message?: ReactNode;
  confirmText?: string;
};

export type AuthFilesCredentialMutation =
  | {
      kind: 'source-files-changed';
      fileNames: string[];
    }
  | {
      kind: 'credential-refreshed';
      selectionKeys: string[];
    }
  | {
      kind: 'status-changed';
      selectionKeys: string[];
    };

export type UseAuthFilesDataResult = {
  files: AuthFileItem[];
  selectedFiles: Set<string>;
  selectionCount: number;
  loading: boolean;
  /** True only until the first successful list for this connection scope. */
  initialLoading: boolean;
  hasLoaded: boolean;
  error: string;
  uploading: boolean;
  authJsonPasteSaving: boolean;
  deleting: string | null;
  credentialRefreshing: Record<string, boolean>;
  batchStatusUpdating: boolean;
  batchFieldsUpdating: boolean;
  fileInputRef: RefObject<HTMLInputElement | null>;
  loadFiles: (options?: {
    throwOnError?: boolean;
    silent?: boolean;
    force?: boolean;
  }) => Promise<AuthFileItem[] | undefined>;
  handleUploadClick: () => void;
  handleFileChange: (event: ChangeEvent<HTMLInputElement>) => Promise<void>;
  savePastedAuthJson: (
    type: AuthJsonInputType,
    fileName: string,
    jsonText: string
  ) => Promise<string[]>;
  handleDelete: (item: AuthFileItem) => void;
  handleDownload: (name: string) => Promise<void>;
  handleCredentialRefresh: (item: AuthFileItem) => Promise<void>;
  toggleSelect: (key: string) => void;
  selectAllVisible: (visibleFiles: AuthFileItem[]) => void;
  invertVisibleSelection: (visibleFiles: AuthFileItem[]) => void;
  deselectAll: () => void;
  batchDownload: (names: string[]) => Promise<void>;
  batchSetStatus: (targets: AuthFilePatchTarget[], enabled: boolean) => Promise<void>;
  batchPatchFields: (
    targets: AuthFilePatchTarget[],
    fields: AuthFileFieldsPatch
  ) => Promise<AuthFilesBatchPatchResult | null>;
  batchDelete: (targets: AuthFileItem[], options?: AuthFilesBatchDeleteOptions) => void;
  reconcileAuthFileSource: (physicalName: string) => Promise<void>;
};

type AuthFilePreparationFailure = {
  name: string;
  error: string;
};

export type PreparedAuthFileUpload = {
  files: File[];
  failures: AuthFilePreparationFailure[];
  convertedSourceCount: number;
};

type AuthFilePatchTargetGroup = {
  name: string;
  targets: AuthFilePatchTarget[];
};

const CREDENTIAL_REFRESH_POLL_INTERVAL_MS = 1_000;
const CREDENTIAL_REFRESH_POLL_ATTEMPTS = 15;
const CREDENTIAL_REFRESH_CLOCK_SKEW_MS = 5 * 60_000;
const CREDENTIAL_REFRESH_TIMESTAMP_RESOLUTION_MS = 1_000;

const getAuthFileSourceMembers = (files: AuthFileItem[], physicalName: string): AuthFileItem[] =>
  files.filter((file) => readAuthFileStatusPhysicalName(file) === physicalName);

const replaceAuthFileSourceSnapshot = (
  files: AuthFileItem[],
  physicalName: string,
  snapshotFiles: AuthFileItem[]
): AuthFileItem[] => {
  const sourceSnapshot = getAuthFileSourceMembers(snapshotFiles, physicalName);
  const nextFiles: AuthFileItem[] = [];
  let inserted = false;
  files.forEach((file) => {
    if (readAuthFileStatusPhysicalName(file) !== physicalName) {
      nextFiles.push(file);
      return;
    }
    if (!inserted) {
      nextFiles.push(...sourceSnapshot);
      inserted = true;
    }
  });
  if (!inserted) nextFiles.push(...sourceSnapshot);
  return nextFiles;
};

type AuthFileDeleteSnapshot = {
  name: string;
  preferredTarget: AuthFileItem;
  members: AuthFileItem[];
};

type AuthFileDeleteExecutionResult = {
  deleted: number;
  files: string[];
  failed: Array<{ name: string; error: string }>;
};

class AuthFileMutationTargetChangedError extends Error {}

type InFlightAuthFilesLoad = {
  requestID: number;
  generation: number;
  connectionFingerprint: string;
  swrScopeKey: string;
  silent: boolean;
  revision: number;
  promise: Promise<AuthFileItem[] | undefined>;
};

const authFileSourceMembershipMatches = (
  expectedMembers: AuthFileItem[],
  currentMembers: AuthFileItem[]
): boolean => {
  if (expectedMembers.length !== currentMembers.length) return false;
  const expectedKeys = expectedMembers.map(getAuthFileSourceMemberKey).sort();
  const currentKeys = currentMembers.map(getAuthFileSourceMemberKey).sort();
  return expectedKeys.every((key, index) => key === currentKeys[index]);
};

type ConfirmedAuthFileStatusUpdate = {
  expectedFiles: AuthFileItem[];
  disabled: boolean;
  sourceFile: boolean;
};

const applyConfirmedAuthFileStatusUpdate = (
  files: AuthFileItem[],
  update: ConfirmedAuthFileStatusUpdate
): AuthFileItem[] => {
  if (update.expectedFiles.length === 0) return files;

  const confirmedFiles = new Set<AuthFileItem>();
  if (update.sourceFile) {
    const physicalName = readAuthFileStatusPhysicalName(update.expectedFiles[0]);
    const currentMembers = getAuthFileSourceMembers(files, physicalName);
    if (!authFileSourceMembershipMatches(update.expectedFiles, currentMembers)) return files;
    currentMembers.forEach((file) => confirmedFiles.add(file));
  } else {
    update.expectedFiles.forEach((expectedFile) => {
      const resolution = resolveAuthFileStatusMutationTarget(
        files,
        getAuthFilePatchTarget(expectedFile)
      );
      if (resolution.target && resolution.failure === null && resolution.scope === 'credential') {
        confirmedFiles.add(resolution.target);
      }
    });
  }
  if (confirmedFiles.size === 0) return files;
  return files.map((file) =>
    confirmedFiles.has(file) ? { ...file, disabled: update.disabled } : file
  );
};

const buildAuthFileDeleteSnapshots = (
  files: AuthFileItem[],
  preferredTargets: AuthFileItem[]
): AuthFileDeleteSnapshot[] => {
  const snapshots: AuthFileDeleteSnapshot[] = [];
  const seen = new Set<string>();
  preferredTargets.forEach((preferredTarget) => {
    const name = readAuthFileStatusPhysicalName(preferredTarget);
    if (!name || seen.has(name)) return;
    const members = getAuthFileSourceMembers(files, name);
    if (members.length === 0) return;
    seen.add(name);
    snapshots.push({ name, preferredTarget, members });
  });
  return snapshots;
};

const resolveVerifiedAuthFileDeleteSelector = (
  freshFiles: AuthFileItem[],
  snapshot: AuthFileDeleteSnapshot
): string => {
  const freshMembers = getAuthFileSourceMembers(freshFiles, snapshot.name);
  if (!authFileSourceMembershipMatches(snapshot.members, freshMembers)) return '';

  const resolution = resolveAuthFileStatusMutationTarget(
    freshFiles,
    getAuthFilePatchTarget(snapshot.preferredTarget)
  );
  if (!resolution.target || resolution.failure !== null) return '';

  const sourceRows = freshMembers.filter(
    (file) => readAuthFileStatusRuntimeId(file) === snapshot.name
  );
  if (sourceRows.length > 1) return '';
  const deletesPhysicalFile = freshMembers.length > 1;
  const selector = deletesPhysicalFile
    ? snapshot.name
    : readAuthFileStatusRuntimeId(sourceRows[0] ?? resolution.target);
  if (!selector) return '';
  const selectorMatches = freshFiles.filter(
    (file) => readAuthFileStatusRuntimeId(file) === selector
  );
  if (deletesPhysicalFile) {
    return selectorMatches.some((file) => readAuthFileStatusPhysicalName(file) !== snapshot.name)
      ? ''
      : selector;
  }
  if (
    selectorMatches.length !== 1 ||
    readAuthFileStatusPhysicalName(selectorMatches[0]) !== snapshot.name
  ) {
    return '';
  }
  return selector;
};

const verifyPluginSourceDeleteFallback = async (
  snapshot: AuthFileDeleteSnapshot,
  selector: string,
  targetChangedError: string,
  requestScope?: AuthFilesApiRequestScope
): Promise<void> => {
  const response = requestScope ? await authFilesApi.list(requestScope) : await authFilesApi.list();
  const freshFiles = assertValidAuthFileInventoryResponse(response);
  const freshMembers = getAuthFileSourceMembers(freshFiles, snapshot.name);
  const freshSelector = resolveVerifiedAuthFileDeleteSelector(freshFiles, snapshot);
  const physicalSelectorCollides = freshFiles.some(
    (file) =>
      readAuthFileStatusRuntimeId(file) === snapshot.name &&
      readAuthFileStatusPhysicalName(file) !== snapshot.name
  );
  if (freshMembers.length !== 1 || freshSelector !== selector || physicalSelectorCollides) {
    throw new Error(targetChangedError);
  }
};

const deleteVerifiedAuthFileSnapshots = async (
  snapshots: AuthFileDeleteSnapshot[],
  targetChangedError: string,
  unconfirmedError: string,
  requestScope?: AuthFilesApiRequestScope
): Promise<AuthFileDeleteExecutionResult> => {
  const result: AuthFileDeleteExecutionResult = { deleted: 0, files: [], failed: [] };
  for (const snapshot of snapshots) {
    try {
      const response = requestScope
        ? await authFilesApi.list(requestScope)
        : await authFilesApi.list();
      const freshFiles = assertValidAuthFileInventoryResponse(response);
      const selector = resolveVerifiedAuthFileDeleteSelector(freshFiles, snapshot);
      if (!selector) {
        result.failed.push({ name: snapshot.name, error: targetChangedError });
        continue;
      }
      const identityTargets = getAuthFileSourceMembers(freshFiles, snapshot.name).map(
        getAuthFilePatchTarget
      );
      const deletion =
        selector === snapshot.name
          ? requestScope
            ? await authFilesApi.deleteFileByName(
                selector,
                snapshot.name,
                undefined,
                identityTargets,
                requestScope
              )
            : await authFilesApi.deleteFileByName(
                selector,
                snapshot.name,
                undefined,
                identityTargets
              )
          : requestScope
            ? await authFilesApi.deleteFileByName(
                selector,
                snapshot.name,
                () =>
                  verifyPluginSourceDeleteFallback(
                    snapshot,
                    selector,
                    targetChangedError,
                    requestScope
                  ),
                identityTargets,
                requestScope
              )
            : await authFilesApi.deleteFileByName(
                selector,
                snapshot.name,
                () => verifyPluginSourceDeleteFallback(snapshot, selector, targetChangedError),
                identityTargets
              );
      result.deleted += deletion.deleted;
      result.files.push(...deletion.files);
      result.failed.push(...deletion.failed);
      if (deletion.deleted <= 0 && deletion.failed.length === 0) {
        result.failed.push({ name: snapshot.name, error: unconfirmedError });
      }
    } catch (error) {
      result.failed.push({
        name: snapshot.name,
        error: error instanceof Error ? error.message : unconfirmedError,
      });
    }
  }
  return {
    ...result,
    files: Array.from(new Set(result.files)),
  };
};

const readCredentialRefreshTimestamp = (item: AuthFileItem): number =>
  parseTimestampMs(item.lastRefresh ?? item['last_refresh']);

const readCredentialPlanType = (item: AuthFileItem): string => {
  const idToken =
    item.id_token && typeof item.id_token === 'object'
      ? (item.id_token as Record<string, unknown>)
      : null;
  const value =
    item.plan_type ?? item.chatgpt_plan_type ?? idToken?.plan_type ?? idToken?.chatgpt_plan_type;
  return typeof value === 'string' ? value.trim().toLowerCase() : '';
};

const findCredentialRefreshTarget = (
  files: AuthFileItem[],
  target: AuthFileItem
): AuthFileItem | undefined => {
  const snapshot = getAuthFilePatchTarget(target);
  const runtimeResolution = resolveAuthFileStatusMutationTarget(files, snapshot);
  if (
    runtimeResolution.target &&
    runtimeResolution.failure === null &&
    runtimeResolution.scope === 'credential'
  ) {
    return runtimeResolution.target;
  }

  const identityResolution = resolveAuthFileStatusMutationTarget(files, {
    ...snapshot,
    runtimeId: null,
  });
  return identityResolution.target &&
    identityResolution.failure === null &&
    identityResolution.scope === 'credential'
    ? identityResolution.target
    : undefined;
};

const hasCredentialRefreshCompleted = (
  target: AuthFileItem,
  baselineTimestamp: number,
  baselinePlanType: string,
  requestedAtMs: number
): boolean => {
  const currentPlanType = readCredentialPlanType(target);
  if (baselinePlanType && currentPlanType && currentPlanType !== baselinePlanType) {
    return true;
  }

  const currentTimestamp = readCredentialRefreshTimestamp(target);
  if (!Number.isFinite(currentTimestamp)) return false;
  if (Number.isFinite(baselineTimestamp)) return currentTimestamp > baselineTimestamp;
  return currentTimestamp >= requestedAtMs - CREDENTIAL_REFRESH_CLOCK_SKEW_MS;
};

const waitForCredentialRefreshPoll = () =>
  new Promise<void>((resolve) => {
    setTimeout(resolve, CREDENTIAL_REFRESH_POLL_INTERVAL_MS);
  });

const waitForCredentialRefreshTimestampTick = async (
  baselineTimestamp: number
): Promise<number> => {
  const requestedAtMs = Date.now();
  if (
    !Number.isFinite(baselineTimestamp) ||
    Math.floor(baselineTimestamp / CREDENTIAL_REFRESH_TIMESTAMP_RESOLUTION_MS) !==
      Math.floor(requestedAtMs / CREDENTIAL_REFRESH_TIMESTAMP_RESOLUTION_MS)
  ) {
    return requestedAtMs;
  }

  const delayMs = CREDENTIAL_REFRESH_TIMESTAMP_RESOLUTION_MS + 1;
  await new Promise<void>((resolve) => {
    setTimeout(resolve, delayMs);
  });
  return Date.now();
};

const normalizePatchTargetAuthIndex = (
  value: AuthFilePatchTarget['authIndex']
): string | number | null => {
  if (value === undefined || value === null) return null;
  const trimmed = String(value).trim();
  if (!trimmed) return null;
  return typeof value === 'number' ? value : trimmed;
};

const normalizePatchTargetRuntimeId = (value: AuthFilePatchTarget['runtimeId']): string | null => {
  const trimmed = String(value ?? '').trim();
  return trimmed || null;
};

const normalizePatchTargetIdentityValue = (value: string | null | undefined): string | null => {
  const trimmed = String(value ?? '').trim();
  return trimmed || null;
};

const getPatchTargetKey = (target: AuthFilePatchTarget): string => {
  const authIndex = normalizePatchTargetAuthIndex(target.authIndex);
  return `${target.name}\u0000${authIndex === null ? '-' : String(authIndex)}`;
};

const getPatchTargetIdentityKey = (target: AuthFilePatchTarget): string => {
  const runtimeId = normalizePatchTargetRuntimeId(target.runtimeId);
  return runtimeId ? `runtime:${runtimeId}` : `selection:${getAuthFileStatusSelectionKey(target)}`;
};

const getPendingStatusMutationKeys = (
  pending: Map<string, number>,
  generation: number
): Set<string> =>
  new Set(
    [...pending.entries()]
      .filter(([, pendingGeneration]) => pendingGeneration === generation)
      .map(([key]) => key)
  );

const normalizeBatchPatchTargets = (
  targets: AuthFilePatchTarget[],
  getIdentityKey: (target: AuthFilePatchTarget) => string = getPatchTargetKey
): AuthFilePatchTarget[] => {
  const seen = new Set<string>();
  const normalized: AuthFilePatchTarget[] = [];

  targets.forEach((target) => {
    const name = String(target.name ?? '').trim();
    if (!name) return;
    const runtimeId = normalizePatchTargetRuntimeId(target.runtimeId);
    const authIndex = normalizePatchTargetAuthIndex(target.authIndex);
    const provider = normalizePatchTargetIdentityValue(target.provider);
    const accountId = normalizePatchTargetIdentityValue(target.accountId);
    const accountSnapshot = normalizePatchTargetIdentityValue(target.accountSnapshot);
    const normalizedTarget: AuthFilePatchTarget = {
      name,
      ...(runtimeId ? { runtimeId } : {}),
      ...(authIndex === null ? {} : { authIndex }),
      ...(provider ? { provider } : {}),
      ...(accountId ? { accountId } : {}),
      ...(accountSnapshot ? { accountSnapshot } : {}),
    };
    const key = getIdentityKey(normalizedTarget);
    if (seen.has(key)) return;
    seen.add(key);
    normalized.push(normalizedTarget);
  });

  return normalized;
};

const getStatusRequestTarget = (target: AuthFilePatchTarget): AuthFilePatchTarget => ({
  name: target.name,
  ...(target.runtimeId ? { runtimeId: target.runtimeId } : {}),
  ...(target.authIndex === undefined || target.authIndex === null
    ? {}
    : { authIndex: target.authIndex }),
  ...(target.provider ? { provider: target.provider } : {}),
  ...(target.accountId ? { accountId: target.accountId } : {}),
  ...(target.accountSnapshot ? { accountSnapshot: target.accountSnapshot } : {}),
});

const verifyPluginSourceStatusFallback = async (
  snapshotFiles: AuthFileItem[],
  target: AuthFilePatchTarget,
  targetChangedError: string,
  allowSharedSourceMutation: boolean,
  requestScope?: AuthFilesApiRequestScope,
  readFreshMutationSnapshot?: () => Promise<AuthFileItem[]>
): Promise<AuthFilePatchTarget[]> => {
  const physicalName = String(target.name ?? '').trim();
  const runtimeId = String(target.runtimeId ?? '').trim();
  if (!physicalName || !runtimeId || runtimeId === physicalName) {
    throw new AuthFileMutationTargetChangedError(targetChangedError);
  }

  const expectedMembers = getAuthFileSourceMembers(snapshotFiles, physicalName);
  let freshFiles: AuthFileItem[];
  if (readFreshMutationSnapshot) {
    freshFiles = await readFreshMutationSnapshot();
  } else {
    const response =
      typeof authFilesApi.listStrict === 'function'
        ? requestScope
          ? await authFilesApi.listStrict(requestScope)
          : await authFilesApi.listStrict()
        : requestScope
          ? await authFilesApi.list(requestScope)
          : await authFilesApi.list();
    freshFiles = assertValidAuthFileInventoryResponse(response);
  }
  const freshMembers = getAuthFileSourceMembers(freshFiles, physicalName);
  const resolution = resolveAuthFileStatusMutationTarget(freshFiles, target);
  const physicalSelectorCollides = freshFiles.some(
    (file) =>
      readAuthFileStatusRuntimeId(file) === physicalName &&
      readAuthFileStatusPhysicalName(file) !== physicalName
  );
  if (
    !authFileSourceMembershipMatches(expectedMembers, freshMembers) ||
    (expectedMembers.length > 1 && !allowSharedSourceMutation) ||
    !resolution.target ||
    resolution.failure !== null ||
    readAuthFileStatusRuntimeId(resolution.target) !== runtimeId ||
    physicalSelectorCollides
  ) {
    throw new AuthFileMutationTargetChangedError(targetChangedError);
  }
  return freshMembers.map(getAuthFilePatchTarget);
};

const setAuthFileStatusWithVerifiedPluginFallback = (
  snapshotFiles: AuthFileItem[],
  target: AuthFilePatchTarget,
  disabled: boolean,
  targetChangedError: string,
  allowSharedSourceMutation = false,
  requestScope?: AuthFilesApiRequestScope,
  readFreshMutationSnapshot?: () => Promise<AuthFileItem[]>
) => {
  const requestTarget = getStatusRequestTarget(target);
  const physicalName = String(requestTarget.name ?? '').trim();
  const runtimeId = String(requestTarget.runtimeId ?? '').trim();
  if (runtimeId && runtimeId === physicalName) {
    const sourceIdentities = getAuthFileSourceMembers(snapshotFiles, physicalName).map(
      getAuthFilePatchTarget
    );
    return requestScope
      ? authFilesApi.setVerifiedSourceFileStatus(
          requestTarget,
          disabled,
          sourceIdentities,
          requestScope
        )
      : authFilesApi.setVerifiedSourceFileStatus(requestTarget, disabled, sourceIdentities);
  }
  return runtimeId && runtimeId !== physicalName
    ? requestScope
      ? authFilesApi.setStatusWithPluginSourceFallback(
          requestTarget,
          disabled,
          () =>
            verifyPluginSourceStatusFallback(
              snapshotFiles,
              target,
              targetChangedError,
              allowSharedSourceMutation,
              requestScope,
              readFreshMutationSnapshot
            ),
          requestScope
        )
      : authFilesApi.setStatusWithPluginSourceFallback(requestTarget, disabled, () =>
          verifyPluginSourceStatusFallback(
            snapshotFiles,
            target,
            targetChangedError,
            allowSharedSourceMutation,
            undefined,
            readFreshMutationSnapshot
          )
        )
    : requestScope
      ? authFilesApi.setStatusWithPluginSourceFallback(
          requestTarget,
          disabled,
          undefined,
          requestScope
        )
      : authFilesApi.setStatusWithPluginSourceFallback(requestTarget, disabled);
};

const groupBatchPatchTargets = (targets: AuthFilePatchTarget[]): AuthFilePatchTargetGroup[] => {
  const groups = new Map<string, AuthFilePatchTargetGroup>();

  targets.forEach((target) => {
    const group = groups.get(target.name) ?? {
      name: target.name,
      targets: [],
    };
    group.targets.push(target);
    groups.set(target.name, group);
  });

  return Array.from(groups.values());
};

export const buildPastedAuthJsonPayloads = (
  type: AuthJsonInputType,
  fileName: string,
  jsonText: string
): AuthJsonFilePayload[] => buildAuthJsonFilePayloads(type, fileName, jsonText);

const appendUploadFileNameSuffix = (fileName: string, suffix: number) => {
  const baseName = fileName.toLowerCase().endsWith('.json')
    ? fileName.slice(0, -'.json'.length)
    : fileName;
  return `${baseName}-${suffix}.json`;
};

class CredentialExclusionLockedError extends Error {
  readonly fileNames: string[];

  constructor(fileNames: string[]) {
    super(`Credential model exclusions are locked for: ${fileNames.join(', ')}`);
    this.name = 'CredentialExclusionLockedError';
    this.fileNames = fileNames;
  }
}

// Raw JSON import can overwrite a credential without going through the configuration editor,
// so the effective exclusion list has to be resolved exactly like CPA does it.
const CPA_EXCLUSION_KEYS = ['excluded_models', 'excluded-models'] as const;
// `excludedModels` is not a CPA metadata key, but the web client can still patch or delete it.
const CREDENTIAL_EXCLUSION_PATCH_FIELDS = [...CPA_EXCLUSION_KEYS, 'excludedModels'] as const;

// CPA reads `excluded_models` first and only falls back to the legacy `excluded-models` alias when
// the canonical key is absent, so a present-but-empty canonical key really means "no exclusions".
const readCpaExclusionList = (record: Record<string, unknown>): string[] | null => {
  for (const key of CPA_EXCLUSION_KEYS) {
    if (!Object.prototype.hasOwnProperty.call(record, key)) continue;
    const value = record[key];
    if (value === undefined || value === null) continue;
    // CPA only understands a list of model names; anything else cannot be compared safely.
    if (!Array.isArray(value) || value.some((entry) => typeof entry !== 'string')) return null;
  }
  const effectiveKey = CPA_EXCLUSION_KEYS.find((key) =>
    Object.prototype.hasOwnProperty.call(record, key)
  );
  const effective = effectiveKey ? record[effectiveKey] : null;
  if (!Array.isArray(effective)) return [];
  return effective.filter((entry): entry is string => typeof entry === 'string').sort();
};

const buildCredentialIdentityTuple = (record: Record<string, unknown>) => {
  const nested = record.fields;
  const fields = nested && typeof nested === 'object' ? (nested as Record<string, unknown>) : {};
  const pick = (...values: unknown[]) => {
    for (const value of values) {
      if (value === undefined || value === null) continue;
      const text = String(value).trim();
      if (text) return text;
    }
    return '';
  };
  return [
    pick(record.type, record.provider),
    pick(record.auth_index, record.authIndex, fields['auth-index']),
    pick(record.id),
    pick(record.account_id, record.chatgpt_account_id),
    pick(record.email, record.account),
  ].join('|');
};

const buildCredentialExclusionSignature = (value: unknown): string | null => {
  if (Array.isArray(value)) {
    const entries: string[] = [];
    // Positional comparison: reordering records or swapping identities across them changes
    // which account owns which exclusion, so the order must survive.
    for (const record of value) {
      if (!record || typeof record !== 'object' || Array.isArray(record)) return null;
      const fields = record as Record<string, unknown>;
      const exclusions = readCpaExclusionList(fields);
      if (exclusions === null) return null;
      entries.push(`${buildCredentialIdentityTuple(fields)}=${exclusions.join('\u0000')}`);
    }
    return `array:${entries.join('|')}`;
  }
  // A single credential compares only its exclusion list: renaming or re-identifying it does
  // not move any exclusion to another account.
  if (!value || typeof value !== 'object') return null;
  const exclusions = readCpaExclusionList(value as Record<string, unknown>);
  return exclusions === null ? null : `object:${exclusions.join('\u0000')}`;
};

const isWritableAuthFileName = (fileName: string) =>
  fileName.length > 0 && !/[\\/]/.test(fileName) && !fileName.startsWith('.');

const readApiErrorStatus = (error: unknown): number | undefined => {
  if (error === null || typeof error !== 'object' || !('status' in error)) return undefined;
  const status = error.status;
  return typeof status === 'number' ? status : undefined;
};

type StoredAuthFileProbe =
  | { kind: 'found'; text: string }
  | { kind: 'missing' }
  | { kind: 'failed' };

const probeStoredAuthFile = async (
  fileName: string,
  scope: Parameters<typeof authFilesApi.downloadText>[1]
): Promise<StoredAuthFileProbe> => {
  try {
    const text = scope
      ? await authFilesApi.downloadText(fileName, scope)
      : await authFilesApi.downloadText(fileName);
    return { kind: 'found', text };
  } catch (err: unknown) {
    return readApiErrorStatus(err) === 404 ? { kind: 'missing' } : { kind: 'failed' };
  }
};

const matchesStoredCredentialExclusions = (
  text: string,
  incomingValue: unknown,
  incomingSignature: string | null
): boolean => {
  let currentValue: unknown;
  try {
    currentValue = JSON.parse(text) as unknown;
  } catch {
    return false;
  }
  const currentSignature = buildCredentialExclusionSignature(currentValue);
  return (
    Array.isArray(currentValue) === Array.isArray(incomingValue) &&
    currentSignature !== null &&
    incomingSignature !== null &&
    currentSignature === incomingSignature
  );
};

type ExistingAuthFileNames = {
  // Every physical name exactly as reported, so two names differing only by case stay separate.
  exactNames: Set<string>;
  // Case-folded alias index; only used to find candidates, never to pick the probe target.
  byLowerName: Map<string, string[]>;
};

const collectExistingAuthFileNames = async (
  files: AuthFileItem[],
  scope: Parameters<typeof authFilesApi.list>[0]
): Promise<ExistingAuthFileNames | null> => {
  const exactNames = new Set<string>();
  const byLowerName = new Map<string, string[]>();
  const remember = (file: { name?: unknown } | null | undefined) => {
    if (typeof file?.name !== 'string' || !file.name.trim()) return;
    if (exactNames.has(file.name)) return;
    exactNames.add(file.name);
    const variants = byLowerName.get(file.name.toLowerCase());
    if (variants) variants.push(file.name);
    else byLowerName.set(file.name.toLowerCase(), [file.name]);
  };
  files.forEach(remember);
  try {
    const response = scope ? await authFilesApi.list(scope) : await authFilesApi.list();
    assertValidAuthFileInventoryResponse(response).forEach(remember);
    return { exactNames, byLowerName };
  } catch {
    // Without a server list a new file cannot be told apart from an overwrite.
    return null;
  }
};

const readUploadedJsonValue = async (file: File): Promise<unknown> => {
  try {
    return JSON.parse(await file.text()) as unknown;
  } catch {
    return null;
  }
};

const hasAuthFileUploadFailureStatus = (status: string) => {
  const normalizedStatus = status.trim().toLowerCase();
  return (
    normalizedStatus === 'error' || normalizedStatus === 'failed' || normalizedStatus === 'partial'
  );
};

const createUniqueConvertedAuthFiles = (
  payloads: AuthJsonFilePayload[],
  reservedFileNames: Iterable<string>
) => {
  const usedNames = new Set(Array.from(reservedFileNames, (name) => name.toLowerCase()));

  return payloads.map((payload) => {
    let fileName = payload.fileName;
    let suffix = 2;
    while (usedNames.has(fileName.toLowerCase())) {
      fileName = appendUploadFileNameSuffix(payload.fileName, suffix);
      suffix += 1;
    }
    usedNames.add(fileName.toLowerCase());
    return new File([JSON.stringify(payload.authJson)], fileName, { type: 'application/json' });
  });
};

export const prepareAuthFilesForUpload = async (files: File[]): Promise<PreparedAuthFileUpload> => {
  const ordinaryFiles: File[] = [];
  const convertedPayloads: AuthJsonFilePayload[] = [];
  const failures: AuthFilePreparationFailure[] = [];
  let convertedSourceCount = 0;

  for (const file of files) {
    let text: string;
    try {
      text = await file.text();
    } catch (err) {
      failures.push({
        name: file.name,
        error: err instanceof Error ? err.message : 'Failed to read file',
      });
      continue;
    }

    if (!isSub2ApiAuthJsonInput(text, MAX_AUTH_FILE_SIZE)) {
      ordinaryFiles.push(file);
      continue;
    }

    try {
      convertedPayloads.push(
        ...buildAuthJsonFilePayloads(
          'sub2api',
          'codex-account.json',
          text,
          new Date(),
          MAX_AUTH_FILE_SIZE
        )
      );
      convertedSourceCount += 1;
    } catch (err) {
      failures.push({
        name: file.name,
        error: err instanceof Error ? err.message : 'Failed to convert sub2api auth JSON',
      });
    }
  }

  const convertedFiles = createUniqueConvertedAuthFiles(
    convertedPayloads,
    ordinaryFiles.map((file) => file.name)
  );
  return {
    files: [...ordinaryFiles, ...convertedFiles],
    failures,
    convertedSourceCount,
  };
};

type UseAuthFilesDataOptions = {
  connectionFingerprint?: string | null;
  requestScope?: AuthFilesApiRequestScope;
  onCredentialMutation?: (mutation: AuthFilesCredentialMutation) => void;
};

export function useAuthFilesData(options: UseAuthFilesDataOptions = {}): UseAuthFilesDataResult {
  const { t } = useTranslation();
  const { showNotification, showConfirmation } = useNotificationStore();
  const serverVersion = useAuthStore((state) => state.serverVersion);
  const connectionFingerprint = options.connectionFingerprint?.trim() ?? '';
  const requestScope = options.requestScope;
  const onCredentialMutation = options.onCredentialMutation;
  const swrScopeKey = buildSwrScopeKey([
    requestScope?.apiBase,
    requestScope?.managementKey,
    connectionFingerprint,
  ]);

  const [initialSnapshot] = useState<SwrSnapshot<AuthFileItem[]> | null>(() =>
    readSwrSnapshot<AuthFileItem[]>(swrScopeKey, AUTH_FILES_SWR_QUERY_KEY)
  );

  const [files, setFiles] = useState<AuthFileItem[]>(() => initialSnapshot?.data ?? []);
  const [loading, setLoading] = useState(() => !initialSnapshot);
  const [hasLoaded, setHasLoaded] = useState(() => Boolean(initialSnapshot));
  const [error, setError] = useState('');
  const [uploading, setUploading] = useState(false);
  const [authJsonPasteSaving, setAuthJsonPasteSaving] = useState(false);
  const authJsonPasteSavingRef = useRef(false);
  const [deleting, setDeleting] = useState<string | null>(null);
  const [credentialRefreshing, setCredentialRefreshing] = useState<Record<string, boolean>>({});
  const [batchStatusUpdating, setBatchStatusUpdating] = useState(false);
  const [batchFieldsUpdating, setBatchFieldsUpdating] = useState(false);
  const [selectedFiles, setSelectedFiles] = useState<Set<string>>(new Set());

  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const connectionFingerprintRef = useRef(connectionFingerprint);
  const swrScopeKeyRef = useRef(swrScopeKey);
  const hasLoadedRef = useRef(Boolean(initialSnapshot));
  const hydratedMountLoadPendingRef = useRef<{
    generation: number;
    swrScopeKey: string;
  } | null>(null);
  const authFilesOperationGenerationRef = useRef(0);
  const uploadOperationRef = useRef<symbol | null>(null);
  const authJsonPasteOperationRef = useRef<symbol | null>(null);
  const deleteOperationRef = useRef<symbol | null>(null);
  const batchDeleteOperationsRef = useRef<Set<symbol>>(new Set());
  const loadFilesRequestRef = useRef(0);
  const visibleLoadFilesRequestRef = useRef(0);
  const inFlightLoadFilesRef = useRef<InFlightAuthFilesLoad | null>(null);
  const filesRef = useRef<AuthFileItem[]>(initialSnapshot?.data ?? []);
  const filesRevisionRef = useRef(0);
  const batchStatusPendingRef = useRef<number | null>(null);
  const statusMutationPendingRef = useRef<Map<string, number>>(new Map());
  const batchFieldsPendingRef = useRef<number | null>(null);
  const credentialRefreshPendingRef = useRef<Map<string, number>>(new Map());
  const credentialRefreshGenerationRef = useRef(0);
  const selectionCount = selectedFiles.size;
  const setLoadedState = useCallback((loaded: boolean) => {
    hasLoadedRef.current = loaded;
    setHasLoaded(loaded);
  }, []);
  const commitFiles = useCallback((next: SetStateAction<AuthFileItem[]>) => {
    filesRevisionRef.current += 1;
    const nextFiles = typeof next === 'function' ? next(filesRef.current) : next;
    filesRef.current = nextFiles;
    setFiles(nextFiles);
  }, []);
  const syncFilesSnapshot = useCallback(
    (
      nextFiles: AuthFileItem[],
      targetScopeKey: string = swrScopeKeyRef.current,
      syncOptions?: { invalidate?: boolean }
    ) => {
      if (
        hasLoadedRef.current ||
        readSwrSnapshot<AuthFileItem[]>(targetScopeKey, AUTH_FILES_SWR_QUERY_KEY) !== null
      ) {
        writeSwrSnapshot(targetScopeKey, AUTH_FILES_SWR_QUERY_KEY, nextFiles);
      }
      if (syncOptions?.invalidate) {
        invalidateSwr('auth-files-list', targetScopeKey);
      }
    },
    []
  );
  const commitMutationFiles = useCallback(
    (
      next: SetStateAction<AuthFileItem[]>,
      targetScopeKey: string = swrScopeKeyRef.current,
      syncOptions?: { invalidate?: boolean }
    ) => {
      hydratedMountLoadPendingRef.current = null;
      filesRevisionRef.current += 1;
      const nextFiles = typeof next === 'function' ? next(filesRef.current) : next;
      filesRef.current = nextFiles;
      setFiles(nextFiles);
      syncFilesSnapshot(nextFiles, targetScopeKey, syncOptions);
    },
    [syncFilesSnapshot]
  );
  const lookupFiles = useCallback(
    (target: AuthFileLookupTarget) =>
      requestScope ? authFilesApi.lookup(target, requestScope) : authFilesApi.lookup(target),
    [requestScope]
  );
  const listFullInventoryStrict = useCallback(async (): Promise<AuthFilesResponse> => {
    const response =
      typeof authFilesApi.listStrict === 'function'
        ? requestScope
          ? await authFilesApi.listStrict(requestScope)
          : await authFilesApi.listStrict()
        : requestScope
          ? await authFilesApi.list(requestScope)
          : await authFilesApi.list();
    assertValidAuthFileInventoryResponse(response);
    return response;
  }, [requestScope]);

  useLayoutEffect(() => {
    const batchDeleteOperations = batchDeleteOperationsRef.current;
    connectionFingerprintRef.current = connectionFingerprint;
    swrScopeKeyRef.current = swrScopeKey;
    authFilesOperationGenerationRef.current += 1;
    const activeGeneration = authFilesOperationGenerationRef.current;
    loadFilesRequestRef.current += 1;
    visibleLoadFilesRequestRef.current = 0;
    inFlightLoadFilesRef.current = null;
    batchStatusPendingRef.current = null;
    statusMutationPendingRef.current.clear();
    batchFieldsPendingRef.current = null;
    uploadOperationRef.current = null;
    authJsonPasteOperationRef.current = null;
    authJsonPasteSavingRef.current = false;
    deleteOperationRef.current = null;
    batchDeleteOperations.clear();
    const snapshot = readSwrSnapshot<AuthFileItem[]>(swrScopeKey, AUTH_FILES_SWR_QUERY_KEY);
    if (snapshot) {
      commitFiles(snapshot.data);
      setLoadedState(true);
      setLoading(false);
      hydratedMountLoadPendingRef.current = {
        generation: activeGeneration,
        swrScopeKey,
      };
    } else {
      commitFiles([]);
      setLoadedState(false);
      setLoading(true);
      hydratedMountLoadPendingRef.current = null;
    }
    setSelectedFiles(new Set());
    setError('');
    setUploading(false);
    setAuthJsonPasteSaving(false);
    setDeleting(null);
    setBatchStatusUpdating(false);
    setBatchFieldsUpdating(false);

    credentialRefreshGenerationRef.current += 1;
    credentialRefreshPendingRef.current.clear();
    setCredentialRefreshing({});

    return () => {
      authFilesOperationGenerationRef.current += 1;
      loadFilesRequestRef.current += 1;
      visibleLoadFilesRequestRef.current = 0;
      inFlightLoadFilesRef.current = null;
      hydratedMountLoadPendingRef.current = null;
      batchDeleteOperations.clear();
      credentialRefreshGenerationRef.current += 1;
    };
  }, [commitFiles, connectionFingerprint, setLoadedState, swrScopeKey]);

  const clearInspectionOwnershipForFile = useCallback(
    (fileName: string) => {
      if (!connectionFingerprint) return;
      clearCodexInspectionDisableOwnershipForFile(connectionFingerprint, fileName);
    },
    [connectionFingerprint]
  );
  const clearInspectionOwnershipForIdentity = useCallback(
    (file: AuthFileItem) => {
      if (!connectionFingerprint) return;
      clearCodexInspectionDisableOwnership(
        connectionFingerprint,
        getCodexInspectionOwnershipIdentityForFile(file)
      );
    },
    [connectionFingerprint]
  );
  const notifySourceFilesChanged = useCallback(
    (fileNames: string[]) => {
      const normalizedNames = Array.from(
        new Set(fileNames.map((name) => name.trim()).filter(Boolean))
      );
      if (normalizedNames.length > 0) {
        onCredentialMutation?.({ kind: 'source-files-changed', fileNames: normalizedNames });
      }
    },
    [onCredentialMutation]
  );
  const notifyCredentialSelectionChanged = useCallback(
    (kind: 'credential-refreshed' | 'status-changed', selectionKeys: string[]) => {
      const normalizedKeys = Array.from(new Set(selectionKeys.filter((key) => key.length > 0)));
      if (normalizedKeys.length > 0)
        onCredentialMutation?.({ kind, selectionKeys: normalizedKeys });
    },
    [onCredentialMutation]
  );
  const toggleSelect = useCallback((key: string) => {
    setSelectedFiles((prev) => {
      const next = new Set(prev);
      if (next.has(key)) {
        next.delete(key);
      } else {
        next.add(key);
      }
      return next;
    });
  }, []);

  const selectAllVisible = useCallback((visibleFiles: AuthFileItem[]) => {
    const nextSelected = visibleFiles
      .filter((file) => !isRuntimeOnlyAuthFile(file))
      .map(getAuthFileSelectionKey);
    if (nextSelected.length === 0) return;
    setSelectedFiles((prev) => {
      const next = new Set(prev);
      nextSelected.forEach((key) => next.add(key));
      return next;
    });
  }, []);

  const invertVisibleSelection = useCallback((visibleFiles: AuthFileItem[]) => {
    const visibleNames = visibleFiles
      .filter((file) => !isRuntimeOnlyAuthFile(file))
      .map(getAuthFileSelectionKey);
    if (visibleNames.length === 0) return;

    setSelectedFiles((prev) => {
      const next = new Set(prev);
      visibleNames.forEach((key) => {
        if (next.has(key)) {
          next.delete(key);
        } else {
          next.add(key);
        }
      });
      return next;
    });
  }, []);

  const deselectAll = useCallback(() => {
    setSelectedFiles(new Set());
  }, []);

  const applyDeletedFiles = useCallback(
    (names: string[], options?: { invalidate?: boolean }) => {
      const deletedNames = Array.from(new Set(names.map((name) => name.trim()).filter(Boolean)));
      if (deletedNames.length === 0) return;

      const deletedSet = new Set(deletedNames);
      deletedNames.forEach(clearInspectionOwnershipForFile);
      notifySourceFilesChanged(deletedNames);
      commitMutationFiles(
        (prev) => prev.filter((file) => !deletedSet.has(file.name)),
        swrScopeKeyRef.current,
        options
      );
      setSelectedFiles((prev) => {
        if (prev.size === 0) return prev;
        let changed = false;
        const next = new Set<string>();
        prev.forEach((key) => {
          const name = getAuthFileNameFromSelectionKey(key);
          if (deletedSet.has(name)) {
            changed = true;
          } else {
            next.add(key);
          }
        });
        return changed ? next : prev;
      });
    },
    [clearInspectionOwnershipForFile, commitMutationFiles, notifySourceFilesChanged]
  );

  useEffect(() => {
    if (selectedFiles.size === 0) return;
    const existingKeys = new Set(files.map(getAuthFileSelectionKey));
    setSelectedFiles((prev) => {
      let changed = false;
      const next = new Set<string>();
      prev.forEach((key) => {
        if (existingKeys.has(key)) {
          next.add(key);
        } else {
          changed = true;
        }
      });
      return changed ? next : prev;
    });
  }, [files, selectedFiles.size]);

  const loadFiles = useCallback(
    async (options?: {
      throwOnError?: boolean;
      silent?: boolean;
      force?: boolean;
    }): Promise<AuthFileItem[] | undefined> => {
      const requestedSilent = options?.silent === true;
      const throwOnError = options?.throwOnError === true;
      const force = options?.force === true;
      const requestConnectionFingerprint = connectionFingerprint;
      const requestSwrScopeKey = swrScopeKey;
      if (
        connectionFingerprintRef.current !== requestConnectionFingerprint ||
        swrScopeKeyRef.current !== requestSwrScopeKey
      ) {
        if (throwOnError) throw new Error(t('notification.refresh_failed'));
        return;
      }
      const generation = authFilesOperationGenerationRef.current;
      const hasPendingLocalMutation = () =>
        batchStatusPendingRef.current === generation ||
        getPendingStatusMutationKeys(statusMutationPendingRef.current, generation).size > 0 ||
        batchFieldsPendingRef.current === generation ||
        uploadOperationRef.current !== null ||
        authJsonPasteOperationRef.current !== null ||
        deleteOperationRef.current !== null ||
        batchDeleteOperationsRef.current.size > 0;

      const pendingHydratedMountLoad = hydratedMountLoadPendingRef.current;
      const isHydratedMountLoad =
        pendingHydratedMountLoad !== null &&
        pendingHydratedMountLoad.generation === generation &&
        pendingHydratedMountLoad.swrScopeKey === requestSwrScopeKey;
      if (isHydratedMountLoad) {
        hydratedMountLoadPendingRef.current = null;
      }

      let silent = requestedSilent;
      if (isHydratedMountLoad && !force) {
        const snapshot = readSwrSnapshot<AuthFileItem[]>(
          requestSwrScopeKey,
          AUTH_FILES_SWR_QUERY_KEY
        );
        if (snapshot) {
          if (!snapshot.isStale && !throwOnError && !hasPendingLocalMutation()) {
            if (filesRef.current !== snapshot.data) {
              commitFiles(snapshot.data);
            }
            setLoadedState(true);
            setLoading(false);
            setError('');
            return snapshot.data;
          }
          if (snapshot.isStale && !throwOnError) {
            silent = true;
          }
        }
      }

      if (silent && !throwOnError) {
        const inFlight = inFlightLoadFilesRef.current;
        if (
          inFlight &&
          inFlight.generation === generation &&
          inFlight.connectionFingerprint === requestConnectionFingerprint &&
          inFlight.swrScopeKey === requestSwrScopeKey &&
          (!inFlight.silent || inFlight.revision === filesRevisionRef.current)
        ) {
          return inFlight.promise.catch(() => undefined);
        }
        if (hasPendingLocalMutation()) {
          return;
        }
      }

      const requestID = ++loadFilesRequestRef.current;
      const initialRevision = filesRevisionRef.current;
      if (!silent) {
        visibleLoadFilesRequestRef.current = requestID;
        setLoading(true);
        setError('');
      }
      const isCurrentRequest = () =>
        authFilesOperationGenerationRef.current === generation &&
        connectionFingerprintRef.current === requestConnectionFingerprint &&
        swrScopeKeyRef.current === requestSwrScopeKey &&
        loadFilesRequestRef.current === requestID;
      const isCurrentVisibleLoad = () =>
        !silent &&
        authFilesOperationGenerationRef.current === generation &&
        connectionFingerprintRef.current === requestConnectionFingerprint &&
        swrScopeKeyRef.current === requestSwrScopeKey &&
        visibleLoadFilesRequestRef.current === requestID;

      let settled = false;
      const requestPromise = (async (): Promise<AuthFileItem[] | undefined> => {
        try {
          let data: AuthFilesResponse;
          let revision: number;
          let swrWriteToken: SwrWriteToken;
          if (silent) {
            revision = initialRevision;
            swrWriteToken = captureSwrWriteToken(requestSwrScopeKey, AUTH_FILES_SWR_QUERY_KEY);
            data = await trackSwrActivity(
              requestScope ? authFilesApi.list(requestScope) : authFilesApi.list()
            );
            if (
              !isCurrentRequest() ||
              revision !== filesRevisionRef.current ||
              hasPendingLocalMutation()
            ) {
              if (throwOnError) throw new Error(t('notification.refresh_failed'));
              return;
            }
          } else {
            // A list begun before a successful local mutation must not undo its
            // patch. Re-read until the response belongs to the current revision.
            do {
              revision = filesRevisionRef.current;
              swrWriteToken = captureSwrWriteToken(requestSwrScopeKey, AUTH_FILES_SWR_QUERY_KEY);
              data = await trackSwrActivity(
                requestScope ? authFilesApi.list(requestScope) : authFilesApi.list()
              );
            } while (isCurrentRequest() && revision !== filesRevisionRef.current);
            if (!isCurrentRequest()) {
              if (throwOnError) throw new Error(t('notification.refresh_failed'));
              return;
            }
          }
          const nextFiles = assertValidAuthFileInventoryResponse(data);
          commitFiles(nextFiles);
          writeSwrSnapshot(
            requestSwrScopeKey,
            AUTH_FILES_SWR_QUERY_KEY,
            nextFiles,
            swrWriteToken
          );
          setLoadedState(true);
          if (silent) setError('');
          return nextFiles;
        } catch (err: unknown) {
          if (!isCurrentRequest()) {
            if (throwOnError) throw err;
            return;
          }
          const usageServiceCode = getUsageServiceErrorCode(err);
          const errorMessage = usageServiceCode
            ? t(`usage_service_errors.${usageServiceCode}`, {
                defaultValue: t('usage_service_errors.request_failed'),
              })
            : err instanceof Error
              ? err.message
              : t('notification.refresh_failed');
          if (!silent) {
            setError(errorMessage);
          }
          if (throwOnError) {
            throw err instanceof Error ? err : new Error(errorMessage);
          }
        } finally {
          settled = true;
          if (inFlightLoadFilesRef.current?.requestID === requestID) {
            inFlightLoadFilesRef.current = null;
          }
          if (isCurrentVisibleLoad()) setLoading(false);
        }
      })();

      if (!settled && loadFilesRequestRef.current === requestID) {
        inFlightLoadFilesRef.current = {
          requestID,
          generation,
          connectionFingerprint: requestConnectionFingerprint,
          swrScopeKey: requestSwrScopeKey,
          silent,
          revision: initialRevision,
          promise: requestPromise,
        };
      }
      return requestPromise;
    },
    [commitFiles, connectionFingerprint, requestScope, setLoadedState, swrScopeKey, t]
  );

  const handleUploadClick = useCallback(() => {
    fileInputRef.current?.click();
  }, []);

  // Raw JSON paste and file upload bypass the configuration editor, so an unrecognized CPA
  // version must be blocked here before an existing credential's exclusions are overwritten.
  const assertCredentialExclusionsWritable = useCallback(
    async (incoming: { fileName: string; value: unknown }[]) => {
      if (getAccountModelExclusionPriority(serverVersion) !== 'unknown' || incoming.length === 0) {
        return;
      }

      const existingFileNames = await collectExistingAuthFileNames(files, requestScope);

      const changedFileNames: string[] = [];
      const batchSignatures = new Map<string, string | null>();
      const foldedBatchSignatures = new Map<
        string,
        { signature: string | null; confirmedDistinct: boolean }
      >();
      const probeCache = new Map<string, StoredAuthFileProbe>();
      const probeAuthFileOnce = async (probeTarget: string) => {
        const cached = probeCache.get(probeTarget);
        if (cached) return cached;
        const probe = await probeStoredAuthFile(probeTarget, requestScope);
        probeCache.set(probeTarget, probe);
        return probe;
      };

      for (const item of incoming) {
        const fileName = item.fileName.trim();
        const normalizedName = fileName.toLowerCase();
        const incomingSignature = buildCredentialExclusionSignature(item.value);

        // Two entries of one batch writing the same name would race each other.
        if (batchSignatures.has(fileName)) {
          if (batchSignatures.get(fileName) !== incomingSignature) {
            changedFileNames.push(fileName);
          }
          continue;
        }
        batchSignatures.set(fileName, incomingSignature);

        if (!isWritableAuthFileName(fileName)) {
          changedFileNames.push(fileName || item.fileName);
          continue;
        }

        // The exact name is the physical file the upload rewrites, so its own probe decides and a
        // sibling credential never has to match. Case variants only matter while existence is
        // ambiguous, because the backend may resolve them to that same file.
        const exactProbe = await probeAuthFileOnce(fileName);
        let rejected = false;
        let confirmedDistinct = false;
        if (exactProbe.kind === 'failed') {
          rejected = true;
        } else if (exactProbe.kind === 'found') {
          rejected = !matchesStoredCredentialExclusions(
            exactProbe.text,
            item.value,
            incomingSignature
          );
          // A listed exact name whose download succeeded cannot be an alias of another listing.
          confirmedDistinct = !rejected && existingFileNames?.exactNames.has(fileName) === true;
        } else if (existingFileNames === null || existingFileNames.exactNames.has(fileName)) {
          // The listing claims the file exists, so a 404 is an inconsistency, not a new file.
          rejected = true;
        } else {
          // The exact name is free, but a listed case variant may still be the same file on a
          // case-insensitive backend: every variant has to exist with matching exclusions.
          for (const variant of existingFileNames.byLowerName.get(normalizedName) ?? []) {
            if (variant === fileName) continue;
            const variantProbe = await probeAuthFileOnce(variant);
            if (
              variantProbe.kind !== 'found' ||
              !matchesStoredCredentialExclusions(variantProbe.text, item.value, incomingSignature)
            ) {
              rejected = true;
              break;
            }
          }
        }

        // Two names that fold together may be one file, so the batch cannot leave them with
        // different contents unless both were proven to be distinct existing physical files.
        const foldedEntry = foldedBatchSignatures.get(normalizedName);
        if (
          !rejected &&
          foldedEntry !== undefined &&
          foldedEntry.signature !== incomingSignature &&
          !(foldedEntry.confirmedDistinct && confirmedDistinct)
        ) {
          rejected = true;
        }
        if (!rejected) {
          foldedBatchSignatures.set(normalizedName, {
            signature: incomingSignature,
            confirmedDistinct,
          });
        }
        if (rejected) changedFileNames.push(fileName);
      }

      if (changedFileNames.length > 0) {
        throw new CredentialExclusionLockedError(changedFileNames);
      }
    },
    [files, requestScope, serverVersion]
  );

  const handleFileChange = useCallback(
    async (event: ChangeEvent<HTMLInputElement>) => {
      const fileList = event.target.files;
      if (!fileList || fileList.length === 0) return;

      const filesToUpload = Array.from(fileList);
      const validFiles: File[] = [];
      const invalidFiles: string[] = [];
      const oversizedFiles: string[] = [];
      const operationGeneration = authFilesOperationGenerationRef.current;
      const operationSwrScopeKey = swrScopeKey;
      const operationToken = Symbol('auth-file-upload');
      const isCurrentOperation = () =>
        authFilesOperationGenerationRef.current === operationGeneration;

      filesToUpload.forEach((file) => {
        if (!file.name.endsWith('.json')) {
          invalidFiles.push(file.name);
          return;
        }
        if (file.size > MAX_AUTH_FILE_SIZE) {
          oversizedFiles.push(file.name);
          return;
        }
        validFiles.push(file);
      });

      if (invalidFiles.length > 0) {
        showNotification(t('auth_files.upload_error_json'), 'error');
      }
      if (oversizedFiles.length > 0) {
        showNotification(
          t('auth_files.upload_error_size', { maxSize: formatFileSize(MAX_AUTH_FILE_SIZE) }),
          'error'
        );
      }

      if (validFiles.length === 0) {
        event.target.value = '';
        return;
      }

      uploadOperationRef.current = operationToken;
      setUploading(true);
      try {
        const prepared = await prepareAuthFilesForUpload(validFiles);
        if (!isCurrentOperation()) return;
        await assertCredentialExclusionsWritable(
          await Promise.all(
            prepared.files.map(async (file) => ({
              fileName: file.name,
              value: await readUploadedJsonValue(file),
            }))
          )
        );
        // The guard awaits list()/downloadText(), so a connection switch must abort before writing.
        if (!isCurrentOperation()) return;
        const result =
          prepared.files.length > 0
            ? requestScope
              ? await authFilesApi.uploadFiles(prepared.files, requestScope)
              : await authFilesApi.uploadFiles(prepared.files)
            : { status: 'error', uploaded: 0, files: [], failed: [] };
        if (result.uploaded > 0) {
          if (isCurrentOperation()) {
            invalidateAuthInventoryCaches();
          } else {
            invalidateSwr('auth-files-list', operationSwrScopeKey);
          }
        }
        if (!isCurrentOperation()) return;
        const successCount = result.uploaded;
        const failures = [...prepared.failures, ...result.failed];
        const hasFailureStatus = hasAuthFileUploadFailureStatus(result.status);

        if (successCount > 0) {
          hydratedMountLoadPendingRef.current = null;
          result.files.forEach(clearInspectionOwnershipForFile);
          notifySourceFilesChanged(result.files);
          if (!hasFailureStatus || failures.length > 0) {
            const suffix =
              prepared.files.length > 1 ? ` (${successCount}/${prepared.files.length})` : '';
            showNotification(
              `${t('auth_files.upload_success')}${suffix}`,
              failures.length ? 'warning' : 'success'
            );
          }
          await loadFiles({ force: true });
          if (!isCurrentOperation()) return;
        }

        if (failures.length > 0 || hasFailureStatus) {
          const details = failures.map((item) => `${item.name}: ${item.error}`).join('; ');
          showNotification(
            details
              ? `${t('notification.upload_failed')}: ${details}`
              : t('notification.upload_failed'),
            'error'
          );
        }
      } catch (err: unknown) {
        if (!isCurrentOperation()) return;
        const errorMessage =
          err instanceof CredentialExclusionLockedError
            ? t('auth_files.upload_error_exclusions_locked', {
                names: err.fileNames.join(', '),
              })
            : err instanceof Error
              ? err.message
              : 'Unknown error';
        showNotification(`${t('notification.upload_failed')}: ${errorMessage}`, 'error');
      } finally {
        if (uploadOperationRef.current === operationToken) {
          uploadOperationRef.current = null;
          setUploading(false);
        }
        event.target.value = '';
      }
    },
    [
      assertCredentialExclusionsWritable,
      clearInspectionOwnershipForFile,
      loadFiles,
      notifySourceFilesChanged,
      requestScope,
      showNotification,
      swrScopeKey,
      t,
    ]
  );

  const savePastedAuthJson = useCallback(
    async (type: AuthJsonInputType, fileName: string, jsonText: string) => {
      if (authJsonPasteSavingRef.current) {
        throw new Error(t('auth_files.paste_error_save_in_progress'));
      }
      const operationGeneration = authFilesOperationGenerationRef.current;
      const operationSwrScopeKey = swrScopeKey;
      const operationToken = Symbol('auth-json-paste');
      const isCurrentOperation = () =>
        authFilesOperationGenerationRef.current === operationGeneration &&
        authJsonPasteOperationRef.current === operationToken;
      authJsonPasteOperationRef.current = operationToken;
      authJsonPasteSavingRef.current = true;
      setAuthJsonPasteSaving(true);
      try {
        const payloads = buildPastedAuthJsonPayloads(type, fileName.trim(), jsonText);
        const savedFileNames = payloads.map((payload) => payload.fileName);
        try {
          await assertCredentialExclusionsWritable(
            payloads.map((payload) => ({ fileName: payload.fileName, value: payload.authJson }))
          );
        } catch (guardError: unknown) {
          if (guardError instanceof CredentialExclusionLockedError) {
            throw new Error(
              t('auth_files.paste_error_exclusions_locked', {
                names: guardError.fileNames.join(', '),
              })
            );
          }
          throw guardError;
        }
        // The guard awaits list()/downloadText(), so a connection switch must abort before writing.
        if (!isCurrentOperation()) return [];
        if (payloads.length === 1) {
          try {
            if (requestScope) {
              await authFilesApi.saveJsonObject(
                payloads[0].fileName,
                payloads[0].authJson,
                requestScope
              );
            } else {
              await authFilesApi.saveJsonObject(payloads[0].fileName, payloads[0].authJson);
            }
            if (isCurrentOperation()) {
              invalidateAuthInventoryCaches();
            } else {
              invalidateSwr('auth-files-list', operationSwrScopeKey);
            }
            if (!isCurrentOperation()) return savedFileNames;
            clearInspectionOwnershipForFile(payloads[0].fileName);
            notifySourceFilesChanged([payloads[0].fileName]);
          } catch {
            throw new Error(t('notification.save_failed'));
          }
        } else {
          const uploadFiles = createUniqueConvertedAuthFiles(payloads, []);
          let result;
          try {
            result = requestScope
              ? await authFilesApi.uploadFiles(uploadFiles, requestScope)
              : await authFilesApi.uploadFiles(uploadFiles);
          } catch {
            throw new Error(t('notification.save_failed'));
          }
          if (result.uploaded > 0) {
            if (isCurrentOperation()) {
              invalidateAuthInventoryCaches();
            } else {
              invalidateSwr('auth-files-list', operationSwrScopeKey);
            }
          }
          if (!isCurrentOperation()) return savedFileNames;
          result.files.forEach(clearInspectionOwnershipForFile);
          notifySourceFilesChanged(result.files);
          if (
            hasAuthFileUploadFailureStatus(result.status) ||
            result.failed.length > 0 ||
            result.uploaded !== uploadFiles.length
          ) {
            const hasFailureStatus = hasAuthFileUploadFailureStatus(result.status);
            const failedNames = result.failed.map((item) => item.name);
            const unresolvedNames = uploadFiles
              .map((file) => file.name)
              .filter((name) => !result.files.includes(name) && !failedNames.includes(name));
            const affectedNames = [...failedNames, ...unresolvedNames];
            if (result.uploaded > 0) {
              try {
                hydratedMountLoadPendingRef.current = null;
                await loadFiles({ throwOnError: true, force: true });
                if (!isCurrentOperation()) return savedFileNames;
              } catch (reloadError) {
                if (!isCurrentOperation()) return savedFileNames;
                const reloadMessage =
                  reloadError instanceof Error
                    ? reloadError.message
                    : t('notification.refresh_failed');
                showNotification(
                  `${t('notification.refresh_failed')}: ${reloadMessage}`,
                  'warning'
                );
              }
            }
            if (hasFailureStatus && affectedNames.length === 0) {
              throw new Error(t('notification.save_failed'));
            }
            throw new Error(
              t('auth_files.paste_error_partial', {
                uploaded: result.uploaded,
                total: uploadFiles.length,
                names: (affectedNames.length > 0
                  ? affectedNames
                  : uploadFiles.map((file) => file.name)
                ).join(', '),
              })
            );
          }
        }
        const showPasteSuccess = () => {
          if (savedFileNames.length === 1) {
            showNotification(t('auth_files.paste_success', { name: savedFileNames[0] }), 'success');
            return;
          }
          showNotification(
            t('auth_files.paste_success_many', { count: savedFileNames.length }),
            'success'
          );
        };
        try {
          hydratedMountLoadPendingRef.current = null;
          await loadFiles({ throwOnError: true, force: true });
          if (!isCurrentOperation()) return savedFileNames;
        } catch (reloadError) {
          if (!isCurrentOperation()) return savedFileNames;
          const reloadMessage =
            reloadError instanceof Error ? reloadError.message : t('notification.refresh_failed');
          showPasteSuccess();
          showNotification(`${t('notification.refresh_failed')}: ${reloadMessage}`, 'warning');
          return savedFileNames;
        }
        showPasteSuccess();
        return savedFileNames;
      } catch (err) {
        if (!isCurrentOperation()) return [];
        throw new Error(err instanceof Error ? err.message : t('notification.save_failed'));
      } finally {
        if (authJsonPasteOperationRef.current === operationToken) {
          authJsonPasteOperationRef.current = null;
          authJsonPasteSavingRef.current = false;
          setAuthJsonPasteSaving(false);
        }
      }
    },
    [
      assertCredentialExclusionsWritable,
      clearInspectionOwnershipForFile,
      loadFiles,
      notifySourceFilesChanged,
      requestScope,
      showNotification,
      swrScopeKey,
      t,
    ]
  );

  const handleDelete = useCallback(
    (item: AuthFileItem) => {
      const confirmationConnectionFingerprint = connectionFingerprint;
      const confirmationSwrScopeKey = swrScopeKey;
      const confirmationRequestScope = requestScope;
      const confirmationGeneration = authFilesOperationGenerationRef.current;
      const name = readAuthFileStatusPhysicalName(item);
      if (!name) {
        showNotification(t('notification.delete_failed'), 'error');
        return;
      }
      const currentMembers = getAuthFileSourceMembers(files, name);
      const expectedMembers = currentMembers.length > 0 ? currentMembers : [item];
      const deleteSnapshot: AuthFileDeleteSnapshot = {
        name,
        preferredTarget: item,
        members: expectedMembers,
      };
      const sharedFile = expectedMembers.length > 1;
      showConfirmation({
        title: t('auth_files.delete_title', { defaultValue: 'Delete File' }),
        message: sharedFile
          ? t('auth_files.delete_shared_confirm', { name, count: expectedMembers.length })
          : `${t('auth_files.delete_confirm')} "${name}" ?`,
        variant: 'danger',
        confirmText: t('common.next'),
        secondConfirmation: {
          title: t('auth_files.delete_second_title'),
          message: sharedFile
            ? t('auth_files.delete_shared_second_confirm', {
                name,
                count: expectedMembers.length,
              })
            : t('auth_files.delete_second_confirm', { name }),
          variant: 'danger',
          confirmText: t('auth_files.delete_second_action'),
        },
        onConfirm: async () => {
          if (
            authFilesOperationGenerationRef.current !== confirmationGeneration ||
            connectionFingerprintRef.current !== confirmationConnectionFingerprint
          )
            return;
          const operationGeneration = authFilesOperationGenerationRef.current;
          const operationToken = Symbol('auth-file-delete');
          deleteOperationRef.current = operationToken;
          setDeleting(name);
          try {
            const result = await deleteVerifiedAuthFileSnapshots(
              [deleteSnapshot],
              t('auth_files.delete_target_changed'),
              t('notification.delete_failed'),
              confirmationRequestScope
            );
            if ((result.deleted > 0 && result.files.length > 0) || result.failed.length > 0) {
              if (authFilesOperationGenerationRef.current === operationGeneration) {
                invalidateAuthInventoryCaches();
              } else {
                invalidateSwr('auth-files-list', confirmationSwrScopeKey);
              }
            }
            if (authFilesOperationGenerationRef.current !== operationGeneration) return;
            if (result.deleted <= 0 || result.files.length === 0) {
              const failure = result.failed.find((item) => item.name === name) ?? result.failed[0];
              const message = failure?.error
                ? `${t('notification.delete_failed')}: ${failure.error}`
                : t('notification.delete_failed');
              showNotification(message, 'error');
              return;
            }
            showNotification(t('auth_files.delete_success'), 'success');
            applyDeletedFiles(result.files);
          } catch (err: unknown) {
            if (authFilesOperationGenerationRef.current === operationGeneration) {
              invalidateAuthInventoryCaches();
            } else {
              invalidateSwr('auth-files-list', confirmationSwrScopeKey);
            }
            if (authFilesOperationGenerationRef.current !== operationGeneration) return;
            const errorMessage = err instanceof Error ? err.message : '';
            showNotification(`${t('notification.delete_failed')}: ${errorMessage}`, 'error');
          } finally {
            if (deleteOperationRef.current === operationToken) {
              deleteOperationRef.current = null;
              setDeleting(null);
            }
          }
        },
      });
    },
    [
      applyDeletedFiles,
      connectionFingerprint,
      files,
      requestScope,
      showConfirmation,
      showNotification,
      swrScopeKey,
      t,
    ]
  );

  const handleDownload = useCallback(
    async (name: string) => {
      try {
        const scopedRequestConfig = requestScope ? createScopedApiRequestConfig(requestScope) : {};
        const response = await apiClient.getRaw(
          `/auth-files/download?name=${encodeURIComponent(name)}`,
          { ...scopedRequestConfig, responseType: 'blob' }
        );
        const blob = new Blob([response.data]);
        downloadBlob({ filename: name, blob });
        showNotification(t('auth_files.download_success'), 'success');
      } catch (err: unknown) {
        const errorMessage = err instanceof Error ? err.message : '';
        showNotification(`${t('notification.download_failed')}: ${errorMessage}`, 'error');
      }
    },
    [requestScope, showNotification, t]
  );

  const handleCredentialRefresh = useCallback(
    async (item: AuthFileItem) => {
      const operationKey = getAuthFileSelectionKey(item);
      if (!operationKey || credentialRefreshPendingRef.current.has(operationKey)) return;

      const generation = credentialRefreshGenerationRef.current;
      const operationSwrScopeKey = swrScopeKey;
      credentialRefreshPendingRef.current.set(operationKey, generation);
      setCredentialRefreshing((prev) => ({ ...prev, [operationKey]: true }));

      try {
        const physicalName = readAuthFileStatusPhysicalName(item);
        if (!physicalName) {
          throw new AuthFileMutationTargetChangedError(
            t('auth_files.status_mutation_scope_ambiguous', { name: item.name })
          );
        }
        const lookupSourceAndIdentity = (
          expectedFile: AuthFileItem,
          options: {
            allowIdentityOnlyMatch?: boolean;
            listFullInventory?: () => Promise<AuthFilesResponse>;
          } = {}
        ) =>
          resolveAuthFileMutationSnapshot(getAuthFilePatchTarget(expectedFile), lookupFiles, {
            listFullInventory: options.listFullInventory,
            localSourceMembers: getAuthFileSourceMembers(filesRef.current, physicalName),
            hasLocalTarget: true,
            allowIdentityOnlyMatch: options.allowIdentityOnlyMatch === true,
          });
        const preflightRevision = filesRevisionRef.current;
        const preflightSnapshot = await lookupSourceAndIdentity(item, {
          listFullInventory: listFullInventoryStrict,
        });
        if (credentialRefreshGenerationRef.current !== generation) return;
        const currentFiles = preflightSnapshot.files;
        const resolution = resolveAuthFileStatusMutationTarget(
          currentFiles,
          getAuthFilePatchTarget(item)
        );
        if (
          preflightSnapshot.hasCollision ||
          !resolution.target ||
          resolution.failure !== null ||
          resolution.scope !== 'credential'
        ) {
          if (
            preflightSnapshot.confirmedAbsent &&
            preflightSnapshot.canReplaceLocalSource &&
            filesRevisionRef.current === preflightRevision
          ) {
            commitMutationFiles(
              (previousFiles) =>
                replaceAuthFileSourceSnapshot(previousFiles, physicalName, currentFiles),
              operationSwrScopeKey
            );
          }
          throw new AuthFileMutationTargetChangedError(
            t('auth_files.status_mutation_scope_ambiguous', { name: item.name })
          );
        }
        const currentFile = resolution.target;
        const currentTarget = getAuthFilePatchTarget(currentFile);
        const baselineTimestamp = readCredentialRefreshTimestamp(currentFile);
        const baselinePlanType = readCredentialPlanType(currentFile);
        if (
          preflightSnapshot.canReplaceLocalSource &&
          filesRevisionRef.current === preflightRevision
        ) {
          commitMutationFiles(
            (previousFiles) =>
              replaceAuthFileSourceSnapshot(previousFiles, physicalName, currentFiles),
            operationSwrScopeKey
          );
        }

        const requestedAtMs = await waitForCredentialRefreshTimestampTick(baselineTimestamp);
        if (credentialRefreshGenerationRef.current !== generation) return;

        const sourceIdentities = getAuthFileSourceMembers(currentFiles, currentFile.name).map(
          getAuthFilePatchTarget
        );
        if (requestScope) {
          await authFilesApi.requestCredentialRefresh(
            currentTarget,
            sourceIdentities,
            requestScope
          );
        } else {
          await authFilesApi.requestCredentialRefresh(currentTarget, sourceIdentities);
        }
        if (credentialRefreshGenerationRef.current === generation) {
          invalidateAuthInventoryCaches();
        } else {
          invalidateSwr('auth-files-list', operationSwrScopeKey);
        }
        if (credentialRefreshGenerationRef.current !== generation) return;

        const currentRuntimeId = readAuthFileStatusRuntimeId(currentFile);
        const pollAuthIndex = normalizePatchTargetAuthIndex(currentTarget.authIndex);
        const pollTarget =
          pollAuthIndex !== null
            ? { name: physicalName, authIndex: pollAuthIndex }
            : { name: currentRuntimeId || physicalName };
        const pollState: {
          latestSourceSnapshot: { files: AuthFileItem[]; revision: number } | null;
          fullFallbackConsumed: boolean;
        } = {
          latestSourceSnapshot: null,
          fullFallbackConsumed: false,
        };

        const recordLatestSourceSnapshot = (
          observedFiles: AuthFileItem[],
          readRevision: number
        ) => {
          if (filesRevisionRef.current === readRevision) {
            pollState.latestSourceSnapshot = { files: observedFiles, revision: readRevision };
          }
        };

        const consumePollFullInventoryStrict = async (): Promise<AuthFilesResponse> => {
          if (pollState.fullFallbackConsumed) {
            throw new Error('Poll full inventory fallback budget exhausted');
          }
          pollState.fullFallbackConsumed = true;
          return listFullInventoryStrict();
        };
        const getPollFullInventoryFallback = () =>
          pollState.fullFallbackConsumed ? undefined : consumePollFullInventoryStrict;

        const readPollFullListFallback =
          async (): Promise<AuthFileMutationSnapshotResult | null> => {
            const pollFallback = getPollFullInventoryFallback();
            if (!pollFallback) {
              throw new Error('Poll full inventory fallback budget exhausted');
            }
            const fullFiles = assertValidAuthFileInventoryResponse(await pollFallback());
            if (credentialRefreshGenerationRef.current !== generation) return null;
            const hasCollision = hasAuthFileSourceSnapshotCollision(
              fullFiles,
              physicalName,
              currentTarget,
              true
            );
            if (hasCollision) {
              return {
                files: fullFiles,
                source: 'full-fallback',
                usedFullFallback: true,
                hasCollision: true,
                confirmedAbsent: false,
                canReplaceLocalSource: false,
              };
            }
            return {
              files: fullFiles,
              source: 'full-fallback',
              usedFullFallback: true,
              hasCollision: false,
              confirmedAbsent: getAuthFileSourceMembers(fullFiles, physicalName).length === 0,
              canReplaceLocalSource: true,
            };
          };

        for (let attempt = 0; attempt < CREDENTIAL_REFRESH_POLL_ATTEMPTS; attempt += 1) {
          if (attempt > 0) {
            await waitForCredentialRefreshPoll();
          }
          if (credentialRefreshGenerationRef.current !== generation) return;

          try {
            const sourceRead = attempt === CREDENTIAL_REFRESH_POLL_ATTEMPTS - 1;
            let observedFiles: AuthFileItem[];
            let verifiedSnapshot: AuthFileMutationSnapshotResult | null = null;
            let verifiedSnapshotReadRevision: number | null = null;
            if (sourceRead) {
              const readRevision = filesRevisionRef.current;
              verifiedSnapshot = await lookupSourceAndIdentity(currentFile, {
                allowIdentityOnlyMatch: true,
                listFullInventory: getPollFullInventoryFallback(),
              });
              if (credentialRefreshGenerationRef.current !== generation) return;
              if (verifiedSnapshot.hasCollision || !verifiedSnapshot.canReplaceLocalSource) {
                continue;
              }
              observedFiles = verifiedSnapshot.files;
              verifiedSnapshotReadRevision = readRevision;
              recordLatestSourceSnapshot(observedFiles, readRevision);
            } else {
              try {
                observedFiles = assertValidAuthFileLookupList(await lookupFiles(pollTarget));
              } catch (pollError: unknown) {
                if (credentialRefreshGenerationRef.current !== generation) return;
                if (pollState.fullFallbackConsumed) throw pollError;
                const readRevision = filesRevisionRef.current;
                verifiedSnapshot = await readPollFullListFallback();
                if (!verifiedSnapshot) return;
                if (verifiedSnapshot.hasCollision || !verifiedSnapshot.canReplaceLocalSource) {
                  continue;
                }
                observedFiles = verifiedSnapshot.files;
                verifiedSnapshotReadRevision = readRevision;
                recordLatestSourceSnapshot(observedFiles, readRevision);
              }
              if (credentialRefreshGenerationRef.current !== generation) return;
              if (!verifiedSnapshot && observedFiles.length === 0 && !pollState.fullFallbackConsumed) {
                const readRevision = filesRevisionRef.current;
                verifiedSnapshot = await readPollFullListFallback();
                if (!verifiedSnapshot) return;
                if (verifiedSnapshot.hasCollision || !verifiedSnapshot.canReplaceLocalSource) {
                  continue;
                }
                observedFiles = verifiedSnapshot.files;
                verifiedSnapshotReadRevision = readRevision;
                recordLatestSourceSnapshot(observedFiles, readRevision);
              }
              if (
                verifiedSnapshot?.confirmedAbsent &&
                verifiedSnapshotReadRevision !== null &&
                filesRevisionRef.current === verifiedSnapshotReadRevision
              ) {
                break;
              }
            }

            const refreshedTarget = findCredentialRefreshTarget(observedFiles, currentFile);
            if (
              refreshedTarget &&
              hasCredentialRefreshCompleted(
                refreshedTarget,
                baselineTimestamp,
                baselinePlanType,
                requestedAtMs
              )
            ) {
              let finalSnapshot: AuthFileMutationSnapshotResult;
              let finalReadRevision: number;
              if (verifiedSnapshot && verifiedSnapshotReadRevision !== null) {
                finalSnapshot = verifiedSnapshot;
                finalReadRevision = verifiedSnapshotReadRevision;
              } else {
                finalReadRevision = filesRevisionRef.current;
                finalSnapshot = await lookupSourceAndIdentity(currentFile, {
                  allowIdentityOnlyMatch: true,
                  listFullInventory: getPollFullInventoryFallback(),
                });
                if (credentialRefreshGenerationRef.current !== generation) return;
              }

              let didRevisionRetry = false;
              if (filesRevisionRef.current !== finalReadRevision) {
                didRevisionRetry = true;
                finalReadRevision = filesRevisionRef.current;
                try {
                  finalSnapshot = await lookupSourceAndIdentity(currentFile, {
                    allowIdentityOnlyMatch: true,
                    listFullInventory: getPollFullInventoryFallback(),
                  });
                } catch {
                  if (credentialRefreshGenerationRef.current !== generation) return;
                  break;
                }
                if (credentialRefreshGenerationRef.current !== generation) return;
              }

              if (filesRevisionRef.current !== finalReadRevision) {
                break;
              }

              if (finalSnapshot.hasCollision || !finalSnapshot.canReplaceLocalSource) {
                if (didRevisionRetry) break;
                continue;
              }

              const verifiedTarget = findCredentialRefreshTarget(finalSnapshot.files, currentFile);
              if (
                !verifiedTarget ||
                !hasCredentialRefreshCompleted(
                  verifiedTarget,
                  baselineTimestamp,
                  baselinePlanType,
                  requestedAtMs
                )
              ) {
                if (didRevisionRetry) break;
                recordLatestSourceSnapshot(finalSnapshot.files, finalReadRevision);
                continue;
              }

              if (
                credentialRefreshGenerationRef.current !== generation ||
                filesRevisionRef.current !== finalReadRevision
              ) {
                break;
              }

              recordLatestSourceSnapshot(finalSnapshot.files, finalReadRevision);
              notifyCredentialSelectionChanged('credential-refreshed', [
                getAuthFileSelectionKey(currentFile),
                getAuthFileSelectionKey(verifiedTarget),
              ]);
              invalidateAuthInventoryCaches();
              commitMutationFiles(
                (previousFiles) =>
                  replaceAuthFileSourceSnapshot(previousFiles, physicalName, finalSnapshot.files),
                operationSwrScopeKey
              );
              showNotification(
                t('auth_files.credential_refresh_completed', { name: item.name }),
                'success'
              );
              return;
            }
          } catch {
            if (credentialRefreshGenerationRef.current !== generation) return;
            // CPA accepted the refresh request; transient status polling failures can retry.
          }
        }

        if (credentialRefreshGenerationRef.current !== generation) return;
        if (
          pollState.latestSourceSnapshot !== null &&
          filesRevisionRef.current === pollState.latestSourceSnapshot.revision
        ) {
          const snapshotFiles = pollState.latestSourceSnapshot.files;
          invalidateAuthInventoryCaches();
          commitMutationFiles(
            (previousFiles) =>
              replaceAuthFileSourceSnapshot(previousFiles, physicalName, snapshotFiles),
            operationSwrScopeKey,
            { invalidate: true }
          );
        } else {
          invalidateAuthInventoryCaches();
        }
        showNotification(
          t('auth_files.credential_refresh_pending', { name: item.name }),
          'warning'
        );
      } catch (err: unknown) {
        if (credentialRefreshGenerationRef.current !== generation) return;
        const message = err instanceof Error ? err.message : t('common.unknown_error');
        showNotification(
          t('auth_files.credential_refresh_failed', { name: item.name, message }),
          'error'
        );
      } finally {
        if (credentialRefreshPendingRef.current.get(operationKey) === generation) {
          credentialRefreshPendingRef.current.delete(operationKey);
        }
        if (credentialRefreshGenerationRef.current === generation) {
          setCredentialRefreshing((prev) => {
            if (!prev[operationKey]) return prev;
            const next = { ...prev };
            delete next[operationKey];
            return next;
          });
        }
      }
    },
    [
      commitMutationFiles,
      listFullInventoryStrict,
      lookupFiles,
      notifyCredentialSelectionChanged,
      requestScope,
      showNotification,
      swrScopeKey,
      t,
    ]
  );

  const batchSetStatus = useCallback(
    async (targets: AuthFilePatchTarget[], enabled: boolean) => {
      const generation = authFilesOperationGenerationRef.current;
      const operationSwrScopeKey = swrScopeKey;
      const filesRevision = filesRevisionRef.current;
      if (batchStatusPendingRef.current !== null) return;

      const normalizedTargets = normalizeBatchPatchTargets(targets, getPatchTargetIdentityKey);
      if (normalizedTargets.length === 0) return;
      const nextDisabled = !enabled;
      const lockedKeys = new Set<string>();
      normalizedTargets.forEach((target) => {
        getAuthFileStatusMutationLockKeys(filesRef.current, target).forEach((key) =>
          lockedKeys.add(key)
        );
      });
      if (
        authFileStatusMutationLockSetsOverlap(
          lockedKeys,
          getPendingStatusMutationKeys(statusMutationPendingRef.current, generation)
        )
      ) {
        return;
      }
      batchStatusPendingRef.current = generation;
      lockedKeys.forEach((key) => statusMutationPendingRef.current.set(key, generation));
      setBatchStatusUpdating(true);

      try {
        const singleTarget = normalizedTargets.length === 1 ? normalizedTargets[0] : null;
        const readFreshMutationSnapshotResult = singleTarget
          ? async () => {
              const snapshot = await resolveAuthFileMutationSnapshot(singleTarget, lookupFiles, {
                listFullInventory: listFullInventoryStrict,
                localSourceMembers: getAuthFileSourceMembers(filesRef.current, singleTarget.name),
              });
              if (authFilesOperationGenerationRef.current !== generation) {
                throw new AuthFileMutationTargetChangedError(
                  t('auth_files.status_mutation_scope_ambiguous', { name: singleTarget.name })
                );
              }
              return snapshot;
            }
          : undefined;
        const readFreshMutationSnapshot = readFreshMutationSnapshotResult
          ? async () => (await readFreshMutationSnapshotResult()).files
          : undefined;
        let currentFiles: AuthFileItem[];
        let canReplaceSingleTargetSource = false;
        let singleTargetHasCollision = false;
        if (readFreshMutationSnapshotResult) {
          const snapshot = await readFreshMutationSnapshotResult();
          currentFiles = snapshot.files;
          singleTargetHasCollision = snapshot.hasCollision;
          canReplaceSingleTargetSource = snapshot.canReplaceLocalSource && !snapshot.hasCollision;
        } else {
          const response = await listFullInventoryStrict();
          currentFiles = assertValidAuthFileInventoryResponse(response);
        }
        if (authFilesOperationGenerationRef.current !== generation) return;
        if (filesRevisionRef.current === filesRevision) {
          if (singleTarget) {
            if (canReplaceSingleTargetSource) {
              commitMutationFiles(
                (previousFiles) =>
                  replaceAuthFileSourceSnapshot(previousFiles, singleTarget.name, currentFiles),
                operationSwrScopeKey
              );
            }
          } else {
            commitMutationFiles(currentFiles, operationSwrScopeKey);
          }
        }

        type ResolvedStatusEntry = {
          file: AuthFileItem;
          target: AuthFilePatchTarget;
          scope: 'credential' | 'source-file' | 'expanded-child';
          affectedFiles: AuthFileItem[];
        };
        type ExecutableStatusEntry = ResolvedStatusEntry & { selectedCount: number };
        const resolvedEntries: ResolvedStatusEntry[] = [];
        const seenRuntimeIds = new Set<string>();
        let failCount = 0;
        let needsReviewCount = 0;

        normalizedTargets.forEach((target) => {
          const resolution = resolveAuthFileStatusMutationTarget(currentFiles, target);
          const file = resolution.target;
          if (singleTargetHasCollision || resolution.failure === 'ambiguous') {
            needsReviewCount++;
            return;
          }
          if (
            !file ||
            resolution.failure === 'not-found' ||
            resolution.failure === 'runtime-id-changed' ||
            resolution.failure === 'identity-changed'
          ) {
            failCount++;
            return;
          }
          if (resolution.scope === 'ambiguous') {
            needsReviewCount++;
            return;
          }

          const currentTarget = getAuthFilePatchTarget(file);
          const refreshedLockKeys = getAuthFileStatusMutationLockKeys(currentFiles, currentTarget);
          const hasForeignLock = [...refreshedLockKeys].some(
            (key) =>
              statusMutationPendingRef.current.get(key) === generation && !lockedKeys.has(key)
          );
          if (hasForeignLock) {
            failCount++;
            return;
          }
          refreshedLockKeys.forEach((key) => {
            lockedKeys.add(key);
            statusMutationPendingRef.current.set(key, generation);
          });
          const runtimeId = readAuthFileStatusRuntimeId(file);
          if (runtimeId && seenRuntimeIds.has(runtimeId)) return;
          if (runtimeId) seenRuntimeIds.add(runtimeId);
          resolvedEntries.push({
            file,
            target: currentTarget,
            scope: resolution.scope,
            affectedFiles: resolution.scope === 'source-file' ? resolution.affectedFiles : [file],
          });
        });

        const sourceEntriesByFile = new Map<string, ResolvedStatusEntry>();
        resolvedEntries.forEach((entry) => {
          if (entry.scope !== 'source-file') return;
          const fileName = String(entry.file.name ?? '').trim();
          if (!sourceEntriesByFile.has(fileName)) sourceEntriesByFile.set(fileName, entry);
        });
        const resolvedCountByPhysicalFile = new Map<string, number>();
        resolvedEntries.forEach((entry) => {
          const fileName = readAuthFileStatusPhysicalName(entry.file);
          resolvedCountByPhysicalFile.set(
            fileName,
            (resolvedCountByPhysicalFile.get(fileName) ?? 0) + 1
          );
        });
        const executableEntries: ExecutableStatusEntry[] = [];
        const addedSourceFiles = new Set<string>();
        resolvedEntries.forEach((entry) => {
          const fileName = String(entry.file.name ?? '').trim();
          if (entry.scope === 'expanded-child') {
            if (!sourceEntriesByFile.has(fileName)) needsReviewCount++;
            return;
          }
          if (entry.scope === 'source-file') {
            if (addedSourceFiles.has(fileName)) return;
            addedSourceFiles.add(fileName);
          }
          executableEntries.push({
            ...entry,
            selectedCount:
              entry.scope === 'source-file' ? (resolvedCountByPhysicalFile.get(fileName) ?? 1) : 1,
          });
        });

        type StatusExecutionResult = Awaited<
          ReturnType<typeof authFilesApi.setStatusWithPluginSourceFallback>
        >;
        type StatusExecutionOutcome = {
          entry: ExecutableStatusEntry;
          result: PromiseSettledResult<StatusExecutionResult>;
        };
        const entriesByPhysicalFile = new Map<string, ExecutableStatusEntry[]>();
        executableEntries.forEach((entry) => {
          const fileName = readAuthFileStatusPhysicalName(entry.file);
          const group = entriesByPhysicalFile.get(fileName) ?? [];
          group.push(entry);
          entriesByPhysicalFile.set(fileName, group);
        });
        const groupedOutcomes = await Promise.all(
          [...entriesByPhysicalFile.values()].map(async (entries) => {
            const outcomes: StatusExecutionOutcome[] = [];
            const physicalName = entries[0] ? readAuthFileStatusPhysicalName(entries[0].file) : '';
            const allowSharedSourceMutation = authFileSourceMembershipMatches(
              getAuthFileSourceMembers(currentFiles, physicalName),
              entries.map((entry) => entry.file)
            );
            for (let index = 0; index < entries.length; index++) {
              if (authFilesOperationGenerationRef.current !== generation) break;
              const entry = entries[index];
              try {
                const targetChangedError = t('auth_files.status_mutation_scope_ambiguous', {
                  name: entry.file.name,
                });
                const value = await setAuthFileStatusWithVerifiedPluginFallback(
                  currentFiles,
                  entry.target,
                  nextDisabled,
                  targetChangedError,
                  allowSharedSourceMutation,
                  requestScope,
                  readFreshMutationSnapshot
                );
                outcomes.push({ entry, result: { status: 'fulfilled', value } });
                if (authFilesOperationGenerationRef.current !== generation) break;
                if (value.mutationScope === 'source-file') break;
              } catch (reason: unknown) {
                outcomes.push({ entry, result: { status: 'rejected', reason } });
                if (reason instanceof AuthFileMutationTargetChangedError) {
                  entries.slice(index + 1).forEach((remainingEntry) => {
                    outcomes.push({
                      entry: remainingEntry,
                      result: { status: 'rejected', reason },
                    });
                  });
                  break;
                }
              }
            }
            const sourceFileOutcome = outcomes.find(
              ({ entry, result }) =>
                result.status === 'fulfilled' &&
                (entry.scope === 'source-file' || result.value.mutationScope === 'source-file')
            );
            return sourceFileOutcome
              ? [
                  {
                    ...sourceFileOutcome,
                    entry: {
                      ...sourceFileOutcome.entry,
                      selectedCount: entries.reduce(
                        (count, entry) => count + entry.selectedCount,
                        0
                      ),
                    },
                  },
                ]
              : outcomes;
          })
        );
        const results = groupedOutcomes.flat();
        if (authFilesOperationGenerationRef.current !== generation) return;

        let successCount = 0;
        const confirmedUpdates: ConfirmedAuthFileStatusUpdate[] = [];

        results.forEach(({ entry, result }) => {
          if (result.status === 'fulfilled') {
            successCount += entry.selectedCount;
            const sourceFileMutation =
              entry.scope === 'source-file' || result.value.mutationScope === 'source-file';
            const confirmedFiles = sourceFileMutation
              ? currentFiles.filter(
                  (file) =>
                    readAuthFileStatusPhysicalName(file) ===
                    readAuthFileStatusPhysicalName(entry.file)
                )
              : entry.affectedFiles;
            confirmedUpdates.push({
              expectedFiles: confirmedFiles,
              disabled: result.value.disabled,
              sourceFile: sourceFileMutation,
            });
            if (sourceFileMutation) {
              clearInspectionOwnershipForFile(entry.file.name);
            } else {
              clearInspectionOwnershipForIdentity(entry.file);
            }
          } else {
            failCount += entry.selectedCount;
          }
        });

        if (confirmedUpdates.length > 0) {
          invalidateAuthInventoryCaches();
          commitMutationFiles(
            (prev) =>
              confirmedUpdates.reduce(
                (currentFiles, update) => applyConfirmedAuthFileStatusUpdate(currentFiles, update),
                prev
              ),
            operationSwrScopeKey,
            { invalidate: failCount > 0 || needsReviewCount > 0 }
          );
          notifyCredentialSelectionChanged(
            'status-changed',
            confirmedUpdates.flatMap((update) => update.expectedFiles.map(getAuthFileSelectionKey))
          );
        } else if (results.some(({ result }) => result.status === 'rejected')) {
          invalidateAuthInventoryCaches();
        }

        if (needsReviewCount > 0) {
          showNotification(
            t('auth_files.batch_status_needs_review', {
              success: successCount,
              failed: failCount,
              review: needsReviewCount,
            }),
            'warning'
          );
        } else if (failCount === 0) {
          showNotification(
            t('auth_files.batch_status_success', { count: successCount }),
            'success'
          );
        } else {
          showNotification(
            t('auth_files.batch_status_partial', { success: successCount, failed: failCount }),
            'warning'
          );
        }

        // CPA may apply a mutation even when the client loses its response.
        if (singleTarget && results.length > 0) {
          try {
            // Keep status locks through read-back. Other refreshes can still
            // replace files, so discard stale reads and retry at most once.
            for (let attempt = 0; attempt < 2; attempt += 1) {
              const revision = filesRevisionRef.current;
              const localSourceMembers = getAuthFileSourceMembers(
                filesRef.current,
                singleTarget.name
              );
              const snapshot = await lookupAuthFileSourceSnapshot(singleTarget.name, lookupFiles, {
                listFullInventory: listFullInventoryStrict,
                localSourceMembers,
                target: singleTarget,
              });
              if (authFilesOperationGenerationRef.current !== generation) return;
              if (filesRevisionRef.current === revision) {
                if (snapshot.hasCollision || !snapshot.canReplaceLocalSource) {
                  invalidateAuthInventoryCaches();
                  showNotification(
                    `${t('notification.refresh_failed')}: ${t(
                      'auth_files.status_mutation_scope_ambiguous',
                      { name: singleTarget.name }
                    )}`,
                    'warning'
                  );
                  break;
                }
                invalidateAuthInventoryCaches();
                commitMutationFiles(
                  (previousFiles) =>
                    replaceAuthFileSourceSnapshot(previousFiles, singleTarget.name, snapshot.files),
                  operationSwrScopeKey,
                  { invalidate: failCount > 0 || needsReviewCount > 0 }
                );
                break;
              }
              if (attempt === 1) {
                invalidateAuthInventoryCaches();
                showNotification(t('notification.refresh_failed'), 'warning');
              }
            }
          } catch (err: unknown) {
            if (authFilesOperationGenerationRef.current === generation) {
              invalidateAuthInventoryCaches();
            } else {
              invalidateSwr('auth-files-list', operationSwrScopeKey);
            }
            if (authFilesOperationGenerationRef.current !== generation) return;
            const errorMessage =
              err instanceof Error ? err.message : t('notification.refresh_failed');
            showNotification(`${t('notification.refresh_failed')}: ${errorMessage}`, 'warning');
          }
        }

        deselectAll();
      } catch (err: unknown) {
        if (authFilesOperationGenerationRef.current === generation) {
          invalidateAuthInventoryCaches();
        } else {
          invalidateSwr('auth-files-list', operationSwrScopeKey);
        }
        if (authFilesOperationGenerationRef.current !== generation) return;
        const errorMessage = err instanceof Error ? err.message : '';
        showNotification(`${t('notification.update_failed')}: ${errorMessage}`, 'error');
      } finally {
        if (batchStatusPendingRef.current === generation) {
          batchStatusPendingRef.current = null;
        }
        lockedKeys.forEach((key) => {
          if (statusMutationPendingRef.current.get(key) === generation) {
            statusMutationPendingRef.current.delete(key);
          }
        });
        if (authFilesOperationGenerationRef.current === generation) {
          setBatchStatusUpdating(false);
        }
      }
    },
    [
      clearInspectionOwnershipForFile,
      clearInspectionOwnershipForIdentity,
      commitMutationFiles,
      deselectAll,
      listFullInventoryStrict,
      lookupFiles,
      notifyCredentialSelectionChanged,
      requestScope,
      showNotification,
      swrScopeKey,
      t,
    ]
  );

  const batchPatchFields = useCallback(
    async (
      targets: AuthFilePatchTarget[],
      fields: AuthFileFieldsPatch
    ): Promise<AuthFilesBatchPatchResult | null> => {
      const generation = authFilesOperationGenerationRef.current;
      const operationSwrScopeKey = swrScopeKey;
      const filesRevision = filesRevisionRef.current;
      if (batchFieldsPendingRef.current !== null) return null;

      const normalizedTargets = normalizeBatchPatchTargets(targets);
      if (normalizedTargets.length === 0) return null;
      if (Object.keys(fields).length === 0) return null;
      // Same lock as the raw JSON import: an unrecognized version cannot merge exclusions.
      if (
        getAccountModelExclusionPriority(serverVersion) === 'unknown' &&
        CREDENTIAL_EXCLUSION_PATCH_FIELDS.some((field) => field in fields)
      ) {
        showNotification(t('auth_files.patch_error_exclusions_locked'), 'error');
        return null;
      }

      const singleTarget = normalizedTargets.length === 1 ? normalizedTargets[0] : null;

      batchFieldsPendingRef.current = generation;
      setBatchFieldsUpdating(true);

      try {

        let currentFiles: AuthFileItem[];
        let canReplaceSingleTargetSource = false;
        let singleTargetHasCollision = false;
        if (singleTarget) {
          const snapshot = await resolveAuthFileMutationSnapshot(singleTarget, lookupFiles, {
            listFullInventory: listFullInventoryStrict,
            localSourceMembers: getAuthFileSourceMembers(filesRef.current, singleTarget.name),
          });
          currentFiles = snapshot.files;
          singleTargetHasCollision = snapshot.hasCollision;
          canReplaceSingleTargetSource = snapshot.canReplaceLocalSource && !snapshot.hasCollision;
        } else {
          const response = await listFullInventoryStrict();
          currentFiles = assertValidAuthFileInventoryResponse(response);
        }
        if (authFilesOperationGenerationRef.current !== generation) return null;
        if (filesRevisionRef.current === filesRevision) {
          if (singleTarget) {
            if (canReplaceSingleTargetSource) {
              commitMutationFiles(
                (previousFiles) =>
                  replaceAuthFileSourceSnapshot(previousFiles, singleTarget.name, currentFiles),
                operationSwrScopeKey
              );
            }
          } else {
            commitMutationFiles(currentFiles, operationSwrScopeKey);
          }
        }

        let success = 0;
        let failed = 0;
        const failedNames = new Set<string>();
        const resolvedTargets: AuthFilePatchTarget[] = [];
        normalizedTargets.forEach((target) => {
          const resolution = resolveAuthFileStatusMutationTarget(currentFiles, target);
          if (
            singleTargetHasCollision ||
            !resolution.target ||
            resolution.failure !== null ||
            resolution.scope === 'ambiguous'
          ) {
            failed++;
            failedNames.add(target.name);
            return;
          }
          resolvedTargets.push(getAuthFilePatchTarget(resolution.target));
        });

        const executableGroups: Array<
          AuthFilePatchTargetGroup & { sourceIdentities: AuthFilePatchTarget[] }
        > = [];
        groupBatchPatchTargets(resolvedTargets).forEach((group) => {
          const sourceMembers = getAuthFileSourceMembers(currentFiles, group.name);
          const hasStableAuthIndexes = group.targets.every(
            (target) => normalizePatchTargetAuthIndex(target.authIndex) !== null
          );
          if (
            sourceMembers.length === 0 ||
            group.targets.length === 0 ||
            (sourceMembers.length > 1 && !hasStableAuthIndexes) ||
            (sourceMembers.length === 1 && group.targets.length !== 1)
          ) {
            failed += group.targets.length;
            failedNames.add(group.name);
            return;
          }
          executableGroups.push({
            ...group,
            sourceIdentities: sourceMembers.map(getAuthFilePatchTarget),
          });
        });

        const results = await Promise.allSettled(
          executableGroups.map((group) => {
            if (group.sourceIdentities.length === 1) {
              return requestScope
                ? authFilesApi.patchFieldsWithPluginSourceFallback(
                    group.targets[0],
                    fields,
                    group.sourceIdentities,
                    requestScope
                  )
                : authFilesApi.patchFieldsWithPluginSourceFallback(
                    group.targets[0],
                    fields,
                    group.sourceIdentities
                  );
            }
            return requestScope
              ? authFilesApi.patchFieldsForAuthIndexes(
                  group.name,
                  group.targets,
                  group.sourceIdentities,
                  fields,
                  requestScope
                )
              : authFilesApi.patchFieldsForAuthIndexes(
                  group.name,
                  group.targets,
                  group.sourceIdentities,
                  fields
                );
          })
        );
        if (authFilesOperationGenerationRef.current !== generation) return null;

        results.forEach((result, index) => {
          const group = executableGroups[index];
          if (result.status === 'fulfilled') {
            success += group.targets.length;
            return;
          }
          failed += group.targets.length;
          failedNames.add(group.name);
        });

        if (!singleTarget) {
          if (success > 0) {
            invalidateAuthInventoryCaches();
            try {
              hydratedMountLoadPendingRef.current = null;
              await loadFiles({ throwOnError: true, force: true });
              if (authFilesOperationGenerationRef.current !== generation) return null;
            } catch (err: unknown) {
              if (authFilesOperationGenerationRef.current !== generation) return null;
              const errorMessage =
                err instanceof Error ? err.message : t('notification.refresh_failed');
              showNotification(`${t('notification.refresh_failed')}: ${errorMessage}`, 'warning');
            }
          }
        } else if (success > 0) {
          invalidateAuthInventoryCaches();
        }

        if (failed === 0) {
          showNotification(t('auth_files.batch_fields_success', { count: success }), 'success');
        } else {
          showNotification(t('auth_files.batch_fields_partial', { success, failed }), 'warning');
        }

        // CPA may apply a mutation even when the client loses its response.
        if (singleTarget && results.length > 0) {
          try {
            for (let attempt = 0; attempt < 2; attempt += 1) {
              const revision = filesRevisionRef.current;
              const localSourceMembers = getAuthFileSourceMembers(
                filesRef.current,
                singleTarget.name
              );
              const snapshot = await lookupAuthFileSourceSnapshot(singleTarget.name, lookupFiles, {
                listFullInventory: listFullInventoryStrict,
                localSourceMembers,
                target: singleTarget,
              });
              if (authFilesOperationGenerationRef.current !== generation) return null;
              if (filesRevisionRef.current === revision) {
                if (snapshot.hasCollision || !snapshot.canReplaceLocalSource) {
                  invalidateAuthInventoryCaches();
                  showNotification(
                    `${t('notification.refresh_failed')}: ${t(
                      'auth_files.status_mutation_scope_ambiguous',
                      { name: singleTarget.name }
                    )}`,
                    'warning'
                  );
                  break;
                }
                invalidateAuthInventoryCaches();
                commitMutationFiles(
                  (previousFiles) =>
                    replaceAuthFileSourceSnapshot(previousFiles, singleTarget.name, snapshot.files),
                  operationSwrScopeKey,
                  { invalidate: failed > 0 }
                );
                break;
              }
              if (attempt === 1) {
                invalidateAuthInventoryCaches();
                showNotification(t('notification.refresh_failed'), 'warning');
              }
            }
          } catch (err: unknown) {
            if (authFilesOperationGenerationRef.current === generation) {
              invalidateAuthInventoryCaches();
            } else {
              invalidateSwr('auth-files-list', operationSwrScopeKey);
            }
            if (authFilesOperationGenerationRef.current !== generation) return null;
            const errorMessage =
              err instanceof Error ? err.message : t('notification.refresh_failed');
            showNotification(`${t('notification.refresh_failed')}: ${errorMessage}`, 'warning');
          }
        }

        deselectAll();
        return { success, failed, failedNames: Array.from(failedNames) };
      } catch (err: unknown) {
        if (authFilesOperationGenerationRef.current === generation) {
          invalidateAuthInventoryCaches();
        } else {
          invalidateSwr('auth-files-list', operationSwrScopeKey);
        }
        if (authFilesOperationGenerationRef.current !== generation) return null;
        const errorMessage = err instanceof Error ? err.message : t('common.unknown_error');
        showNotification(`${t('notification.update_failed')}: ${errorMessage}`, 'error');
        return {
          success: 0,
          failed: normalizedTargets.length,
          failedNames: Array.from(new Set(normalizedTargets.map((target) => target.name))),
        };
      } finally {
        if (batchFieldsPendingRef.current === generation) {
          batchFieldsPendingRef.current = null;
        }
        if (authFilesOperationGenerationRef.current === generation) {
          setBatchFieldsUpdating(false);
        }
      }
    },
    [
      commitMutationFiles,
      deselectAll,
      listFullInventoryStrict,
      loadFiles,
      lookupFiles,
      requestScope,
      serverVersion,
      showNotification,
      swrScopeKey,
      t,
    ]
  );

  const batchDownload = useCallback(
    async (names: string[]) => {
      const uniqueNames = Array.from(new Set(names));
      if (uniqueNames.length === 0) return;

      let successCount = 0;
      let failCount = 0;

      for (const name of uniqueNames) {
        try {
          const scopedRequestConfig = requestScope
            ? createScopedApiRequestConfig(requestScope)
            : {};
          const response = await apiClient.getRaw(
            `/auth-files/download?name=${encodeURIComponent(name)}`,
            { ...scopedRequestConfig, responseType: 'blob' }
          );
          const blob = new Blob([response.data]);
          downloadBlob({ filename: name, blob });
          successCount++;
        } catch {
          failCount++;
        }
      }

      if (failCount === 0) {
        showNotification(
          t('auth_files.batch_download_success', { count: successCount }),
          'success'
        );
      } else {
        showNotification(
          t('auth_files.batch_download_partial', { success: successCount, failed: failCount }),
          'warning'
        );
      }
    },
    [requestScope, showNotification, t]
  );

  const batchDelete = useCallback(
    (targets: AuthFileItem[], options?: AuthFilesBatchDeleteOptions) => {
      const confirmationConnectionFingerprint = connectionFingerprint;
      const confirmationSwrScopeKey = swrScopeKey;
      const confirmationRequestScope = requestScope;
      const confirmationGeneration = authFilesOperationGenerationRef.current;
      const uniqueNames = Array.from(
        new Set(targets.map(readAuthFileStatusPhysicalName).filter(Boolean))
      );
      if (uniqueNames.length === 0) return;
      const hasPartialSelection = uniqueNames.some((name) => {
        const selectedMembers = targets.filter(
          (file) => readAuthFileStatusPhysicalName(file) === name
        );
        return !authFileSourceMembershipMatches(
          getAuthFileSourceMembers(files, name),
          selectedMembers
        );
      });
      const deleteSnapshots = buildAuthFileDeleteSnapshots(files, targets);
      if (hasPartialSelection || deleteSnapshots.length !== uniqueNames.length) {
        showNotification(
          `${t('notification.delete_failed')}: ${t('auth_files.delete_target_changed')}`,
          'error'
        );
        return;
      }

      showConfirmation({
        title: options?.title ?? t('auth_files.batch_delete_title'),
        message:
          options?.message ?? t('auth_files.batch_delete_confirm', { count: uniqueNames.length }),
        variant: 'danger',
        confirmText: options?.confirmText ?? t('common.next'),
        secondConfirmation: {
          title: t('auth_files.delete_many_second_title'),
          message: t('auth_files.delete_many_second_confirm', {
            count: uniqueNames.length,
            scope: t('auth_files.delete_scope_selected'),
          }),
          variant: 'danger',
          confirmText: t('auth_files.delete_second_action'),
        },
        onConfirm: async () => {
          if (
            authFilesOperationGenerationRef.current !== confirmationGeneration ||
            connectionFingerprintRef.current !== confirmationConnectionFingerprint
          )
            return;
          const operationGeneration = authFilesOperationGenerationRef.current;
          const operationToken = Symbol('batch-delete');
          batchDeleteOperationsRef.current.add(operationToken);
          try {
            const result = await deleteVerifiedAuthFileSnapshots(
              deleteSnapshots,
              t('auth_files.delete_target_changed'),
              t('notification.delete_failed'),
              confirmationRequestScope
            );
            if ((result.deleted > 0 && result.files.length > 0) || result.failed.length > 0) {
              if (authFilesOperationGenerationRef.current === operationGeneration) {
                invalidateAuthInventoryCaches();
              } else {
                invalidateSwr('auth-files-list', confirmationSwrScopeKey);
              }
            }
            if (authFilesOperationGenerationRef.current !== operationGeneration) return;
            applyDeletedFiles(result.files, { invalidate: result.failed.length > 0 });

            if (result.failed.length === 0) {
              showNotification(
                `${t('auth_files.delete_all_success')} (${result.deleted})`,
                'success'
              );
            } else {
              showNotification(
                t('auth_files.delete_filtered_partial', {
                  success: result.deleted,
                  failed: result.failed.length,
                  type: t('auth_files.filter_all'),
                }),
                'warning'
              );
            }
          } catch (err: unknown) {
            if (authFilesOperationGenerationRef.current === operationGeneration) {
              invalidateAuthInventoryCaches();
            } else {
              invalidateSwr('auth-files-list', confirmationSwrScopeKey);
            }
            if (authFilesOperationGenerationRef.current !== operationGeneration) return;
            const errorMessage = err instanceof Error ? err.message : '';
            showNotification(`${t('notification.delete_failed')}: ${errorMessage}`, 'error');
          } finally {
            batchDeleteOperationsRef.current.delete(operationToken);
          }
        },
      });
    },
    [
      applyDeletedFiles,
      connectionFingerprint,
      files,
      requestScope,
      showConfirmation,
      showNotification,
      swrScopeKey,
      t,
    ]
  );

  const reconcileAuthFileSource = useCallback(
    async (physicalName: string): Promise<void> => {
      const trimmedName = physicalName.trim();
      if (!trimmedName) return;

      const generation = authFilesOperationGenerationRef.current;
      const operationSwrScopeKey = swrScopeKey;

      for (let attempt = 0; attempt < 2; attempt += 1) {
        const revision = filesRevisionRef.current;
        const localSourceMembers = getAuthFileSourceMembers(filesRef.current, trimmedName);
        const snapshot = await lookupAuthFileSourceSnapshot(trimmedName, lookupFiles, {
          listFullInventory: listFullInventoryStrict,
          localSourceMembers,
        });
        if (authFilesOperationGenerationRef.current !== generation) return;
        if (filesRevisionRef.current === revision) {
          if (snapshot.hasCollision || !snapshot.canReplaceLocalSource) {
            invalidateAuthInventoryCaches();
            throw new Error(
              t('auth_files.status_mutation_scope_ambiguous', { name: trimmedName })
            );
          }
          invalidateAuthInventoryCaches();
          commitMutationFiles(
            (previousFiles) =>
              replaceAuthFileSourceSnapshot(previousFiles, trimmedName, snapshot.files),
            operationSwrScopeKey
          );
          return;
        }
      }

      if (authFilesOperationGenerationRef.current !== generation) return;
      invalidateAuthInventoryCaches();
      throw new Error(t('notification.refresh_failed'));
    },
    [commitMutationFiles, listFullInventoryStrict, lookupFiles, swrScopeKey, t]
  );

  return {
    files,
    selectedFiles,
    selectionCount,
    loading,
    initialLoading: loading && !hasLoaded,
    hasLoaded,
    error,
    uploading,
    authJsonPasteSaving,
    deleting,
    credentialRefreshing,
    batchStatusUpdating,
    batchFieldsUpdating,
    fileInputRef,
    loadFiles,
    handleUploadClick,
    handleFileChange,
    savePastedAuthJson,
    handleDelete,
    handleDownload,
    handleCredentialRefresh,
    toggleSelect,
    selectAllVisible,
    invertVisibleSelection,
    deselectAll,
    batchDownload,
    batchSetStatus,
    batchPatchFields,
    batchDelete,
    reconcileAuthFileSource,
  };
}
