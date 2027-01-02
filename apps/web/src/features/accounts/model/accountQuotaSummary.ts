import type {
  AntigravityQuotaState,
  AuthFileItem,
  ClaudeQuotaState,
  CodexQuotaState,
  CodexSpendControlLimit,
  GenericQuotaState,
  KimiQuotaState,
  QuotaResetAccuracy,
  XaiBillingSummary,
  XaiQuotaState,
} from '@/types';
import type { AntigravityQuotaValidation } from '@/utils/antigravityErrorLinks';
import {
  isValidQuotaResetAtMs,
  parseQuotaResetLabelMs,
  resolveAbsoluteQuotaReset,
} from '@/utils/quota/formatters';
import type { AccountQuotaSnapshotWindow } from '@/services/api/usageService';
import type { UsageHeaderSnapshot } from '@/services/api/usageService';
import { getAuthFileSelectionKey } from '@/features/authFiles/model/credentialStatus';
import {
  buildObservedCodexQuotaFromHeaderSnapshot,
  getHeaderSnapshotErrorCode,
  getHeaderSnapshotErrorKind,
  getHeaderSnapshotPlanType,
  getHeaderSnapshotTraceId,
  hasUsageHeaderDiagnosticSignal,
} from '@/utils/usageHeaderSnapshots';
import {
  getCredentialScopedQuotaState,
  getScopedGenericQuotaState,
} from '@/utils/quota/credentialScope';
import { isCodexMainQuotaModelScope, isCodexMainQuotaWindow } from '@/utils/quota/codexQuota';
import { resolveAuthFilePlanType, resolveAntigravityPlanType } from '@/utils/plans';
import {
  adjustQuotaResetAtMs,
  isValidGenericQuotaFraction,
  resolveGenericQuotaPlanType,
} from '@/utils/quota/genericQuota';

export type AccountQuotaStatus =
  | 'unknown'
  | 'loading'
  | 'ok'
  | 'low'
  | 'exhausted'
  | 'error'
  | 'disabled';
export type AccountQuotaSource = 'cache' | 'observed-header' | 'none';
export type AccountQuotaSortDirection = 'asc' | 'desc';

export interface AccountQuotaSummary {
  status: AccountQuotaStatus;
  remainingPercent: number | null;
  usedPercent: number | null;
  resetLabel: string;
  resetAtMs: number | null;
  resetAccuracy: QuotaResetAccuracy;
  groupedAvailabilityState?: AccountGroupedQuotaAvailabilityState;
  planType: string | null;
  source: AccountQuotaSource;
  error?: string;
  errorStatus?: number;
  validation?: AntigravityQuotaValidation;
  observedAtMs?: number;
  observedQuotaAtMs?: number;
  fetchedAtMs?: number;
  failedAtMs?: number;
  observedTraceId?: string;
  observedErrorKind?: string;
  observedErrorCode?: string;
  activeLimit?: string | null;
  creditsBalance?: string | null;
  creditsHasCredits?: boolean | null;
  creditsUnlimited?: boolean | null;
  creditsOverageLimitReached?: boolean | null;
  creditsApproxLocalMessages?: number | null;
  creditsApproxCloudMessages?: number | null;
  spendControlReached?: boolean | null;
  spendControlIndividualLimit?: CodexSpendControlLimit | null;
  rateLimitReachedType?: string | null;
  primaryOverSecondaryLimitPercent?: number | null;
}

export interface AccountQuotaStores {
  antigravityQuota: Record<string, AntigravityQuotaState>;
  claudeQuota: Record<string, ClaudeQuotaState>;
  codexQuota: Record<string, CodexQuotaState>;
  kimiQuota: Record<string, KimiQuotaState>;
  xaiQuota: Record<string, XaiQuotaState>;
  genericQuota?: Record<string, GenericQuotaState>;
}

export interface AccountQuotaOverrides {
  codexQuotaBySelectionKey?: Map<string, CodexQuotaState>;
  codexHeaderSnapshotBySelectionKey?: Map<string, UsageHeaderSnapshot>;
  claudeQuotaSnapshotsBySelectionKey?: Map<string, AccountQuotaSnapshotWindow[]>;
  quotaSnapshotsBySelectionKey?: Map<string, AccountQuotaSnapshotWindow[]>;
}

export type AccountGroupedQuotaAvailabilityState = 'available' | 'partial' | 'exhausted';

export interface AccountGroupedQuotaWindowInput {
  groupLabel?: string;
  kind?: string;
  remainingPercent: number | null;
  resetLabel?: string;
  resetAtMs?: number | null;
  resetAccuracy?: QuotaResetAccuracy;
}

export interface AccountGroupedQuotaGroupSummary {
  label: string;
  remainingPercent: number;
  resetLabel: string;
  resetAtMs: number | null;
  resetAccuracy: QuotaResetAccuracy;
  resetKind?: string;
}

export interface AccountGroupedQuotaAvailabilitySummary {
  state: AccountGroupedQuotaAvailabilityState;
  availableGroupCount: number;
  limitedGroupCount: number;
  totalGroupCount: number;
  remainingPercent: number;
  resetLabel: string;
  resetAtMs: number | null;
  resetAccuracy: QuotaResetAccuracy;
  resetKind?: string;
  groups: AccountGroupedQuotaGroupSummary[];
}

const QUOTA_LOW_THRESHOLD = 20;
const CREDENTIAL_REFRESH_FILE_WRITE_SKEW_MS = 5_000;
const SPEND_CONTROL_SNAPSHOT_STALE_AFTER_MS = 15 * 60 * 1000;

export const isSpendControlLimitExpired = (
  limit: CodexSpendControlLimit | null | undefined,
  nowMs = Date.now()
): boolean => {
  const resetAtMs = limit?.resetAtMs;
  return (
    isValidQuotaResetAtMs(resetAtMs) &&
    Number.isFinite(nowMs) &&
    resetAtMs <= nowMs
  );
};

export const isSpendControlSnapshotCurrent = (
  limit: CodexSpendControlLimit | null | undefined,
  fetchedAtMs: number | null | undefined,
  nowMs = Date.now()
): boolean => {
  if (
    !limit ||
    typeof fetchedAtMs !== 'number' ||
    !Number.isFinite(fetchedAtMs) ||
    fetchedAtMs <= 0 ||
    !Number.isFinite(nowMs)
  ) {
    return false;
  }
  return (
    fetchedAtMs >= nowMs - SPEND_CONTROL_SNAPSHOT_STALE_AFTER_MS &&
    !isSpendControlLimitExpired(limit, nowMs)
  );
};

type AccountQuotaObservationFields = Partial<
  Pick<
    AccountQuotaSummary,
    | 'source'
    | 'observedAtMs'
    | 'observedQuotaAtMs'
    | 'fetchedAtMs'
    | 'observedTraceId'
    | 'observedErrorKind'
    | 'observedErrorCode'
    | 'activeLimit'
    | 'creditsBalance'
    | 'creditsHasCredits'
    | 'creditsUnlimited'
    | 'creditsOverageLimitReached'
    | 'creditsApproxLocalMessages'
    | 'creditsApproxCloudMessages'
    | 'spendControlReached'
    | 'spendControlIndividualLimit'
    | 'rateLimitReachedType'
    | 'primaryOverSecondaryLimitPercent'
  >
>;

const clampPercent = (value: number) => Math.max(0, Math.min(100, value));

const readString = (value: unknown): string => {
  if (typeof value === 'string') return value.trim();
  if (typeof value === 'number' && Number.isFinite(value)) return String(value);
  return '';
};

