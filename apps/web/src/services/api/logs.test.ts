import { beforeEach, describe, expect, it, vi } from 'vitest';

const { mocks } = vi.hoisted(() => ({
  mocks: {
    get: vi.fn(),
    delete: vi.fn(),
    getRaw: vi.fn(),
  },
}));

vi.mock('./client', () => ({
  apiClient: {
    get: mocks.get,
    delete: mocks.delete,
    getRaw: mocks.getRaw,
  },
}));

import { logsApi, normalizeLogsResponse } from './logs';

beforeEach(() => {
  mocks.get.mockReset();
  mocks.delete.mockReset();
  mocks.getRaw.mockReset();
});

describe('logs API', () => {
  it('normalizes legacy timestamp-based log responses', () => {
    expect(
      normalizeLogsResponse({
        lines: ['a', 'b'],
        'line-count': 2,
        'latest-timestamp': 123,
      })
    ).toEqual({
      lines: ['a', 'b'],
      'line-count': 2,
      'latest-timestamp': 123,
      latestAfter: 123,
      nextCursor: undefined,
      cursorReset: false,
    });
  });

  it('normalizes cursor-based log responses', () => {
    expect(
      normalizeLogsResponse({
        lines: ['next'],
        lineCount: '1',
        latestAfter: '456',
        'next-cursor': 'cursor-2',
        'cursor-reset': 'true',
      })
    ).toEqual({
      lines: ['next'],
      'line-count': 1,
      'latest-timestamp': 0,
      latestAfter: 456,
      nextCursor: 'cursor-2',
      cursorReset: true,
    });
  });

  it('prefers v8 /observability/logs and falls back to /logs on 404/405', async () => {
    mocks.get.mockResolvedValueOnce({ lines: ['v8'] });
    await logsApi.fetchLogs({ cursor: 'cursor-1', after: 123, limit: 100 });
    expect(mocks.get).toHaveBeenCalledWith('/observability/logs', {
      cpampV8Namespace: true,
      params: { cursor: 'cursor-1', after: 123, limit: 100 },
      timeout: expect.any(Number),
    });

    mocks.get
      .mockRejectedValueOnce(Object.assign(new Error('Not Found'), { status: 404 }))
      .mockResolvedValueOnce({ lines: ['v0'] });
    await logsApi.fetchLogs({ after: 10 });
    expect(mocks.get).toHaveBeenLastCalledWith('/logs', {
      params: { after: 10 },
      timeout: expect.any(Number),
    });
  });

  it('routes clearLogs, fetchErrorLogs, downloadErrorLog, and downloadRequestLogById via v8 first with safe fallback', async () => {
    mocks.delete.mockResolvedValueOnce({ status: 'ok' });
    await logsApi.clearLogs();
    expect(mocks.delete).toHaveBeenCalledWith('/observability/logs', { cpampV8Namespace: true });

    mocks.get.mockResolvedValueOnce({ files: [{ name: 'err.log', size: 12, modified: 100 }] });
    await logsApi.fetchErrorLogs();
    expect(mocks.get).toHaveBeenCalledWith('/observability/logs/errors', {
      cpampV8Namespace: true,
      timeout: expect.any(Number),
    });

    mocks.getRaw
      .mockResolvedValueOnce({ data: new Blob(['err-text']) })
      .mockResolvedValueOnce({ data: new Blob(['req-text']) });
    await logsApi.downloadErrorLog('error 1.log');
    await logsApi.downloadRequestLogById('req/id?1');
    expect(mocks.getRaw).toHaveBeenNthCalledWith(1, '/observability/logs/errors/error%201.log', {
      cpampV8Namespace: true,
      responseType: 'blob',
      timeout: expect.any(Number),
    });
    expect(mocks.getRaw).toHaveBeenNthCalledWith(2, '/observability/logs/requests/req%2Fid%3F1', {
      cpampV8Namespace: true,
      responseType: 'blob',
      timeout: expect.any(Number),
    });
  });

  it('never falls back to v0 on resource-not-found log 404s or 401/5xx errors', async () => {
    const missingLog = Object.assign(new Error('log file not found'), {
      status: 404,
      details: { error: 'log file not found' },
    });
    mocks.getRaw.mockRejectedValueOnce(missingLog);
    await expect(logsApi.downloadErrorLog('missing.log')).rejects.toBe(missingLog);
    expect(mocks.getRaw).toHaveBeenCalledTimes(1);

    const missingReq = Object.assign(new Error('log file not found for the given request ID'), {
      status: 404,
      details: { error: 'log file not found for the given request ID' },
    });
    mocks.getRaw.mockRejectedValueOnce(missingReq);
    await expect(logsApi.downloadRequestLogById('missing-req')).rejects.toBe(missingReq);
    expect(mocks.getRaw).toHaveBeenCalledTimes(2);

    const unauthorized = Object.assign(new Error('Unauthorized'), { status: 401 });
    mocks.delete.mockRejectedValueOnce(unauthorized);
    await expect(logsApi.clearLogs()).rejects.toBe(unauthorized);
    expect(mocks.delete).toHaveBeenCalledTimes(1);
  });

  it('decodes Blob and raw JSON string 404 payloads on log downloads without falling back to v0', async () => {
    const blobMissingLog = Object.assign(new Error('Request failed with status code 404'), {
      status: 404,
      details: new Blob(['{"error":"file not found"}'], { type: 'application/json' }),
    });
    mocks.getRaw.mockRejectedValueOnce(blobMissingLog);
    await expect(logsApi.downloadErrorLog('missing.log')).rejects.toBe(blobMissingLog);
    expect(mocks.getRaw).toHaveBeenCalledTimes(1);

    const stringMissingLog = Object.assign(new Error('Request failed with status code 404'), {
      status: 404,
      details: '{"error":"log file not found"}',
    });
    mocks.getRaw.mockRejectedValueOnce(stringMissingLog);
    await expect(logsApi.downloadErrorLog('missing-2.log')).rejects.toBe(stringMissingLog);
    expect(mocks.getRaw).toHaveBeenCalledTimes(2);

    const blobMissingReq = Object.assign(new Error('Request failed with status code 404'), {
      status: 404,
      details: new Blob(['{"error":"log file not found for the given request ID"}'], {
        type: 'application/json',
      }),
    });
    mocks.getRaw.mockRejectedValueOnce(blobMissingReq);
    await expect(logsApi.downloadRequestLogById('missing-req-blob')).rejects.toBe(blobMissingReq);
    expect(mocks.getRaw).toHaveBeenCalledTimes(3);

    const stringMissingReq = Object.assign(new Error('Request failed with status code 404'), {
      status: 404,
      details: '{"error":"log file not found for the given request ID"}',
    });
    mocks.getRaw.mockRejectedValueOnce(stringMissingReq);
    await expect(logsApi.downloadRequestLogById('missing-req-str')).rejects.toBe(stringMissingReq);
    expect(mocks.getRaw).toHaveBeenCalledTimes(4);
  });
});
