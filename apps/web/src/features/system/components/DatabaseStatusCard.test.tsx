import { renderToStaticMarkup } from 'react-dom/server';
import { act, create, type ReactTestInstance, type ReactTestRenderer } from 'react-test-renderer';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type * as UseDatabaseMaintenanceModule from '@/components/common/useDatabaseMaintenance';
import type { UsageServiceStatus } from '@/services/api/usageService';
import { DatabaseStatusCard } from './DatabaseStatusCard';
import enLocale from '@/i18n/locales/en.json';
import ruLocale from '@/i18n/locales/ru.json';
import zhCNLocale from '@/i18n/locales/zh-CN.json';
import zhTWLocale from '@/i18n/locales/zh-TW.json';

const mocks = vi.hoisted(() => ({
  managerServiceAvailable: true,
  contextStatus: null as UsageServiceStatus | null,
  canControl: false,
  actionPending: false,
  actionError: '',
  actionErrorCode: '',
  runMaintenance: vi.fn(),
}));

vi.mock('@/hooks/usePanelFeatureAvailability', () => ({
  usePanelFeatureAvailability: () => ({
    managerServiceAvailable: mocks.managerServiceAvailable,
  }),
}));

vi.mock('@/components/common/useDatabaseMaintenance', async (importOriginal) => {
  const actual = await importOriginal<typeof UseDatabaseMaintenanceModule>();
  return {
    ...actual,
    useDatabaseMaintenance: () => ({
      status: mocks.contextStatus,
      loading: false,
      error: '',
      canControl: mocks.canControl,
      actionPending: mocks.actionPending,
      actionError: mocks.actionError,
      actionErrorCode: mocks.actionErrorCode,
      refresh: vi.fn(),
      runMaintenance: mocks.runMaintenance,
      cancelMaintenance: vi.fn(),
    }),
  };
});

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, values?: Record<string, unknown>) =>
      values ? `${key}:${Object.values(values).join('|')}` : key,
    i18n: { language: 'en' },
  }),
}));

beforeEach(() => {
  mocks.managerServiceAvailable = true;
  mocks.contextStatus = null;
  mocks.canControl = false;
  mocks.actionPending = false;
  mocks.actionError = '';
  mocks.actionErrorCode = '';
  mocks.runMaintenance.mockReset();
});

const status: UsageServiceStatus = {
  databaseMaintenance: {
    required: false,
    performanceDegraded: false,
    deferredIndexes: 0,
    offlineJobs: 0,
    reasons: [],
  },
  database: {
    databaseBytes: 1024 ** 3,
    walBytes: 64 * 1024 ** 2,
    shmBytes: 32 * 1024,
    totalBytes: 1024 ** 3 + 64 * 1024 ** 2 + 32 * 1024,
    journalSizeLimitBytes: 256 * 1024 ** 2,
    checkpoint: {
      mode: 'passive',
      busy: 0,
      logFrames: 24,
      checkpointedFrames: 24,
      executedAtMs: Date.UTC(2026, 7, 6, 4, 0, 0),
      durationMs: 112,
    },
  },
};

