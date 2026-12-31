import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { PageControlBar } from '@/components/common/PageControlBar';
import { SectionActionFooter } from '@/components/common/SectionActionFooter';
import { Button } from '../components/ui/Button';
import { Input } from '../components/ui/Input';
import { Modal } from '../components/ui/Modal';
import { SegmentedTabs, type SegmentedTabItem } from '../components/ui/SegmentedTabs';
import { IconRefreshCw } from '../components/ui/icons';
import { Select } from '../components/ui/Select';
import { ConfigSectionSkeleton, Skeleton } from '../components/ui/Skeleton';
import { ToggleSwitch } from '../components/ui/ToggleSwitch';
import { AccountProcessingPolicySection } from '../features/config/components/AccountProcessingPolicySection';
import { usePanelFeatureAvailability } from '../hooks/usePanelFeatureAvailability';
import { useHeaderRefresh } from '@/hooks/useHeaderRefresh';
import { useRequestMonitoringSwitch } from '../hooks/useRequestMonitoringSwitch';
import { configurationText as c } from '../i18n/configurationWorkspace';
import {
  getUsageServiceErrorCode,
  usageServiceApi,
  type ManagerConfigResponse,
  type ManagerRetentionConfig,
  type UsageMaintenanceStatus,
} from '../services/api/usageService';
import {
  buildSwrScopeKey,
  captureSwrWriteToken,
  invalidateSwr,
  readSwrSnapshot,
  trackSwrActivity,
  writeSwrSnapshot,
} from '../services/cache/swrCache';
import { useAuthStore, useNotificationStore } from '../stores';
import { copyToClipboard } from '../utils/clipboard';
import { STORAGE_KEY_AUTH, STORAGE_KEY_QUOTA_CACHE } from '../utils/constants';
import { FreshRebindDialog } from './FreshRebindDialog';
import { FreshExternalBlocker } from './FreshExternalBlocker';
import { FreshExternalUsage } from './FreshExternalUsage';
import { blockerOf, type ExternalBlocker } from './externalState';
import type { PublicApiClient } from './publicApi';

type SystemConfigTab = 'monitoring' | 'storage';

const MANAGER_CONFIG_SWR_QUERY_KEY = ['system-manager-config'] as const;
const MAINTENANCE_STATUS_SWR_QUERY_KEY = ['system-maintenance-status'] as const;

