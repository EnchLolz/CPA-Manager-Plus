import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import type { ReactNode } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { parse as parseYaml, stringify as stringifyYaml } from 'yaml';
import type { ApiKeyMutation } from '@/components/config/ApiKeysCardEditor';
import type { ManagerConfigResponse } from '@/services/api/usageService';

vi.mock('react-dom', () => ({
  createPortal: (children: ReactNode) => children,
}));

const mocks = vi.hoisted(() => ({
  fetchConfigYaml: vi.fn(),
  saveConfigYaml: vi.fn(),
  apiKeysList: vi.fn(),
  apiKeysReplace: vi.fn(),
  apiKeysReplaceValue: vi.fn(),
  apiKeysDeleteValue: vi.fn(),
  apiKeyMutationErrors: [] as unknown[],
  getInfo: vi.fn(),
  showNotification: vi.fn(),
  showConfirmation: vi.fn(),
  commitApiKeysText: vi.fn(),
  loadVisualValuesFromYaml: vi.fn(),
  applyVisualChangesToYaml: vi.fn(),
  setVisualValues: vi.fn(),
  clearCache: vi.fn(),
  fetchGlobalConfig: vi.fn(),
  setUsageServiceConfig: vi.fn(),
  getManagerConfig: vi.fn(),
  saveManagerConfig: vi.fn(),
  reloadPage: vi.fn(),
  capturedApiKeyOperationStart: null as (() => void) | null,
  capturedApiKeyOperationEnd: null as (() => void) | null,
  translate: (key: string) => key,
  visualState: {
    apiKeysText: 'sk-old',
    dirty: false,
  },
  useRealVisualConfig: false,
}));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: mocks.translate }),
}));

vi.mock('@/components/common/PageTransitionLayer', () => ({
  usePageTransitionLayer: () => null,
}));

vi.mock('@/hooks/useMediaQuery', () => ({
  useMediaQuery: () => false,
}));

vi.mock('@/components/config/VisualConfigEditor', () => ({
  VisualConfigEditor: ({
    values,
    onChange,
    onPersistApiKeyMutation,
    onApiKeyOperationStart,
    onApiKeyOperationEnd,
  }: {
    values: { apiKeysText: string };
    onChange: (patch: Record<string, unknown>) => void;
    onPersistApiKeyMutation: (mutation: ApiKeyMutation) => Promise<string[]>;
    onApiKeyOperationStart: () => void;
    onApiKeyOperationEnd: () => void;
  }) => {
    mocks.capturedApiKeyOperationStart = onApiKeyOperationStart;
    mocks.capturedApiKeyOperationEnd = onApiKeyOperationEnd;

    const runMutation = async (mutation: ApiKeyMutation) => {
      try {
        onApiKeyOperationStart();
        await onPersistApiKeyMutation(mutation);
      } catch (error) {
        // The real editor renders mutation errors. This harness only observes the page contract.
        mocks.apiKeyMutationErrors.push(error);
      } finally {
        onApiKeyOperationEnd();
      }
    };

    return (
      <div data-test="visual-editor">
        <output data-test="api-keys">{values.apiKeysText}</output>
        <button type="button" data-test="enable-debug" onClick={() => onChange({ debug: true })} />
        <button
          type="button"
          data-test="enable-commercial"
          onClick={() => onChange({ commercialMode: true })}
        />
        <button
          type="button"
          data-test="create-key"
          onClick={() => runMutation({ type: 'create', apiKey: 'sk-new' })}
        />
        <button
          type="button"
          data-test="replace-key"
          onClick={() => runMutation({ type: 'replace', oldApiKey: 'sk-old', newApiKey: 'sk-new' })}
        />
        <button
          type="button"
          data-test="delete-key"
          onClick={() => runMutation({ type: 'delete', apiKey: 'sk-old' })}
        />
      </div>
    );
  },
}));

vi.mock('./components/ManagerConfigPanel', () => ({
  ManagerConfigPanel: ({
    managerSaving,
    onCollectorModeChange,
    onCPABaseInputChange,
    onCPAManagementKeyInputChange,
  }: {
    managerSaving: boolean;
    onCollectorModeChange: (value: string) => void;
    onCPABaseInputChange: (value: string) => void;
    onCPAManagementKeyInputChange: (value: string) => void;
  }) => (
    <div data-test="manager-panel">
      <button
        type="button"
        data-test="manager-dirty"
        disabled={managerSaving}
        onClick={() => onCollectorModeChange('http')}
      />
      <button
        type="button"
        data-test="manager-change-cpa"
        disabled={managerSaving}
        onClick={() => onCPABaseInputChange('http://cpa-next.local:8317')}
      />
      <button
        type="button"
        data-test="manager-change-key"
        disabled={managerSaving}
        onClick={() => onCPAManagementKeyInputChange('next-management-key')}
      />
    </div>
  ),
}));

vi.mock('@/components/config/DiffModal', () => ({
  DiffModal: ({ open, onConfirm }: { open: boolean; onConfirm: () => void }) =>
    open ? <button type="button" data-test="confirm-save" onClick={onConfirm} /> : null,
}));

vi.mock('@/components/config/ConfigSourceEditor', () => ({
  default: ({
    value,
    onChange,
    editable,
  }: {
    value: string;
    onChange: (value: string) => void;
    editable: boolean;
  }) => (
    <textarea
      data-test="source-editor"
      value={value}
      onChange={(event) => onChange(event.target.value)}
      readOnly={!editable}
    />
  ),
}));

vi.mock('@/components/ui/SegmentedTabs', () => ({
  SegmentedTabs: ({
    items,
    activeTab,
    onChange,
  }: {
    items: ReadonlyArray<{ id: string; label: ReactNode; disabled?: boolean }>;
    activeTab: string;
    onChange?: (tab: string) => void;
  }) => (
    <div data-test="tabs">
      {items.map((item) => (
        <button
          key={item.id}
          type="button"
          data-tab={item.id}
          data-active={item.id === activeTab}
          disabled={item.disabled}
          onClick={() => onChange?.(item.id)}
        >
          {item.label}
        </button>
      ))}
    </div>
  ),
}));

vi.mock('@/stores', () => ({
  useAuthStore: (
    selector: (state: {
      connectionStatus: string;
      managementKey: string;
      apiBase: string;
      serverVersion: string;
      serverCommit: string;
    }) => unknown
  ) =>
    selector({
      connectionStatus: 'connected',
      managementKey: 'management-key',
      apiBase: 'http://panel.local/console/api/v2/cpamp',
      serverVersion: 'v8.0.11',
      serverCommit: 'e2bff01',
    }),
  useNotificationStore: (
    selector: (state: {
      showNotification: typeof mocks.showNotification;
      showConfirmation: typeof mocks.showConfirmation;
    }) => unknown
  ) =>
    selector({
      showNotification: mocks.showNotification,
      showConfirmation: mocks.showConfirmation,
    }),
  useThemeStore: (selector: (state: { resolvedTheme: string }) => unknown) =>
    selector({ resolvedTheme: 'light' }),
  useConfigStore: {
    getState: () => ({
      clearCache: mocks.clearCache,
      fetchConfig: mocks.fetchGlobalConfig,
    }),
  },
  useUsageServiceStore: (
    selector: (state: { setUsageServiceConfig: typeof mocks.setUsageServiceConfig }) => unknown
  ) => selector({ setUsageServiceConfig: mocks.setUsageServiceConfig }),
}));

vi.mock('@/hooks/useVisualConfig', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/hooks/useVisualConfig')>();
  return {
    ...actual,
    useVisualConfig: (runtime?: Parameters<typeof actual.useVisualConfig>[0]) => {
      const realConfig = actual.useVisualConfig(runtime);
      if (mocks.useRealVisualConfig) return realConfig;
      return {
        visualValues: {
          apiKeysText: mocks.visualState.apiKeysText,
          redisUsageQueueRetentionSeconds: '60',
        },
        visualDirty: mocks.visualState.dirty,
        visualParseError: null,
        visualValidationErrors: {},
        visualHasPayloadValidationErrors: false,
        loadVisualValuesFromYaml: mocks.loadVisualValuesFromYaml,
        applyVisualChangesToYaml: mocks.applyVisualChangesToYaml,
        setVisualValues: mocks.setVisualValues,
        commitApiKeysText: mocks.commitApiKeysText,
      };
    },
  };
});

vi.mock('@/services/api/configFile', () => ({
  configFileApi: {
    fetchConfigYaml: mocks.fetchConfigYaml,
    saveConfigYaml: mocks.saveConfigYaml,
  },
}));

vi.mock('@/services/api/apiKeys', () => ({
  apiKeysApi: {
    list: mocks.apiKeysList,
    replace: mocks.apiKeysReplace,
    replaceValue: mocks.apiKeysReplaceValue,
    deleteValue: mocks.apiKeysDeleteValue,
  },
}));

vi.mock('@/services/api/usageService', () => ({
  getUsageServiceErrorCode: () => '',
  isUsageServiceId: (service?: string) => service === 'test-manager',
  normalizeUsageServiceBase: (value: string) => value,
  usageServiceApi: {
    getInfo: mocks.getInfo,
    getManagerConfig: mocks.getManagerConfig,
    saveManagerConfig: mocks.saveManagerConfig,
  },
}));

vi.mock('@/utils/connection', () => ({
  detectApiBaseFromLocation: () => 'http://panel.local',
}));

const {
  ConfigPage,
  hasSourceDraftApiKeysOverride,
  resolveOnlineApiKeysFallback,
} = await import('./ConfigPage');

const INITIAL_YAML = 'api-keys:\n  - sk-old\n';
const LATEST_WITHOUT_OLD_KEY = 'api-keys: []\n';
const MANAGER_CONFIG_RESPONSE: ManagerConfigResponse = {
  config: {
    cpaConnection: {
      cpaBaseUrl: 'http://cpa.local:8317',
      managementKeyConfigured: true,
    },
    collector: {
      enabled: true,
      collectorMode: 'auto',
      queue: 'usage',
      popSide: 'right',
      batchSize: 100,
      pollIntervalMs: 500,
      queryLimit: 50000,
    },
    externalUsageService: {
      enabled: false,
      serviceBase: '',
    },
  },
  source: 'db',
  cpaUsage: {
    usageStatisticsEnabled: true,
    redisUsageQueueRetentionSeconds: 60,
  },
};

let renderer: ReactTestRenderer | null = null;
const originalLocalStorage = globalThis.localStorage;
const originalDocument = globalThis.document;

type ConfirmationOptions = {
  onConfirm: () => void | Promise<void>;
};

type Deferred<T> = {
  promise: Promise<T>;
  resolve: (value: T | PromiseLike<T>) => void;
  reject: (reason?: unknown) => void;
};

