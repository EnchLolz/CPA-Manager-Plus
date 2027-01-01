import type * as ReactNamespace from 'react';
import type { ReactNode } from 'react';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { triggerHeaderRefresh } from '@/hooks/useHeaderRefresh';
import { PaginationFooter } from '@/components/common/PaginationFooter';
import { ToggleSwitch } from '@/components/ui/ToggleSwitch';
import { LogsPage } from './LogsPage';

const mocks = vi.hoisted(() => ({
  tab: 'errors',
  fetchLogs: vi.fn(),
  fetchErrorLogs: vi.fn(),
  downloadErrorLog: vi.fn(),
  config: { requestLog: true, loggingToFile: true },
}));

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}));

vi.mock('react-router-dom', () => ({
  useSearchParams: () => [new URLSearchParams({ tab: mocks.tab }), vi.fn()],
}));

vi.mock('@/stores', () => ({
  useAuthStore: (selector: (state: Record<string, unknown>) => unknown) =>
    selector({
      connectionStatus: 'connected',
      apiBase: 'http://cpa.example:8317',
      managementKey: 'management-key',
    }),
  useConfigStore: (selector: (state: { config: typeof mocks.config }) => unknown) =>
    selector({ config: mocks.config }),
  useNotificationStore: () => ({ showNotification: vi.fn(), showConfirmation: vi.fn() }),
}));

vi.mock('@/services/api/logs', () => ({
  logsApi: {
    fetchErrorLogs: mocks.fetchErrorLogs,
    downloadErrorLog: mocks.downloadErrorLog,
    fetchLogs: mocks.fetchLogs,
  },
}));

vi.mock('@/components/ui/Modal', () => ({
  Modal: ({
    open,
    title,
    footer,
    children,
  }: {
    open: boolean;
    title?: ReactNode;
    footer?: ReactNode;
    children?: ReactNode;
  }) =>
    open ? (
      <div data-testid="mock-modal">
        {title}
        {children}
        {footer}
      </div>
    ) : null,
}));

vi.mock('@/hooks/useLocalStorage', async () => {
  const React = await vi.importActual<typeof ReactNamespace>('react');
  return {
    useLocalStorage: <T,>(_key: string, initial: T) => {
      const [value, setValue] = React.useState<T>(initial);
      return [value, setValue];
    },
  };
});

vi.mock('./hooks/useLogScroller', () => ({
  isNearBottom: () => true,
  useLogScroller: () => ({
    logViewerRef: { current: null },
    canLoadMore: false,
    handleLogScroll: vi.fn(),
    scrollToBottom: vi.fn(),
    requestScrollToBottom: vi.fn(),
  }),
}));

const bannerText = 'logs.error_logs_request_log_enabled';

let renderer: ReactTestRenderer | undefined;

async function renderErrorTab() {
  await act(async () => {
    renderer = create(<LogsPage />);
  });
  return renderer!;
}

const pageText = () => JSON.stringify(renderer?.toJSON() ?? null);

const createDeferred = <T,>() => {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((nextResolve) => {
    resolve = nextResolve;
  });
  return { promise, resolve };
};

beforeEach(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  mocks.tab = 'errors';
  mocks.config.requestLog = true;
  mocks.config.loggingToFile = true;
});

afterEach(async () => {
  if (renderer) await act(async () => renderer?.unmount());
  renderer = undefined;
  vi.clearAllMocks();
});

it('hides both management namespaces behind a proxy and restores them on toggle', async () => {
  mocks.tab = 'logs';
  mocks.fetchLogs.mockResolvedValue({
    lines: [
      'GET /edge/v0/management/config',
      'GET /edge/v8/management/credentials',
      'POST /v1/chat/completions',
    ],
  });
  await act(async () => {
    renderer = create(<LogsPage />);
  });
  expect(pageText()).toContain('/v1/chat/completions');
  expect(pageText()).not.toContain('/edge/v0/');
  expect(pageText()).not.toContain('/edge/v8/');
  const toggle = renderer!.root
    .findAllByType(ToggleSwitch)
    .find((item) => item.props.label?.props?.children?.includes('logs.hide_management_logs'));
  await act(async () => toggle!.props.onChange(false));
  expect(pageText()).toContain('/edge/v0/');
  expect(pageText()).toContain('/edge/v8/');
});

