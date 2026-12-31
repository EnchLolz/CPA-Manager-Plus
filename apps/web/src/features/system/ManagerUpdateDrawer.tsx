import {
  Fragment,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type ChangeEvent,
  type ReactNode,
} from 'react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/Button';
import { Drawer } from '@/components/ui/Drawer';
import { Input } from '@/components/ui/Input';
import { SegmentedTabs } from '@/components/ui/SegmentedTabs';
import { Select } from '@/components/ui/Select';
import {
  DRAWER_WIDTH,
  DrawerActionFooter,
  DrawerBodyShell,
  DrawerDefinitionList,
  DrawerDlRow,
  DrawerEmptyBox,
  DrawerIdentityHeader,
  DrawerNotice,
  DrawerSectionCard,
  DrawerSettingList,
  DrawerSettingRow,
  DrawerStatusPill,
  DrawerTabBar,
  DrawerTabPanel,
  DrawerViewport,
  type DrawerStatusTone,
} from '@/components/common/WorkspaceDrawer';
import {
  IconArrowUpFromLine,
  IconCheck,
  IconChevronDown,
  IconChevronUp,
  IconCopy,
  IconDownload,
  IconExternalLink,
  IconFileText,
  IconInfo,
  IconPencil,
  IconRefreshCw,
  IconShieldCheck,
  IconSlidersHorizontal,
  IconTrash2,
  IconTriangleAlert,
  IconX,
} from '@/components/ui/icons';
import {
  buildDashboardVersionReleaseURL,
  normalizeDashboardReleaseTag,
} from '@/features/dashboard/versionReleaseLinks';
import { copyToClipboard } from '@/utils/clipboard';
import {
  DEFAULT_SLOT_CDN_PRESETS,
  buildOfflineSlotDownloadGuidance,
  findMatchedSlotAsset,
  type DockerImageRole,
  type OfflineSlotDownloadGuidance,
  type ReleaseInfo,
  type SelfUpdateStatus,
  type SlotAsset,
  type UpdateChannel,
  type UpdateStatus,
} from './managerUpdateApi';
import {
  formatReleaseContent,
  type ReleaseBlock,
  type ReleaseInlineToken,
} from './releaseNotesFormatter';
import { isSafeGuideUrl, type SelfUpdateErrorGuidance } from './updateErrorClassifier';
import { normalizeSafeHttpUrl } from '@/utils/httpUrl';
import styles from './ManagerUpdatePage.module.scss';

export type ManagerUpdateDrawerTab = 'offline' | 'release' | 'settings';

export interface StagedSlotItem {
  version: string;
  isNewer: boolean;
  isRunning?: boolean;
  isProtected: boolean;
  isFailedRolledBack?: boolean;
}

export interface DrawerChannelOption {
  value: UpdateChannel;
  label: string;
}

export interface ArchiveFileValidationError {
  key: string;
  values?: Record<string, string>;
}

export interface ManagerUpdateDrawerProps {
  open: boolean;
  activeTab: ManagerUpdateDrawerTab;
  onTabChange: (tab: ManagerUpdateDrawerTab) => void;
  onClose: () => void;
  available: boolean;
  busy: boolean;
  status: UpdateStatus | null;
  statusTone: DrawerStatusTone;
  currentVersion: string;
  runningVersion: string;
  baseImageVersion: string;
  runningSlot: string;
  panelVersion: string;
  channel: string;
  channelOptions: ReadonlyArray<DrawerChannelOption>;
  onChangeChannel: (channel: UpdateChannel) => void | Promise<void>;
  info?: ReleaseInfo;
  upgradeAllowed: boolean;
  activeSelfUpdate?: SelfUpdateStatus;
  selfUpdateSupported: boolean;
  recoveryRequired: boolean;
  hasConnection: boolean;
  slotBusy: boolean;
  inTrialOrReconnect: boolean;
  ambiguousLocked?: boolean;
  offlineFile: File | null;
  offlineUploadError: ArchiveFileValidationError | null;
  offlineVersion: string;
  offlineVersionValid: boolean;
  offlineVersionAutoDetected: boolean;
  onSelectOfflineFile: (file: File | null) => void;
  onClearOfflineFile: () => void;
  onChangeOfflineVersion: (value: string) => void;
  onOfflineUpload: (options?: { autoActivate?: boolean }) => void | Promise<void>;
  activeOfflineUploadMode: 'stage' | 'activate' | null;
  slotProgressUI: ReactNode;
  slotErrorGuidance: SelfUpdateErrorGuidance | null;
  stagedSlots: ReadonlyArray<StagedSlotItem>;
  onActivateStaged: (version: string) => void;
  onDeleteStaged: (version: string) => Promise<boolean>;
  onCheckNow?: () => void | Promise<void>;
  checking?: boolean;
  checkDisabled?: boolean;
  matchedSlotAsset?: SlotAsset;
  hostPlatform?: string;
  cdnPresets?: ReadonlyArray<string>;
  cdnPrefix?: string;
  onCdnPrefixChange?: (value: string) => void;
}

export const RECOVERY_RESTORE_COMMAND = 'cpamp restore-pre-migrate --latest --confirm';

function formatMB(bytes: number): string {
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

export function sanitizeShellArg(value: string): string {
  return /^[A-Za-z0-9._:@/-]+$/.test(value) ? value : `'${value.replace(/'/g, `'\\''`)}'`;
}

function sanitizePowerShellArg(value: string): string {
  return `'${value.replace(/'/g, "''")}'`;
}

export type NativeAssetClassification =
  | { kind: 'linux-tarball'; extractedDir: string; os: 'linux'; arch: 'amd64' | 'arm64' }
  | { kind: 'darwin-tarball'; extractedDir: string; os: 'darwin'; arch: 'amd64' | 'arm64' }
  | { kind: 'windows-zip'; extractedDir: string; os: 'windows'; arch: 'amd64' | 'arm64' }
  | { kind: 'unknown' };

const CANONICAL_NATIVE_ASSET_PATTERN =
  /^cpamp-native-v2_([A-Za-z0-9][A-Za-z0-9._+-]*)_(linux|darwin|windows)_(amd64|arm64)\.(tar\.gz|zip)$/;

export function classifyNativeAsset(asset: string): NativeAssetClassification {
  const match = CANONICAL_NATIVE_ASSET_PATTERN.exec(asset);
  if (!match) return { kind: 'unknown' };
  const [, tag, os, arch, ext] = match;
  if (tag.includes('..')) return { kind: 'unknown' };
  if (os === 'linux' && ext === 'tar.gz') {
    return {
      kind: 'linux-tarball',
      extractedDir: asset.slice(0, -'.tar.gz'.length),
      os,
      arch: arch as 'amd64' | 'arm64',
    };
  }
  if (os === 'darwin' && ext === 'tar.gz') {
    return {
      kind: 'darwin-tarball',
      extractedDir: asset.slice(0, -'.tar.gz'.length),
      os,
      arch: arch as 'amd64' | 'arm64',
    };
  }
  if (os === 'windows' && ext === 'zip') {
    return {
      kind: 'windows-zip',
      extractedDir: asset.slice(0, -'.zip'.length),
      os,
      arch: arch as 'amd64' | 'arm64',
    };
  }
  return { kind: 'unknown' };
}

export function buildLinuxNativeUpgradeCommand(
  downloadUrl: string,
  asset: string,
  extractedDir: string
): string {
  const safeDownloadUrl = sanitizeShellArg(downloadUrl);
  const safeAsset = sanitizeShellArg(asset);
  const safeExtractedDir = sanitizeShellArg(extractedDir);
  return `curl -fLO ${safeDownloadUrl} && tar -xzf ${safeAsset} && sudo ./${safeExtractedDir}/cpampctl upgrade --home /opt/cpamp`;
}

export function buildDarwinNativeDownloadCommand(downloadUrl: string, asset: string): string {
  const safeDownloadUrl = sanitizeShellArg(downloadUrl);
  const safeAsset = sanitizeShellArg(asset);
  return `curl -fLO ${safeDownloadUrl} && tar -xzf ${safeAsset}`;
}

export function buildWindowsNativeDownloadCommand(downloadUrl: string, asset: string): string {
  const psUrl = sanitizePowerShellArg(downloadUrl);
  const psAsset = sanitizePowerShellArg(asset);
  return `Invoke-WebRequest -Uri ${psUrl} -OutFile ${psAsset}; if ($?) { Expand-Archive -Path ${psAsset} -DestinationPath '.' -Force }`;
}

function normalizeComposeServiceName(raw: string): string {
  const trimmed = raw.trim();
  return /^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(trimmed) ? trimmed : 'cpamp';
}

function parseHostPlatform(hostPlatform?: string): { os?: string; arch?: string } | null {
  const normalized = hostPlatform?.trim().toLowerCase();
  if (!normalized) return null;
  const parts = normalized
    .split('/')
    .map((part) => part.trim())
    .filter(Boolean);
  const normalizeOS = (raw?: string): string | undefined => {
    if (!raw) return undefined;
    if (raw === 'linux' || raw === 'darwin' || raw === 'windows') return raw;
    return undefined;
  };
  const normalizeArch = (raw?: string): string | undefined => {
    if (!raw) return undefined;
    if (raw === 'arm64' || raw === 'aarch64') return 'arm64';
    if (raw === 'amd64' || raw === 'x86_64' || raw === 'x64') return 'amd64';
    return undefined;
  };
  if (parts.length >= 2) {
    const os = normalizeOS(parts[0]);
    const arch = normalizeArch(parts[1]);
    if (os || arch) return { os, arch };
    return null;
  }
  const arch = normalizeArch(parts[0]);
  if (arch) return { arch };
  const os = normalizeOS(parts[0]);
  if (os) return { os };
  return null;
}

