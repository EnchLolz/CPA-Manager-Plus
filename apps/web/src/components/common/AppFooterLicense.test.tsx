import type * as ReactDom from 'react-dom';
import type { ReactElement } from 'react';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import licenseNotices from 'virtual:license-notices';
import { OVERLAY_FOCUSABLE_SELECTOR } from '@/components/ui/overlayEscapeStack';

vi.mock('react-dom', async () => {
  const actual = await vi.importActual<typeof ReactDom>('react-dom');
  return {
    ...actual,
    createPortal: (children: unknown) => children,
  };
});

import { AppFooter } from './AppFooter';
Reflect.set(globalThis, 'IS_REACT_ACT_ENVIRONMENT', true);

interface FocusableMockNode {
  tagName: string;
  tabIndex: number;
  isConnected?: boolean;
  hasAttribute: (name: string) => boolean;
  focus: () => void;
  querySelectorAll: (selector: string) => FocusableMockNode[];
  contains: (node: unknown) => boolean;
}

const matchesOverlaySelector = (node: FocusableMockNode, selector: string): boolean =>
  selector
    .split(',')
    .map((part) => part.trim())
    .some((part) => {
      if (part === 'details > summary:first-of-type') return node.tagName === 'SUMMARY';
      if (part === 'button:not([disabled])') return node.tagName === 'BUTTON';
      if (part === 'a[href]') return node.tagName === 'A' && node.hasAttribute('href');
      return false;
    });

