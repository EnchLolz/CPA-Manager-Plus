import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ChangeEvent,
  type DragEvent,
} from 'react';
import { useTranslation } from 'react-i18next';
import { Card } from '@/components/ui/Card';
import { Button } from '@/components/ui/Button';
import { Modal } from '@/components/ui/Modal';
import { SegmentedTabs } from '@/components/ui/SegmentedTabs';
import { PageControlBar } from '@/components/common/PageControlBar';
import { DatabaseMaintenanceOfflineSteps } from '@/components/common/DatabaseMaintenanceOfflineSteps';
import {
  formatMaintenanceCount,
  getDatabaseMaintenanceProgressPercent,
  isDatabaseMaintenanceExecutionActive,
  normalizeMaintenanceCount,
  resolveDatabaseMaintenanceErrorLabel,
  resolveDatabaseMaintenanceReasonLabel,
  useDatabaseMaintenance,
} from '@/components/common/useDatabaseMaintenance';
import type { DrawerStatusTone } from '@/components/common/WorkspaceDrawer';
import {
  IconArrowUpFromLine,
  IconCheck,
  IconChevronDown,
  IconChevronUp,
  IconCopy,
  IconExternalLink,
  IconFileText,
  IconRefreshCw,
  IconRotateCcw,
  IconSettings,
  IconShieldCheck,
  IconTriangleAlert,
} from '@/components/ui/icons';
import {
  buildDashboardVersionReleaseURL,
  normalizeDashboardReleaseTag,
} from '@/features/dashboard/versionReleaseLinks';
import { useHeaderRefresh } from '@/hooks/useHeaderRefresh';
import { copyToClipboard } from '@/utils/clipboard';
import { formatDateTime, formatFileSize } from '@/utils/format';
import { isValidHttpsCDNPrefix } from './cpaUpdateApi';
import {
  activateManagerSlot,
  buildOfflineSlotDownloadGuidance,
  createSlotAttemptId,
  DEFAULT_SLOT_CDN_PRESETS,
  deleteManagerStagedSlot,
  fetchManagerUpdateStatus,
  findMatchedSlotAsset,
  MANAGER_SLOT_MAX_UPLOAD_BYTES,
  ManagerSelfUpdateError,
  normalizeHostPlatform,
  prepareManagerSlot,
  rollbackManagerSlot,
  uploadManagerSlot,
  type SelfUpdateStatus,
  type SlotActivationOperation,
  type SlotPrepareOperation,
  type UpdateChannel,
  type UpdateStatus,
} from './managerUpdateApi';
import {
  ManagerUpdateDrawer,
  OfflineSlotPackageGuide,
  RECOVERY_RESTORE_COMMAND,
  ReleaseNotesContent,
  type ArchiveFileValidationError,
  type ManagerUpdateDrawerTab,
  type StagedSlotItem,
} from './ManagerUpdateDrawer';
import { formatReleaseContent } from './releaseNotesFormatter';
import {
  useManagerUpdates,
  type SelfUpdateObservationToken,
} from './ManagerUpdates';
import {
  classifyCheckError,
  isSafeGuideUrl,
  resolveSelfUpdateErrorGuidance,
} from './updateErrorClassifier';
import { normalizeSafeHttpUrl } from '@/utils/httpUrl';
import { useCPAUpdateFlow } from './useCPAUpdateFlow';
import { CPAUpdateCard } from './CPAUpdateCard';
import styles from './ManagerUpdatePage.module.scss';

const CHANNELS: UpdateChannel[] = ['auto', 'stable', 'rc', 'beta'];
const RECONNECT_TIMEOUT_MS = 90_000;
const RECONNECT_POLL_INTERVAL_MS = 2_000;
const PREPARE_POLL_INTERVAL_MS = 1_000;
const ASYNC_ACTIVATION_IN_PROGRESS_PHASES: Record<string, true> = {
  accepted: true,
  quiescing: true,
  snapshotting: true,
  verifying_snapshot: true,
  activating: true,
};
const ASYNC_ACTIVATION_OBSERVED_PHASES: Record<string, true> = {
  ...ASYNC_ACTIVATION_IN_PROGRESS_PHASES,
  unknown: true,
  recovery_required: true,
};
const SLOT_ACTIVATION_PHASE_RANK: Record<string, number> = {
  accepted: 1,
  quiescing: 2,
  snapshotting: 3,
  verifying_snapshot: 4,
  activating: 5,
  trial: 6,
  committed: 7,
};

function isInProgressActivationPhase(phase?: string | null): boolean {
  return (
    typeof phase === 'string' &&
    Object.prototype.hasOwnProperty.call(ASYNC_ACTIVATION_IN_PROGRESS_PHASES, phase)
  );
}

function isObservedActivationPhase(phase?: string | null): boolean {
  return (
    typeof phase === 'string' &&
    Object.prototype.hasOwnProperty.call(ASYNC_ACTIVATION_OBSERVED_PHASES, phase)
  );
}

function slotActivationPhaseRank(phase: string): number {
  if (Object.prototype.hasOwnProperty.call(SLOT_ACTIVATION_PHASE_RANK, phase)) {
    return SLOT_ACTIVATION_PHASE_RANK[phase];
  }
  return Number.POSITIVE_INFINITY;
}

function canAdvanceActivationOperation(
  previous: SlotActivationOperation | null,
  next: SlotActivationOperation
): boolean {
  if (!previous) return true;
  if (!Number.isFinite(next.revision)) return false;
  if (next.revision > previous.revision) return true;
  if (next.revision < previous.revision) return false;
  return slotActivationPhaseRank(next.phase) >= slotActivationPhaseRank(previous.phase);
}

// Backend projections that restart at revision 1 (corrupt persisted state,
// launcher-synthesized operations) carry authoritative evidence even though the
// observed revision regresses below the client's confirmed monotonic progress.
function isAuthoritativeResetOperation(
  incoming: SlotActivationOperation,
  launcher: SelfUpdateStatus | undefined,
  attemptId: string
): boolean {
  if (incoming.phase === 'unknown' && incoming.error_code === 'activation_state_corrupt') {
    return true;
  }
  const authoritativePhase =
    incoming.phase === 'recovery_required' ||
    incoming.phase === 'unknown' ||
    incoming.phase === 'committed' ||
    incoming.phase === 'rolled_back' ||
    incoming.phase === 'failed';
  const launcherAuthority =
    launcher?.supported === true &&
    (launcher.active_attempt_id === attemptId ||
      launcher.last_attempt_id === attemptId ||
      launcher.state === 'recovery_required');
  return authoritativePhase || launcherAuthority;
}

function isUnscopedStateCorruptOperation(
  operation: SlotActivationOperation | null | undefined
): boolean {
  return Boolean(
    operation &&
      !operation.attempt_id &&
      operation.phase === 'unknown' &&
      operation.error_code === 'activation_state_corrupt'
  );
}

function parseActivationTimestamp(raw?: string): number | null {
  if (!raw) return null;
  const parsed = Date.parse(raw);
  return Number.isFinite(parsed) ? parsed : null;
}

function activationOperationError(
  operation: SlotActivationOperation | null | undefined
): SlotErrorState | null {
  if (!operation || operation.phase !== 'failed' || operation.write_hold_active === true) {
    return null;
  }
  const code =
    typeof operation.error_code === 'string' && operation.error_code.trim()
      ? operation.error_code.trim()
      : 'activation_failed';
  const message =
    typeof operation.error_message === 'string' ? operation.error_message.trim() : '';
  return { code, message };
}

function activationPhaseLabelKey(phase: string): string {
  switch (phase) {
    case 'accepted':
      return 'manager_updates.slot_activation_phase_accepted';
    case 'quiescing':
      return 'manager_updates.slot_activation_phase_quiescing';
    case 'snapshotting':
      return 'manager_updates.slot_activation_phase_snapshotting';
    case 'verifying_snapshot':
      return 'manager_updates.slot_activation_phase_verifying_snapshot';
    default:
      return 'manager_updates.slot_activation_phase_activating';
  }
}
const SLOT_FILENAME_VERSION_RE =
  /^cpamp-slot_(.+)_linux_(amd64|arm64)(?:\s*\(\d+\))?\.tar\.gz$/;
const SLOT_FILENAME_ARCH_RE =
  /^cpamp-slot_.+_linux_(amd64|arm64)(?:\s*\(\d+\))?\.tar\.gz$/i;
const CANONICAL_TAG_RE =
  /^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-(?:rc|beta|alpha)(?:\.[0-9A-Za-z-]+)?)?$/;
const EXPLICIT_REJECTION_HTTP_STATUSES = new Set([400, 401, 403, 404, 409, 413, 422]);
// Pre-handoff rejections the server persists with a definite, non-applied outcome.
// They must surface their dedicated error copy directly instead of entering the
// ambiguous read-only lock (which is reserved for unconfirmed transport failures).
const EXPLICIT_REJECTION_ERROR_CODES: Record<string, true> = {
  service_shutting_down: true,
  activation_state_persist_failed: true,
  activation_state_corrupt: true,
  database_maintenance_active: true,
};

function isExplicitServerRejection(err: unknown): boolean {
  if (!(err instanceof ManagerSelfUpdateError) || err.code === 'invalid_response') {
    return false;
  }
  if (
    err.httpStatus !== undefined &&
    EXPLICIT_REJECTION_HTTP_STATUSES.has(err.httpStatus)
  ) {
    return true;
  }
  return Object.prototype.hasOwnProperty.call(EXPLICIT_REJECTION_ERROR_CODES, err.code);
}

