import { act } from 'react';
import { create, type ReactTestInstance, type ReactTestRenderer } from 'react-test-renderer';
import { describe, expect, it, vi } from 'vitest';
import type { ProviderRow } from '../ProviderTable/rowData';
import { ProviderConnectivityTab } from './ProviderConnectivityTab';
import type { ProviderDrawerFormState } from './useProviderDrawerEditor';

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, options?: { defaultValue?: string }) => options?.defaultValue ?? key,
  }),
}));

const getText = (node: ReactTestInstance | string): string => {
  if (typeof node === 'string') return node;
  return node.children.map((child) => getText(child)).join(' ');
};
const baseForm: ProviderDrawerFormState = {
  name: 'MiniMax',
  prefix: '',
  apiKey: 'sk-minimax-9o',
  authIndex: '',
  baseUrl: 'https://api.minimaxi.com/v1',
  proxyUrl: '',
  priority: 200,
  websockets: false,
  disableCooling: 'inherit',
  rebuildMidSystemMessage: false,
  cloakSensitiveWordsInput: '',
  headers: [],
  modelEntries: [{ name: 'DeepSeek-Flash', alias: 'deepseek-v4.1-flash' }],
  excludedText: '',
  apiKeyEntries: [],
  testModel: 'DeepSeek-Flash',
};

const buildRow = (latestFailure?: ProviderRow['latestFailure']): ProviderRow => ({
  key: 'codex:minimax',
  kind: 'codex',
  originalIndex: 0,
  label: 'MiniMax',
  alias: 'MiniMax',
  maskedKey: 'sk******9o',
  prefix: '',
  hostLabel: 'api.minimaxi.com',
  sortName: 'MiniMax',
  baseUrl: 'https://api.minimaxi.com/v1',
  displayEndpoint: 'api.minimaxi.com/v1',
  isOfficialEndpoint: false,
  hasProxy: false,
  modelNames: ['DeepSeek-Flash'],
  modelEntries: [
    {
      name: 'DeepSeek-Flash',
      alias: 'deepseek-v4.1-flash',
      displayName: 'DeepSeek-Flash (deepseek-v4.1-flash)',
    },
  ],
  modelFilterKeys: ['DeepSeek-Flash', 'deepseek-v4.1-flash'],
  modelCount: 1,
  excludedModelCount: 0,
  excludedModelNames: [],
  keyCount: 1,
  enabled: true,
  stats: { success: 10, failure: 1 },
  usageStatsCoverage: 'full',
  recentSuccess: 0,
  recentFailure: 0,
  statusData: {
    blocks: [],
    blockDetails: [],
    successRate: 100,
    totalSuccess: 0,
    totalFailure: 0,
  },
  statsSource: 'history',
  ...(latestFailure ? { latestFailure } : {}),
  lastSeenMs: Date.UTC(2026, 11, 23, 9, 55, 0),
  haystack: 'minimax',
  raw: { apiKey: 'sk-minimax-9o' },
});

describe('ProviderConnectivityTab', () => {
  it('hides historical gateway failure when latestFailure is no longer the most recent request', () => {
    const recoveredRow = buildRow({
      statusCode: 500,
      summary: '{"error":{"message":"Quota exceeded","code":"server_error"}}',
      timestampMs: Date.UTC(2026, 11, 23, 9, 55, 0),
      isMostRecent: false,
    });

    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <ProviderConnectivityTab
          activeKind="codex"
          row={recoveredRow}
          form={baseForm}
          actionsDisabled={false}
          saving={false}
          isTesting={false}
          connectivityTestModel="DeepSeek-Flash"
          onConnectivityTestModelChange={vi.fn()}
          modelSelectOptions={[
            { value: 'DeepSeek-Flash', alias: 'deepseek-v4.1-flash', label: 'DeepSeek-Flash' },
          ]}
          singleTestResult={{ status: 'idle', message: '' }}
          openAIAllTestResult={{ status: 'idle', message: '' }}
          openAIKeyStatuses={[]}
          onRunSingleTest={vi.fn().mockResolvedValue(undefined)}
          onTestSingleOpenAIKey={vi.fn().mockResolvedValue(true)}
          onTestAllOpenAIKeys={vi.fn().mockResolvedValue(undefined)}
        />
      );
    });

    const text = getText(renderer.root);
    expect(text).toContain('deepseek-v4.1-flash');
    expect(text).not.toContain('Quota exceeded');
    expect(text).not.toContain('HTTP 500');
  });

  it('shows readable recent gateway failure with interactive popover when latestFailure is most recent', () => {
    const rawJson =
      '{"error":{"message":"当前已达到 Token Plan 用量上限。 (2067)","code":"server_error"}}';
    const failingRow = buildRow({
      statusCode: 500,
      summary: rawJson,
      timestampMs: Date.UTC(2026, 11, 23, 9, 55, 0),
      isMostRecent: true,
    });

    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <ProviderConnectivityTab
          activeKind="codex"
          row={failingRow}
          form={baseForm}
          actionsDisabled={false}
          saving={false}
          isTesting={false}
          connectivityTestModel="DeepSeek-Flash"
          onConnectivityTestModelChange={vi.fn()}
          modelSelectOptions={[
            { value: 'DeepSeek-Flash', alias: 'deepseek-v4.1-flash', label: 'DeepSeek-Flash' },
          ]}
          singleTestResult={{ status: 'idle', message: '' }}
          openAIAllTestResult={{ status: 'idle', message: '' }}
          openAIKeyStatuses={[]}
          onRunSingleTest={vi.fn().mockResolvedValue(undefined)}
          onTestSingleOpenAIKey={vi.fn().mockResolvedValue(true)}
          onTestAllOpenAIKeys={vi.fn().mockResolvedValue(undefined)}
        />
      );
    });

    const failureTrigger = renderer.root.find(
      (node) => node.type === 'button' && node.props['data-provider-failure-trigger'] === 'true'
    );
    expect(getText(failureTrigger)).toContain('HTTP 500');
    expect(getText(failureTrigger)).toContain('当前已达到 Token Plan 用量上限。 (2067)');
    expect(getText(failureTrigger)).not.toContain('{"error"');

    act(() => {
      failureTrigger.props.onMouseEnter();
    });
    const popover = renderer.root.find(
      (node) => node.type === 'div' && node.props['data-provider-failure-popover'] === 'true'
    );
    expect(getText(popover)).toContain(rawJson);
  });
});
