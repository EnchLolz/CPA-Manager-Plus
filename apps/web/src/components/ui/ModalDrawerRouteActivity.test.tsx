import type * as ReactDomModule from 'react-dom';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
  }),
}));

vi.mock('react-dom', async () => {
  const actual = await vi.importActual<typeof ReactDomModule>('react-dom');
  return {
    ...actual,
    createPortal: (children: unknown) => children,
  };
});

vi.mock('./Drawer.module.scss', () => ({
  default: {
    overlay: 'overlay',
    overlayClosing: 'overlayClosing',
    overlayEntering: 'overlayEntering',
    panel: 'panel',
    panelClosing: 'panelClosing',
    panelEntering: 'panelEntering',
    header: 'header',
    title: 'title',
    closeButton: 'closeButton',
    body: 'body',
    footer: 'footer',
  },
}));

vi.mock('./DropdownMenu.module.scss', () => ({
  default: {
    trigger: 'trigger',
    triggerOpen: 'triggerOpen',
    menu: 'menu',
    divider: 'divider',
    item: 'item',
    itemDanger: 'itemDanger',
    itemActive: 'itemActive',
    itemIcon: 'itemIcon',
  },
}));

vi.mock('./MultiSelect.module.scss', () => ({
  default: {
    wrap: 'wrap',
    wrapFullWidth: 'wrapFullWidth',
    control: 'control',
    controlSm: 'controlSm',
    controlOpen: 'controlOpen',
    controlDisabled: 'controlDisabled',
    trigger: 'trigger',
    triggerSm: 'triggerSm',
    triggerActive: 'triggerActive',
    triggerText: 'triggerText',
    triggerMeta: 'triggerMeta',
    countBadge: 'countBadge',
    triggerIcon: 'triggerIcon',
    clearBtn: 'clearBtn',
    dropdown: 'dropdown',
    option: 'option',
    optionActive: 'optionActive',
    optionHighlighted: 'optionHighlighted',
    checkbox: 'checkbox',
    checkboxChecked: 'checkboxChecked',
    optionLabel: 'optionLabel',
    divider: 'divider',
  },
}));

vi.mock('@/features/monitoring/components/FailureDetailsTooltip.module.scss', () => ({
  default: {
    trigger: 'trigger',
    tooltip: 'tooltip',
    tooltipAbove: 'tooltipAbove',
    tooltipBelow: 'tooltipBelow',
    tooltipOpen: 'tooltipOpen',
    copyButton: 'copyButton',
    status: 'status',
    body: 'body',
  },
}));

vi.mock('./icons', () => ({
  IconX: () => null,
  IconCheck: () => null,
  IconChevronDown: () => null,
  IconCopy: () => null,
}));

import { RouteActivityContext } from '@/router/routeActivity';
import { FailureDetailsTooltip } from '@/features/monitoring/components/FailureDetailsTooltip';
import { Drawer } from './Drawer';
import { DropdownMenu } from './DropdownMenu';
import { Modal } from './Modal';
import { MultiSelect } from './MultiSelect';
import { hasOpenDrawer, hasOpenModal } from './overlayEscapeStack';

Reflect.set(globalThis, 'IS_REACT_ACT_ENVIRONMENT', true);

const createClassList = () => {
  const classes = new Set<string>();
  return {
    add: (name: string) => classes.add(name),
    remove: (name: string) => classes.delete(name),
    contains: (name: string) => classes.has(name),
  };
};

