const HTML_ENTITY_PATTERN = /&(amp|lt|gt|quot|apos|#(\d+)|#[xX]([0-9a-fA-F]+));/g;

const NAMED_HTML_ENTITIES: Record<string, string> = {
  amp: '&',
  lt: '<',
  gt: '>',
  quot: '"',
  apos: "'",
};

const stripDisallowedControlsAndBidi = (text: string): string => {
  let out = '';
  let lastSafe = 0;
  for (let index = 0; index < text.length; index += 1) {
    const code = text.charCodeAt(index);
    const disallowed =
      (code >= 0x00 && code <= 0x1f) ||
      (code >= 0x7f && code <= 0x9f) ||
      code === 0x061c ||
      code === 0x200e ||
      code === 0x200f ||
      (code >= 0x202a && code <= 0x202e) ||
      (code >= 0x2066 && code <= 0x2069);
    if (!disallowed) continue;
    if (index > lastSafe) {
      out += text.slice(lastSafe, index);
    }
    lastSafe = index + 1;
  }
  if (lastSafe === 0) return text;
  if (lastSafe < text.length) {
    out += text.slice(lastSafe);
  }
  return out;
};

/**
 * Single-pass (non-recursive) HTML entity decoder for plain display strings.
 * Never use on URLs, paths, or identifiers.
 */
export function decodePlainHtmlEntities(raw: string): string {
  if (typeof raw !== 'string' || !raw) return '';
  const decoded = raw.replace(
    HTML_ENTITY_PATTERN,
    (match, named: string, decimal?: string, hex?: string) => {
      if (Object.prototype.hasOwnProperty.call(NAMED_HTML_ENTITIES, named)) {
        return NAMED_HTML_ENTITIES[named];
      }
      const cp =
        decimal !== undefined
          ? Number.parseInt(decimal, 10)
          : hex !== undefined
            ? Number.parseInt(hex, 16)
            : Number.NaN;
      if (
        Number.isSafeInteger(cp) &&
        cp >= 0x20 &&
        cp <= 0x10ffff &&
        !(cp >= 0x7f && cp <= 0x9f) &&
        !(cp >= 0xd800 && cp <= 0xdfff)
      ) {
        return String.fromCodePoint(cp);
      }
      return match;
    }
  );
  return stripDisallowedControlsAndBidi(decoded);
}

/**
 * Coerces string values only, applies single-pass entity decoding and control/BiDi
 * stripping, trims whitespace, and clamps to `maxLength`. Never use on URLs, paths, or IDs.
 */
export function sanitizePlainPluginText(raw: unknown, maxLength: number): string {
  if (typeof raw !== 'string') return '';
  if (!Number.isFinite(maxLength) || maxLength <= 0) return '';
  return decodePlainHtmlEntities(raw).trim().slice(0, Math.floor(maxLength));
}
