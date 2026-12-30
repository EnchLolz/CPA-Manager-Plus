import { describe, expect, it } from 'vitest';
import { normalizeSafeHttpUrl } from './httpUrl';

describe('normalizeSafeHttpUrl', () => {
  it('accepts http and https URLs while preserving query strings and fragments', () => {
    expect(
      normalizeSafeHttpUrl('https://auth.example/oauth/authorize?client_id=abc&scope=a%20b#state')
    ).toBe('https://auth.example/oauth/authorize?client_id=abc&scope=a%20b#state');
    expect(normalizeSafeHttpUrl('  http://127.0.0.1:8317/callback?ok=1  ')).toBe(
      'http://127.0.0.1:8317/callback?ok=1'
    );
    expect(normalizeSafeHttpUrl('https://example.com')).toBe('https://example.com');
  });

  it('rejects non-http(s) schemes, control characters, and invalid values', () => {
    for (const candidate of [
      '',
      '   ',
      'javascript:alert(1)',
      'JAVASCRIPT:alert(1)',
      'data:text/html,<script>alert(1)</script>',
      'file:///etc/passwd',
      'ftp://example.com/file',
      'vbscript:msgbox(1)',
      'myapp://oauth/callback',
      'https://example.com/\npath',
      'https://example.com/\tpath',
      '/relative/path',
      '//evil.example/path',
      'https:example.com/oauth',
      'http:example.com/oauth',
      'https:\\example.com/oauth',
      'https://example.com\\path',
      'https://accounts.example@other.example/oauth',
      'https://user:pass@example.com/oauth',
      'https://example.com/a b',
      'not a url',
      null,
      undefined,
      42,
    ]) {
      expect(normalizeSafeHttpUrl(candidate), String(candidate)).toBeNull();
    }
  });
});
