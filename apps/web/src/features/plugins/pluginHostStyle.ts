import type { VisualEffectsMode } from '@/types';
import {
  PLUGIN_NATIVE_UI_CSS,
  PLUGIN_NATIVE_UI_STYLE_ID,
  PLUGIN_NATIVE_UI_VERSION,
} from './pluginNativeUiCss';
import type { PluginCatalogRefreshOutcome } from '@/stores/usePluginCatalogStore';
import {
  isPlainRecord,
  isPluginHostBridgeSemanticallyEqual,
  PluginHostBridgeError,
  type PluginHostBridgeContext,
  type PluginHostBridgeRequest,
  type PluginHostBridgeResponse,
} from './pluginHostBridgeRegistry';

export type PluginHostTheme = 'light' | 'dark';
export type PluginHostVisualEffects = VisualEffectsMode;
export type PluginHostSurface = 'page' | 'drawer-tab';
export type PluginHostShell = 'full-bleed' | 'contained';
export type PluginHostCapability =
  | 'theme'
  | 'locale'
  | 'visual-effects'
  | 'native-ui'
  | 'ready-handshake'
  | 'resize'
  | 'actions';

export interface PluginHostPluginContext {
  id: string;
  menuIndex?: number;
  tabId?: string;
}

export interface PluginHostAccountContext {
  selectionKey: string;
  fileName: string;
  authIndex: string;
  provider: string;
  accountLabel: string;
  status?: string;
  disabled: boolean;
  runtimeOnly: boolean;
  quotaProvider?: string;
  quotaPluginId?: string;
}

export type PluginRefreshBridgeStatus =
  | 'updated'
  | 'unchanged'
  | 'throttled'
  | 'revoked'
  | 'unavailable'
  | 'failed'
  | 'superseded';

export interface PluginRefreshBridgeCallbackResult {
  outcome: PluginCatalogRefreshOutcome | 'throttled';
  retryAfterMs?: number;
  bridge?: PluginHostBridgeContext | null;
}

export interface PluginHostStyleOptions {
  theme: PluginHostTheme;
  locale?: string;
  dir?: 'ltr' | 'rtl' | string;
  visualEffects?: PluginHostVisualEffects | string;
  surface?: PluginHostSurface;
  shell?: PluginHostShell;
  nativeKit?: boolean;
  plugin?: PluginHostPluginContext | null;
  account?: PluginHostAccountContext | null;
  channelToken?: string;
  isAllowedDocument?: (iframe: HTMLIFrameElement) => boolean;
  isRevoked?: () => boolean;
  onNativeUiDetected?: (active: boolean, shell: PluginHostShell) => void;
  bridge?: PluginHostBridgeContext | null;
  onRefreshBridge?: (
    detail: { observedGeneration?: number },
    targetWindow: Window
  ) => Promise<PluginRefreshBridgeCallbackResult> | PluginRefreshBridgeCallbackResult;
  onPluginRequest?: (
    request: PluginHostBridgeRequest,
    targetWindow: Window
  ) => Promise<PluginHostBridgeResponse>;
}
export interface PluginHostStyleBridge {
  refresh: (options?: Partial<PluginHostStyleOptions>) => boolean;
  disconnect: () => void;
  dispose: () => void;
}

// Official CPAMC-compatible plugin pages run same-origin without an iframe
// sandbox. Theme synchronization therefore injects host CSS custom properties
// and theme attributes directly into the same-origin iframe document while
// continuing to emit postMessage theme & host-context updates.
export const PLUGIN_HOST_THEME_MESSAGE = 'cpamp:plugin-theme';
export const PLUGIN_HOST_LOCALE_MESSAGE = 'cpamp:plugin-locale';
export const PLUGIN_HOST_CONTEXT_MESSAGE = 'cpamp:plugin-host-context';
export const PLUGIN_READY_MESSAGE = 'cpamp:plugin-ready';
export const PLUGIN_REFRESH_BRIDGE_MESSAGE = 'cpamp:plugin-refresh-bridge';
export const PLUGIN_REFRESH_BRIDGE_RESULT_MESSAGE = 'cpamp:plugin-refresh-bridge-result';
export const PLUGIN_REQUEST_MESSAGE = 'cpamp:plugin-request';
export const PLUGIN_REQUEST_RESULT_MESSAGE = 'cpamp:plugin-request-result';
export const PLUGIN_HOST_THEME_PROTOCOL_VERSION = 1;
export const PLUGIN_HOST_CONTEXT_PROTOCOL_VERSION = 1;

const PLUGIN_HOST_STYLE_ID = 'cpamp-plugin-host-style';
const PLUGIN_HOST_ATTR = 'data-cpamp-plugin-host';
const PLUGIN_HOST_ROOT_CLASS = 'cpamp-plugin-host';
const DEFAULT_HOST_FONT_FAMILY =
  "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'Roboto', 'Oxygen', 'Ubuntu', 'Cantarell', 'Fira Sans', 'Droid Sans', 'Helvetica Neue', sans-serif";
const DEFAULT_HOST_FONT_MONO =
  "ui-monospace, 'SF Mono', SFMono-Regular, Menlo, Consolas, monospace";

const REFRESH_CIRCUIT_WINDOW_MS = 1000;
const REFRESH_CIRCUIT_MAX_COUNT = 20;
const REFRESH_CIRCUIT_BACKOFF_MS = 1000;
const REFRESH_BRIDGE_COOLDOWN_MS = 3000;
const MAX_PROTOCOL_REQUEST_ID_LENGTH = 128;

const SHARED_STYLE_FALLBACKS: Record<string, string> = {
  '--font-family': DEFAULT_HOST_FONT_FAMILY,
  '--font-mono': DEFAULT_HOST_FONT_MONO,
  '--app-radius-lg': '20px',
  '--app-radius-md': '12px',
  '--app-radius-sm': '8px',
  '--app-radius-xs': '6px',
  '--app-radius-pill': '9999px',
  '--control-height-md': '36px',
  '--control-height-sm': '32px',
  '--control-height-xs': '28px',
  '--app-gap': '20px',
  '--app-card-padding': '24px',
  '--app-blur': '14px',
  '--glass-blur': 'var(--app-blur)',
  '--glass-backdrop-filter': 'blur(var(--glass-blur))',
  '--glass-shadow': 'none',
  '--bg-primary': 'var(--app-surface)',
  '--bg-secondary': 'var(--app-bg)',
  '--bg-tertiary': 'var(--app-surface-muted)',
  '--text-primary': 'var(--app-text-primary)',
  '--text-secondary': 'var(--app-text-regular)',
  '--text-tertiary': 'var(--app-text-muted)',
  '--border-color': 'var(--app-border)',
  '--focus-bg': 'color-mix(in srgb, var(--primary-color) 6%, var(--bg-primary))',
  '--focus-border': 'color-mix(in srgb, var(--primary-color) 28%, var(--border-color))',
  '--focus-inset': 'color-mix(in srgb, var(--primary-color) 22%, transparent)',
};

