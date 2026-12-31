import type { ApiCallResult } from '@/services/api/apiCall';
import { maskSensitiveText } from '@/utils/format';
import { isRecord } from '@/utils/helpers';

export type AntigravityErrorActionKind = 'validation' | 'appeal';

export interface AntigravityQuotaValidation {
  url?: string;
  kind?: AntigravityErrorActionKind;
}

export interface AntigravityErrorActionLink {
  url: string;
  kind: AntigravityErrorActionKind;
}

const VALIDATION_TRUSTED_HOSTS: Record<string, true> = {
  'accounts.google.com': true,
};
const APPEAL_TRUSTED_HOSTS: Record<string, true> = {
  'accounts.google.com': true,
  'forms.gle': true,
  'docs.google.com': true,
  'support.google.com': true,
};

const REDACTED_MARKER_RE = /\[redacted\]/i;
// eslint-disable-next-line no-control-regex
const CONTROL_OR_SPACE_RE = /[\s\u0000-\u001f\u007f]/;
const TRUNCATED_SUFFIX_RE = /(?:\.{3}|\u2026)$/;
const HTTPS_SCHEME_HINT_RE = /https(?::|\\u003a)/i;
const VALIDATION_CONTEXT_RE =
  /\b(?:validation[_ -]?required|verify your account|verify_account|verify|signin\/continue|accountchooser|servicelogin|tos[_ -]?violation|appeal)\b/i;
const APPEAL_CONTEXT_RE = /\b(?:tos[_ -]?violation|tos[_ -]?appeal|appeal[_ -]?url|appeal)\b/i;

const STRUCTURED_URL_KEY_RE =
  /"(?:validation_url|validationUrl|appeal_url|appealUrl|tos_appeal_url|tosAppealUrl)"\s*:\s*"/i;

const QUOTED_JSON_URL_FIELD_RE =
  /"(validation_url|validationUrl|appeal_url|appealUrl|tos_appeal_url|tosAppealUrl)"\s*:\s*"((?:[^"\\\r\n]|\\.)*)"/gi;

