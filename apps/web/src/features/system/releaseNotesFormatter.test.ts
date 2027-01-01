import { describe, expect, it } from 'vitest';
import {
  formatReleaseContent,
  stripCPAReleaseNotesBoilerplate,
  tokenizeReleaseInline,
} from './releaseNotesFormatter';

describe('releaseNotesFormatter', () => {
  describe('tokenizeReleaseInline', () => {
    it('returns empty array for empty input', () => {
      expect(tokenizeReleaseInline('')).toEqual([]);
    });

    it('parses inline backtick code and bold spans safely', () => {
      expect(
        tokenizeReleaseInline('Use `cpampctl doctor` for **cpamp-slot_* packages** checks.')
      ).toEqual([
        { kind: 'text', text: 'Use ' },
        { kind: 'code', text: 'cpampctl doctor' },
        { kind: 'text', text: ' for ' },
        { kind: 'strong', text: 'cpamp-slot_* packages' },
        { kind: 'text', text: ' checks.' },
      ]);
    });

    it('keeps backtick code intact when containing asterisks', () => {
      expect(tokenizeReleaseInline('Run `**literal**` directly')).toEqual([
        { kind: 'text', text: 'Run ' },
        { kind: 'code', text: '**literal**' },
        { kind: 'text', text: ' directly' },
      ]);
    });

    it('lightly tokenizes unbackticked cpampctl commands, sysctl settings, and linux platforms', () => {
      expect(
        tokenizeReleaseInline(
          '优化 cpampctl upgrade 权限修复，检查 fs.nr_open=1048576 与 fs.inotify.max_user_watches=524288，支持 linux/amd64 与 linux/arm64。'
        )
      ).toEqual([
        { kind: 'text', text: '优化 ' },
        { kind: 'code', text: 'cpampctl upgrade' },
        { kind: 'text', text: ' 权限修复，检查 ' },
        { kind: 'code', text: 'fs.nr_open=1048576' },
        { kind: 'text', text: ' 与 ' },
        { kind: 'code', text: 'fs.inotify.max_user_watches=524288' },
        { kind: 'text', text: '，支持 ' },
        { kind: 'code', text: 'linux/amd64' },
        { kind: 'text', text: ' 与 ' },
        { kind: 'code', text: 'linux/arm64' },
        { kind: 'text', text: '。' },
      ]);
    });

    it('handles sentence-ending periods without breaking technical spans or over-matching paths', () => {
      expect(
        tokenizeReleaseInline(
          'Supports linux/amd64. Ignore https://example.com/linux/amd64 and linux/amd64/v2.'
        )
      ).toEqual([
        { kind: 'text', text: 'Supports ' },
        { kind: 'code', text: 'linux/amd64' },
        { kind: 'text', text: '. Ignore https://example.com/linux/amd64 and linux/amd64/v2.' },
      ]);
    });
  });

  describe('formatReleaseContent', () => {
    it('returns empty array for empty, whitespace, or single-line HTTP(S) URLs', () => {
      expect(formatReleaseContent('')).toEqual([]);
      expect(formatReleaseContent('   \n  ')).toEqual([]);
      expect(
        formatReleaseContent('https://github.com/cpamp-hq/cpamp/releases/tag/v2.0.0-beta.3')
      ).toEqual([]);
      expect(formatReleaseContent('  http://example.com/notes  ')).toEqual([]);
    });

    it('splits single-paragraph Chinese semicolon summary with trailing upgrade note', () => {
      const blocks = formatReleaseContent(
        '优化更新卡片层级展示；支持自定义镜像前缀与复制链接；加固 cpampctl upgrade 与 fs.nr_open=1048576 检测。支持从 v2.0.0-beta.1 直接在线升级。'
      );

      expect(blocks).toEqual([
        {
          kind: 'list',
          items: [
            [{ kind: 'text', text: '优化更新卡片层级展示' }],
            [{ kind: 'text', text: '支持自定义镜像前缀与复制链接' }],
            [
              { kind: 'text', text: '加固 ' },
              { kind: 'code', text: 'cpampctl upgrade' },
              { kind: 'text', text: ' 与 ' },
              { kind: 'code', text: 'fs.nr_open=1048576' },
              { kind: 'text', text: ' 检测' },
            ],
          ],
        },
        {
          kind: 'note',
          tokens: [{ kind: 'text', text: '支持从 v2.0.0-beta.1 直接在线升级。' }],
        },
      ]);
    });

    it('splits single-paragraph English semicolon summary with trailing upgrade note', () => {
      const blocks = formatReleaseContent(
        'Refined update card hierarchy; added customizable mirror links for linux/amd64; hardened upload checks. Supports direct in-app upgrade from v2.0.0-beta.1.'
      );

      expect(blocks).toEqual([
        {
          kind: 'list',
          items: [
            [{ kind: 'text', text: 'Refined update card hierarchy' }],
            [
              { kind: 'text', text: 'added customizable mirror links for ' },
              { kind: 'code', text: 'linux/amd64' },
            ],
            [{ kind: 'text', text: 'hardened upload checks' }],
          ],
        },
        {
          kind: 'note',
          tokens: [{ kind: 'text', text: 'Supports direct in-app upgrade from v2.0.0-beta.1.' }],
        },
      ]);
    });

    it('recognizes alternate Chinese and English trailing upgrade-path prefixes', () => {
      const zh = formatReleaseContent('修复 A；优化 B。可直接从 v2.0.0-beta.1 升级。');
      expect(zh).toHaveLength(2);
      expect(zh[0].kind).toBe('list');
      expect(zh[1]).toEqual({
        kind: 'note',
        tokens: [{ kind: 'text', text: '可直接从 v2.0.0-beta.1 升级。' }],
      });

      const en = formatReleaseContent('Fixed A; improved B. Supports in-app updates from v2.0.0-beta.1.');
      expect(en).toHaveLength(2);
      expect(en[0].kind).toBe('list');
      expect(en[1]).toEqual({
        kind: 'note',
        tokens: [{ kind: 'text', text: 'Supports in-app updates from v2.0.0-beta.1.' }],
      });
    });

    it('parses multi-line Markdown headings, grouped bullet lists, and paragraphs', () => {
      const blocks = formatReleaseContent(
        [
          '## Highlights',
          '- Added **structured** release notes',
          '* Added `mirrorHost` display',
          '• Supported linux/arm64 downloads',
          '',
          '### Upgrade Notes',
          'Run cpampctl status after restart.',
        ].join('\r\n')
      );

      expect(blocks).toEqual([
        { kind: 'heading', text: 'Highlights' },
        {
          kind: 'list',
          items: [
            [
              { kind: 'text', text: 'Added ' },
              { kind: 'strong', text: 'structured' },
              { kind: 'text', text: ' release notes' },
            ],
            [
              { kind: 'text', text: 'Added ' },
              { kind: 'code', text: 'mirrorHost' },
              { kind: 'text', text: ' display' },
            ],
            [
              { kind: 'text', text: 'Supported ' },
              { kind: 'code', text: 'linux/arm64' },
              { kind: 'text', text: ' downloads' },
            ],
          ],
        },
        { kind: 'heading', text: 'Upgrade Notes' },
        {
          kind: 'paragraph',
          tokens: [
            { kind: 'text', text: 'Run ' },
            { kind: 'code', text: 'cpampctl status' },
            { kind: 'text', text: ' after restart.' },
          ],
        },
      ]);
    });

    it('keeps plain single-paragraph text without semicolon clauses as a single paragraph', () => {
      expect(formatReleaseContent('A concise release summary for foo;bar.')).toEqual([
        {
          kind: 'paragraph',
          tokens: [{ kind: 'text', text: 'A concise release summary for foo;bar.' }],
        },
      ]);
    });

    it('treats HTML-like strings and unsafe Markdown link payloads as literal text tokens', () => {
      const blocks = formatReleaseContent(
        [
          '- Literal <script>alert(1)</script> and <img src=x onerror=alert(1)>',
          '- Unsafe link [click](javascript:alert(1)) stays plain text',
        ].join('\n')
      );
      expect(blocks).toEqual([
        {
          kind: 'list',
          items: [
            [{ kind: 'text', text: 'Literal <script>alert(1)</script> and <img src=x onerror=alert(1)>' }],
            [{ kind: 'text', text: 'Unsafe link [click](javascript:alert(1)) stays plain text' }],
          ],
        },
      ]);
    });

    it('handles long malformed unclosed backticks and asterisks quickly without crashing', () => {
      const malformed = `${'`'.repeat(2000)} ${'**'.repeat(2000)} cpampctl status`;
      const start = performance.now();
      const tokens = tokenizeReleaseInline(malformed);
      const elapsedMs = performance.now() - start;
      expect(elapsedMs).toBeLessThan(200);
      expect(tokens.map((token) => token.text).join('')).toContain('cpampctl status');
    });
  });

  describe('stripCPAReleaseNotesBoilerplate', () => {
    const assetBoilerplate = [
      '<!-- cliproxyapi-linux-release-assets:start -->',
      '## Linux release assets',
      '',
      '- `CLIProxyAPI_<version>_linux_<arch>.tar.gz` is the default Linux build.',
      '- `CLIProxyAPI_<version>_linux_<arch>_no-plugin.tar.gz` is the portable Linux build.',
      '',
      '## FreeBSD release assets',
      '',
      '- `CLIProxyAPI_<version>_freebsd_aarch64_no-plugin.tar.gz` is the FreeBSD arm64 build.',
      '',
      '<!-- cliproxyapi-linux-release-assets:end -->',
    ].join('\n');

    it('removes marked Linux/FreeBSD asset boilerplate while preserving real changelog sections', () => {
      const raw = `${assetBoilerplate}\n\n## Changelog\n\n- fix(claude): preserve continuity (abc1234)\n- feat(auth): share OAuth logic (def5678)\n`;
      const cleaned = stripCPAReleaseNotesBoilerplate(raw);
      expect(cleaned).toBe(
        '## Changelog\n\n- fix(claude): preserve continuity (abc1234)\n- feat(auth): share OAuth logic (def5678)'
      );
      expect(formatReleaseContent(cleaned)).toEqual([
        { kind: 'heading', text: 'Changelog' },
        {
          kind: 'list',
          items: [
            [{ kind: 'text', text: 'fix(claude): preserve continuity (abc1234)' }],
            [{ kind: 'text', text: 'feat(auth): share OAuth logic (def5678)' }],
          ],
        },
      ]);
    });

    it('returns empty string when notes contain only the marked asset boilerplate', () => {
      expect(stripCPAReleaseNotesBoilerplate(assetBoilerplate)).toBe('');
      expect(formatReleaseContent(stripCPAReleaseNotesBoilerplate(assetBoilerplate))).toEqual([]);
    });

    it('preserves text intact when a start marker is unclosed and finishes quickly on repeated markers', () => {
      const unclosed = `${'<!-- cliproxyapi-linux-release-assets:start -->\n'.repeat(500)}## Changelog\n- fix: keep me`;
      const start = performance.now();
      const cleaned = stripCPAReleaseNotesBoilerplate(unclosed);
      expect(performance.now() - start).toBeLessThan(100);
      expect(cleaned).toContain('fix: keep me');
    });

    it('is linear-time and idempotent when orphan start and stray end markers surround a valid block', () => {
      const malformed = [
        '<!-- cliproxyapi-linux-release-assets:start -->',
        '## Changelog',
        '- fix: keep before',
        '',
        assetBoilerplate,
        '- fix: keep after',
        '<!-- cliproxyapi-linux-release-assets:end -->',
      ].join('\n');
      const pass1 = stripCPAReleaseNotesBoilerplate(malformed);
      const pass2 = stripCPAReleaseNotesBoilerplate(pass1);
      expect(pass1).toBe(pass2);
      expect(pass1).toContain('fix: keep before');
      expect(pass1).toContain('fix: keep after');
      expect(pass1).not.toContain('CLIProxyAPI_<version>_linux_<arch>.tar.gz');
      expect(pass1).not.toContain('cliproxyapi-linux-release-assets');

      const manyStarts = `${'<!-- cliproxyapi-linux-release-assets:start -->\n'.repeat(2000)}keep\n<!-- cliproxyapi-linux-release-assets:end -->`;
      const t0 = performance.now();
      const linearOut = stripCPAReleaseNotesBoilerplate(manyStarts);
      expect(performance.now() - t0).toBeLessThan(100);
      expect(linearOut).toBe('');
    });
  });
});
