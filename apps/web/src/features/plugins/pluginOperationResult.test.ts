import { afterEach, describe, expect, it, vi } from 'vitest';
import { pluginsApi, pluginStoreApi } from '@/services/api';
import {
  normalizePluginDeleteResult,
  normalizePluginList,
  normalizePluginStoreInstallResult,
  normalizePluginStoreList,
} from '@/services/api/plugins';
import { createPluginOperationSnapshot } from './pluginStoreLogic';
import { presentPluginOperation } from './pluginOperation';
import {
  observedChange,
  verifiedRuntime,
  checkDeleteReceipt,
  checkInstallReceipt,
} from './pluginOperationResult';

const identity = {
  id: 'sample',
  sourceId: 'store',
  sourceUrl: 'https://fixture.test/index',
  installType: 'direct',
};
const repository = 'https://github.com/owner/repo/tree/main/plugins/X';
const original = {
  id: identity.id,
  path: '/plugins/sample.so',
  enabled: true,
  registered: true,
  configured: true,
  effectiveEnabled: true,
  metadata: { version: '1', githubRepository: repository },
  runtimeGeneration: 3,
  artifactSha256: 'a'.repeat(64),
};
const running = {
  ...original,
  metadata: { ...original.metadata, version: '2' },
  runtimeGeneration: 4,
  artifactSha256: 'b'.repeat(64),
};
const entry = {
  ...identity,
  repository,
  version: '2',
  path: original.path,
  installed: true,
  installedSourceId: 'store',
  installSourceStatus: 'matched',
  installedVersion: '1',
  configured: true,
  registered: true,
  enabled: true,
  effectiveEnabled: true,
};
const target = {
  ...entry,
  installed: false,
  registered: false,
  configured: false,
  enabled: false,
  effectiveEnabled: false,
  installedSourceId: '',
  installSourceStatus: '',
  installedVersion: '',
  path: '',
};
const local = (...plugins: unknown[]) => normalizePluginList({ plugins, pluginsEnabled: true });
const store = (...plugins: unknown[]) =>
  normalizePluginStoreList({ plugins, pluginsEnabled: true });
const updated = { ...entry, installedVersion: '2' };
const receipt = normalizePluginStoreInstallResult({
  ...identity,
  status: 'installed',
  version: '2',
  path: original.path,
  pluginsEnabled: true,
  restartRequired: false,
});
const deletion = normalizePluginDeleteResult({
  status: 'deleted',
  id: 'sample',
  path: original.path,
  fileDeleted: true,
  configuredRemoved: true,
  restartRequired: false,
});
const snapshot = createPluginOperationSnapshot({
  action: 'update',
  scopeKey: 'one',
  entry: store(entry).plugins[0],
  installedPlugin: local(original).plugins[0],
  targetVersion: '2',
  provenanceStatus: 'matched',
});

function setup(action: 'install' | 'update' | 'reinstall' = 'reinstall') {
  const fresh = action === 'install';
  const list = vi
    .spyOn(pluginsApi, 'list')
    .mockResolvedValueOnce(fresh ? local() : local(original));
  const catalog = vi
    .spyOn(pluginStoreApi, 'list')
    .mockResolvedValueOnce(store(fresh ? target : entry));
  const remove = vi.spyOn(pluginsApi, 'deletePlugin').mockResolvedValue(deletion);
  const install = vi.spyOn(pluginStoreApi, 'install').mockResolvedValue(receipt);
  const progress = vi.fn();
  const notify = vi.fn();
  const controller = new AbortController();
  const requestScope = { apiBase: 'https://fixture.test', managementKey: 'fixture' };
  const run = async (expectedDeletes = action === 'reinstall' ? 1 : 0) => {
    const s = fresh
      ? createPluginOperationSnapshot({
          action,
          entry: store(target).plugins[0],
          targetVersion: '',
          scopeKey: 'one',
          provenanceStatus: 'not_installed',
        })
      : { ...snapshot, action };
    await presentPluginOperation(s, {
      requestScope,
      signal: controller.signal,
      current: () => true,
      scopeKey: () => 'one',
      publish: vi.fn(),
      onWrite: vi.fn(),
      onProgress: progress,
      t: (key) => key,
      notify,
      revoke: vi.fn(),
      refresh: vi.fn(),
    });
    expect(remove).toHaveBeenCalledTimes(expectedDeletes);
    for (const [scope] of [...list.mock.calls, ...catalog.mock.calls])
      expect(scope).toEqual(requestScope);
    return progress.mock.lastCall?.[0];
  };
  return { list, catalog, remove, install, run, notify, controller };
}
afterEach(() => {
  vi.restoreAllMocks();
  vi.useRealTimers();
});

