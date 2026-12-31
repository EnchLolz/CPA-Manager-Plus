import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import {
  refreshPanelFeatureAvailability,
  usePanelFeatureAvailability,
} from '@/hooks/usePanelFeatureAvailability';
import { usageServiceApi, type ManagerConfigResponse } from '@/services/api/usageService';
import {
  buildSwrScopeKey,
  captureSwrWriteToken,
  invalidateSwr,
  readSwrSnapshot,
  trackSwrActivity,
  writeSwrSnapshot,
} from '@/services/cache/swrCache';
import { useAuthStore } from '@/stores';

const REQUEST_MONITORING_SWR_PREFIX = 'request-monitoring-switch';
const MANAGER_CONFIG_SWR_QUERY_KEY = ['system-manager-config'] as const;

function buildRequestMonitoringQueryKey(serviceBase: string) {
  return [REQUEST_MONITORING_SWR_PREFIX, serviceBase] as const;
}

function readCachedRequestMonitoring(
  scopeKey: string,
  serviceBase: string
): { scopeKey: string; serviceBase: string; enabled: boolean } | null {
  if (!serviceBase) return null;
  const switchSnapshot = readSwrSnapshot<boolean>(
    scopeKey,
    buildRequestMonitoringQueryKey(serviceBase)
  );
  if (switchSnapshot) {
    return { scopeKey, serviceBase, enabled: switchSnapshot.data };
  }
  const configSnapshot = readSwrSnapshot<ManagerConfigResponse>(
    scopeKey,
    MANAGER_CONFIG_SWR_QUERY_KEY
  );
  if (configSnapshot) {
    return {
      scopeKey,
      serviceBase,
      enabled: configSnapshot.data.config.collector?.enabled !== false,
    };
  }
  return null;
}

function isAuthError(error: unknown): boolean {
  if (!error || typeof error !== 'object') return false;
  const candidate = error as {
    kind?: unknown;
    status?: unknown;
    response?: { status?: unknown };
  };
  const status =
    typeof candidate.status === 'number'
      ? candidate.status
      : typeof candidate.response?.status === 'number'
        ? candidate.response.status
        : undefined;
  return status === 401 || status === 403 || candidate.kind === 'authentication';
}

export interface RequestMonitoringSwitch {
  /** Stored `collector.enabled`; only meaningful together with `loaded`. */
  enabled: boolean;
  loaded: boolean;
  saving: boolean;
  failed: boolean;
  /** False when this Console has no Manager service to read or write through. */
  writable: boolean;
  setEnabled: (enabled: boolean) => Promise<void>;
}

/**
 * One write path for the request-monitoring switch: the System page card and
 * the monitoring page's "not started" state both use it, so enabling from
 * either place stores exactly the same thing.
 */
export function useRequestMonitoringSwitch(): RequestMonitoringSwitch {
  const { managerServiceBase, checking } = usePanelFeatureAvailability();
  const apiBase = useAuthStore((state) => state.apiBase);
  const managementKey = useAuthStore((state) => state.managementKey);
  const managerSwrScopeKey = useMemo(
    () => buildSwrScopeKey([apiBase, managerServiceBase, managementKey]),
    [apiBase, managementKey, managerServiceBase]
  );
  const [stored, setStored] = useState<{
    scopeKey: string;
    serviceBase: string;
    enabled: boolean;
  } | null>(() => readCachedRequestMonitoring(managerSwrScopeKey, managerServiceBase));
  const [saving, setSaving] = useState(false);
  const [failed, setFailed] = useState(false);
  const mountedRef = useRef(true);
  const currentScopeKeyRef = useRef(managerSwrScopeKey);
  const writeInFlight = useRef(false);
  const activeWriteIdRef = useRef(0);
  const mutationGeneration = useRef(0);

  useLayoutEffect(() => {
    if (currentScopeKeyRef.current === managerSwrScopeKey) return;
    currentScopeKeyRef.current = managerSwrScopeKey;
    activeWriteIdRef.current += 1;
    writeInFlight.current = false;
    setSaving(false);
    setFailed(false);
  }, [managerSwrScopeKey]);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    if (!managerServiceBase) return;
    let cancelled = false;
    const readGeneration = mutationGeneration.current;
    const scopeKey = managerSwrScopeKey;
    const serviceBase = managerServiceBase;
    const switchQueryKey = buildRequestMonitoringQueryKey(serviceBase);
    const switchWriteToken = captureSwrWriteToken(scopeKey, switchQueryKey);
    const configWriteToken = captureSwrWriteToken(scopeKey, MANAGER_CONFIG_SWR_QUERY_KEY);
    trackSwrActivity(usageServiceApi.getManagerConfig(serviceBase, managementKey)).then(
      (response) => {
        if (cancelled || mutationGeneration.current !== readGeneration) return;
        const enabled = response.config.collector?.enabled !== false;
        writeSwrSnapshot(scopeKey, switchQueryKey, enabled, switchWriteToken);
        writeSwrSnapshot(scopeKey, MANAGER_CONFIG_SWR_QUERY_KEY, response, configWriteToken);
        setStored({ scopeKey, serviceBase, enabled });
      },
      (error) => {
        if (cancelled || mutationGeneration.current !== readGeneration) return;
        if (isAuthError(error)) {
          invalidateSwr(REQUEST_MONITORING_SWR_PREFIX, scopeKey);
        }
      }
    );
    return () => {
      cancelled = true;
    };
  }, [managementKey, managerServiceBase, managerSwrScopeKey]);

  const setEnabled = useCallback(
    async (next: boolean) => {
      if (!managerServiceBase || writeInFlight.current) return;
      const requestScopeKey = managerSwrScopeKey;
      const serviceBase = managerServiceBase;
      const writeId = ++activeWriteIdRef.current;
      writeInFlight.current = true;
      setSaving(true);
      setFailed(false);
      try {
        const response = await usageServiceApi.setRequestMonitoring(
          serviceBase,
          next,
          managementKey
        );
        if (currentScopeKeyRef.current !== requestScopeKey || activeWriteIdRef.current !== writeId) return;
        mutationGeneration.current += 1;
        const enabled = response.config.collector?.enabled !== false;
        writeSwrSnapshot(requestScopeKey, buildRequestMonitoringQueryKey(serviceBase), enabled);
        writeSwrSnapshot(requestScopeKey, MANAGER_CONFIG_SWR_QUERY_KEY, response);
        if (mountedRef.current) {
          setStored({ scopeKey: requestScopeKey, serviceBase, enabled });
        }
        refreshPanelFeatureAvailability();
      } catch {
        if (mountedRef.current && currentScopeKeyRef.current === requestScopeKey) {
          setFailed(true);
        }
      } finally {
        if (activeWriteIdRef.current === writeId) {
          writeInFlight.current = false;
          if (mountedRef.current) {
            setSaving(false);
          }
        }
      }
    },
    [managementKey, managerServiceBase, managerSwrScopeKey]
  );

  const effectiveStored =
    stored && stored.scopeKey === managerSwrScopeKey && stored.serviceBase === managerServiceBase
      ? stored
      : readCachedRequestMonitoring(managerSwrScopeKey, managerServiceBase);
  const loaded = Boolean(managerServiceBase) && effectiveStored !== null;

  return {
    enabled: loaded && effectiveStored.enabled,
    loaded,
    saving,
    failed,
    writable: Boolean(managerServiceBase) && !checking,
    setEnabled,
  };
}
