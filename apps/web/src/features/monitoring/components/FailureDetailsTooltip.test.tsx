import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { describe, expect, it, vi } from 'vitest';
import styles from './FailureDetailsTooltip.module.scss';
import { FailureDetailsTooltip } from './FailureDetailsTooltip';

const renderTooltip = (onCopy = vi.fn()) => {
  let renderer: ReactTestRenderer;
  act(() => {
    renderer = create(
      <FailureDetailsTooltip
        ariaLabel="Failed · HTTP 402 · spending limit"
        statusText="HTTP 402"
        detailLines={['Request failed', '{"code":"spending-limit"}']}
        copyText={'HTTP 402\nRequest failed\n{"code":"spending-limit"}'}
        copyLabel="Copy"
        onCopy={onCopy}
      >
        <span>Failed</span>
      </FailureDetailsTooltip>
    );
  });
  return renderer!;
};

describe('FailureDetailsTooltip', () => {
  it('opens from click, copies the complete details, and closes with Escape', () => {
    const onCopy = vi.fn();
    const renderer = renderTooltip(onCopy);
    const trigger = renderer.root.findByProps({
      'aria-label': 'Failed · HTTP 402 · spending limit',
    });

    act(() => trigger.props.onClick());
    expect(renderer.root.findByProps({ role: 'tooltip' }).props.className).toContain(
      styles.tooltipOpen
    );

    const copyButton = renderer.root.findByProps({ 'aria-label': 'Copy' });
    act(() =>
      copyButton.props.onClick({
        preventDefault: vi.fn(),
        stopPropagation: vi.fn(),
      })
    );
    expect(onCopy).toHaveBeenCalledWith('HTTP 402\nRequest failed\n{"code":"spending-limit"}');

    act(() => trigger.props.onKeyDown({ key: 'Escape', preventDefault: vi.fn() }));
    expect(renderer.root.findByProps({ role: 'tooltip' }).props.className).not.toContain(
      styles.tooltipOpen
    );
  });

  it('renders a clickable trusted verification link inside the tooltip when actionLink is provided', () => {
    const verifyUrl = 'https://accounts.google.com/signin/continue?sarp=1&scc=1&plt=abc123';
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <FailureDetailsTooltip
          ariaLabel="Failed · HTTP 403"
          statusText="HTTP 403"
          detailLines={['Verify your account to continue.']}
          actionLink={{ url: verifyUrl, kind: 'validation' }}
          copyText="HTTP 403"
          copyLabel="Copy"
          onCopy={vi.fn()}
        >
          <span>Failed</span>
        </FailureDetailsTooltip>
      );
    });

    const link = renderer.root.findByProps({ 'data-error-action-link': 'validation' });
    expect(link.props.href).toBe(verifyUrl);
    expect(link.props.target).toBe('_blank');
    expect(link.props.rel).toBe('noopener noreferrer');
  });

  it('transfers keyboard focus cleanly without portal Tab trap or Escape focus re-open', () => {
    const verifyUrl = 'https://accounts.google.com/signin/continue?sarp=1&scc=1&plt=abc123';
    let triggerInstance: ReactTestRenderer['root'] | null = null;
    const triggerFocus = vi.fn(() => {
      const trigger = triggerInstance?.findByProps({ 'aria-label': 'Failed · HTTP 403' });
      trigger?.props.onFocus({ target: triggerMockNode, currentTarget: triggerMockNode });
    });
    const triggerMockNode = { focus: triggerFocus, contains: () => false };
    const copyFocus = vi.fn();
    const linkFocus = vi.fn();
    const copyMockNode = { focus: copyFocus };
    const linkMockNode = { focus: linkFocus };
    const fakeTooltipNode = {
      contains: () => true,
      querySelectorAll: () => [copyMockNode, linkMockNode],
    };
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <FailureDetailsTooltip
          ariaLabel="Failed · HTTP 403"
          statusText="HTTP 403"
          detailLines={['Verify your account to continue.']}
          actionLink={{ url: verifyUrl, kind: 'validation' }}
          copyText="HTTP 403"
          copyLabel="Copy"
          onCopy={vi.fn()}
        >
          <span>Failed</span>
        </FailureDetailsTooltip>,
        {
          createNodeMock: (element) => {
            const props = (element.props ?? {}) as Record<string, unknown>;
            if (element.type === 'span' && props.role === 'tooltip') {
              return fakeTooltipNode;
            }
            if (element.type === 'span' && props['aria-label'] === 'Failed · HTTP 403') {
              return triggerMockNode;
            }
            return null;
          },
        }
      );
    });
    triggerInstance = renderer.root;

    const trigger = renderer.root.findByProps({ 'aria-label': 'Failed · HTTP 403' });
    const tooltip = renderer.root.findByProps({ role: 'tooltip' });
    act(() => trigger.props.onFocus({ target: triggerMockNode, currentTarget: triggerMockNode }));
    expect(renderer.root.findByProps({ role: 'tooltip' }).props.className).toContain(
      styles.tooltipOpen
    );

    // 1. Tab on trigger focuses Copy button
    const preventDefaultTab1 = vi.fn();
    act(() =>
      trigger.props.onKeyDown({
        key: 'Tab',
        shiftKey: false,
        target: triggerMockNode,
        currentTarget: triggerMockNode,
        preventDefault: preventDefaultTab1,
      })
    );
    expect(preventDefaultTab1).toHaveBeenCalledTimes(1);
    expect(copyFocus).toHaveBeenCalledTimes(1);

    // 2. Tab pressed on Copy (bubbles in React portal) must NOT re-focus Copy
    const preventDefaultTab2 = vi.fn();
    const stopPropagationTab2 = vi.fn();
    act(() => {
      tooltip.props.onKeyDown({
        key: 'Tab',
        shiftKey: false,
        target: copyMockNode,
        currentTarget: fakeTooltipNode,
        preventDefault: preventDefaultTab2,
        stopPropagation: stopPropagationTab2,
      });
      // Even if a synthetic event reached trigger, target !== currentTarget ignores it
      trigger.props.onKeyDown({
        key: 'Tab',
        shiftKey: false,
        target: copyMockNode,
        currentTarget: triggerMockNode,
        preventDefault: preventDefaultTab2,
      });
    });
    expect(stopPropagationTab2).toHaveBeenCalledTimes(1);
    expect(preventDefaultTab2).not.toHaveBeenCalled();
    expect(copyFocus).toHaveBeenCalledTimes(1);

    // 3. Escape inside tooltip closes it and focuses trigger WITHOUT re-opening via onFocus
    const preventDefaultEsc = vi.fn();
    const stopPropagationEsc = vi.fn();
    act(() =>
      tooltip.props.onKeyDown({
        key: 'Escape',
        target: linkMockNode,
        currentTarget: fakeTooltipNode,
        preventDefault: preventDefaultEsc,
        stopPropagation: stopPropagationEsc,
      })
    );
    expect(preventDefaultEsc).toHaveBeenCalledTimes(1);
    expect(stopPropagationEsc).toHaveBeenCalledTimes(1);
    expect(triggerFocus).toHaveBeenCalledTimes(1);
    expect(renderer.root.findByProps({ role: 'tooltip' }).props.className).not.toContain(
      styles.tooltipOpen
    );
  });
});