const createDeferred = <T,>(): Deferred<T> => {
  let resolve!: Deferred<T>['resolve'];
  let reject!: Deferred<T>['reject'];
  const promise = new Promise<T>((promiseResolve, promiseReject) => {
    resolve = promiseResolve;
    reject = promiseReject;
  });
  return { promise, resolve, reject };
};

const flush = async () => {
  await act(async () => {
    await Promise.resolve();
    await Promise.resolve();
    await Promise.resolve();
    await Promise.resolve();
  });
};

const mountPage = async () => {
  await act(async () => {
    renderer = create(<ConfigPage />);
  });
  await flush();
  return renderer as ReactTestRenderer;
};

const click = async (testId: string) => {
  const target = renderer?.root.findByProps({ 'data-test': testId });
  if (!target) throw new Error(`Test target not found: ${testId}`);
  await act(async () => {
    await target.props.onClick();
  });
  await flush();
};

const clickTab = async (tab: string) => {
  const target = renderer?.root.findByProps({ 'data-tab': tab });
  if (!target) throw new Error(`Tab not found: ${tab}`);
  await act(async () => {
    await target.props.onClick();
  });
  await flush();
};

const startPendingSave = async () => {
  const target = renderer?.root.findByProps({ 'aria-label': 'config_management.save' });
  if (!target) throw new Error('Save button not found');
  let pending!: Promise<unknown>;
  await act(async () => {
    pending = target.props.onClick() as Promise<unknown>;
    await Promise.resolve();
  });
  await flush();
  return { pending };
};

const clickSave = async () => {
  const target = renderer?.root.findByProps({ 'aria-label': 'config_management.save' });
  if (!target) throw new Error('Save button not found');
  await act(async () => {
    await target.props.onClick();
  });
  await flush();
};

const clickReload = async () => {
  const target = renderer?.root.findByProps({ 'aria-label': 'config_management.reload' });
  if (!target) throw new Error('Reload button not found');
  await act(async () => {
    await target.props.onClick();
  });
  await flush();
};

const getPendingConfirmation = (): ConfirmationOptions => {
  const call = mocks.showConfirmation.mock.calls[mocks.showConfirmation.mock.calls.length - 1];
  const options = call?.[0] as ConfirmationOptions | undefined;
  if (!options) throw new Error('Confirmation not found');
  return options;
};

const confirmPending = async () => {
  const confirmation = getPendingConfirmation();
  await act(async () => {
    await confirmation.onConfirm();
  });
  await flush();
};

const configureManagerMode = () => {
  mocks.getInfo.mockResolvedValue({ service: 'test-manager' });
  mocks.getManagerConfig.mockResolvedValue(MANAGER_CONFIG_RESPONSE);
};

beforeEach(() => {
  vi.clearAllMocks();
  Object.defineProperty(globalThis, 'localStorage', {
    configurable: true,
    value: {
      getItem: () => null,
      setItem: vi.fn(),
    },
  });
  mocks.fetchConfigYaml.mockReset().mockResolvedValue(INITIAL_YAML);
  mocks.saveConfigYaml.mockReset().mockResolvedValue(undefined);
  mocks.apiKeysList.mockReset().mockResolvedValue([]);
  mocks.apiKeysReplace.mockResolvedValue(undefined);
  mocks.apiKeysReplaceValue.mockResolvedValue(undefined);
  mocks.apiKeysDeleteValue.mockResolvedValue(undefined);
  mocks.apiKeyMutationErrors.length = 0;
  mocks.getInfo.mockRejectedValue(new Error('not a Manager Server panel'));
  mocks.getManagerConfig.mockResolvedValue(MANAGER_CONFIG_RESPONSE);
  mocks.saveManagerConfig.mockResolvedValue(MANAGER_CONFIG_RESPONSE);
  mocks.capturedApiKeyOperationStart = null;
  mocks.capturedApiKeyOperationEnd = null;
  mocks.loadVisualValuesFromYaml.mockReturnValue({ ok: true });
  mocks.applyVisualChangesToYaml.mockImplementation((yaml: string) => yaml);
  mocks.commitApiKeysText.mockImplementation((apiKeysText: string) => {
    mocks.visualState.apiKeysText = apiKeysText;
    mocks.visualState.dirty = false;
  });
  mocks.visualState.apiKeysText = 'sk-old';
  mocks.visualState.dirty = false;
  mocks.useRealVisualConfig = false;
  vi.stubGlobal('window', { location: { reload: mocks.reloadPage } });
  Object.defineProperty(globalThis, 'document', {
    configurable: true,
    value: { body: {} },
  });
});

afterEach(() => {
  if (renderer) {
    act(() => renderer?.unmount());
    renderer = null;
  }
  vi.unstubAllGlobals();
  if (originalLocalStorage === undefined) {
    Reflect.deleteProperty(globalThis, 'localStorage');
  } else {
    Object.defineProperty(globalThis, 'localStorage', {
      configurable: true,
      value: originalLocalStorage,
    });
  }
  if (originalDocument === undefined) {
    Reflect.deleteProperty(globalThis, 'document');
  } else {
    Object.defineProperty(globalThis, 'document', {
      configurable: true,
      value: originalDocument,
    });
  }
});

