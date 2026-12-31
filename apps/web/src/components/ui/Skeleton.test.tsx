import type { ReactElement } from 'react';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { describe, expect, it } from 'vitest';
import {
  ChartCardSkeleton,
  ConfigSectionSkeleton,
  MetricSummaryGridSkeleton,
  Skeleton,
  WorkspaceCardsSkeleton,
  WorkspaceTableSkeleton,
} from './Skeleton';

const render = (element: ReactElement): ReactTestRenderer => {
  let renderer!: ReactTestRenderer;
  act(() => {
    renderer = create(element);
  });
  return renderer;
};

describe('Skeleton', () => {
  it('renders a decorative bar with size, radius, row and custom class', () => {
    const renderer = render(
      <Skeleton width={48} height="1rem" radius="pill" row={3} className="custom-bar" />
    );
    const bar = renderer.root.findByProps({ 'data-skeleton-bar': 'true' });

    expect(bar.props['aria-hidden']).toBe('true');
    expect(bar.props.style).toMatchObject({
      width: 48,
      height: '1rem',
      '--skeleton-row': '3',
    });
    expect(bar.props.className).toContain('custom-bar');
    expect(bar.props.className).toMatch(/radiusPill/);
  });
});

describe('MetricSummaryGridSkeleton', () => {
  it('renders default six metric cards with status semantics', () => {
    const renderer = render(<MetricSummaryGridSkeleton />);
    const root = renderer.root.findByProps({ role: 'status' });

    expect(root.props['aria-busy']).toBe(true);
    expect(root.props['aria-label']).toBe('Loading');
    expect(root.props['data-testid']).toBe('metric-summary-grid-skeleton');
    expect(root.props.style['--skeleton-columns']).toBe('6');
    expect(root.props['data-skeleton-immediate']).toBeUndefined();
    expect(root.props.className).toMatch(/reveal/);
    expect(root.props.className).not.toMatch(/revealImmediate/);
    expect(renderer.root.findAllByProps({ 'data-skeleton-metric-card': 'true' })).toHaveLength(6);
    expect(renderer.root.findAllByProps({ 'data-skeleton-bar': 'true' })).toHaveLength(24);
  });

  it('honors count, columns, compact, label, testId and immediate props', () => {
    const renderer = render(
      <MetricSummaryGridSkeleton
        count={3}
        columns={2}
        compact
        label="Loading metrics"
        testId="custom-metrics"
        immediate
        className="extra-grid"
      />
    );
    const root = renderer.root.findByProps({ role: 'status' });

    expect(root.props['aria-label']).toBe('Loading metrics');
    expect(root.props['data-testid']).toBe('custom-metrics');
    expect(root.props['data-skeleton-immediate']).toBe('true');
    expect(root.props.className).toMatch(/revealImmediate/);
    expect(root.props['data-skeleton-compact']).toBe('true');
    expect(root.props.className).toContain('extra-grid');
    expect(root.props.style['--skeleton-columns']).toBe('2');
    expect(renderer.root.findAllByProps({ 'data-skeleton-metric-card': 'true' })).toHaveLength(3);

    const rows = renderer.root
      .findAllByProps({ 'data-skeleton-bar': 'true' })
      .map((bar) => bar.props.style['--skeleton-row']);
    expect(new Set(rows)).toEqual(new Set(['0', '1']));
  });
});

describe('WorkspaceTableSkeleton', () => {
  it('renders a subtle header and six default data rows', () => {
    const renderer = render(<WorkspaceTableSkeleton />);
    const root = renderer.root.findByProps({ role: 'status' });

    expect(root.props['aria-busy']).toBe(true);
    expect(root.props['data-testid']).toBe('workspace-table-skeleton');
    expect(root.props.style['--skeleton-columns']).toBe('5');
    expect(root.props['data-skeleton-immediate']).toBeUndefined();
    expect(root.props.className).toMatch(/reveal/);
    expect(root.props.className).not.toMatch(/revealImmediate/);
    expect(renderer.root.findAllByProps({ 'data-skeleton-table-header': 'true' })).toHaveLength(1);
    expect(renderer.root.findAllByProps({ 'data-skeleton-table-row': 'true' })).toHaveLength(6);
    expect(renderer.root.findAllByProps({ 'data-skeleton-bar': 'true' })).toHaveLength(35);
  });

  it('honors rows, columns, label, testId and immediate props with staggered widths', () => {
    const renderer = render(
      <WorkspaceTableSkeleton
        rows={3}
        columns={4}
        label="Loading workspaces"
        testId="custom-table"
        immediate
      />
    );
    const root = renderer.root.findByProps({ role: 'status' });

    expect(root.props['aria-label']).toBe('Loading workspaces');
    expect(root.props['data-testid']).toBe('custom-table');
    expect(root.props['data-skeleton-immediate']).toBe('true');
    expect(root.props.className).toMatch(/revealImmediate/);
    expect(root.props.style['--skeleton-columns']).toBe('4');
    expect(renderer.root.findAllByProps({ 'data-skeleton-table-row': 'true' })).toHaveLength(3);
    expect(renderer.root.findAllByProps({ 'data-skeleton-bar': 'true' })).toHaveLength(16);

    const widths = renderer.root
      .findAllByProps({ 'data-skeleton-bar': 'true' })
      .map((bar) => bar.props.style.width);
    expect(new Set(widths).size).toBeGreaterThan(1);
  });
});

