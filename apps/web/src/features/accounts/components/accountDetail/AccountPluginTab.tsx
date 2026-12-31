import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/Button';
import { EmptyState } from '@/components/ui/EmptyState';
import { LoadingSpinner } from '@/components/ui/LoadingSpinner';
import {
  createPluginHostStyleBridge,
  type PluginHostAccountContext,
  type PluginHostShell,
  type PluginHostStyleBridge,
  type PluginHostStyleOptions,
  type PluginRefreshBridgeCallbackResult,
} from '@/features/plugins/pluginHostStyle';
import {
  executePluginHostBridgeRequest,
  executePluginHostBridgeRefresh,
  isPluginHostBridgeRegistered,
  registerPluginHostBridge,
  resolvePluginHostBridgeSnapshot,
  unregisterPluginHostBridge,
  type PluginHostBridgeRequest,
} from '@/features/plugins/pluginHostBridgeRegistry';
import type { DetailTab } from '@/features/accounts/model/accountsPagePresentation';
import type { AccountRow } from '@/features/accounts/model/accountRows';
import {
  useAuthStore,
  usePluginCatalogStore,
  useThemeStore,
  useVisualEffectsStore,
} from '@/stores';
import type { AccountDetailPluginTab } from '@/stores/usePluginCatalogStore';
import { sanitizePlainPluginText } from '@/utils/plainHtmlEntities';
import { isOwnedPluginDocumentPath, resolveOwnedPluginDocumentURL } from '@/utils/pluginAssets';
import styles from './AccountPluginTab.module.scss';

export type ResolvedAccountPluginTab = AccountDetailPluginTab;

export interface AccountPluginTabProps {
  tab: ResolvedAccountPluginTab;
  row: AccountRow;
  apiBase: string;
  onRefreshAccount: (selectionKey: string) => Promise<void> | void;
  onOpenNativeTab: (tab: DetailTab) => void;
  onStartReauth: (row: AccountRow) => void;
  onNotify: (tone: 'info' | 'success' | 'warning' | 'error', message: string) => void;
}

const DEFAULT_PLUGIN_TAB_HEIGHT_PX = 360;
const MIN_PLUGIN_TAB_HEIGHT_PX = 120;
const MAX_PLUGIN_TAB_HEIGHT_PX = 4000;
const RESIZE_DEBOUNCE_MS = 100;
const REFRESH_ACCOUNT_COOLDOWN_MS = 1500;
const NOTIFY_COOLDOWN_MS = 2000;
const START_REAUTH_COOLDOWN_MS = 2000;
const OPEN_TAB_COOLDOWN_MS = 500;
const ALLOWED_NOTIFY_TONES: Record<'info' | 'success' | 'warning' | 'error', true> = {
  info: true,
  success: true,
  warning: true,
  error: true,
};

const ALLOWED_NATIVE_TABS: Record<DetailTab, true> = {
  overview: true,
  quota: true,
  models: true,
  config: true,
  diagnostics: true,
};

const clampPluginTabHeight = (value: number): number | null => {
  if (!Number.isFinite(value)) return null;
  return Math.min(MAX_PLUGIN_TAB_HEIGHT_PX, Math.max(MIN_PLUGIN_TAB_HEIGHT_PX, Math.round(value)));
};

const generateChannelToken = (): string => {
  const cryptoObj = globalThis.crypto;
  if (cryptoObj && typeof cryptoObj.getRandomValues === 'function') {
    const bytes = new Uint8Array(16);
    cryptoObj.getRandomValues(bytes);
    return Array.from(bytes, (byte) => byte.toString(16).padStart(2, '0')).join('');
  }
  if (cryptoObj && typeof cryptoObj.randomUUID === 'function') {
    return cryptoObj.randomUUID().replace(/-/g, '');
  }
  return `${Date.now().toString(16)}${Math.random().toString(16).slice(2, 18)}`;
};

const getExpectedOrigin = (): string => {
  if (typeof window === 'undefined') return '';
  try {
    const origin = window.location?.origin ?? '';
    return origin && origin !== 'null' ? origin : '';
  } catch {
    return '';
  }
};

