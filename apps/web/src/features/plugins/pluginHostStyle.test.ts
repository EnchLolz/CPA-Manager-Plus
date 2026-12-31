import { describe, expect, it, vi } from 'vitest';
import {
  PLUGIN_HOST_CONTEXT_MESSAGE,
  PLUGIN_HOST_CONTEXT_PROTOCOL_VERSION,
  PLUGIN_HOST_LOCALE_MESSAGE,
  PLUGIN_HOST_THEME_MESSAGE,
  PLUGIN_HOST_THEME_PROTOCOL_VERSION,
  PLUGIN_READY_MESSAGE,
  PLUGIN_REFRESH_BRIDGE_MESSAGE,
  PLUGIN_REFRESH_BRIDGE_RESULT_MESSAGE,
  PLUGIN_REQUEST_MESSAGE,
  PLUGIN_REQUEST_RESULT_MESSAGE,
  buildPluginHostContextMessage,
  buildPluginHostStyle,
  buildPluginLocaleMessage,
  buildPluginThemeMessage,
  createPluginHostStyleBridge,
  placePluginHostStyle,
  placePluginNativeUiStyle,
} from './pluginHostStyle';
import {
  PluginHostBridgeError,
  type PluginHostBridgeContext,
  type PluginHostBridgeResponse,
} from './pluginHostBridgeRegistry';
import {
  PLUGIN_NATIVE_UI_CSS,
  PLUGIN_NATIVE_UI_STYLE_ID,
  PLUGIN_NATIVE_UI_VERSION,
} from './pluginNativeUiCss';

type StyleChild = {
  id?: string;
  name?: string;
  content?: string;
  textContent?: string;
  parentNode?: unknown;
  nextSibling?: unknown;
  remove?: () => void;
  getAttribute?: (name: string) => string | null;
};

const createStyleDom = () => {
  const attrs = new Map<string, string>();
  const classes = new Set<string>();
  const headChildren: StyleChild[] = [];
  const elementsById = new Map<string, StyleChild>();
  const metaElements: StyleChild[] = [];

  const head = {
    get firstElementChild() {
      return headChildren[0] ?? null;
    },
    get firstChild() {
      return headChildren[0] ?? null;
    },
    removeChild: (el: StyleChild) => {
      const idx = headChildren.indexOf(el);
      if (idx >= 0) headChildren.splice(idx, 1);
      el.parentNode = null;
      return el;
    },
    insertBefore: (el: StyleChild, ref: unknown) => {
      const existingIdx = headChildren.indexOf(el);
      if (existingIdx >= 0) headChildren.splice(existingIdx, 1);
      const refIdx = ref ? headChildren.indexOf(ref as StyleChild) : -1;
      if (refIdx >= 0) {
        headChildren.splice(refIdx, 0, el);
      } else {
        headChildren.push(el);
      }
      el.parentNode = head;
      return el;
    },
  };

  const makeStyleElement = (): StyleChild => {
    let rawId = '';
    const el: StyleChild = {
      get id() {
        return rawId;
      },
      set id(nextId: string) {
        if (rawId) elementsById.delete(rawId);
        rawId = nextId;
        if (nextId) elementsById.set(nextId, el);
      },
      textContent: '',
      parentNode: null,
      get nextSibling() {
        const idx = headChildren.indexOf(el);
        return idx >= 0 ? (headChildren[idx + 1] ?? null) : null;
      },
      remove: () => {
        head.removeChild(el);
      },
    };
    return el;
  };

  const doc = {
    head,
    documentElement: {
      setAttribute: (name: string, value: string) => attrs.set(name, value),
      getAttribute: (name: string) => attrs.get(name) ?? null,
      removeAttribute: (name: string) => attrs.delete(name),
      classList: {
        add: (cls: string) => classes.add(cls),
        toggle: (cls: string, force?: boolean) => {
          if (force === undefined) {
            if (classes.has(cls)) classes.delete(cls);
            else classes.add(cls);
          } else if (force) {
            classes.add(cls);
          } else {
            classes.delete(cls);
          }
        },
        contains: (cls: string) => classes.has(cls),
      },
      insertBefore: vi.fn(),
    },
    createElement: (tag: string) => {
      if (tag === 'style') {
        return makeStyleElement();
      }
      return {};
    },
    getElementById: (id: string) => {
      const candidate = elementsById.get(id);
      if (!candidate || candidate.parentNode === null) {
        return candidate && headChildren.includes(candidate) ? candidate : null;
      }
      return candidate;
    },
    querySelectorAll: (selector: string) => {
      if (selector === 'meta[name="cpamp-native-ui"]') {
        return metaElements;
      }
      return [];
    },
  };

  const addNativeUiOptOutMeta = (content = 'off') => {
    const meta: StyleChild = {
      name: 'cpamp-native-ui',
      content,
      getAttribute: (attr: string) => (attr === 'content' ? content : null),
    };
    metaElements.push(meta);
    head.insertBefore(meta, null);
  };

  return {
    doc,
    attrs,
    classes,
    headChildren,
    getStyleEl: () => elementsById.get('cpamp-plugin-host-style') ?? null,
    getNativeUiStyleEl: () => elementsById.get(PLUGIN_NATIVE_UI_STYLE_ID) ?? null,
    addNativeUiOptOutMeta,
  };
};

const createFrame = (origin = 'http://localhost:5173') => {
  const postMessage = vi.fn();
  const dom = createStyleDom();
  const iframe = {
    contentDocument: dom.doc,
    contentWindow: { postMessage, document: dom.doc },
    parentElement: null,
  } as unknown as HTMLIFrameElement;
  return { iframe, postMessage, dom, origin };
};

