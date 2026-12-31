import { act } from 'react';
import { create, type ReactTestInstance, type ReactTestRenderer } from 'react-test-renderer';
import { describe, expect, it, vi } from 'vitest';
import type { SankeyFlowResult } from '../model/cubePivot';
import { SankeyFlowChart } from './SankeyFlowChart';

vi.mock('react-i18next', () => ({
  initReactI18next: { type: '3rdParty', init: () => {} },
  useTranslation: () => ({
    t: (key: string) => key,
  }),
}));
const getText = (node: ReactTestInstance): string =>
  node.children
    .map((child) => {
      if (typeof child === 'string' || typeof child === 'number') return String(child);
      return getText(child);
    })
    .join('');


const sampleFlow = (): SankeyFlowResult => ({
  flowMetric: 'cost',
  totalValue: 10,
  nodes: [
    {
      id: 'key:key-a',
      column: 0,
      dimension: 'apiKey',
      label: 'Key Alpha',
      rawKey: 'key-a',
      filterValue: 'key-a',
      isOther: false,
      value: 7,
      calls: 70,
      failedCalls: 2,
      totalTokens: 7000,
      costUsd: 7,
      share: 0.7,
    },
    {
      id: 'key:__other__',
      column: 0,
      dimension: 'apiKey',
      label: 'Other',
      rawKey: '',
      filterValue: '',
      isOther: true,
      value: 3,
      calls: 30,
      failedCalls: 0,
      totalTokens: 3000,
      costUsd: 3,
      share: 0.3,
    },
    {
      id: 'model:gpt-5',
      column: 1,
      dimension: 'model',
      label: 'gpt-5',
      rawKey: 'gpt-5',
      filterValue: 'gpt-5',
      isOther: false,
      value: 10,
      calls: 100,
      failedCalls: 2,
      totalTokens: 10000,
      costUsd: 10,
      share: 1,
    },
    {
      id: 'provider:codex',
      column: 2,
      dimension: 'provider',
      label: 'Codex',
      rawKey: 'codex',
      filterValue: 'codex',
      isOther: false,
      value: 10,
      calls: 100,
      failedCalls: 2,
      totalTokens: 10000,
      costUsd: 10,
      share: 1,
    },
  ],
  links: [
    {
      id: 'key:key-a->model:gpt-5',
      sourceId: 'key:key-a',
      targetId: 'model:gpt-5',
      sourceLabel: 'Key Alpha',
      targetLabel: 'gpt-5',
      value: 7,
      calls: 70,
      totalTokens: 7000,
      costUsd: 7,
      share: 0.7,
    },
    {
      id: 'key:__other__->model:gpt-5',
      sourceId: 'key:__other__',
      targetId: 'model:gpt-5',
      sourceLabel: 'Other',
      targetLabel: 'gpt-5',
      value: 3,
      calls: 30,
      totalTokens: 3000,
      costUsd: 3,
      share: 0.3,
    },
    {
      id: 'model:gpt-5->provider:codex',
      sourceId: 'model:gpt-5',
      targetId: 'provider:codex',
      sourceLabel: 'gpt-5',
      targetLabel: 'Codex',
      value: 10,
      calls: 100,
      totalTokens: 10000,
      costUsd: 10,
      share: 1,
    },
  ],
});

