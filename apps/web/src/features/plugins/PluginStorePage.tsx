import {
  useRef,
  useCallback,
  useEffect,
  useLayoutEffect,
  useId,
  useMemo,
  useState,
  type ReactNode,
} from 'react';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router-dom';
import { PageControlBar } from '@/components/common/PageControlBar';
import { LocalizedPaginationFooter } from '@/components/common/LocalizedPaginationFooter';
import { Button } from '@/components/ui/Button';
import { EmptyState } from '@/components/ui/EmptyState';
import { Input } from '@/components/ui/Input';
import { WorkspaceCardsSkeleton } from '@/components/ui/Skeleton';
import { Modal } from '@/components/ui/Modal';
import { SegmentedTabs, type SegmentedTabItem } from '@/components/ui/SegmentedTabs';
import { Select } from '@/components/ui/Select';
import { ToggleSwitch } from '@/components/ui/ToggleSwitch';
import {
  IconDownload,
  IconExternalLink,
  IconGithub,
  IconPlugin,
  IconRefreshCw,
  IconSearch,
  IconSettings,
  IconShield,
  IconTrash2,
} from '@/components/ui/icons';
import { useClientPagination } from '@/hooks/list';
import { useHeaderRefresh } from '@/hooks/useHeaderRefresh';
import { pluginsApi, pluginStoreApi } from '@/services/api';
import type { ApiClientRequestScope } from '@/services/api/client';
import {
  pickLocalizedText,
  useAuthStore,
  useConfigStore,
  useNotificationStore,
  usePluginCatalogStore,
} from '@/stores';
import { getErrorMessage, isRecord } from '@/utils/helpers';
import { decodePlainHtmlEntities } from '@/utils/plainHtmlEntities';
import { resolveOwnedPluginImageURL } from '@/utils/pluginAssets';
import type {
  PluginCPAMPAdaptation,
  PluginStoreEntry,
  PluginStoreResponse,
  PluginStoreSourceStatus,
} from '@/types';
import {
  buildRepositoryURL,
  classifyPluginStoreOrigin,
  getPluginRepositorySlug,
  isCpampPluginStoreSource,
  isDefaultPluginStoreSource,
  isTrustedOfficialStorePlugin,
  notifyPluginResourcesChanged,
  PLUGIN_RESOURCES_SETTLE_REFRESH_DELAY_MS,
} from './pluginResources';
import {
  buildInstalledPluginsMap,
  CPAMP_NATIVE_CAPABILITY_CHIPS,
  filterStorePlugins,
  groupStorePluginsByShelf,
  isStoreEntryEffectiveInstalled,
  isStoreEntryEffectiveUpdate,
  resolveStoreEntryInstallConflict,
  sortStorePluginsByShelf,
  type StoreAdaptationFilter,
  type StoreEntryInstallConflict,
  type StoreShelf,
  type StoreSourceFilter,
} from './pluginStoreLogic';
import {
  isPluginPollingAbortError,
  isPluginStoreInstallSettled,
  pluginVersionMatches,
  waitForPluginStoreState,
} from './pluginPolling';
import { usePluginStoreLogos } from './usePluginStoreLogos';
import { PluginInstallGateModal } from './components/PluginInstallGateModal';
import {
  buildGitHubReleasesPageURL,
  fetchPluginReleaseVersions,
  isValidManualReleaseTag,
  supportsPluginVersionSelection,
  type PluginReleaseVersion,
} from './pluginReleaseVersions';
import {
  STORE_PAGE_SIZE_OPTIONS,
  readPluginStoreUiState,
  writePluginStoreUiState,
  type StoreStatusFilter,
} from './pluginStoreUiState';
import styles from './PluginStorePage.module.scss';

type InstallVersionMode = 'latest' | 'release' | 'manual';
const STORE_MAX_VISIBLE_TAGS = 4;

/** Maps the authoritative adaptation capability identifiers to compact chip labels. */
const ADAPTATION_CHIP_LABEL_KEYS: Record<string, string> = {
  'native-kit': 'plugin_store.adaptation_capability_native_ui',
  'host-bridge-v1': 'plugin_store.adaptation_capability_host_bridge',
  'drawer-tabs': 'plugin_store.adaptation_capability_drawer_tabs',
  'oauth-grid': 'plugin_store.adaptation_capability_oauth',
};

const SHELF_LABEL_KEYS: Record<StoreShelf, string> = {
  'cpamp-official': 'plugin_store.shelf_cpamp_official',
  'cpa-official': 'plugin_store.shelf_cpa_official',
  'cpamp-community': 'plugin_store.shelf_cpamp_community',
  custom: 'plugin_store.shelf_custom',
};

const buildAdaptationTooltip = (
  adaptation: PluginCPAMPAdaptation,
  t: (key: string, options?: Record<string, unknown>) => string,
  language: string
): string => {
  const capabilities = adaptation.capabilities
    .filter((capability) => capability in ADAPTATION_CHIP_LABEL_KEYS)
    .map((capability) => t(ADAPTATION_CHIP_LABEL_KEYS[capability]))
    .join(', ');
  const verifiedAt = formatReleaseDate(adaptation.verifiedAt, language) || adaptation.verifiedAt;
  if (adaptation.tier === 'native') {
    return t('plugin_store.adaptation_native_tooltip', {
      cpampVersion: adaptation.minCpampVersion || '—',
      cpaVersion: adaptation.minCpaVersion || '—',
      verifiedAt: verifiedAt || '—',
      capabilities: capabilities || '—',
    });
  }
  return t('plugin_store.adaptation_compatible_tooltip', {
    cpampVersion: adaptation.minCpampVersion || '—',
    version: adaptation.verifiedVersion || '—',
    verifiedAt: verifiedAt || '—',
  });
};

interface StoreLoadError {
  kind: 'unsupported' | 'registry' | 'generic';
  message: string;
}

type PluginStorePageProps = {
  active?: boolean;
  tabsControl?: ReactNode;
  onManageInstalled?: () => void;
};

const getErrorStatus = (error: unknown): number | undefined =>
  isRecord(error) && typeof error.status === 'number' ? error.status : undefined;

const getErrorDetailMessage = (error: unknown): string => {
  if (!isRecord(error) || !isRecord(error.details)) return '';
  const message = error.details.message;
  return typeof message === 'string' ? message.trim() : '';
};

const getErrorDetailCode = (error: unknown): string => {
  if (!isRecord(error) || !isRecord(error.details)) return '';
  const code = error.details.error;
  return typeof code === 'string' ? code.trim() : '';
};

const getErrorCode = (error: unknown): string => {
  if (!isRecord(error)) return '';
  const code = error.code;
  return typeof code === 'string' ? code.trim() : '';
};

const hasRestartRequired = (error: unknown) =>
  isRecord(error) && isRecord(error.data) && error.data.restart_required === true;

const getStoreEntryTitle = (entry: PluginStoreEntry) =>
  decodePlainHtmlEntities(entry.name).trim() || entry.id;
const getStoreEntryKey = (entry: PluginStoreEntry) =>
  entry.storeId || [entry.sourceId, entry.id].filter(Boolean).join('/') || entry.id;
const releaseVersionsCache = new Map<string, PluginReleaseVersion[]>();
const formatPluginVersion = (version: string) => {
  const trimmed = version.trim();
  if (!trimmed) return '';
  return /^v/i.test(trimmed) ? trimmed : `v${trimmed}`;
};

const formatReleaseDate = (value: string, locale: string) => {
  if (!value) return '';
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return '';
  return new Intl.DateTimeFormat(locale, {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
  }).format(date);
};

function StoreLogo({ src }: { src: string }) {
  const [failedSrc, setFailedSrc] = useState<string | null>(null);
  const showImage = Boolean(src) && failedSrc !== src;

  return showImage ? (
    <img src={src} alt="" onError={() => setFailedSrc(src)} />
  ) : (
    <IconPlugin size={18} />
  );
}

type PluginInstallOptionsModalProps = {
  entry: PluginStoreEntry | null;
  isUpdate: boolean;
  version: string;
  installing: boolean;
  onVersionChange: (version: string) => void;
  onClose: () => void;
  onConfirm: () => void | Promise<void>;
};