const installMinimalDom = () => {
  const previousHTMLElement = Object.getOwnPropertyDescriptor(globalThis, 'HTMLElement');
  const previousDocument = Object.getOwnPropertyDescriptor(globalThis, 'document');
  const previousWindow = Object.getOwnPropertyDescriptor(globalThis, 'window');

  const bodyStyle = {
    position: '',
    top: '',
    left: '',
    right: '',
    width: '',
    overflow: '',
  };
  const htmlStyle = { overflow: '' };
  const bodyClassList = createClassList();
  const htmlClassList = createClassList();
  const docListeners = new Map<string, Set<EventListenerOrEventListenerObject>>();
  const winListeners = new Map<string, Set<EventListenerOrEventListenerObject>>();

  class HTMLElementMock {
    focus = vi.fn();
    hasAttribute() {
      return false;
    }
    get tabIndex() {
      return 0;
    }
    querySelectorAll(): unknown[] {
      return [];
    }
    contains(): boolean {
      return false;
    }
    getBoundingClientRect() {
      return {
        top: 100,
        bottom: 132,
        left: 100,
        right: 260,
        width: 160,
        height: 32,
      };
    }
  }

  const documentMock = {
    body: { style: bodyStyle, classList: bodyClassList },
    documentElement: { style: htmlStyle, classList: htmlClassList, scrollTop: 0 },
    activeElement: null as unknown,
    querySelector: vi.fn(() => null),
    getElementById: vi.fn(() => null),
    addEventListener: (type: string, listener: EventListenerOrEventListenerObject) => {
      const set = docListeners.get(type) ?? new Set();
      set.add(listener);
      docListeners.set(type, set);
    },
    removeEventListener: (type: string, listener: EventListenerOrEventListenerObject) => {
      docListeners.get(type)?.delete(listener);
    },
    dispatchEvent: vi.fn(() => true),
  };

  const windowMock = {
    innerWidth: 1280,
    innerHeight: 800,
    scrollY: 0,
    pageYOffset: 0,
    scrollTo: vi.fn(),
    setTimeout: globalThis.setTimeout.bind(globalThis),
    clearTimeout: globalThis.clearTimeout.bind(globalThis),
    requestAnimationFrame: vi.fn(() => 1),
    cancelAnimationFrame: vi.fn(),
    addEventListener: (type: string, listener: EventListenerOrEventListenerObject) => {
      const set = winListeners.get(type) ?? new Set();
      set.add(listener);
      winListeners.set(type, set);
    },
    removeEventListener: (type: string, listener: EventListenerOrEventListenerObject) => {
      winListeners.get(type)?.delete(listener);
    },
  };

  Object.defineProperty(globalThis, 'HTMLElement', {
    configurable: true,
    writable: true,
    value: HTMLElementMock,
  });
  Object.defineProperty(globalThis, 'document', {
    configurable: true,
    writable: true,
    value: documentMock,
  });
  Object.defineProperty(globalThis, 'window', {
    configurable: true,
    writable: true,
    value: windowMock,
  });

  return {
    bodyStyle,
    htmlStyle,
    bodyClassList,
    htmlClassList,
    createElementMock: () => new HTMLElementMock(),
    restore: () => {
      if (previousHTMLElement) {
        Object.defineProperty(globalThis, 'HTMLElement', previousHTMLElement);
      } else {
        Reflect.deleteProperty(globalThis, 'HTMLElement');
      }
      if (previousDocument) {
        Object.defineProperty(globalThis, 'document', previousDocument);
      } else {
        Reflect.deleteProperty(globalThis, 'document');
      }
      if (previousWindow) {
        Object.defineProperty(globalThis, 'window', previousWindow);
      } else {
        Reflect.deleteProperty(globalThis, 'window');
      }
    },
  };
};

