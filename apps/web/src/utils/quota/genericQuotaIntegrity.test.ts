import type { TFunction } from 'i18next';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { AuthFileItem, GenericQuotaState, PluginListEntry } from '@/types';
import { pluginsApi } from '@/services/api';
import { useQuotaStore } from '@/stores/useQuotaStore';
import { usePluginCatalogStore } from '@/stores/usePluginCatalogStore';
import {
  invalidateGenericQuotaRefresh,
  refreshGenericPluginQuota,
} from '@/components/quota/quotaRefresh';
import {
  buildQuotaCredentialIdentity,
  getQuotaCredentialStoreKey,
  getScopedGenericQuotaState,
  resolveGenericQuotaBinding,
} from '@/utils/quota/credentialScope';
import {
  mergeGenericQuotaObservation,
  parseGenericQuotaResponse,
} from '@/utils/quota/genericQuota';
import {
  buildAccountQuotaDisplayWindows,
  buildGenericQuotaDisplayWindows,
} from '@/features/accounts/model/accountQuotaDisplayWindows';
import { resolveAccountQuota } from '@/features/accounts/model/accountQuotaSummary';
import { buildAccountQuotaWindowDefinitions } from '@/features/accounts/model/accountQuotaWindowDefinitions';
import {
  buildAccountQuotaSnapshotWriteEntries,
  buildGenericQuotaSnapshotWriteEntriesForRow,
  filterPersistedAccountQuotaSnapshotsForRow,
  resolveGenericQuotaInventoryScopeKey,
  resolveGenericQuotaSnapshotObservation,
} from '@/features/accounts/model/accountQuotaSnapshots';
import { evaluateAccountQuotaWindowEvidence } from '@/features/accounts/model/accountHealthEvidence';
import { buildAccountRows } from '@/features/accounts/model/accountRows';
import { buildAccountDetailViewModel } from '@/features/accounts/model/accountDetailViewModel';
import {
  buildAccountQuotaEntryFromProviderState,
  buildCachedAccountQuotaEntry,
  mergeSharedAccountQuotaState,
} from '@/features/monitoring/model/monitoringCenterPageModel';
import {
  buildMonitoringAccountQuotaTargetsByRowId,
  type MonitoringAccountQuotaTarget,
} from '@/features/monitoring/accountOverviewQuotaTargets';

vi.mock('@/services/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/services/api')>();
  return {
    ...actual,
    pluginsApi: {
      ...actual.pluginsApi,
      fetchQuota: vi.fn(),
    },
  };
});

const t = ((key: string) => key) as TFunction;

const deferred = <T>() => {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
};

const makePluginFile = (overrides: Partial<AuthFileItem> = {}): AuthFileItem => ({
  name: 'acme-main.json',
  type: 'acme-ai',
  provider: 'acme-ai',
  auth_index: 'auth-acme-1',
  email: 'user@example.com',
  supports_quota: true,
  quota_provider: 'acme-ai',
  quota_plugin_id: 'plugin-a',
  ...overrides,
});

const makeMonitoringTarget = (file: AuthFileItem): MonitoringAccountQuotaTarget => ({
  key: `generic::${file.quota_plugin_id ?? ''}::${file.auth_index ?? ''}::${file.name}`,
  provider: 'generic',
  credentialProvider: String(file.provider ?? file.type ?? 'acme-ai'),
  pluginId: typeof file.quota_plugin_id === 'string' ? file.quota_plugin_id : undefined,
  quotaProvider: String(file.quota_provider ?? file.provider ?? file.type ?? 'acme-ai'),
  authIndex: typeof file.auth_index === 'string' ? file.auth_index : '',
  authLabel: file.name,
  fileName: file.name,
  file,
  accountId: null,
  planType: null,
});

const emptyQuotaStores = (genericQuota: Record<string, GenericQuotaState>) => ({
  antigravityQuota: {},
  claudeQuota: {},
  codexQuota: {},
  kimiQuota: {},
  xaiQuota: {},
  genericQuota,
});

const makeCatalogPlugin = (
  id: string,
  runtimeGeneration: number,
  artifactSha256: string
) => ({
  id,
  path: `/plugins/${id}`,
  configured: true,
  registered: true,
  enabled: true,
  effectiveEnabled: true,
  supportsOAuth: false,
  logo: '',
  configFields: [],
  menus: [],
  metadata: null,
  runtimeGeneration,
  artifactSha256,
});

