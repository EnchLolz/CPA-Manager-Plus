import { act } from 'react';
import { create, type ReactTestInstance, type ReactTestRenderer } from 'react-test-renderer';
import { describe, expect, it, vi } from 'vitest';
import { EChartsView } from '@/components/charts/EChartsView';
import type { CubeEntityRow, KeyModelCompositionResult } from '../model/cubePivot';
import { KeyComparisonPanel } from './KeyComparisonPanel';

vi.mock('react-i18next', () => ({
  initReactI18next: { type: '3rdParty', init: () => {} },
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: 'en' },
  }),
}));

vi.mock('@/components/charts/EChartsView', () => ({
  EChartsView: (props: Record<string, unknown>) => <div data-testid="mock-echarts" {...props} />,
}));

vi.mock('@/utils/clipboard', () => ({
  copyToClipboard: vi.fn(async () => true),
}));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const getText = (node: ReactTestInstance): string =>
  node.children
    .map((child) => {
      if (typeof child === 'string' || typeof child === 'number') return String(child);
      return getText(child);
    })
    .join('');

const sampleRows: CubeEntityRow[] = [
  {
    id: 'key:hash-a',
    dimension: 'apiKey',
    rawKey: 'hash-a',
    label: 'Key Alpha',
    filterValue: 'hash-a',
    canDrill: true,
    calls: 10,
    successCalls: 10,
    failedCalls: 0,
    successRate: 1,
    totalTokens: 5000,
    inputTokens: 4000,
    outputTokens: 1000,
    reasoningTokens: 0,
    uncachedInputTokens: 3000,
    cacheReadTokens: 1000,
    cacheCreationTokens: 0,
    regularOutputTokens: 1000,
    cacheHitRate: 0.25,
    reasoningShare: 0,
    costUsd: 1.5,
    costUsdRaw: 1.5,
    pricedCalls: 4,
    costPerCall: 0.375,
    avgLatencyMs: 220,
    latencySamples: 10,
    avgTtftMs: 80,
    ttftSamples: 10,
    avgStreamTps: 42,
    streamCalls: 8,
    share: 1,
    requestShare: 1,
    tokenShare: 1,
    costShare: 1,
    sparkline: [1, 1.5],
    anatomy: {
      uncachedInput: 3000,
      cacheRead: 1000,
      cacheWrite: 0,
      regularOutput: 1000,
      reasoningOutput: 0,
      totalWithCache: 5000,
      netTokens: 4000,
      cacheHitRate: 0.25,
      reasoningShare: 0,
      segments: [],
    },
    relatedBreakdown: [],
  },
];

const createPartialPricingComposition = (): KeyModelCompositionResult => ({
  keys: [
    {
      keyId: 'key:hash-a',
      label: 'Key Alpha',
      rawKey: 'hash-a',
      filterValue: 'hash-a',
      totalCalls: 10,
      totalTokens: 5000,
      totalCostUsd: 1.5,
      totalCostUsdRaw: 1.5,
      pricedCalls: 4,
      isOther: false,
    },
  ],
  models: [
    { modelId: 'gpt-priced', label: 'gpt-priced', filterValue: 'gpt-priced', isOther: false },
    { modelId: 'gpt-unpriced', label: 'gpt-unpriced', filterValue: 'gpt-unpriced', isOther: false },
    { modelId: 'gpt-zero', label: 'gpt-zero', filterValue: 'gpt-zero', isOther: false },
  ],
  cells: {
    'key:hash-a': {
      'gpt-priced': {
        calls: 4,
        failedCalls: 0,
        successRate: 1,
        totalTokens: 2000,
        costUsd: 1.5,
        costUsdRaw: 1.5,
        pricedCalls: 4,
        avgLatencyMs: 200,
        shareOfKey: 0.4,
      },
      'gpt-unpriced': {
        calls: 6,
        failedCalls: 0,
        successRate: 1,
        totalTokens: 3000,
        costUsd: null,
        costUsdRaw: 0,
        pricedCalls: 0,
        avgLatencyMs: 240,
        shareOfKey: 0.6,
      },
      'gpt-zero': {
        calls: 0,
        failedCalls: 0,
        successRate: 0,
        totalTokens: 0,
        costUsd: null,
        costUsdRaw: 0,
        pricedCalls: 0,
        avgLatencyMs: null,
        shareOfKey: 0,
      },
    },
  },
  series: [
    { modelId: 'gpt-priced', label: 'gpt-priced', isOther: false, values: [1.5] },
    { modelId: 'gpt-unpriced', label: 'gpt-unpriced', isOther: false, values: [0] },
    { modelId: 'gpt-zero', label: 'gpt-zero', isOther: false, values: [0] },
  ],
});