export function pickDefaultNativeAsset(assets: string[], hostPlatform?: string): string | null {
  if (assets.length === 0) return null;
  const parsedHost = parseHostPlatform(hostPlatform);
  const hasKnownHostPlatform = Boolean(parsedHost?.os && parsedHost?.arch);
  let os = parsedHost?.os;
  let arch = parsedHost?.arch;
  if (!parsedHost && typeof navigator !== 'undefined') {
    const hint = `${navigator.userAgent} ${navigator.platform}`.toLowerCase();
    os =
      hint.includes('mac') || hint.includes('darwin')
        ? 'darwin'
        : hint.includes('win')
          ? 'windows'
          : 'linux';
    arch = hint.includes('arm64') || hint.includes('aarch64') ? 'arm64' : 'amd64';
  }
  if (!os && !arch) return assets[0];
  const preferredExt = os === 'windows' ? '.zip' : os ? '.tar.gz' : '';
  const exactMatch =
    (os && arch && preferredExt
      ? assets.find((asset) => asset.toLowerCase().endsWith(`_${os}_${arch}${preferredExt}`))
      : undefined) ||
    (os && arch
      ? assets.find((asset) => asset.toLowerCase().includes(`_${os}_${arch}.`))
      : undefined);
  if (exactMatch) return exactMatch;
  if (hasKnownHostPlatform) return null;
  return (
    (os && preferredExt
      ? assets.find((asset) => {
          const lower = asset.toLowerCase();
          return lower.includes(`_${os}_`) && lower.endsWith(preferredExt);
        })
      : undefined) ||
    (os ? assets.find((asset) => asset.toLowerCase().includes(`_${os}_`)) : undefined) ||
    (arch ? assets.find((asset) => asset.toLowerCase().includes(`_${arch}.`)) : undefined) ||
    assets[0]
  );
}

function formatDeploymentVariant(
  variant: UpdateStatus['deployment_variant'],
  t: (key: string) => string
): string {
  if (variant === 'docker-full') return t('manager_updates.deployment_variant_docker_full');
  if (variant === 'docker-slim') return t('manager_updates.deployment_variant_docker_slim');
  if (variant === 'native') return t('manager_updates.deployment_variant_native');
  return variant || '';
}

function renderReleaseInlineTokens(tokens: ReadonlyArray<ReleaseInlineToken>) {
  return tokens.map((token, idx) => {
    if (token.kind === 'code') {
      return (
        <code key={idx} className={styles.releaseInlineCode}>
          {token.text}
        </code>
      );
    }
    if (token.kind === 'strong') {
      return <strong key={idx}>{token.text}</strong>;
    }
    return <Fragment key={idx}>{token.text}</Fragment>;
  });
}

export function ReleaseNotesContent({
  blocks,
  maxListItems,
  compact = false,
  className,
}: {
  blocks: ReadonlyArray<ReleaseBlock>;
  maxListItems?: number;
  compact?: boolean;
  className?: string;
}) {
  if (blocks.length === 0) return null;

  if (compact) {
    const listItems: ReleaseInlineToken[][] = [];
    for (const block of blocks) {
      if (block.kind === 'list') {
        for (const item of block.items) {
          listItems.push(item);
          if (maxListItems !== undefined && listItems.length >= maxListItems) break;
        }
      }
      if (maxListItems !== undefined && listItems.length >= maxListItems) break;
    }

    if (listItems.length > 0) {
      return (
        <ul
          className={
            className ? `${styles.calloutBulletList} ${className}` : styles.calloutBulletList
          }
        >
          {listItems.map((item, idx) => (
            <li key={idx}>{renderReleaseInlineTokens(item)}</li>
          ))}
        </ul>
      );
    }

    const leadParagraph = blocks.find(
      (block): block is Extract<ReleaseBlock, { kind: 'paragraph' | 'note' }> =>
        block.kind === 'paragraph' || block.kind === 'note'
    );
    if (leadParagraph) {
      return (
        <p className={className ? `${styles.calloutDesc} ${className}` : styles.calloutDesc}>
          {renderReleaseInlineTokens(leadParagraph.tokens)}
        </p>
      );
    }

    const firstHeading = blocks.find(
      (block): block is Extract<ReleaseBlock, { kind: 'heading' }> => block.kind === 'heading'
    );
    if (firstHeading) {
      return (
        <p className={className ? `${styles.calloutDesc} ${className}` : styles.calloutDesc}>
          {firstHeading.text}
        </p>
      );
    }

    return null;
  }

  return (
    <div
      className={
        className ? `${styles.releaseNotesContent} ${className}` : styles.releaseNotesContent
      }
    >
      {blocks.map((block, idx) => {
        if (block.kind === 'heading') {
          return (
            <h4 key={idx} className={styles.releaseHeading}>
              {block.text}
            </h4>
          );
        }
        if (block.kind === 'list') {
          const items =
            maxListItems !== undefined ? block.items.slice(0, maxListItems) : block.items;
          return (
            <ul key={idx} className={styles.releaseBulletList}>
              {items.map((item, itemIdx) => (
                <li key={itemIdx}>{renderReleaseInlineTokens(item)}</li>
              ))}
            </ul>
          );
        }
        if (block.kind === 'note') {
          return (
            <p key={idx} className={styles.drawerReleaseNoteCallout}>
              {renderReleaseInlineTokens(block.tokens)}
            </p>
          );
        }
        return (
          <p key={idx} className={styles.releaseParagraph}>
            {renderReleaseInlineTokens(block.tokens)}
          </p>
        );
      })}
    </div>
  );
}