describe('OEC-00 generic quota state integrity & snapshot correctness', () => {
  beforeEach(() => {
    vi.useRealTimers();
    useQuotaStore.getState().clearQuotaCache();
    useQuotaStore.getState().activateQuotaCacheScope('scope-oec00');
    usePluginCatalogStore.setState({
      pluginsEnabled: false,
      plugins: [],
      manifestsByPluginId: {},
      status: 'idle',
      loaded: false,
      loading: false,
    });
    vi.mocked(pluginsApi.fetchQuota).mockReset();
  });

  describe('Group B (B01-B08): remainingFraction strict [0,1] parsing & partial loss metadata', () => {
    it('B01-B07: preserves 0, 0.6, 1 across camelCase/snake_case and rejects -0.3, 1.4, missing, NaN, Infinity, invalid strings', () => {
      const parsed = parseGenericQuotaResponse({
        groups: [
          {
            display_name: 'Chat',
            buckets: [
              { window: 'neg', remaining_fraction: -0.3 },
              { window: 'zero', remaining_fraction: 0 },
              { window: 'neg-zero', remainingFraction: -0 },
              { window: 'mid', remainingFraction: 0.6 },
              { window: 'full', remaining_fraction: 1 },
              { window: 'over', remaining_fraction: 1.4 },
              { window: 'missing' },
              { window: 'nan', remaining_fraction: Number.NaN },
              { window: 'inf', remaining_fraction: Number.POSITIVE_INFINITY },
              { window: 'ninf', remaining_fraction: Number.NEGATIVE_INFINITY },
              { window: 'str', remaining_fraction: 'not-a-number' },
            ],
          },
        ],
      });

      expect(parsed.ok).toBe(true);
      expect(parsed.meta.hadPartialLoss).toBe(true);
      expect(parsed.meta.droppedBucketCount).toBe(7);
      expect(parsed.data.groups).toHaveLength(1);
      expect(parsed.data.groups[0].buckets.map((b) => [b.window, b.remainingFraction])).toEqual([
        ['zero', 0],
        ['neg-zero', 0],
        ['mid', 0.6],
        ['full', 1],
      ]);
      expect(Object.is(parsed.data.groups[0].buckets[1].remainingFraction, 0)).toBe(true);
    });

    it('B01/B05/B06: payload with only out-of-range or invalid fractions returns ok=false with no fake 0% or 100%', () => {
      const parsed = parseGenericQuotaResponse({
        groups: [
          {
            displayName: 'Chat',
            buckets: [
              { window: 'neg', remainingFraction: -0.3 },
              { window: 'over', remainingFraction: 1.4 },
              { window: 'inf', remainingFraction: Number.POSITIVE_INFINITY },
            ],
          },
        ],
      });
      expect(parsed.ok).toBe(false);
      expect(parsed.meta.hadPartialLoss).toBe(true);
      expect(parsed.meta.droppedBucketCount).toBe(3);
    });

    it('B08: detects truncated/non-array sections, invalid resetTime (keeps valid fraction), and unidentifiable buckets', () => {
      const parsed = parseGenericQuotaResponse({
        subscription: 'invalid-sub-type',
        summary: [{ label: 'Unmappable Label Only', value: 42 }, { key: 'bad', value: 'NaN' }],
        groups: [
          {
            displayName: 'Chat',
            buckets: [
              { window: '5h', remainingFraction: 0.75, resetTime: 'not-a-valid-date' },
              { window: '', remainingFraction: 0.5 },
            ],
          },
        ],
      });
      expect(parsed.ok).toBe(true);
      expect(parsed.meta.invalidSubscription).toBe(true);
      expect(parsed.meta.droppedSummaryCount).toBe(1);
      expect(parsed.meta.unmappableSummaryCount).toBe(1);
      expect(parsed.meta.hasStablyMappableSummary).toBe(false);
      expect(parsed.meta.unidentifiableBucketCount).toBe(1);
      expect(parsed.meta.invalidResetTimeCount).toBe(1);
      expect(parsed.meta.hadPartialLoss).toBe(true);
      expect(parsed.data.groups[0].buckets[0].remainingFraction).toBe(0.75);
      expect(parsed.data.groups[0].buckets[1].stableIdentity).toBe(false);
      expect(parsed.data.summary[0].stableIdentity).toBe(false);
    });
  });

  describe('Group A (A01-A12): inventory completeness, summary mapping, partial loss, and expiry', () => {
    it('A01/A03/A11: weekly 60% -> two subscription-only refreshes preserve 60% at original timestamp without writing snapshots -> later window refresh recovers cleanly', async () => {
      vi.useFakeTimers();
      vi.setSystemTime(new Date('2027-01-02T10:00:00Z'));
      const t1 = Date.now();
      const file = makePluginFile();
      const storeKey = getQuotaCredentialStoreKey(file);

      vi.mocked(pluginsApi.fetchQuota).mockResolvedValueOnce({
        subscription: { plan: 'free', tierName: 'Free' },
        groups: [{ displayName: 'Chat', buckets: [{ window: 'weekly', remainingFraction: 0.6 }] }],
      });
      const r1 = await refreshGenericPluginQuota({
        file,
        pluginId: 'plugin-a',
        provider: 'acme-ai',
        setQuota: useQuotaStore.getState().setGenericQuota,
        t,
        isCurrent: () => true,
      });
      expect(r1?.status).toBe('success');
      expect(r1?.state.quotaInventoryObserved).toBe(false);

      // Two consecutive subscription-only refreshes (A01)
      for (const offsetMin of [5, 10]) {
        vi.setSystemTime(new Date(t1 + offsetMin * 60_000));
        vi.mocked(pluginsApi.fetchQuota).mockResolvedValueOnce({
          subscription: { plan: 'pro', tierName: 'Pro' },
        });
        const rSub = await refreshGenericPluginQuota({
          file,
          pluginId: 'plugin-a',
          provider: 'acme-ai',
          setQuota: useQuotaStore.getState().setGenericQuota,
          t,
          isCurrent: () => true,
          currentState: useQuotaStore.getState().genericQuota[storeKey],
        });
        expect(rSub?.status).toBe('success');

        const state = useQuotaStore.getState().genericQuota[storeKey];
        expect(state.subscription?.tierName).toBe('Pro');
        expect(state.groups[0].buckets[0].remainingFraction).toBe(0.6);
        expect(state.fetchedAtMs).toBe(t1);
        expect(state.latestPersistableObservationAtMs).toBeNull();

        const [row] = buildAccountRows([file], emptyQuotaStores(useQuotaStore.getState().genericQuota));
        // Both single-row helper AND summary sync path produce ZERO write entries!
        expect(
          buildGenericQuotaSnapshotWriteEntriesForRow({ row, state, locale: 'en-US', t })
        ).toEqual([]);
        expect(resolveGenericQuotaSnapshotObservation(row, state)).toBeUndefined();
      }

      // A03: Subsequent valid window refresh resumes partial write cleanly
      vi.setSystemTime(new Date(t1 + 15 * 60_000));
      const t4 = Date.now();
      vi.mocked(pluginsApi.fetchQuota).mockResolvedValueOnce({
        groups: [{ displayName: 'Chat', buckets: [{ window: 'weekly', remainingFraction: 0.45 }] }],
      });
      const r4 = await refreshGenericPluginQuota({
        file,
        pluginId: 'plugin-a',
        provider: 'acme-ai',
        setQuota: useQuotaStore.getState().setGenericQuota,
        t,
        isCurrent: () => true,
        currentState: useQuotaStore.getState().genericQuota[storeKey],
      });
      expect(r4?.status).toBe('success');
      const state4 = useQuotaStore.getState().genericQuota[storeKey];
      expect(state4.subscription?.tierName).toBe('Pro');
      expect(state4.fetchedAtMs).toBe(t4);
      const [row4] = buildAccountRows([file], emptyQuotaStores(useQuotaStore.getState().genericQuota));
      const entries4 = buildGenericQuotaSnapshotWriteEntriesForRow({
        row: row4,
        state: state4,
        locale: 'en-US',
        t,
      });
      expect(entries4).toHaveLength(1);
      expect(entries4[0].observation?.inventory_mode).toBe('partial');
      expect(entries4[0].windows).toHaveLength(1);
      expect(entries4[0].windows[0].remaining_percent).toBe(45);
    });

    it('A02/A11/F01/F08: existing A+B windows followed by only-A refresh writes partial [A] only and retains B at original timestamp across both single-row and summary paths', async () => {
      vi.useFakeTimers();
      vi.setSystemTime(new Date('2027-01-02T10:00:00Z'));
      const t1 = Date.now();
      const file = makePluginFile();
      const storeKey = getQuotaCredentialStoreKey(file);

      vi.mocked(pluginsApi.fetchQuota).mockResolvedValueOnce({
        groups: [
          {
            displayName: 'Chat',
            buckets: [
              { window: '5h', remainingFraction: 0.4 },
              { window: 'weekly', remainingFraction: 0.7 },
            ],
          },
        ],
      });
      await refreshGenericPluginQuota({
        file,
        pluginId: 'plugin-a',
        provider: 'acme-ai',
        setQuota: useQuotaStore.getState().setGenericQuota,
        t,
        isCurrent: () => true,
      });

      vi.setSystemTime(new Date('2027-01-02T10:10:00Z'));
      const t2 = Date.now();
      vi.mocked(pluginsApi.fetchQuota).mockResolvedValueOnce({
        groups: [{ displayName: 'Chat', buckets: [{ window: '5h', remainingFraction: 0 }] }],
      });
      await refreshGenericPluginQuota({
        file,
        pluginId: 'plugin-a',
        provider: 'acme-ai',
        setQuota: useQuotaStore.getState().setGenericQuota,
        t,
        isCurrent: () => true,
        currentState: useQuotaStore.getState().genericQuota[storeKey],
      });

      const state = useQuotaStore.getState().genericQuota[storeKey];
      const displayWindows = buildGenericQuotaDisplayWindows(state, { locale: 'en-US', t });
      const byKey = new Map(displayWindows.map((w) => [w.key, w]));
      expect(byKey.get('generic:bucket:Chat:5h')?.remainingPercent).toBe(0);
      expect(byKey.get('generic:bucket:Chat:5h')?.observedAtMs).toBe(t2);
      expect(byKey.get('generic:bucket:Chat:weekly')?.remainingPercent).toBe(70);
      expect(byKey.get('generic:bucket:Chat:weekly')?.observedAtMs).toBe(t1);

      const [row] = buildAccountRows([file], emptyQuotaStores(useQuotaStore.getState().genericQuota));
      const singleRowEntries = buildGenericQuotaSnapshotWriteEntriesForRow({
        row,
        state,
        locale: 'en-US',
        t,
      });
      const summarySyncEntries = buildAccountQuotaSnapshotWriteEntries(
        [row],
        new Map([[row.selectionKey, buildAccountQuotaWindowDefinitions(displayWindows)]]),
        {
          getGenericQuota: () => state,
          getObservation: () => resolveGenericQuotaSnapshotObservation(row, state),
        }
      );

      // F01: Single-row and summary paths produce identical partial entries containing ONLY newly observed [5h].
      expect(singleRowEntries).toEqual(summarySyncEntries);
      expect(singleRowEntries).toHaveLength(1);
      expect(singleRowEntries[0].observation?.inventory_mode).toBe('partial');
      expect(singleRowEntries[0].observation?.observed_at_ms).toBe(t2);
      expect(singleRowEntries[0].windows.map((w) => w.provider_window_id)).toEqual([
        'generic:bucket:Chat:5h',
      ]);
    });

    it('A04/A05: stably-mappable summary writes partial; unmappable label-only summary updates display only without advancing old bucket timestamp or writing snapshots', async () => {
      vi.useFakeTimers();
      vi.setSystemTime(new Date('2027-01-02T10:00:00Z'));
      const t1 = Date.now();
      const file = makePluginFile();
      const storeKey = getQuotaCredentialStoreKey(file);

      // Seed bucket at t1
      vi.mocked(pluginsApi.fetchQuota).mockResolvedValueOnce({
        groups: [{ displayName: 'Chat', buckets: [{ window: 'weekly', remainingFraction: 0.6 }] }],
      });
      await refreshGenericPluginQuota({
        file,
        pluginId: 'plugin-a',
        provider: 'acme-ai',
        setQuota: useQuotaStore.getState().setGenericQuota,
        t,
        isCurrent: () => true,
      });

      // A05: Unmappable label-only summary at t2
      vi.setSystemTime(new Date('2027-01-02T10:05:00Z'));
      vi.mocked(pluginsApi.fetchQuota).mockResolvedValueOnce({
        summary: [{ label: 'Bonus Credits', value: 99 }],
      });
      await refreshGenericPluginQuota({
        file,
        pluginId: 'plugin-a',
        provider: 'acme-ai',
        setQuota: useQuotaStore.getState().setGenericQuota,
        t,
        isCurrent: () => true,
        currentState: useQuotaStore.getState().genericQuota[storeKey],
      });
      const stateUnmappable = useQuotaStore.getState().genericQuota[storeKey];
      expect(stateUnmappable.summary).toHaveLength(1);
      expect(stateUnmappable.summary[0].stableIdentity).toBe(false);
      expect(stateUnmappable.fetchedAtMs).toBe(t1);
      expect(stateUnmappable.latestPersistableObservationAtMs).toBeNull();
      const [rowUnmappable] = buildAccountRows(
        [file],
        emptyQuotaStores(useQuotaStore.getState().genericQuota)
      );
      expect(
        buildGenericQuotaSnapshotWriteEntriesForRow({
          row: rowUnmappable,
          state: stateUnmappable,
          locale: 'en-US',
          t,
        })
      ).toEqual([]);

      // A04: Stably-mappable summary (explicit key) at t3 writes ONLY that summary as partial
      vi.setSystemTime(new Date('2027-01-02T10:10:00Z'));
      const t3 = Date.now();
      vi.mocked(pluginsApi.fetchQuota).mockResolvedValueOnce({
        summary: [{ key: 'balance', label: 'Balance', value: 12.5, format: 'currency', currency: 'USD' }],
      });
      await refreshGenericPluginQuota({
        file,
        pluginId: 'plugin-a',
        provider: 'acme-ai',
        setQuota: useQuotaStore.getState().setGenericQuota,
        t,
        isCurrent: () => true,
        currentState: useQuotaStore.getState().genericQuota[storeKey],
      });
      const stateMappable = useQuotaStore.getState().genericQuota[storeKey];
      expect(stateMappable.latestPersistableObservationAtMs).toBe(t3);
      const [rowMappable] = buildAccountRows(
        [file],
        emptyQuotaStores(useQuotaStore.getState().genericQuota)
      );
      const entriesMappable = buildGenericQuotaSnapshotWriteEntriesForRow({
        row: rowMappable,
        state: stateMappable,
        locale: 'en-US',
        t,
      });
      expect(entriesMappable).toHaveLength(1);
      expect(entriesMappable[0].observation?.inventory_mode).toBe('partial');
      expect(entriesMappable[0].windows.map((w) => w.provider_window_id)).toEqual([
        'generic:summary:balance',
      ]);
    });

    it('A06/A07: empty object, null, all-invalid, and upstream failure preserve same-source valid quota & original timestamp, surface error, and write zero snapshots', async () => {
      vi.useFakeTimers();
      vi.setSystemTime(new Date('2027-01-02T10:00:00Z'));
      const t1 = Date.now();
      const file = makePluginFile();
      const storeKey = getQuotaCredentialStoreKey(file);

      vi.mocked(pluginsApi.fetchQuota).mockResolvedValueOnce({
        groups: [{ displayName: 'Chat', buckets: [{ window: 'weekly', remainingFraction: 0.6 }] }],
      });
      await refreshGenericPluginQuota({
        file,
        pluginId: 'plugin-a',
        provider: 'acme-ai',
        setQuota: useQuotaStore.getState().setGenericQuota,
        t,
        isCurrent: () => true,
      });

      const failures: Array<() => void> = [
        () => vi.mocked(pluginsApi.fetchQuota).mockResolvedValueOnce({}),
        () => vi.mocked(pluginsApi.fetchQuota).mockResolvedValueOnce(null),
        () =>
          vi.mocked(pluginsApi.fetchQuota).mockResolvedValueOnce({
            groups: [{ displayName: 'Chat', buckets: [{ window: 'w', remainingFraction: 1.5 }] }],
          }),
        () =>
          vi
            .mocked(pluginsApi.fetchQuota)
            .mockRejectedValueOnce(Object.assign(new Error('502 Bad Gateway'), { status: 502 })),
      ];

      for (let i = 0; i < failures.length; i += 1) {
        vi.setSystemTime(new Date(t1 + (i + 1) * 60_000));
        failures[i]();
        const res = await refreshGenericPluginQuota({
          file,
          pluginId: 'plugin-a',
          provider: 'acme-ai',
          setQuota: useQuotaStore.getState().setGenericQuota,
          t,
          isCurrent: () => true,
          currentState: useQuotaStore.getState().genericQuota[storeKey],
        });
        expect(res?.status).toBe('error');
        const state = useQuotaStore.getState().genericQuota[storeKey];
        expect(state.groups[0].buckets[0].remainingFraction).toBe(0.6);
        expect(state.fetchedAtMs).toBe(t1);
        expect(state.error).toBeTruthy();

        const stores = emptyQuotaStores(useQuotaStore.getState().genericQuota);
        const summary = resolveAccountQuota(file, stores);
        expect(summary.remainingPercent).toBe(60);
        expect(summary.fetchedAtMs).toBe(t1);
        expect(summary.error).toBeTruthy();

        const [row] = buildAccountRows([file], stores);
        expect(
          buildGenericQuotaSnapshotWriteEntriesForRow({ row, state, locale: 'en-US', t })
        ).toEqual([]);
      }
    });

    it('A08/A09/A10: mixed valid + invalid + colliding buckets keeps only valid unambiguous bucket in partial snapshot', async () => {
      vi.useFakeTimers();
      vi.setSystemTime(new Date('2027-01-02T10:00:00Z'));
      const file = makePluginFile();
      const storeKey = getQuotaCredentialStoreKey(file);

      vi.mocked(pluginsApi.fetchQuota).mockResolvedValueOnce({
        groups: [
          {
            displayName: 'Chat',
            buckets: [
              { window: '5h', remainingFraction: 0.2 },
              { window: '5h', remainingFraction: 0.3 }, // colliding identity (A09)
              { window: 'bad', remainingFraction: -0.1 }, // invalid fraction (A08)
              { window: 'weekly', remainingFraction: 0.8 }, // valid unambiguous (A10)
            ],
          },
        ],
      });
      await refreshGenericPluginQuota({
        file,
        pluginId: 'plugin-a',
        provider: 'acme-ai',
        setQuota: useQuotaStore.getState().setGenericQuota,
        t,
        isCurrent: () => true,
      });

      const state = useQuotaStore.getState().genericQuota[storeKey];
      expect(state.hasPartialParseLoss).toBe(true);
      const [row] = buildAccountRows([file], emptyQuotaStores(useQuotaStore.getState().genericQuota));
      const entries = buildGenericQuotaSnapshotWriteEntriesForRow({
        row,
        state,
        locale: 'en-US',
        t,
      });
      expect(entries).toHaveLength(1);
      expect(entries[0].observation?.inventory_mode).toBe('partial');
      expect(entries[0].windows.map((w) => w.provider_window_id)).toEqual([
        'generic:bucket:Chat:weekly',
      ]);
      expect(entries[0].windows[0].remaining_percent).toBe(80);
    });

    it('A12: retained old window expires normally at its original resetAtMs despite later subscription-only refresh', async () => {
      vi.useFakeTimers();
      const t1 = Date.parse('2027-01-02T10:00:00Z');
      const resetAt = '2027-01-02T11:00:00Z';
      vi.setSystemTime(t1);
      const file = makePluginFile();
      const storeKey = getQuotaCredentialStoreKey(file);

      vi.mocked(pluginsApi.fetchQuota).mockResolvedValueOnce({
        groups: [
          {
            displayName: 'Chat',
            buckets: [{ window: '5h', remainingFraction: 0.5, resetTime: resetAt }],
          },
        ],
      });
      await refreshGenericPluginQuota({
        file,
        pluginId: 'plugin-a',
        provider: 'acme-ai',
        setQuota: useQuotaStore.getState().setGenericQuota,
        t,
        isCurrent: () => true,
      });

      // Subscription-only update AFTER resetAt has elapsed
      const tAfterExpiry = Date.parse('2027-01-02T12:00:00Z');
      vi.setSystemTime(tAfterExpiry);
      vi.mocked(pluginsApi.fetchQuota).mockResolvedValueOnce({
        subscription: { plan: 'pro', tierName: 'Pro' },
      });
      await refreshGenericPluginQuota({
        file,
        pluginId: 'plugin-a',
        provider: 'acme-ai',
        setQuota: useQuotaStore.getState().setGenericQuota,
        t,
        isCurrent: () => true,
        currentState: useQuotaStore.getState().genericQuota[storeKey],
      });

      const state = useQuotaStore.getState().genericQuota[storeKey];
      const windows = buildGenericQuotaDisplayWindows(state, {
        locale: 'en-US',
        t,
        nowMs: tAfterExpiry,
      });
      const definitions = buildAccountQuotaWindowDefinitions(windows, tAfterExpiry);
      expect(definitions).toHaveLength(1);
      expect(definitions[0].observedAtMs).toBe(t1);
      expect(definitions[0].stale).toBe(true);
    });
  });

  describe('Group C (C01-C10): source isolation, cache attribution, and runtime_only protection', () => {
    it('C02/C03: plugin-a (60%) -> switch to plugin-b -> plugin-b failure inherits nothing; plugin-b success replaces cleanly across Accounts & Monitoring', async () => {
      const fileA = makePluginFile({ quota_plugin_id: 'plugin-a' });
      const fileB = makePluginFile({ quota_plugin_id: 'plugin-b' });
      const storeKey = getQuotaCredentialStoreKey(fileA);

      vi.mocked(pluginsApi.fetchQuota).mockResolvedValueOnce({
        subscription: { plan: 'pro', tierName: 'Pro-A' },
        groups: [{ displayName: 'Chat', buckets: [{ window: 'weekly', remainingFraction: 0.6 }] }],
      });
      await refreshGenericPluginQuota({
        file: fileA,
        pluginId: 'plugin-a',
        provider: 'acme-ai',
        setQuota: useQuotaStore.getState().setGenericQuota,
        t,
        isCurrent: () => true,
      });

      // Before refreshing B: Accounts list, Accounts detail, Display windows, and Monitoring all reject A's cache for B.
      const storesBeforeB = emptyQuotaStores(useQuotaStore.getState().genericQuota);
      expect(resolveAccountQuota(fileB, storesBeforeB).remainingPercent).toBeNull();
      const [rowB] = buildAccountRows([fileB], storesBeforeB);
      expect(
        buildAccountQuotaDisplayWindows(rowB, {
          stores: storesBeforeB,
          translateQuotaWindowLabel: (label) => label ?? '',
          t,
        })
      ).toEqual([]);
      expect(buildCachedAccountQuotaEntry(makeMonitoringTarget(fileB), storesBeforeB, t)).toBeNull();
      expect(
        buildAccountQuotaEntryFromProviderState(
          makeMonitoringTarget(fileB),
          useQuotaStore.getState().genericQuota[storeKey],
          t
        )
      ).toBeNull();

      // C02: Plugin B returns {} -> fails with ZERO inherited state from A
      vi.mocked(pluginsApi.fetchQuota).mockResolvedValueOnce({});
      const resFailB = await refreshGenericPluginQuota({
        file: fileB,
        pluginId: 'plugin-b',
        provider: 'acme-ai',
        setQuota: useQuotaStore.getState().setGenericQuota,
        t,
        isCurrent: () => true,
        currentState: useQuotaStore.getState().genericQuota[storeKey],
      });
      expect(resFailB?.status).toBe('error');
      const stateFailB = useQuotaStore.getState().genericQuota[storeKey];
      expect(stateFailB.pluginId).toBe('plugin-b');
      expect(stateFailB.groups).toEqual([]);
      expect(stateFailB.summary).toEqual([]);
      expect(stateFailB.subscription).toBeNull();
      expect(stateFailB.fetchedAtMs).toBeUndefined();

      // C03: Plugin B succeeds -> displays 85% cleanly under Accounts & Monitoring
      vi.mocked(pluginsApi.fetchQuota).mockResolvedValueOnce({
        subscription: { plan: 'enterprise', tierName: 'Ent-B' },
        groups: [{ displayName: 'Chat', buckets: [{ window: 'weekly', remainingFraction: 0.85 }] }],
      });
      const resOkB = await refreshGenericPluginQuota({
        file: fileB,
        pluginId: 'plugin-b',
        provider: 'acme-ai',
        setQuota: useQuotaStore.getState().setGenericQuota,
        t,
        isCurrent: () => true,
        currentState: useQuotaStore.getState().genericQuota[storeKey],
      });
      expect(resOkB?.status).toBe('success');
      const storesAfterB = emptyQuotaStores(useQuotaStore.getState().genericQuota);
      expect(resolveAccountQuota(fileB, storesAfterB).remainingPercent).toBe(85);
      const monB = buildCachedAccountQuotaEntry(makeMonitoringTarget(fileB), storesAfterB, t);
      expect(monB?.windows[0].remainingPercent).toBe(85);
    });

    it('C04/C05/C06/C07/C08/C09/C10: isolates auth_index, credentials, connections, binding removal, legacy cache, runtime revision, and runtime_only', async () => {
      const file1 = makePluginFile({ name: 'same.json', auth_index: 'auth-1' });
      const fileSameNameDiffIndex = makePluginFile({ name: 'same.json', auth_index: 'auth-2' });
      const fileOtherCred = makePluginFile({ name: 'other.json', auth_index: 'auth-3' });
      const fileUnbound = makePluginFile({
        name: 'same.json',
        auth_index: 'auth-1',
        supports_quota: false,
        quota_plugin_id: undefined,
      });
      const fileRuntimeOnly = makePluginFile({
        name: 'runtime.json',
        auth_index: 'auth-rt',
        runtime_only: true,
      });

      usePluginCatalogStore.setState({
        pluginsEnabled: true,
        plugins: [makeCatalogPlugin('plugin-a', 1, 'a'.repeat(64))],
        loaded: true,
        status: 'loaded',
      });

      vi.mocked(pluginsApi.fetchQuota).mockResolvedValueOnce({
        groups: [{ displayName: 'Chat', buckets: [{ window: '5h', remainingFraction: 0.7 }] }],
      });
      await refreshGenericPluginQuota({
        file: file1,
        pluginId: 'plugin-a',
        provider: 'acme-ai',
        setQuota: useQuotaStore.getState().setGenericQuota,
        t,
        isCurrent: () => true,
      });

      const stores = emptyQuotaStores(useQuotaStore.getState().genericQuota);
      expect(resolveAccountQuota(file1, stores).remainingPercent).toBe(70);
      // C04: same name, different auth_index
      expect(resolveAccountQuota(fileSameNameDiffIndex, stores).remainingPercent).toBeNull();
      // C05: same plugin, different credential
      expect(resolveAccountQuota(fileOtherCred, stores).remainingPercent).toBeNull();
      // C07: plugin binding removed
      expect(resolveAccountQuota(fileUnbound, stores).remainingPercent).toBeNull();

      // C09: plugin runtimeGeneration changes 1 -> 2
      usePluginCatalogStore.setState({
        plugins: [makeCatalogPlugin('plugin-a', 2, 'b'.repeat(64))],
      });
      expect(resolveAccountQuota(file1, stores).remainingPercent).toBeNull();

      // C06: different management connection clears cache
      usePluginCatalogStore.setState({
        plugins: [makeCatalogPlugin('plugin-a', 1, 'a'.repeat(64))],
      });
      useQuotaStore.getState().activateQuotaCacheScope('scope-other-connection');
      expect(useQuotaStore.getState().genericQuota).toEqual({});

      // C08: legacy cache missing pluginId/provider rejected
      const legacyStoreKey = getQuotaCredentialStoreKey(file1);
      const legacyState: GenericQuotaState = {
        ...buildQuotaCredentialIdentity(file1),
        status: 'success',
        groups: [{ displayName: 'Chat', buckets: [{ window: '5h', remainingFraction: 0.5 }] }],
        summary: [],
        fetchedAtMs: 1_000,
      };
      expect(
        resolveAccountQuota(file1, emptyQuotaStores({ [legacyStoreKey]: legacyState }))
          .remainingPercent
      ).toBeNull();

      // C10: runtime_only credential cannot query quota
      const rtResult = await refreshGenericPluginQuota({
        file: fileRuntimeOnly,
        pluginId: 'plugin-a',
        provider: 'acme-ai',
        setQuota: useQuotaStore.getState().setGenericQuota,
        t,
        isCurrent: () => true,
      });
      expect(rtResult).toBeNull();
      expect(pluginsApi.fetchQuota).toHaveBeenCalledTimes(1);
    });
  });

  describe('Group D (D01-D09): in-flight race conditions and late responses', () => {
    it('D01/D02/D03: A in-flight -> switch to B -> late A success or failure cannot overwrite B or empty state', async () => {
      const fileA = makePluginFile({ quota_plugin_id: 'plugin-a' });
      const fileB = makePluginFile({ quota_plugin_id: 'plugin-b' });
      const storeKey = getQuotaCredentialStoreKey(fileA);
      let activeFile = fileA;
      const resolveCurrentBinding = () => resolveGenericQuotaBinding(activeFile);

      const reqA = deferred<unknown>();
      const reqB = deferred<unknown>();
      vi.mocked(pluginsApi.fetchQuota)
        .mockReturnValueOnce(reqA.promise)
        .mockReturnValueOnce(reqB.promise);

      const promiseA = refreshGenericPluginQuota({
        file: fileA,
        pluginId: 'plugin-a',
        provider: 'acme-ai',
        setQuota: useQuotaStore.getState().setGenericQuota,
        t,
        isCurrent: () => true,
        resolveCurrentBinding,
      });

      // Switch to B and complete B first (D03)
      activeFile = fileB;
      const promiseB = refreshGenericPluginQuota({
        file: fileB,
        pluginId: 'plugin-b',
        provider: 'acme-ai',
        setQuota: useQuotaStore.getState().setGenericQuota,
        t,
        isCurrent: () => true,
        resolveCurrentBinding,
      });

      reqB.resolve({
        groups: [{ displayName: 'Chat', buckets: [{ window: '5h', remainingFraction: 0.9 }] }],
      });
      const resB = await promiseB;
      expect(resB?.status).toBe('success');

      // Now late A resolves with 0.1 -> MUST be discarded!
      reqA.resolve({
        groups: [{ displayName: 'Chat', buckets: [{ window: '5h', remainingFraction: 0.1 }] }],
      });
      expect(await promiseA).toBeNull();
      expect(useQuotaStore.getState().genericQuota[storeKey].pluginId).toBe('plugin-b');
      expect(useQuotaStore.getState().genericQuota[storeKey].groups[0].buckets[0].remainingFraction).toBe(0.9);

      // D02: Late A failure when switched to B without refreshing B must also be discarded!
      const reqA2 = deferred<unknown>();
      activeFile = fileA;
      vi.mocked(pluginsApi.fetchQuota).mockReturnValueOnce(reqA2.promise);
      const promiseA2 = refreshGenericPluginQuota({
        file: fileA,
        pluginId: 'plugin-a',
        provider: 'acme-ai',
        setQuota: useQuotaStore.getState().setGenericQuota,
        t,
        isCurrent: () => true,
        resolveCurrentBinding,
      });
      activeFile = fileB;
      reqA2.reject(new Error('late A boom'));
      expect(await promiseA2).toBeNull();
    });

    it('D04: A -> B -> A rapid switch invalidates first A request before it resolves', async () => {
      const fileA = makePluginFile({ quota_plugin_id: 'plugin-a' });
      const storeKey = getQuotaCredentialStoreKey(fileA);
      const reqA1 = deferred<unknown>();
      vi.mocked(pluginsApi.fetchQuota).mockReturnValueOnce(reqA1.promise);

      const p1 = refreshGenericPluginQuota({
        file: fileA,
        pluginId: 'plugin-a',
        provider: 'acme-ai',
        setQuota: useQuotaStore.getState().setGenericQuota,
        t,
        isCurrent: () => true,
      });

      // Binding transitioned A -> B -> A (invalidated by AccountsPage / Monitoring effect)
      invalidateGenericQuotaRefresh(storeKey);

      reqA1.resolve({
        groups: [{ displayName: 'Chat', buckets: [{ window: '5h', remainingFraction: 0.25 }] }],
      });
      expect(await p1).toBeNull();
      expect(useQuotaStore.getState().genericQuota[storeKey]?.status).not.toBe('success');
    });

    it('D05/D06: logout or connection switch while request is in flight discards late response and never rebuilds cache', async () => {
      const file = makePluginFile();
      const storeKey = getQuotaCredentialStoreKey(file);

      // D05: Logout (clearQuotaCache)
      const req1 = deferred<unknown>();
      vi.mocked(pluginsApi.fetchQuota).mockReturnValueOnce(req1.promise);
      const p1 = refreshGenericPluginQuota({
        file,
        pluginId: 'plugin-a',
        provider: 'acme-ai',
        setQuota: useQuotaStore.getState().setGenericQuota,
        t,
        isCurrent: () => true,
      });
      useQuotaStore.getState().clearQuotaCache();
      req1.resolve({
        groups: [{ displayName: 'Chat', buckets: [{ window: '5h', remainingFraction: 0.8 }] }],
      });
      expect(await p1).toBeNull();
      expect(useQuotaStore.getState().genericQuota[storeKey]).toBeUndefined();

      // D06: Connection switch (activateQuotaCacheScope)
      const req2 = deferred<unknown>();
      vi.mocked(pluginsApi.fetchQuota).mockReturnValueOnce(req2.promise);
      const p2 = refreshGenericPluginQuota({
        file,
        pluginId: 'plugin-a',
        provider: 'acme-ai',
        setQuota: useQuotaStore.getState().setGenericQuota,
        t,
        isCurrent: () => true,
      });
      useQuotaStore.getState().activateQuotaCacheScope('scope-new-server');
      req2.resolve({
        groups: [{ displayName: 'Chat', buckets: [{ window: '5h', remainingFraction: 0.7 }] }],
      });
      expect(await p2).toBeNull();
      expect(useQuotaStore.getState().genericQuota[storeKey]).toBeUndefined();
    });

    it('D07/D08/D09: overlapping single-row/batch refresh and mid-flight runtimeGeneration change discard stale responses', async () => {
      const file = makePluginFile();
      const storeKey = getQuotaCredentialStoreKey(file);

      // D07/D08: Request 1 superseded by Request 2
      const req1 = deferred<unknown>();
      const req2 = deferred<unknown>();
      vi.mocked(pluginsApi.fetchQuota)
        .mockReturnValueOnce(req1.promise)
        .mockReturnValueOnce(req2.promise);

      const p1 = refreshGenericPluginQuota({
        file,
        pluginId: 'plugin-a',
        provider: 'acme-ai',
        setQuota: useQuotaStore.getState().setGenericQuota,
        t,
        isCurrent: () => true,
      });
      const p2 = refreshGenericPluginQuota({
        file,
        pluginId: 'plugin-a',
        provider: 'acme-ai',
        setQuota: useQuotaStore.getState().setGenericQuota,
        t,
        isCurrent: () => true,
      });
      req2.resolve({
        groups: [{ displayName: 'Chat', buckets: [{ window: '5h', remainingFraction: 0.95 }] }],
      });
      expect((await p2)?.status).toBe('success');
      req1.resolve({
        groups: [{ displayName: 'Chat', buckets: [{ window: '5h', remainingFraction: 0.05 }] }],
      });
      expect(await p1).toBeNull();
      expect(useQuotaStore.getState().genericQuota[storeKey].groups[0].buckets[0].remainingFraction).toBe(0.95);

      // D09: Runtime revision changes mid-flight
      usePluginCatalogStore.setState({
        pluginsEnabled: true,
        plugins: [makeCatalogPlugin('plugin-a', 1, 'a'.repeat(64))],
        loaded: true,
        status: 'loaded',
      });
      const req3 = deferred<unknown>();
      vi.mocked(pluginsApi.fetchQuota).mockReturnValueOnce(req3.promise);
      const p3 = refreshGenericPluginQuota({
        file,
        pluginId: 'plugin-a',
        provider: 'acme-ai',
        setQuota: useQuotaStore.getState().setGenericQuota,
        t,
        isCurrent: () => true,
      });
      usePluginCatalogStore.setState({
        plugins: [makeCatalogPlugin('plugin-a', 2, 'b'.repeat(64))],
      });
      req3.resolve({
        groups: [{ displayName: 'Chat', buckets: [{ window: '5h', remainingFraction: 0.5 }] }],
      });
      expect(await p3).toBeNull();
    });
  });

  describe('Group F (F02/F03): Accounts list, Accounts detail, and Monitoring source consistency', () => {
    it('F02/F03: list, detail view model, and monitoring all show identical scoped quota and hide mismatched plugin cache', async () => {
      const file = makePluginFile({ quota_plugin_id: 'plugin-a' });
      vi.mocked(pluginsApi.fetchQuota).mockResolvedValueOnce({
        subscription: { plan: 'pro', tierName: 'Pro' },
        groups: [{ displayName: 'Chat', buckets: [{ window: 'weekly', remainingFraction: 0.65 }] }],
      });
      await refreshGenericPluginQuota({
        file,
        pluginId: 'plugin-a',
        provider: 'acme-ai',
        setQuota: useQuotaStore.getState().setGenericQuota,
        t,
        isCurrent: () => true,
      });

      const stores = emptyQuotaStores(useQuotaStore.getState().genericQuota);
      const [row] = buildAccountRows([file], stores);
      const displayWindows = buildAccountQuotaDisplayWindows(row, {
        stores,
        translateQuotaWindowLabel: (label) => label ?? '',
        t,
      });
      const detail = buildAccountDetailViewModel(row, {
        t,
        quotaWindows: displayWindows,
        genericQuota: useQuotaStore.getState().genericQuota[getQuotaCredentialStoreKey(file)],
      });
      const monitoringEntry = buildCachedAccountQuotaEntry(makeMonitoringTarget(file), stores, t);

      expect(row.quota.remainingPercent).toBe(65);
      expect(displayWindows[0].remainingPercent).toBe(65);
      expect(detail.quota.windows[0].remainingPercent).toBe(65);
      expect(monitoringEntry?.windows[0].remainingPercent).toBe(65);
    });

    it('Review regressions: legacy cache promotion, same-tick merge, offset drift, quota_provider change, persisted snapshot filtering, and Monitoring targetKey revision', () => {
      const fileA = makePluginFile({ quota_plugin_id: 'plugin-a', quota_provider: 'acme-ai' });
      const storeKey = getQuotaCredentialStoreKey(fileA);
      const bindingA = resolveGenericQuotaBinding(fileA)!;

      // 1. Legacy cached state (t1, no per-bucket observedAtMs) followed by keyed summary at t2:
      //    old buckets must keep t1 & explicit null offset and NEVER enter t2 snapshot writes;
      //    same-millisecond tick writes must also isolate retained windows.
      const t1 = 1_774_000_000_000;
      const t2 = t1 + 60_000;
      const legacyState: GenericQuotaState = {
        authFileKey: storeKey,
        authFileName: fileA.name,
        authIndex: 'auth-acme-1',
        authFileIdentityVerified: true,
        status: 'success',
        pluginId: 'plugin-a',
        provider: 'acme-ai',
        subscription: null,
        summary: [{ key: 'legacy-credit', label: 'Legacy Credit', value: 10 }],
        groups: [
          {
            displayName: 'Chat',
            buckets: [
              {
                window: 'weekly',
                remainingFraction: 0.6,
                resetTime: '2027-01-09T00:00:00Z',
              },
            ],
          },
        ],
        serverTimeOffsetMs: null,
        fetchedAtMs: t1,
      };

      const [rowA] = buildAccountRows([fileA], emptyQuotaStores({}));
      expect(resolveGenericQuotaSnapshotObservation(rowA, legacyState, bindingA)).toBeUndefined();

      const parsedSummaryOnly = parseGenericQuotaResponse(
        {
          summary: [{ key: 'balance', label: 'Balance', value: 42 }],
          serverTimeOffsetMs: 3_600_000,
        },
        { pluginId: 'plugin-a', provider: 'acme-ai' }
      );
      expect(parsedSummaryOnly.ok).toBe(true);
      if (!parsedSummaryOnly.ok) throw new Error('expected ok');

      const mergedAtT2 = mergeGenericQuotaObservation({
        previousState: legacyState,
        binding: bindingA,
        parseResult: parsedSummaryOnly,
        observedAtMs: t2,
      });
      expect(mergedAtT2.groups[0]?.buckets[0]?.observedAtMs).toBe(t1);
      expect(mergedAtT2.groups[0]?.buckets[0]?.serverTimeOffsetMs).toBeNull();
      expect(mergedAtT2.latestPersistableWindowKeys).toEqual(['generic:summary:balance']);

      const writesAtT2 = buildGenericQuotaSnapshotWriteEntriesForRow({
        row: rowA,
        state: mergedAtT2,
        binding: bindingA,
        locale: 'en',
        t,
      });
      expect(writesAtT2).toHaveLength(1);
      expect(writesAtT2[0]?.windows.map((w) => w.provider_window_id)).toEqual([
        'generic:summary:balance',
      ]);

      // Same-millisecond tick: bucket-only refresh at exact same timestamp t2 must NOT include retained summary
      const parsedBucketSameTick = parseGenericQuotaResponse(
        {
          groups: [{ displayName: 'Chat', buckets: [{ window: '5h', remainingFraction: 0.9 }] }],
        },
        { pluginId: 'plugin-a', provider: 'acme-ai' }
      );
      if (!parsedBucketSameTick.ok) throw new Error('expected ok');
      const mergedSameTick = mergeGenericQuotaObservation({
        previousState: mergedAtT2,
        binding: bindingA,
        parseResult: parsedBucketSameTick,
        observedAtMs: t2,
      });
      expect(mergedSameTick.latestPersistableWindowKeys).toEqual(['generic:bucket:Chat:5h']);
      const writesSameTick = buildGenericQuotaSnapshotWriteEntriesForRow({
        row: rowA,
        state: mergedSameTick,
        binding: bindingA,
        locale: 'en',
        t,
      });
      expect(writesSameTick[0]?.windows.map((w) => w.provider_window_id)).toEqual([
        'generic:bucket:Chat:5h',
      ]);

      // Limiting bucket in summary (weekly 60% from t1 vs 5h 90% from t2) must report t1 as fetchedAtMs
      const summaryWithOldLimiting = resolveAccountQuota(
        fileA,
        emptyQuotaStores({ [storeKey]: mergedSameTick })
      );
      expect(summaryWithOldLimiting.remainingPercent).toBe(60);
      expect(summaryWithOldLimiting.fetchedAtMs).toBe(t1);

      // Reconciled Accounts health evidence and Monitoring per-window timestamps must also report t1 for retained weekly bucket
      const sameTickDisplay = buildGenericQuotaDisplayWindows(mergedSameTick, { locale: 'en', t });
      const reconciledEvidence = evaluateAccountQuotaWindowEvidence(
        {
          provider: 'acme-ai',
          planType: null,
          availabilityBoundaryAtMs: 0,
        },
        sameTickDisplay
      );
      expect(reconciledEvidence?.remainingPercent).toBe(60);
      expect(reconciledEvidence?.observedAtMs).toBe(t1);
      const monitoringEntrySameTick = buildAccountQuotaEntryFromProviderState(
        makeMonitoringTarget(fileA),
        mergedSameTick,
        t
      );
      const monWeekly = monitoringEntrySameTick?.windows.find((w) => w.label.includes('weekly'));
      const mon5h = monitoringEntrySameTick?.windows.find((w) => w.label.includes('5h'));
      expect(monWeekly?.observedAtMs).toBe(t1);
      expect(mon5h?.observedAtMs).toBe(t2);

      // 2. Display-only unmappable summary with same label as a real keyed summary must NOT mark keyed summary ambiguous
      const parsedMixedSummary = parseGenericQuotaResponse(
        {
          summary: [
            { key: 'Balance', label: 'Balance', value: 20 },
            { label: 'Balance', value: 10 },
          ],
        },
        { pluginId: 'plugin-a', provider: 'acme-ai' }
      );
      if (!parsedMixedSummary.ok) throw new Error('expected ok');
      const mixedState = mergeGenericQuotaObservation({
        previousState: undefined,
        binding: bindingA,
        parseResult: parsedMixedSummary,
        observedAtMs: t2,
      });
      const mixedDisplay = buildGenericQuotaDisplayWindows(mixedState, { locale: 'en', t });
      const keyedWindow = mixedDisplay.find((w) => w.key === 'generic:summary:Balance');
      expect(keyedWindow).toBeDefined();
      expect(keyedWindow?.ambiguousIdentity).toBeUndefined();
      expect(keyedWindow?.unmappableIdentity).toBeUndefined();

      // 3. Same credential/plugin/revision with changed quota_provider ('acme-ai' -> 'acme-other') must NOT match old state or old persisted scope
      const fileOtherQuotaProvider = makePluginFile({
        type: 'acme-ai',
        provider: 'acme-ai',
        quota_provider: 'acme-other',
        quota_plugin_id: 'plugin-a',
      });
      expect(
        getScopedGenericQuotaState({ [storeKey]: mergedSameTick }, fileOtherQuotaProvider)
      ).toBeUndefined();
      const otherBinding = resolveGenericQuotaBinding(fileOtherQuotaProvider)!;
      expect(resolveGenericQuotaInventoryScopeKey(bindingA)).toBe('generic-plugin:plugin-a');
      expect(resolveGenericQuotaInventoryScopeKey(otherBinding)).toBe('generic-plugin:plugin-a');
      const obsA = resolveGenericQuotaSnapshotObservation(rowA, mergedSameTick, bindingA);
      expect(obsA?.source_observation_id).toContain('|qp=acme-ai');

      // 4. Persisted snapshot readback filtering enforces matching generic-plugin:<pluginId> scope
      const persistedFromA = [
        {
          provider_window_id: 'generic:bucket:Chat:weekly',
          window_label: 'weekly',
          window_kind: 'weekly' as const,
          window_mode: 'unknown' as const,
          model_scope_kind: 'family' as const,
          model_scope_key: 'Chat',
          source: 'api_query' as const,
          inventory_scope_key: 'generic-plugin:plugin-a',
          observed_at_ms: t1,
          boundary_accuracy: 'unknown' as const,
          remaining_percent: 60,
          used_percent: 40,
          stale: false,
        },
        {
          provider_window_id: 'generic:bucket:Chat:legacy-no-scope',
          window_label: 'legacy',
          window_kind: 'unknown' as const,
          window_mode: 'unknown' as const,
          model_scope_kind: 'all' as const,
          source: 'api_query' as const,
          observed_at_ms: t1,
          boundary_accuracy: 'unknown' as const,
          remaining_percent: 50,
          used_percent: 50,
          stale: false,
        },
      ];
      expect(filterPersistedAccountQuotaSnapshotsForRow(rowA, persistedFromA)).toHaveLength(1);
      const fileB = makePluginFile({ quota_plugin_id: 'plugin-b' });
      const [rowB] = buildAccountRows([fileB], emptyQuotaStores({}));
      expect(filterPersistedAccountQuotaSnapshotsForRow(rowB, persistedFromA)).toHaveLength(0);
      const [rowOtherQuotaProvider] = buildAccountRows(
        [fileOtherQuotaProvider],
        emptyQuotaStores({})
      );
      expect(
        filterPersistedAccountQuotaSnapshotsForRow(rowOtherQuotaProvider, persistedFromA)
      ).toHaveLength(0);
      const fileUnbound = makePluginFile({ supports_quota: false, quota_plugin_id: undefined });
      const [rowUnbound] = buildAccountRows([fileUnbound], emptyQuotaStores({}));
      expect(filterPersistedAccountQuotaSnapshotsForRow(rowUnbound, persistedFromA)).toHaveLength(0);

      // 4b. Catalog-only runtime revision upgrade (gen:1 -> gen:2) must NOT revive gen:1 persisted snapshot as current
      usePluginCatalogStore.setState({
        plugins: [
          {
            id: 'plugin-a',
            path: '/plugins/a',
            configured: true,
            registered: true,
            enabled: true,
            effectiveEnabled: true,
            runtimeGeneration: 1,
            artifactSha256: 'a'.repeat(64),
          } as unknown as PluginListEntry,
        ],
      });
      const bindingRev1 = resolveGenericQuotaBinding(fileA)!;
      const persistedRev1State = mergeGenericQuotaObservation({
        previousState: undefined,
        binding: bindingRev1,
        parseResult: parsedBucketSameTick,
        observedAtMs: t2,
      });
      const obsRev1 = resolveGenericQuotaSnapshotObservation(rowA, persistedRev1State, bindingRev1);
      expect(obsRev1?.source_observation_id).toContain('|rev=');
      const persistedFromRev1 = [
        {
          ...persistedFromA[0],
          source_observation_id: obsRev1?.source_observation_id,
        },
      ];
      expect(
        filterPersistedAccountQuotaSnapshotsForRow(rowA, persistedFromRev1, bindingRev1)
      ).toHaveLength(1);
      usePluginCatalogStore.setState({
        plugins: [
          {
            id: 'plugin-a',
            path: '/plugins/a',
            configured: true,
            registered: true,
            enabled: true,
            effectiveEnabled: true,
            runtimeGeneration: 2,
            artifactSha256: 'a'.repeat(64),
          } as unknown as PluginListEntry,
        ],
      });
      const bindingRev2 = resolveGenericQuotaBinding(fileA)!;
      expect(
        filterPersistedAccountQuotaSnapshotsForRow(rowA, persistedFromRev1, bindingRev2)
      ).toHaveLength(0);
      // Unproven legacy snapshot without |rev= is also rejected when live runtime proves gen:2
      expect(
        filterPersistedAccountQuotaSnapshotsForRow(rowA, persistedFromA, bindingRev2)
      ).toHaveLength(0);

      // 5. Monitoring targetKey changes when plugin runtimeGeneration changes, preventing stale local revival
      usePluginCatalogStore.setState({
        plugins: [
          {
            id: 'plugin-a',
            path: '/plugins/a',
            configured: true,
            registered: true,
            enabled: true,
            effectiveEnabled: true,
            runtimeGeneration: 1,
            artifactSha256: 'a'.repeat(64),
          } as unknown as PluginListEntry,
        ],
      });
      const monitoringRows = [
        {
          id: 'row-mon-1',
          authIndices: ['auth-acme-1'],
          providers: ['acme-ai'],
        },
      ] as unknown as Parameters<typeof buildMonitoringAccountQuotaTargetsByRowId>[0];
      const authStateByRowId = new Map([
        ['row-mon-1', { files: [fileA] }],
      ]) as unknown as Parameters<typeof buildMonitoringAccountQuotaTargetsByRowId>[1];
      const targetsRev1 =
        buildMonitoringAccountQuotaTargetsByRowId(monitoringRows, authStateByRowId).get(
          'row-mon-1'
        ) ?? [];
      expect(targetsRev1).toHaveLength(1);
      const rev1State = {
        status: 'success' as const,
        targetKey: targetsRev1[0]!.key,
        entries: [
          {
            key: targetsRev1[0]!.key,
            provider: 'generic' as const,
            providerLabel: 'Acme',
            authLabel: 'acct@example.com',
            fileName: fileA.name,
            planType: null,
            windows: [
              { id: 'w1', label: 'weekly', remainingPercent: 60, resetLabel: '-', usageLabel: '60%' },
            ],
          },
        ],
        lastRefreshedAt: t1,
      };

      usePluginCatalogStore.setState({
        plugins: [
          {
            id: 'plugin-a',
            path: '/plugins/a',
            configured: true,
            registered: true,
            enabled: true,
            effectiveEnabled: true,
            runtimeGeneration: 2,
            artifactSha256: 'a'.repeat(64),
          } as unknown as PluginListEntry,
        ],
      });
      const targetsRev2 =
        buildMonitoringAccountQuotaTargetsByRowId(monitoringRows, authStateByRowId).get(
          'row-mon-1'
        ) ?? [];
      expect(targetsRev2[0]!.key).not.toBe(targetsRev1[0]!.key);
      const mergedMonitoring = mergeSharedAccountQuotaState(rev1State, targetsRev2, []);
      expect(mergedMonitoring?.entries ?? []).toHaveLength(0);
    });
  });
});
