import type { AuthFileItem, AuthFilesResponse } from '@/types/authFile';

export const AUTH_FILES_INVALID_LOOKUP_RESPONSE_ERROR = 'Invalid auth-files lookup response';
export const AUTH_FILES_INVALID_LIST_RESPONSE_ERROR = 'Invalid auth-files list response';

const isPlainAuthFileObject = (value: unknown): value is Record<string, unknown> =>
  Boolean(value) && typeof value === 'object' && !Array.isArray(value);

/**
 * Minimal credential record invariant shared across API and model layers.
 * Optional or newer CPA fields (`id`, `auth_index`, `type`, `provider`, etc.)
 * are intentionally not required so legacy CPA responses remain compatible.
 */
export const isValidAuthFileRecord = (value: unknown): value is AuthFileItem =>
  isPlainAuthFileObject(value) && typeof value.name === 'string' && value.name.trim().length > 0;

export const isValidAuthFilesResponse = (value: unknown): value is AuthFilesResponse => {
  if (!isPlainAuthFileObject(value)) return false;
  if (!Array.isArray(value.files)) return false;
  return value.files.every((entry) => isValidAuthFileRecord(entry));
};

export const assertValidAuthFilesResponse = (
  value: unknown,
  message = AUTH_FILES_INVALID_LIST_RESPONSE_ERROR
): AuthFilesResponse => {
  if (!isValidAuthFilesResponse(value)) {
    throw new Error(message);
  }
  return value;
};

export const assertValidAuthFileLookupList = (value: unknown): AuthFileItem[] => {
  if (!Array.isArray(value) || !value.every((entry) => isValidAuthFileRecord(entry))) {
    throw new Error(AUTH_FILES_INVALID_LOOKUP_RESPONSE_ERROR);
  }
  return value;
};

export const assertValidAuthFileInventoryResponse = (value: unknown): AuthFileItem[] =>
  assertValidAuthFilesResponse(value, AUTH_FILES_INVALID_LIST_RESPONSE_ERROR).files;