const LIGHT_STYLE_FALLBACKS: Record<string, string> = {
  ...SHARED_STYLE_FALLBACKS,
  '--app-bg': '#eff2f7',
  '--app-surface': 'rgba(255, 255, 255, 0.9)',
  '--app-surface-strong': '#ffffff',
  '--app-surface-muted': 'rgba(255, 255, 255, 0.62)',
  '--app-border': 'rgba(15, 23, 42, 0.08)',
  '--app-text-primary': '#2c3e50',
  '--app-text-regular': '#5f6c7b',
  '--app-text-muted': '#8b95a6',
  '--app-accent': '#3b82f6',
  '--app-accent-soft': 'rgba(59, 130, 246, 0.12)',
  '--app-specular-highlight': 'inset 0 1px 0 rgba(255, 255, 255, 0.65)',
  '--surface-subtle': '#f6faff',
  '--surface-subtle-hover': '#f1f7fe',
  '--surface-subtle-strong': '#eef6ff',
  '--border-subtle': '#d8e5f2',
  '--border-subtle-dashed': '#d3e1ef',
  '--glass-bg': '#ffffff',
  '--glass-bg-secondary': 'rgba(255, 255, 255, 0.58)',
  '--glass-border': 'rgba(255, 255, 255, 0.6)',
  '--floating-shadow-sm': '0 8px 24px rgba(0, 0, 0, 0.14)',
  '--floating-shadow-md': '0 12px 28px rgba(15, 23, 42, 0.16)',
  '--floating-shadow-lg':
    '0 16px 32px rgba(15, 23, 42, 0.14), 0 0 0 1px color-mix(in srgb, var(--primary-color) 8%, transparent)',
  '--app-input-bg': 'rgba(255, 255, 255, 0.62)',
  '--app-input-bg-focus': '#ffffff',
  '--app-input-border': 'rgba(15, 23, 42, 0.12)',
  '--app-input-border-focus': '#3b82f6',
  '--border-hover': 'rgba(59, 130, 246, 0.28)',
  '--primary-color': '#3b82f6',
  '--primary-text': '#2563eb',
  '--primary-hover': '#60a5fa',
  '--primary-active': '#2563eb',
  '--primary-solid': '#2563eb',
  '--primary-contrast': '#ffffff',
  '--danger-color': '#ef4444',
  '--danger-solid': '#dc2626',
  '--warning-color': '#f59e0b',
  '--success-color': '#22c55e',
  '--data-badge-success-text': '#16a34a',
  '--data-badge-success-bg': '#f0fdf4',
  '--data-badge-success-border': '#bbf7d0',
  '--data-badge-warning-text': '#d97706',
  '--data-badge-warning-bg': '#fffbeb',
  '--data-badge-warning-border': '#fde68a',
  '--data-badge-danger-text': '#dc2626',
  '--data-badge-danger-bg': '#fef2f2',
  '--data-badge-danger-border': '#fecaca',
  '--data-badge-info-text': '#2563eb',
  '--data-badge-info-bg': '#eff6ff',
  '--data-badge-info-border': '#bfdbfe',
  '--data-badge-neutral-text': '#475569',
  '--data-badge-neutral-bg': '#f8fafc',
  '--data-badge-neutral-border': '#cbd5e1',
};

const DARK_STYLE_FALLBACKS: Record<string, string> = {
  ...SHARED_STYLE_FALLBACKS,
  '--app-bg': '#0a0a0a',
  '--app-surface': 'rgba(24, 28, 40, 0.9)',
  '--app-surface-strong': '#1b1f2a',
  '--app-surface-muted': 'rgba(255, 255, 255, 0.08)',
  '--app-border': 'rgba(255, 255, 255, 0.08)',
  '--app-text-primary': '#e5e5e5',
  '--app-text-regular': '#bcbcbc',
  '--app-text-muted': '#94a3b8',
  '--app-accent': '#60a5fa',
  '--app-accent-soft': 'rgba(96, 165, 250, 0.18)',
  '--app-specular-highlight': 'inset 0 1px 0 rgba(255, 255, 255, 0.06)',
  '--surface-subtle': 'rgba(255, 255, 255, 0.06)',
  '--surface-subtle-hover': 'rgba(96, 165, 250, 0.12)',
  '--surface-subtle-strong': 'rgba(96, 165, 250, 0.16)',
  '--border-subtle': 'rgba(255, 255, 255, 0.1)',
  '--border-subtle-dashed': 'rgba(255, 255, 255, 0.14)',
  '--glass-bg': 'rgba(24, 28, 40, 0.72)',
  '--glass-bg-secondary': 'rgba(255, 255, 255, 0.08)',
  '--glass-border': 'rgba(255, 255, 255, 0.1)',
  '--floating-shadow-sm':
    '0 8px 24px rgba(0, 0, 0, 0.32), 0 0 0 1px rgb(255 255 255 / 0.06)',
  '--floating-shadow-md':
    '0 12px 28px rgba(0, 0, 0, 0.4), 0 0 0 1px rgb(255 255 255 / 0.08)',
  '--floating-shadow-lg':
    '0 16px 32px rgba(0, 0, 0, 0.42), 0 0 0 1px color-mix(in srgb, var(--primary-color) 14%, transparent)',
  '--app-input-bg': '#1b1f2a',
  '--app-input-bg-focus': '#1b1f2a',
  '--app-input-border': 'rgba(255, 255, 255, 0.12)',
  '--app-input-border-focus': '#60a5fa',
  '--border-hover': 'rgba(96, 165, 250, 0.4)',
  '--primary-color': '#60a5fa',
  '--primary-text': '#60a5fa',
  '--primary-hover': '#93c5fd',
  '--primary-active': '#60a5fa',
  '--primary-solid': '#60a5fa',
  '--primary-contrast': '#0b1324',
  '--danger-color': '#f87171',
  '--danger-solid': '#f87171',
  '--warning-color': '#fbbf24',
  '--success-color': '#4ade80',
  '--data-badge-success-text': '#4ade80',
  '--data-badge-success-bg': 'rgba(74, 222, 128, 0.14)',
  '--data-badge-success-border': 'rgba(74, 222, 128, 0.24)',
  '--data-badge-warning-text': '#fbbf24',
  '--data-badge-warning-bg': 'rgba(251, 191, 36, 0.14)',
  '--data-badge-warning-border': 'rgba(251, 191, 36, 0.24)',
  '--data-badge-danger-text': '#f87171',
  '--data-badge-danger-bg': 'rgba(248, 113, 113, 0.14)',
  '--data-badge-danger-border': 'rgba(248, 113, 113, 0.24)',
  '--data-badge-info-text': '#60a5fa',
  '--data-badge-info-bg': 'rgba(96, 165, 250, 0.14)',
  '--data-badge-info-border': 'rgba(96, 165, 250, 0.24)',
  '--data-badge-neutral-text': '#94a3b8',
  '--data-badge-neutral-bg': 'rgba(148, 163, 184, 0.12)',
  '--data-badge-neutral-border': 'rgba(148, 163, 184, 0.2)',
};