function DrawerReleaseDetails({
  info,
  action,
  deploymentVariant,
  hostPlatform,
  matchedSlotAsset,
  upgradeAllowed,
  selfUpdateSupported,
  defaultManualExpanded = false,
}: {
  info: ReleaseInfo;
  action: UpdateStatus['upgrade_action'];
  deploymentVariant: UpdateStatus['deployment_variant'];
  hostPlatform?: UpdateStatus['host_platform'];
  matchedSlotAsset?: SlotAsset;
  upgradeAllowed: boolean;
  selfUpdateSupported: boolean;
  defaultManualExpanded?: boolean;
}) {
  const { t, i18n } = useTranslation();
  const [deploymentOverride, setDeploymentOverride] = useState<{
    variant: UpdateStatus['deployment_variant'];
    value: 'docker' | 'native';
  } | null>(null);
  const defaultDeployment = deploymentVariant === 'native' ? 'native' : 'docker';
  const deployment =
    deploymentOverride && deploymentOverride.variant === deploymentVariant
      ? deploymentOverride.value
      : defaultDeployment;
  const setDeployment = (value: 'docker' | 'native') =>
    setDeploymentOverride({ variant: deploymentVariant, value });

  const [dockerVariantOverride, setDockerVariantOverride] = useState<{
    variant: UpdateStatus['deployment_variant'];
    value: DockerImageRole;
  } | null>(null);
  const defaultDockerVariant: DockerImageRole =
    deploymentVariant === 'docker-slim' ? 'slim' : 'full';
  const dockerVariant =
    dockerVariantOverride && dockerVariantOverride.variant === deploymentVariant
      ? dockerVariantOverride.value
      : defaultDockerVariant;
  const setDockerVariant = (value: DockerImageRole) =>
    setDockerVariantOverride({ variant: deploymentVariant, value });

  const [dockerRegistry, setDockerRegistry] = useState<'dockerhub' | 'ghcr'>('dockerhub');
  const [dockerMode, setDockerMode] = useState<'compose' | 'run'>('compose');
  const [dockerTarget, setDockerTarget] = useState('cpamp');
  const [copyState, setCopyState] = useState<'idle' | 'copied' | 'copy_failed'>('idle');
  const [commandCopyState, setCommandCopyState] = useState<'idle' | 'copied' | 'copy_failed'>(
    'idle'
  );
  const [nativeCommandCopyState, setNativeCommandCopyState] = useState<
    'idle' | 'copied' | 'copy_failed'
  >('idle');
  const copyTimerRef = useRef<number | undefined>(undefined);
  const commandTimerRef = useRef<number | undefined>(undefined);
  const nativeTimerRef = useRef<number | undefined>(undefined);

  const direct = action === 'direct' && !info.update.migration_required && !info.update.breaking;
  const collapsibleManualUpgrade = selfUpdateSupported && direct;
  const [manualExpanded, setManualExpanded] = useState(defaultManualExpanded);
  useEffect(() => {
    if (defaultManualExpanded) {
      setManualExpanded(true);
    }
  }, [defaultManualExpanded]);
  const showManualUpgradeContent = !collapsibleManualUpgrade || manualExpanded;
  const releaseUrl =
    normalizeSafeHttpUrl(buildDashboardVersionReleaseURL('manager', info.release.version)) ?? '';
  const releaseTag = normalizeDashboardReleaseTag(info.release.version) || info.release.version;
  const dockerImages = info.distribution.docker.images ?? [];
  const registryRepo = dockerRegistry === 'ghcr' ? 'ghcr.io/cpamp-hq/cpamp' : 'seakee/cpamp';
  const matchedImage =
    dockerImages.find((entry) => entry.role === dockerVariant && entry.name === registryRepo) ??
    dockerImages.find((entry) => entry.role === dockerVariant) ??
    dockerImages.find((entry) => entry.name === registryRepo) ??
    dockerImages[0];
  const baseVersionTag = (info.distribution.docker.version_tag || info.release.version).replace(
    /^v/,
    ''
  );
  const fallbackTag = dockerVariant === 'full' ? `${baseVersionTag}-full` : baseVersionTag;
  const image = matchedImage
    ? matchedImage.digest
      ? `${matchedImage.name}:${matchedImage.tag}@${matchedImage.digest}`
      : `${matchedImage.name}:${matchedImage.tag}`
    : `${registryRepo}:${fallbackTag}`;
  const language = i18n.language.startsWith('zh') ? 'zh' : 'en';
  const summaryText = (info.content.summary[language] || info.content.summary.en || '').trim();
  const releaseNotes = (info.content.notes[language] || info.content.notes.en || '').trim();
  const isSingleLineNotesUrl = /^https?:\/\/\S+$/i.test(releaseNotes);
  const safeUpgradeGuideUrl = isSafeGuideUrl(info.update.upgrade_guide_url)
    ? normalizeSafeHttpUrl(info.update.upgrade_guide_url)
    : null;
  const effectiveReleaseUrl =
    normalizeSafeHttpUrl(
      isSingleLineNotesUrl && isSafeGuideUrl(releaseNotes) ? releaseNotes : releaseUrl
    ) ?? '';
  const visibleReleaseNotes = isSingleLineNotesUrl ? '' : releaseNotes;
  const summaryBlocks = useMemo(() => formatReleaseContent(summaryText), [summaryText]);
  const notesBlocks = useMemo(
    () => formatReleaseContent(visibleReleaseNotes),
    [visibleReleaseNotes]
  );
  const effectiveSlotAsset =
    matchedSlotAsset ?? findMatchedSlotAsset(info.distribution.slot?.assets, hostPlatform);
  const matchedSlotSize =
    typeof effectiveSlotAsset?.size === 'number' &&
    Number.isFinite(effectiveSlotAsset.size) &&
    effectiveSlotAsset.size > 0
      ? effectiveSlotAsset.size
      : 0;
  const nativeAssets = info.distribution.native.assets;
  const nativeAssetsKey = nativeAssets.join('\0');
  const assetSelectionKey = `${hostPlatform ?? ''}\0${nativeAssetsKey}`;
  const defaultSelectedAsset = useMemo(
    () => pickDefaultNativeAsset(nativeAssets, hostPlatform),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [assetSelectionKey]
  );
  const [selectedAssetOverride, setSelectedAssetOverride] = useState<{
    key: string;
    value: string;
  } | null>(null);
  const selectedAsset =
    selectedAssetOverride && selectedAssetOverride.key === assetSelectionKey
      ? selectedAssetOverride.value
      : defaultSelectedAsset;
  const setSelectedAsset = (value: string) =>
    setSelectedAssetOverride({ key: assetSelectionKey, value });
  useEffect(
    () => () => {
      if (copyTimerRef.current !== undefined) globalThis.clearTimeout(copyTimerRef.current);
      if (commandTimerRef.current !== undefined) globalThis.clearTimeout(commandTimerRef.current);
      if (nativeTimerRef.current !== undefined) globalThis.clearTimeout(nativeTimerRef.current);
    },
    []
  );

  const scheduleReset = (timerRef: { current: number | undefined }, reset: () => void) => {
    if (timerRef.current !== undefined) globalThis.clearTimeout(timerRef.current);
    timerRef.current = globalThis.setTimeout(() => {
      timerRef.current = undefined;
      reset();
    }, 1800) as unknown as number;
  };

  const copyImage = async () => {
    const ok = await copyToClipboard(image);
    setCopyState(ok ? 'copied' : 'copy_failed');
    scheduleReset(copyTimerRef, () => setCopyState('idle'));
  };

  const safeTarget = normalizeComposeServiceName(dockerTarget);
  const safeImage = sanitizeShellArg(image);
  const dockerCommand =
    dockerMode === 'compose'
      ? `docker compose pull ${safeTarget} && docker compose up -d ${safeTarget}`
      : `docker pull ${safeImage}`;

  const copyDockerCommand = async () => {
    const ok = await copyToClipboard(dockerCommand);
    setCommandCopyState(ok ? 'copied' : 'copy_failed');
    scheduleReset(commandTimerRef, () => setCommandCopyState('idle'));
  };

  const activeAsset =
    selectedAsset && nativeAssets.includes(selectedAsset) ? selectedAsset : '';
  const assetDownloadUrl = activeAsset
    ? (normalizeSafeHttpUrl(
        `https://github.com/cpamp-hq/cpamp/releases/download/${encodeURIComponent(releaseTag)}/${encodeURIComponent(activeAsset)}`
      ) ?? '')
    : '';
  const assetClassification = classifyNativeAsset(activeAsset);
  const parsedHostPlatform = parseHostPlatform(hostPlatform);
  const isLinuxHostMismatch =
    assetClassification.kind === 'linux-tarball' &&
    Boolean(
      (parsedHostPlatform?.os && parsedHostPlatform.os !== assetClassification.os) ||
        (parsedHostPlatform?.arch && parsedHostPlatform.arch !== assetClassification.arch)
    );
  const nativeCommand = assetDownloadUrl
    ? assetClassification.kind === 'linux-tarball'
      ? isLinuxHostMismatch
        ? ''
        : buildLinuxNativeUpgradeCommand(
            assetDownloadUrl,
            activeAsset,
            assetClassification.extractedDir
          )
      : assetClassification.kind === 'darwin-tarball'
        ? buildDarwinNativeDownloadCommand(assetDownloadUrl, activeAsset)
        : assetClassification.kind === 'windows-zip'
          ? buildWindowsNativeDownloadCommand(assetDownloadUrl, activeAsset)
          : ''
    : '';
  const nativeCommandHintKey =
    assetClassification.kind === 'linux-tarball'
      ? isLinuxHostMismatch
        ? ''
        : 'manager_updates.native_command_hint'
      : assetClassification.kind === 'darwin-tarball'
        ? 'manager_updates.native_darwin_command_hint'
        : assetClassification.kind === 'windows-zip'
          ? 'manager_updates.native_windows_command_hint'
          : '';
  const copyNativeCommand = async () => {
    if (!nativeCommand) return;
    const ok = await copyToClipboard(nativeCommand);
    setNativeCommandCopyState(ok ? 'copied' : 'copy_failed');
    scheduleReset(nativeTimerRef, () => setNativeCommandCopyState('idle'));
  };

  const stageLabel = ['stable', 'rc', 'beta'].includes(info.release.stage)
    ? t('manager_updates.' + info.release.stage)
    : info.release.stage;

  return (
    <>
      <DrawerSectionCard
        title={<span className={styles.monoText}>{info.release.version}</span>}
        titleBadge={
          stageLabel || matchedSlotSize > 0 || info.compatibility.minimum_cpa_version ? (
            <span className={styles.drawerReleaseBadges}>
              {stageLabel && <DrawerStatusPill tone="info">{stageLabel}</DrawerStatusPill>}
              {matchedSlotSize > 0 && (
                <span className={styles.drawerReleaseMeta}>{formatMB(matchedSlotSize)}</span>
              )}
              {info.compatibility.minimum_cpa_version && (
                <DrawerStatusPill tone="neutral">
                  {t('manager_updates.minimum_cpa_badge', {
                    version: info.compatibility.minimum_cpa_version,
                  })}
                </DrawerStatusPill>
              )}
            </span>
          ) : undefined
        }
        metaActions={
          effectiveReleaseUrl ? (
            <a
              className={styles.secondaryLink}
              href={effectiveReleaseUrl}
              target="_blank"
              rel="noopener noreferrer"
            >
              {t('manager_updates.release_notes')}
              <IconExternalLink size={14} aria-hidden="true" />
            </a>
          ) : undefined
        }
      >
        {summaryBlocks.length > 0 && (
          <div className={styles.drawerSummary}>
            <ReleaseNotesContent blocks={summaryBlocks} />
          </div>
        )}
        {notesBlocks.length > 0 && (
          <div className={styles.drawerNotesBody}>
            <ReleaseNotesContent blocks={notesBlocks} />
          </div>
        )}
        {!direct && (
          <DrawerNotice tone="warning" icon={<IconInfo size={16} />} role="note">
            <p>{t('manager_updates.migration')}</p>
          </DrawerNotice>
        )}
        {upgradeAllowed && !direct && safeUpgradeGuideUrl && (
          <div className={styles.drawerActionRow}>
            <a
              className="btn btn-primary btn-sm"
              href={safeUpgradeGuideUrl}
              target="_blank"
              rel="noopener noreferrer"
            >
              {t('manager_updates.migration_guide')}
              <IconExternalLink size={14} aria-hidden="true" />
            </a>
          </div>
        )}
      </DrawerSectionCard>

      {upgradeAllowed && direct && (
        <DrawerSectionCard
          id="manager-upgrade-steps"
          title={
            collapsibleManualUpgrade
              ? t('manager_updates.manual_base_upgrade_optional')
              : t('manager_updates.upgrade_to', { version: info.release.version })
          }
          hint={
            collapsibleManualUpgrade ? t('manager_updates.manual_base_upgrade_hint') : undefined
          }
          metaActions={
            collapsibleManualUpgrade ? (
              <Button
                type="button"
                variant="ghost"
                size="xs"
                className={styles.manualUpgradeToggle}
                aria-expanded={manualExpanded}
                aria-controls="manager-upgrade-steps-body"
                onClick={() => setManualExpanded((prev) => !prev)}
              >
                {t(manualExpanded ? 'common.collapse' : 'common.expand')}
                {manualExpanded ? (
                  <IconChevronUp size={14} aria-hidden="true" />
                ) : (
                  <IconChevronDown size={14} aria-hidden="true" />
                )}
              </Button>
            ) : (
              <SegmentedTabs
                idBase="manager-deployment"
                variant="joined"
                responsiveFullWidth={false}
                items={[
                  { id: 'docker', label: t('manager_updates.docker') },
                  { id: 'native', label: t('manager_updates.native') },
                ]}
                activeTab={deployment}
                onChange={setDeployment}
                ariaLabel={t('manager_updates.deployment')}
                className={styles.commandSubTabs}
              />
            )
          }
        >
          {showManualUpgradeContent ? (
            <div id="manager-upgrade-steps-body" className={styles.manualUpgradeBody}>
              {collapsibleManualUpgrade && (
                <div className={styles.commandTargetRow}>
                  <span className={styles.commandLabel}>{t('manager_updates.deployment')}</span>
                  <SegmentedTabs
                    idBase="manager-deployment"
                    variant="joined"
                    responsiveFullWidth={false}
                    items={[
                      { id: 'docker', label: t('manager_updates.docker') },
                      { id: 'native', label: t('manager_updates.native') },
                    ]}
                    activeTab={deployment}
                    onChange={setDeployment}
                    ariaLabel={t('manager_updates.deployment')}
                    className={styles.commandSubTabs}
                  />
                </div>
              )}
              <div
                className={styles.drawerCommandPanel}
                role="tabpanel"
                aria-labelledby={'manager-deployment-' + deployment}
              >
            {deployment === 'docker' ? (
              <>
                <div className={styles.dockerControlsGrid}>
                  <div className={styles.commandTargetRow}>
                    <span className={styles.commandLabel}>
                      {t('manager_updates.docker_variant_label')}
                    </span>
                    <SegmentedTabs
                      idBase="manager-docker-variant"
                      variant="joined"
                      responsiveFullWidth={false}
                      items={[
                        { id: 'full', label: t('manager_updates.docker_variant_full') },
                        { id: 'slim', label: t('manager_updates.docker_variant_slim') },
                      ]}
                      activeTab={dockerVariant}
                      onChange={(value) => {
                        setDockerVariant(value);
                        setCopyState('idle');
                        setCommandCopyState('idle');
                      }}
                      ariaLabel={t('manager_updates.docker_variant_label')}
                      className={styles.commandSubTabs}
                    />
                  </div>
                  <div className={styles.commandTargetRow}>
                    <span className={styles.commandLabel}>
                      {t('manager_updates.docker_registry_label')}
                    </span>
                    <SegmentedTabs
                      idBase="manager-docker-registry"
                      variant="joined"
                      responsiveFullWidth={false}
                      items={[
                        { id: 'dockerhub', label: t('manager_updates.docker_registry_dockerhub') },
                        { id: 'ghcr', label: t('manager_updates.docker_registry_ghcr') },
                      ]}
                      activeTab={dockerRegistry}
                      onChange={(value) => {
                        setDockerRegistry(value);
                        setCopyState('idle');
                        setCommandCopyState('idle');
                      }}
                      ariaLabel={t('manager_updates.docker_registry_label')}
                      className={styles.commandSubTabs}
                    />
                  </div>
                  <div className={styles.commandTargetRow}>
                    <span className={styles.commandLabel}>
                      {t('manager_updates.docker_command_label')}
                    </span>
                    <SegmentedTabs
                      idBase="manager-docker-mode"
                      variant="joined"
                      responsiveFullWidth={false}
                      items={[
                        { id: 'compose', label: t('manager_updates.docker_compose') },
                        { id: 'run', label: t('manager_updates.docker_run') },
                      ]}
                      activeTab={dockerMode}
                      onChange={setDockerMode}
                      ariaLabel={t('manager_updates.docker_mode')}
                      className={styles.commandSubTabs}
                    />
                  </div>
                  {dockerMode === 'compose' && (
                    <div className={styles.commandTargetRow}>
                      <label htmlFor="manager-docker-target">
                        {t('manager_updates.docker_target_label')}
                      </label>
                      <input
                        id="manager-docker-target"
                        type="text"
                        className={styles.commandInput}
                        value={dockerTarget}
                        placeholder={t('manager_updates.docker_target_placeholder')}
                        onChange={(event) => setDockerTarget(event.target.value)}
                      />
                    </div>
                  )}
                </div>

                <div className={styles.imageRow}>
                  <code>{image}</code>
                  <Button type="button" variant="ghost" size="xs" onClick={() => void copyImage()}>
                    {copyState === 'copied' ? (
                      <IconCheck size={13} aria-hidden="true" />
                    ) : (
                      <IconCopy size={13} aria-hidden="true" />
                    )}
                    {copyState !== 'idle' ? (
                      <span role="status">
                        {t(
                          copyState === 'copied'
                            ? 'manager_updates.copied'
                            : 'manager_updates.copy_failed'
                        )}
                      </span>
                    ) : (
                      t('manager_updates.copy_image')
                    )}
                  </Button>
                </div>

                <p className={styles.commandHint}>
                  {t(
                    dockerMode === 'compose'
                      ? 'manager_updates.docker_compose_hint'
                      : 'manager_updates.docker_run_hint'
                  )}
                </p>

                <div className={styles.commandCodeRow}>
                  <pre>{dockerCommand}</pre>
                  <Button
                    type="button"
                    variant="ghost"
                    size="xs"
                    onClick={() => void copyDockerCommand()}
                  >
                    {commandCopyState === 'copied' ? (
                      <IconCheck size={13} aria-hidden="true" />
                    ) : (
                      <IconCopy size={13} aria-hidden="true" />
                    )}
                    {commandCopyState !== 'idle' ? (
                      <span role="status">
                        {t(
                          commandCopyState === 'copied'
                            ? 'manager_updates.copied'
                            : 'manager_updates.copy_command_failed'
                        )}
                      </span>
                    ) : (
                      t('manager_updates.copy_command')
                    )}
                  </Button>
                </div>
                <p className={styles.commandHint}>
                  {t('manager_updates.docker_update_scope_note')}
                </p>
              </>
            ) : (
              <>
                {nativeAssets.length > 0 ? (
                  <div className={styles.drawerNativeStack}>
                    {(nativeAssets.length > 1 || !activeAsset) && (
                      <Select
                        id="manager-native-asset"
                        value={activeAsset}
                        options={[
                          ...(!activeAsset
                            ? [
                                {
                                  value: '',
                                  label: hostPlatform
                                    ? `${hostPlatform} — ${t('manager_updates.native_package')}`
                                    : t('manager_updates.native_package'),
                                },
                              ]
                            : []),
                          ...nativeAssets.map((asset) => ({ value: asset, label: asset })),
                        ]}
                        onChange={setSelectedAsset}
                        ariaLabel={t('manager_updates.native_package')}
                        className={styles.nativeSelect}
                      />
                    )}
                    <div className={styles.nativeAssetActions}>
                      {assetDownloadUrl && (
                        <a
                          className="btn btn-secondary btn-sm"
                          href={assetDownloadUrl}
                          target="_blank"
                          rel="noopener noreferrer"
                        >
                          <IconDownload size={14} aria-hidden="true" />
                          {t('manager_updates.native_direct_download', { asset: activeAsset })}
                        </a>
                      )}
                      {releaseUrl && (
                        <a
                          className={styles.secondaryLink}
                          href={releaseUrl}
                          target="_blank"
                          rel="noopener noreferrer"
                        >
                          {t('manager_updates.native_download', { version: info.release.version })}
                          <IconExternalLink size={14} aria-hidden="true" />
                        </a>
                      )}
                    </div>
                    {nativeCommand ? (
                      <>
                        <p className={styles.commandHint}>
                          {t(nativeCommandHintKey)}
                        </p>
                        <div className={styles.commandCodeRow}>
                          <pre>{nativeCommand}</pre>
                          <Button
                            type="button"
                            variant="ghost"
                            size="xs"
                            onClick={() => void copyNativeCommand()}
                          >
                            {nativeCommandCopyState === 'copied' ? (
                              <IconCheck size={13} aria-hidden="true" />
                            ) : (
                              <IconCopy size={13} aria-hidden="true" />
                            )}
                            {nativeCommandCopyState !== 'idle' ? (
                              <span role="status">
                                {t(
                                  nativeCommandCopyState === 'copied'
                                    ? 'manager_updates.copied'
                                    : 'manager_updates.copy_command_failed'
                                )}
                              </span>
                            ) : (
                              t('manager_updates.copy_command')
                            )}
                          </Button>
                        </div>
                      </>
                    ) : activeAsset && isLinuxHostMismatch && assetClassification.kind === 'linux-tarball' ? (
                      <p className={styles.commandHint}>
                        {t('manager_updates.native_platform_mismatch_hint', {
                          target: `${assetClassification.os}/${assetClassification.arch}`,
                          host: hostPlatform ?? '',
                        })}
                      </p>
                    ) : activeAsset ? (
                      <p className={styles.commandHint}>
                        {t('manager_updates.native_unknown_asset_hint')}
                      </p>
                    ) : null}
                  </div>
                ) : releaseUrl ? (
                  <a
                    className={styles.secondaryLink}
                    href={releaseUrl}
                    target="_blank"
                    rel="noopener noreferrer"
                  >
                    {t('manager_updates.native_download', { version: info.release.version })}
                    <IconExternalLink size={14} aria-hidden="true" />
                  </a>
                ) : null}
              </>
            )}
            {safeUpgradeGuideUrl && (
              <a
                className={styles.guideLink}
                href={safeUpgradeGuideUrl}
                target="_blank"
                rel="noopener noreferrer"
              >
                {t('manager_updates.upgrade_guide')}
                <IconExternalLink size={14} aria-hidden="true" />
              </a>
            )}
              </div>
            </div>
          ) : null}
        </DrawerSectionCard>
      )}
    </>
  );
}

