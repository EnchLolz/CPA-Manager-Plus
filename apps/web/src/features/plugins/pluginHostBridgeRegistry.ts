import type { AuthSessionMode, PluginListEntry } from '@/types';
import { normalizeApiBase } from '@/utils/connection';
import {
  currentWindowOrigin,
  isRedirectResponse,
  shouldSendSameOriginEdgeAuthCookies,
} from '@/utils/edgeAuthCookies';
import { isValidHeaderCredentialValue } from '@/utils/headerCredential';
import { isOwnedPluginDocumentPath, isValidPluginId } from '@/utils/pluginAssets';
import { useAuthStore } from '@/stores/useAuthStore';
import {
  buildPluginCatalogScopeKey,
  usePluginCatalogStore,
  type PluginCatalogRefreshOutcome,
} from '@/stores/usePluginCatalogStore';
import { registerPluginHostBridgeCleanupListener } from './pluginHostBridgeCleanup';

export type PluginHostBridgeMode = 'full-web' | 'panel-lite';

export type PluginHostBridgeCapability = 'config' | 'plugin-routes' | 'host-request';

export type PluginHostDeclaredRoute = Readonly<{
  method: string;
  path: string;
}>;

export type PluginHostBridgeContext = Readonly<{
  version: 1;
  mode: PluginHostBridgeMode;
  pluginId: string;
  managementBase: string;
  pluginConfigUrl: string;
  pluginRouteBase: string | null;
  runtimeGeneration: number | null;
  artifactSha256: string | null;
  headers: Readonly<Record<string, string>>;
  managementRoutes: readonly PluginHostDeclaredRoute[];
  credentials: 'same-origin' | 'omit';
  capabilities: readonly PluginHostBridgeCapability[];
  bridgeRevision: number;
}>;

export interface PluginHostBridgeConfigRequest {
  target: 'config';
  method?: 'GET' | 'PUT' | 'PATCH' | 'DELETE';
  headers?: Record<string, string>;
  body?: string;
  signal?: AbortSignal;
  timeoutMs?: number;
}

export interface PluginHostBridgeRouteRequest {
  target: 'route';
  method?: 'GET' | 'HEAD' | 'POST' | 'PUT' | 'PATCH' | 'DELETE';
  path: string;
  query?: string | Record<string, string | readonly string[]>;
  headers?: Record<string, string>;
  body?: string;
  signal?: AbortSignal;
  timeoutMs?: number;
}

export type PluginHostBridgeRequest =
  | PluginHostBridgeConfigRequest
  | PluginHostBridgeRouteRequest;

export type PluginHostBridgeResponse = Readonly<{
  ok: boolean;
  status: number;
  statusText: string;
  etag: string | null;
  contentType: string | null;
  headers: Readonly<Record<string, string>>;
  body: string;
  errorCode: string | null;
}>;

export interface PluginHostBridgeRefreshOptions {
  observedGeneration?: number;
}

export type PluginHostBridgeRefreshStatus =
  | 'updated'
  | 'unchanged'
  | 'throttled'
  | 'revoked'
  | 'unavailable'
  | 'failed'
  | 'superseded';

export type PluginHostBridgeRefreshResult = Readonly<{
  status: PluginHostBridgeRefreshStatus;
  retryAfterMs?: number;
  bridge: PluginHostBridgeContext | null;
}>;

export type PluginHostBridgeShimNoticeKind =
  | 'undeclared_management_route'
  | 'unsupported_response';

export type PluginHostBridgeShimNotice = Readonly<{
  kind: PluginHostBridgeShimNoticeKind;
}>;

export interface RegisterPluginHostBridgeOptions {
  pluginId: string;
  apiBase: string;
  onShimNotice?: (notice: PluginHostBridgeShimNotice) => void;
}

export interface PluginHostBridgeFacade {
  readonly version: 1;
  readonly getBridgeContext: (callerWindow: unknown) => PluginHostBridgeContext | null;
  readonly request: (
    callerWindow: unknown,
    req: PluginHostBridgeRequest
  ) => Promise<PluginHostBridgeResponse>;
  readonly refreshBridge: (
    callerWindow: unknown,
    options?: PluginHostBridgeRefreshOptions
  ) => Promise<PluginHostBridgeRefreshResult>;
  readonly reportShimNotice: (
    callerWindow: unknown,
    kind: PluginHostBridgeShimNoticeKind
  ) => boolean;
}

export interface NormalizedPluginDeclaredRoutePath {
  readonly fullPath: string;
  readonly subpath: string;
}

export interface ParsedPluginRouteRequestTarget {
  readonly fullPath: string;
  readonly subpath: string;
  readonly query: string;
}

export interface BuildPluginHostBridgeContextInput {
  pluginId: string;
  plugin: PluginListEntry | null | undefined;
  apiBase: string;
  sessionMode?: AuthSessionMode | string;
  bridgeRevision?: number;
  windowOrigin?: string;
}

export type PluginHostBridgeErrorCode =
  | 'unauthorized_caller'
  | 'bridge_unavailable'
  | 'invalid_request'
  | 'invalid_target'
  | 'invalid_method'
  | 'invalid_body'
  | 'request_body_too_large'
  | 'invalid_timeout'
  | 'invalid_signal'
  | 'request_aborted'
  | 'invalid_headers'
  | 'disallowed_header'
  | 'duplicate_header'
  | 'invalid_header_value'
  | 'invalid_credential'
  | 'plugin_routes_unavailable'
  | 'invalid_route_target'
  | 'route_not_declared'
  | 'invalid_request_url'
  | 'fetch_unavailable'
  | 'runtime_changed'
  | 'route_revoked'
  | 'request_timeout'
  | 'redirect_blocked'
  | 'response_too_large'
  | 'unsupported_response_content_type'
  | 'invalid_response_encoding'
  | 'request_failed';

export class PluginHostBridgeError extends Error {
  readonly code: PluginHostBridgeErrorCode;

  constructor(code: PluginHostBridgeErrorCode, message: string) {
    super(message);
    this.name = 'PluginHostBridgeError';
    this.code = code;
  }
}

declare global {
  interface Window {
    readonly __CPAMP_PLUGIN_HOST__?: PluginHostBridgeFacade;
  }
}

export const PLUGIN_HOST_GLOBAL_KEY = '__CPAMP_PLUGIN_HOST__';

const SHA256_HEX_PATTERN = /^[0-9a-fA-F]{64}$/;
const FULL_WEB_API_BASE_PATTERN = /\/api\/v2\/cpamp$/i;
const LEADING_BACKSLASH_PATTERN = /^[/\\]*\\/;
const DEFAULT_REQUEST_TIMEOUT_MS = 30_000;
const MIN_REQUEST_TIMEOUT_MS = 100;
const MAX_REQUEST_TIMEOUT_MS = 60_000;
const MAX_REQUEST_BODY_BYTES = 2 * 1024 * 1024;
const MAX_RESPONSE_BODY_BYTES = 4 * 1024 * 1024;
export const PLUGIN_HOST_BRIDGE_REFRESH_COOLDOWN_MS = 3000;
const DEV_REBIND_SLOT_KEY = Symbol.for('cpamp.pluginHostBridge.devSlot.v1');
const ALLOWED_CONFIG_METHODS: Readonly<Record<string, true>> = Object.freeze(
  Object.assign(Object.create(null) as Record<string, true>, {
    GET: true,
    PUT: true,
    PATCH: true,
    DELETE: true,
  })
);
const ALLOWED_ROUTE_METHODS: Readonly<Record<string, true>> = Object.freeze(
  Object.assign(Object.create(null) as Record<string, true>, {
    GET: true,
    HEAD: true,
    POST: true,
    PUT: true,
    PATCH: true,
    DELETE: true,
  })
);
const ALLOWED_CALLER_HEADERS: Readonly<Record<string, string>> = Object.freeze(
  Object.assign(Object.create(null) as Record<string, string>, {
    accept: 'Accept',
    'content-type': 'Content-Type',
    'if-match': 'If-Match',
    'if-none-match': 'If-None-Match',
  })
);
const SAFE_RESPONSE_HEADER_NAMES = [
  'etag',
  'content-type',
  'cache-control',
  'retry-after',
  'x-cpa-version',
] as const;
const BLOCKED_RESPONSE_CONTENT_TYPE_PREFIXES = [
  'image/',
  'audio/',
  'video/',
  'font/',
  'multipart/',
] as const;
const BLOCKED_RESPONSE_CONTENT_TYPES: Readonly<Record<string, true>> = Object.freeze(
  Object.assign(Object.create(null) as Record<string, true>, {
    'text/event-stream': true,
    'application/octet-stream': true,
    'application/pdf': true,
    'application/zip': true,
    'application/gzip': true,
    'application/x-gzip': true,
    'application/x-tar': true,
    'application/x-bzip2': true,
    'application/x-xz': true,
    'application/x-7z-compressed': true,
    'application/x-rar-compressed': true,
    'application/wasm': true,
    'application/protobuf': true,
    'application/x-protobuf': true,
    'application/grpc': true,
    'application/msgpack': true,
    'application/cbor': true,
    'application/vnd.ms-excel': true,
    'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet': true,
  })
);

export function isBlockedBridgeResponseContentType(contentType: string | null): boolean {
  if (typeof contentType !== 'string') {
    return false;
  }
  const mediaType = contentType.split(';')[0]?.trim().toLowerCase() ?? '';
  if (!mediaType) {
    return false;
  }
  if (BLOCKED_RESPONSE_CONTENT_TYPES[mediaType] === true) {
    return true;
  }
  return BLOCKED_RESPONSE_CONTENT_TYPE_PREFIXES.some((prefix) => mediaType.startsWith(prefix));
}