const resolveSafeIframeSrc = (pluginId: string, entryUrl: string, apiBase: string): string => {
  if (typeof entryUrl !== 'string') return '';
  const trimmed = entryUrl.trim();
  if (!trimmed) return '';
  if (trimmed.startsWith('/')) {
    return resolveOwnedPluginDocumentURL(pluginId, trimmed, apiBase);
  }
  const origin = getExpectedOrigin();
  if (!origin) return '';
  try {
    const parsed = new URL(trimmed);
    if (parsed.origin !== origin) return '';
    const relativePath = `${parsed.pathname}${parsed.search}${parsed.hash}`;
    if (!isOwnedPluginDocumentPath(pluginId, relativePath)) return '';
    return resolveOwnedPluginDocumentURL(pluginId, relativePath, apiBase);
  } catch {
    return '';
  }
};

const readIframePathname = (iframe: HTMLIFrameElement | null): string | null => {
  if (!iframe) return null;
  try {
    const winPathname = iframe.contentWindow?.location?.pathname;
    if (typeof winPathname === 'string') return winPathname;
    const docPathname = iframe.contentDocument?.location?.pathname;
    if (typeof docPathname === 'string') return docPathname;
    return null;
  } catch {
    return null;
  }
};

const isOwnedIframePathname = (pluginId: string, pathname: string | null): boolean => {
  if (typeof pathname !== 'string' || !pathname) return false;
  if (!pathname.startsWith(`/v0/resource/plugins/${pluginId}/`)) return false;
  return isOwnedPluginDocumentPath(pluginId, pathname);
};

