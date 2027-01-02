import type { CodexQuotaState, GenericQuotaState, QuotaModelScope } from '@/types';
import type {
  AccountQuotaSnapshotAccountingCycle,
  AccountQuotaSnapshotAccountingPreviousPeriod,
  AccountQuotaSnapshotCycle,
  AccountQuotaSnapshotForecastSegment,
  AccountQuotaSnapshotObservationInput,
  AccountQuotaSnapshotQueryAccount,
  AccountQuotaSnapshotTarget,
  AccountQuotaSnapshotWindow,
  AccountQuotaSnapshotWindowInput,
  AccountQuotaSnapshotWriteEntry,
} from '@/services/api/usageService';
import { buildAccountHistoryTargetEntries } from './accountHistoryRows';
import type { AccountRow } from './accountRows';
import {
  isForecastTransitionKind,
  isValidAccountingPreviousPeriod,
  type AccountQuotaAccountingPreviousPeriodDefinition,
  type AccountQuotaAccountingCycleDefinition,
  type AccountQuotaBoundaryAccuracy,
  type AccountQuotaCycleDefinition,
  type AccountQuotaForecastSegmentDefinition,
  type AccountQuotaWindowDefinition,
} from './accountQuotaWindowDefinitions';
import type { TFunction } from 'i18next';
import type {
  AccountQuotaDisplayWindow,
  AccountQuotaWindowKind,
  AccountQuotaWindowSource,
} from './accountQuotaDisplayWindows';
import {
  buildGenericQuotaDisplayWindows,
  remainingPercentFromUsed,
} from './accountQuotaDisplayWindows';
import { buildAccountQuotaWindowDefinitions } from './accountQuotaWindowDefinitions';
import {
  doesGenericQuotaStateMatchBinding,
  resolveGenericQuotaBinding,
  type GenericQuotaSourceBinding,
} from '@/utils/quota/credentialScope';
import {
  CODEX_MAIN_QUOTA_SCOPE_KEY,
  canonicalizeCodexProviderWindowIdForScope,
  isCodexKnownScopedProviderWindowId,
  isCodexLegacyAllScopeReplacement,
  isCodexMainProviderWindowId,
  inferCodexQuotaScopeFromProviderWindowId,
  shouldClearInheritedCodexQuotaProgress,
} from '@/utils/quota/codexQuota';
import {
  decodeGenericQuotaIdentitySegment,
  formatSnapshotMetricAmountLabel,
  isCredentialQuotaSupported,
  isNativeQuotaProvider,
  isValidQuotaSnapshotProvider,
  resolveCodexResetCreditsCountEvidenceAtMs,
  resolveCodexResetCreditsDetailEvidenceAtMs,
  resolveGenericQuotaPlanType,
  sanitizeQuotaDescription,
} from '@/utils/quota';

const INCOMPLETE_MODEL_SCOPE_KIND = 'feature';
const INCOMPLETE_MODEL_SCOPE_KEY = 'scope_unknown';

const isIncompleteModelScopeSnapshot = (scope: {
  model_scope_kind: string;
  model_scope_key?: string;
  model_ids?: string[];
}): boolean =>
  scope.model_scope_kind.trim().toLowerCase() === INCOMPLETE_MODEL_SCOPE_KIND &&
  scope.model_scope_key?.trim().toLowerCase() === INCOMPLETE_MODEL_SCOPE_KEY &&
  (scope.model_ids?.length ?? 0) === 0;

const toSnapshotTarget = (
  row: AccountRow,
  target: ReturnType<typeof buildAccountHistoryTargetEntries>[number]['target']
): AccountQuotaSnapshotTarget => ({
  account_snapshot: target.account_snapshot,
  auth_label_snapshot: target.auth_label_snapshot,
  auth_file_snapshot: target.auth_file_snapshot,
  auth_provider_snapshot: target.auth_provider_snapshot ?? row.provider,
  auth_account_id_snapshot: target.auth_account_id_snapshot,
  auth_project_id_snapshot: target.auth_project_id_snapshot,
  auth_index: target.auth_index,
  source: target.source,
});

const toResetCredits = (quota: CodexQuotaState | undefined) =>
  (quota?.rateLimitResetCredits ?? [])
    .map((credit) => ({ id: credit.id.trim(), expires_at_ms: Date.parse(credit.expiresAt) }))
    .filter(
      (credit) => credit.id && Number.isFinite(credit.expires_at_ms) && credit.expires_at_ms > 0
    );

const snapshotFieldObservedAt = (snapshot: AccountQuotaSnapshotWindow, field: string) => {
  const fieldObservedAt = snapshot.field_sources?.[field]?.observed_at_ms;
  if (
    typeof fieldObservedAt === 'number' &&
    Number.isFinite(fieldObservedAt) &&
    fieldObservedAt > 0
  ) {
    return fieldObservedAt;
  }
  return typeof snapshot.observed_at_ms === 'number' &&
    Number.isFinite(snapshot.observed_at_ms) &&
    snapshot.observed_at_ms > 0
    ? snapshot.observed_at_ms
    : 0;
};

const snapshotFieldTieBreakKey = (snapshot: AccountQuotaSnapshotWindow, field: string) =>
  [
    snapshot.field_sources?.[field]?.source ?? snapshot.source,
    snapshot.source_observation_id ?? '',
    snapshot.provider_window_id,
    snapshot.window_kind,
  ].join('\u0000');

const isFiniteQuotaProgress = (value: number | null | undefined): value is number =>
  typeof value === 'number' && Number.isFinite(value);

const isValidQuotaProgressObservedAtMs = (value: number | null | undefined): value is number =>
  typeof value === 'number' && Number.isFinite(value) && value > 0;

const resolveSnapshotQuotaProgressObservedAtMs = (
  snapshot: AccountQuotaSnapshotWindow
): number | null => {
  if (!isFiniteQuotaProgress(snapshot.used_percent)) return null;
  const quotaObservedAtMs = snapshot.field_sources?.quota?.observed_at_ms;
  if (isValidQuotaProgressObservedAtMs(quotaObservedAtMs)) {
    return quotaObservedAtMs;
  }
  return isValidQuotaProgressObservedAtMs(snapshot.observed_at_ms) ? snapshot.observed_at_ms : null;
};

const resolveSnapshotQuotaEvidenceObservedAtMs = (
  snapshot: AccountQuotaSnapshotWindow
): number | null => {
  const fieldObservedAtMs = snapshot.field_sources?.quota?.observed_at_ms;
  if (isValidQuotaProgressObservedAtMs(fieldObservedAtMs)) return fieldObservedAtMs;
  return isValidQuotaProgressObservedAtMs(snapshot.observed_at_ms) ? snapshot.observed_at_ms : null;
};

type SnapshotQuotaEvidenceKind = 'used-bearing' | 'remaining-only' | 'metadata-only';

const snapshotQuotaEvidenceKind = (
  snapshot: AccountQuotaSnapshotWindow
): SnapshotQuotaEvidenceKind => {
  if (isFiniteQuotaProgress(snapshot.used_percent)) return 'used-bearing';
  if (isFiniteQuotaProgress(snapshot.remaining_percent)) return 'remaining-only';
  return 'metadata-only';
};

const resolveDefinitionQuotaEvidenceObservedAtMs = (
  definition: AccountQuotaWindowDefinition
): number | null => {
  if (isFiniteQuotaProgress(definition.usedPercent)) {
    if (definition.quotaProgressObservedAtMs !== undefined) {
      return isValidQuotaProgressObservedAtMs(definition.quotaProgressObservedAtMs)
        ? definition.quotaProgressObservedAtMs
        : null;
    }
  }
  if (
    isFiniteQuotaProgress(definition.usedPercent) ||
    isFiniteQuotaProgress(definition.remainingPercent)
  ) {
    if (definition.display?.quotaObservedAtMs !== undefined) {
      return isValidQuotaProgressObservedAtMs(definition.display.quotaObservedAtMs)
        ? definition.display.quotaObservedAtMs
        : null;
    }
    const fieldObservedAtMs = definition.fieldSources?.quota?.observed_at_ms;
    if (isValidQuotaProgressObservedAtMs(fieldObservedAtMs)) {
      return fieldObservedAtMs;
    }
    return isValidQuotaProgressObservedAtMs(definition.observedAtMs)
      ? definition.observedAtMs
      : null;
  }
  return null;
};

type CodexSnapshotCycleRelationship = 'same' | 'different' | 'unknown';

const resolveCodexSnapshotCycleRelationship = (
  definition: AccountQuotaWindowDefinition,
  snapshot: AccountQuotaSnapshotWindow
): CodexSnapshotCycleRelationship => {
  if (definition.currentCycle && snapshot.current_cycle) {
    return definition.currentCycle.id === snapshot.current_cycle.id &&
      definition.currentCycle.activationId === snapshot.current_cycle.activation_id
      ? 'same'
      : 'different';
  }

  return shouldClearInheritedCodexQuotaProgress(
    {
      providerWindowId: definition.providerWindowId,
      endMs: definition.currentCycle?.scheduledEndMs ?? definition.cycleEndMs,
      durationSeconds: definition.currentCycle?.durationSeconds ?? definition.durationSeconds,
      boundaryAccuracy: definition.currentCycle?.boundaryAccuracy ?? definition.boundaryAccuracy,
    },
    {
      providerWindowId: snapshot.provider_window_id,
      endMs: snapshot.current_cycle?.scheduled_end_ms ?? snapshot.cycle_end_ms,
      durationSeconds: snapshot.current_cycle?.duration_seconds ?? snapshot.duration_seconds,
      boundaryAccuracy: snapshot.current_cycle?.boundary_accuracy ?? snapshot.boundary_accuracy,
    }
  )
    ? 'different'
    : 'unknown';
};

const resolveClaudeSnapshotCycleRelationship = (
  definition: AccountQuotaWindowDefinition,
  snapshot: AccountQuotaSnapshotWindow
): CodexSnapshotCycleRelationship => {
  if (definition.currentCycle && snapshot.current_cycle) {
    return definition.currentCycle.id === snapshot.current_cycle.id &&
      definition.currentCycle.activationId === snapshot.current_cycle.activation_id
      ? 'same'
      : 'different';
  }
  const priorEnd = definition.currentCycle?.scheduledEndMs ?? definition.cycleEndMs;
  const nextEnd = snapshot.current_cycle?.scheduled_end_ms ?? snapshot.cycle_end_ms;
  if (typeof priorEnd !== 'number' || typeof nextEnd !== 'number') return 'unknown';
  return Math.abs(priorEnd - nextEnd) <= 60_000 ? 'same' : 'different';
};