describe('ConfigPage API-key source snapshot safety', () => {
  it('uses the authenticated Full Web bridge for Manager probes', async () => {
    configureManagerMode();
    await mountPage();

    expect(mocks.getInfo).toHaveBeenCalledWith(
      'http://panel.local/console/api/v2/cpamp',
      'management-key'
    );
  });

  it('marks Source stale and reports an unknown outcome when create PUT rejects', async () => {
    mocks.apiKeysReplace.mockRejectedValueOnce(new Error('create response lost'));
    mocks.fetchConfigYaml
      .mockReset()
      .mockResolvedValueOnce(INITIAL_YAML)
      .mockResolvedValueOnce(LATEST_WITHOUT_OLD_KEY);
    await mountPage();
    mocks.apiKeysList.mockClear();
    mocks.commitApiKeysText.mockClear();
    mocks.apiKeysList.mockResolvedValueOnce([]);

    await click('create-key');

    expect(mocks.apiKeysReplace).toHaveBeenCalledWith(['sk-new']);
    expect(mocks.apiKeysList).toHaveBeenCalledTimes(1);
    expect(mocks.commitApiKeysText).not.toHaveBeenCalled();
    expect(mocks.apiKeyMutationErrors).toHaveLength(1);
    expect((mocks.apiKeyMutationErrors[0] as Error & { code?: string }).code).toBe(
      'api_key_mutation_outcome_unknown'
    );

    await clickTab('source');

    expect(mocks.fetchConfigYaml).toHaveBeenCalledTimes(2);
    expect(renderer?.root.findByProps({ 'data-tab': 'source' }).props['data-active']).toBe(true);
    expect(renderer?.root.findByProps({ 'data-test': 'source-editor' }).props.value).toBe(
      LATEST_WITHOUT_OLD_KEY
    );
  });

  it('keeps Source unavailable when create PUT rejects and the stale refresh also fails', async () => {
    mocks.apiKeysReplace.mockRejectedValueOnce(new Error('create response lost'));
    mocks.fetchConfigYaml
      .mockReset()
      .mockResolvedValueOnce(INITIAL_YAML)
      .mockRejectedValueOnce(new Error('source refresh failed'));
    await mountPage();
    mocks.apiKeysList.mockResolvedValueOnce([]);

    await click('create-key');
    await clickTab('source');

    expect(renderer?.root.findByProps({ 'data-tab': 'visual' }).props['data-active']).toBe(true);
    expect(renderer?.root.findAllByProps({ 'data-test': 'source-editor' })).toHaveLength(0);
    expect(mocks.saveConfigYaml).not.toHaveBeenCalled();
  });

  it('does not PUT when the create preflight response is malformed', async () => {
    await mountPage();
    mocks.apiKeysList.mockClear();
    mocks.commitApiKeysText.mockClear();
    mocks.apiKeysList.mockRejectedValueOnce(new Error('Invalid API key list response'));

    await click('create-key');

    expect(mocks.apiKeysList).toHaveBeenCalledTimes(1);
    expect(mocks.apiKeysReplace).not.toHaveBeenCalled();
    expect(mocks.apiKeysReplaceValue).not.toHaveBeenCalled();
    expect(mocks.apiKeysDeleteValue).not.toHaveBeenCalled();
    expect(mocks.commitApiKeysText).not.toHaveBeenCalled();
    expect(mocks.apiKeyMutationErrors).toHaveLength(1);
    expect((mocks.apiKeyMutationErrors[0] as Error & { code?: string }).code).not.toBe(
      'api_key_mutation_outcome_unknown'
    );

    await clickTab('source');

    expect(mocks.fetchConfigYaml).toHaveBeenCalledTimes(1);
    expect(renderer?.root.findAllByProps({ 'data-test': 'source-editor' })).toHaveLength(1);
  });

  it('does not PATCH when the replace preflight response is malformed', async () => {
    await mountPage();
    mocks.apiKeysList.mockClear();
    mocks.commitApiKeysText.mockClear();
    mocks.apiKeysList.mockRejectedValueOnce(new Error('Invalid API key list response'));

    await click('replace-key');

    expect(mocks.apiKeysList).toHaveBeenCalledTimes(1);
    expect(mocks.apiKeysReplace).not.toHaveBeenCalled();
    expect(mocks.apiKeysReplaceValue).not.toHaveBeenCalled();
    expect(mocks.apiKeysDeleteValue).not.toHaveBeenCalled();
    expect(mocks.commitApiKeysText).not.toHaveBeenCalled();
    expect(mocks.apiKeyMutationErrors).toHaveLength(1);
    expect((mocks.apiKeyMutationErrors[0] as Error & { code?: string }).code).not.toBe(
      'api_key_mutation_outcome_unknown'
    );

    await clickTab('source');

    expect(mocks.fetchConfigYaml).toHaveBeenCalledTimes(1);
    expect(renderer?.root.findAllByProps({ 'data-test': 'source-editor' })).toHaveLength(1);
  });

  it('marks Source stale and reports an unknown outcome when replace PATCH rejects', async () => {
    mocks.apiKeysReplaceValue.mockRejectedValueOnce(new Error('replace response lost'));
    mocks.fetchConfigYaml
      .mockReset()
      .mockResolvedValueOnce(INITIAL_YAML)
      .mockResolvedValueOnce(LATEST_WITHOUT_OLD_KEY);
    await mountPage();
    mocks.apiKeysList.mockClear();
    mocks.commitApiKeysText.mockClear();
    mocks.apiKeysList.mockResolvedValueOnce(['sk-old']);

    await click('replace-key');

    expect(mocks.apiKeysReplaceValue).toHaveBeenCalledWith('sk-old', 'sk-new');
    expect(mocks.apiKeysList).toHaveBeenCalledTimes(1);
    expect(mocks.commitApiKeysText).not.toHaveBeenCalled();
    expect((mocks.apiKeyMutationErrors[0] as Error & { code?: string }).code).toBe(
      'api_key_mutation_outcome_unknown'
    );

    await clickTab('source');

    expect(mocks.fetchConfigYaml).toHaveBeenCalledTimes(2);
    expect(renderer?.root.findByProps({ 'data-tab': 'source' }).props['data-active']).toBe(true);
  });

  it('marks Source stale and reports an unknown outcome when delete rejects', async () => {
    mocks.apiKeysDeleteValue.mockRejectedValueOnce(new Error('delete response lost'));
    mocks.fetchConfigYaml
      .mockReset()
      .mockResolvedValueOnce(INITIAL_YAML)
      .mockResolvedValueOnce(LATEST_WITHOUT_OLD_KEY);
    await mountPage();
    mocks.commitApiKeysText.mockClear();

    await click('delete-key');

    expect(mocks.apiKeysDeleteValue).toHaveBeenCalledWith('sk-old');
    expect(mocks.commitApiKeysText).not.toHaveBeenCalled();
    expect((mocks.apiKeyMutationErrors[0] as Error & { code?: string }).code).toBe(
      'api_key_mutation_outcome_unknown'
    );

    await clickTab('source');

    expect(mocks.fetchConfigYaml).toHaveBeenCalledTimes(2);
    expect(renderer?.root.findByProps({ 'data-tab': 'source' }).props['data-active']).toBe(true);
  });

  it('marks Source stale after delete succeeds but canonical key refresh fails', async () => {
    mocks.fetchConfigYaml
      .mockResolvedValueOnce(INITIAL_YAML)
      .mockRejectedValueOnce(new Error('source refresh failed'));
    await mountPage();
    mocks.commitApiKeysText.mockClear();
    mocks.apiKeysList.mockRejectedValueOnce(new Error('canonical refresh failed'));

    await click('delete-key');

    expect(mocks.apiKeysDeleteValue).toHaveBeenCalledWith('sk-old');
    expect(mocks.commitApiKeysText).not.toHaveBeenCalled();
    expect(mocks.apiKeyMutationErrors).toHaveLength(1);
    expect((mocks.apiKeyMutationErrors[0] as Error & { code?: string }).code).toBe(
      'api_key_state_refresh_failed'
    );

    await clickTab('source');

    expect(mocks.fetchConfigYaml).toHaveBeenCalledTimes(2);
    expect(renderer?.root.findByProps({ 'data-tab': 'visual' }).props['data-active']).toBe(true);
    expect(renderer?.root.findAllByProps({ 'data-test': 'source-editor' })).toHaveLength(0);
    expect(mocks.saveConfigYaml).not.toHaveBeenCalled();
    expect(mocks.showNotification).toHaveBeenCalledWith('notification.refresh_failed', 'error');
  });

  it('keeps Source stale after a malformed post-write canonical response', async () => {
    mocks.fetchConfigYaml
      .mockResolvedValueOnce(INITIAL_YAML)
      .mockRejectedValueOnce(new Error('source refresh failed'));
    await mountPage();
    mocks.commitApiKeysText.mockClear();
    mocks.apiKeysList
      .mockResolvedValueOnce([])
      .mockRejectedValueOnce(new Error('Invalid API key list response'));

    await click('create-key');

    expect(mocks.apiKeysReplace).toHaveBeenCalledWith(['sk-new']);
    expect(mocks.commitApiKeysText).not.toHaveBeenCalled();
    expect(mocks.apiKeyMutationErrors).toHaveLength(1);
    expect((mocks.apiKeyMutationErrors[0] as Error & { code?: string }).code).toBe(
      'api_key_state_refresh_failed'
    );

    await clickTab('source');

    expect(mocks.fetchConfigYaml).toHaveBeenCalledTimes(2);
    expect(renderer?.root.findByProps({ 'data-tab': 'visual' }).props['data-active']).toBe(true);
  });

  it('keeps Source stale and skips alias migration after replace canonical refresh fails', async () => {
    mocks.fetchConfigYaml
      .mockResolvedValueOnce(INITIAL_YAML)
      .mockRejectedValueOnce(new Error('source refresh failed'));
    await mountPage();
    mocks.commitApiKeysText.mockClear();
    mocks.apiKeysList
      .mockResolvedValueOnce(['sk-old'])
      .mockRejectedValueOnce(new Error('canonical refresh failed'));

    await click('replace-key');

    expect(mocks.apiKeysReplaceValue).toHaveBeenCalledWith('sk-old', 'sk-new');
    expect(mocks.commitApiKeysText).not.toHaveBeenCalled();
    expect(mocks.apiKeyMutationErrors).toHaveLength(1);
    expect((mocks.apiKeyMutationErrors[0] as Error & { code?: string }).code).toBe(
      'api_key_state_refresh_failed'
    );

    await clickTab('source');

    expect(mocks.fetchConfigYaml).toHaveBeenCalledTimes(2);
    expect(renderer?.root.findByProps({ 'data-tab': 'visual' }).props['data-active']).toBe(true);
  });

  it('keeps a successful API-key commit when the source snapshot refresh fails', async () => {
    mocks.fetchConfigYaml
      .mockReset()
      .mockResolvedValueOnce(INITIAL_YAML)
      .mockRejectedValueOnce(new Error('snapshot refresh failed'));
    await mountPage();
    mocks.apiKeysList.mockResolvedValueOnce([]).mockResolvedValueOnce(['sk-new']);
    mocks.visualState.dirty = true;

    await click('create-key');

    expect(mocks.apiKeysReplace).toHaveBeenCalledWith(['sk-new']);
    expect(mocks.commitApiKeysText).toHaveBeenCalledWith('sk-new');
    expect(mocks.visualState.dirty).toBe(false);
    expect(mocks.saveConfigYaml).not.toHaveBeenCalled();
  });

  it('keeps the Visual tab and does not show the stale source buffer when refresh fails', async () => {
    mocks.fetchConfigYaml
      .mockReset()
      .mockResolvedValueOnce(INITIAL_YAML)
      .mockRejectedValueOnce(new Error('snapshot refresh failed'))
      .mockRejectedValueOnce(new Error('source refresh failed'));
    await mountPage();
    mocks.apiKeysList.mockResolvedValueOnce([]).mockResolvedValueOnce(['sk-new']);

    await click('create-key');
    await clickTab('source');

    expect(renderer?.root.findByProps({ 'data-tab': 'visual' }).props['data-active']).toBe(true);
    expect(renderer?.root.findAllByProps({ 'data-test': 'source-editor' })).toHaveLength(0);
    expect(mocks.showNotification).toHaveBeenCalledWith('notification.refresh_failed', 'error');
  });

  it('reloads the latest YAML before opening Source after a stale snapshot', async () => {
    mocks.fetchConfigYaml
      .mockReset()
      .mockResolvedValueOnce(INITIAL_YAML)
      .mockRejectedValueOnce(new Error('snapshot refresh failed'))
      .mockResolvedValueOnce(LATEST_WITHOUT_OLD_KEY);
    await mountPage();
    mocks.apiKeysList.mockResolvedValueOnce([]).mockResolvedValueOnce(['sk-new']);

    await click('create-key');
    await clickTab('source');

    const sourceEditor = renderer?.root.findByProps({ 'data-test': 'source-editor' });
    expect(sourceEditor?.props.value).toBe(LATEST_WITHOUT_OLD_KEY);
    expect(renderer?.root.findByProps({ 'data-tab': 'source' }).props['data-active']).toBe(true);
  });
});

describe('ConfigPage API-key replace preflight', () => {
  it('commits the canonical list when create preflight finds a duplicate', async () => {
    await mountPage();
    mocks.apiKeysList.mockResolvedValueOnce(['sk-new']);

    await click('create-key');

    expect(mocks.apiKeysReplace).not.toHaveBeenCalled();
    expect(mocks.commitApiKeysText).toHaveBeenCalledWith('sk-new');
    expect(mocks.apiKeyMutationErrors).toHaveLength(1);
    expect((mocks.apiKeyMutationErrors[0] as Error & { code?: string }).code).toBe(
      'api_key_duplicate'
    );
  });

  it('does not PATCH a stale old key and commits the canonical list', async () => {
    await mountPage();
    mocks.apiKeysList.mockResolvedValueOnce(['sk-other']);

    await click('replace-key');

    expect(mocks.apiKeysReplaceValue).not.toHaveBeenCalled();
    expect(mocks.commitApiKeysText).toHaveBeenCalledWith('sk-other');
    expect(mocks.showNotification).not.toHaveBeenCalledWith(
      'notification.save_failed',
      expect.anything()
    );
  });

  it('does not PATCH and commits the canonical list when the replacement key already exists', async () => {
    await mountPage();
    mocks.apiKeysList.mockResolvedValueOnce(['sk-old', 'sk-new']);

    await click('replace-key');

    expect(mocks.apiKeysReplaceValue).not.toHaveBeenCalled();
    expect(mocks.commitApiKeysText).toHaveBeenCalledWith('sk-old\nsk-new');
    expect(mocks.apiKeyMutationErrors).toHaveLength(1);
    expect((mocks.apiKeyMutationErrors[0] as Error & { code?: string }).code).toBe(
      'api_key_duplicate'
    );
  });

  it('orders normal replace as preflight GET, PATCH, canonical GET', async () => {
    const events: string[] = [];
    await mountPage();
    mocks.apiKeysList.mockImplementation(async () => {
      events.push('get');
      return events.filter((event) => event === 'get').length === 1 ? ['sk-old'] : ['sk-new'];
    });
    mocks.apiKeysReplaceValue.mockImplementation(async () => {
      events.push('patch');
    });

    await click('replace-key');

    expect(events).toEqual(['get', 'patch', 'get']);
    expect(mocks.apiKeysReplaceValue).toHaveBeenCalledWith('sk-old', 'sk-new');
  });

  it('sends the raw canonical old key when replacing a whitespace-padded entry', async () => {
    await mountPage();
    mocks.apiKeysList.mockResolvedValueOnce(['  sk-old  ']).mockResolvedValueOnce(['sk-new']);

    await click('replace-key');

    expect(mocks.apiKeysReplaceValue).toHaveBeenCalledWith('  sk-old  ', 'sk-new');
  });

  it('does not PATCH when the old runtime identity is canonically ambiguous', async () => {
    await mountPage();
    mocks.apiKeysList.mockResolvedValueOnce(['sk-old', '  sk-old  ']);

    await click('replace-key');

    expect(mocks.apiKeysReplaceValue).not.toHaveBeenCalled();
    expect(mocks.commitApiKeysText).toHaveBeenCalledWith('sk-old\n  sk-old  ');
    expect(mocks.apiKeyMutationErrors).toHaveLength(1);
    expect((mocks.apiKeyMutationErrors[0] as Error & { code?: string }).code).toBe(
      'api_key_ambiguous'
    );

    const fetchCallsAfterPreflight = mocks.fetchConfigYaml.mock.calls.length;
    await clickTab('source');
    expect(mocks.fetchConfigYaml).toHaveBeenCalledTimes(fetchCallsAfterPreflight);
  });

  it('does not PATCH when the new runtime identity already exists with whitespace', async () => {
    await mountPage();
    mocks.apiKeysList.mockResolvedValueOnce(['sk-old', '  sk-new  ']);

    await click('replace-key');

    expect(mocks.apiKeysReplaceValue).not.toHaveBeenCalled();
    expect(mocks.commitApiKeysText).toHaveBeenCalledWith('sk-old\n  sk-new  ');
    expect(mocks.apiKeyMutationErrors).toHaveLength(1);
    expect((mocks.apiKeyMutationErrors[0] as Error & { code?: string }).code).toBe(
      'api_key_duplicate'
    );
  });
});

