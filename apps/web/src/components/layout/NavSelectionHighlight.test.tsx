import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { NavSelectionHighlight } from './NavSelectionHighlight';

interface MockRect {
  top: number;
  left: number;
  width: number;
  height: number;
}

class MockClassList {
  private readonly classes = new Set<string>();

  constructor(initial: string[] = []) {
    initial.forEach((name) => this.classes.add(name));
  }

  contains(name: string): boolean {
    return this.classes.has(name);
  }

  toggle(name: string, force?: boolean): boolean {
    const next = force ?? !this.classes.has(name);
    if (next) {
      this.classes.add(name);
    } else {
      this.classes.delete(name);
    }
    return next;
  }
}

interface MockIndicatorNode {
  classList: MockClassList;
  style: Record<string, string>;
  transitionHistory: string[];
  offsetHeightReads: number;
  readonly offsetHeight: number;
}

function createMockIndicator(): MockIndicatorNode {
  const transitionHistory: string[] = [];
  const rawStyle: Record<string, string> = {};
  const style = new Proxy(rawStyle, {
    set(target, prop: string, value: string) {
      if (prop === 'transition') {
        transitionHistory.push(value);
      }
      target[prop] = value;
      return true;
    },
  });
  const node: MockIndicatorNode = {
    classList: new MockClassList(['nav-selection-highlight']),
    style,
    transitionHistory,
    offsetHeightReads: 0,
    get offsetHeight() {
      node.offsetHeightReads += 1;
      return 38;
    },
  };
  return node;
}