const readTimestampMs = (value: unknown): number | null => {
  if (typeof value === 'number' && Number.isFinite(value)) {
    const timestampMs = value < 1e12 ? value * 1000 : value;
    return isValidQuotaResetAtMs(timestampMs) ? timestampMs : null;
  }
  if (typeof value !== 'string') return null;
  const trimmed = value.trim();
  if (!trimmed) return null;
  const numeric = Number(trimmed);
  if (Number.isFinite(numeric)) {
    const timestampMs = numeric < 1e12 ? numeric * 1000 : numeric;
    return isValidQuotaResetAtMs(timestampMs) ? timestampMs : null;
  }
  const parsed = Date.parse(trimmed);
  return isValidQuotaResetAtMs(parsed) ? parsed : null;
};

export const readAuthFileCreatedAtMs = (file: AuthFileItem): number | null => {
  const candidates = [
    file['createdAtMs'],
    file['created_at_ms'],
    file['createdAt'],
    file['created_at'],
    file['created'],
    file['uploadedAtMs'],
    file['uploaded_at_ms'],
    file['uploadedAt'],
    file['uploaded_at'],
    file['modtime'],
    file.modified,
    file['updatedAt'],
    file['updated_at'],
    file.lastRefresh,
    file['last_refresh'],
  ];
  for (const value of candidates) {
    const timestamp = readTimestampMs(value);
    if (timestamp !== null) return timestamp;
  }
  return null;
};

export const readAuthFileUpdatedAtMs = (file: AuthFileItem): number | null => {
  const timestamps = [
    file['updatedAtMs'],
    file['updated_at_ms'],
    file['updatedAt'],
    file['updated_at'],
    file.modified,
    file['modtime'],
    file.lastRefresh,
    file['last_refresh'],
  ]
    .map(readTimestampMs)
    .filter((value): value is number => value !== null);
  return timestamps.length > 0 ? Math.max(...timestamps) : null;
};

const HEALTHY_VERIFICATION_STATUS_VALUES: Record<string, true> = {
  '': true,
  active: true,
  ok: true,
  healthy: true,
  ready: true,
  valid: true,
};

const isTruthyAuthFileFlag = (value: unknown): boolean =>
  value === true || (typeof value === 'string' && value.trim().toLowerCase() === 'true');

const hasAuthFileRefreshError = (value: unknown): boolean => {
  if (value === null || value === undefined || value === false) return false;
  if (typeof value === 'string') return value.trim().length > 0;
  if (typeof value === 'object') {
    const record = value as Record<string, unknown>;
    return Object.values(record).some((entry) => {
      if (entry === null || entry === undefined || entry === false) return false;
      if (typeof entry === 'string') return entry.trim().length > 0;
      if (typeof entry === 'number') return Number.isFinite(entry) && entry !== 0;
      return true;
    });
  }
  return true;
};

const isAuthFileHealthyForVerificationEvidence = (file: AuthFileItem): boolean => {
  if (isTruthyAuthFileFlag(file.disabled) || isTruthyAuthFileFlag(file.unavailable)) return false;
  if (isTruthyAuthFileFlag(file.requires_sign_in ?? file.requiresSignIn)) return false;
  const recoveryStage = readString(file.recovery_stage ?? file.recoveryStage).toLowerCase();
  if (recoveryStage === 'sign_in_required' || recoveryStage === 'credential_saved') return false;
  if (
    hasAuthFileRefreshError(file.refresh_error) ||
    hasAuthFileRefreshError(file.refreshError)
  ) {
    return false;
  }
  const status = readString(file.status).toLowerCase();
  if (HEALTHY_VERIFICATION_STATUS_VALUES[status] !== true) return false;
  const statusMessage = readString(file.statusMessage ?? file['status_message']).toLowerCase();
  if (HEALTHY_VERIFICATION_STATUS_VALUES[statusMessage] !== true) return false;
  return true;
};

const readAuthFileWriteTimestamps = (file: AuthFileItem): number[] =>
  [
    file['updatedAtMs'],
    file['updated_at_ms'],
    file['updatedAt'],
    file['updated_at'],
    file.modified,
    file['modtime'],
  ]
    .map(readTimestampMs)
    .filter((value): value is number => value !== null);

export const readAuthFileVerifiedAuthAtMs = (file: AuthFileItem): number | null => {
  if (!isAuthFileHealthyForVerificationEvidence(file)) return null;

  const candidates: number[] = [];
  if (isTruthyAuthFileFlag(file.renewal_verified ?? file.renewalVerified)) {
    const renewalVerifiedAtMs = readTimestampMs(
      file.last_renewal_verified_at ?? file.lastRenewalVerifiedAt
    );
    if (renewalVerifiedAtMs !== null) {
      candidates.push(renewalVerifiedAtMs);
    }
  }
  if (isTruthyAuthFileFlag(file.inference_verified ?? file.inferenceVerified)) {
    const inferenceVerifiedAtMs = readTimestampMs(
      file.last_inference_verified_at ?? file.lastInferenceVerifiedAt
    );
    if (inferenceVerifiedAtMs !== null) {
      candidates.push(inferenceVerifiedAtMs);
    }
  }

  return candidates.length > 0 ? Math.max(...candidates) : null;
};

const readRawAuthFileCredentialRefreshAtMs = (file: AuthFileItem): number | null => {
  const refreshTimestamps = [
    file.lastRefresh,
    file['last_refresh'],
    file['lastRefreshedAt'],
    file['last_refreshed_at'],
  ]
    .map(readTimestampMs)
    .filter((value): value is number => value !== null);

  return refreshTimestamps.length > 0 ? Math.max(...refreshTimestamps) : null;
};

export const readAuthFileAdoptedAtMs = (file: AuthFileItem): number | null =>
  readTimestampMs(file.adopted_at ?? file.adoptedAt);

/**
 * Returns true when CPA v8's refresh metadata indicates that the latest `last_refresh`
 * came from a verified automatic upstream renewal rather than an unverified external
 * replacement, independent of transient credential states (disabled, unavailable, cooldown).
 *
 * CPA writes `last_refresh` (RFC3339Nano) and `last_renewal_verified_at` (RFC3339, truncated
 * to whole seconds) from the same `now`, so comparing against the truncated second of
 * `last_refresh` matches same-refresh renewals without admitting a newer second's reauth.
 */
export const hasAuthFileVerifiedAutomaticRefreshProvenance = (file: AuthFileItem): boolean => {
  if (!isTruthyAuthFileFlag(file.renewal_verified ?? file.renewalVerified)) return false;
  const renewalVerifiedAtMs = readTimestampMs(
    file.last_renewal_verified_at ?? file.lastRenewalVerifiedAt
  );
  if (renewalVerifiedAtMs === null) return false;
  const rawRefreshAtMs = readRawAuthFileCredentialRefreshAtMs(file);
  if (rawRefreshAtMs === null) return false;
  const rawRefreshSecondMs = Math.floor(rawRefreshAtMs / 1_000) * 1_000;
  return renewalVerifiedAtMs >= rawRefreshSecondMs;
};

export const isAuthFileVerifiedAutomaticRefresh = (file: AuthFileItem): boolean =>
  isAuthFileHealthyForVerificationEvidence(file) &&
  hasAuthFileVerifiedAutomaticRefreshProvenance(file);

export const readAuthFileCredentialRefreshAtMs = (file: AuthFileItem): number | null => {
  const refreshAtMs = readRawAuthFileCredentialRefreshAtMs(file);
  if (refreshAtMs === null) return null;
  const nearbyFileWriteTimestamps = readAuthFileWriteTimestamps(file).filter(
    (value) =>
      value > refreshAtMs && value - refreshAtMs <= CREDENTIAL_REFRESH_FILE_WRITE_SKEW_MS
  );
  return nearbyFileWriteTimestamps.length > 0
    ? Math.max(...nearbyFileWriteTimestamps)
    : refreshAtMs;
};

const readAuthFileDiskModtimeTimestamps = (file: AuthFileItem): number[] =>
  [file.modified, file['modtime'], file['modified_at'], file['modifiedAt']]
    .map(readTimestampMs)
    .filter((value): value is number => value !== null);

