import { act } from 'react';
import { create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { TFunction } from 'i18next';
import { Button } from '@/components/ui/Button';
import { Input } from '@/components/ui/Input';
import { SegmentedTabs } from '@/components/ui/SegmentedTabs';
import { UsageTimeRangeControl } from './UsageTimeRangeControl';
import type { UsageTimeRangeBounds, UsageVisibleTimeRange } from './timeRangePresets';

vi.mock('@/components/ui/Modal', () => ({
  Modal: ({
    open,
    title,
    footer,
    children,
  }: {
    open: boolean;
    title?: React.ReactNode;
    footer?: React.ReactNode;
    children?: React.ReactNode;
  }) =>
    open ? (
      <div data-modal-title={title}>
        {children}
        {footer}
      </div>
    ) : null,
}));

vi.mock('@/components/ui/Input', () => ({
  Input: ({
    label,
    value,
    onChange,
    type,
  }: {
    label?: string;
    value?: string;
    type?: string;
    onChange?: (event: { target: { value: string } }) => void;
  }) => (
    <label data-input-label={label}>
      <input type={type} value={value} onChange={(event) => onChange?.(event)} />
    </label>
  ),
}));

vi.mock('@/components/ui/Button', () => ({
  Button: ({
    children,
    onClick,
    disabled,
    variant: _variant,
    size: _size,
    ...rest
  }: {
    children?: React.ReactNode;
    onClick?: () => void;
    disabled?: boolean;
    'aria-pressed'?: boolean;
    variant?: string;
    size?: string;
  }) => (
    <button type="button" onClick={onClick} disabled={disabled} {...rest}>
      {children}
    </button>
  ),
}));

vi.mock('@/components/ui/SegmentedTabs', () => ({
  SegmentedTabs: ({
    activeTab,
    items,
    onChange,
    ariaLabel,
  }: {
    activeTab: string;
    items: Array<{ id: string; label: string }>;
    onChange: (id: string) => void;
    ariaLabel?: string;
  }) => (
    <div aria-label={ariaLabel} data-active={activeTab}>
      {items.map((item) => (
        <button key={item.id} type="button" onClick={() => onChange(item.id)}>
          {item.label}
        </button>
      ))}
    </div>
  ),
}));

const t = ((key: string) => key) as TFunction;

// eslint-disable-next-line @typescript-eslint/no-explicit-any
type AnyProps = Record<string, any>;

type Rendered = {
  root: {
    findByType: (type: unknown) => { props: AnyProps };
    findAllByType: (type: unknown) => Array<{ props: AnyProps }>;
    findAllByProps: (props: Record<string, unknown>) => Array<{ props: AnyProps }>;
  };
};

const renderControl = (props: {
  value?: UsageVisibleTimeRange;
  customRange?: UsageTimeRangeBounds | null;
  onPresetChange?: (range: UsageVisibleTimeRange) => void;
  onCustomRangeApply?: (range: UsageTimeRangeBounds) => void;
}): {
  root: Rendered['root'];
  onPresetChange: ReturnType<typeof vi.fn>;
  onCustomRangeApply: ReturnType<typeof vi.fn>;
} => {
  const onPresetChange = vi.fn();
  const onCustomRangeApply = vi.fn();
  let testRenderer!: ReactTestRenderer;
  act(() => {
    testRenderer = create(
      <UsageTimeRangeControl
        value={props.value ?? 'today'}
        customRange={props.customRange ?? null}
        t={t}
        ariaLabel="range"
        onPresetChange={props.onPresetChange ?? onPresetChange}
        onCustomRangeApply={props.onCustomRangeApply ?? onCustomRangeApply}
      />
    );
  });
  return {
    root: testRenderer.root as unknown as Rendered['root'],
    onPresetChange,
    onCustomRangeApply,
  };
};

const findButton = (root: Rendered['root'], label: string) =>
  root.findAllByType(Button).find((button) => button.props.children === label)!;

const findModal = (root: Rendered['root']) =>
  root.findAllByProps({ 'data-modal-title': 'usage_time_range.custom' });

describe('UsageTimeRangeControl', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date(2026, 7, 31, 9, 15, 0, 0));
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('renders the five visible presets and emits preset changes directly', () => {
    const { root, onPresetChange } = renderControl({ value: 'today' });
    const tabs = root.findByType(SegmentedTabs);
    expect((tabs.props.items as Array<{ id: string }>).map((item) => item.id)).toEqual([
      'today',
      'yesterday',
      'this_week',
      'this_month',
      'custom',
    ]);

    act(() => {
      (tabs.props.onChange as (id: string) => void)('this_week');
    });
    expect(onPresetChange).toHaveBeenCalledWith('this_week');
    expect(findModal(root)).toHaveLength(0);
  });

  it('opens the custom modal on custom click and applies a quick-select range after confirm', () => {
    const { root, onCustomRangeApply, onPresetChange } = renderControl({ value: 'today' });
    act(() => {
      (root.findByType(SegmentedTabs).props.onChange as (id: string) => void)('custom');
    });
    expect(onPresetChange).not.toHaveBeenCalled();
    expect(findModal(root)).toHaveLength(1);

    act(() => {
      (findButton(root, 'usage_time_range.quick_6m').props.onClick as () => void)();
    });

    const inputs = root.findAllByType(Input);
    expect(inputs[0].props.value).toBe('2026-02-28T09:15');
    expect(inputs[1].props.value).toBe('2026-08-31T09:15');
    expect(findButton(root, 'usage_time_range.quick_6m').props['aria-pressed']).toBe(true);
    expect(onCustomRangeApply).not.toHaveBeenCalled();

    const confirm = findButton(root, 'common.confirm');
    expect(confirm.props.disabled).toBe(false);
    act(() => {
      (confirm.props.onClick as () => void)();
    });
    expect(onCustomRangeApply).toHaveBeenCalledWith({
      startMs: new Date(2026, 1, 28, 9, 15, 0, 0).getTime(),
      endMs: new Date(2026, 7, 31, 9, 15, 0, 0).getTime(),
    });
    expect(findModal(root)).toHaveLength(0);
  });

  it('clears quick-select highlight on manual edit and disables confirm on invalid range', () => {
    const { root, onCustomRangeApply } = renderControl({ value: 'custom' });
    act(() => {
      (root.findByType(SegmentedTabs).props.onChange as (id: string) => void)('custom');
    });
    act(() => {
      (findButton(root, 'usage_time_range.quick_24h').props.onClick as () => void)();
    });
    expect(findButton(root, 'usage_time_range.quick_24h').props['aria-pressed']).toBe(true);

    let inputs = root.findAllByType(Input);
    act(() => {
      (inputs[0].props.onChange as (event: { target: { value: string } }) => void)({
        target: { value: '2026-08-30T09:15' },
      });
    });
    expect(findButton(root, 'usage_time_range.quick_24h').props['aria-pressed']).toBe(false);

    inputs = root.findAllByType(Input);
    act(() => {
      (inputs[1].props.onChange as (event: { target: { value: string } }) => void)({
        target: { value: '' },
      });
    });
    expect(root.findAllByProps({ role: 'alert' })[0].props.children).toBe(
      'usage_time_range.error_required'
    );
    expect(findButton(root, 'common.confirm').props.disabled).toBe(true);
    expect(onCustomRangeApply).not.toHaveBeenCalled();

    inputs = root.findAllByType(Input);
    act(() => {
      (inputs[1].props.onChange as (event: { target: { value: string } }) => void)({
        target: { value: '2026-08-29T09:15' },
      });
    });
    expect(root.findAllByProps({ role: 'alert' })[0].props.children).toBe(
      'usage_time_range.error_invalid'
    );
    expect(findButton(root, 'common.confirm').props.disabled).toBe(true);
  });

  it('reopens the modal with the stored custom range when custom is re-selected via allowReselect', () => {
    const { root } = renderControl({
      value: 'custom',
      customRange: {
        startMs: new Date(2026, 7, 1, 0, 0, 0, 0).getTime(),
        endMs: new Date(2026, 7, 31, 9, 15, 0, 0).getTime(),
      },
    });
    expect(findModal(root)).toHaveLength(0);
    act(() => {
      (root.findByType(SegmentedTabs).props.onChange as (id: string) => void)('custom');
    });
    const inputs = root.findAllByType(Input);
    expect(inputs[0].props.value).toBe('2026-08-01T00:00');
    expect(inputs[1].props.value).toBe('2026-08-31T09:15');
  });

  it('closes the modal without applying on cancel', () => {
    const { root, onCustomRangeApply } = renderControl({ value: 'today' });
    act(() => {
      (root.findByType(SegmentedTabs).props.onChange as (id: string) => void)('custom');
    });
    act(() => {
      (findButton(root, 'common.cancel').props.onClick as () => void)();
    });
    expect(findModal(root)).toHaveLength(0);
    expect(onCustomRangeApply).not.toHaveBeenCalled();
  });
});
