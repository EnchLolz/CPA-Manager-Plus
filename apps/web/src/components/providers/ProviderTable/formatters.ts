export const formatCompactTokens = (value: number): string => {
  if (!Number.isFinite(value) || value <= 0) return '0';
  if (value >= 1_000_000_000) return `${(value / 1_000_000_000).toFixed(1).replace(/\.0$/, '')}B`;
  if (value >= 1_000_000) return `${(value / 1_000_000).toFixed(1).replace(/\.0$/, '')}M`;
  if (value >= 1_000) return `${(value / 1_000).toFixed(1).replace(/\.0$/, '')}K`;
  return String(Math.round(value));
};

export const formatCompactHistoryUsd = (value: number): string => {
  if (!Number.isFinite(value) || value <= 0) return '$0.00';
  if (value < 0.01) return '<$0.01';
  if (value >= 1_000) return `$${formatCompactTokens(value)}`;
  return `$${value.toFixed(2)}`;
};

export const formatCompactTimestamp = (
  value: number | null | undefined,
  locale?: string
): { compact: string | null; full: string | null } => {
  if (typeof value !== 'number' || !Number.isFinite(value)) {
    return { compact: null, full: null };
  }
  const date = new Date(value);
  if (!Number.isFinite(date.getTime())) {
    return { compact: null, full: null };
  }
  const full = date.toLocaleString(locale, {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  });
  const now = new Date();
  const sameYear = date.getFullYear() === now.getFullYear();
  const sameDay =
    sameYear && date.getMonth() === now.getMonth() && date.getDate() === now.getDate();
  const compact = sameDay
    ? date.toLocaleTimeString(locale, {
        hour: '2-digit',
        minute: '2-digit',
        hour12: false,
      })
    : sameYear
      ? date.toLocaleString(locale, {
          month: '2-digit',
          day: '2-digit',
          hour: '2-digit',
          minute: '2-digit',
          hour12: false,
        })
      : full;
  return { compact, full };
};

export interface FormattedProviderFailureSummary {
  headline: string;
  raw: string;
  extracted: boolean;
}

const unescapeJsonStringFragment = (value: string): string =>
  value
    .replace(/\\"/g, '"')
    .replace(/\\n/g, ' ')
    .replace(/\\r/g, '')
    .replace(/\\t/g, ' ')
    .replace(/\\\\/g, '\\')
    .replace(/\s+/g, ' ')
    .trim();

const pickNonEmptyString = (...candidates: unknown[]): string => {
  for (const candidate of candidates) {
    if (typeof candidate === 'string') {
      const trimmed = candidate.replace(/\s+/g, ' ').trim();
      if (trimmed) return trimmed;
    }
  }
  return '';
};

const extractMessageFromJsonText = (jsonCandidate: string): string => {
  try {
    const parsed = JSON.parse(jsonCandidate) as Record<string, unknown> | null;
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      const nestedError =
        parsed.error && typeof parsed.error === 'object' && !Array.isArray(parsed.error)
          ? (parsed.error as Record<string, unknown>)
          : null;
      const message = pickNonEmptyString(
        nestedError?.message,
        nestedError?.detail,
        parsed.message,
        parsed.detail,
        parsed.error_description,
        typeof parsed.error === 'string' ? parsed.error : ''
      );
      const code = pickNonEmptyString(nestedError?.code, parsed.code);
      if (message) {
        if (code && !message.toLowerCase().includes(code.toLowerCase()) && code !== 'server_error') {
          return `${code}: ${message}`;
        }
        return message;
      }
      if (code) return code;
    }
  } catch {
    // Truncated JSON payloads from fail_summary still expose quoted fields; extract safely.
    const messageMatch = jsonCandidate.match(
      /"(?:message|detail|error_description)"\s*:\s*"((?:[^"\\]|\\.)*)(?:"|$)/i
    );
    const codeMatch = jsonCandidate.match(/"code"\s*:\s*"((?:[^"\\]|\\.)*)(?:"|$)/i);
    const message = messageMatch ? unescapeJsonStringFragment(messageMatch[1]) : '';
    const code = codeMatch ? unescapeJsonStringFragment(codeMatch[1]) : '';
    if (message) {
      if (code && !message.toLowerCase().includes(code.toLowerCase()) && code !== 'server_error') {
        return `${code}: ${message}`;
      }
      return message;
    }
    if (code) return code;
  }
  return '';
};

export const formatProviderFailureSummary = (
  rawInput?: string | null
): FormattedProviderFailureSummary => {
  const raw = String(rawInput ?? '').trim();
  if (!raw) {
    return { headline: '', raw: '', extracted: false };
  }
  const jsonStart = raw.indexOf('{');
  if (jsonStart >= 0) {
    const extractedMessage = extractMessageFromJsonText(raw.slice(jsonStart));
    if (extractedMessage) {
      return {
        headline: extractedMessage,
        raw,
        extracted: extractedMessage !== raw,
      };
    }
  }
  return {
    headline: raw.replace(/\s+/g, ' ').trim(),
    raw,
    extracted: false,
  };
};