describe('LogsPage error log listing', () => {
  it('shows the request-log banner only once an empty listing has loaded', async () => {
    const listing = createDeferred<{ files: Array<{ name: string }> }>();
    mocks.fetchErrorLogs.mockReturnValue(listing.promise);

    await renderErrorTab();
    expect(pageText()).not.toContain(bannerText);

    await act(async () => listing.resolve({ files: [] }));
    expect(pageText()).toContain(bannerText);
  });

  it('keeps the request-log banner hidden once a listing with files has loaded', async () => {
    const listing = createDeferred<{ files: Array<{ name: string }> }>();
    mocks.fetchErrorLogs.mockReturnValue(listing.promise);

    await renderErrorTab();
    await act(async () => listing.resolve({ files: [{ name: 'error-2026-11-10.log' }] }));
    expect(pageText()).not.toContain(bannerText);
  });

  it('hides the request-log banner when request logging is disabled', async () => {
    mocks.config.requestLog = false;
    mocks.fetchErrorLogs.mockResolvedValue({ files: [] });

    await renderErrorTab();
    expect(pageText()).not.toContain(bannerText);
  });

  it('drops the banner while a refresh of a previously empty listing is in flight', async () => {
    const initial = createDeferred<{ files: Array<{ name: string }> }>();
    mocks.fetchErrorLogs.mockReturnValue(initial.promise);

    await renderErrorTab();
    await act(async () => initial.resolve({ files: [] }));
    expect(pageText()).toContain(bannerText);

    const refresh = createDeferred<{ files: Array<{ name: string }> }>();
    mocks.fetchErrorLogs.mockReturnValue(refresh.promise);
    await act(async () => {
      void triggerHeaderRefresh();
    });
    expect(pageText()).not.toContain(bannerText);

    await act(async () => refresh.resolve({ files: [{ name: 'error-2026-11-10.log' }] }));
    expect(pageText()).not.toContain(bannerText);
  });

  it('drops the banner when refreshing a previously empty listing fails', async () => {
    mocks.fetchErrorLogs.mockResolvedValue({ files: [] });

    await renderErrorTab();
    expect(pageText()).toContain(bannerText);

    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => {});
    mocks.fetchErrorLogs.mockRejectedValueOnce(new Error('offline'));
    await act(async () => {
      void triggerHeaderRefresh();
    });
    consoleError.mockRestore();

    expect(pageText()).not.toContain(bannerText);
    expect(pageText()).toContain('logs.error_logs_load_error');
  });

  it('previews error log content inline and ignores stale responses when switching files', async () => {
    mocks.fetchErrorLogs.mockResolvedValue({
      files: [
        { name: 'error-first.log', size: 1200, modified: 1763816000 },
        { name: 'error-second.log', size: 2400, modified: 1763816100 },
      ],
    });

    const firstResp = createDeferred<{ data: Blob }>();
    const secondResp = createDeferred<{ data: Blob }>();
    mocks.downloadErrorLog
      .mockReturnValueOnce(firstResp.promise)
      .mockReturnValueOnce(secondResp.promise);

    const tree = await renderErrorTab();
    const firstBtn = tree.root.findByProps({ 'data-testid': 'error-log-view-error-first.log' });
    const secondBtn = tree.root.findByProps({ 'data-testid': 'error-log-view-error-second.log' });

    await act(async () => {
      firstBtn.props.onClick();
    });
    expect(mocks.downloadErrorLog).toHaveBeenCalledWith('error-first.log');

    await act(async () => {
      secondBtn.props.onClick();
    });
    expect(mocks.downloadErrorLog).toHaveBeenCalledWith('error-second.log');

    await act(async () => {
      secondResp.resolve({
        data: new Blob(['second file diagnostic payload'], { type: 'text/plain' }),
      });
    });
    expect(pageText()).toContain('second file diagnostic payload');

    await act(async () => {
      firstResp.resolve({ data: new Blob(['stale first payload'], { type: 'text/plain' }) });
    });
    expect(pageText()).toContain('second file diagnostic payload');
    expect(pageText()).not.toContain('stale first payload');
  });

  it('paginates error logs with the controlled page size and toggles preview wrap state', async () => {
    mocks.fetchErrorLogs.mockResolvedValue({
      files: Array.from({ length: 25 }, (_, index) => ({
        name: `error-${String(index).padStart(2, '0')}.log`,
        size: 1200,
        modified: 1763816000,
      })),
    });
    mocks.downloadErrorLog.mockResolvedValue({
      data: new Blob(['line one\nline two'], { type: 'text/plain' }),
    });

    const tree = await renderErrorTab();
    const footer = tree.root.findByType(PaginationFooter);
    expect(footer.props.pageSize).toBe(20);
    expect(footer.props.totalPages).toBe(2);
    expect(
      tree.root.findAll(
        (node) =>
          node.type === 'button' &&
          String(node.props['data-testid'] ?? '').startsWith('error-log-view-')
      )
    ).toHaveLength(20);

    await act(async () => {
      footer.props.onPageSizeChange?.(50);
    });
    const updatedFooter = tree.root.findByType(PaginationFooter);
    expect(updatedFooter.props.pageSize).toBe(50);
    expect(updatedFooter.props.totalPages).toBe(1);
    expect(
      tree.root.findAll(
        (node) =>
          node.type === 'button' &&
          String(node.props['data-testid'] ?? '').startsWith('error-log-view-')
      )
    ).toHaveLength(25);

    await act(async () => {
      tree.root.findByProps({ 'data-testid': 'error-log-view-error-00.log' }).props.onClick();
      await Promise.resolve();
      await Promise.resolve();
      await Promise.resolve();
    });

    const previewBefore = tree.root.findByProps({ 'data-testid': 'error-log-preview-content' })
      .props.className;
    expect(tree.root.findByType(ToggleSwitch).props.checked).toBe(true);

    await act(async () => {
      tree.root.findByType(ToggleSwitch).props.onChange(false);
    });

    const previewAfter = tree.root.findByProps({ 'data-testid': 'error-log-preview-content' }).props
      .className;
    expect(tree.root.findByType(ToggleSwitch).props.checked).toBe(false);
    expect(previewAfter).not.toBe(previewBefore);
  });
});
