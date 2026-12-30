import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useNavigate, useParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/Button';
import { EmptyState } from '@/components/ui/EmptyState';
import { LoadingSpinner } from '@/components/ui/LoadingSpinner';
import { useHeaderRefresh } from '@/hooks/useHeaderRefresh';
import {
  useAuthStore,
  usePluginCatalogStore,
  useThemeStore,
  useVisualEffectsStore,
} from '@/stores';
import { isOwnedPluginDocumentPath, resolveOwnedPluginDocumentURL } from '@/utils/pluginAssets';
import {
  createPluginHostStyleBridge,
  type PluginHostShell,
  type PluginHostStyleBridge,
  type PluginHostStyleOptions,
  type PluginRefreshBridgeCallbackResult,
} from './pluginHostStyle';
import {
  buildPluginHostBridgeContext,
  executePluginHostBridgeRequest,
  executePluginHostBridgeRefresh,
  isPluginHostBridgeRegistered,
  registerPluginHostBridge,
  resolvePluginHostBridgeSnapshot,
  unregisterPluginHostBridge,
  type PluginHostBridgeShimNotice,
  type PluginHostBridgeShimNoticeKind,
  type PluginHostBridgeRequest,
} from './pluginHostBridgeRegistry';
import { collectPluginResourceEntries } from './pluginResources';
import styles from './PluginResourcePage.module.scss';

const safeDecodeURIComponent = (value = '') => {
  try {
    return decodeURIComponent(value);
  } catch {
    return value;
  }
};

