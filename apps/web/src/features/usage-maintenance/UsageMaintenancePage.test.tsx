const memoryStorage = new Map<string, string>();
Object.defineProperty(globalThis, 'localStorage', {
  configurable: true,
  value: {
    getItem: (key: string) => memoryStorage.get(key) ?? null,
    setItem: (key: string, value: string) => {
      memoryStorage.set(key, String(value));
    },
    removeItem: (key: string) => {
      memoryStorage.delete(key);
    },
  },
});
if (typeof globalThis.window === 'undefined') {
  Object.defineProperty(globalThis, 'window', {
    configurable: true,
    value: globalThis,
  });
}

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT =
  true;

import axios, { AxiosError, type AxiosResponse } from 'axios';
import type { ReactNode } from 'react';
import { MemoryRouter, useLocation } from 'react-router-dom';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import i18n from '@/i18n';
import { DatabaseMaintenanceProvider } from '@/components/common/DatabaseMaintenanceContext';
import { DatabaseMaintenanceContext } from '@/components/common/useDatabaseMaintenance';
import { Select } from '@/components/ui/Select';
import { triggerHeaderRefresh } from '@/hooks/useHeaderRefresh';
import { RouteActivityContext } from '@/router/routeActivity';
import enLocale from '@/i18n/locales/en.json';
import zhCNLocale from '@/i18n/locales/zh-CN.json';
import zhTWLocale from '@/i18n/locales/zh-TW.json';
import ruLocale from '@/i18n/locales/ru.json';
import {
  getUsageServiceErrorCode,
  usageServiceApi,
  type UsageArchiveRunSummary,
  type UsageMaintenanceStatus,
  type UsageServiceStatus,
} from '@/services/api/usageService';
import { useAuthStore, useNotificationStore } from '@/stores';
import { clearSwrCache } from '@/services/cache/swrCache';
import { CredentialHistoryPanel } from './components/CredentialHistoryPanel';
import { UsageMaintenancePage } from './UsageMaintenancePage';
import { USAGE_MAINTENANCE_UI_STATE_STORAGE_KEY } from './usageMaintenanceUiState';

vi.mock('@/components/ui/Modal', () => ({
  Modal: ({
    children,
    footer,
    open,
  }: {
    children?: ReactNode;
    footer?: ReactNode;
    open: boolean;
  }) =>
    open ? (
      <div role="dialog">
        {children}
        {footer}
      </div>
    ) : null,
}));

vi.mock('@/components/ui/Drawer', () => ({
  Drawer: ({
    children,
    footer,
    open,
    title,
  }: {
    children?: ReactNode;
    footer?: ReactNode;
    open: boolean;
    title?: ReactNode;
  }) =>
    open ? (
      <div role="complementary">
        {title ? <div>{title}</div> : null}
        {children}
        {footer}
      </div>
    ) : null,
}));

const availability = vi.hoisted(() => ({
  checking: false,
  managerServiceAvailable: true,
  managerServiceBase: 'https://manager.test',
  hostedPluginMode: false,
  pluginInstalled: false,
  pluginEnabled: false,
  pluginRunning: false,
  pluginHealthy: false,
  pluginInstalledVersion: '',
  pluginLatestVersion: '',
  pluginUpdateAvailable: false,
  pluginStatusReason: '',
  pluginServiceName: '',
}));

vi.mock('@/hooks/usePanelFeatureAvailability', () => ({
  usePanelFeatureAvailability: () => availability,
}));

function buildMaintenanceStatus(
  overrides: Partial<UsageMaintenanceStatus> = {}
): UsageMaintenanceStatus {
  return {
    raw_event_count: 1200,
    raw_min_timestamp_ms: Date.now() - 45 * 86_400_000,
    raw_max_timestamp_ms: Date.now(),
    raw_archived_event_count: 200,
    raw_deleted_event_count: 100,
    readiness: {
      migration_ready: true,
      hourly_aggregate_ready: true,
      archive_delete_enabled: true,
    },
    migration: {
      name: 'model_pricing',
      status: 'completed',
      last_event_id: 1200,
      target_event_id: 1200,
      processed_rows: 1200,
      changed_rows: 0,
      updated_at_ms: Date.now() - 60_000,
    },
    hourly_aggregate: {
      name: 'hourly_usage',
      schema_version: 2,
      status: 'ready',
      coverage_event_id: 1200,
      target_event_id: 1200,
      updated_at_ms: Date.now() - 60_000,
    },
    migration_coverage: {
      status: 'completed',
      watermark_event_id: 1200,
      target_event_id: 1200,
      complete: true,
    },
    hourly_aggregate_coverage: {
      status: 'ready',
      watermark_event_id: 1200,
      target_event_id: 1200,
      complete: true,
    },
    storage: {
      page_size: 4096,
      page_count: 1024,
      freelist_count: 128,
      reclaimable_bytes: 524288,
      database_bytes: 4194304,
      wal_bytes: 65536,
      shm_bytes: 32768,
      total_bytes: 4292608,
    },
    compact_requires_stopped_server: true,
    ...overrides,
  };
}

function buildRun(overrides: Partial<UsageArchiveRunSummary> = {}): UsageArchiveRunSummary {
  return {
    id: 'f1015a1b000000000000000000000001',
    mode: 'manual',
    status: 'archived',
    cutoff_timestamp_ms: Date.now() - 30 * 86_400_000,
    target_event_id: 500,
    event_count: 200,
    estimated_bytes: 4096,
    last_archived_event_id: 500,
    archived_event_count: 200,
    archived_uncompressed_bytes: 4096,
    archived_compressed_bytes: 1024,
    last_deleted_event_id: 0,
    deleted_event_count: 0,
    created_at_ms: Date.now() - 10_000,
    updated_at_ms: Date.now() - 5_000,
    has_error: false,
    ...overrides,
  };
}

async function flushPromises() {
  await Promise.resolve();
  await Promise.resolve();
  await Promise.resolve();
}

function extractText(node: unknown): string {
  if (typeof node === 'string' || typeof node === 'number') return String(node);
  if (Array.isArray(node)) return node.map(extractText).join(' ');
  if (node && typeof node === 'object' && 'children' in node) {
    return extractText((node as { children?: unknown }).children);
  }
  return '';
}

function LocationSearchProbe() {
  const location = useLocation();
  return <span data-testid="location-search">{location.search}</span>;
}