describe('ConfigPage Manager/API-key operation lock', () => {
  it('blocks switching CPA bases while Visual config has unsaved changes', async () => {
    configureManagerMode();
    await mountPage();
    mocks.visualState.dirty = true;
    await clickTab('manager');

    await click('manager-change-cpa');
    await clickSave();

    expect(mocks.saveManagerConfig).not.toHaveBeenCalled();
    expect(mocks.reloadPage).not.toHaveBeenCalled();
    expect(mocks.showConfirmation).not.toHaveBeenCalled();
    expect(mocks.showNotification).toHaveBeenCalledWith(
      'config_management.manager.cpa_switch_unsaved_config',
      'warning'
    );
  });

  it('blocks switching CPA bases while Source has unsaved changes', async () => {
    configureManagerMode();
    await mountPage();
    await clickTab('source');

    const sourceEditor = renderer?.root.findByProps({ 'data-test': 'source-editor' });
    if (!sourceEditor) throw new Error('Source editor not found');
    act(() => {
      sourceEditor.props.onChange({ target: { value: `${INITIAL_YAML}# unsaved draft\n` } });
    });

    await clickTab('manager');
    await click('manager-change-cpa');
    await clickSave();

    expect(mocks.saveManagerConfig).not.toHaveBeenCalled();
    expect(mocks.reloadPage).not.toHaveBeenCalled();
    expect(mocks.showConfirmation).not.toHaveBeenCalled();
    expect(mocks.showNotification).toHaveBeenCalledWith(
      'config_management.manager.cpa_switch_unsaved_config',
      'warning'
    );
  });

  it('reloads once after a successful CPA base switch', async () => {
    configureManagerMode();
    await mountPage();
    await clickTab('manager');
    await click('manager-change-cpa');

    const saveDeferred = createDeferred<ManagerConfigResponse>();
    mocks.saveManagerConfig.mockReturnValueOnce(saveDeferred.promise);
    await clickSave();

    expect(mocks.showConfirmation).toHaveBeenCalledTimes(1);
    expect(mocks.saveManagerConfig).not.toHaveBeenCalled();
    const confirmation = getPendingConfirmation();
    let savePromise!: Promise<void>;
    await act(async () => {
      savePromise = confirmation.onConfirm() as Promise<void>;
      await Promise.resolve();
    });
    await flush();

    expect(mocks.saveManagerConfig).toHaveBeenCalledTimes(1);
    expect(mocks.reloadPage).not.toHaveBeenCalled();

    saveDeferred.resolve(MANAGER_CONFIG_RESPONSE);
    await act(async () => {
      await savePromise;
    });
    await flush();

    expect(mocks.reloadPage).toHaveBeenCalledTimes(1);
  });

  it('reloads after a CPA base save request fails', async () => {
    configureManagerMode();
    await mountPage();
    await clickTab('manager');
    await click('manager-change-cpa');
    mocks.saveManagerConfig.mockRejectedValueOnce(new Error('CPA switch failed'));
    await clickSave();

    const confirmation = getPendingConfirmation();
    await act(async () => {
      await confirmation.onConfirm();
    });
    await flush();

    expect(mocks.reloadPage).toHaveBeenCalledTimes(1);
  });

  it('does not reload for a Management Key-only save', async () => {
    configureManagerMode();
    await mountPage();
    await clickTab('manager');
    await click('manager-change-key');
    await clickSave();
    await confirmPending();

    expect(mocks.saveManagerConfig).toHaveBeenCalledTimes(1);
    expect(mocks.reloadPage).not.toHaveBeenCalled();
  });

  it('does not reload when a Management Key-only save request fails', async () => {
    configureManagerMode();
    await mountPage();
    await clickTab('manager');
    await click('manager-change-key');
    mocks.saveManagerConfig.mockRejectedValueOnce(new Error('Management Key rejected'));
    await clickSave();

    const confirmation = getPendingConfirmation();
    await act(async () => {
      await expect(confirmation.onConfirm()).rejects.toThrow('Management Key rejected');
    });
    await flush();

    expect(mocks.reloadPage).not.toHaveBeenCalled();
  });

  it('blocks API-key operation and tab changes while Manager Save is pending', async () => {
    configureManagerMode();
    await mountPage();
    mocks.apiKeysList.mockClear();
    await clickTab('manager');
    await click('manager-dirty');

    const saveDeferred = createDeferred<ManagerConfigResponse>();
    mocks.saveManagerConfig.mockReturnValueOnce(saveDeferred.promise);
    const { pending: savePromise } = await startPendingSave();

    expect(renderer?.root.findByProps({ 'data-tab': 'visual' }).props.disabled).toBe(true);
    expect(renderer?.root.findByProps({ 'data-tab': 'source' }).props.disabled).toBe(true);
    expect(renderer?.root.findByProps({ 'data-tab': 'manager' }).props.disabled).toBe(true);
    expect(renderer?.root.findByProps({ 'data-tab': 'manager' }).props['data-active']).toBe(true);

    expect(mocks.capturedApiKeyOperationStart).toEqual(expect.any(Function));
    expect(() => mocks.capturedApiKeyOperationStart!()).toThrow();
    expect(mocks.apiKeysList).not.toHaveBeenCalled();
    expect(mocks.apiKeysReplace).not.toHaveBeenCalled();
    expect(mocks.apiKeysReplaceValue).not.toHaveBeenCalled();
    expect(mocks.apiKeysDeleteValue).not.toHaveBeenCalled();
    saveDeferred.resolve(MANAGER_CONFIG_RESPONSE);
    await act(async () => {
      await savePromise;
    });
    await flush();

    expect(renderer?.root.findByProps({ 'data-tab': 'visual' }).props.disabled).toBe(false);
  });

  it('blocks Manager Save while an API-key operation is in flight', async () => {
    configureManagerMode();
    await mountPage();
    await clickTab('manager');
    await click('manager-dirty');

    expect(mocks.capturedApiKeyOperationStart).toEqual(expect.any(Function));
    act(() => {
      mocks.capturedApiKeyOperationStart!();
    });
    await flush();

    await clickSave();

    expect(mocks.saveManagerConfig).not.toHaveBeenCalled();

    expect(mocks.capturedApiKeyOperationEnd).toEqual(expect.any(Function));
    act(() => {
      mocks.capturedApiKeyOperationEnd!();
    });
    await flush();
  });

  it('releases the Manager Save lock after a successful request', async () => {
    configureManagerMode();
    await mountPage();
    await clickTab('manager');
    await click('manager-dirty');

    const saveDeferred = createDeferred<ManagerConfigResponse>();
    mocks.saveManagerConfig.mockReturnValueOnce(saveDeferred.promise);
    const { pending: savePromise } = await startPendingSave();

    saveDeferred.resolve(MANAGER_CONFIG_RESPONSE);
    await act(async () => {
      await savePromise;
    });
    await flush();

    await clickTab('visual');
    await click('create-key');

    expect(mocks.apiKeysList).toHaveBeenCalled();
    expect(mocks.apiKeysReplace).toHaveBeenCalledWith(['sk-new']);
    expect(mocks.reloadPage).not.toHaveBeenCalled();
  });

  it('releases the Manager Save lock after a failed request', async () => {
    configureManagerMode();
    await mountPage();
    await clickTab('manager');
    await click('manager-dirty');

    const saveDeferred = createDeferred<ManagerConfigResponse>();
    mocks.saveManagerConfig.mockReturnValueOnce(saveDeferred.promise);
    const { pending: savePromise } = await startPendingSave();

    saveDeferred.reject(new Error('Manager save failed'));
    await act(async () => {
      await savePromise;
    });
    await flush();

    await clickTab('visual');
    await click('create-key');

    expect(mocks.apiKeysList).toHaveBeenCalled();
    expect(mocks.apiKeysReplace).toHaveBeenCalledWith(['sk-new']);
  });
});

describe('ConfigPage v8 API-key persistence with the real visual config hook', () => {
  it.each([
    { operation: 'create', expectedKeys: ['sk-old', 'sk-new'] },
    { operation: 'replace', expectedKeys: ['sk-new'] },
    { operation: 'delete', expectedKeys: [] },
  ])(
    'keeps client and upstream keys separate across $operation, reload, and save',
    async ({ operation, expectedKeys }) => {
      mocks.useRealVisualConfig = true;
      const initialConfig = {
        debug: false,
        access: { 'api-keys': ['sk-old'] },
        'api-keys': {
          gemini: [{ keys: [{ 'api-key': 'upstream-gemini' }] }],
        },
      };
      let serverConfig = structuredClone(initialConfig);
      mocks.fetchConfigYaml.mockImplementation(async () => stringifyYaml(serverConfig));
      mocks.saveConfigYaml.mockImplementation(async (yaml: string) => {
        serverConfig = parseYaml(yaml);
      });
      mocks.apiKeysList.mockImplementation(async () => [...serverConfig.access['api-keys']]);
      mocks.apiKeysReplace.mockImplementation(async (keys: string[]) => {
        serverConfig.access['api-keys'] = [...keys];
      });
      mocks.apiKeysReplaceValue.mockImplementation(async (oldKey: string, newKey: string) => {
        serverConfig.access['api-keys'] = serverConfig.access['api-keys'].map((key) =>
          key === oldKey ? newKey : key
        );
      });
      mocks.apiKeysDeleteValue.mockImplementation(async (key: string) => {
        serverConfig.access['api-keys'] = serverConfig.access['api-keys'].filter(
          (existing) => existing !== key
        );
      });
      const displayedKeys = () =>
        renderer?.root.findByProps({ 'data-test': 'api-keys' }).children.join('');

      await mountPage();
      expect(displayedKeys()).toBe('sk-old');
      expect(mocks.apiKeysList).toHaveBeenCalledTimes(1);
      await click(`${operation}-key`);
      expect(mocks.apiKeyMutationErrors).toEqual([]);
      expect(displayedKeys()).toBe(expectedKeys.join('\n'));
      expect(mocks.saveConfigYaml).not.toHaveBeenCalled();
      if (operation === 'create') {
        expect(mocks.apiKeysReplace).toHaveBeenCalledWith(['sk-old', 'sk-new']);
      } else if (operation === 'replace') {
        expect(mocks.apiKeysReplaceValue).toHaveBeenCalledWith('sk-old', 'sk-new');
      } else {
        expect(mocks.apiKeysDeleteValue).toHaveBeenCalledWith('sk-old');
      }

      // A fresh mount must reflect the authoritative persisted list.
      act(() => renderer?.unmount());
      await mountPage();
      expect(displayedKeys()).toBe(expectedKeys.join('\n'));

      await click('enable-debug');
      await clickSave();
      await click('confirm-save');

      expect(mocks.saveConfigYaml).toHaveBeenCalledTimes(1);
      expect(serverConfig).toEqual({
        access: { 'api-keys': expectedKeys },
        'api-keys': initialConfig['api-keys'],
        observability: { logs: { debug: true } },
      });
      expect(displayedKeys()).toBe(expectedKeys.join('\n'));
    }
  );
});