describe('DatabaseStatusCard', () => {
  it('shows completed backfill progress and source detach guidance', () => {
    const markup = renderToStaticMarkup(<DatabaseStatusCard status={{ ...status, historicalBackfill: { status: 'completed', totalEvents: 100, hotCopiedEvents: 10, copiedEvents: 100, skippedDuplicates: 2, percent: 150, hotCutoffTimestampMs: 1, updatedAtMs: 1, canRemoveSourceMount: true } }} loading={false} error="" />);
    expect(markup).toContain('aria-valuenow="100"');
    expect(markup).toContain('system_info.database_backfill_skipped');
    expect(markup).toContain('system_info.database_backfill_detach');
  });

  it('does not recommend removing the mount before completion is verified', () => {
    const markup = renderToStaticMarkup(<DatabaseStatusCard status={{ ...status, historicalBackfill: { status: 'completed', totalEvents: 100, hotCopiedEvents: 10, copiedEvents: 100, skippedDuplicates: 0, percent: 100, hotCutoffTimestampMs: 1, updatedAtMs: 1, canRemoveSourceMount: false } }} loading={false} error="" />);
    expect(markup).toContain('aria-valuenow="100"');
    expect(markup).not.toContain('system_info.database_backfill_detach');
  });

  it('renders the wide storage summary and latest checkpoint snapshot', () => {
    const markup = renderToStaticMarkup(
      <DatabaseStatusCard status={status} loading={false} error="" />
    );

    expect(markup).toContain('system_info.database_status_title');
    expect(markup).toContain('system_info.database_total_size');
    expect(markup).toContain('1.00 GB');
    expect(markup).toContain('64.00 MB');
    expect(markup).toContain('32.00 KB');
    expect(markup).toContain('256.00 MB');
    expect(markup).toContain('system_info.database_checkpoint_passive');
    expect(markup).toContain('system_info.database_checkpoint_frames:24|24');
    expect(markup).toContain('system_info.database_checkpoint_time:');
    expect(markup).not.toContain('system_info.database_checkpoint_error');
  });

  it('shows checkpoint errors without hiding the last file-size snapshot', () => {
    const markup = renderToStaticMarkup(
      <DatabaseStatusCard
        status={{
          database: {
            ...status.database,
            checkpoint: {
              ...status.database?.checkpoint,
              mode: 'truncate',
              busy: 1,
              error: 'checkpoint deadline exceeded',
            },
          },
        }}
        loading={false}
        error=""
      />
    );

    expect(markup).toContain('system_info.database_checkpoint_truncate');
    expect(markup).toContain('system_info.database_checkpoint_error');
    expect(markup).toContain('checkpoint deadline exceeded');
    expect(markup).toContain('64.00 MB');
  });

  it('shows the bounded maintenance summary without exposing internal index names', () => {
    const markup = renderToStaticMarkup(
      <DatabaseStatusCard
        status={{
          ...status,
          databaseMaintenance: {
            required: true,
            performanceDegraded: true,
            deferredIndexes: 10,
            offlineJobs: 1,
            reasons: ['deferred_indexes', 'offline_derived_cleanup'],
            command: 'cleanup-derived',
          },
        }}
        loading={false}
        error=""
      />
    );

    expect(markup).toContain('system_info.database_maintenance_title');
    expect(markup).toContain('database_maintenance.query_index_count');
    expect(markup).toContain('database_maintenance.offline_job_count');
    expect(markup).toContain('system_info.database_maintenance_counts');
    expect(markup).toContain('system_info.database_maintenance_hint');
    expect(markup).not.toContain('idx_usage_');
  });

  it('labels a failed status request separately from a checkpoint failure', () => {
    const markup = renderToStaticMarkup(
      <DatabaseStatusCard status={null} loading={false} error="status request failed" />
    );

    expect(markup).toContain('system_info.database_status_error');
    expect(markup).toContain('status request failed');
    expect(markup).not.toContain('system_info.database_checkpoint_error');
  });

  it('treats a missing database payload as unavailable instead of a pending healthy checkpoint', () => {
    const markup = renderToStaticMarkup(
      <DatabaseStatusCard status={{ service: 'cpamp' }} loading={false} error="" />
    );

    expect(markup).toContain('system_info.database_checkpoint_unavailable');
    expect(markup).not.toContain('system_info.database_checkpoint_pending');
    expect(markup).toContain('statusWarn');
  });

  it('treats a missing checkpoint snapshot as unavailable', () => {
    const markup = renderToStaticMarkup(
      <DatabaseStatusCard
        status={{ database: { databaseBytes: 1024, totalBytes: 1024 } }}
        loading={false}
        error=""
      />
    );

    expect(markup).toContain('system_info.database_checkpoint_unavailable');
    expect(markup).not.toContain('system_info.database_checkpoint_pending');
    expect(markup).toContain('statusWarn');
  });

  it('renders unobserved file-only snapshots with neutral pending tone instead of warning', () => {
    const markup = renderToStaticMarkup(
      <DatabaseStatusCard
        status={{
          database: {
            databaseBytes: 848 * 1024,
            walBytes: 12 * 1024,
            shmBytes: 32 * 1024,
            totalBytes: 892 * 1024,
            journalSizeLimitBytes: 256 * 1024 ** 2,
            checkpoint: {
              mode: 'unobserved',
              busy: 0,
              logFrames: 0,
              checkpointedFrames: 0,
              executedAtMs: 0,
              durationMs: 0,
            },
          },
        }}
        loading={false}
        error=""
      />
    );

    expect(markup).toContain('system_info.database_checkpoint_unobserved');
    expect(markup).toContain('statusPending');
    expect(markup).not.toContain('statusWarn');
    expect(markup).not.toContain('system_info.database_checkpoint_frames');
    expect(markup).not.toContain('system_info.database_checkpoint_pending');
  });

  it('defines distinct database_checkpoint_unobserved translations in built-in locales', () => {
    for (const locale of [enLocale, ruLocale, zhCNLocale, zhTWLocale]) {
      expect(locale.system_info.database_checkpoint_unobserved).toBeTruthy();
      expect(locale.system_info.database_checkpoint_unobserved).not.toBe(
        locale.system_info.database_checkpoint_unavailable
      );
    }
  });

  it('prefers live maintenance context status and gates actions on managerServiceAvailable', () => {
    mocks.canControl = true;
    mocks.contextStatus = {
      databaseMaintenance: {
        required: true,
        performanceDegraded: true,
        deferredIndexes: 2,
        offlineJobs: 0,
        reasons: ['deferred_indexes'],
        execution: {
          operationId: 'dm-2',
          state: 'idle',
          mode: 'manual',
          eligibility: 'manual_recommended',
          onlineEligibleCount: 2,
          offlineOnlyCount: 0,
          dbSizeBytes: 1024,
          walSizeBytes: 128,
          diskSpaceOk: true,
          subscribeGapWarning: false,
          totalSteps: 2,
          completedSteps: 0,
          canStart: true,
          canCancel: false,
          cancelRequested: false,
          blockedReasonCode: '',
          lastErrorCode: 'sqlite_busy',
          startedAtMs: 0,
          updatedAtMs: 0,
          finishedAtMs: 0,
        },
      },
    };

    const enabledMarkup = renderToStaticMarkup(
      <DatabaseStatusCard status={status} loading={false} error="" />
    );
    expect(enabledMarkup).toContain('database_maintenance.status_idle');
    expect(enabledMarkup).toContain('database_maintenance.error_sqlite_busy');
    expect(enabledMarkup).toContain('database_maintenance.action_start');
    expect(enabledMarkup.replace(/&amp;/g, '&')).toContain(
      'docker compose stop cpamp && docker compose run --rm --no-deps --user 10002:10002 --entrypoint /usr/local/bin/cpamp cpamp cleanup-derived --db-path /data/usage.sqlite && docker compose start cpamp'
    );

    mocks.managerServiceAvailable = false;
    const disabledMarkup = renderToStaticMarkup(
      <DatabaseStatusCard status={status} loading={false} error="" />
    );
    expect(disabledMarkup).not.toContain('database_maintenance.action_start');
  });

  it('uses execution onlineEligibleCount and offlineOnlyCount for offline unique index summaries', () => {
    const status: UsageServiceStatus = {
      databaseMaintenance: {
        required: true,
        performanceDegraded: true,
        deferredIndexes: 3,
        offlineJobs: 0,
        reasons: ['legacy_index_replacement'],
        execution: {
          operationId: '',
          state: 'offline_only',
          mode: '',
          eligibility: 'offline_only',
          onlineEligibleCount: 0,
          offlineOnlyCount: 3,
          dbSizeBytes: 1024,
          walSizeBytes: 128,
          diskSpaceOk: true,
          subscribeGapWarning: false,
          totalSteps: 0,
          completedSteps: 0,
          canStart: false,
          canCancel: false,
          cancelRequested: false,
          blockedReasonCode: '',
          lastErrorCode: '',
          startedAtMs: 0,
          updatedAtMs: 0,
          finishedAtMs: 0,
        },
      },
    };
    const markup = renderToStaticMarkup(
      <DatabaseStatusCard status={status} loading={false} error="" />
    );
    expect(markup).toContain('database_maintenance.offline_job_count');
    expect(markup).toContain('count:3');
    expect(markup).toContain('system_info.database_maintenance_hint');
  });

  it('shows upfront subscribe-gap notice without duplicating subscribe_mode reason and starts in one click', async () => {
    mocks.canControl = true;
    const status: UsageServiceStatus = {
      databaseMaintenance: {
        required: true,
        performanceDegraded: true,
        deferredIndexes: 1,
        offlineJobs: 0,
        reasons: ['deferred_indexes'],
        execution: {
          operationId: 'dm-sub',
          state: 'idle',
          mode: 'manual',
          eligibility: 'manual_recommended',
          onlineEligibleCount: 1,
          offlineOnlyCount: 0,
          dbSizeBytes: 1024,
          walSizeBytes: 128,
          diskSpaceOk: true,
          subscribeGapWarning: true,
          totalSteps: 1,
          completedSteps: 0,
          canStart: true,
          canCancel: false,
          cancelRequested: false,
          blockedReasonCode: 'subscribe_mode',
          lastErrorCode: '',
          startedAtMs: 0,
          updatedAtMs: 0,
          finishedAtMs: 0,
        },
      },
    };
    const readText = (node: ReactTestInstance): string =>
      node.children
        .map((child) => (typeof child === 'string' ? child : readText(child)))
        .join('');
    let renderer!: ReactTestRenderer;
    await act(async () => {
      renderer = create(<DatabaseStatusCard status={status} loading={false} error="" />);
    });
    const renderedText = readText(renderer.root);
    expect(renderedText).toContain('database_maintenance.subscribe_gap_confirm_text');
    expect(renderedText).not.toContain('database_maintenance.reason_subscribe_mode');

    const startBtn = renderer.root.findAll(
      (node) => node.type === 'button' && readText(node).includes('database_maintenance.action_start')
    )[0];
    await act(async () => {
      startBtn.props.onClick();
    });
    expect(mocks.runMaintenance).toHaveBeenCalledTimes(1);
    expect(mocks.runMaintenance).toHaveBeenCalledWith({ acknowledgeSubscribeGap: true });
    act(() => renderer.unmount());
  });
});