const compareSnapshotFieldFreshness =
  (field: string) => (left: AccountQuotaSnapshotWindow, right: AccountQuotaSnapshotWindow) => {
    const observedAtDelta =
      snapshotFieldObservedAt(right, field) - snapshotFieldObservedAt(left, field);
    if (Number.isFinite(observedAtDelta) && observedAtDelta !== 0) return observedAtDelta;
    const leftKey = snapshotFieldTieBreakKey(left, field);
    const rightKey = snapshotFieldTieBreakKey(right, field);
    if (leftKey === rightKey) return 0;
    return leftKey < rightKey ? -1 : 1;
  };

export const mergeCodexResetCreditsFromQuotaSnapshots = (
  quota: CodexQuotaState | undefined,
  snapshots: AccountQuotaSnapshotWindow[]
): CodexQuotaState | undefined => {
  const usableSnapshots = snapshots.filter(
    (snapshot) =>
      snapshot.stale !== true &&
      snapshot.availability !== 'pending_absent' &&
      snapshot.availability !== 'inactive'
  );
  const countSnapshot = usableSnapshots
    .filter(
      (snapshot) =>
        typeof snapshot.reset_credits_available === 'number' &&
        Number.isFinite(snapshot.reset_credits_available) &&
        snapshot.reset_credits_available >= 0
    )
    .sort(compareSnapshotFieldFreshness('reset_credits_available'))[0];
  const creditsSnapshot = usableSnapshots
    .filter((snapshot) => snapshot.reset_credits !== undefined)
    .sort(compareSnapshotFieldFreshness('reset_credits'))[0];

  if (!countSnapshot && !creditsSnapshot) return quota;

  const localCount = quota?.rateLimitResetCreditsAvailableCount ?? null;
  const localCredits = quota?.rateLimitResetCredits ?? [];
  const localCountAt = resolveCodexResetCreditsCountEvidenceAtMs(quota) ?? 0;
  const localDetailAt = resolveCodexResetCreditsDetailEvidenceAtMs(quota) ?? 0;
  const localResetInvalidationAt =
    quota?.resetCreditsDetailStale === true &&
    typeof quota.resetCreditsEvidenceAtMs === 'number' &&
    Number.isFinite(quota.resetCreditsEvidenceAtMs) &&
    quota.resetCreditsEvidenceAtMs > 0
      ? quota.resetCreditsEvidenceAtMs
      : 0;
  const countBoundary = Math.max(localCountAt, localResetInvalidationAt);
  const detailBoundary =
    quota?.resetCreditsDetailStale === true
      ? Math.max(localDetailAt, localCountAt, localResetInvalidationAt)
      : localDetailAt;

  const countAt = countSnapshot
    ? snapshotFieldObservedAt(countSnapshot, 'reset_credits_available')
    : 0;
  const detailAt = creditsSnapshot
    ? snapshotFieldObservedAt(creditsSnapshot, 'reset_credits')
    : 0;

  let useCount =
    countSnapshot !== undefined &&
    countAt > 0 &&
    countAt >= countBoundary;

  let useDetail =
    creditsSnapshot !== undefined &&
    detailAt > 0 &&
    detailAt >= detailBoundary;

  // A locally observed zero at the same or newer instant is an explicit
  // invalidation boundary for older detail snapshots.
  if (
    useDetail &&
    localCount === 0 &&
    localCountAt > 0 &&
    localCountAt >= detailAt
  ) {
    useDetail = false;
  }

  // Snapshot count fields are summary-like. A count-only zero must not erase
  // known positive evidence. An explicit detail observation at the same/newer
  // instant (including an empty array) is authoritative and may settle zero.
  let provisionalZeroAt = 0;
  if (
    useCount &&
    countSnapshot?.reset_credits_available === 0 &&
    (localCount !== null && localCount > 0 || localCredits.length > 0) &&
    !(useDetail && detailAt >= countAt)
  ) {
    useCount = false;
    provisionalZeroAt = countAt;
  }

  if (!useCount && !useDetail && provisionalZeroAt === 0) return quota;

  let finalCount = useCount
    ? (countSnapshot?.reset_credits_available ?? null)
    : localCount;
  let finalCountAt = useCount ? countAt : localCountAt;
  let finalCredits = useDetail
    ? (creditsSnapshot?.reset_credits ?? []).map((credit) => ({
        id: credit.id,
        status: 'available' as const,
        grantedAt: '',
        expiresAt: new Date(credit.expires_at_ms).toISOString(),
      }))
    : localCredits;
  const finalDetailAt = useDetail ? detailAt : localDetailAt;

  // Count/detail are independent evidence streams. Only a strictly newer
  // detail observation may derive a replacement count. Equal timestamps keep
  // the explicit count authoritative.
  const detailDerivesCount =
    useDetail &&
    (finalCount === null || finalCountAt <= 0 || detailAt > finalCountAt);
  if (detailDerivesCount) {
    finalCount = finalCredits.length;
    finalCountAt = detailAt;
  }

  const localHadPositiveEvidence =
    (localCount !== null && localCount > 0) || localCredits.length > 0;
  const acceptedCountChanged =
    useCount && finalCount !== localCount && !detailDerivesCount;

  // A newer accepted count can invalidate older displayed detail without
  // deleting its historical evidence timestamp. Fresher local detail remains
  // independently valid.
  const detailInvalidatedByCount =
    acceptedCountChanged && localCount !== null && finalDetailAt < finalCountAt;
  if (detailInvalidatedByCount) {
    finalCredits = [];
  }

  // Explicit zero count wins at equal/newer time, but if detail was explicitly
  // observed keep its provenance timestamp even though displayed credits clear.
  if (
    finalCount === 0 &&
    finalCountAt > 0 &&
    finalCountAt >= finalDetailAt
  ) {
    finalCredits = [];
  }

  let finalStale = quota?.resetCreditsDetailStale ?? false;
  if (detailInvalidatedByCount) {
    finalStale = true;
  } else if (useDetail) {
    finalStale = false;
  } else if (provisionalZeroAt > 0) {
    finalStale = true;
  } else if (acceptedCountChanged) {
    finalStale = finalCount === 0 && !localHadPositiveEvidence ? false : true;
  } else if (useCount && finalCount === 0 && !localHadPositiveEvidence) {
    finalStale = false;
  }

  const localSource: 'summary' | 'dedicated' =
    quota?.resetCreditsCountSource ??
    (localDetailAt > 0 ? 'dedicated' : 'summary');
  const finalSource: 'summary' | 'dedicated' =
    detailDerivesCount || (useDetail && detailAt >= finalCountAt)
      ? 'dedicated'
      : useCount
        ? 'summary'
        : localSource;

  const finalCountEvidenceAtMs = finalCountAt > 0 ? finalCountAt : null;
  const finalDetailEvidenceAtMs = finalDetailAt > 0 ? finalDetailAt : null;
  const latestEvidenceAt = Math.max(
    typeof quota?.resetCreditsEvidenceAtMs === 'number' &&
      Number.isFinite(quota.resetCreditsEvidenceAtMs)
      ? quota.resetCreditsEvidenceAtMs
      : 0,
    localCountAt,
    localDetailAt,
    useCount ? countAt : 0,
    useDetail ? detailAt : 0,
    provisionalZeroAt,
    finalCountAt,
    finalDetailAt
  );

  const base: CodexQuotaState = quota ?? { status: 'success', windows: [] };
  return {
    ...base,
    rateLimitResetCreditsAvailableCount: finalCount,
    resetCreditsCountSource: finalSource,
    rateLimitResetCredits: finalCredits,
    resetCreditsCountEvidenceAtMs: finalCountEvidenceAtMs,
    resetCreditsDetailEvidenceAtMs: finalDetailEvidenceAtMs,
    resetCreditsDetailStale: finalStale,
    resetCreditsEvidenceAtMs: latestEvidenceAt > 0 ? latestEvidenceAt : null,
  };
};

const toSnapshotWindow = (
  definition: AccountQuotaWindowDefinition,
  nowMs: number,
  codexQuota?: CodexQuotaState,
  observation?: AccountQuotaSnapshotObservationInput,
  genericQuota?: GenericQuotaState
): AccountQuotaSnapshotWindowInput => {
  const scopeComplete = definition.modelScope.complete !== false;
  const hasModels =
    definition.modelScope.kind !== 'models' || (definition.modelScope.models?.length ?? 0) > 0;
  // The snapshot schema predates the explicit `complete` bit. Encode every
  // incomplete scope as a feature scope so a round-trip cannot silently turn
  // `all`/`family`/`models` back into a complete account-wide scope.
  const persistedScopeKind =
    !scopeComplete && definition.modelScope.kind !== 'feature'
      ? INCOMPLETE_MODEL_SCOPE_KIND
      : definition.modelScope.kind === 'models' && !hasModels
        ? INCOMPLETE_MODEL_SCOPE_KIND
        : definition.modelScope.kind;
  const persistedScopeKey =
    !scopeComplete && definition.modelScope.kind !== 'feature'
      ? INCOMPLETE_MODEL_SCOPE_KEY
      : definition.modelScope.kind === 'models' && !hasModels
        ? INCOMPLETE_MODEL_SCOPE_KEY
        : definition.modelScope.key;
  const persistedModelIDs = scopeComplete && hasModels ? definition.modelScope.models : undefined;
  const boundaryAccuracy =
    scopeComplete && hasModels ? definition.boundaryAccuracy : ('unknown' as const);
  const candidateWindowMode = scopeComplete && hasModels ? definition.windowMode : ('unknown' as const);
  const hasReliableFixedOrCalendarBoundary =
    definition.cycleEndMs !== null &&
    (definition.cycleStartMs !== null || definition.durationSeconds !== null);
  const windowMode =
    (candidateWindowMode === 'fixed' || candidateWindowMode === 'calendar') &&
    (boundaryAccuracy === 'exact' || boundaryAccuracy === 'derived') &&
    !hasReliableFixedOrCalendarBoundary
      ? ('unknown' as const)
      : candidateWindowMode;
  const resetCredits = definition.provider === 'codex' ? toResetCredits(codexQuota) : [];
  const snapshotObservedAtMs = observation?.observed_at_ms ?? definition.observedAtMs ?? nowMs;
  const quotaProgressBelongsToObservation =
    isFiniteQuotaProgress(definition.usedPercent) &&
    isValidQuotaProgressObservedAtMs(definition.quotaProgressObservedAtMs) &&
    definition.quotaProgressObservedAtMs === snapshotObservedAtMs;
  const remainingOnlyBelongsToObservation =
    !isFiniteQuotaProgress(definition.usedPercent) &&
    isFiniteQuotaProgress(definition.remainingPercent) &&
    isValidQuotaProgressObservedAtMs(definition.observedAtMs) &&
    definition.observedAtMs === snapshotObservedAtMs;
  const countEvidenceAtMs = resolveCodexResetCreditsCountEvidenceAtMs(codexQuota);
  const countBelongsToObservation =
    definition.provider === 'codex' &&
    typeof codexQuota?.rateLimitResetCreditsAvailableCount === 'number' &&
    countEvidenceAtMs !== null &&
    countEvidenceAtMs >= snapshotObservedAtMs;

  const detailEvidenceAtMs = codexQuota?.resetCreditsDetailEvidenceAtMs ?? null;
  const detailIsStale = codexQuota?.resetCreditsDetailStale === true;
  const detailBelongsToObservation =
    definition.provider === 'codex' &&
    !detailIsStale &&
    detailEvidenceAtMs !== null &&
    detailEvidenceAtMs >= snapshotObservedAtMs;
  const usedValue =
    typeof definition.display.usedValue === 'number' &&
    Number.isFinite(definition.display.usedValue)
      ? definition.display.usedValue
      : undefined;
  const limitValue =
    typeof definition.display.limitValue === 'number' &&
    Number.isFinite(definition.display.limitValue)
      ? definition.display.limitValue
      : undefined;
  const quotaUnit = definition.display.quotaUnit?.trim() || undefined;
  const planType =
    definition.provider === 'codex'
      ? (codexQuota?.planType ?? undefined)
      : definition.provider === 'generic'
        ? (definition.display.planType ??
            resolveGenericQuotaPlanType(genericQuota?.subscription) ??
            undefined)
        : undefined;

  const windowLabel =
    definition.provider === 'generic' ? definition.display.label?.trim() || undefined : undefined;
  const description =
    definition.provider === 'generic'
      ? sanitizeQuotaDescription(definition.display.description)
      : undefined;

  return {
    provider_window_id: definition.providerWindowId,
    provider_window_aliases: definition.providerWindowAliases,
    ...(windowLabel ? { window_label: windowLabel } : {}),
    ...(description ? { description } : {}),
    window_kind: definition.kind,
    window_mode: windowMode,
    model_scope_kind: persistedScopeKind,
    model_scope_key: persistedScopeKey,
    model_ids: persistedModelIDs,
    source: observation?.source ?? definition.observationSource,
    source_observation_id: observation?.source_observation_id,
    observed_at_ms: snapshotObservedAtMs,
    boundary_accuracy: boundaryAccuracy,
    cycle_start_ms: definition.cycleStartMs ?? undefined,
    cycle_end_ms: definition.cycleEndMs ?? undefined,
    duration_seconds: definition.durationSeconds ?? undefined,
    ...(quotaProgressBelongsToObservation
      ? {
          used_percent: definition.usedPercent ?? undefined,
          remaining_percent: definition.remainingPercent ?? undefined,
        }
      : remainingOnlyBelongsToObservation
        ? { remaining_percent: definition.remainingPercent ?? undefined }
        : {}),
    ...(usedValue !== undefined ? { used_value: usedValue } : {}),
    ...(limitValue !== undefined ? { limit_value: limitValue } : {}),
    ...(quotaUnit !== undefined ? { quota_unit: quotaUnit } : {}),
    reset_credits_available: countBelongsToObservation
      ? (codexQuota?.rateLimitResetCreditsAvailableCount ?? undefined)
      : undefined,
    reset_credits: detailBelongsToObservation ? resetCredits : undefined,
    plan_type: planType,
    relationship_kind: definition.relationshipKind,
    container_provider_window_id: definition.containerProviderWindowId,
  };
};

