import { isRecord } from '../utils/helpers';
import { configurationText as c } from '../i18n/configurationWorkspace';
import type { GatewayFamilyMeta } from './gatewayCatalog';
import type { GatewayCapability, GatewayFamilyView } from './gatewayConfigClient';
import {
  isWideInteger,
  parseGatewayJSON,
  stringifyGatewayJSON,
  wideIntegerText,
} from './gatewayRuleJSON';

export const SUMMARY_PREVIEW_ITEMS = 3;
export const SUMMARY_PREVIEW_MAX_LENGTH = 80;
const DETAIL_MAX_CHARS = 16_384;
const RAW_PREVIEW_SCAN_LIMIT = 4096;
const REPLACE_SHORT_TEXT_LIMIT = 40;

const SENSITIVE_HEADER_NAMES: Record<string, true> = {
  authorization: true,
  'proxy-authorization': true,
  cookie: true,
  'set-cookie': true,
  'x-api-key': true,
  'api-key': true,
  'x-auth-token': true,
  'x-access-token': true,
  'x-goog-api-key': true,
  'x-session-token': true,
  'x-csrf-token': true,
  'x-secret-key': true,
  'x-secret': true,
  'x-token': true,
};

// Exact segment names representing credentials or auth secrets.
// Deliberately excludes generic substrings like "token" so ordinary model
// parameters (max_tokens, max_output_tokens, budget_tokens, prompt_tokens)
// remain fully visible.
const SENSITIVE_KEY_SEGMENTS: Record<string, true> = {
  authorization: true,
  proxy_authorization: true,
  api_key: true,
  apikey: true,
  access_token: true,
  refresh_token: true,
  id_token: true,
  auth_token: true,
  session_token: true,
  bearer_token: true,
  client_secret: true,
  secret_key: true,
  private_key: true,
  password: true,
  passwd: true,
  credential: true,
  credentials: true,
  cookie: true,
  set_cookie: true,
  x_api_key: true,
  x_auth_token: true,
  x_goog_api_key: true,
  x_session_token: true,
  x_secret_key: true,
  x_secret: true,
  signing_secret: true,
  webhook_secret: true,
  auth_header: true,
};

const SENSITIVE_VALUE_PATTERNS: RegExp[] = [
  /\b(?:Bearer|Basic)\s+[A-Za-z0-9._~+/=-]{6,}/i,
  /\b(?:sk-(?:proj-|ant-|live-|test-)?[A-Za-z0-9_-]{8,}|cmp_admin_[A-Za-z0-9_-]{6,}|gh[pousr]_[A-Za-z0-9]{16,}|github_pat_[A-Za-z0-9_]{16,}|AIza[0-9A-Za-z_-]{20,}|xox[baprs]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16})\b/,
  /-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----/,
  /\bhttps?:\/\/[^/\s:@]+:[^/\s@]+@/,
  /\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b/,
];

const INLINE_CREDENTIAL_REPLACE_PATTERN =
  /(?:\b(?:Bearer|Basic)\s+[A-Za-z0-9._~+/=-]{6,}|\b(?:sk-(?:proj-|ant-|live-|test-)?[A-Za-z0-9_-]{8,}|cmp_admin_[A-Za-z0-9_-]{6,}|gh[pousr]_[A-Za-z0-9]{16,}|github_pat_[A-Za-z0-9_]{16,}|AIza[0-9A-Za-z_-]{20,}|xox[baprs]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16})\b|-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|$)|\bhttps?:\/\/[^/\s:@]+:[^/\s@]+@|\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b)/gi;


