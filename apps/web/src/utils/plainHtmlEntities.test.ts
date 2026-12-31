import { describe, expect, it } from 'vitest';
import { decodePlainHtmlEntities, sanitizePlainPluginText } from './plainHtmlEntities';

describe('plainHtmlEntities', () => {
  it('decodes standard named, decimal, and hex entities in a single pass', () => {
    expect(
      decodePlainHtmlEntities('A &amp; B &lt;tag&gt; &quot;q&quot; &apos;s&apos; &#39;ok&#39;')
    ).toBe('A & B <tag> "q" \'s\' \'ok\'');
    expect(decodePlainHtmlEntities('&#65;&#x42;&#X43; &#x1F680;')).toBe('ABC 🚀');
  });

  it('does not recursively decode nested or double-encoded entities', () => {
    expect(decodePlainHtmlEntities('&amp;lt;script&amp;gt;')).toBe('&lt;script&gt;');
    expect(decodePlainHtmlEntities('&amp;amp;')).toBe('&amp;');
    expect(decodePlainHtmlEntities('&amp;#39;')).toBe('&#39;');
    expect(decodePlainHtmlEntities('&amp;#x3C;')).toBe('&#x3C;');
  });

  it('leaves unsupported named entities and out-of-range numeric entities un-decoded', () => {
    expect(decodePlainHtmlEntities('&nbsp; &copy; &unknown;')).toBe('&nbsp; &copy; &unknown;');
    expect(decodePlainHtmlEntities('&#0; &#10; &#31; &#127; &#128; &#159;')).toBe(
      '&#0; &#10; &#31; &#127; &#128; &#159;'
    );
    expect(decodePlainHtmlEntities('&#xD800; &#xDFFF; &#x110000; &#99999999999999999999;')).toBe(
      '&#xD800; &#xDFFF; &#x110000; &#99999999999999999999;'
    );
  });

  it('strips literal and entity-encoded ASCII/C1 controls and BiDi overrides', () => {
    expect(decodePlainHtmlEntities('he\u0000ll\u0007o\u001F\u007F\u0080\u009Fworld')).toBe(
      'helloworld'
    );
    expect(
      decodePlainHtmlEntities('a\u061Cb\u200Ec\u200Fd\u202Ae\u202Ef\u2066g\u2069h')
    ).toBe('abcdefgh');
    // Entity-encoded BiDi controls decode into disallowed characters and are stripped.
    expect(decodePlainHtmlEntities('safe&#x202E;text&#8238;&#x200F;')).toBe('safetext');
  });

  it('sanitizes plain plugin text by coercing only strings, trimming, and clamping length', () => {
    expect(sanitizePlainPluginText(null, 32)).toBe('');
    expect(sanitizePlainPluginText(undefined, 32)).toBe('');
    expect(sanitizePlainPluginText(12345, 32)).toBe('');
    expect(sanitizePlainPluginText({ text: 'hello' }, 32)).toBe('');
    expect(sanitizePlainPluginText('   A &amp; B\u202E   ', 10)).toBe('A & B');
    expect(sanitizePlainPluginText('  abcdefghij  ', 5)).toBe('abcde');
    expect(sanitizePlainPluginText('hello', 0)).toBe('');
  });
});
