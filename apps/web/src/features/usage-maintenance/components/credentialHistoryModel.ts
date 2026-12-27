import type { TFunction } from 'i18next';
import iconAntigravity from '@/assets/icons/antigravity.svg';
import iconClaude from '@/assets/icons/claude.svg';
import iconCodex from '@/assets/icons/codex.svg';
import iconDeepseek from '@/assets/icons/deepseek.svg';
import iconDevin from '@/assets/icons/devin.svg';
import iconDevinDark from '@/assets/icons/devin-dark.svg';
import iconGemini from '@/assets/icons/gemini.svg';
import iconGlm from '@/assets/icons/glm.svg';
import iconGrok from '@/assets/icons/grok.svg';
import iconGrokDark from '@/assets/icons/grok-dark.svg';
import iconIflow from '@/assets/icons/iflow.svg';
import iconKimiDark from '@/assets/icons/kimi-dark.svg';
import iconKimiLight from '@/assets/icons/kimi-light.svg';
import iconMeta from '@/assets/icons/meta.svg';
import iconMinimax from '@/assets/icons/minimax.svg';
import iconOpenaiDark from '@/assets/icons/openai-dark.svg';
import iconOpenaiLight from '@/assets/icons/openai-light.svg';
import iconQwen from '@/assets/icons/qwen.svg';
import iconVertex from '@/assets/icons/vertex.svg';
import type { SegmentedTabItem } from '@/components/ui/SegmentedTabs';
import type { SelectOption } from '@/components/ui/Select';
import type {
  CredentialHistoryDisplayMode,
  CredentialHistoryItem,
} from '@/services/api/credentialHistory';
import {
  resolvePluginProviderBrand,
  type PluginCatalogSelectorState,
} from '@/stores/usePluginCatalogStore';
import { canonicalizeBuiltInProviderKey, isReservedBuiltInProvider } from '@/utils/providerKeys';

export type HistoryFilterGroup =
  | 'all'
  | 'needs_review'
  | 'blocked'
  | 'linked'
  | 'revoked'
  | 'deferred'
  | 'other';

type ProviderIconAsset = string | { light: string; dark: string };

export const CORE_HISTORY_FILTER_GROUPS: ReadonlyArray<
  Exclude<HistoryFilterGroup, 'all' | 'deferred' | 'other'>
> = ['needs_review', 'blocked', 'linked', 'revoked'];

const BUILTIN_PROVIDER_ICONS: Record<string, ProviderIconAsset> = {
  antigravity: iconAntigravity,
  aistudio: iconGemini,
  claude: iconClaude,
  codex: iconCodex,
  deepseek: iconDeepseek,
  devin: { light: iconDevin, dark: iconDevinDark },
  gemini: iconGemini,
  glm: iconGlm,
  iflow: iconIflow,
  kimi: { light: iconKimiLight, dark: iconKimiDark },
  meta: iconMeta,
  minimax: iconMinimax,
  openai: { light: iconOpenaiLight, dark: iconOpenaiDark },
  'openai-compatibility': { light: iconOpenaiLight, dark: iconOpenaiDark },
  qwen: iconQwen,
  vertex: iconVertex,
  xai: { light: iconGrok, dark: iconGrokDark },
};

const BUILTIN_PROVIDER_LABELS: Record<string, string> = {
  antigravity: 'Antigravity',
  aistudio: 'AI Studio',
  claude: 'Claude',
  codex: 'Codex',
  deepseek: 'DeepSeek',
  devin: 'Devin',
  gemini: 'Gemini',
  glm: 'GLM',
  iflow: 'iFlow',
  kimi: 'Kimi',
  meta: 'Meta',
  minimax: 'MiniMax',
  openai: 'OpenAI',
  'openai-compatibility': 'OpenAI',
  qwen: 'Qwen',
  vertex: 'Vertex',
  xai: 'xAI',
};

export const isHistoryLinkedState = (state: string): boolean =>
  state === 'auto_linked' || state === 'confirmed' || state === 'already_linked';

export const resolveHistoryItemFilterGroup = (
  item: CredentialHistoryItem
): Exclude<HistoryFilterGroup, 'all'> => {
  if (item.state === 'needs_review') return 'needs_review';
  if (item.state === 'blocked') return 'blocked';
  if (isHistoryLinkedState(item.state)) return 'linked';
  if (item.state === 'revoked') return 'revoked';
  if (item.state === 'deferred') return 'deferred';
  return 'other';
};

