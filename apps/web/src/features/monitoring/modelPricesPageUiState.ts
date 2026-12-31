import type { ModelPriceFilter } from './model/modelPricesPageModel';

export const MODEL_PRICE_DEFAULT_PAGE_SIZE = 50;
export const MODEL_PRICE_PAGE_SIZE_OPTIONS = [20, 50, 100] as const;

export type ModelPricesPageUiState = {
  search: string;
  filter: ModelPriceFilter;
  pageSize: number;
};

export const MODEL_PRICES_PAGE_UI_STATE_STORAGE_KEY = 'modelPricesPage.uiState';

const VALID_MODEL_PRICE_FILTER_MAP: Record<ModelPriceFilter, true> = {
  all: true,
  missing: true,
  candidates: true,
  saved: true,
};

const getModelPricesStorage = (): Storage | null => {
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

export const getDefaultModelPricesPageUiState = (): ModelPricesPageUiState => ({
  search: '',
  filter: 'all',
  pageSize: MODEL_PRICE_DEFAULT_PAGE_SIZE,
});

export const normalizeModelPriceFilter = (value: unknown): ModelPriceFilter =>
  typeof value === 'string' &&
  Object.prototype.hasOwnProperty.call(VALID_MODEL_PRICE_FILTER_MAP, value)
    ? (value as ModelPriceFilter)
    : 'all';

export const normalizeModelPricePageSize = (value: unknown): number => {
  const parsed = typeof value === 'string' && value.trim() !== '' ? Number(value.trim()) : value;
  return typeof parsed === 'number' &&
    (MODEL_PRICE_PAGE_SIZE_OPTIONS as readonly number[]).includes(parsed)
    ? parsed
    : MODEL_PRICE_DEFAULT_PAGE_SIZE;
};

export const normalizeModelPricesPageUiState = (value: unknown): ModelPricesPageUiState => {
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    return getDefaultModelPricesPageUiState();
  }

  const record = value as Record<string, unknown>;
  return {
    search: typeof record.search === 'string' ? record.search : '',
    filter: normalizeModelPriceFilter(record.filter),
    pageSize: normalizeModelPricePageSize(record.pageSize),
  };
};

export const readModelPricesPageUiState = (): ModelPricesPageUiState => {
  const storage = getModelPricesStorage();
  if (!storage) {
    return getDefaultModelPricesPageUiState();
  }

  try {
    const raw = storage.getItem(MODEL_PRICES_PAGE_UI_STATE_STORAGE_KEY);
    if (raw) {
      return normalizeModelPricesPageUiState(JSON.parse(raw));
    }
  } catch {
    // Ignore storage failures and fall back to defaults.
  }

  return getDefaultModelPricesPageUiState();
};

export const writeModelPricesPageUiState = (state: Partial<ModelPricesPageUiState>) => {
  const storage = getModelPricesStorage();
  if (!storage) return;

  try {
    storage.setItem(
      MODEL_PRICES_PAGE_UI_STATE_STORAGE_KEY,
      JSON.stringify(normalizeModelPricesPageUiState(state))
    );
  } catch {
    // Ignore storage failures and keep runtime state only.
  }
};