const applySnapshotWindowRelationships = (
  provider: string,
  definitions: AccountQuotaWindowDefinition[],
  windows: AccountQuotaSnapshotWindowInput[]
) => {
  if (provider !== 'codex') return;

  const familyRole = (
    providerWindowId: string
  ): { family: string; role: 'five-hour' | 'weekly' | 'monthly' } | null => {
    const id = providerWindowId.trim();
    if (id === 'five-hour' || id === 'weekly' || id === 'monthly') {
      return { family: 'main', role: id };
    }
    if (id === 'code-review-five-hour') {
      return { family: 'code-review', role: 'five-hour' };
    }
    if (id === 'code-review-weekly') {
      return { family: 'code-review', role: 'weekly' };
    }
    if (id === 'code-review-monthly') {
      return { family: 'code-review', role: 'monthly' };
    }
    const match = id.match(/^(.*)-(five-hour|weekly|monthly)-(\d+)$/);
    if (!match?.[1] || !match[2] || match[3] === undefined) return null;
    return {
      family: `${match[1]}\u0000${match[3]}`,
      role: match[2] as 'five-hour' | 'weekly' | 'monthly',
    };
  };

  const scopeKey = (definition: AccountQuotaWindowDefinition) =>
    [
      definition.modelScope.kind,
      definition.modelScope.key?.trim().toLowerCase() ?? '',
      ...(definition.modelScope.models ?? [])
        .map((model) => model.trim().toLowerCase())
        .filter(Boolean)
        .sort(),
    ].join('\u0000');
  const weekly = definitions
    .map((definition, index) => ({ definition, index, scopeKey: scopeKey(definition) }))
    .filter((item) => item.definition.kind === 'weekly');
  const containersByFamily = new Map<
    string,
    { weekly?: AccountQuotaWindowDefinition; monthly?: AccountQuotaWindowDefinition }
  >();
  definitions.forEach((definition) => {
    const identity = familyRole(definition.providerWindowId);
    if (!identity || identity.role === 'five-hour') return;
    const key = `${scopeKey(definition)}\u0000${identity.family}`;
    const container = containersByFamily.get(key) ?? {};
    container[identity.role] = definition;
    containersByFamily.set(key, container);
  });

  definitions.forEach((definition, index) => {
    if (definition.kind !== 'five_hour') return;
    if (windows[index].relationship_kind && windows[index].container_provider_window_id) return;
    const identity = familyRole(definition.providerWindowId);
    if (identity?.role === 'five-hour') {
      const container = containersByFamily.get(`${scopeKey(definition)}\u0000${identity.family}`);
      const providerWindowId =
        container?.weekly?.providerWindowId ?? container?.monthly?.providerWindowId;
      if (providerWindowId) {
        windows[index].relationship_kind = 'concurrent_subwindow';
        windows[index].container_provider_window_id = providerWindowId;
        return;
      }
    }
    const matchingWeekly = weekly.filter((item) => item.scopeKey === scopeKey(definition));
    const container = matchingWeekly.length === 1 ? matchingWeekly[0] : null;
    if (!container) return;
    windows[index].relationship_kind = 'concurrent_subwindow';
    windows[index].container_provider_window_id = container.definition.providerWindowId;
  });
};

const isGenericPluginObservation = (
  rowProvider: string,
  observation: AccountQuotaSnapshotObservationInput | undefined,
  definitions: readonly AccountQuotaWindowDefinition[]
): boolean => {
  if (!isNativeQuotaProvider(rowProvider)) return true;
  if (observation?.inventory_scope_key?.trim().toLowerCase().startsWith('generic-plugin:')) {
    return true;
  }
  return definitions.some((definition) => definition.provider === 'generic');
};

const compactGenericPluginInstanceRevision = (revision?: string): string | undefined => {
  const trimmed = typeof revision === 'string' ? revision.trim() : '';
  if (!trimmed) return undefined;
  // Format from resolveGenericQuotaPluginInstanceRevision: "gen:<n>|sha:<hex>"
  const match = /^gen:([^|]*)\|sha:(.*)$/i.exec(trimmed);
  if (match) {
    const gen = match[1].trim();
    const sha = match[2].trim().toLowerCase().slice(0, 16);
    return `g${gen}s${sha}`;
  }
  return trimmed.slice(0, 32);
};

const formatGenericQuotaSourceObservationId = (
  observedAtMs: number,
  binding: Pick<GenericQuotaSourceBinding, 'provider' | 'pluginInstanceRevision'>
): string => {
  const parts = [`accounts-provider-query:${observedAtMs}`];
  if (binding.provider) {
    parts.push(`qp=${encodeURIComponent(binding.provider)}`);
  }
  const compactRev = compactGenericPluginInstanceRevision(binding.pluginInstanceRevision);
  if (compactRev) {
    parts.push(`rev=${encodeURIComponent(compactRev)}`);
  }
  return parts.join('|');
};

const parseGenericQuotaSourceObservationProvenance = (
  sourceObservationId?: string | null
): { quotaProvider?: string; compactRevision?: string } => {
  if (typeof sourceObservationId !== 'string' || !sourceObservationId.includes('|')) {
    return {};
  }
  const segments = sourceObservationId.split('|').slice(1);
  let quotaProvider: string | undefined;
  let compactRevision: string | undefined;
  for (const segment of segments) {
    if (segment.startsWith('qp=')) {
      try {
        quotaProvider = decodeURIComponent(segment.slice(3)).trim().toLowerCase() || undefined;
      } catch {
        quotaProvider = segment.slice(3).trim().toLowerCase() || undefined;
      }
    } else if (segment.startsWith('rev=')) {
      try {
        compactRevision = decodeURIComponent(segment.slice(4)).trim() || undefined;
      } catch {
        compactRevision = segment.slice(4).trim() || undefined;
      }
    }
  }
  return { quotaProvider, compactRevision };
};

export const resolveGenericQuotaInventoryScopeKey = (
  binding: Pick<GenericQuotaSourceBinding, 'pluginId'>
): string => `generic-plugin:${binding.pluginId}`;

export const filterPersistedAccountQuotaSnapshotsForRow = (
  row: Pick<AccountRow, 'provider' | 'raw'>,
  snapshots: readonly AccountQuotaSnapshotWindow[] | undefined,
  binding?: GenericQuotaSourceBinding | null
): AccountQuotaSnapshotWindow[] => {
  if (!snapshots || snapshots.length === 0) return [];
  if (isNativeQuotaProvider(row.provider)) return [...snapshots];
  const effectiveBinding = binding !== undefined ? binding : resolveGenericQuotaBinding(row.raw);
  if (!effectiveBinding) return [];
  const expectedScopeKey = resolveGenericQuotaInventoryScopeKey(effectiveBinding).toLowerCase();
  const expectedCompactRev = compactGenericPluginInstanceRevision(
    effectiveBinding.pluginInstanceRevision
  );
  return snapshots.filter((snapshot) => {
    if (
      typeof snapshot.inventory_scope_key !== 'string' ||
      snapshot.inventory_scope_key.trim().toLowerCase() !== expectedScopeKey
    ) {
      return false;
    }
    const { quotaProvider, compactRevision } = parseGenericQuotaSourceObservationProvenance(
      snapshot.source_observation_id
    );
    if (quotaProvider !== undefined) {
      if (quotaProvider !== effectiveBinding.provider) return false;
    } else if (effectiveBinding.provider !== effectiveBinding.credentialProvider) {
      return false;
    }
    if (expectedCompactRev !== undefined) {
      if (compactRevision !== expectedCompactRev) return false;
    } else if (compactRevision !== undefined) {
      return false;
    }
    return true;
  });
};