export const readAuthFileUnverifiedAdoptedReplacementAtMs = (file: AuthFileItem): number => {
  const adoptedAtMs = readAuthFileAdoptedAtMs(file);
  if (adoptedAtMs === null) return 0;
  const diskModtimes = readAuthFileDiskModtimeTimestamps(file);
  if (diskModtimes.length === 0) {
    return adoptedAtMs;
  }
  const latestDiskModtimeAtMs = Math.max(...diskModtimes);
  // On an unverified external file replacement, the disk write and runtime adoption
  // occur together (within skew). On a normal CPA restart, unchanged files retain their
  // older disk modtime while boot-time adoption is much newer; a two-sided proximity check
  // prevents both old pre-restart modtimes and unrelated later writes from matching.
  return Math.abs(latestDiskModtimeAtMs - adoptedAtMs) <= CREDENTIAL_REFRESH_FILE_WRITE_SKEW_MS
    ? adoptedAtMs
    : 0;
};

export const readAuthFileAvailabilityRefreshBoundaryAtMs = (file: AuthFileItem): number => {
  // When CPA v8 confirms that the latest `last_refresh` is an automatic upstream token
  // renewal, do not advance the positive availability boundary from `last_refresh` or
  // `adopted_at`. CPA does not persist `AdoptedAt` across restarts and stamps it to `now`
  // on the first post-restart renewal, then preserves it across the second renewal — making
  // `adopted_at` indistinguishable from a replacement on subsequent renewals. Explicit
  // CPAMP reauth/replacement boundaries remain enforced via `credentialAuthenticationBoundaryAtMs`.
  if (isAuthFileVerifiedAutomaticRefresh(file)) {
    return 0;
  }
  return Math.max(
    readAuthFileCredentialRefreshAtMs(file) ?? 0,
    readAuthFileUnverifiedAdoptedReplacementAtMs(file)
  );
};

export const normalizeAccountProvider = (file: AuthFileItem): string => {
  const raw = readString(file.provider) || readString(file.type) || 'unknown';
  const key = raw.toLowerCase().replace(/_/g, '-');
  if (key === 'x-ai' || key === 'grok') return 'xai';
  return key || 'unknown';
};

const readPlanType = (file: AuthFileItem): string | null => {
  return resolveAuthFilePlanType(file);
};

const getQuotaStatusFromRemaining = (remainingPercent: number | null): AccountQuotaStatus => {
  if (remainingPercent === null) return 'unknown';
  if (remainingPercent <= 0) return 'exhausted';
  if (remainingPercent < QUOTA_LOW_THRESHOLD) return 'low';
  return 'ok';
};

const remainingPercentFromUsed = (value: number | null | undefined) =>
  typeof value === 'number' && Number.isFinite(value) ? clampPercent(100 - value) : null;

const hasMeaningfulResetLabel = (value: string): boolean => Boolean(value && value !== '-');

type NormalizedQuotaReset = {
  resetLabel: string;
  resetAtMs: number | null;
  resetAccuracy: QuotaResetAccuracy;
};

const normalizeQuotaReset = ({
  resetLabel,
  resetAtMs,
  resetAccuracy,
}: Pick<
  AccountGroupedQuotaWindowInput,
  'resetLabel' | 'resetAtMs' | 'resetAccuracy'
>): NormalizedQuotaReset => {
  const label = readString(resetLabel);
  if (isValidQuotaResetAtMs(resetAtMs)) {
    return {
      resetLabel: label,
      resetAtMs,
      resetAccuracy: resetAccuracy ?? 'unknown',
    };
  }
  return {
    resetLabel: label,
    resetAtMs: parseQuotaResetLabelMs(label),
    resetAccuracy: 'unknown',
  };
};

const combineBlockingResetAccuracy = (
  windows: Array<{ resetAccuracy: QuotaResetAccuracy }>
): QuotaResetAccuracy => {
  if (windows.some((window) => window.resetAccuracy === 'unknown')) return 'unknown';
  if (windows.some((window) => window.resetAccuracy === 'estimated')) return 'estimated';
  return 'exact';
};

export const summarizeGroupedQuotaAvailability = (
  windows: AccountGroupedQuotaWindowInput[]
): AccountGroupedQuotaAvailabilitySummary | null => {
  const windowsByGroup = new Map<string, AccountGroupedQuotaWindowInput[]>();
  windows.forEach((window) => {
    const groupLabel = readString(window.groupLabel);
    if (!groupLabel) return;
    const groupWindows = windowsByGroup.get(groupLabel) ?? [];
    groupWindows.push(window);
    windowsByGroup.set(groupLabel, groupWindows);
  });

  const groups = [...windowsByGroup.entries()]
    .map(([label, groupWindows]): AccountGroupedQuotaGroupSummary | null => {
      const knownWindows = groupWindows
        .map((window) => {
          if (
            typeof window.remainingPercent !== 'number' ||
            !Number.isFinite(window.remainingPercent)
          ) {
            return null;
          }
          const reset = normalizeQuotaReset(window);
          return {
            kind: readString(window.kind) || undefined,
            remainingPercent: clampPercent(window.remainingPercent),
            ...reset,
          };
        })
        .filter(
          (
            window
          ): window is {
            remainingPercent: number;
            resetLabel: string;
            resetAtMs: number | null;
            resetAccuracy: QuotaResetAccuracy;
            kind: string | undefined;
          } => window !== null
        );
      if (knownWindows.length === 0) return null;

      const limitingWindow = knownWindows.reduce((current, next) =>
        next.remainingPercent < current.remainingPercent ? next : current
      );
      const blockingWindows = knownWindows.filter((window) => window.remainingPercent <= 0);
      const blockingWindowWithoutTime = blockingWindows.find((window) => window.resetAtMs === null);
      const timedBlockingRecovery = blockingWindowWithoutTime
        ? null
        : blockingWindows
            .filter(
              (window): window is (typeof knownWindows)[number] & { resetAtMs: number } =>
                window.resetAtMs !== null
            )
            .sort((left, right) => right.resetAtMs - left.resetAtMs)[0];
      const resetSource = blockingWindowWithoutTime ?? timedBlockingRecovery ?? limitingWindow;
      const resetAccuracy =
        blockingWindows.length > 0
          ? blockingWindowWithoutTime
            ? 'unknown'
            : combineBlockingResetAccuracy(blockingWindows)
          : resetSource.resetAccuracy;
      const resetLabel = blockingWindowWithoutTime
        ? hasMeaningfulResetLabel(blockingWindowWithoutTime.resetLabel)
          ? blockingWindowWithoutTime.resetLabel
          : '-'
        : (hasMeaningfulResetLabel(resetSource.resetLabel) ? resetSource.resetLabel : '') ||
          knownWindows.find((window) => hasMeaningfulResetLabel(window.resetLabel))?.resetLabel ||
          '-';
      return {
        label,
        remainingPercent: limitingWindow.remainingPercent,
        resetLabel,
        resetAtMs: blockingWindowWithoutTime ? null : resetSource.resetAtMs,
        resetAccuracy,
        resetKind: resetSource.kind,
      };
    })
    .filter((group): group is AccountGroupedQuotaGroupSummary => group !== null);

  if (groups.length === 0) return null;

  const availableGroups = groups.filter((group) => group.remainingPercent > 0);
  const limitedGroups = groups.filter((group) => group.remainingPercent <= 0);
  const bestAvailableGroup = groups.reduce((current, next) =>
    next.remainingPercent > current.remainingPercent ? next : current
  );
  const timedRecovery = limitedGroups
    .filter(
      (group): group is AccountGroupedQuotaGroupSummary & { resetAtMs: number } =>
        group.resetAtMs !== null
    )
    .sort((left, right) => left.resetAtMs - right.resetAtMs)[0];
  const recoveryGroup =
    timedRecovery ?? limitedGroups.find((group) => hasMeaningfulResetLabel(group.resetLabel));
  const resetSource = limitedGroups.length > 0 ? recoveryGroup : bestAvailableGroup;

  return {
    state:
      availableGroups.length === 0
        ? 'exhausted'
        : limitedGroups.length > 0
          ? 'partial'
          : 'available',
    availableGroupCount: availableGroups.length,
    limitedGroupCount: limitedGroups.length,
    totalGroupCount: groups.length,
    remainingPercent: bestAvailableGroup.remainingPercent,
    resetLabel: resetSource?.resetLabel || '-',
    resetAtMs: resetSource?.resetAtMs ?? null,
    resetAccuracy: resetSource?.resetAccuracy ?? 'unknown',
    resetKind: resetSource?.resetKind,
    groups,
  };
};

