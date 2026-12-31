import {
  CODEX_INSPECTION_RESULT_PAGE_SIZE_OPTIONS,
  HANDLING_FILTERS,
  normalizeActionFilter,
  type ActionFilter,
  type HandlingFilter,
  type InspectionLogLevelFilter,
} from './codexInspectionPresentation';

export const CODEX_INSPECTION_UI_STATE_STORAGE_KEY = 'cpamp.codexInspection.uiState.v1';

export type CodexInspectionUiMode = 'local' | 'server';

export const CODEX_INSPECTION_LOG_LEVEL_FILTERS = [
  'all',
  'info',
  'success',
  'warning',
  'error',
] as const;

export const CODEX_INSPECTION_DEFAULT_RESULT_PAGE_SIZE =
  CODEX_INSPECTION_RESULT_PAGE_SIZE_OPTIONS[0];

export type CodexInspectionUiState = {
  resultPageSize: number;
  handlingFilter: HandlingFilter;
  logLevelFilter: InspectionLogLevelFilter;
  logsCollapsed: boolean;
  actionFilter: ActionFilter;
};

const VALID_HANDLING_FILTER_MAP: Record<HandlingFilter, true> = {
  all: true,
  pending: true,
  no_action: true,
};

const VALID_LOG_LEVEL_FILTER_MAP: Record<InspectionLogLevelFilter, true> = {
  all: true,
  info: true,
  success: true,
  warning: true,
  error: true,
};

const isPlainRecord = (value: unknown): value is Record<string, unknown> =>
  Boolean(value) && typeof value === 'object' && !Array.isArray(value);

const getCodexInspectionUiStorage = (): Storage | null => {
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

export const getDefaultCodexInspectionUiState = (): CodexInspectionUiState => ({
  resultPageSize: CODEX_INSPECTION_DEFAULT_RESULT_PAGE_SIZE,
  handlingFilter: 'all',
  logLevelFilter: 'all',
  logsCollapsed: false,
  actionFilter: 'all',
});

export const normalizeCodexInspectionResultPageSize = (value: unknown): number => {
  const parsed = typeof value === 'string' && value.trim() !== '' ? Number(value.trim()) : value;
  return typeof parsed === 'number' &&
    (CODEX_INSPECTION_RESULT_PAGE_SIZE_OPTIONS as readonly number[]).includes(parsed)
    ? parsed
    : CODEX_INSPECTION_DEFAULT_RESULT_PAGE_SIZE;
};

export const normalizeCodexInspectionHandlingFilter = (value: unknown): HandlingFilter =>
  typeof value === 'string' &&
  Object.prototype.hasOwnProperty.call(VALID_HANDLING_FILTER_MAP, value)
    ? (value as HandlingFilter)
    : 'all';

export const normalizeCodexInspectionLogLevelFilter = (
  value: unknown
): InspectionLogLevelFilter =>
  typeof value === 'string' &&
  Object.prototype.hasOwnProperty.call(VALID_LOG_LEVEL_FILTER_MAP, value)
    ? (value as InspectionLogLevelFilter)
    : 'all';

export const normalizeCodexInspectionUiState = (value: unknown): CodexInspectionUiState => {
  if (!isPlainRecord(value)) {
    return getDefaultCodexInspectionUiState();
  }

  return {
    resultPageSize: normalizeCodexInspectionResultPageSize(value.resultPageSize),
    handlingFilter: normalizeCodexInspectionHandlingFilter(value.handlingFilter),
    logLevelFilter: normalizeCodexInspectionLogLevelFilter(value.logLevelFilter),
    logsCollapsed: typeof value.logsCollapsed === 'boolean' ? value.logsCollapsed : false,
    actionFilter: normalizeActionFilter(value.actionFilter),
  };
};

const hasFlatUiStateShape = (record: Record<string, unknown>): boolean =>
  !isPlainRecord(record.local) &&
  !isPlainRecord(record.server) &&
  (Object.prototype.hasOwnProperty.call(record, 'resultPageSize') ||
    Object.prototype.hasOwnProperty.call(record, 'handlingFilter') ||
    Object.prototype.hasOwnProperty.call(record, 'logLevelFilter') ||
    Object.prototype.hasOwnProperty.call(record, 'logsCollapsed') ||
    Object.prototype.hasOwnProperty.call(record, 'actionFilter'));

const readParsedUiStore = (): Record<string, unknown> | null => {
  const storage = getCodexInspectionUiStorage();
  if (!storage) return null;

  try {
    const raw = storage.getItem(CODEX_INSPECTION_UI_STATE_STORAGE_KEY);
    if (!raw) return null;
    const parsed: unknown = JSON.parse(raw);
    return isPlainRecord(parsed) ? parsed : null;
  } catch {
    return null;
  }
};

export const hasStoredCodexInspectionUiState = (
  mode: CodexInspectionUiMode = 'local'
): boolean => {
  const store = readParsedUiStore();
  if (!store) return false;
  if (isPlainRecord(store[mode])) return true;
  return mode === 'local' && hasFlatUiStateShape(store);
};

export const readCodexInspectionUiState = (
  mode: CodexInspectionUiMode = 'local',
  options?: { legacyFallback?: Partial<CodexInspectionUiState> | null }
): CodexInspectionUiState => {
  const store = readParsedUiStore();
  if (store) {
    const scoped = store[mode];
    if (isPlainRecord(scoped)) {
      return normalizeCodexInspectionUiState(scoped);
    }
    if (mode === 'local' && hasFlatUiStateShape(store)) {
      return normalizeCodexInspectionUiState(store);
    }
  }

  if (options?.legacyFallback) {
    return normalizeCodexInspectionUiState(options.legacyFallback);
  }

  return getDefaultCodexInspectionUiState();
};

export const writeCodexInspectionUiState = (
  mode: CodexInspectionUiMode,
  state: Partial<CodexInspectionUiState>
) => {
  const storage = getCodexInspectionUiStorage();
  if (!storage) return;

  const existing = readParsedUiStore();
  const nextStore: Record<string, CodexInspectionUiState> = {};

  if (existing) {
    if (isPlainRecord(existing.local)) {
      nextStore.local = normalizeCodexInspectionUiState(existing.local);
    } else if (hasFlatUiStateShape(existing)) {
      nextStore.local = normalizeCodexInspectionUiState(existing);
    }
    if (isPlainRecord(existing.server)) {
      nextStore.server = normalizeCodexInspectionUiState(existing.server);
    }
  }

  nextStore[mode] = normalizeCodexInspectionUiState(state);

  try {
    storage.setItem(CODEX_INSPECTION_UI_STATE_STORAGE_KEY, JSON.stringify(nextStore));
  } catch {
    // Ignore storage failures and keep runtime state only.
  }
};

export { HANDLING_FILTERS };
