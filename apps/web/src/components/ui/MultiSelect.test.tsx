import { useState } from 'react';
import type * as ReactDomModule from 'react-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import TestRenderer, { act } from 'react-test-renderer';
import { MultiSelect, type MultiSelectProps } from './MultiSelect';

vi.mock('react-dom', async () => {
  const actual = await vi.importActual<typeof ReactDomModule>('react-dom');
  return {
    ...actual,
    createPortal: (children: unknown) => children,
  };
});

const OPTIONS = [
  { value: 'pro', label: 'Pro' },
  { value: 'plus', label: 'Plus' },
  { value: 'free', label: 'Free' },
];

const createKeyEvent = (key: string) => ({
  key,
  preventDefault: vi.fn(),
  stopPropagation: vi.fn(),
});

const createMouseEvent = () => ({
  preventDefault: vi.fn(),
  stopPropagation: vi.fn(),
});

const installDomStub = () => {
  const previousDocument = Object.getOwnPropertyDescriptor(globalThis, 'document');
  const previousWindow = Object.getOwnPropertyDescriptor(globalThis, 'window');

  const docListeners = new Map<string, Set<EventListener>>();
  const docCaptureListeners = new Map<string, Set<EventListener>>();
  const winListeners = new Map<string, Set<EventListener>>();

  const documentStub = {
    body: {},
    activeElement: null as unknown,
    getElementById: vi.fn(() => null),
    addEventListener: (
      type: string,
      listener: EventListener,
      options?: boolean | AddEventListenerOptions
    ) => {
      const capture = typeof options === 'boolean' ? options : Boolean(options?.capture);
      const map = capture ? docCaptureListeners : docListeners;
      const set = map.get(type) ?? new Set();
      set.add(listener);
      map.set(type, set);
    },
    removeEventListener: (
      type: string,
      listener: EventListener,
      options?: boolean | EventListenerOptions
    ) => {
      const capture = typeof options === 'boolean' ? options : Boolean(options?.capture);
      const map = capture ? docCaptureListeners : docListeners;
      map.get(type)?.delete(listener);
    },
    dispatchEvent: (event: Event) => {
      docCaptureListeners.get(event.type)?.forEach((listener) => listener(event));
      docListeners.get(event.type)?.forEach((listener) => listener(event));
      return true;
    },
  };

  const windowStub = {
    innerWidth: 1280,
    innerHeight: 800,
    addEventListener: (type: string, listener: EventListener) => {
      const set = winListeners.get(type) ?? new Set();
      set.add(listener);
      winListeners.set(type, set);
    },
    removeEventListener: (type: string, listener: EventListener) => {
      winListeners.get(type)?.delete(listener);
    },
  };

  Object.defineProperty(globalThis, 'document', {
    configurable: true,
    value: documentStub,
  });
  Object.defineProperty(globalThis, 'window', {
    configurable: true,
    value: windowStub,
  });

  const cleanup = () => {
    if (previousDocument) Object.defineProperty(globalThis, 'document', previousDocument);
    else Reflect.deleteProperty(globalThis, 'document');
    if (previousWindow) Object.defineProperty(globalThis, 'window', previousWindow);
    else Reflect.deleteProperty(globalThis, 'window');
  };

  return { documentStub, cleanup };
};

function ControlledMultiSelect(
  props: Omit<MultiSelectProps, 'values' | 'onChange'> & {
    initialValues?: string[];
    onValuesChange?: (values: string[]) => void;
  }
) {
  const { initialValues = [], onValuesChange, ...rest } = props;
  const [values, setValues] = useState<string[]>(initialValues);
  return (
    <MultiSelect
      {...rest}
      values={values}
      onChange={(next) => {
        setValues(next);
        onValuesChange?.(next);
      }}
    />
  );
}

let cleanupDom: (() => void) | null = null;

afterEach(() => {
  cleanupDom?.();
  cleanupDom = null;
});