function formatMB(bytes: number): string {
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

function isInProgressPhase(phase?: SlotPrepareOperation['phase']): boolean {
  return phase === 'downloading' || phase === 'verifying' || phase === 'staging';
}

interface ParsedSemver {
  major: number;
  minor: number;
  patch: number;
  prerelease: string[];
}

function parseSemverParts(raw: string): ParsedSemver | null {
  const trimmed = raw.trim();
  if (!CANONICAL_TAG_RE.test(trimmed)) return null;
  const withoutV = trimmed.slice(1);
  const dashIdx = withoutV.indexOf('-');
  const core = dashIdx >= 0 ? withoutV.slice(0, dashIdx) : withoutV;
  const pre = dashIdx >= 0 ? withoutV.slice(dashIdx + 1).split('.') : [];
  const [major, minor, patch] = core.split('.').map((n) => Number.parseInt(n, 10));
  return { major, minor, patch, prerelease: pre };
}

function compareSemver(aRaw: string, bRaw: string): number | null {
  const a = parseSemverParts(aRaw);
  const b = parseSemverParts(bRaw);
  if (!a || !b) return null;
  if (a.major !== b.major) return a.major - b.major;
  if (a.minor !== b.minor) return a.minor - b.minor;
  if (a.patch !== b.patch) return a.patch - b.patch;
  if (a.prerelease.length === 0 && b.prerelease.length === 0) return 0;
  if (a.prerelease.length === 0) return 1;
  if (b.prerelease.length === 0) return -1;
  const maxLen = Math.max(a.prerelease.length, b.prerelease.length);
  for (let i = 0; i < maxLen; i += 1) {
    if (i >= a.prerelease.length) return -1;
    if (i >= b.prerelease.length) return 1;
    const pa = a.prerelease[i];
    const pb = b.prerelease[i];
    const na = /^\d+$/.test(pa) ? Number.parseInt(pa, 10) : null;
    const nb = /^\d+$/.test(pb) ? Number.parseInt(pb, 10) : null;
    if (na !== null && nb !== null) {
      if (na !== nb) return na - nb;
    } else if (na !== null) {
      return -1;
    } else if (nb !== null) {
      return 1;
    } else if (pa !== pb) {
      return pa < pb ? -1 : 1;
    }
  }
  return 0;
}

function extractErrorState(err: unknown): SlotErrorState {
  if (err instanceof ManagerSelfUpdateError) {
    return { code: err.code, message: err.messageText };
  }
  return {
    code: 'request_failed',
    message: err instanceof Error ? err.message : '',
  };
}

function extractPrepareOpError(op: SlotPrepareOperation): SlotErrorState {
  return {
    code: op.error_code || 'prepare_failed',
    message: op.error_detail?.trim() || op.error_code || 'Slot prepare failed',
  };
}

function extractOperationErrorState(
  operation: SlotActivationOperation,
  fallbackCode = 'handoff_outcome_unverified'
): SlotErrorState {
  const code =
    typeof operation.error_code === 'string' && operation.error_code.trim()
      ? operation.error_code.trim()
      : fallbackCode;
  const message =
    typeof operation.error_message === 'string' ? operation.error_message.trim() : '';
  return { code, message };
}

type SlotSourceMode = 'github' | 'cdn' | 'upload';
type SlotConfirmation =
  | {
      kind: 'update_now';
      scope: string;
      version: string;
      origin: 'inline' | 'offline_drawer';
      sourceMode: SlotSourceMode;
      cdnPrefix: string;
      uploadFile: File | null;
    }
  | { kind: 'activate'; scope: string; version: string }
  | { kind: 'rollback'; scope: string; activeSlot: string; targetVersion: string };

interface ReconnectState {
  scope: string;
  action: 'activate' | 'rollback';
  targetVersion: string;
  rolledBackFromSlot?: string;
  attemptId?: string;
  legacyNoAttemptId?: boolean;
  startedAt: number;
  trialTimeoutSeconds: number;
  phase: 'polling' | 'trial';
}

interface AsyncActivationState {
  scope: string;
  gen: number;
  attemptId: string;
  targetVersion: string;
  phase: string;
  revision: number;
  startedAtMs: number;
  phaseStartedAtMs: number;
  operation: SlotActivationOperation | null;
  observationError: string;
  trialTimeoutSeconds: number;
}

interface SlotErrorState {
  code: string;
  message: string;
}
export interface ManagerUpdatePageProps {
  panelVersion?: string;
}

export function ManagerUpdatePage({
  panelVersion = typeof __APP_VERSION__ !== 'undefined' ? __APP_VERSION__ : '',
}: ManagerUpdatePageProps = {}) {
  const { t, i18n } = useTranslation();
  const titleRef = useRef<HTMLHeadingElement | null>(null);
  const {
    status,
    connection,
    available,
    busy,
    error,
    errorCode,
    refresh,
    check,
    setChannel,
    beginSelfUpdateObservation,
    commitSelfUpdateObservation,
    getLatestVerifiedSelfUpdate,
  } = useManagerUpdates();
  const maintenanceContext = useDatabaseMaintenance();
  const refreshMaintenanceRef = useRef(maintenanceContext.refresh);
  refreshMaintenanceRef.current = maintenanceContext.refresh;
  const [dismissedMaintenanceState, setDismissedMaintenanceState] = useState<{
    scope: string;
    key: string;
  } | null>(null);
  const [confirmingMaintenanceGap, setConfirmingMaintenanceGap] = useState(false);
  const [maintenanceDetailsOpen, setMaintenanceDetailsOpen] = useState(false);
  const latestInlineMaintenanceRef = useRef({
    scope: '',
    key: '',
    canControl: false,
  });
  const connectionBase = connection?.base || '';
  const connectionKey = connection?.key || '';
  const hasConnection = Boolean(connectionBase && connectionKey);
  const connectionScope = `${connectionBase}::${connectionKey}`;
  const connectionScopeRef = useRef(connectionScope);
  const connectionGenRef = useRef(0);
  if (connectionScopeRef.current !== connectionScope) {
    connectionScopeRef.current = connectionScope;
    connectionGenRef.current += 1;
  }
  const connectionGen = connectionGenRef.current;
  const localSlotOpSeqRef = useRef(0);
  const cpaMutationLockedRef = useRef(false);
  const switchSubmittingSyncOpRef = useRef<{
    scope: string;
    gen: number;
    token: number;
  } | null>(null);
  const cpa = useCPAUpdateFlow({
    isActivationBlocked: () =>
      (switchSubmittingSyncOpRef.current?.scope === connectionScopeRef.current &&
        switchSubmittingSyncOpRef.current?.gen === connectionGenRef.current) ||
      cpaMutationLockedRef.current,
  });
  const refreshCPA = cpa.refresh;
  const [globalChecking, setGlobalChecking] = useState({ cpamp: false, cpa: false });
  const globalCheckingRef = useRef({ cpamp: false, cpa: false });
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [drawerTab, setDrawerTab] = useState<ManagerUpdateDrawerTab>('offline');

  const [sourceMode, setSourceMode] = useState<SlotSourceMode>('github');
  const [cdnPrefix, setCdnPrefix] = useState('');
  const [inlineUploadFile, setInlineUploadFile] = useState<File | null>(null);

  const [offlineFile, setOfflineFile] = useState<File | null>(null);
  const [offlineVersion, setOfflineVersion] = useState('');
  const [cardDragActive, setCardDragActive] = useState(false);

  const [slotBusyOp, setSlotBusyOp] = useState<{
    scope: string;
    gen: number;
    token: number;
  } | null>(null);
  const slotBusy = slotBusyOp?.scope === connectionScope && slotBusyOp?.gen === connectionGen;
  const [slotError, setSlotError] = useState<SlotErrorState | null>(null);
  const [dismissedFailedPrepareOp, setDismissedFailedPrepareOp] = useState<{
    scope: string;
    signature: string;
  } | null>(null);
  const [uploadProgressState, setUploadProgressState] = useState<{
    scope: string;
    gen: number;
    token: number;
    origin: 'inline' | 'offline_stage' | 'offline_activate';
    loaded: number;
    total: number;
  } | null>(null);
  const uploadProgress =
    uploadProgressState &&
    uploadProgressState.scope === connectionScope &&
    uploadProgressState.gen === connectionGen
      ? { loaded: uploadProgressState.loaded, total: uploadProgressState.total }
      : null;
  const activeOfflineUploadMode: 'stage' | 'activate' | null =
    slotBusy &&
    uploadProgressState &&
    uploadProgressState.scope === connectionScope &&
    uploadProgressState.gen === connectionGen
      ? uploadProgressState.origin === 'offline_stage'
        ? 'stage'
        : uploadProgressState.origin === 'offline_activate'
          ? 'activate'
          : null
      : null;
  const [confirmation, setConfirmation] = useState<SlotConfirmation | null>(null);
  const [liveSelfUpdate, setLiveSelfUpdate] = useState<{
    scope: string;
    base: SelfUpdateStatus | undefined;
    value: SelfUpdateStatus;
    currentVersion?: string;
  } | null>(null);
  const [verifiedSelfSnapshot, setVerifiedSelfSnapshot] = useState<{
    scope: string;
    value: SelfUpdateStatus;
  } | null>(null);
  const [activePrepareWatch, setActivePrepareWatch] = useState(false);
  const [optimisticStagedState, setOptimisticStagedState] = useState<{
    scope: string;
    gen: number;
    version: string;
  } | null>(null);
  const optimisticStaged =
    optimisticStagedState?.scope === connectionScope &&
    optimisticStagedState?.gen === connectionGen
      ? optimisticStagedState.version
      : null;
  const [dismissedTrialRollbackKey, setDismissedTrialRollbackKey] = useState<string | null>(null);
  const [manualRollbackSuppressed, setManualRollbackSuppressed] = useState<{
    scope: string;
    version: string;
  } | null>(null);
  const [switchSubmittingOp, setSwitchSubmittingOp] = useState<{
    scope: string;
    gen: number;
    token: number;
  } | null>(null);
  const switchSubmitting =
    switchSubmittingOp?.scope === connectionScope &&
    switchSubmittingOp?.gen === connectionGen;
  const [reconnectState, setReconnectState] = useState<ReconnectState | null>(null);
  const reconnect = reconnectState?.scope === connectionScope ? reconnectState : null;
  const [asyncActivationState, setAsyncActivationState] =
    useState<AsyncActivationState | null>(null);
  const asyncActivationRef = useRef<AsyncActivationState | null>(null);
  const assignAsyncActivation = useCallback((next: AsyncActivationState | null) => {
    asyncActivationRef.current = next;
    setAsyncActivationState(next);
  }, []);
  const asyncActivation =
    asyncActivationState &&
    asyncActivationState.scope === connectionScope &&
    asyncActivationState.gen === connectionGen
      ? asyncActivationState
      : null;
  const asyncActivationInProgress = Boolean(
    asyncActivation && isInProgressActivationPhase(asyncActivation.phase)
  );
  const asyncActivationLocked = Boolean(
    asyncActivation && isObservedActivationPhase(asyncActivation.phase)
  );
  const [reconnectTimedOutScope, setReconnectTimedOutScope] = useState<string | null>(null);
  const reconnectTimedOut = reconnectTimedOutScope === connectionScope;
  const [ambiguousSwitchState, setAmbiguousSwitchState] = useState<{
    scope: string;
    action: 'activate' | 'rollback';
    targetVersion: string;
    sourceSlot?: string;
    attemptId: string;
    legacyNoAttemptId?: boolean;
  } | null>(null);
  const ambiguousSwitch =
    ambiguousSwitchState?.scope === connectionScope ? ambiguousSwitchState : null;
  const [ambiguousRefreshing, setAmbiguousRefreshing] = useState(false);
  const [latchedRecoveryState, setLatchedRecoveryState] = useState<{
    scope: string;
    active: boolean;
    failureCode: string;
    latchedOverBase?: SelfUpdateStatus;
  }>({ scope: connectionScope, active: false, failureCode: '' });
  const latchedRecovery =
    latchedRecoveryState.scope === connectionScope
      ? latchedRecoveryState
      : { scope: connectionScope, active: false, failureCode: '' };
  const [slotCompletedState, setSlotCompletedState] = useState<{
    scope: string;
    gen: number;
    action: 'activate' | 'rollback';
    version: string;
  } | null>(null);
  const slotCompleted =
    slotCompletedState?.scope === connectionScope && slotCompletedState?.gen === connectionGen
      ? slotCompletedState
      : null;
  const [nowMs, setNowMs] = useState(() => Date.now());
  const [recoveryCopyState, setRecoveryCopyState] = useState<'idle' | 'copied' | 'copy_failed'>(
    'idle'
  );
  const recoveryCopyTimerRef = useRef<number | undefined>(undefined);
  const ambiguousSwitchRef = useRef(ambiguousSwitch);
  ambiguousSwitchRef.current = ambiguousSwitch;
  const ambiguousRefreshingRef = useRef(false);
  const recheckAmbiguousSwitchRef = useRef<(() => Promise<void>) | null>(null);
  const errorRef = useRef(error);
  const mountedRef = useRef(true);
  const autoCheckedCPAScopeRef = useRef<string | null>(null);
  const autoActivateTargetRef = useRef<{
    scope: string;
    gen: number;
    version: string;
  } | null>(null);
  const liveActivationGateRef = useRef<{
    scope: string;
    gen: number;
    connectionBase: string;
    connectionKey: string;
    hasConnection: boolean;
    locked: boolean;
  }>({
    scope: '',
    gen: 0,
    connectionBase: '',
    connectionKey: '',
    hasConnection: false,
    locked: true,
  });
  const executeSlotActivationRef = useRef<
    ((version: string, expectedScope: string, expectedGen?: number) => Promise<void>) | null
  >(null);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      autoActivateTargetRef.current = null;
    };
  }, []);
  useEffect(() => {
    ambiguousSwitchRef.current = ambiguousSwitch;
  }, [ambiguousSwitch]);
  useEffect(() => {
    errorRef.current = error;
  }, [error]);

  const refreshUpdates = useCallback(async () => {
    const tasks: Promise<unknown>[] = [refreshCPA()];
    if (ambiguousSwitchRef.current && recheckAmbiguousSwitchRef.current) {
      tasks.push(recheckAmbiguousSwitchRef.current());
    } else {
      tasks.push(refresh());
    }
    await Promise.allSettled(tasks);
  }, [refresh, refreshCPA]);

  useHeaderRefresh(refreshUpdates, available || cpa.available);

  useEffect(() => {
    titleRef.current?.focus({ preventScroll: true });
  }, []);

  useEffect(
    () => () => {
      if (recoveryCopyTimerRef.current !== undefined) {
        globalThis.clearTimeout(recoveryCopyTimerRef.current);
      }
    },
    []
  );

  const openDrawer = useCallback((tab: ManagerUpdateDrawerTab) => {
    setDrawerTab(tab);
    setDrawerOpen(true);
  }, []);

  const isUnknownVersionFailure =
    !error &&
    status?.state === 'unknown_version' &&
    (!status.last_error || status.last_error === 'unknown running version');
  const failed = error || (!!status?.last_error && !isUnknownVersionFailure);
  const stale = !!status?.stale;
  const selfUpdate = status?.self_update;
  const selfUpdateRef = useRef(selfUpdate);
  const lastLayoutScopeRef = useRef(connectionScope);
  const prevSupportedSelfRef = useRef<SelfUpdateStatus | undefined>(undefined);
  const localObservationSeqRef = useRef(0);
  const localPublishedSeqRef = useRef(0);
  const localLatestVerifiedSelfRef = useRef<SelfUpdateStatus | null>(null);
  useLayoutEffect(() => {
    const scopeChanged = lastLayoutScopeRef.current !== connectionScope;
    lastLayoutScopeRef.current = connectionScope;
    selfUpdateRef.current = selfUpdate;
    connectionScopeRef.current = connectionScope;
    if (scopeChanged) {
      prevSupportedSelfRef.current = undefined;
      localObservationSeqRef.current = 0;
      localPublishedSeqRef.current = 0;
      localLatestVerifiedSelfRef.current = null;
    }
    if (selfUpdate?.supported === true && selfUpdate !== prevSupportedSelfRef.current) {
      prevSupportedSelfRef.current = selfUpdate;
      const seq = ++localObservationSeqRef.current;
      localPublishedSeqRef.current = seq;
      localLatestVerifiedSelfRef.current = selfUpdate;
    }
  }, [selfUpdate, connectionScope]);
  const beginSelfObservation = useCallback((): {
    scope: string;
    providerToken: SelfUpdateObservationToken | null;
    localSeq: number;
  } => ({
    scope: connectionScopeRef.current,
    providerToken: beginSelfUpdateObservation ? beginSelfUpdateObservation() : null,
    localSeq: ++localObservationSeqRef.current,
  }), [beginSelfUpdateObservation]);
  const applyLiveSelfUpdate = useCallback(
    (
      obs: { scope: string; providerToken: SelfUpdateObservationToken | null; localSeq: number },
      nextSelf: SelfUpdateStatus | undefined,
      nextCurrentVersion?: string
    ): boolean => {
      if (!nextSelf || nextSelf.supported !== true || obs.scope !== connectionScopeRef.current) {
        return false;
      }
      if (obs.providerToken && commitSelfUpdateObservation) {
        const accepted = commitSelfUpdateObservation(obs.providerToken, nextSelf);
        if (!accepted) return false;
        localPublishedSeqRef.current = Math.max(localPublishedSeqRef.current, obs.localSeq);
        localLatestVerifiedSelfRef.current = nextSelf;
        setLiveSelfUpdate({
          scope: obs.scope,
          base: selfUpdateRef.current,
          value: nextSelf,
          currentVersion: nextCurrentVersion,
        });
        return true;
      }
      if (obs.localSeq <= localPublishedSeqRef.current) {
        return false;
      }
      localPublishedSeqRef.current = obs.localSeq;
      localLatestVerifiedSelfRef.current = nextSelf;
      setLiveSelfUpdate({
        scope: obs.scope,
        base: selfUpdateRef.current,
        value: nextSelf,
        currentVersion: nextCurrentVersion,
      });
      return true;
    },
    [commitSelfUpdateObservation]
  );
  const readLatestVerifiedSelf = useCallback(
    (): SelfUpdateStatus | undefined =>
      (getLatestVerifiedSelfUpdate ? getLatestVerifiedSelfUpdate() : null) ??
      localLatestVerifiedSelfRef.current ??
      undefined,
    [getLatestVerifiedSelfUpdate]
  );
  useEffect(() => {
    localSlotOpSeqRef.current += 1;
    preparePollOpIdRef.current = null;
    autoCheckedCPAScopeRef.current = null;
    autoActivateTargetRef.current = null;
    switchSubmittingSyncOpRef.current = null;
    ambiguousRefreshingRef.current = false;
    setActivePrepareWatch(false);
    setOptimisticStagedState(null);
    setManualRollbackSuppressed(null);
    setSlotCompletedState(null);
    setSlotError(null);
    setDismissedFailedPrepareOp(null);
    setInlineUploadFile(null);
    setOfflineFile(null);
    setOfflineVersion('');
    setSlotBusyOp(null);
    setUploadProgressState(null);
    setSwitchSubmittingOp(null);
    setReconnectState(null);
    asyncActivationRef.current = null;
    setAsyncActivationState(null);
    setReconnectTimedOutScope(null);
    setAmbiguousSwitchState(null);
    setAmbiguousRefreshing(false);
    setLatchedRecoveryState({ scope: connectionScope, active: false, failureCode: '' });
  }, [connectionScope]);
  const scopedVerifiedSelf =
    verifiedSelfSnapshot && verifiedSelfSnapshot.scope === connectionScope
      ? verifiedSelfSnapshot.value
      : null;
  const activeLiveSelf =
    liveSelfUpdate &&
    liveSelfUpdate.scope === connectionScope &&
    liveSelfUpdate.base === selfUpdate
      ? liveSelfUpdate.value
      : null;
  const scopedLiveSelf = activeLiveSelf ?? selfUpdate;
  const activeSelfUpdate = useMemo(() => {
    if (
      scopedLiveSelf &&
      scopedLiveSelf.supported !== true &&
      scopedVerifiedSelf &&
      scopedLiveSelf !== scopedVerifiedSelf
    ) {
      return {
        ...scopedVerifiedSelf,
        supported: false,
        activation_operation:
          scopedLiveSelf.activation_operation !== undefined
            ? scopedLiveSelf.activation_operation
            : scopedVerifiedSelf.activation_operation,
        observation_error:
          scopedLiveSelf.observation_error !== undefined
            ? scopedLiveSelf.observation_error
            : scopedVerifiedSelf.observation_error,
      };
    }
    return (
      activeLiveSelf ??
      (selfUpdate?.supported === true ? selfUpdate : scopedVerifiedSelf ?? selfUpdate)
    );
  }, [activeLiveSelf, scopedLiveSelf, scopedVerifiedSelf, selfUpdate]);
  const activeSelfUpdateRef = useRef(activeSelfUpdate);
  activeSelfUpdateRef.current = activeSelfUpdate;
  if (activeSelfUpdate?.supported === true && scopedVerifiedSelf !== activeSelfUpdate) {
    setVerifiedSelfSnapshot({ scope: connectionScope, value: activeSelfUpdate });
  }
  // observation errors) is distinct from the authority of the present
  // observation. Every safety decision below still requires an explicit
  // `supported === true` observation.
  const selfUpdateSupported = Boolean(
    activeSelfUpdate?.supported ||
      (scopedVerifiedSelf?.supported === true && Boolean(activeSelfUpdate?.observation_error))
  );
  const serverExplicitRecovery =
    (activeSelfUpdate?.supported === true &&
      activeSelfUpdate.state === 'recovery_required') ||
    activeSelfUpdate?.activation_operation?.phase === 'recovery_required';
  const serverExplicitNonRecovery =
    activeSelfUpdate?.supported === true &&
    Boolean(activeSelfUpdate.state) &&
    activeSelfUpdate.state !== 'recovery_required' &&
    activeSelfUpdate.activation_operation?.phase !== 'recovery_required';
  const recoveryOperation = activeSelfUpdate?.activation_operation;
  const explicitRecoveryCode =
    recoveryOperation?.phase === 'recovery_required'
      ? (typeof recoveryOperation.error_code === 'string'
          ? recoveryOperation.error_code.trim()
          : '') || activeSelfUpdate?.last_failure_code || ''
      : activeSelfUpdate?.last_failure_code || '';
  if (serverExplicitRecovery) {
    if (
      latchedRecoveryState.scope !== connectionScope ||
      !latchedRecoveryState.active ||
      latchedRecoveryState.failureCode !== explicitRecoveryCode
    ) {
      setLatchedRecoveryState({
        scope: connectionScope,
        active: true,
        failureCode: explicitRecoveryCode,
      });
    }
  } else if (
    serverExplicitNonRecovery &&
    latchedRecovery.active &&
    latchedRecovery.latchedOverBase !== activeSelfUpdate
  ) {
    setLatchedRecoveryState({ scope: connectionScope, active: false, failureCode: '' });
  }
  const recoveryRequired = serverExplicitRecovery || latchedRecovery.active;
  const recoveryFailureCode =
    (serverExplicitRecovery ? explicitRecoveryCode : '') || latchedRecovery.failureCode;
  const recoveryLocked = recoveryRequired;
  const ambiguousLocked = Boolean(ambiguousSwitch) || reconnectTimedOut;
  const upgradeAllowed = !failed && !stale && !recoveryLocked;
  const info = available && status?.state === 'update_available' ? status.target : undefined;
  const state = status?.state || (available ? 'loading' : 'unavailable');
  const channel =
    status && ['stable', 'rc', 'beta'].includes(status.channel) ? status.channel : 'auto';
  const checkedAt = status?.last_success_at ? new Date(status.last_success_at) : null;
  const checkedTime =
    checkedAt && Number.isFinite(checkedAt.getTime()) && checkedAt.getUTCFullYear() > 1
      ? formatDateTime(checkedAt, i18n.language)
      : '';
  const currentVersion =
    status?.current_version ||
    (available ? t('manager_updates.loading') : t('manager_updates.unavailable'));
  const runningSlot =
    activeSelfUpdate?.supported === true
      ? activeSelfUpdate.active_slot || ''
      : status?.active_slot || activeSelfUpdate?.active_slot || '';
  const baseImageVersion = status?.base_image_version || activeSelfUpdate?.base_version || '';

  const stagedSlots = useMemo(() => {
    const base = Array.isArray(activeSelfUpdate?.staged_slots)
      ? activeSelfUpdate.staged_slots
      : [];
    if (optimisticStaged && !base.includes(optimisticStaged)) {
      return [...base, optimisticStaged];
    }
    return base;
  }, [activeSelfUpdate?.staged_slots, optimisticStaged]);

  const targetVersion = info?.release.version ?? '';
  const hostPlatform = status?.host_platform;
  const matchedSlotAsset = useMemo(
    () => findMatchedSlotAsset(info?.distribution.slot?.assets, hostPlatform),
    [info?.distribution.slot?.assets, hostPlatform]
  );
  const targetHasSlotAsset = Boolean(matchedSlotAsset);
  const directSlotUpgradeReady = Boolean(
    available &&
      info &&
      upgradeAllowed &&
      status?.upgrade_action === 'direct' &&
      !info.update.breaking &&
      !info.update.migration_required &&
      activeSelfUpdate?.supported &&
      targetHasSlotAsset
  );

  const liveObservedCurrentVersion = activeLiveSelf ? liveSelfUpdate?.currentVersion : undefined;
  const effectiveRunningVersion =
    runningSlot && compareSemver(runningSlot, runningSlot) !== null
      ? runningSlot
      : (activeSelfUpdate?.supported === true ? activeSelfUpdate.running_version : undefined) ||
        liveObservedCurrentVersion ||
        status?.current_version ||
        '';
  const observedRunningVersion =
    liveObservedCurrentVersion || status?.current_version || effectiveRunningVersion;

  const manualRollbackSuppressedVersion =
    manualRollbackSuppressed && manualRollbackSuppressed.scope === connectionScope
      ? manualRollbackSuppressed.version
      : null;

  const stagedSlotItems = useMemo<StagedSlotItem[]>(() => {
    const sorted = [...stagedSlots].sort((a, b) => compareSemver(b, a) ?? (b < a ? -1 : 1));
    return sorted.map((ver) => {
      const cmp = effectiveRunningVersion ? compareSemver(ver, effectiveRunningVersion) : null;
      const isRunning = Boolean(
        (runningSlot && ver === runningSlot) ||
          (activeSelfUpdate?.active_slot && ver === activeSelfUpdate.active_slot)
      );
      const isProtected = Boolean(
        isRunning ||
          (effectiveRunningVersion && ver === effectiveRunningVersion) ||
          (activeSelfUpdate?.active_slot && ver === activeSelfUpdate.active_slot) ||
          (activeSelfUpdate?.rollback_target_version &&
            ver === activeSelfUpdate.rollback_target_version)
      );
      const isFailedRolledBack = Boolean(
        activeSelfUpdate?.state === 'rolled_back' &&
          activeSelfUpdate.last_rolled_back_slot &&
          ver === activeSelfUpdate.last_rolled_back_slot &&
          optimisticStaged !== ver
      );
      return {
        version: ver,
        isNewer: cmp !== null && cmp > 0,
        isRunning,
        isProtected,
        isFailedRolledBack,
      };
    });
  }, [
    stagedSlots,
    effectiveRunningVersion,
    runningSlot,
    activeSelfUpdate?.active_slot,
    activeSelfUpdate?.rollback_target_version,
    activeSelfUpdate?.state,
    activeSelfUpdate?.last_rolled_back_slot,
    optimisticStaged,
  ]);

  const promotableNewerStagedSlots = useMemo(
    () =>
      stagedSlotItems.filter(
        (item) =>
          item.isNewer &&
          !item.isFailedRolledBack &&
          item.version !== manualRollbackSuppressedVersion
      ),
    [stagedSlotItems, manualRollbackSuppressedVersion]
  );
  const offlineStagedTarget = promotableNewerStagedSlots[0]?.version ?? '';
  const newerStagedCount = promotableNewerStagedSlots.length;
  const isTargetStaged = Boolean(
    targetVersion && promotableNewerStagedSlots.some((item) => item.version === targetVersion)
  );

  const readyToActivateVersion = isTargetStaged
    ? targetVersion
    : !directSlotUpgradeReady && offlineStagedTarget
      ? offlineStagedTarget
      : offlineStagedTarget &&
          targetVersion &&
          (compareSemver(offlineStagedTarget, targetVersion) ?? -1) >= 0
        ? offlineStagedTarget
        : '';

  const trialRollbackKey =
    activeSelfUpdate?.state === 'rolled_back' && activeSelfUpdate.last_rolled_back_slot
      ? `${connectionScope}:${activeSelfUpdate?.last_attempt_id || ''}:${activeSelfUpdate.last_rolled_back_slot}`
      : null;
  const showTrialRollbackBanner = Boolean(
    !recoveryRequired &&
      activeSelfUpdate?.state === 'rolled_back' &&
      activeSelfUpdate.last_rolled_back_slot &&
      trialRollbackKey !== dismissedTrialRollbackKey
  );
  const activePrepareOp = activeSelfUpdate?.prepare_operation ?? null;
  const preparingAsync = isInProgressPhase(activePrepareOp?.phase);
  const activeFailedPrepareSignature =
    activePrepareOp?.phase === 'failed'
      ? `${activePrepareOp.id ?? ''}:${activePrepareOp.target_version ?? ''}:${activePrepareOp.error_code ?? ''}:${activePrepareOp.error_detail ?? ''}`
      : '';
  const dismissFailedPrepareOp = useCallback(() => {
    if (!activeFailedPrepareSignature) {
      return;
    }
    setDismissedFailedPrepareOp({
      scope: connectionScope,
      signature: activeFailedPrepareSignature,
    });
  }, [activeFailedPrepareSignature, connectionScope]);
  const hydratedPrepareError = useMemo(() => {
    if (slotError || slotBusy || !activePrepareOp || activePrepareOp.phase !== 'failed') {
      return null;
    }
    if (
      dismissedFailedPrepareOp &&
      dismissedFailedPrepareOp.scope === connectionScope &&
      dismissedFailedPrepareOp.signature === activeFailedPrepareSignature
    ) {
      return null;
    }
    return extractPrepareOpError(activePrepareOp);
  }, [
    slotError,
    slotBusy,
    activePrepareOp,
    dismissedFailedPrepareOp,
    connectionScope,
    activeFailedPrepareSignature,
  ]);
  const effectiveSlotError = slotError ?? hydratedPrepareError;
  const preparePollTargetRef = useRef<string | null>(null);
  const preparePollOpIdRef = useRef<string | null>(null);

  // Determine trial countdown deadline & live ticking state.
  const parsedTrialDeadline = useMemo(() => {
    const raw = activeSelfUpdate?.trial_deadline_at;
    if (!raw) return null;
    const ms = Date.parse(raw);
    return Number.isFinite(ms) ? ms : null;
  }, [activeSelfUpdate?.trial_deadline_at]);

  const pendingServerSwitch = Boolean(activeSelfUpdate?.active_attempt_id);
  // A standalone trial is only verified once the running version actually equals the
  // target and the projected attempt matches. While the launcher still runs the old
  // version and merely projects an in-memory pendingSwitch (state: 'trial',
  // active_slot: target, current_version: old), this stays false so no countdown is
  // shown ahead of the real restart.
  const expectedTrialTarget =
    reconnect?.targetVersion ||
    activeSelfUpdate?.activation_operation?.target_version?.trim() ||
    activeSelfUpdate?.active_slot?.trim() ||
    '';
  const expectedTrialAttemptId =
    reconnect?.attemptId ||
    activeSelfUpdate?.activation_operation?.attempt_id?.trim() ||
    activeSelfUpdate?.active_attempt_id?.trim() ||
    '';
  const verifiedTargetTrial = Boolean(
    activeSelfUpdate?.supported === true &&
      activeSelfUpdate.state === 'trial' &&
      expectedTrialTarget &&
      Boolean(observedRunningVersion) &&
      observedRunningVersion === expectedTrialTarget &&
      (!expectedTrialAttemptId ||
        activeSelfUpdate.active_attempt_id === expectedTrialAttemptId)
  );
  const inTrialPhase = Boolean(reconnect?.phase === 'trial' || verifiedTargetTrial);
  const inFocusedTrialOrReconnect = Boolean(
    reconnect || activeSelfUpdate?.state === 'trial' || pendingServerSwitch
  );
  const mutationLocked = Boolean(
    slotBusy ||
      switchSubmitting ||
      inFocusedTrialOrReconnect ||
      asyncActivationLocked ||
      recoveryLocked ||
      ambiguousLocked
  );
  const cpaMutationLocked = Boolean(
    switchSubmitting ||
      recoveryLocked ||
      inFocusedTrialOrReconnect ||
      asyncActivationLocked ||
      ambiguousLocked
  );
  cpaMutationLockedRef.current = cpaMutationLocked;
  liveActivationGateRef.current = {
    scope: connectionScope,
    gen: connectionGen,
    connectionBase,
    connectionKey,
    hasConnection,
    locked:
      (switchSubmittingSyncOpRef.current?.scope === connectionScope &&
        switchSubmittingSyncOpRef.current?.gen === connectionGen) ||
      switchSubmitting ||
      inFocusedTrialOrReconnect ||
      asyncActivationLocked ||
      recoveryLocked ||
      ambiguousLocked,
  };
  const cpaCheck = cpa.check;
  const cpaMode = cpa.status?.mode;
  const cpaState = cpa.status?.state;
  const cpaStale = Boolean(cpa.status?.stale);
  const cpaLastError = cpa.status?.last_error;
  const cpaAutoCheckScope = `${connectionScope}::${cpa.scope}`;

  useEffect(() => {
    if (
      cpa.available &&
      cpa.initialized &&
      cpaMode === 'embedded' &&
      cpa.canCheck &&
      !cpa.busy &&
      !cpaMutationLocked &&
      !cpa.statusError &&
      !cpaLastError &&
      (cpaState === 'never_checked' || cpaStale) &&
      autoCheckedCPAScopeRef.current !== cpaAutoCheckScope
    ) {
      autoCheckedCPAScopeRef.current = cpaAutoCheckScope;
      void cpaCheck();
    }
  }, [
    cpa.available,
    cpa.initialized,
    cpaMode,
    cpa.canCheck,
    cpa.busy,
    cpaMutationLocked,
    cpa.statusError,
    cpaLastError,
    cpaState,
    cpaStale,
    cpaAutoCheckScope,
    cpaCheck,
  ]);

  const trialDeadlineMs =
    parsedTrialDeadline ??
    (inTrialPhase && reconnect
      ? reconnect.startedAt + reconnect.trialTimeoutSeconds * 1000
      : null);

  const showTrialCountdown = Boolean(inTrialPhase && trialDeadlineMs !== null);

  useEffect(() => {
    if (!showTrialCountdown) return;
    let cancelled = false;
    void Promise.resolve().then(() => {
      if (!cancelled) setNowMs(Date.now());
    });
    const interval = globalThis.setInterval(() => {
      setNowMs(Date.now());
    }, 1_000);
    return () => {
      cancelled = true;
      globalThis.clearInterval(interval);
    };
  }, [showTrialCountdown, trialDeadlineMs]);

  const trialRemainingSeconds =
    showTrialCountdown && trialDeadlineMs !== null
      ? Math.max(0, Math.ceil((trialDeadlineMs - nowMs) / 1000))
      : null;

  useEffect(() => {
    if (!asyncActivationInProgress) return;
    let cancelled = false;
    void Promise.resolve().then(() => {
      if (!cancelled) setNowMs(Date.now());
    });
    const interval = globalThis.setInterval(() => {
      setNowMs(Date.now());
    }, 1_000);
    return () => {
      cancelled = true;
      globalThis.clearInterval(interval);
    };
  }, [asyncActivationInProgress, asyncActivation?.attemptId]);

  // Poll prepare operation while running asynchronously.
  const pollingPrepare = preparingAsync || activePrepareWatch;
  useEffect(() => {
    if (!pollingPrepare || !hasConnection) return;

    let cancelled = false;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;

    const tick = async () => {
      if (cancelled) return;
      try {
        const obs = beginSelfObservation();
        const next = await fetchManagerUpdateStatus(
          connectionBase,
          connectionKey,
          controller.signal
        );
        const nextSelf = next.self_update;
        if (!nextSelf || !nextSelf.supported) {
          if (!cancelled) {
            timer = setTimeout(() => void tick(), PREPARE_POLL_INTERVAL_MS);
          }
          return;
        }
        const accepted = applyLiveSelfUpdate(obs, nextSelf, next.current_version);
        if (!accepted) {
          if (!cancelled) {
            timer = setTimeout(() => void tick(), PREPARE_POLL_INTERVAL_MS);
          }
          return;
        }
        const op = nextSelf.prepare_operation;
        if (!op) {
          preparePollOpIdRef.current = null;
          autoActivateTargetRef.current = null;
          setOptimisticStagedState((prev) => (prev?.scope === connectionScope ? null : prev));
          setActivePrepareWatch(false);
          setSlotBusyOp((prev) => (prev?.scope === connectionScope ? null : prev));
          await refresh();
          return;
        }
        const trackedOpId = preparePollOpIdRef.current;
        const opIdMismatched = Boolean(trackedOpId && op.id && op.id !== trackedOpId);
        if (opIdMismatched) {
          autoActivateTargetRef.current = null;
        }
        if (op && !isInProgressPhase(op.phase)) {
          preparePollOpIdRef.current = null;
          setActivePrepareWatch(false);
          setSlotBusyOp((prev) => (prev?.scope === connectionScope ? null : prev));
          if (op.phase === 'failed') {
            autoActivateTargetRef.current = null;
            setSlotError(extractPrepareOpError(op));
          } else if (op.phase === 'succeeded' && !opIdMismatched) {
            const ver = op.target_version || preparePollTargetRef.current || targetVersion;
            const stagedList = Array.isArray(nextSelf.staged_slots) ? nextSelf.staged_slots : [];
            const authoritativelyStaged = Boolean(
              op.target_version ? stagedList.includes(op.target_version) : ver && stagedList.includes(ver)
            );
            const capturedAutoTarget = authoritativelyStaged
              ? autoActivateTargetRef.current
              : null;
            autoActivateTargetRef.current = null;
            setSlotError(null);
            if (authoritativelyStaged) {
              const stagedVer = op.target_version || ver;
              setManualRollbackSuppressed((prev) =>
                prev?.version === stagedVer ? null : prev
              );
              setOptimisticStagedState({
                scope: connectionScope,
                gen: connectionGenRef.current,
                version: stagedVer,
              });
              setDrawerOpen(false);
              await refresh();
              if (
                mountedRef.current &&
                capturedAutoTarget &&
                capturedAutoTarget.scope === liveActivationGateRef.current.scope &&
                capturedAutoTarget.gen === liveActivationGateRef.current.gen &&
                capturedAutoTarget.gen === connectionGenRef.current &&
                capturedAutoTarget.version === stagedVer &&
                !liveActivationGateRef.current.locked
              ) {
                await executeSlotActivationRef.current?.(
                  stagedVer,
                  capturedAutoTarget.scope,
                  capturedAutoTarget.gen
                );
              }
              return;
            }
            if (ver) {
              setOptimisticStagedState((prev) =>
                prev?.scope === connectionScope && prev.version === ver ? null : prev
              );
            }
          } else {
            autoActivateTargetRef.current = null;
          }
          await refresh();
          return;
        }
      } catch {
        // Keep polling transiently while prepare runs.
      }
      if (!cancelled) {
        timer = setTimeout(() => void tick(), PREPARE_POLL_INTERVAL_MS);
      }
    };

    timer = setTimeout(() => void tick(), PREPARE_POLL_INTERVAL_MS);
    return () => {
      cancelled = true;
      controller.abort();
      clearTimeout(timer);
    };
  }, [pollingPrepare, hasConnection, connectionBase, connectionKey, connectionScope, refresh, targetVersion, beginSelfObservation, applyLiveSelfUpdate]);

  // Poll reconnect / trial progress after local activate or rollback action.
  const reconnectScope = reconnect?.scope;
  const reconnectAction = reconnect?.action;
  const reconnectTarget = reconnect?.targetVersion;
  const reconnectRolledBackFromSlot = reconnect?.rolledBackFromSlot ?? '';
  const reconnectAttemptId = reconnect?.attemptId ?? '';
  const reconnectLegacyNoAttemptId = Boolean(reconnect?.legacyNoAttemptId);
  const reconnectStartedAt = reconnect?.startedAt;

  useEffect(() => {
    if (
      !reconnectScope ||
      reconnectScope !== connectionScope ||
      !reconnectAction ||
      !reconnectTarget ||
      !reconnectStartedAt ||
      !hasConnection
    ) {
      return;
    }

    let cancelled = false;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;

    const scheduleNext = () => {
      if (cancelled || connectionScopeRef.current !== reconnectScope) return;
      if (Date.now() - reconnectStartedAt >= RECONNECT_TIMEOUT_MS) {
        setReconnectState((prev) => (prev?.scope === reconnectScope ? null : prev));
        setReconnectTimedOutScope(reconnectScope);
        setAmbiguousSwitchState({
          scope: reconnectScope,
          action: reconnectAction,
          targetVersion: reconnectTarget,
          attemptId: reconnectAttemptId,
          legacyNoAttemptId: reconnectLegacyNoAttemptId,
        });
        return;
      }
      timer = setTimeout(() => void poll(), RECONNECT_POLL_INTERVAL_MS);
    };

    const poll = async () => {
      if (cancelled || connectionScopeRef.current !== reconnectScope) return;
      if (Date.now() - reconnectStartedAt >= RECONNECT_TIMEOUT_MS) {
        setReconnectState((prev) => (prev?.scope === reconnectScope ? null : prev));
        setReconnectTimedOutScope(reconnectScope);
        setAmbiguousSwitchState({
          scope: reconnectScope,
          action: reconnectAction,
          targetVersion: reconnectTarget,
          attemptId: reconnectAttemptId,
          legacyNoAttemptId: reconnectLegacyNoAttemptId,
        });
        return;
      }
      try {
        const obs = beginSelfObservation();
        const next = await fetchManagerUpdateStatus(
          connectionBase,
          connectionKey,
          controller.signal,
          !reconnectLegacyNoAttemptId && reconnectAttemptId ? reconnectAttemptId : undefined
        );
        if (cancelled) return;
        const nextSelf = next.self_update;
        if (nextSelf?.supported === true) {
          const accepted = applyLiveSelfUpdate(obs, nextSelf, next.current_version);
          if (!accepted) {
            scheduleNext();
            return;
          }
        }
        setNowMs(Date.now());
        if (reconnectAction === 'activate') {
          const operation = nextSelf?.activation_operation;
          const operationMatchesAttempt = Boolean(
            operation &&
              ((Boolean(reconnectAttemptId) && operation.attempt_id === reconnectAttemptId) ||
                (!reconnectAttemptId && !operation.attempt_id))
          );
          if (operation && operationMatchesAttempt) {
            const operationTarget =
              (typeof operation.target_version === 'string'
                ? operation.target_version.trim()
                : '') || reconnectTarget;
            if (operation.phase === 'recovery_required') {
              setReconnectState((prev) => (prev?.scope === reconnectScope ? null : prev));
              setReconnectTimedOutScope((prev) => (prev === reconnectScope ? null : prev));
              setLatchedRecoveryState({
                scope: reconnectScope,
                active: true,
                failureCode:
                  typeof operation.error_code === 'string' ? operation.error_code.trim() : '',
              });
              await refresh();
              return;
            }
            if (operation.phase === 'unknown') {
              setReconnectState((prev) => (prev?.scope === reconnectScope ? null : prev));
              setReconnectTimedOutScope((prev) => (prev === reconnectScope ? null : prev));
              setAmbiguousSwitchState({
                scope: reconnectScope,
                action: 'activate',
                targetVersion: operationTarget,
                attemptId: operation.attempt_id || '',
              });
              if (
                (typeof operation.error_code === 'string' && operation.error_code.trim()) ||
                (typeof operation.error_message === 'string' && operation.error_message.trim())
              ) {
                setSlotError(extractOperationErrorState(operation));
              }
              await refresh();
              return;
            }
            if (operation.phase === 'failed' && operation.write_hold_active !== true) {
              setReconnectState((prev) => (prev?.scope === reconnectScope ? null : prev));
              setReconnectTimedOutScope((prev) => (prev === reconnectScope ? null : prev));
              setSlotError(activationOperationError(operation));
              await refresh();
              return;
            }
          }
          const matchesAttempt =
            Boolean(reconnectAttemptId) &&
            nextSelf?.supported === true &&
            nextSelf.last_attempt_id === reconnectAttemptId;
          if (
            matchesAttempt &&
            (nextSelf.last_rolled_back_slot === reconnectTarget ||
              nextSelf.state === 'recovery_required')
          ) {
            setReconnectState((prev) => (prev?.scope === reconnectScope ? null : prev));
            setReconnectTimedOutScope((prev) => (prev === reconnectScope ? null : prev));
            setOptimisticStagedState((prev) => (prev?.scope === reconnectScope ? null : prev));
            await refresh();
            return;
          }
        } else if (
          nextSelf?.supported === true &&
          nextSelf.state === 'recovery_required' &&
          (!reconnectAttemptId || nextSelf.last_attempt_id === reconnectAttemptId)
        ) {
          setReconnectState((prev) => (prev?.scope === reconnectScope ? null : prev));
          setReconnectTimedOutScope((prev) => (prev === reconnectScope ? null : prev));
          setOptimisticStagedState((prev) => (prev?.scope === reconnectScope ? null : prev));
          await refresh();
          return;
        }

        if (next.current_version === reconnectTarget) {
          if (nextSelf?.state === 'trial') {
            const trialMatches =
              reconnectAction === 'activate' &&
              Boolean(reconnectAttemptId) &&
              nextSelf.supported === true &&
              nextSelf.active_attempt_id === reconnectAttemptId;
            if (trialMatches) {
              setReconnectState((prev) =>
                prev &&
                prev.scope === reconnectScope &&
                prev.targetVersion === reconnectTarget &&
                prev.phase !== 'trial'
                  ? { ...prev, phase: 'trial' }
                  : prev
              );
            }
            scheduleNext();
            return;
          }
          const rollbackVerified =
            reconnectAction === 'rollback' &&
            nextSelf?.supported === true &&
            Boolean(nextSelf.state) &&
            nextSelf.state !== 'trial' &&
            nextSelf.state !== 'recovery_required' &&
            !nextSelf.active_attempt_id &&
            (reconnectLegacyNoAttemptId ||
              (Boolean(reconnectAttemptId) && nextSelf.last_attempt_id === reconnectAttemptId));
          const activateCommitted =
            reconnectAction === 'activate' &&
            Boolean(reconnectAttemptId) &&
            nextSelf?.supported === true &&
            nextSelf.state === 'committed' &&
            !nextSelf.active_attempt_id &&
            nextSelf.last_attempt_id === reconnectAttemptId;
          if (nextSelf?.state !== 'recovery_required' && (activateCommitted || rollbackVerified)) {
            if (reconnectAction === 'rollback' && reconnectRolledBackFromSlot) {
              setManualRollbackSuppressed({
                scope: connectionScopeRef.current,
                version: reconnectRolledBackFromSlot,
              });
            }
            setReconnectState((prev) => (prev?.scope === reconnectScope ? null : prev));
            setReconnectTimedOutScope((prev) => (prev === reconnectScope ? null : prev));
            setAmbiguousSwitchState((prev) => (prev?.scope === reconnectScope ? null : prev));
            setOptimisticStagedState((prev) => (prev?.scope === reconnectScope ? null : prev));
            setSlotCompletedState({
              scope: reconnectScope,
              gen: connectionGenRef.current,
              action: reconnectAction,
              version: reconnectTarget,
            });
            void refreshMaintenanceRef.current();
            await refresh();
            return;
          }
        }
      } catch {
        // Expected during restart / 503 trial hold / connection reset.
      }

      scheduleNext();
    };
    timer = setTimeout(() => void poll(), RECONNECT_POLL_INTERVAL_MS);
    return () => {
      cancelled = true;
      controller.abort();
      clearTimeout(timer);
    };
  }, [
    reconnectScope,
    connectionScope,
    reconnectAction,
    reconnectTarget,
    reconnectRolledBackFromSlot,
    reconnectAttemptId,
    reconnectLegacyNoAttemptId,
    reconnectStartedAt,
    hasConnection,
    connectionBase,
    connectionKey,
    refresh,
    beginSelfObservation,
    applyLiveSelfUpdate,
  ]);

  // Automatically observe standalone trial window after browser refresh.
  const observingStandaloneTrial = Boolean(
    !reconnect &&
      !asyncActivation &&
      hasConnection &&
      (activeSelfUpdate?.state === 'trial' || pendingServerSwitch)
  );
  const observedWasTrial = activeSelfUpdate?.state === 'trial';
  const observedTrialAttemptId = activeSelfUpdate?.active_attempt_id || '';
  const observedTrialTarget = activeSelfUpdate?.active_slot || effectiveRunningVersion || '';

  const isVerifiedAmbiguousTerminal = useCallback(
    (
      current: {
        action: 'activate' | 'rollback';
        targetVersion: string;
        sourceSlot?: string;
        attemptId: string;
        legacyNoAttemptId?: boolean;
      },
      verifiedSelf: SelfUpdateStatus | undefined,
      verifiedRunningVersion?: string
    ): boolean => {
      if (!verifiedSelf) {
        return false;
      }
      const activationOp = verifiedSelf.activation_operation;
      const hasActiveSwitch = Boolean(verifiedSelf.active_attempt_id);
      const canTrustFailedOperation =
        verifiedSelf.supported === true || Boolean(verifiedSelf.observation_error);
      // Fail closed on any non-terminal operation for this attempt: the backend
      // projects `unknown` (e.g. `handoff_outcome_unverified`) when the handoff
      // cannot be verified, which must never unlock the ambiguous read-only lock.
      const operationScoped =
        Boolean(activationOp) &&
        ((Boolean(current.attemptId) &&
          typeof activationOp?.attempt_id === 'string' &&
          activationOp.attempt_id === current.attemptId) ||
          (!current.attemptId && !activationOp?.attempt_id));
      if (
        activationOp &&
        operationScoped &&
        (activationOp.phase === 'unknown' ||
          activationOp.write_hold_active === true ||
          isInProgressActivationPhase(activationOp.phase) ||
          activationOp.phase === 'trial')
      ) {
        return false;
      }
      if (
        activationOp &&
        operationScoped &&
        canTrustFailedOperation &&
        current.action === 'activate' &&
        Boolean(current.attemptId) &&
        activationOp.phase === 'failed' &&
        verifiedSelf.state !== 'recovery_required' &&
        verifiedSelf.state !== 'trial' &&
        !hasActiveSwitch
      ) {
        return true;
      }
      if (verifiedSelf.supported !== true) {
        return false;
      }
      if (!verifiedSelf.state || verifiedSelf.state === 'trial' || hasActiveSwitch) {
        return false;
      }
      if (verifiedSelf.state === 'recovery_required') {
        return true;
      }
      if (current.legacyNoAttemptId && current.action === 'rollback') {
        const runningVer = verifiedSelf.running_version || verifiedRunningVersion || '';
        return Boolean(runningVer) && runningVer === current.targetVersion;
      }
      if (current.action === 'activate') {
        const runningVer = verifiedSelf.running_version || verifiedRunningVersion || '';
        const activeSlot =
          typeof verifiedSelf.active_slot === 'string' ? verifiedSelf.active_slot.trim() : '';
        const attemptMatches =
          Boolean(current.attemptId) && verifiedSelf.last_attempt_id === current.attemptId;
        if (verifiedSelf.state === 'committed') {
          return (
            attemptMatches &&
            Boolean(runningVer) &&
            runningVer === current.targetVersion &&
            (!activeSlot || activeSlot === current.targetVersion)
          );
        }
        if (verifiedSelf.state === 'rolled_back') {
          return attemptMatches && Boolean(runningVer) && runningVer !== current.targetVersion;
        }
      }
      return Boolean(current.attemptId) && verifiedSelf.last_attempt_id === current.attemptId;
    },
    []
  );

  // Restore async activation observation after page refresh or re-login.
  useEffect(() => {
    if (!hasConnection) return;
    if (asyncActivation) return;
    if (reconnect) return;
    if (ambiguousSwitch) return;
    const operation = activeSelfUpdate?.activation_operation;
    if (!operation) {
      return;
    }
    const attemptId =
      typeof operation.attempt_id === 'string' ? operation.attempt_id.trim() : '';
    // A verified standalone trial projects a different attempt than the persisted
    // activation operation only when it is genuinely another independent trial; in
    // that case this recovery pass must not hijack it. A missing observed attempt id,
    // or the same attempt id, must still flow through recovery (e.g. degraded
    // snapshots that omit active_attempt_id).
    const differentObservedTrialAttempt = Boolean(
      observedTrialAttemptId && attemptId && observedTrialAttemptId !== attemptId
    );
    const targetVersion =
      (typeof operation.target_version === 'string' ? operation.target_version.trim() : '') ||
      activeSelfUpdate?.active_slot ||
      '';
    if (operation.phase === 'recovery_required') {
      setLatchedRecoveryState({
        scope: connectionScope,
        active: true,
        failureCode:
          typeof operation.error_code === 'string' ? operation.error_code.trim() : '',
      });
      return;
    }
    if (recoveryRequired) return;
    if (operation.phase === 'unknown') {
      // A state-corrupt projection without an attempt id is not correlated to a
      // single attempt: keep the ambiguous read-only lock and surface the error
      // instead of correlating a fresh attempt id derived from recovered state.
      const unscopedStateCorrupt = isUnscopedStateCorruptOperation(operation);
      setAmbiguousSwitchState({
        scope: connectionScope,
        action: 'activate',
        targetVersion,
        attemptId: unscopedStateCorrupt ? '' : attemptId,
      });
      if (unscopedStateCorrupt) {
        setSlotError(extractOperationErrorState(operation, 'activation_state_corrupt'));
      } else if (
        (typeof operation.error_code === 'string' && operation.error_code.trim()) ||
        (typeof operation.error_message === 'string' && operation.error_message.trim())
      ) {
        setSlotError(extractOperationErrorState(operation));
      }
      return;
    }
    if (differentObservedTrialAttempt) return;
    if (
      (operation.phase === 'activating' && operation.handoff_confirmed === true) ||
      operation.phase === 'trial'
    ) {
      const restoredTargetTrial = Boolean(
        activeSelfUpdate?.supported === true &&
          activeSelfUpdate.state === 'trial' &&
          attemptId &&
          activeSelfUpdate.active_attempt_id === attemptId &&
          targetVersion &&
          Boolean(observedRunningVersion) &&
          observedRunningVersion === targetVersion
      );
      setReconnectState({
        scope: connectionScope,
        action: 'activate',
        targetVersion,
        attemptId: attemptId || undefined,
        startedAt: Date.now(),
        trialTimeoutSeconds: 60,
        phase: restoredTargetTrial ? 'trial' : 'polling',
      });
      return;
    }
    if (!attemptId) {
      return;
    }
    if (operation.phase === 'failed' && operation.write_hold_active === true) {
      setAmbiguousSwitchState({
        scope: connectionScope,
        action: 'activate',
        targetVersion,
        attemptId,
      });
      return;
    }
    if (!isObservedActivationPhase(operation.phase)) {
      return;
    }
    const startedAtMs = parseActivationTimestamp(operation.started_at) ?? Date.now();
    assignAsyncActivation({
      scope: connectionScope,
      gen: connectionGen,
      attemptId,
      targetVersion,
      phase: operation.phase,
      revision:
        typeof operation.revision === 'number' && Number.isFinite(operation.revision)
          ? operation.revision
          : 0,
      startedAtMs,
      phaseStartedAtMs: parseActivationTimestamp(operation.phase_started_at) ?? startedAtMs,
      operation,
      observationError:
        typeof activeSelfUpdate?.observation_error === 'string'
          ? activeSelfUpdate.observation_error.trim()
          : '',
      trialTimeoutSeconds: 60,
    });
  }, [
    activeSelfUpdate,
    ambiguousSwitch,
    asyncActivation,
    assignAsyncActivation,
    connectionGen,
    connectionScope,
    observedRunningVersion,
    observedTrialAttemptId,
    hasConnection,
    recoveryRequired,
    reconnect,
  ]);

  const asyncActivationScope = asyncActivation?.scope;
  const asyncActivationAttemptId = asyncActivation?.attemptId;
  const asyncActivationGen = asyncActivation?.gen;

  // Poll async activation operation progress with monotonic revision/phase filtering.
  useEffect(() => {
    if (
      !asyncActivationScope ||
      !asyncActivationAttemptId ||
      asyncActivationScope !== connectionScope ||
      !hasConnection
    ) {
      return;
    }

    let cancelled = false;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;

    const scheduleNext = () => {
      if (cancelled || connectionScopeRef.current !== asyncActivationScope) return;
      const current = asyncActivationRef.current;
      if (
        !current ||
        current.scope !== asyncActivationScope ||
        current.attemptId !== asyncActivationAttemptId
      ) {
        return;
      }
      timer = setTimeout(() => void poll(), RECONNECT_POLL_INTERVAL_MS);
    };

    const poll = async () => {
      if (cancelled || connectionScopeRef.current !== asyncActivationScope) return;
      try {
        const obs = beginSelfObservation();
        const next = await fetchManagerUpdateStatus(
          connectionBase,
          connectionKey,
          controller.signal,
          asyncActivationAttemptId
        );
        if (cancelled) return;
        const current = asyncActivationRef.current;
        if (
          !current ||
          current.scope !== asyncActivationScope ||
          current.attemptId !== asyncActivationAttemptId ||
          (asyncActivationGen !== undefined && connectionGenRef.current !== asyncActivationGen)
        ) {
          return;
        }
        const nextSelf = next.self_update;
        const incomingOperation = nextSelf?.activation_operation ?? null;
        const observationError =
          typeof nextSelf?.observation_error === 'string'
            ? nextSelf.observation_error.trim()
            : '';
        let effectiveOperation = current.operation;
        if (incomingOperation && incomingOperation.attempt_id === asyncActivationAttemptId) {
          if (canAdvanceActivationOperation(current.operation, incomingOperation)) {
            effectiveOperation = incomingOperation;
          } else if (
            current.operation &&
            incomingOperation.revision === current.operation.revision &&
            incomingOperation.phase === current.operation.phase
          ) {
            effectiveOperation = current.operation;
          } else if (
            incomingOperation.revision === 1 &&
            isAuthoritativeResetOperation(incomingOperation, nextSelf, asyncActivationAttemptId)
          ) {
            // A revision-1 authoritative projection (corrupt state or launcher-synthesized
            // terminal/recovery operation) must converge instead of being dropped as stale.
            effectiveOperation = incomingOperation;
          } else {
            // Out-of-order or regressing response: ignore it without touching confirmed progress.
            scheduleNext();
            return;
          }
        } else if (incomingOperation && isUnscopedStateCorruptOperation(incomingOperation)) {
          // Corrupt persisted state without an attempt id must converge into the
          // read-only ambiguous lock instead of stalling observation forever.
          assignAsyncActivation(null);
          setAmbiguousSwitchState({
            scope: asyncActivationScope,
            action: 'activate',
            targetVersion:
              current.targetVersion ||
              (typeof incomingOperation.target_version === 'string'
                ? incomingOperation.target_version.trim()
                : '') ||
              (typeof nextSelf?.active_slot === 'string' ? nextSelf.active_slot.trim() : ''),
            attemptId: '',
          });
          setSlotError(extractOperationErrorState(incomingOperation, 'activation_state_corrupt'));
          await refresh();
          return;
        } else if (!incomingOperation && current.operation && nextSelf?.supported === true) {
          // An observation-only response must not erase confirmed operation progress.
          effectiveOperation = current.operation;
        }
        if (nextSelf?.supported === true) {
          const appliedSelf =
            effectiveOperation && effectiveOperation !== incomingOperation
              ? { ...nextSelf, activation_operation: effectiveOperation }
              : nextSelf;
          const accepted = applyLiveSelfUpdate(obs, appliedSelf, next.current_version);
          if (!accepted) {
            scheduleNext();
            return;
          }
        }
        setNowMs(Date.now());

        if (effectiveOperation && effectiveOperation.attempt_id === asyncActivationAttemptId) {
          const phase = effectiveOperation.phase;
          const progressed: AsyncActivationState = {
            ...current,
            phase,
            revision:
              typeof effectiveOperation.revision === 'number' &&
              Number.isFinite(effectiveOperation.revision)
                ? effectiveOperation.revision
                : current.revision,
            startedAtMs: parseActivationTimestamp(effectiveOperation.started_at) ?? current.startedAtMs,
            phaseStartedAtMs:
              parseActivationTimestamp(effectiveOperation.phase_started_at) ??
              current.phaseStartedAtMs,
            operation: effectiveOperation,
            observationError,
          };
          assignAsyncActivation(progressed);

          if (phase === 'recovery_required') {
            assignAsyncActivation(null);
            setLatchedRecoveryState({
              scope: asyncActivationScope,
              active: true,
              failureCode:
                typeof effectiveOperation.error_code === 'string'
                  ? effectiveOperation.error_code.trim()
                  : '',
            });
            setReconnectTimedOutScope((prev) => (prev === asyncActivationScope ? null : prev));
            await refresh();
            return;
          }
          if (phase === 'unknown') {
            assignAsyncActivation(null);
            setAmbiguousSwitchState({
              scope: asyncActivationScope,
              action: 'activate',
              targetVersion:
                current.targetVersion ||
                (typeof effectiveOperation.target_version === 'string'
                  ? effectiveOperation.target_version.trim()
                  : ''),
              attemptId: asyncActivationAttemptId,
            });
            if (
              (typeof effectiveOperation.error_code === 'string' &&
                effectiveOperation.error_code.trim()) ||
              (typeof effectiveOperation.error_message === 'string' &&
                effectiveOperation.error_message.trim())
            ) {
              setSlotError(extractOperationErrorState(effectiveOperation));
            }
            await refresh();
            return;
          }
          if (phase === 'failed') {
            if (effectiveOperation.write_hold_active === true) {
              assignAsyncActivation(null);
              setAmbiguousSwitchState({
                scope: asyncActivationScope,
                action: 'activate',
                targetVersion:
                  current.targetVersion ||
                  (typeof effectiveOperation.target_version === 'string'
                    ? effectiveOperation.target_version.trim()
                    : ''),
                attemptId: asyncActivationAttemptId,
              });
              if (
                (typeof effectiveOperation.error_code === 'string' &&
                  effectiveOperation.error_code.trim()) ||
                (typeof effectiveOperation.error_message === 'string' &&
                  effectiveOperation.error_message.trim())
              ) {
                setSlotError(extractOperationErrorState(effectiveOperation, 'activation_failed'));
              }
              await refresh();
              return;
            }
            assignAsyncActivation(null);
            setAmbiguousSwitchState((prev) =>
              prev?.scope === asyncActivationScope && prev.attemptId === asyncActivationAttemptId
                ? null
                : prev
            );
            setSlotError(activationOperationError(effectiveOperation));
            await refresh();
            return;
          }
          if (phase === 'rolled_back') {
            const rolledBackTarget =
              current.targetVersion ||
              (typeof effectiveOperation.target_version === 'string'
                ? effectiveOperation.target_version.trim()
                : '');
            assignAsyncActivation(null);
            setSlotError(null);
            setReconnectTimedOutScope((prev) => (prev === asyncActivationScope ? null : prev));
            setOptimisticStagedState((prev) =>
              prev?.scope === asyncActivationScope &&
              (!rolledBackTarget || prev.version === rolledBackTarget)
                ? null
                : prev
            );
            await refresh();
            return;
          }
          if (phase === 'committed') {
            const target =
              current.targetVersion ||
              (typeof effectiveOperation.target_version === 'string'
                ? effectiveOperation.target_version.trim()
                : '');
            const launcherCommitted =
              nextSelf?.supported === true &&
              nextSelf.state === 'committed' &&
              !nextSelf.active_attempt_id &&
              nextSelf.last_attempt_id === asyncActivationAttemptId &&
              (!target || next.current_version === target);
            if (launcherCommitted) {
              assignAsyncActivation(null);
              setSlotError(null);
              setReconnectTimedOutScope((prev) => (prev === asyncActivationScope ? null : prev));
              setAmbiguousSwitchState((prev) =>
                prev?.scope === asyncActivationScope && prev.attemptId === asyncActivationAttemptId
                  ? null
                  : prev
              );
              setOptimisticStagedState((prev) =>
                prev?.scope === asyncActivationScope &&
                (!target || prev.version === target)
                  ? null
                  : prev
              );
              setSlotCompletedState({
                scope: asyncActivationScope,
                gen: connectionGenRef.current,
                action: 'activate',
                version: target || next.current_version,
              });
              void refreshMaintenanceRef.current();
              await refresh();
              return;
            }
            assignAsyncActivation({ ...current, observationError });
            scheduleNext();
            return;
          }
          const reconnectTarget =
            current.targetVersion ||
            (typeof effectiveOperation.target_version === 'string'
              ? effectiveOperation.target_version.trim()
              : '');
          const launcherAttemptMatch = Boolean(
            nextSelf?.supported === true &&
              nextSelf.active_attempt_id &&
              nextSelf.active_attempt_id === asyncActivationAttemptId
          );
          const launcherTrial = Boolean(
            launcherAttemptMatch && nextSelf?.supported === true && nextSelf.state === 'trial'
          );
          if (
            (phase === 'activating' && effectiveOperation.handoff_confirmed === true) ||
            phase === 'trial' ||
            launcherTrial ||
            launcherAttemptMatch
          ) {
            assignAsyncActivation(null);
            setNowMs(Date.now());
            setReconnectState({
              scope: asyncActivationScope,
              action: 'activate',
              targetVersion: reconnectTarget,
              attemptId: asyncActivationAttemptId,
              startedAt: Date.now(),
              trialTimeoutSeconds: current.trialTimeoutSeconds,
              phase:
                nextSelf?.supported === true &&
                nextSelf.state === 'trial' &&
                nextSelf.active_attempt_id === asyncActivationAttemptId &&
                reconnectTarget &&
                next.current_version === reconnectTarget
                  ? 'trial'
                  : 'polling',
            });
            return;
          }
          scheduleNext();
          return;
        }

        const launcherAttemptMatchWithoutOperation = Boolean(
          nextSelf?.supported === true &&
            nextSelf.active_attempt_id &&
            nextSelf.active_attempt_id === asyncActivationAttemptId
        );
        if (launcherAttemptMatchWithoutOperation) {
          assignAsyncActivation(null);
          setNowMs(Date.now());
          setReconnectState({
            scope: asyncActivationScope,
            action: 'activate',
            targetVersion: current.targetVersion,
            attemptId: asyncActivationAttemptId,
            startedAt: Date.now(),
            trialTimeoutSeconds: current.trialTimeoutSeconds,
            phase:
              nextSelf?.supported === true &&
              nextSelf.state === 'trial' &&
              nextSelf.active_attempt_id === asyncActivationAttemptId &&
              current.targetVersion &&
              next.current_version === current.targetVersion
                ? 'trial'
                : 'polling',
          });
          return;
        }
        if (observationError !== current.observationError) {
          assignAsyncActivation({ ...current, observationError });
        }
      } catch {
        // Tolerate transient disconnects while the activation operation continues.
      }
      scheduleNext();
    };

    timer = setTimeout(() => void poll(), RECONNECT_POLL_INTERVAL_MS);
    return () => {
      cancelled = true;
      controller.abort();
      clearTimeout(timer);
    };
  }, [
    asyncActivationScope,
    asyncActivationAttemptId,
    asyncActivationGen,
    connectionScope,
    connectionBase,
    connectionKey,
    hasConnection,
    beginSelfObservation,
    applyLiveSelfUpdate,
    assignAsyncActivation,
    refresh,
  ]);

  useEffect(() => {
    if (!observingStandaloneTrial || !hasConnection) return;

    let cancelled = false;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;

    const poll = async () => {
      if (cancelled) return;
      try {
        const obs = beginSelfObservation();
        const next = await fetchManagerUpdateStatus(
          connectionBase,
          connectionKey,
          controller.signal,
          observedTrialAttemptId || ambiguousSwitchRef.current?.attemptId
        );
        if (cancelled) return;
        const nextSelf = next.self_update;
        if (!nextSelf || !nextSelf.supported || !nextSelf.state) {
          if (!cancelled) {
            timer = setTimeout(() => void poll(), RECONNECT_POLL_INTERVAL_MS);
          }
          return;
        }
        setNowMs(Date.now());
        if (nextSelf.state === 'trial' || Boolean(nextSelf.active_attempt_id)) {
          const sameAttemptInconsistent =
            observedWasTrial &&
            nextSelf.state !== 'trial' &&
            Boolean(observedTrialAttemptId) &&
            nextSelf.active_attempt_id === observedTrialAttemptId;
          if (!sameAttemptInconsistent) {
            applyLiveSelfUpdate(obs, nextSelf, next.current_version);
          }
          if (!cancelled) {
            timer = setTimeout(() => void poll(), RECONNECT_POLL_INTERVAL_MS);
          }
          return;
        }
        // A mismatched attempt (or any non-recovery terminal state) keeps polling; the
        // commit/rollback evidence below is re-evaluated on every subsequent poll.
        if (
          observedTrialAttemptId &&
          nextSelf.last_attempt_id !== observedTrialAttemptId &&
          nextSelf.state !== 'recovery_required'
        ) {
          if (!cancelled) {
            timer = setTimeout(() => void poll(), RECONNECT_POLL_INTERVAL_MS);
          }
          return;
        }
        if (observedWasTrial && nextSelf.state === 'committed') {
          // Only accept and declare completion with authoritative launcher commit
          // evidence for the observed attempt and running target; otherwise keep
          // the standalone trial observer alive and keep polling.
          const launcherCommittedTrial =
            nextSelf.supported === true &&
            nextSelf.state === 'committed' &&
            !nextSelf.active_attempt_id &&
            (!observedTrialAttemptId || nextSelf.last_attempt_id === observedTrialAttemptId) &&
            (!observedTrialTarget ||
              (Boolean(next.current_version) && next.current_version === observedTrialTarget));
          if (!launcherCommittedTrial) {
            if (!cancelled) {
              timer = setTimeout(() => void poll(), RECONNECT_POLL_INTERVAL_MS);
            }
            return;
          }
        }
        const accepted = applyLiveSelfUpdate(obs, nextSelf, next.current_version);
        if (!accepted) {
          if (!cancelled) {
            timer = setTimeout(() => void poll(), RECONNECT_POLL_INTERVAL_MS);
          }
          return;
        }
        if (observedWasTrial && nextSelf.state === 'committed') {
          setSlotCompletedState({
            scope: connectionScopeRef.current,
            gen: connectionGenRef.current,
            action: 'activate',
            version: nextSelf.active_slot || next.current_version || observedTrialTarget,
          });
          void refreshMaintenanceRef.current();
        }
        if (
          ambiguousSwitchRef.current &&
          isVerifiedAmbiguousTerminal(
            ambiguousSwitchRef.current,
            nextSelf,
            next.current_version
          )
        ) {
          const currentAmbiguous = ambiguousSwitchRef.current;
          if (
            currentAmbiguous.action === 'rollback' &&
            currentAmbiguous.sourceSlot &&
            nextSelf.state !== 'recovery_required'
          ) {
            setManualRollbackSuppressed({
              scope: connectionScopeRef.current,
              version: currentAmbiguous.sourceSlot,
            });
            setOptimisticStagedState((prev) =>
              prev?.scope === currentAmbiguous.scope && prev.version === currentAmbiguous.sourceSlot
                ? null
                : prev
            );
          }
          setAmbiguousSwitchState((prev) => (prev?.scope === currentAmbiguous.scope ? null : prev));
          setReconnectTimedOutScope((prev) => (prev === currentAmbiguous.scope ? null : prev));
          setSlotError(
            nextSelf.activation_operation?.attempt_id === currentAmbiguous.attemptId
              ? activationOperationError(nextSelf.activation_operation)
              : null
          );
        }
        await refresh();
        return;
      } catch {
        // Tolerate brief transient disconnect during trial check.
      }
      if (!cancelled) {
        timer = setTimeout(() => void poll(), RECONNECT_POLL_INTERVAL_MS);
      }
    };

    timer = setTimeout(() => void poll(), RECONNECT_POLL_INTERVAL_MS);
    return () => {
      cancelled = true;
      controller.abort();
      clearTimeout(timer);
    };
  }, [
    observingStandaloneTrial,
    observedWasTrial,
    observedTrialAttemptId,
    observedTrialTarget,
    hasConnection,
    connectionBase,
    connectionKey,
    beginSelfObservation,
    applyLiveSelfUpdate,
    refresh,
    isVerifiedAmbiguousTerminal,
  ]);

  // Inline upload & offline drawer file validation.
  const normalizedHostPlatform = normalizeHostPlatform(hostPlatform);
  const validateArchiveFile = (file: File | null): ArchiveFileValidationError | null => {
    if (!file) return null;
    if (file.size <= 0) return { key: 'manager_updates.slot_upload_file_empty' };
    if (file.size > MANAGER_SLOT_MAX_UPLOAD_BYTES) {
      return { key: 'manager_updates.slot_upload_file_too_large' };
    }
    const trimmedName = file.name.trim();
    if (/^cpamp-native-v2_/i.test(trimmedName)) {
      return { key: 'manager_updates.slot_upload_wrong_native_package' };
    }
    if (normalizedHostPlatform === 'linux/amd64' || normalizedHostPlatform === 'linux/arm64') {
      const slotArchMatch = SLOT_FILENAME_ARCH_RE.exec(trimmedName);
      if (slotArchMatch) {
        const actualPlatform = `linux/${slotArchMatch[1].toLowerCase()}`;
        if (actualPlatform !== normalizedHostPlatform) {
          return {
            key: 'manager_updates.slot_upload_arch_mismatch',
            values: { expected: normalizedHostPlatform, actual: actualPlatform },
          };
        }
      }
    }
    return null;
  };

  const inlineUploadError = validateArchiveFile(inlineUploadFile);
  const offlineUploadError = validateArchiveFile(offlineFile);

  const trimmedPrefix = cdnPrefix.trim();
  const cdnPrefixValid = trimmedPrefix !== '' && isValidHttpsCDNPrefix(trimmedPrefix);
  const cdnPresets = activeSelfUpdate?.cdn_presets?.length
    ? activeSelfUpdate.cdn_presets
    : DEFAULT_SLOT_CDN_PRESETS;
  const offlineDownloadGuidance = useMemo(
    () =>
      buildOfflineSlotDownloadGuidance({
        info,
        matchedSlotAsset,
        hostPlatform,
        cdnPresets,
        selectedCdnPrefix: trimmedPrefix,
      }),
    [info, matchedSlotAsset, hostPlatform, cdnPresets, trimmedPrefix]
  );
  const offlineVersionTrimmed = offlineVersion.trim();
  const offlineVersionValid = CANONICAL_TAG_RE.test(offlineVersionTrimmed);
  const detectedOfflineVersion = offlineFile
    ? (SLOT_FILENAME_VERSION_RE.exec(offlineFile.name.trim())?.[1] ?? '')
    : '';
  const offlineVersionAutoDetected = CANONICAL_TAG_RE.test(detectedOfflineVersion);

  const handleSelectOfflineFile = useCallback(
    (file: File | null) => {
      setOfflineFile(file);
      setSlotError(null);
      dismissFailedPrepareOp();
      if (!file) {
        setOfflineVersion('');
        return;
      }
      const match = SLOT_FILENAME_VERSION_RE.exec(file.name.trim());
      setOfflineVersion(match?.[1] ?? '');
    },
    [dismissFailedPrepareOp]
  );

  const handleClearOfflineFile = useCallback(() => {
    setOfflineFile(null);
    setOfflineVersion('');
  }, []);

  const handleChangeOfflineVersion = useCallback((value: string) => {
    setOfflineVersion(value);
  }, []);

  const handleInlineFileChange = (event: ChangeEvent<HTMLInputElement>) => {
    const file = event.target.files?.[0] ?? null;
    setInlineUploadFile(file);
    setSlotError(null);
    dismissFailedPrepareOp();
    try {
      event.target.value = '';
    } catch {
      // Ignore read-only synthetic event targets in tests.
    }
  };

  const executeSlotActivation = useCallback(
    async (version: string, expectedScope: string, expectedGen?: number) => {
      const gate = liveActivationGateRef.current;
      const latestSelf = readLatestVerifiedSelf() ?? selfUpdateRef.current;
      if (
        !mountedRef.current ||
        !gate.hasConnection ||
        gate.locked ||
        gate.scope !== expectedScope ||
        (expectedGen !== undefined &&
          (gate.gen !== expectedGen || connectionGenRef.current !== expectedGen)) ||
        Boolean(ambiguousSwitchRef.current) ||
        latestSelf?.state === 'recovery_required' ||
        latestSelf?.state === 'trial' ||
        Boolean(latestSelf?.active_attempt_id) ||
        (Array.isArray(latestSelf?.staged_slots) && !latestSelf.staged_slots.includes(version))
      ) {
        return;
      }
      const authoritativeSelf = latestSelf ?? selfUpdateRef.current;
      const asyncMode = Boolean(
        authoritativeSelf?.supported === true &&
          authoritativeSelf.capabilities?.includes('async_activation_v1')
      );
      const requestAttemptId = createSlotAttemptId();
      const opGen = gate.gen;
      const opToken = ++localSlotOpSeqRef.current;
      const isCurrentSwitchOwner = () =>
        mountedRef.current &&
        connectionScopeRef.current === expectedScope &&
        connectionGenRef.current === opGen &&
        switchSubmittingSyncOpRef.current?.token === opToken;
      switchSubmittingSyncOpRef.current = { scope: expectedScope, gen: opGen, token: opToken };
      liveActivationGateRef.current = { ...gate, locked: true };
      setSlotError(null);
      dismissFailedPrepareOp();
      setSlotCompletedState((prev) => (prev?.scope === expectedScope ? null : prev));
      setReconnectTimedOutScope((prev) => (prev === expectedScope ? null : prev));
      setSwitchSubmittingOp({ scope: expectedScope, gen: opGen, token: opToken });
      setSlotBusyOp({ scope: expectedScope, gen: opGen, token: opToken });
      try {
        const res = asyncMode
          ? await activateManagerSlot(
              gate.connectionBase,
              gate.connectionKey,
              version,
              requestAttemptId,
              undefined,
              { asyncMode: true }
            )
          : await activateManagerSlot(
              gate.connectionBase,
              gate.connectionKey,
              version,
              requestAttemptId
            );
        if (!isCurrentSwitchOwner()) {
          return;
        }
        const normalizedActivateTarget =
          typeof res.target_version === 'string' ? res.target_version.trim() : '';
        if (res.accepted !== true || !normalizedActivateTarget) {
          throw new ManagerSelfUpdateError(
            'invalid_response',
            'Slot activation response is missing valid acceptance fields',
            202
          );
        }
        if (!res.legacy_fallback && res.attempt_id !== requestAttemptId) {
          throw new ManagerSelfUpdateError(
            'invalid_response',
            'Slot activation response attempt_id did not match submitted request',
            202
          );
        }
        const effectiveAttemptId = res.legacy_fallback ? res.attempt_id : requestAttemptId;
        if (!effectiveAttemptId) {
          throw new ManagerSelfUpdateError(
            'invalid_response',
            'Slot activation response is missing attempt_id',
            202
          );
        }
        setManualRollbackSuppressed((prev) =>
          prev?.version === normalizedActivateTarget || prev?.version === version ? null : prev
        );
        setNowMs(Date.now());
        if (asyncMode) {
          if (res.legacy_fallback === true || res.activation_mode !== 'async_v1') {
            throw new ManagerSelfUpdateError(
              'invalid_response',
              'Slot activation response did not confirm async_v1 activation_mode',
              202
            );
          }
          if (
            res.operation &&
            (res.operation.attempt_id !== effectiveAttemptId ||
              (res.operation.target_version &&
                res.operation.target_version.trim() !== normalizedActivateTarget))
          ) {
            throw new ManagerSelfUpdateError(
              'invalid_response',
              'Slot activation response operation did not match submitted request',
              202
            );
          }
          const operation =
            res.operation && res.operation.attempt_id === effectiveAttemptId ? res.operation : null;
          const initialPhase =
            (operation?.phase ||
              (typeof res.phase === 'string' && res.phase.trim() ? res.phase.trim() : '')) ||
            'accepted';
          const startedAtMs = parseActivationTimestamp(operation?.started_at) ?? Date.now();
          // Converge immediately on terminal/ambiguous 202 projections instead of
          // entering async observation and waiting for a poll.
          if (initialPhase === 'recovery_required') {
            setLatchedRecoveryState({
              scope: expectedScope,
              active: true,
              failureCode:
                typeof operation?.error_code === 'string' ? operation.error_code.trim() : '',
              latchedOverBase: activeSelfUpdateRef.current,
            });
            return;
          }
          if (initialPhase === 'unknown') {
            setAmbiguousSwitchState({
              scope: expectedScope,
              action: 'activate',
              targetVersion: normalizedActivateTarget,
              attemptId: effectiveAttemptId,
            });
            setSlotError(
              operation
                ? extractOperationErrorState(operation)
                : { code: 'handoff_outcome_unverified', message: '' }
            );
            return;
          }
          if (
            initialPhase === 'trial' ||
            (initialPhase === 'activating' && operation?.handoff_confirmed === true)
          ) {
            setReconnectState({
              scope: expectedScope,
              action: 'activate',
              targetVersion: normalizedActivateTarget,
              attemptId: effectiveAttemptId,
              startedAt: Date.now(),
              trialTimeoutSeconds: res.trial_timeout_seconds ?? 60,
              phase: 'polling',
            });
            return;
          }
          assignAsyncActivation({
            scope: expectedScope,
            gen: opGen,
            attemptId: effectiveAttemptId,
            targetVersion: normalizedActivateTarget,
            phase: initialPhase,
            revision:
              operation &&
              typeof operation.revision === 'number' &&
              Number.isFinite(operation.revision)
                ? operation.revision
                : 0,
            startedAtMs,
            phaseStartedAtMs:
              parseActivationTimestamp(operation?.phase_started_at) ?? startedAtMs,
            operation,
            observationError: '',
            trialTimeoutSeconds: res.trial_timeout_seconds ?? 60,
          });
          return;
        }
        setReconnectState({
          scope: expectedScope,
          action: 'activate',
          targetVersion: normalizedActivateTarget,
          attemptId: effectiveAttemptId,
          startedAt: Date.now(),
          trialTimeoutSeconds: res.trial_timeout_seconds ?? 60,
          phase: 'polling',
        });
      } catch (err) {
        if (!isCurrentSwitchOwner()) {
          return;
        }
        if (!isExplicitServerRejection(err)) {
          setAmbiguousSwitchState({
            scope: expectedScope,
            action: 'activate',
            targetVersion: version,
            attemptId: requestAttemptId,
          });
        }
        setSlotError(extractErrorState(err));
      } finally {
        if (switchSubmittingSyncOpRef.current?.token === opToken) {
          switchSubmittingSyncOpRef.current = null;
        }
        if (mountedRef.current) {
          setSwitchSubmittingOp((prev) => (prev?.token === opToken ? null : prev));
          setSlotBusyOp((prev) => (prev?.token === opToken ? null : prev));
        }
      }
    },
    [readLatestVerifiedSelf, dismissFailedPrepareOp, assignAsyncActivation]
  );

  useEffect(() => {
    executeSlotActivationRef.current = executeSlotActivation;
  }, [executeSlotActivation]);

  const handlePrepare = async (params: {
    scope: string;
    version: string;
    sourceMode: SlotSourceMode;
    cdnPrefix: string;
    uploadFile: File | null;
    autoActivate: boolean;
  }) => {
    const gate = liveActivationGateRef.current;
    if (
      !mountedRef.current ||
      !gate.hasConnection ||
      gate.locked ||
      slotBusy ||
      gate.scope !== params.scope ||
      !directSlotUpgradeReady ||
      targetVersion !== params.version
    ) {
      return;
    }
    const ver = params.version;
    const chosenSource = params.sourceMode;
    const chosenPrefix = params.cdnPrefix.trim();
    setSlotError(null);
    dismissFailedPrepareOp();
    setSlotCompletedState((prev) => (prev?.scope === params.scope ? null : prev));
    setReconnectTimedOutScope((prev) => (prev === params.scope ? null : prev));
    const obs = beginSelfObservation();
    const opGen = gate.gen;
    const opToken = ++localSlotOpSeqRef.current;
    const isUploadMode = chosenSource === 'upload';
    preparePollTargetRef.current = ver;
    autoActivateTargetRef.current = params.autoActivate
      ? { scope: params.scope, gen: opGen, version: ver }
      : null;
    setSlotBusyOp({ scope: params.scope, gen: opGen, token: opToken });
    try {
      let nextSelf: SelfUpdateStatus;
      if (isUploadMode) {
        const fileToUpload = params.uploadFile;
        if (!fileToUpload || validateArchiveFile(fileToUpload)) {
          autoActivateTargetRef.current = null;
          setSlotBusyOp((prev) => (prev?.token === opToken ? null : prev));
          return;
        }
        setUploadProgressState({
          scope: params.scope,
          gen: opGen,
          token: opToken,
          origin: 'inline',
          loaded: 0,
          total: fileToUpload.size,
        });
        nextSelf = await uploadManagerSlot(
          gate.connectionBase,
          gate.connectionKey,
          ver,
          fileToUpload,
          (loaded, total) => {
            if (
              mountedRef.current &&
              connectionScopeRef.current === params.scope &&
              connectionGenRef.current === opGen
            ) {
              setUploadProgressState({
                scope: params.scope,
                gen: opGen,
                token: opToken,
                origin: 'inline',
                loaded,
                total,
              });
            }
          }
        );
        if (
          !mountedRef.current ||
          connectionScopeRef.current !== params.scope ||
          connectionGenRef.current !== opGen
        ) {
          if (
            autoActivateTargetRef.current?.scope === params.scope &&
            autoActivateTargetRef.current?.gen === opGen
          ) {
            autoActivateTargetRef.current = null;
          }
          if (mountedRef.current) {
            setSlotBusyOp((prev) => (prev?.token === opToken ? null : prev));
            setUploadProgressState((prev) => (prev?.token === opToken ? null : prev));
          }
          return;
        }
        setInlineUploadFile((prev) => (prev === fileToUpload ? null : prev));
        setUploadProgressState((prev) => (prev?.token === opToken ? null : prev));
      } else {
        if (chosenSource === 'cdn' && !isValidHttpsCDNPrefix(chosenPrefix)) {
          autoActivateTargetRef.current = null;
          setSlotBusyOp((prev) => (prev?.token === opToken ? null : prev));
          return;
        }
        nextSelf = await prepareManagerSlot(gate.connectionBase, gate.connectionKey, {
          version: ver,
          source: chosenSource,
          ...(chosenSource === 'cdn' ? { cdn_prefix: chosenPrefix } : {}),
        });
      }
      if (
        !mountedRef.current ||
        connectionScopeRef.current !== params.scope ||
        connectionGenRef.current !== opGen
      ) {
        if (
          autoActivateTargetRef.current?.scope === params.scope &&
          autoActivateTargetRef.current?.gen === opGen
        ) {
          autoActivateTargetRef.current = null;
        }
        if (mountedRef.current) {
          setSlotBusyOp((prev) => (prev?.token === opToken ? null : prev));
          setUploadProgressState((prev) => (prev?.token === opToken ? null : prev));
        }
        return;
      }
      if (!nextSelf || typeof nextSelf !== 'object' || typeof nextSelf.supported !== 'boolean') {
        throw new ManagerSelfUpdateError(
          'invalid_response',
          'Self-update response is missing slot status'
        );
      }
      const accepted = applyLiveSelfUpdate(obs, nextSelf);
      const op = nextSelf.prepare_operation;
      if (isInProgressPhase(op?.phase)) {
        preparePollOpIdRef.current = op?.id ?? null;
        setActivePrepareWatch(true);
      } else if (op?.phase === 'failed') {
        autoActivateTargetRef.current = null;
        preparePollOpIdRef.current = null;
        setActivePrepareWatch(false);
        setSlotBusyOp((prev) => (prev?.token === opToken ? null : prev));
        setSlotError(extractPrepareOpError(op));
      } else {
        preparePollOpIdRef.current = null;
        setActivePrepareWatch(false);
        setSlotBusyOp((prev) => (prev?.token === opToken ? null : prev));
        const opMatchesTarget = !op?.target_version || op.target_version === ver;
        const prepareExplicitlySucceeded = isUploadMode
          ? (!op || op.phase === 'succeeded') && opMatchesTarget
          : op?.phase === 'succeeded' && opMatchesTarget;
        const capturedAutoTarget = autoActivateTargetRef.current;
        autoActivateTargetRef.current = null;
        const stagedList = Array.isArray(nextSelf.staged_slots) ? nextSelf.staged_slots : [];
        if (prepareExplicitlySucceeded && stagedList.includes(ver)) {
          if (accepted) {
            setManualRollbackSuppressed((prev) => (prev?.version === ver ? null : prev));
            setOptimisticStagedState({ scope: params.scope, gen: opGen, version: ver });
            await refresh();
            if (
              mountedRef.current &&
              capturedAutoTarget &&
              capturedAutoTarget.scope === liveActivationGateRef.current.scope &&
              capturedAutoTarget.gen === liveActivationGateRef.current.gen &&
              capturedAutoTarget.gen === connectionGenRef.current &&
              capturedAutoTarget.version === ver &&
              !liveActivationGateRef.current.locked
            ) {
              await executeSlotActivation(ver, capturedAutoTarget.scope, capturedAutoTarget.gen);
            }
          }
        } else if (op?.phase === 'succeeded') {
          setOptimisticStagedState((prev) =>
            prev?.scope === params.scope && prev.version === ver ? null : prev
          );
          await refresh();
        }
      }
    } catch (err) {
      if (
        autoActivateTargetRef.current?.scope === params.scope &&
        autoActivateTargetRef.current?.gen === opGen
      ) {
        autoActivateTargetRef.current = null;
      }
      if (!mountedRef.current) return;
      setSlotBusyOp((prev) => (prev?.token === opToken ? null : prev));
      setUploadProgressState((prev) => (prev?.token === opToken ? null : prev));
      if (connectionScopeRef.current === params.scope && connectionGenRef.current === opGen) {
        setSlotError(extractErrorState(err));
      }
    }
  };

  const runOfflineUpload = async (params: {
    scope: string;
    version: string;
    file: File;
    autoActivate: boolean;
  }) => {
    const gate = liveActivationGateRef.current;
    if (
      !mountedRef.current ||
      !gate.hasConnection ||
      !selfUpdateSupported ||
      gate.locked ||
      slotBusy ||
      gate.scope !== params.scope ||
      !params.file ||
      Boolean(validateArchiveFile(params.file)) ||
      !/^v\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$/.test(params.version)
    ) {
      return;
    }
    const ver = params.version;
    const fileToUpload = params.file;
    const obs = beginSelfObservation();
    setSlotError(null);
    dismissFailedPrepareOp();
    setSlotCompletedState((prev) => (prev?.scope === params.scope ? null : prev));
    setReconnectTimedOutScope((prev) => (prev === params.scope ? null : prev));
    const opGen = gate.gen;
    const opToken = ++localSlotOpSeqRef.current;
    preparePollTargetRef.current = ver;
    autoActivateTargetRef.current = params.autoActivate
      ? { scope: params.scope, gen: opGen, version: ver }
      : null;
    setSlotBusyOp({ scope: params.scope, gen: opGen, token: opToken });
    try {
      const uploadOrigin = params.autoActivate ? 'offline_activate' : 'offline_stage';
      setUploadProgressState({
        scope: params.scope,
        gen: opGen,
        token: opToken,
        origin: uploadOrigin,
        loaded: 0,
        total: fileToUpload.size,
      });
      const nextSelf = await uploadManagerSlot(
        gate.connectionBase,
        gate.connectionKey,
        ver,
        fileToUpload,
        (loaded, total) => {
          if (
            mountedRef.current &&
            connectionScopeRef.current === params.scope &&
            connectionGenRef.current === opGen
          ) {
            setUploadProgressState({
              scope: params.scope,
              gen: opGen,
              token: opToken,
              origin: uploadOrigin,
              loaded,
              total,
            });
          }
        }
      );
      if (
        !mountedRef.current ||
        connectionScopeRef.current !== params.scope ||
        connectionGenRef.current !== opGen
      ) {
        if (
          autoActivateTargetRef.current?.scope === params.scope &&
          autoActivateTargetRef.current?.gen === opGen
        ) {
          autoActivateTargetRef.current = null;
        }
        if (mountedRef.current) {
          setSlotBusyOp((prev) => (prev?.token === opToken ? null : prev));
          setUploadProgressState((prev) => (prev?.token === opToken ? null : prev));
        }
        return;
      }
      setOfflineFile((prev) => (prev === fileToUpload ? null : prev));
      setOfflineVersion((prev) => (prev.trim() === ver ? '' : prev));
      setUploadProgressState((prev) => (prev?.token === opToken ? null : prev));
      if (!nextSelf || typeof nextSelf !== 'object' || typeof nextSelf.supported !== 'boolean') {
        throw new ManagerSelfUpdateError(
          'invalid_response',
          'Self-update response is missing slot status'
        );
      }
      const accepted = applyLiveSelfUpdate(obs, nextSelf);
      const op = nextSelf.prepare_operation;
      if (isInProgressPhase(op?.phase)) {
        preparePollOpIdRef.current = op?.id ?? null;
        setActivePrepareWatch(true);
      } else if (op?.phase === 'failed') {
        autoActivateTargetRef.current = null;
        preparePollOpIdRef.current = null;
        setActivePrepareWatch(false);
        setSlotBusyOp((prev) => (prev?.token === opToken ? null : prev));
        setSlotError(extractPrepareOpError(op));
      } else {
        preparePollOpIdRef.current = null;
        setActivePrepareWatch(false);
        setSlotBusyOp((prev) => (prev?.token === opToken ? null : prev));
        const opMatchesTarget = !op?.target_version || op.target_version === ver;
        const capturedAutoTarget = autoActivateTargetRef.current;
        autoActivateTargetRef.current = null;
        const stagedList = Array.isArray(nextSelf.staged_slots) ? nextSelf.staged_slots : [];
        if ((!op || op.phase === 'succeeded') && opMatchesTarget && stagedList.includes(ver)) {
          if (accepted) {
            setManualRollbackSuppressed((prev) => (prev?.version === ver ? null : prev));
            setOptimisticStagedState({ scope: params.scope, gen: opGen, version: ver });
            await refresh();
            if (
              mountedRef.current &&
              capturedAutoTarget &&
              capturedAutoTarget.scope === liveActivationGateRef.current.scope &&
              capturedAutoTarget.gen === liveActivationGateRef.current.gen &&
              capturedAutoTarget.gen === connectionGenRef.current &&
              capturedAutoTarget.version === ver &&
              !liveActivationGateRef.current.locked
            ) {
              setDrawerOpen(false);
              await executeSlotActivation(ver, capturedAutoTarget.scope, capturedAutoTarget.gen);
            }
          }
        } else if (op?.phase === 'succeeded') {
          setOptimisticStagedState((prev) =>
            prev?.scope === params.scope && prev.version === ver ? null : prev
          );
          await refresh();
        }
      }
    } catch (err) {
      if (
        autoActivateTargetRef.current?.scope === params.scope &&
        autoActivateTargetRef.current?.gen === opGen
      ) {
        autoActivateTargetRef.current = null;
      }
      if (!mountedRef.current) return;
      setSlotBusyOp((prev) => (prev?.token === opToken ? null : prev));
      setUploadProgressState((prev) => (prev?.token === opToken ? null : prev));
      if (connectionScopeRef.current === params.scope && connectionGenRef.current === opGen) {
        setSlotError(extractErrorState(err));
      }
    }
  };

  const handleOfflineUpload = (options?: { autoActivate?: boolean }) => {
    if (
      !hasConnection ||
      !selfUpdateSupported ||
      mutationLocked ||
      !offlineFile ||
      offlineUploadError ||
      !offlineVersionValid
    ) {
      return;
    }
    if (options?.autoActivate) {
      setConfirmation({
        kind: 'update_now',
        scope: connectionScope,
        version: offlineVersionTrimmed,
        origin: 'offline_drawer',
        sourceMode: 'upload',
        cdnPrefix: '',
        uploadFile: offlineFile,
      });
      return;
    }
    void runOfflineUpload({
      scope: connectionScope,
      version: offlineVersionTrimmed,
      file: offlineFile,
      autoActivate: false,
    });
  };

  const handleDeleteStaged = useCallback(
    async (version: string): Promise<boolean> => {
      const isProtected = stagedSlotItems.some(
        (item) => item.version === version && (item.isRunning || item.isProtected)
      );
      if (!hasConnection || mutationLocked || isProtected) {
        return false;
      }
      const deleteScope = connectionScope;
      const deleteGen = connectionGen;
      setSlotError(null);
      dismissFailedPrepareOp();
      const obs = beginSelfObservation();
      try {
        const nextSelf = await deleteManagerStagedSlot(
          connectionBase,
          connectionKey,
          version
        );
        if (
          !mountedRef.current ||
          connectionScopeRef.current !== deleteScope ||
          connectionGenRef.current !== deleteGen
        ) {
          return false;
        }
        setOptimisticStagedState((prev) =>
          prev?.scope === deleteScope && prev.version === version ? null : prev
        );
        setManualRollbackSuppressed((prev) => (prev?.version === version ? null : prev));
        applyLiveSelfUpdate(obs, nextSelf);
        await refresh();
        return true;
      } catch (err) {
        if (
          mountedRef.current &&
          connectionScopeRef.current === deleteScope &&
          connectionGenRef.current === deleteGen
        ) {
          setSlotError(extractErrorState(err));
        }
        return false;
      }
    },
    [
      hasConnection,
      connectionBase,
      connectionKey,
      connectionScope,
      connectionGen,
      mutationLocked,
      stagedSlotItems,
      dismissFailedPrepareOp,
      refresh,
      beginSelfObservation,
      applyLiveSelfUpdate,
    ]
  );

  const handleRecheckAmbiguousSwitch = useCallback(async () => {
    if (!ambiguousSwitchRef.current || ambiguousRefreshingRef.current) return;
    ambiguousRefreshingRef.current = true;
    setAmbiguousRefreshing(true);
    try {
      let verifiedStatus: UpdateStatus | undefined;
      let accepted = false;
      if (hasConnection) {
        const obs = beginSelfObservation();
        try {
          verifiedStatus = await fetchManagerUpdateStatus(
            connectionBase,
            connectionKey,
            undefined,
            ambiguousSwitchRef.current?.attemptId
          );
          accepted = applyLiveSelfUpdate(
            obs,
            verifiedStatus?.self_update,
            verifiedStatus?.current_version
          );
        } catch {
          return;
        }
      }
      let refreshThrew = false;
      try {
        await refresh();
      } catch {
        refreshThrew = true;
      }
      if (refreshThrew || errorRef.current) {
        return;
      }
      const current = ambiguousSwitchRef.current;
      if (!current || current.scope !== connectionScopeRef.current || !verifiedStatus) {
        return;
      }
      const verifiedSelf = verifiedStatus.self_update;
      if (
        verifiedSelf?.supported === true &&
        verifiedSelf.activation_operation?.phase !== 'recovery_required' &&
        verifiedSelf.state !== 'recovery_required'
      ) {
        // An explicit recheck that observed steady supported state clears any
        // latched recovery lock that was projected from a stale snapshot.
        setLatchedRecoveryState({ scope: connectionScopeRef.current, active: false, failureCode: '' });
      }
      const degradedVerifiedSelf =
        verifiedSelf &&
        verifiedSelf.supported !== true &&
        Boolean(verifiedSelf.observation_error)
          ? verifiedSelf
          : undefined;
      const verificationUsable = accepted || Boolean(degradedVerifiedSelf);
      const latestAcceptedSelf =
        verificationUsable && degradedVerifiedSelf && !accepted
          ? degradedVerifiedSelf
          : readLatestVerifiedSelf() ?? verifiedSelf;
      const usableSelf = verificationUsable ? latestAcceptedSelf : undefined;
      if (
        usableSelf &&
        isVerifiedAmbiguousTerminal(current, usableSelf, verifiedStatus.current_version)
      ) {
        if (
          current.action === 'rollback' &&
          current.sourceSlot &&
          usableSelf.state !== 'recovery_required'
        ) {
          setManualRollbackSuppressed({
            scope: current.scope,
            version: current.sourceSlot,
          });
          setOptimisticStagedState((prev) =>
            prev?.scope === current.scope && prev.version === current.sourceSlot ? null : prev
          );
        }
        setAmbiguousSwitchState((prev) => (prev?.scope === current.scope ? null : prev));
        setReconnectTimedOutScope((prev) => (prev === current.scope ? null : prev));
        setSlotError(
          usableSelf.activation_operation?.attempt_id === current.attemptId
            ? activationOperationError(usableSelf.activation_operation)
            : null
        );
        dismissFailedPrepareOp();
        return;
      }
      const operation =
        verificationUsable && usableSelf?.activation_operation
          ? usableSelf.activation_operation
          : null;
      const operationMatchesAttempt = Boolean(
        operation &&
          ((Boolean(operation.attempt_id) && operation.attempt_id === current.attemptId) ||
            (!current.attemptId && !operation.attempt_id && operation.phase === 'unknown'))
      );
      if (operation && operationMatchesAttempt) {
        const targetVersion =
          (typeof operation.target_version === 'string'
            ? operation.target_version.trim()
            : '') ||
          current.targetVersion ||
          usableSelf?.active_slot ||
          '';
        if (
          (operation.phase === 'activating' && operation.handoff_confirmed === true) ||
          operation.phase === 'trial'
        ) {
          setAmbiguousSwitchState((prev) => (prev?.scope === current.scope ? null : prev));
          setReconnectTimedOutScope((prev) => (prev === current.scope ? null : prev));
          setSlotError(null);
          setNowMs(Date.now());
          const targetVersionRunning = Boolean(
            usableSelf?.supported === true &&
              usableSelf.state === 'trial' &&
              usableSelf.active_attempt_id === operation.attempt_id &&
              targetVersion &&
              verifiedStatus.current_version === targetVersion
          );
          setReconnectState({
            scope: current.scope,
            action: 'activate',
            targetVersion,
            attemptId: operation.attempt_id,
            startedAt: Date.now(),
            trialTimeoutSeconds: 60,
            phase: targetVersionRunning ? 'trial' : 'polling',
          });
          dismissFailedPrepareOp();
        } else if (
          isInProgressActivationPhase(operation.phase) &&
          !(operation.phase === 'activating' && operation.handoff_confirmed === true)
        ) {
          setAmbiguousSwitchState((prev) => (prev?.scope === current.scope ? null : prev));
          setReconnectTimedOutScope((prev) => (prev === current.scope ? null : prev));
          setSlotError(null);
          const startedAtMs = parseActivationTimestamp(operation.started_at) ?? Date.now();
          assignAsyncActivation({
            scope: current.scope,
            gen: connectionGenRef.current,
            attemptId: operation.attempt_id,
            targetVersion,
            phase: operation.phase,
            revision:
              typeof operation.revision === 'number' && Number.isFinite(operation.revision)
                ? operation.revision
                : 0,
            startedAtMs,
            phaseStartedAtMs:
              parseActivationTimestamp(operation.phase_started_at) ?? startedAtMs,
            operation,
            observationError:
              typeof usableSelf?.observation_error === 'string'
                ? usableSelf.observation_error.trim()
                : '',
            trialTimeoutSeconds: 60,
          });
          dismissFailedPrepareOp();
        } else if (operation.phase === 'unknown') {
          // Ambiguous switch stays locked read-only; keep only the latest verified label.
          setSlotError({
            code:
              typeof operation.error_code === 'string' && operation.error_code.trim()
                ? operation.error_code.trim()
                : 'handoff_outcome_unverified',
            message:
              typeof operation.error_message === 'string' ? operation.error_message.trim() : '',
          });
        } else if (operation.phase === 'recovery_required') {
          setLatchedRecoveryState({
            scope: current.scope,
            active: true,
            failureCode:
              typeof operation.error_code === 'string' ? operation.error_code.trim() : '',
            latchedOverBase: activeSelfUpdateRef.current,
          });
        } else if (
          operation.phase === 'failed' &&
          operation.write_hold_active === true
        ) {
          // Still write-held after an unconfirmed switch: keep the ambiguous read-only
          // lock and preserve the server's failure code instead of clearing it.
          setSlotError(extractOperationErrorState(operation, 'activation_failed'));
        } else if (operation.phase === 'failed') {
          // correlated failure for retry.
          setAmbiguousSwitchState((prev) => (prev?.scope === current.scope ? null : prev));
          setReconnectTimedOutScope((prev) => (prev === current.scope ? null : prev));
          setSlotError(activationOperationError(operation));
        }
      }
    } finally {
      ambiguousRefreshingRef.current = false;
      setAmbiguousRefreshing(false);
    }
  }, [
    hasConnection,
    connectionBase,
    connectionKey,
    refresh,
    isVerifiedAmbiguousTerminal,
    beginSelfObservation,
    applyLiveSelfUpdate,
    assignAsyncActivation,
    readLatestVerifiedSelf,
    dismissFailedPrepareOp,
  ]);

  useEffect(() => {
    recheckAmbiguousSwitchRef.current = handleRecheckAmbiguousSwitch;
  }, [handleRecheckAmbiguousSwitch]);

  const handleChangeChannel = useCallback(
    async (nextChannel: UpdateChannel) => {
      if (
        recoveryLocked ||
        ambiguousLocked ||
        slotBusy ||
        switchSubmitting ||
        inFocusedTrialOrReconnect ||
        asyncActivationLocked
      ) {
        return;
      }
      await setChannel(nextChannel);
    },
    [
      recoveryLocked,
      ambiguousLocked,
      slotBusy,
      switchSubmitting,
      inFocusedTrialOrReconnect,
      asyncActivationLocked,
      setChannel,
    ]
  );

  const activeConfirmation = confirmation?.scope === connectionScope ? confirmation : null;
  const confirmationAllowed = Boolean(
    activeConfirmation &&
      hasConnection &&
      !mutationLocked &&
      (activeConfirmation.kind === 'update_now'
        ? activeConfirmation.origin === 'offline_drawer'
          ? selfUpdateSupported &&
            Boolean(activeConfirmation.uploadFile) &&
            !validateArchiveFile(activeConfirmation.uploadFile)
          : directSlotUpgradeReady &&
            targetVersion === activeConfirmation.version &&
            (activeConfirmation.sourceMode === 'github' ||
              (activeConfirmation.sourceMode === 'cdn' &&
                isValidHttpsCDNPrefix(activeConfirmation.cdnPrefix)) ||
              (activeConfirmation.sourceMode === 'upload' &&
                Boolean(activeConfirmation.uploadFile) &&
                !validateArchiveFile(activeConfirmation.uploadFile)))
        : activeConfirmation.kind === 'activate'
          ? stagedSlots.includes(activeConfirmation.version)
          : activeSelfUpdate?.active_slot === activeConfirmation.activeSlot &&
            activeSelfUpdate?.rollback_target_version === activeConfirmation.targetVersion &&
            activeSelfUpdate.rollback_available &&
            activeSelfUpdate.rollback_same_schema)
  );

  const handleConfirmAction = async () => {
    if (!activeConfirmation || !confirmationAllowed) return;
    const action = activeConfirmation;
    setConfirmation(null);
    if (action.kind === 'update_now') {
      if (action.origin === 'offline_drawer') {
        if (!action.uploadFile) return;
        setDrawerOpen(false);
        await runOfflineUpload({
          scope: action.scope,
          version: action.version,
          file: action.uploadFile,
          autoActivate: true,
        });
      } else {
        await handlePrepare({
          scope: action.scope,
          version: action.version,
          sourceMode: action.sourceMode,
          cdnPrefix: action.cdnPrefix,
          uploadFile: action.uploadFile,
          autoActivate: true,
        });
      }
      return;
    }
    if (action.kind === 'activate') {
      await executeSlotActivation(action.version, action.scope);
      return;
    }
    const gate = liveActivationGateRef.current;
    if (!mountedRef.current || !gate.hasConnection || gate.locked || gate.scope !== action.scope) {
      return;
    }
    const requestAttemptId = createSlotAttemptId();
    const opGen = gate.gen;
    const opToken = ++localSlotOpSeqRef.current;
    const isCurrentSwitchOwner = () =>
      mountedRef.current &&
      connectionScopeRef.current === action.scope &&
      connectionGenRef.current === opGen &&
      switchSubmittingSyncOpRef.current?.token === opToken;
    switchSubmittingSyncOpRef.current = { scope: action.scope, gen: opGen, token: opToken };
    liveActivationGateRef.current = { ...gate, locked: true };
    setSlotError(null);
    dismissFailedPrepareOp();
    setSlotCompletedState((prev) => (prev?.scope === action.scope ? null : prev));
    setReconnectTimedOutScope((prev) => (prev === action.scope ? null : prev));
    setSwitchSubmittingOp({ scope: action.scope, gen: opGen, token: opToken });
    setSlotBusyOp({ scope: action.scope, gen: opGen, token: opToken });
    try {
      const res = await rollbackManagerSlot(
        gate.connectionBase,
        gate.connectionKey,
        action.activeSlot,
        requestAttemptId
      );
      if (!isCurrentSwitchOwner()) {
        return;
      }
      const normalizedRollbackTarget =
        typeof res.target_version === 'string' ? res.target_version.trim() : '';
      if (res.accepted !== true || !normalizedRollbackTarget) {
        throw new ManagerSelfUpdateError(
          'invalid_response',
          'Slot rollback response is missing valid acceptance fields',
          202
        );
      }
      if (!res.legacy_fallback && res.attempt_id !== requestAttemptId) {
        throw new ManagerSelfUpdateError(
          'invalid_response',
          'Slot rollback response attempt_id did not match submitted request',
          202
        );
      }
      const effectiveAttemptId = res.legacy_fallback ? res.attempt_id || '' : requestAttemptId;
      setManualRollbackSuppressed({
        scope: action.scope,
        version: action.activeSlot,
      });
      setOptimisticStagedState((prev) =>
        prev?.scope === action.scope && prev.version === action.activeSlot ? null : prev
      );
      setNowMs(Date.now());
      setReconnectState({
        scope: action.scope,
        action: 'rollback',
        targetVersion: normalizedRollbackTarget,
        rolledBackFromSlot: action.activeSlot,
        attemptId: effectiveAttemptId,
        legacyNoAttemptId: Boolean(
          res.legacy_fallback === true &&
            res.accepted === true &&
            normalizedRollbackTarget &&
            !effectiveAttemptId
        ),
        startedAt: Date.now(),
        trialTimeoutSeconds: res.trial_timeout_seconds ?? 60,
        phase: 'polling',
      });
    } catch (err) {
      if (!isCurrentSwitchOwner()) {
        return;
      }
      if (!isExplicitServerRejection(err)) {
        setAmbiguousSwitchState({
          scope: action.scope,
          action: 'rollback',
          targetVersion: action.targetVersion,
          sourceSlot: action.activeSlot,
          attemptId: requestAttemptId,
        });
      }
      setSlotError(extractErrorState(err));
    } finally {
      if (switchSubmittingSyncOpRef.current?.token === opToken) {
        switchSubmittingSyncOpRef.current = null;
      }
      if (mountedRef.current) {
        setSwitchSubmittingOp((prev) => (prev?.token === opToken ? null : prev));
        setSlotBusyOp((prev) => (prev?.token === opToken ? null : prev));
      }
    }
  };

  // Dual-check handler for PageControlBar primary button with per-product in-flight guards.
  const canCheckCPAMP = Boolean(available && !mutationLocked);
  const canCheckCPA = Boolean(
    cpa.available && cpa.status?.mode !== 'external' && cpa.canCheck && !cpaMutationLocked
  );
  const cpampCheckBusy = busy || globalChecking.cpamp;
  const cpaCheckBusy = cpa.busy || globalChecking.cpa;
  const canStartCPAMPCheck = Boolean(canCheckCPAMP && !cpampCheckBusy);
  const canStartCPACheck = Boolean(canCheckCPA && !cpaCheckBusy);
  const hasIdleCheckableTarget = canStartCPAMPCheck || canStartCPACheck;
  const cpaCheckingEligible = Boolean(
    cpa.available && cpa.status?.mode !== 'external' && cpaCheckBusy && !cpaMutationLocked
  );
  const checkingAll =
    !hasIdleCheckableTarget &&
    Boolean((canCheckCPAMP && cpampCheckBusy) || cpaCheckingEligible);
  const checkAllDisabled = !hasIdleCheckableTarget;

  const handleCheckAll = async () => {
    if (checkAllDisabled) return;
    const tasks: Promise<unknown>[] = [];
    if (canStartCPAMPCheck && !globalCheckingRef.current.cpamp) {
      globalCheckingRef.current.cpamp = true;
      setGlobalChecking((prev) => ({ ...prev, cpamp: true }));
      tasks.push(
        Promise.resolve()
          .then(() => check())
          .finally(() => {
            globalCheckingRef.current.cpamp = false;
            setGlobalChecking((prev) => ({ ...prev, cpamp: false }));
          })
      );
    }
    if (canStartCPACheck && !globalCheckingRef.current.cpa) {
      globalCheckingRef.current.cpa = true;
      setGlobalChecking((prev) => ({ ...prev, cpa: true }));
      tasks.push(
        Promise.resolve()
          .then(() => cpa.check())
          .finally(() => {
            globalCheckingRef.current.cpa = false;
            setGlobalChecking((prev) => ({ ...prev, cpa: false }));
          })
      );
    }
    if (tasks.length > 0) {
      await Promise.allSettled(tasks);
    }
  };

  // CPAMP Card Drag-and-Drop for .tar.gz offline install.
  const canDropOfflineOnCard = Boolean(
    available && selfUpdateSupported && !mutationLocked
  );

  const handleCardDragOver = (event: DragEvent<HTMLElement>) => {
    if (!canDropOfflineOnCard) return;
    event.preventDefault();
    setCardDragActive(true);
  };

  const handleCardDragLeave = (event: DragEvent<HTMLElement>) => {
    if (!event.currentTarget.contains(event.relatedTarget as Node | null)) {
      setCardDragActive(false);
    }
  };

  const handleCardDrop = (event: DragEvent<HTMLElement>) => {
    event.preventDefault();
    setCardDragActive(false);
    if (!canDropOfflineOnCard) return;
    const dropped = event.dataTransfer?.files?.[0] ?? null;
    if (!dropped || !dropped.name.toLowerCase().endsWith('.tar.gz')) return;
    handleSelectOfflineFile(dropped);
    openDrawer('offline');
  };

  const handleCopyRecoveryInline = async () => {
    const ok = await copyToClipboard(RECOVERY_RESTORE_COMMAND);
    setRecoveryCopyState(ok ? 'copied' : 'copy_failed');
    if (recoveryCopyTimerRef.current !== undefined) {
      globalThis.clearTimeout(recoveryCopyTimerRef.current);
    }
    recoveryCopyTimerRef.current = globalThis.setTimeout(() => {
      recoveryCopyTimerRef.current = undefined;
      setRecoveryCopyState('idle');
    }, 1800) as unknown as number;
  };

  // Status tones & pills.
  const checkErrorKind = failed
    ? classifyCheckError(status ?? null, error ? errorCode : null)
    : null;
  // First-run unpublished channel index (no prior cached check, Go backend emits stale: true when last_success_at is zero).
  const isBenignChannelUnpublished = Boolean(
    failed && !error && checkErrorKind === 'index_not_found' && !checkedTime
  );
  const actionableCPAMPStale = Boolean(
    stale &&
      state !== 'unknown_version' &&
      !isUnknownVersionFailure &&
      (state !== 'never_checked' || Boolean(checkedTime)) &&
      !isBenignChannelUnpublished
  );
  const actionableCPAMPFailure = Boolean(
    (failed && !isBenignChannelUnpublished) || actionableCPAMPStale
  );
  const cpampHasWarning = Boolean(
    actionableCPAMPFailure || effectiveSlotError || reconnectTimedOut || showTrialRollbackBanner
  );
  const cpaCheckedAt = cpa.status?.last_success_at ? new Date(cpa.status.last_success_at) : null;
  const hasCPAPriorCache = Boolean(
    cpaCheckedAt &&
      Number.isFinite(cpaCheckedAt.getTime()) &&
      cpaCheckedAt.getUTCFullYear() > 1
  );
  const actionableCPAStale = Boolean(
    cpa.status?.mode !== 'external' &&
      cpa.status?.stale &&
      cpa.status?.state !== 'unknown_version' &&
      (cpa.status?.state !== 'never_checked' || hasCPAPriorCache)
  );
  const cpaHasWarning = Boolean(
    cpa.statusError ||
      (cpa.status?.mode !== 'external' &&
        (Boolean(cpa.status?.last_error) ||
          actionableCPAStale ||
          Boolean(cpa.storageError) ||
          ['outcome_unknown', 'not_found', 'context_changed', 'confirmed_failed'].includes(
            cpa.stage
          )))
  );
  const cpampLiveProgressActive = Boolean(
    preparingAsync ||
      uploadProgress ||
      switchSubmitting ||
      inFocusedTrialOrReconnect ||
      asyncActivationInProgress
  );
  const cpampUpdating = Boolean(cpampLiveProgressActive || (slotBusy && !activeConfirmation));
  const cpaUpdating = Boolean(
    cpa.status?.mode !== 'external' &&
      cpa.unresolved &&
      ['submitting', 'accepted', 'running'].includes(cpa.stage)
  );
  const cpaEmbedded = cpa.available && cpa.status?.mode === 'embedded';
  const cpaPreparedWaiting = Boolean(cpaEmbedded && cpa.stage === 'prepared');
  const cpampHasCandidate = Boolean(available && info && !readyToActivateVersion);
  const cpaHasCandidate = Boolean(
    cpaEmbedded && cpa.status?.state === 'update_available' && !cpaPreparedWaiting
  );
  const stagedUpdateCount = Number(Boolean(readyToActivateVersion)) + Number(cpaPreparedWaiting);
  const newVersionCount = Number(cpampHasCandidate) + Number(cpaHasCandidate);
  const showControlSummary = Boolean(
    status ||
      cpa.status ||
      cpampHasWarning ||
      cpaHasWarning ||
      recoveryRequired ||
      ambiguousLocked ||
      cpampUpdating ||
      cpaUpdating
  );
  const cpampConfirmed = Boolean(
    available &&
      !isBenignChannelUnpublished &&
      (state === 'up_to_date' || state === 'ahead_of_channel' || Boolean(info))
  );
  const cpaConfirmed = Boolean(
    cpaEmbedded &&
      (cpa.status?.state === 'up_to_date' ||
        cpa.status?.state === 'ahead_of_stable' ||
        cpa.status?.state === 'update_available')
  );
  const cpaExternal = cpa.available && cpa.status?.mode === 'external';
  const partiallyChecked = !cpampConfirmed || (!cpaConfirmed && !cpaExternal);
  const coverageLabel = isBenignChannelUnpublished
    ? t('manager_updates.control_summary_channel_unpublished')
    : partiallyChecked
      ? t('manager_updates.control_summary_partial')
      : '';

  const overallControl = ((): {
    tone: 'is-danger' | 'is-warning' | 'is-info' | 'is-success' | 'is-neutral';
    label: string;
  } => {
    if (recoveryRequired) {
      return { tone: 'is-danger', label: t('manager_updates.slot_recovery_required_title') };
    }
    if (ambiguousLocked) {
      return { tone: 'is-warning', label: t('manager_updates.slot_switch_ambiguous_title') };
    }
    if (cpampUpdating) {
      return {
        tone: 'is-info',
        label: t(reconnect?.action === 'rollback'
          ? 'manager_updates.control_summary_rolling_back_cpamp'
          : 'manager_updates.control_summary_updating_cpamp'),
      };
    }
    if (cpaUpdating) {
      return { tone: 'is-info', label: t('manager_updates.control_summary_updating_cpa') };
    }
    if (cpampHasWarning || cpaHasWarning) {
      return { tone: 'is-warning', label: t('manager_updates.control_summary_check_attention') };
    }
    if (newVersionCount > 0 || stagedUpdateCount > 0) {
      const label = [
        newVersionCount > 0 && t('manager_updates.control_summary_updates_available', { count: newVersionCount }),
        stagedUpdateCount > 0 && t('manager_updates.control_summary_ready_to_activate', { count: stagedUpdateCount }),
        coverageLabel,
      ].filter(Boolean).join(' · ');
      return { tone: 'is-info', label };
    }
    if (isBenignChannelUnpublished || (partiallyChecked && (cpampConfirmed || cpaConfirmed || cpaExternal))) {
      return { tone: 'is-neutral', label: coverageLabel };
    }
    if (cpaExternal && cpampConfirmed) {
      return { tone: 'is-neutral', label: t('manager_updates.control_summary_external_cpa') };
    }
    if (cpampConfirmed && cpaConfirmed) {
      return {
        tone: 'is-success',
        label: t(state === 'up_to_date' && cpa.status?.state === 'up_to_date'
          ? 'manager_updates.control_summary_all_normal'
          : 'manager_updates.control_summary_no_updates'),
      };
    }
    return { tone: 'is-neutral', label: t('manager_updates.not_checked_short') };
  })();
  const overallStatusTone = overallControl.tone;
  const controlSummaryLabel = overallControl.label;

  const cardStatusTone = recoveryRequired
    ? 'is-danger'
    : cpampUpdating
      ? 'is-info'
      : ambiguousLocked
        ? 'is-warning'
        : readyToActivateVersion
          ? 'is-info'
          : state === 'update_available' && info
            ? 'is-info'
            : slotCompleted
              ? 'is-success'
              : isBenignChannelUnpublished
                ? 'is-neutral'
                : actionableCPAMPFailure
                  ? 'is-warning'
                  : !available || !status
                    ? 'is-neutral'
                    : state === 'up_to_date'
                      ? 'is-success'
                      : 'is-neutral';

  const drawerStatusTone: DrawerStatusTone =
    cardStatusTone === 'is-danger'
      ? 'danger'
      : cardStatusTone === 'is-info'
        ? 'info'
        : cardStatusTone === 'is-warning'
          ? 'warning'
          : cardStatusTone === 'is-success'
            ? 'success'
            : 'neutral';

  const focusedTargetVersion =
    asyncActivation?.targetVersion ||
    reconnect?.targetVersion ||
    activePrepareOp?.target_version ||
    preparePollTargetRef.current ||
    activeSelfUpdate?.active_slot ||
    targetVersion ||
    status?.current_version ||
    '';

  const cardStatusLabel = recoveryRequired
    ? t('manager_updates.slot_recovery_required_title')
    : cpampUpdating
      ? t(
          inTrialPhase
            ? 'manager_updates.pipeline_state_verifying_trial'
            : 'manager_updates.badge_updating'
        )
      : ambiguousLocked
        ? t('manager_updates.badge_attention')
        : readyToActivateVersion
          ? t('manager_updates.badge_staged_ready')
          : state === 'update_available' && info
            ? t('manager_updates.available_badge')
            : isBenignChannelUnpublished
              ? t('manager_updates.badge_channel_unpublished')
              : actionableCPAMPFailure
                ? t('manager_updates.badge_attention')
                : slotCompleted || state === 'up_to_date'
                  ? t('manager_updates.badge_latest')
                  : state === 'ahead_of_channel'
                    ? t('manager_updates.badge_ahead')
                    : state === 'unknown_version'
                      ? t('manager_updates.badge_dev')
                      : t('manager_updates.badge_pending');

  // Progress bar UI shared with offline drawer during manual stage-only upload.
  const progressBox = (() => {
    if (uploadProgress) {
      const pct =
        uploadProgress.total > 0
          ? Math.min(100, Math.round((uploadProgress.loaded / uploadProgress.total) * 100))
          : null;
      return {
        label: t('manager_updates.slot_progress_uploading'),
        pct,
        loaded: uploadProgress.loaded,
        total: uploadProgress.total,
      };
    }
    if (preparingAsync && activePrepareOp) {
      const phaseKey =
        activePrepareOp.phase === 'downloading'
          ? 'manager_updates.slot_progress_downloading'
          : activePrepareOp.phase === 'verifying'
            ? 'manager_updates.slot_progress_verifying'
            : activePrepareOp.phase === 'staging'
              ? 'manager_updates.slot_progress_staging'
              : 'manager_updates.slot_progress_downloading';
      const total = activePrepareOp.total_bytes ?? 0;
      const done = activePrepareOp.received_bytes ?? 0;
      const pct = total > 0 ? Math.min(100, Math.round((done / total) * 100)) : null;
      return { label: t(phaseKey), pct, loaded: done, total };
    }
    return null;
  })();

  const slotProgressUI = progressBox && (
    <div className={styles.progressBox} role="status" aria-live="polite">
      <div className={styles.progressMeta}>
        <span>{progressBox.label}</span>
        <span className={styles.tabularValue}>
          {progressBox.total > 0
            ? `${progressBox.pct}% · ${formatMB(progressBox.loaded)} / ${formatMB(progressBox.total)}`
            : ''}
        </span>
      </div>
      <div
        className={styles.progressTrack}
        role="progressbar"
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={progressBox.pct ?? undefined}
      >
        <div
          className={`${styles.progressFill} ${
            progressBox.pct === null ? styles['is-indeterminate'] : ''
          }`}
          style={progressBox.pct !== null ? { width: `${progressBox.pct}%` } : undefined}
        />
      </div>
    </div>
  );

  const slotErrorGuidance = effectiveSlotError
    ? resolveSelfUpdateErrorGuidance(effectiveSlotError.code, effectiveSlotError.message, t)
    : null;

  const isRollbackReconnect = reconnect?.action === 'rollback';
  const displayRunningVersion = effectiveRunningVersion || currentVersion;
  const runningReleaseUrl = normalizeSafeHttpUrl(
    buildDashboardVersionReleaseURL('manager', effectiveRunningVersion || status?.current_version)
  );
  const channelOptions = CHANNELS.map((c) => ({
    value: c,
    label:
      c === 'auto' && channel !== 'auto'
        ? t('manager_updates.auto_effective', { channel: t('manager_updates.' + channel) })
        : t('manager_updates.' + c),
  }));
  const canShowOfflineAction = Boolean(selfUpdateSupported && available);
  const language = i18n.language.startsWith('zh') ? 'zh' : 'en';
  const rawInfoNotes = info ? (info.content.notes[language] || info.content.notes.en || '').trim() : '';
  const infoSummary = info
    ? (info.content.summary[language] || info.content.summary.en || '').trim() ||
      (/^https?:\/\/\S+$/i.test(rawInfoNotes) ? '' : rawInfoNotes)
    : '';
  const summaryBlocks = useMemo(() => formatReleaseContent(infoSummary), [infoSummary]);
  const blockedByMigration = Boolean(
    info &&
      (info.update.breaking ||
        info.update.migration_required ||
        status?.upgrade_action === 'migration_guide')
  );
  const stageLabel =
    info && ['stable', 'rc', 'beta'].includes(info.release.stage)
      ? t('manager_updates.' + info.release.stage)
      : info?.release.stage || '';
  const matchedSlotAssetSize = matchedSlotAsset?.size ?? 0;

  const showRollbackControl = Boolean(
    activeSelfUpdate?.active_slot &&
      activeSelfUpdate.state !== 'trial' &&
      !cpampLiveProgressActive &&
      activeSelfUpdate.rollback_available &&
      activeSelfUpdate.rollback_same_schema &&
      activeSelfUpdate.rollback_target_version
  );
  const showSchemaBlockedControl = Boolean(
    activeSelfUpdate?.active_slot &&
      activeSelfUpdate.state !== 'trial' &&
      !cpampLiveProgressActive &&
      !activeSelfUpdate.rollback_same_schema
  );

  const completedVersionTag = normalizeDashboardReleaseTag(
    effectiveRunningVersion || slotCompleted?.version
  );
  const currentPanelTag = normalizeDashboardReleaseTag(panelVersion);
  const panelNeedsReload = Boolean(
    completedVersionTag && currentPanelTag && completedVersionTag !== currentPanelTag
  );
  const suppressChannelCheckError = Boolean(
    readyToActivateVersion ||
      preparingAsync ||
      uploadProgress ||
      slotCompleted ||
      showTrialRollbackBanner ||
      ambiguousSwitch
  );

  const showClassifiedError = Boolean(
    !recoveryRequired && failed && !isBenignChannelUnpublished && !suppressChannelCheckError && !info
  );
  const showStagedCallout =
    !recoveryRequired && !cpampLiveProgressActive && Boolean(readyToActivateVersion);
  const showAvailableCallout =
    !recoveryRequired && !cpampLiveProgressActive && !readyToActivateVersion && Boolean(info);
  const showStandaloneStaleNote = Boolean(
    !recoveryRequired &&
      !cpampLiveProgressActive &&
      !showStagedCallout &&
      !showAvailableCallout &&
      !showClassifiedError &&
      actionableCPAMPStale
  );

  const inlineMaintenance = maintenanceContext.status?.databaseMaintenance;
  const inlineMaintenanceExecution = inlineMaintenance?.execution;
  const inlineMaintenanceActive = isDatabaseMaintenanceExecutionActive(inlineMaintenanceExecution);
  const inlineMaintenanceKey = inlineMaintenanceExecution
    ? `${inlineMaintenanceExecution.operationId || 'idle'}:${inlineMaintenanceExecution.state}`
    : '';
  const inlineMaintenanceDismissed = Boolean(
    dismissedMaintenanceState?.scope === connectionScope &&
      dismissedMaintenanceState.key === inlineMaintenanceKey
  );
  const inlineMaintenanceCompletedAfterUpdate = Boolean(
    slotCompleted !== null &&
      inlineMaintenanceExecution?.state === 'completed' &&
      !inlineMaintenance?.required
  );
  const showInlineMaintenance = Boolean(
    inlineMaintenance &&
      inlineMaintenanceExecution &&
      (inlineMaintenanceActive ||
        inlineMaintenanceCompletedAfterUpdate ||
        (inlineMaintenance.required && !inlineMaintenanceDismissed))
  );
  const showRestoreDeferredMaintenance = Boolean(
    inlineMaintenance &&
      inlineMaintenanceExecution &&
      inlineMaintenance.required &&
      !inlineMaintenanceActive &&
      inlineMaintenanceDismissed
  );
  const cpampHasPrimaryUpdateCTA = Boolean(
    showStagedCallout || (showAvailableCallout && directSlotUpgradeReady)
  );
  const cpaHasPrimaryUpdateCTA = Boolean(
    cpa.status?.mode !== 'external' &&
      ((cpa.status?.state === 'update_available' && !cpa.unresolved) ||
        cpaPreparedWaiting ||
        cpa.stage === 'outcome_unknown' ||
        (cpa.statusError && !cpa.canRetry && !cpa.canActivate))
  );
  const maintenanceStartVariant: 'primary' | 'secondary' =
    !slotCompleted && (cpampHasPrimaryUpdateCTA || cpaHasPrimaryUpdateCTA)
      ? 'secondary'
      : 'primary';
  const inlineMaintenanceCanConfirm = Boolean(
    maintenanceContext.canControl &&
      !inlineMaintenanceActive &&
      inlineMaintenanceExecution?.canStart &&
      inlineMaintenanceExecution?.subscribeGapWarning
  );
  latestInlineMaintenanceRef.current = {
    scope: connectionScope,
    key: inlineMaintenanceKey,
    canControl: Boolean(maintenanceContext.canControl),
  };

  useEffect(() => {
    setConfirmingMaintenanceGap(false);
    setMaintenanceDetailsOpen(false);
  }, [connectionScope, inlineMaintenanceKey, inlineMaintenanceActive]);

  useEffect(() => {
    if (!inlineMaintenanceCanConfirm) {
      setConfirmingMaintenanceGap(false);
    }
  }, [inlineMaintenanceCanConfirm]);
  const hasCPAMPInset = Boolean(
    recoveryRequired ||
      showTrialRollbackBanner ||
      slotCompleted ||
      showInlineMaintenance ||
      ambiguousSwitch ||
      slotErrorGuidance ||
      (reconnectTimedOut && !ambiguousSwitch) ||
      cpampLiveProgressActive ||
      showStagedCallout ||
      showAvailableCallout ||
      showClassifiedError ||
      showStandaloneStaleNote
  );

  const cpampTransitionTarget = cpampLiveProgressActive
    ? focusedTargetVersion
    : readyToActivateVersion || targetVersion || '';
  const showCPAMPTransition = Boolean(
    cpampTransitionTarget &&
      displayRunningVersion &&
      cpampTransitionTarget !== displayRunningVersion &&
      (cpampLiveProgressActive || showStagedCallout || showAvailableCallout)
  );

  const cpampSubtitle = (() => {
    if (!available) return t('manager_updates.unavailable');
    if (!status) return t('manager_updates.loading');
    const parts: string[] = [t('manager_updates.' + channel)];
    parts.push(
      selfUpdateSupported
        ? status.deployment_variant === 'native'
          ? t('manager_updates.plaque_mode_native')
          : t('manager_updates.plaque_mode_managed')
        : t('manager_updates.plaque_mode_standard')
    );
    if (runningSlot && baseImageVersion && runningSlot !== baseImageVersion) {
      parts.push(t('manager_updates.plaque_base_slot_note', { version: baseImageVersion }));
    }
    if (!cpampLiveProgressActive && !showStagedCallout && !showAvailableCallout) {
      if (showSchemaBlockedControl) {
        parts.push(t('manager_updates.footer_status_schema_blocked'));
      } else if (state === 'up_to_date') {
        parts.push(t('manager_updates.up_to_date'));
      } else if (state === 'ahead_of_channel') {
        parts.push(t('manager_updates.ahead_of_channel'));
      } else if (state === 'no_candidate') {
        parts.push(t('manager_updates.no_candidate'));
      } else if (state === 'unknown_version' || isUnknownVersionFailure) {
        parts.push(t('manager_updates.unknown_version_hint'));
      } else if (state === 'never_checked' && !checkedTime && !failed) {
        parts.push(t('manager_updates.not_checked'));
      }
      if (!selfUpdateSupported) {
        parts.push(t('manager_updates.footer_status_unsupported'));
      }
    }
    if (checkedTime) {
      parts.push(t('manager_updates.last_successful_check', { time: checkedTime }));
    }
    return parts.map((part) => part.replace(/[。.]$/, '')).join(' · ');
  })();

  const trialTotalSeconds = reconnect?.trialTimeoutSeconds ?? 60;
  const cpampProgressPct = asyncActivationInProgress
    ? null
    : progressBox && progressBox.pct !== null
      ? progressBox.pct
      : inTrialPhase && trialRemainingSeconds !== null
        ? Math.min(
            100,
            Math.max(
              8,
              Math.round(
                ((trialTotalSeconds - trialRemainingSeconds) / Math.max(1, trialTotalSeconds)) * 100
              )
            )
          )
        : null;
  const asyncElapsedSeconds =
    asyncActivationInProgress && asyncActivation
      ? Math.max(0, Math.floor((nowMs - asyncActivation.startedAtMs) / 1000))
      : 0;
  const asyncCollectorRisk = Boolean(
    asyncActivationInProgress &&
      asyncActivation &&
      (asyncActivation.operation?.collector_risk === 'may_exceed_retention' ||
        asyncActivation.operation?.collector_risk === 'unknown')
  );
  const asyncObservationDegraded = Boolean(
    asyncActivationInProgress && asyncActivation?.observationError
  );

  const cpampLiveLabel =
    asyncActivationInProgress && asyncActivation
      ? t(activationPhaseLabelKey(asyncActivation.phase))
      : inFocusedTrialOrReconnect
        ? isRollbackReconnect
          ? t('manager_updates.slot_rollback_reconnecting_title', { version: focusedTargetVersion })
          : inTrialPhase
            ? trialRemainingSeconds !== null
              ? t('manager_updates.slot_reconnecting_trial_countdown', {
                  version: focusedTargetVersion,
                  seconds: trialRemainingSeconds,
                })
              : t('manager_updates.slot_reconnecting_trial', { version: focusedTargetVersion })
            : `${t('manager_updates.slot_reconnecting_title', { version: focusedTargetVersion })} · ${t('manager_updates.slot_reconnecting_exec')}`
        : progressBox
          ? progressBox.label
          : t('manager_updates.slot_reconnecting_exec');

  const cpampLiveStat =
    asyncActivationInProgress && asyncActivation
      ? t('manager_updates.slot_activation_elapsed', { seconds: asyncElapsedSeconds })
      : progressBox && progressBox.total > 0
        ? `${formatMB(progressBox.loaded)} / ${formatMB(progressBox.total)} · ${progressBox.pct}%`
        : inTrialPhase && trialRemainingSeconds !== null
          ? t('manager_updates.pipeline_state_trial_countdown', { seconds: trialRemainingSeconds })
          : '';

  const confirmationVersion =
    activeConfirmation?.kind === 'rollback'
      ? activeConfirmation.targetVersion
      : (activeConfirmation?.version ?? '');
  return (
    <div className={styles.page}>
      <PageControlBar
        as="header"
        topRowClassName={styles.controlBarTopRow}
        leadingClassName={styles.controlBarLeadingSlot}
        actionsClassName={styles.controlBarActionsSlot}
        leading={
          <div className={styles.controlBarLeading}>
            <span className={`status-dot ${overallStatusTone}`} aria-hidden="true" />
            <strong className={styles.controlBarTitle}>{t('manager_updates.title')}</strong>
            {showControlSummary && (
              <span className={`${styles.controlMetaChip} ${styles[overallStatusTone]}`}>
                {controlSummaryLabel}
              </span>
            )}
          </div>
        }
        actions={
          <Button
            type="button"
            variant="secondary"
            size="sm"
            loading={checkingAll}
            disabled={checkAllDisabled}
            onClick={() => void handleCheckAll()}
          >
            {!checkingAll && <IconRefreshCw size={15} aria-hidden="true" />}
            {t('manager_updates.check_all_now')}
          </Button>
        }
      />

      <section
        className={styles.productSection}
        aria-labelledby="cpamp-update-title"
        onDragOver={handleCardDragOver}
        onDragLeave={handleCardDragLeave}
        onDrop={handleCardDrop}
      >
        <Card className={`${styles.release} ${cardDragActive ? styles['is-drag-active'] : ''}`}>
          <div className={styles.plaqueRow}>
            <div className={styles.plaqueIdentity}>
              <span className={styles.plaqueIconTile} aria-hidden="true">
                <IconShieldCheck size={20} />
              </span>
              <div className={styles.plaqueMain}>
                <div className={styles.plaqueTitleRow}>
                  <h2 id="cpamp-update-title" ref={titleRef} tabIndex={-1}>
                    {t('manager_updates.product')}
                  </h2>
                  <span
                    className={`${styles.plaqueVersion} ${
                      showCPAMPTransition ? styles['is-transition'] : ''
                    }`}
                  >
                    {runningReleaseUrl ? (
                      <a
                        className={styles.versionExternalLink}
                        href={runningReleaseUrl}
                        target="_blank"
                        rel="noopener noreferrer"
                      >
                        {displayRunningVersion}
                        <IconExternalLink size={12} aria-hidden="true" />
                      </a>
                    ) : (
                      displayRunningVersion
                    )}
                    {showCPAMPTransition && <span>{`→ ${cpampTransitionTarget}`}</span>}
                  </span>
                  <span className={`status-pill ${cardStatusTone} ${styles.plaqueStatus}`}>
                    <span className={`status-dot ${cardStatusTone}`} aria-hidden="true" />
                    {cardStatusLabel}
                  </span>
                </div>
                <p className={styles.plaqueSubtitle}>
                  {cpampSubtitle}
                  {showRestoreDeferredMaintenance ? (
                    <>
                      {' · '}
                      <button
                        type="button"
                        className={styles.inlineTextButton}
                        onClick={() => setDismissedMaintenanceState(null)}
                      >
                        {t('database_maintenance.action_show_deferred')}
                      </button>
                    </>
                  ) : null}
                </p>
              </div>
            </div>
            <div className={styles.plaqueActions}>
              {showRollbackControl && activeSelfUpdate && (
                <Button
                  type="button"
                  variant="secondary"
                  size="sm"
                  disabled={!hasConnection || mutationLocked}
                  onClick={() => {
                    if (!mutationLocked) {
                      setConfirmation({
                        kind: 'rollback',
                        scope: connectionScope,
                        activeSlot: activeSelfUpdate.active_slot,
                        targetVersion: activeSelfUpdate.rollback_target_version,
                      });
                    }
                  }}
                >
                  <IconRotateCcw size={14} aria-hidden="true" />
                  {t('manager_updates.slot_rollback_cta', {
                    version: activeSelfUpdate.rollback_target_version,
                  })}
                </Button>
              )}
              {showSchemaBlockedControl && (
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  onClick={() => openDrawer('release')}
                >
                  {t('manager_updates.footer_status_view_recovery')}
                </Button>
              )}
              {canShowOfflineAction && (
                <Button
                  type="button"
                  variant="secondary"
                  size="sm"
                  onClick={() => openDrawer('offline')}
                >
                  <IconArrowUpFromLine size={15} aria-hidden="true" />
                  {t('manager_updates.open_offline_install')}
                  {newerStagedCount > 0 && (
                    <span className={styles.controlBadgeCount}>{newerStagedCount}</span>
                  )}
                </Button>
              )}
              <Button
                type="button"
                variant="secondary"
                size="sm"
                disabled={!available}
                onClick={() => openDrawer('settings')}
              >
                <IconSettings size={15} aria-hidden="true" />
                {t('manager_updates.open_settings')}
              </Button>
            </div>
          </div>

          {hasCPAMPInset && (
            <div className={styles.plaqueInset}>
              {recoveryRequired && (
                <div className={`${styles.priorityBanner} ${styles['is-danger']}`} role="alert">
                  <div className={styles.priorityBannerHead}>
                    <IconTriangleAlert size={16} aria-hidden="true" />
                    <strong>{t('manager_updates.slot_recovery_required_title')}</strong>
                  </div>
                  <p className={styles.priorityBannerBody}>
                    {recoveryFailureCode
                      ? t('manager_updates.slot_recovery_required_body', {
                          code: recoveryFailureCode,
                        })
                      : t('manager_updates.slot_recovery_required_body_no_code')}
                  </p>
                  <div className={styles.recoveryInlineActions}>
                    <code className={styles.recoveryInlineCmd}>{RECOVERY_RESTORE_COMMAND}</code>
                    <Button
                      type="button"
                      variant="ghost"
                      size="xs"
                      onClick={() => void handleCopyRecoveryInline()}
                    >
                      {recoveryCopyState === 'copied' ? (
                        <IconCheck size={13} aria-hidden="true" />
                      ) : (
                        <IconCopy size={13} aria-hidden="true" />
                      )}
                      {t(
                        recoveryCopyState === 'copied'
                          ? 'manager_updates.copied'
                          : 'manager_updates.copy_command'
                      )}
                    </Button>
                    <Button
                      type="button"
                      variant="secondary"
                      size="xs"
                      onClick={() => openDrawer('release')}
                    >
                      {t('manager_updates.open_release_drawer')}
                    </Button>
                  </div>
                </div>
              )}

              {showTrialRollbackBanner && activeSelfUpdate?.last_rolled_back_slot && (
                <div className={`${styles.priorityBanner} ${styles['is-warning']}`} role="alert">
                  <div className={styles.priorityBannerRow}>
                    <div className={styles.priorityBannerHead}>
                      <IconTriangleAlert size={16} aria-hidden="true" />
                      <strong>{t('manager_updates.trial_rollback_title')}</strong>
                    </div>
                    <div className={styles.priorityBannerActions}>
                      {stagedSlots.includes(activeSelfUpdate.last_rolled_back_slot) && (
                        <Button
                          type="button"
                          variant="secondary"
                          size="xs"
                          onClick={() => openDrawer('offline')}
                        >
                          {t('manager_updates.trial_rollback_manage_staged')}
                        </Button>
                      )}
                      <Button
                        type="button"
                        variant="ghost"
                        size="xs"
                        onClick={() => setDismissedTrialRollbackKey(trialRollbackKey)}
                      >
                        {t('cpa_updates.dismiss')}
                      </Button>
                    </div>
                  </div>
                  <p className={styles.priorityBannerBody}>
                    {activeSelfUpdate.last_failure_code
                      ? t('manager_updates.trial_rollback_body', {
                          version: activeSelfUpdate.last_rolled_back_slot,
                          code: activeSelfUpdate.last_failure_code,
                        })
                      : t('manager_updates.trial_rollback_body_no_code', {
                          version: activeSelfUpdate.last_rolled_back_slot,
                        })}
                  </p>
                </div>
              )}

              {slotCompleted && (
                <div className={styles.completedBanner} role="status" aria-live="polite">
                  <div className={styles.completedText}>
                    <IconCheck size={16} aria-hidden="true" />
                    <p>
                      {t(
                        slotCompleted.action === 'rollback'
                          ? 'manager_updates.slot_rollback_succeeded'
                          : 'manager_updates.slot_upgrade_succeeded',
                        { version: slotCompleted.version }
                      )}
                    </p>
                  </div>
                  <div className={styles.completedActions}>
                    {panelNeedsReload && (
                      <Button
                        type="button"
                        variant="secondary"
                        size="xs"
                        onClick={() => window.location.reload()}
                      >
                        <IconRefreshCw size={13} aria-hidden="true" />
                        {t('manager_updates.reload_panel_cta')}
                      </Button>
                    )}
                    <Button
                      type="button"
                      variant="ghost"
                      size="xs"
                      onClick={() => setSlotCompletedState(null)}
                    >
                      {t('cpa_updates.dismiss')}
                    </Button>
                  </div>
                </div>
              )}

              {showInlineMaintenance && inlineMaintenance && inlineMaintenanceExecution && (() => {
                const onlineEligibleCount = normalizeMaintenanceCount(
                  inlineMaintenanceExecution.onlineEligibleCount
                );
                const offlineOnlyCount = normalizeMaintenanceCount(
                  inlineMaintenanceExecution.offlineOnlyCount
                );
                const rawTotalSteps = normalizeMaintenanceCount(
                  inlineMaintenanceExecution.totalSteps
                );
                const totalSteps =
                  rawTotalSteps > 0 ? rawTotalSteps : Math.max(onlineEligibleCount, 1);
                const completedSteps = normalizeMaintenanceCount(
                  inlineMaintenanceExecution.completedSteps
                );
                const progressPercent = getDatabaseMaintenanceProgressPercent(
                  inlineMaintenanceExecution
                );
                const onlineIndexLabel = t('database_maintenance.query_index_count', {
                  count: onlineEligibleCount,
                  formattedCount: formatMaintenanceCount(onlineEligibleCount, i18n.language),
                });
                const offlineItemLabel = t('database_maintenance.offline_job_count', {
                  count: offlineOnlyCount,
                  formattedCount: formatMaintenanceCount(offlineOnlyCount, i18n.language),
                });
                const blockedLabel = resolveDatabaseMaintenanceReasonLabel(
                  inlineMaintenanceExecution.blockedReasonCode,
                  t
                );
                const lastErrorLabel = resolveDatabaseMaintenanceErrorLabel(
                  inlineMaintenanceExecution.lastErrorCode,
                  '',
                  t
                );
                const actionErrorLabel = resolveDatabaseMaintenanceErrorLabel(
                  maintenanceContext.actionErrorCode,
                  maintenanceContext.actionError,
                  t
                );
                const maintenanceActionPending = Boolean(maintenanceContext.actionPending);
                const canControlMaintenance = Boolean(maintenanceContext.canControl);
                const inlineMaintenanceConfirming = Boolean(
                  confirmingMaintenanceGap && inlineMaintenanceCanConfirm
                );
                const diskSpaceLow = inlineMaintenanceExecution.diskSpaceOk === false;
                const hasOfflineMaintenanceItems = Boolean(
                  offlineOnlyCount > 0 ||
                    inlineMaintenanceExecution.state === 'offline_only' ||
                    inlineMaintenanceExecution.eligibility === 'offline_only'
                );
                const showMaintenanceStart = Boolean(
                  canControlMaintenance &&
                    inlineMaintenanceExecution.canStart &&
                    !inlineMaintenanceActive &&
                    !inlineMaintenanceConfirming
                );
                const showMaintenanceCancel = Boolean(
                  canControlMaintenance &&
                    inlineMaintenanceActive &&
                    (inlineMaintenanceExecution.canCancel ||
                      inlineMaintenanceExecution.cancelRequested)
                );
                const showMaintenanceDetailsToggle = Boolean(
                  !inlineMaintenanceActive && !inlineMaintenanceCompletedAfterUpdate
                );
                const showMaintenanceLater = Boolean(
                  canControlMaintenance &&
                    !inlineMaintenanceActive &&
                    !inlineMaintenanceCompletedAfterUpdate &&
                    !inlineMaintenanceConfirming &&
                    inlineMaintenance.required
                );
                const maintenanceStatusTone = inlineMaintenanceCompletedAfterUpdate
                  ? 'is-success'
                  : inlineMaintenanceActive
                    ? 'is-info'
                    : inlineMaintenanceExecution.state === 'failed'
                      ? 'is-danger'
                      : hasOfflineMaintenanceItems && onlineEligibleCount === 0
                        ? ''
                        : 'is-warning';
                const maintenanceStatusKey = inlineMaintenanceCompletedAfterUpdate
                  ? 'completed'
                  : inlineMaintenanceExecution.state;
                const maintenanceStatusLabel = maintenanceStatusKey
                  ? t(`database_maintenance.status_${maintenanceStatusKey}`, {
                      defaultValue: maintenanceStatusKey,
                    })
                  : '';
                const handleStartInlineMaintenance = async () => {
                  if (inlineMaintenanceExecution.subscribeGapWarning) {
                    setConfirmingMaintenanceGap(true);
                    return;
                  }
                  const startScope = connectionScope;
                  const startKey = inlineMaintenanceKey;
                  const next = await maintenanceContext.runMaintenance?.();
                  const nextExecution = next?.execution;
                  const sameOperation =
                    latestInlineMaintenanceRef.current.scope === startScope &&
                    latestInlineMaintenanceRef.current.key === startKey &&
                    latestInlineMaintenanceRef.current.canControl;
                  if (
                    sameOperation &&
                    nextExecution?.canStart &&
                    nextExecution.subscribeGapWarning &&
                    !isDatabaseMaintenanceExecutionActive(nextExecution)
                  ) {
                    setConfirmingMaintenanceGap(true);
                  }
                };
                const handleConfirmInlineMaintenance = async () => {
                  setConfirmingMaintenanceGap(false);
                  await maintenanceContext.runMaintenance?.({ acknowledgeSubscribeGap: true });
                };
                const handleLaterInlineMaintenance = () => {
                  setConfirmingMaintenanceGap(false);
                  setMaintenanceDetailsOpen(false);
                  setDismissedMaintenanceState({
                    scope: connectionScope,
                    key: inlineMaintenanceKey,
                  });
                  maintenanceContext.setBannerCollapsed?.(false);
                };
                const progressCopy =
                  inlineMaintenanceExecution.state === 'pausing'
                    ? t('database_maintenance.pausing_progress_summary', {
                        completed: completedSteps,
                        total: totalSteps,
                      })
                    : inlineMaintenanceExecution.mode === 'auto' ||
                        inlineMaintenanceExecution.state === 'auto_pending'
                      ? t('database_maintenance.update_handoff_progress_auto', {
                          completed: completedSteps,
                          total: totalSteps,
                        })
                      : t('database_maintenance.update_handoff_progress_manual', {
                          completed: completedSteps,
                          total: totalSteps,
                        });
                const stepCopy =
                  inlineMaintenanceExecution.currentStepKind === 'draining_queue'
                    ? t('database_maintenance.step_draining_queue')
                    : inlineMaintenanceExecution.currentStepKind === 'query_index'
                      ? t('database_maintenance.step_query_index')
                      : '';
                const idleCopy =
                  inlineMaintenanceExecution.state === 'failed'
                    ? t('database_maintenance.manual_summary_failed', {
                        reason:
                          lastErrorLabel ||
                          actionErrorLabel ||
                          t('database_maintenance.error_step_failed'),
                      })
                    : inlineMaintenanceExecution.state === 'offline_only' ||
                        inlineMaintenanceExecution.eligibility === 'offline_only'
                      ? t('database_maintenance.offline_only_summary', { jobs: offlineItemLabel })
                      : onlineEligibleCount > 0 && offlineOnlyCount > 0
                        ? t('database_maintenance.manual_summary_both', {
                            indexes: onlineIndexLabel,
                            jobs: offlineItemLabel,
                          })
                        : t('database_maintenance.update_handoff_manual_hint', {
                            indexes: onlineIndexLabel,
                          });
                return (
                  <div className={styles.inlineMaintenance}>
                    <div className={styles.inlineMaintenanceRow}>
                      <div className={styles.inlineMaintenanceCopy}>
                        <div className={styles.inlineMaintenanceHead}>
                          <strong>{t('database_maintenance.update_handoff_title')}</strong>
                          {maintenanceStatusLabel ? (
                            <span
                              className={`status-pill ${maintenanceStatusTone} ${styles.inlineMaintenancePill}`}
                            >
                              <span
                                className={`status-dot ${maintenanceStatusTone}`}
                                aria-hidden="true"
                              />
                              {maintenanceStatusLabel}
                            </span>
                          ) : null}
                        </div>
                        <p className={styles.inlineMaintenanceDesc} role="status" aria-live="polite">
                          {inlineMaintenanceCompletedAfterUpdate
                            ? t('database_maintenance.update_handoff_done')
                            : inlineMaintenanceActive
                              ? `${progressCopy}${stepCopy ? ` · ${stepCopy}` : ''}`
                              : idleCopy}
                        </p>
                        {!inlineMaintenanceActive &&
                        !inlineMaintenanceCompletedAfterUpdate &&
                        !inlineMaintenanceConfirming &&
                        (diskSpaceLow || blockedLabel) ? (
                          <p
                            className={
                              diskSpaceLow
                                ? styles.inlineMaintenanceError
                                : styles.inlineMaintenanceNote
                            }
                          >
                            {diskSpaceLow
                              ? t('database_maintenance.detail_disk_low')
                              : blockedLabel}
                          </p>
                        ) : null}
                        {actionErrorLabel && !inlineMaintenanceConfirming ? (
                          <p className={styles.inlineMaintenanceError} role="alert">
                            {actionErrorLabel}
                          </p>
                        ) : null}
                      </div>
                      <div className={styles.inlineMaintenanceActions}>
                        {inlineMaintenanceActive ? (
                          <div
                            className={styles.inlineMaintenanceTrack}
                            role="progressbar"
                            aria-label={t('database_maintenance.update_handoff_title')}
                            aria-valuenow={progressPercent}
                            aria-valuemin={0}
                            aria-valuemax={100}
                          >
                            <div
                              className={styles.inlineMaintenanceFill}
                              style={{ width: `${progressPercent}%` }}
                            />
                          </div>
                        ) : null}
                        {showMaintenanceCancel ? (
                          <Button
                            type="button"
                            variant="secondary"
                            size="sm"
                            disabled={
                              maintenanceActionPending ||
                              inlineMaintenanceExecution.cancelRequested
                            }
                            onClick={() => void maintenanceContext.cancelMaintenance?.()}
                          >
                            {inlineMaintenanceExecution.cancelRequested
                              ? t('database_maintenance.action_stopping')
                              : t('database_maintenance.action_stop_remaining')}
                          </Button>
                        ) : null}
                        {showMaintenanceDetailsToggle ? (
                          <Button
                            type="button"
                            variant="ghost"
                            size="sm"
                            aria-expanded={maintenanceDetailsOpen}
                            onClick={() => setMaintenanceDetailsOpen((open) => !open)}
                          >
                            {maintenanceDetailsOpen
                              ? t('database_maintenance.action_hide_details')
                              : t('database_maintenance.action_details')}
                            {maintenanceDetailsOpen ? (
                              <IconChevronUp size={14} aria-hidden="true" />
                            ) : (
                              <IconChevronDown size={14} aria-hidden="true" />
                            )}
                          </Button>
                        ) : null}
                        {showMaintenanceLater ? (
                          <Button
                            type="button"
                            variant="ghost"
                            size="sm"
                            disabled={maintenanceActionPending}
                            onClick={handleLaterInlineMaintenance}
                          >
                            {t('database_maintenance.action_later')}
                          </Button>
                        ) : null}
                        {showMaintenanceStart ? (
                          <Button
                            type="button"
                            variant={maintenanceStartVariant}
                            size="sm"
                            loading={maintenanceActionPending}
                            disabled={maintenanceActionPending}
                            onClick={() => void handleStartInlineMaintenance()}
                          >
                            {inlineMaintenanceExecution.state === 'failed'
                              ? t('database_maintenance.action_retry')
                              : t('database_maintenance.action_start')}
                          </Button>
                        ) : null}
                      </div>
                    </div>
                    {inlineMaintenanceConfirming ? (
                      <div
                        className={styles.inlineMaintenanceConfirm}
                        role="region"
                        aria-label={t('database_maintenance.update_handoff_title')}
                        aria-live="polite"
                      >
                        <p className={styles.inlineMaintenanceConfirmText}>
                          {t('database_maintenance.subscribe_gap_confirm_text')}
                        </p>
                        <div className={styles.inlineMaintenanceActions}>
                          <Button
                            type="button"
                            variant="ghost"
                            size="sm"
                            disabled={maintenanceActionPending}
                            onClick={() => setConfirmingMaintenanceGap(false)}
                          >
                            {t('database_maintenance.action_cancel')}
                          </Button>
                          <Button
                            type="button"
                            variant="primary"
                            size="sm"
                            loading={maintenanceActionPending}
                            disabled={maintenanceActionPending}
                            onClick={() => void handleConfirmInlineMaintenance()}
                          >
                            {t('database_maintenance.action_confirm_start')}
                          </Button>
                        </div>
                      </div>
                    ) : null}
                    {showMaintenanceDetailsToggle && maintenanceDetailsOpen ? (
                      <div className={styles.inlineMaintenanceDetails}>
                        <dl className={styles.inlineMaintenanceMetaList}>
                          <div className={styles.inlineMaintenanceMetaItem}>
                            <dt>{t('database_maintenance.detail_db_size')}</dt>
                            <dd>
                              {formatFileSize(
                                Math.max(0, inlineMaintenanceExecution.dbSizeBytes || 0)
                              )}
                            </dd>
                          </div>
                          <div className={styles.inlineMaintenanceMetaItem}>
                            <dt>{t('database_maintenance.detail_wal_size')}</dt>
                            <dd>
                              {formatFileSize(
                                Math.max(0, inlineMaintenanceExecution.walSizeBytes || 0)
                              )}
                            </dd>
                          </div>
                          <div className={styles.inlineMaintenanceMetaItem}>
                            <dt>{t('database_maintenance.detail_online_count')}</dt>
                            <dd>{formatMaintenanceCount(onlineEligibleCount, i18n.language)}</dd>
                          </div>
                          <div className={styles.inlineMaintenanceMetaItem}>
                            <dt>{t('database_maintenance.detail_offline_count')}</dt>
                            <dd>{formatMaintenanceCount(offlineOnlyCount, i18n.language)}</dd>
                          </div>
                          {diskSpaceLow ? (
                            <div className={styles.inlineMaintenanceMetaItem}>
                              <dt>{t('database_maintenance.detail_blocked')}</dt>
                              <dd className={styles.inlineMaintenanceMetaWarn}>
                                {t('database_maintenance.detail_disk_low')}
                              </dd>
                            </div>
                          ) : blockedLabel &&
                            !(
                              inlineMaintenanceConfirming &&
                              inlineMaintenanceExecution.blockedReasonCode === 'subscribe_mode'
                            ) ? (
                            <div className={styles.inlineMaintenanceMetaItem}>
                              <dt>{t('database_maintenance.detail_blocked')}</dt>
                              <dd>{blockedLabel}</dd>
                            </div>
                          ) : null}
                          {lastErrorLabel ? (
                            <div className={styles.inlineMaintenanceMetaItem}>
                              <dt>{t('database_maintenance.detail_last_error')}</dt>
                              <dd className={styles.inlineMaintenanceMetaWarn}>{lastErrorLabel}</dd>
                            </div>
                          ) : null}
                        </dl>

                        <details
                          className={styles.inlineMaintenanceOfflineDisclosure}
                          open={hasOfflineMaintenanceItems}
                        >
                          <summary>{t('database_maintenance.offline_steps_title')}</summary>
                          <DatabaseMaintenanceOfflineSteps compact />
                        </details>
                      </div>
                    ) : null}
                  </div>
                );
              })()}

              {ambiguousSwitch && (
                <div className={`${styles.priorityBanner} ${styles['is-warning']}`} role="alert">
                  <div className={styles.priorityBannerRow}>
                    <div className={styles.priorityBannerHead}>
                      <IconTriangleAlert size={16} aria-hidden="true" />
                      <strong>{t('manager_updates.slot_switch_ambiguous_title')}</strong>
                    </div>
                    <Button
                      type="button"
                      variant="secondary"
                      size="xs"
                      loading={ambiguousRefreshing}
                      disabled={ambiguousRefreshing || !hasConnection}
                      onClick={() => void handleRecheckAmbiguousSwitch()}
                    >
                      <IconRefreshCw size={13} aria-hidden="true" />
                      {t('common.refresh')}
                    </Button>
                  </div>
                  <p className={styles.priorityBannerBody}>
                    {reconnectTimedOut
                      ? t('manager_updates.slot_reconnecting_timeout')
                      : t('manager_updates.slot_switch_ambiguous_body')}
                  </p>
                </div>
              )}

              {slotErrorGuidance && (
                <div className={`${styles.priorityBanner} ${styles['is-danger']}`} role="alert">
                  <div className={styles.priorityBannerRow}>
                    <div className={styles.priorityBannerHead}>
                      <IconTriangleAlert size={16} aria-hidden="true" />
                      <span>{slotErrorGuidance.text}</span>
                    </div>
                    {slotErrorGuidance.suggestManualUpgrade && (
                      <Button
                        type="button"
                        variant="secondary"
                        size="xs"
                        onClick={() => openDrawer('release')}
                      >
                        {t('manager_updates.slot_error_open_manual_upgrade')}
                      </Button>
                    )}
                  </div>
                  {slotErrorGuidance.detail && (
                    <p className={styles.priorityBannerBody}>
                      <code className={`${styles.monoText} ${styles.slotErrorDetail}`}>
                        {slotErrorGuidance.detail}
                      </code>
                    </p>
                  )}
                </div>
              )}

              {reconnectTimedOut && !ambiguousSwitch && (
                <div className={`${styles.priorityBanner} ${styles['is-warning']}`} role="alert">
                  <p className={styles.priorityBannerBody}>
                    {t('manager_updates.slot_reconnecting_timeout')}
                  </p>
                </div>
              )}

              {cpampLiveProgressActive && (
                <div className={styles.liveProgressStrip} role="status" aria-live="polite">
                  <div className={styles.liveProgressHeader}>
                    <span className={styles.liveProgressLabel}>{cpampLiveLabel}</span>
                    {cpampLiveStat && (
                      <span className={styles.liveProgressStat}>{cpampLiveStat}</span>
                    )}
                  </div>
                  <div
                    className={styles.progressTrack}
                    role="progressbar"
                    aria-valuemin={0}
                    aria-valuemax={100}
                    aria-valuenow={cpampProgressPct ?? undefined}
                  >
                    <div
                      className={`${styles.progressFill} ${
                        cpampProgressPct === null ? styles['is-indeterminate'] : ''
                      }`}
                      style={
                        cpampProgressPct !== null ? { width: `${cpampProgressPct}%` } : undefined
                      }
                    />
                  </div>
                  <p className={styles.liveProgressFootnote}>
                    {t(
                      uploadProgress
                        ? 'manager_updates.live_progress_upload_hint'
                        : inTrialPhase
                          ? 'manager_updates.slot_reconnecting_trial_hint'
                          : 'manager_updates.live_progress_leave_hint'
                    )}
                  </p>
                  {asyncCollectorRisk && (
                    <p className={styles.liveProgressFootnote}>
                      {t('manager_updates.slot_activation_collector_risk')}
                    </p>
                  )}
                  {asyncObservationDegraded && (
                    <p className={styles.liveProgressFootnote}>
                      {t('manager_updates.slot_activation_observation_degraded')}
                    </p>
                  )}
                </div>
              )}

              {showStagedCallout && (
                <div className={styles.updateCallout}>
                  <div className={styles.calloutRow}>
                    <div className={styles.calloutInfo}>
                      <div className={styles.calloutHeadline}>
                        <strong>
                          {t('manager_updates.callout_staged_title', {
                            version: readyToActivateVersion,
                          })}
                        </strong>
                      </div>
                      <p className={styles.calloutDesc}>
                        {t('manager_updates.slot_staged_hint', {
                          version: readyToActivateVersion,
                        })}
                      </p>
                      {info && info.release.version === readyToActivateVersion && (
                        <div>
                          <button
                            type="button"
                            className={styles.inlineTextButton}
                            onClick={() => openDrawer('release')}
                          >
                            {t('manager_updates.open_release_drawer')}
                          </button>
                        </div>
                      )}
                    </div>
                    <div className={styles.calloutActions}>
                      <Button
                        type="button"
                        variant="primary"
                        size="sm"
                        disabled={!hasConnection || mutationLocked}
                        loading={slotBusy && !uploadProgress}
                        onClick={() => {
                          if (!mutationLocked) {
                            setConfirmation({
                              kind: 'activate',
                              scope: connectionScope,
                              version: readyToActivateVersion,
                            });
                          }
                        }}
                      >
                        {t('manager_updates.slot_activate_cta', {
                          version: readyToActivateVersion,
                        })}
                      </Button>
                    </div>
                  </div>
                </div>
              )}

              {showAvailableCallout && info && (
                <div className={styles.updateCallout}>
                  {(failed || stale) && (
                    <p className={styles.warning} role="status">
                      {t(failed ? 'manager_updates.failed' : 'manager_updates.stale')} ·{' '}
                      {t('manager_updates.cached_release')}
                    </p>
                  )}
                  <div className={styles.calloutRow}>
                    <div className={styles.calloutInfo}>
                      <div className={styles.calloutHeadline}>
                        <strong>
                          {t('manager_updates.callout_available_title', {
                            version: info.release.version,
                          })}
                        </strong>
                        {stageLabel && <span className={styles.stage}>{stageLabel}</span>}
                        {(matchedSlotAssetSize > 0 ||
                          (info.compatibility.minimum_cpa_version && !blockedByMigration)) && (
                          <span className={styles.calloutMeta}>
                            {matchedSlotAssetSize > 0 && (
                              <span>{formatMB(matchedSlotAssetSize)}</span>
                            )}
                            {matchedSlotAssetSize > 0 &&
                              info.compatibility.minimum_cpa_version &&
                              !blockedByMigration && <span aria-hidden="true">·</span>}
                            {info.compatibility.minimum_cpa_version && !blockedByMigration && (
                              <span>
                                {t('manager_updates.minimum_cpa_badge', {
                                  version: info.compatibility.minimum_cpa_version,
                                })}
                              </span>
                            )}
                          </span>
                        )}
                      </div>
                    </div>
                    <div className={styles.calloutActions}>
                      {directSlotUpgradeReady ? (
                        <>
                          <SegmentedTabs
                            idBase="manager-slot-source"
                            variant="joined"
                            responsiveFullWidth={false}
                            items={[
                              { id: 'github', label: t('manager_updates.slot_source_github') },
                              { id: 'cdn', label: t('manager_updates.slot_source_cdn') },
                              { id: 'upload', label: t('manager_updates.slot_source_upload') },
                            ]}
                            activeTab={sourceMode}
                            onChange={(nextMode) => {
                              setSourceMode(nextMode);
                              setSlotError(null);
                              dismissFailedPrepareOp();
                            }}
                            ariaLabel={t('manager_updates.slot_source_label')}
                          />
                          <Button
                            type="button"
                            variant="primary"
                            size="sm"
                            disabled={
                              !hasConnection ||
                              mutationLocked ||
                              (sourceMode === 'cdn' && !cdnPrefixValid) ||
                              (sourceMode === 'upload' &&
                                (!inlineUploadFile || Boolean(inlineUploadError)))
                            }
                            loading={slotBusy}
                            onClick={() => {
                              if (!mutationLocked) {
                                setConfirmation({
                                  kind: 'update_now',
                                  scope: connectionScope,
                                  version: targetVersion,
                                  origin: 'inline',
                                  sourceMode,
                                  cdnPrefix: trimmedPrefix,
                                  uploadFile: inlineUploadFile,
                                });
                              }
                            }}
                          >
                            {sourceMode === 'upload'
                              ? t('manager_updates.update_now_upload_cta')
                              : t('manager_updates.update_now_cta')}
                          </Button>
                        </>
                      ) : !blockedByMigration ? (
                        <Button
                          type="button"
                          variant="secondary"
                          size="sm"
                          onClick={() => openDrawer('release')}
                        >
                          <IconFileText size={14} aria-hidden="true" />
                          {t('manager_updates.open_release_drawer')}
                        </Button>
                      ) : null}
                    </div>
                  </div>

                  {(summaryBlocks.length > 0 || directSlotUpgradeReady || blockedByMigration) && (
                    <div className={styles.calloutSummaryCard}>
                      {summaryBlocks.length > 0 && (
                        <ReleaseNotesContent blocks={summaryBlocks} compact maxListItems={3} />
                      )}
                      {(directSlotUpgradeReady || blockedByMigration) && (
                        <div className={styles.calloutSummaryFooter}>
                          <button
                            type="button"
                            className={styles.inlineTextButton}
                            onClick={() => openDrawer('release')}
                          >
                            {t('manager_updates.open_release_drawer')}
                          </button>
                        </div>
                      )}
                    </div>
                  )}
                  {directSlotUpgradeReady && sourceMode === 'cdn' && (
                    <div className={styles.calloutSourceFields}>
                      <div className={styles.presetChips}>
                        {cdnPresets.map((preset) => (
                          <button
                            key={preset}
                            type="button"
                            className={`${styles.presetChip} ${
                              trimmedPrefix === preset ? styles['is-selected'] : ''
                            }`}
                            onClick={() => setCdnPrefix(preset)}
                          >
                            {preset}
                          </button>
                        ))}
                      </div>
                      <label className={styles.sourceFieldLabel} htmlFor="manager-slot-cdn-prefix">
                        {t('manager_updates.slot_cdn_prefix_label')}
                      </label>
                      <input
                        id="manager-slot-cdn-prefix"
                        type="url"
                        className={styles.sourceInput}
                        value={cdnPrefix}
                        placeholder={t('manager_updates.slot_cdn_prefix_placeholder')}
                        aria-invalid={trimmedPrefix !== '' && !cdnPrefixValid}
                        onChange={(event) => setCdnPrefix(event.target.value)}
                      />
                      {trimmedPrefix !== '' && !cdnPrefixValid && (
                        <p className={styles.sourceError} role="alert">
                          {t('manager_updates.slot_cdn_prefix_invalid')}
                        </p>
                      )}
                      <p className={styles.sourceHint}>{t('manager_updates.slot_cdn_prefix_hint')}</p>
                    </div>
                  )}

                  {directSlotUpgradeReady && sourceMode === 'upload' && (
                    <div className={styles.calloutSourceFields}>
                      <OfflineSlotPackageGuide
                        guidance={offlineDownloadGuidance}
                        cdnPresets={cdnPresets}
                        cdnPrefix={cdnPrefix}
                        onCdnPrefixChange={setCdnPrefix}
                      />
                      <div className={styles.uploadRow}>
                        <input
                          id="manager-slot-upload-file"
                          type="file"
                          accept=".tar.gz,application/gzip,application/x-gzip"
                          className={styles.uploadFileInput}
                          disabled={mutationLocked}
                          onChange={handleInlineFileChange}
                        />
                        <label
                          htmlFor="manager-slot-upload-file"
                          className={styles.uploadFileLabel}
                        >
                          <IconArrowUpFromLine size={14} aria-hidden="true" />
                          {t('manager_updates.slot_upload_choose_file')}
                        </label>
                        {inlineUploadFile && (
                          <span className={styles.uploadFileName}>
                            {inlineUploadFile.name} ({formatMB(inlineUploadFile.size)})
                          </span>
                        )}
                      </div>
                      {inlineUploadError && (
                        <p className={styles.sourceError} role="alert">
                          {t(inlineUploadError.key, inlineUploadError.values)}
                        </p>
                      )}
                      <p className={styles.sourceHint}>
                        {t('manager_updates.slot_upload_file_hint')}
                      </p>
                    </div>
                  )}

                  {blockedByMigration ? (
                    <div className={styles.manualFallbackNotice} role="note">
                      <div className={styles.manualFallbackText}>
                        <p>{t('manager_updates.migration')}</p>
                        {info.compatibility.minimum_cpa_version && (
                          <p>
                            {t('manager_updates.minimum_cpa', {
                              version: info.compatibility.minimum_cpa_version,
                            })}
                          </p>
                        )}
                      </div>
                      {upgradeAllowed &&
                        isSafeGuideUrl(info.update.upgrade_guide_url) &&
                        normalizeSafeHttpUrl(info.update.upgrade_guide_url) && (
                          <a
                            className="btn btn-secondary btn-sm"
                            href={normalizeSafeHttpUrl(info.update.upgrade_guide_url)!}
                            target="_blank"
                            rel="noopener noreferrer"
                          >
                          {t('manager_updates.migration_guide')}
                          <IconExternalLink size={14} aria-hidden="true" />
                        </a>
                      )}
                    </div>
                  ) : directSlotUpgradeReady ? (
                    <p className={styles.calloutFootnote}>
                      {t(
                        sourceMode === 'upload'
                          ? 'manager_updates.callout_one_click_upload_reassurance'
                          : 'manager_updates.callout_one_click_reassurance',
                        {
                          version: displayRunningVersion,
                        }
                      )}
                    </p>
                  ) : null}
                </div>
              )}

              {showClassifiedError && (
                <div className={styles.classifiedErrorBlock} role="alert">
                  <div className={styles.classifiedErrorHead}>
                    <IconTriangleAlert size={16} aria-hidden="true" />
                    <strong>
                      {checkErrorKind === 'release_not_found'
                        ? t('manager_updates.check_failed_release_not_found_title')
                        : t(
                            checkedTime
                              ? 'manager_updates.failed'
                              : 'manager_updates.check_failed_no_cache'
                          )}
                    </strong>
                  </div>
                  <p className={styles.classifiedErrorHint}>
                    {checkErrorKind === 'release_not_found'
                      ? t('manager_updates.check_failed_release_not_found_hint')
                      : checkErrorKind === 'persistence_failed'
                        ? t('manager_updates.check_failed_persistence_hint')
                        : checkErrorKind === 'network_error'
                          ? t('manager_updates.check_failed_network_hint')
                          : checkErrorKind === 'upstream_error'
                            ? t('manager_updates.check_failed_upstream_hint')
                            : checkErrorKind === 'invalid_metadata'
                              ? t('manager_updates.check_failed_metadata_hint')
                              : t('manager_updates.check_failed_hint')}
                  </p>
                  {status?.last_error && (!checkErrorKind || checkErrorKind === 'unknown') && (
                    <code className={styles.errorDetail}>{status.last_error}</code>
                  )}
                </div>
              )}

              {showStandaloneStaleNote && (
                <p className={styles.warning} role="status">
                  {t('manager_updates.stale')}
                </p>
              )}
            </div>
          )}
        </Card>
      </section>

      <CPAUpdateCard
        key={cpa.scope}
        flow={cpa}
        disabledByRecovery={cpaMutationLocked}
        hideHeaderCheck
        hostPlatform={hostPlatform}
        cdnPresets={cdnPresets}
      />
      <ManagerUpdateDrawer
        open={drawerOpen}
        activeTab={drawerTab}
        onTabChange={setDrawerTab}
        onClose={() => setDrawerOpen(false)}
        available={available}
        busy={busy}
        status={status}
        statusTone={drawerStatusTone}
        currentVersion={currentVersion}
        runningVersion={effectiveRunningVersion}
        baseImageVersion={baseImageVersion}
        runningSlot={runningSlot}
        panelVersion={panelVersion}
        channel={channel}
        channelOptions={channelOptions}
        onChangeChannel={handleChangeChannel}
        info={info}
        upgradeAllowed={upgradeAllowed}
        activeSelfUpdate={activeSelfUpdate}
        selfUpdateSupported={selfUpdateSupported}
        recoveryRequired={recoveryRequired}
        hasConnection={hasConnection}
        slotBusy={slotBusy}
        inTrialOrReconnect={inFocusedTrialOrReconnect || asyncActivationLocked}
        ambiguousLocked={ambiguousLocked}
        offlineFile={offlineFile}
        offlineUploadError={offlineUploadError}
        matchedSlotAsset={matchedSlotAsset}
        hostPlatform={hostPlatform}
        cdnPresets={cdnPresets}
        cdnPrefix={cdnPrefix}
        onCdnPrefixChange={setCdnPrefix}
        offlineVersion={offlineVersion}
        offlineVersionValid={offlineVersionValid}
        offlineVersionAutoDetected={offlineVersionAutoDetected}
        onSelectOfflineFile={handleSelectOfflineFile}
        onClearOfflineFile={handleClearOfflineFile}
        onChangeOfflineVersion={handleChangeOfflineVersion}
        onOfflineUpload={handleOfflineUpload}
        activeOfflineUploadMode={activeOfflineUploadMode}
        slotProgressUI={slotProgressUI}
        slotErrorGuidance={slotErrorGuidance}
        stagedSlots={stagedSlotItems}
        onActivateStaged={(version) => {
          if (mutationLocked) return;
          setDrawerOpen(false);
          setConfirmation({ kind: 'activate', scope: connectionScope, version });
        }}
        onDeleteStaged={handleDeleteStaged}
        onCheckNow={handleCheckAll}
        checking={checkingAll}
        checkDisabled={checkAllDisabled}
      />

      <Modal
        open={!!activeConfirmation}
        className={styles.cpaConfirmation}
        onClose={() => setConfirmation(null)}
        title={t(
          activeConfirmation?.kind === 'rollback'
            ? 'manager_updates.slot_rollback_confirm_title'
            : activeConfirmation?.kind === 'update_now'
              ? 'manager_updates.update_now_title'
              : 'manager_updates.slot_activate_title',
          { version: confirmationVersion }
        )}
        footer={
          <>
            <Button type="button" variant="ghost" size="sm" onClick={() => setConfirmation(null)}>
              {t('common.cancel')}
            </Button>
            <Button
              type="button"
              variant={activeConfirmation?.kind === 'rollback' ? 'danger' : 'primary'}
              size="sm"
              disabled={!confirmationAllowed}
              onClick={() => void handleConfirmAction()}
            >
              {t(
                activeConfirmation?.kind === 'rollback'
                  ? 'manager_updates.slot_rollback_confirm_btn'
                  : activeConfirmation?.kind === 'update_now'
                    ? 'manager_updates.update_now_confirm'
                    : 'manager_updates.slot_activate_confirm'
              )}
            </Button>
          </>
        }
      >
        <p className={styles.confirmationText}>
          {t(
            activeConfirmation?.kind === 'rollback'
              ? 'manager_updates.slot_rollback_confirm_warning'
              : activeConfirmation?.kind === 'update_now'
                ? 'manager_updates.update_now_warning'
                : 'manager_updates.slot_activate_warning',
            { version: confirmationVersion }
          )}
        </p>
        <ul className={styles.confirmationChecklist}>
          {activeConfirmation?.kind === 'rollback' ? (
            <>
              <li>
                {t('manager_updates.modal_rollback_impact_1', {
                  version: confirmationVersion,
                })}
              </li>
              <li>
                {t('manager_updates.modal_rollback_impact_2', {
                  version: confirmationVersion,
                })}
              </li>
              <li>
                {t('manager_updates.modal_rollback_impact_3', {
                  version: confirmationVersion,
                })}
              </li>
            </>
          ) : (
            <>
              <li>
                {t('manager_updates.modal_activate_impact_1', {
                  version: confirmationVersion,
                })}
              </li>
              <li>
                {t('manager_updates.modal_activate_impact_2', {
                  version: confirmationVersion,
                })}
              </li>
              <li>
                {t('manager_updates.modal_activate_impact_3', {
                  version: confirmationVersion,
                })}
              </li>
            </>
          )}
        </ul>
      </Modal>
    </div>
  );
}