export const resolveHistoryProviderFilterKey = (rawProvider: string): string => {
  const trimmed = rawProvider.trim();
  if (!trimmed) return '';
  const canonical = canonicalizeBuiltInProviderKey(trimmed);
  return canonical || trimmed.toLowerCase();
};

export const sanitizeHistoryMetric = (value: number): number =>
  Number.isFinite(value) && value >= 0 ? Math.trunc(value) : 0;

const resolveHistoryStateSortRank = (state: string): number => {
  if (state === 'needs_review') return 0;
  if (state === 'blocked') return 1;
  if (isHistoryLinkedState(state)) return 2;
  if (state === 'revoked') return 3;
  if (state === 'deferred') return 4;
  return 5;
};

export const sortCredentialHistoryItems = (
  items: ReadonlyArray<CredentialHistoryItem>
): CredentialHistoryItem[] => {
  return [...items].sort((left, right) => {
    const rankDiff =
      resolveHistoryStateSortRank(left.state) - resolveHistoryStateSortRank(right.state);
    if (rankDiff !== 0) return rankDiff;

    const leftCalls = sanitizeHistoryMetric(left.oldCalls) + sanitizeHistoryMetric(left.newCalls);
    const rightCalls =
      sanitizeHistoryMetric(right.oldCalls) + sanitizeHistoryMetric(right.newCalls);
    if (rightCalls !== leftCalls) return rightCalls - leftCalls;

    const providerDiff = left.provider.localeCompare(right.provider);
    if (providerDiff !== 0) return providerDiff;

    return left.id.localeCompare(right.id);
  });
};

export const resolveHistoryProviderDisplay = (
  rawProvider: string,
  resolvedTheme: 'light' | 'dark',
  locale: string,
  pluginCatalog: PluginCatalogSelectorState,
  apiBase: string
): { label: string; icon: string | null } => {
  const trimmed = rawProvider.trim();
  if (!trimmed) {
    return { label: '—', icon: null };
  }

  const canonical = canonicalizeBuiltInProviderKey(trimmed);
  const builtinIconAsset = canonical ? BUILTIN_PROVIDER_ICONS[canonical] : undefined;
  const builtinIcon = builtinIconAsset
    ? typeof builtinIconAsset === 'string'
      ? builtinIconAsset
      : resolvedTheme === 'dark'
        ? builtinIconAsset.dark
        : builtinIconAsset.light
    : null;

  if (canonical && Object.prototype.hasOwnProperty.call(BUILTIN_PROVIDER_LABELS, canonical)) {
    return {
      label: BUILTIN_PROVIDER_LABELS[canonical],
      icon: builtinIcon,
    };
  }

  if (!isReservedBuiltInProvider(trimmed)) {
    const brand = resolvePluginProviderBrand(
      pluginCatalog,
      trimmed,
      resolvedTheme,
      locale,
      apiBase
    );
    if (brand) {
      return {
        label: brand.displayName || trimmed,
        icon: brand.logoUrl || null,
      };
    }
  }

  return {
    label: trimmed.charAt(0).toUpperCase() + trimmed.slice(1),
    icon: builtinIcon,
  };
};

export type ResolvedHistoryIdentity = {
  account: string;
  oldIndex: string;
  newIndex: string;
  isAccountMasked: boolean;
};

export const resolveHistoryItemIdentity = (
  item: CredentialHistoryItem,
  displayMode: CredentialHistoryDisplayMode
): ResolvedHistoryIdentity => {
  if (displayMode === 'full') {
    const fullAccount = item.fullAccount?.trim() || '';
    return {
      account: fullAccount || item.account,
      oldIndex: item.oldIndex,
      newIndex: item.newIndex,
      isAccountMasked: !fullAccount,
    };
  }
  return {
    account: item.account,
    oldIndex: item.oldIndex,
    newIndex: item.newIndex,
    isAccountMasked: true,
  };
};