export const resolveGenericQuotaSnapshotObservation = (
  row: AccountRow,
  state: GenericQuotaState | undefined,
  binding?: GenericQuotaSourceBinding | null
): AccountQuotaSnapshotObservationInput | undefined => {
  const effectiveBinding = binding !== undefined ? binding : resolveGenericQuotaBinding(row.raw);
  if (!effectiveBinding || !isValidQuotaSnapshotProvider(row.provider)) return undefined;
  if (!doesGenericQuotaStateMatchBinding(state, effectiveBinding)) return undefined;
  if (state.status !== 'success') return undefined;
  if (
    typeof state.latestPersistableObservationAtMs !== 'number' ||
    !Number.isFinite(state.latestPersistableObservationAtMs) ||
    state.latestPersistableObservationAtMs <= 0
  ) {
    return undefined;
  }
  if (
    !Array.isArray(state.latestPersistableWindowKeys) ||
    state.latestPersistableWindowKeys.length === 0
  ) {
    return undefined;
  }
  const observedAtMs = Math.trunc(state.latestPersistableObservationAtMs);
  return {
    source: 'api_query',
    source_observation_id: formatGenericQuotaSourceObservationId(observedAtMs, effectiveBinding),
    observed_at_ms: observedAtMs,
    inventory_scope_key: resolveGenericQuotaInventoryScopeKey(effectiveBinding),
    inventory_mode: 'partial',
  };
};

export const buildGenericQuotaSnapshotWriteEntriesForRow = ({
  row,
  state,
  binding,
  definitions,
  locale,
  t,
  nowMs,
}: {
  row: AccountRow;
  state: GenericQuotaState | undefined;
  binding?: GenericQuotaSourceBinding | null;
  definitions?: AccountQuotaWindowDefinition[];
  locale?: string;
  t?: TFunction;
  nowMs?: number;
}): AccountQuotaSnapshotWriteEntry[] => {
  const effectiveBinding = binding !== undefined ? binding : resolveGenericQuotaBinding(row.raw);
  const observation = resolveGenericQuotaSnapshotObservation(row, state, effectiveBinding);
  if (!observation || !state) return [];

  const rowDefinitions =
    definitions ??
    buildAccountQuotaWindowDefinitions(
      buildGenericQuotaDisplayWindows(state, {
        locale,
        t,
        nowMs,
      })
    );
  return buildAccountQuotaSnapshotWriteEntries(
    [row],
    new Map([[row.selectionKey, rowDefinitions]]),
    {
      nowMs,
      getGenericQuota: () => state,
      getObservation: () => observation,
    }
  );
};

export const buildAccountQuotaSnapshotWriteEntries = (
  rows: AccountRow[],
  definitionsByRowKey: ReadonlyMap<string, AccountQuotaWindowDefinition[]>,
  options: {
    nowMs?: number;
    getCodexQuota?: (row: AccountRow) => CodexQuotaState | undefined;
    getGenericQuota?: (row: AccountRow) => GenericQuotaState | undefined;
    getObservation?: (row: AccountRow) => AccountQuotaSnapshotObservationInput | undefined;
  } = {}
): AccountQuotaSnapshotWriteEntry[] => {
  const targets = new Map(
    buildAccountHistoryTargetEntries(rows).map((entry) => [entry.rowKey, entry.target])
  );
  const nowMs = options.nowMs ?? Date.now();
  const observationProviderConfigured = typeof options.getObservation === 'function';
  return rows.flatMap((row) => {
    const rawDefinitions = (definitionsByRowKey.get(row.selectionKey) ?? []).filter(
      (definition) => definition.provider !== 'summary'
    );
    const stableDefinitions = rawDefinitions.filter(
      (definition) =>
        definition.display.ambiguousIdentity !== true &&
        definition.display.unmappableIdentity !== true
    );
    const droppedUnpersistableDefinitions = stableDefinitions.length < rawDefinitions.length;
    const target = targets.get(row.selectionKey);
    if (!target || !isValidQuotaSnapshotProvider(row.provider)) return [];
    const observation = options.getObservation?.(row);
    if (observationProviderConfigured && !isUsableObservation(observation)) return [];

    const genericQuota = options.getGenericQuota?.(row);
    const genericObservation = isGenericPluginObservation(row.provider, observation, rawDefinitions);
    let definitions = stableDefinitions;
    if (genericObservation) {
      if (genericQuota?.status === 'error' || genericQuota?.latestPersistableObservationAtMs === null) {
        return [];
      }
      if (Array.isArray(genericQuota?.latestPersistableWindowKeys)) {
        const allowedKeys = new Set(genericQuota.latestPersistableWindowKeys);
        if (allowedKeys.size === 0) return [];
        definitions = stableDefinitions.filter((definition) =>
          allowedKeys.has(definition.providerWindowId)
        );
      } else if (
        observation &&
        typeof observation.observed_at_ms === 'number' &&
        Number.isFinite(observation.observed_at_ms)
      ) {
        const observationMs = Math.trunc(observation.observed_at_ms);
        definitions = stableDefinitions.filter(
          (definition) =>
            definition.observedAtMs === null ||
            definition.observedAtMs === undefined ||
            Math.trunc(definition.observedAtMs) === observationMs
        );
      }
    }

    let effectiveObservation = observation;
    if (effectiveObservation && droppedUnpersistableDefinitions && effectiveObservation.inventory_mode === 'complete') {
      effectiveObservation = { ...effectiveObservation, inventory_mode: 'partial' as const };
    }
    if (genericObservation && effectiveObservation?.inventory_mode === 'complete') {
      effectiveObservation = { ...effectiveObservation, inventory_mode: 'partial' as const };
    }

    if (definitions.length === 0 && !effectiveObservation) return [];
    if (definitions.length === 0 && effectiveObservation?.inventory_mode === 'partial') return [];
    const windows = definitions.map((definition) =>
      toSnapshotWindow(
        definition,
        nowMs,
        options.getCodexQuota?.(row),
        effectiveObservation,
        genericQuota
      )
    );
    applySnapshotWindowRelationships(row.provider, definitions, windows);
    return [
      {
        row_key: row.selectionKey,
        provider: row.provider,
        account: toSnapshotTarget(row, target),
        observation: effectiveObservation,
        windows,
      },
    ];
  });
};

const isUsableObservation = (
  observation: AccountQuotaSnapshotObservationInput | undefined
): observation is AccountQuotaSnapshotObservationInput =>
  observation !== undefined &&
  typeof observation.source === 'string' &&
  observation.source.trim().length > 0 &&
  typeof observation.inventory_scope_key === 'string' &&
  observation.inventory_scope_key.trim().length > 0 &&
  typeof observation.inventory_mode === 'string' &&
  observation.inventory_mode.trim().length > 0 &&
  typeof observation.observed_at_ms === 'number' &&
  Number.isFinite(observation.observed_at_ms) &&
  observation.observed_at_ms > 0;

export const buildAccountQuotaSnapshotQueryAccounts = (
  rows: AccountRow[]
): AccountQuotaSnapshotQueryAccount[] => {
  const targets = new Map(
    buildAccountHistoryTargetEntries(rows).map((entry) => [entry.rowKey, entry.target])
  );
  return rows.flatMap((row) => {
    const target = targets.get(row.selectionKey);
    if (!target || !isCredentialQuotaSupported(row) || !isValidQuotaSnapshotProvider(row.provider)) {
      return [];
    }
    return [
      {
        row_key: row.selectionKey,
        provider: row.provider,
        account: toSnapshotTarget(row, target),
      },
    ];
  });
};

const normalizedSnapshotModelIDs = (modelIDs: string[] | undefined): string[] =>
  Array.from(
    new Set((modelIDs ?? []).map((model) => model.trim().toLowerCase()).filter(Boolean))
  ).sort();

const snapshotScopeParts = (window: {
  provider_window_id: string;
  model_scope_kind: string;
  model_scope_key?: string;
  model_ids?: string[];
}) => {
  if (isIncompleteModelScopeSnapshot(window)) {
    return [window.provider_window_id.trim(), 'models', ''];
  }
  const kind = window.model_scope_kind.trim().toLowerCase();
  const key = window.model_scope_key?.trim().toLowerCase() ?? '';
  const models = normalizedSnapshotModelIDs(window.model_ids);
  return [window.provider_window_id.trim(), kind, key, ...models];
};

const snapshotScopeKey = (window: {
  provider_window_id: string;
  model_scope_kind: string;
  model_scope_key?: string;
  model_ids?: string[];
}) => snapshotScopeParts(window).join('\u0000');

const snapshotDisplayKey = (snapshot: AccountQuotaSnapshotWindow): string =>
  [
    snapshot.provider_window_id,
    'scope',
    ...snapshotScopeParts(snapshot)
      .slice(1)
      .map((part) => encodeURIComponent(part || '-')),
  ].join('::');

const snapshotSourcePriority = (source: AccountQuotaSnapshotWindow['source'] | undefined): number => {
  if (source === 'api_query') return 3;
  if (source === 'inspection') return 2;
  if (source === 'response_body') return 1;
  if (source === 'response_header') return 0;
  return -1;
};

const isSnapshotTimestampAtLeast = (
  snapshotAtMs: number | null,
  snapshotSource: AccountQuotaSnapshotWindow['source'] | undefined,
  definitionAtMs: number | null,
  definitionSource: AccountQuotaSnapshotWindow['source'] | undefined
): boolean => {
  if (definitionAtMs === null || !Number.isFinite(definitionAtMs)) return true;
  if (snapshotAtMs === null || !Number.isFinite(snapshotAtMs)) return false;
  if (snapshotAtMs !== definitionAtMs) return snapshotAtMs > definitionAtMs;
  return snapshotSourcePriority(snapshotSource) >= snapshotSourcePriority(definitionSource);
};

const compareSnapshotFreshness = (
  left: AccountQuotaSnapshotWindow,
  right: AccountQuotaSnapshotWindow
): number => {
  if (left.observed_at_ms !== right.observed_at_ms) {
    return left.observed_at_ms - right.observed_at_ms;
  }
  const priorityDiff =
    snapshotSourcePriority(left.source) - snapshotSourcePriority(right.source);
  if (priorityDiff !== 0) return priorityDiff;
  const leftKey = [left.source, left.source_observation_id ?? '', left.provider_window_id].join(
    '\u0000'
  );
  const rightKey = [right.source, right.source_observation_id ?? '', right.provider_window_id].join(
    '\u0000'
  );
  if (leftKey === rightKey) return 0;
  return leftKey < rightKey ? -1 : 1;
};

