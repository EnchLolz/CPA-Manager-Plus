import { act, create, type ReactTestInstance, type ReactTestRenderer } from 'react-test-renderer';
import { renderToStaticMarkup } from 'react-dom/server';
import { MemoryRouter } from 'react-router-dom';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import i18next from 'i18next';
import type * as UseDatabaseMaintenanceModule from './useDatabaseMaintenance';
import type {
  UsageServiceDatabaseMaintenanceExecution,
  UsageServiceStatus,
} from '@/services/api/usageService';
import en from '@/i18n/locales/en.json';
import ru from '@/i18n/locales/ru.json';
import zhCN from '@/i18n/locales/zh-CN.json';
import zhTW from '@/i18n/locales/zh-TW.json';
import { DatabaseMaintenanceBanner } from './DatabaseMaintenanceBanner';

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const mocks = vi.hoisted(() => ({
  status: null as UsageServiceStatus | null,
  actionPending: false,
  actionError: '',
  actionErrorCode: '',
  bannerCollapsed: false,
  canControl: false,
  setBannerCollapsed: vi.fn(),
  runMaintenance: vi.fn(),
  cancelMaintenance: vi.fn(),
  refresh: vi.fn(),
}));

vi.mock('./useDatabaseMaintenance', async (importOriginal) => {
  const actual = await importOriginal<typeof UseDatabaseMaintenanceModule>();
  return {
    ...actual,
    useDatabaseMaintenance: () => ({
      status: mocks.status,
      loading: false,
      error: '',
      actionPending: mocks.actionPending,
      actionError: mocks.actionError,
      actionErrorCode: mocks.actionErrorCode,
      bannerCollapsed: mocks.bannerCollapsed,
      canControl: mocks.canControl,
      setBannerCollapsed: mocks.setBannerCollapsed,
      runMaintenance: mocks.runMaintenance,
      cancelMaintenance: mocks.cancelMaintenance,
      refresh: mocks.refresh,
    }),
  };
});

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, values?: Record<string, unknown>) =>
      values ? `${key}:${Object.values(values).join('|')}` : key,
    i18n: { language: 'en-US' },
  }),
}));

const executionFixture = (
  overrides: Partial<UsageServiceDatabaseMaintenanceExecution> = {}
): UsageServiceDatabaseMaintenanceExecution => ({
  operationId: 'dm-1',
  state: 'idle',
  mode: 'manual',
  eligibility: 'manual_recommended',
  onlineEligibleCount: 2,
  offlineOnlyCount: 0,
  dbSizeBytes: 10 * 1024 * 1024,
  walSizeBytes: 512 * 1024,
  diskSpaceOk: true,
  subscribeGapWarning: false,
  totalSteps: 2,
  completedSteps: 1,
  currentStepKind: 'query_index',
  canStart: true,
  canCancel: false,
  cancelRequested: false,
  blockedReasonCode: '',
  lastErrorCode: '',
  startedAtMs: 0,
  updatedAtMs: 0,
  finishedAtMs: 0,
  ...overrides,
});

const degradedStatus = (
  execution?: UsageServiceDatabaseMaintenanceExecution
): UsageServiceStatus => ({
  databaseMaintenance: {
    required: true,
    performanceDegraded: true,
    deferredIndexes: 10,
    offlineJobs: 1,
    reasons: ['deferred_indexes', 'offline_derived_cleanup'],
    command: 'cleanup-derived',
    ...(execution ? { execution } : {}),
  },
});

beforeEach(() => {
  mocks.status = null;
  mocks.actionPending = false;
  mocks.actionError = '';
  mocks.actionErrorCode = '';
  mocks.bannerCollapsed = false;
  mocks.canControl = false;
  mocks.setBannerCollapsed.mockReset();
  mocks.runMaintenance.mockReset();
  mocks.cancelMaintenance.mockReset();
  mocks.refresh.mockReset();
});