export function AccountPluginTab({
  tab,
  row,
  apiBase,
  onRefreshAccount,
  onOpenNativeTab,
  onStartReauth,
  onNotify,
}: AccountPluginTabProps) {
  const { t, i18n } = useTranslation();
  const resolvedTheme = useThemeStore((state) => state.resolvedTheme);
  const visualEffectsMode = useVisualEffectsStore((state) => state.mode);
  const authSessionMode = useAuthStore((state) => state.sessionMode);
  const authApiBase = useAuthStore((state) => state.apiBase);
  const authConnectionStatus = useAuthStore((state) => state.connectionStatus);
  const authSupportsPlugin = useAuthStore((state) => state.supportsPlugin);
  const catalogPluginsEnabled = usePluginCatalogStore((state) => state.pluginsEnabled);
  const catalogStatus = usePluginCatalogStore((state) => state.status);
  const liveCatalogPlugin = usePluginCatalogStore((state) =>
    Array.isArray(state.plugins) ? state.plugins.find((entry) => entry.id === tab.pluginId) : undefined
  );

  const iframeRef = useRef<HTMLIFrameElement | null>(null);
  const bridgeRef = useRef<PluginHostStyleBridge | null>(null);
  const bridgeRegistrationRef = useRef<{
    iframe: HTMLIFrameElement;
    epoch: number;
    pluginId: string;
    apiBase: string;
  } | null>(null);
  const resizeObserverRef = useRef<ResizeObserver | null>(null);
  const resizeTimerRef = useRef<number | null>(null);
  const resizeRafRef = useRef<number | null>(null);
  const lastActionAtRef = useRef<Record<string, number>>({});
  const loadedOwnedDocRef = useRef(false);

  const [reloadNonce, setReloadNonce] = useState(0);
  const mountKey = `${tab.pluginId}:${tab.tabId}:${row.selectionKey}`;
  const instanceKey = `${mountKey}:${reloadNonce}`;

  const [loadState, setLoadState] = useState<{
    key: string;
    loading: boolean;
    error: boolean;
  }>({
    key: instanceKey,
    loading: true,
    error: false,
  });

  const [heightState, setHeightState] = useState<{
    key: string;
    heightPx: number;
  }>({
    key: mountKey,
    heightPx: DEFAULT_PLUGIN_TAB_HEIGHT_PX,
  });

  const [detectedUiState, setDetectedUiState] = useState<{
    key: string;
    active: boolean;
    shell: PluginHostShell;
  } | null>(null);

  const [documentTokenState, setDocumentTokenState] = useState<{
    key: string;
    token: string;
  } | null>(null);

  const channelToken = documentTokenState?.key === instanceKey ? documentTokenState.token : '';
  const iframeSrc = useMemo(
    () => resolveSafeIframeSrc(tab.pluginId, tab.entryUrl, apiBase),
    [apiBase, tab.entryUrl, tab.pluginId]
  );

  const currentLoading = !iframeSrc
    ? false
    : loadState.key === instanceKey
      ? loadState.loading
      : true;
  const currentError = !iframeSrc
    ? true
    : loadState.key === instanceKey
      ? loadState.error
      : false;
  const heightPx =
    heightState.key === mountKey ? heightState.heightPx : DEFAULT_PLUGIN_TAB_HEIGHT_PX;
  const currentDetectedUi = detectedUiState?.key === instanceKey ? detectedUiState : null;
  const nativeUiActive = currentDetectedUi
    ? currentDetectedUi.active
    : tab.manifest.ui?.nativeKit === true;

  const effectiveApiBase = authApiBase || apiBase;
  const activePlugin =
    liveCatalogPlugin && liveCatalogPlugin.effectiveEnabled && liveCatalogPlugin.fused !== true
      ? liveCatalogPlugin
      : null;
  const bridgeEligible =
    authConnectionStatus === 'connected' &&
    authSupportsPlugin === true &&
    catalogPluginsEnabled === true &&
    catalogStatus !== 'revoked' &&
    Boolean(iframeSrc) &&
    !currentError &&
    Boolean(activePlugin);
  const activeLocale = i18n.resolvedLanguage || i18n.language || 'en';
  const activeDir = useMemo(() => {
    if (typeof document !== 'undefined' && document.documentElement?.dir) {
      return document.documentElement.dir;
    }
    return typeof i18n.dir === 'function' ? i18n.dir(activeLocale) : 'ltr';
  }, [activeLocale, i18n]);

  const rawAccountStatus = typeof row.raw?.status === 'string' ? row.raw.status.trim() : '';
  const accountContext = useMemo<PluginHostAccountContext>(
    () => ({
      selectionKey: row.selectionKey,
      fileName: row.fileName,
      authIndex: row.authIndex,
      provider: row.provider,
      accountLabel: row.accountLabel,
      ...(rawAccountStatus ? { status: rawAccountStatus } : {}),
      disabled: row.disabled,
      runtimeOnly: row.runtimeOnly,
      ...(row.quotaProvider ? { quotaProvider: row.quotaProvider } : {}),
      ...(row.quotaPluginId ? { quotaPluginId: row.quotaPluginId } : {}),
    }),
    [
      rawAccountStatus,
      row.accountLabel,
      row.authIndex,
      row.disabled,
      row.fileName,
      row.provider,
      row.quotaPluginId,
      row.quotaProvider,
      row.runtimeOnly,
      row.selectionKey,
    ]
  );

  const manifestNativeKit = tab.manifest.ui?.nativeKit;
  const manifestShell = tab.manifest.ui?.shell;
  const ensureIframeRegistered = useCallback(
    (node: HTMLIFrameElement | null) => {
      if (!node || !bridgeEligible) {
        const currentReg = bridgeRegistrationRef.current;
        if (currentReg) {
          unregisterPluginHostBridge(currentReg.iframe, currentReg.epoch);
          bridgeRegistrationRef.current = null;
        }
        return null;
      }

      const currentReg = bridgeRegistrationRef.current;
      if (
        currentReg &&
        currentReg.iframe === node &&
        currentReg.pluginId === tab.pluginId &&
        currentReg.apiBase === effectiveApiBase &&
        isPluginHostBridgeRegistered(node, currentReg.epoch)
      ) {
        return currentReg;
      }

      if (currentReg) {
        unregisterPluginHostBridge(currentReg.iframe, currentReg.epoch);
        bridgeRegistrationRef.current = null;
      }

      const epoch = registerPluginHostBridge(node, {
        pluginId: tab.pluginId,
        apiBase: effectiveApiBase,
      });
      if (epoch === null) {
        return null;
      }
      const nextReg = { iframe: node, epoch, pluginId: tab.pluginId, apiBase: effectiveApiBase };
      bridgeRegistrationRef.current = nextReg;
      return nextReg;
    },
    [bridgeEligible, effectiveApiBase, tab.pluginId]
  );

  const handleIframeRef = useCallback(
    (node: HTMLIFrameElement | null) => {
      const previous = iframeRef.current;
      iframeRef.current = node;
      if (!node) {
        bridgeRef.current?.disconnect();
        bridgeRef.current = null;
        const currentReg = bridgeRegistrationRef.current;
        if (currentReg && (!previous || currentReg.iframe === previous)) {
          unregisterPluginHostBridge(currentReg.iframe, currentReg.epoch);
          bridgeRegistrationRef.current = null;
        }
        return;
      }
      if (previous && previous !== node) {
        bridgeRef.current?.disconnect();
        bridgeRef.current = null;
      }
      ensureIframeRegistered(node);
    },
    [ensureIframeRegistered]
  );

  useLayoutEffect(() => {
    const iframe = iframeRef.current;
    if (!iframe || !bridgeEligible) {
      const currentReg = bridgeRegistrationRef.current;
      if (currentReg) {
        unregisterPluginHostBridge(currentReg.iframe, currentReg.epoch);
        bridgeRegistrationRef.current = null;
      }
      return;
    }
    const activeReg = ensureIframeRegistered(iframe);
    return () => {
      if (!activeReg) return;
      unregisterPluginHostBridge(activeReg.iframe, activeReg.epoch);
      if (
        bridgeRegistrationRef.current &&
        bridgeRegistrationRef.current.iframe === activeReg.iframe &&
        bridgeRegistrationRef.current.epoch === activeReg.epoch
      ) {
        bridgeRegistrationRef.current = null;
      }
    };
  }, [bridgeEligible, ensureIframeRegistered, instanceKey]);

  const handleRefreshBridge = useCallback(
    async (
      detail: { observedGeneration?: number },
      targetWin: Window
    ): Promise<PluginRefreshBridgeCallbackResult> => {
      const res = await executePluginHostBridgeRefresh(targetWin, detail);
      if (res.status === 'updated' || res.status === 'unchanged') {
        return { outcome: 'ok', bridge: res.bridge };
      }
      if (res.status === 'throttled') {
        return {
          outcome: 'throttled',
          retryAfterMs: res.retryAfterMs,
          bridge: res.bridge,
        };
      }
      return { outcome: res.status, bridge: res.bridge };
    },
    []
  );

  const handlePluginRequest = useCallback(
    (request: PluginHostBridgeRequest, targetWin: Window) =>
      executePluginHostBridgeRequest(targetWin, request),
    []
  );

  const buildBridgeOptions = useCallback(
    (activeToken: string): PluginHostStyleOptions => {
      const bridge =
        bridgeEligible && activePlugin
          ? resolvePluginHostBridgeSnapshot(iframeRef.current, {
              pluginId: tab.pluginId,
              plugin: activePlugin,
              apiBase: effectiveApiBase,
              sessionMode: authSessionMode,
            })
          : null;
      return {
        theme: resolvedTheme,
        locale: activeLocale,
        dir: activeDir,
        visualEffects: visualEffectsMode,
        surface: 'drawer-tab',
        shell: manifestShell,
        nativeKit: manifestNativeKit,
        plugin: { id: tab.pluginId, tabId: tab.tabId },
        account: accountContext,
        channelToken: activeToken,
        bridge,
        onRefreshBridge: handleRefreshBridge,
        onPluginRequest: handlePluginRequest,
        isRevoked: () =>
          typeof usePluginCatalogStore?.getState === 'function'
            ? usePluginCatalogStore.getState().status === 'revoked'
            : catalogStatus === 'revoked',
        isAllowedDocument: (el) => isOwnedIframePathname(tab.pluginId, readIframePathname(el)),
        onNativeUiDetected: (active, shell) => {
          setDetectedUiState({ key: instanceKey, active, shell });
        },
      };
    },
    [
      accountContext,
      activeDir,
      activeLocale,
      activePlugin,
      authSessionMode,
      bridgeEligible,
      catalogStatus,
      effectiveApiBase,
      handlePluginRequest,
      handleRefreshBridge,
      instanceKey,
      manifestNativeKit,
      manifestShell,
      resolvedTheme,
      tab.pluginId,
      tab.tabId,
      visualEffectsMode,
    ]
  );

  const clearPendingResize = useCallback(() => {
    if (resizeTimerRef.current !== null) {
      globalThis.clearTimeout(resizeTimerRef.current);
      resizeTimerRef.current = null;
    }
    if (resizeRafRef.current !== null && typeof globalThis.cancelAnimationFrame === 'function') {
      globalThis.cancelAnimationFrame(resizeRafRef.current);
      resizeRafRef.current = null;
    }
  }, []);
  const disconnectResizeObserver = useCallback(() => {
    clearPendingResize();
    if (resizeObserverRef.current) {
      resizeObserverRef.current.disconnect();
      resizeObserverRef.current = null;
    }
  }, [clearPendingResize]);

  const scheduleHeightUpdate = useCallback(
    (nextRawHeight: number, immediate = false) => {
      const clamped = clampPluginTabHeight(nextRawHeight);
      if (clamped === null) return;

      const apply = () => {
        setHeightState((current) =>
          current.key === mountKey && current.heightPx === clamped
            ? current
            : { key: mountKey, heightPx: clamped }
        );
      };

      if (immediate) {
        clearPendingResize();
        apply();
        return;
      }

      clearPendingResize();
      const scheduleFrame = () => {
        if (typeof globalThis.requestAnimationFrame === 'function') {
          resizeRafRef.current = globalThis.requestAnimationFrame(() => {
            resizeRafRef.current = null;
            apply();
          });
        } else {
          apply();
        }
      };
      resizeTimerRef.current = globalThis.setTimeout(() => {
        resizeTimerRef.current = null;
        scheduleFrame();
      }, RESIZE_DEBOUNCE_MS);
    },
    [clearPendingResize, mountKey]
  );

  const syncBridge = useCallback(
    (overrideToken?: string) => {
      const iframe = iframeRef.current;
      if (!iframe || !iframeSrc || !loadedOwnedDocRef.current) return;
      const activeToken = overrideToken ?? channelToken;
      if (!activeToken) return;
      if (!isOwnedIframePathname(tab.pluginId, readIframePathname(iframe))) {
        loadedOwnedDocRef.current = false;
        disconnectResizeObserver();
        bridgeRef.current?.disconnect();
        bridgeRef.current = null;
        return;
      }
      const options = buildBridgeOptions(activeToken);
      if (bridgeRef.current?.refresh(options)) {
        return;
      }
      bridgeRef.current?.disconnect();
      bridgeRef.current = createPluginHostStyleBridge(iframe, options);
    },
    [buildBridgeOptions, channelToken, disconnectResizeObserver, iframeSrc, tab.pluginId]
  );

  const attachResizeObserver = useCallback(() => {
    disconnectResizeObserver();
    const iframe = iframeRef.current;
    if (!iframe || typeof ResizeObserver === 'undefined') return;
    if (!isOwnedIframePathname(tab.pluginId, readIframePathname(iframe))) return;
    try {
      const doc = iframe.contentDocument || iframe.contentWindow?.document;
      if (!doc) return;
      const measure = () => {
        if (
          !loadedOwnedDocRef.current ||
          !isOwnedIframePathname(tab.pluginId, readIframePathname(iframeRef.current))
        ) {
          return;
        }
        try {
          const bodyHeight = doc.body?.scrollHeight ?? 0;
          const rootHeight = doc.documentElement?.scrollHeight ?? 0;
          const measured = Math.max(bodyHeight, rootHeight);
          if (measured > 0) {
            scheduleHeightUpdate(measured);
          }
        } catch {
          // Ignore measurement errors on detached or navigated documents.
        }
      };

      const bodyHeight = doc.body?.scrollHeight ?? 0;
      const rootHeight = doc.documentElement?.scrollHeight ?? 0;
      const initialMeasured = Math.max(bodyHeight, rootHeight);
      if (initialMeasured > 0) {
        scheduleHeightUpdate(initialMeasured, true);
      }

      const observer = new ResizeObserver(() => {
        measure();
      });
      if (doc.documentElement) observer.observe(doc.documentElement);
      if (doc.body && doc.body !== doc.documentElement) observer.observe(doc.body);
      resizeObserverRef.current = observer;
    } catch {
      disconnectResizeObserver();
    }
  }, [disconnectResizeObserver, scheduleHeightUpdate, tab.pluginId]);

  const handleIframeLoad = useCallback(() => {
    const iframe = iframeRef.current;
    const pathname = readIframePathname(iframe);
    disconnectResizeObserver();
    bridgeRef.current?.disconnect();
    bridgeRef.current = null;

    if (!iframe || !iframeSrc || !isOwnedIframePathname(tab.pluginId, pathname)) {
      loadedOwnedDocRef.current = false;
      setDocumentTokenState(null);
      setLoadState({ key: instanceKey, loading: false, error: true });
      return;
    }

    const freshToken = generateChannelToken();
    loadedOwnedDocRef.current = true;
    setDocumentTokenState({ key: instanceKey, token: freshToken });
    setLoadState({ key: instanceKey, loading: false, error: false });
    syncBridge(freshToken);
    attachResizeObserver();
  }, [
    attachResizeObserver,
    disconnectResizeObserver,
    iframeSrc,
    instanceKey,
    syncBridge,
    tab.pluginId,
  ]);

  const handleIframeError = useCallback(() => {
    loadedOwnedDocRef.current = false;
    setDocumentTokenState(null);
    disconnectResizeObserver();
    bridgeRef.current?.disconnect();
    bridgeRef.current = null;
    setLoadState({ key: instanceKey, loading: false, error: true });
  }, [disconnectResizeObserver, instanceKey]);

  useLayoutEffect(() => {
    loadedOwnedDocRef.current = false;
    lastActionAtRef.current = {};
    disconnectResizeObserver();
    bridgeRef.current?.disconnect();
    bridgeRef.current = null;
  }, [disconnectResizeObserver, instanceKey]);

  useEffect(() => {
    if (!iframeSrc) {
      loadedOwnedDocRef.current = false;
      disconnectResizeObserver();
      bridgeRef.current?.disconnect();
      bridgeRef.current = null;
      return;
    }
    if (!loadedOwnedDocRef.current || !channelToken) {
      return;
    }
    syncBridge();
  }, [channelToken, disconnectResizeObserver, iframeSrc, syncBridge]);
  useLayoutEffect(() => {
    return () => {
      disconnectResizeObserver();
      bridgeRef.current?.disconnect();
      bridgeRef.current = null;
    };
  }, [disconnectResizeObserver]);

  useEffect(() => {
    if (typeof window === 'undefined' || typeof window.addEventListener !== 'function') {
      return;
    }

    const handleMessage = (event: MessageEvent) => {
      const expectedOrigin = getExpectedOrigin();
      if (!expectedOrigin || event.origin !== expectedOrigin) return;

      const iframe = iframeRef.current;
      const contentWin = iframe?.contentWindow;
      if (!iframe || !contentWin || event.source !== contentWin) return;

      if (!loadedOwnedDocRef.current || !channelToken) return;
      const payload: unknown = event.data;
      if (!payload || typeof payload !== 'object') return;
      const record = payload as Record<string, unknown>;
      if (typeof record.channelToken !== 'string' || !record.channelToken) return;
      if (record.channelToken !== channelToken) return;

      if (record.type === 'cpamp:plugin-resize') {
        let pathname: string | null = null;
        try {
          pathname = readIframePathname(iframe);
        } catch {
          return;
        }
        if (!isOwnedIframePathname(tab.pluginId, pathname)) {
          return;
        }
        if (typeof record.height === 'number' && Number.isFinite(record.height)) {
          scheduleHeightUpdate(record.height);
        }
        return;
      }

      if (record.type !== 'cpamp:plugin-action') return;

      // Gate 3 (selectionKey must match strictly as a non-empty string)
      if (typeof record.selectionKey !== 'string' || record.selectionKey !== row.selectionKey) {
        return;
      }
      // Gate 4 (fail closed unless live same-origin pathname stays owned by this plugin)
      let currentPathname: string | null = null;
      try {
        currentPathname = readIframePathname(iframe);
      } catch {
        return;
      }
      if (!isOwnedIframePathname(tab.pluginId, currentPathname)) return;

      const action = record.action;
      if (typeof action !== 'string') return;
      const now = Date.now();

      switch (action) {
        case 'refresh-account': {
          const lastAt = lastActionAtRef.current['refresh-account'] ?? 0;
          if (now - lastAt < REFRESH_ACCOUNT_COOLDOWN_MS) return;
          lastActionAtRef.current['refresh-account'] = now;
          void onRefreshAccount(row.selectionKey);
          return;
        }
        case 'notify': {
          const lastAt = lastActionAtRef.current.notify ?? 0;
          if (now - lastAt < NOTIFY_COOLDOWN_MS) return;
          const tone = record.tone;
          if (
            typeof tone !== 'string' ||
            !Object.prototype.hasOwnProperty.call(ALLOWED_NOTIFY_TONES, tone)
          ) {
            return;
          }
          const safeMessage = sanitizePlainPluginText(record.message, 200);
          if (!safeMessage) return;
          lastActionAtRef.current.notify = now;
          onNotify(tone as 'info' | 'success' | 'warning' | 'error', safeMessage);
          return;
        }
        case 'open-tab': {
          const lastAt = lastActionAtRef.current['open-tab'] ?? 0;
          if (now - lastAt < OPEN_TAB_COOLDOWN_MS) return;
          const targetTab = record.tab;
          if (
            typeof targetTab !== 'string' ||
            !Object.prototype.hasOwnProperty.call(ALLOWED_NATIVE_TABS, targetTab)
          ) {
            return;
          }
          lastActionAtRef.current['open-tab'] = now;
          onOpenNativeTab(targetTab as DetailTab);
          return;
        }
        case 'start-reauth': {
          const lastAt = lastActionAtRef.current['start-reauth'] ?? 0;
          if (now - lastAt < START_REAUTH_COOLDOWN_MS) return;
          lastActionAtRef.current['start-reauth'] = now;
          onStartReauth(row);
          return;
        }
        default:
          return;
      }
    };

    window.addEventListener('message', handleMessage);
    return () => {
      window.removeEventListener('message', handleMessage);
    };
  }, [
    channelToken,
    onNotify,
    onOpenNativeTab,
    onRefreshAccount,
    onStartReauth,
    row,
    scheduleHeightUpdate,
    tab.pluginId,
  ]);

  const handleRetry = useCallback(() => {
    loadedOwnedDocRef.current = false;
    setDocumentTokenState(null);
    disconnectResizeObserver();
    bridgeRef.current?.disconnect();
    bridgeRef.current = null;
    setReloadNonce((current) => current + 1);
  }, [disconnectResizeObserver]);

  if (currentError || !iframeSrc) {
    return (
      <div className={styles.stateShell} data-account-plugin-tab-state="error">
        <EmptyState
          title={t('accounts.detail_plugin_tab_load_failed', {
            defaultValue: 'Unable to load plugin tab',
          })}
          description={t('accounts.detail_plugin_tab_load_failed_desc', {
            defaultValue: 'The plugin extension page could not be loaded.',
          })}
          action={
            iframeSrc ? (
              <Button variant="secondary" size="sm" onClick={handleRetry}>
                {t('common.retry', { defaultValue: 'Retry' })}
              </Button>
            ) : undefined
          }
        />
      </div>
    );
  }

  return (
    <div
      className={styles.container}
      data-account-plugin-tab={`${tab.pluginId}:${tab.tabId}`}
      data-plugin-native-ui={nativeUiActive ? 'true' : 'false'}
    >
      {currentLoading ? (
        <div className={styles.loadingOverlay} data-account-plugin-tab-loading="true">
          <div className={styles.loadingPanel}>
            <LoadingSpinner size={18} />
            <span>{t('common.loading', { defaultValue: 'Loading...' })}</span>
          </div>
        </div>
      ) : null}
      <iframe
        key={instanceKey}
        ref={handleIframeRef}
        className={[styles.frame, nativeUiActive ? styles.frameNativeTransparent : '']
          .filter(Boolean)
          .join(' ')}
        style={{ height: `${heightPx}px`, colorScheme: resolvedTheme }}
        src={iframeSrc}
        title={tab.label}
        referrerPolicy="no-referrer"
        allow="clipboard-read; clipboard-write"
        onLoad={handleIframeLoad}
        onError={handleIframeError}
      />
    </div>
  );
}