describe('receipt and runtime evidence', () => {
  it.each(['status', 'id', 'sourceId', 'sourceUrl', 'version', 'installType'])(
    'rejects a conflicting %s',
    (key) => {
      expect(checkInstallReceipt(snapshot, { ...receipt, [key]: 'other' })).toContain(key);
    }
  );
  it.each(['unknown', 'assumed', 'different', undefined])(
    'never accepts %s provenance',
    (installSourceStatus) => {
      expect(
        verifiedRuntime(
          snapshot,
          receipt,
          local(running),
          store({ ...updated, installSourceStatus })
        )
      ).toBe(false);
    }
  );
  it('requires an effective, registered, versioned target even when the store looks up to date', () => {
    for (const plugin of [
      { ...running, registered: false, metadata: null },
      { ...running, metadata: null },
      { ...running, effectiveEnabled: false },
      original,
      { ...running, runtimeGeneration: 3 },
    ])
      expect(verifiedRuntime(snapshot, receipt, local(plugin), store(updated))).toBe(false);
    expect(
      verifiedRuntime(
        snapshot,
        receipt,
        { ...local(running), pluginsEnabled: false },
        store(updated)
      )
    ).toBe(false);
    expect(verifiedRuntime(snapshot, receipt, local(running), store(updated))).toBe(true);
  });
  it('does not infer a same-version rewrite from old version, hash, flags or a new generation alone', () => {
    const sameVersion = { ...snapshot, targetVersion: snapshot.installedVersion };
    expect(observedChange(sameVersion, local(original))).toBe(false);
    expect(observedChange(sameVersion, local({ ...original, runtimeGeneration: 4 }))).toBe(false);
    expect(observedChange({ ...snapshot, installedPath: '' }, local(), 'delete_save_failed')).toBe(
      false
    );
  });
  it('allows known configuration-only and file-only deletions', () => {
    expect(
      checkDeleteReceipt(
        { ...snapshot, installedPath: '' },
        { ...deletion, path: '', fileDeleted: false }
      )
    ).toEqual([]);
    expect(
      checkDeleteReceipt(
        { ...snapshot, configuredBefore: false },
        { ...deletion, configuredRemoved: false }
      )
    ).toEqual([]);
  });
  it('does not require a URL from an old API which never supplied it', () => {
    expect(
      checkInstallReceipt(
        { ...snapshot, sourceUrl: '' },
        normalizePluginStoreInstallResult({ ...receipt, sourceUrl: undefined })
      )
    ).toEqual([]);
  });
});