const HOST_STYLE_FALLBACKS: Record<PluginHostTheme, Record<string, string>> = {
  light: LIGHT_STYLE_FALLBACKS,
  dark: DARK_STYLE_FALLBACKS,
};

const CUSTOM_PROPERTY_NAME_RE = /^--[a-zA-Z0-9-_]+$/;

const DISALLOWED_CSS_VALUE_RE = /[;{}\r\n\f\0]|@import|\/\*|\*\/|<\/style/i;

const sanitizeCssValue = (raw: string): string => {
  if (typeof raw !== 'string') return '';
  const trimmed = raw.trim();
  if (!trimmed) return '';
  if (DISALLOWED_CSS_VALUE_RE.test(trimmed)) {
    return '';
  }
  return trimmed;
};

const normalizeLocale = (value?: string): string => {
  if (typeof value !== 'string') return 'en';
  const trimmed = value.trim();
  return trimmed || 'en';
};

const normalizeVisualEffects = (value?: string): PluginHostVisualEffects =>
  value?.trim().toLowerCase() === 'reduced' ? 'reduced' : 'full';

const normalizeShell = (value?: PluginHostShell): PluginHostShell =>
  value === 'contained' ? 'contained' : 'full-bleed';

const sanitizePluginContext = (
  plugin?: PluginHostPluginContext | null
): PluginHostPluginContext | null => {
  if (!plugin || typeof plugin.id !== 'string' || !plugin.id.trim()) return null;
  return {
    id: plugin.id.trim(),
    ...(typeof plugin.menuIndex === 'number' && Number.isInteger(plugin.menuIndex)
      ? { menuIndex: plugin.menuIndex }
      : {}),
    ...(typeof plugin.tabId === 'string' && plugin.tabId.trim()
      ? { tabId: plugin.tabId.trim() }
      : {}),
  };
};

const sanitizeAccountContext = (
  account?: PluginHostAccountContext | null
): PluginHostAccountContext | null => {
  if (!account || typeof account.selectionKey !== 'string') return null;
  return {
    selectionKey: account.selectionKey,
    fileName: typeof account.fileName === 'string' ? account.fileName : '',
    authIndex: typeof account.authIndex === 'string' ? account.authIndex : '',
    provider: typeof account.provider === 'string' ? account.provider : '',
    accountLabel: typeof account.accountLabel === 'string' ? account.accountLabel : '',
    ...(typeof account.status === 'string' ? { status: account.status } : {}),
    disabled: Boolean(account.disabled),
    runtimeOnly: Boolean(account.runtimeOnly),
    ...(typeof account.quotaProvider === 'string' && account.quotaProvider
      ? { quotaProvider: account.quotaProvider }
      : {}),
    ...(typeof account.quotaPluginId === 'string' && account.quotaPluginId
      ? { quotaPluginId: account.quotaPluginId }
      : {}),
  };
};

const collectHostVariables = (
  theme: PluginHostTheme = 'light',
  visualEffects: PluginHostVisualEffects = 'full'
): Record<string, string> => {
  const vars: Record<string, string> = {
    ...(theme === 'dark' ? HOST_STYLE_FALLBACKS.dark : HOST_STYLE_FALLBACKS.light),
  };

  if (visualEffects === 'reduced') {
    vars['--glass-backdrop-filter'] = 'none';
    vars['--glass-bg'] = vars['--app-surface-strong'];
    vars['--glass-border'] = vars['--app-border'];
    vars['--app-surface'] = vars['--app-surface-strong'];
  }

  if (typeof window === 'undefined' || typeof document === 'undefined') {
    return vars;
  }

  try {
    if (document.body) {
      const bodyComputed = window.getComputedStyle(document.body);
      const rawFont =
        bodyComputed && typeof bodyComputed.fontFamily === 'string'
          ? sanitizeCssValue(bodyComputed.fontFamily)
          : '';
      if (rawFont) {
        vars['--font-family'] = rawFont;
      }
    }
  } catch {
    // Ignore unreadable computed body styles in partial/mocked DOMs.
  }

  try {
    if (document.documentElement) {
      const computed = window.getComputedStyle(document.documentElement);
      if (computed && typeof computed.length === 'number') {
        for (let index = 0; index < computed.length; index += 1) {
          const propertyName = computed.item(index);
          if (!CUSTOM_PROPERTY_NAME_RE.test(propertyName)) continue;

          const rawValue = computed.getPropertyValue(propertyName);
          const value = typeof rawValue === 'string' ? sanitizeCssValue(rawValue) : '';
          if (value) {
            vars[propertyName] = value;
          }
        }
      }
    }
  } catch {
    // Ignore unreadable computed root styles.
  }

  return vars;
};

export interface PluginHostThemeMessage {
  type: typeof PLUGIN_HOST_THEME_MESSAGE;
  version: number;
  theme: PluginHostTheme;
  themeAttribute: 'dark' | 'white';
  hostAttribute: typeof PLUGIN_HOST_ATTR;
  locale: string;
  variables: Record<string, string>;
}

export interface PluginHostLocaleMessage {
  type: typeof PLUGIN_HOST_LOCALE_MESSAGE;
  version: number;
  locale: string;
  dir: 'ltr' | 'rtl';
}

export interface PluginHostContextMessage {
  type: typeof PLUGIN_HOST_CONTEXT_MESSAGE;
  version: number;
  theme: PluginHostTheme;
  locale: string;
  dir: 'ltr' | 'rtl';
  visualEffects: PluginHostVisualEffects;
  surface: PluginHostSurface;
  shell: PluginHostShell;
  nativeKit: boolean;
  plugin: PluginHostPluginContext | null;
  account: PluginHostAccountContext | null;
  channelToken: string | null;
  capabilities: PluginHostCapability[];
  bridge: PluginHostBridgeContext | null;
}

export interface PluginRefreshBridgeResultMessage {
  type: typeof PLUGIN_REFRESH_BRIDGE_RESULT_MESSAGE;
  version: number;
  requestId: string;
  channelToken?: string;
  status: PluginRefreshBridgeStatus;
  retryAfterMs?: number;
  bridge: PluginHostBridgeContext | null;
}

export interface PluginRequestResultMessage {
  type: typeof PLUGIN_REQUEST_RESULT_MESSAGE;
  version: number;
  requestId: string;
  channelToken?: string;
  ok: boolean;
  response?: PluginHostBridgeResponse;
  error?: {
    code: string;
    message: string;
  };
}