const INLINE_HTTPS_URL_RE =
  // eslint-disable-next-line no-control-regex
  /https(?::|\\u003a)(?:\/|\\\/|\\u002f){2}(?:\\u(?!(?:00(?:[01][0-9a-f]|2[027]|3[ce]|5c|60|7f|a0)|1680|200[0-9a]|202[89f]|205f|3000|feff))[0-9a-f]{4}|\\\/|[^\s\u0000-\u001f\u007f"'<>`\\])+/gi;
const ESCAPED_PROSE_DELIMITER_RE =
  /^(?:\\"|\\u(?:00(?:2[027]|3[cCeE]|60|[aA]0)|1680|200[0-9aA]|202[89fF]|205[fF]|3000|[fF][eE][fF][fF]))/;

const decodeJsonStringContent = (raw: string): string | null => {
  try {
    const decoded: unknown = JSON.parse(`"${raw}"`);
    return typeof decoded === 'string' ? decoded : null;
  } catch {
    return null;
  }
};

const hasBalancedDelimiter = (value: string, open: string, close: string): boolean => {
  let depth = 0;
  for (let i = 0; i < value.length; i += 1) {
    if (value[i] === open) depth += 1;
    else if (value[i] === close) depth -= 1;
    if (depth < 0) return false;
  }
  return depth === 0;
};

const trimTrailingUrlPunctuation = (raw: string): string => {
  let result = raw;
  while (result.length > 0) {
    if (TRUNCATED_SUFFIX_RE.test(result)) {
      return result;
    }
    const last = result[result.length - 1];
    if (last === '.' || last === ',' || last === ';' || last === ':' || last === '!' || last === '?') {
      result = result.slice(0, -1);
      continue;
    }
    if (last === ')' && !hasBalancedDelimiter(result, '(', ')')) {
      result = result.slice(0, -1);
      continue;
    }
    if (last === ']' && !hasBalancedDelimiter(result, '[', ']')) {
      result = result.slice(0, -1);
      continue;
    }
    if (last === '}' && !hasBalancedDelimiter(result, '{', '}')) {
      result = result.slice(0, -1);
      continue;
    }
    break;
  }
  return result;
};

export function parseTrustedAntigravityActionUrl(
  value: unknown,
  kind: AntigravityErrorActionKind = 'validation'
): string | undefined {
  if (typeof value !== 'string') return undefined;
  const trimmed = value.trim();
  if (
    !trimmed ||
    CONTROL_OR_SPACE_RE.test(trimmed) ||
    REDACTED_MARKER_RE.test(trimmed) ||
    TRUNCATED_SUFFIX_RE.test(trimmed) ||
    maskSensitiveText(trimmed) !== trimmed
  ) {
    return undefined;
  }

  try {
    const parsed = new URL(trimmed);
    if (
      parsed.protocol !== 'https:' ||
      parsed.username ||
      parsed.password ||
      parsed.port !== ''
    ) {
      return undefined;
    }
    const host = parsed.hostname.toLowerCase();
    const allowedHosts = kind === 'appeal' ? APPEAL_TRUSTED_HOSTS : VALIDATION_TRUSTED_HOSTS;
    if (!Object.prototype.hasOwnProperty.call(allowedHosts, host)) {
      return undefined;
    }
    if (
      kind === 'appeal' &&
      host === 'docs.google.com' &&
      !parsed.pathname.toLowerCase().startsWith('/forms/')
    ) {
      return undefined;
    }
    return parsed.href;
  } catch {
    return undefined;
  }
}

export function googleAccountsUrl(value: unknown): string | undefined {
  return parseTrustedAntigravityActionUrl(value, 'validation');
}

export class AntigravityValidationError extends Error {
  readonly status = 403;

  constructor(
    message: string,
    readonly url?: string,
    readonly actionKind: AntigravityErrorActionKind = 'validation'
  ) {
    super(message);
    this.name = 'AntigravityValidationError';
  }
}

const parseRecordPayload = (result: ApiCallResult): Record<string, unknown> | null => {
  if (isRecord(result.body)) return result.body;
  const rawText = typeof result.bodyText === 'string' ? result.bodyText.trim() : '';
  if (!rawText || !rawText.startsWith('{')) return null;
  try {
    const parsed: unknown = JSON.parse(rawText);
    return isRecord(parsed) ? parsed : null;
  } catch {
    return null;
  }
};

export function getAntigravityValidationError(
  result: ApiCallResult,
  fallbackMessage: string
): AntigravityValidationError | undefined {
  if (result.statusCode !== 403) return undefined;
  const payload = parseRecordPayload(result);
  if (!payload || !isRecord(payload.error)) return undefined;
  const { details, message } = payload.error;
  if (!Array.isArray(details)) return undefined;

  let validationRequired = false;
  let tosViolation = false;
  let validationUrl: string | undefined;
  let appealUrl: string | undefined;

  for (const detail of details) {
    if (!isRecord(detail)) continue;
    if (detail.reason === 'VALIDATION_REQUIRED') validationRequired = true;
    if (detail.reason === 'TOS_VIOLATION') tosViolation = true;
    if (isRecord(detail.metadata)) {
      validationUrl ??=
        googleAccountsUrl(detail.metadata.validation_url) ??
        googleAccountsUrl(detail.metadata.validationUrl);
      appealUrl ??=
        parseTrustedAntigravityActionUrl(detail.metadata.appeal_url, 'appeal') ??
        parseTrustedAntigravityActionUrl(detail.metadata.appealUrl, 'appeal');
    }
  }

  const resolvedMessage =
    typeof message === 'string' && message.trim() ? message.trim() : fallbackMessage;

  if (validationUrl) {
    return new AntigravityValidationError(resolvedMessage, validationUrl, 'validation');
  }
  if (appealUrl) {
    return new AntigravityValidationError(resolvedMessage, appealUrl, 'appeal');
  }
  if (validationRequired) {
    return new AntigravityValidationError(resolvedMessage, undefined, 'validation');
  }
  if (tosViolation) {
    return new AntigravityValidationError(resolvedMessage, undefined, 'appeal');
  }
  return undefined;
}

interface StructuredExtractionResult {
  link: AntigravityErrorActionLink | null;
  sawStructuredUrlField: boolean;
  decodedErrorMessage: string | null;
}

const hasOwnNonEmptyString = (record: Record<string, unknown>, keys: readonly string[]): boolean =>
  keys.some((key) => typeof record[key] === 'string' && record[key].trim().length > 0);

const STRUCTURED_VALIDATION_KEYS = ['validation_url', 'validationUrl'] as const;
const STRUCTURED_APPEAL_KEYS = [
  'tos_appeal_url',
  'tosAppealUrl',
  'appeal_url',
  'appealUrl',
] as const;

const extractActionLinkFromStructuredObject = (value: unknown): StructuredExtractionResult => {
  if (!isRecord(value)) {
    return { link: null, sawStructuredUrlField: false, decodedErrorMessage: null };
  }

  let sawStructuredUrlField =
    hasOwnNonEmptyString(value, STRUCTURED_VALIDATION_KEYS) ||
    hasOwnNonEmptyString(value, STRUCTURED_APPEAL_KEYS);

  const directValidation =
    googleAccountsUrl(value.validation_url) ?? googleAccountsUrl(value.validationUrl);
  if (directValidation) {
    return {
      link: { url: directValidation, kind: 'validation' },
      sawStructuredUrlField: true,
      decodedErrorMessage: null,
    };
  }

  const directAppeal =
    parseTrustedAntigravityActionUrl(value.tos_appeal_url, 'appeal') ??
    parseTrustedAntigravityActionUrl(value.tosAppealUrl, 'appeal') ??
    parseTrustedAntigravityActionUrl(value.appeal_url, 'appeal') ??
    parseTrustedAntigravityActionUrl(value.appealUrl, 'appeal');
  if (directAppeal) {
    return {
      link: { url: directAppeal, kind: 'appeal' },
      sawStructuredUrlField: true,
      decodedErrorMessage: null,
    };
  }

  const errorObj = isRecord(value.error) ? value.error : null;
  const decodedErrorMessage =
    errorObj && typeof errorObj.message === 'string' && errorObj.message.trim()
      ? errorObj.message.trim()
      : null;
  if (errorObj) {
    if (
      hasOwnNonEmptyString(errorObj, STRUCTURED_VALIDATION_KEYS) ||
      hasOwnNonEmptyString(errorObj, STRUCTURED_APPEAL_KEYS)
    ) {
      sawStructuredUrlField = true;
    }
    const errorValidation =
      googleAccountsUrl(errorObj.validation_url) ?? googleAccountsUrl(errorObj.validationUrl);
    if (errorValidation) {
      return {
        link: { url: errorValidation, kind: 'validation' },
        sawStructuredUrlField: true,
        decodedErrorMessage,
      };
    }
    const errorAppeal =
      parseTrustedAntigravityActionUrl(errorObj.tos_appeal_url, 'appeal') ??
      parseTrustedAntigravityActionUrl(errorObj.tosAppealUrl, 'appeal') ??
      parseTrustedAntigravityActionUrl(errorObj.appeal_url, 'appeal') ??
      parseTrustedAntigravityActionUrl(errorObj.appealUrl, 'appeal');
    if (errorAppeal) {
      return {
        link: { url: errorAppeal, kind: 'appeal' },
        sawStructuredUrlField: true,
        decodedErrorMessage,
      };
    }
  }
  const details = errorObj && Array.isArray(errorObj.details) ? errorObj.details : null;
  if (details) {
    let appealFallback: AntigravityErrorActionLink | null = null;
    for (const detail of details) {
      if (!isRecord(detail) || !isRecord(detail.metadata)) continue;
      const reason = typeof detail.reason === 'string' ? detail.reason.trim() : '';
      const hasValField = hasOwnNonEmptyString(detail.metadata, STRUCTURED_VALIDATION_KEYS);
      const hasAppField = hasOwnNonEmptyString(detail.metadata, STRUCTURED_APPEAL_KEYS);
      if (hasValField || hasAppField) {
        sawStructuredUrlField = true;
      }
      if (!reason || reason === 'VALIDATION_REQUIRED') {
        const vUrl =
          googleAccountsUrl(detail.metadata.validation_url) ??
          googleAccountsUrl(detail.metadata.validationUrl);
        if (vUrl) {
          return {
            link: { url: vUrl, kind: 'validation' },
            sawStructuredUrlField: true,
            decodedErrorMessage,
          };
        }
      }
      if (!appealFallback && (!reason || reason === 'TOS_VIOLATION')) {
        const aUrl =
          parseTrustedAntigravityActionUrl(detail.metadata.appeal_url, 'appeal') ??
          parseTrustedAntigravityActionUrl(detail.metadata.appealUrl, 'appeal');
        if (aUrl) {
          appealFallback = { url: aUrl, kind: 'appeal' };
        }
      }
    }
    if (appealFallback) {
      return { link: appealFallback, sawStructuredUrlField: true, decodedErrorMessage };
    }
  }

  return { link: null, sawStructuredUrlField, decodedErrorMessage };
};

const extractPlainTextActionLink = (
  text: string,
  allowPlainTextFallback: boolean
): AntigravityErrorActionLink | null => {
  if (!allowPlainTextFallback || !HTTPS_SCHEME_HINT_RE.test(text)) return null;

  const hasValidationContext = VALIDATION_CONTEXT_RE.test(text);
  const hasAppealContext = APPEAL_CONTEXT_RE.test(text);
  if (!hasValidationContext && !hasAppealContext) return null;

  INLINE_HTTPS_URL_RE.lastIndex = 0;
  let appealFallback: AntigravityErrorActionLink | null = null;
  let inlineMatch: RegExpExecArray | null;
  while ((inlineMatch = INLINE_HTTPS_URL_RE.exec(text)) !== null) {
    const rawMatched = inlineMatch[0];
    const matchEnd = inlineMatch.index + rawMatched.length;
    const trailingSlice = text.slice(matchEnd, matchEnd + 3);
    if (
      TRUNCATED_SUFFIX_RE.test(rawMatched) ||
      trailingSlice === '...' ||
      trailingSlice.startsWith('\u2026') ||
      (trailingSlice.startsWith('\\') &&
        !ESCAPED_PROSE_DELIMITER_RE.test(text.slice(matchEnd, matchEnd + 6)))
    ) {
      continue;
    }

    const decodedCandidate = rawMatched.includes('\\')
      ? decodeJsonStringContent(rawMatched)
      : rawMatched;
    if (!decodedCandidate || TRUNCATED_SUFFIX_RE.test(decodedCandidate)) {
      continue;
    }

    const cleaned = trimTrailingUrlPunctuation(decodedCandidate);
    const asValidation = googleAccountsUrl(cleaned);
    if (asValidation) {
      const parsed = new URL(asValidation);
      const isAppeal = parsed.pathname.toLowerCase().includes('/appeal') || hasAppealContext;
      return { url: asValidation, kind: isAppeal ? 'appeal' : 'validation' };
    }

    if (hasAppealContext) {
      const asAppeal = parseTrustedAntigravityActionUrl(cleaned, 'appeal');
      if (asAppeal) {
        appealFallback ??= { url: asAppeal, kind: 'appeal' };
      }
    }
  }

  return appealFallback;
};

export function extractAntigravityActionLinkFromText(
  text: string | null | undefined,
  options?: { provider?: string | null }
): AntigravityErrorActionLink | null {
  if (typeof text !== 'string' || !text.trim()) return null;

  const normalizedProvider = options?.provider?.trim().toLowerCase() ?? '';
  if (normalizedProvider && normalizedProvider !== 'antigravity') {
    return null;
  }

  if (!HTTPS_SCHEME_HINT_RE.test(text)) return null;

  const trimmed = text.trim();
  const isKnownAntigravity = normalizedProvider === 'antigravity';

  // 1. Structured JSON (handles complete JSON payloads directly).
  const firstBrace = trimmed.indexOf('{');
  if (firstBrace >= 0) {
    const candidate = firstBrace === 0 ? trimmed : trimmed.slice(firstBrace);
    try {
      const parsed: unknown = JSON.parse(candidate);
      const structured = extractActionLinkFromStructuredObject(parsed);
      if (structured.link) return structured.link;
      // If the JSON carried explicit validation/appeal URL fields that failed validation,
      // do not fall through to salvage a partial prefix from the raw JSON string.
      if (structured.sawStructuredUrlField) return null;
      if (structured.decodedErrorMessage) {
        return extractPlainTextActionLink(structured.decodedErrorMessage, true);
      }
      return null;
    } catch {
      // Fall through to truncated-JSON field extraction below.
    }
  }

  // 2. Quoted JSON fields (works on truncated JSON where the URL field itself is closed).
  const sawStructuredUrlField = STRUCTURED_URL_KEY_RE.test(trimmed);
  if (sawStructuredUrlField) {
    QUOTED_JSON_URL_FIELD_RE.lastIndex = 0;
    let appealFromQuotedField: AntigravityErrorActionLink | null = null;
    let quotedMatch: RegExpExecArray | null;
    while ((quotedMatch = QUOTED_JSON_URL_FIELD_RE.exec(trimmed)) !== null) {
      const fieldName = quotedMatch[1].toLowerCase();
      const decodedUrl = decodeJsonStringContent(quotedMatch[2]);
      if (!decodedUrl) continue;
      const kind: AntigravityErrorActionKind = fieldName.includes('appeal')
        ? 'appeal'
        : 'validation';
      const validUrl = parseTrustedAntigravityActionUrl(decodedUrl, kind);
      if (!validUrl) continue;
      if (kind === 'validation') {
        return { url: validUrl, kind: 'validation' };
      }
      appealFromQuotedField ??= { url: validUrl, kind: 'appeal' };
    }
    return appealFromQuotedField;
  }

  // 3. Plain-text URL fallback (requires recognized action context and trusted hosts).
  return extractPlainTextActionLink(trimmed, isKnownAntigravity || normalizedProvider === '');
}

const ANTIGRAVITY_ACTION_HOST_FALLBACK_RE =
  /^https:\/\/(?:[^/?#@\s]+@)?(?:(?:accounts\.google\.com|forms\.gle|support\.google\.com)(?::\d+)?(?:[/?#\s]|$)|docs\.google\.com(?::\d+)?\/forms(?:\/|$))/i;

const isAntigravityActionHostUrl = (rawUrl: string): boolean => {
  try {
    const parsed = new URL(rawUrl);
    if (parsed.protocol !== 'https:') return false;
    const host = parsed.hostname.toLowerCase();
    if (host === 'docs.google.com') {
      return parsed.pathname.toLowerCase().startsWith('/forms/');
    }
    return (
      Object.prototype.hasOwnProperty.call(VALIDATION_TRUSTED_HOSTS, host) ||
      Object.prototype.hasOwnProperty.call(APPEAL_TRUSTED_HOSTS, host)
    );
  } catch {
    return ANTIGRAVITY_ACTION_HOST_FALLBACK_RE.test(rawUrl);
  }
};

const STRUCTURED_ACTION_URL_FIELD_KEYS: Record<string, true> = {
  validation_url: true,
  validationurl: true,
  appeal_url: true,
  appealurl: true,
  tos_appeal_url: true,
  tosappealurl: true,
};

const JSON_KEY_VALUE_STRING_RE =
  /"((?:[^"\\\r\n]|\\.)*)"(\s*:\s*)"((?:[^"\\\r\n]|\\.)*)(?:"|\\?$)/g;

const decodeCandidateForSanitization = (raw: string): string => {
  if (!raw.includes('\\')) return raw;
  return (
    decodeJsonStringContent(raw) ??
    raw
      .replace(/\\u([0-9a-fA-F]{4})/g, (_, hex: string) =>
        String.fromCharCode(Number.parseInt(hex, 16))
      )
      .replace(/\\\//g, '/')
      .replace(/\\[nrt]/g, ' ')
  );
};

export function stripTrustedAntigravityActionUrls(text: string): string {
  if (!text) return text;
  let didStrip = false;
  let replaced = text;

  // Pass 1: clear whole string values on structured action URL fields (matching decoded keys
  // so Unicode-escaped keys like "validation\u005furl" and embedded escapes like \n are cleared
  // completely without clobbering explanatory prose in non-URL fields).
  if (replaced.includes('"') && replaced.includes(':')) {
    replaced = replaced.replace(
      JSON_KEY_VALUE_STRING_RE,
      (matched, rawKey: string, separator: string, rawValue: string) => {
        const decodedKey = decodeCandidateForSanitization(rawKey).trim().toLowerCase();
        if (!Object.prototype.hasOwnProperty.call(STRUCTURED_ACTION_URL_FIELD_KEYS, decodedKey)) {
          return matched;
        }
        const decodedValue = decodeCandidateForSanitization(rawValue).trim();
        const cleaned = trimTrailingUrlPunctuation(decodedValue);
        if (cleaned && isAntigravityActionHostUrl(cleaned)) {
          didStrip = true;
          return `"${rawKey}"${separator}""`;
        }
        return matched;
      }
    );
  }

  // Pass 2: strip inline action URLs embedded inside prose or non-URL string values.
  if (HTTPS_SCHEME_HINT_RE.test(replaced)) {
    replaced = replaced.replace(INLINE_HTTPS_URL_RE, (matched) => {
      const decoded = decodeCandidateForSanitization(matched);
      const cleaned = trimTrailingUrlPunctuation(decoded);
      if (cleaned && isAntigravityActionHostUrl(cleaned)) {
        didStrip = true;
        return decoded.slice(cleaned.length);
      }
      return matched;
    });
  }

  if (!didStrip) return text;
  return replaced
    .replace(/\(\s*\)/g, '')
    .replace(/\s+([.,;!?])/g, '$1')
    .replace(/:\s*$/g, '')
    .replace(/\s{2,}/g, ' ')
    .trim();
}

const TRAILING_ACTION_URL_LEADIN_RE =
  /(?:[,;:\-–—]?\s*(?:please\s+)?(?:submit\s+(?:an?\s+)?appeal|appeal|verify(?:\s+your\s+account)?|complete\s+verification|visit|open|see|go\s+to)\s+(?:at|via|here|in)?|[,;:\-–—]?\s*(?:at|via))\s*$/i;

/**
 * Formats an upstream error string for UI display:
 * - Extracts readable `error.message` / `message` from raw JSON error payloads.
 * - When an action link button is rendered separately, strips redundant inline
 *   Antigravity action URLs and any dangling trailing lead-in phrase (e.g.
 *   ", submit appeal at").
 */
export function formatAntigravityErrorForDisplay(
  rawText: string | null | undefined,
  hasActionLink: boolean
): string {
  const trimmed = typeof rawText === 'string' ? rawText.trim() : '';
  if (!trimmed) return '';

  let text = trimmed;
  if (trimmed.startsWith('{') && trimmed.endsWith('}')) {
    try {
      const parsed = JSON.parse(trimmed) as unknown;
      if (isRecord(parsed)) {
        const errObj = isRecord(parsed.error) ? parsed.error : null;
        if (errObj && typeof errObj.message === 'string' && errObj.message.trim()) {
          text = errObj.message.trim();
        } else if (typeof parsed.message === 'string' && parsed.message.trim()) {
          text = parsed.message.trim();
        }
      }
    } catch {
      // Keep original text when payload is truncated or non-JSON.
    }
  }

  if (!hasActionLink) return text;

  const stripped = stripTrustedAntigravityActionUrls(text);
  if (stripped === text) return text;

  const cleaned = stripped
    .replace(TRAILING_ACTION_URL_LEADIN_RE, '')
    .replace(/[,;:\-–—]\s*$/, '')
    .trim();
  return cleaned || stripped || text;
}

export function resolveAntigravityActionLink(input: {
  validation?: AntigravityQuotaValidation | null;
  tosAppealUrl?: string | null;
  statusMessage?: string | null;
  errorText?: string | null;
  provider?: string | null;
}): AntigravityErrorActionLink | null {
  const normalizedProvider = input.provider?.trim().toLowerCase() ?? '';
  if (normalizedProvider && normalizedProvider !== 'antigravity') {
    return null;
  }

  if (input.validation?.url) {
    const kind: AntigravityErrorActionKind =
      input.validation.kind === 'appeal' ? 'appeal' : 'validation';
    const safeUrl = parseTrustedAntigravityActionUrl(input.validation.url, kind);
    if (safeUrl) {
      return { url: safeUrl, kind };
    }
  }

  if (input.tosAppealUrl) {
    const safeAppeal = parseTrustedAntigravityActionUrl(input.tosAppealUrl, 'appeal');
    if (safeAppeal) {
      return { url: safeAppeal, kind: 'appeal' };
    }
  }

  return (
    extractAntigravityActionLinkFromText(input.statusMessage, { provider: input.provider }) ??
    extractAntigravityActionLinkFromText(input.errorText, { provider: input.provider })
  );
}