describe('NavSelectionHighlight', () => {
  let renderer: ReactTestRenderer | undefined;
  let frameRect: MockRect;
  let targetMap: Map<string, { rect: MockRect; classes: string[] }>;
  let mockFrame: {
    classList: MockClassList;
    getBoundingClientRect: () => MockRect;
    querySelector: (selector: string) => {
      classList: MockClassList;
      getBoundingClientRect: () => MockRect;
    } | null;
  };
  let mockIndicator: MockIndicatorNode;
  let resizeCallback: (() => void) | null;
  let disconnectSpy: ReturnType<typeof vi.fn<() => void>>;
  let reducedMotion = false;

  const createNodeMock = (element: { type: unknown; props: unknown }) => {
    const props = (element.props ?? {}) as Record<string, unknown>;
    if (
      element.type === 'div' &&
      String(props.className ?? '').includes('nav-highlight-frame')
    ) {
      return mockFrame;
    }
    if (
      element.type === 'span' &&
      String(props.className ?? '').includes('nav-selection-highlight')
    ) {
      return mockIndicator;
    }
    return null;
  };

  beforeEach(() => {
    vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
    reducedMotion = false;
    resizeCallback = null;
    disconnectSpy = vi.fn();
    frameRect = { top: 60, left: 0, width: 210, height: 600 };
    targetMap = new Map([
      ['item:dashboard', { rect: { top: 70, left: 12, width: 186, height: 50 }, classes: ['nav-item', 'active'] }],
      ['item:accounts', { rect: { top: 178, left: 12, width: 186, height: 38 }, classes: ['nav-item', 'active'] }],
      ['section:resources', { rect: { top: 128, left: 12, width: 186, height: 50 }, classes: ['nav-section-toggle', 'nav-item', 'section-has-active'] }],
    ]);
    mockIndicator = createMockIndicator();
    mockFrame = {
      classList: new MockClassList(['nav-highlight-frame']),
      getBoundingClientRect: () => frameRect,
      querySelector: (selector: string) => {
        const keyMatch = /\[data-nav-highlight-key="(.+)"\]/.exec(selector);
        if (keyMatch) {
          const entry = targetMap.get(keyMatch[1].replace(/\\(.)/g, '$1'));
          if (!entry) return null;
          return {
            classList: new MockClassList(entry.classes),
            getBoundingClientRect: () => entry.rect,
          };
        }
        return null;
      },
    };

    vi.stubGlobal('window', {
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      matchMedia: (query: string) => ({
        matches: query === '(prefers-reduced-motion: reduce)' ? reducedMotion : false,
      }),
    });
    vi.stubGlobal(
      'ResizeObserver',
      class {
        private readonly cb: () => void;
        constructor(cb: () => void) {
          this.cb = cb;
          resizeCallback = cb;
        }
        observe() {
          // Simulate browser's initial observation callback with unchanged dimensions.
          this.cb();
        }
        disconnect() {
          disconnectSpy();
        }
      }
    );
  });

  afterEach(async () => {
    if (renderer) {
      await act(async () => renderer?.unmount());
      renderer = undefined;
    }
    vi.unstubAllGlobals();
  });

  it('snaps on initial mount and glides smoothly on activeKey changes within the same layout', async () => {
    await act(async () => {
      renderer = create(
        <NavSelectionHighlight activeKey="item:dashboard" layoutKey="expanded::normal::resources:3">
          <a data-nav-highlight-key="item:dashboard" className="nav-item active" href="/">
            Dashboard
          </a>
        </NavSelectionHighlight>,
        { createNodeMock }
      );
    });

    expect(mockFrame.classList.contains('has-active-highlight')).toBe(true);
    expect(mockIndicator.style.left).toBe('12px');
    expect(mockIndicator.style.width).toBe('186px');
    expect(mockIndicator.style.height).toBe('50px');
    expect(mockIndicator.style.transform).toBe('translate3d(0, 10px, 0)');
    expect(mockIndicator.style.opacity).toBe('1');
    // Initial mount snaps via transition='none' -> reflow -> reset.
    expect(mockIndicator.transitionHistory).toEqual(['none', '']);
    expect(mockIndicator.offsetHeightReads).toBe(1);

    mockIndicator.transitionHistory.length = 0;

    // Switching activeKey within the same layoutKey glides without setting transition='none'.
    await act(async () => {
      renderer!.update(
        <NavSelectionHighlight activeKey="item:accounts" layoutKey="expanded::normal::resources:3">
          <a data-nav-highlight-key="item:accounts" className="nav-item active" href="/accounts">
            Accounts
          </a>
        </NavSelectionHighlight>
      );
    });

    expect(mockIndicator.style.transform).toBe('translate3d(0, 118px, 0)');
    expect(mockIndicator.style.height).toBe('38px');
    expect(mockIndicator.style.opacity).toBe('1');
    expect(mockIndicator.transitionHistory).toEqual([]);
  });

  it('snaps immediately on layoutKey changes, reduced motion, and actual frame resizes', async () => {
    await act(async () => {
      renderer = create(
        <NavSelectionHighlight activeKey="item:dashboard" layoutKey="expanded::normal::resources:3">
          <a data-nav-highlight-key="item:dashboard" className="nav-item active" href="/">
            Dashboard
          </a>
        </NavSelectionHighlight>,
        { createNodeMock }
      );
    });
    mockIndicator.transitionHistory.length = 0;

    // Sidebar collapse changes layoutKey -> snaps immediately to collapsed rail dimensions.
    targetMap.set('item:dashboard', {
      rect: { top: 76, left: 8, width: 38, height: 38 },
      classes: ['nav-item', 'active'],
    });
    await act(async () => {
      renderer!.update(
        <NavSelectionHighlight activeKey="item:dashboard" layoutKey="collapsed::normal::resources:0">
          <a data-nav-highlight-key="item:dashboard" className="nav-item active" href="/">
            Dashboard
          </a>
        </NavSelectionHighlight>
      );
    });
    expect(mockIndicator.style.left).toBe('8px');
    expect(mockIndicator.style.width).toBe('38px');
    expect(mockIndicator.style.height).toBe('38px');
    expect(mockIndicator.transitionHistory).toEqual(['none', '']);

    // ResizeObserver firing with unchanged frame dimensions is ignored (no snap).
    mockIndicator.transitionHistory.length = 0;
    resizeCallback?.();
    expect(mockIndicator.transitionHistory).toEqual([]);

    // ResizeObserver firing after actual width change snaps cleanly.
    frameRect = { top: 60, left: 0, width: 54, height: 600 };
    resizeCallback?.();
    expect(mockIndicator.transitionHistory).toEqual(['none', '']);

    // Reduced motion always snaps even when only activeKey changes.
    reducedMotion = true;
    mockIndicator.transitionHistory.length = 0;
    await act(async () => {
      renderer!.update(
        <NavSelectionHighlight activeKey="item:accounts" layoutKey="collapsed::normal::resources:0">
          <a data-nav-highlight-key="item:accounts" className="nav-item active" href="/accounts">
            Accounts
          </a>
        </NavSelectionHighlight>
      );
    });
    expect(mockIndicator.transitionHistory).toEqual(['none', '']);

    await act(async () => renderer!.unmount());
    renderer = undefined;
    expect(disconnectSpy).toHaveBeenCalledTimes(1);
  });

  it('marks section-has-active targets and fades out cleanly when no active element is visible', async () => {
    await act(async () => {
      renderer = create(
        <NavSelectionHighlight
          activeKey="section:resources"
          layoutKey="expanded::normal::resources:0"
        >
          <button
            type="button"
            data-nav-highlight-key="section:resources"
            className="nav-section-toggle nav-item section-has-active"
          >
            Resources
          </button>
        </NavSelectionHighlight>,
        { createNodeMock }
      );
    });

    expect(mockIndicator.classList.contains('nav-selection-highlight--section')).toBe(true);
    expect(mockFrame.classList.contains('has-active-highlight')).toBe(true);

    // No matching active item -> opacity fades to 0 and frame drops has-active-highlight.
    await act(async () => {
      renderer!.update(
        <NavSelectionHighlight activeKey="item:missing" layoutKey="expanded::normal::resources:0">
          <a href="/">None</a>
        </NavSelectionHighlight>
      );
    });
    expect(mockIndicator.style.opacity).toBe('0');
    expect(mockFrame.classList.contains('has-active-highlight')).toBe(false);
    expect(mockIndicator.classList.contains('nav-selection-highlight--section')).toBe(false);

    // Reappearing active item snaps position while hidden, then fades in cleanly.
    mockIndicator.transitionHistory.length = 0;
    await act(async () => {
      renderer!.update(
        <NavSelectionHighlight activeKey="item:accounts" layoutKey="expanded::normal::resources:0">
          <a data-nav-highlight-key="item:accounts" className="nav-item active" href="/accounts">
            Accounts
          </a>
        </NavSelectionHighlight>
      );
    });
    expect(mockIndicator.transitionHistory).toEqual(['none', '']);
    expect(mockIndicator.style.transform).toBe('translate3d(0, 118px, 0)');
    expect(mockIndicator.style.opacity).toBe('1');
    expect(mockFrame.classList.contains('has-active-highlight')).toBe(true);
  });

  it('degrades gracefully without throwing when DOM measurement APIs are unavailable', async () => {
    await act(async () => {
      renderer = create(
        <NavSelectionHighlight activeKey="item:dashboard" layoutKey="expanded::normal">
          <a className="nav-item active" href="/">
            Dashboard
          </a>
        </NavSelectionHighlight>
      );
    });
    const indicator = renderer!.root.findByProps({ className: 'nav-selection-highlight' });
    expect(indicator.props['aria-hidden']).toBe('true');
  });
});