describe('KeyComparisonPanel partial pricing & zero-call behavior', () => {
  it('renders em-dash for unpriced cells with calls > 0 and omits token mixing in matrix mode', () => {
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <KeyComparisonPanel
          apiKeyRows={sampleRows}
          composition={createPartialPricingComposition()}
          activeApiKeyHash="all"
          activeModel="all"
          apiKeyKeyword=""
          onApiKeyKeywordChange={vi.fn()}
          viewMode="matrix"
          onViewModeChange={vi.fn()}
          pricingUnavailable={false}
          onToggleApiKey={vi.fn()}
          onSelectKeyModelPair={vi.fn()}
          onInspectApiKey={vi.fn()}
        />
      );
    });

    const matrix = renderer.root.findByProps({ 'data-testid': 'key-model-matrix' });
    const cellButtons = matrix.findAllByType('button');
    expect(cellButtons).toHaveLength(2);
    expect(getText(cellButtons[0])).toContain('$1.50');
    expect(getText(cellButtons[1])).toContain('—');
    expect(getText(cellButtons[1])).not.toContain('3.0K');
    const emptySpan = matrix
      .findAllByType('span')
      .find((s) => String(s.props.className || '').includes('matrixCellEmpty'));
    expect(emptySpan).toBeDefined();
    expect(getText(emptySpan!)).toBe('—');
  });

  it('renders tokens in matrix mode when pricingUnavailable is true', () => {
    let renderer!: ReactTestRenderer;
    const comp = createPartialPricingComposition();
    comp.series = [
      { modelId: 'gpt-priced', label: 'gpt-priced', isOther: false, values: [2000] },
      { modelId: 'gpt-unpriced', label: 'gpt-unpriced', isOther: false, values: [3000] },
      { modelId: 'gpt-zero', label: 'gpt-zero', isOther: false, values: [0] },
    ];

    act(() => {
      renderer = create(
        <KeyComparisonPanel
          apiKeyRows={sampleRows}
          composition={comp}
          activeApiKeyHash="all"
          activeModel="all"
          apiKeyKeyword=""
          onApiKeyKeywordChange={vi.fn()}
          viewMode="matrix"
          onViewModeChange={vi.fn()}
          pricingUnavailable
          onToggleApiKey={vi.fn()}
          onSelectKeyModelPair={vi.fn()}
          onInspectApiKey={vi.fn()}
        />
      );
    });

    const matrix = renderer.root.findByProps({ 'data-testid': 'key-model-matrix' });
    const cellButtons = matrix.findAllByType('button');
    expect(getText(cellButtons[0])).toContain('2.0K');
    expect(getText(cellButtons[1])).toContain('3.0K');
  });

  it('shows em-dash for unpriced >0 call cells and omits zero-call models in chart tooltip', () => {
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <KeyComparisonPanel
          apiKeyRows={sampleRows}
          composition={createPartialPricingComposition()}
          activeApiKeyHash="all"
          activeModel="all"
          apiKeyKeyword=""
          onApiKeyKeywordChange={vi.fn()}
          viewMode="chart"
          onViewModeChange={vi.fn()}
          pricingUnavailable={false}
          onToggleApiKey={vi.fn()}
          onSelectKeyModelPair={vi.fn()}
          onInspectApiKey={vi.fn()}
        />
      );
    });

    const chart = renderer.root.findByType(EChartsView);
    const formatter = chart.props.option.tooltip.formatter as (params: unknown) => string;
    const html = formatter([
      { axisValueLabel: 'Key Alpha', dataIndex: 0, seriesIndex: 0, seriesName: 'gpt-priced', value: 1.5 },
      { axisValueLabel: 'Key Alpha', dataIndex: 0, seriesIndex: 1, seriesName: 'gpt-unpriced', value: 0 },
      { axisValueLabel: 'Key Alpha', dataIndex: 0, seriesIndex: 2, seriesName: 'gpt-zero', value: 0 },
    ]);

    expect(html).toContain('gpt-priced');
    expect(html).toContain('gpt-unpriced');
    expect(html).toContain('—');
    expect(html).not.toContain('gpt-zero');
  });

  it('formats tiny positive costs cleanly and toggles Key × Model chart between absolute and 100% share', () => {
    const tinyRows: CubeEntityRow[] = [
      {
        ...sampleRows[0],
        costUsd: 0.004,
        costUsdRaw: 0.004,
        costPerCall: 0.0004,
      },
    ];
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <KeyComparisonPanel
          apiKeyRows={tinyRows}
          composition={createPartialPricingComposition()}
          activeApiKeyHash="all"
          activeModel="all"
          apiKeyKeyword=""
          onApiKeyKeywordChange={vi.fn()}
          viewMode="table"
          onViewModeChange={vi.fn()}
          pricingUnavailable={false}
          onToggleApiKey={vi.fn()}
          onSelectKeyModelPair={vi.fn()}
          onInspectApiKey={vi.fn()}
        />
      );
    });

    const tableText = getText(renderer.root.findByProps({ 'data-testid': 'key-comparison-table' }));
    expect(tableText).toContain('<$0.01');
    expect(tableText).toContain('$0.0004');
    expect(tableText).toContain('usage_analytics.key_action_inspect');
    renderer.unmount();

    const twoModelComp = createPartialPricingComposition();
    twoModelComp.series = [
      { modelId: 'gpt-priced', label: 'gpt-priced', isOther: false, values: [3] },
      { modelId: 'gpt-unpriced', label: 'gpt-unpriced', isOther: false, values: [1] },
      { modelId: 'gpt-zero', label: 'gpt-zero', isOther: false, values: [0] },
    ];
    act(() => {
      renderer = create(
        <KeyComparisonPanel
          apiKeyRows={sampleRows}
          composition={twoModelComp}
          activeApiKeyHash="all"
          activeModel="all"
          apiKeyKeyword=""
          onApiKeyKeywordChange={vi.fn()}
          viewMode="chart"
          onViewModeChange={vi.fn()}
          pricingUnavailable={false}
          onToggleApiKey={vi.fn()}
          onSelectKeyModelPair={vi.fn()}
          onInspectApiKey={vi.fn()}
        />
      );
    });

    const percentBtn = renderer.root
      .findAllByType('button')
      .find((b) => getText(b).includes('usage_analytics.composition_scale_percent'));
    expect(percentBtn).toBeDefined();
    act(() => {
      (percentBtn!.props.onClick as () => void)();
    });

    const chart = renderer.root.findByType(EChartsView);
    expect(chart.props.option.grid.right).toBe(36);
    expect(chart.props.option.xAxis.max).toBe(100);
    expect(chart.props.option.series[0].data).toEqual([75]);
    expect(chart.props.option.series[1].data).toEqual([25]);
  });

  it('keeps null cost rows last in both ascending and descending table sorts', () => {
    const rows: CubeEntityRow[] = [
      { ...sampleRows[0], id: 'key:null', label: 'Key Unpriced', costUsd: null, costUsdRaw: 0 },
      { ...sampleRows[0], id: 'key:zero', label: 'Key Free', costUsd: 0, costUsdRaw: 0 },
      { ...sampleRows[0], id: 'key:paid', label: 'Key Paid', costUsd: 2, costUsdRaw: 2 },
    ];
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <KeyComparisonPanel
          apiKeyRows={rows}
          composition={createPartialPricingComposition()}
          activeApiKeyHash="all"
          activeModel="all"
          apiKeyKeyword=""
          onApiKeyKeywordChange={vi.fn()}
          viewMode="table"
          onViewModeChange={vi.fn()}
          pricingUnavailable={false}
          onToggleApiKey={vi.fn()}
          onSelectKeyModelPair={vi.fn()}
          onInspectApiKey={vi.fn()}
        />
      );
    });

    const readOrder = () =>
      renderer.root
        .findByProps({ 'data-testid': 'key-comparison-table' })
        .findAllByType('tbody')[0]
        .findAllByType('tr')
        .map((tr) => getText(tr));

    expect(readOrder()[0]).toContain('Key Paid');
    expect(readOrder()[1]).toContain('Key Free');
    expect(readOrder()[2]).toContain('Key Unpriced');

    const costSortBtn = renderer.root
      .findByProps({ 'data-testid': 'key-comparison-table' })
      .findAllByType('button')
      .find((b) => getText(b).includes('usage_analytics.col_cost'))!;
    act(() => {
      costSortBtn.props.onClick();
    });
    expect(readOrder()[0]).toContain('Key Free');
    expect(readOrder()[1]).toContain('Key Paid');
    expect(readOrder()[2]).toContain('Key Unpriced');
  });

  it('shows Cross Matrix basis note and keyboard pair controls in chart view', () => {
    const onSelectKeyModelPair = vi.fn();
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <KeyComparisonPanel
          apiKeyRows={sampleRows}
          composition={createPartialPricingComposition()}
          activeApiKeyHash="all"
          activeModel="all"
          apiKeyKeyword=""
          onApiKeyKeywordChange={vi.fn()}
          viewMode="matrix"
          onViewModeChange={vi.fn()}
          pricingUnavailable={false}
          onToggleApiKey={vi.fn()}
          onSelectKeyModelPair={onSelectKeyModelPair}
          onInspectApiKey={vi.fn()}
        />
      );
    });
    expect(
      getText(renderer.root.findByProps({ 'data-testid': 'key-model-matrix-basis-note' }))
    ).toBe('usage_analytics.key_matrix_basis_cost');

    act(() => {
      renderer.update(
        <KeyComparisonPanel
          apiKeyRows={sampleRows}
          composition={createPartialPricingComposition()}
          activeApiKeyHash="all"
          activeModel="all"
          apiKeyKeyword=""
          onApiKeyKeywordChange={vi.fn()}
          viewMode="chart"
          onViewModeChange={vi.fn()}
          pricingUnavailable={true}
          onToggleApiKey={vi.fn()}
          onSelectKeyModelPair={onSelectKeyModelPair}
          onInspectApiKey={vi.fn()}
        />
      );
    });
    const keyboardBar = renderer.root.findByProps({
      'data-testid': 'key-model-chart-keyboard-controls',
    });
    const applyBtn = keyboardBar
      .findAllByType('button')
      .find((b) => getText(b).includes('usage_analytics.filter_this_key'))!;
    act(() => {
      applyBtn.props.onClick();
    });
    expect(onSelectKeyModelPair).toHaveBeenCalledWith('hash-a', 'gpt-priced');
  });
});
