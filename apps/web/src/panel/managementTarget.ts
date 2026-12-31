// The legacy CPA client remains the Panel transport. Its relative endpoint
// paths must stay beneath the configured CPA Management namespace.
const ALLOWED_V8_MANAGEMENT_PATHS: Record<string, true> = {
  '/config': true,
  '/config.yaml': true,
  '/config/access/api-keys': true,
  '/config/api-keys': true,
  '/config/api-keys/gemini': true,
  '/config/api-keys/interactions': true,
  '/config/api-keys/vertex': true,
  '/config/api-keys/codex': true,
  '/config/api-keys/claude': true,
  '/config/api-keys/xai': true,
  '/config/api-keys/meta': true,
  '/config/api-keys/openai-compatibility': true,
  '/config/observability/logs/debug': true,
  '/config/observability/logs/logging-to-file': true,
  '/config/observability/logs/request-log': true,
  '/config/observability/logs/logs-max-total-size-mb': true,
  '/config/observability/logs/error-logs-max-files': true,
  '/config/observability/usage/usage-statistics-enabled': true,
  '/config/requests/proxy-url': true,
  '/config/routing/retry/request-retry': true,
  '/config/routing/force-model-prefix': true,
  '/config/routing/strategy': true,
  '/config/oauth/providers/aistudio/ws-auth': true,
  '/config/oauth/excluded-models': true,
  '/config/oauth/model-alias': true,
  '/credentials': true,
  '/credentials/status': true,
  '/credentials/fields': true,
  '/credentials/download': true,
  '/credentials/models': true,
  '/credentials/refresh': true,
  '/routing/cooldown/reset': true,
  '/oauth/auth-url': true,
  '/oauth/status': true,
  '/oauth/session': true,
  '/oauth/callback': true,
  '/oauth/siwc/bind': true,
  '/oauth/import': true,
  '/observability/logs': true,
  '/observability/logs/errors': true,
  '/observability/usage/api-keys': true,
  '/plugins': true,
  '/plugins/store': true,
  '/server/latest-version': true,
  '/requests/api-call': true,
  '/models/refresh': true,
};

const PLUGIN_ID_SEGMENT_PATTERN = /^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/;

const isValidPluginIdSegment = (segment: string): boolean =>
  PLUGIN_ID_SEGMENT_PATTERN.test(segment) && !segment.includes('..');

const isSafeSinglePathSegment = (segment: string): boolean => {
  if (!segment || segment.length > 256) return false;
  if (/%(?![0-9a-fA-F]{2})/.test(segment)) return false;
  if (/%(?:2e|2f|5c)/i.test(segment)) return false;
  let decoded: string;
  try {
    decoded = decodeURIComponent(segment);
  } catch {
    return false;
  }
  if (!decoded || decoded.trim().length === 0) return false;
  if (segment.includes('..') || decoded.includes('..')) return false;
  if (segment.startsWith('.') || decoded.startsWith('.')) return false;
  if (/[/\\?#]/.test(decoded)) return false;
  for (let index = 0; index < decoded.length; index += 1) {
    const code = decoded.charCodeAt(index);
    if (code <= 0x1f || code === 0x7f) return false;
  }
  if (/%(?:2e|2f|5c)/i.test(decoded)) return false;
  return true;
};

const V8_DYNAMIC_PATH_MATCHERS: ReadonlyArray<{
  pattern: RegExp;
  validate: (segment: string) => boolean;
}> = [
  {
    pattern: /^\/config\/oauth\/excluded-models\/([^/]+)$/,
    validate: isSafeSinglePathSegment,
  },
  {
    pattern: /^\/config\/oauth\/model-alias\/([^/]+)$/,
    validate: isSafeSinglePathSegment,
  },
  {
    pattern: /^\/config\/plugins\/configs\/([^/]+)$/,
    validate: isValidPluginIdSegment,
  },
  {
    pattern: /^\/routing\/model-definitions\/([^/]+)$/,
    validate: isSafeSinglePathSegment,
  },
  {
    pattern: /^\/observability\/logs\/errors\/([^/]+)$/,
    validate: isSafeSinglePathSegment,
  },
  {
    pattern: /^\/observability\/logs\/requests\/([^/]+)$/,
    validate: isSafeSinglePathSegment,
  },
  {
    pattern: /^\/plugins\/([^/]+)$/,
    validate: isValidPluginIdSegment,
  },
  {
    pattern: /^\/plugins\/([^/]+)\/quota$/,
    validate: isValidPluginIdSegment,
  },
  {
    pattern: /^\/plugins\/store\/([^/]+)\/install$/,
    validate: isValidPluginIdSegment,
  },
];

const PLUGIN_EXTENSION_MANIFEST_PATH_PATTERN =
  /^\/plugin-routes\/([^/]+)\/cpamp-ext\/([^/]+)\/manifest$/;

const isAllowedV8ManagementPath = (path: string): boolean => {
  if (Object.prototype.hasOwnProperty.call(ALLOWED_V8_MANAGEMENT_PATHS, path)) {
    return true;
  }
  const manifestMatch = PLUGIN_EXTENSION_MANIFEST_PATH_PATTERN.exec(path);
  if (manifestMatch) {
    return isValidPluginIdSegment(manifestMatch[1]) && manifestMatch[1] === manifestMatch[2];
  }
  return V8_DYNAMIC_PATH_MATCHERS.some(({ pattern, validate }) => {
    const match = pattern.exec(path);
    return Boolean(match && validate(match[1]));
  });
};

const DISALLOWED_BASE_CHAR_PATTERN = /[\\?#]/;

export function assertPanelManagementTarget(base: string, resource: string): void {
  const path = resource.split('?')[0];
  const normalizedBase = base.trim().replace(/\/+$/, '');
  const lowerBase = normalizedBase.toLowerCase();
  const isV0Base = lowerBase.endsWith('/v0/management');
  const isV8Base = lowerBase.endsWith('/v8/management');
  const fullWebLegacyBridge = /\/api\/v2\/cpamp\/v0\/management$/i.test(normalizedBase);
  const fullWebV8Bridge = /\/api\/v2\/cpamp\/v8\/management$/i.test(normalizedBase);
  if (
    normalizedBase.startsWith('//') ||
    DISALLOWED_BASE_CHAR_PATTERN.test(normalizedBase) ||
    (!isV0Base && !isV8Base) ||
    (/\/api\/v2(?:\/|$)/i.test(normalizedBase) &&
      !(isV0Base ? fullWebLegacyBridge : fullWebV8Bridge)) ||
    !path.startsWith('/') ||
    path.includes('//') ||
    /[\\#]/.test(resource) ||
    /%(?:2e|5c)/i.test(path) ||
    path.split('/').some((segment) => segment === '.' || segment === '..') ||
    /^\/api\/v2(?:\/|$)/i.test(path) ||
    (isV8Base && !isAllowedV8ManagementPath(path))
  ) {
    throw new Error('Panel Lite requests require a CPA Management target');
  }
}