export const buildPluginThemeMessage = (
  theme: PluginHostTheme,
  locale?: string,
  visualEffects?: string
): PluginHostThemeMessage => ({
  type: PLUGIN_HOST_THEME_MESSAGE,
  version: PLUGIN_HOST_THEME_PROTOCOL_VERSION,
  theme,
  themeAttribute: theme === 'dark' ? 'dark' : 'white',
  hostAttribute: PLUGIN_HOST_ATTR,
  locale: normalizeLocale(locale),
  variables: collectHostVariables(theme, normalizeVisualEffects(visualEffects)),
});

export const buildPluginLocaleMessage = (
  locale?: string,
  dir?: string
): PluginHostLocaleMessage => ({
  type: PLUGIN_HOST_LOCALE_MESSAGE,
  version: PLUGIN_HOST_CONTEXT_PROTOCOL_VERSION,
  locale: normalizeLocale(locale),
  dir: dir?.trim().toLowerCase() === 'rtl' ? 'rtl' : 'ltr',
});

export const buildPluginHostContextMessage = (
  options: PluginHostStyleOptions & {
    detectedNativeKit?: boolean;
    detectedShell?: PluginHostShell;
  }
): PluginHostContextMessage => {
  const surface: PluginHostSurface =
    options.surface === 'drawer-tab' ? 'drawer-tab' : 'page';
  const shell = options.detectedShell ?? normalizeShell(options.shell);
  const nativeKit =
    options.detectedNativeKit !== undefined
      ? options.detectedNativeKit
      : Boolean(options.nativeKit);
  const capabilities: PluginHostCapability[] = [
    'theme',
    'locale',
    'visual-effects',
    'native-ui',
    'ready-handshake',
    ...(surface === 'drawer-tab' ? (['resize', 'actions'] as const) : []),
  ];

  return {
    type: PLUGIN_HOST_CONTEXT_MESSAGE,
    version: PLUGIN_HOST_CONTEXT_PROTOCOL_VERSION,
    theme: options.theme,
    locale: normalizeLocale(options.locale),
    dir: options.dir?.trim().toLowerCase() === 'rtl' ? 'rtl' : 'ltr',
    visualEffects: normalizeVisualEffects(options.visualEffects),
    surface,
    shell,
    nativeKit,
    plugin: sanitizePluginContext(options.plugin),
    account: sanitizeAccountContext(options.account),
    channelToken:
      typeof options.channelToken === 'string' && options.channelToken.trim()
        ? options.channelToken.trim()
        : null,
    capabilities,
    bridge: options.bridge ?? null,
  };
};

export const buildPluginHostStyle = (
  theme: PluginHostTheme,
  options?: { selfTheme?: boolean; visualEffects?: string }
) => {
  const declarations = Object.entries(
    collectHostVariables(theme, normalizeVisualEffects(options?.visualEffects))
  )
    .filter(([name]) => CUSTOM_PROPERTY_NAME_RE.test(name))
    .sort(([left], [right]) => left.localeCompare(right))
    .flatMap(([name, value]) => {
      const safeValue = sanitizeCssValue(value);
      return safeValue ? [`    ${name}: ${safeValue};`] : [];
    })
    .join('\n');

  const colorSchemeLine = options?.selfTheme
    ? ''
    : `\n    color-scheme: ${theme === 'dark' ? 'dark' : 'light'};`;
  return `@layer cpamp-base {\n  :root {\n${declarations}${colorSchemeLine}\n  }\n}`;
};

const readFrameDocument = (iframe: HTMLIFrameElement): Document | null => {
  try {
    return iframe.contentDocument || iframe.contentWindow?.document || null;
  } catch {
    return null;
  }
};

const getOrCreateHead = (doc: Document): HTMLHeadElement | null => {
  if (doc.head) return doc.head;
  const root = doc.documentElement;
  if (!root) return null;
  const head = doc.createElement('head');
  root.insertBefore(head, root.firstChild);
  return head;
};

export const placePluginHostStyle = (doc: Document, styleEl: HTMLElement): boolean => {
  const head = getOrCreateHead(doc);
  if (!head) return false;
  if (styleEl.parentNode !== head || head.firstElementChild !== styleEl) {
    head.insertBefore(styleEl, head.firstChild);
  }
  return true;
};

export const placePluginNativeUiStyle = (
  doc: Document,
  hostStyleEl: HTMLElement,
  nativeStyleEl: HTMLElement
): boolean => {
  const head = getOrCreateHead(doc);
  if (!head) return false;
  const nextSibling = hostStyleEl.nextSibling;
  const isAlreadyAfterHost =
    nativeStyleEl.parentNode === head &&
    (nextSibling !== undefined ? nextSibling === nativeStyleEl : true);
  if (!isAlreadyAfterHost) {
    head.insertBefore(nativeStyleEl, nextSibling ?? null);
  }
  return true;
};

const hasNativeUiOptOutMeta = (doc: Document): boolean => {
  try {
    if (typeof doc.querySelectorAll === 'function') {
      const metas = doc.querySelectorAll('meta[name="cpamp-native-ui"]');
      for (const meta of Array.from(metas)) {
        const content = meta?.getAttribute?.('content');
        if (typeof content === 'string' && content.trim().toLowerCase() === 'off') {
          return true;
        }
      }
      return false;
    }
    if (typeof doc.querySelector === 'function') {
      const meta = doc.querySelector('meta[name="cpamp-native-ui"]');
      const content = meta?.getAttribute?.('content');
      return typeof content === 'string' && content.trim().toLowerCase() === 'off';
    }
  } catch {
    // Ignore querySelector failures on partial/detached documents.
  }
  return false;
};

const removeElementSafely = (el: HTMLElement | null) => {
  if (!el) return;
  if (typeof el.remove === 'function') {
    el.remove();
    return;
  }
  el.parentNode?.removeChild?.(el);
};

const setAttributeIfChanged = (el: HTMLElement, name: string, value: string) => {
  if (el.getAttribute(name) !== value) {
    el.setAttribute(name, value);
  }
};

const removeAttributeIfPresent = (el: HTMLElement, name: string) => {
  if (el.getAttribute(name) !== null && typeof el.removeAttribute === 'function') {
    el.removeAttribute(name);
  }
};

interface DocumentAuthoringState {
  authoredNativeUi: boolean;
  authoredShell: 'contained' | null;
  hostAppliedNativeUi: boolean;
  hostAppliedShell: boolean;
}

const documentAuthoringStates = new WeakMap<Document, DocumentAuthoringState>();

const getOrCaptureDocumentAuthoringState = (
  doc: Document,
  root: HTMLElement
): DocumentAuthoringState => {
  const existing = documentAuthoringStates.get(doc);
  if (existing) return existing;
  const captured: DocumentAuthoringState = {
    authoredNativeUi: root.getAttribute('data-cpamp-ui')?.trim().toLowerCase() === 'native',
    authoredShell:
      root.getAttribute('data-cpamp-shell')?.trim().toLowerCase() === 'contained'
        ? 'contained'
        : null,
    hostAppliedNativeUi: false,
    hostAppliedShell: false,
  };
  documentAuthoringStates.set(doc, captured);
  return captured;
};