describe('ConfigPage CPA v8 visual persistence', () => {
  it('resolves merged commercial mode when deciding the restart warning', async () => {
    mocks.useRealVisualConfig = true;
    let serverYaml = [
      'defaults: &server',
      '  commercial-mode: false',
      'server:',
      '  <<: *server',
      '',
    ].join('\n');
    mocks.fetchConfigYaml.mockImplementation(async () => serverYaml);
    mocks.saveConfigYaml.mockImplementation(async (yaml: string) => {
      serverYaml = yaml;
    });

    await mountPage();
    await click('enable-commercial');
    await clickSave();
    await click('confirm-save');

    const effective = parseYaml(serverYaml, { merge: true }) as {
      server?: Record<string, unknown>;
    };
    expect(effective.server?.['commercial-mode']).toBe(true);
    expect(mocks.showNotification).toHaveBeenCalledWith(
      'notification.commercial_mode_restart_required',
      'warning'
    );
  });

  it('saves commercial mode to server.commercial-mode and emits the restart warning', async () => {
    mocks.useRealVisualConfig = true;
    let serverConfig: {
      'config-version': number;
      server: { 'commercial-mode': boolean };
    } = {
      'config-version': 8,
      server: { 'commercial-mode': false },
    };
    mocks.fetchConfigYaml.mockImplementation(async () => stringifyYaml(serverConfig));
    mocks.saveConfigYaml.mockImplementation(async (yaml: string) => {
      serverConfig = parseYaml(yaml) as typeof serverConfig;
    });

    await mountPage();
    await click('enable-commercial');
    await clickSave();
    await click('confirm-save');

    expect(serverConfig.server['commercial-mode']).toBe(true);
    expect(serverConfig).not.toHaveProperty('commercial-mode');
    expect(mocks.showNotification).toHaveBeenCalledWith(
      'notification.commercial_mode_restart_required',
      'warning'
    );
  });

  it('blocks save, preserves dirty state, and notifies when visual YAML transform fails during preview', async () => {
    mocks.useRealVisualConfig = false;
    mocks.fetchConfigYaml.mockResolvedValue('port: 8317\n');
    mocks.applyVisualChangesToYaml.mockImplementation(() => {
      throw new Error('YAML transform failed');
    });

    await mountPage();
    mocks.visualState.dirty = true;
    act(() => {
      renderer?.update(<ConfigPage />);
    });
    await clickSave();

    expect(mocks.saveConfigYaml).not.toHaveBeenCalled();
    expect(renderer?.root.findAllByProps({ 'data-testid': 'diff-modal' })).toHaveLength(0);
    expect(mocks.showNotification).toHaveBeenCalledWith(
      'notification.save_failed: YAML transform failed',
      'error'
    );
    expect(mocks.showNotification).not.toHaveBeenCalledWith(
      'config_management.diff.no_changes',
      'info'
    );
  });

  it('blocks confirm save and notifies when visual YAML transform fails on server refresh', async () => {
    mocks.useRealVisualConfig = false;
    mocks.fetchConfigYaml
      .mockResolvedValueOnce('port: 8317\n')
      .mockResolvedValueOnce('port: 8317\n')
      .mockResolvedValueOnce('port: 9000\n');
    mocks.applyVisualChangesToYaml
      .mockImplementationOnce(() => 'port: 8318\n')
      .mockImplementationOnce(() => {
        throw new Error('Refresh transform failed');
      });

    await mountPage();
    mocks.visualState.dirty = true;
    act(() => {
      renderer?.update(<ConfigPage />);
    });
    await clickSave();
    await click('confirm-save');

    expect(mocks.saveConfigYaml).not.toHaveBeenCalled();
    expect(mocks.showNotification).toHaveBeenCalledWith(
      'notification.save_failed: Refresh transform failed',
      'error'
    );
    expect(mocks.showNotification).not.toHaveBeenCalledWith(
      'config_management.diff.no_changes',
      'info'
    );
  });
});