const quotaFromRemainingWindows = (
  windows: Array<{
    remainingPercent: number | null;
    usedPercent?: number | null;
    resetLabel?: string;
    resetAtMs?: number | null;
    resetAccuracy?: QuotaResetAccuracy;
  }>,
  planType: string | null,
  options: AccountQuotaObservationFields = {}
): AccountQuotaSummary => {
  const source = options.source ?? 'cache';
  const candidates = windows
    .map((window) => {
      const remainingPercent =
        typeof window.remainingPercent === 'number' && Number.isFinite(window.remainingPercent)
          ? clampPercent(window.remainingPercent)
          : remainingPercentFromUsed(window.usedPercent);
      if (remainingPercent === null) return null;
      const reset = normalizeQuotaReset(window);
      return {
        remainingPercent,
        usedPercent: clampPercent(100 - remainingPercent),
        ...reset,
      };
    })
    .filter(
      (
        window
      ): window is {
        remainingPercent: number;
        usedPercent: number;
        resetLabel: string;
        resetAtMs: number | null;
        resetAccuracy: QuotaResetAccuracy;
      } => window !== null
    );

  if (candidates.length === 0) {
    return {
      status: 'unknown',
      remainingPercent: null,
      usedPercent: null,
      resetLabel: '-',
      resetAtMs: null,
      resetAccuracy: 'unknown',
      planType,
      ...options,
      source,
    };
  }

  const minimumRemaining = candidates.reduce((current, next) =>
    next.remainingPercent < current.remainingPercent ? next : current
  ).remainingPercent;
  const limitingCandidates = candidates.filter(
    (candidate) => candidate.remainingPercent === minimumRemaining
  );
  let selected = limitingCandidates[0];
  let selectedResetAccuracy = selected.resetAccuracy;
  if (minimumRemaining <= 0 && limitingCandidates.length > 1) {
    const unknownReset = limitingCandidates.find((candidate) => candidate.resetAtMs === null);
    if (unknownReset) {
      selected = unknownReset;
      selectedResetAccuracy = 'unknown';
    } else {
      selected = limitingCandidates.reduce((current, next) =>
        (next.resetAtMs ?? 0) > (current.resetAtMs ?? 0) ? next : current
      );
      selectedResetAccuracy = combineBlockingResetAccuracy(limitingCandidates);
    }
  }
  const resetLabel = selected.resetLabel || '-';
  return {
    status: getQuotaStatusFromRemaining(selected.remainingPercent),
    remainingPercent: selected.remainingPercent,
    usedPercent: selected.usedPercent,
    resetLabel,
    resetAtMs: selected.resetAtMs,
    resetAccuracy: selectedResetAccuracy,
    planType,
    ...options,
    source,
  };
};

const quotaFromUsedWindows = (
  windows: Array<{
    usedPercent: number | null;
    resetLabel?: string;
    resetAtMs?: number | null;
    resetAccuracy?: QuotaResetAccuracy;
  }>,
  planType: string | null,
  options: AccountQuotaObservationFields = {}
): AccountQuotaSummary =>
  quotaFromRemainingWindows(
    windows.map((window) => ({
      remainingPercent: remainingPercentFromUsed(window.usedPercent),
      usedPercent: window.usedPercent,
      resetLabel: window.resetLabel,
      resetAtMs: window.resetAtMs,
      resetAccuracy: window.resetAccuracy,
    })),
    planType,
    options
  );

const codexMainQuotaWindows = (quota: CodexQuotaState) =>
  quota.windows.filter(isCodexMainQuotaWindow);

const normalizeXaiPlanType = (planType?: string | null): string =>
  planType
    ? planType
        .trim()
        .toLowerCase()
        .replace(/[\s\-_]+/g, '')
    : '';

export const isExplicitFreeXaiPlan = (planType?: string | null): boolean => {
  const normalized = normalizeXaiPlanType(planType);
  if (!normalized) return false;
  return (
    normalized === 'free' ||
    normalized === 'freetier' ||
    normalized === 'xaifree' ||
    normalized === 'xaifreetier'
  );
};

export const isConfirmedPaidXaiPlan = (planType?: string | null): boolean => {
  const normalized = normalizeXaiPlanType(planType);
  if (!normalized) return false;
  if (isExplicitFreeXaiPlan(planType)) return false;

  return (
    normalized.startsWith('supergrok') ||
    normalized.startsWith('xpremium') ||
    normalized === 'premium' ||
    normalized.startsWith('premium+') ||
    normalized.startsWith('premiumplus')
  );
};

export const hasConfirmedXaiBillingEntitlement = (
  billing: XaiBillingSummary | null | undefined,
  planType?: string | null
): boolean => {
  if (!billing) return false;
  if (isExplicitFreeXaiPlan(planType)) return false;
  return isConfirmedPaidXaiPlan(planType);
};

// A failed refresh keeps the previous billing snapshot, so its subscription
// evidence must still take precedence over older auth-file metadata.
const resolveXaiQuotaPlanType = (
  quota: XaiQuotaState,
  file: AuthFileItem,
  filePlanType: string | null
): string | null => {
  const subscription = quota.billing?.subscription;
  if (subscription && subscription.observedAtMs >= (readAuthFileCredentialRefreshAtMs(file) ?? 0)) {
    return subscription.observedAtMs >= (quota.fetchedAtMs ?? 0) ? subscription.planType : null;
  }
  return quota.billing?.subscriptionSuperseded ? null : filePlanType;
};

