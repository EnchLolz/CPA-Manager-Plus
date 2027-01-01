export type ReleaseInlineToken = {
  kind: 'text' | 'code' | 'strong';
  text: string;
};

export type ReleaseBlock =
  | { kind: 'heading'; text: string }
  | { kind: 'paragraph'; tokens: ReleaseInlineToken[] }
  | { kind: 'list'; items: ReleaseInlineToken[][] }
  | { kind: 'note'; tokens: ReleaseInlineToken[] };

const SINGLE_LINE_HTTP_URL_RE = /^https?:\/\/\S+$/i;
const INLINE_MARKDOWN_RE = /`([^`\n]+)`|\*\*((?:[^*\n]|\*(?!\*))+)\*\*/g;
const TECHNICAL_SPAN_RE =
  /(?<![A-Za-z0-9_./-])(cpampctl [a-z0-9-]+|fs\.[a-z0-9_.]+=\d+|linux\/(?:amd64|arm64))(?![A-Za-z0-9_/-])/g;
const MARKDOWN_HEADING_RE = /^#{1,6}\s+(.+)$/;
const MARKDOWN_BULLET_RE = /^[-*•]\s+(.+)$/;
const TRAILING_UPGRADE_NOTE_SPLIT_RE =
  /^(.+)(?:。\s*|\.\s+)((?:支持从|可直接从|Supports direct|Supports in-app).*)$/i;
const SEMICOLON_CLAUSE_SEPARATOR_RE = /；|;\s+/;
const SEMICOLON_SPLIT_RE = /[；;]\s*/;
const CPA_ASSET_MARKER_RE = /<!--\s*cliproxyapi-linux-release-assets:(start|end)\s*-->/gi;

export function stripCPAReleaseNotesBoilerplate(raw: string): string {
  if (!raw) return '';
  const normalized = raw.replace(/\r\n?/g, '\n');
  const matcher = new RegExp(CPA_ASSET_MARKER_RE.source, CPA_ASSET_MARKER_RE.flags);
  const parts: string[] = [];
  let cursor = 0;
  let pendingStartEnd = -1;

  for (let match = matcher.exec(normalized); match !== null; match = matcher.exec(normalized)) {
    const mStart = match.index;
    const mEnd = mStart + match[0].length;
    const kind = (match[1] ?? '').toLowerCase();
    if (kind === 'start') {
      parts.push(normalized.slice(pendingStartEnd >= 0 ? pendingStartEnd : cursor, mStart));
      pendingStartEnd = mEnd;
      cursor = mStart;
      continue;
    }
    if (pendingStartEnd >= 0) {
      pendingStartEnd = -1;
      cursor = mEnd;
      continue;
    }
    parts.push(normalized.slice(cursor, mStart));
    cursor = mEnd;
  }

  parts.push(normalized.slice(pendingStartEnd >= 0 ? pendingStartEnd : cursor));
  return parts.join('').replace(/\n{3,}/g, '\n\n').trim();
}

function pushTextToken(tokens: ReleaseInlineToken[], text: string): void {
  if (!text) return;
  const last = tokens[tokens.length - 1];
  if (last && last.kind === 'text') {
    last.text += text;
    return;
  }
  tokens.push({ kind: 'text', text });
}

function appendPlainWithTechnicalSpans(tokens: ReleaseInlineToken[], plain: string): void {
  if (!plain) return;
  let lastIndex = 0;
  TECHNICAL_SPAN_RE.lastIndex = 0;
  let match: RegExpExecArray | null;
  while ((match = TECHNICAL_SPAN_RE.exec(plain)) !== null) {
    if (match.index > lastIndex) {
      pushTextToken(tokens, plain.slice(lastIndex, match.index));
    }
    tokens.push({ kind: 'code', text: match[1] });
    lastIndex = match.index + match[0].length;
  }
  if (lastIndex < plain.length) {
    pushTextToken(tokens, plain.slice(lastIndex));
  }
}

export function tokenizeReleaseInline(text: string): ReleaseInlineToken[] {
  if (!text) return [];
  const tokens: ReleaseInlineToken[] = [];
  let lastIndex = 0;
  INLINE_MARKDOWN_RE.lastIndex = 0;
  let match: RegExpExecArray | null;

  while ((match = INLINE_MARKDOWN_RE.exec(text)) !== null) {
    if (match.index > lastIndex) {
      appendPlainWithTechnicalSpans(tokens, text.slice(lastIndex, match.index));
    }
    if (match[1] !== undefined) {
      tokens.push({ kind: 'code', text: match[1] });
    } else if (match[2] !== undefined) {
      tokens.push({ kind: 'strong', text: match[2] });
    }
    lastIndex = match.index + match[0].length;
  }

  if (lastIndex < text.length) {
    appendPlainWithTechnicalSpans(tokens, text.slice(lastIndex));
  }

  return tokens;
}

export function formatReleaseContent(raw: string): ReleaseBlock[] {
  const trimmed = raw.trim();
  if (!trimmed || SINGLE_LINE_HTTP_URL_RE.test(trimmed)) {
    return [];
  }

  const normalized = trimmed.replace(/\r\n?/g, '\n');

  if (normalized.includes('\n')) {
    const blocks: ReleaseBlock[] = [];
    let pendingListItems: ReleaseInlineToken[][] = [];

    const flushList = () => {
      if (pendingListItems.length > 0) {
        blocks.push({ kind: 'list', items: pendingListItems });
        pendingListItems = [];
      }
    };

    for (const rawLine of normalized.split('\n')) {
      const line = rawLine.trim();
      if (!line) {
        flushList();
        continue;
      }

      const headingMatch = MARKDOWN_HEADING_RE.exec(line);
      if (headingMatch) {
        flushList();
        const headingText = headingMatch[1].trim();
        if (headingText) {
          blocks.push({ kind: 'heading', text: headingText });
        }
        continue;
      }

      const bulletMatch = MARKDOWN_BULLET_RE.exec(line);
      if (bulletMatch) {
        const itemText = bulletMatch[1].trim();
        if (itemText) {
          pendingListItems.push(tokenizeReleaseInline(itemText));
        }
        continue;
      }

      flushList();
      blocks.push({ kind: 'paragraph', tokens: tokenizeReleaseInline(line) });
    }

    flushList();
    return blocks;
  }

  let mainPart = normalized;
  let trailingNote = '';
  const trailingMatch = TRAILING_UPGRADE_NOTE_SPLIT_RE.exec(normalized);
  if (trailingMatch) {
    mainPart = trailingMatch[1].trim();
    trailingNote = trailingMatch[2].trim();
  }

  if (SEMICOLON_CLAUSE_SEPARATOR_RE.test(mainPart)) {
    const clauses = mainPart
      .split(SEMICOLON_SPLIT_RE)
      .map((clause) => clause.trim())
      .filter(Boolean);

    if (clauses.length >= 2) {
      const blocks: ReleaseBlock[] = [
        {
          kind: 'list',
          items: clauses.map((clause) => tokenizeReleaseInline(clause)),
        },
      ];
      if (trailingNote) {
        blocks.push({
          kind: 'note',
          tokens: tokenizeReleaseInline(trailingNote),
        });
      }
      return blocks;
    }
  }

  return [{ kind: 'paragraph', tokens: tokenizeReleaseInline(normalized) }];
}