function PluginInstallOptionsModal({
  entry,
  isUpdate,
  version,
  installing,
  onVersionChange,
  onClose,
  onConfirm,
}: PluginInstallOptionsModalProps) {
  const { i18n, t } = useTranslation();
  const versionModeLabelId = useId();
  const entryKey = entry ? getStoreEntryKey(entry) : '';
  const entryRepository = entry?.repository ?? '';
  const supportsVersionSelection = entry
    ? supportsPluginVersionSelection(entry.installType)
    : false;
  const releasePageURL =
    entry && supportsVersionSelection ? buildGitHubReleasesPageURL(entry.repository) : '';
  const releaseCacheKey = entryKey
    ? `${entryKey}|${entryRepository.trim()}|${entry?.installType.trim().toLowerCase() ?? ''}`
    : '';
  const cachedReleaseVersions = releaseCacheKey
    ? releaseVersionsCache.get(releaseCacheKey)
    : undefined;
  const [versionMode, setVersionMode] = useState<InstallVersionMode>('latest');
  const [showPrerelease, setShowPrerelease] = useState(false);
  const [releaseVersions, setReleaseVersions] = useState<PluginReleaseVersion[]>(
    () => cachedReleaseVersions ?? []
  );
  const [releaseLoading, setReleaseLoading] = useState(
    () => Boolean(entryKey && releasePageURL && !cachedReleaseVersions)
  );
  const [releaseError, setReleaseError] = useState('');

  useEffect(() => {
    if (!entryKey || !supportsVersionSelection || !releasePageURL) return;
    if (releaseVersionsCache.has(releaseCacheKey)) return;

    let active = true;

    fetchPluginReleaseVersions(entryRepository)
      .then((releases) => {
        if (!active) return;
        releaseVersionsCache.set(releaseCacheKey, releases);
        setReleaseVersions(releases);
      })
      .catch((err: unknown) => {
        if (!active) return;
        setReleaseError(getErrorMessage(err, t('plugin_store.install_versions_load_failed')));
      })
      .finally(() => {
        if (!active) return;
        setReleaseLoading(false);
      });

    return () => {
      active = false;
    };
  }, [entryKey, entryRepository, releaseCacheKey, releasePageURL, supportsVersionSelection, t]);

  const stableReleaseVersions = useMemo(
    () => releaseVersions.filter((release) => !release.prerelease),
    [releaseVersions]
  );
  const visibleReleaseVersions = useMemo(
    () =>
      showPrerelease
        ? releaseVersions
        : releaseVersions.filter((release) => !release.prerelease),
    [releaseVersions, showPrerelease]
  );
  const latestRelease = stableReleaseVersions[0] ?? releaseVersions[0] ?? null;
  const releaseOptions = useMemo(
    () =>
      visibleReleaseVersions.map((release) => {
        const releaseTitle =
          release.name && release.name !== release.tagName
            ? `${release.tagName} - ${release.name}`
            : release.tagName;
        const releaseDate = formatReleaseDate(release.publishedAt, i18n.language);
        const labelParts = [
          releaseTitle,
          releaseDate,
          release.prerelease ? t('plugin_store.install_version_prerelease_badge') : '',
          release.assetNames.length > 0
            ? t('plugin_store.install_version_assets_count', {
                count: release.assetNames.length,
              })
            : '',
        ].filter(Boolean);
        return {
          value: release.tagName,
          label: labelParts.join(' · '),
        };
      }),
    [i18n.language, t, visibleReleaseVersions]
  );

  useEffect(() => {
    if (!supportsVersionSelection || versionMode !== 'release') return;
    if (visibleReleaseVersions.length === 0) {
      if (version) onVersionChange('');
      return;
    }
    if (visibleReleaseVersions.some((release) => release.tagName === version)) return;
    onVersionChange(visibleReleaseVersions[0].tagName);
  }, [onVersionChange, supportsVersionSelection, version, versionMode, visibleReleaseVersions]);

  if (!entry) return null;

  const requestedVersion =
    !supportsVersionSelection || versionMode === 'latest' ? '' : version.trim();
  const displayVersion = requestedVersion || entry.version;
  const target = displayVersion
    ? `${getStoreEntryTitle(entry)} ${formatPluginVersion(displayVersion)}`
    : getStoreEntryTitle(entry);
  const latestVersionLabel = entry.version
    ? formatPluginVersion(entry.version)
    : latestRelease
      ? formatPluginVersion(latestRelease.tagName)
      : t('plugin_store.install_version_latest');
  const hasPrereleaseVersions = releaseVersions.some((release) => release.prerelease);
  const releaseModeDisabled = installing || (releaseLoading && releaseVersions.length === 0);
  const releaseStatusMessage = supportsVersionSelection && !releasePageURL
    ? t('plugin_store.install_version_non_github')
    : releaseError
      ? `${t('plugin_store.install_versions_load_failed')}: ${releaseError}`
      : '';
  const manualVersionInvalid =
    supportsVersionSelection &&
    versionMode === 'manual' &&
    Boolean(version.trim()) &&
    !isValidManualReleaseTag(version);
  const currentVersionSelected =
    Boolean(requestedVersion) &&
    Boolean(entry.installedVersion) &&
    pluginVersionMatches(entry.installedVersion, requestedVersion);
  const confirmDisabled =
    installing ||
    (supportsVersionSelection && versionMode === 'release' && !requestedVersion) ||
    (supportsVersionSelection && versionMode === 'manual' && !isValidManualReleaseTag(version)) ||
    currentVersionSelected;

  const handleVersionModeChange = (nextMode: InstallVersionMode) => {
    if (installing) return;
    if (!supportsVersionSelection && nextMode !== 'latest') return;
    setVersionMode(nextMode);
    if (nextMode === 'latest') {
      onVersionChange('');
      return;
    }
    if (nextMode === 'release') {
      onVersionChange(visibleReleaseVersions[0]?.tagName ?? '');
      return;
    }
    onVersionChange('');
  };

  const handleClose = () => {
    if (installing) return;
    onClose();
  };

  return (
    <Modal
      open={Boolean(entry)}
      onClose={handleClose}
      closeDisabled={installing}
      width={640}
      title={isUpdate ? t('plugin_store.update_confirm_title') : t('plugin_store.install_confirm_title')}
      footer={
        <>
          <Button variant="secondary" onClick={handleClose} disabled={installing}>
            {t('common.cancel')}
          </Button>
          <Button onClick={onConfirm} loading={installing} disabled={confirmDisabled}>
            {isUpdate ? t('plugin_store.update') : t('plugin_store.install')}
          </Button>
        </>
      }
    >
      <div className={styles.installOptions}>
        <p className={styles.installOptionsMessage}>
          {isUpdate
            ? t('plugin_store.update_confirm_message', { target })
            : t('plugin_store.install_confirm_message', { target })}
        </p>
        <div className={styles.installVersionField}>
          <span className={styles.installVersionLabel} id={versionModeLabelId}>
            {t('plugin_store.install_version_label')}
          </span>
          <div
            className={styles.installVersionModes}
            role="radiogroup"
            aria-labelledby={versionModeLabelId}
          >
            <label
              className={`${styles.installVersionMode} ${
                versionMode === 'latest' ? styles.installVersionModeActive : ''
              } ${installing ? styles.installVersionModeDisabled : ''}`}
            >
              <input
                type="radio"
                name="plugin-store-install-version-mode"
                checked={versionMode === 'latest'}
                onChange={() => handleVersionModeChange('latest')}
                disabled={installing}
              />
              <span className={styles.installVersionModeText}>
                <strong>{t('plugin_store.install_version_latest_mode')}</strong>
                <small>
                  {t('plugin_store.install_version_latest_hint', {
                    version: latestVersionLabel,
                  })}
                </small>
              </span>
            </label>
            {supportsVersionSelection ? (
              <>
                <label
                  className={`${styles.installVersionMode} ${
                    versionMode === 'release' ? styles.installVersionModeActive : ''
                  } ${releaseModeDisabled ? styles.installVersionModeDisabled : ''}`}
                >
                  <input
                    type="radio"
                    name="plugin-store-install-version-mode"
                    checked={versionMode === 'release'}
                    onChange={() => handleVersionModeChange('release')}
                    disabled={releaseModeDisabled}
                  />
                  <span className={styles.installVersionModeText}>
                    <strong>{t('plugin_store.install_version_release_mode')}</strong>
                    <small>
                      {releaseLoading
                        ? t('plugin_store.install_versions_loading')
                        : t('plugin_store.install_version_release_hint')}
                    </small>
                  </span>
                </label>
                <label
                  className={`${styles.installVersionMode} ${
                    versionMode === 'manual' ? styles.installVersionModeActive : ''
                  } ${installing ? styles.installVersionModeDisabled : ''}`}
                >
                  <input
                    type="radio"
                    name="plugin-store-install-version-mode"
                    checked={versionMode === 'manual'}
                    onChange={() => handleVersionModeChange('manual')}
                    disabled={installing}
                  />
                  <span className={styles.installVersionModeText}>
                    <strong>{t('plugin_store.install_version_manual_mode')}</strong>
                    <small>{t('plugin_store.install_version_manual_hint')}</small>
                  </span>
                </label>
              </>
            ) : null}
          </div>

          {supportsVersionSelection && versionMode === 'release' ? (
            <div className={styles.installVersionPanel}>
              {releaseStatusMessage ? (
                <p className={styles.installVersionWarning}>{releaseStatusMessage}</p>
              ) : null}
              {!releaseLoading && !releaseStatusMessage && releaseVersions.length === 0 ? (
                <p className={styles.installVersionHint}>
                  {t('plugin_store.install_versions_empty')}
                </p>
              ) : null}
              {!releaseLoading &&
              !releaseStatusMessage &&
              releaseVersions.length > 0 &&
              visibleReleaseVersions.length === 0 ? (
                <p className={styles.installVersionHint}>
                  {t('plugin_store.install_versions_only_prerelease')}
                </p>
              ) : null}
              <Select
                value={version}
                options={releaseOptions}
                onChange={onVersionChange}
                placeholder={t('plugin_store.install_version_release_placeholder')}
                disabled={installing || releaseLoading || releaseOptions.length === 0}
                ariaLabel={t('plugin_store.install_version_release_select')}
              />
              {hasPrereleaseVersions ? (
                <label className={styles.installVersionCheckbox}>
                  <input
                    type="checkbox"
                    checked={showPrerelease}
                    onChange={(event) => setShowPrerelease(event.target.checked)}
                    disabled={installing}
                  />
                  <span>{t('plugin_store.install_version_show_prerelease')}</span>
                </label>
              ) : null}
            </div>
          ) : null}

          {supportsVersionSelection && versionMode === 'manual' ? (
            <div className={styles.installVersionPanel}>
              <Input
                id="plugin-store-install-version"
                value={version}
                onChange={(event) => onVersionChange(event.target.value)}
                placeholder={t('plugin_store.install_version_manual_placeholder')}
                disabled={installing}
                autoComplete="off"
                spellCheck={false}
                aria-invalid={manualVersionInvalid}
              />
              {manualVersionInvalid ? (
                <p className={styles.installVersionWarning}>
                  {t('plugin_store.install_version_manual_error')}
                </p>
              ) : null}
            </div>
          ) : null}

          {currentVersionSelected ? (
            <p className={styles.installVersionWarning}>
              {t('plugin_store.install_version_current_selected', {
                version: formatPluginVersion(entry.installedVersion),
              })}
            </p>
          ) : null}

          {supportsVersionSelection && releasePageURL ? (
            <a
              className={styles.installReleaseLink}
              href={releasePageURL}
              target="_blank"
              rel="noreferrer"
            >
              <span>{t('plugin_store.install_version_releases_link')}</span>
              <IconExternalLink size={12} />
            </a>
          ) : null}
        </div>
      </div>
    </Modal>
  );
}