const compareEvidenceSnapshotFreshness = (
  left: AccountQuotaSnapshotWindow,
  right: AccountQuotaSnapshotWindow
): number => {
  const leftHasProgress =
    isFiniteQuotaProgress(left.used_percent) || isFiniteQuotaProgress(left.remaining_percent);
  const rightHasProgress =
    isFiniteQuotaProgress(right.used_percent) || isFiniteQuotaProgress(right.remaining_percent);
  if (leftHasProgress !== rightHasProgress) {
    return leftHasProgress ? 1 : -1;
  }
  const leftObservedAtMs = leftHasProgress
    ? (resolveSnapshotQuotaEvidenceObservedAtMs(left) ?? 0)
    : left.observed_at_ms;
  const rightObservedAtMs = rightHasProgress
    ? (resolveSnapshotQuotaEvidenceObservedAtMs(right) ?? 0)
    : right.observed_at_ms;
  if (leftObservedAtMs !== rightObservedAtMs) {
    return leftObservedAtMs - rightObservedAtMs;
  }
  const leftSource =
    (leftHasProgress ? left.field_sources?.quota?.source : undefined) ?? left.source;
  const rightSource =
    (rightHasProgress ? right.field_sources?.quota?.source : undefined) ?? right.source;
  const priorityDiff = snapshotSourcePriority(leftSource) - snapshotSourcePriority(rightSource);
  if (priorityDiff !== 0) return priorityDiff;
  return compareSnapshotFreshness(left, right);
};