function parseManagerConfigFields(res: ManagerConfigResponse) {
  const col = res.config.collector;
  const ret = res.config.retention;
  return {
    configSource: res.source ?? ('' as const),
    cpaBaseUrl: res.config.cpaConnection?.cpaBaseUrl || '',
    cpaKeyConfigured: Boolean(res.config.cpaConnection?.managementKeyConfigured),
    hasCollector: Boolean(col),
    collectorMode: col?.collectorMode || 'auto',
    pollIntervalMs: String(col?.pollIntervalMs || 500),
    batchSize: String(col?.batchSize || 100),
    queryLimit: String(col?.queryLimit || 50000),
    queue: col?.queue || 'usage',
    popSide: col?.popSide || 'right',
    tlsSkipVerify: Boolean(col?.tlsSkipVerify),
    hasRetention: Boolean(ret),
    retentionEnabled: Boolean(ret?.enabled),
    retentionDays: String(ret && ret.retentionDays > 0 ? ret.retentionDays : 30),
    retentionEnvLocked: Boolean(ret?.envLocked),
    retentionEnabledEnvLocked: Boolean(ret?.enabledEnvLocked),
    retentionDaysEnvLocked: Boolean(ret?.retentionDaysEnvLocked),
  };
}
function isUsageServiceAuthError(error: unknown): boolean {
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

export function FreshSystemWorkspace({
  basePath,
  strategy,
  client,
  credential,
  onUnauthorized,
  logoutDisabled = false,
  hasUnsavedChanges = false,
  onDirtyChange,
}: {
  basePath: string;
  strategy?: string;
  client?: PublicApiClient;
  credential?: string;
  onUnauthorized?: () => void;
  logoutDisabled?: boolean;
  hasUnsavedChanges?: boolean;
  onDirtyChange?: (dirty: boolean) => void;
}) {
  const { i18n, t } = useTranslation();
  const requestMonitoring = useRequestMonitoringSwitch();
  const { managerServiceBase } = usePanelFeatureAvailability();
  const apiBase = useAuthStore((state) => state.apiBase);
  const authManagementKey = useAuthStore((state) => state.managementKey);
  const authLogout = useAuthStore((state) => state.logout);
  const { showConfirmation, showNotification } = useNotificationStore();

  const logoutBlockedRef = useRef(logoutDisabled);
  logoutBlockedRef.current = logoutDisabled;

  const [activeTab, setActiveTab] = useState<SystemConfigTab>('monitoring');
  const [recoveryModalOpen, setRecoveryModalOpen] = useState(false);
  const [rebindOpen, setRebindOpen] = useState(false);
  const [externalUsageReloadToken, setExternalUsageReloadToken] = useState(0);
  const [usageBlocker, setUsageBlocker] = useState<ExternalBlocker | null>(null);
  const [copiedPath, setCopiedPath] = useState(false);

  const effectiveKey = authManagementKey || credential || '';
  const managerEditable = Boolean(managerServiceBase && effectiveKey);
  const managerSwrScopeKey = useMemo(
    () => buildSwrScopeKey([apiBase, managerServiceBase, effectiveKey]),
    [apiBase, effectiveKey, managerServiceBase]
  );
  const initialConfigSnapshot = managerEditable
    ? readSwrSnapshot<ManagerConfigResponse>(managerSwrScopeKey, MANAGER_CONFIG_SWR_QUERY_KEY)
    : null;
  const initialMaintenanceSnapshot = managerEditable
    ? readSwrSnapshot<UsageMaintenanceStatus>(
        managerSwrScopeKey,
        MAINTENANCE_STATUS_SWR_QUERY_KEY
      )
    : null;
  const initialConfigFields = initialConfigSnapshot
    ? parseManagerConfigFields(initialConfigSnapshot.data)
    : null;

  // Manager config (connection + collector + retention)
  const [configLoaded, setConfigLoaded] = useState(() => Boolean(initialConfigSnapshot));
  const [configLoading, setConfigLoading] = useState(
    () => managerEditable && !initialConfigSnapshot
  );
  const [savedBaseline, setSavedBaseline] = useState<{
    collectorMode: string;
    pollIntervalMs: string;
    batchSize: string;
    queryLimit: string;
    queue: string;
    popSide: string;
    tlsSkipVerify: boolean;
    retentionEnabled: boolean;
    retentionDays: string;
  } | null>(() =>
    initialConfigFields
      ? {
          collectorMode: initialConfigFields.collectorMode,
          pollIntervalMs: initialConfigFields.pollIntervalMs,
          batchSize: initialConfigFields.batchSize,
          queryLimit: initialConfigFields.queryLimit,
          queue: initialConfigFields.queue,
          popSide: initialConfigFields.popSide,
          tlsSkipVerify: initialConfigFields.tlsSkipVerify,
          retentionEnabled: initialConfigFields.retentionEnabled,
          retentionDays: initialConfigFields.retentionDays,
        }
      : null
  );
  const [configSource, setConfigSource] = useState<'env' | 'db' | ''>(
    () => initialConfigFields?.configSource ?? ''
  );
  const [cpaBaseUrl, setCpaBaseUrl] = useState(() => initialConfigFields?.cpaBaseUrl ?? '');
  const [cpaKeyConfigured, setCpaKeyConfigured] = useState(
    () => initialConfigFields?.cpaKeyConfigured ?? false
  );
  const [collectorMode, setCollectorMode] = useState(
    () => initialConfigFields?.collectorMode ?? 'auto'
  );
  const [pollIntervalMs, setPollIntervalMs] = useState(
    () => initialConfigFields?.pollIntervalMs ?? '500'
  );
  const [batchSize, setBatchSize] = useState(() => initialConfigFields?.batchSize ?? '100');
  const [queryLimit, setQueryLimit] = useState(() => initialConfigFields?.queryLimit ?? '50000');
  const [queue, setQueue] = useState(() => initialConfigFields?.queue ?? 'usage');
  const [popSide, setPopSide] = useState(() => initialConfigFields?.popSide ?? 'right');
  const [tlsSkipVerify, setTlsSkipVerify] = useState(
    () => initialConfigFields?.tlsSkipVerify ?? false
  );
  const [collectorSaving, setCollectorSaving] = useState(false);
  const [collectorMessage, setCollectorMessage] = useState<{
    tone: 'ok' | 'warn';
    text: string;
  } | null>(null);

  const [retentionEnabled, setRetentionEnabled] = useState(
    () => initialConfigFields?.retentionEnabled ?? false
  );
  const [retentionDays, setRetentionDays] = useState(
    () => initialConfigFields?.retentionDays ?? '30'
  );
  const [retentionEnvLocked, setRetentionEnvLocked] = useState(
    () => initialConfigFields?.retentionEnvLocked ?? false
  );
  const [retentionEnabledEnvLocked, setRetentionEnabledEnvLocked] = useState(
    () => initialConfigFields?.retentionEnabledEnvLocked ?? false
  );
  const [retentionDaysEnvLocked, setRetentionDaysEnvLocked] = useState(
    () => initialConfigFields?.retentionDaysEnvLocked ?? false
  );
  const [retentionSaving, setRetentionSaving] = useState(false);
  const [retentionMessage, setRetentionMessage] = useState<{
    tone: 'ok' | 'warn';
    text: string;
  } | null>(null);

  // Archive maintenance & runs
  const [maintenanceStatus, setMaintenanceStatus] = useState<UsageMaintenanceStatus | null>(
    () => initialMaintenanceSnapshot?.data ?? null
  );
  const [maintenanceLoading, setMaintenanceLoading] = useState(
    () => managerEditable && !initialMaintenanceSnapshot
  );
  const [reloading, setReloading] = useState(false);
  const reloadingRef = useRef(false);
  const docsLanguage = i18n.resolvedLanguage?.startsWith('zh') ? '' : 'en/';
  const showExternalUsage =
    strategy === 'connect_external' && Boolean(client && credential && onUnauthorized);
  const showQueueAndTlsFields =
    collectorMode === 'auto' || collectorMode === 'resp' || collectorMode === 'subscribe';
  const showPopSideField = collectorMode === 'auto' || collectorMode === 'resp';
  const retentionEnabledDisabled = retentionEnvLocked || retentionEnabledEnvLocked;
  const retentionDaysDisabled = retentionEnvLocked || retentionDaysEnvLocked;
  const retentionSaveLocked =
    retentionEnvLocked || (retentionEnabledEnvLocked && retentionDaysEnvLocked);
  const retentionAnyEnvLocked =
    retentionEnvLocked || retentionEnabledEnvLocked || retentionDaysEnvLocked;

  const handleUsageAuthError = useCallback(
    (error: unknown): boolean => {
      if (!isUsageServiceAuthError(error)) return false;
      onUnauthorized?.();
      return true;
    },
    [onUnauthorized]
  );

  const applyManagerResponse = useCallback(
    (res: ManagerConfigResponse, scope: 'all' | 'collector' | 'retention' = 'all') => {
      const parsed = parseManagerConfigFields(res);
      setConfigLoaded(true);
      setConfigSource(parsed.configSource);
      setCpaBaseUrl(parsed.cpaBaseUrl);
      setCpaKeyConfigured(parsed.cpaKeyConfigured);
      const updateCollector = (scope === 'all' || scope === 'collector') && parsed.hasCollector;
      if (updateCollector) {
        setCollectorMode(parsed.collectorMode);
        setPollIntervalMs(parsed.pollIntervalMs);
        setBatchSize(parsed.batchSize);
        setQueryLimit(parsed.queryLimit);
        setQueue(parsed.queue);
        setPopSide(parsed.popSide);
        setTlsSkipVerify(parsed.tlsSkipVerify);
      }
      const updateRetention = (scope === 'all' || scope === 'retention') && parsed.hasRetention;
      if (updateRetention) {
        setRetentionEnabled(parsed.retentionEnabled);
        setRetentionDays(parsed.retentionDays);
        setRetentionEnvLocked(parsed.retentionEnvLocked);
        setRetentionEnabledEnvLocked(parsed.retentionEnabledEnvLocked);
        setRetentionDaysEnvLocked(parsed.retentionDaysEnvLocked);
      }
      setSavedBaseline((prev) => ({
        collectorMode: updateCollector
          ? parsed.collectorMode
          : (prev?.collectorMode ?? parsed.collectorMode),
        pollIntervalMs: updateCollector
          ? parsed.pollIntervalMs
          : (prev?.pollIntervalMs ?? parsed.pollIntervalMs),
        batchSize: updateCollector ? parsed.batchSize : (prev?.batchSize ?? parsed.batchSize),
        queryLimit: updateCollector ? parsed.queryLimit : (prev?.queryLimit ?? parsed.queryLimit),
        queue: updateCollector ? parsed.queue : (prev?.queue ?? parsed.queue),
        popSide: updateCollector ? parsed.popSide : (prev?.popSide ?? parsed.popSide),
        tlsSkipVerify: updateCollector
          ? parsed.tlsSkipVerify
          : (prev?.tlsSkipVerify ?? parsed.tlsSkipVerify),
        retentionEnabled: updateRetention
          ? parsed.retentionEnabled
          : (prev?.retentionEnabled ?? parsed.retentionEnabled),
        retentionDays: updateRetention
          ? parsed.retentionDays
          : (prev?.retentionDays ?? parsed.retentionDays),
      }));
    },
    []
  );
  const mountedRef = useRef(true);
  const managerConfigSeqRef = useRef(0);
  const maintenanceSeqRef = useRef(0);
  const configLoadedRef = useRef(configLoaded);
  configLoadedRef.current = configLoaded;
  const maintenanceStatusRef = useRef(maintenanceStatus);
  maintenanceStatusRef.current = maintenanceStatus;
  const copyTimerRef = useRef<number | null>(null);
  const onDirtyChangeRef = useRef(onDirtyChange);
  onDirtyChangeRef.current = onDirtyChange;
  const managerSwrScopeKeyRef = useRef(managerSwrScopeKey);
  const scopeIdentity = `${managerEditable ? '1' : '0'}:${managerSwrScopeKey}`;
  const prevScopeIdentityRef = useRef(scopeIdentity);

  useLayoutEffect(() => {
    if (prevScopeIdentityRef.current === scopeIdentity) {
      return;
    }
    prevScopeIdentityRef.current = scopeIdentity;
    managerSwrScopeKeyRef.current = managerSwrScopeKey;
    managerConfigSeqRef.current += 1;
    maintenanceSeqRef.current += 1;
    setCollectorSaving(false);
    setRetentionSaving(false);
    setCollectorMessage(null);
    setRetentionMessage(null);
    if (!managerEditable) {
      setConfigLoaded(false);
      setConfigLoading(false);
      setSavedBaseline(null);
      setConfigSource('');
      setCpaBaseUrl('');
      setCpaKeyConfigured(false);
      setCollectorMode('auto');
      setPollIntervalMs('500');
      setBatchSize('100');
      setQueryLimit('50000');
      setQueue('usage');
      setPopSide('right');
      setTlsSkipVerify(false);
      setRetentionEnabled(false);
      setRetentionDays('30');
      setRetentionEnvLocked(false);
      setRetentionEnabledEnvLocked(false);
      setRetentionDaysEnvLocked(false);
      setMaintenanceStatus(null);
      setMaintenanceLoading(false);
      return;
    }
    const nextConfig = readSwrSnapshot<ManagerConfigResponse>(
      managerSwrScopeKey,
      MANAGER_CONFIG_SWR_QUERY_KEY
    );
    if (nextConfig) {
      applyManagerResponse(nextConfig.data, 'all');
      setConfigLoading(false);
    } else {
      setConfigLoaded(false);
      setConfigLoading(true);
      setSavedBaseline(null);
      setConfigSource('');
      setCpaBaseUrl('');
      setCpaKeyConfigured(false);
      setCollectorMode('auto');
      setPollIntervalMs('500');
      setBatchSize('100');
      setQueryLimit('50000');
      setQueue('usage');
      setPopSide('right');
      setTlsSkipVerify(false);
      setRetentionEnabled(false);
      setRetentionDays('30');
      setRetentionEnvLocked(false);
      setRetentionEnabledEnvLocked(false);
      setRetentionDaysEnvLocked(false);
    }
    const nextMaintenance = readSwrSnapshot<UsageMaintenanceStatus>(
      managerSwrScopeKey,
      MAINTENANCE_STATUS_SWR_QUERY_KEY
    );
    if (nextMaintenance) {
      setMaintenanceStatus(nextMaintenance.data);
      setMaintenanceLoading(false);
    } else {
      setMaintenanceStatus(null);
      setMaintenanceLoading(true);
    }
  }, [applyManagerResponse, managerEditable, managerSwrScopeKey, scopeIdentity]);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      if (copyTimerRef.current !== null) {
        if (typeof window !== 'undefined' && typeof window.clearTimeout === 'function') {
          window.clearTimeout(copyTimerRef.current);
        } else {
          globalThis.clearTimeout(copyTimerRef.current);
        }
        copyTimerRef.current = null;
      }
    };
  }, []);

  const collectorDirty =
    configLoaded &&
    savedBaseline !== null &&
    (collectorMode !== savedBaseline.collectorMode ||
      pollIntervalMs !== savedBaseline.pollIntervalMs ||
      batchSize !== savedBaseline.batchSize ||
      queryLimit !== savedBaseline.queryLimit ||
      queue !== savedBaseline.queue ||
      popSide !== savedBaseline.popSide ||
      tlsSkipVerify !== savedBaseline.tlsSkipVerify);
  const retentionDirty =
    configLoaded &&
    savedBaseline !== null &&
    (retentionEnabled !== savedBaseline.retentionEnabled ||
      retentionDays !== savedBaseline.retentionDays);
  const localDirty = collectorDirty || retentionDirty;

  useEffect(() => {
    onDirtyChangeRef.current?.(localDirty);
  }, [localDirty]);

  useEffect(() => () => onDirtyChangeRef.current?.(false), []);

  const loadManagerConfig = useCallback(async () => {
    if (!managerServiceBase || !effectiveKey) return;
    const seq = ++managerConfigSeqRef.current;
    const requestScopeKey = managerSwrScopeKey;
    const cached = readSwrSnapshot<ManagerConfigResponse>(
      requestScopeKey,
      MANAGER_CONFIG_SWR_QUERY_KEY
    );
    if (!cached && !configLoadedRef.current) {
      setConfigLoading(true);
    }
    const swrWriteToken = captureSwrWriteToken(requestScopeKey, MANAGER_CONFIG_SWR_QUERY_KEY);
    try {
      const res = await trackSwrActivity(
        usageServiceApi.getManagerConfig(managerServiceBase, effectiveKey)
      );
      if (
        mountedRef.current &&
        managerConfigSeqRef.current === seq &&
        managerSwrScopeKeyRef.current === requestScopeKey
      ) {
        writeSwrSnapshot(requestScopeKey, MANAGER_CONFIG_SWR_QUERY_KEY, res, swrWriteToken);
        applyManagerResponse(res, 'all');
        setConfigLoading(false);
      }
    } catch (error) {
      if (
        mountedRef.current &&
        managerConfigSeqRef.current === seq &&
        managerSwrScopeKeyRef.current === requestScopeKey
      ) {
        setConfigLoading(false);
        if (handleUsageAuthError(error)) {
          invalidateSwr('system-manager-config', requestScopeKey);
        }
      }
    }
  }, [
    applyManagerResponse,
    effectiveKey,
    handleUsageAuthError,
    managerServiceBase,
    managerSwrScopeKey,
  ]);

  const refreshArchiveData = useCallback(async () => {
    if (!managerServiceBase || !effectiveKey) return;
    const seq = ++maintenanceSeqRef.current;
    const requestScopeKey = managerSwrScopeKey;
    const cached = readSwrSnapshot<UsageMaintenanceStatus>(
      requestScopeKey,
      MAINTENANCE_STATUS_SWR_QUERY_KEY
    );
    if (!cached && !maintenanceStatusRef.current) {
      setMaintenanceLoading(true);
    }
    const swrWriteToken = captureSwrWriteToken(requestScopeKey, MAINTENANCE_STATUS_SWR_QUERY_KEY);
    try {
      const maint = await trackSwrActivity(
        usageServiceApi.getMaintenanceStatus(managerServiceBase, effectiveKey)
      );
      if (
        !mountedRef.current ||
        maintenanceSeqRef.current !== seq ||
        managerSwrScopeKeyRef.current !== requestScopeKey
      ) {
        return;
      }
      writeSwrSnapshot(requestScopeKey, MAINTENANCE_STATUS_SWR_QUERY_KEY, maint, swrWriteToken);
      setMaintenanceStatus(maint);
      setMaintenanceLoading(false);
    } catch (error) {
      if (
        !mountedRef.current ||
        maintenanceSeqRef.current !== seq ||
        managerSwrScopeKeyRef.current !== requestScopeKey
      ) {
        return;
      }
      setMaintenanceLoading(false);
      if (handleUsageAuthError(error)) {
        invalidateSwr('system-maintenance-status', requestScopeKey);
        return;
      }
      // Optional panel refresh; leave silent if endpoint unavailable on older builds
    }
  }, [effectiveKey, handleUsageAuthError, managerServiceBase, managerSwrScopeKey]);

  useEffect(() => {
    void loadManagerConfig();
    void refreshArchiveData();
    return () => {
      managerConfigSeqRef.current += 1;
      maintenanceSeqRef.current += 1;
    };
  }, [loadManagerConfig, refreshArchiveData]);
  const isBusy = reloading || collectorSaving || retentionSaving || requestMonitoring.saving;

  const handleReload = useCallback(async () => {
    if (
      reloadingRef.current ||
      collectorSaving ||
      retentionSaving ||
      requestMonitoring.saving
    ) {
      return;
    }
    if (showExternalUsage) {
      setExternalUsageReloadToken((token) => token + 1);
    }
    if (!managerServiceBase || !effectiveKey) {
      return;
    }
    reloadingRef.current = true;
    setReloading(true);
    setCollectorMessage(null);
    setRetentionMessage(null);
    invalidateSwr('system-manager-config', managerSwrScopeKey);
    invalidateSwr('system-maintenance-status', managerSwrScopeKey);
    try {
      await Promise.all([loadManagerConfig(), refreshArchiveData()]);
    } finally {
      reloadingRef.current = false;
      if (mountedRef.current) {
        setReloading(false);
      }
    }
  }, [
    collectorSaving,
    effectiveKey,
    loadManagerConfig,
    managerServiceBase,
    managerSwrScopeKey,
    refreshArchiveData,
    requestMonitoring.saving,
    retentionSaving,
    showExternalUsage,
  ]);

  useHeaderRefresh(handleReload, !isBusy);

  const handleResetCollector = useCallback(() => {
    if (!savedBaseline) return;
    setCollectorMode(savedBaseline.collectorMode);
    setPollIntervalMs(savedBaseline.pollIntervalMs);
    setBatchSize(savedBaseline.batchSize);
    setQueryLimit(savedBaseline.queryLimit);
    setQueue(savedBaseline.queue);
    setPopSide(savedBaseline.popSide);
    setTlsSkipVerify(savedBaseline.tlsSkipVerify);
    setCollectorMessage(null);
  }, [savedBaseline]);

  const handleResetRetention = useCallback(() => {
    if (!savedBaseline) return;
    if (!retentionEnabledDisabled) {
      setRetentionEnabled(savedBaseline.retentionEnabled);
    }
    if (!retentionDaysDisabled) {
      setRetentionDays(savedBaseline.retentionDays);
    }
    setRetentionMessage(null);
  }, [retentionDaysDisabled, retentionEnabledDisabled, savedBaseline]);

  const handleCopyEntryPath = async () => {
    const origin = typeof window !== 'undefined' ? window.location.origin : '';
    const copied = await copyToClipboard(`${origin}${basePath}`);
    if (!copied || !mountedRef.current) return;
    setCopiedPath(true);
    if (copyTimerRef.current !== null) {
      if (typeof window !== 'undefined' && typeof window.clearTimeout === 'function') {
        window.clearTimeout(copyTimerRef.current);
      } else {
        globalThis.clearTimeout(copyTimerRef.current);
      }
    }
    const schedule =
      typeof window !== 'undefined' && typeof window.setTimeout === 'function'
        ? window.setTimeout.bind(window)
        : globalThis.setTimeout.bind(globalThis);
    copyTimerRef.current = Number(
      schedule(() => {
        copyTimerRef.current = null;
        if (mountedRef.current) setCopiedPath(false);
      }, 1800)
    );
  };
  const handleSaveCollector = async () => {
    if (!managerServiceBase || !effectiveKey || collectorSaving) return;
    const parseIntInput = (raw: string) => {
      const trimmed = raw.trim();
      return trimmed === '' ? NaN : Number(trimmed);
    };
    const poll = parseIntInput(pollIntervalMs);
    const batch = parseIntInput(batchSize);
    const limit = parseIntInput(queryLimit);
    if (
      !Number.isInteger(poll) ||
      poll < 10 ||
      poll > 60000 ||
      !Number.isInteger(batch) ||
      batch < 1 ||
      batch > 5000 ||
      !Number.isInteger(limit) ||
      limit < 1 ||
      limit > 100000
    ) {
      setCollectorMessage({ tone: 'warn', text: c('collectorSaveFailed') });
      return;
    }
    const trimmedQueue = queue.trim();
    if (showQueueAndTlsFields && !trimmedQueue) {
      setCollectorMessage({ tone: 'warn', text: c('collectorQueueRequired') });
      return;
    }
    const requestScopeKey = managerSwrScopeKey;
    setCollectorSaving(true);
    setCollectorMessage(null);
    managerConfigSeqRef.current += 1;
    try {
      const res = await usageServiceApi.patchSettings(
        managerServiceBase,
        {
          collector: {
            collectorMode,
            pollIntervalMs: poll,
            batchSize: batch,
            queryLimit: limit,
            ...(showQueueAndTlsFields
              ? {
                  queue: trimmedQueue,
                  ...(showPopSideField ? { popSide } : {}),
                  tlsSkipVerify,
                }
              : {}),
          },
        },
        effectiveKey
      );
      if (!mountedRef.current || managerSwrScopeKeyRef.current !== requestScopeKey) return;
      managerConfigSeqRef.current += 1;
      invalidateSwr('system-manager-config', requestScopeKey);
      writeSwrSnapshot(requestScopeKey, MANAGER_CONFIG_SWR_QUERY_KEY, res);
      applyManagerResponse(res, 'collector');
      setCollectorMessage({ tone: 'ok', text: c('collectorSaved') });
    } catch (error) {
      if (!mountedRef.current || managerSwrScopeKeyRef.current !== requestScopeKey) return;
      if (handleUsageAuthError(error)) return;
      const code = getUsageServiceErrorCode(error);
      setCollectorMessage({
        tone: 'warn',
        text: code
          ? t(`usage_service_errors.${code}`, { defaultValue: c('collectorSaveFailed') })
          : c('collectorSaveFailed'),
      });
    } finally {
      if (mountedRef.current && managerSwrScopeKeyRef.current === requestScopeKey) {
        setCollectorSaving(false);
      }
    }
  };

  const handleSaveRetention = async () => {
    if (!managerServiceBase || !effectiveKey || retentionSaving || retentionSaveLocked) return;
    const retentionPatch: Partial<
      Omit<ManagerRetentionConfig, 'envLocked' | 'enabledEnvLocked' | 'retentionDaysEnvLocked'>
    > = {};
    if (!retentionEnabledDisabled) {
      retentionPatch.enabled = retentionEnabled;
    }
    if (!retentionDaysDisabled) {
      const trimmedDays = retentionDays.trim();
      const days = trimmedDays === '' ? NaN : Number(trimmedDays);
      if (!Number.isInteger(days) || days < 1 || days > 3650) {
        setRetentionMessage({ tone: 'warn', text: c('retentionDaysInvalid') });
        return;
      }
      retentionPatch.retentionDays = days;
    }
    if (Object.keys(retentionPatch).length === 0) return;
    const requestScopeKey = managerSwrScopeKey;
    setRetentionSaving(true);
    setRetentionMessage(null);
    managerConfigSeqRef.current += 1;
    try {
      const res = await usageServiceApi.patchSettings(
        managerServiceBase,
        {
          retention: retentionPatch,
        },
        effectiveKey
      );
      if (!mountedRef.current || managerSwrScopeKeyRef.current !== requestScopeKey) return;
      managerConfigSeqRef.current += 1;
      invalidateSwr('system-manager-config', requestScopeKey);
      writeSwrSnapshot(requestScopeKey, MANAGER_CONFIG_SWR_QUERY_KEY, res);
      applyManagerResponse(res, 'retention');
      setRetentionMessage({ tone: 'ok', text: c('retentionSaved') });
    } catch (error) {
      if (!mountedRef.current || managerSwrScopeKeyRef.current !== requestScopeKey) return;
      if (handleUsageAuthError(error)) return;
      const code = getUsageServiceErrorCode(error);
      setRetentionMessage({
        tone: 'warn',
        text: code
          ? t(`usage_service_errors.${code}`, { defaultValue: c('retentionSaveFailed') })
          : c('retentionSaveFailed'),
      });
    } finally {
      if (mountedRef.current && managerSwrScopeKeyRef.current === requestScopeKey) {
        setRetentionSaving(false);
      }
    }
  };

  const handleClearLoginStorage = () => {
    if (logoutDisabled) return;
    showConfirmation({
      title: t('system_info.clear_login_title', { defaultValue: 'Clear Login Storage' }),
      message:
        t('system_info.clear_login_confirm') +
        (hasUnsavedChanges || localDirty ? '\n' + c('leaveHelp') : ''),
      variant: 'danger',
      confirmText: t('common.confirm'),
      onConfirm: () => {
        if (logoutBlockedRef.current) return;
        authLogout();
        if (typeof localStorage === 'undefined') return;
        const keysToRemove = [
          STORAGE_KEY_AUTH,
          STORAGE_KEY_QUOTA_CACHE,
          'isLoggedIn',
          'apiBase',
          'apiUrl',
          'managementKey',
        ];
        keysToRemove.forEach((key) => localStorage.removeItem(key));
        showNotification(t('notification.login_storage_cleared'), 'success');
      },
    });
  };

  const strategyLabel =
    strategy === 'connect_external'
      ? c('strategyExternal')
      : strategy === 'adopt_existing'
        ? c('strategyAdopt')
        : strategy === 'upgrade_existing'
          ? c('strategyUpgrade')
          : strategy === 'fresh_managed'
            ? c('strategyManaged')
            : 'CPAMP';

  const tabItems: SegmentedTabItem<SystemConfigTab>[] = [
    { id: 'monitoring', label: c('systemTabMonitoring') },
    { id: 'storage', label: c('systemTabInstanceAndStorage') },
  ];

  const collectorOptions = [
    { value: 'auto', label: c('collectorModeAuto') },
    { value: 'http', label: c('collectorModeHttp') },
    { value: 'subscribe', label: c('collectorModeSubscribe') },
    { value: 'resp', label: c('collectorModeResp') },
  ];
  const collectorModeHint =
    collectorMode === 'http'
      ? c('collectorModeHintHttp')
      : collectorMode === 'subscribe'
        ? c('collectorModeHintSubscribe')
        : collectorMode === 'resp'
          ? c('collectorModeHintResp')
          : c('collectorModeHintAuto');

  const popSideOptions = [
    { value: 'right', label: c('collectorPopRight') },
    { value: 'left', label: c('collectorPopLeft') },
  ];

  const collectorEnvLocked = configSource === 'env';
  const collectorInputsDisabled =
    !managerEditable || !configLoaded || collectorEnvLocked || collectorSaving;

  return (
    <div className="fresh-system-workspace" data-testid="fresh-system-workspace">
      <PageControlBar
        leading={
          <SegmentedTabs
            items={tabItems}
            activeTab={activeTab}
            ariaLabel={c('systemTabsLabel')}
            onChange={setActiveTab}
            idBase="system-config-tabs"
          />
        }
        actions={
          <>
            <span className="badge" data-testid="system-strategy-badge">
              {strategyLabel}
            </span>
            <Button
              variant="secondary"
              size="sm"
              onClick={() => void handleReload()}
              loading={reloading}
              disabled={isBusy}
              data-testid="system-reload-btn"
            >
              <IconRefreshCw size={15} />
              {c('reload')}
            </Button>
          </>
        }
      />

      <div
        role="tabpanel"
        id="system-config-tabs-panel-monitoring"
        aria-labelledby="system-config-tabs-monitoring"
        hidden={activeTab !== 'monitoring'}
        className="system-tab-panel"
      >
        <div className="stack">
          {usageBlocker && (
            <FreshExternalBlocker
              floating
              state={usageBlocker}
              onRebind={showExternalUsage ? () => setRebindOpen(true) : undefined}
              onReload={() => setExternalUsageReloadToken((token) => token + 1)}
              onDismiss={() => setUsageBlocker(null)}
            />
          )}
          <section className="card" data-testid="system-request-monitoring-card">
            <div className="system-switch-header">
              <div>
                <h2>{c('requestMonitoring')}</h2>
                <p className="muted">{c('requestMonitoringHelp')}</p>
              </div>
              <div className="system-switch-controls" data-testid="system-request-monitoring-switch">
                <span
                  className={
                    requestMonitoring.saving
                      ? 'badge'
                      : requestMonitoring.enabled
                        ? 'badge badge-emerald'
                        : 'badge'
                  }
                  data-testid="system-request-monitoring-state"
                >
                  {requestMonitoring.saving
                    ? c('requestMonitoringSaving')
                    : requestMonitoring.enabled
                      ? c('requestMonitoringOn')
                      : c('requestMonitoringOff')}
                </span>
                {requestMonitoring.writable ? (
                  <ToggleSwitch
                    checked={requestMonitoring.enabled}
                    disabled={!requestMonitoring.loaded || requestMonitoring.saving}
                    ariaLabel={c('requestMonitoring')}
                    onChange={(next) => {
                      void requestMonitoring.setEnabled(next).then(() => {
                        invalidateSwr('system-manager-config', managerSwrScopeKey);
                        if (showExternalUsage && mountedRef.current) {
                          setExternalUsageReloadToken((token) => token + 1);
                        }
                      });
                    }}
                  />
                ) : (
                  <span className="muted system-inline-note">
                    {c('requestMonitoringUnavailable')}
                  </span>
                )}
              </div>
            </div>
            {requestMonitoring.failed ? (
              <div className="notice warn" data-testid="system-request-monitoring-error">
                {c('requestMonitoringFailed')}
              </div>
            ) : null}

            {showExternalUsage && client && credential && onUnauthorized ? (
              <FreshExternalUsage
                embedded={true}
                reloadToken={externalUsageReloadToken}
                client={client}
                credential={credential}
                onUnauthorized={onUnauthorized}
                onBlocker={(code) => {
                  setUsageBlocker(code ? blockerOf(code) : null);
                }}
              />
            ) : null}

            {managerEditable && configLoaded ? (
              <div className="system-collector-subpanel" data-testid="system-collector-settings">
                <div className="system-subpanel-head">
                  <div>
                    <h3>{c('collectorParamsTitle')}</h3>
                    <p className="muted">{c('collectorParamsHelp')}</p>
                  </div>
                  {collectorEnvLocked ? (
                    <span className="badge badge-amber">{c('retentionEnvLocked')}</span>
                  ) : null}
                </div>

                {collectorEnvLocked ? (
                  <div className="notice warn">{c('collectorEnvLocked')}</div>
                ) : null}

                <div className="system-collector-grid">
                  <div className="system-select-field">
                    <span className="system-field-label">{c('collectorModeLabel')}</span>
                    <Select
                      value={collectorMode}
                      options={collectorOptions}
                      onChange={setCollectorMode}
                      disabled={collectorInputsDisabled}
                      ariaLabel={c('collectorModeLabel')}
                    />
                  </div>
                  <Input
                    label={c('collectorPollInterval')}
                    type="number"
                    min="10"
                    max="60000"
                    value={pollIntervalMs}
                    onChange={(event) => setPollIntervalMs(event.target.value)}
                    disabled={collectorInputsDisabled}
                  />
                  <Input
                    label={c('collectorBatchSize')}
                    type="number"
                    min="1"
                    max="5000"
                    value={batchSize}
                    onChange={(event) => setBatchSize(event.target.value)}
                    disabled={collectorInputsDisabled}
                  />
                  <Input
                    label={c('collectorQueryLimit')}
                    type="number"
                    min="1"
                    max="100000"
                    value={queryLimit}
                    onChange={(event) => setQueryLimit(event.target.value)}
                    disabled={collectorInputsDisabled}
                  />
                </div>

                <p className="system-collector-mode-hint" data-testid="system-collector-mode-hint">
                  {collectorModeHint}
                </p>

                {showQueueAndTlsFields ? (
                  <div className="system-resp-subcard" data-testid="system-collector-resp-fields">
                    <div className="system-form-grid">
                      <Input
                        label={c('collectorQueueLabel')}
                        placeholder="usage"
                        value={queue}
                        onChange={(event) => setQueue(event.target.value)}
                        disabled={collectorInputsDisabled}
                      />
                      {showPopSideField ? (
                        <div className="system-select-field">
                          <span className="system-field-label">{c('collectorPopSideLabel')}</span>
                          <Select
                            value={popSide}
                            options={popSideOptions}
                            onChange={setPopSide}
                            disabled={collectorInputsDisabled}
                            ariaLabel={c('collectorPopSideLabel')}
                          />
                        </div>
                      ) : null}
                    </div>
                    <ToggleSwitch
                      checked={tlsSkipVerify}
                      disabled={collectorInputsDisabled}
                      ariaLabel={c('collectorTlsSkipVerify')}
                      label={c('collectorTlsSkipVerify')}
                      onChange={setTlsSkipVerify}
                    />
                  </div>
                ) : null}

                <SectionActionFooter
                  status={
                    collectorMessage ? (
                      <span
                        className={
                          collectorMessage.tone === 'warn'
                            ? 'system-feedback warn'
                            : 'system-feedback ok'
                        }
                        role="status"
                      >
                        {collectorMessage.text}
                      </span>
                    ) : collectorDirty ? (
                      c('dirty')
                    ) : (
                      c('noDrafts')
                    )
                  }
                >
                  <Button
                    variant="secondary"
                    size="sm"
                    onClick={handleResetCollector}
                    disabled={!collectorDirty || collectorInputsDisabled}
                    data-testid="system-collector-reset-btn"
                  >
                    {c('discard')}
                  </Button>
                  <Button
                    variant="primary"
                    size="sm"
                    onClick={() => void handleSaveCollector()}
                    loading={collectorSaving}
                    disabled={collectorInputsDisabled || !collectorDirty}
                    data-testid="system-collector-save-btn"
                  >
                    {collectorSaving ? c('collectorSaving') : c('collectorSave')}
                  </Button>
                </SectionActionFooter>

              </div>
            ) : managerEditable && configLoading ? (
              <div className="system-collector-subpanel" data-testid="system-collector-skeleton">
                <ConfigSectionSkeleton
                  sections={1}
                  rowsPerSection={7}
                  testId="system-collector-loading-skeleton"
                  label={t('common.loading')}
                />
              </div>
            ) : null}
          </section>

          <section className="card" data-testid="system-automation-card">
            <AccountProcessingPolicySection
              headerExtra={<span className="badge">{c('automationImmediateNote')}</span>}
            />
          </section>
        </div>
      </div>

      <div
        role="tabpanel"
        id="system-config-tabs-panel-storage"
        aria-labelledby="system-config-tabs-storage"
        hidden={activeTab !== 'storage'}
        className="system-tab-panel"
      >
        <div className="stack">
          <section className="card" data-testid="system-entry-card">
            <div className="card-head">
              <div>
                <h2>{c('connectionOverview')}</h2>
                <p className="muted">{c('entrySource')}</p>
              </div>
            </div>

            <div className="system-connection-grid">
              <div className="system-connection-item">
                <span className="system-connection-label">{c('consoleEntryLabel')}</span>
                <div className="system-connection-value-row">
                  <span className="path" data-testid="system-entry-path">
                    <code>{basePath}</code>
                  </span>
                  <Button
                    variant="secondary"
                    size="sm"
                    onClick={() => void handleCopyEntryPath()}
                    data-testid="system-copy-entry-btn"
                  >
                    {copiedPath ? c('copiedEntryPath') : c('copyEntryPath')}
                  </Button>
                </div>
              </div>

              <div className="system-connection-item">
                <span className="system-connection-label">{c('cpaUpstreamLabel')}</span>
                <div className="system-connection-value-row">
                  <code className="system-mono-value" data-testid="system-cpa-base-url">
                    {cpaBaseUrl || '—'}
                  </code>
                </div>
              </div>

              <div className="system-connection-item">
                <span className="system-connection-label">{c('credentialStatusLabel')}</span>
                <div className="system-connection-value-row">
                  <span
                    className={
                      cpaKeyConfigured ? 'badge badge-emerald' : 'badge'
                    }
                    data-testid="system-cpa-credential-state"
                  >
                    {configLoaded
                      ? cpaKeyConfigured
                        ? c('credentialConfigured')
                        : c('credentialMissing')
                      : '—'}
                  </span>
                </div>
              </div>
            </div>

            {strategy === 'connect_external' && client && credential && onUnauthorized ? (
              <div className="system-subblock" data-testid="system-external-rebind-card">
                <div className="system-subblock-head">
                  <div>
                    <h3>{c('externalConnectionTitle')}</h3>
                    <p className="muted">{c('externalConnectionHelp')}</p>
                  </div>
                  <Button
                    variant="secondary"
                    size="sm"
                    data-testid="system-rebind-btn"
                    onClick={() => setRebindOpen(true)}
                  >
                    {c('rebindAction')}
                  </Button>
                </div>
              </div>
            ) : null}
          </section>

          <section className="card" data-testid="system-retention-card">
            <div className="system-switch-header">
              <div>
                <h2>{c('retentionTitle')}</h2>
                <p className="muted">{c('retentionHelp')}</p>
              </div>
              <div className="system-switch-controls">
                {retentionAnyEnvLocked ? (
                  <span className="badge badge-amber">{c('retentionEnvLocked')}</span>
                ) : null}
                <ToggleSwitch
                  checked={retentionEnabled}
                  disabled={
                    !managerEditable || !configLoaded || retentionEnabledDisabled || retentionSaving
                  }
                  ariaLabel={c('retentionToggle')}
                  label={c('retentionToggle')}
                  onChange={setRetentionEnabled}
                />
              </div>
            </div>

            {retentionAnyEnvLocked ? (
              <div className="notice warn" data-testid="system-retention-env-lock-hint">
                {retentionSaveLocked
                  ? c('retentionAllEnvLockedHint')
                  : retentionEnabledDisabled
                    ? c('retentionEnabledEnvLockedHint')
                    : c('retentionDaysEnvLockedHint')}
              </div>
            ) : null}

            <div className="system-retention-field">
              <div className="system-retention-inline">
                <label htmlFor="system-retention-days-input" className="system-field-label">
                  {c('retentionDaysLabel')}
                </label>
                <div className="system-retention-days">
                  <Input
                    id="system-retention-days-input"
                    aria-label={c('retentionDaysLabel')}
                    type="number"
                    min="1"
                    max="3650"
                    value={retentionDays}
                    onChange={(event) => setRetentionDays(event.target.value)}
                    disabled={
                      !managerEditable || !configLoaded || retentionDaysDisabled || retentionSaving
                    }
                  />
                </div>
                <span className="system-inline-unit">{c('archiveDaysSuffix')}</span>
              </div>
            </div>

            <SectionActionFooter
              status={
                retentionMessage ? (
                  <span
                    className={
                      retentionMessage.tone === 'warn'
                        ? 'system-feedback warn'
                        : 'system-feedback ok'
                    }
                    role="status"
                  >
                    {retentionMessage.text}
                  </span>
                ) : retentionDirty ? (
                  c('dirty')
                ) : (
                  c('noDrafts')
                )
              }
            >
              <Button
                variant="secondary"
                size="sm"
                onClick={handleResetRetention}
                disabled={
                  !retentionDirty ||
                  !managerEditable ||
                  !configLoaded ||
                  retentionSaveLocked ||
                  retentionSaving
                }
                data-testid="system-retention-reset-btn"
              >
                {c('discard')}
              </Button>
              <Button
                variant="primary"
                size="sm"
                onClick={() => void handleSaveRetention()}
                loading={retentionSaving}
                disabled={
                  !retentionDirty ||
                  !managerEditable ||
                  !configLoaded ||
                  retentionSaveLocked ||
                  retentionSaving
                }
                data-testid="system-retention-save-btn"
              >
                {c('retentionSave')}
              </Button>
            </SectionActionFooter>
          </section>

          {managerEditable ? (
            <section className="card" data-testid="system-archive-cleanup-card">
              <div className="card-head">
                <div>
                  <h2>{c('archiveCleanupTitle')}</h2>
                  <p className="muted">{c('archiveWorkspaceSummaryHint')}</p>
                </div>
                <Link
                  to="/usage-maintenance"
                  className="btn btn-primary btn-sm"
                  data-testid="system-open-usage-maintenance-btn"
                >
                  {c('archiveOpenWorkspaceBtn')}
                </Link>
              </div>

              {maintenanceStatus ? (
                <div className="system-archive-stats">
                  <div className="system-stat-tile">
                    <span>{c('archiveRawEvents')}</span>
                    <strong>{maintenanceStatus.raw_event_count.toLocaleString()}</strong>
                  </div>
                  <div className="system-stat-tile">
                    <span>{c('archiveArchivedEvents')}</span>
                    <strong>{maintenanceStatus.raw_archived_event_count.toLocaleString()}</strong>
                  </div>
                  <div className="system-stat-tile">
                    <span>{c('archiveDeletedEvents')}</span>
                    <strong>{maintenanceStatus.raw_deleted_event_count.toLocaleString()}</strong>
                  </div>
                </div>
              ) : maintenanceLoading ? (
                <div
                  className="system-archive-stats"
                  role="status"
                  aria-label={t('common.loading')}
                  data-testid="system-archive-stats-skeleton"
                >
                  {[0, 1, 2].map((index) => (
                    <div key={index} className="system-stat-tile">
                      <Skeleton width="60%" height={12} radius="xs" row={index} />
                      <Skeleton width="45%" height={18} radius="xs" row={index} />
                    </div>
                  ))}
                </div>
              ) : null}

              {maintenanceStatus && !maintenanceStatus.readiness.archive_delete_enabled ? (
                <div className="notice warn">{c('archiveDeleteUnavailable')}</div>
              ) : null}
            </section>
          ) : null}

          <section className="card" data-testid="system-security-card">
            <div className="card-head">
              <div>
                <h2>{c('security')}</h2>
                <p className="muted">{c('securityHelp')}</p>
              </div>
            </div>

            <div className="system-security-grid">
              <div className="system-security-item">
                <div>
                  <h3>{c('session')}</h3>
                  <p className="muted">{c('noReset')}</p>
                </div>
                <button
                  type="button"
                  className="btn btn-secondary"
                  data-testid="view-offline-recovery-btn"
                  onClick={() => setRecoveryModalOpen(true)}
                >
                  {c('recovery')}
                </button>
              </div>

              <div className="system-security-item">
                <div>
                  <h3>{t('system_info.clear_login_title')}</h3>
                  <p className="muted">{t('system_info.clear_login_desc')}</p>
                </div>
                <Button
                  variant="danger"
                  size="sm"
                  onClick={handleClearLoginStorage}
                  disabled={logoutDisabled}
                  data-testid="system-clear-login-btn"
                >
                  {t('system_info.clear_login_button')}
                </Button>
              </div>
            </div>
          </section>
        </div>
      </div>

      {strategy === 'connect_external' && client && credential && onUnauthorized ? (
        <FreshRebindDialog
          open={rebindOpen}
          client={client}
          credential={credential}
          onClose={() => setRebindOpen(false)}
          onRebound={() => {
            setUsageBlocker(null);
            setExternalUsageReloadToken((token) => token + 1);
            invalidateSwr('system-manager-config', managerSwrScopeKey);
            void loadManagerConfig();
          }}
          onUnauthorized={onUnauthorized}
        />
      ) : null}

      <Modal
        open={recoveryModalOpen}
        title={c('recoveryTitle')}
        onClose={() => setRecoveryModalOpen(false)}
        footer={
          <button
            type="button"
            className="btn btn-primary"
            data-testid="close-recovery-btn"
            onClick={() => setRecoveryModalOpen(false)}
          >
            {c('understood')}
          </button>
        }
      >
        <div data-testid="recovery-modal">
          <ol className="recovery-steps">
            <li>{c('backup')}</li>
            <li>{c('stop')}</li>
            <li>
              {c('reset')} <code>cpamp reset-admin-key</code>
            </li>
            <li>{c('restart')}</li>
          </ol>
          <div className="notice warn">{c('recoveryWarning')}</div>
          <p>
            <a
              href={
                'https://cpamp-docs.seakee.dev/' +
                docsLanguage +
                'operations/reset-admin-key.html'
              }
              target="_blank"
              rel="noopener noreferrer"
            >
              {c('recoveryDocs')}
            </a>
          </p>
        </div>
      </Modal>
    </div>
  );
}
