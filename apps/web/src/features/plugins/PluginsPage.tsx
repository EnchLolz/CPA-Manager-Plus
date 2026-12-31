import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ChangeEvent,
  type MutableRefObject,
  type ReactNode,
} from 'react';
import { useTranslation } from 'react-i18next';
import { useNavigate, useSearchParams } from 'react-router-dom';
import { PageControlBar } from '@/components/common/PageControlBar';
import {
  DRAWER_WIDTH,
  DrawerActionFooter,
  DrawerBodyShell,
  DrawerEmptyBox,
  DrawerIdentityHeader,
  DrawerSectionCard,
  DrawerStatusPill,
  DrawerTabPanel,
  DrawerViewport,
  workspaceDrawerStyles,
} from '@/components/common/WorkspaceDrawer';
import { WorkspaceListPanel } from '@/components/common/WorkspaceListPanel';
import { Button } from '@/components/ui/Button';
import { Drawer } from '@/components/ui/Drawer';
import { DropdownMenu, type DropdownMenuItem } from '@/components/ui/DropdownMenu';
import { EmptyState } from '@/components/ui/EmptyState';
import { Input } from '@/components/ui/Input';
import { Select } from '@/components/ui/Select';
import { WorkspaceTableSkeleton } from '@/components/ui/Skeleton';
import { SegmentedTabs, type SegmentedTabItem } from '@/components/ui/SegmentedTabs';
import { ToggleSwitch } from '@/components/ui/ToggleSwitch';
import {
  IconEye,
  IconEyeOff,
  IconGithub,
  IconKey,
  IconMoreVertical,
  IconPlugin,
  IconPlus,
  IconRefreshCw,
  IconSearch,
  IconSettings,
  IconSlidersHorizontal,
  IconTrash2,
} from '@/components/ui/icons';
import { useHeaderRefresh } from '@/hooks/useHeaderRefresh';
import { pluginsApi, pluginStoreApi } from '@/services/api';
import type { ApiClientRequestScope } from '@/services/api/client';
import { useAuthStore, useConfigStore, useNotificationStore, usePluginCatalogStore } from '@/stores';
import {
  getPluginInstanceKey,
  resolveEffectivePluginOAuthEntryOwners,
  type EffectivePluginOAuthEntryOwner,
} from '@/stores/usePluginCatalogStore';
import { getErrorMessage, isRecord } from '@/utils/helpers';
import { decodePlainHtmlEntities } from '@/utils/plainHtmlEntities';
import { getPluginTitle, resolveOwnedPluginImageURL } from '@/utils/pluginAssets';
import type {
  PluginConfigField,
  PluginExtensionManifest,
  PluginListEntry,
  PluginListResponse,
  PluginStoreEntry,
  PluginStoreResponse,
} from '@/types';
import {
  buildRepositoryURL,
  isTrustedOfficialStorePlugin,
  notifyPluginResourcesChanged,
} from './pluginResources';
import {
  createLocalPluginDeleteSnapshot,
  createPluginOperationSnapshot,
  formatProvenanceReasonMessage,
  formatSnapshotValidationMessage,
  getPluginRepositoryDisplayPath,
  isTerminalCpaInstallRejection,
  resolvePluginInstallProvenance,
  resolveStoreSourceDisplayLabel,
  validateLocalPluginDeleteSnapshot,
  validatePluginOperationSnapshot,
  validatePostDeleteReinstallTarget,
  type PluginInstallProvenanceResolution,
  type PluginMutationLockState,
  type PluginOperationSnapshot,
} from './pluginStoreLogic';
import {
  isPluginPollingAbortError,
  pluginVersionMatches,
  waitForPluginState,
} from './pluginPolling';
import {
  arePluginFieldValuesEqual,
  buildPluginDisplay,
  canUseStringArrayEditor,
  formatPluginVersion,
  isLikelySecretFieldName,
  isStringArrayValue,
  toConfigFieldDisplayText,
  type PluginStatusTone,
} from './pluginDisplay';
import { PluginInstallGateModal } from './components/PluginInstallGateModal';
import { PluginReinstallConfirmModal } from './components/PluginReinstallConfirmModal';
import { PluginStorePage } from './PluginStorePage';
import {
  buildPluginConfigPatch,
  createPluginConfigDraft,
  type PluginConfigDraftState,
} from './pluginConfigDraft';
import styles from './PluginsPage.module.scss';

type PluginPageTab = 'installed' | 'store';
type PluginConfigDraft = PluginConfigDraftState;

const PLUGIN_ENABLE_REFRESH_DELAY_MS = 1600;

const resolvePluginPageTab = (value: string | null): PluginPageTab =>
  value === 'store' ? 'store' : 'installed';

const wait = (ms: number) =>
  new Promise<void>((resolve) => {
    window.setTimeout(resolve, ms);
  });

const hasStatus = (error: unknown, status: number) => isRecord(error) && error.status === status;

const hasRestartRequired = (error: unknown) =>
  isRecord(error) && isRecord(error.data) && error.data.restart_required === true;

const getErrorDetailCode = (error: unknown): string => {
  if (!isRecord(error) || !isRecord(error.details)) return '';
  const code = error.details.error;
  return typeof code === 'string' ? code.trim() : '';
};

const normalizeFieldType = (field: PluginConfigField) => field.type.trim().toLowerCase();

const isEditingPluginLive = (
  target: PluginListEntry,
  plugins: readonly PluginListEntry[] | undefined
): boolean => {
  if (!plugins) return false;
  const targetInstanceKey = getPluginInstanceKey(target);
  return plugins.some(
    (item) => item.id === target.id && getPluginInstanceKey(item) === targetInstanceKey
  );
};

function PluginLogo({ src }: { src: string }) {
  const [failedSrc, setFailedSrc] = useState<string | null>(null);
  const showImage = Boolean(src) && failedSrc !== src;

  return showImage ? (
    <img src={src} alt="" onError={() => setFailedSrc(src)} />
  ) : (
    <IconPlugin size={18} />
  );
}

const getStatusBadgeClassName = (tone: PluginStatusTone) => {
  if (tone === 'success') return styles.badgeOn;
  if (tone === 'warning') return styles.badgeWarn;
  return styles.badgeMuted;
};

const openExternalURL = (url: string) => {
  if (typeof window === 'undefined') return;
  window.open(url, '_blank', 'noreferrer');
};

export function PluginsPage() {
  const connectionScope = useAuthStore((state) =>
    JSON.stringify([state.apiBase, state.managementKey])
  );
  return <PluginsPageContent key={connectionScope} />;
}

function PluginsPageContent() {
  const { t } = useTranslation();
  const [searchParams, setSearchParams] = useSearchParams();
  const activeTab = resolvePluginPageTab(searchParams.get('tab'));
  const [installedMounted, setInstalledMounted] = useState(activeTab === 'installed');
  const [storeMounted, setStoreMounted] = useState(activeTab === 'store');
  const [storeSnapshot, setStoreSnapshot] = useState<PluginStoreResponse | null>(null);
  // One shared token-owned mutation lock across Installed and Store tabs for this
  // connection scope so destructive operations in one tab cannot overlap with writes
  // in the other, and a non-owner clearPluginData can never release the other tab's lock.
  const sharedMutationLockRef = useRef<PluginMutationLockState>({
    activeToken: null,
    nextToken: 0,
  });

  if (activeTab === 'installed' && !installedMounted) {
    setInstalledMounted(true);
  }
  if (activeTab === 'store' && !storeMounted) {
    setStoreMounted(true);
  }
  const tabs = useMemo<ReadonlyArray<SegmentedTabItem<PluginPageTab>>>(
    () => [
      { id: 'installed', label: t('plugin_management.tab_installed') },
      { id: 'store', label: t('plugin_management.tab_store') },
    ],
    [t]
  );

  const handleTabChange = useCallback(
    (tab: PluginPageTab) => {
      if (tab === 'installed') {
        setInstalledMounted(true);
      } else {
        setStoreMounted(true);
      }
      const next = new URLSearchParams(searchParams);
      if (tab === 'store') {
        next.set('tab', 'store');
      } else {
        next.delete('tab');
      }
      setSearchParams(next, { replace: true });
    },
    [searchParams, setSearchParams]
  );

  const tabsControl = (
    <SegmentedTabs
      items={tabs}
      activeTab={activeTab}
      onChange={handleTabChange}
      ariaLabel={t('plugin_management.tabs_aria_label')}
    />
  );

  return (
    <>
      {installedMounted ? (
        <div hidden={activeTab !== 'installed'}>
          <InstalledPluginsView
            active={activeTab === 'installed'}
            tabsControl={tabsControl}
            onOpenStore={() => handleTabChange('store')}
            storeSnapshot={storeSnapshot}
            onStoreSnapshotChange={setStoreSnapshot}
            sharedMutationLockRef={sharedMutationLockRef}
          />
        </div>
      ) : null}
      {storeMounted ? (
        <div hidden={activeTab !== 'store'}>
          <PluginStorePage
            active={activeTab === 'store'}
            tabsControl={tabsControl}
            onManageInstalled={() => handleTabChange('installed')}
            onStoreDataChange={setStoreSnapshot}
            sharedMutationLockRef={sharedMutationLockRef}
          />
        </div>
      ) : null}
    </>
  );
}

interface PendingReinstallTarget {
  plugin: PluginListEntry;
  entry: PluginStoreEntry;
  snapshot: PluginOperationSnapshot;
  sourceLabel: string;
}

