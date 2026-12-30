import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { Card } from '@/components/ui/Card';
import { Button } from '@/components/ui/Button';
import { WorkspaceCardsSkeleton } from '@/components/ui/Skeleton';
import { PageControlBar } from '@/components/common/PageControlBar';
import { SectionActionFooter } from '@/components/common/SectionActionFooter';
import { useDatabaseMaintenance } from '@/components/common/useDatabaseMaintenance';
import { useHeaderRefresh } from '@/hooks/useHeaderRefresh';
import { useIsRouteActive } from '@/router/routeActivity';
import {
  IconChartLine,
  IconCheck,
  IconChevronRight,
  IconClock,
  IconCode,
  IconCopy,
  IconModelCluster,
  IconRefreshCw,
  IconRotateCcw,
  IconSatellite,
  IconSearch,
  IconShieldCheck,
  IconTriangleAlert,
  IconX,
} from '@/components/ui/icons';
import { usePanelFeatureAvailability } from '@/hooks/usePanelFeatureAvailability';
import i18nGlobal from '@/i18n';
import type { LocalizedText } from '@/i18n/localizedText';
import { formatLocalizedText } from '@/i18n/localizedText';
import { isGatewayPendingError } from '@/services/api/models';
import {
  getUsageServiceErrorCode,
  usageServiceApi,
  type UsageServiceStatus,
} from '@/services/api/usageService';
import {
  DEFAULT_SWR_STALE_TIME_MS,
  buildSwrScopeKey,
  captureSwrWriteToken,
  readSwrSnapshot,
  trackSwrActivity,
  writeSwrSnapshot,
  type SwrWriteToken,
} from '@/services/cache/swrCache';
import { invalidateRuntimeCaches } from '@/services/cache/swrInvalidation';
import { useAuthStore, useConfigStore, useModelsStore, useNotificationStore } from '@/stores';
import {
  normalizeModelKeys,
  type ModelSyncNotificationOutcome,
} from '@/stores/useModelsStore';
import type { AuthSessionMode, AuthState, ConnectionStatus } from '@/types';
import { copyToClipboard } from '@/utils/clipboard';
import { resolveCollectorErrorHintKey } from '@/utils/collectorErrorHint';
import { formatFileSize } from '@/utils/format';
import { classifyModels } from '@/utils/models';
import { createPublicApiClient, PublicApiError } from '@/fullweb/publicApi';
import type { FullWebCredential, PublicApiClient } from '@/fullweb/publicApi';
import type { ArtifactStatus } from '@/fullweb/freshArtifact';
import { DatabaseStatusCard } from './components/DatabaseStatusCard';
import './RuntimeStatusPage.scss';

export type RuntimeStatusGateway = {
  identity?: string;
  generation?: number;
  protocolVersion?: string;
  state: string;
  ready: boolean;
  version?: string;
  // The External class of the observed version: what this Manager proved about a
  // CPA it does not own. Embedded leaves both empty; its artifact is the
  // authority, not a version.
  versionSupport?: 'supported' | 'unsupported' | 'unknown' | string;
  writeBlocked?: boolean;
  artifactId?: string;
  capabilities?: string[];
  recovery?: { state: string; attemptsRemaining: number };
};

export type RuntimeStatusResponse = {
  mode: 'embedded' | 'external';
  status: string;
  observedAt?: string;
  manager: { state: string };
  gateway?: RuntimeStatusGateway;
  lastKnown?: RuntimeStatusGateway;
  errorCode?: string;
};

// Only local snapshots may lack a deployment mode, before any successful observation.
type RuntimeSnapshotStatus = Omit<RuntimeStatusResponse, 'mode'> & {
  mode: RuntimeStatusResponse['mode'] | undefined;
};

type RuntimeOperation = {
  requestId: string;
  action: 'start' | 'stop' | 'restart';
  operationId: string;
  state: string;
  failureCode?: string;
  updatedAt?: string;
};

const defaultClient = createPublicApiClient();
const POLL_MS = 30_000;

function newRequestId() {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return crypto.randomUUID();
  }
  return `runtime-${Date.now()}-${Math.random().toString(16).slice(2)}`;
}

function scheduleTimer(callback: () => void, delayMs: number): number {
  const setTimer =
    typeof window !== 'undefined' && typeof window.setTimeout === 'function'
      ? window.setTimeout.bind(window)
      : globalThis.setTimeout.bind(globalThis);
  return Number(setTimer(callback, delayMs));
}

function parseEngineArtifact(value: unknown): Pick<ArtifactStatus, 'active' | 'required'> | null {
  if (!value || typeof value !== 'object') return null;
  const raw = value as Record<string, unknown>;
  if (raw.schemaVersion !== 1 || typeof raw.required !== 'boolean') return null;
  if (raw.active === null || raw.active === undefined) {
    return raw.required ? { active: null, required: true } : null;
  }
  if (typeof raw.active !== 'object') return null;
  const active = raw.active as Record<string, unknown>;
  if (
    typeof active.artifactId !== 'string' ||
    !/^sha256:[a-f0-9]{64}$/.test(active.artifactId) ||
    (active.origin !== 'bundled' && active.origin !== 'acquired') ||
    raw.required !== false
  ) {
    return null;
  }
  return {
    active: { artifactId: active.artifactId, origin: active.origin },
    required: false,
  };
}

function pillToneForState(state: string | undefined): string {
  switch (state) {
    case 'healthy':
    case 'ready':
    case 'online':
    case 'running':
      return 'is-success';
    case 'degraded':
    case 'starting':
      return 'is-warning';
    case 'offline':
    case 'error':
    case 'failed':
      return 'is-danger';
    default:
      return 'is-neutral';
  }
}

function pillToneForOperation(state: string | undefined): string {
  switch (state) {
    case 'succeeded':
      return 'is-success';
    case 'failed':
      return 'is-danger';
    case 'accepted':
    case 'running':
    case 'unknown':
      return 'is-warning';
    default:
      return 'is-info';
  }
}

function formatGatewayVersion(version: string | undefined): string {
  const trimmed = version?.trim();
  if (!trimmed) return '—';
  return /^v/i.test(trimmed) ? trimmed : `v${trimmed}`;
}

function formatArtifactDigest(artifactId: string | undefined): string {
  const trimmed = artifactId?.trim();
  if (!trimmed) return '';
  if (trimmed.startsWith('sha256:') && trimmed.length > 22) {
    const hex = trimmed.slice('sha256:'.length);
    return `sha256:${hex.slice(0, 8)}…${hex.slice(-5)}`;
  }
  if (trimmed.length > 24) {
    return `${trimmed.slice(0, 14)}…${trimmed.slice(-6)}`;
  }
  return trimmed;
}

function resolveCurrentGateway(
  status: RuntimeSnapshotStatus | null
): RuntimeStatusGateway | undefined {
  if (!status || status.status === 'unknown') return undefined;
  const gateway = status.gateway;
  if (!gateway || !gateway.state || gateway.state === 'unknown') return undefined;
  return gateway;
}

function canPerformLifecycleAction(
  status: RuntimeSnapshotStatus | null,
  action: RuntimeOperation['action']
): boolean {
  if (status?.mode !== 'embedded') return false;
  const gateway = resolveCurrentGateway(status);
  if (!gateway) return false;
  if (action === 'start') {
    return gateway.state === 'offline' && Boolean(gateway.capabilities?.includes('start'));
  }
  if (action === 'restart') {
    return gateway.state !== 'offline' && Boolean(gateway.capabilities?.includes('restart'));
  }
  return Boolean(gateway.capabilities?.includes('stop'));
}

function buildUnreachableRuntimeStatus(
  current: RuntimeSnapshotStatus | null
): RuntimeSnapshotStatus {
  const lastKnown = resolveCurrentGateway(current) ?? current?.lastKnown;
  return {
    mode: current?.mode,
    status: 'unknown',
    ...(current?.observedAt ? { observedAt: current.observedAt } : {}),
    manager: { state: 'unknown' },
    ...(lastKnown ? { lastKnown } : {}),
    errorCode: 'manager_unreachable',
  };
}

let nextRuntimeSwrSeq = 0;
const latestRuntimeStatusSwrSeq = new Map<string, number>();
const latestRuntimeUsageSwrSeq = new Map<string, number>();

function claimLatestRuntimeSwrSeq(map: Map<string, number>, scopeKey: string): number {
  const seq = ++nextRuntimeSwrSeq;
  if (!map.has(scopeKey) && map.size >= 64) {
    const oldestKey = map.keys().next().value;
    if (oldestKey !== undefined) {
      map.delete(oldestKey);
    }
  }
  map.set(scopeKey, seq);
  return seq;
}

function getStatusAuthSignature(
  authState: Pick<AuthState, 'apiBase' | 'isAuthenticated' | 'managementKey'> & {
    connectionStatus: ConnectionStatus;
    sessionMode: AuthSessionMode | '';
  },
  propCredential?: string
): string {
  return JSON.stringify([
    Boolean(authState.isAuthenticated),
    authState.connectionStatus,
    authState.apiBase,
    authState.sessionMode,
    authState.managementKey,
    propCredential ?? '',
  ]);
}

const getModelConfigStatus = ({
  config,
  loading,
  error,
}: {
  config: unknown;
  loading: boolean;
  error: string | null;
}) => (config || error !== null ? 'ready' : loading ? 'loading' : 'idle');

