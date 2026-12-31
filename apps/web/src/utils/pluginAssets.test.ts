import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  MAX_PLUGIN_DATA_IMAGE_BYTES,
  PLUGIN_ID_PATTERN,
  isOwnedPluginDocumentPath,
  isOwnedPluginImageSource,
  isSupportedPluginResourcePath,
  isValidPluginId,
  resolveOwnedPluginDocumentURL,
  resolveOwnedPluginImageURL,
  resolvePluginAssetURL,
} from './pluginAssets';

describe('pluginAssets security boundary', () => {
  const ORIGIN = 'https://admin.example.test';
  const API_BASE = `${ORIGIN}/api/v2/cpamp`;

  beforeEach(() => {
    vi.stubGlobal('window', { location: { origin: ORIGIN } });
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('validates plugin IDs against pattern and traversal tokens', () => {
    expect(PLUGIN_ID_PATTERN.test('workbuddy')).toBe(true);
    expect(isValidPluginId('workbuddy')).toBe(true);
    expect(isValidPluginId('A1.b_2-c')).toBe(true);
    expect(isValidPluginId('a'.repeat(128))).toBe(true);

    for (const badId of [
      '',
      '.hidden',
      '_under',
      '-dash',
      'a..b',
      '..',
      'a/b',
      'a\\b',
      'a%20b',
      'a'.repeat(129),
    ]) {
      expect(isValidPluginId(badId), badId).toBe(false);
    }
  });

  it('enforces exact plugin ownership and strict character bounds on document paths', () => {
    expect(isOwnedPluginDocumentPath('workbuddy', '/v0/resource/plugins/workbuddy/tab.html')).toBe(
      true
    );
    expect(
      isOwnedPluginDocumentPath('workbuddy', '  /v0/resource/plugins/workbuddy/sub/view.html  ')
    ).toBe(true);

    for (const rejected of [
      '/v0/resource/plugins/other/tab.html',
      '/v0/resource/plugins/WorkBuddy/tab.html',
      '/v0/resource/plugins/workbuddy',
      '/v0/resource/plugins/workbuddy/',
      '/v0/resource/plugins/workbuddy/tab.html?theme=dark',
      '/v0/resource/plugins/workbuddy/tab.html#frag',
      '/v0/resource/plugins/workbuddy/tab%201.html',
      '/v0/resource/plugins/workbuddy/a\\b.html',
      '/v0/resource/plugins/workbuddy/a:b.html',
      '/v0/resource/plugins/workbuddy/a b.html',
      '/v0/resource/plugins/workbuddy/a\u0007b.html',
      '/v0/resource/plugins/workbuddy/a\u0085b.html',
      '/v0/resource/plugins/workbuddy//tab.html',
      '/v0/resource/plugins/workbuddy/./tab.html',
      '/v0/resource/plugins/workbuddy/../other/tab.html',
      '/v0/resource/plugins/workbuddy/.',
      '/v0/resource/plugins/workbuddy/..',
      '/v0/resource/plugins/workbuddy/sub/',
      '/v0/resource/plugins/workbuddy/a..b.html',
      '/v0/resource/plugins/workbuddy/sub/foo..bar/tab.html',
      'https://admin.example.test/v0/resource/plugins/workbuddy/tab.html',
      'data:text/html,<p>hi</p>',
    ]) {
      expect(isOwnedPluginDocumentPath('workbuddy', rejected), JSON.stringify(rejected)).toBe(false);
    }

    expect(isOwnedPluginDocumentPath('bad..id', '/v0/resource/plugins/bad..id/tab.html')).toBe(
      false
    );
    expect(
      resolveOwnedPluginDocumentURL('workbuddy', ' /v0/resource/plugins/workbuddy/tab.html ', API_BASE)
    ).toBe(`${ORIGIN}/v0/resource/plugins/workbuddy/tab.html`);
    expect(
      resolveOwnedPluginDocumentURL(
        'workbuddy',
        '/v0/resource/plugins/workbuddy/tab.html',
        'https://elsewhere.test/api/v2/cpamp'
      )
    ).toBe('');
  });

  it('tightens general plugin resource path checks while keeping valid query paths', () => {
    expect(isSupportedPluginResourcePath('/v0/resource/plugins/demo/nested/page.html?theme=dark')).toBe(
      true
    );
    expect(isSupportedPluginResourcePath('/v0/resource/plugins/demo/page.html#frag')).toBe(false);
    expect(isSupportedPluginResourcePath('/v0/resource/plugins/demo')).toBe(false);
    expect(isSupportedPluginResourcePath('/v0/resource/plugins/demo/')).toBe(false);
    expect(isSupportedPluginResourcePath('/v0/resource/plugins/demo/a\u0000b.html')).toBe(false);
    expect(isSupportedPluginResourcePath('/v0/resource/plugins/.hidden/index.html')).toBe(false);
    expect(resolvePluginAssetURL('/v0/resource/plugins/demo/index.html', API_BASE)).toBe(
      `${ORIGIN}/v0/resource/plugins/demo/index.html`
    );
  });

  it('restricts owned image sources to owned plugin paths or bounded raster data URIs', () => {
    expect(isOwnedPluginImageSource('workbuddy', '/v0/resource/plugins/workbuddy/logo.png')).toBe(
      true
    );
    expect(isOwnedPluginImageSource('workbuddy', 'data:image/png;base64,AAAA')).toBe(true);
    expect(isOwnedPluginImageSource('workbuddy', 'data:image/jpeg;base64,/9j/4AAQ')).toBe(true);
    expect(isOwnedPluginImageSource('workbuddy', 'data:image/webp;base64,UklGRg==')).toBe(true);

    // Exact 65536-byte boundary passes; 65537 bytes fails.
    const prefix = 'data:image/png;base64,';
    const maxDataUri = `${prefix}${'A'.repeat(MAX_PLUGIN_DATA_IMAGE_BYTES - prefix.length)}`;
    const overLimitDataUri = `${prefix}${'A'.repeat(MAX_PLUGIN_DATA_IMAGE_BYTES - prefix.length + 1)}`;
    expect(maxDataUri.length).toBe(MAX_PLUGIN_DATA_IMAGE_BYTES);
    expect(isOwnedPluginImageSource('workbuddy', maxDataUri)).toBe(true);
    expect(isOwnedPluginImageSource('workbuddy', overLimitDataUri)).toBe(false);

    for (const rejected of [
      'data:image/svg+xml;base64,PHN2Zy8+',
      'data:image/svg+xml,<svg></svg>',
      'data:text/html;base64,PGI+',
      'data:image/png;base64,',
      'data:image/png;base64,====',
      'data:image/png;base64,AAA===',
      'data:image/png;charset=utf-8;base64,AAAA',
      'https://cdn.example.test/logo.png',
      'http://localhost/logo.png',
      '/v0/resource/plugins/other-plugin/logo.png',
      '/v0/resource/plugins/workbuddy/logo.png?size=64',
    ]) {
      expect(isOwnedPluginImageSource('workbuddy', rejected), rejected).toBe(false);
      expect(resolveOwnedPluginImageURL('workbuddy', rejected, API_BASE), rejected).toBe('');
    }

    expect(resolveOwnedPluginImageURL('workbuddy', '  data:image/png;base64,AAAA  ', API_BASE)).toBe(
      'data:image/png;base64,AAAA'
    );
    expect(
      resolveOwnedPluginImageURL('workbuddy', '/v0/resource/plugins/workbuddy/logo.png', API_BASE)
    ).toBe(`${ORIGIN}/v0/resource/plugins/workbuddy/logo.png`);

    for (const invalidPluginId of ['', '   ', '../bad', 'bad..id', 'a/b']) {
      expect(
        isOwnedPluginImageSource(invalidPluginId, 'data:image/png;base64,AAAA'),
        invalidPluginId
      ).toBe(false);
      expect(
        resolveOwnedPluginImageURL(invalidPluginId, 'data:image/png;base64,AAAA', API_BASE),
        invalidPluginId
      ).toBe('');
    }
  });
});