function InstalledPluginsView({
  active = true,
  tabsControl,
  onOpenStore,
  storeSnapshot,
  onStoreSnapshotChange,
  sharedMutationLockRef,
}: {
  active?: boolean;
  tabsControl: ReactNode;
  onOpenStore: () => void;
  storeSnapshot: PluginStoreResponse | null;
  onStoreSnapshotChange: (snapshot: PluginStoreResponse | null) => void;
  sharedMutationLockRef: MutableRefObject<PluginMutationLockState>;
}) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const connectionStatus = useAuthStore((state) => state.connectionStatus);
  const apiBase = useAuthStore((state) => state.apiBase);
  const managementKey = useAuthStore((state) => state.managementKey);
  const supportsPlugin = useAuthStore((state) => state.supportsPlugin);
  const clearConfigCache = useConfigStore((state) => state.clearCache);
  const showNotification = useNotificationStore((state) => state.showNotification);
  const showConfirmation = useNotificationStore((state) => state.showConfirmation);
  const connected = connectionStatus === 'connected';
  const requestScope = useMemo<ApiClientRequestScope>(
    () => ({ apiBase, managementKey }),
    [apiBase, managementKey]
  );

  const catalogLoaded = usePluginCatalogStore((state) => state.loaded);
  const catalogLoading = usePluginCatalogStore((state) => state.loading);
  const catalogError = usePluginCatalogStore((state) => state.error);
  const catalogErrorStatus = usePluginCatalogStore((state) => state.errorStatus);
  const catalogPlugins = usePluginCatalogStore((state) => state.plugins);
  const catalogPluginsEnabled = usePluginCatalogStore((state) => state.pluginsEnabled);
  const catalogPluginsDir = usePluginCatalogStore((state) => state.pluginsDir);
  const manifestsByPluginId = usePluginCatalogStore((state) => state.manifestsByPluginId);
  const catalogRevision = usePluginCatalogStore((state) => state.catalogRevision ?? 0);
  const ensurePluginCatalogLoaded = usePluginCatalogStore((state) => state.ensureLoaded);
  const resetPluginCatalog = usePluginCatalogStore((state) => state.reset);
  const catalogRevisionRef = useRef(catalogRevision);
  catalogRevisionRef.current = catalogRevision;

  // Local override kept only for waitForPluginState responses until the shared
  // catalog advances to a newer revision.
  const [mutationSnapshot, setMutationSnapshot] = useState<{
    response: PluginListResponse;
    baseRevision: number;
  } | null>(null);
  const [filter, setFilter] = useState('');
  const [localError, setLocalError] = useState('');
  useEffect(() => {
    setMutationSnapshot((current) =>
      current && current.baseRevision !== catalogRevision ? null : current
    );
  }, [catalogRevision]);
  // navigating between tabs/pages never triggers redundant `/plugins` fetches.
  const data = useMemo<PluginListResponse | null>(() => {
    if (!connected || !supportsPlugin) return null;
    if (mutationSnapshot && mutationSnapshot.baseRevision === catalogRevision) {
      return mutationSnapshot.response;
    }
    if (!catalogLoaded) return null;
    return {
      pluginsEnabled: catalogPluginsEnabled,
      pluginsDir: catalogPluginsDir ?? '',
      plugins: catalogPlugins,
    };
  }, [
    catalogLoaded,
    catalogPlugins,
    catalogPluginsDir,
    catalogPluginsEnabled,
    catalogRevision,
    connected,
    mutationSnapshot,
    supportsPlugin,
  ]);
  const oauthEntryOwners = useMemo(
    () =>
      data?.pluginsEnabled
        ? resolveEffectivePluginOAuthEntryOwners(data.plugins)
        : new Map<string, EffectivePluginOAuthEntryOwner>(),
    [data]
  );
  const error = !connected
    ? t('notification.connection_required')
    : !supportsPlugin
      ? t('plugin_management.unsupported_backend')
      : localError ||
        (!catalogLoading && catalogError
          ? catalogErrorStatus === 404
            ? t('plugin_management.unsupported_backend')
            : catalogError
          : '');
  const loading =
    connected && supportsPlugin && !data && (catalogLoading || (!catalogLoaded && !error));
  const dataBusy = connected && supportsPlugin && catalogLoading && Boolean(data);
  const [editingPlugin, setEditingPlugin] = useState<PluginListEntry | null>(null);
  const [draft, setDraft] = useState<PluginConfigDraft | null>(null);
  const [initialDraft, setInitialDraft] = useState<PluginConfigDraft | null>(null);
  const [mutatingID, setMutatingID] = useState('');
  const [openingConfigID, setOpeningConfigID] = useState('');
  const [reinstallConfirm, setReinstallConfirm] = useState<PendingReinstallTarget | null>(null);
  const [reinstallGate, setReinstallGate] = useState<PendingReinstallTarget | null>(null);
  const [revealedSecrets, setRevealedSecrets] = useState<Set<string>>(() => new Set());
  const connectionScopeKey = `${apiBase}\u0000${managementKey}`;
  const connectionScopeKeyRef = useRef(connectionScopeKey);
  connectionScopeKeyRef.current = connectionScopeKey;
  const configRequestSeq = useRef(0);
  const pendingDiscardPromiseRef = useRef<Promise<boolean> | null>(null);
  const pollingAbortControllerRef = useRef<AbortController | null>(null);

  const abortActivePolling = useCallback(() => {
    pollingAbortControllerRef.current?.abort();
    pollingAbortControllerRef.current = null;
  }, []);

  const resetConfigDrawerState = useCallback(() => {
    configRequestSeq.current += 1;
    pendingDiscardPromiseRef.current = null;
    setOpeningConfigID('');
    setEditingPlugin(null);
    setInitialDraft(null);
    setDraft(null);
    setRevealedSecrets(new Set());
  }, []);

  const canOperate = connected && supportsPlugin && Boolean(data);
  const canOperateRef = useRef(canOperate);
  canOperateRef.current = canOperate;
  const operationEpochRef = useRef(0);
  // Captured actions stay invalid after access is revoked, even if access later recovers.
  const operationEpoch = operationEpochRef.current;
  const canContinueOperation = useCallback(
    () => canOperateRef.current && operationEpochRef.current === operationEpoch,
    [operationEpoch]
  );

  // Only the owning token may release the cross-tab lock; a non-owner clearPluginData
  // (e.g. a hidden-tab 403/404) never releases another tab's active write lock.
  const ownedMutationTokenRef = useRef<number | null>(null);
  const isMutationBusy = useCallback(
    () => sharedMutationLockRef.current.activeToken !== null,
    [sharedMutationLockRef]
  );
  const beginMutation = useCallback(
    (id: string): number | null => {
      const lock = sharedMutationLockRef.current;
      if (lock.activeToken !== null) return null;
      const token = lock.nextToken + 1;
      lock.nextToken = token;
      lock.activeToken = token;
      ownedMutationTokenRef.current = token;
      setMutatingID(id);
      return token;
    },
    [sharedMutationLockRef]
  );
  const endMutation = useCallback(
    (token: number) => {
      const lock = sharedMutationLockRef.current;
      if (lock.activeToken === token) {
        lock.activeToken = null;
      }
      if (ownedMutationTokenRef.current === token) {
        ownedMutationTokenRef.current = null;
        setMutatingID('');
      }
    },
    [sharedMutationLockRef]
  );

  const listRequestIdRef = useRef(0);
  const clearPluginData = useCallback(() => {
    canOperateRef.current = false;
    operationEpochRef.current += 1;
    listRequestIdRef.current += 1;
    abortActivePolling();
    // Release the cross-tab lock ONLY if this view owns the active token.
    const lock = sharedMutationLockRef.current;
    if (ownedMutationTokenRef.current !== null && lock.activeToken === ownedMutationTokenRef.current) {
      lock.activeToken = null;
    }
    ownedMutationTokenRef.current = null;
    setMutationSnapshot(null);
    setReinstallConfirm(null);
    setReinstallGate(null);
    onStoreSnapshotChange(null);
    resetConfigDrawerState();
    setMutatingID('');
  }, [abortActivePolling, onStoreSnapshotChange, resetConfigDrawerState, sharedMutationLockRef]);
  const accessRevoked =
    !connected ||
    !supportsPlugin ||
    catalogErrorStatus === 401 ||
    catalogErrorStatus === 403 ||
    catalogErrorStatus === 404;
  useLayoutEffect(() => {
    if (accessRevoked) clearPluginData();
  }, [accessRevoked, clearPluginData]);
  useEffect(() => {
    if (!editingPlugin) return;
    if (mutationSnapshot && mutationSnapshot.baseRevision === catalogRevision) {
      if (!isEditingPluginLive(editingPlugin, mutationSnapshot.response.plugins)) {
        resetConfigDrawerState();
      }
      return;
    }
    if (!catalogLoaded) return;
    if (!isEditingPluginLive(editingPlugin, data?.plugins)) {
      resetConfigDrawerState();
    }
  }, [
    catalogLoaded,
    catalogRevision,
    data?.plugins,
    editingPlugin,
    mutationSnapshot,
    resetConfigDrawerState,
  ]);
  useEffect(
    () => () => {
      canOperateRef.current = false;
      operationEpochRef.current += 1;
      listRequestIdRef.current += 1;
      abortActivePolling();
    },
    [abortActivePolling]
  );
  // Refreshing the installed list forces the shared plugin catalog to reload
  // (which also reloads validated extension manifests used by other views).
  const loadPlugins = useCallback(async () => {
    if (!connected) {
      clearPluginData();
      setLocalError(t('notification.connection_required'));
      return;
    }
    if (!supportsPlugin) {
      clearPluginData();
      setLocalError(t('plugin_management.unsupported_backend'));
      return;
    }

    abortActivePolling();
    setLocalError('');
    setMutationSnapshot(null);
    onStoreSnapshotChange(null);
    await ensurePluginCatalogLoaded({ force: true });
  }, [
    abortActivePolling,
    clearPluginData,
    connected,
    ensurePluginCatalogLoaded,
    onStoreSnapshotChange,
    supportsPlugin,
    t,
  ]);

  const loadPluginsAfterMutation = useCallback(
    async (
      waitForRegistration: boolean,
      pluginID?: string,
      predicate?: (plugin: PluginListEntry, response: PluginListResponse) => boolean
    ): Promise<{ timedOut: boolean; aborted?: boolean }> => {
      if (!canContinueOperation()) return { timedOut: false, aborted: true };
      if (waitForRegistration && pluginID && predicate) {
        abortActivePolling();
        const controller = new AbortController();
        pollingAbortControllerRef.current = controller;
        const requestId = ++listRequestIdRef.current;
        const prePollRevision =
          usePluginCatalogStore.getState().catalogRevision ?? catalogRevisionRef.current;
        try {
          const result = await waitForPluginState(
            pluginID,
            predicate,
            undefined,
            undefined,
            { signal: controller.signal, requestScope }
          );
          if (requestId !== listRequestIdRef.current || !canContinueOperation()) {
            return { timedOut: false, aborted: true };
          }
          setLocalError('');
          if (result.timedOut) {
            setMutationSnapshot(null);
            await ensurePluginCatalogLoaded({ force: true });
            if (requestId !== listRequestIdRef.current || !canContinueOperation()) {
              return { timedOut: true, aborted: true };
            }
            showNotification(
              t('plugin_management.state_refresh_timeout', {
                defaultValue:
                  'The update was sent, but the plugin status did not settle in time. Refreshing plugin list.',
              }),
              'warning'
            );
            return { timedOut: true };
          }
          const liveRevision =
            usePluginCatalogStore.getState().catalogRevision ?? catalogRevisionRef.current;
          if (liveRevision !== prePollRevision) {
            setMutationSnapshot(null);
            await ensurePluginCatalogLoaded({ force: true });
            if (requestId !== listRequestIdRef.current || !canContinueOperation()) {
              return { timedOut: false, aborted: true };
            }
            return { timedOut: false };
          }
          await ensurePluginCatalogLoaded({ force: true, listResponse: result.response });
          if (requestId !== listRequestIdRef.current || !canContinueOperation()) {
            return { timedOut: false, aborted: true };
          }
          const nextRevision =
            usePluginCatalogStore.getState().catalogRevision ?? catalogRevisionRef.current;
          if (nextRevision === prePollRevision) {
            setMutationSnapshot({ response: result.response, baseRevision: prePollRevision });
          } else {
            setMutationSnapshot(null);
          }
          return { timedOut: false };
        } catch (err: unknown) {
          if (isPluginPollingAbortError(err)) {
            return { timedOut: false, aborted: true };
          }
          if (
            requestId === listRequestIdRef.current &&
            [401, 403, 404].some((status) => hasStatus(err, status))
          ) {
            clearPluginData();
            resetPluginCatalog();
            setLocalError(
              hasStatus(err, 404)
                ? t('plugin_management.unsupported_backend')
                : getErrorMessage(err, t('plugin_management.load_failed'))
            );
          }
          throw err;
        } finally {
          if (pollingAbortControllerRef.current === controller) {
            pollingAbortControllerRef.current = null;
          }
        }
      }
      if (waitForRegistration) {
        await wait(PLUGIN_ENABLE_REFRESH_DELAY_MS);
      }
      if (!canContinueOperation()) return { timedOut: false, aborted: true };
      await loadPlugins();
      return { timedOut: false };
    },
    [
      abortActivePolling,
      canContinueOperation,
      clearPluginData,
      ensurePluginCatalogLoaded,
      loadPlugins,
      requestScope,
      resetPluginCatalog,
      showNotification,
      t,
    ]
  );

  useHeaderRefresh(loadPlugins, active && connected && supportsPlugin);

  useEffect(() => {
    if (!connected || !supportsPlugin) return;
    void ensurePluginCatalogLoaded();
  }, [connected, ensurePluginCatalogLoaded, supportsPlugin]);

  const pluginStats = useMemo(() => {
    const plugins = data?.plugins ?? [];
    return {
      installed: plugins.length,
      effective: plugins.filter((plugin) => plugin.effectiveEnabled).length,
    };
  }, [data?.plugins]);

  const visiblePlugins = useMemo(() => {
    const query = filter.trim().toLowerCase();
    const plugins = data?.plugins ?? [];
    if (!query) return plugins;

    return plugins.filter((plugin) => {
      const haystack = [
        plugin.id,
        plugin.path,
        plugin.metadata?.name,
        plugin.metadata?.author,
        plugin.metadata?.version,
        plugin.metadata?.githubRepository,
        ...plugin.menus.map((menu) => `${menu.menu} ${menu.path} ${menu.description}`),
      ]
        .filter(Boolean)
        .join(' ')
        .toLowerCase();
      return haystack.includes(query);
    });
  }, [data?.plugins, filter]);

  const resolvePluginLogo = useCallback(
    (pluginId: string, value: string) => resolveOwnedPluginImageURL(pluginId, value, apiBase),
    [apiBase]
  );

  const openConfigDrawer = async (plugin: PluginListEntry) => {
    if (!canContinueOperation() || openingConfigID || mutatingID) return;

    const requestSeq = configRequestSeq.current + 1;
    configRequestSeq.current = requestSeq;
    setOpeningConfigID(plugin.id);
    setEditingPlugin(plugin);
    setInitialDraft(null);
    setDraft(null);
    setRevealedSecrets(new Set());

    try {
      const currentConfig = await pluginsApi.getConfig(plugin.id, requestScope);
      if (configRequestSeq.current !== requestSeq || !canContinueOperation()) return;

      const storeState = usePluginCatalogStore.getState();
      const liveRevision = storeState.catalogRevision ?? catalogRevisionRef.current;
      const livePlugins =
        mutationSnapshot && mutationSnapshot.baseRevision === liveRevision
          ? mutationSnapshot.response.plugins
          : storeState.status !== 'revoked' && storeState.loaded
            ? storeState.plugins
            : undefined;
      if (!isEditingPluginLive(plugin, livePlugins)) {
        resetConfigDrawerState();
        return;
      }

      const nextDraft = createPluginConfigDraft(plugin.configFields, currentConfig, plugin.enabled);
      setInitialDraft(nextDraft);
      setDraft(nextDraft);
    } catch (err: unknown) {
      if (configRequestSeq.current !== requestSeq || !canContinueOperation()) return;

      resetConfigDrawerState();
      showNotification(
        hasStatus(err, 404)
          ? t('plugin_management.config_not_found')
          : `${t('plugin_management.config_load_failed')}: ${getErrorMessage(
              err,
              t('plugin_management.config_load_failed')
            )}`,
        'error'
      );
    } finally {
      if (configRequestSeq.current === requestSeq) {
        setOpeningConfigID('');
      }
    }
  };

  const closeConfigDrawer = useCallback(() => {
    if (mutatingID || openingConfigID) return;
    resetConfigDrawerState();
  }, [mutatingID, openingConfigID, resetConfigDrawerState]);
  const updateDraft = (updater: (current: PluginConfigDraft) => PluginConfigDraft) => {
    setDraft((current) => (current ? updater(current) : current));
  };

  const syncTouchedKey = (
    touched: ReadonlySet<string>,
    key: string,
    dirty: boolean
  ): Set<string> => {
    const next = new Set(touched);
    if (dirty) {
      next.add(key);
    } else {
      next.delete(key);
    }
    return next;
  };

  const handleTogglePlugin = async (plugin: PluginListEntry, enabled: boolean) => {
    if (!canContinueOperation()) return;
    const mutationToken = beginMutation(plugin.id);
    if (mutationToken === null) return;
    try {
      await pluginsApi.updateEnabled(plugin.id, enabled, requestScope);
      if (!canContinueOperation()) return;
      clearConfigCache('plugins');
      const syncResult = await loadPluginsAfterMutation(
        true,
        plugin.id,
        (item) => item.enabled === enabled
      );
      if (syncResult.aborted || !canContinueOperation()) return;
      onStoreSnapshotChange(null);
      notifyPluginResourcesChanged();
      if (!syncResult.timedOut) {
        showNotification(t('plugin_management.toggle_success'), 'success');
      }
    } catch (err: unknown) {
      if (!canContinueOperation()) return;
      showNotification(
        `${t('plugin_management.toggle_failed')}: ${getErrorMessage(
          err,
          t('plugin_management.toggle_failed')
        )}`,
        'error'
      );
    } finally {
      endMutation(mutationToken);
    }
  };

  const handleDeletePlugin = (plugin: PluginListEntry) => {
    if (!canContinueOperation() || openingConfigID || mutatingID || isMutationBusy())
      return;
    const displayName = decodePlainHtmlEntities(getPluginTitle(plugin));
    const localSnapshot = createLocalPluginDeleteSnapshot(connectionScopeKeyRef.current, plugin);
    showConfirmation({
      title: t('plugin_management.delete_confirm_title'),
      message: t('plugin_management.delete_confirm_message', {
        name: displayName,
        id: plugin.id,
      }),
      confirmText: t('plugin_management.delete_plugin'),
      cancelText: t('common.cancel'),
      variant: 'danger',
      onConfirm: async () => {
        if (!canContinueOperation()) return;
        const mutationToken = beginMutation(plugin.id);
        if (mutationToken === null) return;
        try {
          // Re-verify the confirmed local slot before ID-only DELETE without
          // depending on any plugin store source availability.
          const freshPlugins = await pluginsApi.list(requestScope);
          if (!canContinueOperation()) return;
          const localCheck = validateLocalPluginDeleteSnapshot(
            localSnapshot,
            freshPlugins,
            connectionScopeKeyRef.current
          );
          if (!localCheck.valid) {
            void loadPluginsAfterMutation(false).catch(() => undefined);
            showNotification(formatSnapshotValidationMessage(localCheck.reason, t), 'warning');
            return;
          }

          const result = await pluginsApi.deletePlugin(plugin.id, requestScope);
          if (!canContinueOperation()) return;
          clearConfigCache('plugins');
          onStoreSnapshotChange(null);
          if (editingPlugin?.id === plugin.id) {
            resetConfigDrawerState();
          }
          await loadPluginsAfterMutation(false);
          if (!canContinueOperation()) return;
          notifyPluginResourcesChanged();
          showNotification(
            result.restartRequired
              ? t('plugin_management.delete_restart_required')
              : t('plugin_management.delete_success'),
            result.restartRequired ? 'warning' : 'success'
          );
        } catch (err: unknown) {
          if (!canContinueOperation()) return;
          void loadPluginsAfterMutation(false).catch(() => undefined);
          showNotification(
            hasStatus(err, 409) && hasRestartRequired(err)
              ? t('plugin_management.delete_restart_required')
              : `${t('plugin_management.delete_failed')}: ${getErrorMessage(
                  err,
                  t('plugin_management.delete_failed')
                )}`,
            hasStatus(err, 409) && hasRestartRequired(err) ? 'warning' : 'error'
          );
        } finally {
          endMutation(mutationToken);
        }
      },
    });
  };

  const provenanceByPluginId = useMemo(() => {
    if (!storeSnapshot || !data?.plugins) {
      return null;
    }
    const map = new Map<string, PluginInstallProvenanceResolution>();
    for (const plugin of data.plugins) {
      map.set(
        plugin.id,
        resolvePluginInstallProvenance({
          pluginId: plugin.id,
          installedPlugin: plugin,
          storeEntries: storeSnapshot.plugins,
          sources: storeSnapshot.sources,
          sourceErrors: storeSnapshot.sourceErrors,
        })
      );
    }
    return map;
  }, [data?.plugins, storeSnapshot]);

  const executeReinstallPlugin = useCallback(
    async (target: PendingReinstallTarget) => {
      if (!canContinueOperation()) return;
      const { plugin, snapshot, sourceLabel } = target;
      const displayName = decodePlainHtmlEntities(getPluginTitle(plugin));
      const mutationKey = `${plugin.id}:reinstall`;
      const mutationToken = beginMutation(mutationKey);
      if (mutationToken === null) return;
      let stage: 'preflight' | 'deleting' | 'post_delete_verify' | 'installing' | 'reconciling' =
        'preflight';
      try {
        // Re-verify live plugin + store provenance right before deletion so any
        // drift after confirmation invalidates the action with zero writes.
        const [freshPlugins, freshStore] = await Promise.all([
          pluginsApi.list(requestScope),
          pluginStoreApi.list(requestScope),
        ]);
        if (!canContinueOperation()) return;
        onStoreSnapshotChange(freshStore);
        const preflight = validatePluginOperationSnapshot(
          snapshot,
          freshPlugins,
          freshStore,
          connectionScopeKeyRef.current
        );
        if (!preflight.valid) {
          showNotification(formatSnapshotValidationMessage(preflight.reason, t), 'warning');
          return;
        }

        stage = 'deleting';
        const deleteResult = await pluginsApi.deletePlugin(plugin.id, requestScope);
        if (!canContinueOperation()) return;
        clearConfigCache('plugins');
        if (editingPlugin?.id === plugin.id) {
          resetConfigDrawerState();
        }
        if (deleteResult.restartRequired) {
          await loadPluginsAfterMutation(false);
          if (!canContinueOperation()) return;
          notifyPluginResourcesChanged();
          showNotification(t('plugin_management.reinstall_delete_restart_required'), 'warning');
          return;
        }

        // Post-delete verification: confirm the local slot is clean and the
        // exact pre-confirmed source/target still matches (never re-select by ID).
        stage = 'post_delete_verify';
        const [postDeletePlugins, postDeleteStore] = await Promise.all([
          pluginsApi.list(requestScope),
          pluginStoreApi.list(requestScope),
        ]);
        if (!canContinueOperation()) return;
        onStoreSnapshotChange(postDeleteStore);
        const postDeleteCheck = validatePostDeleteReinstallTarget(
          snapshot,
          postDeletePlugins,
          postDeleteStore,
          connectionScopeKeyRef.current
        );
        if (!postDeleteCheck.valid) {
          await loadPluginsAfterMutation(false);
          if (!canContinueOperation()) return;
          notifyPluginResourcesChanged();
          showNotification(
            postDeleteCheck.reason === 'delete_incomplete'
              ? t('plugin_store.reinstall_post_delete_incomplete', {
                  name: displayName,
                  id: plugin.id,
                })
              : t('plugin_store.reinstall_post_delete_target_unavailable', {
                  name: displayName,
                  id: plugin.id,
                  source: sourceLabel,
                }),
            'warning'
          );
          return;
        }

        stage = 'installing';
        const installResult = await pluginStoreApi.install(snapshot.pluginId, {
          sourceId: snapshot.sourceId,
          version: snapshot.targetVersion,
          requestScope,
        });
        if (!canContinueOperation()) return;
        clearConfigCache('plugins');
        stage = 'reconciling';
        if (installResult.restartRequired) {
          await loadPluginsAfterMutation(false);
          if (!canContinueOperation()) return;
          notifyPluginResourcesChanged();
          showNotification(t('plugin_management.reinstall_restart_required'), 'warning');
          return;
        }

        const syncResult = await loadPluginsAfterMutation(
          true,
          plugin.id,
          (item) =>
            (item.registered || item.configured || item.enabled) &&
            (!snapshot.targetVersion ||
              !item.metadata?.version?.trim() ||
              pluginVersionMatches(item.metadata.version, snapshot.targetVersion))
        );
        if (syncResult.aborted || !canContinueOperation()) return;
        notifyPluginResourcesChanged();
        if (!syncResult.timedOut) {
          showNotification(t('plugin_management.reinstall_success'), 'success');
        }
      } catch (err: unknown) {
        if (!canContinueOperation()) return;
        if (stage === 'reconciling') {
          notifyPluginResourcesChanged();
          showNotification(
            t('plugin_store.reinstall_install_sent_sync_failed', {
              name: displayName,
              id: plugin.id,
              source: sourceLabel,
              reason: getErrorMessage(err, t('plugin_management.load_failed')),
            }),
            'warning'
          );
          throw err;
        }
        if (stage === 'post_delete_verify') {
          void loadPluginsAfterMutation(false).catch(() => undefined);
          notifyPluginResourcesChanged();
          showNotification(
            t('plugin_store.reinstall_post_delete_verify_failed', {
              name: displayName,
              id: plugin.id,
              source: sourceLabel,
              reason: getErrorMessage(err, t('plugin_management.load_failed')),
            }),
            'warning'
          );
          throw err;
        }
        if (stage === 'installing') {
          notifyPluginResourcesChanged();
          if (hasRestartRequired(err)) {
            void loadPluginsAfterMutation(false).catch(() => undefined);
            showNotification(t('plugin_store.install_restart_before_retry_notice'), 'warning');
            throw err;
          }
          // Reconcile actual local state before advising manual reinstall: CPA may have
          // written the binary before failing config save, or the response may have dropped.
          const reason = getErrorMessage(err, t('plugin_management.reinstall_failed'));
          const isTerminalHttpRejection = isTerminalCpaInstallRejection(err);
          let reconciledOutcome: 'absent' | 'present' | 'unknown' = 'unknown';
          try {
            const observed = await pluginsApi.list(requestScope);
            if (!canContinueOperation()) return;
            const remaining = observed.plugins.find(
              (item) =>
                item.id === plugin.id &&
                (item.configured || item.registered || Boolean(item.path.trim()))
            );
            reconciledOutcome = remaining
              ? 'present'
              : isTerminalHttpRejection
                ? 'absent'
                : 'unknown';
          } catch {
            if (!canContinueOperation()) return;
            reconciledOutcome = 'unknown';
          }
          void loadPluginsAfterMutation(false).catch(() => undefined);
          if (reconciledOutcome === 'present') {
            showNotification(
              t('plugin_store.reinstall_install_partial_check_state', {
                name: displayName,
                id: plugin.id,
                source: sourceLabel,
                reason,
              }),
              'warning'
            );
          } else if (reconciledOutcome === 'unknown') {
            showNotification(
              t('plugin_store.reinstall_install_outcome_unknown', {
                name: displayName,
                id: plugin.id,
                source: sourceLabel,
                reason,
              }),
              'warning'
            );
          } else {
            showNotification(
              t('plugin_store.reinstall_deleted_install_failed', {
                name: displayName,
                id: plugin.id,
                source: sourceLabel,
                reason,
              }),
              'error'
            );
          }
          throw err;
        }
        if (stage === 'deleting') {
          void loadPluginsAfterMutation(false).catch(() => undefined);
          notifyPluginResourcesChanged();
          showNotification(
            hasRestartRequired(err)
              ? t('plugin_management.reinstall_delete_restart_required')
              : t('plugin_store.reinstall_delete_failed_check_state', {
                  name: displayName,
                  id: plugin.id,
                  reason: getErrorMessage(err, t('plugin_management.reinstall_failed')),
                }),
            hasRestartRequired(err) ? 'warning' : 'error'
          );
          throw err;
        }
        const sourceRequired = getErrorDetailCode(err) === 'plugin_store_source_required';
        showNotification(
          sourceRequired
            ? t('plugin_management.reinstall_source_required')
            : hasRestartRequired(err)
              ? t('plugin_management.reinstall_delete_restart_required')
              : `${t('plugin_management.reinstall_failed')}: ${getErrorMessage(
                  err,
                  t('plugin_management.reinstall_failed')
                )}`,
          sourceRequired || hasRestartRequired(err) ? 'warning' : 'error'
        );
        throw err;
      } finally {
        endMutation(mutationToken);
      }
    },
    [
      beginMutation,
      canContinueOperation,
      clearConfigCache,
      editingPlugin?.id,
      endMutation,
      loadPluginsAfterMutation,
      onStoreSnapshotChange,
      requestScope,
      resetConfigDrawerState,
      showNotification,
      t,
    ]
  );

  const handleReinstallPlugin = async (plugin: PluginListEntry) => {
    if (!canContinueOperation() || openingConfigID || mutatingID || isMutationBusy())
      return;

    // CPA cannot preserve `enabled = false` across install/reinstall; stop early
    // before touching store sources or prompting for deletion.
    if (!plugin.enabled) {
      showNotification(t('plugin_store.provenance_disabled_cannot_preserve'), 'warning');
      return;
    }

    let store = storeSnapshot;
    if (!store) {
      const lookupToken = beginMutation(`${plugin.id}:reinstall-lookup`);
      if (lookupToken === null) return;
      try {
        store = await pluginStoreApi.list(requestScope);
        if (!canContinueOperation()) return;
        onStoreSnapshotChange(store);
      } catch (err: unknown) {
        if (!canContinueOperation()) return;
        showNotification(
          `${t('plugin_management.reinstall_failed')}: ${getErrorMessage(
            err,
            t('plugin_management.reinstall_failed')
          )}`,
          'error'
        );
        return;
      } finally {
        endMutation(lookupToken);
      }
    }

    const resolution = resolvePluginInstallProvenance({
      pluginId: plugin.id,
      installedPlugin: plugin,
      storeEntries: store.plugins,
      sources: store.sources,
      sourceErrors: store.sourceErrors,
    });

    if (
      resolution.status !== 'matched' ||
      !resolution.selectedEntry ||
      !resolution.allowedActions.reinstall
    ) {
      showNotification(
        formatProvenanceReasonMessage(resolution, t, {
          action: 'reinstall',
          sources: store.sources,
          sourceErrors: store.sourceErrors,
        }),
        'warning'
      );
      return;
    }

    const entry = resolution.selectedEntry;
    const sourceLabel = resolveStoreSourceDisplayLabel(entry, t, store.sources);
    const snapshot = createPluginOperationSnapshot({
      action: 'reinstall',
      scopeKey: connectionScopeKeyRef.current,
      entry,
      installedPlugin: plugin,
      targetVersion: entry.version.trim(),
      pinTargetVersion: true,
      provenanceStatus: 'matched',
    });

    setReinstallConfirm({
      plugin,
      entry,
      snapshot,
      sourceLabel,
    });
  };

  const handleReinstallConfirmClose = useCallback(() => {
    if (mutatingID) return;
    setReinstallConfirm(null);
  }, [mutatingID]);

  const handleReinstallConfirmProceed = useCallback(async () => {
    if (!canContinueOperation() || !reinstallConfirm || mutatingID || isMutationBusy())
      return;
    const target = reinstallConfirm;
    if (!isTrustedOfficialStorePlugin(target.entry)) {
      setReinstallConfirm(null);
      setReinstallGate(target);
      return;
    }
    try {
      await executeReinstallPlugin(target);
    } catch {
      // executeReinstallPlugin already surfaces its notification.
    } finally {
      if (canContinueOperation()) {
        setReinstallConfirm(null);
      }
    }
  }, [canContinueOperation, executeReinstallPlugin, isMutationBusy, mutatingID, reinstallConfirm]);

  const handleReinstallGateClose = useCallback(() => {
    if (mutatingID) return;
    setReinstallGate(null);
  }, [mutatingID]);

  const handleReinstallGateConfirm = useCallback(async () => {
    if (!canContinueOperation() || !reinstallGate || mutatingID || isMutationBusy())
      return;
    const target = reinstallGate;
    setReinstallGate(null);
    try {
      await executeReinstallPlugin(target);
    } catch {
      // executeReinstallPlugin already surfaces its notification.
    }
  }, [canContinueOperation, executeReinstallPlugin, isMutationBusy, mutatingID, reinstallGate]);

  const handleSaveConfig = async () => {
    if (!canContinueOperation() || !editingPlugin || !draft || openingConfigID || mutatingID)
      return;
    const storeState = usePluginCatalogStore.getState();
    const liveRevision = storeState.catalogRevision ?? catalogRevisionRef.current;
    const livePlugins =
      mutationSnapshot && mutationSnapshot.baseRevision === liveRevision
        ? mutationSnapshot.response.plugins
        : storeState.status !== 'revoked' && storeState.loaded
          ? storeState.plugins
          : undefined;
    if (!isEditingPluginLive(editingPlugin, livePlugins)) {
      resetConfigDrawerState();
      return;
    }

    const { patch, errors } = buildPluginConfigPatch(draft, editingPlugin.configFields, t);

    if (Object.keys(errors).length > 0) {
      setDraft({ ...draft, errors });
      showNotification(t('plugin_management.validation_failed'), 'warning');
      return;
    }

    const mutationToken = beginMutation(editingPlugin.id);
    if (mutationToken === null) return;
    try {
      await pluginsApi.patchConfig(editingPlugin.id, patch, requestScope);
      if (!canContinueOperation()) return;
      clearConfigCache('plugins');
      const syncResult = await loadPluginsAfterMutation(
        patch.enabled === true && editingPlugin.enabled !== true,
        editingPlugin.id,
        (item) => item.enabled === true
      );
      if (syncResult.aborted || !canContinueOperation()) return;
      if (patch.enabled !== undefined) {
        onStoreSnapshotChange(null);
      }
      notifyPluginResourcesChanged();
      resetConfigDrawerState();
      if (!syncResult.timedOut) {
        showNotification(t('plugin_management.save_success'), 'success');
      }
    } catch (err: unknown) {
      if (!canContinueOperation()) return;
      showNotification(
        `${t('plugin_management.save_failed')}: ${getErrorMessage(
          err,
          t('plugin_management.save_failed')
        )}`,
        'error'
      );
    } finally {
      endMutation(mutationToken);
    }
  };

  const handleFieldTextChange =
    (field: PluginConfigField) =>
    (event: ChangeEvent<HTMLInputElement | HTMLTextAreaElement>) => {
      const value = event.target.value;
      updateDraft((current) => ({
        ...current,
        values: { ...current.values, [field.name]: value },
        touched: syncTouchedKey(
          current.touched,
          field.name,
          initialDraft
            ? !arePluginFieldValuesEqual(field, value, initialDraft.values[field.name])
            : true
        ),
        errors: { ...current.errors, [field.name]: '' },
      }));
    };
  const handleFieldBooleanChange = (fieldName: string, value: boolean) => {
    updateDraft((current) => ({
      ...current,
      values: { ...current.values, [fieldName]: value },
      touched: syncTouchedKey(
        current.touched,
        fieldName,
        initialDraft ? value !== initialDraft.values[fieldName] : true
      ),
      errors: { ...current.errors, [fieldName]: '' },
    }));
  };

  const handlePriorityChange = (event: ChangeEvent<HTMLInputElement>) => {
    const value = event.target.value;
    updateDraft((current) => ({
      ...current,
      priority: value,
      touched: syncTouchedKey(
        current.touched,
        'priority',
        initialDraft ? value !== initialDraft.priority : true
      ),
      errors: { ...current.errors, priority: '' },
    }));
  };

  const renderFieldEditor = (field: PluginConfigField) => {
    if (!draft) return null;
    const fieldType = normalizeFieldType(field);
    const value = draft.values[field.name];
    const textValue = typeof value === 'string' ? value : '';
    const errorText = draft.errors[field.name];
    const descriptionText = toConfigFieldDisplayText(field.description);
    const revealKey = `${editingPlugin ? getPluginInstanceKey(editingPlugin) : ''}:${field.name}`;
    const secretField = fieldType === 'string' && isLikelySecretFieldName(field.name);
    const secretRevealed = revealedSecrets.has(revealKey);

    if (fieldType === 'boolean') {
      return (
        <div key={field.name} className={styles.fieldRow}>
          <div className={styles.fieldText}>
            <div className={styles.fieldLabel}>{field.name}</div>
            {descriptionText ? (
              <div className={styles.fieldDescription}>{descriptionText}</div>
            ) : null}
          </div>
          <ToggleSwitch
            size="sm"
            checked={value === true}
            onChange={(nextValue) => handleFieldBooleanChange(field.name, nextValue)}
            ariaLabel={field.name}
          />
        </div>
      );
    }

    if (fieldType === 'enum' && field.enumValues.length > 0) {
      return (
        <div key={field.name} className={styles.formField}>
          <label htmlFor={`plugin-field-${field.name}`}>{field.name}</label>
          <Select
            id={`plugin-field-${field.name}`}
            value={textValue}
            options={field.enumValues.map((item) => ({ value: item, label: item }))}
            onChange={(nextValue) =>
              updateDraft((current) => ({
                ...current,
                values: { ...current.values, [field.name]: nextValue },
                touched: syncTouchedKey(
                  current.touched,
                  field.name,
                  initialDraft ? nextValue !== initialDraft.values[field.name] : true
                ),
                errors: { ...current.errors, [field.name]: '' },
              }))
            }
            placeholder={t('plugin_management.select_placeholder')}
          />
          {descriptionText ? <div className={styles.fieldHint}>{descriptionText}</div> : null}
          {errorText ? <div className={styles.fieldError}>{errorText}</div> : null}
        </div>
      );
    }

    if (fieldType === 'array') {
      // M4: anchor string-array editor eligibility to initial/default values and
      // compare dirty state semantically so clearing or restoring arrays is safe.
      const initialValue = initialDraft?.values[field.name];
      const initialTextValue = typeof initialValue === 'string' ? initialValue : undefined;
      const useStringEditor = canUseStringArrayEditor(
        textValue,
        field.defaultValue,
        initialTextValue
      );
      if (useStringEditor) {
        let items: string[] = [];
        try {
          const parsed = textValue.trim() ? JSON.parse(textValue) : field.defaultValue;
          if (isStringArrayValue(parsed)) items = parsed;
          else if (Array.isArray(field.defaultValue)) items = [];
        } catch {
          items = [];
        }
        const writeItems = (next: string[]) => {
          const nextText = JSON.stringify(next);
          updateDraft((current) => ({
            ...current,
            values: { ...current.values, [field.name]: nextText },
            touched: syncTouchedKey(
              current.touched,
              field.name,
              initialDraft
                ? !arePluginFieldValuesEqual(field, nextText, initialDraft.values[field.name])
                : true
            ),
            errors: { ...current.errors, [field.name]: '' },
          }));
        };
        return (
          <div key={field.name} className={styles.formField}>
            <label>{field.name}</label>
            <div className={styles.arrayEditor}>
              {items.map((item, index) => (
                <div key={`${field.name}-${index}`} className={styles.arrayItemRow}>
                  <input
                    type="text"
                    className={styles.arrayInput}
                    value={item}
                    placeholder={t('plugin_management.array_item_placeholder')}
                    aria-label={`${field.name} ${index + 1}`}
                    spellCheck={false}
                    onChange={(event) => {
                      const next = items.slice();
                      next[index] = event.target.value;
                      writeItems(next);
                    }}
                  />
                  <Button
                    variant="secondary"
                    size="sm"
                    className={styles.iconButton}
                    aria-label={t('plugin_management.remove_array_item')}
                    title={t('plugin_management.remove_array_item')}
                    onClick={() => {
                      const next = items.slice();
                      next.splice(index, 1);
                      writeItems(next);
                    }}
                  >
                    <IconTrash2 size={14} />
                  </Button>
                </div>
              ))}
              <div>
                <Button
                  variant="secondary"
                  size="sm"
                  onClick={() => writeItems([...items, ''])}
                >
                  <IconPlus size={14} />
                  {t('plugin_management.add_array_item')}
                </Button>
              </div>
            </div>
            {descriptionText ? <div className={styles.fieldHint}>{descriptionText}</div> : null}
            {errorText ? <div className={styles.fieldError}>{errorText}</div> : null}
          </div>
        );
      }
      return (
        <div key={field.name} className={styles.formField}>
          <label htmlFor={`plugin-field-${field.name}`}>{field.name}</label>
          <textarea
            id={`plugin-field-${field.name}`}
            className={styles.textarea}
            value={textValue}
            onChange={handleFieldTextChange(field)}
            placeholder="[]"
            spellCheck={false}
          />
          {descriptionText ? <div className={styles.fieldHint}>{descriptionText}</div> : null}
          {errorText ? <div className={styles.fieldError}>{errorText}</div> : null}
        </div>
      );
    }

    if (fieldType === 'object') {
      return (
        <div key={field.name} className={styles.formField}>
          <label htmlFor={`plugin-field-${field.name}`}>{field.name}</label>
          <textarea
            id={`plugin-field-${field.name}`}
            className={styles.textarea}
            value={textValue}
            onChange={handleFieldTextChange(field)}
            placeholder="{}"
            spellCheck={false}
          />
          {descriptionText ? <div className={styles.fieldHint}>{descriptionText}</div> : null}
          {errorText ? <div className={styles.fieldError}>{errorText}</div> : null}
        </div>
      );
    }

    if (secretField) {
      return (
        <Input
          key={field.name}
          id={`plugin-field-${field.name}`}
          label={field.name}
          type={secretRevealed ? 'text' : 'password'}
          value={textValue}
          onChange={handleFieldTextChange(field)}
          autoComplete="new-password"
          spellCheck={false}
          autoCorrect="off"
          hint={descriptionText || undefined}
          error={errorText || undefined}
          rightElement={
            <Button
              variant="ghost"
              size="sm"
              iconOnly
              aria-label={t(secretRevealed ? 'common.hide' : 'common.show', {
                defaultValue: secretRevealed ? 'Hide' : 'Show',
              })}
              title={t(secretRevealed ? 'common.hide' : 'common.show', {
                defaultValue: secretRevealed ? 'Hide' : 'Show',
              })}
              onClick={() => {
                setRevealedSecrets((prev) => {
                  const next = new Set(prev);
                  if (next.has(revealKey)) next.delete(revealKey);
                  else next.add(revealKey);
                  return next;
                });
              }}
            >
              {secretRevealed ? <IconEyeOff size={14} /> : <IconEye size={14} />}
            </Button>
          }
        />
      );
    }

    return (
      <Input
        key={field.name}
        id={`plugin-field-${field.name}`}
        label={field.name}
        value={textValue}
        onChange={handleFieldTextChange(field)}
        inputMode={fieldType === 'integer' ? 'numeric' : fieldType === 'number' ? 'decimal' : undefined}
        hint={descriptionText || undefined}
        error={errorText || undefined}
      />
    );
  };

  const savingConfig = Boolean(editingPlugin && mutatingID === editingPlugin.id);

  const isConfigDirty = useMemo(() => {
    if (!draft || !initialDraft || !editingPlugin) return false;
    if (draft.enabled !== initialDraft.enabled || draft.priority !== initialDraft.priority) {
      return true;
    }
    return editingPlugin.configFields.some(
      (field) =>
        !arePluginFieldValuesEqual(
          field,
          draft.values[field.name],
          initialDraft.values[field.name]
        )
    );
  }, [draft, editingPlugin, initialDraft]);
  const confirmDiscardConfigChanges = useCallback((): Promise<boolean> => {
    if (savingConfig || mutatingID || openingConfigID) {
      return Promise.resolve(false);
    }
    if (!isConfigDirty) {
      return Promise.resolve(true);
    }
    if (pendingDiscardPromiseRef.current) {
      return pendingDiscardPromiseRef.current;
    }

    let settled = false;
    const confirmationPromise = new Promise<boolean>((resolve) => {
      const finish = (confirmed: boolean) => {
        if (settled) return;
        settled = true;
        pendingDiscardPromiseRef.current = null;
        resolve(confirmed);
      };

      showConfirmation({
        title: t('common.unsaved_changes_title'),
        message: t('common.unsaved_changes_message'),
        confirmText: t('common.leave'),
        cancelText: t('common.stay'),
        variant: 'danger',
        onConfirm: () => finish(true),
        onCancel: () => finish(false),
      });
    });

    if (!settled) {
      pendingDiscardPromiseRef.current = confirmationPromise;
    }
    return confirmationPromise;
  }, [isConfigDirty, mutatingID, openingConfigID, savingConfig, showConfirmation, t]);

  const handleRequestCloseConfigDrawer = useCallback(async () => {
    const allowed = await confirmDiscardConfigChanges();
    if (allowed) {
      closeConfigDrawer();
    }
  }, [closeConfigDrawer, confirmDiscardConfigChanges]);

  const editingPluginLogo = editingPlugin
    ? resolvePluginLogo(editingPlugin.id, editingPlugin.logo || editingPlugin.metadata?.logo || '')
    : '';
  const editingPluginVersion = editingPlugin
    ? formatPluginVersion(editingPlugin.metadata?.version ?? '')
    : '';

  return (
    <div className={styles.page}>
      {error ? <div className={styles.errorBox}>{error}</div> : null}

      <PageControlBar
        leading={<div className={styles.summaryTabs}>{tabsControl}</div>}
        actions={
          <>
            <Button
              variant="secondary"
              size="sm"
              onClick={() => void loadPlugins()}
              disabled={!connected || !supportsPlugin || dataBusy || Boolean(mutatingID)}
              loading={dataBusy}
            >
              {dataBusy ? null : <IconRefreshCw size={15} />}
              {t('plugin_management.refresh')}
            </Button>
            <Button variant="primary" size="sm" onClick={onOpenStore}>
              <IconPlus size={15} />
              {t('plugin_management.install_plugin')}
            </Button>
          </>
        }
        toolbar={
          <div className={styles.controlToolbar}>
            <Input
              type="search"
              value={filter}
              onChange={(event) => setFilter(event.target.value)}
              placeholder={t('plugin_management.search_placeholder')}
              aria-label={t('plugin_management.search_label')}
              rightElement={<IconSearch size={16} />}
            />
          </div>
        }
      />

      {data && !data.pluginsEnabled ? (
        <div className={styles.warningBox}>
          <span>{t('plugin_management.global_disabled_hint')}</span>
          <Button variant="secondary" size="sm" onClick={() => navigate('/config')}>
            <IconSettings size={15} />
            {t('plugin_management.open_gateway_config')}
          </Button>
        </div>
      ) : null}
      {error && !data ? null : (
        <WorkspaceListPanel
          showHeader={Boolean(data)}
          summary={
            data
              ? `${t('plugin_management.installed_count')} ${pluginStats.installed} · ${t('plugin_management.effective_count')} ${pluginStats.effective}`
              : undefined
          }
          hint={data ? data.pluginsDir || 'plugins' : undefined}
          loading={loading && !data}
          loadingFallback={
            <WorkspaceTableSkeleton
              rows={5}
              columns={5}
              testId="plugins-loading-skeleton"
              label={t('common.loading')}
            />
          }
          empty={visiblePlugins.length === 0}
          emptyFallback={
            <EmptyState
              variant="canvas"
              title={t('plugin_management.no_plugins')}
              description={t('plugin_management.no_plugins_desc')}
              action={
                <div className={styles.emptyActions}>
                  <Button
                    variant="secondary"
                    size="sm"
                    onClick={() => void loadPlugins()}
                    disabled={!connected || !supportsPlugin}
                  >
                    <IconRefreshCw size={15} />
                    {t('plugin_management.refresh')}
                  </Button>
                  <Button variant="primary" size="sm" onClick={onOpenStore}>
                    <IconPlus size={15} />
                    {t('plugin_management.install_plugin')}
                  </Button>
                </div>
              }
            />
          }
        >
        <div
          className={styles.list}
          role="table"
          aria-label={t('plugin_management.installed_table_aria_label')}
        >
          <div className={styles.tableHeader} role="row">
            <span role="columnheader">{t('plugin_management.plugin_col')}</span>
            <span role="columnheader">{t('plugin_management.status_col')}</span>
            <span role="columnheader">{t('plugin_management.capability_col')}</span>
            <span role="columnheader">{t('plugin_management.path_col')}</span>
            <span role="columnheader">{t('plugin_management.enabled_col')}</span>
            <span role="columnheader">{t('plugin_management.actions_col')}</span>
          </div>
          {visiblePlugins.map((plugin) => {
            const display = buildPluginDisplay(plugin, {
              pluginsEnabled: data?.pluginsEnabled ?? true,
              oauthEntryOwners,
            });
            const logo = resolveOwnedPluginImageURL(plugin.id, plugin.metadata?.logo ?? '', apiBase);
            const repositoryURL = buildRepositoryURL(plugin.metadata?.githubRepository ?? '');
            const openingConfig = openingConfigID === plugin.id;
            const actionBusy = !canOperate || Boolean(mutatingID || openingConfigID);
            const subtitle = display.subtitleParts.join(' / ');
            const extensionManifest: PluginExtensionManifest | undefined =
              manifestsByPluginId[plugin.id];
            const hasNativeManifest =
              extensionManifest?.schemaVersion === 1 &&
              (extensionManifest.ui?.nativeKit === true ||
                (extensionManifest.drawerTabs?.length ?? 0) > 0 ||
                Object.values(extensionManifest.providers ?? {}).some(
                  (provider) => Boolean(provider?.oauth)
                ));
            // The status badge already names `not_registered` / `not_configured`,
            // so repeating that same state below duplicates the label.
            const showRegisteredDetail = display.status.key !== 'not_registered';
            const showConfiguredDetail = display.status.key !== 'not_configured';
            const menuItems: DropdownMenuItem[] = [
              ...(repositoryURL
                ? [
                    {
                      key: 'repository',
                      label: t('plugin_management.open_repository'),
                      icon: <IconGithub size={14} />,
                      onClick: () => openExternalURL(repositoryURL),
                    },
                  ]
                : []),
              ...display.oauthEntries.map((entryDetail) => ({
                key: `oauth:${entryDetail.identifier}`,
                label: t('plugin_management.oauth_login_for', {
                  name: entryDetail.name,
                  defaultValue: 'OAuth login · {{name}}',
                }),
                icon: <IconKey size={14} />,
                disabled: !connected || actionBusy,
                onClick: () => navigate(entryDetail.href),
              })),
              ...(() => {
                const pluginProvenance = provenanceByPluginId?.get(plugin.id) ?? null;
                const reinstallBlockedByState = !plugin.enabled;
                const reinstallBlockedByProvenance = Boolean(
                  pluginProvenance && !pluginProvenance.allowedActions.reinstall
                );
                const reinstallDisabled =
                  !connected ||
                  actionBusy ||
                  reinstallBlockedByState ||
                  reinstallBlockedByProvenance;
                const blockedHint = reinstallBlockedByState
                  ? t('plugin_store.provenance_disabled_cannot_preserve')
                  : reinstallBlockedByProvenance && pluginProvenance
                    ? formatProvenanceReasonMessage(pluginProvenance, t, {
                        action: 'reinstall',
                        sources: storeSnapshot?.sources,
                        sourceErrors: storeSnapshot?.sourceErrors,
                      })
                    : '';
                return [
                  {
                    key: 'reinstall',
                    label: blockedHint ? (
                      <span title={blockedHint}>
                        {t('plugin_management.reinstall_plugin')}
                      </span>
                    ) : (
                      t('plugin_management.reinstall_plugin')
                    ),
                    icon: <IconRefreshCw size={14} />,
                    disabled: reinstallDisabled,
                    onClick: () => void handleReinstallPlugin(plugin),
                  },
                ];
              })(),
              {
                key: 'delete',
                label: t('plugin_management.delete_plugin'),
                icon: <IconTrash2 size={14} />,
                disabled: !connected || actionBusy,
                tone: 'danger',
                onClick: () => handleDeletePlugin(plugin),
              },
            ];

            return (
              <div key={plugin.id} className={styles.row} role="row">
                <div className={`${styles.cell} ${styles.pluginCell}`} role="cell">
                  <div className={styles.logoBox} aria-hidden="true">
                    <PluginLogo src={logo} />
                  </div>
                  <div className={styles.pluginIdentity}>
                    <h2 title={display.title}>{display.title}</h2>
                    <div className={styles.pluginSubtitle} title={subtitle || plugin.id}>
                      {subtitle || plugin.id}
                    </div>
                  </div>
                </div>

                <div className={`${styles.cell} ${styles.statusCell}`} role="cell">
                  <span className={styles.cellCaption}>{t('plugin_management.status_col')}</span>
                  <span className={getStatusBadgeClassName(display.status.tone)}>
                    {t(display.status.labelKey)}
                  </span>
                  {showRegisteredDetail || showConfiguredDetail ? (
                    <div className={styles.statusDetails}>
                      {showRegisteredDetail ? (
                        <span data-tone={plugin.registered ? 'muted' : 'warning'}>
                          {plugin.registered
                            ? t('plugin_management.registered')
                            : t('plugin_management.not_registered')}
                        </span>
                      ) : null}
                      {showConfiguredDetail ? (
                        <span data-tone={plugin.configured ? 'muted' : 'warning'}>
                          {plugin.configured
                            ? t('plugin_management.configured')
                            : t('plugin_management.not_configured')}
                        </span>
                      ) : null}
                    </div>
                  ) : null}
                </div>

                <div className={`${styles.cell} ${styles.capabilityCell}`} role="cell">
                  <span className={styles.cellCaption}>
                    {t('plugin_management.capability_col')}
                  </span>
                  <div className={styles.capabilityLine}>
                    {hasNativeManifest ? (
                      <span
                        className={styles.cpampNativeBadge}
                        title={t('plugin_management.cpamp_native_tooltip')}
                        data-testid={`plugin-cpamp-native-${plugin.id}`}
                      >
                        {t('plugin_management.cpamp_native_badge')}
                      </span>
                    ) : null}
                    {extensionManifest?.ui?.nativeKit === true ? (
                      <span className={styles.cpampCapabilityPill}>
                        {t('plugin_management.cpamp_capability_native_kit')}
                      </span>
                    ) : null}
                    {(extensionManifest?.drawerTabs?.length ?? 0) > 0 ? (
                      <span className={styles.cpampCapabilityPill}>
                        {t('plugin_management.cpamp_capability_drawer_tabs')}
                      </span>
                    ) : null}
                    {Object.values(extensionManifest?.providers ?? {}).some(
                      (provider) => Boolean(provider?.oauth)
                    ) ? (
                      <span className={styles.cpampCapabilityPill}>
                        {t('plugin_management.cpamp_capability_oauth')}
                      </span>
                    ) : null}
                    <span className={styles.capabilityBadge}>
                      {display.menuCount > 0
                        ? t('plugin_management.menu_count', { count: display.menuCount })
                        : t('plugin_management.no_menu_entry')}
                    </span>
                    {plugin.supportsOAuth ? (
                      <span className={styles.inlineBadge}>{t('plugin_management.oauth')}</span>
                    ) : null}
                  </div>
                  {display.oauthEntries.length > 0 ? (
                    <div className={styles.oauthEntryList}>
                      {display.oauthEntries.map((entryDetail) => (
                        <button
                          key={entryDetail.identifier}
                          type="button"
                          className={styles.oauthEntryChip}
                          onClick={() => navigate(entryDetail.href)}
                          title={t('plugin_management.oauth_entry_deeplink', {
                            name: entryDetail.name,
                            identifier: entryDetail.identifier,
                            defaultValue: 'Open {{name}} OAuth login',
                          })}
                        >
                          <IconKey size={12} />
                          <span className={styles.oauthEntryChipName}>{entryDetail.name}</span>
                        </button>
                      ))}
                    </div>
                  ) : null}
                  {display.primaryMenuLabel ? (
                    <div className={styles.capabilityTitle} title={display.primaryMenuLabel}>
                      {display.primaryMenuLabel}
                    </div>
                  ) : null}
                  {display.primaryMenuDescription ? (
                    <div
                      className={styles.capabilityDescription}
                      title={display.primaryMenuDescription}
                    >
                      {display.primaryMenuDescription}
                    </div>
                  ) : null}
                  {display.configFieldCount > 0 ? (
                    <div className={styles.capabilityDescription}>
                      {t('plugin_management.config_field_count', {
                        count: display.configFieldCount,
                      })}
                    </div>
                  ) : null}
                </div>

                <div className={`${styles.cell} ${styles.pathCell}`} role="cell">
                  <span className={styles.cellCaption}>{t('plugin_management.path_col')}</span>
                  <span className={styles.pathText} title={plugin.path || undefined}>
                    {plugin.path || '-'}
                  </span>
                </div>

                <div className={`${styles.cell} ${styles.toggleCell}`} role="cell">
                  <span className={styles.cellCaption}>{t('plugin_management.enabled_col')}</span>
                  <ToggleSwitch
                    size="sm"
                    checked={plugin.enabled}
                    onChange={(enabled) => handleTogglePlugin(plugin, enabled)}
                    disabled={!connected || actionBusy}
                    ariaLabel={t('plugin_management.enabled_for', { name: display.title })}
                  />
                </div>

                <div className={`${styles.cell} ${styles.actions}`} role="cell">
                  <Button
                    variant="secondary"
                    size="sm"
                    onClick={() => openConfigDrawer(plugin)}
                    disabled={!connected || actionBusy}
                    loading={openingConfig}
                    title={t('plugin_management.edit_config')}
                    aria-label={t('plugin_management.edit_config')}
                  >
                    <IconSettings size={14} />
                    {t('plugin_management.edit_config')}
                  </Button>
                  <DropdownMenu
                    items={menuItems}
                    ariaLabel={t('plugin_management.more_actions_for', { name: display.title })}
                    triggerIcon={<IconMoreVertical size={16} />}
                    triggerClassName={styles.moreButton}
                    disabled={actionBusy}
                  />
                </div>
              </div>
            );
          })}
        </div>
        </WorkspaceListPanel>
      )}

      <Drawer
        open={Boolean(editingPlugin && draft)}
        onClose={closeConfigDrawer}
        onBeforeClose={confirmDiscardConfigChanges}
        closeDisabled={savingConfig}
        width={DRAWER_WIDTH.SM}
        title={
          editingPlugin ? (
            <DrawerIdentityHeader
              icon={<PluginLogo key={editingPluginLogo} src={editingPluginLogo} />}
              iconBoxed
              title={toConfigFieldDisplayText(getPluginTitle(editingPlugin))}
              metaItems={[
                editingPluginVersion || null,
                <DrawerStatusPill
                  key="status"
                  tone={editingPlugin.enabled ? 'success' : 'neutral'}
                  dot
                >
                  {editingPlugin.enabled
                    ? t('common.enabled', { defaultValue: '已启用' })
                    : t('common.disabled', { defaultValue: '已停用' })}
                </DrawerStatusPill>,
                <code key="id" className={workspaceDrawerStyles.headerMetaCode}>
                  {editingPlugin.id}
                </code>,
                isConfigDirty ? (
                  <DrawerStatusPill key="dirty" tone="warning">
                    {t('ai_providers.drawer_unsaved_changes', { defaultValue: '未保存更改' })}
                  </DrawerStatusPill>
                ) : null,
              ]}
            />
          ) : (
            <DrawerIdentityHeader
              icon={<IconPlugin size={18} />}
              iconBoxed
              title={t('plugin_management.edit_config')}
            />
          )
        }
        footer={
          <DrawerActionFooter
            right={
              <>
                <Button
                  variant="secondary"
                  size="sm"
                  onClick={() => void handleRequestCloseConfigDrawer()}
                  disabled={savingConfig}
                >
                  {t('common.cancel')}
                </Button>
                <Button
                  variant="primary"
                  size="sm"
                  loading={savingConfig}
                  disabled={!canOperate || !isConfigDirty}
                  onClick={() => void handleSaveConfig()}
                >
                  {t('common.save')}
                </Button>
              </>
            }
          />
        }
      >
        {draft && editingPlugin ? (
          <DrawerBodyShell>
            <DrawerViewport>
              <DrawerTabPanel>
                <DrawerSectionCard
                  icon={<IconSettings size={15} />}
                  title={t('plugin_management.base_settings', { defaultValue: '基础设置' })}
                >
                  <div className={styles.fieldRow}>
                    <div className={styles.fieldText}>
                      <div className={styles.fieldLabel}>{t('plugin_management.enabled')}</div>
                      <div className={styles.fieldDescription}>
                        {t('plugin_management.enabled_hint')}
                      </div>
                    </div>
                    <ToggleSwitch
                      size="sm"
                      checked={draft.enabled}
                      onChange={(enabled) =>
                        updateDraft((current) => ({
                          ...current,
                          enabled,
                          touched: syncTouchedKey(
                            current.touched,
                            'enabled',
                            initialDraft ? enabled !== initialDraft.enabled : true
                          ),
                        }))
                      }
                      ariaLabel={t('plugin_management.enabled')}
                    />
                  </div>
                  <Input
                    label={t('plugin_management.priority')}
                    value={draft.priority}
                    onChange={handlePriorityChange}
                    inputMode="numeric"
                    error={draft.errors.priority || undefined}
                  />
                </DrawerSectionCard>

                <DrawerSectionCard
                  icon={<IconSlidersHorizontal size={15} />}
                  title={t('plugin_management.config_fields', { defaultValue: '配置项' })}
                >
                  {editingPlugin.configFields.length > 0 ? (
                    editingPlugin.configFields.map((field) => renderFieldEditor(field))
                  ) : (
                    <DrawerEmptyBox>{t('plugin_management.no_config_fields')}</DrawerEmptyBox>
                  )}
                </DrawerSectionCard>
              </DrawerTabPanel>
            </DrawerViewport>
          </DrawerBodyShell>
        ) : null}
      </Drawer>

      <PluginReinstallConfirmModal
        open={Boolean(reinstallConfirm)}
        pluginName={
          reinstallConfirm
            ? decodePlainHtmlEntities(getPluginTitle(reinstallConfirm.plugin))
            : ''
        }
        pluginId={reinstallConfirm?.plugin.id ?? ''}
        currentSourceLabel={reinstallConfirm?.sourceLabel ?? ''}
        targetSourceLabel={reinstallConfirm?.sourceLabel ?? ''}
        repositoryDisplay={
          reinstallConfirm
            ? getPluginRepositoryDisplayPath(reinstallConfirm.entry.repository)
            : ''
        }
        repositoryUrl={
          reinstallConfirm ? buildRepositoryURL(reinstallConfirm.entry.repository) : ''
        }
        currentVersion={
          reinstallConfirm
            ? formatPluginVersion(
                reinstallConfirm.plugin.metadata?.version ||
                  reinstallConfirm.entry.installedVersion
              )
            : ''
        }
        targetVersion={
          reinstallConfirm ? formatPluginVersion(reinstallConfirm.snapshot.targetVersion) : ''
        }
        thirdPartyFollowUp={
          reinstallConfirm ? !isTrustedOfficialStorePlugin(reinstallConfirm.entry) : false
        }
        submitting={Boolean(mutatingID)}
        onClose={handleReinstallConfirmClose}
        onConfirm={handleReinstallConfirmProceed}
      />

      <PluginInstallGateModal
        open={Boolean(reinstallGate)}
        entry={reinstallGate?.entry ?? null}
        isUpdate={false}
        mode="reinstall"
        targetVersion={
          reinstallGate ? formatPluginVersion(reinstallGate.snapshot.targetVersion) : ''
        }
        installing={Boolean(mutatingID)}
        onClose={handleReinstallGateClose}
        onConfirm={handleReinstallGateConfirm}
      />
    </div>
  );
}
