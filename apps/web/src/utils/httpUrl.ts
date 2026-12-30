const HTTP_AUTHORITY_PREFIX_PATTERN = /^https?:\/\//i;
const WHITESPACE_PATTERN = /\s/;

export function normalizeSafeHttpUrl(raw: unknown): string | null {
  if (typeof raw !== 'string') return null;
  const trimmed = raw.trim();
  if (
    !trimmed ||
    !HTTP_AUTHORITY_PREFIX_PATTERN.test(trimmed) ||
    trimmed.includes('\\') ||
    WHITESPACE_PATTERN.test(trimmed)
  ) {
    return null;
  }
  for (let i = 0; i < trimmed.length; i += 1) {
    const code = trimmed.charCodeAt(i);
    if (code < 0x20 || code === 0x7f) return null;
  }
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return null;
  }
  if (
    (parsed.protocol !== 'https:' && parsed.protocol !== 'http:') ||
    parsed.username !== '' ||
    parsed.password !== ''
  ) {
    return null;
  }
  return trimmed;
}
