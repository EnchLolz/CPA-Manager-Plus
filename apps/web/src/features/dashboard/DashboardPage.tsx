import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { PageControlBar } from '@/components/common/PageControlBar';
import { AnnualStorySeasonBanner } from '@/components/common/AnnualStoryEntry';
import { isAnnualStoryAvailable } from '@/components/common/annualStoryPolicy';
import { Button } from '@/components/ui/Button';
import { ConfigSectionSkeleton } from '@/components/ui/Skeleton';
import {
  IconClock,
  IconBot,
  IconFileText,
  IconKey,
  IconRefreshCw,
  IconSatellite,
  IconSettings,
} from '@/components/ui/icons';
import { useAuthStore, useConfigStore, useModelsStore } from '@/stores';
import { apiKeysApi, providersApi, authFilesApi } from '@/services/api';
import { logsApi, type ErrorLogFile } from '@/services/api/logs';
import {
  usageServiceApi,
  type ApiKeyAlias,
  type UsageServiceStatus,
} from '@/services/api/usageService';
import {
  DEFAULT_SWR_STALE_TIME_MS,
  buildSwrScopeKey,
  captureSwrWriteToken,
  readSwrSnapshot,
  trackSwrActivity,
  writeSwrSnapshot,
} from '@/services/cache/swrCache';
import { useHeaderRefresh } from '@/hooks/useHeaderRefresh';
import { useIsRouteActive } from '@/router/routeActivity';
import { usePanelFeatureAvailability } from '@/hooks/usePanelFeatureAvailability';
import {
  buildApiKeyDisplayMap,
  buildAuthFileMapFromMeta,
  buildMonitoringAuthMetaMap,
  isMaskedApiKeyPreview,
  loadMonitoringMetaPayload,
  resolveApiKeyDisplayName,
  type MonitoringChannelMeta,
} from '@/entities/monitoring';
import { buildSourceInfoMap } from '@/utils/sourceResolver';
import { normalizeRoutingStrategy } from '@/utils/routingStrategy';
import {
  isRedirectResponse,
  resolveSameOriginEdgeAuthCredentials,
} from '@/utils/edgeAuthCookies';
import type { AuthFileItem } from '@/types/authFile';
import { VersionCard } from './components/VersionCard';
import { UsageMetricsCard } from './components/UsageMetricsCard';
import { HealthAlertsCard } from './components/HealthAlertsCard';
import { TrafficOverviewCard } from './components/TrafficOverviewCard';
import { useDashboardUsageSummary } from './hooks/useDashboardUsageSummary';
import { getDashboardModelCountDisplay } from './modelCountDisplay';
import { resolveProviderCount } from './providerStats';
import styles from './DashboardPage.module.scss';

interface QuickStat {
  id: string;
  label: string;
  value: number | string;
  icon: React.ReactNode;
  path: string;
  loading?: boolean;
  sublabel?: string;
}

interface ProviderStats {
  gemini: number | null;
  interactions: number | null;
  codex: number | null;
  xai: number | null;
  claude: number | null;
  vertex: number | null;
  meta: number | null;
  openai: number | null;
}

interface DashboardDisplayMeta {
  authFiles: AuthFileItem[];
  channels: MonitoringChannelMeta[];
  apiKeyAliases: ApiKeyAlias[];
}

interface DashboardStatsSnapshot {
  stats: {
    apiKeys: number | null;
    authFiles: number | null;
  };
  providerStats: ProviderStats;
}

interface DashboardHealthSnapshot {
  collectorStatus: UsageServiceStatus | null;
  errorLogs: ErrorLogFile[];
  errorLogsLoaded: boolean;
  managerCpaBase: string;
  displayMeta: DashboardDisplayMeta;
}

const DASHBOARD_STATS_QUERY_KEY = ['dashboard-stats'] as const;
const DASHBOARD_HEALTH_QUERY_KEY = ['dashboard-health'] as const;
const EMPTY_STATS: DashboardStatsSnapshot['stats'] = {
  apiKeys: null,
  authFiles: null,
};
const EMPTY_PROVIDER_STATS: ProviderStats = {
  gemini: null,
  interactions: null,
  codex: null,
  xai: null,
  claude: null,
  vertex: null,
  meta: null,
  openai: null,
};
const EMPTY_DISPLAY_META: DashboardDisplayMeta = {
  authFiles: [],
  channels: [],
  apiKeyAliases: [],
};

const HEALTH_REFRESH_INTERVAL_MS = 60_000;
const FULL_WEB_API_BASE_PATTERN = /\/api\/v2\/cpamp$/i;
const FULL_WEB_API_KEYS_TIMEOUT_MS = 15_000;

// In Full Web the Manager sanitizes `/v8/management/config/access/api-keys` to `[]`
// so plaintext client keys never cross the bridge. The canonical public endpoint
// exposes the managed key records (with lifecycle) and is the Dashboard's source
// for the active API key count in both embedded and External CPA modes.
const loadFullWebActiveApiKeyCount = async (
  apiBase: string,
  managementKey: string
): Promise<number> => {
  if (typeof fetch !== 'function') {
    throw new Error('fetch unavailable');
  }
  const bearer = managementKey.trim();
  if (!bearer) {
    throw new Error('management key missing');
  }
  const normalizedBase = apiBase.trim().replace(/\/+$/, '');
  const endpoint = `${normalizedBase.replace(/\/cpamp$/i, '')}/api-keys`;
  const controller = typeof AbortController === 'function' ? new AbortController() : undefined;
  const timer = controller
    ? setTimeout(() => controller.abort(), FULL_WEB_API_KEYS_TIMEOUT_MS)
    : undefined;
  try {
    const response = await fetch(endpoint, {
      method: 'GET',
      headers: {
        Authorization: `Bearer ${bearer}`,
        Accept: 'application/json',
      },
      ...(controller ? { signal: controller.signal } : {}),
      mode: 'same-origin',
      credentials: resolveSameOriginEdgeAuthCredentials(endpoint),
      redirect: 'error',
      cache: 'no-store',
    });
    if (isRedirectResponse(response)) {
      throw new Error('redirect blocked');
    }
    if (!response.ok) {
      throw new Error(`HTTP ${response.status}`);
    }
    const payload: unknown = await response.json();
    if (payload === null || typeof payload !== 'object' || !('keys' in payload)) {
      throw new Error('malformed api-keys response');
    }
    const keys = payload.keys;
    if (!Array.isArray(keys)) {
      throw new Error('malformed api-keys response');
    }
    return keys.filter(
      (item) =>
        item !== null &&
        typeof item === 'object' &&
        !Array.isArray(item) &&
        // Matches FreshApiKeys activeKeys: replaced keys keep lifecycle 'superseded'.
        (!('lifecycle' in item) || item.lifecycle !== 'superseded')
    ).length;
  } finally {
    clearTimeout(timer);
  }
};