describe('plugin host theme, locale, native-ui, and context synchronization', () => {
  it('syncs host CSS variables, DOM attributes, and emits theme + locale + host-context messages', () => {
    const originalWindow = globalThis.window;
    const addEventListener = vi.fn();
    const removeEventListener = vi.fn();
    vi.stubGlobal('document', { documentElement: {}, body: {} });
    vi.stubGlobal('window', {
      location: { origin: 'http://localhost:5173' },
      setTimeout: globalThis.setTimeout,
      clearTimeout: globalThis.clearTimeout,
      addEventListener,
      removeEventListener,
      getComputedStyle: () => ({ length: 0, item: () => '', fontFamily: '' }),
    });

    try {
      const { iframe, postMessage, dom } = createFrame();
      const bridge = createPluginHostStyleBridge(iframe, {
        theme: 'light',
        locale: 'zh-CN',
        visualEffects: 'full',
        surface: 'page',
        plugin: { id: 'demo-plugin', menuIndex: 0 },
      });

      expect(bridge).not.toBeNull();
      expect(dom.attrs.get('data-cpamp-plugin-host')).toBe('light');
      expect(dom.attrs.get('data-theme')).toBe('white');
      expect(dom.attrs.get('lang')).toBe('zh-CN');
      expect(dom.attrs.get('data-cpamp-locale')).toBe('zh-CN');
      expect(dom.attrs.get('data-visual-effects')).toBe('full');
      expect(dom.attrs.get('data-cpamp-surface')).toBe('page');
      expect(dom.attrs.get('data-cpamp-ui-version')).toBe(PLUGIN_NATIVE_UI_VERSION);
      expect(dom.attrs.has('data-cpamp-ui')).toBe(false);
      expect(dom.classes.has('cpamp-plugin-host')).toBe(true);
      expect(dom.classes.has('theme-light')).toBe(true);
      expect(dom.classes.has('theme-dark')).toBe(false);
      expect(dom.getStyleEl()?.id).toBe('cpamp-plugin-host-style');
      expect(dom.getStyleEl()?.textContent).toContain('--primary-color:');
      expect(dom.getStyleEl()?.textContent).toContain('--font-family:');
      expect(dom.getStyleEl()?.textContent).toContain('--data-badge-success-bg:');
      expect(dom.getStyleEl()?.textContent).toContain('color-scheme: light;');
      expect(dom.getNativeUiStyleEl()).toBeNull();

      expect(postMessage).toHaveBeenCalledTimes(3);
      expect(postMessage.mock.calls[0]).toEqual([
        expect.objectContaining({
          type: PLUGIN_HOST_THEME_MESSAGE,
          version: PLUGIN_HOST_THEME_PROTOCOL_VERSION,
          theme: 'light',
          themeAttribute: 'white',
          locale: 'zh-CN',
        }),
        'http://localhost:5173',
      ]);
      expect(postMessage.mock.calls[1]).toEqual([
        expect.objectContaining({
          type: PLUGIN_HOST_LOCALE_MESSAGE,
          version: PLUGIN_HOST_CONTEXT_PROTOCOL_VERSION,
          locale: 'zh-CN',
          dir: 'ltr',
        }),
        'http://localhost:5173',
      ]);
      expect(postMessage.mock.calls[2]).toEqual([
        expect.objectContaining({
          type: PLUGIN_HOST_CONTEXT_MESSAGE,
          version: PLUGIN_HOST_CONTEXT_PROTOCOL_VERSION,
          theme: 'light',
          locale: 'zh-CN',
          visualEffects: 'full',
          surface: 'page',
          shell: 'full-bleed',
          nativeKit: false,
          plugin: { id: 'demo-plugin', menuIndex: 0 },
          capabilities: ['theme', 'locale', 'visual-effects', 'native-ui', 'ready-handshake'],
        }),
        'http://localhost:5173',
      ]);

      bridge?.dispose();
      expect(removeEventListener).toHaveBeenCalledWith('message', expect.any(Function));
    } finally {
      vi.stubGlobal('window', originalWindow);
      vi.unstubAllGlobals();
    }
  });

  it('updates theme, locale, and visualEffects and re-posts when host options change', () => {
    const originalWindow = globalThis.window;
    vi.stubGlobal('document', { documentElement: {}, body: {} });
    vi.stubGlobal('window', {
      location: { origin: 'http://localhost:5173' },
      setTimeout: globalThis.setTimeout,
      clearTimeout: globalThis.clearTimeout,
      getComputedStyle: () => ({ length: 0, item: () => '', fontFamily: '' }),
    });

    try {
      const { iframe, postMessage, dom } = createFrame();
      const bridge = createPluginHostStyleBridge(iframe, { theme: 'light', locale: 'en' });

      expect(postMessage).toHaveBeenCalledTimes(3);
      expect(
        bridge?.refresh({ theme: 'dark', locale: 'zh-TW', visualEffects: 'reduced' })
      ).toBe(true);
      expect(dom.attrs.get('data-cpamp-plugin-host')).toBe('dark');
      expect(dom.attrs.get('data-theme')).toBe('dark');
      expect(dom.attrs.get('lang')).toBe('zh-TW');
      expect(dom.attrs.get('data-cpamp-locale')).toBe('zh-TW');
      expect(dom.attrs.get('data-visual-effects')).toBe('reduced');
      expect(dom.classes.has('theme-dark')).toBe(true);
      expect(dom.classes.has('theme-light')).toBe(false);
      expect(dom.getStyleEl()?.textContent).toContain('color-scheme: dark;');

      expect(postMessage).toHaveBeenCalledTimes(6);
      expect(postMessage.mock.calls[3][0]).toMatchObject({
        type: PLUGIN_HOST_THEME_MESSAGE,
        theme: 'dark',
        themeAttribute: 'dark',
        locale: 'zh-TW',
      });
      expect(postMessage.mock.calls[4][0]).toMatchObject({
        type: PLUGIN_HOST_LOCALE_MESSAGE,
        locale: 'zh-TW',
      });
      expect(postMessage.mock.calls[5][0]).toMatchObject({
        type: PLUGIN_HOST_CONTEXT_MESSAGE,
        theme: 'dark',
        locale: 'zh-TW',
        visualEffects: 'reduced',
      });
    } finally {
      vi.stubGlobal('window', originalWindow);
      vi.unstubAllGlobals();
    }
  });

  it('injects native UI stylesheet strictly as hostStyleEl.nextSibling when nativeKit is enabled and wraps rules in @layer cpamp-base', () => {
    expect(PLUGIN_NATIVE_UI_CSS).toContain('@layer cpamp-base');
    expect(PLUGIN_NATIVE_UI_CSS).not.toMatch(/:where\([^)]*\)\s*\{/);
    expect(PLUGIN_NATIVE_UI_CSS).toContain('html[data-cpamp-ui="native"]');
    expect(PLUGIN_NATIVE_UI_CSS).toContain(
      'html[data-cpamp-ui="native"][data-cpamp-surface="page"][data-cpamp-shell="contained"]'
    );
    expect(PLUGIN_NATIVE_UI_CSS).toContain('.cpamp-drawer-section');

    const { iframe, dom } = createFrame();
    const onNativeUiDetected = vi.fn();
    const bridge = createPluginHostStyleBridge(iframe, {
      theme: 'light',
      nativeKit: true,
      shell: 'contained',
      onNativeUiDetected,
    });

    expect(bridge).not.toBeNull();
    expect(dom.attrs.get('data-cpamp-ui')).toBe('native');
    expect(dom.attrs.get('data-cpamp-shell')).toBe('contained');
    const hostEl = dom.getStyleEl();
    const nativeEl = dom.getNativeUiStyleEl();
    expect(hostEl).not.toBeNull();
    expect(nativeEl).not.toBeNull();
    expect(dom.headChildren[0]).toBe(hostEl);
    expect(dom.headChildren[1]).toBe(nativeEl);
    expect(hostEl?.nextSibling).toBe(nativeEl);
    expect(nativeEl?.textContent).toBe(PLUGIN_NATIVE_UI_CSS);
    expect(onNativeUiDetected).toHaveBeenCalledWith(true, 'contained');
  });

  it('honors <meta name="cpamp-native-ui" content="off"> opt-out even when manifest nativeKit is true', () => {
    const { iframe, dom } = createFrame();
    dom.addNativeUiOptOutMeta('off');
    const onNativeUiDetected = vi.fn();

    const bridge = createPluginHostStyleBridge(iframe, {
      theme: 'light',
      nativeKit: true,
      onNativeUiDetected,
    });

    expect(bridge).not.toBeNull();
    expect(dom.attrs.has('data-cpamp-ui')).toBe(false);
    expect(dom.getNativeUiStyleEl()).toBeNull();
    expect(onNativeUiDetected).toHaveBeenCalledWith(false, 'full-bleed');
  });

  it('honors data-cpamp-theme="self" opt-out without overwriting plugin theme attributes or color-scheme', () => {
    const { iframe, dom } = createFrame();
    dom.attrs.set('data-cpamp-theme', 'self');
    dom.attrs.set('data-theme', 'custom-slate');
    dom.classes.add('theme-dark');

    const bridge = createPluginHostStyleBridge(iframe, { theme: 'light' });
    expect(bridge).not.toBeNull();
    expect(dom.attrs.get('data-theme')).toBe('custom-slate');
    expect(dom.classes.has('theme-dark')).toBe(true);
    expect(dom.classes.has('theme-light')).toBe(false);
    expect(dom.getStyleEl()?.textContent).not.toContain('color-scheme:');
  });

  it('wraps :root in @layer cpamp-base and strictly rejects unsafe computed CSS values without stripping traps', () => {
    const originalWindow = globalThis.window;
    const computedEntries: Array<[string, string]> = [
      ['--safe-color', 'rgb(12, 34, 56)'],
      ['--rule-breakout', '1; body { display: none }'],
      ['--nested-style-close', 'red </st</styleyle>'],
      ['--multiline-break', '1px\n2px'],
      ['--carriage-break', '1px\r2px'],
      ['--import-directive', '@import url(https://evil.example/a.css)'],
      ['--comment-open', '1px /* comment'],
      ['--comment-close', '1px */'],
      ['--bad name!', '#123'],
      ['color', 'blue'],
      ['--open-brace', '1px { 2px'],
    ];
    vi.stubGlobal('document', {
      documentElement: {},
      body: {},
    });
    vi.stubGlobal('window', {
      location: { origin: 'http://localhost:5173' },
      setTimeout: globalThis.setTimeout,
      clearTimeout: globalThis.clearTimeout,
      getComputedStyle: (el: unknown) => {
        if (el === globalThis.document.body) {
          return { fontFamily: 'Inter, "Segoe UI" </style> /* c */ }' };
        }
        return {
          length: computedEntries.length,
          item: (index: number) => computedEntries[index]?.[0] ?? '',
          getPropertyValue: (name: string) =>
            computedEntries.find(([key]) => key === name)?.[1] ?? '',
        };
      },
    });

    try {
      const style = buildPluginHostStyle('light');
      expect(style.startsWith('@layer cpamp-base {')).toBe(true);
      expect(style).toContain(':root {');
      expect(style).toContain('--safe-color: rgb(12, 34, 56);');
      expect(style).toContain("--font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI'");
      expect(style).not.toContain('--rule-breakout');
      expect(style).not.toContain('--nested-style-close');
      expect(style).not.toContain('--multiline-break');
      expect(style).not.toContain('--carriage-break');
      expect(style).not.toContain('--import-directive');
      expect(style).not.toContain('--comment-open');
      expect(style).not.toContain('--comment-close');
      expect(style).not.toContain('--open-brace');
      expect(style).not.toContain('--bad name!');
      expect(style).not.toContain('color: blue');
      expect(style).not.toContain('body { display: none }');
      expect(style).not.toContain('</style');
      expect(style).not.toContain('/*');
    } finally {
      vi.stubGlobal('window', originalWindow);
      vi.unstubAllGlobals();
    }
  });

  it('falls back to postMessage gracefully when window has a valid origin and contentDocument throws', () => {
    const originalWindow = globalThis.window;
    vi.stubGlobal('window', {
      location: { origin: 'http://localhost:5173' },
      setTimeout: globalThis.setTimeout,
      clearTimeout: globalThis.clearTimeout,
    });

    try {
      const postMessage = vi.fn();
      const frame = {
        contentWindow: { postMessage },
        parentElement: null,
      } as unknown as Record<string, unknown>;
      Object.defineProperty(frame, 'contentDocument', {
        get: () => {
          throw new DOMException('Blocked a frame', 'SecurityError');
        },
      });

      const bridge = createPluginHostStyleBridge(frame as unknown as HTMLIFrameElement, {
        theme: 'dark',
      });
      expect(bridge).not.toBeNull();
      expect(postMessage).toHaveBeenCalledTimes(3);
      expect(postMessage).toHaveBeenCalledWith(expect.any(Object), 'http://localhost:5173');
    } finally {
      vi.stubGlobal('window', originalWindow);
      vi.unstubAllGlobals();
    }
  });

  it('never falls back to wildcard targetOrigin when window origin is null, empty, or unavailable', () => {
    const originalWindow = globalThis.window;

    for (const originValue of ['null', '']) {
      vi.stubGlobal('window', {
        location: { origin: originValue },
        setTimeout: globalThis.setTimeout,
        clearTimeout: globalThis.clearTimeout,
      });
      try {
        const postMessage = vi.fn();
        const dom = createStyleDom();
        const frameWithDom = {
          contentDocument: dom.doc,
          contentWindow: { postMessage, document: dom.doc },
        } as unknown as HTMLIFrameElement;

        const bridge = createPluginHostStyleBridge(frameWithDom, { theme: 'light' });
        expect(bridge).not.toBeNull();
        expect(dom.getStyleEl()).not.toBeNull();
        expect(postMessage).not.toHaveBeenCalled();

        const frameWithoutDom = {
          contentDocument: null,
          contentWindow: { postMessage },
        } as unknown as HTMLIFrameElement;
        expect(createPluginHostStyleBridge(frameWithoutDom, { theme: 'light' })).toBeNull();
        expect(postMessage).not.toHaveBeenCalled();
      } finally {
        vi.stubGlobal('window', originalWindow);
        vi.unstubAllGlobals();
      }
    }
  });

  it('reports failure when neither document nor contentWindow is available', () => {
    const iframe = {
      contentDocument: null,
      contentWindow: null,
      parentElement: null,
    } as unknown as HTMLIFrameElement;
    expect(createPluginHostStyleBridge(iframe, { theme: 'light' })).toBeNull();
  });

  it('renders the documented plugin-side stylesheet from the same dark-theme variables', () => {
    const message = buildPluginThemeMessage('dark');
    const style = buildPluginHostStyle('dark');

    expect(style).toContain('color-scheme: dark;');
    expect(message.variables['--app-bg']).toBe('#0a0a0a');
    expect(message.variables['--data-badge-success-text']).toBe('#4ade80');
    for (const [name, value] of Object.entries(message.variables)) {
      expect(style).toContain(`${name}: ${value};`);
    }
  });

  it('builds drawer-tab host context capabilities and locale payload accurately', () => {
    const localeMsg = buildPluginLocaleMessage('ru', 'ltr');
    expect(localeMsg).toEqual({
      type: PLUGIN_HOST_LOCALE_MESSAGE,
      version: PLUGIN_HOST_CONTEXT_PROTOCOL_VERSION,
      locale: 'ru',
      dir: 'ltr',
    });

    const ctxMsg = buildPluginHostContextMessage({
      theme: 'dark',
      locale: 'zh-CN',
      visualEffects: 'reduced',
      surface: 'drawer-tab',
      shell: 'full-bleed',
      nativeKit: true,
      plugin: { id: 'quota-ext', tabId: 'details' },
      account: {
        selectionKey: 'auth-1',
        fileName: 'codex.json',
        authIndex: '0',
        provider: 'codex',
        accountLabel: 'alice@example.com',
        status: 'active',
        disabled: false,
        runtimeOnly: false,
        quotaProvider: 'codex',
        quotaPluginId: 'quota-ext',
      },
      channelToken: 'tok-123',
    });

    expect(ctxMsg.capabilities).toEqual([
      'theme',
      'locale',
      'visual-effects',
      'native-ui',
      'ready-handshake',
      'resize',
      'actions',
    ]);
    expect(ctxMsg.account?.accountLabel).toBe('alice@example.com');
    expect(ctxMsg.channelToken).toBe('tok-123');
  });

  it('places host style first and native UI style immediately after it', () => {
    const { doc, headChildren } = createStyleDom();
    const other = { id: 'other', parentNode: null };
    const hostEl = doc.createElement('style') as unknown as HTMLElement;
    hostEl.id = 'cpamp-plugin-host-style';
    const nativeEl = doc.createElement('style') as unknown as HTMLElement;
    nativeEl.id = PLUGIN_NATIVE_UI_STYLE_ID;

    doc.head.insertBefore(other, null);
    placePluginHostStyle(doc as unknown as Document, hostEl);
    placePluginNativeUiStyle(doc as unknown as Document, hostEl, nativeEl);

    expect(headChildren[0]).toBe(hostEl);
    expect(headChildren[1]).toBe(nativeEl);
    expect(headChildren[2]).toBe(other);
  });
});

