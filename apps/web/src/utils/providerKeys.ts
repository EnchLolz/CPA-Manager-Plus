const PROVIDER_SLUG_PATTERN = /^[a-z0-9-]+$/;

export const RESERVED_BUILTIN_PROVIDER_KEYS: ReadonlySet<string> = new Set([
  'codex',
  'anthropic',
  'claude',
  'antigravity',
  'anti-gravity',
  'gemini',
  'gemini-cli',
  'aistudio',
  'vertex',
  'qwen',
  'iflow',
  'kimi',
  'kimi-ai',
  'xai',
  'x-ai',
  'grok',
  'devin',
  'meta',
  'muse',
  'siwc',
  'openai',
  'openai-compatibility',
  'unknown',
]);

const BUILTIN_PROVIDER_ALIASES: Record<string, string> = {
  anthropic: 'claude',
  'anti-gravity': 'antigravity',
  'gemini-cli': 'gemini',
  'x-ai': 'xai',
  grok: 'xai',
  muse: 'meta',
};

export function normalizeProviderSlug(raw: unknown): string {
  if (typeof raw !== 'string') return '';
  const normalized = raw.trim().toLowerCase().replace(/_/g, '-');
  if (!normalized || !PROVIDER_SLUG_PATTERN.test(normalized)) return '';
  return normalized;
}

export function canonicalizeBuiltInProviderKey(raw: unknown): string {
  const normalized = normalizeProviderSlug(raw);
  if (!normalized) return '';
  return Object.prototype.hasOwnProperty.call(BUILTIN_PROVIDER_ALIASES, normalized)
    ? BUILTIN_PROVIDER_ALIASES[normalized]
    : normalized;
}

export function isReservedBuiltInProvider(raw: unknown): boolean {
  const normalized = normalizeProviderSlug(raw);
  if (!normalized) return false;
  if (RESERVED_BUILTIN_PROVIDER_KEYS.has(normalized)) return true;
  const canonical = canonicalizeBuiltInProviderKey(normalized);
  return Boolean(canonical) && RESERVED_BUILTIN_PROVIDER_KEYS.has(canonical);
}

// Deterministic ASCII code-point ordering matching Go CPA `internal/pluginhost/snapshot.go`.
export const comparePluginIdsAscii = (left: string, right: string): number =>
  left < right ? -1 : left > right ? 1 : 0;

// Deterministic CPA capability ordering: higher finite priority wins (default 0),
// breaking ties by ASCII code-point order on plugin ID.
export const comparePluginPriority = (
  left: { id: string; priority?: number },
  right: { id: string; priority?: number }
): number => {
  const leftPriority =
    typeof left.priority === 'number' && Number.isFinite(left.priority) ? left.priority : 0;
  const rightPriority =
    typeof right.priority === 'number' && Number.isFinite(right.priority) ? right.priority : 0;
  if (leftPriority !== rightPriority) {
    return leftPriority > rightPriority ? -1 : 1;
  }
  return comparePluginIdsAscii(left.id, right.id);
};
