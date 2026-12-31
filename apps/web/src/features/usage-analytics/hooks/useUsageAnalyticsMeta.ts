import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import {
  buildApiKeyDisplayMap,
  buildMonitoringAuthMetaMap,
  loadMonitoringMetaPayload,
  readString,
  useUsageData,
  type MonitoringChannelMeta,
} from '@/entities/monitoring';
import { useIsRouteActive } from '@/router/routeActivity';
import { trackSwrActivity } from '@/services/cache/swrCache';
import { useAuthStore, useConfigStore } from '@/stores';
import type { AuthFileItem } from '@/types/authFile';
import type { CredentialInfo } from '@/types/sourceInfo';
import { buildSourceInfoMap } from '@/utils/sourceResolver';
import { normalizeAuthIndex } from '@/utils/usage';
import type { UsageCredentialDisplayContext } from '../model/types';

type UsageAnalyticsMonitoringMeta = {
  authFiles: AuthFileItem[];
  channels: MonitoringChannelMeta[];
};

const EMPTY_USAGE_ANALYTICS_MONITORING_META: UsageAnalyticsMonitoringMeta = {
  authFiles: [],
  channels: [],
};

export function useUsageAnalyticsMeta(language?: string) {
  const isRouteActive = useIsRouteActive();
  const config = useConfigStore((state) => state.config);
  const apiBase = useAuthStore((state) => state.apiBase);
  const managementKey = useAuthStore((state) => state.managementKey);
  const { apiKeyAliases, apiKeyAliasesLoaded, apiKeyAliasesError, loadApiKeyAliases } =
    useUsageData({
      loadUsageEvents: false,
      paused: !isRouteActive,
    });

  const monitoringMetaScopeKey = useMemo(
    () => JSON.stringify([apiBase, managementKey, config]),
    [apiBase, config, managementKey]
  );
  const [monitoringMetaState, setMonitoringMetaState] = useState<{
    scope: string;
    meta: UsageAnalyticsMonitoringMeta;
    error: string;
  }>(() => ({
    scope: monitoringMetaScopeKey,
    meta: EMPTY_USAGE_ANALYTICS_MONITORING_META,
    error: '',
  }));
  const monitoringMeta =
    monitoringMetaState.scope === monitoringMetaScopeKey
      ? monitoringMetaState.meta
      : EMPTY_USAGE_ANALYTICS_MONITORING_META;
  const monitoringMetaError =
    monitoringMetaState.scope === monitoringMetaScopeKey ? monitoringMetaState.error : '';
  const monitoringMetaScopeRef = useRef(monitoringMetaScopeKey);
  const monitoringMetaRequestIdRef = useRef(0);
  const inFlightMetaScopeRef = useRef('');

  useLayoutEffect(() => {
    monitoringMetaScopeRef.current = monitoringMetaScopeKey;
    monitoringMetaRequestIdRef.current += 1;
    inFlightMetaScopeRef.current = '';
    return () => {
      monitoringMetaRequestIdRef.current += 1;
      inFlightMetaScopeRef.current = '';
    };
  }, [monitoringMetaScopeKey]);

  const runMonitoringMetaLoad = useCallback(async () => {
    const requestScope = monitoringMetaScopeKey;
    if (inFlightMetaScopeRef.current === requestScope) {
      return;
    }
    inFlightMetaScopeRef.current = requestScope;
    const requestId = monitoringMetaRequestIdRef.current + 1;
    monitoringMetaRequestIdRef.current = requestId;
    const isCurrentRequest = () =>
      monitoringMetaRequestIdRef.current === requestId &&
      monitoringMetaScopeRef.current === requestScope;
    try {
      const payload = await trackSwrActivity(loadMonitoringMetaPayload(config));
      if (!isCurrentRequest()) return;
      setMonitoringMetaState((current) => {
        const base =
          current.scope === requestScope ? current.meta : EMPTY_USAGE_ANALYTICS_MONITORING_META;
        return {
          scope: requestScope,
          meta: {
            authFiles: payload.authFilesLoaded ? payload.authFiles : base.authFiles,
            channels: payload.channelsLoaded ? payload.channels : base.channels,
          },
          error: payload.error ?? '',
        };
      });
    } catch (error) {
      if (!isCurrentRequest()) return;
      setMonitoringMetaState((current) => ({
        scope: requestScope,
        meta: current.scope === requestScope ? current.meta : EMPTY_USAGE_ANALYTICS_MONITORING_META,
        error: error instanceof Error ? error.message : String(error),
      }));
    } finally {
      if (
        inFlightMetaScopeRef.current === requestScope &&
        monitoringMetaRequestIdRef.current === requestId
      ) {
        inFlightMetaScopeRef.current = '';
      }
    }
  }, [config, monitoringMetaScopeKey]);

  const loadMonitoringMeta = useCallback(async () => {
    await runMonitoringMetaLoad();
  }, [runMonitoringMetaLoad]);

  useEffect(() => {
    if (!isRouteActive) return;
    void (async () => {
      await runMonitoringMetaLoad();
    })();
  }, [isRouteActive, runMonitoringMetaLoad]);

  const apiKeyDisplayMap = useMemo(
    () => buildApiKeyDisplayMap(config?.apiKeys || [], apiKeyAliases || [], language),
    [apiKeyAliases, config?.apiKeys, language]
  );

  const authMetaMap = useMemo(
    () => buildMonitoringAuthMetaMap(monitoringMeta.authFiles),
    [monitoringMeta.authFiles]
  );

  const authFileMap = useMemo(() => {
    const map = new Map<string, CredentialInfo>();
    monitoringMeta.authFiles.forEach((entry) => {
      const authIndex = normalizeAuthIndex(entry['auth_index'] ?? entry.authIndex);
      if (!authIndex) return;
      map.set(authIndex, {
        name:
          readString(entry.label) ||
          readString(entry.name) ||
          readString(entry.email) ||
          readString(entry.account) ||
          authIndex,
        type: readString(entry.provider) || readString(entry.type),
      });
    });
    return map;
  }, [monitoringMeta.authFiles]);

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
    monitoringMeta.channels.forEach((channel) => {
      channel.authIndices.forEach((authIndex) => {
        map.set(authIndex, channel);
      });
    });
    return map;
  }, [monitoringMeta.channels]);

  const credentialDisplayContext = useMemo<UsageCredentialDisplayContext>(
    () => ({
      authMetaMap,
      authFileMap,
      sourceInfoMap,
      channelByAuthIndex,
    }),
    [authFileMap, authMetaMap, channelByAuthIndex, sourceInfoMap]
  );
  const authFiles = useMemo(
    () =>
      Array.from(
        new Set(monitoringMeta.authFiles.map((entry) => readString(entry.name)).filter(Boolean))
      ).sort((left, right) => left.localeCompare(right)),
    [monitoringMeta.authFiles]
  );


  return {
    apiKeyAliases,
    apiKeyAliasesLoaded,
    apiKeyAliasesError,
    loadApiKeyAliases,
    monitoringMetaError,
    loadMonitoringMeta,
    authFiles,
    apiKeyDisplayMap,
    credentialDisplayContext,
  };
}