export function OfflineSlotPackageGuide({
  guidance,
  cdnPresets,
  cdnPrefix = '',
  onCdnPrefixChange,
}: {
  guidance: OfflineSlotDownloadGuidance;
  cdnPresets?: ReadonlyArray<string>;
  cdnPrefix?: string;
  onCdnPrefixChange?: (value: string) => void;
}) {
  const { t } = useTranslation();
  const mirrorPanelId = useId();
  const mirrorInputId = useId();
  const [mirrorEditorOpen, setMirrorEditorOpen] = useState(() => guidance.customPrefixInvalid);
  const [prevCustomPrefixInvalid, setPrevCustomPrefixInvalid] = useState(
    guidance.customPrefixInvalid
  );
  if (guidance.customPrefixInvalid !== prevCustomPrefixInvalid) {
    setPrevCustomPrefixInvalid(guidance.customPrefixInvalid);
    if (guidance.customPrefixInvalid) {
      setMirrorEditorOpen(true);
    }
  }
  const [copyState, setCopyState] = useState<'idle' | 'copied' | 'copy_failed'>('idle');
  const copyTimerRef = useRef<number | undefined>(undefined);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      if (copyTimerRef.current !== undefined) {
        globalThis.clearTimeout(copyTimerRef.current);
        copyTimerRef.current = undefined;
      }
    };
  }, []);

  const safeDirectDownloadUrl = normalizeSafeHttpUrl(guidance.directDownloadUrl);
  const safeMirrorDownloadUrl = normalizeSafeHttpUrl(guidance.mirrorDownloadUrl);
  const safeReleasesUrl = normalizeSafeHttpUrl(guidance.releasesUrl);
  const hasDirectDownload = Boolean(safeDirectDownloadUrl && guidance.matchedFilename);
  const effectivePresets =
    cdnPresets && cdnPresets.length > 0 ? cdnPresets : DEFAULT_SLOT_CDN_PRESETS;
  const canCustomizeMirror = Boolean(hasDirectDownload && onCdnPrefixChange);
  const showMirrorEditor = Boolean(
    canCustomizeMirror && (mirrorEditorOpen || guidance.customPrefixInvalid)
  );
  const copyTargetUrl = safeMirrorDownloadUrl || safeDirectDownloadUrl || '';

  const handleCopyDownloadLink = async () => {
    if (!copyTargetUrl) return;
    const ok = await copyToClipboard(copyTargetUrl);
    if (!mountedRef.current) return;
    setCopyState(ok ? 'copied' : 'copy_failed');
    if (copyTimerRef.current !== undefined) {
      globalThis.clearTimeout(copyTimerRef.current);
    }
    copyTimerRef.current = globalThis.setTimeout(() => {
      copyTimerRef.current = undefined;
      if (!mountedRef.current) return;
      setCopyState('idle');
    }, 1800) as unknown as number;
  };

  return (
    <div className={styles.offlinePackageGuide} data-testid="offline-slot-package-guide">
      <div className={styles.offlinePackageHeader}>
        <span className={styles.offlinePackageTitle}>
          {t(
            hasDirectDownload
              ? 'manager_updates.offline_package_guide_title'
              : 'manager_updates.offline_package_guide_fallback_title'
          )}
        </span>
        {guidance.matchedPlatform && (
          <span className={styles.offlinePackagePill}>{guidance.matchedPlatform}</span>
        )}
        {hasDirectDownload && guidance.matchedSize > 0 && (
          <span className={styles.offlinePackageMeta}>{formatMB(guidance.matchedSize)}</span>
        )}
      </div>

      <code className={`${styles.monoText} ${styles.offlinePackageFilename}`}>
        {hasDirectDownload ? guidance.matchedFilename : guidance.expectedPattern}
      </code>

      <div className={styles.offlinePackageActions}>
        {hasDirectDownload && safeDirectDownloadUrl && (
          <a
            className="btn btn-secondary btn-xs"
            href={safeDirectDownloadUrl}
            target="_blank"
            rel="noopener noreferrer"
          >
            <IconDownload size={13} aria-hidden="true" />
            {t('manager_updates.offline_package_download_github')}
          </a>
        )}
        {hasDirectDownload && safeMirrorDownloadUrl && (
          <a
            className="btn btn-secondary btn-xs"
            href={safeMirrorDownloadUrl}
            target="_blank"
            rel="noopener noreferrer"
          >
            <IconDownload size={13} aria-hidden="true" />
            {guidance.mirrorHost
              ? t('manager_updates.offline_package_download_mirror_host', {
                  host: guidance.mirrorHost,
                })
              : t('manager_updates.offline_package_download_mirror')}
          </a>
        )}
        {hasDirectDownload && copyTargetUrl && (
          <button
            type="button"
            className={`btn btn-ghost btn-xs ${styles.offlinePackageActionBtn}`}
            onClick={() => void handleCopyDownloadLink()}
          >
            {copyState === 'copied' ? (
              <IconCheck size={13} aria-hidden="true" />
            ) : (
              <IconCopy size={13} aria-hidden="true" />
            )}
            {copyState !== 'idle' ? (
              <span role="status">
                {t(copyState === 'copied' ? 'common.copied' : 'common.failure')}
              </span>
            ) : (
              t('manager_updates.offline_package_copy_link')
            )}
          </button>
        )}
        {canCustomizeMirror && (
          <button
            type="button"
            className={`btn btn-ghost btn-xs ${styles.offlinePackageActionBtn} ${
              showMirrorEditor ? styles['is-active'] : ''
            }`}
            aria-expanded={showMirrorEditor}
            aria-controls={mirrorPanelId}
            onClick={() =>
              setMirrorEditorOpen((prev) => !(prev || guidance.customPrefixInvalid))
            }
          >
            <IconSlidersHorizontal size={13} aria-hidden="true" />
            {t('manager_updates.offline_package_customize_mirror')}
          </button>
        )}
        {safeReleasesUrl && (
          <a
            className={styles.secondaryLink}
            href={safeReleasesUrl}
            target="_blank"
            rel="noopener noreferrer"
          >
            {t('manager_updates.offline_package_releases_link')}
            <IconExternalLink size={13} aria-hidden="true" />
          </a>
        )}
      </div>

      {showMirrorEditor && onCdnPrefixChange && (
        <div id={mirrorPanelId} className={styles.offlineMirrorEditor}>
          <div className={styles.presetChips}>
            {effectivePresets.map((preset) => {
              const normalizedPreset = `${preset.trim().replace(/\/+$/, '')}/`;
              const isSelected =
                !guidance.customPrefixInvalid &&
                guidance.activeMirrorPrefix === normalizedPreset;
              return (
                <button
                  key={preset}
                  type="button"
                  className={`${styles.presetChip} ${isSelected ? styles['is-selected'] : ''}`}
                  onClick={() => onCdnPrefixChange(preset)}
                >
                  {preset}
                </button>
              );
            })}
          </div>
          <div className={styles.offlineMirrorInputRow}>
            <label className={styles.srOnly} htmlFor={mirrorInputId}>
              {t('manager_updates.slot_cdn_prefix_label')}
            </label>
            <input
              id={mirrorInputId}
              type="url"
              className={styles.sourceInput}
              value={cdnPrefix}
              placeholder={t('manager_updates.slot_cdn_prefix_placeholder')}
              aria-label={t('manager_updates.slot_cdn_prefix_label')}
              aria-invalid={guidance.customPrefixInvalid}
              onChange={(event) => onCdnPrefixChange(event.target.value)}
            />
            {cdnPrefix.trim() !== '' && (
              <button
                type="button"
                className="btn btn-ghost btn-xs"
                onClick={() => onCdnPrefixChange('')}
              >
                {t('common.reset')}
              </button>
            )}
          </div>
          {guidance.customPrefixInvalid && (
            <p className={styles.sourceError} role="alert">
              {t('manager_updates.slot_cdn_prefix_invalid')}
            </p>
          )}
        </div>
      )}

      <p className={styles.offlinePackageNote}>
        {t('manager_updates.offline_package_unified_note')}
      </p>
    </div>
  );
}