export const mergeAccountQuotaSnapshotWindows = (
  definitions: AccountQuotaWindowDefinition[],
  snapshots: AccountQuotaSnapshotWindow[],
  options: {
    provider?: string;
    locale?: string;
    snapshotUnavailable?: boolean;
    getLabel?: (snapshot: AccountQuotaSnapshotWindow) => string;
  } = {}
): AccountQuotaWindowDefinition[] => {
  const canonicalProviderWindowId = (
    providerWindowId: string,
    windowKind?: string,
    modelScope?: QuotaModelScope
  ) => {
    if (options.provider !== 'codex') return providerWindowId;
    return canonicalizeCodexProviderWindowIdForScope(providerWindowId, windowKind, modelScope);
  };
  const canonicalDefinitions = definitions.map((definition) => {
    const modelScope =
      options.provider === 'codex' &&
      definition.modelScope.kind === 'all' &&
      definition.modelScope.complete !== false &&
      isCodexKnownScopedProviderWindowId(definition.providerWindowId) &&
      !isCodexMainProviderWindowId(definition.providerWindowId)
        ? inferCodexQuotaScopeFromProviderWindowId(definition.providerWindowId)
        : definition.modelScope;
    const providerWindowId = canonicalProviderWindowId(
      definition.providerWindowId,
      definition.kind,
      modelScope
    );
    const providerWindowAliases = Array.from(
      new Set(
        (definition.providerWindowAliases ?? [])
          .map((alias) => alias.trim().toLowerCase())
          .filter((alias) => alias && alias !== providerWindowId)
      )
    ).sort();
    return providerWindowId === definition.providerWindowId &&
      providerWindowAliases.length === 0 &&
      modelScope === definition.modelScope
      ? definition
      : {
          ...definition,
          providerWindowId,
          modelScope,
          display:
            modelScope === definition.modelScope
              ? definition.display
              : { ...definition.display, modelScope },
          providerWindowAliases:
            providerWindowAliases.length > 0 ? providerWindowAliases : undefined,
        };
  });
  const canonicalSnapshots = snapshots.map((snapshot) => {
    const inferredScope =
      options.provider === 'codex' &&
      snapshot.model_scope_kind.trim().toLowerCase() === 'all' &&
      isCodexKnownScopedProviderWindowId(snapshot.provider_window_id)
        ? inferCodexQuotaScopeFromProviderWindowId(snapshot.provider_window_id)
        : options.provider === 'codex'
          ? snapshotModelScope(snapshot)
          : undefined;
    const providerWindowId = canonicalProviderWindowId(
      snapshot.provider_window_id,
      snapshot.window_kind,
      inferredScope
    );
    const normalizedSnapshot =
      options.provider === 'codex' &&
      isCodexMainProviderWindowId(providerWindowId) &&
      snapshot.model_scope_kind.trim().toLowerCase() === 'all'
        ? {
            ...snapshot,
            model_scope_kind: 'family' as const,
            model_scope_key: CODEX_MAIN_QUOTA_SCOPE_KEY,
            model_ids: undefined,
          }
        : snapshot;
    const semanticNormalizedSnapshot =
      options.provider === 'claude' && snapshot.provider_window_id === 'extra-usage'
        ? {
            ...normalizedSnapshot,
            window_kind: 'billing',
            window_mode: 'non_window' as const,
          }
        : options.provider === 'claude' &&
            providerWindowId === 'five-hour' &&
            normalizedSnapshot.model_scope_kind.trim().toLowerCase() === 'all'
          ? {
              ...normalizedSnapshot,
              window_kind:
                normalizedSnapshot.window_kind && normalizedSnapshot.window_kind !== 'unknown'
                  ? normalizedSnapshot.window_kind
                  : 'five_hour',
              duration_seconds: normalizedSnapshot.duration_seconds ?? 18_000,
            }
          : options.provider === 'claude' &&
              providerWindowId === 'seven-day' &&
              normalizedSnapshot.model_scope_kind.trim().toLowerCase() === 'all'
            ? {
                ...normalizedSnapshot,
                window_kind:
                  normalizedSnapshot.window_kind && normalizedSnapshot.window_kind !== 'unknown'
                    ? normalizedSnapshot.window_kind
                    : 'weekly',
                duration_seconds: normalizedSnapshot.duration_seconds ?? 604_800,
              }
            : normalizedSnapshot;
    return providerWindowId === snapshot.provider_window_id &&
      semanticNormalizedSnapshot === snapshot
      ? snapshot
      : { ...semanticNormalizedSnapshot, provider_window_id: providerWindowId };
  });
  const scopedProviderWindowIds = new Set<string>();
  const scopedProviderWindowAliases = new Set<string>();
  if (options.provider === 'codex') {
    canonicalDefinitions
      .filter((definition) =>
        isCodexLegacyAllScopeReplacement(definition.providerWindowId, definition.modelScope)
      )
      .forEach((definition) => {
        scopedProviderWindowIds.add(definition.providerWindowId);
        for (const alias of definition.providerWindowAliases ?? []) {
          scopedProviderWindowAliases.add(alias);
        }
      });
    canonicalSnapshots
      .filter((snapshot) => snapshot.model_scope_kind.trim().toLowerCase() !== 'all')
      .forEach((snapshot) => scopedProviderWindowIds.add(snapshot.provider_window_id));
  }
  const compatibleDefinitions = canonicalDefinitions.filter(
    (definition) =>
      definition.modelScope.kind !== 'all' ||
      definition.modelScope.complete === false ||
      !scopedProviderWindowIds.has(definition.providerWindowId)
  );
  const compatibleSnapshots = canonicalSnapshots.filter((snapshot) => {
    if (snapshot.model_scope_kind.trim().toLowerCase() !== 'all') return true;
    if (options.provider !== 'codex') return true;
    const isKnownScopedLegacy = isCodexKnownScopedProviderWindowId(snapshot.provider_window_id);
    return (
      !isKnownScopedLegacy &&
      !scopedProviderWindowIds.has(snapshot.provider_window_id) &&
      !scopedProviderWindowAliases.has(snapshot.provider_window_id)
    );
  });
  const snapshotsByKey = new Map<string, AccountQuotaSnapshotWindow>();
  compatibleSnapshots.forEach((snapshot) => {
    const key = snapshotScopeKey(snapshot);
    const current = snapshotsByKey.get(key);
    if (!current || compareEvidenceSnapshotFreshness(current, snapshot) < 0) {
      snapshotsByKey.set(key, snapshot);
    }
  });
  const matchedSnapshotKeys = new Set<string>();
  const ambiguousGenericBaseKeys = new Set<string>();
  compatibleDefinitions.forEach((definition) => {
    if (definition.provider === 'generic' && definition.display.ambiguousIdentity === true) {
      ambiguousGenericBaseKeys.add(definition.providerWindowId.replace(/#\d+$/, ''));
    }
  });
  const merged = compatibleDefinitions.map((definition) => {
    if (definition.modelScope.kind === 'all' && definition.modelScope.complete === false) {
      return definition;
    }
    if (
      definition.display.ambiguousIdentity === true ||
      definition.display.unmappableIdentity === true
    ) {
      const ambiguousKey = snapshotScopeKey({
        provider_window_id: definition.providerWindowId,
        model_scope_kind: definition.modelScope.kind,
        model_scope_key: definition.modelScope.key,
        model_ids: definition.modelScope.models,
      });
      matchedSnapshotKeys.add(ambiguousKey);
      return definition;
    }
    const key = snapshotScopeKey({
      provider_window_id: definition.providerWindowId,
      model_scope_kind: definition.modelScope.kind,
      model_scope_key: definition.modelScope.key,
      model_ids: definition.modelScope.models,
    });
    const snapshot = snapshotsByKey.get(key);
    if (!snapshot) return definition;
    matchedSnapshotKeys.add(key);
    const snapshotMetadataIsNewer = isSnapshotTimestampAtLeast(
      snapshot.observed_at_ms,
      snapshot.source,
      definition.observedAtMs,
      definition.observationSource
    );
    const currentCycle = snapshotCycleDefinition(snapshot.current_cycle);
    const isCodex = definition.provider === 'codex' || options.provider === 'codex';
    const cycleRelationship = isCodex
      ? resolveCodexSnapshotCycleRelationship(definition, snapshot)
      : options.provider === 'claude' && definition.modelScope.kind === 'all' &&
          (definition.providerWindowId === 'five-hour' || definition.providerWindowId === 'seven-day')
        ? resolveClaudeSnapshotCycleRelationship(definition, snapshot)
        : 'unknown';
    const definitionUsedPercent = isFiniteQuotaProgress(definition.usedPercent)
      ? definition.usedPercent
      : null;
    const definitionRemainingPercent = isFiniteQuotaProgress(definition.remainingPercent)
      ? definition.remainingPercent
      : definitionUsedPercent !== null
        ? remainingPercentFromUsed(definitionUsedPercent)
        : null;
    const snapshotUsedPercent = isFiniteQuotaProgress(snapshot.used_percent)
      ? snapshot.used_percent
      : null;
    const snapshotRemainingPercent = isFiniteQuotaProgress(snapshot.remaining_percent)
      ? snapshot.remaining_percent
      : null;
    const definitionQuotaProgressObservedAtMs =
      resolveDefinitionQuotaEvidenceObservedAtMs(definition);
    const snapshotQuotaProgressObservedAtMs = resolveSnapshotQuotaProgressObservedAtMs(snapshot);
    const snapshotQuotaEvidenceObservedAtMs = resolveSnapshotQuotaEvidenceObservedAtMs(snapshot);
    const liveQuotaEvidenceObservedAtMs = definitionQuotaProgressObservedAtMs;
    const snapshotQuotaSource = snapshot.field_sources?.quota?.source ?? snapshot.source;
    const definitionQuotaSource =
      definition.fieldSources?.quota?.source ?? definition.observationSource;
    const snapshotQuotaIsAtLeastLive =
      liveQuotaEvidenceObservedAtMs === null ||
      isSnapshotTimestampAtLeast(
        snapshotQuotaEvidenceObservedAtMs,
        snapshotQuotaSource,
        liveQuotaEvidenceObservedAtMs,
        definitionQuotaSource
      );
    const differentCycle = cycleRelationship === 'different';
    const snapshotCanSupersedeDifferentCycle = differentCycle && snapshotMetadataIsNewer;
    const quotaEvidenceKind = snapshotQuotaEvidenceKind(snapshot);

    if (differentCycle && !snapshotCanSupersedeDifferentCycle) return definition;

    let mergedUsedPercent = definitionUsedPercent;
    let mergedRemainingPercent = definitionRemainingPercent;
    let quotaProgressObservedAtMs =
      definitionUsedPercent !== null ? definitionQuotaProgressObservedAtMs : null;
    let quotaObservedAtMs =
      definitionUsedPercent !== null || definitionRemainingPercent !== null
        ? definitionQuotaProgressObservedAtMs
        : null;
    let quotaChanged = false;

    if (snapshotCanSupersedeDifferentCycle) {
      quotaChanged = true;
      if (quotaEvidenceKind === 'used-bearing') {
        mergedUsedPercent = snapshotUsedPercent;
        mergedRemainingPercent =
          snapshotRemainingPercent ?? remainingPercentFromUsed(snapshotUsedPercent);
        quotaProgressObservedAtMs = snapshotQuotaProgressObservedAtMs;
        quotaObservedAtMs = snapshotQuotaEvidenceObservedAtMs;
      } else if (quotaEvidenceKind === 'remaining-only') {
        mergedUsedPercent = null;
        mergedRemainingPercent = snapshotRemainingPercent;
        quotaProgressObservedAtMs = null;
        quotaObservedAtMs = snapshotQuotaEvidenceObservedAtMs;
      } else {
        mergedUsedPercent = null;
        mergedRemainingPercent = null;
        quotaProgressObservedAtMs = null;
        quotaObservedAtMs = null;
      }
    } else if (quotaEvidenceKind === 'used-bearing' && snapshotQuotaIsAtLeastLive) {
      quotaChanged = true;
      mergedUsedPercent = snapshotUsedPercent;
      mergedRemainingPercent =
        snapshotRemainingPercent ?? remainingPercentFromUsed(snapshotUsedPercent);
      quotaProgressObservedAtMs = snapshotQuotaProgressObservedAtMs;
      quotaObservedAtMs = snapshotQuotaEvidenceObservedAtMs;
    } else if (quotaEvidenceKind === 'remaining-only' && snapshotQuotaIsAtLeastLive) {
      quotaChanged = true;
      mergedUsedPercent = null;
      mergedRemainingPercent = snapshotRemainingPercent;
      quotaProgressObservedAtMs = null;
      quotaObservedAtMs = snapshotQuotaEvidenceObservedAtMs;
    }

    const useSnapshotMetadata = snapshotMetadataIsNewer || snapshotCanSupersedeDifferentCycle;
    const snapshotUnavailable =
      definition.snapshotUnavailable === true || options.snapshotUnavailable === true;
    const snapshotHasUnconfirmedCycle = hasUnconfirmedSnapshotCycle(snapshot, currentCycle);
    const unconfirmedLifecycle =
      useSnapshotMetadata && !snapshotUnavailable && snapshotHasUnconfirmedCycle;
    const preserveLiveBoundsOnDegradedIdle =
      useSnapshotMetadata && snapshotUnavailable && snapshotHasUnconfirmedCycle;
    const confirmedLifecycle =
      useSnapshotMetadata &&
      currentCycle?.state === 'active' &&
      currentCycle.scheduledEndMs !== null &&
      (currentCycle.boundaryAccuracy === 'exact' || currentCycle.boundaryAccuracy === 'derived');
    if (!useSnapshotMetadata && !quotaChanged) return definition;
    const mergedModelScope = useSnapshotMetadata
      ? snapshotModelScope(snapshot)
      : definition.modelScope;
    const snapshotAmountLabel = formatSnapshotMetricAmountLabel(
      snapshot.used_value,
      snapshot.limit_value,
      snapshot.quota_unit,
      options.locale
    );
    return {
      ...definition,
      ...(useSnapshotMetadata
        ? {
            windowMode: snapshot.window_mode,
            observationSource: snapshot.source,
            observedAtMs: snapshot.observed_at_ms,
            boundaryAccuracy: snapshot.boundary_accuracy,
            cycleStartMs: unconfirmedLifecycle
              ? null
              : preserveLiveBoundsOnDegradedIdle
                ? definition.cycleStartMs
                : currentCycle?.actualStartMs ?? snapshot.cycle_start_ms ?? null,
            cycleEndMs: unconfirmedLifecycle
              ? null
              : preserveLiveBoundsOnDegradedIdle
                ? definition.cycleEndMs
                : currentCycle?.scheduledEndMs ?? snapshot.cycle_end_ms ?? null,
            durationSeconds: currentCycle?.durationSeconds ?? snapshot.duration_seconds ?? null,
            modelScope: mergedModelScope,
            stale: snapshot.stale,
            ...(snapshot.field_sources ? { fieldSources: snapshot.field_sources } : {}),
            ...(definition.accountingCycle !== undefined && snapshot.accounting_cycle === undefined
              ? { accountingCycle: undefined }
              : {}),
            ...(definition.forecastSegment !== undefined && snapshot.forecast_segment === undefined
              ? { forecastSegment: undefined }
              : {}),
            ...(definition.previousCycle?.historyOnly === true &&
            snapshot.previous_cycle === undefined
              ? { previousCycle: undefined }
              : {}),
            ...snapshotLifecycleDefinition(snapshot),
          }
        : quotaChanged && definition.forecastSegment !== undefined
          ? { forecastSegment: undefined }
          : {}),
      remainingPercent: mergedRemainingPercent,
      usedPercent: mergedUsedPercent,
      quotaProgressObservedAtMs,
      display: {
        ...definition.display,
        ...(unconfirmedLifecycle
          ? {
              resetAtMs: null,
              resetLabel: '-',
              fromMs: null,
              toMs: null,
              cycleStartMs: null,
              cycleEndMs: null,
            }
          : confirmedLifecycle
            ? { resetAtMs: currentCycle.scheduledEndMs, resetLabel: '-' }
            : {}),
        ...(useSnapshotMetadata
          ? {
              observationSource: snapshot.source,
              observedAtMs: snapshot.observed_at_ms,
              modelScope: mergedModelScope,
              ...(snapshotAmountLabel !== undefined
                ? {
                    amountLabel: snapshotAmountLabel,
                    usedValue: snapshot.used_value,
                    limitValue: snapshot.limit_value,
                    quotaUnit: snapshot.quota_unit,
                  }
                : {}),
              ...(snapshot.plan_type?.trim() ? { planType: snapshot.plan_type.trim() } : {}),
              ...(definition.provider === 'generic'
                ? (() => {
                    const snapshotDescription = sanitizeQuotaDescription(snapshot.description);
                    if (snapshotDescription) {
                      return { description: snapshotDescription };
                    }
                    const snapshotStrictlyNewer =
                      snapshotCanSupersedeDifferentCycle ||
                      definition.observedAtMs === null ||
                      !Number.isFinite(definition.observedAtMs) ||
                      snapshot.observed_at_ms > definition.observedAtMs ||
                      (snapshot.observed_at_ms === definition.observedAtMs &&
                        snapshotSourcePriority(snapshot.source) >
                          snapshotSourcePriority(definition.observationSource));
                    return snapshotStrictlyNewer ? { description: undefined } : {};
                  })()
                : {}),
              ...(definition.provider === 'generic' &&
              mergedModelScope.kind === 'family' &&
              mergedModelScope.key
                ? { groupLabel: mergedModelScope.key }
                : {}),
            }
          : {}),
        quotaObservedAtMs,
        quotaProgressObservedAtMs,
        remainingPercent: mergedRemainingPercent,
        usedPercent: mergedUsedPercent,
      },
    };
  });
  const unmatchedSnapshots = Array.from(snapshotsByKey.entries())
    .filter(([key, snapshot]) => {
      if (matchedSnapshotKeys.has(key)) return false;
      if (
        ambiguousGenericBaseKeys.size > 0 &&
        ambiguousGenericBaseKeys.has(snapshot.provider_window_id.replace(/#\d+$/, ''))
      ) {
        return false;
      }
      if (
        options.provider === 'claude' &&
        (snapshot.availability === 'inactive' || snapshot.availability === 'pending_absent')
      ) {
        return false;
      }
      return true;
    })
    .map(([, snapshot]) => snapshot);
  const appendedProviderCounts = new Map<string, number>();
  unmatchedSnapshots.forEach((snapshot) => {
    appendedProviderCounts.set(
      snapshot.provider_window_id,
      (appendedProviderCounts.get(snapshot.provider_window_id) ?? 0) + 1
    );
  });
  const usedDisplayKeys = new Set(compatibleDefinitions.map((definition) => definition.key));
  const appended = unmatchedSnapshots.map((snapshot) => {
    const providerKey = snapshot.provider_window_id;
    const requiresScopedKey =
      usedDisplayKeys.has(providerKey) || (appendedProviderCounts.get(providerKey) ?? 0) > 1;
    const key = requiresScopedKey ? snapshotDisplayKey(snapshot) : providerKey;
    usedDisplayKeys.add(key);
    return snapshotDefinition(snapshot, options, key);
  });
  return [...merged, ...appended].sort((left, right) => {
    const leftRank = definitionSortRank(left);
    const rightRank = definitionSortRank(right);
    if (leftRank !== rightRank) return leftRank - rightRank;
    return left.providerWindowId.localeCompare(right.providerWindowId);
  });
};

const snapshotModelScope = (snapshot: AccountQuotaSnapshotWindow): QuotaModelScope => {
  if (isIncompleteModelScopeSnapshot(snapshot)) {
    return { kind: 'models', models: [], complete: false };
  }
  const kind = snapshot.model_scope_kind.trim().toLowerCase() as QuotaModelScope['kind'];
  const key = snapshot.model_scope_key?.trim();
  const models = normalizedSnapshotModelIDs(snapshot.model_ids);
  const isGenericSummaryMetricScope =
    kind === 'feature' &&
    Boolean(key) &&
    (snapshot.provider_window_id.startsWith('generic:summary:') ||
      (snapshot.window_kind === 'summary' && snapshot.window_mode === 'non_window'));
  const complete =
    kind === 'all' ||
    (kind === 'models' && models.length > 0) ||
    (kind === 'family' && (Boolean(key) || models.length > 0)) ||
    ((kind === 'product' || kind === 'feature') && models.length > 0) ||
    isGenericSummaryMetricScope;
  return {
    kind,
    key: key || undefined,
    models: models.length > 0 ? models : undefined,
    complete,
  };
};

const snapshotCycleDefinition = (
  cycle: AccountQuotaSnapshotCycle | undefined
): AccountQuotaCycleDefinition | null =>
  cycle
    ? {
        id: cycle.id,
        activationId: cycle.activation_id,
        state: cycle.state,
        scheduledStartMs: cycle.scheduled_start_ms ?? null,
        scheduledEndMs: cycle.scheduled_end_ms ?? null,
        actualStartMs: cycle.actual_start_ms,
        actualEndMs: cycle.actual_end_ms ?? null,
        durationSeconds: cycle.duration_seconds ?? null,
        boundaryAccuracy: cycle.boundary_accuracy,
        endReason: cycle.end_reason ?? '',
        parentCycleId: cycle.parent_cycle_id ?? null,
        forecastEligible: cycle.forecast_eligible,
        ...(cycle.history_only === true ? { historyOnly: true } : {}),
      }
    : null;

const isPositiveFiniteSnapshotMs = (value: unknown): value is number =>
  typeof value === 'number' && Number.isFinite(value) && value > 0;

const snapshotAccountingPreviousPeriodDefinition = (
  period: AccountQuotaSnapshotAccountingPreviousPeriod | undefined,
  accountingStartMs: number
): AccountQuotaAccountingPreviousPeriodDefinition | null => {
  if (!period || typeof period !== 'object') return null;
  const normalized: AccountQuotaAccountingPreviousPeriodDefinition = {
    startMs: period.start_ms,
    endMs: period.end_ms,
    ...(period.scheduled_start_ms !== undefined
      ? { scheduledStartMs: period.scheduled_start_ms }
      : {}),
    ...(period.scheduled_end_ms !== undefined
      ? { scheduledEndMs: period.scheduled_end_ms }
      : {}),
    endReason: period.end_reason,
    boundaryAccuracy: period.boundary_accuracy,
    refillCount: period.refill_count,
  };
  if (!isValidAccountingPreviousPeriod(normalized, accountingStartMs)) {
    return null;
  }
  return {
    startMs: normalized.startMs,
    endMs: normalized.endMs,
    ...(normalized.scheduledStartMs !== undefined && normalized.scheduledStartMs !== null
      ? { scheduledStartMs: normalized.scheduledStartMs }
      : {}),
    ...(normalized.scheduledEndMs !== undefined && normalized.scheduledEndMs !== null
      ? { scheduledEndMs: normalized.scheduledEndMs }
      : {}),
    endReason: normalized.endReason,
    boundaryAccuracy: normalized.boundaryAccuracy,
    refillCount: normalized.refillCount,
  };
};

const snapshotAccountingCycleDefinition = (
  cycle: AccountQuotaSnapshotAccountingCycle | undefined
): AccountQuotaAccountingCycleDefinition | null => {
  if (!cycle || typeof cycle !== 'object') return null;
  if (
    !isPositiveFiniteSnapshotMs(cycle.start_ms) ||
    !isPositiveFiniteSnapshotMs(cycle.end_ms) ||
    cycle.start_ms >= cycle.end_ms ||
    typeof cycle.refill_count !== 'number' ||
    !Number.isInteger(cycle.refill_count) ||
    cycle.refill_count < 0 ||
    typeof cycle.complete !== 'boolean'
  ) {
    return null;
  }
  if (cycle.last_refill_at_ms !== undefined && cycle.last_refill_at_ms !== null) {
    if (!isPositiveFiniteSnapshotMs(cycle.last_refill_at_ms)) return null;
  }
  const previousStartMs = isPositiveFiniteSnapshotMs(cycle.previous_start_ms)
    ? cycle.previous_start_ms
    : null;
  const previousEndMs = isPositiveFiniteSnapshotMs(cycle.previous_end_ms)
    ? cycle.previous_end_ms
    : null;
  const hasValidPreviousPair =
    previousStartMs !== null &&
    previousEndMs !== null &&
    previousStartMs < previousEndMs;
  return {
    startMs: cycle.start_ms,
    endMs: cycle.end_ms,
    refillCount: cycle.refill_count,
    complete: cycle.complete,
    lastRefillAtMs: isPositiveFiniteSnapshotMs(cycle.last_refill_at_ms)
      ? cycle.last_refill_at_ms
      : null,
    previousStartMs: hasValidPreviousPair ? previousStartMs : null,
    previousEndMs: hasValidPreviousPair ? previousEndMs : null,
    ...(cycle.previous_period !== undefined
      ? {
          previousPeriod: snapshotAccountingPreviousPeriodDefinition(
            cycle.previous_period,
            cycle.start_ms
          ),
        }
      : {}),
  };
};

const snapshotForecastSegmentDefinition = (
  segment: AccountQuotaSnapshotForecastSegment | undefined
): AccountQuotaForecastSegmentDefinition | null => {
  if (!segment || typeof segment !== 'object') return null;
  if (
    !isPositiveFiniteSnapshotMs(segment.start_ms) ||
    !isPositiveFiniteSnapshotMs(segment.baseline_observed_at_ms) ||
    !isPositiveFiniteSnapshotMs(segment.observed_at_ms) ||
    typeof segment.baseline_used_percent !== 'number' ||
    !Number.isFinite(segment.baseline_used_percent) ||
    segment.baseline_used_percent < 0 ||
    segment.baseline_used_percent > 100 ||
    typeof segment.used_percent !== 'number' ||
    !Number.isFinite(segment.used_percent) ||
    segment.used_percent < 0 ||
    segment.used_percent > 100 ||
    !isForecastTransitionKind(segment.transition_kind) ||
    typeof segment.eligible !== 'boolean'
  ) {
    return null;
  }
  return {
    startMs: segment.start_ms,
    baselineObservedAtMs: segment.baseline_observed_at_ms,
    baselineUsedPercent: segment.baseline_used_percent,
    observedAtMs: segment.observed_at_ms,
    usedPercent: segment.used_percent,
    transitionKind: segment.transition_kind,
    eligible: segment.eligible,
    reason: typeof segment.reason === 'string' ? segment.reason : '',
  };
};

const hasUnconfirmedSnapshotCycle = (
  snapshot: AccountQuotaSnapshotWindow,
  currentCycle: AccountQuotaCycleDefinition | null
): boolean => {
  const hasReliableSnapshotBoundary =
    snapshot.boundary_accuracy === 'exact' || snapshot.boundary_accuracy === 'derived';
  const hasLifecycle =
    (snapshot.logical_window_id !== undefined && snapshot.logical_window_id > 0) ||
    snapshot.current_cycle !== undefined ||
    snapshot.previous_cycle !== undefined ||
    snapshot.accounting_cycle !== undefined ||
    snapshot.forecast_segment !== undefined ||
    (snapshot.availability !== undefined &&
      snapshot.availability !== 'unknown' &&
      !hasReliableSnapshotBoundary);
  const confirmed =
    currentCycle?.state === 'active' &&
    (currentCycle.boundaryAccuracy === 'exact' || currentCycle.boundaryAccuracy === 'derived');
  return (
    (snapshot.window_mode === 'fixed' || snapshot.window_mode === 'calendar') &&
    hasLifecycle &&
    !confirmed
  );
};

const snapshotLifecycleDefinition = (
  snapshot: AccountQuotaSnapshotWindow
): Partial<AccountQuotaWindowDefinition> => {
  const hasLifecycle =
    (snapshot.logical_window_id !== undefined && snapshot.logical_window_id > 0) ||
    (snapshot.activation_generation !== undefined && snapshot.activation_generation > 0) ||
    (snapshot.availability !== undefined && snapshot.availability !== 'unknown') ||
    snapshot.current_cycle !== undefined ||
    snapshot.previous_cycle !== undefined ||
    snapshot.accounting_cycle !== undefined ||
    snapshot.forecast_segment !== undefined;
  if (!hasLifecycle) return {};
  return {
    logicalWindowId: snapshot.logical_window_id,
    activationGeneration: snapshot.activation_generation,
    availability: snapshot.availability,
    relationshipKind: snapshot.relationship_kind,
    containerProviderWindowId: snapshot.container_provider_window_id,
    firstSeenAtMs: snapshot.first_seen_at_ms,
    lastSeenAtMs: snapshot.last_seen_at_ms,
    missingSinceMs: snapshot.missing_since_ms ?? null,
    deactivatedAtMs: snapshot.deactivated_at_ms ?? null,
    currentCycle: snapshotCycleDefinition(snapshot.current_cycle),
    previousCycle: snapshotCycleDefinition(snapshot.previous_cycle),
    ...(snapshot.accounting_cycle !== undefined
      ? { accountingCycle: snapshotAccountingCycleDefinition(snapshot.accounting_cycle) }
      : {}),
    ...(snapshot.forecast_segment !== undefined
      ? { forecastSegment: snapshotForecastSegmentDefinition(snapshot.forecast_segment) }
      : {}),
  };
};

const snapshotWindowKind = (value: string): AccountQuotaWindowKind => {
  switch (value) {
    case 'five_hour':
    case 'daily':
    case 'weekly':
    case 'monthly':
    case 'billing':
    case 'payg':
    case 'product':
    case 'summary':
      return value;
    default:
      return 'unknown';
  }
};

const snapshotResetAccuracy = (
  accuracy: AccountQuotaBoundaryAccuracy
): AccountQuotaDisplayWindow['resetAccuracy'] => {
  if (accuracy === 'exact') return 'exact';
  if (accuracy === 'derived' || accuracy === 'estimated') return 'estimated';
  return 'unknown';
};

const definitionSortRank = (definition: AccountQuotaWindowDefinition): number => {
  if (definition.windowMode === 'non_window' || definition.windowMode === 'unknown') {
    return Number.MAX_SAFE_INTEGER;
  }
  return definition.durationSeconds ?? Number.MAX_SAFE_INTEGER - 1;
};

export const resolveGenericQuotaSnapshotLabel = (
  snapshot: Pick<
    AccountQuotaSnapshotWindow,
    'provider_window_id' | 'window_label' | 'window_kind' | 'model_scope_kind' | 'model_scope_key'
  >,
  fallbackLabel = 'Quota'
): string => {
  const explicitLabel = snapshot.window_label?.trim() ?? '';
  if (explicitLabel) return explicitLabel;
  const scopeKind = snapshot.model_scope_kind.trim().toLowerCase();
  const scopeKey = snapshot.model_scope_key?.trim() ?? '';
  if (snapshot.window_kind === 'summary' || scopeKind === 'feature') {
    if (scopeKey) return scopeKey;
    const summaryPrefix = 'generic:summary:';
    if (snapshot.provider_window_id.startsWith(summaryPrefix)) {
      const decoded = decodeGenericQuotaIdentitySegment(
        snapshot.provider_window_id.slice(summaryPrefix.length)
      );
      return decoded || fallbackLabel;
    }
  }
  const bucketPrefix = 'generic:bucket:';
  if (snapshot.provider_window_id.startsWith(bucketPrefix)) {
    const rest = snapshot.provider_window_id.slice(bucketPrefix.length);
    const parts = rest.split(':').filter(Boolean);
    const bucketPart = parts.length >= 2 ? parts.slice(1).join(':') : parts[0];
    if (bucketPart) {
      const decoded = decodeGenericQuotaIdentitySegment(bucketPart);
      if (decoded) return decoded;
    }
  }
  return scopeKey || snapshot.provider_window_id || fallbackLabel;
};

const resolveAntigravitySnapshotGroupLabel = (
  snapshot: AccountQuotaSnapshotWindow,
  modelScope: QuotaModelScope
): string | undefined => {
  if (modelScope.kind === 'family') {
    const normalizedKey = modelScope.key?.trim().toLowerCase() ?? '';
    if (normalizedKey === 'gemini') return 'Gemini';
    if (normalizedKey === 'claude_gpt') return 'Claude';
  }
  const prefix = snapshot.provider_window_id.split(':')[0]?.trim().toLowerCase() ?? '';
  if (!prefix) return undefined;
  if (prefix.includes('argon')) return 'Argon';
  if (prefix.includes('claude') || prefix.includes('gpt') || prefix.includes('external')) {
    return 'Claude';
  }
  if (prefix.includes('gemini')) return 'Gemini';
  return undefined;
};

export const extractPlanTypeFromQuotaSnapshots = (
  snapshots: readonly AccountQuotaSnapshotWindow[] | undefined
): string | null => {
  if (!snapshots?.length) return null;
  const withPlan = snapshots
    .filter(
      (snapshot) => typeof snapshot.plan_type === 'string' && snapshot.plan_type.trim().length > 0
    )
    .sort((left, right) => {
      const leftActive =
        left.stale !== true &&
        left.availability !== 'inactive' &&
        left.availability !== 'pending_absent'
          ? 1
          : 0;
      const rightActive =
        right.stale !== true &&
        right.availability !== 'inactive' &&
        right.availability !== 'pending_absent'
          ? 1
          : 0;
      if (leftActive !== rightActive) return rightActive - leftActive;
      return right.observed_at_ms - left.observed_at_ms;
    });
  return withPlan[0]?.plan_type?.trim() || null;
};

const snapshotDefinition = (
  snapshot: AccountQuotaSnapshotWindow,
  options: {
    provider?: string;
    locale?: string;
    snapshotUnavailable?: boolean;
    getLabel?: (snapshot: AccountQuotaSnapshotWindow) => string;
  },
  key: string
): AccountQuotaWindowDefinition => {
  const isGenericSnapshot =
    snapshot.provider_window_id.startsWith('generic:') ||
    (Boolean(options.provider) && !isNativeQuotaProvider(options.provider));
  const provider: AccountQuotaWindowSource = isNativeQuotaProvider(options.provider)
    ? options.provider
    : isGenericSnapshot
      ? 'generic'
      : 'summary';
  const lifecycle = snapshotLifecycleDefinition(snapshot);
  const unconfirmedLifecycle =
    options.snapshotUnavailable !== true &&
    hasUnconfirmedSnapshotCycle(snapshot, lifecycle.currentCycle ?? null);
  const currentStartMs = unconfirmedLifecycle
    ? null
    : lifecycle.currentCycle?.actualStartMs ?? snapshot.cycle_start_ms ?? null;
  const currentEndMs = unconfirmedLifecycle
    ? null
    : lifecycle.currentCycle?.scheduledEndMs ?? snapshot.cycle_end_ms ?? null;
  const durationSeconds =
    lifecycle.currentCycle?.durationSeconds ?? snapshot.duration_seconds ?? null;
  const modelScope = snapshotModelScope(snapshot);
  const usedPercent = isFiniteQuotaProgress(snapshot.used_percent) ? snapshot.used_percent : null;
  const remainingPercent = isFiniteQuotaProgress(snapshot.remaining_percent)
    ? snapshot.remaining_percent
    : usedPercent !== null
      ? remainingPercentFromUsed(usedPercent)
      : null;
  const quotaProgressObservedAtMs = resolveSnapshotQuotaProgressObservedAtMs(snapshot);
  const defaultLabel =
    provider === 'generic'
      ? resolveGenericQuotaSnapshotLabel(snapshot)
      : provider === 'claude' && snapshot.provider_window_id === 'five-hour'
        ? '5-hour limit'
        : provider === 'claude' && snapshot.provider_window_id === 'seven-day'
          ? '7-day limit'
          : provider === 'claude' && snapshot.provider_window_id === 'extra-usage'
            ? 'Extra Usage'
            : snapshot.provider_window_id;
  const groupLabel =
    provider === 'generic' && modelScope.kind === 'family' && modelScope.key
      ? modelScope.key
      : provider === 'antigravity'
        ? resolveAntigravitySnapshotGroupLabel(snapshot, modelScope)
        : undefined;
  const amountLabel = formatSnapshotMetricAmountLabel(
    snapshot.used_value,
    snapshot.limit_value,
    snapshot.quota_unit,
    options.locale
  );
  const description =
    provider === 'generic' ? sanitizeQuotaDescription(snapshot.description) : undefined;
  const display: AccountQuotaDisplayWindow = {
    key,
    label: options.getLabel?.(snapshot) ?? defaultLabel,
    kind: snapshotWindowKind(snapshot.window_kind),
    remainingPercent,
    usedPercent,
    resetLabel: '-',
    resetAtMs: currentEndMs,
    resetAccuracy: snapshotResetAccuracy(snapshot.boundary_accuracy),
    limitWindowSeconds: durationSeconds,
    fromMs: currentStartMs,
    toMs: currentEndMs,
    amountLabel,
    ...(typeof snapshot.used_value === 'number' && Number.isFinite(snapshot.used_value)
      ? { usedValue: snapshot.used_value }
      : {}),
    ...(typeof snapshot.limit_value === 'number' && Number.isFinite(snapshot.limit_value)
      ? { limitValue: snapshot.limit_value }
      : {}),
    ...(snapshot.quota_unit?.trim() ? { quotaUnit: snapshot.quota_unit.trim() } : {}),
    ...(snapshot.plan_type?.trim() ? { planType: snapshot.plan_type.trim() } : {}),
    ...(description ? { description } : {}),
    ...(groupLabel ? { groupLabel } : {}),
    source: provider,
    observationSource: snapshot.source,
    observedAtMs: snapshot.observed_at_ms,
    quotaObservedAtMs:
      usedPercent !== null || remainingPercent !== null
        ? resolveSnapshotQuotaEvidenceObservedAtMs(snapshot)
        : null,
    quotaProgressObservedAtMs,
    windowMode: snapshot.window_mode,
    cycleStartMs: currentStartMs,
    cycleEndMs: currentEndMs,
    modelScope,
    providerWindowAliases: snapshot.provider_window_aliases,
  };
  return {
    key,
    providerWindowId: snapshot.provider_window_id,
    provider,
    label: display.label,
    kind: display.kind ?? 'unknown',
    windowMode: snapshot.window_mode,
    modelScope,
    providerWindowAliases: snapshot.provider_window_aliases,
    observationSource: snapshot.source,
    observedAtMs: snapshot.observed_at_ms,
    quotaProgressObservedAtMs,
    ...(snapshot.field_sources ? { fieldSources: snapshot.field_sources } : {}),
    boundaryAccuracy: snapshot.boundary_accuracy,
    cycleStartMs: currentStartMs,
    cycleEndMs: currentEndMs,
    durationSeconds,
    remainingPercent,
    usedPercent,
    stale: snapshot.stale,
    ...lifecycle,
    display,
  };
};

export const toAccountQuotaWindowEvidenceInputFromDefinition = (
  definition: AccountQuotaWindowDefinition
) => {
  const usedPercent = isFiniteQuotaProgress(definition.usedPercent)
    ? definition.usedPercent
    : isFiniteQuotaProgress(definition.display.usedPercent)
      ? definition.display.usedPercent
      : null;
  const remainingPercent = isFiniteQuotaProgress(definition.remainingPercent)
    ? definition.remainingPercent
    : isFiniteQuotaProgress(definition.display.remainingPercent)
      ? definition.display.remainingPercent
      : usedPercent !== null
        ? remainingPercentFromUsed(usedPercent)
        : null;
  const hasProgress = usedPercent !== null || remainingPercent !== null;
  return {
    key: definition.display.key || definition.providerWindowId,
    label: definition.display.label || definition.providerWindowId,
    kind: definition.display.kind ?? null,
    ...(definition.display.groupLabel ? { groupLabel: definition.display.groupLabel } : {}),
    remainingPercent,
    usedPercent,
    resetLabel: definition.display.resetLabel,
    resetAtMs: definition.cycleEndMs ?? definition.display.resetAtMs ?? null,
    resetAccuracy: definition.display.resetAccuracy ?? 'unknown',
    modelScope: definition.modelScope,
    observationSource:
      (hasProgress ? definition.fieldSources?.quota?.source : undefined) ??
      definition.observationSource ??
      definition.display.observationSource,
    observedAtMs: definition.observedAtMs ?? definition.display.observedAtMs,
    quotaObservedAtMs:
      (hasProgress ? definition.fieldSources?.quota?.observed_at_ms : undefined) ??
      definition.display.quotaObservedAtMs,
    quotaProgressObservedAtMs:
      definition.quotaProgressObservedAtMs ?? definition.display.quotaProgressObservedAtMs,
    stale: definition.stale === true,
    availability: definition.availability,
    historyOnly: definition.currentCycle?.historyOnly === true,
  };
};

export const getConfirmedApiQueryQuotaSnapshotAtMs = (
  snapshots: readonly AccountQuotaSnapshotWindow[] | undefined
): number => {
  if (!snapshots || snapshots.length === 0) return 0;
  let latestAtMs = 0;
  for (const snapshot of snapshots) {
    if (snapshot.current_cycle?.history_only === true) continue;
    if (snapshot.availability === 'inactive' || snapshot.availability === 'pending_absent') {
      continue;
    }
    const quotaFieldSource = snapshot.field_sources?.quota;
    let candidateAtMs = 0;
    if (quotaFieldSource) {
      if (
        quotaFieldSource.source === 'api_query' &&
        typeof quotaFieldSource.observed_at_ms === 'number' &&
        Number.isFinite(quotaFieldSource.observed_at_ms) &&
        quotaFieldSource.observed_at_ms > 0
      ) {
        candidateAtMs = quotaFieldSource.observed_at_ms;
      }
    } else if (
      snapshot.source === 'api_query' &&
      typeof snapshot.observed_at_ms === 'number' &&
      Number.isFinite(snapshot.observed_at_ms) &&
      snapshot.observed_at_ms > 0
    ) {
      candidateAtMs = snapshot.observed_at_ms;
    }
    if (candidateAtMs > latestAtMs) {
      latestAtMs = candidateAtMs;
    }
  }
  return latestAtMs;
};