const hasOwn = (obj: object, key: string): boolean =>
  Object.prototype.hasOwnProperty.call(obj, key);

const readOwn = (obj: object, key: string): unknown =>
  hasOwn(obj, key) ? (obj as Record<string, unknown>)[key] : undefined;

export const isPlainRecord = (value: unknown): value is Record<string, unknown> => {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) {
    return false;
  }
  if (Object.prototype.toString.call(value) !== '[object Object]') {
    return false;
  }
  const proto: unknown = Object.getPrototypeOf(value);
  if (proto === null || proto === Object.prototype) {
    return true;
  }
  // Allow plain object literals created in a same-origin iframe realm
  // while rejecting class instances, built-in containers, and custom prototypes.
  if (typeof proto !== 'object' || Object.getPrototypeOf(proto) !== null) {
    return false;
  }
  const ctor = readOwn(proto, 'constructor');
  return (
    typeof ctor === 'function' &&
    ctor.name === 'Object' &&
    'prototype' in ctor &&
    ctor.prototype === proto
  );
};
const createFrozenStringRecord = (
  entries: ReadonlyArray<readonly [string, string]>
): Readonly<Record<string, string>> => {
  const map = Object.create(null) as Record<string, string>;
  for (const [key, value] of entries) {
    map[key] = value;
  }
  return Object.freeze(map);
};

const EMPTY_FROZEN_HEADERS = createFrozenStringRecord([]);

const isDevOrTestEnvironment = (): boolean => {
  try {
    const env = import.meta.env as Record<string, unknown> | undefined;
    return Boolean(env?.VITEST || env?.DEV);
  } catch {
    return false;
  }
};

const hasControlOrCrLfOrNull = (value: string): boolean => {
  for (let index = 0; index < value.length; index += 1) {
    const code = value.charCodeAt(index);
    if (code < 0x20 || code === 0x7f) {
      return true;
    }
  }
  return false;
};