describe('UsageMaintenancePage', () => {
  let renderer: ReactTestRenderer | undefined;
  beforeEach(async () => {
    memoryStorage.clear();
    await i18n.changeLanguage('en');
    availability.checking = false;
    availability.managerServiceAvailable = true;
    availability.managerServiceBase = 'https://manager.test';
    useAuthStore.setState({
      apiBase: 'https://cpa.test',
      managementKey: 'admin-secret',
      connectionStatus: 'disconnected',
    });
    vi.spyOn(usageServiceApi, 'getCredentialHistory').mockResolvedValue({
      state: 'idle',
      revision: 0,
      items: [],
    });
    useNotificationStore.setState({ notifications: [] });
    useNotificationStore.getState().hideConfirmation();
  });

  afterEach(async () => {
    useNotificationStore.getState().hideConfirmation();
    vi.restoreAllMocks();
    if (renderer) {
      await act(async () => {
        renderer?.unmount();
      });
      renderer = undefined;
    }
  });
  it('blocks archive actions and shows progress during historical backfill', async () => {
    vi.spyOn(usageServiceApi, 'getMaintenanceStatus').mockResolvedValue(buildMaintenanceStatus());
    vi.spyOn(usageServiceApi, 'listArchives').mockResolvedValue({ runs: [buildRun()], total: 1, status_counts: {} });
    vi.spyOn(usageServiceApi, 'getStatus').mockResolvedValue({ historicalBackfill: { status: 'running', totalEvents: 1000, hotCopiedEvents: 100, copiedEvents: 311, skippedDuplicates: 0, percent: 31.1, hotCutoffTimestampMs: 1, updatedAtMs: 1, canRemoveSourceMount: false } });
    const preview = vi.spyOn(usageServiceApi, 'previewArchive');
    await act(async () => { renderer = create(<MemoryRouter initialEntries={['/usage-maintenance']}><UsageMaintenancePage /></MemoryRouter>); await flushPromises(); });
    expect(extractText(renderer!.toJSON())).toContain('311 / 1,000 events · 31.1%');
    expect(renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-open-create-btn' }).props.disabled).toBe(true);
    expect(preview).not.toHaveBeenCalled();
  });

  it('reconciles the workspace snapshot and resets a confirmed preview when backfill blocks archiving', async () => {
    const backfill = {
      status: 'running', totalEvents: 1000, hotCopiedEvents: 100, copiedEvents: 311,
      skippedDuplicates: 0, percent: 31.1, hotCutoffTimestampMs: 1,
      updatedAtMs: 1, canRemoveSourceMount: false,
    } as const;
    const refresh = vi.fn(async () => {});
    const tree = (status: UsageServiceStatus | null) => (
      <DatabaseMaintenanceContext.Provider value={{ status, error: '', loading: false, refresh }}>
        <MemoryRouter initialEntries={['/usage-maintenance']}><UsageMaintenancePage /></MemoryRouter>
      </DatabaseMaintenanceContext.Provider>
    );
    vi.spyOn(usageServiceApi, 'getMaintenanceStatus').mockResolvedValue(buildMaintenanceStatus());
    vi.spyOn(usageServiceApi, 'listArchives').mockResolvedValue({ runs: [], total: 0 });
    vi.spyOn(usageServiceApi, 'getStatus').mockResolvedValue({ historicalBackfill: backfill });
    const preview = vi.spyOn(usageServiceApi, 'previewArchive').mockResolvedValue({
      cutoff_timestamp_ms: 100, target_event_id: 50, event_count: 10, estimated_bytes: 200,
      min_timestamp_ms: 1, max_timestamp_ms: 99,
    });
    const createArchive = vi.spyOn(usageServiceApi, 'createArchive');
    await act(async () => { renderer = create(tree(null)); await flushPromises(); });
    expect(renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-open-create-btn' }).props.disabled).toBe(true);
    const newArchiveButtons = renderer!.root.findAllByType('button').filter((button) =>
      button.findAll((node) => node.children.includes(enLocale.usage_maintenance.new_archive)).length > 0
    );
    expect(newArchiveButtons).toHaveLength(2);
    expect(newArchiveButtons.every((button) => button.props.disabled)).toBe(true);
    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-refresh-btn' }).props.onClick();
      await flushPromises();
    });
    expect(refresh).toHaveBeenCalledOnce();

    await act(async () => { renderer!.update(tree({})); });
    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-open-create-btn' }).props.onClick();
      await flushPromises();
    });
    await act(async () => { renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-create-btn' }).props.onClick(); });
    expect(renderer!.root.findAllByProps({ 'data-testid': 'usage-maintenance-create-confirm-btn' })).not.toHaveLength(0);

    await act(async () => { renderer!.update(tree({ historicalBackfill: { ...backfill, status: 'failed' } })); });
    expect(extractText(renderer!.toJSON())).toContain(enLocale.database_maintenance.backfill_failed_hint);
    expect(renderer!.root.findAllByProps({ 'data-testid': 'usage-maintenance-create-confirm-btn' })).toHaveLength(0);
    expect(renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-preview-btn' }).props.disabled).toBe(true);
    expect(preview).toHaveBeenCalledTimes(1);
    expect(createArchive).not.toHaveBeenCalled();

    await act(async () => { renderer!.update(tree({ historicalBackfill: { ...backfill, status: 'completed' } })); await flushPromises(); });
    expect(preview).toHaveBeenCalledTimes(2);
    expect(renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-create-btn' }).props.disabled).toBe(false);
    expect(renderer!.root.findAllByProps({ 'data-testid': 'usage-maintenance-create-confirm-btn' })).toHaveLength(0);
  });

  it('keeps archiving blocked after a 409 and reports a failed status refresh until retry succeeds', async () => {
    useAuthStore.setState({ connectionStatus: 'connected' });
    const loadMaintenance = vi.spyOn(usageServiceApi, 'getMaintenanceStatus').mockResolvedValue(buildMaintenanceStatus());
    vi.spyOn(usageServiceApi, 'listArchives').mockResolvedValue({ runs: [buildRun({ id: 'run-err' })], total: 1 });
    let latestScopeError: Error | null = null;
    vi.spyOn(usageServiceApi, 'getStatus').mockImplementation(async (_base, _key, scope) => {
      if (scope === 'database-maintenance' && latestScopeError) throw latestScopeError;
      return { service: 'usage' };
    });
    const post = vi.spyOn(axios, 'post').mockRejectedValueOnce(new AxiosError(
      'Request failed with status code 409', 'ERR_BAD_REQUEST', undefined, undefined,
      { status: 409, data: { code: 'historical_backfill_pending', error: 'backend message' } } as AxiosResponse
    ));
    await act(async () => {
      renderer = create(
        <DatabaseMaintenanceProvider>
          <MemoryRouter initialEntries={['/usage-maintenance']}><UsageMaintenancePage /></MemoryRouter>
        </DatabaseMaintenanceProvider>
      );
      await flushPromises();
    });
    const row = renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-run-row-run-err' });
    const verify = row.findAllByType('button').find((button) =>
      button.findAll((node) => node.children.includes(enLocale.usage_maintenance.guided_step_verify)).length > 0
    )!;
    latestScopeError = new Error('Scoped status request failed');
    await act(async () => { verify.props.onClick(); await flushPromises(); });
    expect(post).toHaveBeenCalledWith(expect.stringContaining('/archives/run-err/verify'), undefined, expect.anything());
    const { notifications } = useNotificationStore.getState();
    expect(notifications[notifications.length - 1]?.message).toBe(enLocale.usage_service_errors.historical_backfill_pending);
    const newArchive = () => renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-open-create-btn' });
    expect(newArchive().props.disabled).toBe(true);
    await act(async () => {
      await expect(triggerHeaderRefresh()).rejects.toThrow(enLocale.usage_service_errors.request_failed);
    });
    expect(extractText(renderer!.toJSON())).toContain('Scoped status request failed');
    expect(newArchive().props.disabled).toBe(true);

    latestScopeError = null;
    loadMaintenance.mockClear();
    await act(async () => { await triggerHeaderRefresh(); });
    expect(loadMaintenance).toHaveBeenCalledOnce();
    expect(extractText(renderer!.toJSON())).not.toContain('Scoped status request failed');
    expect(newArchive().props.disabled).toBe(false);
  });


  it('renders an unsupported empty state linking to /system when manager service is unavailable', async () => {
    availability.managerServiceAvailable = false;
    availability.managerServiceBase = '';

    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/usage-maintenance']}>
          <UsageMaintenancePage />
        </MemoryRouter>
      );
    });

    expect(
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-unsupported' })
    ).toBeDefined();
    const sysLink = renderer!.root.findByType('a');
    expect(sysLink.props.href).toBe('/system');
  });

  it('opens Create Archive Drawer, runs auto-preview + recent warning + guided creation, and completes deletion with acknowledgement checkbox', async () => {
    const runPreviewed = buildRun({ id: 'run-1', status: 'previewed', archived_event_count: 0 });
    const runArchived = buildRun({ id: 'run-1', status: 'archived', started_at_ms: Date.now() - 8000, archived_at_ms: Date.now() - 6000 });
    const runVerified = buildRun({ ...runArchived, status: 'verified', verified_at_ms: Date.now() - 4000 });
    const runCompleted = buildRun({
      ...runVerified,
      status: 'completed',
      deleted_event_count: 200,
      delete_started_at_ms: Date.now() - 2000,
      completed_at_ms: Date.now() - 1000,
    });

    vi.spyOn(usageServiceApi, 'getMaintenanceStatus').mockResolvedValue(buildMaintenanceStatus());
    const listSpy = vi
      .spyOn(usageServiceApi, 'listArchives')
      .mockResolvedValueOnce({ runs: [], total: 0, status_counts: {} })
      .mockResolvedValueOnce({ runs: [runVerified], total: 1, status_counts: { verified: 1 } })
      .mockResolvedValue({ runs: [runCompleted], total: 1, status_counts: { completed: 1 } });
    vi.spyOn(usageServiceApi, 'getStatus').mockResolvedValue({ service: 'usage' });
    const previewSpy = vi.spyOn(usageServiceApi, 'previewArchive').mockResolvedValue({
      cutoff_timestamp_ms: runArchived.cutoff_timestamp_ms,
      target_event_id: 500,
      event_count: 200,
      estimated_bytes: 4096,
      min_timestamp_ms: Date.now() - 45 * 86_400_000,
      max_timestamp_ms: runArchived.cutoff_timestamp_ms,
    });
    const createSpy = vi.spyOn(usageServiceApi, 'createArchive').mockResolvedValue({
      run: runPreviewed,
      segments: [],
    });
    const resumeSpy = vi.spyOn(usageServiceApi, 'resumeArchive').mockResolvedValue({
      run: runArchived,
      segments: [],
    });
    const verifySpy = vi.spyOn(usageServiceApi, 'verifyArchive').mockResolvedValue({
      run: runVerified,
      segments: [],
    });
    vi.spyOn(usageServiceApi, 'getArchiveStatus').mockResolvedValue({
      run: runVerified,
      segments: [
        {
          run_id: 'run-1',
          sequence: 1,
          status: 'verified',
          first_event_id: 1,
          last_event_id: 500,
          min_timestamp_ms: 100,
          max_timestamp_ms: 200,
          event_count: 200,
          uncompressed_bytes: 4096,
          compressed_bytes: 1024,
          created_at_ms: 300,
        },
      ],
    });
    const deleteSpy = vi.spyOn(usageServiceApi, 'deleteArchive').mockResolvedValue({
      run: runCompleted,
      segments: [],
    });

    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/usage-maintenance']}>
          <UsageMaintenancePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    expect(listSpy).toHaveBeenCalledTimes(1);

    // Open Create Drawer -> auto preview fires
    await act(async () => {
      renderer!.root
        .findByProps({ 'data-testid': 'usage-maintenance-open-create-btn' })
        .props.onClick();
      await flushPromises();
    });
    expect(
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-create-drawer' })
    ).toBeDefined();
    expect(previewSpy).toHaveBeenCalled();
    expect(
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-preview-result' })
    ).toBeDefined();

    // Switch intent to cleanup + 7 days -> 14d high-risk warning renders
    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-intent-cleanup' }).props.onClick();
      renderer!.root.findByProps({ id: 'usage-maintenance-retention-tabs-7' }).props.onClick();
      await flushPromises();
    });
    const createDrawerText = extractText(
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-create-drawer' })
    );
    expect(createDrawerText).toContain(enLocale.usage_maintenance.cleanup_recent_warning_title);

    // Step 1 -> Step 2 confirmation
    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-create-btn' }).props.onClick();
    });
    expect(
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-create-confirm' })
    ).toBeDefined();

    // Confirm guided creation (create -> resume archiving -> verify)
    await act(async () => {
      await renderer!.root
        .findByProps({ 'data-testid': 'usage-maintenance-create-confirm-btn' })
        .props.onClick();
      await flushPromises();
    });
    expect(createSpy).toHaveBeenCalledTimes(1);
    expect(resumeSpy).toHaveBeenCalledWith(
      'https://manager.test',
      'admin-secret',
      'run-1',
      true,
      expect.any(AbortSignal),
      'archiving'
    );
    expect(verifySpy).toHaveBeenCalledWith(
      'https://manager.test',
      'admin-secret',
      'run-1',
      true,
      expect.any(AbortSignal)
    );
    expect(
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-detail-drawer' })
    ).toBeDefined();

    // Trigger Delete from the row -> opens structured Delete Confirmation inside Drawer
    const updatedRow = renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-run-row-run-1' });
    const deleteBtn = updatedRow
      .findAllByType('button')
      .find((btn) =>
        btn.findAll((node) => node.children?.includes(enLocale.usage_maintenance.guided_step_delete))
          .length > 0
      )!;
    await act(async () => {
      deleteBtn.props.onClick();
    });

    expect(
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-delete-confirmation' })
    ).toBeDefined();
    const confirmDeleteBtn = renderer!.root.findByProps({
      'data-testid': 'usage-maintenance-confirm-delete-btn',
    });
    expect(confirmDeleteBtn.props.disabled).toBe(true);

    // Check mandatory acknowledgement checkbox
    const ackCheckbox = renderer!.root
      .findByProps({ 'data-testid': 'usage-maintenance-delete-confirmation' })
      .findByType('input');
    await act(async () => {
      ackCheckbox.props.onChange({ target: { checked: true } });
    });

    await act(async () => {
      await renderer!.root
        .findByProps({ 'data-testid': 'usage-maintenance-confirm-delete-btn' })
        .props.onClick();
      await flushPromises();
    });
    expect(deleteSpy).toHaveBeenCalledWith('https://manager.test', 'admin-secret', 'run-1', true);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'usage-post-delete-notice' })
    ).toBeDefined();
  });

  it('supports search, status_counts, cursor pagination, cancel confirmation, transfer sessions, and diagnostics coverage/lock views', async () => {
    await i18n.changeLanguage('zh-CN');
    const previewedRun = buildRun({
      id: 'aaaa1111000000000000000000000001',
      status: 'previewed',
      archived_event_count: 0,
    });
    const completedRun = buildRun({
      id: 'bbbb2222000000000000000000000002',
      status: 'completed',
      deleted_event_count: 200,
    });

    vi.spyOn(usageServiceApi, 'getMaintenanceStatus').mockResolvedValue(
      buildMaintenanceStatus({
        active_run: previewedRun,
        active_lock: {
          run_id: previewedRun.id,
          operation: 'archive',
          acquired_at_ms: Date.now() - 5000,
          updated_at_ms: Date.now() - 1000,
        },
      })
    );
    const listSpy = vi.spyOn(usageServiceApi, 'listArchives').mockResolvedValue({
      runs: [previewedRun, completedRun],
      total: 3,
      status_counts: { previewed: 1, completed: 2 },
      next_cursor: 'cursor-page-2',
    });
    vi.spyOn(usageServiceApi, 'getStatus').mockResolvedValue({ service: 'usage' });
    const cancelSpy = vi.spyOn(usageServiceApi, 'cancelArchive').mockResolvedValue({
      run: { ...previewedRun, status: 'cancelled' },
      segments: [],
    });
    const listSessionsSpy = vi
      .spyOn(usageServiceApi, 'listUsageImportSessions')
      .mockResolvedValue({
        sessions: [
          {
            id: 'import-sess-1',
            filename: 'usage-2026.jsonl',
            status: 'completed',
            size_bytes: 2048,
            received_bytes: 2048,
            chunk_size_bytes: 1024,
            created_at_ms: Date.now() - 60_000,
            updated_at_ms: Date.now() - 10_000,
            expires_at_ms: Date.now() + 86_400_000,
            result: { added: 10, skipped: 2, total: 12, failed: 0 },
          },
        ],
        total: 1,
        active_sessions: 0,
        max_sessions: 4,
        chunk_size_bytes: 4 * 1024 * 1024,
        disk_quota_bytes: 512 * 1024 * 1024,
        ttl_seconds: 86_400,
      });

    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/usage-maintenance']}>
          <UsageMaintenancePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    // Search filters visible rows locally
    const searchInput = renderer!.root.findByProps({
      'data-testid': 'usage-maintenance-search-input',
    });
    await act(async () => {
      searchInput.props.onChange({ target: { value: 'bbbb2222' } });
    });
    expect(
      renderer!.root.findAllByProps({
        'data-testid': `usage-maintenance-run-row-${previewedRun.id}`,
      })
    ).toHaveLength(0);
    expect(
      renderer!.root.findByProps({
        'data-testid': `usage-maintenance-run-row-${completedRun.id}`,
      })
    ).toBeDefined();

    await act(async () => {
      searchInput.props.onChange({ target: { value: '' } });
    });

    // Cancel confirmation modal on previewed run
    const previewRow = renderer!.root.findByProps({
      'data-testid': `usage-maintenance-run-row-${previewedRun.id}`,
    });
    const cancelBtn = previewRow
      .findAllByType('button')
      .find((btn) => btn.findAll((node) => node.children?.includes(zhCNLocale.common.cancel)).length > 0)!;
    await act(async () => {
      cancelBtn.props.onClick();
    });
    await act(async () => {
      await renderer!.root
        .findByProps({ 'data-testid': 'usage-maintenance-confirm-cancel-btn' })
        .props.onClick();
      await flushPromises();
    });
    expect(cancelSpy).toHaveBeenCalledWith('https://manager.test', 'admin-secret', previewedRun.id);

    // Floating progress pill shown for active run when drawer is closed
    expect(
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-floating-progress' })
    ).toBeDefined();

    // Next cursor page
    const nextBtn = renderer!.root
      .findAllByType('button')
      .find((btn) =>
        btn.findAll((node) => node.children?.includes(zhCNLocale.usage_maintenance.pagination_next))
          .length > 0
      )!;
    await act(async () => {
      nextBtn.props.onClick();
      await flushPromises();
    });
    expect(listSpy).toHaveBeenLastCalledWith('https://manager.test', 'admin-secret', {
      limit: 20,
      status: undefined,
      mode: undefined,
      cursor: 'cursor-page-2',
    });

    // Transfer tab: loads import sessions & renders localized export subtitle
    await act(async () => {
      renderer!.root.findByProps({ id: 'usage-maintenance-tabs-transfer' }).props.onClick();
      await flushPromises();
    });
    expect(listSessionsSpy).toHaveBeenCalled();
    expect(
      renderer!.root.findByProps({ 'data-testid': 'usage-import-session-row-import-sess-1' })
    ).toBeDefined();
    const transferText = extractText(
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-transfer-tab' })
    );
    expect(transferText).toContain(zhCNLocale.usage_maintenance.transfer_export_note);
    expect(transferText).not.toContain('Download a portable JSON snapshot');

    // Diagnostics tab: renders lock card + open active run button
    await act(async () => {
      renderer!.root.findByProps({ id: 'usage-maintenance-tabs-diagnostics' }).props.onClick();
    });
    expect(
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-lock-card' })
    ).toBeDefined();
    expect(
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-open-active-run-btn' })
    ).toBeDefined();
    const diagText = extractText(
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-diagnostics-tab' })
    );
    expect(diagText).toContain(zhCNLocale.usage_maintenance.online_range_title);
    expect(diagText).toContain(zhCNLocale.usage_maintenance.advanced_retention_title);
    expect(diagText).toContain(
      'docker compose stop cpamp && docker compose run --rm --no-deps --user 10002:10002 --entrypoint /usr/local/bin/cpamp cpamp compact-usage --db-path /data/usage.sqlite && docker compose start cpamp'
    );
    expect(diagText).toContain(zhCNLocale.usage_maintenance.advanced_note_docker_compose);
    expect(diagText).toContain(zhCNLocale.usage_maintenance.advanced_step_backup_desc);

    await act(async () => {
      renderer!.root
        .findByProps({ id: 'usage-maintenance-compact-tabs-docker-run' })
        .props.onClick();
    });
    const dockerRunDiagText = extractText(
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-compact-card' })
    );
    expect(dockerRunDiagText).toContain('CONTAINER_NAME=cpamp');
    expect(dockerRunDiagText).toContain('DATA_MOUNT=REPLACE_WITH_DATA_VOLUME_OR_DIR');
    expect(dockerRunDiagText).toContain('IMAGE=REPLACE_WITH_PINNED_V2_IMAGE');
    expect(dockerRunDiagText).toContain(
      'docker stop "$CONTAINER_NAME" && docker run --rm --user 10002:10002 --entrypoint /usr/local/bin/cpamp -v "$DATA_MOUNT:/data" "$IMAGE" compact-usage --db-path /data/usage.sqlite && docker start "$CONTAINER_NAME"'
    );
    expect(dockerRunDiagText).not.toContain('cpamp-data:/data');
    expect(dockerRunDiagText).not.toContain('seakee/cpamp:latest');
    const dockerRunCommand = extractText(
      renderer!.root
        .findByProps({ 'data-testid': 'usage-maintenance-compact-card' })
        .findByType('pre')
    );
    expect(dockerRunCommand).not.toContain('<');
    expect(dockerRunCommand).not.toContain('>');
    expect(dockerRunDiagText).toContain(zhCNLocale.usage_maintenance.advanced_note_docker_run);
    for (const locale of [enLocale, zhCNLocale, zhTWLocale, ruLocale]) {
      expect(locale.usage_maintenance.advanced_note_docker_compose).toContain('-f');
      expect(locale.usage_maintenance.advanced_note_docker_compose).toContain('--project-name');
      expect(locale.usage_maintenance.advanced_note_docker_compose).toContain('--env-file');
      expect(locale.usage_maintenance.advanced_note_docker_compose).toContain('--entrypoint');
      expect(locale.usage_maintenance.advanced_note_docker_run).toContain('DATA_MOUNT');
      expect(locale.usage_maintenance.advanced_note_docker_run).toContain('IMAGE');
      expect(locale.usage_maintenance.advanced_note_docker_run).toContain('--entrypoint');
      expect(locale.usage_maintenance.advanced_step_backup_desc).toContain('usage.sqlite.manager.lock');
      expect(locale.usage_maintenance.advanced_step_backup_desc).toContain('/data/runtime-secret/');
      expect(locale.usage_maintenance.advanced_step_backup_desc).toContain('/runtime');
      expect(locale.usage_maintenance.advanced_backup_set).not.toMatch(/complete set|完整文件集合|完整檔案集合|полного набора/i);
    }
  });

  it('renders >50MB reclaim banner, phase-specific resume label, and filtered pagination total', async () => {
    await i18n.changeLanguage('zh-CN');
    const verifyFailedRun = buildRun({
      id: 'cccc3333000000000000000000000003',
      status: 'failed',
      resume_status: 'verifying',
      has_error: true,
    });
    vi.spyOn(usageServiceApi, 'getMaintenanceStatus').mockResolvedValue(
      buildMaintenanceStatus({
        storage: {
          page_size: 4096,
          page_count: 30000,
          freelist_count: 15000,
          reclaimable_bytes: 60 * 1024 * 1024,
          database_bytes: 120 * 1024 * 1024,
          wal_bytes: 0,
          shm_bytes: 0,
          total_bytes: 120 * 1024 * 1024,
        },
      })
    );
    vi.spyOn(usageServiceApi, 'listArchives')
      .mockResolvedValueOnce({
        runs: [verifyFailedRun],
        total: 1,
        status_counts: { failed: 1, completed: 4 },
      })
      .mockResolvedValue({
        runs: [verifyFailedRun],
        total: 1,
        status_counts: { failed: 1, completed: 4 },
      });
    vi.spyOn(usageServiceApi, 'getStatus').mockResolvedValue({ service: 'usage' });

    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/usage-maintenance']}>
          <UsageMaintenancePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    expect(
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-reclaim-banner' })
    ).toBeDefined();

    const rowText = extractText(
      renderer!.root.findByProps({
        'data-testid': `usage-maintenance-run-row-${verifyFailedRun.id}`,
      })
    );
    expect(rowText).toContain(zhCNLocale.usage_maintenance.action_resume_verify);

    // Select status filter "failed" -> pagination info should show 1-1 / 1 (not 5)
    const statusSelect = renderer!.root
      .findAllByType(Select)
      .find((node) => node.props.ariaLabel === zhCNLocale.usage_maintenance.status_title)!;
    await act(async () => {
      statusSelect.props.onChange('failed');
      await flushPromises();
    });
    const cardText = extractText(
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-runs-card' })
    );
    expect(cardText).toContain('1-1 / 1');
  });

  it('maps real Axios usage_archive_* HTTP errors via usage_service_errors', async () => {
    vi.spyOn(usageServiceApi, 'getMaintenanceStatus').mockResolvedValue(buildMaintenanceStatus());
    vi.spyOn(usageServiceApi, 'listArchives').mockResolvedValue({
      runs: [buildRun({ id: 'run-err', status: 'archived' })],
      total: 1,
    });
    vi.spyOn(usageServiceApi, 'getStatus').mockResolvedValue({ service: 'usage' });

    const makeArchiveAxiosError = (status: number, code: string) =>
      new AxiosError(
        `Request failed with status code ${status}`,
        'ERR_BAD_REQUEST',
        undefined,
        undefined,
        {
          status,
          data: { code, error: `backend ${code}` },
        } as AxiosResponse
      );

    const noEventsErr = makeArchiveAxiosError(422, 'usage_archive_no_events');
    const notFoundErr = makeArchiveAxiosError(404, 'usage_archive_not_found');
    expect(getUsageServiceErrorCode(noEventsErr)).toBe('usage_archive_no_events');
    expect(getUsageServiceErrorCode(notFoundErr)).toBe('usage_archive_not_found');

    const postSpy = vi
      .spyOn(axios, 'post')
      .mockRejectedValueOnce(noEventsErr)
      .mockRejectedValueOnce(notFoundErr);

    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/usage-maintenance']}>
          <UsageMaintenancePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    await act(async () => {
      renderer!.root
        .findByProps({ 'data-testid': 'usage-maintenance-open-create-btn' })
        .props.onClick();
      await flushPromises();
    });
    let notifications = useNotificationStore.getState().notifications;
    expect(notifications[notifications.length - 1]?.message).toBe(
      enLocale.usage_service_errors.usage_archive_no_events
    );

    const row = renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-run-row-run-err' });
    const verifyBtn = row
      .findAllByType('button')
      .find(
        (btn) =>
          btn.findAll((node) => node.children?.includes(enLocale.usage_maintenance.guided_step_verify))
            .length > 0
      )!;
    await act(async () => {
      await verifyBtn.props.onClick();
    });
    notifications = useNotificationStore.getState().notifications;
    expect(notifications[notifications.length - 1]?.message).toBe(
      enLocale.usage_service_errors.usage_archive_not_found
    );
    expect(postSpy).toHaveBeenCalledTimes(2);
  });

  it('restores persisted archive filters and page size, persists changes, and omits search/cursor state', async () => {
    memoryStorage.set(
      USAGE_MAINTENANCE_UI_STATE_STORAGE_KEY,
      JSON.stringify({ pageSize: 50, statusFilter: 'failed', sourceFilter: 'manual' })
    );
    const failedRun = buildRun({ id: 'run-persist', status: 'failed', has_error: true });
    vi.spyOn(usageServiceApi, 'getMaintenanceStatus').mockResolvedValue(buildMaintenanceStatus());
    const listSpy = vi.spyOn(usageServiceApi, 'listArchives').mockResolvedValue({
      runs: [failedRun],
      total: 1,
      status_counts: { failed: 1 },
      next_cursor: 'cursor-page-2',
    });
    vi.spyOn(usageServiceApi, 'getStatus').mockResolvedValue({ service: 'usage' });

    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/usage-maintenance']}>
          <UsageMaintenancePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    expect(listSpy).toHaveBeenCalledWith('https://manager.test', 'admin-secret', {
      limit: 50,
      status: 'failed',
      mode: 'manual',
    });
    const restoredPageSizeSelect = renderer!.root
      .findAllByType(Select)
      .find((node) => node.props.ariaLabel === enLocale.monitoring.page_size_label)!;
    expect(restoredPageSizeSelect.props.value).toBe('50');

    // Local search text and cursor pagination are intentionally not persisted.
    const searchInput = renderer!.root.findByProps({
      'data-testid': 'usage-maintenance-search-input',
    });
    await act(async () => {
      searchInput.props.onChange({ target: { value: 'run-persist' } });
    });
    const nextBtn = renderer!.root
      .findAllByType('button')
      .find(
        (btn) =>
          btn.findAll((node) => node.children?.includes(enLocale.usage_maintenance.pagination_next))
            .length > 0
      )!;
    await act(async () => {
      nextBtn.props.onClick();
      await flushPromises();
    });
    expect(listSpy).toHaveBeenLastCalledWith('https://manager.test', 'admin-secret', {
      limit: 50,
      status: 'failed',
      mode: 'manual',
      cursor: 'cursor-page-2',
    });
    expect(
      JSON.parse(memoryStorage.get(USAGE_MAINTENANCE_UI_STATE_STORAGE_KEY)!)
    ).toEqual({ pageSize: 50, statusFilter: 'failed', sourceFilter: 'manual' });

    const statusSelect = renderer!.root
      .findAllByType(Select)
      .find((node) => node.props.ariaLabel === enLocale.usage_maintenance.status_title)!;
    await act(async () => {
      statusSelect.props.onChange('completed');
      await flushPromises();
    });
    await act(async () => {
      renderer!.root
        .findByProps({ id: 'usage-maintenance-source-tabs-retention' })
        .props.onClick();
      await flushPromises();
    });
    const pageSizeSelect = renderer!.root
      .findAllByType(Select)
      .find((node) => node.props.ariaLabel === enLocale.monitoring.page_size_label)!;
    await act(async () => {
      pageSizeSelect.props.onChange('10');
      await flushPromises();
    });

    expect(
      JSON.parse(memoryStorage.get(USAGE_MAINTENANCE_UI_STATE_STORAGE_KEY)!)
    ).toEqual({ pageSize: 10, statusFilter: 'completed', sourceFilter: 'retention' });
    expect(listSpy).toHaveBeenLastCalledWith('https://manager.test', 'admin-secret', {
      limit: 10,
      status: 'completed',
      mode: 'retention',
    });
  });

  it('clears the selected run query when switching away from the archives tab', async () => {
    const run = buildRun({ id: 'run-query', status: 'archived' });
    vi.spyOn(usageServiceApi, 'getMaintenanceStatus').mockResolvedValue(buildMaintenanceStatus());
    vi.spyOn(usageServiceApi, 'listArchives').mockResolvedValue({
      runs: [run],
      total: 1,
      status_counts: { archived: 1 },
    });
    vi.spyOn(usageServiceApi, 'getStatus').mockResolvedValue({ service: 'usage' });
    vi.spyOn(usageServiceApi, 'getArchiveStatus').mockResolvedValue({
      run,
      segments: [],
    });

    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/usage-maintenance?run=run-query']}>
          <UsageMaintenancePage />
          <LocationSearchProbe />
        </MemoryRouter>
      );
      await flushPromises();
    });

    expect(
      extractText(renderer!.root.findByProps({ 'data-testid': 'location-search' }))
    ).toBe('?run=run-query');
    expect(
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-detail-drawer' })
    ).toBeDefined();

    await act(async () => {
      renderer!.root.findByProps({ id: 'usage-maintenance-tabs-transfer' }).props.onClick();
      await flushPromises();
    });
    expect(
      extractText(renderer!.root.findByProps({ 'data-testid': 'location-search' }))
    ).toBe('?tab=transfer');
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'usage-maintenance-detail-drawer' })
    ).toHaveLength(0);

    await act(async () => {
      renderer!.root.findByProps({ id: 'usage-maintenance-tabs-archives' }).props.onClick();
      await flushPromises();
    });
    expect(
      extractText(renderer!.root.findByProps({ 'data-testid': 'location-search' }))
    ).toBe('');
  });

  it('ignores an in-flight response for query A after switching to fresh-cached query B', async () => {
    clearSwrCache();
    const runB = buildRun({ id: 'run-fresh-b0000000000000000000001', status: 'archived' });
    const runA = buildRun({ id: 'run-stale-a0000000000000000000002', status: 'failed', has_error: true });
    let resolveListA!: (value: {
      runs: UsageArchiveRunSummary[];
      total: number;
      status_counts?: Record<string, number>;
    }) => void;
    const pendingListA = new Promise<{
      runs: UsageArchiveRunSummary[];
      total: number;
      status_counts?: Record<string, number>;
    }>((resolve) => {
      resolveListA = resolve;
    });

    vi.spyOn(usageServiceApi, 'getMaintenanceStatus').mockResolvedValue(buildMaintenanceStatus());
    vi.spyOn(usageServiceApi, 'getStatus').mockResolvedValue({ service: 'usage' });
    const listSpy = vi.spyOn(usageServiceApi, 'listArchives').mockImplementation(async (_base, _key, params) => {
      if (params?.status === 'failed') {
        return pendingListA;
      }
      return {
        runs: [runB],
        total: 1,
        status_counts: { archived: 1 },
      };
    });

    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/usage-maintenance']}>
          <UsageMaintenancePage />
        </MemoryRouter>
      );
      await flushPromises();
    });
    expect(JSON.stringify(renderer!.toJSON())).toContain(runB.id.slice(0, 8));

    const statusSelect = () =>
      renderer!.root
        .findAllByType(Select)
        .find((node) => node.props.ariaLabel === enLocale.usage_maintenance.status_title)!;

    await act(async () => {
      statusSelect().props.onChange('failed');
      await Promise.resolve();
    });
    expect(listSpy).toHaveBeenLastCalledWith(
      'https://manager.test',
      'admin-secret',
      expect.objectContaining({ status: 'failed' })
    );

    await act(async () => {
      statusSelect().props.onChange('all');
      await flushPromises();
    });
    expect(JSON.stringify(renderer!.toJSON())).toContain(runB.id.slice(0, 8));

    await act(async () => {
      resolveListA({
        runs: [runA],
        total: 1,
        status_counts: { failed: 1 },
      });
      await flushPromises();
    });
    const rendered = JSON.stringify(renderer!.toJSON());
    expect(rendered).toContain(runB.id.slice(0, 8));
    expect(rendered).not.toContain(runA.id.slice(0, 8));

    clearSwrCache();
  });

  const buildHistoryItem = (
    id: string,
    state: string,
    revision = 1
  ) => ({
    id,
    provider: 'codex',
    account: 'al***@example.com',
    oldIndex: 'old***1',
    newIndex: 'new***2',
    state,
    reason: state === 'needs_review' ? 'ambiguous_generations' : 'stable_account_match',
    oldCalls: 4,
    newCalls: 9,
    oldTokens: 400,
    newTokens: 900,
    oldFirstMs: 1_700_000_000_000,
    oldLastMs: 1_700_000_100_000,
    newFirstMs: 1_700_000_200_000,
    newLastMs: 1_700_000_300_000,
    revision,
  });

  it('deep-links ?tab=account-links in exact tab order, shows only refresh/rescan, skips archive reads, and rescans', async () => {
    useAuthStore.setState({ connectionStatus: 'connected' });
    const maintSpy = vi.spyOn(usageServiceApi, 'getMaintenanceStatus');
    const listSpy = vi.spyOn(usageServiceApi, 'listArchives');
    const statusSpy = vi.spyOn(usageServiceApi, 'getStatus');
    const historySpy = vi
      .spyOn(usageServiceApi, 'getCredentialHistory')
      .mockResolvedValue({
        state: 'complete',
        revision: 3,
        items: [
          buildHistoryItem('h-review-1', 'needs_review', 1),
          buildHistoryItem('h-review-2', 'needs_review', 1),
          buildHistoryItem('h-blocked-1', 'blocked', 1),
          buildHistoryItem('h-linked-1', 'auto_linked', 1),
        ],
      });
    const rescanSpy = vi
      .spyOn(usageServiceApi, 'rescanCredentialHistory')
      .mockResolvedValue({ ok: true });

    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/usage-maintenance?tab=account-links']}>
          <UsageMaintenancePage />
          <LocationSearchProbe />
        </MemoryRouter>
      );
      await flushPromises();
    });

    const tabIds = renderer!.root
      .findAllByProps({ role: 'tab' })
      .map((node) => node.props.id);
    expect(tabIds).toEqual([
      'usage-maintenance-tabs-archives',
      'usage-maintenance-tabs-transfer',
      'usage-maintenance-tabs-account-links',
      'usage-maintenance-tabs-diagnostics',
    ]);
    expect(
      extractText(renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-account-links-badge' }))
    ).toBe('2');
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'usage-maintenance-open-create-btn' })
    ).toHaveLength(0);
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'usage-maintenance-search-input' })
    ).toHaveLength(0);
    expect(maintSpy).not.toHaveBeenCalled();
    expect(listSpy).not.toHaveBeenCalled();
    expect(statusSpy).not.toHaveBeenCalled();
    expect(historySpy).toHaveBeenCalledTimes(1);
    expect(historySpy).toHaveBeenCalledWith(
      'https://manager.test',
      'admin-secret',
      expect.any(AbortSignal)
    );

    await act(async () => {
      await renderer!.root
        .findByProps({ 'data-testid': 'usage-maintenance-account-links-rescan-btn' })
        .props.onClick();
      await flushPromises();
    });
    expect(rescanSpy).toHaveBeenCalledWith(
      'https://manager.test',
      'admin-secret',
      expect.any(AbortSignal)
    );
    expect(historySpy).toHaveBeenCalledTimes(2);
  });

  it('shows pending count on non-account-links tabs, refreshes on tab switch, and isolates header/page refresh', async () => {
    useAuthStore.setState({ connectionStatus: 'connected' });
    const maintSpy = vi
      .spyOn(usageServiceApi, 'getMaintenanceStatus')
      .mockResolvedValue(buildMaintenanceStatus());
    const listSpy = vi
      .spyOn(usageServiceApi, 'listArchives')
      .mockResolvedValue({ runs: [], total: 0, status_counts: {} });
    vi.spyOn(usageServiceApi, 'getStatus').mockResolvedValue({ service: 'usage' });
    const historySpy = vi
      .spyOn(usageServiceApi, 'getCredentialHistory')
      .mockResolvedValueOnce({
        state: 'complete',
        revision: 1,
        items: [
          buildHistoryItem('h-review-1', 'needs_review', 1),
          buildHistoryItem('h-blocked-1', 'blocked', 1),
        ],
      })
      .mockResolvedValue({
        state: 'complete',
        revision: 2,
        items: [buildHistoryItem('h-linked-1', 'auto_linked', 2)],
      });

    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/usage-maintenance']}>
          <UsageMaintenancePage />
          <LocationSearchProbe />
        </MemoryRouter>
      );
      await flushPromises();
    });

    expect(
      extractText(renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-account-links-badge' }))
    ).toBe('1');
    expect(maintSpy).toHaveBeenCalledTimes(1);
    expect(listSpy).toHaveBeenCalledTimes(1);
    expect(historySpy).toHaveBeenCalledTimes(1);

    await act(async () => {
      renderer!.root.findByProps({ id: 'usage-maintenance-tabs-account-links' }).props.onClick();
      await flushPromises();
    });

    expect(
      extractText(renderer!.root.findByProps({ 'data-testid': 'location-search' }))
    ).toBe('?tab=account-links');
    expect(historySpy).toHaveBeenCalledTimes(2);
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'usage-maintenance-account-links-badge' })
    ).toHaveLength(0);

    await act(async () => {
      await triggerHeaderRefresh();
      await flushPromises();
    });
    expect(historySpy).toHaveBeenCalledTimes(3);
    expect(maintSpy).toHaveBeenCalledTimes(1);
    expect(listSpy).toHaveBeenCalledTimes(1);

    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-refresh-btn' }).props.onClick();
      await flushPromises();
    });
    expect(historySpy).toHaveBeenCalledTimes(4);
    expect(maintSpy).toHaveBeenCalledTimes(1);
    expect(listSpy).toHaveBeenCalledTimes(1);
    clearSwrCache();
  });

  it('defers a late archive refresh until returning from account links, even with a fresh cache', async () => {
    clearSwrCache();
    const maintenance = vi.spyOn(usageServiceApi, 'getMaintenanceStatus').mockResolvedValue(buildMaintenanceStatus());
    const list = vi.spyOn(usageServiceApi, 'listArchives').mockResolvedValue({ runs: [], total: 0 });
    const status = vi.spyOn(usageServiceApi, 'getStatus').mockResolvedValue({ service: 'usage' });
    let finish!: (status: UsageServiceStatus) => void;
    const refresh = vi.fn(() => new Promise<UsageServiceStatus>((resolve) => { finish = resolve; }));
    try {
      await act(async () => {
        renderer = create(
          <DatabaseMaintenanceContext.Provider value={{ status: null, error: '', loading: false, refresh }}>
            <MemoryRouter initialEntries={['/usage-maintenance']}><UsageMaintenancePage /></MemoryRouter>
          </DatabaseMaintenanceContext.Provider>
        );
        await flushPromises();
      });
      await act(async () => {
        renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-refresh-btn' }).props.onClick();
        renderer!.root.findByProps({ id: 'usage-maintenance-tabs-account-links' }).props.onClick();
        finish({ service: 'usage' });
        await flushPromises();
      });
      expect(refresh).toHaveBeenCalledTimes(1);
      for (const read of [maintenance, list, status]) expect(read).toHaveBeenCalledTimes(1);

      await act(async () => {
        renderer!.root.findByProps({ id: 'usage-maintenance-tabs-archives' }).props.onClick();
        await flushPromises();
      });
      for (const read of [maintenance, list, status]) expect(read).toHaveBeenCalledTimes(2);
    } finally {
      clearSwrCache();
    }
  });

  it('keeps account-links usable when archive endpoints return 404 or 500', async () => {
    clearSwrCache();
    useAuthStore.setState({ connectionStatus: 'connected' });
    const err404 = new AxiosError(
      'Not Found',
      'ERR_BAD_REQUEST',
      undefined,
      undefined,
      { status: 404, data: {} } as AxiosResponse
    );
    const maintSpy = vi.spyOn(usageServiceApi, 'getMaintenanceStatus').mockRejectedValueOnce(err404);
    vi.spyOn(usageServiceApi, 'listArchives').mockResolvedValue({ runs: [], total: 0 });
    vi.spyOn(usageServiceApi, 'getStatus').mockResolvedValue({ service: 'usage' });
    const historySpy = vi.spyOn(usageServiceApi, 'getCredentialHistory').mockResolvedValue({
      state: 'complete',
      revision: 1,
      items: [buildHistoryItem('h-review-1', 'needs_review', 1)],
    });
    const rescanSpy = vi
      .spyOn(usageServiceApi, 'rescanCredentialHistory')
      .mockResolvedValue({ ok: true });

    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/usage-maintenance']}>
          <UsageMaintenancePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    expect(
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-api-unsupported' })
    ).toBeDefined();
    expect(
      extractText(renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-account-links-badge' }))
    ).toBe('1');

    await act(async () => {
      renderer!.root.findByProps({ id: 'usage-maintenance-tabs-account-links' }).props.onClick();
      await flushPromises();
    });
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'usage-maintenance-api-unsupported' })
    ).toHaveLength(0);
    await act(async () => {
      await renderer!.root
        .findByProps({ 'data-testid': 'usage-maintenance-account-links-rescan-btn' })
        .props.onClick();
      await flushPromises();
    });
    expect(rescanSpy).toHaveBeenCalledTimes(1);

    await act(async () => {
      renderer?.unmount();
    });
    renderer = undefined;
    clearSwrCache();

    const err500 = new AxiosError(
      'Internal Server Error',
      'ERR_BAD_RESPONSE',
      undefined,
      undefined,
      { status: 500, data: { code: 'request_failed' } } as AxiosResponse
    );
    maintSpy.mockReset();
    maintSpy.mockRejectedValue(err500);
    historySpy.mockClear();
    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/usage-maintenance']}>
          <UsageMaintenancePage />
        </MemoryRouter>
      );
      await flushPromises();
    });
    expect(extractText(renderer!.toJSON())).toContain(
      enLocale.usage_maintenance.error_server_internal
    );
    await act(async () => {
      renderer!.root.findByProps({ id: 'usage-maintenance-tabs-account-links' }).props.onClick();
      await flushPromises();
    });
    expect(extractText(renderer!.toJSON())).not.toContain(
      enLocale.usage_maintenance.error_server_internal
    );
    expect(
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-account-links-rescan-btn' })
        .props.disabled
    ).toBe(false);
    const maintCallsBeforeRefresh = maintSpy.mock.calls.length;
    const historyCallsBeforeRefresh = historySpy.mock.calls.length;
    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-refresh-btn' }).props.onClick();
      await flushPromises();
    });
    expect(historySpy).toHaveBeenCalledTimes(historyCallsBeforeRefresh + 1);
    expect(maintSpy).toHaveBeenCalledTimes(maintCallsBeforeRefresh);
    clearSwrCache();
  });

  it('respects disconnected auth, inactive route, and stops polling when idle/complete', async () => {
    const historySpy = vi
      .spyOn(usageServiceApi, 'getCredentialHistory')
      .mockResolvedValue({ state: 'complete', revision: 1, items: [] });

    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/usage-maintenance?tab=account-links']}>
          <UsageMaintenancePage />
        </MemoryRouter>
      );
      await flushPromises();
    });
    expect(historySpy).not.toHaveBeenCalled();
    expect(
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-refresh-btn' }).props.disabled
    ).toBe(true);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-account-links-rescan-btn' })
        .props.disabled
    ).toBe(true);
    expect(renderer!.root.findByType(CredentialHistoryPanel).props.unavailable).toBe(true);

    await act(async () => {
      renderer?.unmount();
    });
    renderer = undefined;

    useAuthStore.setState({ connectionStatus: 'connected' });
    await act(async () => {
      renderer = create(
        <RouteActivityContext.Provider value={false}>
          <MemoryRouter initialEntries={['/usage-maintenance?tab=account-links']}>
            <UsageMaintenancePage />
          </MemoryRouter>
        </RouteActivityContext.Provider>
      );
      await flushPromises();
    });
    expect(historySpy).not.toHaveBeenCalled();

    await act(async () => {
      renderer?.unmount();
    });
    renderer = undefined;

    vi.useFakeTimers();
    try {
      await act(async () => {
        renderer = create(
          <MemoryRouter initialEntries={['/usage-maintenance?tab=account-links']}>
            <UsageMaintenancePage />
          </MemoryRouter>
        );
        await flushPromises();
      });
      expect(historySpy).toHaveBeenCalledTimes(1);
      expect(
        renderer!.root.findAllByProps({ 'data-testid': 'usage-maintenance-account-links-badge' })
      ).toHaveLength(0);
      await act(async () => {
        vi.advanceTimersByTime(60_000);
        await flushPromises();
      });
      expect(historySpy).toHaveBeenCalledTimes(1);
    } finally {
      vi.useRealTimers();
    }
  });

  it('closes owned account-links confirmation and blocks stale callbacks after tab switch away/back while keeping fresh confirmations working', async () => {
    clearSwrCache();
    useAuthStore.setState({ connectionStatus: 'connected' });
    vi.spyOn(usageServiceApi, 'getMaintenanceStatus').mockResolvedValue(buildMaintenanceStatus());
    vi.spyOn(usageServiceApi, 'listArchives').mockResolvedValue({
      runs: [],
      total: 0,
      status_counts: {},
    });
    vi.spyOn(usageServiceApi, 'getStatus').mockResolvedValue({ service: 'usage' });
    vi.spyOn(usageServiceApi, 'getCredentialHistory').mockResolvedValue({
      state: 'complete',
      revision: 2,
      items: [buildHistoryItem('h-review-1', 'needs_review', 2)],
    });
    const confirmSpy = vi
      .spyOn(usageServiceApi, 'confirmCredentialHistory')
      .mockResolvedValue({ ok: true });
    const revokeSpy = vi
      .spyOn(usageServiceApi, 'revokeCredentialHistory')
      .mockResolvedValue({ ok: true });

    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/usage-maintenance?tab=account-links']}>
          <UsageMaintenancePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    await act(async () => {
      renderer!.root
        .findByProps({ 'data-testid': 'credential-history-confirm-h-review-1' })
        .props.onClick();
    });
    const opened = useNotificationStore.getState().confirmation;
    expect(opened.isOpen).toBe(true);
    const staleConfirm = opened.options?.onConfirm;
    expect(staleConfirm).toBeTypeOf('function');

    // Switching away closes our confirmation and invalidates the captured callback.
    await act(async () => {
      renderer!.root.findByProps({ id: 'usage-maintenance-tabs-archives' }).props.onClick();
      await flushPromises();
    });
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(false);
    expect(useNotificationStore.getState().confirmation.options).toBeNull();

    await act(async () => {
      await staleConfirm?.();
      await flushPromises();
    });
    expect(confirmSpy).not.toHaveBeenCalled();
    expect(revokeSpy).not.toHaveBeenCalled();

    // Switching back to account-links must NOT re-arm the stale callback.
    await act(async () => {
      renderer!.root.findByProps({ id: 'usage-maintenance-tabs-account-links' }).props.onClick();
      await flushPromises();
    });
    await act(async () => {
      await staleConfirm?.();
      await flushPromises();
    });
    expect(confirmSpy).not.toHaveBeenCalled();

    // Opening a fresh confirmation on the active tab still submits once.
    await act(async () => {
      renderer!.root
        .findByProps({ 'data-testid': 'credential-history-confirm-h-review-1' })
        .props.onClick();
    });
    const freshConfirm = useNotificationStore.getState().confirmation.options?.onConfirm;
    expect(freshConfirm).toBeTypeOf('function');
    await act(async () => {
      await freshConfirm?.();
      await flushPromises();
    });
    expect(confirmSpy).toHaveBeenCalledTimes(1);
    expect(confirmSpy).toHaveBeenCalledWith(
      'https://manager.test',
      { id: 'h-review-1', revision: 2 },
      'admin-secret',
      expect.any(AbortSignal)
    );
    clearSwrCache();
  });

  it('closes owned confirmation and keeps POST at 0 across route deactivation, management connection/key changes, and unmount', async () => {
    useAuthStore.setState({ connectionStatus: 'connected' });
    vi.spyOn(usageServiceApi, 'getCredentialHistory').mockResolvedValue({
      state: 'complete',
      revision: 2,
      items: [buildHistoryItem('h-review-1', 'needs_review', 2)],
    });
    const confirmSpy = vi
      .spyOn(usageServiceApi, 'confirmCredentialHistory')
      .mockResolvedValue({ ok: true });
    const revokeSpy = vi
      .spyOn(usageServiceApi, 'revokeCredentialHistory')
      .mockResolvedValue({ ok: true });
    const rescanSpy = vi
      .spyOn(usageServiceApi, 'rescanCredentialHistory')
      .mockResolvedValue({ ok: true });

    const renderTree = (active: boolean) => (
      <RouteActivityContext.Provider value={active}>
        <MemoryRouter initialEntries={['/usage-maintenance?tab=account-links']}>
          <UsageMaintenancePage />
        </MemoryRouter>
      </RouteActivityContext.Provider>
    );

    await act(async () => {
      renderer = create(renderTree(true));
      await flushPromises();
    });

    const openConfirmAndCapture = async () => {
      await act(async () => {
        renderer!.root
          .findByProps({ 'data-testid': 'credential-history-confirm-h-review-1' })
          .props.onClick();
      });
      const { confirmation } = useNotificationStore.getState();
      expect(confirmation.isOpen).toBe(true);
      expect(confirmation.options?.onConfirm).toBeTypeOf('function');
      return confirmation.options!.onConfirm;
    };

    // 1) Route deactivation and reactivation
    const staleAfterDeactivate = await openConfirmAndCapture();
    await act(async () => {
      renderer!.update(renderTree(false));
      await flushPromises();
    });
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(false);
    await act(async () => {
      await staleAfterDeactivate();
      await flushPromises();
    });
    await act(async () => {
      renderer!.update(renderTree(true));
      await flushPromises();
    });
    await act(async () => {
      await staleAfterDeactivate();
      await flushPromises();
    });
    expect(confirmSpy).not.toHaveBeenCalled();

    // 2) Management key rotation (and reverting back to the original key)
    const staleAfterKeyChange = await openConfirmAndCapture();
    await act(async () => {
      useAuthStore.setState({ managementKey: 'admin-secret-rotated' });
      await flushPromises();
    });
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(false);
    await act(async () => {
      await staleAfterKeyChange();
      await flushPromises();
    });
    await act(async () => {
      useAuthStore.setState({ managementKey: 'admin-secret' });
      await flushPromises();
    });
    await act(async () => {
      await staleAfterKeyChange();
      await flushPromises();
    });
    expect(confirmSpy).not.toHaveBeenCalled();

    // 3) Management connection endpoint change (remounts content)
    const staleAfterApiBaseChange = await openConfirmAndCapture();
    await act(async () => {
      useAuthStore.setState({ apiBase: 'https://cpa-other.test' });
      await flushPromises();
    });
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(false);
    await act(async () => {
      await staleAfterApiBaseChange();
      await flushPromises();
    });
    expect(confirmSpy).not.toHaveBeenCalled();

    // 4) Unmount
    const staleAfterUnmount = await openConfirmAndCapture();
    await act(async () => {
      renderer?.unmount();
      await flushPromises();
    });
    renderer = undefined;
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(false);
    await act(async () => {
      await staleAfterUnmount();
      await flushPromises();
    });
    expect(confirmSpy).not.toHaveBeenCalled();
    expect(revokeSpy).not.toHaveBeenCalled();
    expect(rescanSpy).not.toHaveBeenCalled();
  });

  it('does not close or interfere with another page confirmation dialog across lifecycle transitions', async () => {
    clearSwrCache();
    useAuthStore.setState({ connectionStatus: 'connected' });
    vi.spyOn(usageServiceApi, 'getMaintenanceStatus').mockResolvedValue(buildMaintenanceStatus());
    vi.spyOn(usageServiceApi, 'listArchives').mockResolvedValue({
      runs: [],
      total: 0,
      status_counts: {},
    });
    vi.spyOn(usageServiceApi, 'getStatus').mockResolvedValue({ service: 'usage' });
    vi.spyOn(usageServiceApi, 'getCredentialHistory').mockResolvedValue({
      state: 'complete',
      revision: 2,
      items: [buildHistoryItem('h-review-1', 'needs_review', 2)],
    });
    const confirmSpy = vi
      .spyOn(usageServiceApi, 'confirmCredentialHistory')
      .mockResolvedValue({ ok: true });

    await act(async () => {
      renderer = create(
        <RouteActivityContext.Provider value={true}>
          <MemoryRouter initialEntries={['/usage-maintenance?tab=account-links']}>
            <UsageMaintenancePage />
          </MemoryRouter>
        </RouteActivityContext.Provider>
      );
      await flushPromises();
    });

    // Open this page's dialog first, then let another page supersede it.
    await act(async () => {
      renderer!.root
        .findByProps({ 'data-testid': 'credential-history-confirm-h-review-1' })
        .props.onClick();
    });
    const ourStaleConfirm = useNotificationStore.getState().confirmation.options!.onConfirm;

    const foreignOnConfirm = vi.fn();
    const foreignOptions = {
      title: 'Other Page Action',
      message: 'Owned by another page',
      onConfirm: foreignOnConfirm,
    };
    await act(async () => {
      useNotificationStore.getState().showConfirmation(foreignOptions);
    });

    // Invoking our superseded callback must not write or dismiss the foreign dialog.
    await act(async () => {
      await ourStaleConfirm();
      await flushPromises();
    });
    expect(confirmSpy).not.toHaveBeenCalled();
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(true);
    expect(useNotificationStore.getState().confirmation.options).toBe(foreignOptions);

    // Tab switch, route deactivation, key change, and unmount must leave the foreign dialog open.
    await act(async () => {
      renderer!.root.findByProps({ id: 'usage-maintenance-tabs-archives' }).props.onClick();
      await flushPromises();
    });
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(true);
    expect(useNotificationStore.getState().confirmation.options).toBe(foreignOptions);

    await act(async () => {
      renderer!.update(
        <RouteActivityContext.Provider value={false}>
          <MemoryRouter initialEntries={['/usage-maintenance?tab=account-links']}>
            <UsageMaintenancePage />
          </MemoryRouter>
        </RouteActivityContext.Provider>
      );
      await flushPromises();
    });
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(true);
    expect(useNotificationStore.getState().confirmation.options).toBe(foreignOptions);

    await act(async () => {
      useAuthStore.setState({ managementKey: 'admin-secret-2' });
      await flushPromises();
    });
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(true);
    expect(useNotificationStore.getState().confirmation.options).toBe(foreignOptions);

    await act(async () => {
      renderer?.unmount();
      await flushPromises();
    });
    renderer = undefined;
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(true);
    expect(useNotificationStore.getState().confirmation.options).toBe(foreignOptions);
    expect(foreignOnConfirm).not.toHaveBeenCalled();
    expect(confirmSpy).not.toHaveBeenCalled();
    clearSwrCache();
  });

  it('ignores mixed ?tab=account-links&run=... direct navigation and keeps active archive polling, floating progress, and detail drawer out of account-links', async () => {
    clearSwrCache();
    useAuthStore.setState({ connectionStatus: 'connected' });
    const activeRun = buildRun({
      id: 'run-active-poll',
      status: 'archiving',
      archived_event_count: 50,
    });
    const maintSpy = vi.spyOn(usageServiceApi, 'getMaintenanceStatus').mockResolvedValue(
      buildMaintenanceStatus({
        active_run: activeRun,
        active_lock: {
          run_id: activeRun.id,
          operation: 'archive',
          acquired_at_ms: Date.now() - 5000,
          updated_at_ms: Date.now() - 1000,
        },
      })
    );
    const listSpy = vi.spyOn(usageServiceApi, 'listArchives').mockResolvedValue({
      runs: [activeRun],
      total: 1,
      status_counts: { archiving: 1 },
    });
    const statusSpy = vi.spyOn(usageServiceApi, 'getStatus').mockResolvedValue({ service: 'usage' });
    const archiveStatusSpy = vi.spyOn(usageServiceApi, 'getArchiveStatus').mockResolvedValue({
      run: activeRun,
      segments: [],
    });
    vi.spyOn(usageServiceApi, 'getCredentialHistory').mockResolvedValue({
      state: 'complete',
      revision: 1,
      items: [],
    });

    vi.useFakeTimers();
    try {
      // 1) Direct arrival with mixed ?tab=account-links&run=... must ignore run completely.
      await act(async () => {
        renderer = create(
          <MemoryRouter initialEntries={['/usage-maintenance?tab=account-links&run=run-active-poll']}>
            <UsageMaintenancePage />
            <LocationSearchProbe />
          </MemoryRouter>
        );
        await flushPromises();
      });
      expect(maintSpy).not.toHaveBeenCalled();
      expect(listSpy).not.toHaveBeenCalled();
      expect(statusSpy).not.toHaveBeenCalled();
      expect(archiveStatusSpy).not.toHaveBeenCalled();
      expect(
        renderer!.root.findAllByProps({ 'data-testid': 'usage-maintenance-detail-drawer' })
      ).toHaveLength(0);
      expect(
        renderer!.root.findAllByProps({ 'data-testid': 'usage-maintenance-floating-progress' })
      ).toHaveLength(0);

      await act(async () => {
        vi.advanceTimersByTime(6_000);
        await flushPromises();
      });
      expect(maintSpy).not.toHaveBeenCalled();
      expect(listSpy).not.toHaveBeenCalled();
      expect(archiveStatusSpy).not.toHaveBeenCalled();

      // 2) Switching to archives clears the ignored run param and enables normal archive polling + floating progress.
      await act(async () => {
        renderer!.root.findByProps({ id: 'usage-maintenance-tabs-archives' }).props.onClick();
        await flushPromises();
      });
      expect(
        extractText(renderer!.root.findByProps({ 'data-testid': 'location-search' }))
      ).toBe('');
      expect(archiveStatusSpy).not.toHaveBeenCalled();
      expect(
        renderer!.root.findAllByProps({ 'data-testid': 'usage-maintenance-detail-drawer' })
      ).toHaveLength(0);
      expect(
        renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-floating-progress' })
      ).toBeDefined();
      const maintCallsOnArchives = maintSpy.mock.calls.length;
      expect(maintCallsOnArchives).toBe(1);

      await act(async () => {
        vi.advanceTimersByTime(2_000);
        await flushPromises();
      });
      expect(maintSpy.mock.calls.length).toBeGreaterThan(maintCallsOnArchives);

      // 3) Switching back to account-links pauses the 2s archive poll and hides floating progress.
      await act(async () => {
        renderer!.root.findByProps({ id: 'usage-maintenance-tabs-account-links' }).props.onClick();
        await flushPromises();
      });
      expect(
        renderer!.root.findAllByProps({ 'data-testid': 'usage-maintenance-floating-progress' })
      ).toHaveLength(0);
      expect(
        renderer!.root.findAllByProps({ 'data-testid': 'usage-maintenance-detail-drawer' })
      ).toHaveLength(0);
      const maintCallsPaused = maintSpy.mock.calls.length;
      const listCallsPaused = listSpy.mock.calls.length;
      const detailCallsPaused = archiveStatusSpy.mock.calls.length;

      await act(async () => {
        vi.advanceTimersByTime(6_000);
        await flushPromises();
      });
      expect(maintSpy.mock.calls.length).toBe(maintCallsPaused);
      expect(listSpy.mock.calls.length).toBe(listCallsPaused);
      expect(archiveStatusSpy.mock.calls.length).toBe(detailCallsPaused);

      // 4) Returning to archives restores floating progress and 2s polling.
      await act(async () => {
        renderer!.root.findByProps({ id: 'usage-maintenance-tabs-archives' }).props.onClick();
        await flushPromises();
      });
      expect(
        renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-floating-progress' })
      ).toBeDefined();
      const maintCallsResumed = maintSpy.mock.calls.length;
      await act(async () => {
        vi.advanceTimersByTime(2_000);
        await flushPromises();
      });
      expect(maintSpy.mock.calls.length).toBeGreaterThan(maintCallsResumed);
    } finally {
      vi.useRealTimers();
      clearSwrCache();
    }
  });

  it('passes unavailable to CredentialHistoryPanel and enforces unauthorized, idle, and failed button contracts', async () => {
    useAuthStore.setState({ connectionStatus: 'connected' });
    const historySpy = vi
      .spyOn(usageServiceApi, 'getCredentialHistory')
      .mockRejectedValueOnce(Object.assign(new Error('Forbidden'), { status: 403 }));
    const rescanSpy = vi
      .spyOn(usageServiceApi, 'rescanCredentialHistory')
      .mockResolvedValue({ ok: true });

    // 1) Unauthorized / unsupported response marks panel unavailable and disables refresh + rescan.
    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/usage-maintenance?tab=account-links']}>
          <UsageMaintenancePage />
        </MemoryRouter>
      );
      await flushPromises();
    });
    expect(renderer!.root.findByType(CredentialHistoryPanel).props.unavailable).toBe(true);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-refresh-btn' }).props.disabled
    ).toBe(true);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-account-links-rescan-btn' })
        .props.disabled
    ).toBe(true);
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'usage-maintenance-account-links-badge' })
    ).toHaveLength(0);
    await act(async () => {
      await triggerHeaderRefresh();
      await flushPromises();
    });
    expect(historySpy).toHaveBeenCalledTimes(1);

    await act(async () => {
      renderer?.unmount();
    });
    renderer = undefined;

    // 2) idle disables rescan while keeping refresh enabled; failed keeps both refresh and rescan enabled.
    historySpy
      .mockReset()
      .mockResolvedValueOnce({ state: 'idle', revision: 0, items: [] })
      .mockResolvedValue({ state: 'failed', revision: 1, items: [] });

    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/usage-maintenance?tab=account-links']}>
          <UsageMaintenancePage />
        </MemoryRouter>
      );
      await flushPromises();
    });
    expect(renderer!.root.findByType(CredentialHistoryPanel).props.unavailable).toBe(false);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-refresh-btn' }).props.disabled
    ).toBe(false);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-account-links-rescan-btn' })
        .props.disabled
    ).toBe(true);

    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-refresh-btn' }).props.onClick();
      await flushPromises();
    });
    expect(historySpy).toHaveBeenCalledTimes(2);
    expect(renderer!.root.findByType(CredentialHistoryPanel).props.unavailable).toBe(false);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-refresh-btn' }).props.disabled
    ).toBe(false);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'usage-maintenance-account-links-rescan-btn' })
        .props.disabled
    ).toBe(false);

    await act(async () => {
      await renderer!.root
        .findByProps({ 'data-testid': 'usage-maintenance-account-links-rescan-btn' })
        .props.onClick();
      await flushPromises();
    });
    expect(rescanSpy).toHaveBeenCalledTimes(1);
    expect(historySpy).toHaveBeenCalledTimes(3);
  });
});