const quotaFromXaiBilling = (
  billing: XaiBillingSummary | null | undefined,
  planType: string | null,
  options: AccountQuotaObservationFields = {}
): AccountQuotaSummary => {
  if (!billing) {
    return quotaFromRemainingWindows([{ remainingPercent: null }], planType, options);
  }
  if (billing.officialApiHealth || !hasConfirmedXaiBillingEntitlement(billing, planType)) {
    return quotaFromRemainingWindows([{ remainingPercent: null }], planType, options);
  }

  const resetLabel = billing.billingPeriodEnd ?? '-';
  const periodResetLabel = billing.periodEnd ?? '-';
  const billingReset = resolveAbsoluteQuotaReset(billing.billingPeriodEnd);
  const periodReset = resolveAbsoluteQuotaReset(billing.periodEnd);
  const billingResetFields = {
    resetLabel,
    resetAtMs: billingReset.resetAtMs,
    resetAccuracy: billingReset.resetAccuracy,
  };
  const periodResetFields = {
    resetLabel: periodResetLabel,
    resetAtMs: periodReset.resetAtMs,
    resetAccuracy: periodReset.resetAccuracy,
  };
  const periodRemainingPercent =
    billing.periodType === 'weekly' ? remainingPercentFromUsed(billing.usagePercent) : null;
  const productRemainingWindows =
    billing.productUsage
      ?.map((product) => ({
        remainingPercent: remainingPercentFromUsed(product.usagePercent),
        usedPercent: product.usagePercent,
        ...periodResetFields,
      }))
      .filter((window) => window.remainingPercent !== null || window.usedPercent !== null) ?? [];
  const monthlyLimitCents = billing.monthlyLimitCents;
  const monthlyRemainingCents =
    monthlyLimitCents !== null && billing.includedUsedCents !== null
      ? Math.max(0, monthlyLimitCents - billing.includedUsedCents)
      : null;
  const onDemandEnabled = billing.onDemandCapCents !== null && billing.onDemandCapCents > 0;
  const onDemandRemainingCents =
    onDemandEnabled && billing.onDemandUsedCents !== null && billing.onDemandCapCents !== null
      ? Math.max(0, billing.onDemandCapCents - billing.onDemandUsedCents)
      : null;
  const hasMonthlyComponent = monthlyLimitCents !== null && monthlyLimitCents > 0;
  const monthlyComponentKnown = !hasMonthlyComponent || monthlyRemainingCents !== null;
  const onDemandComponentKnown = !onDemandEnabled || onDemandRemainingCents !== null;
  const totalLimitCents =
    (monthlyLimitCents ?? 0) + (onDemandEnabled ? (billing.onDemandCapCents ?? 0) : 0);
  const totalRemainingCents =
    (monthlyRemainingCents ?? 0) + (onDemandEnabled ? (onDemandRemainingCents ?? 0) : 0);

  if (totalLimitCents > 0 && monthlyComponentKnown && onDemandComponentKnown) {
    return quotaFromRemainingWindows(
      [
        ...(periodRemainingPercent !== null
          ? [
              {
                remainingPercent: periodRemainingPercent,
                usedPercent: billing.usagePercent,
                ...periodResetFields,
              },
            ]
          : []),
        ...productRemainingWindows,
        {
          remainingPercent: (totalRemainingCents / totalLimitCents) * 100,
          ...billingResetFields,
        },
      ],
      planType,
      options
    );
  }

  if (onDemandEnabled) {
    const onDemandRemainingPercent = remainingPercentFromUsed(billing.onDemandUsedPercent);
    if (onDemandRemainingPercent !== null) {
      return quotaFromRemainingWindows(
        [
          ...(periodRemainingPercent !== null
            ? [
                {
                  remainingPercent: periodRemainingPercent,
                  usedPercent: billing.usagePercent,
                  ...periodResetFields,
                },
              ]
            : []),
          ...productRemainingWindows,
          {
            remainingPercent: onDemandRemainingPercent,
            usedPercent: billing.onDemandUsedPercent,
            ...billingResetFields,
          },
        ],
        planType,
        options
      );
    }

    const monthlyRemainingPercent = remainingPercentFromUsed(billing.usedPercent);
    if (monthlyRemainingPercent !== null && monthlyRemainingPercent <= 0) {
      return quotaFromRemainingWindows(
        [{ remainingPercent: null, ...billingResetFields }],
        planType,
        options
      );
    }
  }

  return quotaFromRemainingWindows(
    [
      ...(periodRemainingPercent !== null
        ? [
            {
              remainingPercent: periodRemainingPercent,
              usedPercent: billing.usagePercent,
              ...periodResetFields,
            },
          ]
        : []),
      ...productRemainingWindows,
      {
        remainingPercent: remainingPercentFromUsed(billing.usedPercent),
        usedPercent: billing.usedPercent,
        ...billingResetFields,
      },
    ],
    planType,
    options
  );
};

const quotaObservationFields = (quota: CodexQuotaState): AccountQuotaObservationFields => {
  const scopedHeaderObservation =
    quota.observedFromUsageHeaders === true &&
    (quota.observedModelScope === undefined ||
      !isCodexMainQuotaModelScope(quota.observedModelScope));
  const hasProviderSnapshot = quota.fetchedAtMs !== undefined;
  const suppressAccountFields = scopedHeaderObservation && !hasProviderSnapshot;
  return {
    source: scopedHeaderObservation
      ? hasProviderSnapshot
        ? 'cache'
        : 'none'
      : quota.observedFromUsageHeaders
        ? 'observed-header'
        : 'cache',
    fetchedAtMs: quota.fetchedAtMs,
    observedAtMs: quota.observedAtMs,
    observedQuotaAtMs:
      quota.observedFromUsageHeaders && !scopedHeaderObservation ? quota.observedAtMs : undefined,
    observedTraceId: quota.observedTraceId,
    observedErrorKind: quota.observedErrorKind,
    observedErrorCode: quota.observedErrorCode,
    activeLimit: suppressAccountFields ? undefined : quota.activeLimit,
    creditsBalance: suppressAccountFields ? undefined : quota.creditsBalance,
    creditsHasCredits: suppressAccountFields ? undefined : quota.creditsHasCredits,
    creditsUnlimited: suppressAccountFields ? undefined : quota.creditsUnlimited,
    creditsOverageLimitReached: suppressAccountFields
      ? undefined
      : quota.creditsOverageLimitReached,
    creditsApproxLocalMessages: suppressAccountFields
      ? undefined
      : quota.creditsApproxLocalMessages,
    creditsApproxCloudMessages: suppressAccountFields
      ? undefined
      : quota.creditsApproxCloudMessages,
    spendControlReached: suppressAccountFields ? undefined : quota.spendControlReached,
    spendControlIndividualLimit: suppressAccountFields
      ? undefined
      : quota.spendControlIndividualLimit,
    rateLimitReachedType: suppressAccountFields ? undefined : quota.rateLimitReachedType,
    primaryOverSecondaryLimitPercent: suppressAccountFields
      ? undefined
      : quota.primaryOverSecondaryLimitPercent,
  };
};

const quotaObservationFieldsFromSnapshot = (
  snapshot: UsageHeaderSnapshot | undefined
): AccountQuotaObservationFields => {
  if (!hasUsageHeaderDiagnosticSignal(snapshot)) return {};
  const observedQuota = buildObservedCodexQuotaFromHeaderSnapshot(snapshot);
  const accountQuotaObservation =
    observedQuota !== null && isCodexMainQuotaModelScope(observedQuota.quotaScope.modelScope);
  return {
    source: observedQuota === null || accountQuotaObservation ? 'observed-header' : undefined,
    observedAtMs: snapshot?.timestamp_ms,
    observedQuotaAtMs: accountQuotaObservation ? snapshot?.timestamp_ms : undefined,
    observedTraceId: getHeaderSnapshotTraceId(snapshot) || undefined,
    observedErrorKind: getHeaderSnapshotErrorKind(snapshot) || undefined,
    observedErrorCode: getHeaderSnapshotErrorCode(snapshot) || undefined,
    activeLimit: accountQuotaObservation ? (observedQuota?.activeLimit ?? undefined) : undefined,
    creditsBalance: accountQuotaObservation
      ? (observedQuota?.creditsBalance ?? undefined)
      : undefined,
    creditsHasCredits: accountQuotaObservation
      ? (observedQuota?.creditsHasCredits ?? undefined)
      : undefined,
    creditsUnlimited: accountQuotaObservation
      ? (observedQuota?.creditsUnlimited ?? undefined)
      : undefined,
    rateLimitReachedType: accountQuotaObservation
      ? (observedQuota?.rateLimitReachedType ?? undefined)
      : undefined,
    primaryOverSecondaryLimitPercent: accountQuotaObservation
      ? (observedQuota?.primaryOverSecondaryLimitPercent ?? undefined)
      : undefined,
  };
};

const hasObservedQuotaFields = (fields: AccountQuotaObservationFields): boolean =>
  Object.values(fields).some((value) => value !== undefined);