const parseMenuIndex = (value = '') => {
  const index = Number.parseInt(value, 10);
  return Number.isInteger(index) && index >= 0 ? index : -1;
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

export function PluginResourcePage() {
  const connectionScope = useAuthStore((state) =>
    JSON.stringify([state.apiBase, state.managementKey])
  );
  return <PluginResourcePageContent key={connectionScope} />;
}

function PluginResourcePageContent() {
  const { t, i18n } = useTranslation();
  const navigate = useNavigate();
  const params = useParams<{ pluginId: string; menuIndex: string }>();
  const connectionStatus = useAuthStore((state) => state.connectionStatus);
  const apiBase = useAuthStore((state) => state.apiBase);
  const supportsPlugin = useAuthStore((state) => state.supportsPlugin);
  const sessionMode = useAuthStore((state) => state.sessionMode);
  const resolvedTheme = useThemeStore((state) => state.resolvedTheme);
  const visualEffectsMode = useVisualEffectsStore((state) => state.mode);

  const pluginsEnabled = usePluginCatalogStore((state) => state.pluginsEnabled);
  const plugins = usePluginCatalogStore((state) => state.plugins);
  const manifestsByPluginId = usePluginCatalogStore((state) => state.manifestsByPluginId);
  const loading = usePluginCatalogStore((state) => state.loading);
  const loaded = usePluginCatalogStore((state) => state.loaded);
  const catalogError = usePluginCatalogStore((state) => state.error);
  const ensureLoaded = usePluginCatalogStore((state) => state.ensureLoaded);
  const catalogStatus = usePluginCatalogStore((state) => state.status);

  const iframeRef = useRef<HTMLIFrameElement | null>(null);
  const hostStyleBridgeRef = useRef<PluginHostStyleBridge | null>(null);
  const activeStyleSrcRef = useRef<string>('');
  const channelTokenStateRef = useRef<{ src: string; token: string; doc: Document | null }>({
    src: '',
    token: '',
    doc: null,
  });
  const refreshPluginHostStyleRef = useRef<() => void>(() => {});
  const bridgeRegistrationRef = useRef<{
    iframe: HTMLIFrameElement;
    epoch: number;
    pluginId: string;
    apiBase: string;
  } | null>(null);
  const [detectedUiState, setDetectedUiState] = useState<{
    src: string;
    active: boolean;
    shell: PluginHostShell;
  } | null>(null);
  const [shimNoticeState, setShimNoticeState] = useState<{
    key: string;
    kind: PluginHostBridgeShimNoticeKind | null;
    dismissed: boolean;
  }>({ key: '', kind: null, dismissed: false });
  const [dismissedRouteNoticeKey, setDismissedRouteNoticeKey] = useState<string | null>(null);

  const connected = connectionStatus === 'connected';
  const pluginID = useMemo(() => safeDecodeURIComponent(params.pluginId), [params.pluginId]);
  const menuIndex = useMemo(() => parseMenuIndex(params.menuIndex), [params.menuIndex]);

  const forceRefreshCatalog = useCallback(async () => {
    if (!connected || !supportsPlugin) return;
    await ensureLoaded({ force: true });
  }, [connected, ensureLoaded, supportsPlugin]);

  useHeaderRefresh(forceRefreshCatalog, connected && supportsPlugin);

  useEffect(() => {
    if (!connected || !supportsPlugin) return;
    void ensureLoaded();
  }, [connected, ensureLoaded, supportsPlugin]);

  const entries = useMemo(() => collectPluginResourceEntries(plugins), [plugins]);
  const resource = useMemo(
    () => entries.find((entry) => entry.pluginID === pluginID && entry.menuIndex === menuIndex),
    [entries, menuIndex, pluginID]
  );

  const rawPlugin = useMemo(
    () =>
      plugins.find(
        (entry) => entry.id === pluginID && entry.effectiveEnabled && entry.fused !== true
      ),
    [pluginID, plugins]
  );
  const rawMenu = useMemo(
    () => (rawPlugin && menuIndex >= 0 ? rawPlugin.menus[menuIndex] : undefined),
    [menuIndex, rawPlugin]
  );

  const declaredPath = (resource?.menu.path ?? rawMenu?.path ?? '').trim();
  const iframeSrc = resource ? resolveOwnedPluginDocumentURL(pluginID, declaredPath, apiBase) : '';
  const unsupportedTarget = Boolean(declaredPath) && !iframeSrc;
  const emptyTarget = Boolean(rawMenu && !declaredPath);

  const noticeKey = `${pluginID}\u0000${iframeSrc}`;
  const shimNoticeKind = shimNoticeState.key === noticeKey ? shimNoticeState.kind : null;
  const shimNoticeDismissed = shimNoticeState.key === noticeKey ? shimNoticeState.dismissed : false;

  const handleShimNotice = useCallback(
    (notice: PluginHostBridgeShimNotice) => {
      setShimNoticeState((prev) => {
        if (prev.key !== noticeKey) {
          return { key: noticeKey, kind: notice.kind, dismissed: false };
        }
        if (prev.kind === notice.kind) {
          return prev;
        }
        return { key: noticeKey, kind: notice.kind, dismissed: prev.dismissed };
      });
    },
    [noticeKey]
  );
  const routeNoticeDismissed = dismissedRouteNoticeKey === noticeKey;

  const bridgeEligible =
    connected &&
    supportsPlugin &&
    pluginsEnabled &&
    catalogStatus !== 'revoked' &&
    Boolean(iframeSrc) &&
    Boolean(rawPlugin);
  const routeCapabilityUnavailable = useMemo(() => {
    if (!bridgeEligible || !rawPlugin) {
      return false;
    }
    const bridge = buildPluginHostBridgeContext({
      pluginId: pluginID,
      plugin: rawPlugin,
      apiBase,
      sessionMode,
    });
    return Boolean(bridge && bridge.mode === 'full-web' && bridge.pluginRouteBase === null);
  }, [apiBase, bridgeEligible, pluginID, rawPlugin, sessionMode]);
  const manifest = manifestsByPluginId[pluginID];
  const manifestNativeKit = manifest?.ui?.nativeKit;
  const manifestShell = manifest?.ui?.shell;
  const currentDetectedUi = detectedUiState?.src === iframeSrc ? detectedUiState : null;
  const nativeUiActive = currentDetectedUi
    ? currentDetectedUi.active
    : manifestNativeKit === true;
  const effectiveShell: PluginHostShell = currentDetectedUi?.shell ?? manifestShell ?? 'full-bleed';

  const activeLocale = i18n.resolvedLanguage || i18n.language || 'en';
  const activeDir = typeof i18n.dir === 'function' ? i18n.dir(activeLocale) : 'ltr';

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
        currentReg.pluginId === pluginID &&
        currentReg.apiBase === apiBase &&
        isPluginHostBridgeRegistered(node, currentReg.epoch)
      ) {
        registerPluginHostBridge(node, {
          pluginId: pluginID,
          apiBase,
          onShimNotice: handleShimNotice,
        });
        return currentReg;
      }

      if (currentReg) {
        unregisterPluginHostBridge(currentReg.iframe, currentReg.epoch);
        bridgeRegistrationRef.current = null;
      }

      const epoch = registerPluginHostBridge(node, {
        pluginId: pluginID,
        apiBase,
        onShimNotice: handleShimNotice,
      });
      if (epoch === null) {
        return null;
      }
      const nextReg = { iframe: node, epoch, pluginId: pluginID, apiBase };
      bridgeRegistrationRef.current = nextReg;
      return nextReg;
    },
    [apiBase, bridgeEligible, handleShimNotice, pluginID]
  );

  const handleIframeRef = useCallback(
    (node: HTMLIFrameElement | null) => {
      const previous = iframeRef.current;
      iframeRef.current = node;
      if (!node) {
        channelTokenStateRef.current = { src: '', token: '', doc: null };
        hostStyleBridgeRef.current?.disconnect();
        hostStyleBridgeRef.current = null;
        const currentReg = bridgeRegistrationRef.current;
        if (currentReg && (!previous || currentReg.iframe === previous)) {
          unregisterPluginHostBridge(currentReg.iframe, currentReg.epoch);
          bridgeRegistrationRef.current = null;
        }
        return;
      }
      if (previous && previous !== node) {
        channelTokenStateRef.current = { src: '', token: '', doc: null };
        hostStyleBridgeRef.current?.disconnect();
        hostStyleBridgeRef.current = null;
      }
      setShimNoticeState((prev) =>
        prev.key === '' || prev.key === noticeKey
          ? prev
          : { key: noticeKey, kind: null, dismissed: false }
      );
      ensureIframeRegistered(node);
      if (!hostStyleBridgeRef.current && iframeSrc && activeStyleSrcRef.current === iframeSrc) {
        refreshPluginHostStyleRef.current();
      }
    },
    [ensureIframeRegistered, iframeSrc, noticeKey]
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
  }, [bridgeEligible, ensureIframeRegistered, iframeSrc]);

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

  const readIframeDocument = useCallback((iframe: HTMLIFrameElement | null): Document | null => {
    if (!iframe) return null;
    try {
      return iframe.contentDocument ?? iframe.contentWindow?.document ?? null;
    } catch {
      return null;
    }
  }, []);

  const ensureChannelToken = useCallback((src: string, doc: Document | null): string => {
    if (!src) {
      channelTokenStateRef.current = { src: '', token: '', doc: null };
      return '';
    }
    const current = channelTokenStateRef.current;
    const sameDoc = doc === null || current.doc === null || current.doc === doc;
    if (current.src === src && current.token && sameDoc) {
      if (current.doc === null && doc !== null) {
        channelTokenStateRef.current = { src, token: current.token, doc };
      }
      return current.token;
    }
    const nextToken = generateChannelToken();
    channelTokenStateRef.current = { src, token: nextToken, doc };
    return nextToken;
  }, []);

  const rotateChannelToken = useCallback((src: string, doc: Document | null): string => {
    if (!src) {
      channelTokenStateRef.current = { src: '', token: '', doc: null };
      return '';
    }
    const nextToken = generateChannelToken();
    channelTokenStateRef.current = { src, token: nextToken, doc };
    return nextToken;
  }, []);

  const buildBridgeOptions = useCallback(
    (activeToken: string): PluginHostStyleOptions => {
      const bridge =
        bridgeEligible && rawPlugin
          ? resolvePluginHostBridgeSnapshot(iframeRef.current, {
              pluginId: pluginID,
              plugin: rawPlugin,
              apiBase,
              sessionMode,
            })
          : null;
      return {
        theme: resolvedTheme,
        locale: activeLocale,
        dir: activeDir,
        visualEffects: visualEffectsMode,
        surface: 'page',
        shell: manifestShell,
        nativeKit: manifestNativeKit,
        plugin: { id: pluginID, menuIndex },
        channelToken: activeToken,
        bridge,
        onRefreshBridge: handleRefreshBridge,
        onPluginRequest: handlePluginRequest,
        isRevoked: () =>
          typeof usePluginCatalogStore?.getState === 'function'
            ? usePluginCatalogStore.getState().status === 'revoked'
            : catalogStatus === 'revoked',
        isAllowedDocument: (el) =>
          isOwnedPluginDocumentPath(pluginID, readIframePathname(el) ?? ''),
        onNativeUiDetected: (active, shell) => {
          setDetectedUiState({ src: iframeSrc, active, shell });
        },
      };
    },
    [
      activeDir,
      activeLocale,
      apiBase,
      bridgeEligible,
      catalogStatus,
      handlePluginRequest,
      handleRefreshBridge,
      iframeSrc,
      manifestNativeKit,
      manifestShell,
      menuIndex,
      pluginID,
      rawPlugin,
      resolvedTheme,
      sessionMode,
      visualEffectsMode,
    ]
  );


  const refreshPluginHostStyle = useCallback(
    (overrideToken?: string) => {
      const iframe = iframeRef.current;
      if (!iframe || !iframeSrc) return;

      const currentPathname = readIframePathname(iframe);
      if (!isOwnedPluginDocumentPath(pluginID, currentPathname ?? '')) {
        channelTokenStateRef.current = { src: '', token: '', doc: null };
        if (hostStyleBridgeRef.current) {
          hostStyleBridgeRef.current.refresh(buildBridgeOptions(''));
          hostStyleBridgeRef.current.disconnect();
          hostStyleBridgeRef.current = null;
        }
        return;
      }

      const currentDoc = readIframeDocument(iframe);
      const activeToken = overrideToken ?? ensureChannelToken(iframeSrc, currentDoc);
      const options = buildBridgeOptions(activeToken);
      const bridge = hostStyleBridgeRef.current;
      if (bridge?.refresh(options)) {
        return;
      }

      bridge?.disconnect();
      hostStyleBridgeRef.current = createPluginHostStyleBridge(iframe, options);
    },
    [buildBridgeOptions, ensureChannelToken, iframeSrc, pluginID, readIframeDocument]
  );

  const handleIframeLoad = useCallback(() => {
    const iframe = iframeRef.current;
    if (!iframe || !iframeSrc) {
      hostStyleBridgeRef.current?.disconnect();
      hostStyleBridgeRef.current = null;
      channelTokenStateRef.current = { src: '', token: '', doc: null };
      return;
    }

    const loadedPathname = readIframePathname(iframe);
    if (!isOwnedPluginDocumentPath(pluginID, loadedPathname ?? '')) {
      hostStyleBridgeRef.current?.disconnect();
      hostStyleBridgeRef.current = null;
      channelTokenStateRef.current = { src: '', token: '', doc: null };
      setDetectedUiState({ src: iframeSrc, active: false, shell: 'full-bleed' });
      return;
    }

    const loadedDoc = readIframeDocument(iframe);
    const current = channelTokenStateRef.current;
    if (
      loadedDoc !== null &&
      hostStyleBridgeRef.current !== null &&
      current.src === iframeSrc &&
      current.token !== '' &&
      current.doc === loadedDoc &&
      hostStyleBridgeRef.current.refresh(buildBridgeOptions(current.token))
    ) {
      return;
    }

    hostStyleBridgeRef.current?.disconnect();
    hostStyleBridgeRef.current = null;
    const nextToken = rotateChannelToken(iframeSrc, loadedDoc);
    refreshPluginHostStyle(nextToken);
  }, [buildBridgeOptions, iframeSrc, pluginID, readIframeDocument, refreshPluginHostStyle, rotateChannelToken]);

  useLayoutEffect(() => {
    refreshPluginHostStyleRef.current = () => {
      refreshPluginHostStyle();
    };
  }, [refreshPluginHostStyle]);

  useEffect(() => {
    if (!iframeSrc) {
      activeStyleSrcRef.current = '';
      channelTokenStateRef.current = { src: '', token: '', doc: null };
      hostStyleBridgeRef.current?.disconnect();
      hostStyleBridgeRef.current = null;
      return;
    }

    refreshPluginHostStyle();
    activeStyleSrcRef.current = iframeSrc;
  }, [iframeSrc, refreshPluginHostStyle]);

  useLayoutEffect(
    () => () => {
      activeStyleSrcRef.current = '';
      channelTokenStateRef.current = { src: '', token: '', doc: null };
      hostStyleBridgeRef.current?.disconnect();
      hostStyleBridgeRef.current = null;
    },
    [iframeSrc]
  );

  const handleRetry = useCallback(() => {
    void forceRefreshCatalog();
  }, [forceRefreshCatalog]);

  const handleOpenPlugins = useCallback(() => {
    navigate('/plugins');
  }, [navigate]);

  const handleDismissRouteCapabilityNotice = useCallback(() => {
    setDismissedRouteNoticeKey(noticeKey);
  }, [noticeKey]);

  const handleDismissShimNotice = useCallback(() => {
    setShimNoticeState((prev) =>
      prev.key === noticeKey
        ? { ...prev, dismissed: true }
        : { key: noticeKey, kind: null, dismissed: true }
    );
  }, [noticeKey]);

  const stateActions = (
    <div className={styles.stateActions}>
      {connected && supportsPlugin ? (
        <Button variant="secondary" size="sm" onClick={handleRetry}>
          {t('common.retry', { defaultValue: 'Retry' })}
        </Button>
      ) : null}
      {supportsPlugin ? (
        <Button variant="primary" size="sm" onClick={handleOpenPlugins}>
          {t('plugin_resource.manage_plugins', { defaultValue: 'Manage Plugins' })}
        </Button>
      ) : null}
    </div>
  );

  const pageClassName = [
    styles.page,
    effectiveShell === 'contained' ? styles.pageContained : '',
  ]
    .filter(Boolean)
    .join(' ');

  const iframeReady =
    connected &&
    supportsPlugin &&
    !(loading && !loaded) &&
    !(catalogError && (!loaded || !resource)) &&
    !(loaded && !pluginsEnabled) &&
    !unsupportedTarget &&
    !emptyTarget &&
    Boolean(resource && iframeSrc);
  const showRouteCapabilityNotice = routeCapabilityUnavailable && !routeNoticeDismissed;
  const showRouteCapabilityBanner = iframeReady && showRouteCapabilityNotice;
  const showShimNoticeBanner =
    iframeReady && !showRouteCapabilityBanner && shimNoticeKind !== null && !shimNoticeDismissed;

  return (
    <div
      className={pageClassName}
      data-plugin-native-ui={iframeSrc ? (nativeUiActive ? 'true' : 'false') : undefined}
      data-plugin-shell={iframeSrc ? effectiveShell : undefined}
    >
      {catalogError && resource && iframeSrc && connected && supportsPlugin ? (
        <div className={styles.errorBanner} role="alert">
          <span className={styles.errorBannerMessage}>{catalogError}</span>
          <Button variant="secondary" size="xs" onClick={handleRetry}>
            {t('common.retry', { defaultValue: 'Retry' })}
          </Button>
        </div>
      ) : null}
      {showRouteCapabilityBanner ? (
        <div className={styles.warningBanner} role="status" data-testid="plugin-route-capability-notice">
          <span className={styles.warningBannerMessage}>
            {t('plugin_resource.route_capability_unavailable', {
              defaultValue:
                "This CPA connection does not advertise scoped plugin management route capability, so unmodified plugin pages may render without in-page management forwarding. Upgrade CPA, install an adapted version from the Plugin Store, or use CPA's native management panel when operating an external CPA.",
            })}
          </span>
          <Button
            variant="ghost"
            size="xs"
            onClick={handleDismissRouteCapabilityNotice}
            aria-label={t('common.close', { defaultValue: 'Close' })}
          >
            {t('common.close', { defaultValue: 'Close' })}
          </Button>
        </div>
      ) : showShimNoticeBanner ? (
        <div
          className={styles.warningBanner}
          role="status"
          data-testid="plugin-shim-notice"
          data-notice-kind={shimNoticeKind}
        >
          <span className={styles.warningBannerMessage}>
            {shimNoticeKind === 'unsupported_response'
              ? t('plugin_resource.shim_notice_unsupported_response', {
                  defaultValue:
                    "A bridged management request returned binary, streaming, or non-UTF-8 content that cannot be relayed over the host bridge. Update to an adapted plugin version in Plugin Management / Plugin Store, or use CPA's native management panel when operating an external CPA.",
                })
              : t('plugin_resource.shim_notice_undeclared_route', {
                  defaultValue:
                    "This plugin page sent a general or undeclared management request (404) that was not forwarded by the host bridge. Install a version adapted for Plugin Host Bridge v1 in Plugin Management / Plugin Store, or open CPA's native management panel when using an external CPA.",
                })}
          </span>
          <div className={styles.warningBannerActions}>
            <Button variant="secondary" size="xs" onClick={handleOpenPlugins}>
              {t('plugin_resource.manage_plugins', { defaultValue: 'Manage Plugins' })}
            </Button>
            <Button
              variant="ghost"
              size="xs"
              onClick={handleDismissShimNotice}
              aria-label={t('common.close', { defaultValue: 'Close' })}
            >
              {t('common.close', { defaultValue: 'Close' })}
            </Button>
          </div>
        </div>
      ) : null}
      {!connected ? (
        <div className={styles.stateShell}>
          <EmptyState
            title={t('plugin_resource.unavailable')}
            description={t('notification.connection_required')}
          />
        </div>
      ) : !supportsPlugin ? (
        <div className={styles.stateShell}>
          <EmptyState
            title={t('plugin_resource.unavailable')}
            description={t('plugin_resource.unsupported_backend')}
          />
        </div>
      ) : loading && !loaded ? (
        <div className={styles.stateShell}>
          <div className={styles.loadingPanel}>
            <LoadingSpinner size={20} />
            <span>{t('common.loading')}</span>
          </div>
        </div>
      ) : catalogError && (!loaded || !resource) ? (
        <div className={styles.stateShell}>
          <EmptyState
            title={t('plugin_resource.unavailable')}
            description={catalogError}
            action={stateActions}
          />
        </div>
      ) : loaded && !pluginsEnabled ? (
        <div className={styles.stateShell}>
          <EmptyState
            title={t('plugin_resource.plugins_disabled', {
              defaultValue: 'Plugins are disabled',
            })}
            description={t('plugin_resource.plugins_disabled_desc', {
              defaultValue: 'Enable plugins in Plugin Management to access plugin pages.',
            })}
            action={stateActions}
          />
        </div>
      ) : unsupportedTarget ? (
        <div className={styles.stateShell}>
          <EmptyState
            title={t('plugin_resource.unsupported_target')}
            description={t('plugin_resource.unsupported_target_desc')}
            action={stateActions}
          />
        </div>
      ) : emptyTarget ? (
        <div className={styles.stateShell}>
          <EmptyState
            title={t('plugin_resource.empty_src')}
            description={t('plugin_resource.empty_src_desc')}
            action={stateActions}
          />
        </div>
      ) : !resource || !iframeSrc ? (
        <div className={styles.stateShell}>
          <EmptyState
            title={t('plugin_resource.not_found')}
            description={t('plugin_resource.not_found_desc')}
            action={stateActions}
          />
        </div>
      ) : (
        <iframe
          key={iframeSrc}
          ref={handleIframeRef}
          className={[styles.frame, nativeUiActive ? styles.frameNativeTransparent : '']
            .filter(Boolean)
            .join(' ')}
          style={{ colorScheme: resolvedTheme }}
          src={iframeSrc}
          title={resource.label}
          referrerPolicy="no-referrer"
          allow="clipboard-read; clipboard-write"
          onLoad={handleIframeLoad}
        />
      )}
    </div>
  );
}
