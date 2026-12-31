export const ACCOUNT_ACTION_CANDIDATES_UI_STATE_STORAGE_KEY =
  'cpamp.accountActionCandidates.uiState.v1';

export const ACCOUNT_ACTION_CANDIDATES_STATUS_FILTERS = [
  'pending',
  'all',
  'ignored',
  'resolved',
  'deleted',
] as const;

export type AccountActionCandidateStatusFilter =
  (typeof ACCOUNT_ACTION_CANDIDATES_STATUS_FILTERS)[number];

export const ACCOUNT_ACTION_CANDIDATES_DEFAULT_PAGE_SIZE = 20;
export const ACCOUNT_ACTION_CANDIDATES_PAGE_SIZE_OPTIONS = [20, 50, 100] as const;

export type AccountActionCandidatesUiState = {
  filter: AccountActionCandidateStatusFilter;
  pageSize: number;
};

const VALID_STATUS_FILTER_MAP: Record<AccountActionCandidateStatusFilter, true> = {
  pending: true,
  all: true,
  ignored: true,
  resolved: true,
  deleted: true,
};

const getAccountActionCandidatesStorage = (): Storage | null => {
  try {
    if (typeof window !== 'undefined' && typeof window.localStorage !== 'undefined') {
      return window.localStorage;
    }
    if (typeof localStorage !== 'undefined') {
      return localStorage;
    }
    return null;
  } catch {
    return null;
  }
};

export const getDefaultAccountActionCandidatesUiState = (): AccountActionCandidatesUiState => ({
  filter: 'pending',
  pageSize: ACCOUNT_ACTION_CANDIDATES_DEFAULT_PAGE_SIZE,
});

export const normalizeAccountActionCandidateStatusFilter = (
  value: unknown
): AccountActionCandidateStatusFilter =>
  typeof value === 'string' &&
  Object.prototype.hasOwnProperty.call(VALID_STATUS_FILTER_MAP, value)
    ? (value as AccountActionCandidateStatusFilter)
    : 'pending';

export const normalizeAccountActionCandidatesPageSize = (value: unknown): number => {
  const parsed = typeof value === 'string' && value.trim() !== '' ? Number(value.trim()) : value;
  return typeof parsed === 'number' &&
    (ACCOUNT_ACTION_CANDIDATES_PAGE_SIZE_OPTIONS as readonly number[]).includes(parsed)
    ? parsed
    : ACCOUNT_ACTION_CANDIDATES_DEFAULT_PAGE_SIZE;
};

export const normalizeAccountActionCandidatesUiState = (
  value: unknown
): AccountActionCandidatesUiState => {
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    return getDefaultAccountActionCandidatesUiState();
  }

  const record = value as Record<string, unknown>;
  return {
    filter: normalizeAccountActionCandidateStatusFilter(record.filter),
    pageSize: normalizeAccountActionCandidatesPageSize(record.pageSize),
  };
};

export const readAccountActionCandidatesUiState = (): AccountActionCandidatesUiState => {
  const storage = getAccountActionCandidatesStorage();
  if (!storage) {
    return getDefaultAccountActionCandidatesUiState();
  }

  try {
    const raw = storage.getItem(ACCOUNT_ACTION_CANDIDATES_UI_STATE_STORAGE_KEY);
    if (raw) {
      return normalizeAccountActionCandidatesUiState(JSON.parse(raw));
    }
  } catch {
    // Ignore storage failures and fall back to defaults.
  }

  return getDefaultAccountActionCandidatesUiState();
};

export const writeAccountActionCandidatesUiState = (
  state: Partial<AccountActionCandidatesUiState>
) => {
  const storage = getAccountActionCandidatesStorage();
  if (!storage) return;

  try {
    storage.setItem(
      ACCOUNT_ACTION_CANDIDATES_UI_STATE_STORAGE_KEY,
      JSON.stringify(normalizeAccountActionCandidatesUiState(state))
    );
  } catch {
    // Ignore storage failures and keep runtime state only.
  }
};
