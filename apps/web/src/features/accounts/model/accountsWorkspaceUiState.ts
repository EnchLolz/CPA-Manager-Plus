import {
  ACCOUNT_STATUS_FILTERS,
  type AccountQuotaBand,
  type AccountRowSort,
  type AccountStatusFilter,
} from './accountRows';
import type { QuotaAccountDisplayMode } from '@/components/quota/quotaDisplay';

export type AccountOperationalFilter = 'all' | 'reauth' | 'cooldown' | 'automation' | 'recovered';
export type AccountsLayoutMode = 'table' | 'grid';
export type AccountsOauthViewMode = 'list' | 'diagram';

export interface AccountsWorkspaceUiState {
  search: string;
  providerFilter: string;
  statusFilter: AccountStatusFilter;
  planFilter: string[];
  quotaBandFilter: AccountQuotaBand;
  operationalFilter: AccountOperationalFilter;
  accountSort: AccountRowSort;
  pageSize: number;
  accountDisplayMode: QuotaAccountDisplayMode;
  layoutMode: AccountsLayoutMode;
  oauthViewMode: AccountsOauthViewMode;
}

const STORAGE_KEY = 'cpamp_accounts_workspace_ui_v1';
const LEGACY_STORAGE_KEY = 'cpa_manager_accounts_workspace_ui_v1';
const PAGE_SIZES = new Set([10, 20, 50]);
const SORT_KEYS = new Set([
  'default',
  'name',
  'plan',
  'note',
  'reset',
  'remaining',
  'priority',
  'recent',
  'quota',
  'created',
]);
const SORT_DIRECTIONS = new Set(['asc', 'desc']);
const STATUS_FILTERS = new Set<AccountStatusFilter>(ACCOUNT_STATUS_FILTERS);
const QUOTA_BANDS = new Set(['all', 'ge50', 'between20and50', 'lt20', 'spent']);
const OPERATIONAL_FILTERS = new Set(['all', 'reauth', 'cooldown', 'automation', 'recovered']);

export const DEFAULT_ACCOUNTS_WORKSPACE_UI_STATE: AccountsWorkspaceUiState = {
  search: '',
  providerFilter: 'all',
  statusFilter: 'all',
  planFilter: [],
  quotaBandFilter: 'all',
  operationalFilter: 'all',
  accountSort: { key: 'recent', direction: 'desc' },
  pageSize: 10,
  accountDisplayMode: 'full',
  layoutMode: 'table',
  oauthViewMode: 'list',
};

const isRecord = (value: unknown): value is Record<string, unknown> =>
  Boolean(value) && typeof value === 'object' && !Array.isArray(value);

export const normalizePlanFilterList = (value: unknown): string[] => {
  const rawItems: string[] = [];
  if (Array.isArray(value)) {
    for (const item of value) {
      if (typeof item === 'string') {
        rawItems.push(...item.split(','));
      }
    }
  } else if (typeof value === 'string') {
    rawItems.push(...value.split(','));
  } else {
    return [];
  }

  const seen = new Set<string>();
  const result: string[] = [];
  for (const raw of rawItems) {
    const trimmed = raw.trim();
    if (!trimmed || trimmed.toLowerCase() === 'all' || seen.has(trimmed)) continue;
    seen.add(trimmed);
    result.push(trimmed);
  }
  return result;
};

export const normalizeAccountsWorkspaceUiState = (value: unknown): AccountsWorkspaceUiState => {
  if (!isRecord(value)) return DEFAULT_ACCOUNTS_WORKSPACE_UI_STATE;
  const sort = isRecord(value.accountSort) ? value.accountSort : {};
  const sortKey = SORT_KEYS.has(String(sort.key))
    ? (String(sort.key) as AccountRowSort['key'])
    : DEFAULT_ACCOUNTS_WORKSPACE_UI_STATE.accountSort.key;
  const sortDirection = SORT_DIRECTIONS.has(String(sort.direction))
    ? (String(sort.direction) as AccountRowSort['direction'])
    : DEFAULT_ACCOUNTS_WORKSPACE_UI_STATE.accountSort.direction;
  const pageSize = Number(value.pageSize);

  return {
    search: typeof value.search === 'string' ? value.search : '',
    providerFilter:
      typeof value.providerFilter === 'string' && value.providerFilter.trim()
        ? value.providerFilter
        : 'all',
    statusFilter: STATUS_FILTERS.has(String(value.statusFilter) as AccountStatusFilter)
      ? (String(value.statusFilter) as AccountStatusFilter)
      : 'all',
    planFilter: normalizePlanFilterList(value.planFilter),
    quotaBandFilter: QUOTA_BANDS.has(String(value.quotaBandFilter))
      ? (String(value.quotaBandFilter) as AccountQuotaBand)
      : 'all',
    operationalFilter: OPERATIONAL_FILTERS.has(String(value.operationalFilter))
      ? (String(value.operationalFilter) as AccountOperationalFilter)
      : 'all',
    accountSort: { key: sortKey, direction: sortDirection },
    pageSize: PAGE_SIZES.has(pageSize) ? pageSize : 10,
    accountDisplayMode: value.accountDisplayMode === 'masked' ? 'masked' : 'full',
    layoutMode: value.layoutMode === 'grid' ? 'grid' : 'table',
    oauthViewMode: value.oauthViewMode === 'diagram' ? 'diagram' : 'list',
  };
};

const getStorage = (): Storage | null => {
  try {
    if (typeof window === 'undefined') return null;
    return window.localStorage ?? null;
  } catch {
    return null;
  }
};

export const readAccountsWorkspaceUiState = (): AccountsWorkspaceUiState => {
  const storage = getStorage();
  if (!storage) {
    return DEFAULT_ACCOUNTS_WORKSPACE_UI_STATE;
  }
  try {
    const raw = storage.getItem(STORAGE_KEY) ?? storage.getItem(LEGACY_STORAGE_KEY);
    return raw
      ? normalizeAccountsWorkspaceUiState(JSON.parse(raw) as unknown)
      : DEFAULT_ACCOUNTS_WORKSPACE_UI_STATE;
  } catch {
    return DEFAULT_ACCOUNTS_WORKSPACE_UI_STATE;
  }
};

export const writeAccountsWorkspaceUiState = (state: AccountsWorkspaceUiState): void => {
  const storage = getStorage();
  if (!storage) return;
  try {
    storage.setItem(STORAGE_KEY, JSON.stringify(normalizeAccountsWorkspaceUiState(state)));
  } catch {
    // UI preferences are best-effort only.
  }
};