export function PluginStorePage({
  active = true,
  tabsControl,
  onManageInstalled,
}: PluginStorePageProps = {}) {
  const { t, i18n } = useTranslation();
  const navigate = useNavigate();
  const connectionStatus = useAuthStore((state) => state.connectionStatus);
  const apiBase = useAuthStore((state) => state.apiBase);
  const managementKey = useAuthStore((state) => state.managementKey);
  const supportsPlugin = useAuthStore((state) => state.supportsPlugin);
  const sessionMode = useAuthStore((state) => state.sessionMode);
  const clearConfigCache = useConfigStore((state) => state.clearCache);
  const requestScope = useMemo<ApiClientRequestScope>(
    () => ({ apiBase, managementKey }),
    [apiBase, managementKey]
  );
  const showNotification = useNotificationStore((state) => state.showNotification);
  const showConfirmation = useNotificationStore((state) => state.showConfirmation);
  const catalogPlugins = usePluginCatalogStore((state) => state.plugins);
  const ensurePluginCatalogLoaded = usePluginCatalogStore((state) => state.ensureLoaded);

  const initialUiState = useMemo(() => readPluginStoreUiState(), []);
  const [data, setData] = useState<PluginStoreResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<StoreLoadError | null>(null);
  const [filter, setFilter] = useState('');
  const [statusFilter, setStatusFilter] = useState<StoreStatusFilter>(
    initialUiState.statusFilter
  );
  const [sourceFilter, setSourceFilter] = useState<StoreSourceFilter>('all');
  const [adaptationFilter, setAdaptationFilter] = useState<StoreAdaptationFilter>('all');
  const [cpampSourceStatus, setCpampSourceStatus] = useState<PluginStoreSourceStatus | null>(
    null
  );
  const [cpampSourceBusy, setCpampSourceBusy] = useState(false);
  const [pageSize, setPageSize] = useState<number>(initialUiState.pageSize);
  const [installingID, setInstallingID] = useState('');
  const [restartRequiredIDs, setRestartRequiredIDs] = useState<string[]>([]);
  const [gateEntry, setGateEntry] = useState<PluginStoreEntry | null>(null);
  const [gateMode, setGateMode] = useState<'install' | 'reinstall'>('install');
  const [gateIsUpdate, setGateIsUpdate] = useState(false);
  const [gateRequestedVersion, setGateRequestedVersion] = useState('');
  const [installOptionsEntry, setInstallOptionsEntry] = useState<PluginStoreEntry | null>(null);
  const [installOptionsIsUpdate, setInstallOptionsIsUpdate] = useState(false);
  const [installVersion, setInstallVersion] = useState('');

  useEffect(() => {
    writePluginStoreUiState({ pageSize, statusFilter });
  }, [pageSize, statusFilter]);

  const connected = connectionStatus === 'connected';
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

  const handleManageInstalled = useCallback(() => {
    if (onManageInstalled) {
      onManageInstalled();
      return;
    }
    navigate('/plugins');
  }, [navigate, onManageInstalled]);

  // Only the newest install may clear the shared busy state in its finally.
  const mutationTokenRef = useRef(0);
  const beginMutation = (id: string) => {
    const token = mutationTokenRef.current + 1;
    mutationTokenRef.current = token;
    setInstallingID(id);
    return token;
  };
  const endMutation = (token: number) => {
    if (mutationTokenRef.current === token) setInstallingID('');
  };

  const listRequestIdRef = useRef(0);
  const sourceStatusRequestIdRef = useRef(0);
  // Ownership of the in-flight PUT is tracked independently from the GET
  // status request id so a concurrent `loadCpampSourceStatus` re-read can
  // never orphan `cpampSourceBusy = true`.
  const sourceMutationRequestIdRef = useRef(0);
  const pollingAbortControllerRef = useRef<AbortController | null>(null);
  const abortActivePolling = useCallback(() => {
    pollingAbortControllerRef.current?.abort();
    pollingAbortControllerRef.current = null;
  }, []);
  const clearPluginData = useCallback(() => {
    canOperateRef.current = false;
    operationEpochRef.current += 1;
    listRequestIdRef.current += 1;
    sourceStatusRequestIdRef.current += 1;
    sourceMutationRequestIdRef.current += 1;
    abortActivePolling();
    // Same as the installed-plugins page: an abandoned install must release the
    // restored connection without letting its late `finally` clear a newer one.
    mutationTokenRef.current += 1;
    setData(null);
    setGateEntry(null);
    setInstallOptionsEntry(null);
    setInstallingID('');
    setLoading(false);
    setCpampSourceStatus(null);
    setCpampSourceBusy(false);
  }, [abortActivePolling]);
  const connectionScope = `${apiBase}\u0000${managementKey}`;
  const previousConnectionScopeRef = useRef(connectionScope);
  useLayoutEffect(() => {
    const scopeChanged = previousConnectionScopeRef.current !== connectionScope;
    previousConnectionScopeRef.current = connectionScope;
    if (!connected || !supportsPlugin || scopeChanged) clearPluginData();
  }, [connected, connectionScope, supportsPlugin, clearPluginData]);
  useEffect(
    () => () => {
      canOperateRef.current = false;
      operationEpochRef.current += 1;
      listRequestIdRef.current += 1;
      sourceStatusRequestIdRef.current += 1;
      sourceMutationRequestIdRef.current += 1;
      abortActivePolling();
    },
    [abortActivePolling]
  );
  const loadStore = useCallback(async () => {
    const requestId = ++listRequestIdRef.current;
    if (!connected) {
      clearPluginData();
      setLoading(false);
      setError({ kind: 'generic', message: t('notification.connection_required') });
      return;
    }
    if (!supportsPlugin) {
      clearPluginData();
      setLoading(false);
      setError({ kind: 'unsupported', message: t('plugin_store.unsupported_backend') });
      return;
    }

    abortActivePolling();
    setLoading(true);
    setError(null);
    try {
      const store = await pluginStoreApi.list(requestScope);
      if (requestId !== listRequestIdRef.current) return;
      setData(store);
    } catch (err: unknown) {
      if (requestId !== listRequestIdRef.current) return;
      const status = getErrorStatus(err);
      if (status === 401 || status === 403 || status === 404) clearPluginData();
      if (status === 404) {
        setError({ kind: 'unsupported', message: t('plugin_store.unsupported_backend') });
      } else if (status === 502) {
        const detail = getErrorDetailMessage(err);
        setError({
          kind: 'registry',
          message: detail
            ? `${t('plugin_store.registry_failed')}: ${detail}`
            : t('plugin_store.registry_failed'),
        });
      } else {
        setError({
          kind: 'generic',
          message: getErrorMessage(err, t('plugin_store.load_failed')),
        });
      }
    } finally {
      if (requestId === listRequestIdRef.current) setLoading(false);
    }
  }, [abortActivePolling, connected, supportsPlugin, clearPluginData, requestScope, t]);

  const loadCpampSourceStatus = useCallback(async () => {
    const requestId = ++sourceStatusRequestIdRef.current;
    if (!connected || !supportsPlugin || typeof pluginStoreApi.getCpampSourceStatus !== 'function') {
      setCpampSourceStatus(null);
      return;
    }
    // Only a manager_embedded session with the canonical Full Web apiBase may
    // read the source status; every other session clears the local state
    // without issuing a request.
    if (sessionMode !== 'manager_embedded') {
      setCpampSourceStatus(null);
      return;
    }
    const status = await pluginStoreApi.getCpampSourceStatus(requestScope, { sessionMode });
    if (
      requestId !== sourceStatusRequestIdRef.current ||
      operationEpochRef.current !== operationEpoch
    ) {
      return;
    }
    setCpampSourceStatus(status);
  }, [connected, operationEpoch, requestScope, sessionMode, supportsPlugin]);

  const handleHeaderRefresh = useCallback(async () => {
    void Promise.resolve(ensurePluginCatalogLoaded?.({ force: true })).catch(() => undefined);
    await loadStore();
  }, [ensurePluginCatalogLoaded, loadStore]);

  useHeaderRefresh(handleHeaderRefresh, active && connected && supportsPlugin);

  useEffect(() => {
    if (!active) return;
    void loadStore();
  }, [active, loadStore]);

  useEffect(() => {
    if (!active || !connected || !supportsPlugin) return;
    void Promise.resolve(ensurePluginCatalogLoaded?.()).catch(() => undefined);
  }, [active, connected, ensurePluginCatalogLoaded, supportsPlugin]);

  useEffect(() => {
    if (!active) return;
    void loadCpampSourceStatus();
  }, [active, loadCpampSourceStatus]);

  const installedPluginsById = useMemo(
    () => buildInstalledPluginsMap(catalogPlugins ?? []),
    [catalogPlugins]
  );

  const conflictsByEntryKey = useMemo(() => {
    const map = new Map<string, StoreEntryInstallConflict>();
    for (const entry of data?.plugins ?? []) {
      const conflict = resolveStoreEntryInstallConflict(entry, installedPluginsById);
      if (conflict) {
        map.set(getStoreEntryKey(entry), conflict);
      }
    }
    return map;
  }, [data?.plugins, installedPluginsById]);

  const sourceLabelById = useMemo(() => {
    const map = new Map<string, string>();
    for (const source of data?.sources ?? []) {
      if (!source.id) continue;
      const label = isCpampPluginStoreSource({ isCpamp: source.isCpamp, sourceUrl: source.url })
        ? t('plugin_store.cpamp_source_name')
        : isDefaultPluginStoreSource({
              sourceId: source.id,
              sourceName: source.name,
              sourceUrl: source.url,
            })
          ? t('plugin_store.cli_proxy_api_source')
          : decodePlainHtmlEntities(source.name).trim() || source.id;
      map.set(source.id, label);
    }
    return map;
  }, [data?.sources, t]);

  const stats = useMemo(() => {
    const plugins = data?.plugins ?? [];
    let installed = 0;
    let updates = 0;
    for (const plugin of plugins) {
      const conflict = conflictsByEntryKey.get(getStoreEntryKey(plugin)) ?? null;
      if (isStoreEntryEffectiveInstalled(plugin, conflict)) {
        installed += 1;
      }
      if (isStoreEntryEffectiveUpdate(plugin, conflict)) {
        updates += 1;
      }
    }
    return {
      total: plugins.length,
      installed,
      notInstalled: plugins.length - installed,
      updates,
    };
  }, [conflictsByEntryKey, data?.plugins]);

  const visiblePlugins = useMemo(
    () =>
      // Shelf order (CPAMP Official → CPA Official → CPAMP Community → Custom)
      // is applied to the full filtered list BEFORE pagination slices it, so
      // page 1 always leads with the highest-trust shelves.
      sortStorePluginsByShelf(
        filterStorePlugins(data?.plugins ?? [], {
          query: filter,
          statusFilter,
          sourceFilter,
          adaptationFilter,
          installedPluginsById,
        })
      ),
    [adaptationFilter, data?.plugins, filter, installedPluginsById, sourceFilter, statusFilter]
  );

  const statusFilterTabs = useMemo<ReadonlyArray<SegmentedTabItem<StoreStatusFilter>>>(
    () => [
      {
        id: 'all',
        label: (
          <span className={styles.filterTabLabel}>
            <span>{t('plugin_store.filter_all')}</span>
            <span className={styles.filterTabCount}>{stats.total}</span>
          </span>
        ),
      },
      {
        id: 'installed',
        label: (
          <span className={styles.filterTabLabel}>
            <span>{t('plugin_store.filter_installed')}</span>
            <span className={styles.filterTabCount}>{stats.installed}</span>
          </span>
        ),
      },
      {
        id: 'notInstalled',
        label: (
          <span className={styles.filterTabLabel}>
            <span>{t('plugin_store.filter_not_installed')}</span>
            <span className={styles.filterTabCount}>{stats.notInstalled}</span>
          </span>
        ),
      },
      {
        id: 'updates',
        label: (
          <span className={styles.filterTabLabel}>
            <span>{t('plugin_store.filter_updates')}</span>
            <span className={styles.filterTabCount}>{stats.updates}</span>
          </span>
        ),
      },
    ],
    [stats.installed, stats.notInstalled, stats.total, stats.updates, t]
  );

  const {
    page: currentPage,
    setPage,
    pageSize: resolvedPageSize,
    setPageSize: handlePageSizeChange,
    totalPages,
    startItem: paginationStartItem,
    endItem: paginationEndItem,
    pageItems: paginatedPlugins,
  } = useClientPagination(visiblePlugins, {
    pageSize,
    onPageSizeChange: setPageSize,
    resetDeps: [filter, statusFilter, sourceFilter, adaptationFilter],
  });

  const resolveEntryLogo = useCallback(
    (entry: PluginStoreEntry): string => {
      const directLogo = resolveOwnedPluginImageURL(entry.id, entry.logo, apiBase);
      if (directLogo) return directLogo;
      const installConflict = conflictsByEntryKey.get(getStoreEntryKey(entry)) ?? null;
      if (!isStoreEntryEffectiveInstalled(entry, installConflict)) return '';
      const localPlugin = installedPluginsById.get(entry.id);
      return resolveOwnedPluginImageURL(
        entry.id,
        localPlugin?.logo || localPlugin?.metadata?.logo || '',
        apiBase
      );
    },
    [apiBase, conflictsByEntryKey, installedPluginsById]
  );

  const missingProxyLogoTokens = useMemo<readonly string[]>(() => {
    const tokens: string[] = [];
    const seen = new Set<string>();
    const appendIfNeeded = (entry: PluginStoreEntry | null | undefined) => {
      if (!entry || !entry.logoToken || seen.has(entry.logoToken)) return;
      if (resolveEntryLogo(entry)) return;
      seen.add(entry.logoToken);
      tokens.push(entry.logoToken);
    };
    for (const entry of paginatedPlugins) appendIfNeeded(entry);
    appendIfNeeded(installOptionsEntry);
    appendIfNeeded(gateEntry);
    return tokens;
  }, [gateEntry, installOptionsEntry, paginatedPlugins, resolveEntryLogo]);

  const proxiedLogos = usePluginStoreLogos(missingProxyLogoTokens, {
    active,
    sessionMode,
    requestScope,
  });

  const resolveEntryLogoWithProxy = useCallback(
    (entry: PluginStoreEntry): string => {
      const directOrLocal = resolveEntryLogo(entry);
      if (directOrLocal) return directOrLocal;
      return entry.logoToken ? proxiedLogos[entry.logoToken] || '' : '';
    },
    [proxiedLogos, resolveEntryLogo]
  );

  const restartNames = restartRequiredIDs.map((key) => {
    const entry = data?.plugins.find((plugin) => getStoreEntryKey(plugin) === key);
    return entry ? getStoreEntryTitle(entry) : key;
  });

  const hasActiveFilters =
    Boolean(filter.trim()) ||
    statusFilter !== 'all' ||
    sourceFilter !== 'all' ||
    adaptationFilter !== 'all';
  const initialLoading = loading && !data;
  const reconcileStoreInstall = useCallback(
    async (
      entry: PluginStoreEntry,
      restartRequired: boolean,
      successKey:
        | 'plugin_store.install_success'
        | 'plugin_store.update_success'
        | 'plugin_store.reinstall_success',
      requestedVersion = ''
    ) => {
      const entryKey = getStoreEntryKey(entry);
      if (restartRequired) {
        setRestartRequiredIDs((current) =>
          current.includes(entryKey) ? current : [...current, entryKey]
        );
        await loadStore();
        if (!canContinueOperation()) return;
        notifyPluginResourcesChanged();
        showNotification(t(successKey), 'success');
        showNotification(t('plugin_store.restart_required_notice'), 'warning');
        return;
      }

      abortActivePolling();
      const controller = new AbortController();
      pollingAbortControllerRef.current = controller;
      const requestId = ++listRequestIdRef.current;
      let timedOut = false;
      try {
        const waitResult = await waitForPluginStoreState(
          entry.id,
          entry.sourceId,
          (plugin) => isPluginStoreInstallSettled(plugin, requestedVersion),
          undefined,
          undefined,
          { signal: controller.signal, requestScope }
        );
        if (requestId !== listRequestIdRef.current || !canContinueOperation()) {
          return;
        }
        timedOut = waitResult.timedOut;
        setData(waitResult.response);
        setError(null);
      } catch (err: unknown) {
        if (isPluginPollingAbortError(err)) {
          return;
        }
        if (
          requestId === listRequestIdRef.current &&
          [401, 403, 404].includes(getErrorStatus(err) ?? 0)
        ) {
          clearPluginData();
          setError({
            kind: 'generic',
            message: getErrorMessage(err, t('plugin_store.load_failed')),
          });
        }
        throw err;
      } finally {
        if (pollingAbortControllerRef.current === controller) {
          pollingAbortControllerRef.current = null;
        }
        if (requestId === listRequestIdRef.current) setLoading(false);
      }

      if (!canContinueOperation()) return;
      notifyPluginResourcesChanged();
      notifyPluginResourcesChanged({
        delayMs: PLUGIN_RESOURCES_SETTLE_REFRESH_DELAY_MS,
      });
      if (timedOut) {
        showNotification(t('plugin_store.install_refresh_timeout'), 'warning');
        return;
      }
      showNotification(t(successKey), 'success');
    },
    [
      abortActivePolling,
      canContinueOperation,
      clearPluginData,
      loadStore,
      requestScope,
      showNotification,
      t,
    ]
  );

  const runInstall = useCallback(
    async (entry: PluginStoreEntry, isUpdate: boolean, requestedVersion = '') => {
      if (!canContinueOperation()) return;
      const failedKey = isUpdate ? 'plugin_store.update_failed' : 'plugin_store.install_failed';
      const entryKey = getStoreEntryKey(entry);
      const sourceId = entry.sourceId || undefined;
      const version = requestedVersion.trim();

      const mutationToken = beginMutation(entryKey);
      try {
        const result = await pluginStoreApi.install(entry.id, {
          sourceId,
          version: version || undefined,
          requestScope,
        });
        if (!canContinueOperation()) return;
        clearConfigCache('plugins');
        await reconcileStoreInstall(
          entry,
          result.restartRequired,
          isUpdate ? 'plugin_store.update_success' : 'plugin_store.install_success',
          version
        );
      } catch (err: unknown) {
        if (!canContinueOperation()) throw err;
        const sourceRequired = getErrorDetailCode(err) === 'plugin_store_source_required';
        showNotification(
          sourceRequired
            ? t('plugin_store.source_required')
            : `${t(failedKey)}: ${getErrorMessage(err, t(failedKey))}`,
          sourceRequired ? 'warning' : 'error'
        );
        throw err;
      } finally {
        endMutation(mutationToken);
      }
    },
    [canContinueOperation, clearConfigCache, reconcileStoreInstall, requestScope, showNotification, t]
  );

  const handleInstall = (entry: PluginStoreEntry) => {
    if (!canContinueOperation() || conflictsByEntryKey.has(getStoreEntryKey(entry))) return;
    const isUpdate = entry.installed && entry.updateAvailable;
    setInstallOptionsEntry(entry);
    setInstallOptionsIsUpdate(isUpdate);
    setInstallVersion('');
  };

  const handleInstallOptionsClose = useCallback(() => {
    if (installingID) return;
    setInstallOptionsEntry(null);
    setInstallVersion('');
  }, [installingID]);

  const handleInstallOptionsConfirm = useCallback(async () => {
    if (!canContinueOperation() || !installOptionsEntry || installingID) return;
    const requestedVersion = installVersion.trim();
    if (!isTrustedOfficialStorePlugin(installOptionsEntry)) {
      setGateEntry(installOptionsEntry);
      setGateMode('install');
      setGateIsUpdate(installOptionsIsUpdate);
      setGateRequestedVersion(requestedVersion);
      setInstallOptionsEntry(null);
      setInstallVersion('');
      return;
    }
    try {
      await runInstall(installOptionsEntry, installOptionsIsUpdate, requestedVersion);
      if (!canContinueOperation()) return;
      setInstallOptionsEntry(null);
      setInstallVersion('');
    } catch {
      // runInstall has already shown a notification; keep the modal open for correction.
    }
  }, [canContinueOperation, installOptionsEntry, installOptionsIsUpdate, installVersion, installingID, runInstall]);

  const handleDeleteInstalled = (entry: PluginStoreEntry) => {
    if (!canContinueOperation() || installingID || conflictsByEntryKey.has(getStoreEntryKey(entry))) return;

    const entryKey = getStoreEntryKey(entry);
    const title = getStoreEntryTitle(entry);

    showConfirmation({
      title: t('plugin_store.delete_confirm_title'),
      message: t('plugin_store.delete_confirm_message', { name: title }),
      confirmText: t('plugin_store.delete_plugin'),
      cancelText: t('common.cancel'),
      variant: 'danger',
      onConfirm: async () => {
        if (!canContinueOperation()) return;
        const mutationToken = beginMutation(`${entryKey}:delete`);
        try {
          const result = await pluginsApi.deletePlugin(entry.id, requestScope);
          if (!canContinueOperation()) return;
          clearConfigCache('plugins');
          if (result.restartRequired) {
            setRestartRequiredIDs((current) =>
              current.includes(entryKey) ? current : [...current, entryKey]
            );
          }
          await loadStore();
          // A reconnect during reconciliation invalidates this session: neither
          // its resource events nor its notifications may speak for the new one.
          if (!canContinueOperation()) return;
          notifyPluginResourcesChanged();
          showNotification(
            result.restartRequired
              ? t('plugin_store.delete_restart_required')
              : t('plugin_store.delete_success'),
            result.restartRequired ? 'warning' : 'success'
          );
        } catch (err: unknown) {
          if (canContinueOperation()) {
            showNotification(
              hasRestartRequired(err)
                ? t('plugin_store.delete_restart_required')
                : `${t('plugin_store.delete_failed')}: ${getErrorMessage(
                    err,
                    t('plugin_store.delete_failed')
                  )}`,
              hasRestartRequired(err) ? 'warning' : 'error'
            );
          }
          throw err;
        } finally {
          endMutation(mutationToken);
        }
      },
    });
  };

  const runReinstall = useCallback(
    async (entry: PluginStoreEntry) => {
      if (!canContinueOperation()) return;
      const entryKey = getStoreEntryKey(entry);
      const sourceId = entry.sourceId || undefined;

      const mutationToken = beginMutation(`${entryKey}:reinstall`);
      try {
        const deleteResult = await pluginsApi.deletePlugin(entry.id, requestScope);
        if (!canContinueOperation()) return;
        clearConfigCache('plugins');
        if (deleteResult.restartRequired) {
          setRestartRequiredIDs((current) =>
            current.includes(entryKey) ? current : [...current, entryKey]
          );
          await loadStore();
          if (!canContinueOperation()) return;
          notifyPluginResourcesChanged();
          showNotification(t('plugin_store.reinstall_delete_restart_required'), 'warning');
          return;
        }

        if (!canContinueOperation()) return;
        const installResult = await pluginStoreApi.install(entry.id, { sourceId, requestScope });
        if (!canContinueOperation()) return;
        clearConfigCache('plugins');
        await reconcileStoreInstall(
          entry,
          installResult.restartRequired,
          'plugin_store.reinstall_success'
        );
      } catch (err: unknown) {
        if (canContinueOperation()) {
          const sourceRequired = getErrorDetailCode(err) === 'plugin_store_source_required';
          showNotification(
            sourceRequired
              ? t('plugin_store.source_required')
              : hasRestartRequired(err)
                ? t('plugin_store.reinstall_delete_restart_required')
                : `${t('plugin_store.reinstall_failed')}: ${getErrorMessage(
                    err,
                    t('plugin_store.reinstall_failed')
                  )}`,
            sourceRequired || hasRestartRequired(err) ? 'warning' : 'error'
          );
        }
        throw err;
      } finally {
        endMutation(mutationToken);
      }
    },
    [
      canContinueOperation,
      clearConfigCache,
      loadStore,
      reconcileStoreInstall,
      requestScope,
      showNotification,
      t,
    ]
  );

  const handleReinstall = (entry: PluginStoreEntry) => {
    if (!canContinueOperation() || installingID || conflictsByEntryKey.has(getStoreEntryKey(entry))) return;

    if (!isTrustedOfficialStorePlugin(entry)) {
      setGateEntry(entry);
      setGateMode('reinstall');
      setGateIsUpdate(false);
      return;
    }

    const title = getStoreEntryTitle(entry);
    const target = entry.version ? `${title} v${entry.version}` : title;

    showConfirmation({
      title: t('plugin_store.reinstall_confirm_title'),
      message: t('plugin_store.reinstall_confirm_message', { target }),
      confirmText: t('plugin_store.reinstall_plugin'),
      cancelText: t('common.cancel'),
      variant: 'danger',
      onConfirm: () => runReinstall(entry),
    });
  };

  const handleGateClose = useCallback(() => {
    setGateEntry(null);
    setGateRequestedVersion('');
  }, []);

  const handleGateConfirm = useCallback(async () => {
    if (!canContinueOperation() || !gateEntry || installingID) return;
    try {
      if (gateMode === 'reinstall') {
        await runReinstall(gateEntry);
      } else {
        await runInstall(gateEntry, gateIsUpdate, gateRequestedVersion);
      }
      if (!canContinueOperation()) return;
      setGateEntry(null);
      setGateRequestedVersion('');
    } catch {
      // Error state is already surfaced by runInstall/runReinstall.
    }
  }, [
    canContinueOperation,
    gateEntry,
    gateIsUpdate,
    gateMode,
    gateRequestedVersion,
    installingID,
    runInstall,
    runReinstall,
  ]);

  const applyCpampSourceEnabled = useCallback(
    async (nextEnabled: boolean) => {
      // An External confirmation modal can stay open while the session is
      // revoked or replaced; its late `onConfirm` must not dispatch a PUT.
      if (!canContinueOperation()) return;
      if (cpampSourceBusy) return;
      setCpampSourceBusy(true);
      const mutationRequestId = ++sourceMutationRequestIdRef.current;
      try {
        const nextStatus = await pluginStoreApi.setCpampSourceEnabled(
          nextEnabled,
          requestScope,
          { sessionMode }
        );
        if (
          mutationRequestId !== sourceMutationRequestIdRef.current ||
          !canContinueOperation()
        ) {
          return;
        }
        if (nextStatus) setCpampSourceStatus(nextStatus);
        await loadStore();
        if (
          mutationRequestId !== sourceMutationRequestIdRef.current ||
          !canContinueOperation()
        ) {
          return;
        }
        // A null status is never a saved result; only surface success when the
        // backend confirmed the updated status payload.
        if (nextStatus) showNotification(t('plugin_store.cpamp_source_saved'), 'success');
      } catch (err: unknown) {
        if (
          mutationRequestId !== sourceMutationRequestIdRef.current ||
          !canContinueOperation()
        ) {
          return;
        }
        // Prefer the parsed server message/code (e.g. the structured 409
        // `external_cpa_version_unsupported`) over a hardcoded status string.
        const failureMessage =
          getErrorDetailMessage(err) ||
          getErrorDetailCode(err) ||
          getErrorCode(err) ||
          getErrorMessage(err, t('plugin_store.cpamp_source_save_failed'));
        showNotification(
          `${t('plugin_store.cpamp_source_save_failed')}: ${failureMessage}`,
          'error'
        );
      } finally {
        if (mutationRequestId === sourceMutationRequestIdRef.current) {
          setCpampSourceBusy(false);
        }
      }
    },
    [
      canContinueOperation,
      cpampSourceBusy,
      loadStore,
      requestScope,
      sessionMode,
      showNotification,
      t,
    ]
  );

  const handleCpampSourceToggle = (nextEnabled: boolean) => {
    if (!canOperate || cpampSourceBusy || !cpampSourceStatus?.editable) return;
    if (cpampSourceStatus.mode === 'external') {
      // External CPA config must never be mutated silently: require an explicit
      // confirmation that names the config field being changed.
      showConfirmation({
        title: t('plugin_store.cpamp_source_external_confirm_title'),
        message: t('plugin_store.cpamp_source_external_confirm_message', {
          action: t(
            nextEnabled
              ? 'plugin_store.cpamp_source_external_confirm_enable'
              : 'plugin_store.cpamp_source_external_confirm_disable'
          ),
        }),
        confirmText: t('common.confirm'),
        cancelText: t('common.cancel'),
        onConfirm: () => applyCpampSourceEnabled(nextEnabled),
      });
      return;
    }
    void applyCpampSourceEnabled(nextEnabled);
  };

  const sourceFilterOptions = useMemo(
    () => [
      { value: 'all', label: t('plugin_store.source_filter_all') },
      { value: 'cpamp', label: t('plugin_store.source_filter_cpamp') },
      { value: 'official', label: t('plugin_store.source_filter_official') },
      { value: 'custom', label: t('plugin_store.source_filter_custom') },
    ],
    [t]
  );

  const adaptationFilterOptions = useMemo(
    () => [
      { value: 'all', label: t('plugin_store.adaptation_filter_all') },
      { value: 'adapted', label: t('plugin_store.adaptation_filter_adapted') },
      { value: 'native', label: t('plugin_store.adaptation_filter_native') },
    ],
    [t]
  );

  const renderCard = (entry: PluginStoreEntry) => {
    const entryKey = getStoreEntryKey(entry);
    const language = i18n?.language || 'en';
    const logo = resolveEntryLogoWithProxy(entry);
    const homepageURL = /^https?:\/\//i.test(entry.homepage) ? entry.homepage : '';
    const repositoryURL = buildRepositoryURL(entry.repository);
    const repoSlug = getPluginRepositorySlug(entry.repository);
    const installConflict = conflictsByEntryKey.get(entryKey) ?? null;
    const effectiveInstalled = isStoreEntryEffectiveInstalled(entry, installConflict);
    const isUpdate = isStoreEntryEffectiveUpdate(entry, installConflict);
    const conflictHint = installConflict
      ? installConflict.kind === 'different-source'
        ? t('plugin_store.id_conflict_different_source_hint', {
            source:
              (installConflict.installedSourceId &&
                (sourceLabelById.get(installConflict.installedSourceId) ||
                  installConflict.installedSourceId)) ||
              t('plugin_store.unknown_source'),
          })
        : t('plugin_store.id_conflict_different_plugin_hint', {
            installed:
              installConflict.installedAuthor ||
              installConflict.installedRepository ||
              installConflict.installedName ||
              t('plugin_store.id_conflict_unknown_local'),
          })
      : undefined;
    const trust = classifyPluginStoreOrigin(entry);
    const isTrusted = trust === 'cpamp' || trust === 'official';
    const isCpampSource = isCpampPluginStoreSource(entry);
    const localizedName = pickLocalizedText(
      entry.locales
        ? Object.fromEntries(
            Object.entries(entry.locales)
              .filter(([, value]) => typeof value?.name === 'string')
              .map(([key, value]) => [key, value.name!.trim()])
          )
        : undefined,
      language
    ).trim();
    const localizedDescription = pickLocalizedText(
      entry.locales
        ? Object.fromEntries(
            Object.entries(entry.locales)
              .filter(([, value]) => typeof value?.description === 'string')
              .map(([key, value]) => [key, value.description!.trim()])
          )
        : undefined,
      language
    ).trim();
    const displayName = localizedName || decodePlainHtmlEntities(entry.name).trim() || entry.id;
    const displayDescription = localizedDescription || decodePlainHtmlEntities(entry.description).trim();
    const decodedAuthor = decodePlainHtmlEntities(entry.author).trim();
    const decodedLicense = decodePlainHtmlEntities(entry.license).trim();
    const decodedSourceName = decodePlainHtmlEntities(entry.sourceName).trim();
    const decodedTags = entry.tags
      .map((tag) => decodePlainHtmlEntities(tag).trim())
      .filter(Boolean);
    const versionText =
      isUpdate && entry.installedVersion && entry.version
        ? t('plugin_store.version_arrow', { from: entry.installedVersion, to: entry.version })
        : effectiveInstalled && entry.installedVersion
          ? `v${entry.installedVersion}`
          : entry.version
            ? `v${entry.version}`
            : '';
    const sourceLabel = isCpampSource
      ? t('plugin_store.cpamp_source_name')
      : isDefaultPluginStoreSource(entry)
        ? t('plugin_store.cli_proxy_api_source')
        : decodedSourceName || entry.sourceId;
    const platformText =
      entry.platforms.length > 0
        ? t('plugin_store.platforms', {
            platforms: entry.platforms
              .map((platform) => `${platform.goos}/${platform.goarch}`)
              .join(', '),
          })
        : '';
    const authText = entry.authRequired
      ? entry.authConfigured
        ? t('plugin_store.auth_configured')
        : t('plugin_store.auth_required')
      : '';
    const metaItems: Array<{
      key: string;
      label: string;
      value: string;
      title?: string;
      tone: 'version' | 'author' | 'license' | 'source';
    }> = [];

    if (versionText) {
      metaItems.push({
        key: 'version',
        label: t('plugin_store.meta_version'),
        value: versionText,
        tone: 'version',
      });
    }
    if (decodedAuthor) {
      metaItems.push({
        key: 'author',
        label: t('plugin_store.meta_author'),
        value: decodedAuthor,
        tone: 'author',
      });
    }
    if (decodedLicense) {
      metaItems.push({
        key: 'license',
        label: t('plugin_store.meta_license'),
        value: decodedLicense,
        tone: 'license',
      });
    }
    if (entry.installType) {
      metaItems.push({
        key: 'installType',
        label: t('plugin_store.meta_install_type'),
        value: decodePlainHtmlEntities(entry.installType).trim(),
        tone: 'source',
      });
    }
    if (sourceLabel) {
      metaItems.push({
        key: 'source',
        label: t('plugin_store.meta_source'),
        value: sourceLabel,
        title: entry.sourceUrl || sourceLabel,
        tone: 'source',
      });
    }
    if (platformText) {
      metaItems.push({
        key: 'platforms',
        label: t('plugin_store.meta_platforms'),
        value: platformText,
        tone: 'source',
      });
    }

    const installingCurrent = installingID === entryKey;
    const reinstallingCurrent = installingID === `${entryKey}:reinstall`;
    const deletingCurrent = installingID === `${entryKey}:delete`;
    const missingAuth = entry.authRequired && !entry.authConfigured;
    const actionDisabled =
      !canOperate || missingAuth || Boolean(installConflict) || Boolean(installingID);
    const actionTitle = conflictHint || (missingAuth ? t('plugin_store.auth_required_hint') : undefined);
    const visibleCapabilities: readonly string[] =
      entry.cpampAdaptation && entry.cpampAdaptation.tier === 'native'
        ? CPAMP_NATIVE_CAPABILITY_CHIPS.filter((capability) =>
            entry.cpampAdaptation?.capabilities.includes(capability)
          )
        : [];

    return (
      <article key={entryKey} className={styles.card}>
        <div className={styles.cardHeader}>
          <div className={styles.logoBox} aria-hidden="true">
            <StoreLogo src={logo} />
          </div>
          <div className={styles.cardTitleBlock}>
            <h2>
              {homepageURL ? (
                <a
                  className={styles.titleLink}
                  href={homepageURL}
                  target="_blank"
                  rel="noreferrer"
                  title={t('plugin_store.open_homepage')}
                  aria-label={t('plugin_store.open_homepage')}
                >
                  {displayName}
                </a>
              ) : (
                displayName
              )}
            </h2>
            <span>{entry.id}</span>
          </div>
          <div className={styles.badges}>
            {!isTrusted ? (
              <span className={styles.badgeThirdParty}>
                <IconShield size={12} />
                {t('plugin_store.badge_untrusted')}
              </span>
            ) : (
              <span className={styles.badgeTrust}>
                {t(
                  trust === 'cpamp'
                    ? 'plugin_store.trust_badge_cpamp'
                    : 'plugin_store.trust_badge_cpa_official'
                )}
              </span>
            )}
            {installConflict ? (
              <span className={styles.badgeWarn} title={conflictHint}>
                {t('plugin_store.badge_id_conflict')}
              </span>
            ) : !effectiveInstalled ? (
              <span className={styles.badgeMuted}>{t('plugin_store.badge_not_installed')}</span>
            ) : isUpdate ? (
              <span className={styles.badgeWarn}>{t('plugin_store.badge_update')}</span>
            ) : (
              <span className={styles.badgeOn}>{t('plugin_store.badge_installed')}</span>
            )}
            {effectiveInstalled && entry.effectiveEnabled ? (
              <span className={styles.badge}>{t('plugin_store.badge_effective')}</span>
            ) : null}
            {entry.authRequired ? (
              <span className={entry.authConfigured ? styles.badge : styles.badgeWarn}>
                {authText}
              </span>
            ) : null}
            {entry.cpampAdaptation ? (
              <span
                className={
                  entry.cpampAdaptation.tier === 'native'
                    ? styles.adaptationBadgeNative
                    : styles.adaptationBadgeCompatible
                }
                title={buildAdaptationTooltip(entry.cpampAdaptation, t, language)}
                data-tier={entry.cpampAdaptation.tier}
              >
                {t(
                  entry.cpampAdaptation.tier === 'native'
                    ? 'plugin_store.adaptation_badge_native'
                    : 'plugin_store.adaptation_badge_compatible'
                )}
              </span>
            ) : null}
          </div>
        </div>

        {visibleCapabilities.length > 0 ? (
          <div className={styles.adaptationCapabilities}>
            {visibleCapabilities.map((capability) => (
              <span key={`${entryKey}-cap-${capability}`} className={styles.adaptationChip}>
                {t(ADAPTATION_CHIP_LABEL_KEYS[capability])}
              </span>
            ))}
          </div>
        ) : null}

        {displayDescription ? (
          <p
            className={styles.description}
            title={displayDescription}
          >
            {displayDescription}
          </p>
        ) : null}

        {decodedTags.length > 0 ? (
          <div className={styles.tags}>
            {decodedTags.slice(0, STORE_MAX_VISIBLE_TAGS).map((tag) => (
              <span key={`${entryKey}-tag-${tag}`}>{tag}</span>
            ))}
            {decodedTags.length > STORE_MAX_VISIBLE_TAGS ? (
              <span
                className={styles.tagsOverflow}
                title={decodedTags.slice(STORE_MAX_VISIBLE_TAGS).join(', ')}
              >
                +{decodedTags.length - STORE_MAX_VISIBLE_TAGS}
              </span>
            ) : null}
          </div>
        ) : null}
        <div className={styles.cardDetails}>
          {metaItems.length > 0 ? (
            <div className={styles.meta}>
              {metaItems.map((item) => (
                <span
                  key={`${entryKey}-meta-${item.key}`}
                  className={styles.metaItem}
                  data-tone={item.tone}
                  title={item.title}
                >
                  <span className={styles.metaLabel}>{item.label}</span>
                  <span className={styles.metaValue}>{item.value}</span>
                </span>
              ))}
            </div>
          ) : null}
        </div>

        {repositoryURL ? (
          <a
            className={styles.repoLink}
            href={repositoryURL}
            target="_blank"
            rel="noreferrer"
            title={t('plugin_store.open_repository')}
            aria-label={t('plugin_store.open_repository')}
          >
            <IconGithub size={13} />
            <span>{repoSlug || entry.id}</span>
            <IconExternalLink size={11} />
          </a>
        ) : null}

        <div className={styles.cardFooter}>
          <div className={styles.cardActions}>
            {installConflict ? (
              <>
                <Button
                  size="sm"
                  onClick={() => handleInstall(entry)}
                  disabled={actionDisabled}
                  loading={installingID === entryKey}
                  title={actionTitle}
                >
                  <IconDownload size={14} />
                  {t('plugin_store.install')}
                </Button>
                <Button variant="secondary" size="sm" onClick={handleManageInstalled}>
                  <IconSettings size={14} />
                  {t('plugin_store.manage')}
                </Button>
              </>
            ) : !effectiveInstalled ? (
              <Button
                size="sm"
                onClick={() => handleInstall(entry)}
                disabled={actionDisabled}
                loading={installingID === entryKey}
                title={actionTitle}
              >
                <IconDownload size={14} />
                {t('plugin_store.install')}
              </Button>
            ) : (
              <>
                <Button
                  variant="secondary"
                  size="sm"
                  onClick={() => handleReinstall(entry)}
                  disabled={!canOperate || Boolean(installingID)}
                  loading={reinstallingCurrent}
                >
                  <IconRefreshCw size={14} />
                  {t('plugin_store.reinstall_plugin')}
                </Button>
                {isUpdate ? (
                  <Button
                    size="sm"
                    onClick={() => handleInstall(entry)}
                    disabled={actionDisabled}
                    loading={installingCurrent}
                    title={actionTitle}
                  >
                    <IconRefreshCw size={14} />
                    {t('plugin_store.update')}
                  </Button>
                ) : null}
                <Button variant="secondary" size="sm" onClick={handleManageInstalled}>
                  <IconSettings size={14} />
                  {t('plugin_store.manage')}
                </Button>
              </>
            )}
          </div>
          {effectiveInstalled ? (
            <div className={styles.deleteActions}>
              <Button
                variant="secondary"
                size="sm"
                iconOnly
                className={styles.dangerIconButton}
                onClick={() => handleDeleteInstalled(entry)}
                disabled={!canOperate || Boolean(installingID)}
                loading={deletingCurrent}
                title={t('plugin_store.delete_plugin')}
                aria-label={t('plugin_store.delete_plugin')}
              >
                <IconTrash2 size={14} />
              </Button>
            </div>
          ) : null}
        </div>
      </article>
    );
  };

  return (
    <div className={styles.page}>
      {error ? (
        <div className={styles.errorBox}>
          <span>{error.message}</span>
          {error.kind !== 'unsupported' ? (
            <Button variant="secondary" size="sm" onClick={loadStore} disabled={loading}>
              {t('plugin_store.retry')}
            </Button>
          ) : null}
        </div>
      ) : null}

      {restartNames.length > 0 ? (
        <div className={styles.warningBox}>
          {t('plugin_store.restart_required_banner', { plugins: restartNames.join(', ') })}
        </div>
      ) : null}

      {data && data.sourceErrors.length > 0 ? (
        <section className={styles.sourceErrorList}>
          <strong>{t('plugin_store.source_errors_title')}</strong>
          {data.sourceErrors.map((sourceError, index) => (
            <span
              key={`${sourceError.sourceId || sourceError.sourceUrl}-${sourceError.message}-${index}`}
            >
              {(isCpampPluginStoreSource({
                isCpamp: sourceError.isCpamp,
                sourceUrl: sourceError.sourceUrl,
              })
                ? t('plugin_store.cpamp_source_name')
                : '') ||
                sourceError.sourceName ||
                sourceError.sourceId ||
                sourceError.sourceUrl ||
                t('plugin_store.unknown_source')}
              {sourceError.message ? `: ${sourceError.message}` : ''}
            </span>
          ))}
        </section>
      ) : null}

      <PageControlBar
        leading={tabsControl ? <div className={styles.summaryTabs}>{tabsControl}</div> : null}
        actions={
          <>
            {!tabsControl ? (
              <Button variant="secondary" size="sm" onClick={handleManageInstalled}>
                <IconSettings size={15} />
                {t('plugin_store.manage')}
              </Button>
            ) : null}
            <Button
              variant="secondary"
              size="sm"
              onClick={loadStore}
              disabled={!connected || !supportsPlugin || loading}
              loading={loading}
            >
              {loading ? null : <IconRefreshCw size={15} />}
              {t('plugin_store.refresh')}
            </Button>
          </>
        }
        toolbar={
          <div className={styles.controlToolbar}>
            <Input
              type="search"
              value={filter}
              onChange={(event) => {
                setFilter(event.target.value);
                setPage(1);
              }}
              placeholder={t('plugin_store.search_placeholder')}
              aria-label={t('plugin_store.search_label')}
              rightElement={<IconSearch size={16} />}
            />
            {!initialLoading ? (
              <SegmentedTabs<StoreStatusFilter>
                variant="joined"
                responsiveFullWidth={false}
                idBase="plugin-store-filter"
                ariaLabel={t('plugin_store.filter_label')}
                items={statusFilterTabs}
                activeTab={statusFilter}
                onChange={(nextFilter) => {
                  setStatusFilter(nextFilter);
                  setPage(1);
                }}
              />
            ) : null}
            {!initialLoading ? (
              <div className={styles.filterSelectGroup}>
                <Select
                  value={sourceFilter}
                  options={sourceFilterOptions}
                  onChange={(nextValue) => {
                    setSourceFilter(nextValue as StoreSourceFilter);
                    setPage(1);
                  }}
                  ariaLabel={t('plugin_store.source_filter_label')}
                  size="sm"
                  fullWidth={false}
                  triggerClassName={styles.filterSelect}
                />
                <Select
                  value={adaptationFilter}
                  options={adaptationFilterOptions}
                  onChange={(nextValue) => {
                    setAdaptationFilter(nextValue as StoreAdaptationFilter);
                    setPage(1);
                  }}
                  ariaLabel={t('plugin_store.adaptation_filter_label')}
                  size="sm"
                  fullWidth={false}
                  triggerClassName={styles.filterSelect}
                />
              </div>
            ) : null}
            {cpampSourceStatus && cpampSourceStatus.editable === true ? (
              <ToggleSwitch
                className={styles.sourceSwitch}
                size="sm"
                checked={cpampSourceStatus.configured === true}
                onChange={handleCpampSourceToggle}
                disabled={cpampSourceBusy || !canOperate}
                label={t('plugin_store.cpamp_source_switch_label')}
                ariaLabel={t('plugin_store.cpamp_source_switch_label')}
                title={t(
                  cpampSourceStatus.configured === true
                    ? 'plugin_store.cpamp_source_switch_disable_title'
                    : 'plugin_store.cpamp_source_switch_enable_title'
                )}
              />
            ) : cpampSourceStatus &&
              cpampSourceStatus.editable === false &&
              cpampSourceStatus.mode === 'private' ? (
              <span
                className={styles.sourceSwitchHint}
                title={t('plugin_store.cpamp_source_private_unavailable')}
              >
                <ToggleSwitch
                  size="sm"
                  checked={cpampSourceStatus.configured === true}
                  onChange={() => undefined}
                  disabled
                  label={t('plugin_store.cpamp_source_switch_label')}
                  ariaLabel={t('plugin_store.cpamp_source_switch_label')}
                />
                <span className={styles.sourceSwitchHintText}>
                  {t('plugin_store.cpamp_source_private_unavailable')}
                </span>
              </span>
            ) : null}
            {data ? (
              <div className={styles.toolbarMeta}>
                <span className={styles.toolbarMetaStat}>
                  <span>{t('plugin_store.sources')}</span>
                  <strong>{data.sources.length}</strong>
                </span>
                <span className={styles.toolbarMetaDivider} aria-hidden="true">
                  ·
                </span>
                <span
                  className={styles.toolbarMetaPath}
                  title={`${t('plugin_store.plugins_dir')}: ${data.pluginsDir || 'plugins'}`}
                >
                  <code>{data.pluginsDir || 'plugins'}</code>
                </span>
              </div>
            ) : null}
          </div>
        }
      />

      {data && !data.pluginsEnabled ? (
        <div className={styles.warningBox}>
          <span>{t('plugin_store.global_disabled_hint')}</span>
          <Button variant="secondary" size="sm" onClick={() => navigate('/config')}>
            <IconSettings size={15} />
            {t('plugin_management.open_gateway_config')}
          </Button>
        </div>
      ) : null}

      {initialLoading || visiblePlugins.length > 0 || !error ? (
        <section className={styles.storeContentSurface}>
          {initialLoading ? (
            <WorkspaceCardsSkeleton
              count={6}
              columns={3}
              testId="plugin-store-loading-skeleton"
              label={t('common.loading')}
            />
          ) : visiblePlugins.length === 0 ? (
            stats.total === 0 ? (
              <EmptyState
                variant="canvas"
                title={t('plugin_store.no_plugins')}
                description={t('plugin_store.no_plugins_desc')}
                action={
                  <Button variant="secondary" size="sm" onClick={loadStore} disabled={!connected}>
                    <IconRefreshCw size={15} />
                    {t('plugin_store.refresh')}
                  </Button>
                }
              />
            ) : (
              <EmptyState
                variant="canvas"
                title={t('plugin_store.no_matches')}
                description={t('plugin_store.no_matches_desc')}
                action={
                  hasActiveFilters ? (
                    <Button
                      variant="secondary"
                      size="sm"
                      onClick={() => {
                        setFilter('');
                        setStatusFilter('all');
                        setSourceFilter('all');
                        setAdaptationFilter('all');
                        setPage(1);
                      }}
                    >
                      {t('plugin_store.clear_filters')}
                    </Button>
                  ) : undefined
                }
              />
            )
          ) : (
            <>
              {groupStorePluginsByShelf(paginatedPlugins).map((group) => (
                <section
                  key={group.shelf}
                  className={styles.shelf}
                  data-shelf={group.shelf}
                  aria-label={t(SHELF_LABEL_KEYS[group.shelf])}
                >
                  <header className={styles.shelfHeader}>
                    <h3>{t(SHELF_LABEL_KEYS[group.shelf])}</h3>
                    <span className={styles.shelfCount}>{group.plugins.length}</span>
                  </header>
                  <div className={styles.grid}>
                    {group.plugins.map((entry) => renderCard(entry))}
                  </div>
                </section>
              ))}
              <LocalizedPaginationFooter
                variant="inset"
                currentPage={currentPage}
                totalPages={totalPages}
                totalCount={visiblePlugins.length}
                startItem={paginationStartItem}
                endItem={paginationEndItem}
                pageSize={resolvedPageSize}
                pageSizeOptions={STORE_PAGE_SIZE_OPTIONS}
                onPageChange={setPage}
                onPageSizeChange={handlePageSizeChange}
              />
            </>
          )}
        </section>
      ) : null}
      <PluginInstallGateModal
        open={Boolean(gateEntry)}
        entry={gateEntry}
        isUpdate={gateIsUpdate}
        installing={
          gateEntry
            ? installingID === getStoreEntryKey(gateEntry) ||
              installingID === `${getStoreEntryKey(gateEntry)}:reinstall`
            : false
        }
        logoUrl={gateEntry ? resolveEntryLogoWithProxy(gateEntry) : ''}
        onClose={handleGateClose}
        onConfirm={handleGateConfirm}
      />
      <PluginInstallOptionsModal
        key={installOptionsEntry ? getStoreEntryKey(installOptionsEntry) : 'closed'}
        entry={installOptionsEntry}
        isUpdate={installOptionsIsUpdate}
        version={installVersion}
        installing={installOptionsEntry ? installingID === getStoreEntryKey(installOptionsEntry) : false}
        onVersionChange={setInstallVersion}
        onClose={handleInstallOptionsClose}
        onConfirm={handleInstallOptionsConfirm}
      />
    </div>
  );
}
