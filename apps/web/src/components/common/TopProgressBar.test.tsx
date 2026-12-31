import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { TopProgressBar } from './TopProgressBar';

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

describe('TopProgressBar', () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  it('stays hidden when active resolves before the default 180ms delay', () => {
    vi.useFakeTimers();
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(<TopProgressBar active />);
    });

    expect(renderer.root.findAllByProps({ role: 'progressbar' })).toHaveLength(0);

    act(() => {
      vi.advanceTimersByTime(120);
    });
    expect(renderer.root.findAllByProps({ role: 'progressbar' })).toHaveLength(0);

    act(() => {
      renderer.update(<TopProgressBar active={false} />);
    });
    act(() => {
      vi.advanceTimersByTime(200);
    });
    expect(renderer.root.findAllByProps({ role: 'progressbar' })).toHaveLength(0);
  });

  it('shows after the delay while active remains true and hides immediately when inactive', () => {
    vi.useFakeTimers();
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <TopProgressBar active delayMs={50} label="Loading data" className="custom-bar" />
      );
    });

    expect(renderer.root.findAllByProps({ role: 'progressbar' })).toHaveLength(0);

    act(() => {
      vi.advanceTimersByTime(50);
    });
    const progressBar = renderer.root.findByProps({ role: 'progressbar' });
    expect(progressBar.props['aria-busy']).toBe(true);
    expect(progressBar.props['aria-label']).toBe('Loading data');
    expect(progressBar.props.className).toContain('custom-bar');

    act(() => {
      renderer.update(<TopProgressBar active={false} delayMs={50} />);
    });
    expect(renderer.root.findAllByProps({ role: 'progressbar' })).toHaveLength(0);
  });

  it('reveals synchronously when delayMs is zero', () => {
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(<TopProgressBar active delayMs={0} />);
    });
    const progressBar = renderer.root.findByProps({ role: 'progressbar' });
    expect(progressBar.props['aria-label']).toBe('Loading');
  });
});