describe('one-shot operation reconciliation', () => {
  it.each(['install', 'update', 'reinstall'] as const)(
    'verifies %s exactly once',
    async (action) => {
      const { list, catalog, run, install, notify } = setup(action);
      if (action === 'reinstall') {
        list.mockResolvedValueOnce(local());
        catalog.mockResolvedValueOnce(store(target));
      }
      list.mockResolvedValue(local(running));
      catalog.mockResolvedValue(store(updated));
      expect(await run()).toMatchObject({ state: 'verified', targetVersion: '2' });
      expect(install).toHaveBeenCalledOnce();
      expect(install.mock.calls[0][1]?.version).toBe(action === 'install' ? undefined : '2');
      expect(notify).toHaveBeenCalledWith('plugin_operation.verified', 'success');
    }
  );
  it.each([
    {},
    { id: 'other' },
    { status: 'ok' },
    { fileDeleted: false },
    { configuredRemoved: false },
    { restartRequired: undefined },
    { path: 'other' },
    { restartRequired: true },
  ])('blocks POST for invalid or restart deletion %j', async (patch) => {
    const { list, catalog, run, remove, install, notify } = setup();
    remove.mockResolvedValue(
      normalizePluginDeleteResult(Object.keys(patch).length ? { ...deletion, ...patch } : {})
    );
    list.mockResolvedValue(local(original));
    catalog.mockResolvedValue(store(entry));
    expect(await run()).toMatchObject({
      state: 'restartRequired' in patch && patch.restartRequired ? 'restart' : 'unknown',
    });
    expect(install).not.toHaveBeenCalled();
    expect(notify).toHaveBeenCalledWith(
      expect.stringContaining('plugin_operation.delete_'),
      'warning'
    );
  });
  it.each(['residual', 'missing', 'failed', 'url', 'source', 'direct', 'version', 'other-card'])(
    'stops on %s after DELETE',
    async (key) => {
      const { list, catalog, run, install, notify } = setup();
      if (key === 'failed') list.mockRejectedValue(new Error('offline'));
      else
        list.mockResolvedValue(
          key === 'missing'
            ? normalizePluginList({})
            : key === 'residual'
              ? local({ ...original, path: 'v0.so' }, original)
              : local()
        );
      const changed = { ...target };
      if (key === 'url') changed.sourceUrl = '';
      if (key === 'source') changed.sourceId = 'elsewhere';
      if (key === 'direct') changed.repository = repository.replace('/X', '/x');
      if (key === 'version') changed.version = '3';
      catalog.mockResolvedValue(
        key === 'other-card' ? store(target, { ...entry, sourceId: 'other' }) : store(changed)
      );
      expect(await run()).toMatchObject({ state: 'partial' });
      expect(install).not.toHaveBeenCalled();
      expect(notify).toHaveBeenCalledWith(expect.any(String), 'warning');
    }
  );
  it.each([undefined, 500, 502, 504])(
    'does not credit old evidence or replay after %s',
    async (status) => {
      const { list, catalog, run, install, notify } = setup('update');
      install.mockRejectedValue({
        status,
        data: { error: status === 500 ? 'config_save_failed' : 'timeout' },
      });
      list.mockResolvedValue(local(original));
      catalog.mockResolvedValue(store(entry));
      expect(await run()).toMatchObject({ state: 'unknown' });
      expect(install).toHaveBeenCalledOnce();
      expect(notify).toHaveBeenCalledWith(
        expect.stringContaining('plugin_operation.unknown'),
        'warning'
      );
    }
  );
  it('shows partial deletion on file loss and configuration save failure', async () => {
    const { list, catalog, run, install, remove } = setup();
    remove.mockRejectedValue({
      status: 500,
      data: { error: 'config_save_failed', file_deleted: true },
    });
    list.mockResolvedValue(local({ ...original, path: '' }));
    catalog.mockResolvedValue(store(entry));
    expect(await run()).toMatchObject({ state: 'partial', reason: 'delete_save_failed' });
    expect(install).not.toHaveBeenCalled();
  });
  it('separates submitted restart from a locked rejection while the old plugin runs', async () => {
    const { list, catalog, run, install, notify } = setup('update');
    install.mockResolvedValue({ ...receipt, restartRequired: true });
    list.mockResolvedValue(local(original));
    catalog.mockResolvedValue(store(entry));
    expect(await run()).toMatchObject({ state: 'restart', runtime: local(original) });
    expect(install).toHaveBeenCalledOnce();
    expect(notify).toHaveBeenCalledWith('plugin_operation.restart', 'warning');
  });
  it.each([
    { installSourceStatus: ['matched'] },
    { installedSourceId: ['store'] },
    { installedVersion: 2 },
    { installed_version: '2', installedVersion: '1' },
    { version: ['2'] },
    { source_url: identity.sourceUrl, sourceUrl: 'https://other.test' },
  ])('never certifies malformed catalog evidence %j', (patch) => {
    expect(
      verifiedRuntime(snapshot, receipt, local(running), store({ ...updated, ...patch }))
    ).toBe(false);
  });

  it('checks source-list addresses, including old rows without a URL, at every stage', () => {
    const row = { ...entry, sourceUrl: undefined };
    const catalog = {
      ...store(row),
      sources: [{ id: 'store', name: 'store', url: identity.sourceUrl }],
    };
    const bound = createPluginOperationSnapshot({
      action: 'reinstall',
      scopeKey: 'one',
      entry: catalog.plugins[0],
      store: catalog,
      installedPlugin: local(original).plugins[0],
      targetVersion: '2',
      provenanceStatus: 'matched',
    });
    expect(bound.sourceUrl).toBe(identity.sourceUrl);
    expect(checkInstallReceipt(bound, { ...receipt, sourceUrl: '' })).toContain('sourceUrl');
    const changed = { id: 'store', name: 'store', url: 'https://changed.test' };
    const current = { ...store({ ...updated, sourceUrl: undefined }), sources: catalog.sources };
    expect(verifiedRuntime(bound, receipt, local(running), current)).toBe(true);
    expect(
      verifiedRuntime(bound, receipt, local(running), { ...current, sources: [changed] })
    ).toBe(false);
    const outage = { sourceId: 'store', sourceUrl: '', sourceName: '', message: 'offline' };
    expect(
      verifiedRuntime(bound, receipt, local(running), { ...current, sourceErrors: [outage] })
    ).toBe(false);
    expect(
      verifiedRuntime(bound, receipt, local(running), {
        ...current,
        sourceErrors: [{ ...outage, sourceId: 'other' }],
      })
    ).toBe(true);
  });

  it('does not infer progress from malformed or duplicate rows or an unrelated older path', () => {
    const residual = { ...original, path: '', configured: false };
    for (const rows of [
      [residual, original],
      [original, residual],
    ]) {
      expect(observedChange(snapshot, local(...rows), 'delete')).toBe(false);
    }
    for (const patch of [
      { path: 123 },
      { path: 'v0.so' },
      { success: false, metadata: { version: '2' } },
    ]) {
      expect(observedChange(snapshot, local({ ...original, ...patch }))).toBe(false);
    }
  });

  it.each([
    'plugin_install_failed',
    'config_save_failed',
    'plugin_manifest_failed',
    'config_unavailable',
    'config_update_failed',
  ])('reconciles %s after a delayed reload without replay', async (error) => {
    vi.useFakeTimers();
    const { list, catalog, run, install, notify } = setup('update');
    install.mockRejectedValue({
      status: error === 'plugin_install_failed' ? 502 : 500,
      data: { error },
    });
    list.mockResolvedValueOnce(local(original)).mockResolvedValue(local(running));
    catalog.mockResolvedValueOnce(store(entry)).mockResolvedValue(store(updated));
    const pending = run();
    await vi.advanceTimersByTimeAsync(1000);
    expect(await pending).toMatchObject({ state: 'partial' });
    expect(list).toHaveBeenCalledTimes(3);
    expect(install).toHaveBeenCalledOnce();
    const reason = error === 'config_save_failed' ? 'save_failed' : 'install_unknown';
    expect(notify).toHaveBeenCalledWith(
      'plugin_operation.partial · plugin_operation.' + reason,
      'warning'
    );
  });

  it.each([local(original), local(), local({ ...original, path: 'archive-v0.so' })])(
    'does not label a failed file replacement rejected or successful',
    async (result) => {
      vi.useFakeTimers();
      const { list, catalog, run, install, notify } = setup('update');
      install.mockRejectedValue({ status: 502, data: { error: 'plugin_install_failed' } });
      list.mockResolvedValue(result);
      catalog.mockResolvedValue(store(entry));
      const pending = run();
      await vi.advanceTimersByTimeAsync(1000);
      expect(await pending).toMatchObject({ state: 'unknown' });
      expect(install).toHaveBeenCalledOnce();
      expect(notify).toHaveBeenCalledWith('plugin_operation.unknown', 'warning');
    }
  );

  it('bounds a stalled after-write read and ignores late status', async () => {
    vi.useFakeTimers();
    const { list, catalog, run, install, notify } = setup('update');
    list.mockReturnValue(new Promise(() => {}));
    catalog.mockResolvedValue(store(updated));
    const pending = run();
    await vi.advanceTimersByTimeAsync(16000);
    expect(await pending).toMatchObject({ state: 'submitted', reason: 'read_failed' });
    expect(install).toHaveBeenCalledOnce();
    expect(notify).not.toHaveBeenCalledWith(expect.anything(), 'success');
  });
});