describe('WorkspaceCardsSkeleton', () => {
  it('renders a default six-card workspace grid', () => {
    const renderer = render(<WorkspaceCardsSkeleton />);
    const root = renderer.root.findByProps({ role: 'status' });

    expect(root.props['aria-busy']).toBe(true);
    expect(root.props['aria-label']).toBe('Loading');
    expect(root.props['data-testid']).toBe('workspace-cards-skeleton');
    expect(root.props.style['--skeleton-columns']).toBe('3');
    expect(root.props['data-skeleton-immediate']).toBeUndefined();
    expect(root.props.className).toMatch(/reveal/);
    expect(root.props.className).not.toMatch(/revealImmediate/);
    expect(renderer.root.findAllByProps({ 'data-skeleton-workspace-card': 'true' })).toHaveLength(
      6
    );
    expect(renderer.root.findAllByProps({ 'data-skeleton-bar': 'true' })).toHaveLength(72);
  });

  it('honors count, columns, label, testId and immediate props', () => {
    const renderer = render(
      <WorkspaceCardsSkeleton
        count={4}
        columns={2}
        label="Loading cards"
        testId="custom-cards"
        immediate
      />
    );
    const root = renderer.root.findByProps({ role: 'status' });

    expect(root.props['aria-label']).toBe('Loading cards');
    expect(root.props['data-testid']).toBe('custom-cards');
    expect(root.props['data-skeleton-immediate']).toBe('true');
    expect(root.props.className).toMatch(/revealImmediate/);
    expect(root.props.style['--skeleton-columns']).toBe('2');
    expect(renderer.root.findAllByProps({ 'data-skeleton-workspace-card': 'true' })).toHaveLength(
      4
    );
  });
});

describe('ConfigSectionSkeleton', () => {
  it('renders two default sections with four hairline rows each', () => {
    const renderer = render(<ConfigSectionSkeleton />);
    const root = renderer.root.findByProps({ role: 'status' });

    expect(root.props['aria-busy']).toBe(true);
    expect(root.props['aria-label']).toBe('Loading');
    expect(root.props['data-testid']).toBe('config-section-skeleton');
    expect(root.props['data-skeleton-immediate']).toBeUndefined();
    expect(root.props.className).toMatch(/reveal/);
    expect(root.props.className).not.toMatch(/revealImmediate/);
    expect(renderer.root.findAllByProps({ 'data-skeleton-config-section': 'true' })).toHaveLength(
      2
    );
    expect(renderer.root.findAllByProps({ 'data-skeleton-config-row': 'true' })).toHaveLength(8);
    expect(renderer.root.findAllByProps({ 'data-skeleton-bar': 'true' })).toHaveLength(30);
  });

  it('honors sections, rowsPerSection, label, testId and immediate props', () => {
    const renderer = render(
      <ConfigSectionSkeleton
        sections={1}
        rowsPerSection={2}
        label="Loading config"
        testId="custom-config"
        immediate
      />
    );
    const root = renderer.root.findByProps({ role: 'status' });

    expect(root.props['aria-label']).toBe('Loading config');
    expect(root.props['data-testid']).toBe('custom-config');
    expect(root.props['data-skeleton-immediate']).toBe('true');
    expect(root.props.className).toMatch(/revealImmediate/);
    expect(renderer.root.findAllByProps({ 'data-skeleton-config-section': 'true' })).toHaveLength(
      1
    );
    expect(renderer.root.findAllByProps({ 'data-skeleton-config-row': 'true' })).toHaveLength(2);
    expect(renderer.root.findAllByProps({ 'data-skeleton-bar': 'true' })).toHaveLength(9);
  });
});