describe('AppFooter offline license notices', () => {
  let renderer: ReactTestRenderer | undefined;
  let restoreDocument: (() => void) | undefined;
  let keydownHandler: ((event: KeyboardEvent) => void) | undefined;
  let langChangeListeners: Array<() => void> = [];
  let documentElementStub: {
    lang: string;
    style: Record<string, string>;
    classList: { add: () => void; remove: () => void };
    scrollTop: number;
  };
  let documentStub: {
    activeElement: unknown;
    body: { style: Record<string, string>; classList: { add: () => void; remove: () => void } };
    documentElement: typeof documentElementStub;
    querySelector: () => null;
    addEventListener: (type: string, handler: (event: KeyboardEvent) => void) => void;
    removeEventListener: (type: string) => void;
  };

  beforeEach(() => {
    const previousDocument = Object.getOwnPropertyDescriptor(globalThis, 'document');
    const body = { style: {}, classList: { add: () => {}, remove: () => {} } };
    langChangeListeners = [];
    documentElementStub = {
      lang: 'en',
      style: {},
      classList: { add: () => {}, remove: () => {} },
      scrollTop: 0,
    };
    documentStub = {
      activeElement: null,
      body,
      documentElement: documentElementStub,
      querySelector: () => null,
      addEventListener: (type: string, handler: (event: KeyboardEvent) => void) => {
        if (type === 'keydown') keydownHandler = handler;
      },
      removeEventListener: (type: string) => {
        if (type === 'keydown') keydownHandler = undefined;
      },
    };
    Object.defineProperty(globalThis, 'document', {
      configurable: true,
      value: documentStub,
    });
    // The real overlay stack (focus trap + scroll lock) is exercised here, and
    // it checks `instanceof HTMLElement`; the node test environment has none.
    vi.stubGlobal(
      'HTMLElement',
      class HTMLElementMock {}
    );
    vi.stubGlobal(
      'MutationObserver',
      class {
        private callback: () => void;
        constructor(callback: () => void) {
          this.callback = callback;
        }
        observe() {
          langChangeListeners.push(this.callback);
        }
        disconnect() {
          langChangeListeners = langChangeListeners.filter((item) => item !== this.callback);
        }
      }
    );
    restoreDocument = () => {
      if (previousDocument) {
        Object.defineProperty(globalThis, 'document', previousDocument);
      } else {
        Reflect.deleteProperty(globalThis, 'document');
      }
    };
    keydownHandler = undefined;
  });

  afterEach(() => {
    act(() => renderer?.unmount());
    renderer = undefined;
    restoreDocument?.();
    restoreDocument = undefined;
    vi.unstubAllGlobals();
  });

  const openDialog = async () => {
    const trigger = renderer!.root.findByProps({ 'data-testid': 'license-notices-trigger' });
    await act(async () => {
      trigger.props.onClick();
    });
    await act(async () => {
      await vi.dynamicImportSettled();
    });
    return trigger;
  };

  it('opens a lazy read-only modal with CPAMP MIT license and real bundled notices offline', async () => {
    const fetchSpy = vi.fn();
    vi.stubGlobal('fetch', fetchSpy);

    act(() => {
      renderer = create(<AppFooter version="2.0.0" />);
    });

    const trigger = renderer!.root.findByProps({ 'data-testid': 'license-notices-trigger' });
    expect(trigger.props.type).toBe('button');
    expect(trigger.props['aria-haspopup']).toBe('dialog');
    expect(trigger.props['aria-expanded']).toBe(false);
    expect(trigger.children).toEqual(['Licenses']);
    expect(renderer!.root.findAllByProps({ 'data-testid': 'license-notices-dialog' })).toHaveLength(
      0
    );

    await openDialog();

    expect(trigger.props['aria-expanded']).toBe(true);
    const dialog = renderer!.root.findByProps({ 'data-testid': 'license-notices-dialog' });
    expect(dialog.props.role).toBe('dialog');
    expect(dialog.props['aria-modal']).toBe('true');

    const introNode = dialog.findAllByType('p').find((node) =>
      node.children.some((child) => typeof child === 'string' && child.includes('bundled with this build'))
    );
    expect(introNode?.children.join('')).toBe(
      'Licenses and third-party notices are bundled with this build and require no external network access.'
    );
    expect(introNode?.children.join('')).not.toContain('makes no network request');

    const licenseTexts = renderer!.root.findAllByType('pre').map((node) => node.children.join(''));
    expect(licenseTexts.some((text) => text.includes('MIT License'))).toBe(true);
    expect(licenseTexts.some((text) => text.includes('Copyright (c) 2026 Seakee'))).toBe(true);
    expect(
      licenseTexts.some((text) => text.includes('Permission is hereby granted, free of charge'))
    ).toBe(true);
    // Multi-file Apache-2.0 package (LICENSE + NOTICE + licenses/LICENSE-d3) and pinned supplemental notice
    expect(licenseTexts.some((text) => text.includes('Apache License'))).toBe(true);

    const summaries = renderer!.root.findAllByType('summary').map((node) =>
      node
        .findAllByType('span')
        .map((span) => span.children.filter((child) => typeof child === 'string').join(''))
        .join(' ')
    );
    expect(summaries.some((text) => text.includes('echarts@6.1.0'))).toBe(true);
    expect(summaries.some((text) => text.includes('@uiw/react-codemirror@4.25.3'))).toBe(true);

    // Pinned bundled/upstream sources (Lucide, Lobe icons, Cli-Proxy-API-Management-Center)
    expect(summaries.some((text) => text.includes('lucide-icons/lucide@e715245d'))).toBe(true);
    expect(summaries.some((text) => text.includes('lobehub/lobe-icons@c8ae5438'))).toBe(true);
    expect(
      summaries.some((text) =>
        text.includes('router-for-me/Cli-Proxy-API-Management-Center@3b886e47')
      )
    ).toBe(true);
    expect(licenseTexts.some((text) => text.includes('ISC License'))).toBe(true);
    expect(
      licenseTexts.some((text) => text.includes('Copyright (c) 2026 Lucide Icons and Contributors'))
    ).toBe(true);
    expect(licenseTexts.some((text) => text.includes('Cole Bemis'))).toBe(true);
    expect(licenseTexts.some((text) => text.includes('Copyright (c) 2023 LobeHub'))).toBe(true);
    expect(licenseTexts.some((text) => text.includes('Copyright (c) 2026 Router-For.ME'))).toBe(
      true
    );

    // Dedicated third-party trademark notice section renders immediately (not inside <details>)
    const bundledSection = renderer!.root.findByProps({
      'data-testid': 'license-bundled-sources-section',
    });
    expect(bundledSection.findAllByType('details')).toHaveLength(3);
    const trademarkNotices = renderer!.root.findAllByProps({
      'data-testid': 'license-trademark-notice',
    });
    expect(trademarkNotices.length).toBeGreaterThanOrEqual(1);
    const trademarkText = trademarkNotices
      .map((node) => node.children.filter((child) => typeof child === 'string').join(''))
      .join('\n')
      .replace(/\s+/g, ' ');
    expect(trademarkText).toContain('Third-Party Provider Trademark Notice');
    expect(trademarkText).toContain(
      'trademarks or registered trademarks of their respective owners'
    );
    expect(trademarkText).toContain('nominative identification');
    expect(fetchSpy).not.toHaveBeenCalled();
  });

  it('keeps trademark notice keys unique per bundled source', () => {
    // The virtual bundle must carry a dependency-scoped key so two bundled
    // sources that both ship `TRADEMARKS.txt` never collide as React keys.
    const keys = licenseNotices.trademarkNotices.map((notice) => notice.sourceKey);
    expect(keys.length).toBeGreaterThanOrEqual(1);
    for (const key of keys) {
      expect(key).toBeTypeOf('string');
      expect(key).toMatch(/^[^@]+@[^/]+\/.+/);
    }
    expect(new Set(keys).size).toBe(keys.length);
    const lobe = licenseNotices.trademarkNotices.find((notice) =>
      notice.sourceKey?.startsWith('lobehub/lobe-icons@c8ae5438/')
    );
    expect(lobe?.path).toBe('TRADEMARKS.txt');
  });

  it('closes on Escape, close button, and backdrop without touching existing footer links', async () => {
    act(() => {
      renderer = create(<AppFooter version="2.0.0" />);
    });

    expect(renderer!.root.findAllByType('a')).toHaveLength(3);
    const trigger = await openDialog();
    expect(keydownHandler).toBeTypeOf('function');
    expect(renderer!.root.findAllByProps({ 'data-testid': 'license-notices-dialog' })).toHaveLength(
      1
    );

    act(() => {
      keydownHandler?.({
        key: 'Escape',
        preventDefault: () => {},
        stopPropagation: () => {},
      } as KeyboardEvent);
    });
    expect(renderer!.root.findAllByProps({ 'data-testid': 'license-notices-dialog' })).toHaveLength(
      0
    );
    expect(trigger.props['aria-expanded']).toBe(false);

    await openDialog();
    const closeButton = renderer!.root.findByProps({ 'data-testid': 'license-notices-close' });
    act(() => {
      closeButton.props.onClick();
    });
    expect(renderer!.root.findAllByProps({ 'data-testid': 'license-notices-dialog' })).toHaveLength(
      0
    );

    await openDialog();
    const backdrop = renderer!.root.findByProps({ 'data-testid': 'license-notices-backdrop' });
    act(() => {
      backdrop.props.onClick();
    });
    expect(renderer!.root.findAllByProps({ 'data-testid': 'license-notices-dialog' })).toHaveLength(
      0
    );
    expect(renderer!.root.findAllByType('a')).toHaveLength(3);
  });

  it('traps Tab and Shift+Tab across the close button and every <summary> disclosure', async () => {
    const summaryNodes: FocusableMockNode[] = Array.from({ length: 4 }, () => {
      const summary: FocusableMockNode = {
        tagName: 'SUMMARY',
        tabIndex: 0,
        hasAttribute: () => false,
        focus: () => {
          documentStub.activeElement = summary;
        },
        querySelectorAll: () => [],
        contains: (candidate) => candidate === summary,
      };
      return summary;
    });
    let dialogNode: FocusableMockNode | null = null;
    let closeNode: FocusableMockNode | null = null;

    const createNodeMock = (element: ReactElement<{ 'data-testid'?: string }>) => {
      const testId = element.props['data-testid'];
      if (testId !== 'license-notices-dialog' && testId !== 'license-notices-close') return null;
      const node: FocusableMockNode = {
        tagName: element.type === 'button' ? 'BUTTON' : 'DIV',
        tabIndex: element.type === 'button' ? 0 : -1,
        hasAttribute: () => false,
        focus: () => {
          documentStub.activeElement = node;
        },
        querySelectorAll: () => [],
        contains: (candidate) => candidate === node || candidate === closeNode,
      };
      if (testId === 'license-notices-close') {
        closeNode = node;
        return node;
      }
      dialogNode = node;
      node.querySelectorAll = (selector: string) =>
        [closeNode, ...summaryNodes].filter(
          (candidate): candidate is FocusableMockNode =>
            candidate !== null && matchesOverlaySelector(candidate, selector)
        );
      return node;
    };

    act(() => {
      renderer = create(<AppFooter version="2.0.0" />, { createNodeMock });
    });

    const trigger = await openDialog();
    expect(trigger.props['aria-expanded']).toBe(true);
    expect(dialogNode).not.toBeNull();
    expect(closeNode).not.toBeNull();
    expect(documentStub.activeElement).toBe(closeNode);

    const focusables = dialogNode!.querySelectorAll(OVERLAY_FOCUSABLE_SELECTOR);
    // The close button plus all four disclosure summaries, never the backdrop.
    expect(focusables[0]).toBe(closeNode);
    expect(focusables.slice(1)).toEqual(summaryNodes);

    const dispatchTab = (options: { shiftKey?: boolean } = {}) => {
      const event = {
        key: 'Tab',
        shiftKey: Boolean(options.shiftKey),
        preventDefault: vi.fn(),
        stopPropagation: vi.fn(),
      } as unknown as KeyboardEvent;
      keydownHandler?.(event);
      return event;
    };

    // From the Close button (first focusable) Shift+Tab wraps to the last summary.
    const shiftTabAtClose = dispatchTab({ shiftKey: true });
    expect(shiftTabAtClose.preventDefault).toHaveBeenCalledTimes(1);
    expect(documentStub.activeElement).toBe(summaryNodes[summaryNodes.length - 1]);

    // Tab from the first summary is not at a boundary: it must not be hijacked.
    documentStub.activeElement = summaryNodes[0];
    const tabAtFirstSummary = dispatchTab();
    expect(tabAtFirstSummary.preventDefault).not.toHaveBeenCalled();

    // Tab from the last summary wraps back to the Close button (focus stays in the dialog).
    documentStub.activeElement = summaryNodes[summaryNodes.length - 1];
    const tabAtLastSummary = dispatchTab();
    expect(tabAtLastSummary.preventDefault).toHaveBeenCalledTimes(1);
    expect(documentStub.activeElement).toBe(closeNode);

    // Tab from the Close button is not at a boundary anymore, so it can advance to summaries.
    documentStub.activeElement = closeNode;
    const tabAtClose = dispatchTab();
    expect(tabAtClose.preventDefault).not.toHaveBeenCalled();
  });

  it('surfaces accessible failure feedback, handles repeated failures, and clears on retry recovery', async () => {
    let attempts = 0;
    const StubDialog = ({ open, onClose }: { open: boolean; onClose: () => void }) =>
      open ? (
        <div role="dialog" aria-modal="true" data-testid="retry-stub-dialog">
          <button type="button" data-testid="retry-stub-close" onClick={onClose}>
            Close
          </button>
        </div>
      ) : null;

    vi.resetModules();
    vi.doMock('./LicenseNoticesDialog', () => {
      attempts += 1;
      if (attempts <= 2) throw new Error('Failed to fetch dynamically imported module');
      return { default: StubDialog, LicenseNoticesDialog: StubDialog };
    });

    try {
      const { AppFooter: FreshAppFooter } = await import('./AppFooter');
      act(() => {
        renderer = create(<FreshAppFooter version="2.0.0" />);
      });
      const trigger = renderer!.root.findByProps({ 'data-testid': 'license-notices-trigger' });
      expect(renderer!.root.findAllByProps({ 'data-testid': 'license-notices-error' })).toHaveLength(
        0
      );

      // First failure surfaces transient role="alert" feedback with retry button.
      await act(async () => {
        trigger.props.onClick();
      });
      await act(async () => {
        await vi.dynamicImportSettled();
      });

      expect(attempts).toBe(1);
      expect(trigger.props['aria-expanded']).toBe(false);
      expect(
        renderer!.root.findAllByProps({ 'data-testid': 'retry-stub-dialog' })
      ).toHaveLength(0);
      expect(renderer!.root.findAllByType('a')).toHaveLength(3);

      const alert1 = renderer!.root.findByProps({ 'data-testid': 'license-notices-error' });
      expect(alert1.props.role).toBe('alert');
      expect(alert1.findAllByType('span')[0].children.join('')).toBe(
        'Could not load license notices.'
      );
      const retryButton = renderer!.root.findByProps({ 'data-testid': 'license-notices-retry' });
      expect(retryButton.children.join('')).toBe('Retry');

      // Second failure via Retry escalates to page-reload guidance and updates on language switch.
      await act(async () => {
        retryButton.props.onClick();
      });
      await act(async () => {
        await vi.dynamicImportSettled();
      });

      expect(attempts).toBe(2);
      expect(alert1.findAllByType('span')[0].children.join('')).toBe(
        'Could not load license notices. Reload the page if this persists.'
      );
      act(() => {
        documentElementStub.lang = 'zh-CN';
        for (const listener of langChangeListeners) listener();
      });
      expect(alert1.findAllByType('span')[0].children.join('')).toBe(
        '无法加载开源许可声明；若重试仍失败，请刷新页面。'
      );
      expect(retryButton.children.join('')).toBe('重试');

      // Third attempt via Retry succeeds, opens dialog, and clears alert feedback.
      await act(async () => {
        retryButton.props.onClick();
      });
      await act(async () => {
        await vi.dynamicImportSettled();
      });

      expect(attempts).toBe(3);
      expect(trigger.props['aria-expanded']).toBe(true);
      expect(
        renderer!.root.findAllByProps({ 'data-testid': 'retry-stub-dialog' })
      ).toHaveLength(1);
      expect(
        renderer!.root.findAllByProps({ 'data-testid': 'license-notices-error' })
      ).toHaveLength(0);
    } finally {
      vi.doUnmock('./LicenseNoticesDialog');
      vi.resetModules();
    }
  });

  it('offers a page reload action on persistent failure and invokes window reload', async () => {
    const reload = vi.fn();
    vi.stubGlobal('window', { location: { reload } });
    vi.resetModules();
    vi.doMock('./LicenseNoticesDialog', () => {
      throw new Error('Failed to fetch dynamically imported module');
    });
    try {
      const { AppFooter: FreshAppFooter } = await import('./AppFooter');
      act(() => {
        renderer = create(<FreshAppFooter version="2.0.0" />);
      });
      const trigger = renderer!.root.findByProps({ 'data-testid': 'license-notices-trigger' });
      await act(async () => {
        trigger.props.onClick();
      });
      await act(async () => {
        await vi.dynamicImportSettled();
      });
      expect(
        renderer!.root.findAllByProps({ 'data-testid': 'license-notices-reload' })
      ).toHaveLength(0);
      const retryButton = renderer!.root.findByProps({ 'data-testid': 'license-notices-retry' });
      await act(async () => {
        retryButton.props.onClick();
      });
      await act(async () => {
        await vi.dynamicImportSettled();
      });
      const reloadButton = renderer!.root.findByProps({ 'data-testid': 'license-notices-reload' });
      expect(reloadButton.props.type).toBe('button');
      expect(reloadButton.children).toEqual(['Reload page']);
      act(() => {
        reloadButton.props.onClick();
      });
      expect(reload).toHaveBeenCalledTimes(1);
      act(() => {
        documentElementStub.lang = 'zh-TW';
        for (const listener of langChangeListeners) listener();
      });
      expect(
        renderer!.root.findByProps({ 'data-testid': 'license-notices-reload' }).children
      ).toEqual(['重新整理頁面']);
    } finally {
      vi.doUnmock('./LicenseNoticesDialog');
      vi.resetModules();
    }
  });

  it('keeps retry focusable while loading and restores trigger focus after retry recovery', async () => {
    let attempts = 0;
    const StubDialog = ({ open, onClose }: { open: boolean; onClose: () => void }) =>
      open ? (
        <div role="dialog" aria-modal="true" data-testid="focus-stub-dialog">
          <button type="button" data-testid="focus-stub-close" onClick={onClose}>
            Close
          </button>
        </div>
      ) : null;

    vi.resetModules();
    vi.doMock('./LicenseNoticesDialog', () => {
      attempts += 1;
      if (attempts <= 2) throw new Error('Failed to fetch dynamically imported module');
      return { default: StubDialog, LicenseNoticesDialog: StubDialog };
    });

    try {
      const { AppFooter: FreshAppFooter } = await import('./AppFooter');
      let triggerNode: FocusableMockNode | null = null;
      const triggerFocus = vi.fn();
      const createNodeMock = (element: ReactElement<{ 'data-testid'?: string }>) => {
        if (element.props['data-testid'] !== 'license-notices-trigger') return null;
        const node: FocusableMockNode = {
          tagName: 'BUTTON',
          tabIndex: 0,
          isConnected: true,
          hasAttribute: () => false,
          focus: () => {
            triggerFocus();
            documentStub.activeElement = node;
          },
          querySelectorAll: () => [],
          contains: (candidate) => candidate === node,
        };
        triggerNode = node;
        return node;
      };
      act(() => {
        renderer = create(<FreshAppFooter version="2.0.0" />, { createNodeMock });
      });
      const trigger = renderer!.root.findByProps({ 'data-testid': 'license-notices-trigger' });
      await act(async () => {
        trigger.props.onClick();
      });
      await act(async () => {
        await vi.dynamicImportSettled();
      });
      const retryButton = renderer!.root.findByProps({ 'data-testid': 'license-notices-retry' });
      await act(async () => {
        retryButton.props.onClick();
      });
      await act(async () => {
        await vi.dynamicImportSettled();
      });
      expect(attempts).toBe(2);

      // Third attempt: inspect the retry control while the dynamic import is in flight.
      act(() => {
        retryButton.props.onClick();
      });
      const busyRetry = renderer!.root.findByProps({ 'data-testid': 'license-notices-retry' });
      expect(busyRetry.props.disabled).toBeUndefined();
      expect(busyRetry.props['aria-busy']).toBe(true);
      await act(async () => {
        await vi.dynamicImportSettled();
      });

      expect(attempts).toBe(3);
      expect(renderer!.root.findAllByProps({ 'data-testid': 'focus-stub-dialog' })).toHaveLength(1);
      // The retry button unmounted when the dialog opened, so focus fell to body.
      documentStub.activeElement = documentStub.body;
      const closeButton = renderer!.root.findByProps({ 'data-testid': 'focus-stub-close' });
      await act(async () => {
        closeButton.props.onClick();
        await Promise.resolve();
      });
      expect(triggerFocus).toHaveBeenCalled();
      expect(documentStub.activeElement).toBe(triggerNode);
    } finally {
      vi.doUnmock('./LicenseNoticesDialog');
      vi.resetModules();
    }
  });

  it('ignores an in-flight dialog import that settles after unmount', async () => {
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => {});
    const StubDialog = ({ open, onClose }: { open: boolean; onClose: () => void }) =>
      open ? (
        <div role="dialog" aria-modal="true" data-testid="late-stub-dialog">
          <button type="button" onClick={onClose}>
            Close
          </button>
        </div>
      ) : null;

    try {
      for (const shouldReject of [false, true]) {
        vi.resetModules();
        vi.doUnmock('./LicenseNoticesDialog');
        if (shouldReject) {
          vi.doMock('./LicenseNoticesDialog', () => {
            throw new Error('Failed to fetch dynamically imported module');
          });
        } else {
          vi.doMock('./LicenseNoticesDialog', () => ({
            default: StubDialog,
            LicenseNoticesDialog: StubDialog,
          }));
        }
        const { AppFooter: FreshAppFooter } = await import('./AppFooter');
        act(() => {
          renderer = create(<FreshAppFooter version="2.0.0" />);
        });
        const trigger = renderer!.root.findByProps({ 'data-testid': 'license-notices-trigger' });
        act(() => {
          trigger.props.onClick();
        });
        act(() => {
          renderer?.unmount();
        });
        renderer = undefined;
        consoleError.mockClear();
        await act(async () => {
          await vi.dynamicImportSettled();
          await Promise.resolve();
        });
        expect(consoleError).not.toHaveBeenCalled();
      }
    } finally {
      consoleError.mockRestore();
      vi.doUnmock('./LicenseNoticesDialog');
      vi.resetModules();
    }
  });

  it('recovers through the error boundary when dialog rendering throws and succeeds on retry', async () => {
    let shouldThrowOnRender = true;
    const consoleErrorSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
    const FlakyDialog = ({ open, onClose }: { open: boolean; onClose: () => void }) => {
      if (shouldThrowOnRender) {
        throw new Error('Synthetic dialog render failure');
      }
      return open ? (
        <div role="dialog" aria-modal="true" data-testid="eb-stub-dialog">
          <button type="button" data-testid="eb-stub-close" onClick={onClose}>
            Close
          </button>
        </div>
      ) : null;
    };

    vi.resetModules();
    vi.doMock('./LicenseNoticesDialog', () => ({
      default: FlakyDialog,
      LicenseNoticesDialog: FlakyDialog,
    }));

    try {
      const { AppFooter: FreshAppFooter } = await import('./AppFooter');
      act(() => {
        renderer = create(<FreshAppFooter version="2.0.0" />);
      });
      const trigger = renderer!.root.findByProps({ 'data-testid': 'license-notices-trigger' });
      await act(async () => {
        trigger.props.onClick();
      });
      await act(async () => {
        await vi.dynamicImportSettled();
      });

      expect(trigger.props['aria-expanded']).toBe(false);
      expect(renderer!.root.findAllByProps({ 'data-testid': 'eb-stub-dialog' })).toHaveLength(0);
      const alert = renderer!.root.findByProps({ 'data-testid': 'license-notices-error' });
      expect(alert.props.role).toBe('alert');
      const retryButton = renderer!.root.findByProps({ 'data-testid': 'license-notices-retry' });

      shouldThrowOnRender = false;
      await act(async () => {
        retryButton.props.onClick();
      });
      await act(async () => {
        await vi.dynamicImportSettled();
      });

      expect(trigger.props['aria-expanded']).toBe(true);
      expect(renderer!.root.findAllByProps({ 'data-testid': 'eb-stub-dialog' })).toHaveLength(1);
      expect(
        renderer!.root.findAllByProps({ 'data-testid': 'license-notices-error' })
      ).toHaveLength(0);
    } finally {
      consoleErrorSpy.mockRestore();
      vi.doUnmock('./LicenseNoticesDialog');
      vi.resetModules();
    }
  });

  it('updates trigger and dialog labels when document language changes', async () => {
    act(() => {
      renderer = create(<AppFooter version="2.0.0" />);
    });

    const trigger = await openDialog();
    expect(trigger.children).toEqual(['Licenses']);
    expect(renderer!.root.findByType('h2').children).toEqual(['Licenses & third-party notices']);

    const headingsText = () =>
      renderer!.root
        .findByProps({ 'data-testid': 'license-notices-dialog' })
        .findAllByType('h3')
        .map((node) => node.children.filter((child) => typeof child === 'string').join(''));

    const bundledHeadingText = () =>
      renderer!.root
        .findByProps({ 'data-testid': 'license-bundled-sources-section' })
        .findByType('h3')
        .children.filter((child) => typeof child === 'string')
        .join('');
    expect(bundledHeadingText()).toBe('Bundled assets & upstream notices (3)');
    expect(
      renderer!.root
        .findByProps({ 'data-testid': 'license-trademarks-section' })
        .findByType('h3')
        .children.filter((child) => typeof child === 'string')
        .join('')
    ).toBe('Third-party trademark notice');

    act(() => {
      documentElementStub.lang = 'zh-CN';
      for (const listener of langChangeListeners) listener();
    });
    expect(trigger.children).toEqual(['开源许可']);
    expect(renderer!.root.findByType('h2').children).toEqual(['开源许可与第三方声明']);
    expect(headingsText()).toContain('内置静态资源与上游声明（3 项）');
    expect(headingsText()).toContain('第三方商标声明');
    const dialogIntroText = () =>
      renderer!.root
        .findByProps({ 'data-testid': 'license-notices-dialog' })
        .findAllByType('p')
        .map((node) => node.children.filter((child) => typeof child === 'string').join(''))
        .join(' ');
    expect(dialogIntroText()).toContain('许可证及第三方声明随当前版本内置，无需访问外部服务。');
    expect(dialogIntroText()).not.toContain('不会发起网络请求');

    act(() => {
      documentElementStub.lang = 'zh-TW';
      for (const listener of langChangeListeners) listener();
    });
    expect(trigger.children).toEqual(['開源授權']);
    expect(renderer!.root.findByType('h2').children).toEqual(['開源授權與第三方聲明']);
    expect(dialogIntroText()).toContain('授權條款及第三方聲明隨目前版本內建，無需存取外部服務。');

    act(() => {
      documentElementStub.lang = 'ru';
      for (const listener of langChangeListeners) listener();
    });
    expect(trigger.children).toEqual(['Лицензии']);
    expect(renderer!.root.findByType('h2').children).toEqual([
      'Лицензии и уведомления третьих сторон',
    ]);
    expect(headingsText()).toContain('Встроенные ресурсы и уведомления upstream (3)');
    expect(headingsText()).toContain('Уведомление о товарных знаках третьих сторон');
    expect(dialogIntroText()).toContain(
      'Лицензии и уведомления третьих сторон встроены в эту сборку и не требуют доступа к внешним сервисам.'
    );

    // Unsupported non-Chinese locales fall back to English, never to Chinese.
    for (const lang of ['ja', 'de-DE', 'fr']) {
      act(() => {
        documentElementStub.lang = lang;
        for (const listener of langChangeListeners) listener();
      });
      expect(trigger.children).toEqual(['Licenses']);
      expect(renderer!.root.findByType('h2').children).toEqual(['Licenses & third-party notices']);
    }
  });
});
