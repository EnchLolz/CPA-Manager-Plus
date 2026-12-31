import { v8FirstGet } from './v8Fallback';
import type { ApiKeyUsageResponse } from '@/utils/recentRequests';

const API_KEY_USAGE_TIMEOUT_MS = 30 * 1000;

export const apiKeyUsageApi = {
  getUsage: () =>
    v8FirstGet<ApiKeyUsageResponse>('/observability/usage/api-keys', '/api-key-usage', {
      timeout: API_KEY_USAGE_TIMEOUT_MS,
    }),
};