export const buildHistoryProviderOptions = ({
  items,
  providerFilter,
  resolvedTheme,
  locale,
  pluginCatalog,
  apiBase,
  t,
}: {
  items: ReadonlyArray<CredentialHistoryItem>;
  providerFilter: string;
  resolvedTheme: 'light' | 'dark';
  locale: string;
  pluginCatalog: PluginCatalogSelectorState;
  apiBase: string;
  t: TFunction;
}): SelectOption[] => {
  const providerMap = new Map<string, string>();
  for (const item of items) {
    const key = resolveHistoryProviderFilterKey(item.provider);
    if (!key || providerMap.has(key)) continue;
    providerMap.set(
      key,
      resolveHistoryProviderDisplay(item.provider, resolvedTheme, locale, pluginCatalog, apiBase)
        .label
    );
  }
  if (providerFilter !== 'all' && !providerMap.has(providerFilter)) {
    providerMap.set(
      providerFilter,
      resolveHistoryProviderDisplay(providerFilter, resolvedTheme, locale, pluginCatalog, apiBase)
        .label
    );
  }
  const sorted = Array.from(providerMap.entries()).sort(([, left], [, right]) =>
    left.localeCompare(right, locale || undefined, { sensitivity: 'base' })
  );
  return [
    { value: 'all', label: t('monitoring.credential_history.provider_filter_all') },
    ...sorted.map(([value, label]) => ({ value, label })),
  ];
};

export const filterHistoryItemsByScope = ({
  items,
  providerFilter,
  searchQuery,
  displayMode,
}: {
  items: ReadonlyArray<CredentialHistoryItem>;
  providerFilter: string;
  searchQuery: string;
  displayMode: CredentialHistoryDisplayMode;
}): CredentialHistoryItem[] => {
  const normalizedSearch = searchQuery.trim().toLowerCase();
  if (!normalizedSearch && providerFilter === 'all') return [...items];
  return items.filter((item) => {
    if (
      providerFilter !== 'all' &&
      resolveHistoryProviderFilterKey(item.provider) !== providerFilter
    ) {
      return false;
    }
    if (!normalizedSearch) return true;
    const identity = resolveHistoryItemIdentity(item, displayMode);
    if (
      identity.account.toLowerCase().includes(normalizedSearch) ||
      identity.oldIndex.toLowerCase().includes(normalizedSearch) ||
      identity.newIndex.toLowerCase().includes(normalizedSearch)
    ) {
      return true;
    }
    if (displayMode === 'full') {
      return (
        item.account.toLowerCase().includes(normalizedSearch) ||
        item.oldIndex.toLowerCase().includes(normalizedSearch) ||
        item.newIndex.toLowerCase().includes(normalizedSearch)
      );
    }
    return false;
  });
};

export const buildHistoryFilterTabs = ({
  items,
  scopedItems,
  filterGroup,
  t,
}: {
  items: ReadonlyArray<CredentialHistoryItem>;
  scopedItems: ReadonlyArray<CredentialHistoryItem>;
  filterGroup: HistoryFilterGroup;
  t: TFunction;
}): ReadonlyArray<SegmentedTabItem<HistoryFilterGroup>> => {
  const counts: Record<Exclude<HistoryFilterGroup, 'all'>, number> = {
    needs_review: 0,
    blocked: 0,
    linked: 0,
    revoked: 0,
    deferred: 0,
    other: 0,
  };
  for (const item of scopedItems) {
    counts[resolveHistoryItemFilterGroup(item)] += 1;
  }

  const deferredItems = items.filter((item) => resolveHistoryItemFilterGroup(item) === 'deferred');
  const hasDeferredItems = deferredItems.length > 0;
  const allDeferredAwaitingUsage =
    hasDeferredItems && deferredItems.every((item) => item.reason === 'awaiting_new_usage');
  const hasOtherItems = items.some((item) => resolveHistoryItemFilterGroup(item) === 'other');
  const showCounts = items.length > 0;

  const groups: Array<Exclude<HistoryFilterGroup, 'all'>> = [
    ...CORE_HISTORY_FILTER_GROUPS,
    ...(hasDeferredItems || filterGroup === 'deferred' ? (['deferred'] as const) : []),
    ...(hasOtherItems || filterGroup === 'other' ? (['other'] as const) : []),
  ];

  return [
    {
      id: 'all',
      label: showCounts
        ? `${t('monitoring.credential_history.filter_all')} (${scopedItems.length})`
        : t('monitoring.credential_history.filter_all'),
      testId: 'credential-history-filter-all',
    },
    ...groups.map((key) => {
      const i18nKey =
        key === 'other'
          ? 'monitoring.credential_history.filter_misc'
          : key === 'deferred' && allDeferredAwaitingUsage
            ? 'monitoring.credential_history.filter_awaiting_usage'
            : `monitoring.credential_history.filter_${key}`;
      const baseLabel = t(i18nKey);
      const count = counts[key];
      return {
        id: key,
        label: showCounts && count > 0 ? `${baseLabel} (${count})` : baseLabel,
        testId: `credential-history-filter-${key}`,
      };
    }),
  ];
};