// Matches gjson filter comparisons with either quoted or unquoted operands,
// e.g. key=="literal", key!='literal', key==123456, key>=99.
const GJSON_FILTER_LITERAL_PATTERN =
  /([A-Za-z0-9_.-]+)\s*(==|!=|%=|!%=|<=|>=|<|>)\s*("(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[^)#,\s]+)/g;

export function isSensitiveHeaderName(name: string): boolean {
  return SENSITIVE_HEADER_NAMES[name.trim().toLowerCase()] === true;
}

/**
 * Extract dot-separated key segments outside quoted strings and `#(...)#`
 * gjson filter predicates (e.g. `headers.Authorization.0` -> `['headers', 'Authorization', '0']`,
 * `messages.#(role=="developer")#.role` -> `['messages', 'role']`).
 */
function pathSegmentsOutsidePredicates(path: string): string[] {
  const segments: string[] = [];
  let current = '';
  let inQuote: '"' | "'" | null = null;
  let parenDepth = 0;
  for (let i = 0; i < path.length; i += 1) {
    const ch = path[i];
    if (inQuote) {
      if (ch === '\\') {
        i += 1;
        continue;
      }
      if (ch === inQuote) inQuote = null;
      continue;
    }
    if (ch === '"' || ch === "'") {
      inQuote = ch;
      continue;
    }
    if (ch === '(') {
      parenDepth += 1;
      continue;
    }
    if (ch === ')') {
      parenDepth = Math.max(0, parenDepth - 1);
      continue;
    }
    if (parenDepth > 0) continue;
    if (ch === '.') {
      const cleaned = current.replace(/#/g, '').trim();
      if (cleaned) segments.push(cleaned);
      current = '';
    } else {
      current += ch;
    }
  }
  const tail = current.replace(/#/g, '').trim();
  if (tail) segments.push(tail);
  return segments;
}

function isSensitiveSegmentName(segment: string): boolean {
  const trimmed = segment.trim();
  if (!trimmed) return false;
  const norm = trimmed
    .replace(/([a-z0-9])([A-Z])/g, '$1_$2')
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '_')
    .replace(/^_+|_+$/g, '');
  if (SENSITIVE_KEY_SEGMENTS[norm] === true) return true;
  return SENSITIVE_HEADER_NAMES[trimmed.toLowerCase()] === true;
}

export function isSensitiveParamPath(path: string): boolean {
  const segments = pathSegmentsOutsidePredicates(path);
  return segments.some(isSensitiveSegmentName);
}

export function isSensitiveValueShape(value: string): boolean {
  return SENSITIVE_VALUE_PATTERNS.some((pattern) => pattern.test(value));
}

/**
 * Redact sensitive credential literals (both quoted and unquoted) embedded
 * inside a gjson path (e.g. `headers.#(Authorization=="Bearer secret")#.value`,
 * `entries.#(access_token==123456)#.enabled`) while leaving ordinary filters
 * such as `messages.#(role=="developer")#.role` verbatim.
 */
export function sanitizeRulePath(path: string): { text: string; masked: boolean } {
  let masked = false;
  const marker = c('ruleProtectedValue');
  let result = path.replace(
    GJSON_FILTER_LITERAL_PATTERN,
    (full, rawKey: string, op: string, operand: string) => {
      const isQuoted =
        (operand.startsWith('"') && operand.endsWith('"')) ||
        (operand.startsWith("'") && operand.endsWith("'"));
      const inner = isQuoted ? operand.slice(1, -1) : operand;
      if (
        isSensitiveHeaderName(rawKey) ||
        isSensitiveParamPath(rawKey) ||
        isSensitiveValueShape(inner)
      ) {
        masked = true;
        if (isQuoted) {
          const quote = operand[0];
          return `${rawKey}${op}${quote}${marker}${quote}`;
        }
        return `${rawKey}${op}${marker}`;
      }
      return full;
    }
  );
  if (isSensitiveValueShape(result)) {
    masked = true;
    result = result.replace(INLINE_CREDENTIAL_REPLACE_PATTERN, marker);
  }
  return { text: result, masked };
}

export function truncateInline(value: string, maxLength = SUMMARY_PREVIEW_MAX_LENGTH): {
  text: string;
  truncated: boolean;
} {
  if (value.length <= maxLength) return { text: value, truncated: false };
  return { text: `${value.slice(0, maxLength - 1)}…`, truncated: true };
}

/**
 * Format a string as a JSON-quoted preview whose rendered length never exceeds
 * `maxLength` even when heavy escaping (e.g. backslashes/quotes) expands text.
 */
function truncateQuotedString(
  raw: string,
  maxLength = SUMMARY_PREVIEW_MAX_LENGTH
): { text: string; truncated: boolean } {
  const compact = raw.replace(/\s+/g, ' ');
  const hadWhitespaceDelta = compact !== raw;
  const jsonQuoted = JSON.stringify(compact);
  if (jsonQuoted.length <= maxLength) {
    return { text: jsonQuoted, truncated: hadWhitespaceDelta };
  }
  // Binary-search largest raw prefix whose escaped JSON form + ellipsis fits maxLength.
  let low = 0;
  let high = Math.min(compact.length, maxLength);
  let best = '"…"';
  while (low <= high) {
    const mid = Math.floor((low + high) / 2);
    const candidate = `${JSON.stringify(compact.slice(0, mid)).slice(0, -1)}…"`;
    if (candidate.length <= maxLength) {
      best = candidate;
      low = mid + 1;
    } else {
      high = mid - 1;
    }
  }
  return { text: best, truncated: true };
}

/**
 * Redact sensitive leaves inside an arbitrary parsed JSON value without
 * mutating the caller's object or losing wide integers.
 */
function redactValueForDetail(
  value: unknown,
  parentSensitive: boolean
): { value: unknown; masked: boolean } {
  const marker = c('ruleProtectedValue');
  if (parentSensitive) {
    return { value: marker, masked: true };
  }
  if (isWideInteger(value)) {
    return { value, masked: false };
  }
  if (typeof value === 'string') {
    if (isSensitiveValueShape(value)) {
      return { value: marker, masked: true };
    }
    return { value, masked: false };
  }
  if (Array.isArray(value)) {
    let masked = false;
    const next = value.map((item) => {
      const child = redactValueForDetail(item, false);
      if (child.masked) masked = true;
      return child.value;
    });
    return { value: next, masked };
  }
  if (isRecord(value)) {
    let masked = false;
    const next: Record<string, unknown> = {};
    for (const [key, item] of Object.entries(value)) {
      const keySensitive = isSensitiveParamPath(key) || isSensitiveHeaderName(key);
      const child = redactValueForDetail(item, keySensitive);
      if (child.masked) masked = true;
      next[key] = child.value;
    }
    return { value: next, masked };
  }
  return { value, masked: false };
}

function redactRawString(
  raw: string,
  parentSensitive: boolean,
  forPreview: boolean
): { text: string; masked: boolean } {
  const marker = c('ruleProtectedValue');
  if (parentSensitive) {
    return { text: marker, masked: true };
  }
  let masked = false;
  let output = raw;
  // Parse full JSON structurally so escaped keys (e.g. "\u0070assword") and
  // nested credential objects (e.g. {"credentials":{"login":"..."}}) are always
  // redacted identically in preview and detail.
  try {
    const parsed = parseGatewayJSON(output);
    const redacted = redactValueForDetail(parsed, false);
    if (redacted.masked) {
      return {
        text: stringifyGatewayJSON(redacted.value, forPreview ? undefined : 2),
        masked: true,
      };
    }
  } catch {
    // Non-JSON raw string: fall through to credential shape scan below.
  }
  if (isSensitiveValueShape(output)) {
    masked = true;
    output = output.replace(INLINE_CREDENTIAL_REPLACE_PATTERN, marker);
  }
  return { text: output, masked };
}

function previewTypedValue(
  value: unknown,
  options: { raw: boolean; sensitiveKey: boolean }
): { text: string; truncated: boolean; complex: boolean; masked: boolean } {
  const marker = c('ruleProtectedValue');
  if (options.sensitiveKey) {
    return { text: marker, truncated: false, complex: false, masked: true };
  }
  if (options.raw) {
    const rawStr = typeof value === 'string' ? value : stringifyGatewayJSON(value);
    // Do not render an unparsed prefix of an oversized RAW payload: return a
    // safe collapsed placeholder until expanded (where full structural
    // redaction runs).
    if (rawStr.length > RAW_PREVIEW_SCAN_LIMIT) {
      return {
        text: c('ruleRawLargePreview', rawStr.length),
        truncated: true,
        complex: true,
        masked: false,
      };
    }
    const redacted = redactRawString(rawStr, false, true);
    if (redacted.masked && redacted.text === marker) {
      return { text: marker, truncated: false, complex: false, masked: true };
    }
    const compact = redacted.text.replace(/\s+/g, ' ').trim();
    const truncated = truncateInline(compact, SUMMARY_PREVIEW_MAX_LENGTH);
    return {
      text: truncated.text,
      truncated: truncated.truncated || compact !== rawStr,
      complex: false,
      masked: redacted.masked,
    };
  }
  if (isWideInteger(value)) {
    return { text: wideIntegerText(value), truncated: false, complex: false, masked: false };
  }
  if (value === null) {
    return { text: 'null', truncated: false, complex: false, masked: false };
  }
  if (typeof value === 'boolean' || typeof value === 'number') {
    return { text: String(value), truncated: false, complex: false, masked: false };
  }
  if (typeof value === 'string') {
    if (isSensitiveValueShape(value)) {
      return { text: marker, truncated: false, complex: false, masked: true };
    }
    const formatted = truncateQuotedString(value, SUMMARY_PREVIEW_MAX_LENGTH);
    return { text: formatted.text, truncated: formatted.truncated, complex: false, masked: false };
  }
  if (Array.isArray(value)) {
    if (value.length === 0) {
      return { text: '[]', truncated: false, complex: false, masked: false };
    }
    return {
      text: c('ruleArraySummary', value.length),
      truncated: false,
      complex: true,
      masked: false,
    };
  }
  if (isRecord(value)) {
    const keys = Object.keys(value);
    if (keys.length === 0) {
      return { text: '{}', truncated: false, complex: false, masked: false };
    }
    return {
      text: c('ruleObjectSummary', keys.length),
      truncated: false,
      complex: true,
      masked: false,
    };
  }
  return { text: String(value), truncated: false, complex: false, masked: false };
}

function detailTypedValue(
  value: unknown,
  options: { raw: boolean; sensitiveKey: boolean; full?: boolean }
): { text: string; truncated: boolean; multiline: boolean; masked: boolean } {
  const marker = c('ruleProtectedValue');
  const limit = options.full ? Number.POSITIVE_INFINITY : DETAIL_MAX_CHARS;
  if (options.sensitiveKey) {
    return { text: marker, truncated: false, multiline: false, masked: true };
  }
  if (options.raw) {
    const rawStr = typeof value === 'string' ? value : stringifyGatewayJSON(value);
    const redacted = redactRawString(rawStr, false, false);
    const isOver = redacted.text.length > limit;
    const clipped = isOver ? `${redacted.text.slice(0, DETAIL_MAX_CHARS)}…` : redacted.text;
    return {
      text: clipped,
      truncated: isOver,
      multiline: clipped.includes('\n') || clipped.length > 80,
      masked: redacted.masked,
    };
  }
  if (isWideInteger(value)) {
    return { text: wideIntegerText(value), truncated: false, multiline: false, masked: false };
  }
  if (value === null) {
    return { text: 'null', truncated: false, multiline: false, masked: false };
  }
  if (typeof value === 'boolean' || typeof value === 'number') {
    return { text: String(value), truncated: false, multiline: false, masked: false };
  }
  if (typeof value === 'string') {
    if (isSensitiveValueShape(value)) {
      return { text: marker, truncated: false, multiline: false, masked: true };
    }
    const quoted = JSON.stringify(value);
    const isOver = quoted.length > limit;
    const clipped = isOver ? `${quoted.slice(0, DETAIL_MAX_CHARS)}…"` : quoted;
    return {
      text: clipped,
      truncated: isOver,
      multiline: value.includes('\n') || clipped.length > 80,
      masked: false,
    };
  }
  const redacted = redactValueForDetail(value, false);
  const formatted = stringifyGatewayJSON(redacted.value, 2);
  const isOver = formatted.length > limit;
  const clipped = isOver ? `${formatted.slice(0, DETAIL_MAX_CHARS)}…` : formatted;
  return {
    text: clipped,
    truncated: isOver,
    multiline: clipped.includes('\n'),
    masked: redacted.masked,
  };
}

export interface RuleConditionDisplay {
  kind: 'headers' | 'match' | 'not-match' | 'exist' | 'not-exist';
  path: string;
  value?: string;
  masked: boolean;
  truncated: boolean;
}

export interface RuleModelDisplay {
  name: string;
  protocol?: string;
  fromProtocol?: string;
  conditionCount: number;
  previewConditions: RuleConditionDisplay[];
  hiddenConditionCount: number;
}

export interface RuleOperationPreviewItem {
  kind: 'param' | 'raw' | 'filter' | 'replace';
  path?: string;
  value?: string;
  replaceSearch?: string;
  replaceWith?: string;
  replaceRegex?: boolean;
  replaceEmpty?: boolean;
  replaceMissing?: boolean;
  truncated: boolean;
  complex: boolean;
  masked: boolean;
}

export interface PayloadRulePresentation {
  models: RuleModelDisplay[];
  modelLine: string;
  actionLabel: string;
  isRaw: boolean;
  replaceScope?: string;
  previewItems: RuleOperationPreviewItem[];
  totalOperationCount: number;
  hiddenOperationCount: number;
  hasMoreDetail: boolean;
}

export interface RuleModelDetail {
  name: string;
  protocol?: string;
  fromProtocol?: string;
  conditions: RuleConditionDisplay[];
}

export interface RuleOperationDetailItem {
  kind: 'param' | 'raw' | 'filter' | 'replace';
  path?: string;
  value?: string;
  replaceSearch?: string;
  replaceWith?: string;
  replaceRegex?: boolean;
  replaceEmpty?: boolean;
  replaceMissing?: boolean;
  multiline: boolean;
  truncated: boolean;
  masked: boolean;
}

export interface PayloadRuleDetail {
  models: RuleModelDetail[];
  actionLabel: string;
  isRaw: boolean;
  replaceScope?: string;
  items: RuleOperationDetailItem[];
  truncated: boolean;
}

function formatProtocolBadge(fromProtocol?: string, protocol?: string): string {
  if (fromProtocol && protocol) return `${fromProtocol} → ${protocol}`;
  if (fromProtocol) return `${fromProtocol} → *`;
  if (protocol) return protocol;
  return '';
}

function collectModelConditions(
  entry: Record<string, unknown>,
  limit: number | null,
  forDetail: boolean
): { items: RuleConditionDisplay[]; total: number } {
  const items: RuleConditionDisplay[] = [];
  let total = 0;

  if (isRecord(entry.headers)) {
    const headerKeys = Object.keys(entry.headers);
    for (const headerName of headerKeys) {
      total += 1;
      if (limit !== null && items.length >= limit) continue;
      const headerVal = entry.headers[headerName];
      const sensitive = isSensitiveHeaderName(headerName);
      const rawVal = typeof headerVal === 'string' ? headerVal : stringifyGatewayJSON(headerVal);
      const valRes = forDetail
        ? detailTypedValue(rawVal, { raw: false, sensitiveKey: sensitive })
        : previewTypedValue(rawVal, { raw: false, sensitiveKey: sensitive });
      const pathRes = truncateInline(headerName.replace(/\s+/g, ' ').trim(), SUMMARY_PREVIEW_MAX_LENGTH);
      items.push({
        kind: 'headers',
        path: forDetail ? headerName : pathRes.text,
        value: valRes.text,
        masked: valRes.masked,
        truncated: valRes.truncated || (!forDetail && pathRes.truncated),
      });
    }
  }

  for (const kind of ['match', 'not-match'] as const) {
    const list = entry[kind];
    if (!Array.isArray(list)) continue;
    for (const item of list) {
      if (!isRecord(item)) continue;
      const itemKeys = Object.keys(item);
      for (const rawPath of itemKeys) {
        total += 1;
        if (limit !== null && items.length >= limit) continue;
        const safePath = sanitizeRulePath(rawPath);
        const sensitive = isSensitiveParamPath(rawPath);
        const valRes = forDetail
          ? detailTypedValue(item[rawPath], { raw: false, sensitiveKey: sensitive })
          : previewTypedValue(item[rawPath], { raw: false, sensitiveKey: sensitive });
        const pathRes = truncateInline(
          safePath.text.replace(/\s+/g, ' ').trim(),
          SUMMARY_PREVIEW_MAX_LENGTH
        );
        items.push({
          kind,
          path: forDetail ? safePath.text : pathRes.text,
          value: valRes.text,
          masked: safePath.masked || valRes.masked,
          truncated: valRes.truncated || (!forDetail && pathRes.truncated),
        });
      }
    }
  }

  for (const kind of ['exist', 'not-exist'] as const) {
    const list = entry[kind];
    if (!Array.isArray(list)) continue;
    for (const rawPath of list) {
      total += 1;
      if (limit !== null && items.length >= limit) continue;
      const strPath = String(rawPath);
      const safePath = sanitizeRulePath(strPath);
      const pathRes = truncateInline(
        safePath.text.replace(/\s+/g, ' ').trim(),
        SUMMARY_PREVIEW_MAX_LENGTH
      );
      items.push({
        kind,
        path: forDetail ? safePath.text : pathRes.text,
        masked: safePath.masked,
        truncated: !forDetail && pathRes.truncated,
      });
    }
  }

  return { items, total };
}

function actionLabelForFamily(family: GatewayFamilyMeta): string {
  if (family.replace) return c('ruleActionReplace');
  if (family.filter) return c('ruleActionFilter');
  if (family.family === 'default') return c('ruleActionDefault');
  if (family.family === 'default-raw') return c('ruleActionDefaultRaw');
  if (family.family === 'override-raw') return c('ruleActionOverrideRaw');
  return c('ruleActionOverride');
}

function formatReplaceScope(
  object: Record<string, unknown>,
  forDetail: boolean
): { label: string; truncated: boolean } {
  const target = isRecord(object.target) ? object.target : {};
  if (Array.isArray(target.paths) && target.paths.length > 0) {
    const rawPaths = target.paths.map((entry) => sanitizeRulePath(String(entry)).text);
    if (forDetail || rawPaths.length <= SUMMARY_PREVIEW_ITEMS) {
      return {
        label: `paths: ${rawPaths.join(', ')}`,
        truncated: false,
      };
    }
    const visible = rawPaths.slice(0, SUMMARY_PREVIEW_ITEMS).join(', ');
    return {
      label: `paths: ${visible}, +${rawPaths.length - SUMMARY_PREVIEW_ITEMS}`,
      truncated: true,
    };
  }
  const role = typeof target.role === 'string' && target.role ? target.role : 'user';
  if (target.all === true) {
    return {
      label: role === 'user' ? c('ruleReplaceAll') : `${role} (all)`,
      truncated: false,
    };
  }
  if (Array.isArray(target.positions) && target.positions.length > 0) {
    const prefix = role === 'user' ? '' : `${role} `;
    if (forDetail || target.positions.length <= SUMMARY_PREVIEW_ITEMS) {
      return {
        label: `${prefix}#${target.positions.join(', ')}`,
        truncated: false,
      };
    }
    const visible = target.positions.slice(0, SUMMARY_PREVIEW_ITEMS).join(', ');
    return {
      label: `${prefix}#${visible}, +${target.positions.length - SUMMARY_PREVIEW_ITEMS}`,
      truncated: true,
    };
  }
  return { label: role, truncated: false };
}

interface DecodedReplaceEntry {
  search: string;
  replace: unknown;
  hasValue: boolean;
  isRegex: boolean;
}

/**
 * Decode a single CPA replace entry: either regex `{ pattern, replacement }`
 * or literal `{ [search]: replace }` per `service/cpa/config_rules.go`.
 */
function decodeReplaceEntries(item: Record<string, unknown>): DecodedReplaceEntry[] {
  const keys = Object.keys(item);
  if (
    keys.length === 2 &&
    Object.prototype.hasOwnProperty.call(item, 'pattern') &&
    Object.prototype.hasOwnProperty.call(item, 'replacement')
  ) {
    const rawPattern = item.pattern;
    const rawReplacement = item.replacement;
    return [
      {
        search: typeof rawPattern === 'string' ? rawPattern : String(rawPattern ?? ''),
        replace: rawReplacement,
        hasValue: rawReplacement !== undefined && rawReplacement !== null,
        isRegex: true,
      },
    ];
  }
  return keys.map((search) => {
    const replace = item[search];
    return {
      search,
      replace,
      hasValue: replace !== undefined && replace !== null,
      isRegex: false,
    };
  });
}

function formatConditionInline(cond: RuleConditionDisplay): string {
  if (cond.kind === 'headers') return `header:${cond.path}=${cond.value ?? ''}`;
  if (cond.kind === 'match') return `${cond.path}==${cond.value ?? ''}`;
  if (cond.kind === 'not-match') return `${cond.path}!=${cond.value ?? ''}`;
  if (cond.kind === 'exist') return `exist:${cond.path}`;
  return `not-exist:${cond.path}`;
}

/**
 * Bounded O(1)-preview rule descriptor shared by cards and editor lists.
 * Slices items BEFORE formatting values so large rules or deep nested objects
 * never serialize hidden entries during preview rendering.
 */
export function describePayloadRule(
  rule: unknown,
  family: GatewayFamilyMeta
): PayloadRulePresentation {
  const object = isRecord(rule) ? rule : {};
  const rawModels = Array.isArray(object.models) ? object.models : [];
  const models: RuleModelDisplay[] = rawModels.map((entry) => {
    const model = isRecord(entry) ? entry : {};
    const name = typeof model.name === 'string' && model.name ? model.name : '?';
    const protocol = typeof model.protocol === 'string' && model.protocol ? model.protocol : undefined;
    const fromProtocol =
      typeof model['from-protocol'] === 'string' && model['from-protocol']
        ? model['from-protocol']
        : undefined;
    const { items, total } = collectModelConditions(model, SUMMARY_PREVIEW_ITEMS, false);
    return {
      name,
      ...(protocol ? { protocol } : {}),
      ...(fromProtocol ? { fromProtocol } : {}),
      conditionCount: total,
      previewConditions: items,
      hiddenConditionCount: Math.max(0, total - items.length),
    };
  });

  const modelLine = models.length
    ? models
        .map((m) => {
          const proto = formatProtocolBadge(m.fromProtocol, m.protocol);
          const conds = m.previewConditions.map(formatConditionInline);
          const condText =
            conds.length > 0
              ? ` [${conds.join(', ')}${m.hiddenConditionCount > 0 ? `, +${m.hiddenConditionCount}` : ''}]`
              : '';
          return `${m.name}${proto ? ` (${proto})` : ''}${condText}`;
        })
        .join(', ')
    : '?';

  const actionLabel = actionLabelForFamily(family);
  const previewItems: RuleOperationPreviewItem[] = [];
  let totalOperationCount = 0;
  let replaceScope: string | undefined;
  let scopeTruncated = false;

  if (family.replace) {
    const scope = formatReplaceScope(object, false);
    replaceScope = scope.label;
    scopeTruncated = scope.truncated;
    const list = Array.isArray(object.replacements) ? object.replacements : [];
    const slice: DecodedReplaceEntry[] = [];
    for (const item of list) {
      if (!isRecord(item)) continue;
      const keys = Object.keys(item);
      if (
        keys.length === 2 &&
        Object.prototype.hasOwnProperty.call(item, 'pattern') &&
        Object.prototype.hasOwnProperty.call(item, 'replacement')
      ) {
        totalOperationCount += 1;
        if (slice.length < SUMMARY_PREVIEW_ITEMS) {
          slice.push(...decodeReplaceEntries(item));
        }
      } else {
        totalOperationCount += keys.length;
        if (slice.length < SUMMARY_PREVIEW_ITEMS) {
          for (const entry of decodeReplaceEntries(item)) {
            if (slice.length >= SUMMARY_PREVIEW_ITEMS) break;
            slice.push(entry);
          }
        }
      }
    }
    for (const pair of slice) {
      const searchSensitive = isSensitiveValueShape(pair.search);
      const replaceStr = typeof pair.replace === 'string' ? pair.replace : '';
      const replaceSensitive = pair.hasValue && isSensitiveValueShape(replaceStr);
      const searchFormatted = searchSensitive
        ? { text: c('ruleProtectedValue'), truncated: false }
        : pair.isRegex
          ? truncateInline(`/${pair.search.replace(/\s+/g, ' ')}/`, REPLACE_SHORT_TEXT_LIMIT)
          : truncateQuotedString(pair.search, REPLACE_SHORT_TEXT_LIMIT);
      const replaceMissing = !pair.hasValue;
      const replaceEmpty = pair.hasValue && replaceStr === '';
      const replaceFormatted = replaceMissing
        ? { text: c('ruleReplaceMissing'), truncated: false }
        : replaceSensitive
          ? { text: c('ruleProtectedValue'), truncated: false }
          : replaceEmpty
            ? { text: c('ruleReplaceEmpty'), truncated: false }
            : truncateQuotedString(replaceStr, REPLACE_SHORT_TEXT_LIMIT);
      previewItems.push({
        kind: 'replace',
        replaceSearch: searchFormatted.text,
        replaceWith: replaceFormatted.text,
        replaceRegex: pair.isRegex,
        replaceEmpty,
        replaceMissing,
        truncated: searchFormatted.truncated || replaceFormatted.truncated,
        complex: false,
        masked: searchSensitive || replaceSensitive,
      });
    }
  } else if (family.filter) {
    const list = Array.isArray(object.params) ? object.params : [];
    totalOperationCount = list.length;
    const slice = list.slice(0, SUMMARY_PREVIEW_ITEMS);
    for (const item of slice) {
      const rawPath = String(item);
      const safe = sanitizeRulePath(rawPath);
      const compactPath = safe.text.replace(/\s+/g, ' ').trim();
      const trunc = truncateInline(compactPath, SUMMARY_PREVIEW_MAX_LENGTH);
      previewItems.push({
        kind: 'filter',
        path: trunc.text,
        truncated: trunc.truncated || compactPath !== safe.text,
        complex: false,
        masked: safe.masked,
      });
    }
  } else if (isRecord(object.params)) {
    // Limit keys BEFORE reading/formatting values to avoid unbounded work.
    const keys = Object.keys(object.params);
    totalOperationCount = keys.length;
    const visibleKeys = keys.slice(0, SUMMARY_PREVIEW_ITEMS);
    for (const rawPath of visibleKeys) {
      const safePath = sanitizeRulePath(rawPath);
      const pathTrunc = truncateInline(
        safePath.text.replace(/\s+/g, ' ').trim(),
        SUMMARY_PREVIEW_MAX_LENGTH
      );
      const sensitiveKey = isSensitiveParamPath(rawPath);
      const valPreview = previewTypedValue(object.params[rawPath], {
        raw: family.raw,
        sensitiveKey,
      });
      previewItems.push({
        kind: family.raw ? 'raw' : 'param',
        path: pathTrunc.text,
        value: valPreview.text,
        truncated: pathTrunc.truncated || valPreview.truncated,
        complex: valPreview.complex,
        masked: safePath.masked || valPreview.masked,
      });
    }
  }

  const hiddenOperationCount = Math.max(0, totalOperationCount - previewItems.length);
  const hasMoreDetail =
    scopeTruncated ||
    hiddenOperationCount > 0 ||
    previewItems.some((item) => item.truncated || item.complex) ||
    models.some(
      (model) =>
        model.hiddenConditionCount > 0 ||
        model.previewConditions.some((cond) => cond.truncated)
    );

  return {
    models,
    modelLine,
    actionLabel,
    isRaw: family.raw,
    ...(replaceScope ? { replaceScope } : {}),
    previewItems,
    totalOperationCount,
    hiddenOperationCount,
    hasMoreDetail,
  };
}

/**
 * Full on-demand detail descriptor computed ONLY when a user expands a rule.
 * Preserves verbatim RAW strings, JSON types, wide integers, and replace empty-vs-missing.
 */
export function describePayloadRuleDetail(
  rule: unknown,
  family: GatewayFamilyMeta,
  options?: { full?: boolean }
): PayloadRuleDetail {
  const object = isRecord(rule) ? rule : {};
  const rawModels = Array.isArray(object.models) ? object.models : [];
  const full = options?.full === true;
  let truncated = false;

  const models: RuleModelDetail[] = rawModels.map((entry) => {
    const model = isRecord(entry) ? entry : {};
    const name = typeof model.name === 'string' && model.name ? model.name : '?';
    const protocol = typeof model.protocol === 'string' && model.protocol ? model.protocol : undefined;
    const fromProtocol =
      typeof model['from-protocol'] === 'string' && model['from-protocol']
        ? model['from-protocol']
        : undefined;
    const { items } = collectModelConditions(model, null, true);
    if (items.some((item) => item.truncated)) truncated = true;
    return {
      name,
      ...(protocol ? { protocol } : {}),
      ...(fromProtocol ? { fromProtocol } : {}),
      conditions: items,
    };
  });

  const actionLabel = actionLabelForFamily(family);
  const items: RuleOperationDetailItem[] = [];
  let replaceScope: string | undefined;

  if (family.replace) {
    replaceScope = formatReplaceScope(object, true).label;
    const list = Array.isArray(object.replacements) ? object.replacements : [];
    const limit = full ? Number.POSITIVE_INFINITY : DETAIL_MAX_CHARS;
    for (const entry of list) {
      if (!isRecord(entry)) continue;
      for (const pair of decodeReplaceEntries(entry)) {
        const searchSensitive = isSensitiveValueShape(pair.search);
        const replaceStr = typeof pair.replace === 'string' ? pair.replace : '';
        const replaceSensitive = pair.hasValue && isSensitiveValueShape(replaceStr);
        const searchOver = !searchSensitive && pair.search.length > limit;
        const replaceOver = !replaceSensitive && replaceStr.length > limit;
        const searchText = searchSensitive
          ? c('ruleProtectedValue')
          : pair.isRegex
            ? searchOver
              ? `/${pair.search.slice(0, DETAIL_MAX_CHARS)}…/`
              : `/${pair.search}/`
            : searchOver
              ? `${JSON.stringify(pair.search.slice(0, DETAIL_MAX_CHARS)).slice(0, -1)}…"`
              : JSON.stringify(pair.search);
        const replaceMissing = !pair.hasValue;
        const replaceEmpty = pair.hasValue && replaceStr === '';
        const replaceText = replaceMissing
          ? c('ruleReplaceMissing')
          : replaceSensitive
            ? c('ruleProtectedValue')
            : replaceEmpty
              ? c('ruleReplaceEmpty')
              : replaceOver
                ? `${JSON.stringify(replaceStr.slice(0, DETAIL_MAX_CHARS)).slice(0, -1)}…"`
                : JSON.stringify(replaceStr);
        const itemTrunc = searchOver || replaceOver;
        if (itemTrunc) truncated = true;
        items.push({
          kind: 'replace',
          replaceSearch: searchText,
          replaceWith: replaceText,
          replaceRegex: pair.isRegex,
          replaceEmpty,
          replaceMissing,
          multiline:
            pair.search.includes('\n') ||
            replaceStr.includes('\n') ||
            pair.search.length > 80 ||
            replaceStr.length > 80,
          truncated: itemTrunc,
          masked: searchSensitive || replaceSensitive,
        });
      }
    }
  } else if (family.filter) {
    const list = Array.isArray(object.params) ? object.params : [];
    for (const entry of list) {
      const safe = sanitizeRulePath(String(entry));
      items.push({
        kind: 'filter',
        path: safe.text,
        multiline: false,
        truncated: false,
        masked: safe.masked,
      });
    }
  } else if (isRecord(object.params)) {
    for (const [rawPath, val] of Object.entries(object.params)) {
      const safePath = sanitizeRulePath(rawPath);
      const sensitiveKey = isSensitiveParamPath(rawPath);
      const detail = detailTypedValue(val, { raw: family.raw, sensitiveKey, full });
      if (detail.truncated) truncated = true;
      items.push({
        kind: family.raw ? 'raw' : 'param',
        path: safePath.text,
        value: detail.text,
        multiline: detail.multiline,
        truncated: detail.truncated,
        masked: safePath.masked || detail.masked,
      });
    }
  }

  return {
    models,
    actionLabel,
    isRaw: family.raw,
    ...(replaceScope ? { replaceScope } : {}),
    items,
    truncated,
  };
}

/** Single-line summary string derived from the shared rule presentation model. */
export function formatPayloadRuleSummaryText(rule: unknown, family: GatewayFamilyMeta): string {
  const presentation = describePayloadRule(rule, family);
  const rawPrefix = presentation.isRaw ? 'RAW · ' : '';
  if (family.replace) {
    const scope = `${presentation.replaceScope ?? 'user'} (${presentation.totalOperationCount})`;
    if (!presentation.previewItems.length) {
      return `${presentation.modelLine} · ${scope}`;
    }
    const pairs = presentation.previewItems
      .map((item) => `${item.replaceSearch ?? ''} → ${item.replaceWith ?? ''}`)
      .join(', ');
    const more = presentation.hiddenOperationCount > 0 ? `, +${presentation.hiddenOperationCount}` : '';
    return `${presentation.modelLine} · ${scope} · ${pairs}${more}`;
  }
  if (!presentation.previewItems.length) {
    return `${presentation.modelLine} · ${rawPrefix}${c(
      family.filter ? 'rulePathCount' : 'ruleParamCount',
      0
    )}`;
  }
  const body = presentation.previewItems
    .map((item) => (item.kind === 'filter' ? item.path ?? '' : `${item.path ?? ''} → ${item.value ?? ''}`))
    .join(', ');
  const more = presentation.hiddenOperationCount > 0 ? `, +${presentation.hiddenOperationCount}` : '';
  return `${presentation.modelLine} · ${rawPrefix}${body}${more}`;
}

/** Deep typed equality: object key order ignored, array order & raw strings & wide integers exact. */
export function gatewayValueEquals(a: unknown, b: unknown): boolean {
  if (isWideInteger(a) || isWideInteger(b)) {
    return isWideInteger(a) && isWideInteger(b) && wideIntegerText(a) === wideIntegerText(b);
  }
  if (a === b) return true;
  if (typeof a !== 'object' || a === null || typeof b !== 'object' || b === null) {
    return false;
  }
  if (Array.isArray(a) || Array.isArray(b)) {
    if (!Array.isArray(a) || !Array.isArray(b) || a.length !== b.length) return false;
    for (let i = 0; i < a.length; i += 1) {
      if (!gatewayValueEquals(a[i], b[i])) return false;
    }
    return true;
  }
  const aObj = a as Record<string, unknown>;
  const bObj = b as Record<string, unknown>;
  const aKeys = Object.keys(aObj);
  const bKeys = Object.keys(bObj);
  if (aKeys.length !== bKeys.length) return false;
  for (const key of aKeys) {
    if (!Object.prototype.hasOwnProperty.call(bObj, key)) return false;
    if (!gatewayValueEquals(aObj[key], bObj[key])) return false;
  }
  return true;
}

export function rulesEqual(a: unknown[], b: unknown[]): boolean {
  return gatewayValueEquals(a, b);
}

/** Deterministic canonical serialization for exact rule identity & duplicate detection. */
function canonicalRuleKey(value: unknown): string {
  if (isWideInteger(value)) return `W:${wideIntegerText(value)}`;
  if (value === null) return 'N';
  if (typeof value === 'boolean') return value ? 'B:1' : 'B:0';
  if (typeof value === 'number') return `D:${Object.is(value, -0) ? '-0' : String(value)}`;
  if (typeof value === 'string') return `S:${JSON.stringify(value)}`;
  if (Array.isArray(value)) return `[${value.map(canonicalRuleKey).join(',')}]`;
  if (isRecord(value)) {
    const keys = Object.keys(value).sort();
    return `{${keys.map((k) => `${JSON.stringify(k)}:${canonicalRuleKey(value[k])}`).join(',')}}`;
  }
  return `?:${String(value)}`;
}

/**
 * Unclipped, object-key-order-independent redacted canonical key used to
 * determine whether two rules differ ONLY in protected/masked content.
 * Preserves array order for array-backed conditions (`match`, `not-match`,
 * `exist`, `not-exist`) and tracks whether any masked content was present so
 * non-secret reorders are never mislabeled as protected-content changes.
 */
function canonicalRedactedRuleKey(
  rule: unknown,
  family: GatewayFamilyMeta
): { key: string; hasMasked: boolean } {
  const detail = describePayloadRuleDetail(rule, family, { full: true });
  let hasMasked = detail.items.some((item) => item.masked);
  const normalizedModels = detail.models.map((model) => {
    if (model.conditions.some((cond) => cond.masked)) hasMasked = true;
    // Headers are an unordered map; match/not-match/exist/not-exist are ordered arrays.
    const headers = model.conditions
      .filter((cond) => cond.kind === 'headers')
      .sort((a, b) => a.path.localeCompare(b.path));
    const orderedConditions = model.conditions.filter((cond) => cond.kind !== 'headers');
    return {
      name: model.name,
      protocol: model.protocol ?? '',
      fromProtocol: model.fromProtocol ?? '',
      headers,
      orderedConditions,
    };
  });
  const normalizedItems =
    family.filter || family.replace
      ? detail.items
      : [...detail.items].sort((a, b) => (a.path ?? '').localeCompare(b.path ?? ''));
  return {
    key: JSON.stringify({
      models: normalizedModels,
      replaceScope: detail.replaceScope ?? '',
      items: normalizedItems,
    }),
    hasMasked,
  };
}

export type RuleDiffEntryKind = 'added' | 'removed' | 'modified' | 'moved';

export interface RuleDiffEntry {
  kind: RuleDiffEntryKind;
  beforeIndex?: number; // 1-based
  afterIndex?: number; // 1-based
  beforeRule?: unknown;
  afterRule?: unknown;
  protectedContentChanged?: boolean;
}

export interface PayloadRuleListDiff {
  changed: boolean;
  mode: 'identical' | 'paired' | 'side-by-side';
  cleared: boolean;
  beforeCount: number;
  afterCount: number;
  entries: RuleDiffEntry[];
  beforeRules: unknown[];
  afterRules: unknown[];
  protectedContentChanged: boolean;
}

/**
 * Compare two rule lists using real typed data (never summary strings).
 * Produces paired added/removed/modified/moved entries only when pairing is
 * unambiguous, and falls back to indexed side-by-side lists whenever duplicates
 * or multiple simultaneous rule replacements prevent reliable identity matching.
 */
export function diffPayloadRuleLists(
  beforeRules: unknown[],
  afterRules: unknown[],
  family: GatewayFamilyMeta
): PayloadRuleListDiff {
  if (rulesEqual(beforeRules, afterRules)) {
    return {
      changed: false,
      mode: 'identical',
      cleared: false,
      beforeCount: beforeRules.length,
      afterCount: afterRules.length,
      entries: [],
      beforeRules,
      afterRules,
      protectedContentChanged: false,
    };
  }

  const cleared = beforeRules.length > 0 && afterRules.length === 0;
  if (cleared) {
    return {
      changed: true,
      mode: 'paired',
      cleared: true,
      beforeCount: beforeRules.length,
      afterCount: 0,
      entries: beforeRules.map((rule, index) => ({
        kind: 'removed' as const,
        beforeIndex: index + 1,
        beforeRule: rule,
      })),
      beforeRules,
      afterRules,
      protectedContentChanged: false,
    };
  }

  if (beforeRules.length === 0 && afterRules.length > 0) {
    return {
      changed: true,
      mode: 'paired',
      cleared: false,
      beforeCount: 0,
      afterCount: afterRules.length,
      entries: afterRules.map((rule, index) => ({
        kind: 'added' as const,
        afterIndex: index + 1,
        afterRule: rule,
      })),
      beforeRules,
      afterRules,
      protectedContentChanged: false,
    };
  }

  const beforeKeys = beforeRules.map(canonicalRuleKey);
  const afterKeys = afterRules.map(canonicalRuleKey);
  const hasDuplicates =
    new Set(beforeKeys).size !== beforeKeys.length ||
    new Set(afterKeys).size !== afterKeys.length;

  const listProtectedOnlyChanged = (): boolean => {
    if (beforeRules.length !== afterRules.length) return false;
    let sawMasked = false;
    const allVisuallyEqual = beforeRules.every((rule, index) => {
      const a = canonicalRedactedRuleKey(rule, family);
      const b = canonicalRedactedRuleKey(afterRules[index], family);
      if (a.hasMasked || b.hasMasked) sawMasked = true;
      return a.key === b.key;
    });
    return sawMasked && allVisuallyEqual;
  };

  if (hasDuplicates) {
    return {
      changed: true,
      mode: 'side-by-side',
      cleared: false,
      beforeCount: beforeRules.length,
      afterCount: afterRules.length,
      entries: [],
      beforeRules,
      afterRules,
      protectedContentChanged: listProtectedOnlyChanged(),
    };
  }

  const afterIndexByKey = new Map<string, number>();
  afterKeys.forEach((key, idx) => afterIndexByKey.set(key, idx));

  const matchedBefore = new Set<number>();
  const matchedAfter = new Set<number>();
  const entries: RuleDiffEntry[] = [];

  for (let i = 0; i < beforeKeys.length; i += 1) {
    const j = afterIndexByKey.get(beforeKeys[i]);
    if (j !== undefined) {
      matchedBefore.add(i);
      matchedAfter.add(j);
      if (i !== j) {
        entries.push({
          kind: 'moved',
          beforeIndex: i + 1,
          afterIndex: j + 1,
          beforeRule: beforeRules[i],
          afterRule: afterRules[j],
        });
      }
    }
  }

  const unmatchedBefore: number[] = [];
  for (let i = 0; i < beforeRules.length; i += 1) {
    if (!matchedBefore.has(i)) unmatchedBefore.push(i);
  }
  const unmatchedAfter: number[] = [];
  for (let j = 0; j < afterRules.length; j += 1) {
    if (!matchedAfter.has(j)) unmatchedAfter.push(j);
  }

  let anyProtectedChanged = false;

  if (unmatchedBefore.length === 0) {
    for (const j of unmatchedAfter) {
      entries.push({ kind: 'added', afterIndex: j + 1, afterRule: afterRules[j] });
    }
  } else if (unmatchedAfter.length === 0) {
    for (const i of unmatchedBefore) {
      entries.push({ kind: 'removed', beforeIndex: i + 1, beforeRule: beforeRules[i] });
    }
  } else if (unmatchedBefore.length === 1 && unmatchedAfter.length === 1) {
    const i = unmatchedBefore[0];
    const j = unmatchedAfter[0];
    const beforeVis = canonicalRedactedRuleKey(beforeRules[i], family);
    const afterVis = canonicalRedactedRuleKey(afterRules[j], family);
    const protectedOnly =
      (beforeVis.hasMasked || afterVis.hasMasked) && beforeVis.key === afterVis.key;
    if (protectedOnly) anyProtectedChanged = true;
    entries.push({
      kind: 'modified',
      beforeIndex: i + 1,
      afterIndex: j + 1,
      beforeRule: beforeRules[i],
      afterRule: afterRules[j],
      protectedContentChanged: protectedOnly,
    });
  } else {
    // Multiple unmatched rules changed simultaneously: avoid fabricating 1:1
    // modifications by index and render side-by-side in original order.
    return {
      changed: true,
      mode: 'side-by-side',
      cleared: false,
      beforeCount: beforeRules.length,
      afterCount: afterRules.length,
      entries: [],
      beforeRules,
      afterRules,
      protectedContentChanged: listProtectedOnlyChanged(),
    };
  }

  entries.sort((a, b) => (a.afterIndex ?? a.beforeIndex ?? 0) - (b.afterIndex ?? b.beforeIndex ?? 0));

  return {
    changed: true,
    mode: 'paired',
    cleared: false,
    beforeCount: beforeRules.length,
    afterCount: afterRules.length,
    entries,
    beforeRules,
    afterRules,
    protectedContentChanged: anyProtectedChanged,
  };
}

export interface PayloadRuleSearchHit {
  index: number; // 0-based original rule index
  foldedParamMatch: boolean;
  matchedFields: string[];
}

export interface PayloadFamilySearchMatch {
  matched: boolean;
  familyMetaMatched: boolean;
  ruleHits: PayloadRuleSearchHit[];
}

/**
 * Match a normalized lowercase query against family metadata, model names,
 * protocols, parameter paths, and filter deletion paths.
 * Never indexes parameter values, header values, sensitive path literals, or replace bodies.
 */
export function matchPayloadFamilySearch(
  family: GatewayFamilyMeta,
  rules: unknown[],
  normalizedQuery: string,
  readable: boolean
): PayloadFamilySearchMatch {
  if (!normalizedQuery) {
    return { matched: true, familyMetaMatched: true, ruleHits: [] };
  }
  const familyMetaMatched = [c(family.labelKey), family.path]
    .join(' ')
    .toLowerCase()
    .includes(normalizedQuery);

  if (!readable) {
    return { matched: familyMetaMatched, familyMetaMatched, ruleHits: [] };
  }

  const ruleHits: PayloadRuleSearchHit[] = [];
  for (let index = 0; index < rules.length; index += 1) {
    const rule = rules[index];
    if (!isRecord(rule)) continue;
    const matchedFields: string[] = [];
    let foldedParamMatch = false;

    if (Array.isArray(rule.models)) {
      for (const entry of rule.models) {
        if (!isRecord(entry)) continue;
        for (const key of ['name', 'protocol', 'from-protocol'] as const) {
          const val = entry[key];
          if (typeof val === 'string' && val.toLowerCase().includes(normalizedQuery)) {
            matchedFields.push(val);
          }
        }
      }
    }

    if (family.filter && Array.isArray(rule.params)) {
      rule.params.forEach((rawPath, paramIdx) => {
        const safe = sanitizeRulePath(String(rawPath));
        if (safe.text.toLowerCase().includes(normalizedQuery)) {
          matchedFields.push(safe.text);
          if (paramIdx >= SUMMARY_PREVIEW_ITEMS) foldedParamMatch = true;
        }
      });
    } else if (!family.replace && isRecord(rule.params)) {
      Object.keys(rule.params).forEach((rawPath, paramIdx) => {
        const safe = sanitizeRulePath(rawPath);
        if (safe.text.toLowerCase().includes(normalizedQuery)) {
          matchedFields.push(safe.text);
          if (paramIdx >= SUMMARY_PREVIEW_ITEMS) foldedParamMatch = true;
        }
      });
    }

    if (matchedFields.length > 0) {
      ruleHits.push({
        index,
        foldedParamMatch,
        matchedFields: Array.from(new Set(matchedFields)),
      });
    }
  }

  return {
    matched: familyMetaMatched || ruleHits.length > 0,
    familyMetaMatched,
    ruleHits,
  };
}

export type FamilyReadState = 'ready' | 'unset' | 'unavailable' | 'unreadable';

const TRANSIENT_UNAVAILABLE_REASONS: Record<string, true> = {
  config_read_unavailable: true,
  read_unavailable: true,
  authority_unavailable: true,
  not_installed: true,
};

export function isTransientReadUnavailableReason(reason: string | undefined): boolean {
  return Boolean(reason && TRANSIENT_UNAVAILABLE_REASONS[reason] === true);
}

/**
 * Distinguish readable rules, confirmed empty, unset (null with valid baseline),
 * unavailable (transient read failure / null without baseline), and unreadable
 * (no read access). Never infers unreadable from writable=false, and never
 * treats null without a verified baseline as a confirmed empty array.
 */
export function classifyFamilyReadState(
  capability: GatewayCapability | undefined,
  familyView: GatewayFamilyView | undefined
): FamilyReadState {
  if (!capability) {
    return 'unavailable';
  }
  if (!capability.readable) {
    return isTransientReadUnavailableReason(capability.reason) ? 'unavailable' : 'unreadable';
  }
  if (!familyView) {
    return 'unavailable';
  }
  if (Array.isArray(familyView.rules)) {
    return 'ready';
  }
  if (
    capability.mode === 'unavailable' ||
    !familyView.baseline ||
    isTransientReadUnavailableReason(familyView.reason)
  ) {
    return 'unavailable';
  }
  return 'unset';
}
