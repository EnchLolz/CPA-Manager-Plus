import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi, type Mock } from 'vitest';
import { AutocompleteInput } from './AutocompleteInput';
import { Drawer } from './Drawer';
import { Modal } from './Modal';
import { isImeComposingKeyEvent } from './imeGuard';

vi.mock('@/router/routeActivity', () => ({
  useIsRouteActive: () => true,
}));

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
  }),
}));

vi.mock('react-dom', async () => {
  const actual = await vi.importActual<typeof import('react-dom')>('react-dom');
  return {
    ...actual,
    createPortal: (children: unknown) => children,
  };
});

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

interface FakeKeyboardEvent {
  key: string;
  isComposing?: boolean;
  keyCode?: number;
  defaultPrevented: boolean;
  preventDefault: () => void;
  stopImmediatePropagation: Mock<() => void>;
}

const createKeyEvent = (overrides: Partial<FakeKeyboardEvent> & { key: string }): FakeKeyboardEvent => {
  const event: FakeKeyboardEvent = {
    key: overrides.key,
    isComposing: overrides.isComposing,
    keyCode: overrides.keyCode,
    defaultPrevented: overrides.defaultPrevented ?? false,
    preventDefault: () => {
      event.defaultPrevented = true;
    },
    stopImmediatePropagation: vi.fn(),
  };
  return event;
};

const installMinimalDom = () => {
  const previousHTMLElement = Object.getOwnPropertyDescriptor(globalThis, 'HTMLElement');
  const previousDocument = Object.getOwnPropertyDescriptor(globalThis, 'document');
  const previousWindow = Object.getOwnPropertyDescriptor(globalThis, 'window');

  const listeners = new Map<string, Set<(event: unknown) => void>>();

  class FakeHTMLElement {
    focus = vi.fn();
    contains = () => false;
  }

  const fakeDocument = {
    body: { style: { overflow: '' } },
    documentElement: { style: { overflow: '' } },
    activeElement: null as FakeHTMLElement | null,
    addEventListener: (type: string, listener: (event: unknown) => void) => {
      let set = listeners.get(type);
      if (!set) {
        set = new Set();
        listeners.set(type, set);
      }
      set.add(listener);
    },
    removeEventListener: (type: string, listener: (event: unknown) => void) => {
      listeners.get(type)?.delete(listener);
    },
  };

  Object.defineProperty(globalThis, 'HTMLElement', {
    configurable: true,
    value: FakeHTMLElement,
  });
  Object.defineProperty(globalThis, 'document', {
    configurable: true,
    value: fakeDocument,
  });
  Object.defineProperty(globalThis, 'window', {
    configurable: true,
    value: {
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    },
  });

  const dispatchKeyDown = (event: FakeKeyboardEvent) => {
    let stopped = false;
    const origStop = event.stopImmediatePropagation;
    event.stopImmediatePropagation = vi.fn(() => {
      stopped = true;
      origStop();
    });
    const list = Array.from(listeners.get('keydown') ?? []);
    for (const listener of list) {
      if (stopped) break;
      listener(event);
    }
  };

  const cleanup = () => {
    if (previousHTMLElement) {
      Object.defineProperty(globalThis, 'HTMLElement', previousHTMLElement);
    } else {
      delete (globalThis as { HTMLElement?: unknown }).HTMLElement;
    }
    if (previousDocument) {
      Object.defineProperty(globalThis, 'document', previousDocument);
    } else {
      delete (globalThis as { document?: unknown }).document;
    }
    if (previousWindow) {
      Object.defineProperty(globalThis, 'window', previousWindow);
    } else {
      delete (globalThis as { window?: unknown }).window;
    }
  };

  return { fakeDocument, dispatchKeyDown, cleanup };
};

describe('isImeComposingKeyEvent', () => {
  it('detects composing state from native and React keyboard events', () => {
    expect(isImeComposingKeyEvent({ isComposing: true })).toBe(true);
    expect(isImeComposingKeyEvent({ keyCode: 229 })).toBe(true);
    expect(isImeComposingKeyEvent({ nativeEvent: { isComposing: true } })).toBe(true);
    expect(isImeComposingKeyEvent({ nativeEvent: { keyCode: 229 } })).toBe(true);
    expect(isImeComposingKeyEvent({ isComposing: false, keyCode: 27 })).toBe(false);
    expect(
      isImeComposingKeyEvent({
        isComposing: false,
        keyCode: 13,
        nativeEvent: { isComposing: false, keyCode: 13 },
      })
    ).toBe(false);
  });
});

