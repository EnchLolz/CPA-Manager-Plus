import {
  Suspense,
  lazy,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import { useTranslation } from 'react-i18next';
import type { ReactCodeMirrorRef } from '@uiw/react-codemirror';
import { parse as parseYaml, parseDocument } from 'yaml';
import { FloatingActionDock } from '@/components/common/FloatingActionDock';
import { PageControlBar } from '@/components/common/PageControlBar';
import { usePageTransitionLayer } from '@/components/common/PageTransitionLayer';
import { Button } from '@/components/ui/Button';
import { Input } from '@/components/ui/Input';
import { SegmentedTabs, type SegmentedTabItem } from '@/components/ui/SegmentedTabs';
import {
  IconCheck,
  IconChevronDown,
  IconChevronUp,
  IconRefreshCw,
  IconSearch,
  IconX,
} from '@/components/ui/icons';
import { useHeaderRefresh } from '@/hooks/useHeaderRefresh';
import { VisualConfigEditor } from '@/components/config/VisualConfigEditor';
import type { ApiKeyMutation } from '@/components/config/ApiKeysCardEditor';
import { DiffModal } from '@/components/config/DiffModal';
import { useMediaQuery } from '@/hooks/useMediaQuery';
import { extractApiKeysTextFromYaml, useVisualConfig } from '@/hooks/useVisualConfig';
import {
  useNotificationStore,
  useAuthStore,
  useThemeStore,
  useConfigStore,
  useUsageServiceStore,
} from '@/stores';
import { configFileApi } from '@/services/api/configFile';
import { apiKeysApi } from '@/services/api/apiKeys';
import {
  getUsageServiceErrorCode,
  isUsageServiceId,
  normalizeUsageServiceBase,
  usageServiceApi,
  type CPAUsageConfig,
  type ManagerConfig,
  type ManagerConfigResponse,
} from '@/services/api/usageService';
import { detectApiBaseFromLocation } from '@/utils/connection';
import { ManagerConfigPanel } from './components/ManagerConfigPanel';
import styles from './ConfigPage.module.scss';

type ConfigEditorTab = 'visual' | 'source' | 'manager';
export type ManagerBindingStatus = 'unknown' | 'unconfigured' | 'matched';

const MANAGER_COLLECTOR_DEFAULT = {
  enabled: true,
  collectorMode: 'auto',
  queue: 'usage',
  popSide: 'right',
  batchSize: 100,
  pollIntervalMs: 500,
  queryLimit: 50000,
  tlsSkipVerify: false,
};

const CONFIG_TAB_STORAGE_KEY = 'config-management:tab';
const YAML_EFFECTIVE_PARSE_OPTIONS = { merge: true } as const;

const getConfigTabStorage = (): Pick<Storage, 'getItem' | 'setItem'> | null => {
  try {
    if (typeof window !== 'undefined' && window.localStorage) {
      return window.localStorage;
    }
  } catch {
    // Fall through to the global binding when window.localStorage is inaccessible.
  }
  try {
    if (typeof localStorage !== 'undefined') {
      return localStorage;
    }
  } catch {
    // Ignore inaccessible global localStorage.
  }
  return null;
};

const readStoredConfigTab = (): ConfigEditorTab => {
  const storage = getConfigTabStorage();
  if (!storage) return 'visual';
  try {
    const saved = storage.getItem(CONFIG_TAB_STORAGE_KEY);
    if (saved === 'visual' || saved === 'source' || saved === 'manager') return saved;
  } catch {
    // Ignore storage read failures and use the default tab.
  }
  return 'visual';
};

const writeStoredConfigTab = (tab: ConfigEditorTab): void => {
  const storage = getConfigTabStorage();
  if (!storage) return;
  try {
    storage.setItem(CONFIG_TAB_STORAGE_KEY, tab);
  } catch {
    // Ignore storage quota or private-browsing failures.
  }
};

// eslint-disable-next-line react-refresh/only-export-components
export function resolveManagerRequestAuthKey({
  panelHostedByUsageService,
  managementKey,
}: {
  panelHostedByUsageService: boolean | null;
  managementKey: string;
}): string {
  if (panelHostedByUsageService === true) {
    return managementKey.trim();
  }
  return '';
}

// eslint-disable-next-line react-refresh/only-export-components
export function resolveManagerBindingStatus({
  panelHostedByUsageService,
}: {
  panelHostedByUsageService: boolean | null;
}): ManagerBindingStatus {
  if (panelHostedByUsageService === null) return 'unknown';
  if (panelHostedByUsageService === true) return 'matched';
  return 'unconfigured';
}

// eslint-disable-next-line react-refresh/only-export-components
export function resolveManagerSaveState({
  panelHostedByUsageService,
  managerDirty,
}: {
  panelHostedByUsageService: boolean | null;
  managerDirty: boolean;
}): {
  adminKeyLoadPending: boolean;
  adminKeyOnlyPending: boolean;
  hasPendingSave: boolean;
  canSave: boolean;
} {
  const hasPendingSave = panelHostedByUsageService === true && managerDirty;

  return {
    adminKeyLoadPending: false,
    adminKeyOnlyPending: false,
    hasPendingSave,
    canSave: hasPendingSave,
  };
}

// eslint-disable-next-line react-refresh/only-export-components
export function resolveManagerCPAConnection({
  panelHostedByUsageService,
  managerConfig,
  cpaBaseUrlInput,
  managementKeyInput = '',
}: {
  panelHostedByUsageService: boolean | null;
  managerConfig: ManagerConfig | null;
  cpaBaseUrlInput?: string;
  managementKeyInput?: string;
}): ManagerConfig['cpaConnection'] {
  const savedConnection = managerConfig?.cpaConnection;
  const nextCPABaseUrl =
    cpaBaseUrlInput === undefined ? savedConnection?.cpaBaseUrl || '' : cpaBaseUrlInput.trim();
  const nextManagementKey = managementKeyInput.trim();
  const managementKeyConfigured = Boolean(
    savedConnection?.managementKeyConfigured || savedConnection?.managementKey
  );
  const sanitizedConnection: ManagerConfig['cpaConnection'] = {
    cpaBaseUrl: nextCPABaseUrl,
    managementKeyConfigured,
  };

  if (panelHostedByUsageService === true) {
    return {
      ...sanitizedConnection,
      ...(nextManagementKey ? { managementKey: nextManagementKey } : {}),
    };
  }

  return sanitizedConnection;
}

function parseManagerPositiveIntegerInput(value: string): number | null {
  const trimmed = value.trim();
  if (!/^\d+$/.test(trimmed)) return null;
  const parsed = Number(trimmed);
  if (!Number.isFinite(parsed) || parsed <= 0) return null;
  return Math.floor(parsed);
}

function resolveManagerPositiveIntegerBaseline(
  value: number | undefined,
  fallback: number
): number {
  return Number.isFinite(value) && value && value > 0 ? Math.floor(value) : fallback;
}

function managerPositiveIntegerInputChanged(
  input: string,
  savedValue: number | undefined,
  fallback: number
): boolean {
  const parsed = parseManagerPositiveIntegerInput(input);
  if (parsed === null) return true;
  return parsed !== resolveManagerPositiveIntegerBaseline(savedValue, fallback);
}

// eslint-disable-next-line react-refresh/only-export-components
export function resolveManagerFormDirty({
  managerConfig,
  cpaBaseUrlInput,
  managementKeyInput = '',
  requestMonitoringEnabled,
  collectorMode,
  pollIntervalMs,
  batchSize,
  queryLimit,
  queue,
  popSide,
  tlsSkipVerify,
  isEmbeddedRuntime = false,
}: {
  managerConfig: ManagerConfig | null;
  cpaBaseUrlInput: string;
  managementKeyInput?: string;
  requestMonitoringEnabled: boolean;
  collectorMode: string;
  pollIntervalMs: string;
  batchSize: string;
  queryLimit: string;
  queue?: string;
  popSide?: string;
  tlsSkipVerify?: boolean;
  isEmbeddedRuntime?: boolean;
}): boolean {
  if (!managerConfig) return false;

  const savedConnection = managerConfig.cpaConnection;
  const savedCollector = managerConfig.collector ?? MANAGER_COLLECTOR_DEFAULT;
  const savedCPABase = normalizeUsageServiceBase(savedConnection?.cpaBaseUrl || '');
  const nextCPABase = normalizeUsageServiceBase(cpaBaseUrlInput || '');
  if (savedCPABase !== nextCPABase) return true;

  const nextManagementKey = managementKeyInput.trim();
  if (nextManagementKey) return true;

  if (requestMonitoringEnabled !== (savedCollector.enabled !== false)) return true;
  const savedCollectorMode =
    savedCollector.collectorMode || MANAGER_COLLECTOR_DEFAULT.collectorMode;
  if (
    !isEmbeddedRuntime &&
    (collectorMode || MANAGER_COLLECTOR_DEFAULT.collectorMode) !== savedCollectorMode
  ) {
    return true;
  }
  if (queue !== undefined && queue.trim() !== (savedCollector.queue || MANAGER_COLLECTOR_DEFAULT.queue)) {
    return true;
  }
  if (
    !isEmbeddedRuntime &&
    popSide !== undefined &&
    (popSide || MANAGER_COLLECTOR_DEFAULT.popSide) !==
      (savedCollector.popSide || MANAGER_COLLECTOR_DEFAULT.popSide)
  ) {
    return true;
  }
  if (
    !isEmbeddedRuntime &&
    tlsSkipVerify !== undefined &&
    Boolean(tlsSkipVerify) !== Boolean(savedCollector.tlsSkipVerify)
  ) {
    return true;
  }

  return (
    (!isEmbeddedRuntime &&
      managerPositiveIntegerInputChanged(
        pollIntervalMs,
        savedCollector.pollIntervalMs,
        MANAGER_COLLECTOR_DEFAULT.pollIntervalMs
      )) ||
    managerPositiveIntegerInputChanged(
      batchSize,
      savedCollector.batchSize,
      MANAGER_COLLECTOR_DEFAULT.batchSize
    ) ||
    managerPositiveIntegerInputChanged(
      queryLimit,
      savedCollector.queryLimit,
      MANAGER_COLLECTOR_DEFAULT.queryLimit
    )
  );
}

function isManagerAuthErrorCode(code: string): boolean {
  return code === 'invalid_admin_key' || code === 'invalid_management_key';
}

// API-key persistence is allowed alongside ordinary Visual drafts, but not alongside
// an unsaved Source draft or another operation that could write the same config state.
// eslint-disable-next-line react-refresh/only-export-components
export function resolveApiKeyOperationBlockReason({
  sourceDirty,
  saving,
  managerSaving,
  apiKeyMutationInFlight,
  diffModalOpen,
}: {
  sourceDirty: boolean;
  saving: boolean;
  managerSaving: boolean;
  apiKeyMutationInFlight: boolean;
  diffModalOpen: boolean;
}): 'source_config_dirty' | 'api_key_operation_busy' | null {
  if (saving || managerSaving || apiKeyMutationInFlight || diffModalOpen) {
    return 'api_key_operation_busy';
  }
  if (sourceDirty) return 'source_config_dirty';
  return null;
}

// CPA appends the replacement value when the old value is missing. Keep replace
// semantics explicit at the UI boundary so a stale edit cannot become a create.
export type ApiKeyReplacePreflightResult =
  | {
      ok: true;
      canonicalOldApiKey: string;
    }
  | {
      ok: false;
      reason: 'api_key_stale' | 'api_key_duplicate' | 'api_key_ambiguous';
    };

// eslint-disable-next-line react-refresh/only-export-components
export function resolveApiKeyReplacePreflight({
  currentKeys,
  oldApiKey,
  newApiKey,
}: {
  currentKeys: string[];
  oldApiKey: string;
  newApiKey: string;
}): ApiKeyReplacePreflightResult {
  const normalizedOldApiKey = oldApiKey.trim();
  const normalizedNewApiKey = newApiKey.trim();
  const matchingOldKeys = currentKeys.filter((key) => key.trim() === normalizedOldApiKey);
  if (matchingOldKeys.length === 0) {
    return { ok: false, reason: 'api_key_stale' };
  }
  if (matchingOldKeys.length > 1) {
    return { ok: false, reason: 'api_key_ambiguous' };
  }

  if (
    normalizedOldApiKey !== normalizedNewApiKey &&
    currentKeys.some((key) => key.trim() === normalizedNewApiKey)
  ) {
    return { ok: false, reason: 'api_key_duplicate' };
  }

  return { ok: true, canonicalOldApiKey: matchingOldKeys[0] };
}

// A stale source buffer must never be used as the payload for a config save.
// eslint-disable-next-line react-refresh/only-export-components
export function shouldBlockStaleSourceSave({
  activeTab,
  sourceSnapshotStale,
}: {
  activeTab: ConfigEditorTab;
  sourceSnapshotStale: boolean;
}): boolean {
  return activeTab === 'source' && sourceSnapshotStale;
}

// eslint-disable-next-line react-refresh/only-export-components
export function resolveOnlineApiKeysFallback({
  yamlApiKeysText,
  previousOnlineApiKeysText,
  previousYamlApiKeysText = null,
  allowRetainPreviousOnline = true,
}: {
  yamlApiKeysText: string | null;
  previousOnlineApiKeysText: string | null;
  previousYamlApiKeysText?: string | null;
  allowRetainPreviousOnline?: boolean;
}): {
  shouldCommit: boolean;
  nextApiKeysText: string;
  nextCachedOnlineApiKeysText: string | null;
} {
  // YAML failed to parse; preserve existing visual/online values rather than clobbering them.
  if (yamlApiKeysText === null) {
    return {
      shouldCommit: false,
      nextApiKeysText: previousOnlineApiKeysText ?? '',
      nextCachedOnlineApiKeysText: previousOnlineApiKeysText,
    };
  }

  // When /api-keys is temporarily unavailable and freshly loaded YAML holds client keys,
  // degrade to YAML and drop the stale online cache so clean switches retry /api-keys.
  if (yamlApiKeysText.trim() !== '') {
    return {
      shouldCommit: false,
      nextApiKeysText: yamlApiKeysText,
      nextCachedOnlineApiKeysText: null,
    };
  }

  // If YAML itself transitioned from non-empty client keys to empty (e.g. user cleared keys
  // in direct CPA mode) or the prior online snapshot was explicitly invalidated, never
  // resurrect the pre-change cached list.
  const yamlClearedClientKeys =
    previousYamlApiKeysText !== null && previousYamlApiKeysText.trim() !== '';
  if (!allowRetainPreviousOnline || yamlClearedClientKeys) {
    return {
      shouldCommit: false,
      nextApiKeysText: yamlApiKeysText,
      nextCachedOnlineApiKeysText: null,
    };
  }

  // When YAML omits or empties client keys (e.g. sanitized config.yaml), retain the
  // previously obtained online list instead of regressing to an empty state.
  if (previousOnlineApiKeysText !== null && previousOnlineApiKeysText.trim() !== '') {
    return {
      shouldCommit: true,
      nextApiKeysText: previousOnlineApiKeysText,
      nextCachedOnlineApiKeysText: previousOnlineApiKeysText,
    };
  }

  return {
    shouldCommit: false,
    nextApiKeysText: yamlApiKeysText,
    nextCachedOnlineApiKeysText: previousOnlineApiKeysText,
  };
}

// eslint-disable-next-line react-refresh/only-export-components
export function hasSourceDraftApiKeysOverride(
  draftYaml: string,
  baselineServerYaml: string
): boolean {
  const draftKeys = extractApiKeysTextFromYaml(draftYaml);
  if (draftKeys === null) return false;
  const serverKeys = extractApiKeysTextFromYaml(baselineServerYaml);
  if (serverKeys === null) {
    return draftKeys.trim() !== '';
  }
  return draftKeys !== serverKeys;
}

const LazyConfigSourceEditor = lazy(() => import('@/components/config/ConfigSourceEditor'));

function readCommercialModeFromYaml(yamlContent: string): boolean {
  try {
    const parsed = parseYaml(yamlContent, YAML_EFFECTIVE_PARSE_OPTIONS);
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return false;
    const root = parsed as Record<string, unknown>;
    const server =
      root.server && typeof root.server === 'object' && !Array.isArray(root.server)
        ? (root.server as Record<string, unknown>)
        : null;
    if (server && Object.prototype.hasOwnProperty.call(server, 'commercial-mode')) {
      return Boolean(server['commercial-mode']);
    }
    return Boolean(root['commercial-mode']);
  } catch {
    return false;
  }
}

function normalizeYamlForVisualDiff(yamlContent: string): string {
  try {
    const doc = parseDocument(yamlContent);
    return doc.toString({ indent: 2, lineWidth: 120, minContentWidth: 0 });
  } catch {
    return yamlContent;
  }
}

export function ConfigPage() {
  const { t } = useTranslation();
  const pageTransitionLayer = usePageTransitionLayer();
  const isCurrentLayer = pageTransitionLayer ? pageTransitionLayer.isCurrentLayer : true;
  const showNotification = useNotificationStore((state) => state.showNotification);
  const showConfirmation = useNotificationStore((state) => state.showConfirmation);
  const connectionStatus = useAuthStore((state) => state.connectionStatus);
  const managementKey = useAuthStore((state) => state.managementKey);
  const authenticatedApiBase = useAuthStore((state) => state.apiBase);
  const serverVersion = useAuthStore((state) => state.serverVersion);
  const serverCommit = useAuthStore((state) => state.serverCommit);
  const resolvedTheme = useThemeStore((state) => state.resolvedTheme);
  const setUsageServiceConfig = useUsageServiceStore((state) => state.setUsageServiceConfig);
  const isMobile = useMediaQuery('(max-width: 768px)');

  const {
    visualValues,
    visualDirty,
    visualParseError,
    visualValidationErrors,
    visualHasPayloadValidationErrors,
    loadVisualValuesFromYaml,
    applyVisualChangesToYaml,
    setVisualValues,
    commitApiKeysText,
  } = useVisualConfig({ serverVersion, serverCommit });

  const [activeTab, setActiveTab] = useState<ConfigEditorTab>(() => readStoredConfigTab());

  const [content, setContent] = useState('');
  const [sourceConfigLoaded, setSourceConfigLoaded] = useState(false);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [apiKeyMutationInFlight, setApiKeyMutationInFlight] = useState(false);
  const [sourceSnapshotStale, setSourceSnapshotStale] = useState(false);
  const [error, setError] = useState('');
  const [dirty, setDirty] = useState(false);
  const [diffModalOpen, setDiffModalOpen] = useState(false);
  const [serverYaml, setServerYaml] = useState('');
  const [mergedYaml, setMergedYaml] = useState('');
  const [previewServerYaml, setPreviewServerYaml] = useState('');
  const [previewTab, setPreviewTab] = useState<ConfigEditorTab>('visual');
  const [managerConfig, setManagerConfig] = useState<ManagerConfig | null>(null);
  const [managerConfigSource, setManagerConfigSource] = useState('');
  const [managerRuntimeMode, setManagerRuntimeMode] = useState<'embedded' | 'external' | ''>('');
  const [managerCPAUsage, setManagerCPAUsage] = useState<CPAUsageConfig | null>(null);
  const [managerLoading, setManagerLoading] = useState(false);
  const [managerSaving, setManagerSaving] = useState(false);
  const [managerError, setManagerError] = useState('');
  const [managerRequestMonitoringEnabled, setManagerRequestMonitoringEnabled] = useState(true);
  const [managerCPABaseInput, setManagerCPABaseInput] = useState('');
  const [managerCPAManagementKeyInput, setManagerCPAManagementKeyInput] = useState('');
  const [managerCPAManagementKeyVisible, setManagerCPAManagementKeyVisible] = useState(false);
  const [panelHostedByUsageService, setPanelHostedByUsageService] = useState<boolean | null>(null);
  const [managerCollectorMode, setManagerCollectorMode] = useState(
    MANAGER_COLLECTOR_DEFAULT.collectorMode
  );
  const [managerPollIntervalMs, setManagerPollIntervalMs] = useState(
    String(MANAGER_COLLECTOR_DEFAULT.pollIntervalMs)
  );
  const [managerBatchSize, setManagerBatchSize] = useState(
    String(MANAGER_COLLECTOR_DEFAULT.batchSize)
  );
  const [managerQueryLimit, setManagerQueryLimit] = useState(
    String(MANAGER_COLLECTOR_DEFAULT.queryLimit)
  );
  const [managerQueue, setManagerQueue] = useState(MANAGER_COLLECTOR_DEFAULT.queue);
  const [managerPopSide, setManagerPopSide] = useState(MANAGER_COLLECTOR_DEFAULT.popSide);
  const [managerTlsSkipVerify, setManagerTlsSkipVerify] = useState(false);

  // Search state
  const [searchQuery, setSearchQuery] = useState('');
  const [searchResults, setSearchResults] = useState<{ current: number; total: number }>({
    current: 0,
    total: 0,
  });
  const [lastSearchedQuery, setLastSearchedQuery] = useState('');
  const [isControlBarStuck, setIsControlBarStuck] = useState(false);
  const workspaceShellRef = useRef<HTMLDivElement | null>(null);
  const previousActiveTabRef = useRef<ConfigEditorTab>(activeTab);
  const editorRef = useRef<ReactCodeMirrorRef | null>(null);
  const mountedRef = useRef(true);
  const dirtyRef = useRef(false);
  const loadingRef = useRef(true);
  const savingRef = useRef(false);
  const managerSavingRef = useRef(false);
  const apiKeyMutationInFlightRef = useRef(false);
  const sourceSnapshotStaleRef = useRef(false);
  const previewServerYamlRef = useRef('');
  const onlineApiKeysTextRef = useRef<string | null>(null);
  const onlineApiKeysStaleRef = useRef(false);
  const loadSeqRef = useRef(0);
  const apiKeysSyncVersionRef = useRef(0);
  const tabSwitchSeqRef = useRef(0);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      loadingRef.current = false;
      loadSeqRef.current += 1;
      apiKeysSyncVersionRef.current += 1;
      tabSwitchSeqRef.current += 1;
    };
  }, []);

  useLayoutEffect(() => {
    const shell = workspaceShellRef.current;
    if (!shell || typeof shell.querySelector !== 'function') return undefined;

    const controlBar = shell.querySelector<HTMLElement>('[data-testid="config-control-bar"]');
    if (!controlBar) return undefined;

    const contentScroller =
      typeof document !== 'undefined' && typeof document.querySelector === 'function'
        ? document.querySelector<HTMLElement>('.content')
        : null;
    const syncControlBarMetrics = () => {
      if (typeof window === 'undefined' || typeof window.getComputedStyle !== 'function') {
        return;
      }
      const barStyle = window.getComputedStyle(controlBar);
      const isSticky = barStyle.position === 'sticky';
      const height = Math.ceil(controlBar.getBoundingClientRect().height);
      shell.style.setProperty('--config-control-bar-height', isSticky && height > 0 ? `${height}px` : '0px');

      if (!isSticky) {
        setIsControlBarStuck((prev) => (prev ? false : prev));
        return;
      }

      const topOffset = Number.parseFloat(barStyle.top);
      const stickyThreshold = Number.isFinite(topOffset) ? topOffset : 72;
      const barTop = controlBar.getBoundingClientRect().top;
      const scrolled =
        (contentScroller ? contentScroller.scrollTop : 0) > 4 || window.scrollY > 4;
      const nextStuck = scrolled && barTop <= stickyThreshold + 1;
      setIsControlBarStuck((prev) => (prev === nextStuck ? prev : nextStuck));
    };

    syncControlBarMetrics();

    const resizeObserver =
      typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(syncControlBarMetrics);
    resizeObserver?.observe(controlBar);

    window.addEventListener('resize', syncControlBarMetrics);
    window.addEventListener('scroll', syncControlBarMetrics, { passive: true });
    contentScroller?.addEventListener('scroll', syncControlBarMetrics, { passive: true });

    return () => {
      resizeObserver?.disconnect();
      window.removeEventListener('resize', syncControlBarMetrics);
      window.removeEventListener('scroll', syncControlBarMetrics);
      contentScroller?.removeEventListener('scroll', syncControlBarMetrics);
    };
  }, [activeTab]);

  useEffect(() => {
    if (previousActiveTabRef.current === activeTab) return;
    previousActiveTabRef.current = activeTab;
    if (!isCurrentLayer) return;

    const shell = workspaceShellRef.current;
    const contentScroller =
      (typeof shell?.closest === 'function' ? shell.closest<HTMLElement>('.content') : null) ??
      (typeof document !== 'undefined' && typeof document.querySelector === 'function'
        ? document.querySelector<HTMLElement>('.content')
        : null);
    if (contentScroller && contentScroller.scrollTop > 0) {
      contentScroller.scrollTo({ top: 0, behavior: 'auto' });
    } else if (
      typeof window !== 'undefined' &&
      typeof window.scrollTo === 'function' &&
      window.scrollY > 0
    ) {
      window.scrollTo({ top: 0, behavior: 'auto' });
    }
  }, [activeTab, isCurrentLayer]);

  const updateDirty = useCallback((nextDirty: boolean) => {
    dirtyRef.current = nextDirty;
    setDirty(nextDirty);
  }, []);

  const updatePreviewServerYaml = useCallback((yaml: string) => {
    const prevYaml = previewServerYamlRef.current;
    if (prevYaml) {
      const prevKeys = extractApiKeysTextFromYaml(prevYaml);
      const nextKeys = extractApiKeysTextFromYaml(yaml);
      if (
        prevKeys !== null &&
        nextKeys !== null &&
        prevKeys !== nextKeys &&
        onlineApiKeysTextRef.current !== nextKeys
      ) {
        onlineApiKeysTextRef.current = null;
        onlineApiKeysStaleRef.current = true;
      }
    }
    previewServerYamlRef.current = yaml;
    setPreviewServerYaml(yaml);
  }, []);

  const updateSourceSnapshotStale = useCallback((stale: boolean) => {
    sourceSnapshotStaleRef.current = stale;
    setSourceSnapshotStale(stale);
  }, []);

  const invalidateOnlineApiKeysCache = useCallback(() => {
    apiKeysSyncVersionRef.current += 1;
    onlineApiKeysTextRef.current = null;
    onlineApiKeysStaleRef.current = true;
  }, []);

  const commitOnlineApiKeys = useCallback(
    (keys: string[]) => {
      const nextText = keys.join('\n');
      apiKeysSyncVersionRef.current += 1;
      onlineApiKeysTextRef.current = nextText;
      onlineApiKeysStaleRef.current = false;
      commitApiKeysText(nextText);
    },
    [commitApiKeysText]
  );

  const fetchOnlineApiKeysSafely = useCallback(async (): Promise<
    { ok: true; keys: string[] } | { ok: false }
  > => {
    try {
      const keys = await apiKeysApi.list();
      return { ok: true, keys };
    } catch {
      return { ok: false };
    }
  }, []);

  const reconcileOnlineApiKeysForYaml = useCallback(
    (
      yamlContent: string,
      apiKeysResult: { ok: true; keys: string[] } | { ok: false },
      options?: { previousYaml?: string; allowRetainPreviousOnline?: boolean }
    ) => {
      if (apiKeysResult.ok) {
        commitOnlineApiKeys(apiKeysResult.keys);
        return;
      }
      const fallback = resolveOnlineApiKeysFallback({
        yamlApiKeysText: extractApiKeysTextFromYaml(yamlContent),
        previousOnlineApiKeysText: onlineApiKeysTextRef.current,
        previousYamlApiKeysText: options?.previousYaml
          ? extractApiKeysTextFromYaml(options.previousYaml)
          : null,
        allowRetainPreviousOnline: options?.allowRetainPreviousOnline ?? true,
      });
      onlineApiKeysTextRef.current = fallback.nextCachedOnlineApiKeysText;
      onlineApiKeysStaleRef.current = true;
      if (fallback.shouldCommit) {
        commitApiKeysText(fallback.nextApiKeysText);
      }
    },
    [commitApiKeysText, commitOnlineApiKeys]
  );

  const scheduleOnlineApiKeysReconcile = useCallback(
    ({
      yamlContent,
      previousYaml,
      apiKeysPromise,
      expectedLoadSeq,
      expectedKeySyncVersion,
      allowRetainPreviousOnline = true,
      abortWhileSaving = false,
    }: {
      yamlContent: string;
      previousYaml?: string;
      apiKeysPromise: Promise<{ ok: true; keys: string[] } | { ok: false }>;
      expectedLoadSeq: number;
      expectedKeySyncVersion: number;
      allowRetainPreviousOnline?: boolean;
      abortWhileSaving?: boolean;
    }) => {
      const parsedYamlKeys = extractApiKeysTextFromYaml(yamlContent);
      const previousYamlKeys = previousYaml ? extractApiKeysTextFromYaml(previousYaml) : null;
      const yamlClearedClientKeys =
        previousYamlKeys !== null &&
        previousYamlKeys.trim() !== '' &&
        parsedYamlKeys !== null &&
        parsedYamlKeys.trim() === '';
      const canRetainPrevious = allowRetainPreviousOnline && !yamlClearedClientKeys;
      if (expectedKeySyncVersion !== apiKeysSyncVersionRef.current) {
        if (
          parsedYamlKeys !== null &&
          parsedYamlKeys.trim() === '' &&
          onlineApiKeysTextRef.current !== null &&
          onlineApiKeysTextRef.current.trim() !== ''
        ) {
          commitApiKeysText(onlineApiKeysTextRef.current);
        }
        return;
      }

      // Mark cached online keys stale until this scheduled /api-keys refresh succeeds;
      // if fresh YAML already supplies non-empty client keys (or clears previous keys),
      // drop the pre-refresh cache immediately so aborted/pending refreshes cannot
      // re-apply outdated keys on subsequent tab switches.
      onlineApiKeysStaleRef.current = true;
      if (!canRetainPrevious || (parsedYamlKeys !== null && parsedYamlKeys.trim() !== '')) {
        onlineApiKeysTextRef.current = null;
      } else if (
        parsedYamlKeys !== null &&
        parsedYamlKeys.trim() === '' &&
        onlineApiKeysTextRef.current !== null &&
        onlineApiKeysTextRef.current.trim() !== ''
      ) {
        commitApiKeysText(onlineApiKeysTextRef.current);
      }

      void apiKeysPromise.then((apiKeysResult) => {
        if (
          !mountedRef.current ||
          expectedLoadSeq !== loadSeqRef.current ||
          expectedKeySyncVersion !== apiKeysSyncVersionRef.current ||
          dirtyRef.current ||
          apiKeyMutationInFlightRef.current ||
          (abortWhileSaving && savingRef.current)
        ) {
          return;
        }
        reconcileOnlineApiKeysForYaml(yamlContent, apiKeysResult, {
          previousYaml,
          allowRetainPreviousOnline: canRetainPrevious,
        });
      });
    },
    [commitApiKeysText, reconcileOnlineApiKeysForYaml]
  );
  const disableControls = connectionStatus !== 'connected';
  const showManagerTab = panelHostedByUsageService === true;
  const isManagerTab = activeTab === 'manager' && showManagerTab;
  const showManagerTabPlaceholder = activeTab === 'manager' && !showManagerTab;
  const sourceDirty = dirty || visualDirty;
  const hasVisualModeError = !!visualParseError;
  const hasVisualValidationErrors =
    activeTab === 'visual' &&
    (Object.values(visualValidationErrors).some(Boolean) || visualHasPayloadValidationErrors);
  const managerRetentionSeconds =
    managerCPAUsage?.redisUsageQueueRetentionSeconds ||
    Number(visualValues.redisUsageQueueRetentionSeconds) ||
    60;
  const detectedPanelBase = useMemo(() => {
    // Full Web embeds the existing Manager page below Fresh's authenticated
    // Public API namespace. Prefer that verified bridge for Manager/usage
    // probes; falling back to the browser origin preserves standalone Panel
    // and ordinary Manager deployments.
    if (/\/api\/v2\/cpamp$/i.test(authenticatedApiBase.trim())) {
      return normalizeUsageServiceBase(authenticatedApiBase);
    }
    return detectApiBaseFromLocation();
  }, [authenticatedApiBase]);
  const managerCollectorModeOptions = useMemo(
    () => [
      { value: 'auto', label: t('config_management.manager.collector_mode_auto') },
      { value: 'http', label: t('config_management.manager.collector_mode_http') },
      { value: 'resp', label: t('config_management.manager.collector_mode_resp') },
      { value: 'subscribe', label: t('config_management.manager.collector_mode_subscribe') },
    ],
    [t]
  );
  const getUsageServiceDisplayError = useCallback(
    (error: unknown, fallbackKey: string) => {
      const code = getUsageServiceErrorCode(error);
      if (code) {
        return t(`usage_service_errors.${code}`, {
          defaultValue: t('usage_service_errors.request_failed'),
        });
      }
      if (error instanceof Error && error.name !== 'UsageServiceApiError' && error.message) {
        return error.message;
      }
      return t(fallbackKey);
    },
    [t]
  );
  const managerConfigSourceLabel = useMemo(() => {
    switch (managerConfigSource) {
      case 'env':
        return t('config_management.manager.config_source_env');
      case 'db':
        return t('config_management.manager.config_source_db');
      default:
        return t('config_management.manager.config_source_none');
    }
  }, [managerConfigSource, t]);
  const managerBoundCPABase = normalizeUsageServiceBase(
    managerConfig?.cpaConnection?.cpaBaseUrl || ''
  );

  const loadConfig = useCallback(async () => {
    const loadSeq = ++loadSeqRef.current;
    const keySyncVersion = ++apiKeysSyncVersionRef.current;
    tabSwitchSeqRef.current += 1;
    loadingRef.current = true;
    setLoading(true);
    setError('');
    const previousYaml = previewServerYamlRef.current;
    const apiKeysPromise = fetchOnlineApiKeysSafely();
    try {
      const data = await configFileApi.fetchConfigYaml();
      if (!mountedRef.current || loadSeq !== loadSeqRef.current) {
        return;
      }
      setContent(data);
      updateDirty(false);
      setDiffModalOpen(false);
      setServerYaml(data);
      setMergedYaml(data);
      updatePreviewServerYaml(data);
      updateSourceSnapshotStale(false);
      setSourceConfigLoaded(true);
      loadVisualValuesFromYaml(data);
      scheduleOnlineApiKeysReconcile({
        yamlContent: data,
        previousYaml,
        apiKeysPromise,
        expectedLoadSeq: loadSeq,
        expectedKeySyncVersion: keySyncVersion,
        abortWhileSaving: true,
      });
    } catch (err: unknown) {
      if (!mountedRef.current || loadSeq !== loadSeqRef.current) {
        return;
      }
      setError(getUsageServiceDisplayError(err, 'config_management.status_load_failed'));
    } finally {
      if (mountedRef.current && loadSeq === loadSeqRef.current) {
        loadingRef.current = false;
        setLoading(false);
      }
    }
  }, [
    fetchOnlineApiKeysSafely,
    getUsageServiceDisplayError,
    loadVisualValuesFromYaml,
    scheduleOnlineApiKeysReconcile,
    updateDirty,
    updatePreviewServerYaml,
    updateSourceSnapshotStale,
  ]);

  useEffect(() => {
    if (activeTab === 'manager') {
      loadingRef.current = false;
      setLoading(false);
      return;
    }
    if (sourceConfigLoaded) return;
    void loadConfig();
  }, [activeTab, loadConfig, sourceConfigLoaded]);
  useEffect(() => {
    let cancelled = false;
    const detectUsageServiceHost = async () => {
      try {
        const info = await usageServiceApi.getInfo(detectedPanelBase, managementKey);
        if (!cancelled) {
          setPanelHostedByUsageService(isUsageServiceId(info.service));
        }
      } catch {
        if (!cancelled) {
          setPanelHostedByUsageService(false);
        }
      }
    };
    void detectUsageServiceHost();
    return () => {
      cancelled = true;
    };
  }, [detectedPanelBase, managementKey]);

  useEffect(() => {
    if (panelHostedByUsageService !== false || activeTab !== 'manager') return;
    tabSwitchSeqRef.current += 1;
    setActiveTab('visual');
  }, [activeTab, panelHostedByUsageService]);

  const resolveManagerServiceBase = useCallback(() => {
    if (panelHostedByUsageService) {
      return normalizeUsageServiceBase(detectedPanelBase);
    }
    return '';
  }, [detectedPanelBase, panelHostedByUsageService]);

  const managerServiceTarget = resolveManagerServiceBase();
  const isEmbeddedRuntime = managerRuntimeMode === 'embedded';
  const managerRuntimeModeLabel =
    managerRuntimeMode === 'embedded'
      ? t('config_management.manager.runtime_embedded')
      : managerRuntimeMode === 'external'
        ? t('config_management.manager.runtime_external')
        : panelHostedByUsageService === true
          ? t('config_management.manager.runtime_embedded')
          : t('config_management.manager.runtime_external');
  const managerDirty = useMemo(
    () =>
      resolveManagerFormDirty({
        managerConfig,
        cpaBaseUrlInput: managerCPABaseInput,
        managementKeyInput: managerCPAManagementKeyInput,
        requestMonitoringEnabled: managerRequestMonitoringEnabled,
        collectorMode: managerCollectorMode,
        pollIntervalMs: managerPollIntervalMs,
        batchSize: managerBatchSize,
        queryLimit: managerQueryLimit,
        queue: managerQueue,
        popSide: managerPopSide,
        tlsSkipVerify: managerTlsSkipVerify,
        isEmbeddedRuntime,
      }),
    [
      managerBatchSize,
      managerCPABaseInput,
      managerCPAManagementKeyInput,
      managerCollectorMode,
      managerConfig,
      managerPollIntervalMs,
      managerPopSide,
      managerQueryLimit,
      managerQueue,
      managerRequestMonitoringEnabled,
      managerTlsSkipVerify,
      isEmbeddedRuntime,
    ]
  );
  const managerSaveState = resolveManagerSaveState({
    panelHostedByUsageService,
    managerDirty,
  });
  const managerHasPendingSave = managerSaveState.hasPendingSave;
  const managerCanSave = managerSaveState.canSave;
  const isDirty = isManagerTab ? managerHasPendingSave : sourceDirty;
  const hasUnsavedChanges = isDirty || saving || managerSaving;

  const beginApiKeyOperation = useCallback(() => {
    const blockReason = resolveApiKeyOperationBlockReason({
      sourceDirty: dirty || dirtyRef.current,
      saving: savingRef.current || saving || loadingRef.current,
      managerSaving: managerSavingRef.current || managerSaving,
      apiKeyMutationInFlight: apiKeyMutationInFlightRef.current,
      diffModalOpen,
    });
    if (blockReason) {
      const error = new Error(
        t(
          blockReason === 'source_config_dirty'
            ? 'config_management.visual.api_keys.source_dirty_guard'
            : 'config_management.visual.api_keys.operation_busy'
        )
      ) as Error & { code?: string };
      error.code = blockReason;
      throw error;
    }

    tabSwitchSeqRef.current += 1;
    apiKeyMutationInFlightRef.current = true;
    setApiKeyMutationInFlight(true);
  }, [diffModalOpen, dirty, managerSaving, saving, t]);

  const endApiKeyOperation = useCallback(() => {
    apiKeyMutationInFlightRef.current = false;
    setApiKeyMutationInFlight(false);
  }, []);

  const refreshCleanSourceSnapshot = useCallback(async () => {
    // A clean source buffer is a server snapshot, so refresh it after CPA updates.
    // Never rewrite a source draft that the user has already changed.
    if (dirtyRef.current) {
      updateSourceSnapshotStale(true);
      return false;
    }
    try {
      const latestYaml = await configFileApi.fetchConfigYaml();
      if (!mountedRef.current) {
        return false;
      }
      if (dirtyRef.current) {
        updateSourceSnapshotStale(true);
        return false;
      }
      setContent(latestYaml);
      setServerYaml(latestYaml);
      setMergedYaml(latestYaml);
      updatePreviewServerYaml(latestYaml);
      updateSourceSnapshotStale(false);
      return true;
    } catch {
      if (!mountedRef.current) {
        return false;
      }
      // The canonical API-key list has already been obtained. Keep the successful
      // API-key mutation, but prevent a stale source buffer from being saved later.
      updateSourceSnapshotStale(true);
      return false;
    }
  }, [updatePreviewServerYaml, updateSourceSnapshotStale]);

  const persistApiKeyMutation = useCallback(
    async (mutation: ApiKeyMutation): Promise<string[]> => {
      if (!apiKeyMutationInFlightRef.current) {
        const error = new Error(t('config_management.visual.api_keys.operation_busy')) as Error & {
          code?: string;
        };
        error.code = 'api_key_operation_busy';
        throw error;
      }
      if (dirty || dirtyRef.current) {
        const error = new Error(
          t('config_management.visual.api_keys.source_dirty_guard')
        ) as Error & { code?: string };
        error.code = 'source_config_dirty';
        throw error;
      }

      if (mutation.type === 'create') {
        const normalizedApiKey = mutation.apiKey.trim();
        const currentKeys = await apiKeysApi.list();
        if (currentKeys.some((key) => key.trim() === normalizedApiKey)) {
          commitOnlineApiKeys(currentKeys);
          await refreshCleanSourceSnapshot();
          const error = new Error(
            t('config_management.visual.api_keys.error_duplicate')
          ) as Error & { code?: string };
          error.code = 'api_key_duplicate';
          throw error;
        }
        invalidateOnlineApiKeysCache();
        updateSourceSnapshotStale(true);
        try {
          await apiKeysApi.replace([...currentKeys, normalizedApiKey]);
        } catch (cause) {
          const error = new Error(
            t('config_management.visual.api_keys.mutation_outcome_unknown')
          ) as Error & { cause?: unknown; code?: string };
          error.code = 'api_key_mutation_outcome_unknown';
          error.cause = cause;
          throw error;
        }
      } else if (mutation.type === 'replace') {
        const normalizedOldApiKey = mutation.oldApiKey.trim();
        const normalizedNewApiKey = mutation.newApiKey.trim();
        const currentKeys = await apiKeysApi.list();
        const preflightError = resolveApiKeyReplacePreflight({
          currentKeys,
          oldApiKey: normalizedOldApiKey,
          newApiKey: normalizedNewApiKey,
        });
        if (!preflightError.ok) {
          commitOnlineApiKeys(currentKeys);
          await refreshCleanSourceSnapshot();
          const messageKey =
            preflightError.reason === 'api_key_stale'
              ? 'config_management.visual.api_keys.stale_key_refreshed'
              : preflightError.reason === 'api_key_duplicate'
                ? 'config_management.visual.api_keys.error_duplicate'
                : 'config_management.visual.api_keys.state_refresh_failed';
          const error = new Error(t(messageKey)) as Error & { code?: string };
          error.code = preflightError.reason;
          throw error;
        }
        invalidateOnlineApiKeysCache();
        updateSourceSnapshotStale(true);
        try {
          await apiKeysApi.replaceValue(preflightError.canonicalOldApiKey, normalizedNewApiKey);
        } catch (cause) {
          const error = new Error(
            t('config_management.visual.api_keys.mutation_outcome_unknown')
          ) as Error & { cause?: unknown; code?: string };
          error.code = 'api_key_mutation_outcome_unknown';
          error.cause = cause;
          throw error;
        }
      } else {
        invalidateOnlineApiKeysCache();
        updateSourceSnapshotStale(true);
        try {
          await apiKeysApi.deleteValue(mutation.apiKey.trim());
        } catch (cause) {
          const error = new Error(
            t('config_management.visual.api_keys.mutation_outcome_unknown')
          ) as Error & { cause?: unknown; code?: string };
          error.code = 'api_key_mutation_outcome_unknown';
          error.cause = cause;
          throw error;
        }
      }

      let canonicalKeys: string[];
      try {
        canonicalKeys = await apiKeysApi.list();
      } catch (error) {
        const refreshError = new Error(
          t('config_management.visual.api_keys.state_refresh_failed')
        ) as Error & { cause?: unknown; code?: string };
        refreshError.code = 'api_key_state_refresh_failed';
        refreshError.cause = error;
        throw refreshError;
      }
      if (mountedRef.current) {
        commitOnlineApiKeys(canonicalKeys);
      }
      await refreshCleanSourceSnapshot();
      return canonicalKeys;
    },
    [
      commitOnlineApiKeys,
      dirty,
      invalidateOnlineApiKeysCache,
      refreshCleanSourceSnapshot,
      t,
      updateSourceSnapshotStale,
    ]
  );

  const refreshApiKeys = useCallback(async (): Promise<string[]> => {
    if (!apiKeyMutationInFlightRef.current) {
      const error = new Error(t('config_management.visual.api_keys.operation_busy')) as Error & {
        code?: string;
      };
      error.code = 'api_key_operation_busy';
      throw error;
    }
    if (dirty || dirtyRef.current) {
      const error = new Error(
        t('config_management.visual.api_keys.source_dirty_guard')
      ) as Error & { code?: string };
      error.code = 'source_config_dirty';
      throw error;
    }
    const canonicalKeys = await apiKeysApi.list();
    if (mountedRef.current) {
      commitOnlineApiKeys(canonicalKeys);
    }
    await refreshCleanSourceSnapshot();
    return canonicalKeys;
  }, [commitOnlineApiKeys, dirty, refreshCleanSourceSnapshot, t]);
  const syncEmbeddedManagerBootstrap = useCallback(
    (serviceBase: string) => {
      if (panelHostedByUsageService !== true) return;
      const normalized = normalizeUsageServiceBase(serviceBase);
      if (!normalized) return;
      setUsageServiceConfig(
        { enabled: true, serviceBase: normalized },
        { panelBase: detectedPanelBase, panelHostMode: 'manager_embedded' }
      );
    },
    [detectedPanelBase, panelHostedByUsageService, setUsageServiceConfig]
  );

  const applyManagerConfigResponse = useCallback((response: ManagerConfigResponse) => {
    const receivedConnection = response.config.cpaConnection;
    const nextRuntimeMode =
      response.runtimeMode === 'embedded' || response.runtimeMode === 'external'
        ? response.runtimeMode
        : '';
    const embeddedMode = nextRuntimeMode === 'embedded';
    const receivedCollector = response.config.collector ?? MANAGER_COLLECTOR_DEFAULT;
    const nextConfig: ManagerConfig = {
      ...response.config,
      cpaConnection: {
        cpaBaseUrl: receivedConnection?.cpaBaseUrl || '',
        managementKeyConfigured: Boolean(
          receivedConnection?.managementKeyConfigured || receivedConnection?.managementKey
        ),
      },
      collector: embeddedMode
        ? {
            ...receivedCollector,
            collectorMode: 'subscribe',
          }
        : receivedCollector,
    };
    const collector = nextConfig.collector ?? MANAGER_COLLECTOR_DEFAULT;

    setManagerConfig(nextConfig);
    setManagerConfigSource(response.source || '');
    setManagerRuntimeMode(nextRuntimeMode);
    setManagerCPAUsage(response.cpaUsage ?? null);
    setManagerRequestMonitoringEnabled(collector.enabled !== false);
    setManagerCPABaseInput(nextConfig.cpaConnection?.cpaBaseUrl || '');
    setManagerCollectorMode(
      embeddedMode ? 'subscribe' : collector.collectorMode || MANAGER_COLLECTOR_DEFAULT.collectorMode
    );
    setManagerPollIntervalMs(
      String(collector.pollIntervalMs || MANAGER_COLLECTOR_DEFAULT.pollIntervalMs)
    );
    setManagerBatchSize(String(collector.batchSize || MANAGER_COLLECTOR_DEFAULT.batchSize));
    setManagerQueryLimit(String(collector.queryLimit || MANAGER_COLLECTOR_DEFAULT.queryLimit));
    setManagerQueue(collector.queue || MANAGER_COLLECTOR_DEFAULT.queue);
    setManagerPopSide(collector.popSide || MANAGER_COLLECTOR_DEFAULT.popSide);
    setManagerTlsSkipVerify(Boolean(collector.tlsSkipVerify));
    setManagerCPAManagementKeyInput('');
    setManagerCPAManagementKeyVisible(false);
  }, []);

  const loadManagerConfig = useCallback(async () => {
    const serviceBase = resolveManagerServiceBase();
    const requestAuthKey = resolveManagerRequestAuthKey({
      panelHostedByUsageService,
      managementKey,
    });
    if (!serviceBase) {
      setManagerError('');
      setManagerConfig(null);
      setManagerCPAUsage(null);
      setManagerConfigSource('');
      setManagerRuntimeMode('');
      setManagerCPABaseInput('');
      return;
    }
    if (!requestAuthKey) {
      setManagerError(t('config_management.manager.admin_key_required'));
      return;
    }
    setManagerLoading(true);
    setManagerError('');
    try {
      const response = await usageServiceApi.getManagerConfig(serviceBase, requestAuthKey);
      applyManagerConfigResponse(response);
      syncEmbeddedManagerBootstrap(serviceBase);
    } catch (error: unknown) {
      const code = getUsageServiceErrorCode(error);
      if (isManagerAuthErrorCode(code)) {
        setManagerError(t('config_management.manager.admin_key_required'));
      } else {
        setManagerError(
          getUsageServiceDisplayError(error, 'config_management.manager.load_failed')
        );
      }
    } finally {
      setManagerLoading(false);
    }
  }, [
    applyManagerConfigResponse,
    getUsageServiceDisplayError,
    managementKey,
    panelHostedByUsageService,
    resolveManagerServiceBase,
    syncEmbeddedManagerBootstrap,
    t,
  ]);

  const readManagerPositiveInteger = useCallback(
    (value: string, label: string) => {
      const trimmed = value.trim();
      if (!/^\d+$/.test(trimmed)) {
        throw new Error(
          t('config_management.manager.number_invalid', {
            label,
          })
        );
      }
      const parsed = Number(trimmed);
      if (!Number.isFinite(parsed) || parsed <= 0) {
        throw new Error(
          t('config_management.manager.number_invalid', {
            label,
          })
        );
      }
      return Math.floor(parsed);
    },
    [t]
  );

  useEffect(() => {
    if (activeTab !== 'visual' || !visualParseError) return;

    tabSwitchSeqRef.current += 1;
    setActiveTab('source');
    writeStoredConfigTab('source');
    showNotification(
      t('config_management.visual_mode_unavailable_detail', { message: visualParseError }),
      'error'
    );
  }, [activeTab, showNotification, t, visualParseError]);

  useEffect(() => {
    if (activeTab !== 'manager') return;
    void loadManagerConfig();
  }, [activeTab, loadManagerConfig]);

  const handleConfirmSave = async () => {
    if (
      shouldBlockStaleSourceSave({
        activeTab,
        sourceSnapshotStale: sourceSnapshotStale || sourceSnapshotStaleRef.current,
      })
    ) {
      showNotification(t('notification.refresh_failed'), 'error');
      return;
    }
    if (savingRef.current || managerSavingRef.current || apiKeyMutationInFlightRef.current) {
      return;
    }
    loadSeqRef.current += 1;
    tabSwitchSeqRef.current += 1;
    savingRef.current = true;
    setSaving(true);
    try {
      const previousYaml = previewServerYamlRef.current;
      const latestServerYaml = await configFileApi.fetchConfigYaml();
      if (!mountedRef.current) return;
      if (latestServerYaml !== previewServerYaml) {
        const nextMergedYaml =
          previewTab === 'visual' ? applyVisualChangesToYaml(latestServerYaml) : mergedYaml;
        const nextServerYaml =
          previewTab === 'visual' ? normalizeYamlForVisualDiff(latestServerYaml) : latestServerYaml;

        updatePreviewServerYaml(latestServerYaml);
        setServerYaml(nextServerYaml);
        setMergedYaml(nextMergedYaml);

        if (nextServerYaml === nextMergedYaml) {
          const syncLoadSeq = ++loadSeqRef.current;
          const keySyncVersion = ++apiKeysSyncVersionRef.current;
          const apiKeysPromise = fetchOnlineApiKeysSafely();
          updateDirty(false);
          setDiffModalOpen(false);
          setContent(latestServerYaml);
          loadVisualValuesFromYaml(latestServerYaml);
          scheduleOnlineApiKeysReconcile({
            yamlContent: latestServerYaml,
            previousYaml,
            apiKeysPromise,
            expectedLoadSeq: syncLoadSeq,
            expectedKeySyncVersion: keySyncVersion,
          });
          showNotification(t('config_management.diff.no_changes'), 'info');
        }
        return;
      }

      const previousCommercialMode = readCommercialModeFromYaml(latestServerYaml);
      const nextCommercialMode = readCommercialModeFromYaml(mergedYaml);
      const commercialModeChanged = previousCommercialMode !== nextCommercialMode;

      const preSaveServerKeys = extractApiKeysTextFromYaml(latestServerYaml);
      const savedYamlKeys = extractApiKeysTextFromYaml(mergedYaml);
      const saveChangedClientApiKeys =
        preSaveServerKeys !== null &&
        savedYamlKeys !== null &&
        preSaveServerKeys !== savedYamlKeys;

      await configFileApi.saveConfigYaml(mergedYaml);
      if (saveChangedClientApiKeys) {
        invalidateOnlineApiKeysCache();
      }
      const postSaveLoadSeq = ++loadSeqRef.current;
      const keySyncVersion = ++apiKeysSyncVersionRef.current;
      const postSaveApiKeysPromise = fetchOnlineApiKeysSafely();
      const latestContent = await configFileApi.fetchConfigYaml();
      if (!mountedRef.current) return;

      updateDirty(false);
      setDiffModalOpen(false);
      setContent(latestContent);
      setServerYaml(latestContent);
      setMergedYaml(latestContent);
      updatePreviewServerYaml(latestContent);
      updateSourceSnapshotStale(false);
      loadVisualValuesFromYaml(latestContent);
      scheduleOnlineApiKeysReconcile({
        yamlContent: latestContent,
        previousYaml: latestServerYaml,
        apiKeysPromise: postSaveApiKeysPromise,
        expectedLoadSeq: postSaveLoadSeq,
        expectedKeySyncVersion: keySyncVersion,
        allowRetainPreviousOnline: !saveChangedClientApiKeys,
      });
      // Keep the global config store in sync so sidebar / other pages reflect YAML changes immediately.
      try {
        await useConfigStore.getState().fetchConfig(undefined, true);
      } catch (refreshError: unknown) {
        if (!mountedRef.current) return;
        const message =
          refreshError instanceof Error
            ? refreshError.message
            : typeof refreshError === 'string'
              ? refreshError
              : '';
        showNotification(
          `${t('notification.refresh_failed')}${message ? `: ${message}` : ''}`,
          'error'
        );
      }
      if (!mountedRef.current) return;

      showNotification(t('config_management.save_success'), 'success');
      if (commercialModeChanged) {
        showNotification(t('notification.commercial_mode_restart_required'), 'warning');
      }
    } catch (err: unknown) {
      if (!mountedRef.current) return;
      const message = err instanceof Error ? err.message : '';
      showNotification(`${t('notification.save_failed')}: ${message}`, 'error');
    } finally {
      savingRef.current = false;
      if (mountedRef.current) {
        setSaving(false);
      }
    }
  };

  const saveManagerConfigPayload = useCallback(
    async (serviceBase: string, nextConfig: ManagerConfig, requestAuthKey: string) => {
      const response = await usageServiceApi.saveManagerConfig(
        serviceBase,
        nextConfig,
        requestAuthKey
      );
      applyManagerConfigResponse(response);
      setUsageServiceConfig(
        {
          enabled: true,
          serviceBase,
        },
        {
          panelBase: detectedPanelBase,
          panelHostMode: 'manager_embedded',
        }
      );
      showNotification(t('config_management.manager.save_success'), 'success');
    },
    [applyManagerConfigResponse, detectedPanelBase, setUsageServiceConfig, showNotification, t]
  );

  const handleManagerSave = async () => {
    if (managerSavingRef.current || apiKeyMutationInFlightRef.current) return;
    if (disableControls) return;
    if (panelHostedByUsageService !== true) return;
    const serviceBase = resolveManagerServiceBase();
    if (!serviceBase) {
      showNotification(t('config_management.manager.service_base_required'), 'warning');
      return;
    }
    const requestAuthKey = resolveManagerRequestAuthKey({
      panelHostedByUsageService,
      managementKey,
    });
    if (!requestAuthKey) {
      showNotification(t('config_management.manager.admin_key_required'), 'warning');
      return;
    }
    try {
      const effectiveCollectorMode = isEmbeddedRuntime ? 'subscribe' : managerCollectorMode;
      const pollIntervalMs =
        !isEmbeddedRuntime && managerRequestMonitoringEnabled
          ? readManagerPositiveInteger(
              managerPollIntervalMs,
              t('config_management.manager.poll_interval_ms')
            )
          : resolveManagerPositiveIntegerBaseline(
              managerConfig?.collector?.pollIntervalMs,
              MANAGER_COLLECTOR_DEFAULT.pollIntervalMs
            );
      const batchSize = managerRequestMonitoringEnabled
        ? readManagerPositiveInteger(managerBatchSize, t('config_management.manager.batch_size'))
        : MANAGER_COLLECTOR_DEFAULT.batchSize;
      const queryLimit = managerRequestMonitoringEnabled
        ? readManagerPositiveInteger(managerQueryLimit, t('config_management.manager.query_limit'))
        : MANAGER_COLLECTOR_DEFAULT.queryLimit;
      if (
        !isEmbeddedRuntime &&
        managerRequestMonitoringEnabled &&
        pollIntervalMs > managerRetentionSeconds * 1000
      ) {
        showNotification(t('config_management.manager.poll_interval_retention_error'), 'error');
        return;
      }
      const cpaConnection = resolveManagerCPAConnection({
        panelHostedByUsageService,
        managerConfig,
        cpaBaseUrlInput: managerCPABaseInput,
        managementKeyInput: managerCPAManagementKeyInput,
      });
      const nextConfig: ManagerConfig = {
        ...(managerConfig ?? {
          cpaConnection,
          collector: MANAGER_COLLECTOR_DEFAULT,
          externalUsageService: {
            enabled: false,
            serviceBase: '',
          },
        }),
        cpaConnection,
        collector: {
          ...(managerConfig?.collector ?? MANAGER_COLLECTOR_DEFAULT),
          enabled: managerRequestMonitoringEnabled,
          collectorMode: effectiveCollectorMode,
          queue: managerQueue.trim() || MANAGER_COLLECTOR_DEFAULT.queue,
          popSide: isEmbeddedRuntime
            ? managerConfig?.collector?.popSide || MANAGER_COLLECTOR_DEFAULT.popSide
            : managerPopSide || MANAGER_COLLECTOR_DEFAULT.popSide,
          pollIntervalMs,
          batchSize,
          queryLimit,
          tlsSkipVerify: isEmbeddedRuntime
            ? Boolean(managerConfig?.collector?.tlsSkipVerify)
            : managerTlsSkipVerify,
        },
        externalUsageService: {
          enabled: false,
          serviceBase: '',
        },
      };
      const savedCPABase = normalizeUsageServiceBase(
        managerConfig?.cpaConnection?.cpaBaseUrl || ''
      );
      const nextCPABase = normalizeUsageServiceBase(cpaConnection.cpaBaseUrl || '');
      const cpaBaseChanged = savedCPABase !== nextCPABase;
      const managementKeyChanged = managerCPAManagementKeyInput.trim() !== '';
      const cpaConnectionChanged = cpaBaseChanged || managementKeyChanged;

      if (cpaBaseChanged && sourceDirty) {
        showNotification(t('config_management.manager.cpa_switch_unsaved_config'), 'warning');
        return;
      }

      const runSave = async (notifyOnError: boolean) => {
        if (managerSavingRef.current || apiKeyMutationInFlightRef.current) return;
        managerSavingRef.current = true;
        setManagerSaving(true);
        let requestStarted = false;
        try {
          requestStarted = true;
          await saveManagerConfigPayload(serviceBase, nextConfig, requestAuthKey);
          if (cpaBaseChanged) {
            window.location.reload();
          }
        } catch (error: unknown) {
          if (cpaBaseChanged && requestStarted) {
            if (notifyOnError) {
              const message = getUsageServiceDisplayError(
                error,
                'usage_service_errors.request_failed'
              );
              showNotification(
                `${t('notification.save_failed')}${message ? `: ${message}` : ''}`,
                'error'
              );
            }
            window.location.reload();
            return;
          }
          if (notifyOnError) {
            const message = getUsageServiceDisplayError(
              error,
              'usage_service_errors.request_failed'
            );
            showNotification(
              `${t('notification.save_failed')}${message ? `: ${message}` : ''}`,
              'error'
            );
          }
          throw error;
        } finally {
          managerSavingRef.current = false;
          setManagerSaving(false);
        }
      };

      if (cpaConnectionChanged) {
        showConfirmation({
          title: t('config_management.manager.cpa_connection_risk_title'),
          message: t('config_management.manager.cpa_connection_risk_message', {
            currentBase: savedCPABase || t('config_management.manager.not_bound'),
            nextBase: nextCPABase || t('config_management.manager.not_bound'),
          }),
          confirmText: t('config_management.manager.cpa_connection_risk_confirm'),
          cancelText: t('common.cancel'),
          variant: 'danger',
          onConfirm: () => runSave(true),
        });
        return;
      }

      await runSave(false);
    } catch (error: unknown) {
      setManagerSaving(false);
      const message = getUsageServiceDisplayError(error, 'usage_service_errors.request_failed');
      showNotification(`${t('notification.save_failed')}${message ? `: ${message}` : ''}`, 'error');
    }
  };

  const handleSave = async () => {
    if (isManagerTab) {
      await handleManagerSave();
      return;
    }

    if (savingRef.current || managerSavingRef.current || apiKeyMutationInFlightRef.current) {
      return;
    }

    if (
      shouldBlockStaleSourceSave({
        activeTab,
        sourceSnapshotStale: sourceSnapshotStale || sourceSnapshotStaleRef.current,
      })
    ) {
      showNotification(t('notification.refresh_failed'), 'error');
      return;
    }

    if (activeTab === 'visual' && visualParseError) {
      showNotification(t('config_management.visual_mode_save_blocked'), 'error');
      return;
    }

    loadSeqRef.current += 1;
    tabSwitchSeqRef.current += 1;
    savingRef.current = true;
    setSaving(true);
    try {
      const previousYaml = previewServerYamlRef.current;
      const latestServerYaml = await configFileApi.fetchConfigYaml();
      if (!mountedRef.current) return;
      const visualBaseYaml = dirty ? content : latestServerYaml;
      if (activeTab !== 'source') {
        const latestDocument = parseDocument(latestServerYaml);
        if (latestDocument.errors.length > 0) {
          showNotification(
            t('config_management.visual_mode_latest_yaml_invalid', {
              message:
                latestDocument.errors[0]?.message ??
                t('config_management.visual_mode_save_blocked'),
            }),
            'error'
          );
          return;
        }

        if (visualBaseYaml !== latestServerYaml) {
          const visualBaseDocument = parseDocument(visualBaseYaml);
          if (visualBaseDocument.errors.length > 0) {
            showNotification(
              t('config_management.visual_mode_latest_yaml_invalid', {
                message:
                  visualBaseDocument.errors[0]?.message ??
                  t('config_management.visual_mode_save_blocked'),
              }),
              'error'
            );
            return;
          }
        }
      }

      // In source mode, save exactly what the user edited. In visual mode, preserve
      // unsaved source edits as the visual patch base so backend-only fields survive.
      const nextMergedYaml =
        activeTab === 'source' ? content : applyVisualChangesToYaml(visualBaseYaml);

      // In visual mode, applyVisualChangesToYaml re-serializes YAML via parseDocument → toString,
      // which may reformat comments/whitespace. Normalize the server YAML through the same pipeline
      // so the diff only shows actual value changes, not cosmetic reformatting.
      let diffOriginal = latestServerYaml;
      if (activeTab !== 'source') {
        diffOriginal = normalizeYamlForVisualDiff(latestServerYaml);
      }

      if (diffOriginal === nextMergedYaml) {
        const syncLoadSeq = ++loadSeqRef.current;
        const keySyncVersion = ++apiKeysSyncVersionRef.current;
        const apiKeysPromise = fetchOnlineApiKeysSafely();
        updateDirty(false);
        setContent(latestServerYaml);
        setServerYaml(latestServerYaml);
        setMergedYaml(nextMergedYaml);
        updatePreviewServerYaml(latestServerYaml);
        updateSourceSnapshotStale(false);
        loadVisualValuesFromYaml(latestServerYaml);
        scheduleOnlineApiKeysReconcile({
          yamlContent: latestServerYaml,
          previousYaml,
          apiKeysPromise,
          expectedLoadSeq: syncLoadSeq,
          expectedKeySyncVersion: keySyncVersion,
        });
        showNotification(t('config_management.diff.no_changes'), 'info');
        return;
      }

      setServerYaml(diffOriginal);
      setMergedYaml(nextMergedYaml);
      updatePreviewServerYaml(latestServerYaml);
      setPreviewTab(activeTab);
      setDiffModalOpen(true);
    } catch (err: unknown) {
      if (!mountedRef.current) return;
      const message = err instanceof Error ? err.message : '';
      showNotification(`${t('notification.save_failed')}: ${message}`, 'error');
    } finally {
      savingRef.current = false;
      if (mountedRef.current) {
        setSaving(false);
      }
    }
  };

  const handleChange = useCallback(
    (value: string) => {
      loadSeqRef.current += 1;
      tabSwitchSeqRef.current += 1;
      setContent(value);
      updateDirty(true);
    },
    [updateDirty]
  );

  const handleTabChange = useCallback(
    async (tab: ConfigEditorTab) => {
      if (tab === activeTab) return;
      if (apiKeyMutationInFlightRef.current || managerSavingRef.current || savingRef.current) {
        return;
      }
      if (tab === 'manager') {
        loadSeqRef.current += 1;
        tabSwitchSeqRef.current += 1;
        loadingRef.current = false;
        setActiveTab(tab);
        writeStoredConfigTab(tab);
        return;
      }
      if (loadingRef.current) {
        return;
      }

      const tabSwitchSeq = ++tabSwitchSeqRef.current;

      if (!sourceConfigLoaded) {
        setActiveTab(tab);
        writeStoredConfigTab(tab);
        return;
      }

      if (tab === 'source') {
        if (sourceSnapshotStaleRef.current) {
          const loadSeq = ++loadSeqRef.current;
          try {
            const latestYaml = await configFileApi.fetchConfigYaml();
            if (
              !mountedRef.current ||
              tabSwitchSeq !== tabSwitchSeqRef.current ||
              loadSeq !== loadSeqRef.current ||
              savingRef.current ||
              managerSavingRef.current ||
              apiKeyMutationInFlightRef.current
            ) {
              return;
            }
            if (dirtyRef.current) {
              updateSourceSnapshotStale(true);
              showNotification(t('notification.refresh_failed'), 'error');
              return;
            }
            setContent(latestYaml);
            setServerYaml(latestYaml);
            setMergedYaml(latestYaml);
            updatePreviewServerYaml(latestYaml);
            updateSourceSnapshotStale(false);

            if (visualDirty) {
              try {
                const nextContent = applyVisualChangesToYaml(latestYaml);
                if (nextContent !== latestYaml) {
                  setContent(nextContent);
                  updateDirty(true);
                }
              } catch (transformError: unknown) {
                const message =
                  transformError instanceof Error ? transformError.message : '';
                showNotification(`${t('notification.save_failed')}: ${message}`, 'error');
                return;
              }
            }
          } catch {
            if (!mountedRef.current || tabSwitchSeq !== tabSwitchSeqRef.current) {
              return;
            }
            updateSourceSnapshotStale(true);
            showNotification(t('notification.refresh_failed'), 'error');
            return;
          }
        } else if (visualDirty) {
          // Only rewrite YAML when there are pending visual changes; otherwise preserve raw YAML + comments.
          try {
            const nextContent = applyVisualChangesToYaml(content);
            if (nextContent !== content) {
              setContent(nextContent);
              updateDirty(true);
            }
          } catch (transformError: unknown) {
            const message = transformError instanceof Error ? transformError.message : '';
            showNotification(`${t('notification.save_failed')}: ${message}`, 'error');
            return;
          }
        }
      } else {
        const result = loadVisualValuesFromYaml(content);
        if (!result.ok) {
          showNotification(
            t('config_management.visual_mode_unavailable_detail', { message: result.error }),
            'error'
          );
          return;
        }
        const baselineYaml = previewServerYamlRef.current;
        const sourceDraftOverridesApiKeys =
          dirtyRef.current && hasSourceDraftApiKeysOverride(content, baselineYaml);
        if (!sourceDraftOverridesApiKeys) {
          if (onlineApiKeysTextRef.current !== null && !onlineApiKeysStaleRef.current) {
            commitApiKeysText(onlineApiKeysTextRef.current);
          } else if (!dirtyRef.current) {
            const keySyncVersion = ++apiKeysSyncVersionRef.current;
            const apiKeysResult = await fetchOnlineApiKeysSafely();
            if (
              !mountedRef.current ||
              tabSwitchSeq !== tabSwitchSeqRef.current ||
              keySyncVersion !== apiKeysSyncVersionRef.current ||
              dirtyRef.current ||
              apiKeyMutationInFlightRef.current ||
              savingRef.current ||
              managerSavingRef.current
            ) {
              return;
            }
            reconcileOnlineApiKeysForYaml(content, apiKeysResult, {
              previousYaml: baselineYaml,
            });
          } else {
            const parsedDraftKeys = extractApiKeysTextFromYaml(content);
            if (
              onlineApiKeysTextRef.current !== null &&
              parsedDraftKeys !== null &&
              parsedDraftKeys.trim() === ''
            ) {
              commitApiKeysText(onlineApiKeysTextRef.current);
            }
          }
        }
      }

      setActiveTab(tab);
      writeStoredConfigTab(tab);
    },
    [
      activeTab,
      applyVisualChangesToYaml,
      commitApiKeysText,
      content,
      fetchOnlineApiKeysSafely,
      loadVisualValuesFromYaml,
      reconcileOnlineApiKeysForYaml,
      showNotification,
      sourceConfigLoaded,
      t,
      updateDirty,
      updatePreviewServerYaml,
      updateSourceSnapshotStale,
      visualDirty,
    ]
  );

  // Search functionality
  const performSearch = useCallback((query: string, direction: 'next' | 'prev' = 'next') => {
    if (!query || !editorRef.current?.view) return;

    const view = editorRef.current.view;
    const doc = view.state.doc.toString();
    const matches: number[] = [];
    const lowerQuery = query.toLowerCase();
    const lowerDoc = doc.toLowerCase();

    let pos = 0;
    while (pos < lowerDoc.length) {
      const index = lowerDoc.indexOf(lowerQuery, pos);
      if (index === -1) break;
      matches.push(index);
      pos = index + 1;
    }

    if (matches.length === 0) {
      setSearchResults({ current: 0, total: 0 });
      return;
    }

    // Find current match based on cursor position
    const selection = view.state.selection.main;
    const cursorPos = direction === 'prev' ? selection.from : selection.to;
    let currentIndex = 0;

    if (direction === 'next') {
      // Find next match after cursor
      for (let i = 0; i < matches.length; i++) {
        if (matches[i] > cursorPos) {
          currentIndex = i;
          break;
        }
        // If no match after cursor, wrap to first
        if (i === matches.length - 1) {
          currentIndex = 0;
        }
      }
    } else {
      // Find previous match before cursor
      for (let i = matches.length - 1; i >= 0; i--) {
        if (matches[i] < cursorPos) {
          currentIndex = i;
          break;
        }
        // If no match before cursor, wrap to last
        if (i === 0) {
          currentIndex = matches.length - 1;
        }
      }
    }

    const matchPos = matches[currentIndex];
    setSearchResults({ current: currentIndex + 1, total: matches.length });

    // Scroll to and select the match
    view.dispatch({
      selection: { anchor: matchPos, head: matchPos + query.length },
      scrollIntoView: true,
    });
    view.focus();
  }, []);

  const handleSearchChange = useCallback((value: string) => {
    setSearchQuery(value);
    // Do not auto-search on each keystroke. Clear previous results when query changes.
    if (!value) {
      setSearchResults({ current: 0, total: 0 });
      setLastSearchedQuery('');
    } else {
      setSearchResults({ current: 0, total: 0 });
    }
  }, []);

  const executeSearch = useCallback(
    (direction: 'next' | 'prev' = 'next') => {
      if (!searchQuery) return;
      setLastSearchedQuery(searchQuery);
      performSearch(searchQuery, direction);
    },
    [searchQuery, performSearch]
  );

  const handleSearchKeyDown = useCallback(
    (e: React.KeyboardEvent) => {
      if (e.key === 'Enter') {
        e.preventDefault();
        executeSearch(e.shiftKey ? 'prev' : 'next');
      }
    },
    [executeSearch]
  );

  const handlePrevMatch = useCallback(() => {
    if (!lastSearchedQuery) return;
    performSearch(lastSearchedQuery, 'prev');
  }, [lastSearchedQuery, performSearch]);

  const handleNextMatch = useCallback(() => {
    if (!lastSearchedQuery) return;
    performSearch(lastSearchedQuery, 'next');
  }, [lastSearchedQuery, performSearch]);


  // Status text
  const getStatusText = () => {
    if (isManagerTab) {
      if (disableControls) return t('config_management.status_disconnected');
      if (managerLoading) return t('config_management.status_loading');
      if (managerError) return t('config_management.status_load_failed');
      if (managerSaving) return t('config_management.status_saving');
      if (managerDirty) return t('config_management.status_dirty');
      return t('config_management.status_loaded');
    }
    if (showManagerTabPlaceholder) {
      return disableControls
        ? t('config_management.status_disconnected')
        : t('config_management.status_loading');
    }
    if (disableControls) return t('config_management.status_disconnected');
    if (loading) return t('config_management.status_loading');
    if (error) return t('config_management.status_load_failed');
    if (hasVisualModeError) return t('config_management.visual_mode_unavailable');
    if (hasVisualValidationErrors)
      return t('config_management.visual.validation.validation_blocked');
    if (saving) return t('config_management.status_saving');
    if (isDirty) return t('config_management.status_dirty');
    return t('config_management.status_loaded');
  };

  const getStatusClass = () => {
    if (isManagerTab) {
      if (managerError) return styles.error;
      if (managerDirty) return styles.modified;
      if (!managerLoading && !managerSaving) return styles.saved;
      return '';
    }
    if (showManagerTabPlaceholder) return '';
    if (error || hasVisualModeError || hasVisualValidationErrors) return styles.error;
    if (isDirty) return styles.modified;
    if (!loading && !saving) return styles.saved;
    return '';
  };

  const getFloatingStatusText = () => {
    if (isManagerTab) {
      if (!isMobile) return getStatusText();
      if (disableControls)
        return t('config_management.status_disconnected_short', { defaultValue: 'Disconnected' });
      if (managerLoading)
        return t('config_management.status_loading_short', { defaultValue: 'Loading' });
      if (managerError)
        return t('config_management.status_load_failed_short', { defaultValue: 'Failed' });
      if (managerSaving)
        return t('config_management.status_saving_short', { defaultValue: 'Saving' });
      if (managerDirty)
        return t('config_management.status_dirty_short', { defaultValue: 'Unsaved' });
      return t('config_management.status_loaded_short', { defaultValue: 'Loaded' });
    }
    if (showManagerTabPlaceholder) {
      if (!isMobile) return getStatusText();
      return disableControls
        ? t('config_management.status_disconnected_short', { defaultValue: 'Disconnected' })
        : t('config_management.status_loading_short', { defaultValue: 'Loading' });
    }
    if (!isMobile) return getStatusText();
    if (disableControls)
      return t('config_management.status_disconnected_short', { defaultValue: 'Disconnected' });
    if (loading) return t('config_management.status_loading_short', { defaultValue: 'Loading' });
    if (error) return t('config_management.status_load_failed_short', { defaultValue: 'Failed' });
    if (hasVisualModeError)
      return t('config_management.visual_mode_unavailable_short', { defaultValue: 'YAML issue' });
    if (hasVisualValidationErrors) return t('config_management.visual.validation_blocked_short');
    if (saving) return t('config_management.status_saving_short', { defaultValue: 'Saving' });
    if (isDirty) return t('config_management.status_dirty_short', { defaultValue: 'Unsaved' });
    return t('config_management.status_loaded_short', { defaultValue: 'Loaded' });
  };

  const handleReload = useCallback(() => {
    if (apiKeyMutationInFlightRef.current || savingRef.current || managerSavingRef.current) {
      return;
    }
    if (isManagerTab) {
      if (!managerDirty) {
        void loadManagerConfig();
        return;
      }
      showConfirmation({
        title: t('common.unsaved_changes_title'),
        message: t('config_management.reload_confirm_message'),
        confirmText: t('config_management.reload'),
        cancelText: t('common.cancel'),
        variant: 'danger',
        onConfirm: async () => {
          await loadManagerConfig();
        },
      });
      return;
    }

    if (!isDirty) {
      void loadConfig();
      return;
    }

    showConfirmation({
      title: t('common.unsaved_changes_title'),
      message: t('config_management.reload_confirm_message'),
      confirmText: t('config_management.reload'),
      cancelText: t('common.cancel'),
      variant: 'danger',
      onConfirm: async () => {
        await loadConfig();
      },
    });
  }, [isManagerTab, isDirty, loadConfig, loadManagerConfig, managerDirty, showConfirmation, t]);

  useHeaderRefresh(
    handleReload,
    isCurrentLayer &&
      !(isManagerTab ? managerLoading : loading) &&
      !saving &&
      !managerSaving &&
      !apiKeyMutationInFlight &&
      !diffModalOpen
  );

  const canConfigureRequestMonitoring =
    panelHostedByUsageService === true &&
    Boolean(
      managerServiceTarget &&
      managerCPABaseInput.trim() &&
      (managerCPAManagementKeyInput.trim() || managerConfig?.cpaConnection?.managementKeyConfigured)
    );
  const configEditorTabs = useMemo<ReadonlyArray<SegmentedTabItem<ConfigEditorTab>>>(
    () => [
      {
        id: 'visual',
        label: t('config_management.tabs.visual'),
        disabled: saving || loading || managerSaving || apiKeyMutationInFlight,
      },
      {
        id: 'source',
        label: t('config_management.tabs.source'),
        disabled: saving || loading || managerSaving || apiKeyMutationInFlight,
      },
      ...(showManagerTab
        ? [
            {
              id: 'manager' as const,
              label: t('config_management.tabs.manager'),
              disabled: managerSaving || managerLoading || apiKeyMutationInFlight,
            },
          ]
        : []),
    ],
    [apiKeyMutationInFlight, loading, managerLoading, managerSaving, saving, showManagerTab, t]
  );

  return (
    <div className={styles.container}>
      <div ref={workspaceShellRef} className={styles.workspaceShell}>
        <PageControlBar
          testId="config-control-bar"
          className={
            isControlBarStuck
              ? `${styles.stickyControlBar} ${styles.stickyControlBarStuck}`
              : styles.stickyControlBar
          }
          leading={
            <SegmentedTabs
              items={configEditorTabs}
              activeTab={activeTab}
              onChange={handleTabChange}
              ariaLabel={t('config_management.title')}
            />
          }
          actions={
            <>
              <div className={`${styles.statusBadge} ${getStatusClass()}`}>{getStatusText()}</div>
              <Button
                variant="secondary"
                size="sm"
                onClick={handleReload}
                disabled={
                  (isManagerTab ? managerLoading : loading) ||
                  saving ||
                  managerSaving ||
                  apiKeyMutationInFlight
                }
                title={t('config_management.reload')}
                aria-label={t('config_management.reload')}
              >
                <IconRefreshCw size={15} />
                {t('config_management.reload')}
              </Button>
            </>
          }
          toolbar={
            activeTab === 'source' ? (
              <div className={styles.sourceToolbar}>
                <div className={styles.searchInputWrapper}>
                  <Input
                    value={searchQuery}
                    onChange={(e) => handleSearchChange(e.target.value)}
                    onKeyDown={handleSearchKeyDown}
                    placeholder={t('config_management.search_placeholder')}
                    disabled={disableControls || loading}
                    className={
                      searchQuery
                        ? `${styles.searchInput} ${styles.searchInputHasQuery}`
                        : styles.searchInput
                    }
                    rightElement={
                      <div className={styles.searchRight}>
                        {searchQuery && lastSearchedQuery === searchQuery && (
                          <span className={styles.searchCount}>
                            {searchResults.total > 0
                              ? `${searchResults.current} / ${searchResults.total}`
                              : t('config_management.search_no_results')}
                          </span>
                        )}
                        {searchQuery ? (
                          <button
                            type="button"
                            className={styles.searchClearButton}
                            onClick={() => handleSearchChange('')}
                            disabled={disableControls || loading}
                            title={t('common.clear', { defaultValue: 'Clear' })}
                            aria-label={t('common.clear', { defaultValue: 'Clear' })}
                          >
                            <IconX size={14} />
                          </button>
                        ) : null}
                        <button
                          type="button"
                          className={styles.searchButton}
                          onClick={() => executeSearch('next')}
                          disabled={!searchQuery || disableControls || loading}
                          title={t('config_management.search_button')}
                        >
                          <IconSearch size={16} />
                        </button>
                      </div>
                    }
                  />
                </div>

                <div className={styles.searchActions}>
                  <Button
                    variant="secondary"
                    size="sm"
                    onClick={handlePrevMatch}
                    disabled={
                      !searchQuery || lastSearchedQuery !== searchQuery || searchResults.total === 0
                    }
                    title={t('config_management.search_prev')}
                  >
                    <IconChevronUp size={16} />
                  </Button>
                  <Button
                    variant="secondary"
                    size="sm"
                    onClick={handleNextMatch}
                    disabled={
                      !searchQuery || lastSearchedQuery !== searchQuery || searchResults.total === 0
                    }
                    title={t('config_management.search_next')}
                  >
                    <IconChevronDown size={16} />
                  </Button>
                </div>
              </div>
            ) : null
          }
        />

        <div className={styles.content}>
          {!isManagerTab && error && <div className="error-box">{error}</div>}
          {isManagerTab && managerError && <div className="error-box">{managerError}</div>}
          {!isManagerTab && !error && visualParseError && (
            <div className="error-box">
              {t('config_management.visual_mode_unavailable_detail', { message: visualParseError })}
            </div>
          )}

          {isManagerTab ? (
            <ManagerConfigPanel
              managerLoading={managerLoading}
              managerSaving={managerSaving}
              panelHostedByUsageService={panelHostedByUsageService}
              detectedPanelBase={detectedPanelBase}
              managerRuntimeModeLabel={managerRuntimeModeLabel}
              isEmbeddedRuntime={isEmbeddedRuntime}
              managerRuntimeMode={managerRuntimeMode}
              managerHasBoundCPAManagementKey={Boolean(
                managerConfig?.cpaConnection?.managementKeyConfigured
              )}
              managerCPABaseInput={managerCPABaseInput}
              managerCPAManagementKeyInput={managerCPAManagementKeyInput}
              managerCPAManagementKeyVisible={managerCPAManagementKeyVisible}
              managerBoundCPABase={managerBoundCPABase}
              disableControls={disableControls}
              canConfigureRequestMonitoring={canConfigureRequestMonitoring}
              managerRequestMonitoringEnabled={managerRequestMonitoringEnabled}
              managerCollectorMode={managerCollectorMode}
              managerCollectorModeOptions={managerCollectorModeOptions}
              managerPollIntervalMs={managerPollIntervalMs}
              managerBatchSize={managerBatchSize}
              managerQueryLimit={managerQueryLimit}
              managerQueue={managerQueue}
              managerPopSide={managerPopSide}
              managerTlsSkipVerify={managerTlsSkipVerify}
              managerRetentionSeconds={managerRetentionSeconds}
              managerConfigSourceLabel={managerConfigSourceLabel}
              managerUsageStatisticsEnabled={Boolean(managerCPAUsage?.usageStatisticsEnabled)}
              onRefresh={() => void loadManagerConfig()}
              onRequestMonitoringChange={(value) => {
                setManagerRequestMonitoringEnabled(value);
              }}
              onCPABaseInputChange={(value) => {
                setManagerCPABaseInput(value);
              }}
              onCPAManagementKeyInputChange={(value) => {
                setManagerCPAManagementKeyInput(value);
              }}
              onCPAManagementKeyClear={() => {
                setManagerCPAManagementKeyInput('');
                setManagerCPAManagementKeyVisible(false);
              }}
              onCPAManagementKeyVisibilityToggle={() => {
                setManagerCPAManagementKeyVisible((visible) => !visible);
              }}
              onCollectorModeChange={(value) => {
                setManagerCollectorMode(value);
              }}
              onPollIntervalMsChange={(value) => {
                setManagerPollIntervalMs(value);
              }}
              onBatchSizeChange={(value) => {
                setManagerBatchSize(value);
              }}
              onQueryLimitChange={(value) => {
                setManagerQueryLimit(value);
              }}
              onQueueChange={(value) => {
                setManagerQueue(value);
              }}
              onPopSideChange={(value) => {
                setManagerPopSide(value);
              }}
              onTlsSkipVerifyChange={(value) => {
                setManagerTlsSkipVerify(value);
              }}
            />
          ) : activeTab === 'visual' ? (
            <VisualConfigEditor
              values={visualValues}
              validationErrors={visualValidationErrors}
              hasPayloadValidationErrors={visualHasPayloadValidationErrors}
              disabled={
                disableControls ||
                loading ||
                saving ||
                managerSaving ||
                diffModalOpen ||
                apiKeyMutationInFlight
              }
              onChange={setVisualValues}
              onPersistApiKeyMutation={persistApiKeyMutation}
              onRefreshApiKeys={refreshApiKeys}
              onApiKeyOperationStart={beginApiKeyOperation}
              onApiKeyOperationEnd={endApiKeyOperation}
            />
          ) : activeTab === 'source' ? (
            <div className={styles.sourceWorkspace}>

              <div className={styles.editorWrapper}>
                <Suspense fallback={null}>
                  <LazyConfigSourceEditor
                    editorRef={editorRef}
                    value={content}
                    onChange={handleChange}
                    theme={resolvedTheme}
                    editable={
                      !disableControls &&
                      !loading &&
                      !saving &&
                      !managerSaving &&
                      !apiKeyMutationInFlight &&
                      !diffModalOpen
                    }
                    placeholder={t('config_management.editor_placeholder')}
                  />
                </Suspense>
              </div>
            </div>
          ) : showManagerTabPlaceholder ? (
            <div role="status">{t('common.loading')}</div>
          ) : null}
        </div>
      </div>

      <FloatingActionDock
        open={hasUnsavedChanges}
        variant="compact"
        ariaLabel={t('config_management.unsaved_changes', { defaultValue: 'Unsaved changes' })}
        leading={
          <span className={`${styles.dirtyDockLabel} ${getStatusClass()}`}>
            {getFloatingStatusText()}
          </span>
        }
      >
        {!isManagerTab ? (
          <Button
            variant="secondary"
            size="sm"
            onClick={handleSave}
            disabled={
              disableControls ||
              loading ||
              saving ||
              managerSaving ||
              apiKeyMutationInFlight ||
              !isDirty ||
              diffModalOpen ||
              (activeTab === 'visual' && hasVisualModeError)
            }
            title={t('config_management.diff.title')}
            aria-label={t('config_management.diff.title')}
          >
            {t('config_management.diff.title')}
          </Button>
        ) : null}
        <Button
          variant="secondary"
          size="sm"
          onClick={handleReload}
          disabled={
            (isManagerTab ? managerLoading : loading) ||
            saving ||
            managerSaving ||
            apiKeyMutationInFlight ||
            diffModalOpen
          }
          title={t('common.reset')}
          aria-label={t('common.reset')}
        >
          {t('common.reset')}
        </Button>
        <Button
          variant="primary"
          size="sm"
          onClick={handleSave}
          loading={isManagerTab ? managerSaving : saving}
          disabled={
            isManagerTab
              ? disableControls ||
                managerLoading ||
                managerSaving ||
                apiKeyMutationInFlight ||
                !managerCanSave
              : disableControls ||
                loading ||
                saving ||
                managerSaving ||
                apiKeyMutationInFlight ||
                !isDirty ||
                diffModalOpen ||
                hasVisualModeError ||
                hasVisualValidationErrors
          }
          title={t('config_management.save')}
          aria-label={t('config_management.save')}
        >
          <IconCheck size={14} />
          {t('config_management.save')}
        </Button>
      </FloatingActionDock>
      <DiffModal
        open={diffModalOpen}
        original={serverYaml}
        modified={mergedYaml}
        onConfirm={handleConfirmSave}
        onCancel={() => setDiffModalOpen(false)}
        loading={saving}
      />
    </div>
  );
}