describe('ChartCardSkeleton', () => {
  it('renders the default chart variant with fixed content height', () => {
    const renderer = render(<ChartCardSkeleton />);
    const root = renderer.root.findByProps({ role: 'status' });

    expect(root.props['aria-busy']).toBe(true);
    expect(root.props['aria-label']).toBe('Loading');
    expect(root.props['data-testid']).toBe('chart-card-skeleton');
    expect(root.props['data-skeleton-variant']).toBe('chart');
    expect(root.props['data-skeleton-immediate']).toBeUndefined();
    expect(root.props.className).toMatch(/reveal/);
    expect(root.props.className).not.toMatch(/revealImmediate/);
    expect(root.props.style['--skeleton-chart-height']).toBe('220px');
    expect(root.props.style['--skeleton-lines']).toBe('4');
    expect(renderer.root.findAllByProps({ 'data-skeleton-chart-plot': 'true' })).toHaveLength(1);
    expect(renderer.root.findAllByType(Skeleton)).toHaveLength(14);
  });

  it('renders list and matrix variants with the requested line counts and height', () => {
    const listRenderer = render(
      <ChartCardSkeleton
        variant="list"
        lines={3}
        height={320}
        label="Loading list"
        testId="custom-chart"
        immediate
      />
    );
    const listRoot = listRenderer.root.findByProps({ role: 'status' });
    expect(listRoot.props['data-skeleton-variant']).toBe('list');
    expect(listRoot.props['data-testid']).toBe('custom-chart');
    expect(listRoot.props['aria-label']).toBe('Loading list');
    expect(listRoot.props['data-skeleton-immediate']).toBe('true');
    expect(listRoot.props.className).toMatch(/revealImmediate/);
    expect(listRoot.props.style['--skeleton-chart-height']).toBe('320px');
    expect(listRoot.props.style['--skeleton-lines']).toBe('3');
    expect(listRenderer.root.findAllByProps({ 'data-skeleton-list-row': 'true' })).toHaveLength(3);
    expect(listRenderer.root.findAllByType(Skeleton)).toHaveLength(11);

    const matrixRenderer = render(<ChartCardSkeleton variant="matrix" lines={2} />);
    const matrixRoot = matrixRenderer.root.findByProps({ role: 'status' });
    expect(matrixRoot.props['data-skeleton-variant']).toBe('matrix');
    expect(matrixRoot.props.style['--skeleton-lines']).toBe('2');
    expect(matrixRenderer.root.findAllByProps({ 'data-skeleton-matrix': 'true' })).toHaveLength(1);
    expect(matrixRenderer.root.findAllByType(Skeleton)).toHaveLength(14);
  });

  it('omits the header and card chrome when bare is enabled', () => {
    const defaultRenderer = render(<ChartCardSkeleton />);
    const defaultRoot = defaultRenderer.root.findByProps({ role: 'status' });
    expect(defaultRoot.props['data-skeleton-bare']).toBeUndefined();
    expect(defaultRoot.props.className).not.toMatch(/chartCardBare/);
    expect(
      defaultRenderer.root.findAllByProps({ 'data-skeleton-chart-header': 'true' })
    ).toHaveLength(1);

    const bareChartRenderer = render(<ChartCardSkeleton bare />);
    const bareChartRoot = bareChartRenderer.root.findByProps({ role: 'status' });
    expect(bareChartRoot.props['data-skeleton-bare']).toBe('true');
    expect(bareChartRoot.props.className).toMatch(/chartCardBare/);
    expect(
      bareChartRenderer.root.findAllByProps({ 'data-skeleton-chart-header': 'true' })
    ).toHaveLength(0);
    expect(bareChartRenderer.root.findAllByType(Skeleton)).toHaveLength(12);

    const bareListRenderer = render(<ChartCardSkeleton variant="list" lines={4} bare />);
    const bareListRoot = bareListRenderer.root.findByProps({ role: 'status' });
    expect(bareListRoot.props['data-skeleton-bare']).toBe('true');
    expect(bareListRoot.props.className).toMatch(/chartCardBare/);
    expect(
      bareListRenderer.root.findAllByProps({ 'data-skeleton-chart-header': 'true' })
    ).toHaveLength(0);
    expect(bareListRenderer.root.findAllByType(Skeleton)).toHaveLength(12);
  });
});
