import { createRef, useImperativeHandle } from 'react';
import { AxiosError, type AxiosAdapter } from 'axios';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { apiClient } from '@/services/api/client';
import { useAuthFilesData } from './useAuthFilesData';

const { adapter, save, notify } = vi.hoisted(() => ({
  adapter: vi.fn<AxiosAdapter>(),
  save: vi.fn(),
  notify: vi.fn(),
}));
vi.mock('axios', async (importOriginal) => {
  const actual = await importOriginal<typeof import('axios')>();
  return {
    ...actual,
    default: {
      ...actual.default,
      create: (config: Parameters<typeof actual.default.create>[0]) =>
        actual.default.create({ ...config, adapter }),
    },
  };
});
vi.mock('@/services/api', async () => ({
  authFilesApi: (await import('@/services/api/authFiles')).authFilesApi,
}));
vi.mock('@/utils/download', () => ({ downloadBlob: save }));
vi.mock('@/stores', () => ({ useNotificationStore: () => ({ showNotification: notify }) }));
vi.mock('@/stores/useAuthStore', () => ({ useAuthStore: () => 'v8.2.0' }));
vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string, values?: unknown) => ({ key, values }) }),
}));

const scope = { apiBase: 'https://test.invalid/proxy', managementKey: 'test' };
const name = '帐号 +%.json';
const blob = new Blob([new Uint8Array([0xef, 0xbb, 0xbf, 0xff, 0x0d, 0x0a])]);
const hook = createRef<ReturnType<typeof useAuthFilesData>>();
let root: ReactTestRenderer;
function Consumer({ connection = 'first' }: { connection?: string }) {
  const value = useAuthFilesData({ requestScope: scope, connectionFingerprint: connection });
  useImperativeHandle(hook, () => value);
  return null;
}
const requests: string[] = [];
beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  vi.stubGlobal('window', new EventTarget());
  requests.length = 0;
  apiClient.setConfig({ apiBase: 'https://other.invalid', managementKey: 'other' });
  adapter.mockImplementation(async (config) => {
    const url = String(config.baseURL) + config.url;
    requests.push(config.method + ' ' + url);
    const missing = url.endsWith('missing.json');
    const ok =
      url.startsWith(scope.apiBase + '/v8/management/credentials/download?name=') && !missing;
    const response = {
      config,
      headers: {},
      statusText: '',
      status: ok ? 200 : 404,
      data: ok ? blob : new Blob([missing ? '{"error":"file not found"}' : '']),
    };
    if (!ok) throw new AxiosError('HTTP error', undefined, config, undefined, response);
    return response;
  });
  act(() => {
    root = create(<Consumer />);
  });
});
afterEach(() => {
  act(() => root.unmount());
  vi.clearAllMocks();
  vi.unstubAllGlobals();
});
const prefix = 'get ' + scope.apiBase + '/v8/management/credentials/download?name=';
it('downloads a single original Blob using the scoped v8 route and one encoding pass', async () => {
  await hook.current!.handleDownload(name);
  expect(requests).toEqual([prefix + encodeURIComponent(name)]);
  expect(adapter.mock.calls[0][0].responseType).toBe('blob');
  expect(save.mock.calls[0][0].filename).toBe(name);
  expect(save.mock.calls[0][0].blob).toBe(blob);
});
it('deduplicates a mixed batch and never saves or retries a missing file', async () => {
  await hook.current!.batchDownload([name, 'missing.json', name, 'last.json']);
  expect(requests).toEqual([
    prefix + encodeURIComponent(name),
    prefix + 'missing.json',
    prefix + 'last.json',
  ]);
  expect(save.mock.calls.map(([item]) => item.filename)).toEqual([name, 'last.json']);
  expect(save.mock.calls.every(([item]) => item.blob === blob)).toBe(true);
  expect(notify).toHaveBeenCalledWith(
    { key: 'auth_files.batch_download_partial', values: { success: 2, failed: 1 } },
    'warning'
  );
});
it('stops a batch when the connection changes', async () => {
  const pending = hook.current!.batchDownload([name, 'last.json']);
  act(() => root.update(<Consumer connection="second" />));
  await pending;
  expect(requests).toHaveLength(1);
  expect(save).not.toHaveBeenCalled();
  expect(notify).not.toHaveBeenCalled();
});