type ReactiveSubscription = {
  target: object;
  options: MutationObserverInit;
  observer: ReactiveMutationObserver;
};

class ReactiveMutationObserver {
  private readonly callback: MutationCallback;
  private readonly subscriptions = new Set<ReactiveSubscription>();
  private readonly queue: MutationRecord[] = [];
  private scheduled = false;
  static active = new Set<ReactiveSubscription>();

  constructor(callback: MutationCallback) {
    this.callback = callback;
  }

  observe(target: object, options: MutationObserverInit = {}): void {
    const sub: ReactiveSubscription = { target, options, observer: this };
    this.subscriptions.add(sub);
    ReactiveMutationObserver.active.add(sub);
  }

  disconnect(): void {
    for (const sub of this.subscriptions) {
      ReactiveMutationObserver.active.delete(sub);
    }
    this.subscriptions.clear();
    this.queue.length = 0;
  }

  takeRecords(): MutationRecord[] {
    return this.queue.splice(0);
  }

  enqueue(record: MutationRecord): void {
    this.queue.push(record);
    if (this.scheduled) return;
    this.scheduled = true;
    queueMicrotask(() => {
      this.scheduled = false;
      if (this.queue.length === 0) return;
      const batch = this.queue.splice(0);
      this.callback(batch, this as unknown as MutationObserver);
    });
  }

  static notifyAttribute(target: object, attributeName: string): void {
    for (const sub of ReactiveMutationObserver.active) {
      if (sub.target !== target || !sub.options.attributes) continue;
      if (
        sub.options.attributeFilter &&
        !sub.options.attributeFilter.includes(attributeName)
      ) {
        continue;
      }
      sub.observer.enqueue({
        type: 'attributes',
        target: target as Node,
        attributeName,
      } as MutationRecord);
    }
  }

  static notifyChildList(target: object): void {
    for (const sub of ReactiveMutationObserver.active) {
      if (sub.target !== target || !sub.options.childList) continue;
      sub.observer.enqueue({
        type: 'childList',
        target: target as Node,
      } as MutationRecord);
    }
  }
}

type ReactiveChild = {
  id?: string;
  textContent: string;
  parentNode: unknown;
  nextSibling?: unknown;
  remove?: () => void;
};

const createReactiveStyleDom = () => {
  const attrs = new Map<string, string>();
  const classes = new Set<string>();
  const headChildren: ReactiveChild[] = [];
  const styleElements = new Map<string, ReactiveChild & { id: string }>();
  let setAttributeCalls = 0;
  let textContentWrites = 0;
  let insertBeforeCalls = 0;

  const head = {
    get firstElementChild() {
      return headChildren[0] ?? null;
    },
    get firstChild() {
      return headChildren[0] ?? null;
    },
    removeChild: (el: ReactiveChild) => {
      const idx = headChildren.indexOf(el);
      if (idx >= 0) headChildren.splice(idx, 1);
      el.parentNode = null;
      ReactiveMutationObserver.notifyChildList(head);
      return el;
    },
    appendChild: (el: ReactiveChild) => head.insertBefore(el, null),
    insertBefore: (el: ReactiveChild, ref: unknown) => {
      insertBeforeCalls += 1;
      const existingIdx = headChildren.indexOf(el);
      if (existingIdx >= 0) headChildren.splice(existingIdx, 1);
      const refIdx = ref ? headChildren.indexOf(ref as ReactiveChild) : -1;
      if (refIdx >= 0) {
        headChildren.splice(refIdx, 0, el);
      } else {
        headChildren.push(el);
      }
      el.parentNode = head;
      ReactiveMutationObserver.notifyChildList(head);
      return el;
    },
  };

  const root = {
    setAttribute: (name: string, value: string) => {
      setAttributeCalls += 1;
      attrs.set(name, value);
      ReactiveMutationObserver.notifyAttribute(root, name);
    },
    getAttribute: (name: string) => attrs.get(name) ?? null,
    removeAttribute: (name: string) => {
      attrs.delete(name);
      ReactiveMutationObserver.notifyAttribute(root, name);
    },
    classList: {
      add: (cls: string) => {
        classes.add(cls);
        ReactiveMutationObserver.notifyAttribute(root, 'class');
      },
      toggle: (cls: string, force?: boolean) => {
        if (force === undefined) {
          if (classes.has(cls)) classes.delete(cls);
          else classes.add(cls);
        } else if (force) {
          classes.add(cls);
        } else {
          classes.delete(cls);
        }
        ReactiveMutationObserver.notifyAttribute(root, 'class');
      },
      contains: (cls: string) => classes.has(cls),
    },
    insertBefore: vi.fn(),
  };

  const doc = {
    head,
    documentElement: root,
    createElement: (tag: string) => {
      if (tag === 'style') {
        let rawText = '';
        let rawId = '';
        const el: ReactiveChild & { id: string } = {
          get id() {
            return rawId;
          },
          set id(nextId: string) {
            if (rawId) styleElements.delete(rawId);
            rawId = nextId;
            if (nextId) styleElements.set(nextId, el);
          },
          parentNode: null,
          get nextSibling() {
            const idx = headChildren.indexOf(el);
            return idx >= 0 ? (headChildren[idx + 1] ?? null) : null;
          },
          get textContent() {
            return rawText;
          },
          set textContent(next: string) {
            textContentWrites += 1;
            rawText = next;
          },
          remove: () => {
            head.removeChild(el);
          },
        };
        return el;
      }
      return { id: '', textContent: '', parentNode: null };
    },
    getElementById: (id: string) => {
      const candidate = styleElements.get(id);
      return candidate && headChildren.includes(candidate) ? candidate : null;
    },
  };

  return {
    doc,
    root,
    head,
    attrs,
    classes,
    headChildren,
    getStyleEl: () => doc.getElementById('cpamp-plugin-host-style'),
    getNativeUiStyleEl: () => doc.getElementById(PLUGIN_NATIVE_UI_STYLE_ID),
    getStats: () => ({ setAttributeCalls, textContentWrites, insertBeforeCalls }),
  };
};