const mergeQuotaObservationFields = (
  summary: AccountQuotaSummary,
  fields: AccountQuotaObservationFields
): AccountQuotaSummary => {
  if (!hasObservedQuotaFields(fields)) return summary;
  const merged: AccountQuotaSummary = { ...summary };
  if (fields.observedAtMs !== undefined) merged.observedAtMs = fields.observedAtMs;
  if (fields.observedQuotaAtMs !== undefined) {
    merged.observedQuotaAtMs = fields.observedQuotaAtMs;
  }
  if (fields.fetchedAtMs !== undefined) merged.fetchedAtMs = fields.fetchedAtMs;
  if (fields.observedTraceId !== undefined) merged.observedTraceId = fields.observedTraceId;
  if (fields.observedErrorKind !== undefined) {
    merged.observedErrorKind = fields.observedErrorKind;
  }
  if (fields.observedErrorCode !== undefined) {
    merged.observedErrorCode = fields.observedErrorCode;
  }
  if (fields.activeLimit !== undefined) merged.activeLimit = fields.activeLimit;
  if (fields.creditsBalance !== undefined) merged.creditsBalance = fields.creditsBalance;
  if (fields.creditsHasCredits !== undefined) merged.creditsHasCredits = fields.creditsHasCredits;
  if (fields.creditsUnlimited !== undefined) merged.creditsUnlimited = fields.creditsUnlimited;
  if (fields.creditsOverageLimitReached !== undefined) {
    merged.creditsOverageLimitReached = fields.creditsOverageLimitReached;
  }
  if (fields.creditsApproxLocalMessages !== undefined) {
    merged.creditsApproxLocalMessages = fields.creditsApproxLocalMessages;
  }
  if (fields.creditsApproxCloudMessages !== undefined) {
    merged.creditsApproxCloudMessages = fields.creditsApproxCloudMessages;
  }
  if (fields.spendControlReached !== undefined) {
    merged.spendControlReached = fields.spendControlReached;
  }
  if (fields.spendControlIndividualLimit !== undefined) {
    merged.spendControlIndividualLimit = fields.spendControlIndividualLimit;
  }
  if (fields.rateLimitReachedType !== undefined) {
    merged.rateLimitReachedType = fields.rateLimitReachedType;
  }
  if (fields.primaryOverSecondaryLimitPercent !== undefined) {
    merged.primaryOverSecondaryLimitPercent = fields.primaryOverSecondaryLimitPercent;
  }
  if (summary.source === 'none' && fields.source) {
    merged.source = fields.source;
  }
  return merged;
};

const quotaFromError = (
  error: string | undefined,
  planType: string | null,
  errorStatus?: number,
  failedAtMs?: number,
  validation?: AntigravityQuotaValidation
): AccountQuotaSummary => ({
  status: 'error',
  remainingPercent: null,
  usedPercent: null,
  resetLabel: '-',
  resetAtMs: null,
  resetAccuracy: 'unknown',
  planType,
  source: 'cache',
  error,
  errorStatus,
  ...(validation ? { validation } : {}),
  failedAtMs,
});

const emptyQuota = (planType: string | null): AccountQuotaSummary => ({
  status: 'unknown',
  remainingPercent: null,
  usedPercent: null,
  resetLabel: '-',
  resetAtMs: null,
  resetAccuracy: 'unknown',
  planType,
  source: 'none',
});

const loadingQuota = (planType: string | null): AccountQuotaSummary => ({
  status: 'loading',
  remainingPercent: null,
  usedPercent: null,
  resetLabel: '-',
  resetAtMs: null,
  resetAccuracy: 'unknown',
  planType,
  source: 'cache',
});

const CLAUDE_SHARED_SUMMARY_WINDOW_IDS: Record<string, true> = {
  'five-hour': true,
  'seven-day': true,
};

const claudeSnapshotSourcePriority = (source: AccountQuotaSnapshotWindow['source'] | undefined): number => {
  if (source === 'api_query') return 3;
  if (source === 'inspection') return 2;
  if (source === 'response_body') return 1;
  if (source === 'response_header') return 0;
  return -1;
};

const resolveClaudeSummary = (
  quota: ClaudeQuotaState | undefined,
  snapshots: readonly AccountQuotaSnapshotWindow[] | undefined,
  filePlanType: string | null
): AccountQuotaSummary | null => {
  const planType = quota?.planType ?? filePlanType;
  const mergedById = new Map<
    string,
    {
      usedPercent: number | null;
      resetLabel?: string;
      resetAtMs?: number | null;
      resetAccuracy?: QuotaResetAccuracy;
      observedAtMs: number | null;
      source: AccountQuotaSnapshotWindow['source'];
    }
  >();

  if (quota?.status === 'success' && quota.windows?.length) {
    const fetchedAtMs =
      typeof quota.fetchedAtMs === 'number' && Number.isFinite(quota.fetchedAtMs)
        ? quota.fetchedAtMs
        : null;
    for (const window of quota.windows) {
      const usedPercent =
        typeof window.usedPercent === 'number' && Number.isFinite(window.usedPercent)
          ? window.usedPercent
          : null;
      if (usedPercent === null) continue;
      mergedById.set(window.id, {
        usedPercent,
        resetLabel: window.resetLabel,
        resetAtMs: window.resetAtMs,
        resetAccuracy: window.resetAccuracy,
        observedAtMs: fetchedAtMs,
        source: 'api_query',
      });
    }
  }

  if (snapshots?.length) {
    for (const snapshot of snapshots) {
      if (snapshot.availability === 'inactive' || snapshot.availability === 'pending_absent') {
        continue;
      }
      if (snapshot.stale) continue;
      if (CLAUDE_SHARED_SUMMARY_WINDOW_IDS[snapshot.provider_window_id] !== true) continue;
      const scopeKind = snapshot.model_scope_kind?.trim().toLowerCase() || 'all';
      if (scopeKind !== 'all') continue;
      const current = mergedById.get(snapshot.provider_window_id);
      const resetAtMs = snapshot.current_cycle?.scheduled_end_ms ?? snapshot.cycle_end_ms ?? null;
      const boundaryObservedAtMs =
        snapshot.field_sources?.boundary?.observed_at_ms ?? snapshot.observed_at_ms;
      const differentNewerCycle =
        typeof current?.resetAtMs === 'number' && typeof resetAtMs === 'number' &&
        Math.abs(current.resetAtMs - resetAtMs) > 60_000 &&
        typeof boundaryObservedAtMs === 'number' &&
        (current.observedAtMs === null || boundaryObservedAtMs > current.observedAtMs);
      if (differentNewerCycle) mergedById.delete(snapshot.provider_window_id);
      const usedPercent =
        typeof snapshot.used_percent === 'number' && Number.isFinite(snapshot.used_percent)
          ? snapshot.used_percent
          : typeof snapshot.remaining_percent === 'number' &&
              Number.isFinite(snapshot.remaining_percent)
            ? clampPercent(100 - snapshot.remaining_percent)
            : null;
      if (usedPercent === null) continue;
      const observedAtMs =
        typeof snapshot.field_sources?.quota?.observed_at_ms === 'number' &&
        Number.isFinite(snapshot.field_sources.quota.observed_at_ms)
          ? snapshot.field_sources.quota.observed_at_ms
          : typeof snapshot.observed_at_ms === 'number' && Number.isFinite(snapshot.observed_at_ms)
            ? snapshot.observed_at_ms
            : null;
      const source = snapshot.field_sources?.quota?.source ?? snapshot.source;
      const shouldReplace =
        differentNewerCycle || !current ||
        current.observedAtMs === null ||
        (observedAtMs !== null && observedAtMs > current.observedAtMs) ||
        (observedAtMs !== null &&
          observedAtMs === current.observedAtMs &&
          claudeSnapshotSourcePriority(source) > claudeSnapshotSourcePriority(current.source));
      if (!shouldReplace) continue;
      const resetAccuracy: QuotaResetAccuracy =
        snapshot.boundary_accuracy === 'exact'
          ? 'exact'
          : snapshot.boundary_accuracy === 'derived' ||
              snapshot.boundary_accuracy === 'estimated'
            ? 'estimated'
            : 'unknown';
      mergedById.set(snapshot.provider_window_id, {
        usedPercent,
        resetLabel: '-',
        resetAtMs,
        resetAccuracy,
        observedAtMs,
        source,
      });
    }
  }

  if (mergedById.size === 0) return null;
  const entries = Array.from(mergedById.values());
  const hasHeaderEvidence = entries.some((entry) => entry.source === 'response_header');
  const allHeaderEvidence = entries.every((entry) => entry.source === 'response_header');
  const latestObservedAtMs = entries.reduce<number | null>((latest, entry) => {
    if (entry.observedAtMs === null) return latest;
    if (latest === null || entry.observedAtMs > latest) return entry.observedAtMs;
    return latest;
  }, null);
  const fetchedAtMs =
    quota?.status === 'success' &&
    typeof quota.fetchedAtMs === 'number' &&
    Number.isFinite(quota.fetchedAtMs)
      ? quota.fetchedAtMs
      : undefined;
  const summary = quotaFromUsedWindows(entries, planType, {
    source: allHeaderEvidence ? 'observed-header' : 'cache',
    ...(fetchedAtMs !== undefined ? { fetchedAtMs } : {}),
    ...((hasHeaderEvidence || fetchedAtMs === undefined) && latestObservedAtMs !== null
      ? { observedAtMs: latestObservedAtMs, observedQuotaAtMs: latestObservedAtMs }
      : {}),
  });
  return summary;
};