describe('SankeyFlowChart', () => {
  it('renders empty state when flow has no nodes or links', () => {
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <SankeyFlowChart
          flow={{ flowMetric: 'calls', totalValue: 0, nodes: [], links: [] }}
          activeFilters={{ apiKeyHash: 'all', model: 'all', provider: 'all' }}
          onNodeClick={vi.fn()}
        />
      );
    });

    expect(renderer.root.findAllByProps({ 'data-testid': 'sankey-flow-diagram' })).toHaveLength(0);
    expect(JSON.stringify(renderer.toJSON())).toContain('usage_analytics.empty_title');
  });

  it('renders nodes, links, mobile summary notice, and triggers click only for non-other nodes', () => {
    const onNodeClick = vi.fn();
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <SankeyFlowChart
          flow={sampleFlow()}
          activeFilters={{ apiKeyHash: 'all', model: 'gpt-5', provider: 'all' }}
          onNodeClick={onNodeClick}
        />
      );
    });
    const svg = renderer.root.findByType('svg');
    expect(svg.props.role).toBe('group');
    const paths = renderer.root.findAllByType('path');
    expect(paths).toHaveLength(3);

    const clickableNodes = renderer.root.findAllByProps({ role: 'button' });
    expect(clickableNodes).toHaveLength(3);

    act(() => {
      clickableNodes[0].props.onClick();
    });
    expect(onNodeClick).toHaveBeenCalledTimes(1);
    expect(onNodeClick).toHaveBeenCalledWith(expect.objectContaining({ id: 'key:key-a' }));

    act(() => {
      clickableNodes[1].props.onKeyDown({
        key: 'Enter',
        preventDefault: vi.fn(),
      });
    });
    expect(onNodeClick).toHaveBeenCalledTimes(2);
    expect(onNodeClick).toHaveBeenCalledWith(expect.objectContaining({ id: 'model:gpt-5' }));

    const allGroups = renderer.root.findAllByType('g').filter((g) => g.props.onClick);
    const otherGroup = allGroups.find((g) => g.props.role === undefined);
    expect(otherGroup).toBeDefined();
    act(() => {
      otherGroup?.props.onClick();
    });
    expect(onNodeClick).toHaveBeenCalledTimes(2);

    const mobileNote = renderer.root.findByProps({ 'data-testid': 'sankey-mobile-note' });
    const mobileText = getText(mobileNote);
    expect(mobileText).toContain('usage_analytics.sankey_mobile_notice');
    expect(mobileText).toContain('Key Alpha → gpt-5 (70.0%)');
  });

  it('keeps tiny multi-link nodes ordered and inside node bounds without coordinate inversion', () => {
    const node = (
      id: string,
      column: 0 | 1,
      dimension: 'apiKey' | 'model',
      value: number
    ) =>
      ({
        id,
        column,
        dimension,
        label: id,
        rawKey: id,
        filterValue: id,
        isOther: false,
        value,
        calls: value,
        failedCalls: 0,
        totalTokens: value * 100,
        costUsd: value,
        share: 0,
      }) as const;
    const link = (sourceId: string, targetId: string, value: number) => ({
      id: `${sourceId}->${targetId}`,
      sourceId,
      targetId,
      sourceLabel: sourceId,
      targetLabel: targetId,
      value,
      calls: value,
      totalTokens: value * 100,
      costUsd: value,
      share: 0,
    });

    // key:tiny has value 1 next to key:huge at 10,000, and fans out to 5 models.
    const flow: SankeyFlowResult = {
      flowMetric: 'calls',
      totalValue: 10001,
      nodes: [
        node('key:tiny', 0, 'apiKey', 1),
        node('key:huge', 0, 'apiKey', 10000),
        node('model:a', 1, 'model', 1),
        node('model:b', 1, 'model', 1),
        node('model:c', 1, 'model', 1),
        node('model:d', 1, 'model', 1),
        node('model:e', 1, 'model', 1),
        node('model:z', 1, 'model', 10000),
      ],
      links: [
        link('key:tiny', 'model:a', 0.2),
        link('key:tiny', 'model:b', 0.2),
        link('key:tiny', 'model:c', 0.2),
        link('key:tiny', 'model:d', 0.2),
        link('key:tiny', 'model:e', 0.2),
        link('key:huge', 'model:z', 10000),
      ],
    };

    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <SankeyFlowChart
          flow={flow}
          activeFilters={{ apiKeyHash: 'all', model: 'all', provider: 'all' }}
          onNodeClick={vi.fn()}
        />
      );
    });

    const paths = renderer.root.findAllByType('path');
    expect(paths).toHaveLength(6);

    // Each path is `M x0 y0Top C cx y0Top, cx y1Top, x1 y1Top L x1 y1Bottom C cx y1Bottom, cx y0Bottom, x0 y0Bottom Z`.
    for (const path of paths) {
      const d = String(path.props.d);
      const nums = d.match(/-?\d+(?:\.\d+)?/g)?.map(Number) ?? [];
      const y0Top = nums[1];
      const y1Top = nums[5];
      const y1Bottom = nums[9];
      const y0Bottom = nums[13];
      expect(Number.isFinite(y0Top)).toBe(true);
      expect(y0Top).toBeLessThanOrEqual(y0Bottom);
      expect(y1Top).toBeLessThanOrEqual(y1Bottom);
      expect(y0Bottom - y0Top).toBeGreaterThanOrEqual(0);
      expect(y1Bottom - y1Top).toBeGreaterThanOrEqual(0);
    }

    // Every coordinate sits inside the drawing area (nodes live in TOP_PAD..SVG_HEIGHT-BOTTOM_PAD).
    const rect = renderer.root.findAllByType('rect');
    const nodeBounds = rect.map((r) => ({
      top: Number(r.props.y),
      bottom: Number(r.props.y) + Number(r.props.height),
    }));
    const minTop = Math.min(...nodeBounds.map((b) => b.top));
    const maxBottom = Math.max(...nodeBounds.map((b) => b.bottom));
    for (const path of paths) {
      const nums = String(path.props.d).match(/-?\d+(?:\.\d+)?/g)?.map(Number) ?? [];
      for (const y of [nums[1], nums[5], nums[9], nums[13]]) {
        expect(y).toBeGreaterThanOrEqual(minTop - 0.01);
        expect(y).toBeLessThanOrEqual(maxBottom + 0.01);
      }
    }
  });

  it('guards zero/non-positive link and node values against NaN geometry', () => {
    const flow: SankeyFlowResult = {
      flowMetric: 'calls',
      totalValue: 4,
      nodes: [
        {
          id: 'k:0',
          dimension: 'apiKey',
          label: 'Key A',
          rawKey: 'k0',
          filterValue: 'k0',
          value: 4,
          calls: 4,
          failedCalls: 0,
          totalTokens: 400,
          costUsd: 0.4,
          share: 1,
          column: 0,
          isOther: false,
        },
        {
          id: 'k:zero',
          dimension: 'apiKey',
          label: 'Key Zero',
          rawKey: 'kz',
          filterValue: 'kz',
          value: 0,
          calls: 0,
          failedCalls: 0,
          totalTokens: 0,
          costUsd: 0,
          share: 0,
          column: 0,
          isOther: false,
        },
        {
          id: 'm:0',
          dimension: 'model',
          label: 'gpt-4o',
          rawKey: 'gpt-4o',
          filterValue: 'gpt-4o',
          value: 4,
          calls: 4,
          failedCalls: 0,
          totalTokens: 400,
          costUsd: 0.4,
          share: 1,
          column: 1,
          isOther: false,
        },
        {
          id: 'p:0',
          dimension: 'provider',
          label: 'Codex',
          rawKey: 'codex',
          filterValue: 'codex',
          value: 4,
          calls: 4,
          failedCalls: 0,
          totalTokens: 400,
          costUsd: 0.4,
          share: 1,
          column: 2,
          isOther: false,
        },
      ],
      links: [
        {
          id: 'k:0->m:0',
          sourceId: 'k:0',
          targetId: 'm:0',
          sourceLabel: 'Key A',
          targetLabel: 'gpt-4o',
          value: 4,
          calls: 4,
          totalTokens: 400,
          costUsd: 0.4,
          share: 1,
        },
        {
          id: 'k:zero->m:0',
          sourceId: 'k:zero',
          targetId: 'm:0',
          sourceLabel: 'Key Zero',
          targetLabel: 'gpt-4o',
          value: 0,
          calls: 0,
          totalTokens: 0,
          costUsd: 0,
          share: 0,
        },
        {
          id: 'm:0->p:0',
          sourceId: 'm:0',
          targetId: 'p:0',
          sourceLabel: 'gpt-4o',
          targetLabel: 'Codex',
          value: 4,
          calls: 4,
          totalTokens: 400,
          costUsd: 0.4,
          share: 1,
        },
      ],
    };

    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <SankeyFlowChart
          flow={flow}
          activeFilters={{ apiKeyHash: 'all', model: 'all', provider: 'all' }}
          onNodeClick={vi.fn()}
        />
      );
    });

    for (const path of renderer.root.findAllByType('path')) {
      expect(String(path.props.d)).not.toContain('NaN');
    }
    for (const rect of renderer.root.findAllByType('rect')) {
      expect(Number.isFinite(Number(rect.props.y))).toBe(true);
      expect(Number.isFinite(Number(rect.props.height))).toBe(true);
    }
  });

  it('truncates wide CJK labels by visual width and exposes aria-pressed on clickable nodes', () => {
    const flow: SankeyFlowResult = {
      flowMetric: 'calls',
      totalValue: 10,
      nodes: [
        {
          id: 'key:cjk',
          column: 0,
          dimension: 'apiKey',
          label: '中文测试密钥名称超级无敌长标签',
          rawKey: 'cjk-key',
          filterValue: 'cjk-key',
          isOther: false,
          value: 10,
          calls: 10,
          failedCalls: 0,
          totalTokens: 1000,
          costUsd: 1,
          share: 1,
        },
        {
          id: 'model:gpt-5',
          column: 1,
          dimension: 'model',
          label: 'gpt-5',
          rawKey: 'gpt-5',
          filterValue: 'gpt-5',
          isOther: false,
          value: 10,
          calls: 10,
          failedCalls: 0,
          totalTokens: 1000,
          costUsd: 1,
          share: 1,
        },
        {
          id: 'provider:__other__',
          column: 2,
          dimension: 'provider',
          label: 'Other',
          rawKey: '',
          filterValue: '',
          isOther: true,
          value: 10,
          calls: 10,
          failedCalls: 0,
          totalTokens: 1000,
          costUsd: 1,
          share: 1,
        },
      ],
      links: [
        {
          id: 'key:cjk->model:gpt-5',
          sourceId: 'key:cjk',
          targetId: 'model:gpt-5',
          sourceLabel: '中文测试密钥名称超级无敌长标签',
          targetLabel: 'gpt-5',
          value: 10,
          calls: 10,
          totalTokens: 1000,
          costUsd: 1,
          share: 1,
        },
        {
          id: 'model:gpt-5->provider:__other__',
          sourceId: 'model:gpt-5',
          targetId: 'provider:__other__',
          sourceLabel: 'gpt-5',
          targetLabel: 'Other',
          value: 10,
          calls: 10,
          totalTokens: 1000,
          costUsd: 1,
          share: 1,
        },
      ],
    };

    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <SankeyFlowChart
          flow={flow}
          activeFilters={{ apiKeyHash: 'cjk-key', model: 'all', provider: 'all' }}
          onNodeClick={vi.fn()}
        />
      );
    });

    const buttons = renderer.root.findAllByProps({ role: 'button' });
    expect(buttons[0].props['aria-pressed']).toBe(true);
    expect(buttons[1].props['aria-pressed']).toBe(false);

    const allGroups = renderer.root.findAllByType('g').filter((g) => g.props.role === undefined && g.props.onClick);
    expect(allGroups[0].props['aria-pressed']).toBeUndefined();

    const texts = renderer.root.findAllByType('text').map((el) => getText(el));
    expect(texts).toContain('usage_analytics.sankey_col_api_key');
    expect(texts).toContain('usage_analytics.sankey_col_model');
    expect(texts).toContain('usage_analytics.sankey_col_provider');
    const truncatedNodeLabel = texts.find((text) => text.startsWith('中文测试'));
    expect(truncatedNodeLabel).toBe('中文测试密钥名称超级无敌…');
  });

  it('assigns per-link linear gradients and orders node ports by opposite node vertical position', () => {
    const makeNode = (
      id: string,
      column: 0 | 1,
      dimension: 'apiKey' | 'model',
      value: number
    ) => ({
      id,
      column,
      dimension,
      label: id,
      rawKey: id,
      filterValue: id,
      isOther: false,
      value,
      calls: value,
      failedCalls: 0,
      totalTokens: value * 10,
      costUsd: value,
      share: value / 100,
    });

    // model:top sits above model:bottom, while flow.links intentionally lists bottom first.
    const flow: SankeyFlowResult = {
      flowMetric: 'tokens',
      totalValue: 100,
      nodes: [
        makeNode('key:main', 0, 'apiKey', 100),
        makeNode('model:top', 1, 'model', 70),
        makeNode('model:bottom', 1, 'model', 30),
      ],
      links: [
        {
          id: 'key:main->model:bottom',
          sourceId: 'key:main',
          targetId: 'model:bottom',
          sourceLabel: 'key:main',
          targetLabel: 'model:bottom',
          value: 30,
          calls: 30,
          totalTokens: 300,
          costUsd: 30,
          share: 0.3,
        },
        {
          id: 'key:main->model:top',
          sourceId: 'key:main',
          targetId: 'model:top',
          sourceLabel: 'key:main',
          targetLabel: 'model:top',
          value: 70,
          calls: 70,
          totalTokens: 700,
          costUsd: 70,
          share: 0.7,
        },
      ],
    };

    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <SankeyFlowChart
          flow={flow}
          activeFilters={{ apiKeyHash: 'all', model: 'all', provider: 'all' }}
          onNodeClick={vi.fn()}
        />
      );
    });

    const gradients = renderer.root.findAllByType('linearGradient');
    const paths = renderer.root.findAllByType('path');
    expect(gradients).toHaveLength(2);
    expect(paths).toHaveLength(2);
    for (const path of paths) {
      const fill = String(path.props.fill);
      expect(fill).toMatch(/^url\(#.+\)$/);
      const gradId = fill.slice(5, -1);
      expect(gradients.some((g) => g.props.id === gradId)).toBe(true);
    }

    // Path[0] goes to model:bottom, Path[1] goes to model:top.
    // Because ports are ordered by target Y, top link must start above bottom link on key:main.
    const y0TopOfBottomLink = Number(String(paths[0].props.d).match(/-?\d+(?:\.\d+)?/g)?.[1]);
    const y0TopOfTopLink = Number(String(paths[1].props.d).match(/-?\d+(?:\.\d+)?/g)?.[1]);
    expect(y0TopOfTopLink).toBeLessThan(y0TopOfBottomLink);
  });

  it('normalizes ellipsis key suffixes and shows floating tooltip details on hover', () => {
    const flow = sampleFlow();
    flow.nodes[0].label = 'OMP (...i671)';
    flow.links[0].sourceLabel = 'OMP (...i671)';

    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <SankeyFlowChart
          flow={flow}
          activeFilters={{ apiKeyHash: 'all', model: 'all', provider: 'all' }}
          onNodeClick={vi.fn()}
        />
      );
    });

    const texts = renderer.root.findAllByType('text').map((el) => getText(el));
    expect(texts).toContain('OMP (****i671)');
    expect(renderer.root.findAllByProps({ 'data-testid': 'sankey-tooltip' })).toHaveLength(0);

    const firstNode = renderer.root.findAllByProps({ role: 'button' })[0];
    act(() => {
      firstNode.props.onMouseEnter({ clientX: 120, clientY: 80 });
    });

    const tooltip = renderer.root.findByProps({ 'data-testid': 'sankey-tooltip' });
    const tooltipText = getText(tooltip);
    expect(tooltipText).toContain('OMP (****i671)');
    expect(tooltipText).toContain('70.0%');
    expect(tooltipText).toContain('$7.00');
  });
});