const flushTicks = async (ticks = 4) => {
  for (let i = 0; i < ticks; i += 1) {
    await vi.advanceTimersByTimeAsync(1);
  }
};

const installReactiveDomGlobals = () => {
  const originalWindow = globalThis.window;
  const listeners = new Map<string, Set<EventListener>>();
  vi.useFakeTimers();
  ReactiveMutationObserver.active.clear();
  vi.stubGlobal('MutationObserver', ReactiveMutationObserver);
  vi.stubGlobal('document', { documentElement: {}, body: {} });
  vi.stubGlobal('window', {
    location: { origin: 'http://localhost:5173' },
    setTimeout: globalThis.setTimeout,
    clearTimeout: globalThis.clearTimeout,
    getComputedStyle: () => ({ length: 0, item: () => '', fontFamily: '' }),
    addEventListener: (type: string, handler: EventListener) => {
      const set = listeners.get(type) ?? new Set<EventListener>();
      set.add(handler);
      listeners.set(type, set);
    },
    removeEventListener: (type: string, handler: EventListener) => {
      listeners.get(type)?.delete(handler);
    },
    dispatchEvent: (event: Event) => {
      for (const handler of listeners.get(event.type) ?? []) {
        handler(event);
      }
      return true;
    },
  });
  return {
    listeners,
    cleanup: () => {
      ReactiveMutationObserver.active.clear();
      vi.useRealTimers();
      vi.stubGlobal('window', originalWindow);
      vi.unstubAllGlobals();
    },
  };
};