export const resolveAccountQuota = (
  file: AuthFileItem,
  stores: AccountQuotaStores,
  overrides?: AccountQuotaOverrides
): AccountQuotaSummary => {
  const provider = normalizeAccountProvider(file);
  const filePlanType = readPlanType(file);
  if (file.disabled === true) {
    if (provider === 'claude') {
      const selectionKey = getAuthFileSelectionKey(file);
      const quota = getCredentialScopedQuotaState(stores.claudeQuota, file);
      const snapshots = overrides?.claudeQuotaSnapshotsBySelectionKey?.get(selectionKey);
      if (quota?.status !== 'loading' && quota?.status !== 'error') {
        const disabledSummary = resolveClaudeSummary(quota, snapshots, filePlanType);
        if (disabledSummary) {
          return {
            ...disabledSummary,
            status: 'disabled',
          };
        }
      }
    }
    return {
      status: 'disabled',
      remainingPercent: null,
      usedPercent: null,
      resetLabel: '-',
      resetAtMs: null,
      resetAccuracy: 'unknown',
      planType: filePlanType,
      source: 'none',
    };
  }

  if (provider === 'codex') {
    const selectionKey = getAuthFileSelectionKey(file);
    const quota =
      overrides?.codexQuotaBySelectionKey?.get(selectionKey) ??
      getCredentialScopedQuotaState(stores.codexQuota, file);
    const headerSnapshot = overrides?.codexHeaderSnapshotBySelectionKey?.get(selectionKey);
    const headerObservationFields = quotaObservationFieldsFromSnapshot(headerSnapshot);
    const headerPlanType = readString(getHeaderSnapshotPlanType(headerSnapshot)).toLowerCase();
    const observedPlanType = headerPlanType || filePlanType;
    if (!quota) {
      return mergeQuotaObservationFields(emptyQuota(observedPlanType), headerObservationFields);
    }
    if (quota.status === 'loading') {
      return mergeQuotaObservationFields(
        loadingQuota(quota.planType ?? observedPlanType),
        headerObservationFields
      );
    }
    if (quota.status === 'error') {
      if (quota.windows.length > 0) {
        return mergeQuotaObservationFields(
          {
            ...quotaFromUsedWindows(
              codexMainQuotaWindows(quota),
              quota.planType ?? observedPlanType
            ),
            error: quota.error,
            errorStatus: quota.errorStatus,
            fetchedAtMs: quota.fetchedAtMs,
            failedAtMs: quota.failedAtMs,
          },
          headerObservationFields
        );
      }
      return mergeQuotaObservationFields(
        quotaFromError(
          quota.error,
          quota.planType ?? observedPlanType,
          quota.errorStatus,
          quota.failedAtMs
        ),
        headerObservationFields
      );
    }
    if (
      quota.quotaInventoryObserved === true &&
      quota.windows.length === 0 &&
      !quota.rateLimitReachedType &&
      quota.spendControlReached !== true &&
      quota.creditsOverageLimitReached !== true
    ) {
      return mergeQuotaObservationFields(
        {
          ...quotaFromUsedWindows(
            codexMainQuotaWindows(quota),
            quota.planType ?? observedPlanType,
            quotaObservationFields(quota)
          ),
          status: 'ok',
        },
        headerObservationFields
      );
    }
    return mergeQuotaObservationFields(
      quotaFromUsedWindows(
        codexMainQuotaWindows(quota),
        quota.planType ?? observedPlanType,
        quotaObservationFields(quota)
      ),
      headerObservationFields
    );
  }

  if (provider === 'claude') {
    const selectionKey = getAuthFileSelectionKey(file);
    const quota = getCredentialScopedQuotaState(stores.claudeQuota, file);
    const snapshots = overrides?.claudeQuotaSnapshotsBySelectionKey?.get(selectionKey);
    if (quota?.status === 'loading') return loadingQuota(quota.planType ?? filePlanType);
    if (quota?.status === 'error') {
      return quotaFromError(
        quota.error,
        quota.planType ?? filePlanType,
        quota.errorStatus,
        quota.failedAtMs
      );
    }
    return (
      resolveClaudeSummary(quota, snapshots, filePlanType) ?? emptyQuota(filePlanType)
    );
  }

  if (provider === 'antigravity') {
    const quota = getCredentialScopedQuotaState(stores.antigravityQuota, file);
    if (!quota) return emptyQuota(filePlanType);
    const antigravityPlanType = resolveAntigravityPlanType(quota.subscription, filePlanType);
    const planType = antigravityPlanType;
    if (quota.status === 'loading') return loadingQuota(planType);
    if (quota.status === 'error') {
      return quotaFromError(
        quota.error,
        planType,
        quota.errorStatus,
        quota.failedAtMs,
        quota.validation
      );
    }
    const availability = summarizeGroupedQuotaAvailability(
      quota.groups.flatMap((group) =>
        group.buckets.map((bucket) => {
          const reset = resolveAbsoluteQuotaReset(bucket.resetTime);
          return {
            groupLabel: group.label || group.id,
            remainingPercent:
              typeof bucket.remainingFraction === 'number' &&
              Number.isFinite(bucket.remainingFraction)
                ? bucket.remainingFraction * 100
                : null,
            resetLabel: bucket.resetTime,
            resetAtMs: reset.resetAtMs,
            resetAccuracy: reset.resetAccuracy,
          };
        })
      )
    );
    if (!availability) {
      return {
        ...emptyQuota(planType),
        fetchedAtMs: quota.fetchedAtMs,
      };
    }
    return {
      status: getQuotaStatusFromRemaining(availability.remainingPercent),
      remainingPercent: availability.remainingPercent,
      usedPercent: clampPercent(100 - availability.remainingPercent),
      resetLabel: availability.resetLabel,
      resetAtMs: availability.resetAtMs,
      resetAccuracy: availability.resetAccuracy,
      groupedAvailabilityState: availability.state,
      planType,
      source: 'cache',
      fetchedAtMs: quota.fetchedAtMs,
    };
  }

  if (provider === 'kimi') {
    const quota = getCredentialScopedQuotaState(stores.kimiQuota, file);
    if (!quota) return emptyQuota(filePlanType);
    if (quota.status === 'loading') return loadingQuota(filePlanType);
    if (quota.status === 'error')
      return quotaFromError(quota.error, filePlanType, quota.errorStatus, quota.failedAtMs);
    return quotaFromRemainingWindows(
      quota.rows.map((row) => ({
        remainingPercent:
          row.limit > 0 ? (Math.max(0, row.limit - row.used) / row.limit) * 100 : null,
        resetLabel: row.resetHint,
        resetAtMs: row.resetAtMs,
        resetAccuracy: row.resetAccuracy,
      })),
      filePlanType,
      { fetchedAtMs: quota.fetchedAtMs }
    );
  }

  if (provider === 'xai') {
    const quota = getCredentialScopedQuotaState(stores.xaiQuota, file);
    if (!quota) return emptyQuota(filePlanType);
    if (quota.status === 'loading') return loadingQuota(filePlanType);
    const planType = resolveXaiQuotaPlanType(quota, file, filePlanType);
    if (quota.status === 'error')
      return quotaFromError(quota.error, planType, quota.errorStatus, quota.failedAtMs);
    return quotaFromXaiBilling(quota.billing, planType, {
      fetchedAtMs: quota.fetchedAtMs,
    });
  }

  const genericQuota = stores.genericQuota
    ? getScopedGenericQuotaState(stores.genericQuota, file)
    : undefined;
  if (genericQuota) {
    const planType = resolveGenericQuotaPlanType(genericQuota.subscription) ?? filePlanType;
    if (genericQuota.status === 'loading') return loadingQuota(planType);
    const bucketWindows = genericQuota.groups.flatMap((group) =>
      group.buckets
        .filter((bucket) => isValidGenericQuotaFraction(bucket.remainingFraction))
        .map((bucket) => {
          const reset = resolveAbsoluteQuotaReset(bucket.resetTime);
          const effectiveOffsetMs =
            bucket.serverTimeOffsetMs !== undefined
              ? bucket.serverTimeOffsetMs
              : genericQuota.serverTimeOffsetMs;
          const adjustedResetAtMs = adjustQuotaResetAtMs(reset.resetAtMs, effectiveOffsetMs);
          const bucketObservedAtMs =
            typeof bucket.observedAtMs === 'number' && Number.isFinite(bucket.observedAtMs)
              ? Math.trunc(bucket.observedAtMs)
              : genericQuota.fetchedAtMs;
          return {
            groupLabel: group.displayName || undefined,
            remainingPercent: clampPercent(bucket.remainingFraction * 100),
            resetLabel: bucket.resetTime,
            resetAtMs: adjustedResetAtMs,
            resetAccuracy: adjustedResetAtMs !== null ? reset.resetAccuracy : ('unknown' as const),
            observedAtMs: bucketObservedAtMs,
          };
        })
    );
    const resolveDisplayedBucketsObservedAtMs = (
      displayedRemainingPercent: number | null | undefined,
      displayedResetAtMs: number | null | undefined
    ): number | undefined => {
      const matching = bucketWindows.filter(
        (item) =>
          item.observedAtMs !== undefined &&
          (displayedRemainingPercent === null ||
            displayedRemainingPercent === undefined ||
            item.remainingPercent === displayedRemainingPercent) &&
          (displayedResetAtMs === null ||
            displayedResetAtMs === undefined ||
            item.resetAtMs === displayedResetAtMs)
      );
      const candidates =
        matching.length > 0
          ? matching
          : bucketWindows.filter(
              (item) =>
                item.observedAtMs !== undefined &&
                (displayedRemainingPercent === null ||
                  displayedRemainingPercent === undefined ||
                  item.remainingPercent === displayedRemainingPercent)
            );
      const timestamps = (candidates.length > 0 ? candidates : bucketWindows)
        .map((item) => item.observedAtMs)
        .filter((ts): ts is number => typeof ts === 'number' && Number.isFinite(ts));
      if (timestamps.length === 0) return genericQuota.fetchedAtMs;
      return Math.min(...timestamps);
    };
    const buildBucketSummary = () => {
      const distinctNamedGroups = new Set(
        bucketWindows
          .map((item) => item.groupLabel?.trim())
          .filter((label): label is string => Boolean(label))
      );
      if (distinctNamedGroups.size > 1) {
        const availability = summarizeGroupedQuotaAvailability(bucketWindows);
        if (availability) {
          return {
            status: getQuotaStatusFromRemaining(availability.remainingPercent),
            remainingPercent: availability.remainingPercent,
            usedPercent: clampPercent(100 - availability.remainingPercent),
            resetLabel: availability.resetLabel,
            resetAtMs: availability.resetAtMs,
            resetAccuracy: availability.resetAccuracy,
            groupedAvailabilityState: availability.state,
            planType,
            source: 'cache' as const,
            fetchedAtMs: resolveDisplayedBucketsObservedAtMs(
              availability.remainingPercent,
              availability.resetAtMs
            ),
          };
        }
      }
      const summary = quotaFromRemainingWindows(bucketWindows, planType, {
        fetchedAtMs: genericQuota.fetchedAtMs,
      });
      return {
        ...summary,
        fetchedAtMs: resolveDisplayedBucketsObservedAtMs(
          summary.remainingPercent,
          summary.resetAtMs
        ),
      };
    };
    if (genericQuota.status === 'error') {
      if (bucketWindows.length > 0) {
        const retainedSummary = buildBucketSummary();
        return {
          ...retainedSummary,
          error: genericQuota.error,
          errorStatus: genericQuota.errorStatus,
          failedAtMs: genericQuota.failedAtMs,
        };
      }
      return {
        ...quotaFromError(
          genericQuota.error,
          planType,
          genericQuota.errorStatus,
          genericQuota.failedAtMs
        ),
        ...(genericQuota.fetchedAtMs !== undefined ? { fetchedAtMs: genericQuota.fetchedAtMs } : {}),
      };
    }
    if (bucketWindows.length > 0) {
      return buildBucketSummary();
    }
    if (genericQuota.status === 'success') {
      return {
        ...emptyQuota(planType),
        status: genericQuota.summary.length > 0 || planType ? 'ok' : 'unknown',
        source: 'cache',
        fetchedAtMs: genericQuota.fetchedAtMs,
      };
    }
  }

  return emptyQuota(filePlanType);
};