describe('DatabaseMaintenanceBanner', () => {
  it('stacks backfill with maintenance and hides completed backfill', () => {
    const backfill = { status: 'running' as const, totalEvents: 1000, hotCopiedEvents: 100, copiedEvents: 311, skippedDuplicates: 0, percent: 31.1, hotCutoffTimestampMs: 1, updatedAtMs: 1, canRemoveSourceMount: false };
    mocks.status = { ...degradedStatus(), historicalBackfill: backfill };
    const markup = renderToStaticMarkup(<DatabaseMaintenanceBanner />);
    expect(markup).toContain('database_maintenance.title');
    expect(markup).toContain('database_maintenance.backfill_title');
    expect(markup).toContain('aria-valuenow="31.1"');
    mocks.status = { historicalBackfill: { ...backfill, status: 'completed' } };
    expect(renderToStaticMarkup(<DatabaseMaintenanceBanner />)).toBe('');
  });

  it('renders a warning, formatted counts, offline steps, and the data-safety message', () => {
    mocks.status = degradedStatus();

    const markup = renderToStaticMarkup(<DatabaseMaintenanceBanner />);

    expect(markup).toContain('database_maintenance.title');
    expect(markup).toContain('database_maintenance.query_index_count');
    expect(markup).toContain('database_maintenance.offline_job_count');
    expect(markup).toContain('database_maintenance.summary_both');
    expect(markup).toContain('database_maintenance.data_safe');
    const decoded = markup.replace(/&amp;/g, '&');
    expect(decoded).toContain(
      'docker compose stop cpamp && docker compose run --rm --no-deps --user 10002:10002 --entrypoint /usr/local/bin/cpamp cpamp cleanup-derived --db-path /data/usage.sqlite && docker compose start cpamp'
    );
    expect(markup).toContain('database_maintenance.steps_docker_note');
    expect(markup).toContain('database_maintenance.steps_slot_note');
    expect(markup).toContain('cpamp cleanup-derived');
    expect(markup).not.toContain('idx_usage_');
  });

  it('does not render when maintenance is clean or unavailable', () => {
    expect(renderToStaticMarkup(<DatabaseMaintenanceBanner />)).toBe('');

    mocks.status = { service: 'cpamp' };
    expect(renderToStaticMarkup(<DatabaseMaintenanceBanner />)).toBe('');

    mocks.status = {
      databaseMaintenance: {
        required: false,
        performanceDegraded: false,
        deferredIndexes: 0,
        offlineJobs: 0,
        reasons: [],
      },
    };
    expect(renderToStaticMarkup(<DatabaseMaintenanceBanner />)).toBe('');
  });

  it('keeps the maintenance copy complete in every supported locale', () => {
    for (const locale of [en, ru, zhCN, zhTW]) {
      expect(locale.database_maintenance.title).toBeTypeOf('string');
      expect(locale.database_maintenance.body).toBeTypeOf('string');
      expect(locale.database_maintenance.data_safe).toBeTypeOf('string');
      expect(locale.database_maintenance.steps_title).toBeTypeOf('string');
      expect(locale.database_maintenance.steps_docker_note).toContain('--user 10002:10002');
      expect(locale.database_maintenance.steps_docker_note).toContain('--entrypoint /usr/local/bin/cpamp');
      expect(locale.database_maintenance.steps_docker_note).toContain('-f');
      expect(locale.database_maintenance.steps_docker_note).toContain('--project-name');
      expect(locale.database_maintenance.steps_docker_note).toContain('--env-file');
      expect(locale.database_maintenance.steps_slot_note).toContain('--entrypoint');
      expect(locale.monitoring.database_maintenance_hint_body).toBeTypeOf('string');
      expect(locale.system_info.database_maintenance_hint).toBeTypeOf('string');
    }
  });

  it('formats English and Chinese maintenance counts without singular/plural ambiguity', async () => {
    const english = i18next.createInstance();
    await english.init({ lng: 'en', resources: { en: { translation: en } } });
    expect(
      english.t('database_maintenance.query_index_count', { count: 1, formattedCount: '1' })
    ).toBe('1 query index');
    expect(
      english.t('database_maintenance.offline_job_count', { count: 1, formattedCount: '1' })
    ).toBe('1 offline cleanup job');
    expect(
      english.t('database_maintenance.offline_job_count', { count: 2, formattedCount: '2' })
    ).toBe('2 offline cleanup jobs');

    const chinese = i18next.createInstance();
    await chinese.init({ lng: 'zh-CN', resources: { 'zh-CN': { translation: zhCN } } });
    expect(
      chinese.t('database_maintenance.query_index_count', { count: 10, formattedCount: '10' })
    ).toBe('10 个查询索引');
    expect(
      chinese.t('database_maintenance.offline_job_count', { count: 1, formattedCount: '1' })
    ).toBe('1 个离线清理任务');
  });

  it('renders inline progress with stop-remaining action when active and hides when completed cleanly', () => {
    mocks.canControl = true;
    mocks.status = degradedStatus(
      executionFixture({
        state: 'running',
        mode: 'auto',
        currentStepKind: 'draining_queue',
        canStart: false,
        canCancel: true,
      })
    );
    const runningMarkup = renderToStaticMarkup(<DatabaseMaintenanceBanner />);
    expect(runningMarkup).toContain('database_maintenance.auto_progress_summary');
    expect(runningMarkup).toContain('database_maintenance.step_draining_queue');
    expect(runningMarkup).toContain('database_maintenance.action_stop_remaining');
    expect(runningMarkup).toContain('aria-valuenow="50"');

    mocks.status = degradedStatus(
      executionFixture({
        state: 'pausing',
        canStart: false,
        canCancel: true,
        cancelRequested: true,
      })
    );
    const pausingMarkup = renderToStaticMarkup(<DatabaseMaintenanceBanner />);
    expect(pausingMarkup).toContain('database_maintenance.action_stopping');
    expect(pausingMarkup).toContain('disabled=""');

    mocks.status = {
      databaseMaintenance: {
        required: false,
        performanceDegraded: false,
        deferredIndexes: 0,
        offlineJobs: 0,
        reasons: [],
        execution: executionFixture({ state: 'completed', completedSteps: 2, canStart: false }),
      },
    };
    expect(renderToStaticMarkup(<DatabaseMaintenanceBanner />)).toBe('');
  });

  it('suppresses only the maintenance banner on the updates page when execution is present while keeping backfill and legacy fallback visible', () => {
    const backfill = {
      status: 'running' as const,
      totalEvents: 1000,
      hotCopiedEvents: 100,
      copiedEvents: 250,
      skippedDuplicates: 0,
      percent: 25,
      hotCutoffTimestampMs: 1,
      updatedAtMs: 1,
      canRemoveSourceMount: false,
    };
    mocks.status = {
      ...degradedStatus(executionFixture({ state: 'idle' })),
      historicalBackfill: backfill,
    };

    const fullWebUpdates = renderToStaticMarkup(
      <MemoryRouter initialEntries={['/console/system/updates']}>
        <DatabaseMaintenanceBanner />
      </MemoryRouter>
    );
    expect(fullWebUpdates).not.toContain('database_maintenance.manual_summary_both');
    expect(fullWebUpdates).toContain('database_maintenance.backfill_title');

    mocks.status = degradedStatus();
    const legacyUpdates = renderToStaticMarkup(
      <MemoryRouter initialEntries={['/system/updates']}>
        <DatabaseMaintenanceBanner />
      </MemoryRouter>
    );
    expect(legacyUpdates).toContain('database_maintenance.title');
  });

  it('shows subscribe-gap notice upfront, avoids repeating subscribe_mode in Details, and binds acknowledgement to snapshot', async () => {
    mocks.canControl = true;
    mocks.status = degradedStatus(
      executionFixture({ subscribeGapWarning: true, blockedReasonCode: 'subscribe_mode' })
    );
    const readText = (node: ReactTestInstance): string =>
      node.children
        .map((child) => (typeof child === 'string' ? child : readText(child)))
        .join('');
    let renderer!: ReactTestRenderer;
    await act(async () => {
      renderer = create(<DatabaseMaintenanceBanner />);
    });
    expect(readText(renderer.root)).toContain('database_maintenance.subscribe_gap_confirm_text');
    expect(readText(renderer.root)).not.toContain('database_maintenance.action_confirm_start');

    const detailsButton = renderer.root.findAll(
      (node) => node.type === 'button' && readText(node).includes('database_maintenance.action_details')
    )[0];
    await act(async () => {
      detailsButton.props.onClick();
    });
    expect(readText(renderer.root)).not.toContain('database_maintenance.reason_subscribe_mode');

    const startButton = renderer.root.findAll(
      (node) => node.type === 'button' && readText(node).includes('database_maintenance.action_start')
    )[0];
    await act(async () => {
      startButton.props.onClick();
    });
    expect(mocks.runMaintenance).toHaveBeenCalledTimes(1);
    expect(mocks.runMaintenance).toHaveBeenCalledWith({ acknowledgeSubscribeGap: true });
    act(() => renderer.unmount());

    mocks.runMaintenance.mockReset();
    mocks.status = degradedStatus(executionFixture({ subscribeGapWarning: false }));
    await act(async () => {
      renderer = create(<DatabaseMaintenanceBanner />);
    });
    expect(readText(renderer.root)).not.toContain('database_maintenance.subscribe_gap_confirm_text');
    const nonSubscribeStart = renderer.root.findAll(
      (node) => node.type === 'button' && readText(node).includes('database_maintenance.action_start')
    )[0];
    await act(async () => {
      nonSubscribeStart.props.onClick();
    });
    expect(mocks.runMaintenance).toHaveBeenCalledWith({ acknowledgeSubscribeGap: false });
    act(() => renderer.unmount());

    mocks.status = degradedStatus(
      executionFixture({ state: 'offline_only', eligibility: 'offline_only', canStart: false, onlineEligibleCount: 0, offlineOnlyCount: 1 })
    );
    const offlineMarkup = renderToStaticMarkup(<DatabaseMaintenanceBanner />);
    expect(offlineMarkup).toContain('database_maintenance.offline_only_summary');
    expect(offlineMarkup).not.toContain('database_maintenance.action_start');
  });

  it('uses execution onlineEligibleCount and offlineOnlyCount for offline unique indexes and mixed plans', () => {
    mocks.canControl = true;
    mocks.status = {
      databaseMaintenance: {
        required: true,
        performanceDegraded: true,
        deferredIndexes: 3,
        offlineJobs: 0,
        reasons: ['legacy_index_replacement'],
        command: 'cleanup-derived',
        execution: executionFixture({
          state: 'offline_only',
          eligibility: 'offline_only',
          canStart: false,
          onlineEligibleCount: 0,
          offlineOnlyCount: 3,
        }),
      },
    };
    const offlineUniqueMarkup = renderToStaticMarkup(<DatabaseMaintenanceBanner />);
    expect(offlineUniqueMarkup).toContain('database_maintenance.offline_only_summary');
    expect(offlineUniqueMarkup).toContain('count:3');
    expect(offlineUniqueMarkup).not.toContain('count:0');

    mocks.status = {
      databaseMaintenance: {
        required: true,
        performanceDegraded: true,
        deferredIndexes: 4,
        offlineJobs: 0,
        reasons: ['deferred_indexes', 'legacy_index_replacement'],
        command: 'cleanup-derived',
        execution: executionFixture({
          state: 'idle',
          eligibility: 'manual_recommended',
          canStart: true,
          onlineEligibleCount: 1,
          offlineOnlyCount: 3,
        }),
      },
    };
    const mixedMarkup = renderToStaticMarkup(<DatabaseMaintenanceBanner />);
    expect(mixedMarkup).toContain('database_maintenance.manual_summary_both');
    expect(mixedMarkup).toContain('count:1');
    expect(mixedMarkup).toContain('count:3');
  });

  it('defines all new execution and error keys in every supported locale', () => {
    for (const locale of [en, ru, zhCN, zhTW]) {
      expect(locale.database_maintenance.action_start).toBeTruthy();
      expect(locale.database_maintenance.action_stop_remaining).toBeTruthy();
      expect(locale.database_maintenance.subscribe_gap_confirm_text).toBeTruthy();
      expect(locale.usage_service_errors.database_maintenance_active).toBeTruthy();
      expect(locale.usage_service_errors.operation_mismatch).toBeTruthy();
    }
    expect(zhCN.usage_service_errors.database_maintenance_active).toBe(
      '正在优化数据库索引，请稍后重试（AI 推理不受影响）'
    );
  });
});