describe('plugin host style MutationObserver convergence, ready handshake, and circuit breaker', () => {
  it('converges in bounded calls on <head> mutations without re-posting identical payloads', async () => {
    const { cleanup } = installReactiveDomGlobals();
    try {
      const dom = createReactiveStyleDom();
      const postMessage = vi.fn();
      const iframe = {
        contentDocument: dom.doc,
        contentWindow: { postMessage, document: dom.doc },
      } as unknown as HTMLIFrameElement;

      const bridge = createPluginHostStyleBridge(iframe, {
        theme: 'light',
        nativeKit: true,
      });
      expect(bridge).not.toBeNull();
      expect(postMessage).toHaveBeenCalledTimes(3);
      const initialStats = dom.getStats();

      // 1. Plugin appends a <link> to <head>: host keeps styles ordered, zero duplicate postMessage.
      dom.head.appendChild({ id: 'plugin-link', textContent: '', parentNode: null });
      await flushTicks(5);
      expect(postMessage).toHaveBeenCalledTimes(3);
      expect(dom.getStats()).toEqual({
        ...initialStats,
        insertBeforeCalls: initialStats.insertBeforeCalls + 1,
      });

      // 2. Plugin prepends a <style> before host styles: both host & native UI styles restore to indices 0 and 1 cleanly.
      dom.head.insertBefore(
        { id: 'plugin-style', textContent: 'body{}', parentNode: null },
        dom.head.firstElementChild
      );
      await flushTicks(5);
      expect(postMessage).toHaveBeenCalledTimes(3);
      expect(dom.headChildren[0]?.id).toBe('cpamp-plugin-host-style');
      expect(dom.headChildren[1]?.id).toBe(PLUGIN_NATIVE_UI_STYLE_ID);
      expect(dom.getStats().setAttributeCalls).toBe(initialStats.setAttributeCalls);
      expect(dom.getStats().textContentWrites).toBe(initialStats.textContentWrites);

      bridge?.disconnect();
    } finally {
      cleanup();
    }
  });

  it('reacts immediately when plugin script toggles data-cpamp-ui="native" or data-cpamp-shell="contained"', async () => {
    const { cleanup } = installReactiveDomGlobals();
    try {
      const dom = createReactiveStyleDom();
      const postMessage = vi.fn();
      const onNativeUiDetected = vi.fn();
      const iframe = {
        contentDocument: dom.doc,
        contentWindow: { postMessage, document: dom.doc },
      } as unknown as HTMLIFrameElement;

      const bridge = createPluginHostStyleBridge(iframe, {
        theme: 'light',
        onNativeUiDetected,
      });
      expect(dom.getNativeUiStyleEl()).toBeNull();
      expect(onNativeUiDetected).toHaveBeenLastCalledWith(false, 'full-bleed');
      expect(postMessage).toHaveBeenCalledTimes(3);

      dom.root.setAttribute('data-cpamp-ui', 'native');
      dom.root.setAttribute('data-cpamp-shell', 'contained');
      await flushTicks(5);

      expect(dom.getNativeUiStyleEl()?.id).toBe(PLUGIN_NATIVE_UI_STYLE_ID);
      expect(dom.headChildren[0]?.id).toBe('cpamp-plugin-host-style');
      expect(dom.headChildren[1]?.id).toBe(PLUGIN_NATIVE_UI_STYLE_ID);
      expect(onNativeUiDetected).toHaveBeenLastCalledWith(true, 'contained');
      expect(postMessage).toHaveBeenCalledTimes(6);
      expect(postMessage.mock.calls[5][0]).toMatchObject({
        type: PLUGIN_HOST_CONTEXT_MESSAGE,
        nativeKit: true,
        shell: 'contained',
      });

      bridge?.dispose();
    } finally {
      cleanup();
    }
  });

  it('forces context repost on valid same-origin cpamp:plugin-ready message and ignores foreign sources', async () => {
    const { listeners, cleanup } = installReactiveDomGlobals();
    try {
      const dom = createReactiveStyleDom();
      const postMessage = vi.fn();
      const contentWindow = { postMessage, document: dom.doc };
      const iframe = {
        contentDocument: dom.doc,
        contentWindow,
      } as unknown as HTMLIFrameElement;

      const bridge = createPluginHostStyleBridge(iframe, { theme: 'light' });
      expect(postMessage).toHaveBeenCalledTimes(3);

      const messageHandlers = [...(listeners.get('message') ?? [])];
      expect(messageHandlers).toHaveLength(1);

      // Untrusted origin is ignored.
      messageHandlers[0]({
        type: 'message',
        origin: 'https://untrusted.example',
        source: contentWindow,
        data: { type: PLUGIN_READY_MESSAGE },
      } as unknown as MessageEvent);
      expect(postMessage).toHaveBeenCalledTimes(3);

      // Different source window is ignored.
      messageHandlers[0]({
        type: 'message',
        origin: 'http://localhost:5173',
        source: {},
        data: { type: PLUGIN_READY_MESSAGE },
      } as unknown as MessageEvent);
      expect(postMessage).toHaveBeenCalledTimes(3);

      // Matching same-origin iframe source triggers immediate repost.
      messageHandlers[0]({
        type: 'message',
        origin: 'http://localhost:5173',
        source: contentWindow,
        data: { type: PLUGIN_READY_MESSAGE },
      } as unknown as MessageEvent);
      expect(postMessage).toHaveBeenCalledTimes(6);

      bridge?.dispose();
      expect(listeners.get('message')?.size ?? 0).toBe(0);
    } finally {
      cleanup();
    }
  });

  it('trips the scheduleRefresh circuit breaker during <head> mutation storms and recovers after cooldown', async () => {
    const { cleanup } = installReactiveDomGlobals();
    try {
      const dom = createReactiveStyleDom();
      const postMessage = vi.fn();
      const iframe = {
        contentDocument: dom.doc,
        contentWindow: { postMessage, document: dom.doc },
      } as unknown as HTMLIFrameElement;

      const bridge = createPluginHostStyleBridge(iframe, { theme: 'light' });
      expect(bridge).not.toBeNull();
      const initialStats = dom.getStats();

      // Trigger 25 rapid mutations across microtasks/ticks within 1000ms.
      for (let step = 0; step < 25; step += 1) {
        dom.head.insertBefore(
          { id: `storm-${step}`, textContent: '', parentNode: null },
          dom.head.firstElementChild
        );
        await vi.advanceTimersByTimeAsync(1);
      }

      // First 20 storms restored #cpamp-plugin-host-style; remaining 5 were held off by backoff.
      // Total insertBeforeCalls = 25 (storm insertions) + <= 20 (restorations).
      expect(dom.getStats().insertBeforeCalls - initialStats.insertBeforeCalls).toBeLessThanOrEqual(
        45
      );

      // After the 1000ms cooldown timer fires, ordering converges cleanly back to index 0.
      await vi.advanceTimersByTimeAsync(1000);
      expect(dom.headChildren[0]?.id).toBe('cpamp-plugin-host-style');

      bridge?.disconnect();
    } finally {
      cleanup();
    }
  });

  it('converges cleanly across host theme toggles via bridge.refresh() without observer looping', async () => {
    const { cleanup } = installReactiveDomGlobals();
    try {
      const dom = createReactiveStyleDom();
      const postMessage = vi.fn();
      const iframe = {
        contentDocument: dom.doc,
        contentWindow: { postMessage, document: dom.doc },
      } as unknown as HTMLIFrameElement;

      const bridge = createPluginHostStyleBridge(iframe, { theme: 'light' });
      expect(bridge).not.toBeNull();
      await flushTicks(4);
      expect(postMessage).toHaveBeenCalledTimes(3);

      expect(bridge?.refresh({ theme: 'dark' })).toBe(true);
      await flushTicks(5);
      expect(postMessage).toHaveBeenCalledTimes(6);
      expect(dom.attrs.get('data-cpamp-plugin-host')).toBe('dark');
      expect(dom.attrs.get('data-theme')).toBe('dark');

      expect(bridge?.refresh({ theme: 'light' })).toBe(true);
      await flushTicks(5);
      expect(postMessage).toHaveBeenCalledTimes(9);
      expect(dom.attrs.get('data-cpamp-plugin-host')).toBe('light');
      expect(dom.attrs.get('data-theme')).toBe('white');

      bridge?.disconnect();
    } finally {
      cleanup();
    }
  });

  it('handles throwing postMessage, cross-origin contentDocument, and throwing DOM writes without unhandled errors', async () => {
    const { cleanup } = installReactiveDomGlobals();
    try {
      const blockedFrame = {
        contentWindow: {
          postMessage: () => {
            throw new DOMException('Blocked cross-origin postMessage', 'SecurityError');
          },
        },
      } as unknown as Record<string, unknown>;
      Object.defineProperty(blockedFrame, 'contentDocument', {
        get: () => {
          throw new DOMException('Blocked cross-origin document', 'SecurityError');
        },
      });
      expect(
        createPluginHostStyleBridge(blockedFrame as unknown as HTMLIFrameElement, {
          theme: 'light',
        })
      ).toBeNull();

      const dom = createReactiveStyleDom();
      const throwingPost = vi.fn(() => {
        throw new Error('postMessage failed');
      });
      let allowDocument = true;
      const transitioningFrame = {
        contentWindow: { postMessage: throwingPost, document: dom.doc },
      } as unknown as Record<string, unknown>;
      Object.defineProperty(transitioningFrame, 'contentDocument', {
        get: () => {
          if (!allowDocument) {
            throw new DOMException('Navigated cross-origin', 'SecurityError');
          }
          return dom.doc;
        },
      });

      const bridge = createPluginHostStyleBridge(
        transitioningFrame as unknown as HTMLIFrameElement,
        { theme: 'light' }
      );
      expect(bridge).not.toBeNull();

      dom.head.appendChild({ id: 'late-link', textContent: '', parentNode: null });
      allowDocument = false;
      Object.defineProperty(transitioningFrame.contentWindow as object, 'document', {
        get: () => {
          throw new DOMException('Navigated cross-origin', 'SecurityError');
        },
      });
      await flushTicks(4);

      const failingDom = createReactiveStyleDom();
      failingDom.root.setAttribute = () => {
        throw new DOMException('Detached DOM write', 'InvalidStateError');
      };
      const failingIframe = {
        contentDocument: failingDom.doc,
        contentWindow: { postMessage: throwingPost, document: failingDom.doc },
      } as unknown as HTMLIFrameElement;
      expect(createPluginHostStyleBridge(failingIframe, { theme: 'dark' })).toBeNull();

      bridge?.disconnect();
    } finally {
      cleanup();
    }
  });

  it('enforces isAllowedDocument fail-closed across initial attach, ready handshake, mutations, and refresh', async () => {
    const { listeners, cleanup } = installReactiveDomGlobals();
    try {
      const blockedDom = createReactiveStyleDom();
      const blockedPost = vi.fn();
      const blockedDetected = vi.fn();
      const blockedIframe = {
        contentDocument: blockedDom.doc,
        contentWindow: { postMessage: blockedPost, document: blockedDom.doc },
      } as unknown as HTMLIFrameElement;

      const blockedBridge = createPluginHostStyleBridge(blockedIframe, {
        theme: 'light',
        nativeKit: true,
        shell: 'contained',
        isAllowedDocument: () => false,
        onNativeUiDetected: blockedDetected,
      });
      expect(blockedBridge).toBeNull();
      expect(blockedDom.getStyleEl()).toBeNull();
      expect(blockedPost).not.toHaveBeenCalled();
      expect(blockedDetected).toHaveBeenCalledWith(false, 'full-bleed');

      const dom = createReactiveStyleDom();
      const postMessage = vi.fn();
      const onNativeUiDetected = vi.fn();
      const contentWindow = { postMessage, document: dom.doc };
      const iframe = {
        contentDocument: dom.doc,
        contentWindow,
      } as unknown as HTMLIFrameElement;
      let allowed = true;

      const bridge = createPluginHostStyleBridge(iframe, {
        theme: 'light',
        nativeKit: true,
        shell: 'contained',
        channelToken: 'tok-secret',
        isAllowedDocument: () => allowed,
        onNativeUiDetected,
      });
      expect(bridge).not.toBeNull();
      expect(postMessage).toHaveBeenCalledTimes(3);
      expect(ReactiveMutationObserver.active.size).toBeGreaterThan(0);

      // Simulate iframe navigating to a disallowed same-origin document.
      allowed = false;
      const messageHandlers = [...(listeners.get('message') ?? [])];
      expect(messageHandlers).toHaveLength(1);
      messageHandlers[0]({
        type: 'message',
        origin: 'http://localhost:5173',
        source: contentWindow,
        data: { type: PLUGIN_READY_MESSAGE },
      } as unknown as MessageEvent);

      expect(postMessage).toHaveBeenCalledTimes(3);
      expect(onNativeUiDetected).toHaveBeenLastCalledWith(false, 'full-bleed');
      expect(ReactiveMutationObserver.active.size).toBe(0);
      expect(bridge?.refresh({ theme: 'dark', nativeKit: true })).toBe(false);
      expect(dom.attrs.get('data-cpamp-plugin-host')).toBe('light');
      expect(postMessage).toHaveBeenCalledTimes(3);

      // Throwing guard must also fail closed.
      const throwingBridge = createPluginHostStyleBridge(
        {
          contentDocument: createReactiveStyleDom().doc,
          contentWindow: { postMessage: vi.fn() },
        } as unknown as HTMLIFrameElement,
        {
          theme: 'light',
          isAllowedDocument: () => {
            throw new Error('guard error');
          },
        }
      );
      expect(throwingBridge).toBeNull();

      bridge?.disconnect();
    } finally {
      cleanup();
    }
  });

  it('revokes host-applied nativeKit and shell on true->false and true->undefined while preserving plugin-authored attrs unless nativeKit is false', () => {
    const { cleanup } = installReactiveDomGlobals();
    try {
      // 1. Plain plugin document: host applies nativeKit=true & shell='contained',
      // then both transition to undefined (manifest removed) and then explicit false/full-bleed.
      const plainDom = createReactiveStyleDom();
      const plainPost = vi.fn();
      const plainDetected = vi.fn();
      const plainIframe = {
        contentDocument: plainDom.doc,
        contentWindow: { postMessage: plainPost, document: plainDom.doc },
      } as unknown as HTMLIFrameElement;

      const plainBridge = createPluginHostStyleBridge(plainIframe, {
        theme: 'light',
        nativeKit: true,
        shell: 'contained',
        onNativeUiDetected: plainDetected,
      });
      expect(plainDom.attrs.get('data-cpamp-ui')).toBe('native');
      expect(plainDom.attrs.get('data-cpamp-shell')).toBe('contained');
      expect(plainDom.getNativeUiStyleEl()).not.toBeNull();
      expect(plainDetected).toHaveBeenLastCalledWith(true, 'contained');

      // Omitting nativeKit & shell in refresh() clears previous manifest values.
      expect(plainBridge?.refresh({ theme: 'light' })).toBe(true);
      expect(plainDom.attrs.has('data-cpamp-ui')).toBe(false);
      expect(plainDom.attrs.has('data-cpamp-shell')).toBe(false);
      expect(plainDom.getNativeUiStyleEl()).toBeNull();
      expect(plainDetected).toHaveBeenLastCalledWith(false, 'full-bleed');

      // Re-enable and then explicitly revoke with nativeKit: false, shell: 'full-bleed'.
      expect(plainBridge?.refresh({ theme: 'light', nativeKit: true, shell: 'contained' })).toBe(true);
      expect(plainDom.getNativeUiStyleEl()).not.toBeNull();
      expect(plainBridge?.refresh({ theme: 'light', nativeKit: false, shell: 'full-bleed' })).toBe(
        true
      );
      expect(plainDom.attrs.has('data-cpamp-ui')).toBe(false);
      expect(plainDom.attrs.has('data-cpamp-shell')).toBe(false);
      expect(plainDom.getNativeUiStyleEl()).toBeNull();
      expect(plainDetected).toHaveBeenLastCalledWith(false, 'full-bleed');
      plainBridge?.disconnect();

      // 2. Plugin-authored document: <html data-cpamp-ui="native" data-cpamp-shell="contained">
      const authoredDom = createReactiveStyleDom();
      authoredDom.attrs.set('data-cpamp-ui', 'native');
      authoredDom.attrs.set('data-cpamp-shell', 'contained');
      const authoredDetected = vi.fn();
      const authoredIframe = {
        contentDocument: authoredDom.doc,
        contentWindow: { postMessage: vi.fn(), document: authoredDom.doc },
      } as unknown as HTMLIFrameElement;

      const authoredBridge = createPluginHostStyleBridge(authoredIframe, {
        theme: 'light',
        nativeKit: true,
        shell: 'contained',
        onNativeUiDetected: authoredDetected,
      });
      expect(authoredDetected).toHaveBeenLastCalledWith(true, 'contained');

      // Manifest removed (nativeKit -> undefined, shell -> undefined): plugin-authored attrs stay.
      expect(authoredBridge?.refresh({ theme: 'dark' })).toBe(true);
      expect(authoredDom.attrs.get('data-cpamp-ui')).toBe('native');
      expect(authoredDom.attrs.get('data-cpamp-shell')).toBe('contained');
      expect(authoredDom.getNativeUiStyleEl()).not.toBeNull();
      expect(authoredDetected).toHaveBeenLastCalledWith(true, 'contained');

      // Manifest explicitly disables nativeKit (nativeKit -> false): native UI is revoked.
      expect(authoredBridge?.refresh({ theme: 'dark', nativeKit: false })).toBe(true);
      expect(authoredDom.attrs.has('data-cpamp-ui')).toBe(false);
      expect(authoredDom.getNativeUiStyleEl()).toBeNull();
      expect(authoredDetected).toHaveBeenLastCalledWith(false, 'contained');
      authoredBridge?.disconnect();
    } finally {
      cleanup();
    }
  });
  it('includes bridge on cpamp:plugin-host-context and enforces gating, cooldown, forced pushes, and terminal statuses on cpamp:plugin-refresh-bridge', async () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-12-18T10:00:00.000Z'));
    const { listeners, cleanup } = installReactiveDomGlobals();
    try {
      const makeBridgeSnapshot = (gen: number, rev: number): PluginHostBridgeContext =>
        Object.freeze({
          version: 1 as const,
          mode: 'full-web' as const,
          pluginId: 'demo',
          managementBase: '/ctrl/api/v2/cpamp/v8/management',
          pluginConfigUrl: '/ctrl/api/v2/cpamp/v8/management/config/plugins/configs/demo',
          pluginRouteBase: '/ctrl/api/v2/cpamp/v8/management/plugin-routes/demo',
          runtimeGeneration: gen,
          artifactSha256: null,
          headers: Object.freeze({ 'X-CPA-Plugin-Generation': String(gen) }),
          managementRoutes: Object.freeze([
            Object.freeze({ method: 'GET', path: '/v0/management/demo/status' }),
          ]),
          credentials: 'omit' as const,
          capabilities: Object.freeze(['config', 'plugin-routes', 'host-request'] as const),
          bridgeRevision: rev,
        });

      const dom = createReactiveStyleDom();
      const postMessage = vi.fn();
      const contentWindow = { postMessage, document: dom.doc };
      const iframe = {
        contentDocument: dom.doc,
        contentWindow,
      } as unknown as HTMLIFrameElement;

      const bridgeV1 = makeBridgeSnapshot(1, 1);
      const bridgeV2 = makeBridgeSnapshot(2, 2);
      let nextRefreshResult: {
        outcome: 'ok' | 'revoked' | 'unavailable' | 'failed' | 'superseded';
        bridge?: PluginHostBridgeContext | null;
      } = { outcome: 'ok', bridge: bridgeV1 };
      const onRefreshBridge = vi.fn(async () => nextRefreshResult);

      const styleBridge = createPluginHostStyleBridge(iframe, {
        theme: 'light',
        channelToken: 'tok-abc',
        bridge: bridgeV1,
        onRefreshBridge,
      });
      expect(styleBridge).not.toBeNull();
      expect(postMessage.mock.calls[2]?.[0]).toMatchObject({
        type: PLUGIN_HOST_CONTEXT_MESSAGE,
        version: PLUGIN_HOST_CONTEXT_PROTOCOL_VERSION,
        bridge: bridgeV1,
      });
      postMessage.mockClear();

      const dispatchMsg = (data: unknown, overrides?: { origin?: string; source?: unknown }) => {
        const handlers = [...(listeners.get('message') ?? [])];
        for (const handler of handlers) {
          handler({
            type: 'message',
            origin: overrides?.origin ?? 'http://localhost:5173',
            source: overrides && 'source' in overrides ? overrides.source : contentWindow,
            data,
          } as unknown as MessageEvent);
        }
      };

      // Reject wrong origin, wrong source, wrong version, missing/wrong channelToken, missing requestId
      dispatchMsg(
        { type: PLUGIN_REFRESH_BRIDGE_MESSAGE, version: 1, requestId: 'bad-origin', channelToken: 'tok-abc' },
        { origin: 'https://other.example' }
      );
      dispatchMsg(
        { type: PLUGIN_REFRESH_BRIDGE_MESSAGE, version: 1, requestId: 'bad-source', channelToken: 'tok-abc' },
        { source: {} }
      );
      dispatchMsg({ type: PLUGIN_REFRESH_BRIDGE_MESSAGE, version: 2, requestId: 'bad-ver', channelToken: 'tok-abc' });
      dispatchMsg({ type: PLUGIN_REFRESH_BRIDGE_MESSAGE, version: 1, requestId: 'bad-tok', channelToken: 'wrong' });
      dispatchMsg({ type: PLUGIN_REFRESH_BRIDGE_MESSAGE, version: 1, requestId: '   ', channelToken: 'tok-abc' });
      expect(onRefreshBridge).not.toHaveBeenCalled();
      expect(postMessage).not.toHaveBeenCalled();

      // Unchanged refresh still posts correlated result (independent of fingerprint dedup) without extra context push
      dispatchMsg({
        type: PLUGIN_REFRESH_BRIDGE_MESSAGE,
        version: 1,
        requestId: 'req-unchanged',
        observedGeneration: 1,
        channelToken: 'tok-abc',
      });
      await Promise.resolve();
      await Promise.resolve();
      expect(onRefreshBridge).toHaveBeenCalledTimes(1);
      expect(onRefreshBridge).toHaveBeenLastCalledWith({ observedGeneration: 1 }, contentWindow);
      expect(postMessage).toHaveBeenCalledTimes(1);
      expect(postMessage.mock.calls[0]?.[0]).toEqual({
        type: PLUGIN_REFRESH_BRIDGE_RESULT_MESSAGE,
        version: 1,
        requestId: 'req-unchanged',
        channelToken: 'tok-abc',
        status: 'unchanged',
        bridge: bridgeV1,
      });

      // Within 3000ms cooldown -> immediate throttled reply without calling onRefreshBridge
      postMessage.mockClear();
      vi.advanceTimersByTime(1200);
      dispatchMsg({
        type: PLUGIN_REFRESH_BRIDGE_MESSAGE,
        version: 1,
        requestId: 'req-throttled',
        channelToken: 'tok-abc',
      });
      expect(onRefreshBridge).toHaveBeenCalledTimes(1);
      expect(postMessage).toHaveBeenCalledTimes(1);
      expect(postMessage.mock.calls[0]?.[0]).toEqual({
        type: PLUGIN_REFRESH_BRIDGE_RESULT_MESSAGE,
        version: 1,
        requestId: 'req-throttled',
        channelToken: 'tok-abc',
        status: 'throttled',
        retryAfterMs: 1800,
        bridge: bridgeV1,
      });

      // After cooldown -> updated bridge posts result AND forces cpamp:plugin-host-context push
      postMessage.mockClear();
      vi.advanceTimersByTime(2000);
      nextRefreshResult = { outcome: 'ok', bridge: bridgeV2 };
      dispatchMsg({
        type: PLUGIN_REFRESH_BRIDGE_MESSAGE,
        version: 1,
        requestId: 'req-updated',
        observedGeneration: 1,
        channelToken: 'tok-abc',
      });
      await Promise.resolve();
      await Promise.resolve();
      expect(postMessage.mock.calls[0]?.[0]).toEqual({
        type: PLUGIN_REFRESH_BRIDGE_RESULT_MESSAGE,
        version: 1,
        requestId: 'req-updated',
        channelToken: 'tok-abc',
        status: 'updated',
        bridge: bridgeV2,
      });
      expect(
        postMessage.mock.calls.some(
          ([msg]) => msg?.type === PLUGIN_HOST_CONTEXT_MESSAGE && msg?.bridge?.runtimeGeneration === 2
        )
      ).toBe(true);

      // Failed outcome preserves current bridge and echoes channelToken
      postMessage.mockClear();
      vi.advanceTimersByTime(3100);
      nextRefreshResult = { outcome: 'failed' };
      dispatchMsg({
        type: PLUGIN_REFRESH_BRIDGE_MESSAGE,
        version: 1,
        requestId: 'req-failed',
        channelToken: 'tok-abc',
      });
      await Promise.resolve();
      await Promise.resolve();
      expect(postMessage.mock.calls[0]?.[0]).toEqual({
        type: PLUGIN_REFRESH_BRIDGE_RESULT_MESSAGE,
        version: 1,
        requestId: 'req-failed',
        channelToken: 'tok-abc',
        status: 'failed',
        bridge: bridgeV2,
      });

      // Superseded outcome preserves current bridge and echoes channelToken
      postMessage.mockClear();
      vi.advanceTimersByTime(3100);
      nextRefreshResult = { outcome: 'superseded' };
      dispatchMsg({
        type: PLUGIN_REFRESH_BRIDGE_MESSAGE,
        version: 1,
        requestId: 'req-superseded',
        channelToken: 'tok-abc',
      });
      await Promise.resolve();
      await Promise.resolve();
      expect(postMessage.mock.calls[0]?.[0]).toEqual({
        type: PLUGIN_REFRESH_BRIDGE_RESULT_MESSAGE,
        version: 1,
        requestId: 'req-superseded',
        channelToken: 'tok-abc',
        status: 'superseded',
        bridge: bridgeV2,
      });

      // Unavailable outcome clears bridge to null and echoes channelToken
      postMessage.mockClear();
      vi.advanceTimersByTime(3100);
      nextRefreshResult = { outcome: 'unavailable', bridge: null };
      dispatchMsg({
        type: PLUGIN_REFRESH_BRIDGE_MESSAGE,
        version: 1,
        requestId: 'req-unavailable',
        channelToken: 'tok-abc',
      });
      await Promise.resolve();
      await Promise.resolve();
      expect(postMessage.mock.calls[0]?.[0]).toEqual({
        type: PLUGIN_REFRESH_BRIDGE_RESULT_MESSAGE,
        version: 1,
        requestId: 'req-unavailable',
        channelToken: 'tok-abc',
        status: 'unavailable',
        bridge: null,
      });

      // Revoked -> posts revoked result with bridge: null AND forces cpamp:plugin-host-context with bridge: null
      postMessage.mockClear();
      vi.advanceTimersByTime(3100);
      nextRefreshResult = { outcome: 'revoked', bridge: null };
      dispatchMsg({
        type: PLUGIN_REFRESH_BRIDGE_MESSAGE,
        version: 1,
        requestId: 'req-revoked',
        channelToken: 'tok-abc',
      });
      await Promise.resolve();
      await Promise.resolve();
      expect(postMessage.mock.calls[0]?.[0]).toEqual({
        type: PLUGIN_REFRESH_BRIDGE_RESULT_MESSAGE,
        version: 1,
        requestId: 'req-revoked',
        channelToken: 'tok-abc',
        status: 'revoked',
        bridge: null,
      });
      expect(
        postMessage.mock.calls.some(
          ([msg]) => msg?.type === PLUGIN_HOST_CONTEXT_MESSAGE && msg?.bridge === null
        )
      ).toBe(true);

      // Sticky revoked state takes priority over cooldown within < 3000ms
      postMessage.mockClear();
      vi.advanceTimersByTime(500);
      const callsBeforeStickyRevoke = onRefreshBridge.mock.calls.length;
      dispatchMsg({
        type: PLUGIN_REFRESH_BRIDGE_MESSAGE,
        version: 1,
        requestId: 'req-revoked-within-cooldown',
        channelToken: 'tok-abc',
      });
      expect(onRefreshBridge).toHaveBeenCalledTimes(callsBeforeStickyRevoke);
      expect(postMessage.mock.calls[0]?.[0]).toEqual({
        type: PLUGIN_REFRESH_BRIDGE_RESULT_MESSAGE,
        version: 1,
        requestId: 'req-revoked-within-cooldown',
        channelToken: 'tok-abc',
        status: 'revoked',
        bridge: null,
      });

      styleBridge?.disconnect();
    } finally {
      vi.useRealTimers();
      cleanup();
    }
  });

  it('handles cpamp:plugin-request with uniform gating, correlated responses, error replies, and document-identity guard', async () => {
    const { listeners, cleanup } = installReactiveDomGlobals();
    try {
      const dom = createReactiveStyleDom();
      const postMessage = vi.fn();
      const contentWindow: { postMessage: typeof postMessage; document: unknown } = {
        postMessage,
        document: dom.doc,
      };
      const mutableIframe: { contentDocument: unknown; contentWindow: typeof contentWindow } = {
        contentDocument: dom.doc,
        contentWindow,
      };
      const iframe = mutableIframe as unknown as HTMLIFrameElement;

      let resolvePending!: (resp: PluginHostBridgeResponse) => void;
      const mockResponse: PluginHostBridgeResponse = Object.freeze({
        ok: true,
        status: 200,
        statusText: 'OK',
        etag: '"v1"',
        contentType: 'application/json',
        headers: Object.freeze({ etag: '"v1"', 'content-type': 'application/json' }),
        body: '{"ok":true}',
        errorCode: null,
      });
      const onPluginRequest = vi
        .fn()
        .mockResolvedValueOnce(mockResponse)
        .mockRejectedValueOnce(new PluginHostBridgeError('route_not_declared', 'Route not declared'))
        .mockImplementationOnce(
          () =>
            new Promise<PluginHostBridgeResponse>((resolve) => {
              resolvePending = resolve;
            })
        );

      const styleBridge = createPluginHostStyleBridge(iframe, {
        theme: 'light',
        channelToken: 'tok-req',
        onPluginRequest,
      });
      postMessage.mockClear();

      const dispatchMsg = (data: unknown) => {
        const handlers = [...(listeners.get('message') ?? [])];
        for (const handler of handlers) {
          handler({
            type: 'message',
            origin: 'http://localhost:5173',
            source: contentWindow,
            data,
          } as unknown as MessageEvent);
        }
      };

      // Wrong channelToken ignored
      dispatchMsg({
        type: PLUGIN_REQUEST_MESSAGE,
        version: 1,
        requestId: 'r-bad-tok',
        channelToken: 'wrong',
        request: { target: 'config', method: 'GET' },
      });
      expect(onPluginRequest).not.toHaveBeenCalled();

      // Successful request -> correlated ok: true result
      dispatchMsg({
        type: PLUGIN_REQUEST_MESSAGE,
        version: 1,
        requestId: 'r-1',
        channelToken: 'tok-req',
        request: { target: 'config', method: 'GET' },
      });
      await Promise.resolve();
      await Promise.resolve();
      expect(onPluginRequest).toHaveBeenLastCalledWith(
        { target: 'config', method: 'GET' },
        contentWindow
      );
      expect(postMessage).toHaveBeenLastCalledWith(
        {
          type: PLUGIN_REQUEST_RESULT_MESSAGE,
          version: 1,
          requestId: 'r-1',
          channelToken: 'tok-req',
          ok: true,
          response: mockResponse,
        },
        'http://localhost:5173'
      );

      // Rejected request -> correlated ok: false structured error
      dispatchMsg({
        type: PLUGIN_REQUEST_MESSAGE,
        version: 1,
        requestId: 'r-2',
        channelToken: 'tok-req',
        request: { target: 'route', method: 'GET', path: '/unknown' },
      });
      await Promise.resolve();
      await Promise.resolve();
      expect(postMessage).toHaveBeenLastCalledWith(
        {
          type: PLUGIN_REQUEST_RESULT_MESSAGE,
          version: 1,
          requestId: 'r-2',
          channelToken: 'tok-req',
          ok: false,
          error: { code: 'route_not_declared', message: 'Route not declared' },
        },
        'http://localhost:5173'
      );

      // Document changes while request is in-flight -> stale reply suppressed
      postMessage.mockClear();
      dispatchMsg({
        type: PLUGIN_REQUEST_MESSAGE,
        version: 1,
        requestId: 'r-3',
        channelToken: 'tok-req',
        request: { target: 'config', method: 'GET' },
      });
      const nextDom = createReactiveStyleDom();
      mutableIframe.contentDocument = nextDom.doc;
      contentWindow.document = nextDom.doc;
      resolvePending(mockResponse);
      await Promise.resolve();
      await Promise.resolve();
      expect(postMessage).not.toHaveBeenCalled();

      styleBridge?.disconnect();
    } finally {
      cleanup();
    }
  });

  it('rejects padded/control requestIds, suppresses replies on channelToken rotation, fails closed on null initialDoc, guards backward clock jumps, and prioritizes revoked/unavailable over cooldown', async () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-12-18T12:00:00.000Z'));
    const { listeners, cleanup } = installReactiveDomGlobals();
    try {
      const dom = createReactiveStyleDom();
      const postMessage = vi.fn();
      const contentWindow: { postMessage: typeof postMessage; document: unknown } = {
        postMessage,
        document: dom.doc,
      };
      const mutableIframe: { contentDocument: unknown; contentWindow: typeof contentWindow } = {
        contentDocument: dom.doc,
        contentWindow,
      };
      const iframe = mutableIframe as unknown as HTMLIFrameElement;

      const bridgeV1: PluginHostBridgeContext = Object.freeze({
        version: 1,
        mode: 'full-web',
        pluginId: 'demo',
        managementBase: '/ctrl/api/v2/cpamp/v8/management',
        pluginConfigUrl: '/ctrl/api/v2/cpamp/v8/management/config/plugins/configs/demo',
        pluginRouteBase: '/ctrl/api/v2/cpamp/v8/management/plugin-routes/demo',
        runtimeGeneration: 1,
        artifactSha256: 'a'.repeat(64),
        managementRoutes: Object.freeze([]),
        headers: Object.freeze({}),
        credentials: 'same-origin',
        capabilities: Object.freeze(['config', 'plugin-routes', 'host-request'] as const),
        bridgeRevision: 1,
      });
      const dispatchMsg = (data: unknown) => {
        const handlers = [...(listeners.get('message') ?? [])];
        for (const handler of handlers) {
          handler({
            type: 'message',
            origin: 'http://localhost:5173',
            source: contentWindow,
            data,
          } as unknown as MessageEvent);
        }
      };

      // 1. Padded / control-character requestIds rejected on both refresh and request messages
      let resolvePendingRefresh!: (result: { outcome: 'ok'; bridge: PluginHostBridgeContext }) => void;
      let resolvePendingRequest!: (resp: PluginHostBridgeResponse) => void;
      let isRevokedFlag = false;
      const onRefreshBridge = vi.fn(
        () =>
          new Promise<{ outcome: 'ok'; bridge: PluginHostBridgeContext }>((resolve) => {
            resolvePendingRefresh = resolve;
          })
      );
      const onPluginRequest = vi.fn(
        () =>
          new Promise<PluginHostBridgeResponse>((resolve) => {
            resolvePendingRequest = resolve;
          })
      );

      const styleBridge = createPluginHostStyleBridge(iframe, {
        theme: 'light',
        channelToken: 'tok-1',
        bridge: bridgeV1,
        isRevoked: () => isRevokedFlag,
        onRefreshBridge,
        onPluginRequest,
      });
      postMessage.mockClear();

      for (const badId of [' r1 ', 'r1 ', ' r1', 'r1\n', 'r1\t', 'r1\u0000', '   ', '']) {
        dispatchMsg({
          type: PLUGIN_REFRESH_BRIDGE_MESSAGE,
          version: 1,
          requestId: badId,
          channelToken: 'tok-1',
        });
        dispatchMsg({
          type: PLUGIN_REQUEST_MESSAGE,
          version: 1,
          requestId: badId,
          channelToken: 'tok-1',
          request: { target: 'config', method: 'GET' },
        });
      }
      expect(onRefreshBridge).not.toHaveBeenCalled();
      expect(onPluginRequest).not.toHaveBeenCalled();
      expect(postMessage).not.toHaveBeenCalled();

      // 2. Token rotation while async refresh & request are in-flight suppresses stale replies
      dispatchMsg({
        type: PLUGIN_REFRESH_BRIDGE_MESSAGE,
        version: 1,
        requestId: 'inflight-refresh',
        channelToken: 'tok-1',
      });
      dispatchMsg({
        type: PLUGIN_REQUEST_MESSAGE,
        version: 1,
        requestId: 'inflight-req',
        channelToken: 'tok-1',
        request: { target: 'config', method: 'GET' },
      });
      styleBridge?.refresh({ channelToken: 'tok-2' });
      postMessage.mockClear();
      resolvePendingRefresh({ outcome: 'ok', bridge: bridgeV1 });
      resolvePendingRequest(
        Object.freeze({
          ok: true,
          status: 200,
          statusText: 'OK',
          etag: null,
          contentType: 'application/json',
          headers: Object.freeze({}),
          body: '{}',
          errorCode: null,
        })
      );
      await Promise.resolve();
      await Promise.resolve();
      expect(postMessage).not.toHaveBeenCalled();

      // 3. Backward wall-clock jump does not inflate retryAfterMs or throttle
      vi.setSystemTime(new Date('2026-12-18T11:50:00.000Z'));
      onRefreshBridge.mockResolvedValueOnce({ outcome: 'ok', bridge: bridgeV1 });
      dispatchMsg({
        type: PLUGIN_REFRESH_BRIDGE_MESSAGE,
        version: 1,
        requestId: 'after-clock-jump',
        channelToken: 'tok-2',
      });
      await Promise.resolve();
      await Promise.resolve();
      expect(postMessage).toHaveBeenLastCalledWith(
        {
          type: PLUGIN_REFRESH_BRIDGE_RESULT_MESSAGE,
          version: 1,
          requestId: 'after-clock-jump',
          channelToken: 'tok-2',
          status: 'unchanged',
          bridge: bridgeV1,
        },
        'http://localhost:5173'
      );

      // 4. Missing onRefreshBridge ('unavailable') takes priority over cooldown within < 3000ms
      postMessage.mockClear();
      vi.advanceTimersByTime(500);
      styleBridge?.refresh({ onRefreshBridge: undefined });
      postMessage.mockClear();
      dispatchMsg({
        type: PLUGIN_REFRESH_BRIDGE_MESSAGE,
        version: 1,
        requestId: 'unavail-in-cooldown',
        channelToken: 'tok-2',
      });
      expect(postMessage).toHaveBeenLastCalledWith(
        {
          type: PLUGIN_REFRESH_BRIDGE_RESULT_MESSAGE,
          version: 1,
          requestId: 'unavail-in-cooldown',
          channelToken: 'tok-2',
          status: 'unavailable',
          bridge: bridgeV1,
        },
        'http://localhost:5173'
      );

      // 5. isRevoked() takes priority over cooldown within < 3000ms
      styleBridge?.refresh({ onRefreshBridge });
      postMessage.mockClear();
      isRevokedFlag = true;
      dispatchMsg({
        type: PLUGIN_REFRESH_BRIDGE_MESSAGE,
        version: 1,
        requestId: 'revoked-in-cooldown',
        channelToken: 'tok-2',
      });
      expect(postMessage.mock.calls[0]?.[0]).toEqual({
        type: PLUGIN_REFRESH_BRIDGE_RESULT_MESSAGE,
        version: 1,
        requestId: 'revoked-in-cooldown',
        channelToken: 'tok-2',
        status: 'revoked',
        bridge: null,
      });

      styleBridge?.disconnect();

      // 6. initialDoc === null fails closed (neither handler runs nor reply posts)
      const nullDocPostMessage = vi.fn();
      const nullDocWin: { postMessage: typeof nullDocPostMessage; document: null } = {
        postMessage: nullDocPostMessage,
        document: null,
      };
      const nullDocIframe = {
        contentDocument: null,
        contentWindow: nullDocWin,
      } as unknown as HTMLIFrameElement;
      const nullDocRefresh = vi.fn(async () => ({ outcome: 'ok' as const, bridge: bridgeV1 }));
      const nullDocRequest = vi.fn();
      const nullDocBridge = createPluginHostStyleBridge(nullDocIframe, {
        theme: 'light',
        onRefreshBridge: nullDocRefresh,
        onPluginRequest: nullDocRequest,
      });
      nullDocPostMessage.mockClear();

      for (const handler of [...(listeners.get('message') ?? [])]) {
        handler({
          type: 'message',
          origin: 'http://localhost:5173',
          source: nullDocWin,
          data: { type: PLUGIN_REFRESH_BRIDGE_MESSAGE, version: 1, requestId: 'null-doc-1' },
        } as unknown as MessageEvent);
        handler({
          type: 'message',
          origin: 'http://localhost:5173',
          source: nullDocWin,
          data: {
            type: PLUGIN_REQUEST_MESSAGE,
            version: 1,
            requestId: 'null-doc-2',
            request: { target: 'config', method: 'GET' },
          },
        } as unknown as MessageEvent);
      }
      await Promise.resolve();
      await Promise.resolve();
      expect(nullDocRefresh).not.toHaveBeenCalled();
      expect(nullDocRequest).not.toHaveBeenCalled();
      expect(nullDocPostMessage).not.toHaveBeenCalled();
      nullDocBridge?.disconnect();
    } finally {
      vi.useRealTimers();
      cleanup();
    }
  });
  it('forwards callback-returned throttled status and retryAfterMs without extending local postMessage cooldown', async () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-12-20T12:00:00.000Z'));
    const { listeners, cleanup } = installReactiveDomGlobals();
    try {
      const dom = createReactiveStyleDom();
      const postMessage = vi.fn();
      const contentWindow = { postMessage, document: dom.doc };
      const iframe = {
        contentDocument: dom.doc,
        contentWindow,
      } as unknown as HTMLIFrameElement;
      const bridgeV1: PluginHostBridgeContext = Object.freeze({
        version: 1 as const,
        mode: 'full-web' as const,
        pluginId: 'demo',
        managementBase: '/ctrl/api/v2/cpamp/v8/management',
        pluginConfigUrl: '/ctrl/api/v2/cpamp/v8/management/config/plugins/configs/demo',
        pluginRouteBase: '/ctrl/api/v2/cpamp/v8/management/plugin-routes/demo',
        runtimeGeneration: 1,
        artifactSha256: null,
        headers: Object.freeze({ 'X-CPA-Plugin-Generation': '1' }),
        managementRoutes: Object.freeze([]),
        credentials: 'omit' as const,
        capabilities: Object.freeze(['config', 'plugin-routes', 'host-request'] as const),
        bridgeRevision: 1,
      });

      let callIndex = 0;
      const onRefreshBridge = vi.fn(async () => {
        callIndex += 1;
        if (callIndex === 1) {
          return { outcome: 'throttled' as const, retryAfterMs: 1500, bridge: bridgeV1 };
        }
        return { outcome: 'ok' as const, bridge: bridgeV1 };
      });

      const styleBridge = createPluginHostStyleBridge(iframe, {
        theme: 'light',
        channelToken: 'tok-throttle',
        bridge: bridgeV1,
        onRefreshBridge,
      });
      postMessage.mockClear();

      const dispatchMsg = (requestId: string) => {
        for (const handler of [...(listeners.get('message') ?? [])]) {
          handler({
            type: 'message',
            origin: 'http://localhost:5173',
            source: contentWindow,
            data: {
              type: PLUGIN_REFRESH_BRIDGE_MESSAGE,
              version: 1,
              requestId,
              channelToken: 'tok-throttle',
            },
          } as unknown as MessageEvent);
        }
      };

      dispatchMsg('req-1');
      await Promise.resolve();
      await Promise.resolve();
      expect(postMessage.mock.calls[0]?.[0]).toEqual({
        type: PLUGIN_REFRESH_BRIDGE_RESULT_MESSAGE,
        version: 1,
        requestId: 'req-1',
        channelToken: 'tok-throttle',
        status: 'throttled',
        retryAfterMs: 1500,
        bridge: bridgeV1,
      });

      // 1500ms later (less than 3000ms), lastRefreshBridgeAt was restored so handler IS invoked
      postMessage.mockClear();
      vi.advanceTimersByTime(1500);
      dispatchMsg('req-2');
      await Promise.resolve();
      await Promise.resolve();
      expect(onRefreshBridge).toHaveBeenCalledTimes(2);
      expect(postMessage.mock.calls[0]?.[0]).toEqual({
        type: PLUGIN_REFRESH_BRIDGE_RESULT_MESSAGE,
        version: 1,
        requestId: 'req-2',
        channelToken: 'tok-throttle',
        status: 'unchanged',
        bridge: bridgeV1,
      });

      styleBridge?.disconnect();
    } finally {
      vi.useRealTimers();
      cleanup();
    }
  });
});