describe('RouteActivityContext portal teardown', () => {
  let renderer: ReactTestRenderer | undefined;
  let domEnv: ReturnType<typeof installMinimalDom> | undefined;

  beforeEach(() => {
    vi.useFakeTimers();
    domEnv = installMinimalDom();
  });

  afterEach(async () => {
    if (renderer) {
      await act(async () => {
        renderer?.unmount();
      });
      renderer = undefined;
    }
    domEnv?.restore();
    domEnv = undefined;
    vi.useRealTimers();
  });

  it('immediately unmounts Modal portal and releases scroll lock when route becomes inactive', async () => {
    const onClose = vi.fn();

    await act(async () => {
      renderer = create(
        <RouteActivityContext.Provider value={true}>
          <Modal open title="Details" onClose={onClose}>
            <p>Modal content</p>
          </Modal>
        </RouteActivityContext.Provider>
      );
      await Promise.resolve();
    });

    expect(renderer!.root.findAllByProps({ role: 'dialog' })).toHaveLength(1);
    expect(domEnv!.bodyStyle.overflow).toBe('hidden');
    expect(domEnv!.htmlStyle.overflow).toBe('hidden');
    expect(domEnv!.bodyClassList.contains('modal-open')).toBe(true);
    expect(hasOpenModal()).toBe(true);

    // Parking the hot route immediately tears down the portal and scroll lock without waiting for 350ms animation timers.
    await act(async () => {
      renderer!.update(
        <RouteActivityContext.Provider value={false}>
          <Modal open title="Details" onClose={onClose}>
            <p>Modal content</p>
          </Modal>
        </RouteActivityContext.Provider>
      );
    });

    expect(renderer!.root.findAllByProps({ role: 'dialog' })).toHaveLength(0);
    expect(domEnv!.bodyStyle.overflow).toBe('');
    expect(domEnv!.htmlStyle.overflow).toBe('');
    expect(domEnv!.bodyClassList.contains('modal-open')).toBe(false);
    expect(hasOpenModal()).toBe(false);

    await act(async () => {
      vi.advanceTimersByTime(500);
    });
    expect(onClose).not.toHaveBeenCalled();
    expect(renderer!.root.findAllByProps({ role: 'dialog' })).toHaveLength(0);
  });

  it('cancels an in-progress Modal close timer when the route is parked before animation finishes', async () => {
    const onClose = vi.fn();

    await act(async () => {
      renderer = create(
        <RouteActivityContext.Provider value={true}>
          <Modal open title="Details" onClose={onClose}>
            <p>Modal content</p>
          </Modal>
        </RouteActivityContext.Provider>
      );
      await Promise.resolve();
    });

    // Start a user-initiated close (begins the 350ms closing animation).
    await act(async () => {
      renderer!.root.findByProps({ className: 'modal-close-floating' }).props.onClick();
    });
    expect(renderer!.root.findAllByProps({ role: 'dialog' })).toHaveLength(1);

    // Park the route before the 350ms timer fires.
    await act(async () => {
      renderer!.update(
        <RouteActivityContext.Provider value={false}>
          <Modal open title="Details" onClose={onClose}>
            <p>Modal content</p>
          </Modal>
        </RouteActivityContext.Provider>
      );
    });
    expect(renderer!.root.findAllByProps({ role: 'dialog' })).toHaveLength(0);
    expect(hasOpenModal()).toBe(false);
    expect(domEnv!.bodyStyle.overflow).toBe('');

    await act(async () => {
      vi.advanceTimersByTime(500);
    });
    expect(onClose).not.toHaveBeenCalled();
  });

  it('immediately unmounts Drawer portal and releases scroll lock when route becomes inactive', async () => {
    const onClose = vi.fn();

    await act(async () => {
      renderer = create(
        <RouteActivityContext.Provider value={true}>
          <Drawer open title="Inspector" onClose={onClose}>
            <p>Drawer content</p>
          </Drawer>
        </RouteActivityContext.Provider>
      );
      await Promise.resolve();
    });

    expect(renderer!.root.findAllByProps({ role: 'dialog' })).toHaveLength(1);
    expect(domEnv!.bodyStyle.overflow).toBe('hidden');
    expect(domEnv!.htmlStyle.overflow).toBe('hidden');
    expect(hasOpenDrawer()).toBe(true);

    // Parking the hot route immediately unmounts the drawer and releases scroll lock without waiting for 280ms timers.
    await act(async () => {
      renderer!.update(
        <RouteActivityContext.Provider value={false}>
          <Drawer open title="Inspector" onClose={onClose}>
            <p>Drawer content</p>
          </Drawer>
        </RouteActivityContext.Provider>
      );
    });

    expect(renderer!.root.findAllByProps({ role: 'dialog' })).toHaveLength(0);
    expect(domEnv!.bodyStyle.overflow).toBe('');
    expect(domEnv!.htmlStyle.overflow).toBe('');
    expect(hasOpenDrawer()).toBe(false);

    await act(async () => {
      vi.advanceTimersByTime(400);
    });
    expect(onClose).not.toHaveBeenCalled();
    expect(renderer!.root.findAllByProps({ role: 'dialog' })).toHaveLength(0);
  });

  it('closes open DropdownMenu, MultiSelect, and FailureDetailsTooltip portals when route becomes inactive', async () => {
    const createNodeMock = () => domEnv!.createElementMock();
    const renderPortals = (active: boolean) => (
      <RouteActivityContext.Provider value={active}>
        <DropdownMenu
          ariaLabel="Actions"
          triggerLabel="Menu"
          items={[{ key: 'edit', label: 'Edit', onClick: vi.fn() }]}
        />
        <MultiSelect
          ariaLabel="Providers"
          allLabel="All"
          values={[]}
          options={[{ value: 'openai', label: 'OpenAI' }]}
          onChange={vi.fn()}
        />
        <FailureDetailsTooltip
          ariaLabel="Failure details"
          detailLines={['502 Bad Gateway']}
          copyText="502 Bad Gateway"
          copyLabel="Copy"
          onCopy={vi.fn()}
        >
          <span>Error</span>
        </FailureDetailsTooltip>
      </RouteActivityContext.Provider>
    );

    await act(async () => {
      renderer = create(renderPortals(true), { createNodeMock });
    });

    // Open all three portal popovers/tooltips while active.
    await act(async () => {
      renderer!.root.findByProps({ 'aria-haspopup': 'menu' }).props.onClick();
      renderer!.root.findByProps({ role: 'combobox' }).props.onClick();
      renderer!.root.findByProps({ 'aria-label': 'Failure details' }).props.onClick();
    });

    expect(renderer!.root.findAllByProps({ role: 'menu' })).toHaveLength(1);
    expect(renderer!.root.findAllByProps({ role: 'listbox' })).toHaveLength(1);
    expect(renderer!.root.findAllByProps({ role: 'tooltip' })).toHaveLength(1);

    // Parking the route immediately unmounts every popover/tooltip portal.
    await act(async () => {
      renderer!.update(renderPortals(false));
    });

    expect(renderer!.root.findAllByProps({ role: 'menu' })).toHaveLength(0);
    expect(renderer!.root.findAllByProps({ role: 'listbox' })).toHaveLength(0);
    expect(renderer!.root.findAllByProps({ role: 'tooltip' })).toHaveLength(0);

    // Returning to the route keeps transient popovers/tooltips closed.
    await act(async () => {
      renderer!.update(renderPortals(true));
    });

    expect(renderer!.root.findAllByProps({ role: 'menu' })).toHaveLength(0);
    expect(renderer!.root.findAllByProps({ role: 'listbox' })).toHaveLength(0);
    expect(renderer!.root.findAllByProps({ role: 'tooltip' })).toHaveLength(0);
  });
});
