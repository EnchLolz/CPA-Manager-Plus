import type { PluginListEntry } from '@/types';
import { normalizeApiBase } from '@/utils/connection';

export const PLUGIN_RESOURCE_PATH_PREFIX = '/v0/resource/plugins/';
export const PLUGIN_ID_PATTERN = /^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/;
export const MAX_PLUGIN_DATA_IMAGE_BYTES = 65536;

const OWNED_PLUGIN_DATA_IMAGE_PATTERN =
  /^data:image\/(?:png|jpeg|webp);base64,([A-Za-z0-9+/]+={0,2})$/;

const hasControlChar = (value: string): boolean => {
  for (let index = 0; index < value.length; index += 1) {
    const code = value.charCodeAt(index);
    if ((code >= 0x00 && code <= 0x1f) || (code >= 0x7f && code <= 0x9f)) {
      return true;
    }
  }
  return false;
};

export const isValidPluginId = (pluginId: string): boolean =>
  typeof pluginId === 'string' && PLUGIN_ID_PATTERN.test(pluginId) && !pluginId.includes('..');

export const getPluginTitle = (plugin: Pick<PluginListEntry, 'id' | 'metadata'>): string =>
  plugin.metadata?.name.trim() || plugin.id;

// A plugin page may only be loaded from this deployment's own plugin resource
// namespace. External http(s), data:, blob: and bare relative targets are
// unsupported so only same-origin prefix URLs stay under Manager control.
export const isSupportedPluginResourcePath = (value: string): boolean => {
  if (typeof value !== 'string') return false;
  const trimmed = value.trim();
  if (!trimmed.startsWith(PLUGIN_RESOURCE_PATH_PREFIX)) return false;
  // Reject scheme-relative and backslash aliases, fragment identifiers,
  // control characters, whitespace, encoded separators, and any dot segment
  // that would escape the namespace after normalization. Percent encoding is
  // refused outright: the Manager's plugin resource predicate only admits paths
  // whose escaped form equals the decoded form.
  if (hasControlChar(trimmed) || /[\\\s%#]/.test(trimmed)) return false;
  if (trimmed.includes('//') || trimmed.includes('/./') || trimmed.includes('/../')) return false;
  if (trimmed.endsWith('/..') || trimmed.endsWith('/.')) return false;
  const rest = trimmed.slice(PLUGIN_RESOURCE_PATH_PREFIX.length);
  const slashIndex = rest.indexOf('/');
  if (slashIndex <= 0) return false;
  const pluginIdSegment = rest.slice(0, slashIndex);
  const subpath = rest.slice(slashIndex + 1);
  if (!isValidPluginId(pluginIdSegment) || !subpath) return false;
  // The namespace is served from the origin root, not below the Manager API
  // prefix, so the remainder must stay a plain relative path.
  return !/^[a-z][a-z0-9+.-]*:/i.test(rest) && !rest.startsWith('/');
};

// Strictly binds a plugin document path to the exact declaring pluginId
// without query strings, fragments, colon schemes, or trailing slashes.
export const isOwnedPluginDocumentPath = (pluginId: string, value: string): boolean => {
  if (!isValidPluginId(pluginId) || typeof value !== 'string') return false;
  const trimmed = value.trim();
  const expectedPrefix = `${PLUGIN_RESOURCE_PATH_PREFIX}${pluginId}/`;
  if (!trimmed.startsWith(expectedPrefix)) return false;
  const subpath = trimmed.slice(expectedPrefix.length);
  if (!subpath) return false;
  if (hasControlChar(trimmed) || /[?#\\%:\s]/.test(trimmed)) return false;
  if (trimmed.includes('..') || trimmed.includes('//') || trimmed.includes('/./')) return false;
  if (trimmed.endsWith('/.') || trimmed.endsWith('/')) return false;
  return true;
};

const documentOrigin = (): string => {
  if (typeof window === 'undefined') return '';
  const origin = window.location?.origin;
  if (typeof origin !== 'string' || !origin || origin === 'null') return '';
  try {
    const parsed = new URL(origin);
    return parsed.protocol === 'http:' || parsed.protocol === 'https:' ? parsed.origin : '';
  } catch {
    return '';
  }
};

const resolveSameOriginForApiBase = (apiBase: string): string => {
  const origin = documentOrigin();
  if (!origin) return '';
  const rawBase = (apiBase || '').trim();
  if (!rawBase) return origin;
  if (rawBase.startsWith('//')) return '';
  const base = normalizeApiBase(rawBase);
  if (!base) return origin;
  try {
    if (new URL(base, origin).origin !== origin) return '';
  } catch {
    return '';
  }
  return origin;
};

// Plugin resources are answered at the origin root by the Manager proxy. The
// console's configured API base therefore contributes only its origin: the
// `/api/v2/cpamp` namespace never serves plugin documents, and a cross-origin
// base cannot satisfy the admin document's `frame-src 'self'` policy.
export const resolvePluginAssetURL = (value: string, apiBase: string): string => {
  if (typeof value !== 'string') return '';
  const trimmed = value.trim();
  if (!isSupportedPluginResourcePath(trimmed)) return '';
  const origin = resolveSameOriginForApiBase(apiBase);
  return origin ? `${origin}${trimmed}` : '';
};

export const resolveOwnedPluginDocumentURL = (
  pluginId: string,
  value: string,
  apiBase: string
): string => {
  if (typeof value !== 'string') return '';
  const trimmed = value.trim();
  if (!isOwnedPluginDocumentPath(pluginId, trimmed)) return '';
  const origin = resolveSameOriginForApiBase(apiBase);
  return origin ? `${origin}${trimmed}` : '';
};

export const isOwnedPluginImageSource = (pluginId: string, value: string): boolean => {
  if (!isValidPluginId(pluginId) || typeof value !== 'string') return false;
  const trimmed = value.trim();
  if (isOwnedPluginDocumentPath(pluginId, trimmed)) return true;
  const dataMatch = OWNED_PLUGIN_DATA_IMAGE_PATTERN.exec(trimmed);
  if (!dataMatch) return false;
  const rawByteLength = new TextEncoder().encode(trimmed).byteLength;
  if (rawByteLength > MAX_PLUGIN_DATA_IMAGE_BYTES) return false;
  const b64 = dataMatch[1];
  const padding = b64.endsWith('==') ? 2 : b64.endsWith('=') ? 1 : 0;
  const decodedEstimate = Math.floor((b64.length * 3) / 4) - padding;
  return decodedEstimate > 0 && decodedEstimate <= MAX_PLUGIN_DATA_IMAGE_BYTES;
};

export const resolveOwnedPluginImageURL = (
  pluginId: string,
  value: string,
  apiBase: string
): string => {
  if (!isValidPluginId(pluginId) || typeof value !== 'string') return '';
  const trimmed = value.trim();
  if (trimmed.startsWith('data:')) {
    return isOwnedPluginImageSource(pluginId, trimmed) ? trimmed : '';
  }
  return resolveOwnedPluginDocumentURL(pluginId, trimmed, apiBase);
};