function notifyModelSyncOutcome(result: ModelSyncNotificationOutcome): void {
  const { showNotification } = useNotificationStore.getState();
  const translate = i18nGlobal.t.bind(i18nGlobal);
  if (result.kind === 'readback') {
    if (result.outcome.status === 'ok') {
      showNotification(
        translate('system_info.models_sync_upstream_success', {
          count: result.outcome.models.length,
        }),
        'success'
      );
    } else if (result.outcome.status !== 'aborted') {
      showNotification(translate('system_info.models_error'), 'error');
    }
    return;
  }

  const err = result.error;
  let status: number | undefined;
  if (err && typeof err === 'object') {
    if (
      'response' in err &&
      err.response &&
      typeof err.response === 'object' &&
      'status' in err.response &&
      typeof err.response.status === 'number'
    ) {
      status = err.response.status;
    } else if ('status' in err && typeof err.status === 'number') {
      status = err.status;
    }
  }
  if (status === 404 || status === 405) {
    showNotification(translate('system_info.models_sync_upstream_unsupported'), 'warning');
  } else if (isGatewayPendingError(err) || status === 503) {
    showNotification(translate('system_info.models_gateway_pending'), 'warning');
  } else {
    const code = getUsageServiceErrorCode(err);
    const detail = code
      ? formatLocalizedText(
          {
            key: `usage_service_errors.${code}`,
            fallbackKey: 'usage_service_errors.request_failed',
          },
          translate
        )
      : err instanceof Error
        ? err.message
        : String(err);
    showNotification(
      translate('system_info.models_sync_upstream_failed', { error: detail }),
      'error'
    );
  }
}