export const compareQuotaResetLabels = (
  leftRaw: string,
  rightRaw: string,
  direction: AccountQuotaSortDirection
) => {
  const left = normalizeResetSortLabel(leftRaw);
  const right = normalizeResetSortLabel(rightRaw);
  if (!left && !right) return 0;
  if (!left) return 1;
  if (!right) return -1;

  const result = left.localeCompare(right, undefined, {
    numeric: true,
    sensitivity: 'base',
  });
  return direction === 'asc' ? result : -result;
};

export const compareQuotaResets = (
  left: Pick<AccountQuotaSummary, 'resetAtMs' | 'resetLabel'>,
  right: Pick<AccountQuotaSummary, 'resetAtMs' | 'resetLabel'>,
  direction: AccountQuotaSortDirection
) => {
  const leftAtMs = isValidQuotaResetAtMs(left.resetAtMs) ? left.resetAtMs : null;
  const rightAtMs = isValidQuotaResetAtMs(right.resetAtMs) ? right.resetAtMs : null;
  if (leftAtMs !== null || rightAtMs !== null) {
    if (leftAtMs === null) return 1;
    if (rightAtMs === null) return -1;
    const result = leftAtMs - rightAtMs;
    return direction === 'asc' ? result : -result;
  }
  return compareQuotaResetLabels(left.resetLabel, right.resetLabel, direction);
};

const normalizeResetSortLabel = (value: string) => {
  const label = readString(value);
  const normalized = label.toLowerCase();
  if (!label || label === '-' || normalized.includes('unknown') || label.includes('未知')) {
    return null;
  }
  return label;
};