export function DashboardPage() {
  const connectionScope = useAuthStore((state) =>
    JSON.stringify([state.apiBase, state.managementKey])
  );
  const featureAvailability = usePanelFeatureAvailability();
  const useApiBaseAsCpaBase =
    featureAvailability.panelHostConfirmed &&
    featureAvailability.panelHostMode === 'external_panel';
  const isFullWebHost =
    featureAvailability.panelHostConfirmed &&
    featureAvailability.panelHostMode === 'manager_embedded';

  return (
    <DashboardPageContent
      key={`${connectionScope}:${featureAvailability.managerServiceBase}`}
      useApiBaseAsCpaBase={useApiBaseAsCpaBase}
      isFullWebHost={isFullWebHost}
      modelPricesAvailable={featureAvailability.modelPricesAvailable}
      annualReviewAvailable={isAnnualStoryAvailable(featureAvailability)}
    />
  );
}

function DashboardPageContent({
  useApiBaseAsCpaBase,
  isFullWebHost,
  modelPricesAvailable,
  annualReviewAvailable,
}: {
  useApiBaseAsCpaBase: boolean;
  isFullWebHost: boolean;
  modelPricesAvailable: boolean;
  annualReviewAvailable: boolean;
}) {
  const { t, i18n } = useTranslation();
  const isRouteActive = useIsRouteActive();
  const connectionStatus = useAuthStore((state) => state.connectionStatus);
  const serverVersion = useAuthStore((state) => state.serverVersion);
  const serverBuildDate = useAuthStore((state) => state.serverBuildDate);
  const apiBase = useAuthStore((state) => state.apiBase);
  const managementKey = useAuthStore((state) => state.managementKey);
  const sessionMode = useAuthStore((state) => state.sessionMode);
  const config = useConfigStore((state) => state.config);
  const configLoading = useConfigStore((state) => state.loading);
  const usageSummary = useDashboardUsageSummary();
  const refreshUsageSummary = usageSummary.refresh;
  const usageEnabled = usageSummary.enabled;
  const usageServiceBase = usageSummary.serviceBase;
  const usageSummaryBootstrapError = Boolean(usageSummary.error && !usageSummary.summary);
  const dashboardSwrScopeKey = buildSwrScopeKey([apiBase, usageServiceBase, managementKey]);

  const [initialStatsSnapshot] = useState<DashboardStatsSnapshot | null>(
    () =>
      readSwrSnapshot<DashboardStatsSnapshot>(
        dashboardSwrScopeKey,
        DASHBOARD_STATS_QUERY_KEY,
        DEFAULT_SWR_STALE_TIME_MS
      )?.data ?? null
  );
  const [initialHealthSnapshot] = useState<DashboardHealthSnapshot | null>(
    () =>
      readSwrSnapshot<DashboardHealthSnapshot>(
        dashboardSwrScopeKey,
        DASHBOARD_HEALTH_QUERY_KEY,
        DEFAULT_SWR_STALE_TIME_MS
      )?.data ?? null
  );

  const models = useModelsStore((state) => state.models);
  const modelsLoading = useModelsStore((state) => state.loading);
  const modelsError = useModelsStore((state) => state.error);
  const modelsCache = useModelsStore((state) => state.cache);
  const fetchModelsFromStore = useModelsStore((state) => state.fetchModels);

  const [stats, setStats] = useState<DashboardStatsSnapshot['stats']>(
    () => initialStatsSnapshot?.stats ?? EMPTY_STATS
  );

  const [providerStats, setProviderStats] = useState<ProviderStats>(
    () => initialStatsSnapshot?.providerStats ?? EMPTY_PROVIDER_STATS
  );

  const [loading, setLoading] = useState(() => !initialStatsSnapshot);
  const [statsError, setStatsError] = useState('');

  const [lastRefreshedAt, setLastRefreshedAt] = useState(() => new Date());
  const [cardRefreshSignal, setCardRefreshSignal] = useState(0);
  const [collectorStatus, setCollectorStatus] = useState<UsageServiceStatus | null>(
    () => initialHealthSnapshot?.collectorStatus ?? null
  );
  const [collectorLoading, setCollectorLoading] = useState(false);
  const [collectorError, setCollectorError] = useState('');
  const [errorLogs, setErrorLogs] = useState<ErrorLogFile[]>(
    () => initialHealthSnapshot?.errorLogs ?? []
  );
  const [errorLogsLoading, setErrorLogsLoading] = useState(false);
  const [errorLogsLoaded, setErrorLogsLoaded] = useState(
    () => initialHealthSnapshot?.errorLogsLoaded ?? false
  );
  const [errorLogsError, setErrorLogsError] = useState('');
  const [managerCpaBase, setManagerCpaBase] = useState(
    () => initialHealthSnapshot?.managerCpaBase ?? ''
  );
  const [healthMetaError, setHealthMetaError] = useState('');
  const [displayMeta, setDisplayMeta] = useState<DashboardDisplayMeta>(
    () => initialHealthSnapshot?.displayMeta ?? EMPTY_DISPLAY_META
  );

  const apiKeysCache = useRef<string[]>([]);
  const statsRef = useRef<DashboardStatsSnapshot['stats']>(
    initialStatsSnapshot?.stats ?? EMPTY_STATS
  );
  const providerStatsRef = useRef<ProviderStats>(
    initialStatsSnapshot?.providerStats ?? EMPTY_PROVIDER_STATS
  );
  const collectorStatusRef = useRef<UsageServiceStatus | null>(
    initialHealthSnapshot?.collectorStatus ?? null
  );
  const errorLogsRef = useRef<ErrorLogFile[]>(initialHealthSnapshot?.errorLogs ?? []);
  const errorLogsLoadedRef = useRef(initialHealthSnapshot?.errorLogsLoaded ?? false);
  const managerCpaBaseRef = useRef(initialHealthSnapshot?.managerCpaBase ?? '');
  const displayMetaRef = useRef<DashboardDisplayMeta>(
    initialHealthSnapshot?.displayMeta ?? EMPTY_DISPLAY_META
  );
  const hydratedScopeKeyRef = useRef(dashboardSwrScopeKey);
  const statsRequestId = useRef(0);
  const healthRequestId = useRef(0);
  const channelsSnapshotLoadedRef = useRef(false);
  const modelRequestId = useRef(0);
  useLayoutEffect(() => {
    if (hydratedScopeKeyRef.current === dashboardSwrScopeKey) {
      return;
    }
    hydratedScopeKeyRef.current = dashboardSwrScopeKey;
    statsRequestId.current += 1;
    healthRequestId.current += 1;
    apiKeysCache.current = [];
    const statsSnapshot = readSwrSnapshot<DashboardStatsSnapshot>(
      dashboardSwrScopeKey,
      DASHBOARD_STATS_QUERY_KEY,
      DEFAULT_SWR_STALE_TIME_MS
    );
    if (statsSnapshot) {
      statsRef.current = statsSnapshot.data.stats;
      providerStatsRef.current = statsSnapshot.data.providerStats;
      setStats(statsSnapshot.data.stats);
      setProviderStats(statsSnapshot.data.providerStats);
      setLoading(false);
      setStatsError('');
    } else {
      statsRef.current = EMPTY_STATS;
      providerStatsRef.current = EMPTY_PROVIDER_STATS;
      setStats(EMPTY_STATS);
      setProviderStats(EMPTY_PROVIDER_STATS);
      setLoading(true);
      setStatsError('');
    }
    const healthSnapshot = readSwrSnapshot<DashboardHealthSnapshot>(
      dashboardSwrScopeKey,
      DASHBOARD_HEALTH_QUERY_KEY,
      DEFAULT_SWR_STALE_TIME_MS
    );
    if (healthSnapshot) {
      collectorStatusRef.current = healthSnapshot.data.collectorStatus;
      errorLogsRef.current = healthSnapshot.data.errorLogs;
      errorLogsLoadedRef.current = healthSnapshot.data.errorLogsLoaded;
      managerCpaBaseRef.current = healthSnapshot.data.managerCpaBase;
      displayMetaRef.current = healthSnapshot.data.displayMeta;
      channelsSnapshotLoadedRef.current = healthSnapshot.data.displayMeta.channels.length > 0;
      setCollectorStatus(healthSnapshot.data.collectorStatus);
      setCollectorError('');
      setCollectorLoading(false);
      setErrorLogs(healthSnapshot.data.errorLogs);
      setErrorLogsLoaded(healthSnapshot.data.errorLogsLoaded);
      setErrorLogsError('');
      setErrorLogsLoading(false);
      setManagerCpaBase(healthSnapshot.data.managerCpaBase);
      setHealthMetaError('');
      setDisplayMeta(healthSnapshot.data.displayMeta);
    } else {
      collectorStatusRef.current = null;
      errorLogsRef.current = [];
      errorLogsLoadedRef.current = false;
      managerCpaBaseRef.current = '';
      displayMetaRef.current = EMPTY_DISPLAY_META;
      channelsSnapshotLoadedRef.current = false;
      setCollectorStatus(null);
      setCollectorError('');
      setCollectorLoading(false);
      setErrorLogs([]);
      setErrorLogsLoaded(false);
      setErrorLogsError('');
      setErrorLogsLoading(false);
      setManagerCpaBase('');
      setHealthMetaError('');
      setDisplayMeta(EMPTY_DISPLAY_META);
    }
  }, [dashboardSwrScopeKey]);
  useEffect(
    () => () => {
      statsRequestId.current += 1;
      healthRequestId.current += 1;
      modelRequestId.current += 1;
    },
    []
  );
  useEffect(() => {
    apiKeysCache.current = [];
  }, [apiBase, config?.apiKeys]);


  const normalizeApiKeyList = (input: unknown): string[] => {
    if (!Array.isArray(input)) return [];
    const seen = new Set<string>();
    const keys: string[] = [];

    input.forEach((item) => {
      const record =
        item !== null && typeof item === 'object' && !Array.isArray(item)
          ? (item as Record<string, unknown>)
          : null;
      const value =
        typeof item === 'string'
          ? item
          : record
            ? (record['api-key'] ?? record['apiKey'] ?? record.key ?? record.Key)
            : '';
      const trimmed = String(value ?? '').trim();
      if (!trimmed || isMaskedApiKeyPreview(trimmed) || seen.has(trimmed)) return;
      seen.add(trimmed);
      keys.push(trimmed);
    });

    return keys;
  };

  const resolveApiKeysForModels = useCallback(async () => {
    if (apiKeysCache.current.length) {
      return apiKeysCache.current;
    }

    const configKeys = normalizeApiKeyList(config?.apiKeys);
    if (configKeys.length) {
      apiKeysCache.current = configKeys;
      return configKeys;
    }

    try {
      const list = await apiKeysApi.list();
      const normalized = normalizeApiKeyList(list);
      if (normalized.length) {
        apiKeysCache.current = normalized;
      }
      return normalized;
    } catch {
      return [];
    }
  }, [config?.apiKeys]);

  const fetchModels = useCallback(async () => {
    const requestId = ++modelRequestId.current;
    if (connectionStatus !== 'connected' || !apiBase) {
      return;
    }

    try {
      const managerCredential =
        sessionMode === 'manager_embedded' && /\/api\/v2\/cpamp$/i.test(apiBase)
          ? managementKey
          : undefined;
      const apiKeys = managerCredential ? [] : await resolveApiKeysForModels();
      if (requestId !== modelRequestId.current) return;
      const primaryKey = apiKeys[0];
      await fetchModelsFromStore(apiBase, primaryKey, false, managerCredential);
    } catch {
      // The models store retains its last snapshot and exposes the refresh error below.
    }
  }, [
    connectionStatus,
    apiBase,
    managementKey,
    sessionMode,
    resolveApiKeysForModels,
    fetchModelsFromStore,
  ]);

  const loadPerFamilyProviderCounts = useCallback(async () => {
    const [
      geminiRes,
      interactionsRes,
      codexRes,
      xaiRes,
      claudeRes,
      vertexRes,
      metaRes,
      openaiRes,
    ] = await Promise.allSettled([
      providersApi.getGeminiKeys(),
      typeof providersApi.getInteractionsKeys === 'function'
        ? providersApi.getInteractionsKeys()
        : Promise.resolve([]),
      providersApi.getCodexConfigs(),
      providersApi.getXAIConfigs(),
      providersApi.getClaudeConfigs(),
      typeof providersApi.getVertexConfigs === 'function'
        ? providersApi.getVertexConfigs()
        : Promise.resolve([]),
      typeof providersApi.getMetaConfigs === 'function'
        ? providersApi.getMetaConfigs()
        : Promise.resolve([]),
      providersApi.getOpenAIProviders(),
    ]);

    const counts: ProviderStats = {
      gemini: resolveProviderCount(geminiRes),
      interactions: resolveProviderCount(interactionsRes, { unsupportedAsZero: true }),
      codex: resolveProviderCount(codexRes),
      xai: resolveProviderCount(xaiRes, { unsupportedAsZero: true }),
      claude: resolveProviderCount(claudeRes),
      vertex: resolveProviderCount(vertexRes, { unsupportedAsZero: true }),
      meta: resolveProviderCount(metaRes, { unsupportedAsZero: true }),
      openai: resolveProviderCount(openaiRes),
    };

    const hasError = [
      counts.gemini,
      counts.interactions,
      counts.codex,
      counts.xai,
      counts.claude,
      counts.vertex,
      counts.meta,
      counts.openai,
    ].some((count) => count === null);

    return { counts, hasError };
  }, []);

  const refreshStats = useCallback(async (force = false) => {
    if (connectionStatus === 'connected') {
      const cachedStats = readSwrSnapshot<DashboardStatsSnapshot>(
        dashboardSwrScopeKey,
        DASHBOARD_STATS_QUERY_KEY,
        DEFAULT_SWR_STALE_TIME_MS
      );
      if (!force && cachedStats && !cachedStats.isStale) {
        if (statsRef.current !== cachedStats.data.stats) {
          statsRef.current = cachedStats.data.stats;
          setStats(cachedStats.data.stats);
        }
        if (providerStatsRef.current !== cachedStats.data.providerStats) {
          providerStatsRef.current = cachedStats.data.providerStats;
          setProviderStats(cachedStats.data.providerStats);
        }
        setStatsError('');
        setLoading(false);
        return;
      }
      const requestId = ++statsRequestId.current;
      const swrWriteToken = captureSwrWriteToken(
        dashboardSwrScopeKey,
        DASHBOARD_STATS_QUERY_KEY
      );
      if (!cachedStats) {
        setLoading(true);
      }
      try {
        const fetchStatsPayload = async () => {
          const normalizedApiBase = apiBase.trim().replace(/\/+$/, '');
          const fullWebApiBase =
            isFullWebHost && FULL_WEB_API_BASE_PATTERN.test(normalizedApiBase)
              ? normalizedApiBase
              : '';
          const keysPromise: Promise<number | string[]> = fullWebApiBase && managementKey
            ? loadFullWebActiveApiKeyCount(fullWebApiBase, managementKey)
            : apiKeysApi.list();
          let keysRes: PromiseSettledResult<number | string[]>;
          let filesRes: PromiseSettledResult<{ files: AuthFileItem[] }>;
          let nextProviderStats: ProviderStats;
          let providerFetchFailed = false;

          if (typeof providersApi.loadAllProvidersV8Snapshot === 'function') {
            const [keysResult, filesResult, snapshotResult] = await Promise.allSettled([
              keysPromise,
              authFilesApi.list(),
              providersApi.loadAllProvidersV8Snapshot(),
            ]);
            if (requestId !== statsRequestId.current) return null;
            keysRes = keysResult;
            filesRes = filesResult;

            if (snapshotResult.status === 'fulfilled') {
              const snapshot = snapshotResult.value;
              nextProviderStats = {
                gemini: snapshot.gemini.length,
                interactions: snapshot.interactions.length,
                codex: snapshot.codex.length,
                xai: snapshot.xai.length,
                claude: snapshot.claude.length,
                vertex: snapshot.vertex.length,
                meta: snapshot.meta?.length ?? 0,
                openai: snapshot.openai.length,
              };
            } else {
              const fallback = await loadPerFamilyProviderCounts();
              if (requestId !== statsRequestId.current) return null;
              nextProviderStats = fallback.counts;
              providerFetchFailed = fallback.hasError;
            }
          } else {
            const [keysResult, filesResult, fallbackResult] = await Promise.allSettled([
              keysPromise,
              authFilesApi.list(),
              loadPerFamilyProviderCounts(),
            ]);
            if (requestId !== statsRequestId.current) return null;
            keysRes = keysResult;
            filesRes = filesResult;
            if (fallbackResult.status === 'fulfilled') {
              nextProviderStats = fallbackResult.value.counts;
              providerFetchFailed = fallbackResult.value.hasError;
            } else {
              nextProviderStats = EMPTY_PROVIDER_STATS;
              providerFetchFailed = true;
            }
          }
          return { keysRes, filesRes, nextProviderStats, providerFetchFailed };
        };

        const statsResult = await trackSwrActivity(fetchStatsPayload());
        if (!statsResult || requestId !== statsRequestId.current) return;
        const { keysRes, filesRes, nextProviderStats, providerFetchFailed } = statsResult;
        const mergedStats: DashboardStatsSnapshot['stats'] = {
          apiKeys:
            keysRes.status === 'fulfilled'
              ? typeof keysRes.value === 'number'
                ? keysRes.value
                : keysRes.value.length
              : statsRef.current.apiKeys,
          authFiles:
            filesRes.status === 'fulfilled'
              ? filesRes.value.files.length
              : statsRef.current.authFiles,
        };
        const mergedProviderStats: ProviderStats = {
          gemini: nextProviderStats.gemini ?? providerStatsRef.current.gemini,
          interactions: nextProviderStats.interactions ?? providerStatsRef.current.interactions,
          codex: nextProviderStats.codex ?? providerStatsRef.current.codex,
          xai: nextProviderStats.xai ?? providerStatsRef.current.xai,
          claude: nextProviderStats.claude ?? providerStatsRef.current.claude,
          vertex: nextProviderStats.vertex ?? providerStatsRef.current.vertex,
          meta: nextProviderStats.meta ?? providerStatsRef.current.meta,
          openai: nextProviderStats.openai ?? providerStatsRef.current.openai,
        };

        statsRef.current = mergedStats;
        providerStatsRef.current = mergedProviderStats;
        setStats(mergedStats);
        setProviderStats(mergedProviderStats);
        const statsFullySucceeded =
          keysRes.status === 'fulfilled' &&
          filesRes.status === 'fulfilled' &&
          !providerFetchFailed;
        if (statsFullySucceeded) {
          writeSwrSnapshot<DashboardStatsSnapshot>(
            dashboardSwrScopeKey,
            DASHBOARD_STATS_QUERY_KEY,
            {
              stats: mergedStats,
              providerStats: mergedProviderStats,
            },
            swrWriteToken
          );
        }
        setStatsError(
          keysRes.status === 'rejected' || filesRes.status === 'rejected' || providerFetchFailed
            ? t('notification.refresh_failed')
            : ''
        );
      } finally {
        if (requestId === statsRequestId.current) setLoading(false);
      }
    } else {
      statsRequestId.current += 1;
      setLoading(false);
    }
  }, [
    apiBase,
    connectionStatus,
    dashboardSwrScopeKey,
    isFullWebHost,
    loadPerFamilyProviderCounts,
    managementKey,
    t,
  ]);

  const authMetaMap = useMemo(
    () => buildMonitoringAuthMetaMap(displayMeta.authFiles),
    [displayMeta.authFiles]
  );
  const authFileMap = useMemo(() => buildAuthFileMapFromMeta(authMetaMap), [authMetaMap]);
  const sourceInfoMap = useMemo(
    () =>
      buildSourceInfoMap({
        geminiApiKeys: config?.geminiApiKeys || [],
        interactionsApiKeys: config?.interactionsApiKeys || [],
        claudeApiKeys: config?.claudeApiKeys || [],
        codexApiKeys: config?.codexApiKeys || [],
        xaiApiKeys: config?.xaiApiKeys || [],
        metaApiKeys: config?.metaApiKeys || [],
        vertexApiKeys: config?.vertexApiKeys || [],
        openaiCompatibility: config?.openaiCompatibility || [],
      }),
    [config]
  );
  const channelByAuthIndex = useMemo(() => {
    const map = new Map<string, MonitoringChannelMeta>();
    displayMeta.channels.forEach((channel) => {
      channel.authIndices.forEach((authIndex) => {
        map.set(authIndex, channel);
      });
    });
    return map;
  }, [displayMeta.channels]);
  const apiKeyDisplayMap = useMemo(
    () => buildApiKeyDisplayMap(config?.apiKeys || [], displayMeta.apiKeyAliases, i18n.language),
    [config?.apiKeys, displayMeta.apiKeyAliases, i18n.language]
  );
  const apiKeyAliasMap = useMemo(() => {
    const map = new Map<string, string>();
    apiKeyDisplayMap.forEach((info, hash) => {
      const display = resolveApiKeyDisplayName(info, i18n.language) || info.label || info.masked;
      if (hash && display) {
        map.set(hash, display);
      }
    });
    return map;
  }, [apiKeyDisplayMap, i18n.language]);

  const refreshHealth = useCallback(async (force = false) => {
    if (!usageEnabled || !usageServiceBase) {
      healthRequestId.current += 1;
      collectorStatusRef.current = null;
      errorLogsRef.current = [];
      errorLogsLoadedRef.current = false;
      managerCpaBaseRef.current = '';
      displayMetaRef.current = EMPTY_DISPLAY_META;
      setCollectorStatus(null);
      setCollectorError('');
      setCollectorLoading(false);
      setErrorLogs([]);
      setErrorLogsLoaded(false);
      setErrorLogsError('');
      setErrorLogsLoading(false);
      setManagerCpaBase('');
      setHealthMetaError('');
      channelsSnapshotLoadedRef.current = false;
      setDisplayMeta(EMPTY_DISPLAY_META);
      return;
    }

    const cachedHealth = readSwrSnapshot<DashboardHealthSnapshot>(
      dashboardSwrScopeKey,
      DASHBOARD_HEALTH_QUERY_KEY,
      DEFAULT_SWR_STALE_TIME_MS
    );
    if (!force && cachedHealth && !cachedHealth.isStale) {
      if (collectorStatusRef.current !== cachedHealth.data.collectorStatus) {
        collectorStatusRef.current = cachedHealth.data.collectorStatus;
        setCollectorStatus(cachedHealth.data.collectorStatus);
      }
      if (errorLogsRef.current !== cachedHealth.data.errorLogs) {
        errorLogsRef.current = cachedHealth.data.errorLogs;
        setErrorLogs(cachedHealth.data.errorLogs);
      }
      if (errorLogsLoadedRef.current !== cachedHealth.data.errorLogsLoaded) {
        errorLogsLoadedRef.current = cachedHealth.data.errorLogsLoaded;
        setErrorLogsLoaded(cachedHealth.data.errorLogsLoaded);
      }
      if (managerCpaBaseRef.current !== cachedHealth.data.managerCpaBase) {
        managerCpaBaseRef.current = cachedHealth.data.managerCpaBase;
        setManagerCpaBase(cachedHealth.data.managerCpaBase);
      }
      if (displayMetaRef.current !== cachedHealth.data.displayMeta) {
        displayMetaRef.current = cachedHealth.data.displayMeta;
        channelsSnapshotLoadedRef.current = cachedHealth.data.displayMeta.channels.length > 0;
        setDisplayMeta(cachedHealth.data.displayMeta);
      }
      setCollectorError('');
      setCollectorLoading(false);
      setErrorLogsError('');
      setErrorLogsLoading(false);
      setHealthMetaError('');
      return;
    }

    const requestId = ++healthRequestId.current;
    const swrWriteToken = captureSwrWriteToken(
      dashboardSwrScopeKey,
      DASHBOARD_HEALTH_QUERY_KEY
    );
    if (!cachedHealth) {
      setCollectorLoading(true);
      setErrorLogsLoading(true);
    }
    const [collectorResult, logsResult, managerConfigResult, metaResult, aliasesResult] =
      await trackSwrActivity(
        Promise.allSettled([
          usageServiceApi.getStatus(usageServiceBase, managementKey),
          logsApi.fetchErrorLogs(),
          usageServiceApi.getManagerConfig(usageServiceBase, managementKey),
          loadMonitoringMetaPayload(config),
          usageServiceApi.getApiKeyAliases(usageServiceBase, managementKey),
        ])
      );
    if (requestId !== healthRequestId.current) return;
    const nextCollectorStatus =
      collectorResult.status === 'fulfilled'
        ? collectorResult.value
        : collectorStatusRef.current;
    if (collectorResult.status === 'fulfilled') {
      collectorStatusRef.current = collectorResult.value;
      setCollectorStatus(collectorResult.value);
      setCollectorError('');
    } else {
      const reason = collectorResult.reason;
      setCollectorError(reason instanceof Error ? reason.message : String(reason));
    }
    setCollectorLoading(false);

    const nextErrorLogs =
      logsResult.status === 'fulfilled'
        ? Array.isArray(logsResult.value.files)
          ? logsResult.value.files
          : []
        : errorLogsRef.current;
    const nextErrorLogsLoaded =
      logsResult.status === 'fulfilled' ? true : errorLogsLoadedRef.current;
    if (logsResult.status === 'fulfilled') {
      errorLogsRef.current = nextErrorLogs;
      errorLogsLoadedRef.current = true;
      setErrorLogs(nextErrorLogs);
      setErrorLogsLoaded(true);
      setErrorLogsError('');
    } else {
      const reason = logsResult.reason;
      setErrorLogsError(reason instanceof Error ? reason.message : String(reason));
    }
    setErrorLogsLoading(false);

    const metaRefreshFailed =
      metaResult.status === 'rejected' ||
      (metaResult.status === 'fulfilled' && Boolean(metaResult.value.error));

    const nextManagerCpaBase =
      managerConfigResult.status === 'fulfilled'
        ? managerConfigResult.value.config.cpaConnection?.cpaBaseUrl || ''
        : managerCpaBaseRef.current;
    if (managerConfigResult.status === 'fulfilled') {
      managerCpaBaseRef.current = nextManagerCpaBase;
      setManagerCpaBase(nextManagerCpaBase);
    }
    setHealthMetaError(
      [managerConfigResult, aliasesResult].some((result) => result.status === 'rejected') ||
        metaRefreshFailed
        ? t('notification.refresh_failed')
        : ''
    );

    const nextChannels =
      metaResult.status === 'fulfilled' &&
      (metaResult.value.channelsLoaded || !channelsSnapshotLoadedRef.current)
        ? metaResult.value.channels
        : null;
    if (metaResult.status === 'fulfilled' && metaResult.value.channelsLoaded) {
      channelsSnapshotLoadedRef.current = true;
    }

    const nextDisplayMeta: DashboardDisplayMeta = {
      authFiles:
        metaResult.status === 'fulfilled' && metaResult.value.authFilesLoaded
          ? metaResult.value.authFiles
          : displayMetaRef.current.authFiles,
      channels: nextChannels ?? displayMetaRef.current.channels,
      apiKeyAliases:
        aliasesResult.status === 'fulfilled' && Array.isArray(aliasesResult.value.items)
          ? aliasesResult.value.items
          : displayMetaRef.current.apiKeyAliases,
    };
    displayMetaRef.current = nextDisplayMeta;
    setDisplayMeta(nextDisplayMeta);

    const healthFullySucceeded =
      collectorResult.status === 'fulfilled' &&
      logsResult.status === 'fulfilled' &&
      managerConfigResult.status === 'fulfilled' &&
      metaResult.status === 'fulfilled' &&
      metaResult.value.authFilesLoaded &&
      metaResult.value.channelsLoaded &&
      aliasesResult.status === 'fulfilled';
    if (healthFullySucceeded) {
      writeSwrSnapshot<DashboardHealthSnapshot>(
        dashboardSwrScopeKey,
        DASHBOARD_HEALTH_QUERY_KEY,
        {
          collectorStatus: nextCollectorStatus,
          errorLogs: nextErrorLogs,
          errorLogsLoaded: nextErrorLogsLoaded,
          managerCpaBase: nextManagerCpaBase,
          displayMeta: nextDisplayMeta,
        },
        swrWriteToken
      );
    }
  }, [config, dashboardSwrScopeKey, managementKey, t, usageEnabled, usageServiceBase]);

  const refreshDashboard = useCallback(async () => {
    setLastRefreshedAt(new Date());
    setCardRefreshSignal((value) => value + 1);
    await Promise.all([
      refreshStats(true),
      fetchModels(),
      refreshUsageSummary(true),
      refreshHealth(true),
    ]);
  }, [fetchModels, refreshHealth, refreshStats, refreshUsageSummary]);

  useEffect(() => {
    if (!isRouteActive) return;
    void Promise.all([refreshStats(false), fetchModels()]);
  }, [fetchModels, isRouteActive, refreshStats]);

  useEffect(() => {
    if (!isRouteActive) return;
    void refreshHealth(false);
  }, [isRouteActive, refreshHealth]);

  useEffect(() => {
    if (!usageEnabled || !isRouteActive) return;
    const timer = window.setInterval(() => {
      void refreshHealth(false);
    }, HEALTH_REFRESH_INTERVAL_MS);
    return () => window.clearInterval(timer);
  }, [isRouteActive, refreshHealth, usageEnabled]);

  useHeaderRefresh(refreshDashboard);

  // Calculate total provider keys only when all provider stats are available.
  const providerStatsReady =
    providerStats.gemini !== null &&
    providerStats.interactions !== null &&
    providerStats.codex !== null &&
    providerStats.xai !== null &&
    providerStats.claude !== null &&
    providerStats.vertex !== null &&
    providerStats.meta !== null &&
    providerStats.openai !== null;
  const hasProviderStats =
    providerStats.gemini !== null ||
    providerStats.interactions !== null ||
    providerStats.codex !== null ||
    providerStats.xai !== null ||
    providerStats.claude !== null ||
    providerStats.vertex !== null ||
    providerStats.meta !== null ||
    providerStats.openai !== null;
  const totalProviderKeys = providerStatsReady
    ? (providerStats.gemini ?? 0) +
      (providerStats.interactions ?? 0) +
      (providerStats.codex ?? 0) +
      (providerStats.xai ?? 0) +
      (providerStats.claude ?? 0) +
      (providerStats.vertex ?? 0) +
      (providerStats.meta ?? 0) +
      (providerStats.openai ?? 0)
    : 0;

  const providerSummaryParts = (
    [
      ['Gemini', providerStats.gemini],
      ['Interactions', providerStats.interactions],
      ['Codex', providerStats.codex],
      ['xAI', providerStats.xai],
      ['Claude', providerStats.claude],
      ['Vertex', providerStats.vertex],
      ['Meta', providerStats.meta],
      ['OpenAI', providerStats.openai],
    ] as const
  ).filter(([, count]) => typeof count === 'number' && count > 0);
  const providerSublabel = !hasProviderStats
    ? undefined
    : providerSummaryParts.length > 0
      ? providerSummaryParts.map(([name, count]) => `${name} ${count}`).join(' · ')
      : '0';

  const quickStats: QuickStat[] = [
    {
      id: 'api-keys',
      label: isFullWebHost ? t('nav.api_keys') : t('dashboard.management_keys'),
      value: stats.apiKeys ?? '-',
      icon: <IconKey size={24} />,
      path: '/api-keys',
      loading: loading && stats.apiKeys === null,
      sublabel: isFullWebHost ? t('nav.group_clients') : t('nav.config_management'),
    },
    {
      id: 'ai-providers',
      label: t('nav.ai_providers'),
      value: providerStatsReady ? totalProviderKeys : '-',
      icon: <IconBot size={24} />,
      path: '/ai-providers',
      loading: loading && !hasProviderStats,
      sublabel: providerSublabel,
    },
    {
      id: 'accounts',
      label: t('nav.accounts'),
      value: stats.authFiles ?? '-',
      icon: <IconFileText size={24} />,
      path: '/accounts',
      loading: loading && stats.authFiles === null,
      sublabel: t('dashboard.oauth_credentials'),
    },
    {
      id: 'available-models',
      label: t('dashboard.available_models'),
      value: getDashboardModelCountDisplay(
        models.length,
        modelsLoading && !modelsCache,
        modelsCache ? null : modelsError
      ),
      icon: <IconSatellite size={24} />,
      path: modelPricesAvailable ? '/model-prices' : '/accounts',
      loading: modelsLoading && !modelsCache,
      sublabel: t('dashboard.available_models_desc'),
    },
  ];

  const routingStrategyRaw = config?.routingStrategy?.trim() || (config ? 'round-robin' : '');
  const routingStrategy = normalizeRoutingStrategy(routingStrategyRaw);
  const routingStrategyDisplay = !routingStrategyRaw
    ? '-'
    : routingStrategy === 'round-robin'
      ? t('basic_settings.routing_strategy_round_robin')
      : routingStrategy === 'weighted-round-robin'
        ? t('basic_settings.routing_strategy_weighted_round_robin')
        : routingStrategy === 'fill-first'
          ? t('basic_settings.routing_strategy_fill_first')
          : routingStrategyRaw;
  const routingStrategyBadgeClass = !routingStrategyRaw
    ? styles.configBadgeUnknown
    : routingStrategy === 'round-robin'
      ? styles.configBadgeRoundRobin
      : routingStrategy === 'weighted-round-robin'
        ? styles.configBadgeWeightedRoundRobin
        : routingStrategy === 'fill-first'
          ? styles.configBadgeFillFirst
          : styles.configBadgeUnknown;

  const navigate = useNavigate();
  const resolvedCpaBase = managerCpaBase || (useApiBaseAsCpaBase ? apiBase : '');
  const showHeaderApiBase =
    !isFullWebHost &&
    (!useApiBaseAsCpaBase || Boolean(managerCpaBase && managerCpaBase !== apiBase));
  const formattedRefreshedTime = lastRefreshedAt.toLocaleTimeString(i18n.language, {
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    hour12: false,
  });

  return (
    <>
      {/* 1. Header Control Bar */}
      <PageControlBar
        as="header"
        className={styles.headerBar}
        leading={
          <div className={styles.headerLeading}>
            <div className={styles.connectionStatus}>
              <span
                className={`${styles.statusDot} ${
                  connectionStatus === 'connected'
                    ? styles.connected
                    : connectionStatus === 'connecting'
                      ? styles.connecting
                      : styles.disconnected
                }`}
              />
              <span className={styles.statusLabel}>{t('common.connection_status')}</span>
              <span
                className={`${styles.statusValue} ${
                  connectionStatus === 'connected'
                    ? styles.statusValueConnected
                    : connectionStatus === 'connecting'
                      ? styles.statusValueConnecting
                      : styles.statusValueDisconnected
                }`}
              >
                {t(
                  connectionStatus === 'connected'
                    ? 'common.connected'
                    : connectionStatus === 'connecting'
                      ? 'common.connecting'
                      : 'common.disconnected'
                )}
              </span>
            </div>
            {showHeaderApiBase ? (
              <div className={styles.apiBaseBlock}>
                <span className={styles.apiLabel}>{t('dashboard.api_base')}</span>
                <span className={styles.apiValue}>{apiBase || 'http://localhost:3000'}</span>
              </div>
            ) : null}
          </div>
        }
        actions={
          <div className={styles.headerActions}>
            <span className={styles.refreshedMeta} title={formattedRefreshedTime}>
              <IconClock size={14} aria-hidden="true" />
              <span>{t('dashboard.last_refreshed_at', { time: formattedRefreshedTime })}</span>
            </span>
            <Button
              variant="secondary"
              size="sm"
              onClick={() => void refreshDashboard()}
              title={t('common.refresh')}
            >
              <IconRefreshCw size={15} />
              <span>{t('common.refresh')}</span>
            </Button>
            <Button
              type="button"
              variant="secondary"
              size="sm"
              iconOnly
              onClick={() => navigate('/config')}
              title={t('nav.system_config')}
              aria-label={t('nav.system_config')}
            >
              <IconSettings size={15} />
            </Button>
          </div>
        }
      />
      {!__PANEL_LITE__ && annualReviewAvailable ? (
        <AnnualStorySeasonBanner
          enabled={annualReviewAvailable}
          hasData={
            !(
              collectorStatus !== null &&
              (collectorStatus.events ?? 0) === 0 &&
              (usageSummary.summary?.today?.total_calls ?? 0) === 0 &&
              (usageSummary.summary?.rolling_30m?.total_calls ?? 0) === 0 &&
              (usageSummary.topModels?.length ?? 0) === 0
            )
          }
        />
      ) : null}

      {/* 2. Top Overview Row (Version & Health) */}
      <section className={styles.overviewRow}>
        <VersionCard
          appVersion={__APP_VERSION__ || t('dashboard.version_unknown')}
          apiVersion={serverVersion || t('dashboard.version_unknown')}
          cpaBase={resolvedCpaBase}
          serverBuildDate={serverBuildDate || undefined}
          connectionStatus={connectionStatus}
          refreshSignal={cardRefreshSignal}
          usageEnabled={usageSummary.enabled}
          usageLoading={usageSummary.loading && !usageSummary.summary}
          usageError={usageSummary.error}
          collectorStatus={collectorStatus}
          collectorLoading={collectorLoading}
          collectorError={collectorError}
          errorLogCount={errorLogs.length}
          errorLogsLoading={errorLogsLoading && !errorLogsLoaded}
          errorLogsError={errorLogsError}
          errorLogsLoaded={errorLogsLoaded}
        />
      </section>
      {/* 3. Today's Overview (Metrics Cards) */}
      {usageSummary.enabled && (
        <section className={styles.metricsRow}>
          <UsageMetricsCard
            summary={usageSummary.summary}
            topModels={usageSummary.topModels}
            modelCostRank={usageSummary.modelCostRank}
            loading={usageSummary.loading && !usageSummary.summary}
            error={usageSummary.error}
            lastRefreshedAt={usageSummary.lastRefreshedAt}
            mode="metrics-only"
          />
        </section>
      )}

      {/* 4. Charts Row (Traffic, Activity, Tokens) */}
      {usageSummary.enabled && !usageSummaryBootstrapError && (
        <section className={styles.chartsRow}>
          <TrafficOverviewCard
            timeline={usageSummary.trafficTimeline}
            trafficNowMs={usageSummary.summary?.window.now_ms}
            todayRequestHealthTimeline={usageSummary.todayRequestHealthTimeline}
            tokenMix={usageSummary.tokenMix}
            loading={usageSummary.loading && !usageSummary.summary}
          />
        </section>
      )}

      {/* 5. Data & Status Row (Rankings, Health, Failures) */}
      {usageSummary.enabled && !usageSummaryBootstrapError && (
        <section className={styles.dataRow}>
          <UsageMetricsCard
            summary={usageSummary.summary}
            topModels={usageSummary.topModels}
            modelCostRank={usageSummary.modelCostRank}
            loading={usageSummary.loading && !usageSummary.summary}
            error={usageSummary.error}
            lastRefreshedAt={usageSummary.lastRefreshedAt}
            mode="rank-only"
          />
          <HealthAlertsCard
            loading={usageSummary.loading && !usageSummary.summary}
            recentFailures={usageSummary.recentFailures}
            channelHealth={usageSummary.channelHealth}
            authMetaMap={authMetaMap}
            authFileMap={authFileMap}
            sourceInfoMap={sourceInfoMap}
            channelByAuthIndex={channelByAuthIndex}
            apiKeyAliasMap={apiKeyAliasMap}
            apiKeyDisplayMap={apiKeyDisplayMap}
          />
        </section>
      )}

      {/* 6. Quick Stats + Config Summary */}
      {healthMetaError || statsError || (modelsCache && modelsError) ? (
        <div className={styles.floatingAlertStack}>
          {healthMetaError ? (
            <div className={`error-box ${styles.floatingAlert}`} role="alert">
              {healthMetaError}
            </div>
          ) : null}
          {statsError ? (
            <div className={`error-box ${styles.floatingAlert}`} role="alert">
              {statsError}
            </div>
          ) : null}
          {modelsCache && modelsError ? (
            <div className={`error-box ${styles.floatingAlertSecondary}`} role="alert">
              {modelsError}
            </div>
          ) : null}
        </div>
      ) : null}
      <section className={styles.bottomSummaryRow}>
        <div className={styles.quickStatsPanel}>
          <div className={styles.bentoGrid}>
            {quickStats.map((stat, index) => (
              <Link
                key={stat.id}
                to={stat.path}
                className={styles.bentoCard}
                style={{ animationDelay: `${index * 80}ms` }}
              >
                <div className={styles.bentoIcon}>{stat.icon}</div>
                <div className={styles.bentoContent}>
                  <span className={styles.bentoLabel}>{stat.label}</span>
                  <span className={styles.bentoValue}>{stat.loading ? '...' : stat.value}</span>
                </div>
                <div className={styles.bentoFooter}>
                  {stat.sublabel && !stat.loading ? (
                    <span className={styles.bentoSublabel} title={stat.sublabel}>
                      {stat.sublabel}
                    </span>
                  ) : null}
                  <div className={styles.bentoArrow}>{t('dashboard.manage')} →</div>
                </div>
              </Link>
            ))}
          </div>
        </div>

        {config ? (
          <div className={styles.configCard}>
            <div className={styles.configHeader}>
              <h3>{t('dashboard.current_config_summary')}</h3>
            </div>
            <div className={styles.configGrid}>
              <div className={styles.configItem}>
                <span className={styles.configLabel}>Debug</span>
                <span className={`${styles.configValue} ${config.debug ? styles.on : styles.off}`}>
                  {config.debug ? t('common.enabled') : t('common.disabled')}
                </span>
              </div>
              <div className={styles.configItem}>
                <span className={styles.configLabel}>
                  {t('basic_settings.logging_to_file_enable')}
                </span>
                <span
                  className={`${styles.configValue} ${config.loggingToFile ? styles.on : styles.off}`}
                >
                  {config.loggingToFile ? t('common.enabled') : t('common.disabled')}
                </span>
              </div>
              <div className={styles.configItem}>
                <span className={styles.configLabel}>
                  {t('basic_settings.retry_count_label').replace(/[:：]\s*$/, '')}
                </span>
                <span className={styles.configValue}>{config.requestRetry ?? '—'}</span>
              </div>
              <div className={styles.configItem}>
                <span className={styles.configLabel}>{t('basic_settings.ws_auth_enable')}</span>
                <span className={`${styles.configValue} ${config.wsAuth ? styles.on : styles.off}`}>
                  {config.wsAuth ? t('common.enabled') : t('common.disabled')}
                </span>
              </div>
              <div className={`${styles.configItem} ${styles.fullWidth}`}>
                <span className={styles.configLabel}>{t('dashboard.routing_strategy')}</span>
                <span
                  className={`${styles.configBadge} ${routingStrategyBadgeClass}`}
                  title={routingStrategyDisplay}
                >
                  {routingStrategyDisplay}
                </span>
              </div>
              {config.proxyUrl && (
                <div className={`${styles.configItem} ${styles.fullWidth}`}>
                  <span className={styles.configLabel}>Proxy URL</span>
                  <span className={styles.configValueMono} title={config.proxyUrl}>
                    {config.proxyUrl}
                  </span>
                </div>
              )}
            </div>
            <Link to="/config" className={styles.configLink}>
              {t('dashboard.view_full_config')} →
            </Link>
          </div>
        ) : loading || configLoading ? (
          <ConfigSectionSkeleton
            sections={1}
            rowsPerSection={3}
            testId="dashboard-config-skeleton"
          />
        ) : null}
      </section>
    </>
  );
}