describe('Overlay IME guards', () => {
  let dom: ReturnType<typeof installMinimalDom>;
  const mounted: ReactTestRenderer[] = [];

  beforeEach(() => {
    dom = installMinimalDom();
  });

  afterEach(() => {
    while (mounted.length > 0) {
      const renderer = mounted.pop();
      if (renderer) {
        act(() => {
          renderer.unmount();
        });
      }
    }
    dom.cleanup();
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('ignores Modal Escape during IME composition without preventing default or stopping propagation', () => {
    const onClose = vi.fn();
    act(() => {
      mounted.push(
        create(
          <Modal open onClose={onClose} title="Edit Provider">
            <input aria-label="provider-name" />
          </Modal>
        )
      );
    });

    const lowerListener = vi.fn();
    dom.fakeDocument.addEventListener('keydown', lowerListener);

    const composingEvent = createKeyEvent({ key: 'Escape', isComposing: true });
    act(() => {
      dom.dispatchKeyDown(composingEvent);
    });

    expect(composingEvent.defaultPrevented).toBe(false);
    expect(composingEvent.stopImmediatePropagation).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
    expect(lowerListener).toHaveBeenCalledTimes(1);

    dom.fakeDocument.removeEventListener('keydown', lowerListener);
  });

  it('ignores Modal Escape with keyCode 229 and respects defaultPrevented', () => {
    const onClose = vi.fn();
    act(() => {
      mounted.push(
        create(
          <Modal open onClose={onClose} title="Edit Provider">
            <input aria-label="provider-name" />
          </Modal>
        )
      );
    });

    const keyCode229Event = createKeyEvent({ key: 'Escape', keyCode: 229 });
    act(() => {
      dom.dispatchKeyDown(keyCode229Event);
    });
    expect(onClose).not.toHaveBeenCalled();
    expect(keyCode229Event.defaultPrevented).toBe(false);

    const preventedEvent = createKeyEvent({ key: 'Escape', defaultPrevented: true });
    act(() => {
      dom.dispatchKeyDown(preventedEvent);
    });
    expect(onClose).not.toHaveBeenCalled();
  });

  it('closes only the topmost overlay on normal Escape and respects closeDisabled', () => {
    vi.useFakeTimers();
    const onDrawerClose = vi.fn();
    const onLowerModalClose = vi.fn();
    const onTopModalClose = vi.fn();

    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <>
          <Drawer open onClose={onDrawerClose} title="Drawer">
            <div>Drawer body</div>
          </Drawer>
          <Modal open onClose={onLowerModalClose} title="Lower Modal">
            <div>Lower body</div>
          </Modal>
          <Modal open onClose={onTopModalClose} title="Top Modal" closeDisabled>
            <div>Top body</div>
          </Modal>
        </>
      );
      mounted.push(renderer);
    });

    act(() => {
      dom.dispatchKeyDown(createKeyEvent({ key: 'Escape' }));
    });
    expect(onTopModalClose).not.toHaveBeenCalled();
    expect(onLowerModalClose).not.toHaveBeenCalled();
    expect(onDrawerClose).not.toHaveBeenCalled();

    act(() => {
      renderer.update(
        <>
          <Drawer open onClose={onDrawerClose} title="Drawer">
            <div>Drawer body</div>
          </Drawer>
          <Modal open onClose={onLowerModalClose} title="Lower Modal">
            <div>Lower body</div>
          </Modal>
          <Modal open onClose={onTopModalClose} title="Top Modal">
            <div>Top body</div>
          </Modal>
        </>
      );
    });

    act(() => {
      dom.dispatchKeyDown(createKeyEvent({ key: 'Escape' }));
      vi.advanceTimersByTime(400);
    });
    expect(onTopModalClose).toHaveBeenCalledTimes(1);
    expect(onLowerModalClose).not.toHaveBeenCalled();
    expect(onDrawerClose).not.toHaveBeenCalled();
  });

  it('ignores Drawer Escape during IME composition and closes on normal Escape', async () => {
    vi.useFakeTimers();
    const onClose = vi.fn();
    act(() => {
      mounted.push(
        create(
          <Drawer open onClose={onClose} title="Inspector">
            <input aria-label="drawer-input" />
          </Drawer>
        )
      );
    });

    const composingEvent = createKeyEvent({ key: 'Escape', isComposing: true });
    act(() => {
      dom.dispatchKeyDown(composingEvent);
    });
    expect(onClose).not.toHaveBeenCalled();
    expect(composingEvent.defaultPrevented).toBe(false);

    const normalEvent = createKeyEvent({ key: 'Escape' });
    await act(async () => {
      dom.dispatchKeyDown(normalEvent);
      await vi.runAllTimersAsync();
    });
    expect(normalEvent.defaultPrevented).toBe(true);
    expect(normalEvent.stopImmediatePropagation).toHaveBeenCalledTimes(1);
  });

  it('ignores AutocompleteInput Enter and Escape while composing, then handles normal selection', () => {
    const onChange = vi.fn();
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <AutocompleteInput
          id="model-input"
          label="Model"
          value=""
          onChange={onChange}
          options={['gpt-4o', 'claude-3']}
        />
      );
      mounted.push(renderer);
    });

    const input = renderer.root.findByType('input');
    act(() => {
      input.props.onFocus();
    });

    const preventDefault = vi.fn();
    act(() => {
      input.props.onKeyDown({ key: 'ArrowDown', preventDefault });
      input.props.onKeyDown({ key: 'Enter', isComposing: true, preventDefault });
    });
    expect(onChange).not.toHaveBeenCalled();

    act(() => {
      input.props.onKeyDown({ key: 'Escape', keyCode: 229, preventDefault });
    });
    expect(JSON.stringify(renderer.toJSON())).toContain('gpt-4o');

    act(() => {
      input.props.onKeyDown({ key: 'Enter', preventDefault });
    });
    expect(onChange).toHaveBeenCalledWith('gpt-4o');
  });
});