export function ManagerUpdateDrawer({
  open,
  activeTab,
  onTabChange,
  onClose,
  available,
  busy,
  status,
  statusTone,
  currentVersion,
  runningVersion,
  baseImageVersion,
  runningSlot,
  panelVersion,
  channel,
  channelOptions,
  onChangeChannel,
  info,
  upgradeAllowed,
  activeSelfUpdate,
  selfUpdateSupported,
  recoveryRequired,
  hasConnection,
  slotBusy,
  inTrialOrReconnect,
  ambiguousLocked = false,
  offlineFile,
  offlineUploadError,
  offlineVersion,
  offlineVersionValid,
  offlineVersionAutoDetected,
  onSelectOfflineFile,
  onClearOfflineFile,
  onChangeOfflineVersion,
  onOfflineUpload,
  activeOfflineUploadMode,
  slotProgressUI,
  slotErrorGuidance,
  stagedSlots,
  onActivateStaged,
  onDeleteStaged,
  onCheckNow,
  checking = false,
  checkDisabled = false,
  matchedSlotAsset,
  hostPlatform,
  cdnPresets,
  cdnPrefix = '',
  onCdnPrefixChange,
}: ManagerUpdateDrawerProps) {
  const { t } = useTranslation();
  const bodyRef = useRef<HTMLDivElement | null>(null);
  const [dropActive, setDropActive] = useState(false);
  const [deletingVersion, setDeletingVersion] = useState<string | null>(null);
  const [deletedVersion, setDeletedVersion] = useState<string | null>(null);
  const [openedEditorForFile, setOpenedEditorForFile] = useState<File | null>(null);
  const [closedEditorForFile, setClosedEditorForFile] = useState<File | null>(null);
  const versionFocusIntentRef = useRef<'input' | 'button' | null>(null);
  const [commitCopied, setCommitCopied] = useState(false);
  const [recoveryCopyState, setRecoveryCopyState] = useState<'idle' | 'copied' | 'copy_failed'>(
    'idle'
  );
  const commitCopyTimerRef = useRef<number | undefined>(undefined);
  const recoveryCopyTimerRef = useRef<number | undefined>(undefined);

  useEffect(
    () => () => {
      if (commitCopyTimerRef.current !== undefined) globalThis.clearTimeout(commitCopyTimerRef.current);
      if (recoveryCopyTimerRef.current !== undefined)
        globalThis.clearTimeout(recoveryCopyTimerRef.current);
    },
    []
  );

  const handleClose = () => {
    setDropActive(false);
    setDeletedVersion(null);
    setOpenedEditorForFile(null);
    setClosedEditorForFile(null);
    versionFocusIntentRef.current = null;
    onClose();
  };

  const canMutateOffline = Boolean(
    hasConnection &&
      selfUpdateSupported &&
      !slotBusy &&
      !inTrialOrReconnect &&
      !recoveryRequired &&
      !ambiguousLocked
  );
  const offlineVersionTrimmed = offlineVersion.trim();
  const displayVersion = runningVersion || currentVersion;
  const currentRelease = normalizeSafeHttpUrl(
    buildDashboardVersionReleaseURL('manager', runningVersion || status?.current_version)
  );
  const panelRelease = normalizeSafeHttpUrl(
    buildDashboardVersionReleaseURL('manager', panelVersion)
  );
  const normalizedServerTag = normalizeDashboardReleaseTag(
    runningVersion || status?.current_version
  );
  const normalizedPanelTag = normalizeDashboardReleaseTag(panelVersion);
  const panelOutOfSync = Boolean(
    available &&
      normalizedServerTag &&
      normalizedPanelTag &&
      normalizedServerTag !== normalizedPanelTag
  );
  const handleFileInputChange = (event: ChangeEvent<HTMLInputElement>) => {
    const file = event.target.files?.[0] ?? null;
    onSelectOfflineFile(file);
    setDeletedVersion(null);
    try {
      event.target.value = '';
    } catch {
      // Ignore read-only synthetic event targets in tests.
    }
  };

  const handleDelete = async (version: string) => {
    if (!canMutateOffline || deletingVersion !== null) return;
    setDeletingVersion(version);
    setDeletedVersion(null);
    try {
      const ok = await onDeleteStaged(version);
      if (ok) setDeletedVersion(version);
    } finally {
      setDeletingVersion(null);
    }
  };

  const handleCopyCommit = async (commit: string) => {
    const ok = await copyToClipboard(commit);
    if (!ok) return;
    setCommitCopied(true);
    if (commitCopyTimerRef.current !== undefined) globalThis.clearTimeout(commitCopyTimerRef.current);
    commitCopyTimerRef.current = globalThis.setTimeout(() => {
      commitCopyTimerRef.current = undefined;
      setCommitCopied(false);
    }, 1800) as unknown as number;
  };

  const handleCopyRecovery = async () => {
    const ok = await copyToClipboard(RECOVERY_RESTORE_COMMAND);
    setRecoveryCopyState(ok ? 'copied' : 'copy_failed');
    if (recoveryCopyTimerRef.current !== undefined)
      globalThis.clearTimeout(recoveryCopyTimerRef.current);
    recoveryCopyTimerRef.current = globalThis.setTimeout(() => {
      recoveryCopyTimerRef.current = undefined;
      setRecoveryCopyState('idle');
    }, 1800) as unknown as number;
  };

  const tabBaseId = 'manager-update-drawer';
  const showRecoveryCommand = Boolean(
    recoveryRequired || (activeSelfUpdate?.active_slot && !activeSelfUpdate.rollback_same_schema)
  );
  const channelLabel =
    channel === 'stable' || channel === 'rc' || channel === 'beta'
      ? t(`manager_updates.${channel}`)
      : channel;
  const deploymentVariantLabel = status?.deployment_variant
    ? formatDeploymentVariant(status.deployment_variant, t)
    : '';
  const uploadActionDisabled =
    !canMutateOffline || !offlineVersionValid || !offlineFile || Boolean(offlineUploadError);
  const effectiveHostPlatform = hostPlatform ?? status?.host_platform;
  const effectiveCdnPresets = cdnPresets ?? activeSelfUpdate?.cdn_presets;
  const trimmedCdnPrefix = cdnPrefix.trim();
  const offlineDownloadGuidance = useMemo(
    () =>
      buildOfflineSlotDownloadGuidance({
        info,
        matchedSlotAsset,
        hostPlatform: effectiveHostPlatform,
        cdnPresets: effectiveCdnPresets,
        selectedCdnPrefix: trimmedCdnPrefix,
      }),
    [info, matchedSlotAsset, effectiveHostPlatform, effectiveCdnPresets, trimmedCdnPrefix]
  );
  const showVersionEditor = Boolean(
    offlineFile &&
      (openedEditorForFile === offlineFile ||
        (!offlineVersionAutoDetected && closedEditorForFile !== offlineFile) ||
        !offlineVersionValid)
  );
  const showOfflineFooter = activeTab === 'offline' && selfUpdateSupported;

  useEffect(() => {
    const intent = versionFocusIntentRef.current;
    if (!intent) return;
    versionFocusIntentRef.current = null;
    const selector =
      intent === 'input' ? '#manager-drawer-offline-version' : '#manager-drawer-edit-version-btn';
    bodyRef.current?.querySelector<HTMLElement>(selector)?.focus();
  }, [showVersionEditor]);

  return (
    <Drawer
      open={open}
      onClose={handleClose}
      width={DRAWER_WIDTH.MD}
      bodyRef={bodyRef}
      title={
        <DrawerIdentityHeader
          icon={<IconShieldCheck size={18} />}
          iconBoxed
          title={t('manager_updates.drawer_title')}
          titleTrailing={
            <DrawerStatusPill tone={statusTone} dot>
              <span className={styles.monoText}>{displayVersion}</span>
            </DrawerStatusPill>
          }
          metaItems={[channelLabel, deploymentVariantLabel]}
        />
      }
      footer={
        showOfflineFooter ? (
          <DrawerActionFooter
            right={
              <>
                <Button
                  type="button"
                  variant="secondary"
                  size="sm"
                  disabled={uploadActionDisabled}
                  loading={activeOfflineUploadMode === 'stage'}
                  onClick={() => void onOfflineUpload({ autoActivate: false })}
                >
                  {t('manager_updates.stage_only_upload_cta')}
                </Button>
                <Button
                  type="button"
                  variant="primary"
                  size="sm"
                  disabled={uploadActionDisabled}
                  loading={activeOfflineUploadMode === 'activate'}
                  onClick={() => void onOfflineUpload({ autoActivate: true })}
                >
                  {t('manager_updates.update_now_upload_cta')}
                </Button>
              </>
            }
          />
        ) : undefined
      }
    >
      <DrawerBodyShell
        tabs={
          <DrawerTabBar
            idBase={tabBaseId}
            ariaLabel={t('manager_updates.drawer_title')}
            activeTab={activeTab}
            onChange={onTabChange}
            scrollContainerRef={bodyRef}
            items={[
              {
                id: 'offline',
                label: t('manager_updates.drawer_tab_offline'),
                disabled: !selfUpdateSupported,
              },
              {
                id: 'release',
                label: t('manager_updates.drawer_tab_release'),
              },
              {
                id: 'settings',
                label: t('manager_updates.drawer_tab_settings'),
              },
            ]}
          />
        }
      >
        <DrawerViewport>
          <DrawerTabPanel
            id={`${tabBaseId}-panel-offline`}
            labelledBy={`${tabBaseId}-tab-offline`}
            hidden={activeTab !== 'offline'}
          >
          {activeTab === 'offline' ? (
            !selfUpdateSupported ? (
              <DrawerSectionCard>
                <DrawerEmptyBox>{t('manager_updates.footer_status_unsupported')}</DrawerEmptyBox>
              </DrawerSectionCard>
            ) : (
              <>
                <DrawerSectionCard title={t('manager_updates.slot_offline_upload_title')}>
                  {slotErrorGuidance && (
                    <DrawerNotice
                      tone="danger"
                      icon={<IconTriangleAlert size={16} />}
                      action={
                        slotErrorGuidance.suggestManualUpgrade ? (
                          <Button
                            type="button"
                            variant="secondary"
                            size="xs"
                            onClick={() => onTabChange('release')}
                          >
                            {t('manager_updates.slot_error_open_manual_upgrade')}
                          </Button>
                        ) : undefined
                      }
                    >
                      <p>{slotErrorGuidance.text}</p>
                      {slotErrorGuidance.detail && (
                        <code className={`${styles.monoText} ${styles.slotErrorDetail}`}>
                          {slotErrorGuidance.detail}
                        </code>
                      )}
                    </DrawerNotice>
                  )}

                  <OfflineSlotPackageGuide
                    guidance={offlineDownloadGuidance}
                    cdnPresets={effectiveCdnPresets}
                    cdnPrefix={cdnPrefix}
                    onCdnPrefixChange={onCdnPrefixChange}
                  />
                  <input
                    id="manager-drawer-offline-file"
                    type="file"
                    accept=".tar.gz,application/gzip,application/x-gzip"
                    disabled={!canMutateOffline}
                    className={styles.uploadFileInput}
                    onChange={handleFileInputChange}
                    aria-label={t('manager_updates.slot_upload_choose_file')}
                  />

                  {!offlineFile ? (
                    <div
                      className={`${styles.dropzone} ${dropActive ? styles['is-active'] : ''}`}
                      onDragOver={(event) => {
                        if (!canMutateOffline) return;
                        event.preventDefault();
                        setDropActive(true);
                      }}
                      onDragLeave={(event) => {
                        if (!event.currentTarget.contains(event.relatedTarget as Node | null)) {
                          setDropActive(false);
                        }
                      }}
                      onDrop={(event) => {
                        event.preventDefault();
                        setDropActive(false);
                        if (!canMutateOffline) return;
                        const dropped = event.dataTransfer?.files?.[0] ?? null;
                        if (dropped) {
                          onSelectOfflineFile(dropped);
                          setDeletedVersion(null);
                        }
                      }}
                    >
                      <label htmlFor="manager-drawer-offline-file" className={styles.dropzoneLabel}>
                        <span className={styles.dropzoneIconTile} aria-hidden="true">
                          <IconArrowUpFromLine size={18} />
                        </span>
                        <span className={styles.dropzoneTitle}>
                          {t(
                            dropActive
                              ? 'manager_updates.drawer_dropzone_active'
                              : 'manager_updates.drawer_dropzone_title'
                          )}
                        </span>
                        <span className={styles.dropzoneHint}>
                          {t('manager_updates.drawer_dropzone_hint')}
                        </span>
                      </label>
                    </div>
                  ) : (
                    <div className={styles.selectedPackageCard}>
                      <div className={styles.selectedPackageHeader}>
                        <span className={styles.selectedPackageIcon} aria-hidden="true">
                          <IconFileText size={18} />
                        </span>
                        <div className={styles.selectedPackageMeta}>
                          <span className={styles.selectedPackageName}>{offlineFile.name}</span>
                          <span className={styles.selectedPackageSub}>
                            <span className={styles.tabularValue}>
                              {formatMB(offlineFile.size)}
                            </span>
                            <span aria-hidden="true">·</span>
                            {offlineVersionValid ? (
                              <DrawerStatusPill tone="success">
                                <span className={styles.monoText}>{offlineVersionTrimmed}</span>
                              </DrawerStatusPill>
                            ) : (
                              <DrawerStatusPill tone="warning">
                                {t('manager_updates.drawer_version_unrecognized')}
                              </DrawerStatusPill>
                            )}
                          </span>
                        </div>
                        <div className={styles.selectedPackageActions}>
                          <label
                            htmlFor="manager-drawer-offline-file"
                            className={`${styles.packageReplaceLink} ${!canMutateOffline ? styles['is-disabled'] : ''}`}
                          >
                            {t('manager_updates.drawer_clear_file')}
                          </label>
                          <Button
                            type="button"
                            variant="ghost"
                            size="xs"
                            disabled={slotBusy}
                            aria-label={t('manager_updates.drawer_remove_file')}
                            title={t('manager_updates.drawer_remove_file')}
                            onClick={() => {
                              setOpenedEditorForFile(null);
                              setClosedEditorForFile(null);
                              onClearOfflineFile();
                            }}
                          >
                            <IconX size={14} aria-hidden="true" />
                          </Button>
                        </div>
                      </div>

                      {!showVersionEditor ? (
                        <div className={styles.selectedPackageVersionBar}>
                          <span className={styles.selectedPackageVersionLabel}>
                            {t('manager_updates.drawer_version_override_label')}
                            <code className={styles.monoText}>{offlineVersionTrimmed}</code>
                          </span>
                          <Button
                            id="manager-drawer-edit-version-btn"
                            type="button"
                            variant="ghost"
                            size="xs"
                            disabled={slotBusy}
                            onClick={() => {
                              versionFocusIntentRef.current = 'input';
                              setOpenedEditorForFile(offlineFile);
                              setClosedEditorForFile(null);
                            }}
                          >
                            <IconPencil size={12} aria-hidden="true" />
                            {t('manager_updates.drawer_edit_version')}
                          </Button>
                        </div>
                      ) : (
                        <div className={styles.selectedPackageVersionEditor}>
                          <Input
                            id="manager-drawer-offline-version"
                            label={t('manager_updates.drawer_version_override_label')}
                            value={offlineVersion}
                            onChange={(event) => onChangeOfflineVersion(event.target.value)}
                            placeholder={t('manager_updates.slot_upload_version_placeholder')}
                            error={
                              offlineVersionTrimmed !== '' && !offlineVersionValid
                                ? t('manager_updates.slot_upload_version_invalid')
                                : undefined
                            }
                            className={styles.monoInput}
                          />
                          {offlineVersionValid && (
                            <div className={styles.selectedPackageEditorFooter}>
                              <Button
                                type="button"
                                variant="ghost"
                                size="xs"
                                onClick={() => {
                                  versionFocusIntentRef.current = 'button';
                                  setOpenedEditorForFile(null);
                                  setClosedEditorForFile(offlineFile);
                                }}
                              >
                                {t('manager_updates.drawer_done_editing_version')}
                              </Button>
                            </div>
                          )}
                        </div>
                      )}
                    </div>
                  )}

                  {offlineUploadError && (
                    <p className={styles.sourceError} role="alert">
                      {t(offlineUploadError.key, offlineUploadError.values)}
                    </p>
                  )}

                  {slotProgressUI}
                </DrawerSectionCard>

                <DrawerSectionCard
                  title={t('manager_updates.drawer_staged_title')}
                  titleBadge={
                    stagedSlots.length > 0 ? (
                      <DrawerStatusPill tone="neutral">{stagedSlots.length}</DrawerStatusPill>
                    ) : undefined
                  }
                >
                  {deletedVersion && (
                    <DrawerNotice tone="info" icon={<IconCheck size={15} />}>
                      {t('manager_updates.drawer_staged_deleted', { version: deletedVersion })}
                    </DrawerNotice>
                  )}
                  {stagedSlots.length === 0 ? (
                    <p className={styles.stagedEmptyLine}>
                      {t('manager_updates.drawer_staged_empty')}
                    </p>
                  ) : (
                    <ul className={styles.stagedGroupedList}>
                      {stagedSlots.map((item) => {
                        const isRunning = Boolean(item.isRunning);
                        const isFailedRolledBack = Boolean(item.isFailedRolledBack) && !isRunning;
                        const itemTone: DrawerStatusTone = isRunning
                          ? 'info'
                          : isFailedRolledBack
                            ? 'warning'
                            : item.isNewer
                              ? 'success'
                              : 'neutral';
                        const statusKey = isRunning
                          ? 'manager_updates.drawer_staged_running'
                          : isFailedRolledBack
                            ? 'manager_updates.drawer_staged_failed'
                            : item.isProtected
                              ? 'manager_updates.drawer_staged_protected'
                              : item.isNewer
                                ? 'manager_updates.drawer_staged_ready'
                                : 'manager_updates.drawer_staged_not_newer';
                        return (
                          <li key={item.version} className={styles.stagedGroupedRow}>
                            <div className={styles.stagedInfo}>
                              <code className={styles.stagedVersion}>{item.version}</code>
                              <DrawerStatusPill
                                tone={itemTone}
                                dot={isRunning || isFailedRolledBack || item.isNewer}
                              >
                                {t(statusKey)}
                              </DrawerStatusPill>
                            </div>
                            <div className={styles.stagedActions}>
                              {item.isNewer && (
                                <Button
                                  type="button"
                                  variant="primary"
                                  size="xs"
                                  disabled={!canMutateOffline || deletingVersion !== null}
                                  onClick={() => {
                                    setDeletedVersion(null);
                                    onActivateStaged(item.version);
                                  }}
                                >
                                  {t('manager_updates.drawer_staged_activate')}
                                </Button>
                              )}
                              <Button
                                type="button"
                                variant="ghost"
                                size="xs"
                                className={styles.stagedDeleteBtn}
                                disabled={
                                  !canMutateOffline ||
                                  isRunning ||
                                  item.isProtected ||
                                  deletingVersion !== null
                                }
                                loading={deletingVersion === item.version}
                                onClick={() => void handleDelete(item.version)}
                              >
                                {deletingVersion !== item.version && (
                                  <IconTrash2 size={13} aria-hidden="true" />
                                )}
                                {t('manager_updates.drawer_staged_delete')}
                              </Button>
                            </div>
                          </li>
                        );
                      })}
                    </ul>
                  )}
                </DrawerSectionCard>
              </>
            )
          ) : null}
          </DrawerTabPanel>

          <DrawerTabPanel
            id={`${tabBaseId}-panel-release`}
            labelledBy={`${tabBaseId}-tab-release`}
            hidden={activeTab !== 'release'}
          >
          {activeTab === 'release' ? (
            <>
            {showRecoveryCommand && (
              <DrawerSectionCard
                variant="highlight"
                icon={<IconTriangleAlert size={16} />}
                title={t('manager_updates.drawer_recovery_command_title')}
                hint={t('manager_updates.drawer_recovery_command_hint')}
              >
                <div className={styles.commandCodeRow}>
                  <pre>{RECOVERY_RESTORE_COMMAND}</pre>
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    onClick={() => void handleCopyRecovery()}
                  >
                    {recoveryCopyState === 'copied' ? (
                      <IconCheck size={14} aria-hidden="true" />
                    ) : (
                      <IconCopy size={14} aria-hidden="true" />
                    )}
                    {t('manager_updates.copy_command')}
                  </Button>
                </div>
                {recoveryCopyState !== 'idle' && (
                  <span className={styles.copyFeedback} role="status">
                    {t(
                      recoveryCopyState === 'copied'
                        ? 'manager_updates.copied'
                        : 'manager_updates.copy_command_failed'
                    )}
                  </span>
                )}
              </DrawerSectionCard>
            )}

            {info ? (
              <DrawerReleaseDetails
                key={`${channel}:${info.release.version}`}
                info={info}
                action={status?.upgrade_action}
                deploymentVariant={status?.deployment_variant}
                hostPlatform={effectiveHostPlatform}
                matchedSlotAsset={matchedSlotAsset}
                upgradeAllowed={upgradeAllowed}
                selfUpdateSupported={selfUpdateSupported}
                defaultManualExpanded={Boolean(slotErrorGuidance?.suggestManualUpgrade)}
              />
            ) : (
              <DrawerSectionCard>
                <DrawerEmptyBox>
                  <p className={styles.drawerEmptyMessage}>
                    {t('manager_updates.drawer_release_empty')}
                  </p>
                  {(selfUpdateSupported || onCheckNow) && (
                    <div className={styles.drawerEmptyActions}>
                      {selfUpdateSupported && (
                        <Button
                          type="button"
                          variant="secondary"
                          size="sm"
                          onClick={() => onTabChange('offline')}
                        >
                          {t('manager_updates.drawer_release_empty_go_offline')}
                        </Button>
                      )}
                      {onCheckNow && (
                        <Button
                          type="button"
                          variant="ghost"
                          size="sm"
                          loading={checking}
                          disabled={checkDisabled}
                          onClick={() => void onCheckNow()}
                        >
                          {!checking && <IconRefreshCw size={14} aria-hidden="true" />}
                          {t('manager_updates.check_all_now')}
                        </Button>
                      )}
                    </div>
                  )}
                </DrawerEmptyBox>
              </DrawerSectionCard>
            )}
            </>
          ) : null}
          </DrawerTabPanel>

          <DrawerTabPanel
            id={`${tabBaseId}-panel-settings`}
            labelledBy={`${tabBaseId}-tab-settings`}
            hidden={activeTab !== 'settings'}
          >
          {activeTab === 'settings' ? (
            <>
            {available && status && (
              <DrawerSectionCard title={t('manager_updates.settings')}>
                <DrawerSettingList>
                  <DrawerSettingRow
                    id="manager-update-channel-row"
                    title={
                      <label id="manager-update-channel-label" htmlFor="manager-update-channel">
                        {t('manager_updates.channel')}
                      </label>
                    }
                    description={
                      <span id="manager-update-channel-hint">
                        {t('manager_updates.channel_hint')}
                      </span>
                    }
                    controlWide
                    control={
                      <Select
                        id="manager-update-channel"
                        value={status.channel_preference}
                        options={channelOptions}
                        onChange={(value) => void onChangeChannel(value as UpdateChannel)}
                        disabled={
                          busy ||
                          recoveryRequired ||
                          inTrialOrReconnect ||
                          Boolean(ambiguousLocked)
                        }
                        ariaLabelledBy="manager-update-channel-label"
                        ariaDescribedBy="manager-update-channel-hint"
                      />
                    }
                  />
                  <DrawerSettingRow
                    title={t('manager_updates.auto_check_label')}
                    description={t(
                      status.automatic
                        ? 'manager_updates.automatic_on'
                        : 'manager_updates.automatic_off'
                    )}
                    control={
                      <DrawerStatusPill tone={status.automatic ? 'success' : 'neutral'} dot>
                        {t(status.automatic ? 'common.enabled' : 'common.disabled')}
                      </DrawerStatusPill>
                    }
                  />
                </DrawerSettingList>
              </DrawerSectionCard>
            )}

            <DrawerSectionCard title={t('manager_updates.drawer_diagnostics_title')}>
              <DrawerDefinitionList>
                {available && (
                  <DrawerDlRow label={t('manager_updates.server')} mono>
                    {currentRelease ? (
                      <a
                        className={styles.versionExternalLink}
                        href={currentRelease}
                        target="_blank"
                        rel="noopener noreferrer"
                      >
                        {currentVersion}
                        <IconExternalLink size={12} aria-hidden="true" />
                      </a>
                    ) : (
                      currentVersion
                    )}
                  </DrawerDlRow>
                )}
                {(!available || panelOutOfSync || panelVersion !== currentVersion) && (
                  <DrawerDlRow label={t('manager_updates.panel')} mono>
                    <span className={styles.diagInlineRow}>
                      {panelRelease ? (
                        <a
                          className={styles.versionExternalLink}
                          href={panelRelease}
                          target="_blank"
                          rel="noopener noreferrer"
                        >
                          {panelVersion}
                          <IconExternalLink size={12} aria-hidden="true" />
                        </a>
                      ) : (
                        panelVersion
                      )}
                      {panelOutOfSync && (
                        <Button
                          type="button"
                          variant="secondary"
                          size="xs"
                          onClick={() => window.location.reload()}
                        >
                          <IconRefreshCw size={12} aria-hidden="true" />
                          {t('manager_updates.reload_panel_cta')}
                        </Button>
                      )}
                    </span>
                  </DrawerDlRow>
                )}
                {baseImageVersion && (
                  <DrawerDlRow label={t('manager_updates.base_image_label')} mono>
                    {baseImageVersion}
                  </DrawerDlRow>
                )}
                {runningSlot && (
                  <DrawerDlRow label={t('manager_updates.running_slot_label')} mono>
                    {runningSlot}
                  </DrawerDlRow>
                )}
                {status?.deployment_variant && (
                  <DrawerDlRow label={t('manager_updates.drawer_deployment_variant')}>
                    <span title={status.deployment_variant}>{deploymentVariantLabel}</span>
                  </DrawerDlRow>
                )}
                {status?.source_commit && (
                  <DrawerDlRow
                    label={t('manager_updates.drawer_source_commit')}
                    mono
                    onCopy={() => void handleCopyCommit(status.source_commit)}
                    copied={commitCopied}
                    copyAriaLabel={t('common.copy')}
                    copyTitle={status.source_commit}
                  >
                    <span title={status.source_commit}>
                      {status.source_commit.length > 10
                        ? status.source_commit.slice(0, 8)
                        : status.source_commit}
                    </span>
                  </DrawerDlRow>
                )}
              </DrawerDefinitionList>
            </DrawerSectionCard>
            </>
          ) : null}
          </DrawerTabPanel>
        </DrawerViewport>
      </DrawerBodyShell>
    </Drawer>
  );
}