export const createPluginHostStyleBridge = (
  iframe: HTMLIFrameElement,
  options: PluginHostStyleOptions
): PluginHostStyleBridge | null => {
  let currentOptions: PluginHostStyleOptions = { ...options };
  let observer: MutationObserver | null = null;
  let observedDoc: Document | null = null;
  let refreshTimer = 0;
  let syncing = false;
  let disconnected = false;
  let lastPostedFingerprint: string | null = null;
  let lastDetectedUi: { active: boolean; shell: PluginHostShell } | null = null;
  let resolvedNativeKit = Boolean(options.nativeKit);
  let resolvedShell: PluginHostShell = normalizeShell(options.shell);

  let refreshWindowStart = 0;
  let refreshCountInWindow = 0;
  let circuitBackoffUntil = 0;
  let lastRefreshBridgeAt: number | null = null;
  let refreshRevoked = false;
  const clearRefreshTimer = () => {
    if (!refreshTimer) return;
    if (typeof window !== 'undefined' && typeof window.clearTimeout === 'function') {
      window.clearTimeout(refreshTimer);
    }
    refreshTimer = 0;
  };

  const getTargetOrigin = (): string | null => {
    if (typeof window === 'undefined') return null;
    try {
      const origin = window.location?.origin;
      return typeof origin === 'string' && origin && origin !== 'null' ? origin : null;
    } catch {
      return null;
    }
  };

  const isDocumentAllowed = (): boolean => {
    const guard = currentOptions.isAllowedDocument;
    if (typeof guard !== 'function') return true;
    try {
      return guard(iframe) === true;
    } catch {
      return false;
    }
  };

  const disconnectObserver = () => {
    try {
      observer?.disconnect();
    } catch {
      // Ignore observer teardown errors on detached or navigated documents.
    }
    observer = null;
    observedDoc = null;
  };

  const emitNativeUiDetection = (active: boolean, shell: PluginHostShell) => {
    resolvedNativeKit = active;
    resolvedShell = shell;
    if (
      lastDetectedUi &&
      lastDetectedUi.active === active &&
      lastDetectedUi.shell === shell
    ) {
      return;
    }
    lastDetectedUi = { active, shell };
    try {
      currentOptions.onNativeUiDetected?.(active, shell);
    } catch {
      // Ignore listener errors so host styling remains intact.
    }
  };

  const rejectDisallowedDocument = () => {
    clearRefreshTimer();
    disconnectObserver();
    lastPostedFingerprint = null;
    emitNativeUiDetection(false, 'full-bleed');
  };

  const post = (postOptions?: { force?: boolean }): boolean => {
    if (disconnected) return false;
    if (!isDocumentAllowed()) {
      rejectDisallowedDocument();
      return false;
    }
    const targetOrigin = getTargetOrigin();
    if (targetOrigin === null) {
      return false;
    }
    try {
      const target = iframe.contentWindow;
      if (!target) return false;

      const themeMessage = buildPluginThemeMessage(
        currentOptions.theme,
        currentOptions.locale,
        currentOptions.visualEffects
      );
      const localeMessage = buildPluginLocaleMessage(currentOptions.locale, currentOptions.dir);
      const contextMessage = buildPluginHostContextMessage({
        ...currentOptions,
        detectedNativeKit: resolvedNativeKit,
        detectedShell: resolvedShell,
      });

      const fingerprint = JSON.stringify([themeMessage, localeMessage, contextMessage]);
      if (!postOptions?.force && lastPostedFingerprint === fingerprint) {
        return true;
      }

      target.postMessage(themeMessage, targetOrigin);
      target.postMessage(localeMessage, targetOrigin);
      target.postMessage(contextMessage, targetOrigin);
      lastPostedFingerprint = fingerprint;
      return true;
    } catch {
      return false;
    }
  };

  const ensureStyle = (): boolean => {
    if (disconnected) return false;
    if (!isDocumentAllowed()) {
      rejectDisallowedDocument();
      return false;
    }
    try {
      const doc = readFrameDocument(iframe);
      if (!doc?.documentElement) {
        disconnectObserver();
        resolvedNativeKit = Boolean(currentOptions.nativeKit);
        resolvedShell = normalizeShell(currentOptions.shell);
        return false;
      }
      const head = getOrCreateHead(doc);
      if (!head) {
        disconnectObserver();
        resolvedNativeKit = Boolean(currentOptions.nativeKit);
        resolvedShell = normalizeShell(currentOptions.shell);
        return false;
      }

      let detectedActive = false;
      let detectedShell: PluginHostShell = normalizeShell(currentOptions.shell);

      syncing = true;
      try {
        const root = doc.documentElement;
        const docState = getOrCaptureDocumentAuthoringState(doc, root);
        const locale = normalizeLocale(currentOptions.locale);
        const visualEffects = normalizeVisualEffects(currentOptions.visualEffects);
        const surface: PluginHostSurface =
          currentOptions.surface === 'drawer-tab' ? 'drawer-tab' : 'page';
        const selfTheme = root.getAttribute('data-cpamp-theme')?.trim().toLowerCase() === 'self';
        const optedOut = hasNativeUiOptOutMeta(doc);

        if (root.getAttribute(PLUGIN_HOST_ATTR) !== currentOptions.theme) {
          root.setAttribute(PLUGIN_HOST_ATTR, currentOptions.theme);
        }
        if (!selfTheme) {
          const themeAttribute = currentOptions.theme === 'dark' ? 'dark' : 'white';
          if (root.getAttribute('data-theme') !== themeAttribute) {
            root.setAttribute('data-theme', themeAttribute);
          }
          const isDark = currentOptions.theme === 'dark';
          if (root.classList.contains('theme-dark') !== isDark) {
            root.classList.toggle('theme-dark', isDark);
          }
          if (root.classList.contains('theme-light') !== !isDark) {
            root.classList.toggle('theme-light', !isDark);
          }
        }
        if (!root.classList.contains(PLUGIN_HOST_ROOT_CLASS)) {
          root.classList.add(PLUGIN_HOST_ROOT_CLASS);
        }

        setAttributeIfChanged(root, 'lang', locale);
        setAttributeIfChanged(root, 'data-cpamp-locale', locale);
        setAttributeIfChanged(root, 'data-visual-effects', visualEffects);
        setAttributeIfChanged(root, 'data-cpamp-surface', surface);
        setAttributeIfChanged(root, 'data-cpamp-ui-version', PLUGIN_NATIVE_UI_VERSION);

        const currentDomUi = root.getAttribute('data-cpamp-ui')?.trim().toLowerCase();
        if (optedOut || currentOptions.nativeKit === false) {
          detectedActive = false;
          if (currentDomUi === 'native') {
            removeAttributeIfPresent(root, 'data-cpamp-ui');
          }
          docState.hostAppliedNativeUi = false;
        } else if (currentOptions.nativeKit === true) {
          if (currentDomUi !== 'native') {
            setAttributeIfChanged(root, 'data-cpamp-ui', 'native');
            docState.hostAppliedNativeUi = true;
          }
          detectedActive = true;
        } else {
          if (docState.hostAppliedNativeUi && !docState.authoredNativeUi) {
            if (currentDomUi === 'native') {
              removeAttributeIfPresent(root, 'data-cpamp-ui');
            }
            docState.hostAppliedNativeUi = false;
          }
          detectedActive =
            root.getAttribute('data-cpamp-ui')?.trim().toLowerCase() === 'native';
        }

        const domShell = root.getAttribute('data-cpamp-shell')?.trim().toLowerCase();
        if (currentOptions.shell === 'contained') {
          if (domShell !== 'contained') {
            setAttributeIfChanged(root, 'data-cpamp-shell', 'contained');
            docState.hostAppliedShell = true;
          }
          detectedShell = 'contained';
        } else if (currentOptions.shell === 'full-bleed') {
          if (domShell === 'contained') {
            removeAttributeIfPresent(root, 'data-cpamp-shell');
          }
          docState.hostAppliedShell = false;
          detectedShell = 'full-bleed';
        } else {
          if (docState.hostAppliedShell && docState.authoredShell !== 'contained') {
            if (domShell === 'contained') {
              removeAttributeIfPresent(root, 'data-cpamp-shell');
            }
            docState.hostAppliedShell = false;
          }
          detectedShell =
            root.getAttribute('data-cpamp-shell')?.trim().toLowerCase() === 'contained'
              ? 'contained'
              : 'full-bleed';
        }

        let hostStyleEl = doc.getElementById(PLUGIN_HOST_STYLE_ID);
        if (!hostStyleEl) {
          hostStyleEl = doc.createElement('style');
          hostStyleEl.id = PLUGIN_HOST_STYLE_ID;
        }

        const nextText = buildPluginHostStyle(currentOptions.theme, {
          selfTheme,
          visualEffects,
        });
        if (hostStyleEl.textContent !== nextText) {
          hostStyleEl.textContent = nextText;
        }
        placePluginHostStyle(doc, hostStyleEl);

        const existingNativeStyleEl = doc.getElementById(PLUGIN_NATIVE_UI_STYLE_ID);
        if (detectedActive && !optedOut) {
          let nativeStyleEl = existingNativeStyleEl;
          if (!nativeStyleEl) {
            nativeStyleEl = doc.createElement('style');
            nativeStyleEl.id = PLUGIN_NATIVE_UI_STYLE_ID;
          }
          if (nativeStyleEl.textContent !== PLUGIN_NATIVE_UI_CSS) {
            nativeStyleEl.textContent = PLUGIN_NATIVE_UI_CSS;
          }
          placePluginNativeUiStyle(doc, hostStyleEl, nativeStyleEl);
        } else if (existingNativeStyleEl) {
          removeElementSafely(existingNativeStyleEl);
        }

        observeDocument(doc, head);
      } finally {
        try {
          observer?.takeRecords();
        } catch {
          // Ignore takeRecords errors on detached or navigated documents.
        } finally {
          syncing = false;
        }
      }

      emitNativeUiDetection(detectedActive, detectedShell);
      return true;
    } catch {
      disconnectObserver();
      resolvedNativeKit = Boolean(currentOptions.nativeKit);
      resolvedShell = normalizeShell(currentOptions.shell);
      return false;
    }
  };

  const scheduleRefresh = () => {
    if (disconnected || syncing || refreshTimer) return;
    if (typeof window === 'undefined' || typeof window.setTimeout !== 'function') return;

    const now = Date.now();
    if (now < circuitBackoffUntil) {
      return;
    }
    if (now - refreshWindowStart >= REFRESH_CIRCUIT_WINDOW_MS) {
      refreshWindowStart = now;
      refreshCountInWindow = 0;
    }
    refreshCountInWindow += 1;
    if (refreshCountInWindow > REFRESH_CIRCUIT_MAX_COUNT) {
      circuitBackoffUntil = now + REFRESH_CIRCUIT_BACKOFF_MS;
      refreshTimer = window.setTimeout(() => {
        refreshTimer = 0;
        if (disconnected) return;
        if (!isDocumentAllowed()) {
          rejectDisallowedDocument();
          return;
        }
        refreshWindowStart = Date.now();
        refreshCountInWindow = 0;
        circuitBackoffUntil = 0;
        ensureStyle();
        post();
      }, REFRESH_CIRCUIT_BACKOFF_MS);
      return;
    }

    refreshTimer = window.setTimeout(() => {
      refreshTimer = 0;
      if (disconnected) return;
      if (!isDocumentAllowed()) {
        rejectDisallowedDocument();
        return;
      }
      ensureStyle();
      post();
    }, 0);
  };

  const observeDocument = (doc: Document, head: HTMLHeadElement) => {
    if (typeof MutationObserver === 'undefined') return;
    if (observedDoc === doc && observer) return;

    disconnectObserver();
    observedDoc = doc;
    observer = new MutationObserver(() => {
      if (syncing || disconnected) return;
      scheduleRefresh();
    });
    if (doc.documentElement) {
      observer.observe(doc.documentElement, {
        attributes: true,
        attributeFilter: [
          'class',
          'data-theme',
          PLUGIN_HOST_ATTR,
          'data-cpamp-ui',
          'data-cpamp-shell',
          'data-cpamp-theme',
        ],
      });
    }
    observer.observe(head, { childList: true });
  };

  const readProtocolRequestId = (record: Record<string, unknown>): string | null => {
    if (
      !Object.prototype.hasOwnProperty.call(record, 'version') ||
      record.version !== PLUGIN_HOST_CONTEXT_PROTOCOL_VERSION
    ) {
      return null;
    }
    if (!Object.prototype.hasOwnProperty.call(record, 'requestId')) {
      return null;
    }
    const rawId = record.requestId;
    if (typeof rawId !== 'string') return null;
    if (
      rawId.length === 0 ||
      rawId.length > MAX_PROTOCOL_REQUEST_ID_LENGTH ||
      rawId.trim() !== rawId
    ) {
      return null;
    }
    for (let index = 0; index < rawId.length; index += 1) {
      const code = rawId.charCodeAt(index);
      if (code < 0x20 || code === 0x7f) return null;
    }
    return rawId;
  };

  const matchesExpectedChannelToken = (record: Record<string, unknown>): boolean => {
    const expectedToken =
      typeof currentOptions.channelToken === 'string' ? currentOptions.channelToken.trim() : '';
    if (!expectedToken) return true;
    return (
      Object.prototype.hasOwnProperty.call(record, 'channelToken') &&
      typeof record.channelToken === 'string' &&
      record.channelToken === expectedToken
    );
  };

  const isSessionRevoked = (): boolean => {
    if (refreshRevoked) return true;
    const check = currentOptions.isRevoked;
    if (typeof check === 'function') {
      try {
        return check() === true;
      } catch {
        return true;
      }
    }
    return false;
  };

  const isAsyncReplyTargetValid = (
    targetWin: Window,
    expectedOrigin: string,
    initialDoc: Document | null,
    initialChannelToken: string
  ): boolean => {
    if (disconnected || iframe.contentWindow !== targetWin) return false;
    if (getTargetOrigin() !== expectedOrigin) return false;
    if (!isDocumentAllowed()) {
      rejectDisallowedDocument();
      return false;
    }
    if (initialDoc === null || readFrameDocument(iframe) !== initialDoc) return false;
    const liveChannelToken =
      typeof currentOptions.channelToken === 'string' ? currentOptions.channelToken.trim() : '';
    if (liveChannelToken !== initialChannelToken) return false;
    return true;
  };

  const handleRefreshBridgeMessage = (
    record: Record<string, unknown>,
    targetWin: Window,
    expectedOrigin: string
  ) => {
    if (!isDocumentAllowed()) {
      rejectDisallowedDocument();
      return;
    }
    if (!matchesExpectedChannelToken(record)) {
      return;
    }
    const requestId = readProtocolRequestId(record);
    if (!requestId) {
      return;
    }

    const initialDoc = readFrameDocument(iframe);
    if (initialDoc === null) {
      return;
    }
    const initialChannelToken =
      typeof currentOptions.channelToken === 'string' ? currentOptions.channelToken.trim() : '';
    const tokenField = initialChannelToken ? { channelToken: initialChannelToken } : {};
    const prevBridge = currentOptions.bridge ?? null;

    if (isSessionRevoked()) {
      refreshRevoked = true;
      currentOptions = { ...currentOptions, bridge: null };
      try {
        targetWin.postMessage(
          {
            type: PLUGIN_REFRESH_BRIDGE_RESULT_MESSAGE,
            version: PLUGIN_HOST_CONTEXT_PROTOCOL_VERSION,
            requestId,
            ...tokenField,
            status: 'revoked',
            bridge: null,
          } satisfies PluginRefreshBridgeResultMessage,
          expectedOrigin
        );
      } catch {
        return;
      }
      if (prevBridge !== null) {
        post({ force: true });
      }
      return;
    }

    const refreshHandler = currentOptions.onRefreshBridge;
    if (typeof refreshHandler !== 'function') {
      try {
        targetWin.postMessage(
          {
            type: PLUGIN_REFRESH_BRIDGE_RESULT_MESSAGE,
            version: PLUGIN_HOST_CONTEXT_PROTOCOL_VERSION,
            requestId,
            ...tokenField,
            status: 'unavailable',
            bridge: currentOptions.bridge ?? null,
          } satisfies PluginRefreshBridgeResultMessage,
          expectedOrigin
        );
      } catch {
        // Ignore postMessage failures on detached frames.
      }
      return;
    }

    const now = Date.now();
    if (lastRefreshBridgeAt !== null && now < lastRefreshBridgeAt) {
      lastRefreshBridgeAt = null;
    }
    if (lastRefreshBridgeAt !== null && now - lastRefreshBridgeAt < REFRESH_BRIDGE_COOLDOWN_MS) {
      const retryAfterMs = Math.max(1, REFRESH_BRIDGE_COOLDOWN_MS - (now - lastRefreshBridgeAt));
      try {
        targetWin.postMessage(
          {
            type: PLUGIN_REFRESH_BRIDGE_RESULT_MESSAGE,
            version: PLUGIN_HOST_CONTEXT_PROTOCOL_VERSION,
            requestId,
            ...tokenField,
            status: 'throttled',
            retryAfterMs,
            bridge: currentOptions.bridge ?? null,
          } satisfies PluginRefreshBridgeResultMessage,
          expectedOrigin
        );
      } catch {
        // Ignore postMessage failures on detached frames.
      }
      return;
    }

    const previousRefreshBridgeAt = lastRefreshBridgeAt;
    lastRefreshBridgeAt = now;
    const rawObservedGeneration = Object.prototype.hasOwnProperty.call(record, 'observedGeneration')
      ? record.observedGeneration
      : undefined;
    const observedGeneration =
      typeof rawObservedGeneration === 'number' &&
      Number.isSafeInteger(rawObservedGeneration) &&
      rawObservedGeneration > 0
        ? rawObservedGeneration
        : undefined;

    void (async () => {
      let result: PluginRefreshBridgeCallbackResult;
      try {
        result = await refreshHandler({ observedGeneration }, targetWin);
      } catch {
        result = { outcome: 'failed' };
      }
      if (result.outcome === 'throttled' && lastRefreshBridgeAt === now) {
        lastRefreshBridgeAt = previousRefreshBridgeAt;
      }

      if (!isAsyncReplyTargetValid(targetWin, expectedOrigin, initialDoc, initialChannelToken)) {
        return;
      }

      const hasExplicitBridge = Object.prototype.hasOwnProperty.call(result, 'bridge');
      const nextBridge = hasExplicitBridge ? (result.bridge ?? null) : (currentOptions.bridge ?? null);
      let status: PluginRefreshBridgeStatus;
      let replyBridge: PluginHostBridgeContext | null;
      let replyRetryAfterMs: number | undefined;

      if (result.outcome === 'revoked') {
        refreshRevoked = true;
        status = 'revoked';
        replyBridge = null;
        currentOptions = { ...currentOptions, bridge: null };
      } else if (result.outcome === 'unavailable') {
        status = 'unavailable';
        replyBridge = null;
        currentOptions = { ...currentOptions, bridge: null };
      } else if (result.outcome === 'throttled') {
        status = 'throttled';
        replyBridge = hasExplicitBridge ? (result.bridge ?? null) : (currentOptions.bridge ?? null);
        if (hasExplicitBridge && result.bridge) {
          currentOptions = { ...currentOptions, bridge: result.bridge };
        }
        replyRetryAfterMs =
          typeof result.retryAfterMs === 'number' &&
          Number.isFinite(result.retryAfterMs) &&
          result.retryAfterMs > 0
            ? result.retryAfterMs
            : REFRESH_BRIDGE_COOLDOWN_MS;
      } else if (result.outcome === 'failed') {
        status = 'failed';
        replyBridge = currentOptions.bridge ?? null;
      } else if (result.outcome === 'superseded') {
        status = 'superseded';
        replyBridge = currentOptions.bridge ?? null;
      } else if (nextBridge === null) {
        status = 'unavailable';
        replyBridge = null;
        currentOptions = { ...currentOptions, bridge: null };
      } else {
        const generationChangedForCaller =
          observedGeneration !== undefined &&
          nextBridge.runtimeGeneration !== observedGeneration;
        const semanticallyChanged = !isPluginHostBridgeSemanticallyEqual(prevBridge, nextBridge);
        status = semanticallyChanged || generationChangedForCaller ? 'updated' : 'unchanged';
        replyBridge = nextBridge;
        currentOptions = { ...currentOptions, bridge: nextBridge };
      }

      try {
        targetWin.postMessage(
          {
            type: PLUGIN_REFRESH_BRIDGE_RESULT_MESSAGE,
            version: PLUGIN_HOST_CONTEXT_PROTOCOL_VERSION,
            requestId,
            ...tokenField,
            status,
            ...(replyRetryAfterMs !== undefined ? { retryAfterMs: replyRetryAfterMs } : {}),
            bridge: replyBridge,
          } satisfies PluginRefreshBridgeResultMessage,
          expectedOrigin
        );
      } catch {
        return;
      }

      if (status === 'updated' || status === 'revoked') {
        post({ force: true });
      }
    })();
  };

  const handlePluginRequestMessage = (
    record: Record<string, unknown>,
    targetWin: Window,
    expectedOrigin: string
  ) => {
    if (!isDocumentAllowed()) {
      rejectDisallowedDocument();
      return;
    }
    if (!matchesExpectedChannelToken(record)) {
      return;
    }
    const requestId = readProtocolRequestId(record);
    if (!requestId) {
      return;
    }

    const initialDoc = readFrameDocument(iframe);
    if (initialDoc === null) {
      return;
    }
    const initialChannelToken =
      typeof currentOptions.channelToken === 'string' ? currentOptions.channelToken.trim() : '';
    const tokenField = initialChannelToken ? { channelToken: initialChannelToken } : {};

    const requestHandler = currentOptions.onPluginRequest;
    if (typeof requestHandler !== 'function') {
      try {
        targetWin.postMessage(
          {
            type: PLUGIN_REQUEST_RESULT_MESSAGE,
            version: PLUGIN_HOST_CONTEXT_PROTOCOL_VERSION,
            requestId,
            ...tokenField,
            ok: false,
            error: {
              code: 'host_request_unavailable',
              message: 'Plugin host request transport is unavailable',
            },
          } satisfies PluginRequestResultMessage,
          expectedOrigin
        );
      } catch {
        // Ignore postMessage failures on detached frames.
      }
      return;
    }

    const rawRequest = Object.prototype.hasOwnProperty.call(record, 'request')
      ? record.request
      : undefined;
    if (!isPlainRecord(rawRequest)) {
      try {
        targetWin.postMessage(
          {
            type: PLUGIN_REQUEST_RESULT_MESSAGE,
            version: PLUGIN_HOST_CONTEXT_PROTOCOL_VERSION,
            requestId,
            ...tokenField,
            ok: false,
            error: {
              code: 'invalid_request',
              message: 'Plugin request payload must be a plain object',
            },
          } satisfies PluginRequestResultMessage,
          expectedOrigin
        );
      } catch {
        // Ignore postMessage failures on detached frames.
      }
      return;
    }

    void (async () => {
      let resultMessage: PluginRequestResultMessage;
      try {
        const response = await requestHandler(
          rawRequest as unknown as PluginHostBridgeRequest,
          targetWin
        );
        resultMessage = {
          type: PLUGIN_REQUEST_RESULT_MESSAGE,
          version: PLUGIN_HOST_CONTEXT_PROTOCOL_VERSION,
          requestId,
          ...tokenField,
          ok: true,
          response,
        };
      } catch (err) {
        const code =
          err instanceof PluginHostBridgeError
            ? err.code
            : err &&
                typeof err === 'object' &&
                'code' in err &&
                typeof err.code === 'string' &&
                err.code.trim()
              ? err.code.trim()
              : 'request_failed';
        const message =
          err instanceof Error && err.message ? err.message : 'Plugin bridge request failed';
        resultMessage = {
          type: PLUGIN_REQUEST_RESULT_MESSAGE,
          version: PLUGIN_HOST_CONTEXT_PROTOCOL_VERSION,
          requestId,
          ...tokenField,
          ok: false,
          error: { code, message },
        };
      }

      if (!isAsyncReplyTargetValid(targetWin, expectedOrigin, initialDoc, initialChannelToken)) {
        return;
      }

      try {
        targetWin.postMessage(resultMessage, expectedOrigin);
      } catch {
        // Ignore postMessage failures on detached frames.
      }
    })();
  };

  const handleWindowMessage = (event: MessageEvent) => {
    if (disconnected) return;
    const expectedOrigin = getTargetOrigin();
    if (expectedOrigin === null || event.origin !== expectedOrigin) {
      return;
    }
    const targetWin = iframe.contentWindow;
    if (!targetWin || event.source !== targetWin) {
      return;
    }
    const payload: unknown = event.data;
    if (!payload || typeof payload !== 'object' || Array.isArray(payload)) {
      return;
    }
    const record = payload as Record<string, unknown>;
    if (!Object.prototype.hasOwnProperty.call(record, 'type')) {
      return;
    }
    const messageType = record.type;
    if (messageType === PLUGIN_READY_MESSAGE) {
      if (!isDocumentAllowed()) {
        rejectDisallowedDocument();
        return;
      }
      ensureStyle();
      post({ force: true });
      return;
    }
    if (messageType === PLUGIN_REFRESH_BRIDGE_MESSAGE) {
      handleRefreshBridgeMessage(record, targetWin, expectedOrigin);
      return;
    }
    if (messageType === PLUGIN_REQUEST_MESSAGE) {
      handlePluginRequestMessage(record, targetWin, expectedOrigin);
    }
  };

  const syncNow = () => {
    if (disconnected) return false;
    if (!isDocumentAllowed()) {
      rejectDisallowedDocument();
      return false;
    }
    const styled = ensureStyle();
    const posted = post();
    return styled || posted;
  };

  const disconnect = () => {
    disconnected = true;
    clearRefreshTimer();
    disconnectObserver();
    if (typeof window !== 'undefined' && typeof window.removeEventListener === 'function') {
      window.removeEventListener('message', handleWindowMessage);
    }
  };

  if (!syncNow()) {
    return null;
  }

  if (typeof window !== 'undefined' && typeof window.addEventListener === 'function') {
    window.addEventListener('message', handleWindowMessage);
  }

  return {
    refresh: (nextOptions) => {
      if (disconnected) return false;
      if (nextOptions) {
        if (nextOptions.bridge !== undefined && nextOptions.bridge !== null) {
          refreshRevoked = false;
        }
        currentOptions = {
          ...currentOptions,
          ...nextOptions,
          nativeKit: nextOptions.nativeKit,
          shell: nextOptions.shell,
        };
      }
      return syncNow();
    },
    disconnect,
    dispose: disconnect,
  };
};