export function RuntimeStatusPage({
  client = defaultClient,
  credential,
  onUnauthorized,
}: {
  client?: PublicApiClient;
  credential?: string;
  onUnauthorized?: () => void;
} = {}) {
  const { t, i18n } = useTranslation();
  const { refresh: refreshMaintenance } = useDatabaseMaintenance();
  const isRouteActive = useIsRouteActive();
  const auth = useAuthStore();
  const config = useConfigStore((state) => state.config);
  const configStatus = useConfigStore(getModelConfigStatus);
  const models = useModelsStore((state) => state.models);
  const modelsLoading = useModelsStore((state) => state.loading);
  const modelsError = useModelsStore((state) => state.error);
  const modelsCache = useModelsStore((state) => state.cache);
  const modelsSyncing = useModelsStore((state) => state.syncing);
  const modelsForcePending = useModelsStore((state) => state.forcePending);
  const modelsLastFailure = useModelsStore((state) => state.lastFailure);
  const pendingSyncOpen = useModelsStore((state) => state.pendingSyncOpen);
  const modelSessionEpoch = useModelsStore((state) => state.sessionEpoch);
  const consumePendingSyncOpen = useModelsStore((state) => state.consumePendingSyncOpen);
  const featureAvailability = usePanelFeatureAvailability();
  const { showConfirmation, hideConfirmation, showNotification } = useNotificationStore();
  const managerCredential = credential || auth.managementKey;

  const stateLabel = (value: string | undefined, fallback: string) => {
    if (!value) return fallback;
    const key = `runtime_status.state_${value}`;
    return i18n.exists(key) ? t(key) : value.replace(/_/g, ' ');
  };
  const operationLabel = (value: string | undefined) => {
    const key = `runtime_status.operation_${value ?? 'unknown'}`;
    if (i18n.exists(key)) return t(key);
    return value ? value.replace(/_/g, ' ') : t('runtime_status.operation_unknown');
  };

  // Discovering the usage service does not change the runtime client.
  const runtimeScopeKey = buildSwrScopeKey([auth.apiBase, auth.sessionMode, managerCredential]);
  const usageScopeKey = buildSwrScopeKey([
    auth.apiBase,
    managerCredential,
    featureAvailability.managerServiceBase,
  ]);
  const [initialRuntimeSnapshot] = useState(() =>
    readSwrSnapshot<{
      status: RuntimeSnapshotStatus;
      artifact: Pick<ArtifactStatus, 'active' | 'required'> | null;
    }>(runtimeScopeKey, ['runtime-status'])
  );
  const [initialUsageStatusSnapshot] = useState(() =>
    readSwrSnapshot<UsageServiceStatus>(usageScopeKey, ['runtime-usage-status'])
  );

  const [status, setStatus] = useState<RuntimeSnapshotStatus | null>(
    () => initialRuntimeSnapshot?.data.status ?? null
  );
  const [operation, setOperation] = useState<RuntimeOperation | null>(null);
  const [artifact, setArtifact] = useState<Pick<ArtifactStatus, 'active' | 'required'> | null>(
    () => initialRuntimeSnapshot?.data.artifact ?? null
  );
  const [usageStatus, setUsageStatus] = useState<UsageServiceStatus | null>(
    () => initialUsageStatusSnapshot?.data ?? null
  );
  const [usageStatusLoading, setUsageStatusLoading] = useState(false);
  const [usageStatusError, setUsageStatusError] = useState('');
  const [loading, setLoading] = useState(() => !initialRuntimeSnapshot);
  const [busy, setBusy] = useState(false);
  const statusRef = useRef<RuntimeSnapshotStatus | null>(status);
  statusRef.current = status;
  const artifactRef = useRef<Pick<ArtifactStatus, 'active' | 'required'> | null>(artifact);
  artifactRef.current = artifact;
  const unauthorizedScopeRef = useRef<string | null>(null);
  const operationSeqRef = useRef(0);
  const runtimeScopeKeyRef = useRef(runtimeScopeKey);
  runtimeScopeKeyRef.current = runtimeScopeKey;
  const usageScopeKeyRef = useRef(usageScopeKey);
  usageScopeKeyRef.current = usageScopeKey;
  const isRouteActiveRef = useRef(isRouteActive);
  isRouteActiveRef.current = isRouteActive;
  const mountedRef = useRef(true);
  const confirmGenerationRef = useRef(0);
  const pendingConfirmationRef = useRef<{
    action: 'stop' | 'restart';
    generation: number;
    scopeKey: string;
    options: Parameters<typeof showConfirmation>[0];
  } | null>(null);
  const closeOwnedConfirmation = useCallback(
    (targetOptions?: Parameters<typeof showConfirmation>[0]) => {
      confirmGenerationRef.current += 1;
      const pending = pendingConfirmationRef.current;
      const owned = targetOptions ?? pending?.options ?? null;
      if (!targetOptions || pending?.options === targetOptions) {
        pendingConfirmationRef.current = null;
      }
      if (!owned) return;
      const active = useNotificationStore.getState().confirmation;
      if (active.isOpen && active.options === owned) {
        hideConfirmation();
      }
    },
    [hideConfirmation]
  );
  const prevRuntimeScopeKeyRef = useRef(runtimeScopeKey);
  const statusSessionIdRef = useRef(0);
  const statusAuthSigRef = useRef<string | null>(null);
  if (statusAuthSigRef.current === null) {
    statusAuthSigRef.current = getStatusAuthSignature(auth, credential);
  }
  const maintenanceRefreshRef = useRef(refreshMaintenance);

  useLayoutEffect(() => {
    if (prevRuntimeScopeKeyRef.current === runtimeScopeKey) {
      return;
    }
    prevRuntimeScopeKeyRef.current = runtimeScopeKey;
    statusSessionIdRef.current += 1;
    requestRef.current += 1;
    operationSeqRef.current += 1;
    busyRef.current = false;
    setBusy(false);
    unauthorizedScopeRef.current = null;
    closeOwnedConfirmation();
    const nextRuntimeSnapshot = readSwrSnapshot<{
      status: RuntimeSnapshotStatus;
      artifact: Pick<ArtifactStatus, 'active' | 'required'> | null;
    }>(runtimeScopeKey, ['runtime-status']);
    const nextStatus = nextRuntimeSnapshot?.data.status ?? null;
    const nextArtifact = nextRuntimeSnapshot?.data.artifact ?? null;
    statusRef.current = nextStatus;
    artifactRef.current = nextArtifact;
    setStatus(nextStatus);
    setArtifact(nextArtifact);
    setOperation(null);
    setLoading(!nextRuntimeSnapshot);
    setCollapsedAnomalyKey(null);
  }, [closeOwnedConfirmation, runtimeScopeKey]);
  const prevUsageScopeKeyRef = useRef(usageScopeKey);
  useLayoutEffect(() => {
    if (prevUsageScopeKeyRef.current === usageScopeKey) return;
    prevUsageScopeKeyRef.current = usageScopeKey;
    usageRequestRef.current += 1;
    const snapshot = readSwrSnapshot<UsageServiceStatus>(usageScopeKey, ['runtime-usage-status']);
    setUsageStatus(snapshot?.data ?? null);
    setUsageStatusLoading(false);
    setUsageStatusError('');
  }, [usageScopeKey]);
  const [modelsOpen, setModelsOpen] = useState(false);
  const [modelQuery, setModelQuery] = useState('');
  const [copiedModel, setCopiedModel] = useState<string | null>(null);
  const [copiedArtifact, setCopiedArtifact] = useState(false);
  const [detailsOpen, setDetailsOpen] = useState(false);
  const [copiedDetails, setCopiedDetails] = useState(false);
  const [collapsedAnomalyKey, setCollapsedAnomalyKey] = useState<string | null>(null);

  const requestRef = useRef(0);
  const usageRequestRef = useRef(0);
  const modelScope =
    auth.connectionStatus === 'connected' && auth.apiBase
      ? JSON.stringify([
          auth.apiBase,
          auth.sessionMode,
          auth.managementKey,
          credential || auth.managementKey,
          Boolean(auth.isAuthenticated),
        ])
      : null;
  const busyRef = useRef(false);
  const copyTimerRef = useRef<number | null>(null);
  const modelCopyTimerRef = useRef<number | null>(null);
  const artifactCopyTimerRef = useRef<number | null>(null);
  const lastPollAtRef = useRef<number | null>(null);
  const lastRefreshFnRef = useRef<(() => Promise<void>) | null>(null);
  const lastUsagePollRef = useRef<{ refresh: () => Promise<void>; at: number } | null>(null);

  useLayoutEffect(() => {
    if (!isRouteActive) {
      closeOwnedConfirmation();
    }
  }, [closeOwnedConfirmation, isRouteActive]);

  useLayoutEffect(() => {
    if (
      pendingConfirmationRef.current &&
      !canPerformLifecycleAction(status, pendingConfirmationRef.current.action)
    ) {
      closeOwnedConfirmation();
    }
  }, [closeOwnedConfirmation, status]);

  useLayoutEffect(() => {
    mountedRef.current = true;
    const syncStatusSession = () => {
      const nextSig = getStatusAuthSignature(useAuthStore.getState(), credential);
      if (nextSig !== statusAuthSigRef.current) {
        statusAuthSigRef.current = nextSig;
        statusSessionIdRef.current += 1;
      }
    };
    syncStatusSession();
    const unsubscribe = useAuthStore.subscribe(syncStatusSession);
    return () => {
      mountedRef.current = false;
      operationSeqRef.current += 1;
      busyRef.current = false;
      closeOwnedConfirmation();
      unsubscribe();
    };
  }, [closeOwnedConfirmation, credential]);

  const statusAuthSignature = getStatusAuthSignature(auth, credential);
  const capturePageOwner = useCallback(() => {
    if (!mountedRef.current || statusAuthSigRef.current !== statusAuthSignature ||
      prevRuntimeScopeKeyRef.current !== runtimeScopeKey) return null;
    const sessionId = statusSessionIdRef.current;
    return () => mountedRef.current && statusSessionIdRef.current === sessionId;
  }, [runtimeScopeKey, statusAuthSignature]);

  useLayoutEffect(() => {
    maintenanceRefreshRef.current = refreshMaintenance;
  }, [refreshMaintenance]);

  useLayoutEffect(() => {
    useModelsStore.getState().notifyRuntimeConsumerMounted(true);
    return () => useModelsStore.getState().notifyRuntimeConsumerMounted(false);
  }, []);

  const configApiKeysKey = useMemo(
    () => JSON.stringify(normalizeModelKeys(config?.apiKeys)),
    [config?.apiKeys]
  );

  useLayoutEffect(() => {
    useModelsStore.getState().setSessionRouteActive(isRouteActive, credential);
  }, [credential, isRouteActive, modelScope, modelSessionEpoch]);

  useLayoutEffect(() => {
    if (pendingSyncOpen && consumePendingSyncOpen()) {
      setModelsOpen(true);
    }
  }, [consumePendingSyncOpen, pendingSyncOpen]);
  useEffect(
    () => () => {
      if (copyTimerRef.current !== null) {
        globalThis.clearTimeout(copyTimerRef.current);
        copyTimerRef.current = null;
      }
      if (modelCopyTimerRef.current !== null) {
        globalThis.clearTimeout(modelCopyTimerRef.current);
        modelCopyTimerRef.current = null;
      }
      if (artifactCopyTimerRef.current !== null) {
        globalThis.clearTimeout(artifactCopyTimerRef.current);
        artifactCopyTimerRef.current = null;
      }
    },
    []
  );

  const otherLabel = useMemo(() => t('system_info.models_group_unclassified'), [t]);
  const groupedModels = useMemo(() => classifyModels(models, { otherLabel }), [models, otherLabel]);

  const normalizedModelQuery = modelQuery.trim().toLowerCase();
  const filteredModelGroups = useMemo(() => {
    if (!normalizedModelQuery) return groupedModels;
    return groupedModels
      .map((group) => {
        const groupMatches = group.label.toLowerCase().includes(normalizedModelQuery);
        const items = groupMatches
          ? group.items
          : group.items.filter(
              (model) =>
                model.name.toLowerCase().includes(normalizedModelQuery) ||
                (model.alias && model.alias.toLowerCase().includes(normalizedModelQuery))
            );
        return { ...group, items };
      })
      .filter((group) => group.items.length > 0);
  }, [groupedModels, normalizedModelQuery]);

  const filteredModelsCount = useMemo(
    () => filteredModelGroups.reduce((sum, group) => sum + group.items.length, 0),
    [filteredModelGroups]
  );

  const refreshUsageStatus = useCallback(async () => {
      const ownsPage = capturePageOwner();
      if (!ownsPage) return;
      const scopeKey = usageScopeKey;
      if (
        !featureAvailability.managerServiceAvailable ||
        !featureAvailability.managerServiceBase ||
        !managerCredential
      ) {
        return;
      }
      const cached = readSwrSnapshot<UsageServiceStatus>(
        scopeKey,
        ['runtime-usage-status'],
        DEFAULT_SWR_STALE_TIME_MS
      );
      const reqId = ++usageRequestRef.current;
      const swrSeq = claimLatestRuntimeSwrSeq(latestRuntimeUsageSwrSeq, scopeKey);
      const isCurrentUsageRequest = () =>
        ownsPage() && reqId === usageRequestRef.current && usageScopeKeyRef.current === scopeKey;
      const swrWriteToken = captureSwrWriteToken(scopeKey, ['runtime-usage-status']);
      if (!cached) {
        setUsageStatusLoading(true);
      }
      setUsageStatusError('');
      try {
        const next = await trackSwrActivity(
          usageServiceApi.getStatus(featureAvailability.managerServiceBase, managerCredential)
        );
        if (!isCurrentUsageRequest()) return;
        setUsageStatus(next);
        if (latestRuntimeUsageSwrSeq.get(scopeKey) === swrSeq) {
          writeSwrSnapshot(scopeKey, ['runtime-usage-status'], next, swrWriteToken);
        }
      } catch (err) {
        if (isCurrentUsageRequest()) {
          setUsageStatusError(err instanceof Error ? err.message : String(err));
        }
      } finally {
        if (isCurrentUsageRequest()) {
          setUsageStatusLoading(false);
        }
      }
    },
    [
      capturePageOwner,
      featureAvailability.managerServiceAvailable,
      featureAvailability.managerServiceBase,
      managerCredential,
      usageScopeKey,
    ]
  );

  const requestModelRefresh = useCallback(
    () => useModelsStore.getState().requestSessionModelRefresh({ credential }),
    [credential]
  );

  const syncUpstreamModels = useCallback(
    () =>
      useModelsStore.getState().syncUpstreamModels({
        credential,
        onNotify: notifyModelSyncOutcome,
      }),
    [credential]
  );

  const refreshRuntime = useCallback(async () => {
      const ownsPage = capturePageOwner();
      if (!ownsPage) return;
      const scopeKey = runtimeScopeKey;
      if (!managerCredential) {
        closeOwnedConfirmation();
        setLoading(false);
        return;
      }
      lastPollAtRef.current = Date.now();
      const requestId = ++requestRef.current;
      const swrSeq = claimLatestRuntimeSwrSeq(latestRuntimeStatusSwrSeq, scopeKey);
      const isCurrentStatusRequest = () =>
        ownsPage() &&
        requestId === requestRef.current &&
        runtimeScopeKeyRef.current === scopeKey;
      let activeWriteToken: SwrWriteToken | null = captureSwrWriteToken(scopeKey, [
        'runtime-status',
      ]);
      const writeRuntimeSnapshot = (
        nextStatus: RuntimeSnapshotStatus,
        nextArtifact: Pick<ArtifactStatus, 'active' | 'required'> | null
      ) => {
        if (!activeWriteToken || latestRuntimeStatusSwrSeq.get(scopeKey) !== swrSeq) {
          return;
        }
        if (
          writeSwrSnapshot(
            scopeKey,
            ['runtime-status'],
            {
              status: nextStatus,
              artifact: nextArtifact,
            },
            activeWriteToken
          )
        ) {
          activeWriteToken = captureSwrWriteToken(scopeKey, ['runtime-status']);
        } else {
          activeWriteToken = null;
        }
      };
      const publishRuntimeStatus = (
        nextStatus: RuntimeSnapshotStatus,
        nextArtifact: Pick<ArtifactStatus, 'active' | 'required'> | null
      ) => {
        statusRef.current = nextStatus;
        artifactRef.current = nextArtifact;
        setStatus(nextStatus);
        setArtifact(nextArtifact);
        if (
          pendingConfirmationRef.current &&
          !canPerformLifecycleAction(nextStatus, pendingConfirmationRef.current.action)
        ) {
          closeOwnedConfirmation();
        }
        writeRuntimeSnapshot(nextStatus, nextArtifact);
      };
      const adminCredential: FullWebCredential = {
        kind: 'admin',
        value: managerCredential,
      };
      let artifactPromise: Promise<void> = Promise.resolve();
      try {
        const next = await trackSwrActivity(
          client.get<RuntimeStatusResponse>('runtime/status', adminCredential)
        );
        if (!isCurrentStatusRequest()) return;
        unauthorizedScopeRef.current = null;
        if (next.mode === 'embedded') {
          publishRuntimeStatus(next, artifactRef.current);
          artifactPromise = trackSwrActivity(
            client.get<unknown>('runtime/artifact', adminCredential).then(
              (raw) => parseEngineArtifact(raw),
              () => null
            )
          ).then((nextArtifact) => {
            if (!isCurrentStatusRequest()) {
              return;
            }
            artifactRef.current = nextArtifact;
            setArtifact(nextArtifact);
            writeRuntimeSnapshot(next, nextArtifact);
          });
        } else {
          publishRuntimeStatus(next, null);
        }
      } catch (error) {
        if (!isCurrentStatusRequest()) return;
        closeOwnedConfirmation();
        if (error instanceof PublicApiError && error.kind === 'authentication') {
          unauthorizedScopeRef.current = scopeKey;
          onUnauthorized?.();
        } else {
          const previous =
            statusRef.current ??
            readSwrSnapshot<{ status: RuntimeSnapshotStatus }>(scopeKey, ['runtime-status'])?.data
              .status ??
            null;
          publishRuntimeStatus(buildUnreachableRuntimeStatus(previous), null);
        }
      } finally {
        if (isCurrentStatusRequest()) setLoading(false);
        await artifactPromise;
      }
    },
    [
      capturePageOwner,
      client,
      closeOwnedConfirmation,
      managerCredential,
      onUnauthorized,
      runtimeScopeKey,
    ]
  );

  const refresh = useCallback(async () => {
    lastUsagePollRef.current = { refresh: refreshUsageStatus, at: Date.now() };
    const usage = refreshUsageStatus();
    await refreshRuntime();
    await usage;
  }, [refreshRuntime, refreshUsageStatus]);

  useEffect(() => {
    if (!isRouteActive) {
      return undefined;
    }
    const now = Date.now();
    const refreshChanged = lastRefreshFnRef.current !== refreshRuntime;
    const isStale = lastPollAtRef.current === null || now - lastPollAtRef.current >= POLL_MS;
    if (refreshChanged || isStale) {
      lastRefreshFnRef.current = refreshRuntime;
      void refreshRuntime();
    }
    const lastUsage = lastUsagePollRef.current;
    if (lastUsage?.refresh !== refreshUsageStatus || now - lastUsage.at >= POLL_MS) {
      lastUsagePollRef.current = { refresh: refreshUsageStatus, at: now };
      void refreshUsageStatus();
    }
    const timer = window.setInterval(() => {
      if (document.visibilityState === 'visible') {
        lastPollAtRef.current = Date.now();
        void refresh();
      }
    }, POLL_MS);
    return () => window.clearInterval(timer);
  }, [isRouteActive, refresh, refreshRuntime, refreshUsageStatus]);

  useEffect(() => {
    const store = useModelsStore.getState();
    const autoState = store.getSessionAutoState(credential);
    if (modelScope === null || autoState.scope !== modelScope) return;
    // A pending sync owns revalidation, including re-entry while its POST is pending.
    if (!isRouteActive || store.forcePending || store.syncing) return;
    if (autoState.initialReadStarted) {
      if (autoState.autoKeys === configApiKeysKey) return;
      void store.readSessionModels({
        credential,
        keysHint: configApiKeysKey,
      });
      return;
    }

    let cancelled = false;
    const readFirst = () => {
      if (cancelled) return;
      const latestStore = useModelsStore.getState();
      const latestState = latestStore.getSessionAutoState(credential);
      if (
        latestState.scope !== modelScope ||
        latestState.epoch !== autoState.epoch ||
        latestState.initialReadStarted ||
        latestStore.forcePending ||
        latestStore.syncing
      ) {
        return;
      }
      const current = useConfigStore.getState();
      if (getModelConfigStatus(current) === 'loading') return;
      const resolvedKeys = JSON.stringify(normalizeModelKeys(current.config?.apiKeys));
      void latestStore.readSessionModels({
        credential,
        keysHint: resolvedKeys,
      });
    };
    const currentConfigStatus = getModelConfigStatus(useConfigStore.getState());
    if (currentConfigStatus === 'ready') readFirst();
    // Child effects can run before MainLayout starts its initial config request.
    else if (currentConfigStatus === 'idle') void Promise.resolve().then(readFirst);
    return () => {
      cancelled = true;
    };
  }, [
    configApiKeysKey,
    configStatus,
    credential,
    isRouteActive,
    modelScope,
    modelSessionEpoch,
    modelsForcePending,
    modelsSyncing,
  ]);

  const handleHeaderRefresh = useCallback(async () => {
    const ownsBatch = capturePageOwner();
    if (!ownsBatch) return;
    const [statusRead, modelRead, maintenanceRead] = await Promise.allSettled([
      refresh(),
      useModelsStore.getState().requestSessionModelRefresh({ credential }),
      refreshMaintenance(),
    ]);
    // Model failure may settle first, but only the original page/session may
    // report a failure once the status/artifact and maintenance reads settle.
    if (!ownsBatch()) return;
    if (maintenanceRead.status === 'fulfilled' && maintenanceRead.value === null &&
      maintenanceRefreshRef.current === refreshMaintenance) {
      throw new Error(t('usage_service_errors.request_failed'));
    }
    if (modelRead.status === 'fulfilled' && modelRead.value.status === 'failed') {
      throw new Error(t('system_info.models_error'));
    }
    const rejected = [statusRead, modelRead, maintenanceRead].find((result) => result.status === 'rejected');
    if (rejected?.status === 'rejected') throw rejected.reason;
  }, [capturePageOwner, credential, refresh, refreshMaintenance, t]);
  useHeaderRefresh(handleHeaderRefresh, !busy);

  const isLifecycleActionEligible = useCallback(
    (candidateStatus: RuntimeSnapshotStatus | null, action: RuntimeOperation['action']) =>
      Boolean(managerCredential) &&
      unauthorizedScopeRef.current !== runtimeScopeKeyRef.current &&
      canPerformLifecycleAction(candidateStatus, action),
    [managerCredential]
  );

  const isOperationActive = useCallback(
    (opSeq: number, scopeKey: string, ownsOperation?: () => boolean) =>
      mountedRef.current &&
      operationSeqRef.current === opSeq &&
      runtimeScopeKeyRef.current === scopeKey &&
      (ownsOperation ? ownsOperation() : true),
    []
  );

  const queryOperation = useCallback(
    async (
      requestId: string,
      opSeq: number,
      scopeKey: string,
      operationCredential: string,
      ownsOperation?: () => boolean
    ) => {
      try {
        const next = await client.get<RuntimeOperation>(`runtime/operations/${requestId}`, {
          kind: 'admin',
          value: operationCredential,
        });
        if (isOperationActive(opSeq, scopeKey, ownsOperation)) {
          setOperation(next);
        }
        return next;
      } catch (error) {
        if (
          error instanceof PublicApiError &&
          error.kind === 'authentication' &&
          isOperationActive(opSeq, scopeKey, ownsOperation)
        ) {
          unauthorizedScopeRef.current = scopeKey;
          closeOwnedConfirmation();
          onUnauthorized?.();
        }
        return null;
      }
    },
    [client, closeOwnedConfirmation, isOperationActive, onUnauthorized]
  );

  const submit = useCallback(
    async (action: RuntimeOperation['action']) => {
      const ownsOperation = capturePageOwner();
      if (
        !ownsOperation ||
        busyRef.current ||
        !mountedRef.current ||
        !isLifecycleActionEligible(statusRef.current, action)
      ) {
        return;
      }
      const submitScopeKey = runtimeScopeKeyRef.current;
      const submitCredential = managerCredential;
      const opSeq = ++operationSeqRef.current;
      busyRef.current = true;
      setBusy(true);
      const requestId = newRequestId();
      try {
        const next = await client.post<RuntimeOperation>(
          'runtime/operations',
          { action, requestId },
          { kind: 'admin', value: submitCredential } satisfies FullWebCredential
        );
        if (!isOperationActive(opSeq, submitScopeKey, ownsOperation)) {
          return;
        }
        requestRef.current += 1;
        setOperation(next);
        invalidateRuntimeCaches();
        if (next.state === 'unknown') {
          await queryOperation(requestId, opSeq, submitScopeKey, submitCredential, ownsOperation);
        }
        if (!isOperationActive(opSeq, submitScopeKey, ownsOperation)) {
          return;
        }
        await refresh();
      } catch (error) {
        if (!isOperationActive(opSeq, submitScopeKey, ownsOperation)) {
          return;
        }
        if (error instanceof PublicApiError && error.kind === 'authentication') {
          unauthorizedScopeRef.current = submitScopeKey;
          closeOwnedConfirmation();
          onUnauthorized?.();
        } else if (error instanceof PublicApiError && error.status === 409) {
          showNotification(
            t('runtime_status.operation_conflict', {
              defaultValue: 'Another runtime operation is already in progress.',
            }),
            'warning'
          );
        } else {
          showNotification(
            t('runtime_status.operation_failed', {
              defaultValue: 'Runtime operation could not be completed.',
            }),
            'error'
          );
        }
      } finally {
        if (isOperationActive(opSeq, submitScopeKey, ownsOperation)) {
          busyRef.current = false;
          setBusy(false);
        }
      }
    },
    [
      capturePageOwner,
      client,
      closeOwnedConfirmation,
      isLifecycleActionEligible,
      isOperationActive,
      managerCredential,
      onUnauthorized,
      queryOperation,
      refresh,
      showNotification,
      t,
    ]
  );
  const submitRef = useRef(submit);
  submitRef.current = submit;

  const requestAction = (action: RuntimeOperation['action']) => {
    if (
      busyRef.current ||
      !mountedRef.current ||
      !isRouteActiveRef.current ||
      !isLifecycleActionEligible(statusRef.current, action)
    ) {
      return;
    }
    if (action === 'stop' || action === 'restart') {
      const generation = ++confirmGenerationRef.current;
      const expectedScopeKey = runtimeScopeKeyRef.current;
      let settled = false;
      const wrappedOptions: Parameters<typeof showConfirmation>[0] = {
        title:
          action === 'stop'
            ? t('runtime_status.stop_title', { defaultValue: 'Stop CPA gateway?' })
            : t('runtime_status.restart_title', { defaultValue: 'Restart CPA gateway?' }),
        message: t('runtime_status.interruption', {
          defaultValue: 'Gateway requests may be interrupted. CPAMP Manager remains available.',
        }),
        confirmText:
          action === 'stop'
            ? t('runtime_status.stop', { defaultValue: 'Stop' })
            : t('runtime_status.restart', { defaultValue: 'Restart' }),
        variant: 'danger',
        onCancel: () => {
          if (pendingConfirmationRef.current?.options === wrappedOptions) {
            pendingConfirmationRef.current = null;
          }
          if (confirmGenerationRef.current === generation) {
            confirmGenerationRef.current += 1;
          }
        },
        onConfirm: async () => {
          if (settled) return;
          if (
            !mountedRef.current ||
            !isRouteActiveRef.current ||
            busyRef.current ||
            confirmGenerationRef.current !== generation ||
            runtimeScopeKeyRef.current !== expectedScopeKey ||
            pendingConfirmationRef.current?.options !== wrappedOptions ||
            useNotificationStore.getState().confirmation.options !== wrappedOptions ||
            !isLifecycleActionEligible(statusRef.current, action)
          ) {
            closeOwnedConfirmation(wrappedOptions);
            return;
          }
          settled = true;
          confirmGenerationRef.current += 1;
          pendingConfirmationRef.current = null;
          await submitRef.current(action);
        },
      };
      pendingConfirmationRef.current = {
        action,
        generation,
        scopeKey: expectedScopeKey,
        options: wrappedOptions,
      };
      showConfirmation(wrappedOptions);
      if (useNotificationStore.getState().confirmation.options !== wrappedOptions) {
        if (pendingConfirmationRef.current?.options === wrappedOptions) {
          pendingConfirmationRef.current = null;
        }
        if (confirmGenerationRef.current === generation) {
          confirmGenerationRef.current += 1;
        }
      }
      return;
    }
    closeOwnedConfirmation();
    void submit(action);
  };

  // External status proves Management API reachability, not inference readiness.
  // A last-known success is not evidence for the current observation.
  const external = status?.mode === 'external';
  const embedded = status?.mode === 'embedded';
  const currentGateway = resolveCurrentGateway(status);
  const lastKnownGateway = status?.lastKnown;
  const hasUnknownGatewayObservation = status !== null && !currentGateway;
  const effectiveRuntimeStatus = hasUnknownGatewayObservation ? 'unknown' : status?.status;
  const writesLabel = !currentGateway
    ? t('runtime_status.unknown', { defaultValue: 'Unknown' })
    : currentGateway.writeBlocked
      ? t('runtime_status.writes_blocked', { defaultValue: 'Blocked by this version' })
      : t('runtime_status.writes_allowed', { defaultValue: 'Not blocked by this version' });
  const anomaly = useMemo(() => {
    if (!status) return null;
    if (hasUnknownGatewayObservation) {
      return {
        tone: 'is-danger',
        happened: t('runtime_status.unknown_happened', {
          defaultValue: 'The latest gateway observation is unavailable.',
        }),
        impact: t('runtime_status.unknown_impact', {
          defaultValue: 'The current gateway state cannot be confirmed.',
        }),
        next: t('runtime_status.unknown_next', {
          defaultValue: 'Refresh or inspect the system logs.',
        }),
      };
    }
    if (currentGateway?.recovery?.state === 'manual_intervention') {
      let recoveryAction: 'start' | 'restart' | null = null;
      if (canPerformLifecycleAction(status, 'start')) {
        recoveryAction = 'start';
      } else if (canPerformLifecycleAction(status, 'restart')) {
        recoveryAction = 'restart';
      }
      return {
        tone: 'is-danger',
        recoveryAction,
        happened: t('runtime_status.manual_happened', {
          defaultValue:
            'Automatic recovery is paused for manual intervention after retries were exhausted or a supervisor lifecycle error occurred.',
        }),
        impact: t('runtime_status.manual_impact', {
          defaultValue:
            'The embedded CPA gateway will not auto-restart until the condition is resolved.',
        }),
        next: t('runtime_status.manual_next', {
          defaultValue:
            'Review logs first, then start or restart the gateway when eligible; selection or persistence failures may require resolving host state.',
        }),
      };
    }
    if (embedded && currentGateway && !currentGateway.ready && currentGateway.state !== 'offline') {
      return {
        tone: 'is-warning',
        happened: t('runtime_status.not_ready_happened', {
          defaultValue: 'The gateway process is running but not ready.',
        }),
        impact: t('runtime_status.not_ready_impact', {
          defaultValue: 'Gateway requests may fail until readiness returns.',
        }),
        next: t('runtime_status.not_ready_next', {
          defaultValue: 'Wait for readiness or restart if the capability is available.',
        }),
      };
    }
    return null;
  }, [currentGateway, embedded, hasUnknownGatewayObservation, status, t]);
  const anomalyKey = anomaly ? `${anomaly.tone}:${anomaly.happened}` : null;
  const anomalyCollapsed = anomalyKey !== null && collapsedAnomalyKey === anomalyKey;

  const collector = usageStatus?.collector;
  const migration = usageStatus?.dataMigration;
  const deadLettersCount = collector?.deadLetters ?? usageStatus?.deadLetters ?? 0;
  const collectorModeValue = collector?.mode || collector?.collector || '';
  const collectorActive = Boolean(collector?.collector && collector.collector !== 'stopped');
  const collectorTransport = collector?.transport || collector?.collector || '';
  const isRespTransport =
    collectorTransport.toLowerCase().includes('resp') ||
    collectorTransport.toLowerCase().includes('redis');
  const collectorHealthState = !collectorActive
    ? {
        label: t('dashboard.health_status_disabled', { defaultValue: 'Disabled' }),
        tone: 'is-neutral',
      }
    : collector?.lastError || deadLettersCount > 0
      ? {
          label: t('dashboard.health_status_warning', { defaultValue: 'Warning' }),
          tone: 'is-warning',
        }
      : {
          label: t('dashboard.health_status_normal', { defaultValue: 'Normal' }),
          tone: 'is-success',
        };

  const formatCollectorTime = (timestampMs?: number) => {
    if (!timestampMs || !Number.isFinite(timestampMs)) return '-';
    return new Date(timestampMs).toLocaleTimeString(i18n.language, {
      hour: '2-digit',
      minute: '2-digit',
      second: '2-digit',
    });
  };

  const diagnosticSnapshot = useMemo(
    () =>
      JSON.stringify(
        {
          mode: status?.mode,
          status: effectiveRuntimeStatus,
          ...(status?.errorCode ? { errorCode: status.errorCode } : {}),
          manager: status?.manager,
          gateway: currentGateway,
          ...(lastKnownGateway ? { lastKnown: lastKnownGateway } : {}),
          observedAt: status?.observedAt,
          operation,
        },
        null,
        2
      ),
    [
      currentGateway,
      effectiveRuntimeStatus,
      lastKnownGateway,
      operation,
      status?.errorCode,
      status?.manager,
      status?.mode,
      status?.observedAt,
    ]
  );

  const detailsMetaItems = useMemo(() => {
    const items: Array<{ label: string; value: string; mono?: boolean }> = [];
    if (currentGateway?.identity) {
      items.push({
        label: t('runtime_status.detail_identity', { defaultValue: 'Identity' }),
        value: currentGateway.identity,
        mono: true,
      });
    }
    if (currentGateway?.protocolVersion) {
      items.push({
        label: t('runtime_status.detail_protocol', { defaultValue: 'Protocol' }),
        value: currentGateway.protocolVersion,
        mono: true,
      });
    }
    if (currentGateway?.generation != null) {
      items.push({
        label: t('runtime_status.detail_generation', { defaultValue: 'Generation' }),
        value: String(currentGateway.generation),
        mono: true,
      });
    }
    if (Array.isArray(currentGateway?.capabilities) && currentGateway.capabilities.length > 0) {
      items.push({
        label: t('runtime_status.detail_capabilities', { defaultValue: 'Capabilities' }),
        value: String(currentGateway.capabilities.length),
        mono: true,
      });
    }
    return items;
  }, [
    currentGateway?.capabilities,
    currentGateway?.generation,
    currentGateway?.identity,
    currentGateway?.protocolVersion,
    t,
  ]);

  const handleCopySnapshot = async (event: React.MouseEvent) => {
    event.preventDefault();
    event.stopPropagation();
    const copied = await copyToClipboard(diagnosticSnapshot);
    if (!copied) return;
    setCopiedDetails(true);
    if (copyTimerRef.current !== null) {
      globalThis.clearTimeout(copyTimerRef.current);
    }
    copyTimerRef.current = scheduleTimer(() => {
      copyTimerRef.current = null;
      setCopiedDetails(false);
    }, 1800);
  };

  const handleCopyArtifact = async () => {
    if (!currentGateway?.artifactId) return;
    const copied = await copyToClipboard(currentGateway.artifactId);
    if (!copied) return;
    setCopiedArtifact(true);
    if (artifactCopyTimerRef.current !== null) {
      globalThis.clearTimeout(artifactCopyTimerRef.current);
    }
    artifactCopyTimerRef.current = scheduleTimer(() => {
      artifactCopyTimerRef.current = null;
      setCopiedArtifact(false);
    }, 1800);
  };

  const handleCopyModel = async (modelName: string) => {
    const copied = await copyToClipboard(modelName);
    if (!copied) return;
    setCopiedModel(modelName);
    showNotification(
      t('runtime_status.model_copied', {
        defaultValue: 'Copied {{model}}',
        model: modelName,
      }),
      'success'
    );
    if (modelCopyTimerRef.current !== null) {
      globalThis.clearTimeout(modelCopyTimerRef.current);
    }
    modelCopyTimerRef.current = scheduleTimer(() => {
      modelCopyTimerRef.current = null;
      setCopiedModel((current) => (current === modelName ? null : current));
    }, 1600);
  };

  const observedLabel = status?.observedAt
    ? t('runtime_status.observed_at', {
        defaultValue: 'Observed {{time}}',
        time: new Date(status.observedAt).toLocaleString(i18n.language),
      })
    : t('runtime_status.no_observation', { defaultValue: 'No observation yet' });

  const recoveryDisplay = useMemo(() => {
    const recovery = currentGateway?.recovery;
    if (!recovery) {
      return { label: '—', tone: '' };
    }
    if (recovery.state === 'manual_intervention') {
      return {
        label: t('runtime_status.recovery_manual', { defaultValue: 'Manual intervention' }),
        tone: 'is-danger',
      };
    }
    if (recovery.state === 'armed') {
      return {
        label: t('runtime_status.recovery_armed', {
          defaultValue: 'Armed · {{count}} left',
          count: recovery.attemptsRemaining,
        }),
        tone: recovery.attemptsRemaining > 0 ? 'is-success' : 'is-warning',
      };
    }
    return {
      label: recovery.state.replace(/_/g, ' '),
      tone: '',
    };
  }, [currentGateway?.recovery, t]);

  const resolvedModelsError = useMemo(() => {
    if (modelsLastFailure) {
      const { error: err, hadCache, sessionMode } = modelsLastFailure;
      const code = getUsageServiceErrorCode(err);
      if (
        sessionMode === 'manager_embedded' &&
        !hadCache &&
        (code === 'invalid_admin_key' || code === 'unauthorized')
      ) {
        return null;
      }
      const detail: LocalizedText | undefined = isGatewayPendingError(err)
        ? { key: 'system_info.models_gateway_pending' }
        : code
          ? {
              key: `usage_service_errors.${code}`,
              fallbackKey: 'usage_service_errors.request_failed',
            }
          : err instanceof Error
            ? { text: err.message }
            : typeof err === 'string'
              ? { text: err }
              : undefined;
      if (detail) {
        return formatLocalizedText(detail, t);
      }
    }
    return modelsError;
  }, [modelsError, modelsLastFailure, t]);

  const engineSourceValue =
    artifact?.active?.origin === 'bundled'
      ? t('runtime_status.engine_source_bundled')
      : artifact?.active?.origin === 'acquired'
        ? t('runtime_status.engine_source_acquired')
        : t('runtime_status.engine_source_required');

  const modeBadgeLabel = external
    ? t('runtime_status.mode_external', { defaultValue: 'External' })
    : embedded
      ? t('runtime_status.mode_embedded', { defaultValue: 'Embedded' })
      : t('runtime_status.unknown');

  const gatewayArtifactShort = formatArtifactDigest(currentGateway?.artifactId);

  return (
    <section className="runtime-status-page" data-testid="runtime-status-page">
      <PageControlBar
        as="header"
        className="runtime-status-bar"
        leading={
          <div className="runtime-status-bar-main" aria-live="polite">
            <span className={`status-pill ${pillToneForState(effectiveRuntimeStatus)}`}>
              <span className="status-dot" aria-hidden="true" />
              <strong data-testid="runtime-status-state">
                {external && effectiveRuntimeStatus === 'ready'
                  ? t('runtime_status.management_reachable')
                  : stateLabel(
                      effectiveRuntimeStatus,
                      t('runtime_status.loading', { defaultValue: 'Loading' })
                    )}
              </strong>
            </span>
            {status?.mode && <span className="runtime-mode-chip">{modeBadgeLabel}</span>}
            <p className="runtime-status-subtitle">
              {status?.mode === 'external'
                ? t('runtime_status.external_subtitle', {
                    defaultValue: 'External CPA connection · read-only',
                  })
                : t('runtime_status.subtitle', {
                    defaultValue: 'Observe the Manager and CPA gateway lifecycle separately.',
                  })}
            </p>
          </div>
        }
        actions={
          <div className="runtime-status-bar-actions">
            <span
              className="runtime-observed-meta"
              title={t('runtime_status.auto_refresh_hint', { defaultValue: 'Auto-refresh 30s' })}
            >
              <IconClock size={13} aria-hidden="true" />
              <span>{observedLabel}</span>
            </span>
            <Button
              variant="secondary"
              size="sm"
              onClick={() => void refresh()}
              disabled={loading || busy}
            >
              <span className="runtime-btn-content">
                <IconRefreshCw
                  size={15}
                  className={loading ? 'runtime-spin' : undefined}
                  aria-hidden="true"
                />
                <span>
                  {loading
                    ? t('common.loading', { defaultValue: 'Loading…' })
                    : t('common.refresh', { defaultValue: 'Refresh' })}
                </span>
              </span>
            </Button>
          </div>
        }
      />

      {anomaly && (
        <div
          className={`card runtime-status-anomaly ${anomaly.tone}`}
          data-testid="runtime-status-anomaly"
        >
          <div className="runtime-anomaly-header">
            <div className="runtime-anomaly-title">
              <IconTriangleAlert size={18} aria-hidden="true" />
              <h2>{t('runtime_status.anomaly', { defaultValue: 'Attention needed' })}</h2>
            </div>
            <div className="runtime-anomaly-actions">
              {anomaly.recoveryAction && (
                <Button
                  type="button"
                  variant="primary"
                  size="sm"
                  disabled={busy}
                  onClick={() => requestAction(anomaly.recoveryAction!)}
                  data-testid="runtime-anomaly-recover"
                >
                  {anomaly.recoveryAction === 'start'
                    ? t('runtime_status.recover_start', { defaultValue: 'Start gateway' })
                    : t('runtime_status.recover_restart', { defaultValue: 'Restart gateway' })}
                </Button>
              )}
              <Link to="/logs" className="runtime-inline-link">
                <span>{t('nav.logs', { defaultValue: 'Logs' })}</span>
                <IconChevronRight size={14} aria-hidden="true" />
              </Link>
              <button
                type="button"
                className="runtime-anomaly-toggle"
                aria-expanded={!anomalyCollapsed}
                aria-controls="runtime-anomaly-details"
                onClick={() =>
                  setCollapsedAnomalyKey((current) => (current === anomalyKey ? null : anomalyKey))
                }
                data-testid="runtime-anomaly-toggle"
              >
                <span>
                  {anomalyCollapsed
                    ? t('common.expand', { defaultValue: 'Expand' })
                    : t('common.collapse', { defaultValue: 'Collapse' })}
                </span>
                <IconChevronRight
                  size={14}
                  className={`runtime-chevron ${anomalyCollapsed ? '' : 'is-open'}`}
                  aria-hidden="true"
                />
              </button>
            </div>
          </div>
          {!anomalyCollapsed && (
            <dl id="runtime-anomaly-details" className="runtime-anomaly-grid">
              <div className="runtime-anomaly-item">
                <dt>{t('runtime_status.what_happened', { defaultValue: 'What happened' })}</dt>
                <dd>{anomaly.happened}</dd>
              </div>
              <div className="runtime-anomaly-item">
                <dt>{t('runtime_status.impact', { defaultValue: 'Impact' })}</dt>
                <dd>{anomaly.impact}</dd>
              </div>
              <div className="runtime-anomaly-item">
                <dt>{t('runtime_status.next_step', { defaultValue: 'Next step' })}</dt>
                <dd>{anomaly.next}</dd>
              </div>
            </dl>
          )}
        </div>
      )}

      {operation && (
        <div
          className={`runtime-status-operation ${pillToneForOperation(operation.state)}`}
          role="status"
        >
          <span className="status-dot" aria-hidden="true" />
          <span className="runtime-operation-text" data-testid="runtime-status-operation">
            {t('runtime_status.operation_status', {
              defaultValue: 'Operation {{action}}: {{state}}',
              action:
                operation.action === 'start'
                  ? t('runtime_status.start', { defaultValue: 'Start' })
                  : operation.action === 'stop'
                    ? t('runtime_status.stop', { defaultValue: 'Stop' })
                    : t('runtime_status.restart', { defaultValue: 'Restart' }),
              state: operationLabel(operation.state),
            })}
            {operation.state === 'unknown' &&
              ` · ${t('runtime_status.query_original', {
                defaultValue: 'Result pending confirmation; the original operation was not resent.',
              })}`}
          </span>
        </div>
      )}

      <section className="runtime-status-cards">
        <Card className="runtime-status-card">
          <div className="runtime-card-head">
            <div className="runtime-card-heading">
              <span className="runtime-card-icon is-accent" aria-hidden="true">
                <IconShieldCheck size={18} />
              </span>
              <div className="runtime-card-titles">
                <h2>{t('runtime_status.manager', { defaultValue: 'CPAMP Manager' })}</h2>
                <small>
                  {t('runtime_status.manager_fact', {
                    defaultValue:
                      'Manager authentication and API routing are independent from gateway readiness.',
                  })}
                </small>
              </div>
            </div>
            <span className={`status-pill ${pillToneForState(status?.manager.state)}`}>
              <span className="status-dot" aria-hidden="true" />
              <span data-testid="runtime-status-manager-state">
                {stateLabel(
                  status?.manager.state,
                  t('runtime_status.unknown', { defaultValue: 'Unknown' })
                )}
              </span>
            </span>
          </div>

          <dl className="runtime-metric-grid is-cols-3">
            <div className="runtime-metric-tile">
              <dt>{t('runtime_status.mode_label', { defaultValue: 'Connection mode' })}</dt>
              <dd data-testid="runtime-status-mode" title={modeBadgeLabel}>
                {modeBadgeLabel}
              </dd>
            </div>
            <div className="runtime-metric-tile">
              <dt>
                {t('runtime_status.migration_title', {
                  defaultValue: 'Background Data Migration',
                })}
              </dt>
              {(() => {
                const migrationLabel = !migration
                  ? '—'
                  : migration.status === 'completed'
                    ? t('runtime_status.migration_done', { defaultValue: 'Completed' })
                    : t('runtime_status.migration_running', {
                        defaultValue: 'Running ({{done}}/{{total}})',
                        done: migration.processedRows.toLocaleString(i18n.language),
                        total: Math.max(
                          migration.targetEventId,
                          migration.processedRows
                        ).toLocaleString(i18n.language),
                      });
                return (
                  <dd
                    className={
                      migration?.status === 'completed'
                        ? 'is-success'
                        : migration
                          ? 'is-warning'
                          : undefined
                    }
                    title={migrationLabel}
                  >
                    {migrationLabel}
                  </dd>
                );
              })()}
            </div>
            <div className="runtime-metric-tile">
              <dt>{t('runtime_status.sqlite_usage_label', { defaultValue: 'SQLite size' })}</dt>
              {(() => {
                const sqliteSizeLabel =
                  usageStatus?.database?.totalBytes != null
                    ? formatFileSize(usageStatus.database.totalBytes)
                    : '—';
                return (
                  <dd className="is-tabular" title={sqliteSizeLabel}>
                    {sqliteSizeLabel}
                  </dd>
                );
              })()}
            </div>
          </dl>

          <footer className="runtime-card-footer">
            <nav className="runtime-status-links">
              <Link to="/system" className="runtime-inline-link">
                <span>{t('nav.system_config', { defaultValue: 'System Configuration' })}</span>
                <IconChevronRight size={14} aria-hidden="true" />
              </Link>
              <Link to="/monitoring" className="runtime-inline-link">
                <span>{t('nav.monitoring_center', { defaultValue: 'Request Monitor' })}</span>
                <IconChevronRight size={14} aria-hidden="true" />
              </Link>
              <Link to="/logs" className="runtime-inline-link">
                <span>{t('nav.logs', { defaultValue: 'Logs' })}</span>
                <IconChevronRight size={14} aria-hidden="true" />
              </Link>
            </nav>
          </footer>
        </Card>

        <Card className="runtime-status-card">
          <div className="runtime-card-head">
            <div className="runtime-card-heading">
              <span className="runtime-card-icon is-accent" aria-hidden="true">
                <IconSatellite size={18} />
              </span>
              <div className="runtime-card-titles">
                <h2>{t('runtime_status.gateway', { defaultValue: 'CPA gateway' })}</h2>
                <small>
                  {external && currentGateway
                    ? t('runtime_status.external_probe')
                    : !status
                      ? loading
                        ? t('runtime_status.loading', { defaultValue: 'Loading' })
                        : t('runtime_status.unknown_impact', {
                            defaultValue: 'The current gateway state cannot be confirmed.',
                          })
                      : !embedded || !currentGateway
                        ? t('runtime_status.unknown_impact', {
                            defaultValue: 'The current gateway state cannot be confirmed.',
                          })
                        : currentGateway.ready
                        ? t('runtime_status.ready', { defaultValue: 'Ready for gateway requests' })
                        : t('runtime_status.not_ready', {
                            defaultValue: 'Not ready for gateway requests',
                          })}
                </small>
              </div>
            </div>
            <span className={`status-pill ${pillToneForState(currentGateway?.state)}`}>
              <span className="status-dot" aria-hidden="true" />
              <span data-testid="runtime-status-gateway-state">
                {external && currentGateway?.state === 'ready'
                  ? t('runtime_status.management_reachable')
                  : stateLabel(
                      currentGateway?.state ?? (status ? 'unknown' : undefined),
                      t('runtime_status.unknown', { defaultValue: 'Unknown' })
                    )}
              </span>
            </span>
          </div>

          {external ? (
            <dl className="runtime-metric-grid is-cols-3" data-testid="runtime-status-cpa-version">
              <div className="runtime-metric-tile">
                <dt>{t('runtime_status.cpa_version', { defaultValue: 'CPA version' })}</dt>
                <dd
                  className="is-mono"
                  title={
                    currentGateway?.version ||
                    t('runtime_status.unknown', { defaultValue: 'Unknown' })
                  }
                >
                  {currentGateway?.version ||
                    t('runtime_status.unknown', { defaultValue: 'Unknown' })}
                </dd>
              </div>
              <div className="runtime-metric-tile">
                <dt>{t('runtime_status.version_support', { defaultValue: 'Version support' })}</dt>
                <dd
                  className={
                    !currentGateway
                      ? undefined
                      : currentGateway.versionSupport === 'supported'
                        ? 'is-success'
                        : currentGateway.versionSupport === 'unsupported'
                          ? 'is-danger'
                          : 'is-warning'
                  }
                  title={
                    !currentGateway
                      ? t('runtime_status.unknown', { defaultValue: 'Unknown' })
                      : currentGateway.versionSupport === 'supported'
                        ? t('runtime_status.version_supported', { defaultValue: 'Supported' })
                        : currentGateway.versionSupport === 'unsupported'
                          ? t('runtime_status.version_unsupported', {
                              defaultValue: 'Unsupported',
                            })
                          : t('runtime_status.version_unverified', { defaultValue: 'Unverified' })
                  }
                >
                  {!currentGateway
                    ? t('runtime_status.unknown', { defaultValue: 'Unknown' })
                    : currentGateway.versionSupport === 'supported'
                      ? t('runtime_status.version_supported', { defaultValue: 'Supported' })
                      : currentGateway.versionSupport === 'unsupported'
                        ? t('runtime_status.version_unsupported', { defaultValue: 'Unsupported' })
                        : t('runtime_status.version_unverified', { defaultValue: 'Unverified' })}
                </dd>
              </div>
              <div className="runtime-metric-tile">
                <dt>{t('runtime_status.writes', { defaultValue: 'Writes' })}</dt>
                <dd
                  className={!currentGateway || currentGateway.writeBlocked ? 'is-warning' : 'is-success'}
                  title={writesLabel}
                >
                  {writesLabel}
                </dd>
              </div>
            </dl>
          ) : embedded ? (
            <dl className={`runtime-metric-grid ${artifact ? 'is-cols-3' : 'is-cols-2'}`}>
              <div className="runtime-metric-tile">
                <dt>{t('runtime_status.gateway_version', { defaultValue: 'Gateway version' })}</dt>
                <dd
                  className="is-mono"
                  data-testid="runtime-status-gateway-version"
                  title={formatGatewayVersion(currentGateway?.version)}
                >
                  {formatGatewayVersion(currentGateway?.version)}
                </dd>
              </div>
              {artifact && (
                <div className="runtime-metric-tile" data-testid="runtime-status-engine-source">
                  <dt>{t('runtime_status.engine_source')}</dt>
                  <dd data-testid="runtime-status-engine-source-value" title={engineSourceValue}>
                    {engineSourceValue}
                  </dd>
                </div>
              )}
              <div className="runtime-metric-tile">
                <dt>{t('runtime_status.recovery_label', { defaultValue: 'Auto recovery' })}</dt>
                <dd
                  className={recoveryDisplay.tone}
                  data-testid="runtime-status-recovery"
                  title={recoveryDisplay.label}
                >
                  {recoveryDisplay.label}
                </dd>
              </div>
            </dl>
          ) : null}

          {external ? (
            <footer className="runtime-card-footer">
              <nav
                className="runtime-status-links"
                aria-label={t('runtime_status.external_links', {
                  defaultValue: 'External runtime links',
                })}
              >
                <Link to="/config" className="runtime-inline-link">
                  <span>{t('nav.gateway_management', { defaultValue: 'Gateway Management' })}</span>
                  <IconChevronRight size={14} aria-hidden="true" />
                </Link>
                <Link to="/logs" className="runtime-inline-link">
                  <span>{t('nav.logs', { defaultValue: 'Logs' })}</span>
                  <IconChevronRight size={14} aria-hidden="true" />
                </Link>
              </nav>
            </footer>
          ) : embedded ? (
            <SectionActionFooter
              className="runtime-gateway-action-footer"
              status={
                currentGateway?.artifactId ? (
                  <button
                    type="button"
                    className={`runtime-artifact-chip ${copiedArtifact ? 'is-copied' : ''}`}
                    onClick={() => void handleCopyArtifact()}
                    title={
                      copiedArtifact
                        ? t('runtime_status.copied_artifact', {
                            defaultValue: 'Artifact ID copied',
                          })
                        : `${t('runtime_status.copy_artifact', {
                            defaultValue: 'Click to copy full artifact ID',
                          })}: ${currentGateway.artifactId}`
                    }
                    data-testid="runtime-artifact-digest-btn"
                  >
                    <span className="runtime-artifact-value">{gatewayArtifactShort}</span>
                    {copiedArtifact ? (
                      <IconCheck size={12} aria-hidden="true" />
                    ) : (
                      <IconCopy size={12} aria-hidden="true" />
                    )}
                  </button>
                ) : null
              }
            >
              {embedded && currentGateway ? (
                <>
                  {currentGateway.state === 'offline' ? (
                    <Button
                      variant="primary"
                      size="sm"
                      onClick={() => requestAction('start')}
                      disabled={busy || !canPerformLifecycleAction(status, 'start')}
                      data-testid="runtime-status-start"
                    >
                      {t('runtime_status.start', { defaultValue: 'Start' })}
                    </Button>
                  ) : (
                    <Button
                      variant="secondary"
                      size="sm"
                      onClick={() => requestAction('restart')}
                      disabled={busy || !canPerformLifecycleAction(status, 'restart')}
                      data-testid="runtime-status-restart"
                    >
                      <span className="runtime-btn-content">
                        <IconRotateCcw size={13} aria-hidden="true" />
                        <span>{t('runtime_status.restart', { defaultValue: 'Restart' })}</span>
                      </span>
                    </Button>
                  )}
                  <Button
                    variant="secondary"
                    size="sm"
                    className="runtime-stop-btn"
                    onClick={() => requestAction('stop')}
                    disabled={busy || !canPerformLifecycleAction(status, 'stop')}
                    data-testid="runtime-status-stop"
                  >
                    {t('runtime_status.stop', { defaultValue: 'Stop' })}
                  </Button>
                </>
              ) : null}
            </SectionActionFooter>
          ) : null}
        </Card>
      </section>

      {featureAvailability.managerServiceAvailable && (
        <section className="runtime-observability-grid">
          <Card className="runtime-status-card runtime-collector-card">
            <div className="runtime-card-head">
              <div className="runtime-card-heading">
                <span className="runtime-card-icon is-accent" aria-hidden="true">
                  <IconChartLine size={18} />
                </span>
                <div className="runtime-card-titles">
                  <h2>
                    {t('runtime_status.collector_title', {
                      defaultValue: 'Usage Collector Stream',
                    })}
                  </h2>
                  <small>
                    {t('runtime_status.collector_subtitle', {
                      defaultValue: 'Consumes upstream usage events into SQLite',
                    })}
                  </small>
                </div>
              </div>
              <span className={`status-pill ${collectorHealthState.tone}`}>
                <span className="status-dot" aria-hidden="true" />
                <span>{collectorHealthState.label}</span>
              </span>
            </div>

            <div className="runtime-collector-body" data-testid="runtime-collector-card">
              <div className="runtime-collector-hero">
                <div className="runtime-collector-hero-total">
                  <span>
                    {t('runtime_status.collector_events', { defaultValue: 'Stored events' })}
                  </span>
                  <strong>{(usageStatus?.events ?? 0).toLocaleString(i18n.language)}</strong>
                </div>
                <div className="runtime-collector-heartbeats">
                  <div className="runtime-collector-heartbeat">
                    <span>
                      {t('dashboard.collector_last_consumed', { defaultValue: 'Last read' })}
                    </span>
                    <strong>{formatCollectorTime(collector?.lastConsumedAt)}</strong>
                  </div>
                  <div className="runtime-collector-heartbeat">
                    <span>
                      {t('dashboard.collector_last_inserted', { defaultValue: 'Last write' })}
                    </span>
                    <strong>{formatCollectorTime(collector?.lastInsertedAt)}</strong>
                  </div>
                </div>
              </div>

              <div className="runtime-collector-counters">
                <div className="runtime-collector-counter">
                  <span>
                    {t('runtime_status.collector_inserted', { defaultValue: 'Inserted' })}
                  </span>
                  <strong>{(collector?.totalInserted ?? 0).toLocaleString(i18n.language)}</strong>
                </div>
                <div className="runtime-collector-counter">
                  <span>{t('runtime_status.collector_skipped', { defaultValue: 'Skipped' })}</span>
                  <strong>{(collector?.totalSkipped ?? 0).toLocaleString(i18n.language)}</strong>
                </div>
                <div
                  className={`runtime-collector-counter ${deadLettersCount > 0 ? 'is-alert' : ''}`}
                >
                  <span>
                    {t('runtime_status.collector_dead_letters', { defaultValue: 'Dead letters' })}
                  </span>
                  <strong>{deadLettersCount.toLocaleString(i18n.language)}</strong>
                </div>
              </div>
            </div>

            {collector?.lastError ? (
              <div className="runtime-error-note">
                {(() => {
                  const hintKey = resolveCollectorErrorHintKey(collector.lastError);
                  if (!hintKey) {
                    return collector.lastError;
                  }
                  return (
                    <>
                      <span className="runtime-error-note-hint">{t(hintKey)}</span>
                      <code className="runtime-error-note-raw">{collector.lastError}</code>
                    </>
                  );
                })()}
              </div>
            ) : null}

            <footer className="runtime-card-footer">
              <div className="runtime-pipeline-flow">
                <span
                  className="runtime-pipeline-node is-source"
                  title={`${
                    isRespTransport
                      ? t('runtime_status.collector_queue', { defaultValue: 'Queue' })
                      : t('runtime_status.collector_upstream', { defaultValue: 'Upstream' })
                  }: ${(isRespTransport ? collector?.queue : collector?.upstream) || '-'}`}
                >
                  {(isRespTransport ? collector?.queue : collector?.upstream) || '-'}
                </span>
                <IconChevronRight size={14} className="runtime-pipeline-arrow" aria-hidden="true" />
                <span
                  className="runtime-pipeline-node is-transport"
                  title={`${t('runtime_status.collector_transport_label', {
                    defaultValue: 'Collector transport',
                  })}: ${collectorTransport || '-'} · ${t('dashboard.collector_mode', {
                    defaultValue: 'Mode',
                  })}: ${collectorModeValue || '-'}`}
                >
                  {[collectorTransport, collectorModeValue]
                    .filter(Boolean)
                    .filter((item, idx, arr) => arr.indexOf(item) === idx)
                    .join(' · ') || '-'}
                </span>
                <IconChevronRight size={14} className="runtime-pipeline-arrow" aria-hidden="true" />
                <span className="runtime-pipeline-node is-sink">SQLite</span>
              </div>
            </footer>
          </Card>
          <div className="runtime-database-stack" data-testid="runtime-database-card">
            {migration && migration.status !== 'completed' ? (
              <Card
                title={t('runtime_status.migration_title', {
                  defaultValue: 'Background Data Migration',
                })}
                extra={
                  <span className="status-pill is-warning">
                    <span className="status-dot" aria-hidden="true" />
                    <span>{migration.status}</span>
                  </span>
                }
              >
                <p className="runtime-migration-meta">
                  {`${migration.name} · ${migration.processedRows.toLocaleString(i18n.language)} / ${Math.max(migration.targetEventId, migration.processedRows).toLocaleString(i18n.language)}`}
                </p>
              </Card>
            ) : null}
            <DatabaseStatusCard
              status={usageStatus}
              loading={usageStatusLoading}
              error={usageStatusError}
            />
          </div>
        </section>
      )}

      {auth.connectionStatus === 'connected' && (
        <div
          className={`card runtime-disclosure-card ${modelsOpen ? 'is-open' : ''}`}
          data-testid="runtime-models-card"
        >
          <div className="runtime-disclosure-header">
            <button
              type="button"
              className="runtime-disclosure-trigger"
              aria-expanded={modelsOpen}
              onClick={() => setModelsOpen((prev) => !prev)}
              data-testid="runtime-models-toggle-btn"
            >
              <IconChevronRight
                size={16}
                className={`runtime-chevron ${modelsOpen ? 'is-open' : ''}`}
                aria-hidden="true"
              />
              <IconModelCluster size={16} className="runtime-disclosure-icon" aria-hidden="true" />
              <span className="runtime-disclosure-title">{t('system_info.models_title')}</span>
              <span className="runtime-count-badge">
                {models.length.toLocaleString(i18n.language)}
              </span>
              {resolvedModelsError && (
                <span className="status-pill is-warning">
                  <span className="status-dot" aria-hidden="true" />
                  <span>{t('dashboard.health_status_warning', { defaultValue: 'Warning' })}</span>
                </span>
              )}
            </button>
            <div className="runtime-disclosure-actions">
              <Button
                variant="secondary"
                size="sm"
                onClick={() => void syncUpstreamModels()}
                loading={modelsSyncing}
                disabled={modelsLoading || modelsSyncing || !managerCredential}
                title={t('system_info.models_sync_upstream_hint')}
                data-testid="runtime-models-sync-btn"
              >
                {t('system_info.models_sync_upstream')}
              </Button>
              <Button
                variant="secondary"
                size="sm"
                onClick={() => void requestModelRefresh()}
                loading={modelsLoading}
                disabled={modelsSyncing}
                data-testid="runtime-models-refresh-btn"
              >
                {t('common.refresh')}
              </Button>
            </div>
          </div>
          <div className="runtime-disclosure-body" hidden={!modelsOpen}>
            <div className="runtime-models-panel">
              <div className="runtime-models-toolbar">
                <div className="runtime-models-meta">
                  <span className="muted">{t('system_info.models_desc')}</span>
                  {models.length > 0 && (
                    <>
                      <span className="runtime-models-sep" aria-hidden="true">
                        ·
                      </span>
                      <span className="runtime-models-copy-hint">
                        {t('runtime_status.models_click_to_copy', {
                          defaultValue: 'Click any model to copy its ID',
                        })}
                      </span>
                    </>
                  )}
                </div>
                {models.length > 0 && (
                  <label className="runtime-models-search">
                    <IconSearch size={14} aria-hidden="true" />
                    <input
                      type="search"
                      value={modelQuery}
                      onChange={(event) => setModelQuery(event.target.value)}
                      placeholder={t('runtime_status.models_filter_placeholder', {
                        defaultValue: 'Filter models…',
                      })}
                      aria-label={t('runtime_status.models_filter_placeholder', {
                        defaultValue: 'Filter models…',
                      })}
                      data-testid="runtime-models-filter-input"
                    />
                    {modelQuery && (
                      <button
                        type="button"
                        className="runtime-search-clear"
                        onClick={() => setModelQuery('')}
                        aria-label={t('common.clear', { defaultValue: 'Clear' })}
                      >
                        <IconX size={12} aria-hidden="true" />
                      </button>
                    )}
                  </label>
                )}
              </div>

              {resolvedModelsError ? <div className="error-box">{resolvedModelsError}</div> : null}

              {!modelsCache && (modelsLoading || (modelScope !== null && configStatus === 'loading')) ? (
                <WorkspaceCardsSkeleton
                  count={3}
                  columns={3}
                  testId="runtime-models-loading-skeleton"
                  label={t('common.loading')}
                />
              ) : groupedModels.length === 0 ? (
                <div className="hint">{t('system_info.models_empty')}</div>
              ) : filteredModelsCount === 0 ? (
                <div className="hint">
                  {t('runtime_status.models_filter_empty', {
                    defaultValue: 'No models match this filter.',
                  })}
                </div>
              ) : (
                <div className="runtime-model-groups">
                  {filteredModelGroups.map((group) => (
                    <div key={group.id} className="runtime-model-group">
                      <strong>{`${group.label} (${group.items.length})`}</strong>
                      <div className="runtime-model-tags">
                        {group.items.map((model) => {
                          const isCopied = copiedModel === model.name;
                          return (
                            <button
                              key={`${model.name}-${model.alias ?? 'default'}`}
                              type="button"
                              className={`runtime-model-tag ${isCopied ? 'is-copied' : ''}`}
                              onClick={() => void handleCopyModel(model.name)}
                              title={model.name}
                              data-testid="runtime-model-chip"
                            >
                              <span>{model.name}</span>
                              {isCopied ? (
                                <IconCheck size={12} aria-hidden="true" />
                              ) : (
                                <IconCopy
                                  size={11}
                                  className="runtime-model-copy-icon"
                                  aria-hidden="true"
                                />
                              )}
                            </button>
                          );
                        })}
                      </div>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </div>
        </div>
      )}

      <div
        className={`card runtime-disclosure-card runtime-details-card ${detailsOpen ? 'is-open' : ''}`}
      >
        <div className="runtime-disclosure-header">
          <button
            type="button"
            className="runtime-disclosure-trigger"
            aria-expanded={detailsOpen}
            onClick={() => setDetailsOpen((prev) => !prev)}
            data-testid="runtime-details-toggle-btn"
          >
            <IconChevronRight
              size={16}
              className={`runtime-chevron ${detailsOpen ? 'is-open' : ''}`}
              aria-hidden="true"
            />
            <IconCode size={16} className="runtime-disclosure-icon" aria-hidden="true" />
            <span className="runtime-disclosure-title">
              {t('runtime_status.details', { defaultValue: 'Runtime details' })}
            </span>
            <span className="runtime-disclosure-badge">JSON</span>
          </button>
          <div className="runtime-disclosure-actions">
            <Button
              variant="secondary"
              size="sm"
              onClick={(event) => void handleCopySnapshot(event)}
              data-testid="runtime-copy-snapshot-btn"
            >
              <span className="runtime-btn-content">
                {copiedDetails ? (
                  <IconCheck size={13} aria-hidden="true" />
                ) : (
                  <IconCopy size={13} aria-hidden="true" />
                )}
                <span>
                  {copiedDetails
                    ? t('runtime_status.copied_details', { defaultValue: 'Copied' })
                    : t('runtime_status.copy_details', { defaultValue: 'Copy snapshot' })}
                </span>
              </span>
            </Button>
          </div>
        </div>

        <div className="runtime-disclosure-body" hidden={!detailsOpen}>
          {detailsMetaItems.length > 0 && (
            <div className="runtime-details-meta-strip" data-testid="runtime-details-meta-strip">
              {detailsMetaItems.map((item) => (
                <div key={item.label} className="runtime-details-meta-item">
                  <span>{item.label}</span>
                  <strong className={item.mono ? 'is-mono' : undefined} title={item.value}>
                    {item.value}
                  </strong>
                </div>
              ))}
            </div>
          )}
          <pre className="runtime-snapshot-pre">{diagnosticSnapshot}</pre>
        </div>
      </div>
    </section>
  );
}