const isCanonicalControlPathname = (pathname: string): boolean => {
  if (!pathname) return true;
  if (!pathname.startsWith('/') || pathname.includes('//') || /[\\?%#]/.test(pathname)) {
    return false;
  }
  for (let index = 0; index < pathname.length; index += 1) {
    const code = pathname.charCodeAt(index);
    if (code <= 0x20 || code >= 0x7f) {
      return false;
    }
  }
  for (const segment of pathname.split('/')) {
    if (segment === '.' || segment === '..') {
      return false;
    }
  }
  return true;
};

const normalizeAndValidateSameOriginApiBase = (
  rawApiBase: string,
  overrideOrigin?: string
): { normalizedApiBase: string; apiBasePathname: string; origin: string } | null => {
  const origin = overrideOrigin ?? currentWindowOrigin();
  if (!origin) return null;
  if (typeof rawApiBase !== 'string') return null;

  const trimmed = rawApiBase.trim();
  if (
    !trimmed ||
    trimmed.startsWith('//') ||
    LEADING_BACKSLASH_PATTERN.test(trimmed) ||
    hasControlOrCrLfOrNull(trimmed)
  ) {
    return null;
  }

  const normalizedApiBase = normalizeApiBase(trimmed);
  if (!normalizedApiBase) return null;

  try {
    const parsed = new URL(normalizedApiBase, origin);
    if (
      (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') ||
      parsed.origin !== origin ||
      parsed.origin === 'null' ||
      parsed.username ||
      parsed.password ||
      parsed.search ||
      parsed.hash
    ) {
      return null;
    }
    const apiBasePathname = parsed.pathname.replace(/\/+$/, '');
    if (!isCanonicalControlPathname(apiBasePathname)) {
      return null;
    }
    return {
      normalizedApiBase,
      apiBasePathname,
      origin,
    };
  } catch {
    return null;
  }
};

const normalizePluginRouteMethod = (raw: unknown): string | null => {
  if (typeof raw !== 'string') return null;
  const normalized = raw.trim().toUpperCase();
  if (!normalized || ALLOWED_ROUTE_METHODS[normalized] !== true) {
    return null;
  }
  return normalized;
};

/**
 * Validates and normalizes a plugin management route path into canonical
 * `/v0/management/<subpath>` and bare `<subpath>`, matching Go
 * `cpa.NormalizePluginManagementRoutePath` + `proxy.IsCanonicalProxyRequest`.
 * Preserves repeated plugin ID segments such as `plugins/<id>/<rest>`.
 */
export function normalizePluginDeclaredRoutePath(
  raw: string
): NormalizedPluginDeclaredRoutePath | null {
  if (typeof raw !== 'string' || raw.length === 0) {
    return null;
  }

  for (let index = 0; index < raw.length; index += 1) {
    const code = raw.charCodeAt(index);
    if (code <= 0x20 || code >= 0x7f) {
      return null;
    }
  }

  if (/[?#;%\\:*]/.test(raw) || raw.includes('//') || raw.endsWith('/')) {
    return null;
  }

  let clean = raw.startsWith('/') ? raw.slice(1) : raw;
  if (!clean) {
    return null;
  }

  if (clean === 'v0/management') {
    return null;
  }
  if (clean.startsWith('v0/management/')) {
    clean = clean.slice('v0/management/'.length);
  }
  if (!clean) {
    return null;
  }

  const segments = clean.split('/');
  for (const segment of segments) {
    if (!segment || segment === '.' || segment === '..') {
      return null;
    }
  }

  return Object.freeze({
    fullPath: `/v0/management/${clean}`,
    subpath: clean,
  });
}

const validateRawQueryString = (raw: string): string | null => {
  if (typeof raw !== 'string') return null;
  if (raw.includes('#') || hasControlOrCrLfOrNull(raw)) {
    return null;
  }
  return raw;
};

const serializeStructuredQuery = (
  queryRecord: Record<string, string | readonly string[]>
): string | null => {
  const params = new URLSearchParams();
  for (const key of Object.keys(queryRecord)) {
    if (hasControlOrCrLfOrNull(key)) {
      return null;
    }
    const value = readOwn(queryRecord, key);
    if (typeof value === 'string') {
      if (hasControlOrCrLfOrNull(value)) {
        return null;
      }
      params.append(key, value);
    } else if (Array.isArray(value)) {
      for (const item of value) {
        if (typeof item !== 'string' || hasControlOrCrLfOrNull(item)) {
          return null;
        }
        params.append(key, item);
      }
    } else {
      return null;
    }
  }
  return params.toString();
};

/**
 * Separates `?query` before validating the canonical route path, allows encoded
 * query values, rejects `#` fragments and CR/LF/NUL/control characters, and
 * preserves nested `/plugins/<id>/...` subpaths verbatim.
 */
export function parsePluginRouteRequestTarget(
  rawPath: string,
  rawQuery?: string | Record<string, string | readonly string[]>
): ParsedPluginRouteRequestTarget | null {
  if (typeof rawPath !== 'string' || rawPath.length === 0) {
    return null;
  }
  if (rawPath.includes('#') || hasControlOrCrLfOrNull(rawPath)) {
    return null;
  }

  const queryIndex = rawPath.indexOf('?');
  const pathPart = queryIndex >= 0 ? rawPath.slice(0, queryIndex) : rawPath;
  const inlineQueryPart = queryIndex >= 0 ? rawPath.slice(queryIndex + 1) : '';

  const normalizedPath = normalizePluginDeclaredRoutePath(pathPart);
  if (!normalizedPath) {
    return null;
  }

  const validatedInlineQuery = validateRawQueryString(inlineQueryPart);
  if (validatedInlineQuery === null) {
    return null;
  }

  let validatedExtraQuery = '';
  if (rawQuery !== undefined) {
    if (typeof rawQuery === 'string') {
      const stripped = rawQuery.startsWith('?') ? rawQuery.slice(1) : rawQuery;
      const checked = validateRawQueryString(stripped);
      if (checked === null) {
        return null;
      }
      validatedExtraQuery = checked;
    } else if (isPlainRecord(rawQuery)) {
      const serialized = serializeStructuredQuery(
        rawQuery as Record<string, string | readonly string[]>
      );
      if (serialized === null) {
        return null;
      }
      validatedExtraQuery = serialized;
    } else {
      return null;
    }
  }

  const combinedQuery =
    validatedInlineQuery && validatedExtraQuery
      ? `${validatedInlineQuery}&${validatedExtraQuery}`
      : validatedInlineQuery || validatedExtraQuery;

  return Object.freeze({
    fullPath: normalizedPath.fullPath,
    subpath: normalizedPath.subpath,
    query: combinedQuery,
  });
}

const normalizeDeclaredRoutes = (
  plugin: PluginListEntry
): readonly PluginHostDeclaredRoute[] => {
  if (!Array.isArray(plugin.managementRoutes) || plugin.managementRoutes.length === 0) {
    return Object.freeze([]);
  }
  const seen = new Set<string>();
  const normalized: PluginHostDeclaredRoute[] = [];
  for (const item of plugin.managementRoutes) {
    if (!item || typeof item !== 'object') continue;
    const method = normalizePluginRouteMethod(readOwn(item, 'method'));
    const rawPath = readOwn(item, 'path');
    if (!method || typeof rawPath !== 'string') continue;
    const parsedPath = normalizePluginDeclaredRoutePath(rawPath);
    if (!parsedPath) continue;
    const key = `${method} ${parsedPath.fullPath}`;
    if (seen.has(key)) continue;
    seen.add(key);
    normalized.push(Object.freeze({ method, path: parsedPath.fullPath }));
  }
  return Object.freeze(normalized);
};

const resolveValidArtifactSha256 = (value: unknown): string | null => {
  if (typeof value !== 'string') return null;
  const trimmed = value.trim();
  return SHA256_HEX_PATTERN.test(trimmed) ? trimmed.toLowerCase() : null;
};

const computeBridgeSemanticKey = (context: PluginHostBridgeContext): string =>
  JSON.stringify([
    context.version,
    context.mode,
    context.pluginId,
    context.managementBase,
    context.pluginConfigUrl,
    context.pluginRouteBase,
    context.runtimeGeneration,
    context.artifactSha256,
    Object.keys(context.headers)
      .sort()
      .map((key) => [key, context.headers[key]]),
    context.managementRoutes.map((route) => [route.method, route.path]),
    context.credentials,
    context.capabilities,
  ]);

export function isPluginHostBridgeSemanticallyEqual(
  left: PluginHostBridgeContext | null | undefined,
  right: PluginHostBridgeContext | null | undefined
): boolean {
  if (!left && !right) return true;
  if (!left || !right) return false;
  return computeBridgeSemanticKey(left) === computeBridgeSemanticKey(right);
}

export function buildPluginHostBridgeContext(
  input: BuildPluginHostBridgeContextInput
): PluginHostBridgeContext | null {
  const { pluginId, plugin, apiBase, sessionMode = '', bridgeRevision = 0, windowOrigin } = input;
  if (!isValidPluginId(pluginId)) {
    return null;
  }
  if (!plugin || plugin.id !== pluginId || !plugin.effectiveEnabled || plugin.fused === true) {
    return null;
  }

  const validatedBase = normalizeAndValidateSameOriginApiBase(apiBase, windowOrigin);
  if (!validatedBase) {
    return null;
  }

  const mode: PluginHostBridgeMode =
    sessionMode === 'manager_embedded' && FULL_WEB_API_BASE_PATTERN.test(validatedBase.normalizedApiBase)
      ? 'full-web'
      : 'panel-lite';

  const managementBase = `${validatedBase.apiBasePathname}/v8/management`;
  const encodedPluginId = encodeURIComponent(pluginId);
  const pluginConfigUrl = `${managementBase}/config/plugins/configs/${encodedPluginId}`;

  const rawGen = plugin.runtimeGeneration;
  const runtimeGeneration =
    typeof rawGen === 'number' && Number.isSafeInteger(rawGen) && rawGen > 0 ? rawGen : null;
  const artifactSha256 = resolveValidArtifactSha256(plugin.artifactSha256);
  const hasPluginRoutesSupport = runtimeGeneration !== null;
  const pluginRouteBase = hasPluginRoutesSupport
    ? `${managementBase}/plugin-routes/${encodedPluginId}`
    : null;

  const headerEntries: Array<readonly [string, string]> = [];
  if (hasPluginRoutesSupport) {
    headerEntries.push(['X-CPA-Plugin-Generation', String(runtimeGeneration)]);
    if (artifactSha256 !== null) {
      headerEntries.push(['X-CPA-Plugin-SHA256', artifactSha256]);
    }
  }
  const headers = headerEntries.length > 0 ? createFrozenStringRecord(headerEntries) : EMPTY_FROZEN_HEADERS;

  const managementRoutes = normalizeDeclaredRoutes(plugin);
  const credentials: 'same-origin' | 'omit' = shouldSendSameOriginEdgeAuthCookies(
    pluginConfigUrl,
    validatedBase.origin
  )
    ? 'same-origin'
    : 'omit';

  const capabilities: readonly PluginHostBridgeCapability[] = hasPluginRoutesSupport
    ? Object.freeze(['config', 'plugin-routes', 'host-request'] as const)
    : Object.freeze(['config', 'host-request'] as const);

  const normalizedRevision =
    typeof bridgeRevision === 'number' && Number.isSafeInteger(bridgeRevision) && bridgeRevision >= 0
      ? bridgeRevision
      : 0;

  return Object.freeze({
    version: 1 as const,
    mode,
    pluginId,
    managementBase,
    pluginConfigUrl,
    pluginRouteBase,
    runtimeGeneration,
    artifactSha256,
    headers,
    managementRoutes,
    credentials,
    capabilities,
    bridgeRevision: normalizedRevision,
  });
}

interface RegisteredEntry {
  iframe: HTMLIFrameElement;
  pluginId: string;
  normalizedApiBase: string;
  epoch: number;
  bridgeRevision: number;
  lastSemanticKey: string | null;
  inFlightControllers: Set<AbortController>;
  lastRefreshAtMs?: number;
  inFlightRefresh?: {
    epoch: number;
    document: Document;
    promise: Promise<{ outcome: PluginCatalogRefreshOutcome; thrown: boolean }>;
  };
  onShimNotice?: (notice: PluginHostBridgeShimNotice) => void;
}

interface PluginHostBridgeDelegate {
  getBridgeContext: (callerWindow: unknown) => PluginHostBridgeContext | null;
  request: (
    callerWindow: unknown,
    req: PluginHostBridgeRequest
  ) => Promise<PluginHostBridgeResponse>;
  refreshBridge: (
    callerWindow: unknown,
    options?: PluginHostBridgeRefreshOptions
  ) => Promise<PluginHostBridgeRefreshResult>;
  reportShimNotice: (callerWindow: unknown, kind: unknown) => boolean;
}

interface PluginHostBridgeHotData {
  delegate?: PluginHostBridgeDelegate;
  facade?: PluginHostBridgeFacade;
  registeredEntries?: Map<HTMLIFrameElement, RegisteredEntry>;
  counters?: {
    registrationEpoch: number;
    bridgeRevision: number;
  };
}

interface PluginHostBridgeDevSlot {
  delegate: PluginHostBridgeDelegate;
  facade: PluginHostBridgeFacade;
  cleanupPrevious: (() => void) | null;
}

const readDevRebindSlot = (): PluginHostBridgeDevSlot | null => {
  if (!isDevOrTestEnvironment() || typeof window === 'undefined' || !window) {
    return null;
  }
  try {
    const slot = (window as unknown as Record<symbol, unknown>)[DEV_REBIND_SLOT_KEY];
    if (!slot || typeof slot !== 'object') {
      return null;
    }
    const candidate = slot as Partial<PluginHostBridgeDevSlot>;
    const globalDesc = Object.getOwnPropertyDescriptor(window, PLUGIN_HOST_GLOBAL_KEY);
    if (!candidate.delegate || !candidate.facade || globalDesc?.value !== candidate.facade) {
      return null;
    }
    return candidate as PluginHostBridgeDevSlot;
  } catch {
    return null;
  }
};

const writeDevRebindSlot = (slot: PluginHostBridgeDevSlot): void => {
  if (!isDevOrTestEnvironment() || typeof window === 'undefined' || !window) {
    return;
  }
  try {
    Object.defineProperty(window, DEV_REBIND_SLOT_KEY, {
      value: slot,
      writable: true,
      configurable: true,
      enumerable: false,
    });
  } catch {
    // Ignore read-only window stubs in tests.
  }
};

const hotData = (import.meta.hot?.data ?? undefined) as PluginHostBridgeHotData | undefined;
const existingDevSlot = hotData ? null : readDevRebindSlot();
if (existingDevSlot?.cleanupPrevious) {
  try {
    existingDevSlot.cleanupPrevious();
  } catch {
    // Ignore cleanup errors from a replaced dev/test module instance.
  }
  existingDevSlot.cleanupPrevious = null;
}

const registeredEntries: Map<HTMLIFrameElement, RegisteredEntry> =
  hotData?.registeredEntries ?? new Map<HTMLIFrameElement, RegisteredEntry>();

const counters = hotData?.counters ?? {
  registrationEpoch: 0,
  bridgeRevision: 0,
};
const abortEntryInFlightRequests = (entry: RegisteredEntry): void => {
  if (entry.inFlightControllers.size === 0) return;
  const controllers = Array.from(entry.inFlightControllers);
  entry.inFlightControllers.clear();
  for (const controller of controllers) {
    try {
      controller.abort();
    } catch {
      // Ignore abort errors on already-settled controllers.
    }
  }
};

const syncEntryRevisionAndFreeze = (
  entry: RegisteredEntry,
  input: Omit<BuildPluginHostBridgeContextInput, 'bridgeRevision'>
): PluginHostBridgeContext | null => {
  const preview = buildPluginHostBridgeContext({
    ...input,
    bridgeRevision: entry.bridgeRevision,
  });
  if (!preview) return null;

  const semanticKey = computeBridgeSemanticKey(preview);
  if (entry.lastSemanticKey === null) {
    entry.lastSemanticKey = semanticKey;
    return preview;
  }
  if (entry.lastSemanticKey !== semanticKey) {
    counters.bridgeRevision += 1;
    entry.bridgeRevision = counters.bridgeRevision;
    entry.lastSemanticKey = semanticKey;
    return buildPluginHostBridgeContext({
      ...input,
      bridgeRevision: entry.bridgeRevision,
    });
  }
  return preview;
};

interface ResolvedLiveCaller {
  entry: RegisteredEntry;
  callerWin: Window;
  hostOrigin: string;
  scopeKey: string;
  managementKey: string;
  bridge: PluginHostBridgeContext;
}

const findConnectedEntryForWindow = (callerWindow: unknown): RegisteredEntry | null => {
  if (!callerWindow || typeof callerWindow !== 'object') {
    return null;
  }
  for (const entry of registeredEntries.values()) {
    try {
      if (
        entry.iframe.isConnected === true &&
        entry.iframe.contentWindow !== null &&
        entry.iframe.contentWindow === callerWindow
      ) {
        return entry;
      }
    } catch {
      // Fail closed on inaccessible iframe handles.
    }
  }
  return null;
};

const validateCallerWindowBoundary = (
  entry: RegisteredEntry,
  callerWindow: Window
): { hostOrigin: string } | null => {
  if (typeof window === 'undefined') return null;
  const hostOrigin = currentWindowOrigin();
  if (!hostOrigin) return null;

  try {
    if (callerWindow.parent !== window) {
      return null;
    }
    const callerOrigin = callerWindow.location?.origin;
    if (typeof callerOrigin !== 'string' || callerOrigin !== hostOrigin) {
      return null;
    }
    const callerPathname = callerWindow.location?.pathname;
    if (
      typeof callerPathname !== 'string' ||
      !isOwnedPluginDocumentPath(entry.pluginId, callerPathname)
    ) {
      return null;
    }
    return { hostOrigin };
  } catch {
    return null;
  }
};

const resolveLiveEntryState = (
  entry: RegisteredEntry,
  hostOrigin: string
): {
  scopeKey: string;
  managementKey: string;
  bridge: PluginHostBridgeContext;
} | null => {
  const auth = typeof useAuthStore?.getState === 'function' ? useAuthStore.getState() : null;
  if (!auth || auth.connectionStatus !== 'connected' || auth.supportsPlugin !== true) {
    return null;
  }
  const liveNormalizedApiBase = normalizeApiBase(auth.apiBase);
  if (!liveNormalizedApiBase || liveNormalizedApiBase !== entry.normalizedApiBase) {
    return null;
  }

  const expectedScopeKey = buildPluginCatalogScopeKey(
    auth.connectionStatus,
    auth.apiBase,
    auth.managementKey,
    auth.supportsPlugin
  );

  const catalog =
    typeof usePluginCatalogStore?.getState === 'function' ? usePluginCatalogStore.getState() : null;
  if (
    !catalog ||
    catalog.status === 'revoked' ||
    catalog.pluginsEnabled !== true ||
    catalog.scopeKey !== expectedScopeKey ||
    !Array.isArray(catalog.plugins)
  ) {
    return null;
  }

  const livePlugin = catalog.plugins.find((candidate) => candidate.id === entry.pluginId);
  if (!livePlugin || !livePlugin.effectiveEnabled || livePlugin.fused === true) {
    return null;
  }

  const bridge = syncEntryRevisionAndFreeze(entry, {
    pluginId: entry.pluginId,
    plugin: livePlugin,
    apiBase: auth.apiBase,
    sessionMode: auth.sessionMode,
    windowOrigin: hostOrigin,
  });
  if (!bridge) {
    return null;
  }

  return {
    scopeKey: expectedScopeKey,
    managementKey: typeof auth.managementKey === 'string' ? auth.managementKey : '',
    bridge,
  };
};

const resolveLiveRegisteredCaller = (callerWindow: unknown): ResolvedLiveCaller | null => {
  const entry = findConnectedEntryForWindow(callerWindow);
  if (!entry) return null;

  const callerWin = callerWindow as Window;
  const boundary = validateCallerWindowBoundary(entry, callerWin);
  if (!boundary) return null;

  const live = resolveLiveEntryState(entry, boundary.hostOrigin);
  if (!live) return null;

  return {
    entry,
    callerWin,
    hostOrigin: boundary.hostOrigin,
    scopeKey: live.scopeKey,
    managementKey: live.managementKey,
    bridge: live.bridge,
  };
};

const isValidCallerHeaderValue = (value: string): boolean => {
  if (typeof value !== 'string' || value.length === 0 || value.length > 4096) {
    return false;
  }
  for (let index = 0; index < value.length; index += 1) {
    const code = value.charCodeAt(index);
    if ((code < 0x20 && code !== 0x09) || code === 0x7f || code > 0xff) {
      return false;
    }
  }
  return true;
};

const extractValidatedCallerHeaders = (rawHeaders: unknown): Record<string, string> => {
  const result = Object.create(null) as Record<string, string>;
  if (rawHeaders === undefined) {
    return result;
  }
  if (!isPlainRecord(rawHeaders)) {
    throw new PluginHostBridgeError('invalid_headers', 'Request headers must be a plain object');
  }
  const seenCanonical = new Set<string>();
  for (const key of Object.keys(rawHeaders)) {
    if (!hasOwn(rawHeaders, key) || hasControlOrCrLfOrNull(key)) {
      throw new PluginHostBridgeError('disallowed_header', `Disallowed header name: ${key}`);
    }
    const lowerKey = key.toLowerCase();
    const canonicalName = ALLOWED_CALLER_HEADERS[lowerKey];
    if (!canonicalName) {
      throw new PluginHostBridgeError('disallowed_header', `Header "${key}" is not permitted`);
    }
    if (seenCanonical.has(canonicalName)) {
      throw new PluginHostBridgeError('duplicate_header', `Duplicate header "${canonicalName}"`);
    }
    const value = readOwn(rawHeaders, key);
    if (typeof value !== 'string' || !isValidCallerHeaderValue(value)) {
      throw new PluginHostBridgeError(
        'invalid_header_value',
        `Header "${canonicalName}" has an invalid value`
      );
    }
    seenCanonical.add(canonicalName);
    result[canonicalName] = value;
  }

  return result;
};

const extractAbortSignal = (rawSignal: unknown): AbortSignal | undefined => {
  if (rawSignal === undefined) return undefined;
  if (rawSignal === null || typeof rawSignal !== 'object') {
    throw new PluginHostBridgeError('invalid_signal', 'Request signal must be an AbortSignal');
  }
  const candidate = rawSignal as Partial<AbortSignal>;
  if (
    typeof candidate.aborted !== 'boolean' ||
    typeof candidate.addEventListener !== 'function' ||
    typeof candidate.removeEventListener !== 'function'
  ) {
    throw new PluginHostBridgeError('invalid_signal', 'Request signal must be an AbortSignal');
  }
  return candidate as AbortSignal;
};

const extractTimeoutMs = (rawTimeoutMs: unknown): number => {
  if (rawTimeoutMs === undefined) {
    return DEFAULT_REQUEST_TIMEOUT_MS;
  }
  if (typeof rawTimeoutMs !== 'number' || !Number.isFinite(rawTimeoutMs) || rawTimeoutMs <= 0) {
    throw new PluginHostBridgeError(
      'invalid_timeout',
      'Request timeoutMs must be a positive finite number'
    );
  }
  return Math.min(
    MAX_REQUEST_TIMEOUT_MS,
    Math.max(MIN_REQUEST_TIMEOUT_MS, Math.floor(rawTimeoutMs))
  );
};

const parseValidNonNegativeContentLength = (
  headerValue: string | null | undefined
): number | null => {
  if (typeof headerValue !== 'string') return null;
  const trimmed = headerValue.trim();
  if (!/^\d+$/.test(trimmed)) return null;
  const parsed = Number(trimmed);
  if (!Number.isSafeInteger(parsed) || parsed < 0) return null;
  return parsed;
};

const utf8Encoder = typeof TextEncoder !== 'undefined' ? new TextEncoder() : null;

const getUtf8ByteLength = (text: string): number => {
  if (utf8Encoder) {
    return utf8Encoder.encode(text).byteLength;
  }
  let bytes = 0;
  for (let index = 0; index < text.length; index += 1) {
    const code = text.charCodeAt(index);
    if (code <= 0x7f) {
      bytes += 1;
    } else if (code <= 0x7ff) {
      bytes += 2;
    } else if (code >= 0xd800 && code <= 0xdbff && index + 1 < text.length) {
      const next = text.charCodeAt(index + 1);
      if (next >= 0xdc00 && next <= 0xdfff) {
        bytes += 4;
        index += 1;
      } else {
        bytes += 3;
      }
    } else {
      bytes += 3;
    }
  }
  return bytes;
};

const isBlockedBridgeRedirectResponse = (
  response: Pick<Response, 'type' | 'redirected' | 'status'> | null | undefined
): boolean => {
  if (!response) return false;
  if (response.type === 'opaqueredirect' || response.redirected === true) {
    return true;
  }
  if (response.status === 304) {
    return false;
  }
  return isRedirectResponse(response);
};

const readBoundedResponseText = async (
  response: Response,
  maxBytes: number,
  signal: AbortSignal,
  getAbortFailure: () => PluginHostBridgeError | null
): Promise<string> => {
  const contentLength = parseValidNonNegativeContentLength(
    response.headers?.get?.('content-length')
  );
  if (contentLength !== null && contentLength > maxBytes) {
    void response.body?.cancel?.().catch(() => {});
    throw new PluginHostBridgeError(
      'response_too_large',
      `Plugin bridge response exceeded ${maxBytes} bytes`
    );
  }

  const createAbortError = (): PluginHostBridgeError =>
    getAbortFailure() ??
    new PluginHostBridgeError('request_aborted', 'Plugin bridge request was aborted');

  if (signal.aborted) {
    void response.body?.cancel?.().catch(() => {});
    throw createAbortError();
  }

  const body = response.body;
  if (body && typeof body.getReader === 'function') {
    const reader = body.getReader();
    const chunks: Uint8Array[] = [];
    let totalBytes = 0;
    let onAbort: (() => void) | null = null;
    const abortPromise = new Promise<never>((_resolve, reject) => {
      onAbort = () => {
        void reader.cancel().catch(() => {});
        reject(createAbortError());
      };
      signal.addEventListener('abort', onAbort, { once: true });
    });
    abortPromise.catch(() => {});

    try {
      while (true) {
        if (signal.aborted) {
          void reader.cancel().catch(() => {});
          throw createAbortError();
        }
        const readResult = await Promise.race([reader.read(), abortPromise]);
        if (readResult.done) break;
        const rawChunk: unknown = readResult.value;
        if (!rawChunk) continue;
        let chunk: Uint8Array;
        if (rawChunk instanceof Uint8Array) {
          chunk = rawChunk;
        } else if (ArrayBuffer.isView(rawChunk)) {
          chunk = new Uint8Array(rawChunk.buffer, rawChunk.byteOffset, rawChunk.byteLength);
        } else if (rawChunk instanceof ArrayBuffer) {
          chunk = new Uint8Array(rawChunk);
        } else {
          void reader.cancel().catch(() => {});
          throw new PluginHostBridgeError(
            'request_failed',
            'Plugin bridge response stream yielded an unsupported chunk'
          );
        }
        totalBytes += chunk.byteLength;
        if (totalBytes > maxBytes) {
          void reader.cancel().catch(() => {});
          throw new PluginHostBridgeError(
            'response_too_large',
            `Plugin bridge response exceeded ${maxBytes} bytes`
          );
        }
        chunks.push(chunk);
      }
    } finally {
      if (onAbort) {
        signal.removeEventListener('abort', onAbort);
      }
      try {
        reader.releaseLock?.();
      } catch {
        // Ignore if reader was already released or cancelled.
      }
    }

    const merged = new Uint8Array(totalBytes);
    let offset = 0;
    for (const chunk of chunks) {
      merged.set(chunk, offset);
      offset += chunk.byteLength;
    }
    let decoded: string;
    try {
      decoded = new TextDecoder('utf-8', { fatal: true }).decode(merged);
    } catch (err) {
      if (err instanceof TypeError || (err instanceof Error && err.name === 'TypeError')) {
        throw new PluginHostBridgeError(
          'invalid_response_encoding',
          'Host bridge response body is not valid UTF-8 text'
        );
      }
      throw err;
    }
    if (decoded.length > maxBytes || getUtf8ByteLength(decoded) > maxBytes) {
      throw new PluginHostBridgeError(
        'response_too_large',
        `Plugin bridge response exceeded ${maxBytes} bytes`
      );
    }
    return decoded;
  }

  if (typeof response.arrayBuffer === 'function' || typeof response.text === 'function') {
    let onAbort: (() => void) | null = null;
    const abortPromise = new Promise<never>((_resolve, reject) => {
      onAbort = () => {
        void response.body?.cancel?.()?.catch?.(() => {});
        reject(createAbortError());
      };
      signal.addEventListener('abort', onAbort, { once: true });
    });
    abortPromise.catch(() => {});

    try {
      let text: string;
      if (typeof response.arrayBuffer === 'function') {
        const arrBuf = await Promise.race([response.arrayBuffer(), abortPromise]);
        if (arrBuf.byteLength > maxBytes) {
          throw new PluginHostBridgeError(
            'response_too_large',
            `Plugin bridge response exceeded ${maxBytes} bytes`
          );
        }
        try {
          text = new TextDecoder('utf-8', { fatal: true }).decode(new Uint8Array(arrBuf));
        } catch (err) {
          if (err instanceof TypeError || (err instanceof Error && err.name === 'TypeError')) {
            throw new PluginHostBridgeError(
              'invalid_response_encoding',
              'Host bridge response body is not valid UTF-8 text'
            );
          }
          throw err;
        }
      } else {
        text = await Promise.race([response.text(), abortPromise]);
      }
      if (text.length > maxBytes || getUtf8ByteLength(text) > maxBytes) {
        throw new PluginHostBridgeError(
          'response_too_large',
          `Plugin bridge response exceeded ${maxBytes} bytes`
        );
      }
      return text;
    } finally {
      if (onAbort) {
        signal.removeEventListener('abort', onAbort);
      }
    }
  }

  return '';
};
const parseJsonErrorCode = (
  ok: boolean,
  contentType: string | null,
  body: string
): string | null => {
  if (ok || !contentType || !body.trim()) {
    return null;
  }
  const mediaType = contentType.split(';')[0]?.trim().toLowerCase() ?? '';
  if (mediaType !== 'application/json' && !mediaType.endsWith('+json')) {
    return null;
  }
  try {
    const parsed: unknown = JSON.parse(body);
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return null;
    }
    const rawCode = readOwn(parsed, 'code');
    if (typeof rawCode === 'string' && rawCode.trim()) {
      return rawCode.trim();
    }
    const rawError = readOwn(parsed, 'error');
    if (typeof rawError === 'string' && rawError.trim()) {
      return rawError.trim();
    }
    if (rawError && typeof rawError === 'object' && !Array.isArray(rawError)) {
      const nestedCode = readOwn(rawError, 'code');
      if (typeof nestedCode === 'string' && nestedCode.trim()) {
        return nestedCode.trim();
      }
    }
    return null;
  } catch {
    return null;
  }
};

const readSafeResponseHeaders = (
  response: Response
): {
  etag: string | null;
  contentType: string | null;
  headers: Readonly<Record<string, string>>;
} => {
  const entries: Array<readonly [string, string]> = [];
  let etag: string | null = null;
  let contentType: string | null = null;

  for (const name of SAFE_RESPONSE_HEADER_NAMES) {
    const rawValue = response.headers?.get?.(name);
    if (typeof rawValue === 'string' && rawValue.length > 0) {
      entries.push([name, rawValue]);
      if (name === 'etag') {
        etag = rawValue;
      } else if (name === 'content-type') {
        contentType = rawValue;
      }
    }
  }

  return {
    etag,
    contentType,
    headers: entries.length > 0 ? createFrozenStringRecord(entries) : EMPTY_FROZEN_HEADERS,
  };
};

export async function executePluginHostBridgeRequest(
  callerWindow: unknown,
  req: unknown
): Promise<PluginHostBridgeResponse> {
  const resolved = resolveLiveRegisteredCaller(callerWindow);
  if (!resolved) {
    throw new PluginHostBridgeError(
      'unauthorized_caller',
      'Caller window is not authorized for the plugin host bridge'
    );
  }

  const { entry, callerWin, hostOrigin, scopeKey: initialScopeKey, managementKey, bridge } =
    resolved;
  const initialEpoch = entry.epoch;
  const initialPluginId = entry.pluginId;
  const initialNormalizedApiBase = entry.normalizedApiBase;

  let initialDocument: Document | null = null;
  try {
    initialDocument = callerWin.document ?? null;
  } catch {
    initialDocument = null;
  }
  if (!initialDocument) {
    throw new PluginHostBridgeError(
      'bridge_unavailable',
      'Caller document is unavailable for plugin host bridge request'
    );
  }

  if (!isPlainRecord(req)) {
    throw new PluginHostBridgeError('invalid_request', 'Request payload must be a plain object');
  }
  const target = readOwn(req, 'target');
  if (target !== 'config' && target !== 'route') {
    throw new PluginHostBridgeError('invalid_target', 'Request target must be "config" or "route"');
  }

  const rawMethod = readOwn(req, 'method');
  let method: string;
  if (rawMethod === undefined) {
    method = 'GET';
  } else if (typeof rawMethod === 'string') {
    method = rawMethod.trim().toUpperCase();
  } else {
    throw new PluginHostBridgeError('invalid_method', 'Request method must be a string');
  }

  const allowedMethods = target === 'config' ? ALLOWED_CONFIG_METHODS : ALLOWED_ROUTE_METHODS;
  if (allowedMethods[method] !== true) {
    throw new PluginHostBridgeError(
      'invalid_method',
      `Method "${method}" is not allowed for target "${target}"`
    );
  }

  const rawBody = readOwn(req, 'body');
  if (rawBody !== undefined) {
    if (typeof rawBody !== 'string') {
      throw new PluginHostBridgeError('invalid_body', 'Request body must be a string');
    }
    if (method === 'GET' || method === 'HEAD') {
      throw new PluginHostBridgeError(
        'invalid_body',
        `Request method "${method}" cannot include a body`
      );
    }
    if (
      rawBody.length > MAX_REQUEST_BODY_BYTES ||
      getUtf8ByteLength(rawBody) > MAX_REQUEST_BODY_BYTES
    ) {
      throw new PluginHostBridgeError(
        'request_body_too_large',
        `Request body exceeds maximum size of ${MAX_REQUEST_BODY_BYTES} bytes`
      );
    }
  }

  const timeoutMs = extractTimeoutMs(readOwn(req, 'timeoutMs'));
  const callerSignal = extractAbortSignal(readOwn(req, 'signal'));
  if (callerSignal?.aborted) {
    throw new PluginHostBridgeError('request_aborted', 'Request was aborted');
  }

  const callerHeaders = extractValidatedCallerHeaders(readOwn(req, 'headers'));
  const requestHeaders = Object.create(null) as Record<string, string>;
  for (const [key, value] of Object.entries(callerHeaders)) {
    requestHeaders[key] = value;
  }
  if (managementKey) {
    if (!isValidHeaderCredentialValue(managementKey)) {
      throw new PluginHostBridgeError(
        'invalid_credential',
        'Active management credential cannot be used in request headers'
      );
    }
    requestHeaders.Authorization = `Bearer ${managementKey}`;
  }

  let targetUrl: string;
  let expectedPathname: string;
  let routeBinding: {
    runtimeGeneration: number;
    artifactSha256: string | null;
    method: string;
    fullPath: string;
  } | null = null;

  if (target === 'config') {
    expectedPathname = bridge.pluginConfigUrl;
    targetUrl = bridge.pluginConfigUrl;
  } else {
    if (bridge.pluginRouteBase === null || bridge.runtimeGeneration === null) {
      throw new PluginHostBridgeError(
        'plugin_routes_unavailable',
        'Scoped plugin management routes are unavailable on this backend'
      );
    }
    const rawPath = readOwn(req, 'path');
    if (typeof rawPath !== 'string') {
      throw new PluginHostBridgeError('invalid_route_target', 'Route request requires a path');
    }
    const rawQuery = readOwn(req, 'query');
    const parsedTarget = parsePluginRouteRequestTarget(
      rawPath,
      rawQuery as string | Record<string, string | readonly string[]> | undefined
    );
    if (!parsedTarget) {
      throw new PluginHostBridgeError('invalid_route_target', 'Route target path or query is invalid');
    }

    const isDeclared = bridge.managementRoutes.some(
      (route) => route.method === method && route.path === parsedTarget.fullPath
    );
    if (!isDeclared) {
      throw new PluginHostBridgeError(
        'route_not_declared',
        `Route ${method} ${parsedTarget.fullPath} is not declared for plugin ${bridge.pluginId}`
      );
    }

    routeBinding = {
      runtimeGeneration: bridge.runtimeGeneration,
      artifactSha256: bridge.artifactSha256,
      method,
      fullPath: parsedTarget.fullPath,
    };

    requestHeaders['X-CPA-Plugin-Generation'] = String(bridge.runtimeGeneration);
    if (bridge.artifactSha256 !== null) {
      requestHeaders['X-CPA-Plugin-SHA256'] = bridge.artifactSha256;
    }

    expectedPathname = `${bridge.pluginRouteBase}/${parsedTarget.subpath}`;
    targetUrl = parsedTarget.query ? `${expectedPathname}?${parsedTarget.query}` : expectedPathname;
  }
  try {
    const parsedFinalUrl = new URL(targetUrl, hostOrigin);
    if (
      parsedFinalUrl.origin !== hostOrigin ||
      parsedFinalUrl.pathname !== expectedPathname ||
      parsedFinalUrl.hash !== ''
    ) {
      throw new PluginHostBridgeError(
        'invalid_request_url',
        'Resolved request URL failed same-origin canonical validation'
      );
    }
  } catch (err) {
    if (err instanceof PluginHostBridgeError) {
      throw err;
    }
    throw new PluginHostBridgeError('invalid_request_url', 'Resolved request URL is invalid');
  }

  const fetchImpl = globalThis.fetch;
  if (typeof fetchImpl !== 'function') {
    throw new PluginHostBridgeError('fetch_unavailable', 'Fetch API is unavailable');
  }

  const validateCallerAndRuntime = (): PluginHostBridgeError | null => {
    if (registeredEntries.get(entry.iframe) !== entry || entry.epoch !== initialEpoch) {
      return new PluginHostBridgeError('request_aborted', 'Plugin bridge registration changed');
    }
    try {
      if (entry.iframe.isConnected !== true || entry.iframe.contentWindow !== callerWin) {
        return new PluginHostBridgeError('request_aborted', 'Plugin iframe became disconnected');
      }
      if (callerWin.parent !== window) {
        return new PluginHostBridgeError('request_aborted', 'Plugin iframe parent changed');
      }
      if (callerWin.document !== initialDocument) {
        return new PluginHostBridgeError('request_aborted', 'Plugin iframe document changed');
      }
      if (callerWin.location?.origin !== hostOrigin) {
        return new PluginHostBridgeError('request_aborted', 'Plugin iframe origin changed');
      }
      if (!isOwnedPluginDocumentPath(initialPluginId, callerWin.location?.pathname ?? '')) {
        return new PluginHostBridgeError('request_aborted', 'Plugin iframe path changed');
      }
    } catch {
      return new PluginHostBridgeError('request_aborted', 'Plugin iframe boundary became inaccessible');
    }

    const auth = typeof useAuthStore?.getState === 'function' ? useAuthStore.getState() : null;
    if (!auth || auth.connectionStatus !== 'connected' || auth.supportsPlugin !== true) {
      return new PluginHostBridgeError('request_aborted', 'Host authentication session ended');
    }
    if (normalizeApiBase(auth.apiBase) !== initialNormalizedApiBase) {
      return new PluginHostBridgeError('request_aborted', 'Host connection target changed');
    }
    const currentScopeKey = buildPluginCatalogScopeKey(
      auth.connectionStatus,
      auth.apiBase,
      auth.managementKey,
      auth.supportsPlugin
    );
    if (currentScopeKey !== initialScopeKey) {
      return new PluginHostBridgeError('request_aborted', 'Host authentication scope changed');
    }

    const catalog =
      typeof usePluginCatalogStore?.getState === 'function'
        ? usePluginCatalogStore.getState()
        : null;
    if (
      !catalog ||
      catalog.status === 'revoked' ||
      catalog.pluginsEnabled !== true ||
      catalog.scopeKey !== initialScopeKey ||
      !Array.isArray(catalog.plugins)
    ) {
      return new PluginHostBridgeError('request_aborted', 'Plugin catalog became unavailable');
    }
    const livePlugin = catalog.plugins.find((candidate) => candidate.id === initialPluginId);
    if (!livePlugin || !livePlugin.effectiveEnabled || livePlugin.fused === true) {
      return new PluginHostBridgeError('request_aborted', 'Plugin is no longer active');
    }

    if (routeBinding !== null) {
      const liveRawGen = livePlugin.runtimeGeneration;
      const liveGen =
        typeof liveRawGen === 'number' && Number.isSafeInteger(liveRawGen) && liveRawGen > 0
          ? liveRawGen
          : null;
      const liveSha = resolveValidArtifactSha256(livePlugin.artifactSha256);
      if (liveGen !== routeBinding.runtimeGeneration || liveSha !== routeBinding.artifactSha256) {
        return new PluginHostBridgeError(
          'runtime_changed',
          'Plugin runtime identity changed while request was in flight'
        );
      }
      const liveRoutes = normalizeDeclaredRoutes(livePlugin);
      const stillDeclared = liveRoutes.some(
        (route) => route.method === routeBinding.method && route.path === routeBinding.fullPath
      );
      if (!stillDeclared) {
        return new PluginHostBridgeError(
          'route_revoked',
          `Route ${routeBinding.method} ${routeBinding.fullPath} was revoked while request was in flight`
        );
      }
    }

    return null;
  };

  const controller = new AbortController();
  let abortFailure: PluginHostBridgeError | null = null;
  let controllerRegistered = false;
  let callerListenerAttached = false;
  let iframeLoadListenerAttached = false;
  let callerPageHideListenerAttached = false;
  let timeoutTimer: number | null = null;
  let unsubAuth: (() => void) | null = null;
  let unsubCatalog: (() => void) | null = null;

  const triggerAbort = (error: PluginHostBridgeError, reason?: unknown) => {
    if (!abortFailure) {
      abortFailure = error;
    }
    try {
      controller.abort(reason ?? error);
    } catch {
      // Ignore abort errors on already-aborted controllers.
    }
  };

  const onCallerAbort = () => {
    triggerAbort(
      new PluginHostBridgeError('request_aborted', 'Plugin bridge request was aborted'),
      callerSignal?.reason
    );
  };

  const abortIfInvalid = () => {
    const invalidError = validateCallerAndRuntime();
    if (invalidError) {
      triggerAbort(invalidError);
    }
  };

  const onFrameLoad = () => {
    abortIfInvalid();
  };

  const onPageHide = () => {
    triggerAbort(
      new PluginHostBridgeError('request_aborted', 'Plugin iframe unloaded while request was in flight')
    );
  };

  try {
    entry.inFlightControllers.add(controller);
    controllerRegistered = true;

    if (callerSignal) {
      callerSignal.addEventListener('abort', onCallerAbort, { once: true });
      callerListenerAttached = true;
      if (callerSignal.aborted) {
        onCallerAbort();
        throw abortFailure!;
      }
    }

    timeoutTimer = globalThis.setTimeout(() => {
      triggerAbort(
        new PluginHostBridgeError(
          'request_timeout',
          `Plugin bridge request timed out after ${timeoutMs}ms`
        )
      );
    }, timeoutMs);

    try {
      if (typeof entry.iframe.addEventListener === 'function') {
        entry.iframe.addEventListener('load', onFrameLoad);
        iframeLoadListenerAttached = true;
      }
    } catch {
      // Ignore listener attachment errors on minimal mock iframes.
    }

    try {
      if (typeof callerWin.addEventListener === 'function') {
        callerWin.addEventListener('pagehide', onPageHide, { once: true });
        callerPageHideListenerAttached = true;
      }
    } catch {
      // Ignore listener attachment errors on inaccessible or minimal mock windows.
    }

    unsubAuth =
      typeof useAuthStore?.subscribe === 'function' ? useAuthStore.subscribe(abortIfInvalid) : null;
    unsubCatalog =
      typeof usePluginCatalogStore?.subscribe === 'function'
        ? usePluginCatalogStore.subscribe(abortIfInvalid)
        : null;

    const initialInvalid = validateCallerAndRuntime();
    if (initialInvalid) {
      throw initialInvalid;
    }

    let onFetchAbort: (() => void) | null = null;
    const fetchAbortPromise = new Promise<never>((_resolve, reject) => {
      onFetchAbort = () => {
        reject(
          abortFailure ??
            new PluginHostBridgeError('request_aborted', 'Plugin bridge request was aborted')
        );
      };
      controller.signal.addEventListener('abort', onFetchAbort, { once: true });
    });
    fetchAbortPromise.catch(() => {});

    const fetchPromise = fetchImpl(targetUrl, {
      method,
      headers: requestHeaders,
      ...(rawBody !== undefined ? { body: rawBody } : {}),
      credentials: bridge.credentials,
      redirect: 'error',
      cache: 'no-store',
      signal: controller.signal,
    });
    void fetchPromise.then(
      (lateResp) => {
        if (controller.signal.aborted) {
          void lateResp?.body?.cancel?.().catch(() => {});
        }
      },
      () => {}
    );

    let response: Response;
    try {
      response = await Promise.race([fetchPromise, fetchAbortPromise]);
    } finally {
      if (onFetchAbort) {
        controller.signal.removeEventListener('abort', onFetchAbort);
      }
    }

    if (abortFailure) {
      void response.body?.cancel?.().catch(() => {});
      throw abortFailure;
    }

    if (isBlockedBridgeRedirectResponse(response)) {
      void response.body?.cancel?.().catch(() => {});
      throw new PluginHostBridgeError('redirect_blocked', 'Redirects are blocked on plugin bridge requests');
    }

    const postFetchInvalid = validateCallerAndRuntime();
    if (postFetchInvalid) {
      void response.body?.cancel?.().catch(() => {});
      throw postFetchInvalid;
    }

    const { etag, contentType, headers: safeHeaders } = readSafeResponseHeaders(response);
    const hasNoResponseBody =
      method === 'HEAD' ||
      response.status === 204 ||
      response.status === 205 ||
      response.status === 304;

    if (!hasNoResponseBody && isBlockedBridgeResponseContentType(contentType)) {
      void response.body?.cancel?.()?.catch?.(() => {});
      throw new PluginHostBridgeError(
        'unsupported_response_content_type',
        'Host bridge only supports UTF-8 text and JSON responses'
      );
    }

    const bodyText = hasNoResponseBody
      ? ''
      : await readBoundedResponseText(
          response,
          MAX_RESPONSE_BODY_BYTES,
          controller.signal,
          () => abortFailure
        );

    if (abortFailure) {
      throw abortFailure;
    }

    const preDeliveryInvalid = validateCallerAndRuntime();
    if (preDeliveryInvalid) {
      throw preDeliveryInvalid;
    }

    const errorCode = parseJsonErrorCode(response.ok, contentType, bodyText);

    return Object.freeze({
      ok: response.ok,
      status: response.status,
      statusText: typeof response.statusText === 'string' ? response.statusText : '',
      etag,
      contentType,
      headers: safeHeaders,
      body: bodyText,
      errorCode,
    });
  } catch (err) {
    if (err instanceof PluginHostBridgeError) {
      throw err;
    }
    if (abortFailure) {
      throw abortFailure;
    }
    if (controller.signal.aborted || callerSignal?.aborted) {
      throw new PluginHostBridgeError('request_aborted', 'Plugin bridge request was aborted');
    }
    const message = err instanceof Error && err.message ? err.message : 'Plugin bridge request failed';
    throw new PluginHostBridgeError('request_failed', message);
  } finally {
    if (timeoutTimer !== null) {
      globalThis.clearTimeout(timeoutTimer);
      timeoutTimer = null;
    }
    if (controllerRegistered) {
      entry.inFlightControllers.delete(controller);
    }
    if (callerListenerAttached && callerSignal) {
      try {
        callerSignal.removeEventListener('abort', onCallerAbort);
      } catch {
        // Ignore teardown failures on hostile or non-standard signals.
      }
    }
    if (iframeLoadListenerAttached) {
      try {
        entry.iframe.removeEventListener?.('load', onFrameLoad);
      } catch {
        // Ignore teardown failures on detached or mock iframes.
      }
    }
    if (callerPageHideListenerAttached) {
      try {
        callerWin.removeEventListener?.('pagehide', onPageHide);
      } catch {
        // Ignore teardown failures on detached or mock windows.
      }
    }
    try {
      unsubAuth?.();
    } catch {
      // Ignore store unsubscribe errors during teardown.
    }
    try {
      unsubCatalog?.();
    } catch {
      // Ignore store unsubscribe errors during teardown.
    }
  }
}

const getBridgeContextImpl = (callerWindow: unknown): PluginHostBridgeContext | null => {
  const resolved = resolveLiveRegisteredCaller(callerWindow);
  return resolved ? resolved.bridge : null;
};

const isValidShimNoticeKind = (kind: unknown): kind is PluginHostBridgeShimNoticeKind =>
  kind === 'undeclared_management_route' || kind === 'unsupported_response';

export function reportPluginHostBridgeShimNotice(
  callerWindow: unknown,
  kind: unknown
): boolean {
  if (!isValidShimNoticeKind(kind)) {
    return false;
  }
  const resolved = resolveLiveRegisteredCaller(callerWindow);
  if (!resolved || resolved.bridge.mode !== 'full-web') {
    return false;
  }
  if (typeof resolved.entry.onShimNotice === 'function') {
    try {
      resolved.entry.onShimNotice(Object.freeze({ kind }));
    } catch {
      // Never allow host notice listeners to propagate errors to callers.
    }
  }
  return true;
}

const createRefreshResult = (
  status: PluginHostBridgeRefreshStatus,
  bridge: PluginHostBridgeContext | null,
  retryAfterMs?: number
): PluginHostBridgeRefreshResult =>
  Object.freeze(retryAfterMs === undefined ? { status, bridge } : { status, bridge, retryAfterMs });

const isCatalogRevoked = (): boolean => {
  const catalog =
    typeof usePluginCatalogStore?.getState === 'function' ? usePluginCatalogStore.getState() : null;
  return catalog?.status === 'revoked';
};

const readCallerDocument = (callerWin: Window): Document | null => {
  try {
    return callerWin.document ?? null;
  } catch {
    return null;
  }
};

interface ParsedPluginHostBridgeRefreshOptions {
  observedGeneration?: number;
}

const readRefreshOptions = (
  options: unknown
): ParsedPluginHostBridgeRefreshOptions | null => {
  if (options === undefined) {
    return {};
  }
  if (!isPlainRecord(options)) {
    return null;
  }
  const rawObservedGeneration = readOwn(options, 'observedGeneration');
  if (rawObservedGeneration === undefined) {
    return {};
  }
  if (
    typeof rawObservedGeneration !== 'number' ||
    !Number.isSafeInteger(rawObservedGeneration) ||
    rawObservedGeneration <= 0
  ) {
    return null;
  }
  return { observedGeneration: rawObservedGeneration };
};

export async function executePluginHostBridgeRefresh(
  callerWindow: unknown,
  options?: PluginHostBridgeRefreshOptions
): Promise<PluginHostBridgeRefreshResult> {
  const resolved = resolveLiveRegisteredCaller(callerWindow);
  if (!resolved) {
    return isCatalogRevoked()
      ? createRefreshResult('revoked', null)
      : createRefreshResult('unavailable', null);
  }

  const { entry, callerWin, bridge } = resolved;
  const parsedOptions = readRefreshOptions(options);
  if (!parsedOptions) {
    return createRefreshResult('unavailable', null);
  }
  const { observedGeneration } = parsedOptions;
  const initialEpoch = entry.epoch;
  const initialDocument = readCallerDocument(callerWin);
  if (!initialDocument) {
    return createRefreshResult('unavailable', null);
  }
  const initialSemanticKey = computeBridgeSemanticKey(bridge);
  const initialGeneration = bridge.runtimeGeneration;

  let refreshPromise: Promise<{ outcome: PluginCatalogRefreshOutcome; thrown: boolean }>;
  const existingInFlight = entry.inFlightRefresh;
  if (
    existingInFlight &&
    existingInFlight.epoch === initialEpoch &&
    existingInFlight.document === initialDocument
  ) {
    refreshPromise = existingInFlight.promise;
  } else {
    const nowMs = Date.now();
    if (entry.lastRefreshAtMs !== undefined) {
      const elapsedMs = nowMs - entry.lastRefreshAtMs;
      if (elapsedMs >= 0 && elapsedMs < PLUGIN_HOST_BRIDGE_REFRESH_COOLDOWN_MS) {
        if (
          observedGeneration !== undefined &&
          bridge.runtimeGeneration !== observedGeneration
        ) {
          return createRefreshResult('updated', bridge);
        }
        return createRefreshResult(
          'throttled',
          bridge,
          Math.max(1, PLUGIN_HOST_BRIDGE_REFRESH_COOLDOWN_MS - elapsedMs)
        );
      }
    }

    const catalogState =
      typeof usePluginCatalogStore?.getState === 'function'
        ? usePluginCatalogStore.getState()
        : null;
    const refreshCatalog =
      catalogState && typeof catalogState.refreshCatalogCoalesced === 'function'
        ? catalogState.refreshCatalogCoalesced
        : null;
    if (!refreshCatalog) {
      return createRefreshResult('unavailable', null);
    }

    entry.lastRefreshAtMs = nowMs;
    const wrappedPromise = (async (): Promise<{
      outcome: PluginCatalogRefreshOutcome;
      thrown: boolean;
    }> => {
      try {
        const outcome = await refreshCatalog();
        return { outcome, thrown: false };
      } catch {
        return { outcome: 'failed', thrown: true };
      }
    })().finally(() => {
      if (entry.inFlightRefresh === inFlightRecord) {
        entry.inFlightRefresh = undefined;
      }
    });
    const inFlightRecord: NonNullable<RegisteredEntry['inFlightRefresh']> = {
      epoch: initialEpoch,
      document: initialDocument,
      promise: wrappedPromise,
    };
    entry.inFlightRefresh = inFlightRecord;
    refreshPromise = wrappedPromise;
  }

  const { outcome, thrown } = await refreshPromise;

  const currentEntry = registeredEntries.get(entry.iframe);
  const documentStillCurrent =
    Boolean(initialDocument) && readCallerDocument(callerWin) === initialDocument;
  const epochStillCurrent = entry.epoch === initialEpoch;

  if (!documentStillCurrent || !epochStillCurrent) {
    return createRefreshResult('superseded', null);
  }
  if (currentEntry !== entry) {
    if (!thrown && outcome === 'revoked' && currentEntry === undefined && isCatalogRevoked()) {
      return createRefreshResult('revoked', null);
    }
    return createRefreshResult('superseded', null);
  }

  if (thrown || outcome === 'failed') {
    return createRefreshResult('failed', getLivePluginHostBridgeContextForWindow(callerWin));
  }
  if (outcome === 'revoked') {
    return createRefreshResult('revoked', null);
  }
  if (outcome === 'unavailable') {
    return createRefreshResult('unavailable', null);
  }
  if (outcome === 'superseded') {
    return createRefreshResult('superseded', getLivePluginHostBridgeContextForWindow(callerWin));
  }

  const nextBridge = getLivePluginHostBridgeContextForWindow(callerWin);
  if (!nextBridge) {
    return isCatalogRevoked()
      ? createRefreshResult('revoked', null)
      : createRefreshResult('unavailable', null);
  }

  const nextSemanticKey = computeBridgeSemanticKey(nextBridge);
  const generationMismatch =
    typeof observedGeneration === 'number' && nextBridge.runtimeGeneration !== observedGeneration;
  if (
    nextSemanticKey !== initialSemanticKey ||
    generationMismatch ||
    nextBridge.runtimeGeneration !== initialGeneration
  ) {
    return createRefreshResult('updated', nextBridge);
  }
  return createRefreshResult('unchanged', nextBridge);
}

const delegate: PluginHostBridgeDelegate = hotData?.delegate ??
  existingDevSlot?.delegate ?? {
    getBridgeContext: getBridgeContextImpl,
    request: executePluginHostBridgeRequest,
    refreshBridge: executePluginHostBridgeRefresh,
    reportShimNotice: reportPluginHostBridgeShimNotice,
  };
delegate.getBridgeContext = getBridgeContextImpl;
delegate.request = executePluginHostBridgeRequest;
delegate.refreshBridge = executePluginHostBridgeRefresh;
delegate.reportShimNotice = reportPluginHostBridgeShimNotice;

const facade: PluginHostBridgeFacade =
  hotData?.facade ??
  existingDevSlot?.facade ??
  Object.freeze({
    version: 1 as const,
    getBridgeContext(callerWindow: unknown): PluginHostBridgeContext | null {
      return delegate.getBridgeContext(callerWindow);
    },
    request(
      callerWindow: unknown,
      req: PluginHostBridgeRequest
    ): Promise<PluginHostBridgeResponse> {
      return delegate.request(callerWindow, req);
    },
    refreshBridge(
      callerWindow: unknown,
      options?: PluginHostBridgeRefreshOptions
    ): Promise<PluginHostBridgeRefreshResult> {
      return delegate.refreshBridge(callerWindow, options);
    },
    reportShimNotice(callerWindow: unknown, kind: PluginHostBridgeShimNoticeKind): boolean {
      return delegate.reportShimNotice(callerWindow, kind);
    },
  });

const unregisterCleanupListener = registerPluginHostBridgeCleanupListener(() => {
  clearAllPluginHostBridges();
});

const disposeCurrentModuleInstance = () => {
  unregisterCleanupListener();
  clearAllPluginHostBridges();
};

const currentDevSlot: PluginHostBridgeDevSlot = existingDevSlot ?? {
  delegate,
  facade,
  cleanupPrevious: disposeCurrentModuleInstance,
};
currentDevSlot.delegate = delegate;
currentDevSlot.facade = facade;
currentDevSlot.cleanupPrevious = disposeCurrentModuleInstance;

export function ensurePluginHostBridgeFacade(): PluginHostBridgeFacade | null {
  if (typeof window === 'undefined' || !window) {
    return null;
  }
  const existing = Object.getOwnPropertyDescriptor(window, PLUGIN_HOST_GLOBAL_KEY);
  if (existing?.value === facade) {
    writeDevRebindSlot(currentDevSlot);
    return facade;
  }
  if (existing && !existing.configurable) {
    return (existing.value as PluginHostBridgeFacade) ?? null;
  }
  try {
    Object.defineProperty(window, PLUGIN_HOST_GLOBAL_KEY, {
      value: facade,
      writable: false,
      configurable: isDevOrTestEnvironment(),
      enumerable: false,
    });
    writeDevRebindSlot(currentDevSlot);
    return facade;
  } catch {
    return null;
  }
}

export function registerPluginHostBridge(
  iframe: HTMLIFrameElement,
  options: RegisterPluginHostBridgeOptions
): number | null {
  ensurePluginHostBridgeFacade();
  if (!iframe || typeof iframe !== 'object') {
    return null;
  }
  if (!isValidPluginId(options.pluginId)) {
    return null;
  }
  const validatedBase = normalizeAndValidateSameOriginApiBase(options.apiBase);
  if (!validatedBase) {
    const existingInvalid = registeredEntries.get(iframe);
    if (existingInvalid) {
      abortEntryInFlightRequests(existingInvalid);
      registeredEntries.delete(iframe);
    }
    return null;
  }

  const existing = registeredEntries.get(iframe);
  if (
    existing &&
    existing.pluginId === options.pluginId &&
    existing.normalizedApiBase === validatedBase.normalizedApiBase
  ) {
    existing.onShimNotice = options.onShimNotice;
    return existing.epoch;
  }

  if (existing) {
    abortEntryInFlightRequests(existing);
    registeredEntries.delete(iframe);
  }

  counters.registrationEpoch += 1;
  counters.bridgeRevision += 1;
  const entry: RegisteredEntry = {
    iframe,
    pluginId: options.pluginId,
    normalizedApiBase: validatedBase.normalizedApiBase,
    epoch: counters.registrationEpoch,
    bridgeRevision: counters.bridgeRevision,
    lastSemanticKey: null,
    inFlightControllers: new Set(),
    onShimNotice: options.onShimNotice,
  };
  registeredEntries.set(iframe, entry);
  return entry.epoch;
}

export function isPluginHostBridgeRegistered(
  iframe: HTMLIFrameElement | null | undefined,
  epoch?: number
): boolean {
  if (!iframe) return false;
  const entry = registeredEntries.get(iframe);
  if (!entry) return false;
  return epoch === undefined ? true : entry.epoch === epoch;
}

export function unregisterPluginHostBridge(
  iframe: HTMLIFrameElement | null | undefined,
  epoch?: number
): void {
  if (!iframe) return;
  const entry = registeredEntries.get(iframe);
  if (!entry) return;
  if (epoch !== undefined && entry.epoch !== epoch) {
    return;
  }
  abortEntryInFlightRequests(entry);
  registeredEntries.delete(iframe);
}

export function clearAllPluginHostBridges(): void {
  if (registeredEntries.size === 0) return;
  const entries = Array.from(registeredEntries.values());
  registeredEntries.clear();
  for (const entry of entries) {
    abortEntryInFlightRequests(entry);
  }
}

export function resolvePluginHostBridgeSnapshot(
  iframe: HTMLIFrameElement | null | undefined,
  input: Omit<BuildPluginHostBridgeContextInput, 'bridgeRevision'>
): PluginHostBridgeContext | null {
  const entry = iframe ? registeredEntries.get(iframe) : undefined;
  if (entry && entry.pluginId === input.pluginId) {
    return syncEntryRevisionAndFreeze(entry, input);
  }
  return buildPluginHostBridgeContext({
    ...input,
    bridgeRevision: counters.bridgeRevision || 1,
  });
}

export function getLivePluginHostBridgeContextForWindow(
  callerWindow: unknown
): PluginHostBridgeContext | null {
  return getBridgeContextImpl(callerWindow);
}

export function __resetPluginHostBridgeRegistryForTests(): void {
  clearAllPluginHostBridges();
  counters.registrationEpoch = 0;
  counters.bridgeRevision = 0;
  if (isDevOrTestEnvironment() && typeof window !== 'undefined' && window) {
    const liveSlot = readDevRebindSlot();
    if (liveSlot && liveSlot.facade !== facade) {
      try {
        liveSlot.cleanupPrevious?.();
      } catch {
        // Ignore cleanup errors from replaced module instances.
      }
    }
    try {
      Reflect.deleteProperty(window, DEV_REBIND_SLOT_KEY);
    } catch {
      // Ignore non-configurable test stubs.
    }
    const descriptor = Object.getOwnPropertyDescriptor(window, PLUGIN_HOST_GLOBAL_KEY);
    if (descriptor?.configurable) {
      Reflect.deleteProperty(window, PLUGIN_HOST_GLOBAL_KEY);
    }
  }
}

ensurePluginHostBridgeFacade();

if (import.meta.hot) {
  import.meta.hot.dispose((data) => {
    unregisterCleanupListener();
    const nextHotData = data as PluginHostBridgeHotData;
    nextHotData.delegate = delegate;
    nextHotData.facade = facade;
    nextHotData.registeredEntries = registeredEntries;
    nextHotData.counters = counters;
  });
}
