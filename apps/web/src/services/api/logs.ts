/**
 * 日志相关 API
 */

import { LOGS_TIMEOUT_MS } from '@/utils/constants';
import { v8FirstDelete, v8FirstGet, v8FirstGetRaw } from './v8Fallback';

export interface LogsQuery {
  after?: number;
  cursor?: string;
  limit?: number;
}

export interface LogsResponse {
  lines: string[];
  'line-count': number;
  'latest-timestamp': number;
  latestAfter?: number;
  nextCursor?: string;
  cursorReset?: boolean;
}

export interface ErrorLogFile {
  name: string;
  size?: number;
  modified?: number;
}

export interface ErrorLogsResponse {
  files?: ErrorLogFile[];
}

const asRecord = (value: unknown): Record<string, unknown> =>
  value !== null && typeof value === 'object' && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : {};

const numberValue = (value: unknown): number | undefined => {
  if (typeof value === 'number') return Number.isFinite(value) ? value : undefined;
  if (typeof value !== 'string') return undefined;
  const parsed = Number(value);
  return Number.isFinite(parsed) ? parsed : undefined;
};

const stringValue = (value: unknown): string | undefined => {
  if (typeof value !== 'string') return undefined;
  const trimmed = value.trim();
  return trimmed || undefined;
};

const booleanValue = (value: unknown): boolean =>
  value === true || (typeof value === 'string' && value.trim().toLowerCase() === 'true');

export const normalizeLogsResponse = (value: unknown): LogsResponse => {
  const source = asRecord(value);
  const lines = Array.isArray(source.lines)
    ? source.lines.map((line) => String(line ?? ''))
    : [];
  const lineCount = numberValue(source['line-count'] ?? source.lineCount) ?? lines.length;
  const latestTimestamp = numberValue(source['latest-timestamp'] ?? source.latestTimestamp) ?? 0;
  const rawLatestAfter =
    numberValue(source.latestAfter ?? source.latest_after ?? source['latest-after']) ??
    latestTimestamp;
  const latestAfter = rawLatestAfter > 0 ? rawLatestAfter : undefined;
  const nextCursor = stringValue(source['next-cursor'] ?? source.nextCursor ?? source.next_cursor);

  return {
    lines,
    'line-count': lineCount,
    'latest-timestamp': latestTimestamp,
    latestAfter,
    nextCursor,
    cursorReset: booleanValue(source['cursor-reset'] ?? source.cursorReset ?? source.cursor_reset),
  };
};

export const logsApi = {
  async fetchLogs(params: LogsQuery = {}): Promise<LogsResponse> {
    const data = await v8FirstGet('/observability/logs', '/logs', {
      params,
      timeout: LOGS_TIMEOUT_MS,
    });
    return normalizeLogsResponse(data);
  },

  clearLogs: () => v8FirstDelete('/observability/logs', '/logs'),

  fetchErrorLogs: (): Promise<ErrorLogsResponse> =>
    v8FirstGet('/observability/logs/errors', '/request-error-logs', {
      timeout: LOGS_TIMEOUT_MS,
    }),

  downloadErrorLog: (filename: string) => {
    const encoded = encodeURIComponent(filename);
    return v8FirstGetRaw(`/observability/logs/errors/${encoded}`, `/request-error-logs/${encoded}`, {
      responseType: 'blob',
      timeout: LOGS_TIMEOUT_MS,
    });
  },

  downloadRequestLogById: (id: string) => {
    const encoded = encodeURIComponent(id);
    return v8FirstGetRaw(
      `/observability/logs/requests/${encoded}`,
      `/request-log-by-id/${encoded}`,
      {
        responseType: 'blob',
        timeout: LOGS_TIMEOUT_MS,
      }
    );
  },
};