describe('ConfigPage online /api-keys hydration and lifecycle consistency', () => {
  const V8_EMPTY_ACCESS_WITH_PROVIDER_MAP = [
    'config-version: 8',
    'access:',
    '  api-keys: []',
    'api-keys:',
    '  gemini:',
    '    - keys:',
    '        - api-key: upstream-gemini',
    'observability:',
    '  logs:',
    '    debug: false',
    '',
  ].join('\n');

  const displayedKeys = () =>
    renderer?.root.findByProps({ 'data-test': 'api-keys' }).children.join('') ?? '';

  it('hydrates from /api-keys when v8 YAML access.api-keys is empty without rewriting YAML', async () => {
    mocks.useRealVisualConfig = true;
    mocks.fetchConfigYaml.mockResolvedValue(V8_EMPTY_ACCESS_WITH_PROVIDER_MAP);
    mocks.apiKeysList.mockResolvedValue(['cpamp_sk_…1111', 'sk-…2222']);

    await mountPage();

    expect(mocks.apiKeysList).toHaveBeenCalledTimes(1);
    expect(displayedKeys()).toBe('cpamp_sk_…1111\nsk-…2222');
    expect(mocks.saveConfigYaml).not.toHaveBeenCalled();
    expect(
      renderer?.root.findAllByProps({ 'aria-label': 'config_management.save' })
    ).toHaveLength(0);

    // Switching Visual -> Source preserves the original raw YAML verbatim (no implicit write).
    await clickTab('source');
    expect(renderer?.root.findByProps({ 'data-test': 'source-editor' }).props.value).toBe(
      V8_EMPTY_ACCESS_WITH_PROVIDER_MAP
    );

    // Switching back Source -> Visual keeps the online API keys instead of regressing to empty.
    await clickTab('visual');
    expect(displayedKeys()).toBe('cpamp_sk_…1111\nsk-…2222');
  });

  it('degrades to YAML on initial /api-keys failure and recovers on clean switch to Visual', async () => {
    mocks.useRealVisualConfig = true;
    const v8WithYamlKeys = [
      'config-version: 8',
      'access:',
      '  api-keys:',
      '    - sk-from-yaml',
      'api-keys:',
      '  gemini:',
      '    - keys:',
      '        - api-key: upstream-gemini',
      '',
    ].join('\n');
    mocks.fetchConfigYaml.mockResolvedValue(v8WithYamlKeys);
    mocks.apiKeysList
      .mockRejectedValueOnce(new Error('/api-keys temporarily unavailable'))
      .mockResolvedValueOnce(['sk-online-1', 'sk-online-2']);

    await mountPage();
    expect(displayedKeys()).toBe('sk-from-yaml');

    await clickTab('source');
    await clickTab('visual');
    expect(displayedKeys()).toBe('sk-online-1\nsk-online-2');
  });

  it('does not misparse v8 root provider mapping when /api-keys fails and access.api-keys is empty', async () => {
    mocks.useRealVisualConfig = true;
    mocks.fetchConfigYaml.mockResolvedValue(V8_EMPTY_ACCESS_WITH_PROVIDER_MAP);
    mocks.apiKeysList.mockRejectedValue(new Error('/api-keys unavailable'));

    await mountPage();
    expect(displayedKeys()).toBe('');
  });

  it('retains previously loaded online keys across reload, save, Visual/Source no-op saves, and temporary /api-keys outages', async () => {
    mocks.useRealVisualConfig = true;
    let serverYaml = V8_EMPTY_ACCESS_WITH_PROVIDER_MAP;
    mocks.fetchConfigYaml.mockImplementation(async () => serverYaml);
    mocks.saveConfigYaml.mockImplementation(async (yaml: string) => {
      serverYaml = yaml;
    });
    mocks.apiKeysList
      .mockResolvedValueOnce(['sk-…1111', 'sk-…2222']) // initial mount
      .mockResolvedValueOnce(['sk-…1111', 'sk-…2222', 'sk-…3333']) // manual reload
      .mockRejectedValueOnce(new Error('temporary /api-keys outage')) // post-save reload
      .mockRejectedValueOnce(new Error('still unavailable on clean visual switch')) // Source -> Visual retry
      .mockRejectedValueOnce(new Error('still unavailable on reload before visual no-op')) // reload before Visual no-op
      .mockRejectedValueOnce(new Error('still unavailable on Visual no-op')) // Visual no-op save
      .mockRejectedValueOnce(new Error('still unavailable on Source no-op')) // Source no-op save
      .mockResolvedValueOnce(['sk-…1111', 'sk-…2222', 'sk-…3333', 'sk-…4444']); // recovered on next clean switch

    await mountPage();
    expect(displayedKeys()).toBe('sk-…1111\nsk-…2222');

    // Manual reload picks up the latest online keys.
    await clickReload();
    expect(displayedKeys()).toBe('sk-…1111\nsk-…2222\nsk-…3333');

    // Normal Visual save succeeds even when /api-keys fails during post-save reload,
    // preserves provider mapping, and retains the previously fetched online key list.
    await click('enable-debug');
    await clickSave();
    await click('confirm-save');

    expect(mocks.saveConfigYaml).toHaveBeenCalledTimes(1);
    expect(mocks.showNotification).toHaveBeenCalledWith(
      'config_management.save_success',
      'success'
    );
    const saved = parseYaml(serverYaml) as Record<string, unknown>;
    expect(saved.access).toEqual({ 'api-keys': [] });
    expect(saved['api-keys']).toEqual({
      gemini: [{ keys: [{ 'api-key': 'upstream-gemini' }] }],
    });
    expect(saved.observability).toEqual({ logs: { debug: true } });
    expect(displayedKeys()).toBe('sk-…1111\nsk-…2222\nsk-…3333');

    // Clean Source -> Visual retries /api-keys after the outage and retains fallback if still failing.
    await clickTab('source');
    await clickTab('visual');
    expect(displayedKeys()).toBe('sk-…1111\nsk-…2222\nsk-…3333');

    // Actual Visual mode no-op save: reload with debug: false, then server concurrently becomes debug: true,
    // user enables debug in Visual and clicks Save -> diffOriginal === nextMergedYaml -> no_changes.
    serverYaml = V8_EMPTY_ACCESS_WITH_PROVIDER_MAP;
    await clickReload();
    expect(displayedKeys()).toBe('sk-…1111\nsk-…2222\nsk-…3333');
    serverYaml = V8_EMPTY_ACCESS_WITH_PROVIDER_MAP.replace('debug: false', 'debug: true');
    await click('enable-debug');
    await clickSave();
    expect(mocks.showNotification).toHaveBeenCalledWith(
      'config_management.diff.no_changes',
      'info'
    );
    expect(displayedKeys()).toBe('sk-…1111\nsk-…2222\nsk-…3333');

    // Source mode no-op save (Source buffer matches server YAML) also retains online keys,
    // and once /api-keys recovers, the next clean Source -> Visual switch refreshes to the new list.
    await clickTab('source');
    const sourceEditor = renderer?.root.findByProps({ 'data-test': 'source-editor' });
    act(() => {
      sourceEditor?.props.onChange({ target: { value: serverYaml } });
    });
    await flush();
    await clickSave();
    expect(mocks.showNotification).toHaveBeenCalledWith(
      'config_management.diff.no_changes',
      'info'
    );
    await clickTab('visual');
    expect(displayedKeys()).toBe('sk-…1111\nsk-…2222\nsk-…3333\nsk-…4444');
  });

  it('preserves Source drafts on tab switching and respects explicit Source api-keys edits', async () => {
    mocks.useRealVisualConfig = true;
    mocks.fetchConfigYaml.mockResolvedValue(V8_EMPTY_ACCESS_WITH_PROVIDER_MAP);
    mocks.apiKeysList.mockResolvedValue(['sk-…1111', 'sk-…2222']);

    await mountPage();
    expect(displayedKeys()).toBe('sk-…1111\nsk-…2222');

    // 1) Editing an unrelated field in Source preserves the Source draft AND keeps online keys in Visual.
    await clickTab('source');
    const unrelatedDraft = V8_EMPTY_ACCESS_WITH_PROVIDER_MAP.replace('debug: false', 'debug: true');
    act(() => {
      renderer?.root
        .findByProps({ 'data-test': 'source-editor' })
        .props.onChange({ target: { value: unrelatedDraft } });
    });
    await flush();

    await clickTab('visual');
    expect(displayedKeys()).toBe('sk-…1111\nsk-…2222');
    await clickTab('source');
    expect(renderer?.root.findByProps({ 'data-test': 'source-editor' }).props.value).toBe(
      unrelatedDraft
    );

    // 2) Explicitly editing access.api-keys in Source keeps the Source draft authoritative.
    const explicitKeyDraft = unrelatedDraft.replace(
      '  api-keys: []',
      '  api-keys:\n    - sk-manual-source'
    );
    act(() => {
      renderer?.root
        .findByProps({ 'data-test': 'source-editor' })
        .props.onChange({ target: { value: explicitKeyDraft } });
    });
    await flush();

    await clickTab('visual');
    expect(displayedKeys()).toBe('sk-manual-source');
    await clickTab('source');
    expect(renderer?.root.findByProps({ 'data-test': 'source-editor' }).props.value).toBe(
      explicitKeyDraft
    );
  });

  it('does not let YAML re-parse errors overwrite an already fetched online API-key list', async () => {
    mocks.useRealVisualConfig = true;
    mocks.fetchConfigYaml.mockResolvedValue(V8_EMPTY_ACCESS_WITH_PROVIDER_MAP);
    mocks.apiKeysList.mockResolvedValue(['sk-…1111', 'sk-…2222']);

    await mountPage();
    expect(displayedKeys()).toBe('sk-…1111\nsk-…2222');

    // Enter invalid YAML in Source and attempt to switch to Visual.
    await clickTab('source');
    const brokenYaml = 'config-version: 8\naccess:\n  api-keys: [broken\n';
    act(() => {
      renderer?.root
        .findByProps({ 'data-test': 'source-editor' })
        .props.onChange({ target: { value: brokenYaml } });
    });
    await flush();

    await clickTab('visual');
    expect(renderer?.root.findByProps({ 'data-tab': 'source' }).props['data-active']).toBe(true);
    expect(renderer?.root.findByProps({ 'data-test': 'source-editor' }).props.value).toBe(
      brokenYaml
    );

    // Fix YAML syntax (keeping access.api-keys empty) and switch to Visual: online keys survive.
    const repairedYaml = V8_EMPTY_ACCESS_WITH_PROVIDER_MAP.replace('debug: false', 'debug: true');
    act(() => {
      renderer?.root
        .findByProps({ 'data-test': 'source-editor' })
        .props.onChange({ target: { value: repairedYaml } });
    });
    await flush();

    await clickTab('visual');
    expect(renderer?.root.findByProps({ 'data-tab': 'visual' }).props['data-active']).toBe(true);
    expect(displayedKeys()).toBe('sk-…1111\nsk-…2222');
  });

  it('keeps online API keys when initial server YAML fails to parse and user repairs it in Source', async () => {
    mocks.useRealVisualConfig = true;
    mocks.fetchConfigYaml.mockResolvedValue('config-version: 8\naccess:\n  api-keys: [broken\n');
    mocks.apiKeysList.mockResolvedValue(['sk-…1111', 'sk-…2222']);

    await mountPage();
    // Invalid YAML automatically switches to Source.
    expect(renderer?.root.findByProps({ 'data-tab': 'source' }).props['data-active']).toBe(true);

    act(() => {
      renderer?.root
        .findByProps({ 'data-test': 'source-editor' })
        .props.onChange({ target: { value: V8_EMPTY_ACCESS_WITH_PROVIDER_MAP } });
    });
    await flush();

    await clickTab('visual');
    expect(renderer?.root.findByProps({ 'data-tab': 'visual' }).props['data-active']).toBe(true);
    expect(displayedKeys()).toBe('sk-…1111\nsk-…2222');
  });

  it('allows normal Visual and Source saves without blocking even when /api-keys is unavailable', async () => {
    mocks.useRealVisualConfig = true;
    let serverYaml = [
      'config-version: 8',
      'access:',
      '  api-keys:',
      '    - sk-existing-1',
      'observability:',
      '  logs:',
      '    debug: false',
      '',
    ].join('\n');
    mocks.fetchConfigYaml.mockImplementation(async () => serverYaml);
    mocks.saveConfigYaml.mockImplementation(async (yaml: string) => {
      serverYaml = yaml;
    });
    mocks.apiKeysList.mockRejectedValue(new Error('/api-keys unavailable'));

    await mountPage();
    expect(displayedKeys()).toBe('sk-existing-1');

    await click('enable-debug');
    await clickSave();
    await click('confirm-save');

    expect(mocks.saveConfigYaml).toHaveBeenCalledTimes(1);
    expect(mocks.showNotification).toHaveBeenCalledWith(
      'config_management.save_success',
      'success'
    );
    expect(parseYaml(serverYaml)).toEqual({
      'config-version': 8,
      access: { 'api-keys': ['sk-existing-1'] },
      observability: { logs: { debug: true } },
    });
    expect(displayedKeys()).toBe('sk-existing-1');

    // Source save also succeeds when /api-keys is unavailable.
    await clickTab('source');
    const sourceEdited = serverYaml.replace('debug: true', 'debug: false');
    act(() => {
      renderer?.root
        .findByProps({ 'data-test': 'source-editor' })
        .props.onChange({ target: { value: sourceEdited } });
    });
    await flush();
    await clickSave();
    await click('confirm-save');

    expect(mocks.saveConfigYaml).toHaveBeenCalledTimes(2);
    expect(parseYaml(serverYaml)).toEqual({
      'config-version': 8,
      access: { 'api-keys': ['sk-existing-1'] },
      observability: { logs: { debug: false } },
    });
  });

  it('does not let a slow reload /api-keys or YAML response clobber newer Source edits after Manager tab round-trip', async () => {
    mocks.useRealVisualConfig = true;
    configureManagerMode();
    const deferredReloadKeys = createDeferred<string[]>();
    const deferredReloadYaml = createDeferred<string>();
    mocks.fetchConfigYaml
      .mockResolvedValueOnce(V8_EMPTY_ACCESS_WITH_PROVIDER_MAP)
      .mockImplementationOnce(() => deferredReloadYaml.promise);
    mocks.apiKeysList
      .mockResolvedValueOnce(['sk-…1111'])
      .mockImplementationOnce(() => deferredReloadKeys.promise);

    await mountPage();
    expect(displayedKeys()).toBe('sk-…1111');

    // Trigger Reload where YAML returns quickly while /api-keys stays pending.
    const reloadButton = renderer?.root.findByProps({ 'aria-label': 'config_management.reload' });
    act(() => {
      reloadButton?.props.onClick();
    });
    await act(async () => {
      deferredReloadYaml.resolve(V8_EMPTY_ACCESS_WITH_PROVIDER_MAP);
      await Promise.resolve();
    });
    await flush();

    // Switch Manager -> Source and start editing YAML while the old /api-keys is still pending.
    await clickTab('manager');
    await clickTab('source');
    const editedDraft = V8_EMPTY_ACCESS_WITH_PROVIDER_MAP.replace('debug: false', 'debug: true');
    act(() => {
      renderer?.root
        .findByProps({ 'data-test': 'source-editor' })
        .props.onChange({ target: { value: editedDraft } });
    });
    await flush();

    // Resolve the stale /api-keys response from Reload; Source draft and dirty save action survive.
    await act(async () => {
      deferredReloadKeys.resolve(['sk-…stale']);
      await Promise.resolve();
    });
    await flush();

    expect(renderer?.root.findByProps({ 'data-test': 'source-editor' }).props.value).toBe(
      editedDraft
    );
    expect(
      renderer?.root.findAllByProps({ 'aria-label': 'config_management.save' }).length
    ).toBeGreaterThan(0);
  });

  it('does not let an in-flight Reload YAML response overwrite Source edits after Manager round-trip', async () => {
    mocks.useRealVisualConfig = true;
    configureManagerMode();
    const deferredReloadYaml = createDeferred<string>();
    mocks.fetchConfigYaml
      .mockResolvedValueOnce(V8_EMPTY_ACCESS_WITH_PROVIDER_MAP)
      .mockImplementationOnce(() => deferredReloadYaml.promise);
    mocks.apiKeysList.mockResolvedValue(['sk-…1111']);

    await mountPage();

    // Start Reload while YAML fetch stays pending, then switch to Manager -> Source and edit.
    const reloadButton = renderer?.root.findByProps({ 'aria-label': 'config_management.reload' });
    act(() => {
      reloadButton?.props.onClick();
    });
    await clickTab('manager');
    await clickTab('source');
    const editedDraft = V8_EMPTY_ACCESS_WITH_PROVIDER_MAP.replace('debug: false', 'debug: true');
    act(() => {
      renderer?.root
        .findByProps({ 'data-test': 'source-editor' })
        .props.onChange({ target: { value: editedDraft } });
    });
    await flush();

    await act(async () => {
      deferredReloadYaml.resolve(V8_EMPTY_ACCESS_WITH_PROVIDER_MAP);
      await Promise.resolve();
    });
    await flush();

    expect(renderer?.root.findByProps({ 'data-test': 'source-editor' }).props.value).toBe(
      editedDraft
    );
    expect(
      renderer?.root.findAllByProps({ 'aria-label': 'config_management.save' }).length
    ).toBeGreaterThan(0);
  });

  it('does not resurrect pre-clear cached keys after explicitly clearing v8 or v7 client keys when /api-keys fails', async () => {
    mocks.useRealVisualConfig = true;
    const scenarios = [
      {
        initial: [
          'config-version: 8',
          'access:',
          '  api-keys:',
          '    - sk-old',
          'observability:',
          '  logs:',
          '    debug: false',
          '',
        ].join('\n'),
        cleared: [
          'config-version: 8',
          'access:',
          '  api-keys: []',
          'observability:',
          '  logs:',
          '    debug: false',
          '',
        ].join('\n'),
      },
      {
        initial: 'port: 8317\napi-keys:\n  - sk-old\n',
        cleared: 'port: 8317\napi-keys: []\n',
      },
    ];

    for (const scenario of scenarios) {
      let serverYaml = scenario.initial;
      mocks.fetchConfigYaml.mockReset().mockImplementation(async () => serverYaml);
      mocks.saveConfigYaml.mockReset().mockImplementation(async (yaml: string) => {
        serverYaml = yaml;
      });
      mocks.apiKeysList
        .mockReset()
        .mockResolvedValueOnce(['sk-old'])
        .mockRejectedValue(new Error('/api-keys unavailable after clear'));

      await mountPage();
      expect(displayedKeys()).toBe('sk-old');

      await clickTab('source');
      act(() => {
        renderer?.root
          .findByProps({ 'data-test': 'source-editor' })
          .props.onChange({ target: { value: scenario.cleared } });
      });
      await flush();
      await clickSave();
      await click('confirm-save');

      await clickTab('visual');
      expect(displayedKeys()).toBe('');

      act(() => renderer?.unmount());
      renderer = null;
    }
  });

  it('does not restore stale pre-mutation keys after canonical refresh failure, Source recovery, and unrelated draft switch', async () => {
    mocks.useRealVisualConfig = true;
    const initialYaml = 'config-version: 8\naccess:\n  api-keys:\n    - sk-old\nobservability:\n  logs:\n    debug: false\n';
    const postDeleteYaml = 'config-version: 8\naccess:\n  api-keys: []\nobservability:\n  logs:\n    debug: false\n';
    mocks.fetchConfigYaml
      .mockResolvedValueOnce(initialYaml)
      .mockResolvedValueOnce(postDeleteYaml);
    mocks.apiKeysList
      .mockResolvedValueOnce(['sk-old']) // initial load
      .mockRejectedValueOnce(new Error('canonical list failed after delete')) // post-delete canonical GET
      .mockRejectedValueOnce(new Error('still failing on clean switch')); // clean Source -> Visual retry
    mocks.apiKeysDeleteValue.mockResolvedValue(undefined);

    await mountPage();
    expect(displayedKeys()).toBe('sk-old');

    // Trigger delete where canonical post-mutation GET fails (cache invalidated).
    await click('delete-key');
    expect(mocks.apiKeyMutationErrors).toHaveLength(1);

    // Recover fresh Source snapshot (now empty), edit an unrelated field, and switch to Visual.
    await clickTab('source');
    const unrelatedDraft = postDeleteYaml.replace('debug: false', 'debug: true');
    act(() => {
      renderer?.root
        .findByProps({ 'data-test': 'source-editor' })
        .props.onChange({ target: { value: unrelatedDraft } });
    });
    await flush();
    await clickTab('visual');
    expect(displayedKeys()).toBe('');
  });

  it('overwrites previously cached online keys when /api-keys authoritatively returns an empty list', async () => {
    mocks.useRealVisualConfig = true;
    mocks.fetchConfigYaml.mockResolvedValue(V8_EMPTY_ACCESS_WITH_PROVIDER_MAP);
    mocks.apiKeysList
      .mockResolvedValueOnce(['sk-…1111', 'sk-…2222'])
      .mockResolvedValueOnce([]);

    await mountPage();
    expect(displayedKeys()).toBe('sk-…1111\nsk-…2222');

    await clickReload();
    expect(displayedKeys()).toBe('');
  });

  it('aborts pending async Visual tab retry when user switches to Manager before /api-keys resolves', async () => {
    mocks.useRealVisualConfig = true;
    configureManagerMode();
    const deferredRetry = createDeferred<string[]>();
    mocks.fetchConfigYaml.mockResolvedValue(V8_EMPTY_ACCESS_WITH_PROVIDER_MAP);
    mocks.apiKeysList
      .mockRejectedValueOnce(new Error('initial outage'))
      .mockImplementationOnce(() => deferredRetry.promise);

    await mountPage();
    expect(displayedKeys()).toBe('');

    await clickTab('source');
    // Click Visual to start async /api-keys retry without awaiting resolution yet.
    const visualTabBtn = renderer?.root.findByProps({ 'data-tab': 'visual' });
    act(() => {
      void visualTabBtn?.props.onClick();
    });
    // Immediately switch to Manager before /api-keys settles.
    await clickTab('manager');
    expect(renderer?.root.findByProps({ 'data-tab': 'manager' }).props['data-active']).toBe(true);

    await act(async () => {
      deferredRetry.resolve(['sk-…1111']);
      await Promise.resolve();
    });
    await flush();

    // Active tab and localStorage must remain on Manager, not flipped back to Visual.
    expect(renderer?.root.findByProps({ 'data-tab': 'manager' }).props['data-active']).toBe(true);
    expect(localStorage.setItem).toHaveBeenLastCalledWith('config-management:tab', 'manager');
  });

  it('retains online API keys across confirm-save server-drift no-changes branch', async () => {
    mocks.useRealVisualConfig = true;
    const serverUpdatedYaml = V8_EMPTY_ACCESS_WITH_PROVIDER_MAP.replace(
      'debug: false',
      'debug: true'
    );
    mocks.fetchConfigYaml
      .mockResolvedValueOnce(V8_EMPTY_ACCESS_WITH_PROVIDER_MAP) // initial load
      .mockResolvedValueOnce(V8_EMPTY_ACCESS_WITH_PROVIDER_MAP) // handleSave preview
      .mockResolvedValueOnce(serverUpdatedYaml); // handleConfirmSave drift -> now matches visual change
    mocks.apiKeysList
      .mockResolvedValueOnce(['sk-…1111', 'sk-…2222'])
      .mockRejectedValueOnce(new Error('temporary outage during drift no-op'));

    await mountPage();
    expect(displayedKeys()).toBe('sk-…1111\nsk-…2222');

    await click('enable-debug');
    await clickSave();
    await click('confirm-save');

    expect(mocks.saveConfigYaml).not.toHaveBeenCalled();
    expect(mocks.showNotification).toHaveBeenCalledWith(
      'config_management.diff.no_changes',
      'info'
    );
    expect(displayedKeys()).toBe('sk-…1111\nsk-…2222');
  });

  it('handles unmount while initial /api-keys hydration is still pending without errors', async () => {
    mocks.useRealVisualConfig = true;
    const deferredKeys = createDeferred<string[]>();
    mocks.fetchConfigYaml.mockResolvedValue(V8_EMPTY_ACCESS_WITH_PROVIDER_MAP);
    mocks.apiKeysList.mockImplementationOnce(() => deferredKeys.promise);

    await mountPage();
    act(() => {
      renderer?.unmount();
    });
    renderer = null;

    await act(async () => {
      deferredKeys.resolve(['sk-…after-unmount']);
      await Promise.resolve();
    });
    await flush();
    expect(mocks.showNotification).not.toHaveBeenCalled();
  });

  it('does not overwrite reloaded non-empty YAML keys with pre-reload cache after unrelated Source edit or Manager round-trip', async () => {
    mocks.useRealVisualConfig = true;
    configureManagerMode();
    const initialYaml =
      'config-version: 8\naccess:\n  api-keys:\n    - sk-old\nobservability:\n  logs:\n    debug: false\n';
    const replacedYaml =
      'config-version: 8\naccess:\n  api-keys:\n    - sk-new\nobservability:\n  logs:\n    debug: false\n';
    const deferredReloadKeys = createDeferred<string[]>();
    mocks.fetchConfigYaml
      .mockResolvedValueOnce(initialYaml)
      .mockResolvedValueOnce(replacedYaml);
    mocks.apiKeysList
      .mockResolvedValueOnce(['sk-old'])
      .mockImplementationOnce(() => deferredReloadKeys.promise)
      .mockResolvedValueOnce(['sk-new']);

    await mountPage();
    expect(displayedKeys()).toBe('sk-old');

    // Reload returns new YAML immediately while /api-keys remains pending.
    await clickReload();
    expect(displayedKeys()).toBe('sk-new');

    // Switch to Source, make an unrelated edit (cancelling Reload's /api-keys), and switch back to Visual.
    await clickTab('source');
    const unrelatedDraft = replacedYaml.replace('debug: false', 'debug: true');
    act(() => {
      renderer?.root
        .findByProps({ 'data-test': 'source-editor' })
        .props.onChange({ target: { value: unrelatedDraft } });
    });
    await flush();
    await clickTab('visual');
    expect(displayedKeys()).toBe('sk-new');

    // Even after the cancelled reload /api-keys resolves with a different sentinel value,
    // Visual still displays sk-new (proving the stale response was dropped).
    await act(async () => {
      deferredReloadKeys.resolve(['sk-cancelled-stale']);
      await Promise.resolve();
    });
    await flush();
    expect(displayedKeys()).toBe('sk-new');

    // Manager round-trip also does not resurrect sk-old.
    await clickTab('manager');
    await clickTab('visual');
    expect(displayedKeys()).toBe('sk-new');
  });

  it('does not resurrect cached keys when server cleared v8 or v7 keys before Save preview and post-save /api-keys fails', async () => {
    mocks.useRealVisualConfig = true;
    const scenarios = [
      {
        initial:
          'config-version: 8\naccess:\n  api-keys:\n    - sk-old\nobservability:\n  logs:\n    debug: false\n',
        serverCleared:
          'config-version: 8\naccess:\n  api-keys: []\nobservability:\n  logs:\n    debug: false\n',
      },
      {
        initial: 'port: 8317\ndebug: false\napi-keys:\n  - sk-old\n',
        serverCleared: 'port: 8317\ndebug: false\napi-keys: []\n',
      },
    ];

    for (const scenario of scenarios) {
      let serverYaml = scenario.initial;
      mocks.fetchConfigYaml.mockReset().mockImplementation(async () => serverYaml);
      mocks.saveConfigYaml.mockReset().mockImplementation(async (yaml: string) => {
        serverYaml = yaml;
      });
      mocks.apiKeysList
        .mockReset()
        .mockResolvedValueOnce(['sk-old'])
        .mockRejectedValue(new Error('/api-keys unavailable after save'));

      await mountPage();
      expect(displayedKeys()).toBe('sk-old');

      // Server externally clears keys before user clicks Save on an unrelated Visual edit.
      serverYaml = scenario.serverCleared;
      await click('enable-debug');
      await clickSave();
      await click('confirm-save');

      expect(mocks.saveConfigYaml).toHaveBeenCalledTimes(1);
      expect(displayedKeys()).toBe('');

      act(() => renderer?.unmount());
      renderer = null;
    }
  });

  it('does not resurrect cached keys when server clears keys during confirm-save drift re-preview and /api-keys fails', async () => {
    mocks.useRealVisualConfig = true;
    const initialYaml =
      'config-version: 8\naccess:\n  api-keys:\n    - sk-old\nobservability:\n  logs:\n    debug: false\n';
    const serverClearedYaml =
      'config-version: 8\naccess:\n  api-keys: []\nobservability:\n  logs:\n    debug: false\n';
    let serverYaml = initialYaml;
    mocks.fetchConfigYaml.mockImplementation(async () => serverYaml);
    mocks.saveConfigYaml.mockImplementation(async (yaml: string) => {
      serverYaml = yaml;
    });
    mocks.apiKeysList
      .mockResolvedValueOnce(['sk-old'])
      .mockRejectedValue(new Error('/api-keys unavailable'));

    await mountPage();
    expect(displayedKeys()).toBe('sk-old');

    // Open Save preview while server still has sk-old.
    await click('enable-debug');
    await clickSave();

    // Server clears keys before first Confirm Save -> drift re-preview updates previewServerYaml.
    serverYaml = serverClearedYaml;
    await click('confirm-save');
    expect(mocks.saveConfigYaml).not.toHaveBeenCalled();

    // Second Confirm Save applies debug: true on empty keys; post-save /api-keys fails.
    await click('confirm-save');
    expect(mocks.saveConfigYaml).toHaveBeenCalledTimes(1);
    expect(displayedKeys()).toBe('');
  });

  it('marks pre-reload cache stale while scheduled /api-keys refresh is pending on clean tab switches', async () => {
    mocks.useRealVisualConfig = true;
    const nonEmptyYaml =
      'config-version: 8\naccess:\n  api-keys:\n    - sk-yaml-new\nobservability:\n  logs:\n    debug: false\n';
    const deferredReloadKeys = createDeferred<string[]>();
    mocks.fetchConfigYaml
      .mockResolvedValueOnce(V8_EMPTY_ACCESS_WITH_PROVIDER_MAP)
      .mockResolvedValueOnce(nonEmptyYaml);
    mocks.apiKeysList
      .mockResolvedValueOnce(['sk-online-old'])
      .mockImplementationOnce(() => deferredReloadKeys.promise)
      .mockRejectedValueOnce(new Error('/api-keys still down on clean switch'));

    await mountPage();
    expect(displayedKeys()).toBe('sk-online-old');

    await clickReload();
    expect(displayedKeys()).toBe('sk-yaml-new');

    // Clean Visual -> Source -> Visual while reload /api-keys is still pending must not revert to sk-online-old.
    await clickTab('source');
    await clickTab('visual');
    expect(displayedKeys()).toBe('sk-yaml-new');
  });

  it('computes fallback and Source draft override semantics cleanly', () => {
    expect(
      resolveOnlineApiKeysFallback({
        yamlApiKeysText: '',
        previousOnlineApiKeysText: 'sk-…1111',
      })
    ).toEqual({
      shouldCommit: true,
      nextApiKeysText: 'sk-…1111',
      nextCachedOnlineApiKeysText: 'sk-…1111',
    });

    expect(
      resolveOnlineApiKeysFallback({
        yamlApiKeysText: '',
        previousOnlineApiKeysText: 'sk-old',
        previousYamlApiKeysText: 'sk-old',
      })
    ).toEqual({
      shouldCommit: false,
      nextApiKeysText: '',
      nextCachedOnlineApiKeysText: null,
    });

    expect(
      resolveOnlineApiKeysFallback({
        yamlApiKeysText: '',
        previousOnlineApiKeysText: 'sk-old',
        allowRetainPreviousOnline: false,
      })
    ).toEqual({
      shouldCommit: false,
      nextApiKeysText: '',
      nextCachedOnlineApiKeysText: null,
    });

    expect(
      resolveOnlineApiKeysFallback({
        yamlApiKeysText: 'sk-from-yaml',
        previousOnlineApiKeysText: 'sk-stale',
      })
    ).toEqual({
      shouldCommit: false,
      nextApiKeysText: 'sk-from-yaml',
      nextCachedOnlineApiKeysText: null,
    });

    expect(
      resolveOnlineApiKeysFallback({
        yamlApiKeysText: null,
        previousOnlineApiKeysText: 'sk-…1111',
      })
    ).toEqual({
      shouldCommit: false,
      nextApiKeysText: 'sk-…1111',
      nextCachedOnlineApiKeysText: 'sk-…1111',
    });

    expect(
      hasSourceDraftApiKeysOverride(
        V8_EMPTY_ACCESS_WITH_PROVIDER_MAP.replace('debug: false', 'debug: true'),
        V8_EMPTY_ACCESS_WITH_PROVIDER_MAP
      )
    ).toBe(false);
    expect(
      hasSourceDraftApiKeysOverride(
        V8_EMPTY_ACCESS_WITH_PROVIDER_MAP.replace(
          '  api-keys: []',
          '  api-keys:\n    - sk-manual'
        ),
        V8_EMPTY_ACCESS_WITH_PROVIDER_MAP
      )
    ).toBe(true);
    expect(
      hasSourceDraftApiKeysOverride(
        V8_EMPTY_ACCESS_WITH_PROVIDER_MAP,
        'access:\n  api-keys: [broken\n'
      )
    ).toBe(false);
  });
});