describe('MultiSelect', () => {
  it('renders combobox ARIA semantics, allLabel when empty, and non-focusable listbox options', () => {
    const onChange = vi.fn();
    let renderer!: TestRenderer.ReactTestRenderer;

    act(() => {
      renderer = TestRenderer.create(
        <MultiSelect
          id="plan-ms"
          values={[]}
          options={OPTIONS}
          onChange={onChange}
          allLabel="All plans"
          clearLabel="Reset to all plans"
          ariaLabel="Plan filter"
        />
      );
    });

    const trigger = renderer.root.findByProps({
      role: 'combobox',
      'aria-label': 'Plan filter',
    });
    expect(trigger.props.title).toBe('All plans');
    expect(trigger.props['aria-haspopup']).toBe('listbox');
    expect(trigger.props['aria-expanded']).toBe(false);
    expect(trigger.props['aria-controls']).toBeUndefined();
    expect(trigger.props['aria-activedescendant']).toBeUndefined();

    act(() => {
      trigger.props.onClick();
    });

    expect(trigger.props['aria-expanded']).toBe(true);
    expect(trigger.props['aria-controls']).toBe('plan-ms-listbox');
    expect(trigger.props['aria-activedescendant']).toBe('plan-ms-option-0');

    const options = renderer.root.findAllByProps({ role: 'option' });
    expect(options).toHaveLength(4);
    expect(options[0].props['aria-selected']).toBe(true);
    options.forEach((opt) => {
      expect(opt.type).toBe('div');
      expect(opt.props.tabIndex).toBeUndefined();
    });

    const mouseDownEvent = createMouseEvent();
    act(() => {
      options[1].props.onMouseDown(mouseDownEvent);
      options[1].props.onClick();
    });
    expect(mouseDownEvent.preventDefault).toHaveBeenCalledTimes(1);
    expect(onChange).toHaveBeenLastCalledWith(['pro']);
  });

  it('keeps focus on combobox trigger after mouse portal option selection for continued keyboard navigation, Tab exit, Escape, and clear', () => {
    const { documentStub, cleanup } = installDomStub();
    cleanupDom = cleanup;
    const onValuesChange = vi.fn();

    const triggerNode = {
      focus: vi.fn(() => {
        documentStub.activeElement = triggerNode;
      }),
    };
    const wrapNode = {
      getBoundingClientRect: () => ({
        left: 20,
        top: 60,
        bottom: 92,
        width: 180,
        height: 32,
        right: 200,
      }),
      contains: (node: unknown) => node === triggerNode || node === wrapNode,
    };
    const dropdownNode = {
      contains: (node: unknown) => node === dropdownNode,
    };

    let renderer!: TestRenderer.ReactTestRenderer;
    act(() => {
      renderer = TestRenderer.create(
        <ControlledMultiSelect
          id="plan-kb"
          initialValues={['pro']}
          options={OPTIONS}
          onValuesChange={onValuesChange}
          allLabel="All plans"
          clearLabel="Reset to all plans"
          ariaLabel="Plan filter"
        />,
        {
          createNodeMock: (element) => {
            const props = element.props as { id?: string; role?: string } | undefined;
            if (element.type === 'button' && props?.id === 'plan-kb') return triggerNode;
            if (element.type === 'div' && props?.role === 'listbox') return dropdownNode;
            if (element.type === 'div' && !props?.role) return wrapNode;
            return {};
          },
        }
      );
    });

    const getTrigger = () =>
      renderer.root.findByProps({ role: 'combobox', 'aria-label': 'Plan filter' });

    // Open dropdown by mouse click -> trigger gains focus
    act(() => {
      getTrigger().props.onClick();
    });
    expect(getTrigger().props['aria-expanded']).toBe(true);
    expect(documentStub.activeElement).toBe(triggerNode);

    // Mouse-select 'plus' (option index 2): prevents mousedown focus steal, updates highlight, keeps focus on trigger & stays open
    const options = renderer.root.findAllByProps({ role: 'option' });
    const mouseDownEvent = createMouseEvent();
    act(() => {
      options[2].props.onMouseDown(mouseDownEvent);
      options[2].props.onClick();
    });
    expect(mouseDownEvent.preventDefault).toHaveBeenCalledTimes(1);
    expect(onValuesChange).toHaveBeenLastCalledWith(['pro', 'plus']);
    expect(documentStub.activeElement).toBe(triggerNode);
    expect(getTrigger().props['aria-expanded']).toBe(true);
    expect(getTrigger().props['aria-activedescendant']).toBe('plan-kb-option-2');

    // Continue with keyboard ArrowDown from clicked item -> highlights 'free' (index 3), Space toggles it on without closing
    act(() => {
      getTrigger().props.onKeyDown(createKeyEvent('ArrowDown'));
    });
    expect(getTrigger().props['aria-activedescendant']).toBe('plan-kb-option-3');
    act(() => {
      getTrigger().props.onKeyDown(createKeyEvent(' '));
    });
    expect(onValuesChange).toHaveBeenLastCalledWith(['pro', 'plus', 'free']);
    expect(getTrigger().props['aria-expanded']).toBe(true);

    // Home jumps to "All plans" (index 0), End jumps to last option (index 3)
    act(() => {
      getTrigger().props.onKeyDown(createKeyEvent('Home'));
    });
    expect(getTrigger().props['aria-activedescendant']).toBe('plan-kb-option-0');
    act(() => {
      getTrigger().props.onKeyDown(createKeyEvent('End'));
    });
    expect(getTrigger().props['aria-activedescendant']).toBe('plan-kb-option-3');

    // Tab closes dropdown without calling preventDefault so native focus moves cleanly
    const tabEvent = createKeyEvent('Tab');
    act(() => {
      getTrigger().props.onKeyDown(tabEvent);
    });
    expect(tabEvent.preventDefault).not.toHaveBeenCalled();
    expect(getTrigger().props['aria-expanded']).toBe(false);

    // Reopen with ArrowUp (starts at last option), then capture-phase document Escape closes and restores focus
    act(() => {
      getTrigger().props.onKeyDown(createKeyEvent('ArrowUp'));
    });
    expect(getTrigger().props['aria-expanded']).toBe(true);
    expect(getTrigger().props['aria-activedescendant']).toBe('plan-kb-option-3');

    documentStub.activeElement = null;
    const escEvent = Object.assign(new Event('keydown'), {
      key: 'Escape',
      preventDefault: vi.fn(),
      stopPropagation: vi.fn(),
    });
    act(() => {
      documentStub.dispatchEvent(escEvent);
    });
    expect(escEvent.preventDefault).toHaveBeenCalledTimes(1);
    expect(escEvent.stopPropagation).toHaveBeenCalledTimes(1);
    expect(getTrigger().props['aria-expanded']).toBe(false);
    expect(documentStub.activeElement).toBe(triggerNode);

    // Inline clear clears selection, closes dropdown if open, and restores focus to trigger when clear button unmounts
    act(() => {
      getTrigger().props.onClick();
    });
    documentStub.activeElement = null;
    const clearBtn = renderer.root.findByProps({ 'aria-label': 'Reset to all plans' });
    act(() => {
      clearBtn.props.onClick(createMouseEvent());
    });
    expect(onValuesChange).toHaveBeenLastCalledWith([]);
    expect(getTrigger().props['aria-expanded']).toBe(false);
    expect(documentStub.activeElement).toBe(triggerNode);
  });

  it('does not reopen a previously opened dropdown after disabled toggles true then false', () => {
    const onChange = vi.fn();
    let renderer!: TestRenderer.ReactTestRenderer;

    act(() => {
      renderer = TestRenderer.create(
        <MultiSelect
          id="plan-disabled"
          values={['pro']}
          options={OPTIONS}
          onChange={onChange}
          allLabel="All plans"
          ariaLabel="Plan filter"
          disabled={false}
        />
      );
    });

    const getTrigger = () =>
      renderer.root.findByProps({ role: 'combobox', 'aria-label': 'Plan filter' });

    act(() => {
      getTrigger().props.onClick();
    });
    expect(getTrigger().props['aria-expanded']).toBe(true);

    act(() => {
      renderer.update(
        <MultiSelect
          id="plan-disabled"
          values={['pro']}
          options={OPTIONS}
          onChange={onChange}
          allLabel="All plans"
          ariaLabel="Plan filter"
          disabled={true}
        />
      );
    });
    expect(getTrigger().props['aria-expanded']).toBe(false);

    act(() => {
      renderer.update(
        <MultiSelect
          id="plan-disabled"
          values={['pro']}
          options={OPTIONS}
          onChange={onChange}
          allLabel="All plans"
          ariaLabel="Plan filter"
          disabled={false}
        />
      );
    });
    expect(getTrigger().props['aria-expanded']).toBe(false);
    expect(renderer.root.findAllByProps({ role: 'listbox' })).toHaveLength(0);
  });

  it('closes when focus moves outside or another select opens', () => {
    const { documentStub, cleanup } = installDomStub();
    cleanupDom = cleanup;

    const triggerNode = { focus: vi.fn() };
    const wrapNode = {
      getBoundingClientRect: () => ({ left: 0, top: 0, bottom: 32, width: 160, height: 32, right: 160 }),
      contains: (node: unknown) => node === triggerNode || node === wrapNode,
    };
    const dropdownNode = {
      contains: (node: unknown) => node === dropdownNode,
    };

    let renderer!: TestRenderer.ReactTestRenderer;
    act(() => {
      renderer = TestRenderer.create(
        <MultiSelect
          id="plan-outside"
          values={[]}
          options={OPTIONS}
          onChange={vi.fn()}
          allLabel="All plans"
          ariaLabel="Plan filter"
        />,
        {
          createNodeMock: (element) => {
            const props = element.props as { id?: string; role?: string } | undefined;
            if (element.type === 'button' && props?.id === 'plan-outside') return triggerNode;
            if (element.type === 'div' && props?.role === 'listbox') return dropdownNode;
            if (element.type === 'div' && !props?.role) return wrapNode;
            return {};
          },
        }
      );
    });

    const getTrigger = () =>
      renderer.root.findByProps({ role: 'combobox', 'aria-label': 'Plan filter' });

    act(() => {
      getTrigger().props.onClick();
    });
    expect(getTrigger().props['aria-expanded']).toBe(true);

    // Peer select open event closes this dropdown
    act(() => {
      documentStub.dispatchEvent(new CustomEvent('cpamp-select-open', { detail: 'other-select' }));
    });
    expect(getTrigger().props['aria-expanded']).toBe(false);

    // Reopen and move focus outside -> focusin closes dropdown
    act(() => {
      getTrigger().props.onClick();
    });
    expect(getTrigger().props['aria-expanded']).toBe(true);
    const outsideTarget = {};
    const focusInEvent = new Event('focusin');
    Object.defineProperty(focusInEvent, 'target', { value: outsideTarget });
    act(() => {
      documentStub.dispatchEvent(focusInEvent);
    });
    expect(getTrigger().props['aria-expanded']).toBe(false);
  });

  it('only scrolls highlighted options into view on keyboard navigation, not pointer hover', () => {
    const { documentStub, cleanup } = installDomStub();
    cleanupDom = cleanup;

    const scrollIntoView = vi.fn();
    Object.defineProperty(documentStub, 'getElementById', {
      configurable: true,
      value: vi.fn(() => ({ scrollIntoView })),
    });

    const triggerNode = { focus: vi.fn() };
    const wrapNode = {
      getBoundingClientRect: () => ({ left: 0, top: 0, bottom: 32, width: 160, height: 32, right: 160 }),
      contains: (node: unknown) => node === triggerNode || node === wrapNode,
    };

    let renderer!: TestRenderer.ReactTestRenderer;
    act(() => {
      renderer = TestRenderer.create(
        <MultiSelect
          id="plan-hover"
          values={[]}
          options={OPTIONS}
          onChange={vi.fn()}
          allLabel="All plans"
          ariaLabel="Plan filter"
        />,
        {
          createNodeMock: (element) => {
            const props = element.props as { id?: string; role?: string } | undefined;
            if (element.type === 'button' && props?.id === 'plan-hover') return triggerNode;
            if (element.type === 'div' && !props?.role) return wrapNode;
            return {};
          },
        }
      );
    });

    const getTrigger = () =>
      renderer.root.findByProps({ role: 'combobox', 'aria-label': 'Plan filter' });

    act(() => {
      getTrigger().props.onClick();
    });
    const optionNodes = renderer.root.findAllByProps({ role: 'option' });
    act(() => {
      optionNodes[2].props.onMouseEnter();
    });
    expect(scrollIntoView).not.toHaveBeenCalled();

    act(() => {
      getTrigger().props.onKeyDown({
        key: 'ArrowDown',
        preventDefault: vi.fn(),
        stopPropagation: vi.fn(),
      });
    });
    expect(scrollIntoView).toHaveBeenCalledTimes(1);
  });
});