describe('ConfigPage tab preference persistence', () => {
  it('falls back to Visual on a non-manager host without overwriting the saved Manager tab preference', async () => {
    const savedTabs: Record<string, string> = { 'config-management:tab': 'manager' };
    const setItem = vi.fn((key: string, value: string) => {
      savedTabs[key] = value;
    });
    Object.defineProperty(globalThis, 'localStorage', {
      configurable: true,
      value: {
        getItem: (key: string) =>
          Object.prototype.hasOwnProperty.call(savedTabs, key) ? savedTabs[key] : null,
        setItem,
      },
    });

    await mountPage();

    expect(renderer?.root.findByProps({ 'data-tab': 'visual' }).props['data-active']).toBe(true);
    expect(renderer?.root.findAllByProps({ 'data-test': 'source-editor' })).toHaveLength(0);
    expect(renderer?.root.findAllByProps({ 'data-test': 'visual-editor' })).toHaveLength(1);
    expect(savedTabs['config-management:tab']).toBe('manager');
    expect(setItem).not.toHaveBeenCalledWith('config-management:tab', 'visual');
  });

  it('shows a loading placeholder instead of the YAML source editor while a saved Manager tab host probe is pending', async () => {
    const savedTabs: Record<string, string> = { 'config-management:tab': 'manager' };
    const setItem = vi.fn((key: string, value: string) => {
      savedTabs[key] = value;
    });
    Object.defineProperty(globalThis, 'localStorage', {
      configurable: true,
      value: {
        getItem: (key: string) =>
          Object.prototype.hasOwnProperty.call(savedTabs, key) ? savedTabs[key] : null,
        setItem,
      },
    });
    const hostProbe = createDeferred<{ service: string }>();
    mocks.getInfo.mockReturnValueOnce(hostProbe.promise);

    await mountPage();

    expect(JSON.stringify(renderer?.toJSON())).toContain('common.loading');
    expect(renderer?.root.findAllByProps({ 'data-test': 'source-editor' })).toHaveLength(0);
    expect(renderer?.root.findAllByProps({ 'data-test': 'manager-panel' })).toHaveLength(0);
    expect(savedTabs['config-management:tab']).toBe('manager');

    await act(async () => {
      hostProbe.resolve({ service: 'test-manager' });
      await hostProbe.promise;
    });
    await flush();

    expect(renderer?.root.findAllByProps({ 'data-test': 'manager-panel' })).toHaveLength(1);
    expect(renderer?.root.findAllByProps({ 'data-test': 'source-editor' })).toHaveLength(0);
    expect(savedTabs['config-management:tab']).toBe('manager');
    expect(setItem).not.toHaveBeenCalledWith('config-management:tab', 'visual');
  });

  it('degrades safely when localStorage reads and writes throw or storage is missing', async () => {
    Object.defineProperty(globalThis, 'localStorage', {
      configurable: true,
      value: {
        getItem: () => {
          throw new Error('storage denied');
        },
        setItem: () => {
          throw new Error('quota exceeded');
        },
      },
    });

    await mountPage();

    expect(renderer?.root.findAllByProps({ 'data-test': 'visual-editor' })).toHaveLength(1);
    await clickTab('source');
    expect(renderer?.root.findByProps({ 'data-tab': 'source' }).props['data-active']).toBe(true);
    expect(renderer?.root.findAllByProps({ 'data-test': 'source-editor' })).toHaveLength(1);

    if (renderer) {
      act(() => renderer?.unmount());
      renderer = null;
    }
    Object.defineProperty(globalThis, 'localStorage', {
      configurable: true,
      value: undefined,
    });

    await mountPage();

    const remounted = renderer as ReactTestRenderer | null;
    expect(remounted?.root.findAllByProps({ 'data-test': 'visual-editor' })).toHaveLength(1);
  });
});
