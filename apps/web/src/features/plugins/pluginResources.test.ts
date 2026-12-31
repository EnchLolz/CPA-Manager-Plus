import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { PluginListEntry, PluginStoreEntry } from '@/types';
import {
  classifyPluginStoreOrigin,
  collectPluginResourceEntries,
  CPAMP_PLUGIN_STORE_SOURCE_NAME,
  DEFAULT_PLUGIN_STORE_SOURCE_URL,
  CPAMP_PLUGIN_STORE_SOURCE_URL,
  CPAMP_PLUGIN_STORE_SOURCE_URLS,
  getPluginConfirmToken,
  getPluginRepositorySlug,
  isCpampPluginStoreSource,
  isCpampRepository,
  isDefaultPluginStoreSource,
  isOfficialPlugin,
  isOfficialRepository,
  isPluginManagementNavVisible,
  isPluginResourceNavVisible,
  isSupportedPluginResourcePath,
  isTrustedOfficialStorePlugin,
  normalizePluginStoreSourceURL,
  resolvePluginAssetURL,
} from './pluginResources';

const createPlugin = (patch: Partial<PluginListEntry> = {}): PluginListEntry => ({
  id: 'demo-plugin',
  path: 'plugins/demo-plugin.so',
  configured: true,
  registered: true,
  enabled: true,
  effectiveEnabled: true,
  supportsOAuth: false,
  logo: '',
  configFields: [],
  menus: [
    {
      path: '/v0/resource/plugins/demo-plugin/page',
      menu: 'Demo Plugin',
      description: 'Demo plugin page',
    },
  ],
  metadata: {
    name: 'Demo Plugin',
    version: '1.0.0',
    author: 'router-for-me',
    githubRepository: 'router-for-me/demo-plugin',
    logo: '',
    configFields: [],
  },
  ...patch,
});

const createStoreEntry = (patch: Partial<PluginStoreEntry> = {}): PluginStoreEntry => ({
  storeId: 'official/demo-plugin',
  sourceId: 'official',
  sourceName: 'official',
  sourceUrl: DEFAULT_PLUGIN_STORE_SOURCE_URL,
  id: 'demo-plugin',
  name: 'Demo Plugin',
  description: '',
  author: '',
  version: '1.0.0',
  repository: 'router-for-me/demo-plugin',
  installType: '',
  authRequired: false,
  authConfigured: false,
  platforms: [],
  logo: '',
  homepage: '',
  license: '',
  tags: [],
  installed: false,
  installedVersion: '',
  path: '',
  configured: false,
  registered: false,
  enabled: false,
  effectiveEnabled: false,
  updateAvailable: false,
  ...patch,
});

describe('plugin resource helpers', () => {
  it('keeps plugin management reachable while the global switch is off', () => {
    // Visibility depends on deployment capability alone: the switch that turns
    // plugins back on lives on this page, so the page stays reachable whether
    // the global switch is on, off, or not yet known.
    expect(isPluginManagementNavVisible({ supportsPlugin: true })).toBe(true);
    expect(isPluginManagementNavVisible({ supportsPlugin: false })).toBe(false);
  });

  it('shows plugin resource nav only when supported and globally enabled', () => {
    expect(
      isPluginResourceNavVisible({ supportsPlugin: true, pluginsEnabled: true })
    ).toBe(true);
    expect(
      isPluginResourceNavVisible({ supportsPlugin: true, pluginsEnabled: false })
    ).toBe(false);
    expect(isPluginResourceNavVisible({ supportsPlugin: true })).toBe(false);
    expect(
      isPluginResourceNavVisible({ supportsPlugin: false, pluginsEnabled: true })
    ).toBe(false);
  });

  it('collects only effective plugin menus with resource paths', () => {
    const entries = collectPluginResourceEntries([
      createPlugin(),
      createPlugin({
        id: 'inactive-plugin',
        effectiveEnabled: false,
        menus: [
          {
            path: '/v0/resource/plugins/inactive/page',
            menu: 'Inactive',
            description: '',
          },
        ],
      }),
      createPlugin({
        id: 'empty-menu-plugin',
        menus: [
          {
            path: '',
            menu: 'Empty Menu',
            description: '',
          },
        ],
      }),
    ]);

    expect(entries).toHaveLength(1);
    expect(entries[0]).toMatchObject({
      pluginID: 'demo-plugin',
      pluginTitle: 'Demo Plugin',
      label: 'Demo Plugin',
      route: '/plugin-pages/demo-plugin/0',
    });
  });

  it('filters invalid, external, and cross-plugin menu paths and entity-decodes display text only', () => {
    const entries = collectPluginResourceEntries([
      createPlugin({
        id: 'alpha-plugin',
        metadata: {
          name: 'Alpha &amp; Co &amp;lt;v2&amp;gt;',
          version: '1.0.0',
          author: 'router-for-me',
          githubRepository: 'router-for-me/alpha-plugin',
          logo: '',
          configFields: [],
        },
        menus: [
          {
            path: '/v0/resource/plugins/alpha-plugin/index.html',
            menu: 'Usage &amp; Quotas &#39;Live&#39;',
            description: 'Inspect &quot;alpha&quot; metrics',
          },
          {
            path: '/v0/resource/plugins/other-plugin/index.html',
            menu: 'Cross Plugin',
            description: '',
          },
          {
            path: 'https://external.example/ui',
            menu: 'External',
            description: '',
          },
          {
            path: '/v0/resource/plugins/alpha-plugin/page.html?q=1',
            menu: 'With Query',
            description: '',
          },
        ],
      }),
      createPlugin({
        id: 'fused-plugin',
        fused: true,
        menus: [
          {
            path: '/v0/resource/plugins/fused-plugin/index.html',
            menu: 'Fused',
            description: '',
          },
        ],
      }),
    ]);

    expect(entries).toHaveLength(1);
    expect(entries[0]).toMatchObject({
      pluginID: 'alpha-plugin',
      pluginTitle: 'Alpha & Co &lt;v2&gt;',
      label: "Usage & Quotas 'Live'",
      description: 'Inspect "alpha" metrics',
      menuIndex: 0,
      menu: {
        path: '/v0/resource/plugins/alpha-plugin/index.html',
      },
      route: '/plugin-pages/alpha-plugin/0',
    });
  });

  it('normalizes repository slugs for plugin install confirmation and rejects whitespace-only segments', () => {
    expect(getPluginRepositorySlug('router-for-me/demo.git')).toBe('router-for-me/demo');
    expect(getPluginRepositorySlug('https://github.com/owner/repo.git')).toBe('owner/repo');
    expect(getPluginRepositorySlug('  owner / repo.git  ')).toBe('owner/repo');
    expect(getPluginRepositorySlug('   /repo')).toBe('');
    expect(getPluginRepositorySlug('owner/   ')).toBe('');
    expect(getPluginRepositorySlug('   /   ')).toBe('');
    expect(getPluginRepositorySlug('https://github.com/ /repo')).toBe('');
    expect(getPluginRepositorySlug('https://github.com/owner/   ')).toBe('');
    expect(getPluginRepositorySlug('owner/.git')).toBe('');
    expect(getPluginConfirmToken(createStoreEntry({ repository: '' }))).toBe('demo-plugin');
    expect(getPluginConfirmToken(createStoreEntry({ repository: 'owner/   ' }))).toBe('demo-plugin');
  });

  it('detects only official router-for-me GitHub repositories as first-party', () => {
    expect(isOfficialRepository('router-for-me/demo')).toBe(true);
    expect(isOfficialRepository('https://github.com/router-for-me/demo')).toBe(true);
    expect(isOfficialRepository('https://github.com/router-for-me/demo.git')).toBe(false);
    expect(isOfficialRepository('https://GitHub.com/Router-For-Me/Demo.git')).toBe(false);
    expect(isOfficialRepository('https://github.com/router-for-me/demo.GIT')).toBe(false);
    expect(isOfficialRepository('https://github.com.evil.test/router-for-me/demo')).toBe(false);
    expect(isOfficialRepository('https://github.com/router-for-me/../other-org/pkg')).toBe(false);
    expect(isOfficialRepository('router-for-me/../other-org/pkg')).toBe(false);
    expect(isOfficialRepository('router-for-me/demo/../../other-org/evil')).toBe(false);
    expect(isOfficialRepository('router-for-me/demo/extra')).toBe(false);
    expect(isOfficialRepository('router-for-me/demo/?x=1')).toBe(false);
    expect(isOfficialRepository('router-for-me/demo#frag')).toBe(false);
    expect(isOfficialRepository('router-for-me/.')).toBe(false);
    expect(isOfficialRepository('///router-for-me/demo')).toBe(false);
    expect(isOfficialRepository('router-for-me/demo/')).toBe(false);
    expect(isOfficialRepository('router-for-me/demo.git')).toBe(false);
    expect(isOfficialRepository('https://github.com/router-for-me/./pkg')).toBe(false);
    expect(isOfficialRepository('https://github.com/router-for-me/.')).toBe(false);
    expect(isOfficialRepository('https://github.com/router-for-me/..')).toBe(false);
    expect(isOfficialRepository('https://github.com/router-for-me/')).toBe(false);
    expect(isOfficialRepository('https://github.com/router-for-me/.git')).toBe(false);
    expect(isOfficialRepository('https://github.com/router-for-me/pkg/tree/main')).toBe(false);
    expect(isOfficialRepository('https://user:pass@github.com/router-for-me/pkg')).toBe(false);
    expect(isOfficialRepository('http://github.com/router-for-me/pkg')).toBe(false);
    expect(isOfficialRepository('https://github.com:8443/router-for-me/pkg')).toBe(false);
    expect(isOfficialRepository('https://github.com/router-for-me/pkg?tab=1')).toBe(false);
    expect(isOfficialRepository('https://github.com/router-for-me/pkg#readme')).toBe(false);
    expect(isOfficialRepository('https://github.com/router-for-me/%2e%2e')).toBe(false);
    expect(isOfficialRepository('other/demo')).toBe(false);
    expect(isOfficialPlugin(createStoreEntry())).toBe(true);
    expect(isOfficialPlugin(createStoreEntry({ sourceId: 'third-party' }))).toBe(false);
    expect(isOfficialPlugin(createStoreEntry({ repository: 'other/demo' }))).toBe(false);
    expect(
      isOfficialPlugin(
        createStoreEntry({
          sourceId: 'official',
          sourceName: 'official',
          sourceUrl: 'https://example.test/registry.json',
        })
      )
    ).toBe(false);
  });
  it('recognizes the default plugin store source only with sourceId official and empty or canonical URL', () => {
    expect(isDefaultPluginStoreSource(createStoreEntry({ sourceId: 'official', sourceUrl: '' }))).toBe(
      true
    );
    expect(
      isDefaultPluginStoreSource(
        createStoreEntry({ sourceId: 'official', sourceUrl: DEFAULT_PLUGIN_STORE_SOURCE_URL })
      )
    ).toBe(true);
    expect(
      isDefaultPluginStoreSource(
        createStoreEntry({
          sourceId: 'official',
          sourceUrl: 'https://RAW.githubusercontent.com/router-for-me/CLIProxyAPI-Plugins-Store/main/registry.json',
        })
      )
    ).toBe(true);
    expect(
      isDefaultPluginStoreSource(
        createStoreEntry({ sourceId: '', sourceName: 'Official', sourceUrl: '' })
      )
    ).toBe(false);
    expect(
      isDefaultPluginStoreSource(
        createStoreEntry({
          sourceId: 'custom',
          sourceName: 'official',
          sourceUrl: DEFAULT_PLUGIN_STORE_SOURCE_URL,
        })
      )
    ).toBe(false);
    expect(
      isDefaultPluginStoreSource(
        createStoreEntry({
          sourceId: 'official',
          sourceName: 'official',
          sourceUrl: 'https://example.test/registry.json',
        })
      )
    ).toBe(false);
    expect(
      isDefaultPluginStoreSource(
        createStoreEntry({
          sourceId: 'official',
          sourceName: 'official',
          sourceUrl: `${DEFAULT_PLUGIN_STORE_SOURCE_URL}?ref=1`,
        })
      )
    ).toBe(false);
    expect(isDefaultPluginStoreSource(createStoreEntry({ sourceId: 'custom', sourceName: 'Custom' }))).toBe(
      false
    );
    expect(
      classifyPluginStoreOrigin(
        createStoreEntry({
          sourceId: 'official',
          sourceName: 'official',
          sourceUrl: 'https://example.test/registry.json',
          repository: 'https://github.com/router-for-me/plugin-a',
        })
      )
    ).toBe('third-party');
  });
});

describe('CPAMP Plugins Store classification and 5-tier trust', () => {
  it('exports the canonical CPAMP Plugins Store URLs and brand name', () => {
    expect(CPAMP_PLUGIN_STORE_SOURCE_NAME).toBe('CPAMP Plugins Store');
    expect(CPAMP_PLUGIN_STORE_SOURCE_URL).toBe(
      'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json'
    );
    expect(CPAMP_PLUGIN_STORE_SOURCE_URLS).toEqual([
      'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
      'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/official.json',
      'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/community.json',
    ]);
  });

  it('recognizes CPAMP store sources by an explicit boolean or the exact canonical URL only', () => {
    expect(isCpampPluginStoreSource({ isCpamp: true, sourceUrl: '' })).toBe(true);
    // An explicit backend `false` is authoritative and never overridden by the
    // client URL heuristic.
    expect(isCpampPluginStoreSource({ isCpamp: false, sourceUrl: '' })).toBe(false);
    expect(
      isCpampPluginStoreSource({ isCpamp: false, sourceUrl: CPAMP_PLUGIN_STORE_SOURCE_URL })
    ).toBe(false);
    expect(
      isCpampPluginStoreSource({
        isCpamp: false,
        sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/official.json',
      })
    ).toBe(false);
    expect(
      isCpampPluginStoreSource({
        isCpamp: false,
        sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/community.json',
      })
    ).toBe(false);
    // Without an explicit backend boolean the strict URL parser decides.
    expect(isCpampPluginStoreSource({ sourceUrl: CPAMP_PLUGIN_STORE_SOURCE_URL })).toBe(true);
    expect(
      isCpampPluginStoreSource({
        sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/official.json',
      })
    ).toBe(true);
    expect(
      isCpampPluginStoreSource({
        sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/community.json',
      })
    ).toBe(true);
    expect(
      isCpampPluginStoreSource({
        sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/other-repo/main/registry.json',
      })
    ).toBe(false);
    expect(
      isCpampPluginStoreSource({
        sourceUrl: `${CPAMP_PLUGIN_STORE_SOURCE_URL}?token=1`,
      })
    ).toBe(false);
    expect(
      isCpampPluginStoreSource({
        sourceUrl: 'https://example.test/registry.json',
      })
    ).toBe(false);
    expect(normalizePluginStoreSourceURL('  ')).toBe('');
  });

  it('mirrors the backend sameExactHTTPSURL parser for store source URLs', () => {
    expect(normalizePluginStoreSourceURL(CPAMP_PLUGIN_STORE_SOURCE_URL)).toBe(
      CPAMP_PLUGIN_STORE_SOURCE_URL
    );
    // Surrounding whitespace is trimmed; the trailing path is never rewritten.
    expect(normalizePluginStoreSourceURL(`  ${CPAMP_PLUGIN_STORE_SOURCE_URL}  `)).toBe(
      CPAMP_PLUGIN_STORE_SOURCE_URL
    );
    expect(
      normalizePluginStoreSourceURL(
        'https://RAW.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json'
      )
    ).toBe(CPAMP_PLUGIN_STORE_SOURCE_URL);
    // Only scheme + host are case-insensitive; the path stays verbatim so an
    // uppercase path never matches the canonical lowercase URL.
    expect(
      normalizePluginStoreSourceURL(
        'https://RAW.githubusercontent.com/CPAMP-HQ/plugins-store/main/registry.json'
      )
    ).toBe('https://raw.githubusercontent.com/CPAMP-HQ/plugins-store/main/registry.json');
    // Explicit ports, userinfo, query, fragment, traversal, and escapes are rejected.
    expect(
      normalizePluginStoreSourceURL('https://raw.githubusercontent.com:443/cpamp-hq/x.json')
    ).toBe('');
    expect(
      normalizePluginStoreSourceURL('https://user@raw.githubusercontent.com/cpamp-hq/x.json')
    ).toBe('');
    expect(
      normalizePluginStoreSourceURL('https://user:pass@raw.githubusercontent.com/cpamp-hq/x.json')
    ).toBe('');
    expect(
      normalizePluginStoreSourceURL(`${CPAMP_PLUGIN_STORE_SOURCE_URL}?x=1`)
    ).toBe('');
    expect(
      normalizePluginStoreSourceURL(`${CPAMP_PLUGIN_STORE_SOURCE_URL}#frag`)
    ).toBe('');
    expect(
      normalizePluginStoreSourceURL('https://raw.githubusercontent.com/cpamp-hq/./registry.json')
    ).toBe('');
    expect(
      normalizePluginStoreSourceURL('https://raw.githubusercontent.com/cpamp-hq/../registry.json')
    ).toBe('');
    expect(
      normalizePluginStoreSourceURL('https://raw.githubusercontent.com/cpamp-hq/%72x.json')
    ).toBe('');
    expect(
      normalizePluginStoreSourceURL('https://raw.githubusercontent.com/cpamp-hq\\x.json')
    ).toBe('');
    expect(
      normalizePluginStoreSourceURL('https://raw.githubusercontent.com/cpamp-hq/x.json')
    ).toBe('https://raw.githubusercontent.com/cpamp-hq/x.json');
    // Trailing slashes are not stripped: exact path equality is required.
    expect(
      normalizePluginStoreSourceURL(`${CPAMP_PLUGIN_STORE_SOURCE_URL}/`)
    ).toBe('');
    expect(
      normalizePluginStoreSourceURL('https://raw.githubusercontent.com/cpamp-hq/x.json/')
    ).toBe('');
    expect(normalizePluginStoreSourceURL('http://raw.githubusercontent.com/cpamp-hq/x.json')).toBe('');
    expect(normalizePluginStoreSourceURL('not-a-url')).toBe('');
    expect(normalizePluginStoreSourceURL(null)).toBe('');
  });

  it('accepts only strict https://github.com/cpamp-hq/<repo> repositories', () => {
    expect(isCpampRepository('https://github.com/cpamp-hq/plugin-a')).toBe(true);
    expect(isCpampRepository('https://GitHub.com/CPAMP-HQ/Plugin-A')).toBe(true);
    expect(isCpampRepository('cpamp-hq/plugin-a')).toBe(false);
    expect(isCpampRepository('https://github.com/router-for-me/plugin-a')).toBe(false);
    // The strict parser mirrors backend CanonicalGitHubRepository 1:1: `.git`
    // suffixes are rejected rather than stripped.
    expect(isCpampRepository('https://github.com/cpamp-hq/plugin-a.git')).toBe(false);
    expect(isCpampRepository('https://github.com/cpamp-hq/plugin-a.GIT')).toBe(false);
    expect(isCpampRepository('https://github.com/cpamp-hq/plugin-a.git.git')).toBe(false);
    expect(isCpampRepository('https://github.com/cpamp-hq/plugin-a/')).toBe(false);
    expect(isCpampRepository('https://github.com:443/cpamp-hq/plugin-a')).toBe(false);
    expect(isCpampRepository('https://github.com/cpamp-hq/%2e%61')).toBe(false);
    expect(isCpampRepository('https://github.com/%63pamp-hq/plugin-a')).toBe(false);
    expect(isCpampRepository('https://github.com/cpamp-hq/..')).toBe(false);
    expect(isCpampRepository('https://github.com/cpamp-hq/../evil')).toBe(false);
    expect(isCpampRepository('https://github.com/cpamp-hq/.git')).toBe(false);
    expect(isCpampRepository('https://github.com/cpamp-hq/plugin-a/tree/main')).toBe(false);
    expect(isCpampRepository('https://user:pass@github.com/cpamp-hq/plugin-a')).toBe(false);
    expect(isCpampRepository('https://github.com/cpamp-hq/plugin-a?tab=1')).toBe(false);
    expect(isCpampRepository('https://github.com/cpamp-hq/plugin-a#readme')).toBe(false);
    expect(isCpampRepository('http://github.com/cpamp-hq/plugin-a')).toBe(false);
    expect(isCpampRepository('https://github.com.evil.test/cpamp-hq/plugin-a')).toBe(false);
    expect(isCpampRepository('https://github.com//cpamp-hq/plugin-a')).toBe(false);
    expect(isCpampRepository('https://github.com/cpamp-hq\\plugin-a')).toBe(false);
    expect(isCpampRepository('https://github.com/cpamp-hq/repo..name')).toBe(false);
  });

  it('trusts an explicit backend isCpampRepository boolean over the client URL heuristic', () => {
    // Backend says false even though the URL looks canonical: must stay false.
    expect(
      classifyPluginStoreOrigin(
        createStoreEntry({
          sourceId: 'cpamp',
          sourceUrl: CPAMP_PLUGIN_STORE_SOURCE_URL,
          isCpamp: true,
          repository: 'https://github.com/cpamp-hq/plugin-a',
          isCpampRepository: false,
        })
      )
    ).toBe('cpamp-community');
    // Backend says true even when the raw URL would be rejected by the strict
    // client parser: the explicit boolean wins.
    expect(
      classifyPluginStoreOrigin(
        createStoreEntry({
          sourceId: 'cpamp',
          sourceUrl: CPAMP_PLUGIN_STORE_SOURCE_URL,
          isCpamp: true,
          repository: 'https://github.com/cpamp-hq/plugin-a.git',
          isCpampRepository: true,
        })
      )
    ).toBe('cpamp');
    // Without an explicit boolean the client parser decides.
    expect(
      classifyPluginStoreOrigin(
        createStoreEntry({
          sourceId: 'cpamp',
          sourceUrl: CPAMP_PLUGIN_STORE_SOURCE_URL,
          isCpamp: true,
          repository: 'https://github.com/cpamp-hq/plugin-a',
        })
      )
    ).toBe('cpamp');
  });

  it('classifies all five trust tiers', () => {
    const cpampOfficial = createStoreEntry({
      sourceId: 'cpamp',
      sourceUrl: CPAMP_PLUGIN_STORE_SOURCE_URL,
      repository: 'https://github.com/cpamp-hq/plugin-a',
    });
    const cpaOfficial = createStoreEntry({
      sourceId: 'official',
      repository: 'router-for-me/plugin-a',
    });
    const cpampCommunity = createStoreEntry({
      sourceId: 'cpamp',
      sourceUrl: CPAMP_PLUGIN_STORE_SOURCE_URL,
      repository: 'https://github.com/third-party/plugin-a',
    });
    const officialSource = createStoreEntry({
      sourceId: 'official',
      repository: 'https://github.com/third-party/plugin-a',
    });
    const thirdParty = createStoreEntry({
      sourceId: 'custom',
      sourceName: 'Custom',
      sourceUrl: 'https://example.test/registry.json',
      repository: 'https://github.com/cpamp-hq/plugin-a',
    });

    expect(classifyPluginStoreOrigin(cpampOfficial)).toBe('cpamp');
    expect(classifyPluginStoreOrigin(cpaOfficial)).toBe('official');
    expect(classifyPluginStoreOrigin(cpampCommunity)).toBe('cpamp-community');
    expect(classifyPluginStoreOrigin(officialSource)).toBe('official-source');
    expect(classifyPluginStoreOrigin(thirdParty)).toBe('third-party');

    expect(isTrustedOfficialStorePlugin(cpampOfficial)).toBe(true);
    expect(isTrustedOfficialStorePlugin(cpaOfficial)).toBe(true);
    expect(isTrustedOfficialStorePlugin(cpampCommunity)).toBe(false);
    expect(isTrustedOfficialStorePlugin(officialSource)).toBe(false);
    expect(isTrustedOfficialStorePlugin(thirdParty)).toBe(false);
  });

  it('trusts a cpamp-hq entry only from a recognized CPAMP source, and router-for-me only from the default source', () => {
    // A cpamp-hq repository listed by a custom source must not inherit official trust.
    expect(
      classifyPluginStoreOrigin(
        createStoreEntry({
          sourceId: 'custom',
          sourceName: 'Custom',
          sourceUrl: 'https://example.test/registry.json',
          repository: 'https://github.com/cpamp-hq/plugin-a',
        })
      )
    ).toBe('third-party');
    // A router-for-me repository listed by the CPAMP store is third-party there.
    expect(
      classifyPluginStoreOrigin(
        createStoreEntry({
          sourceId: 'cpamp',
          sourceUrl: CPAMP_PLUGIN_STORE_SOURCE_URL,
          isCpamp: true,
          repository: 'https://github.com/router-for-me/plugin-a',
        })
      )
    ).toBe('cpamp-community');
    // Trust follows the source flag even when the URL is absent.
    expect(
      classifyPluginStoreOrigin(
        createStoreEntry({
          sourceId: 'cpamp',
          sourceUrl: '',
          isCpamp: true,
          repository: 'https://github.com/cpamp-hq/plugin-a',
        })
      )
    ).toBe('cpamp');
  });
});

describe('plugin resource URL boundary', () => {
  const ORIGIN = 'https://admin.example.test';
  const API_BASE = `${ORIGIN}/api/v2/cpamp`;

  beforeEach(() => {
    vi.stubGlobal('window', { location: { origin: ORIGIN } });
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('accepts only the deployment plugin namespace', () => {
    for (const supported of [
      '/v0/resource/plugins/demo/index.html',
      '/v0/resource/plugins/demo/nested/page.html?theme=dark',
      '/v0/resource/plugins/demo/logo.png',
    ]) {
      expect(isSupportedPluginResourcePath(supported), supported).toBe(true);
    }

    for (const rejected of [
      '',
      '/',
      '/v0/resource/plugins',
      '/v0/resource/plugins/',
      'v0/resource/plugins/demo/index.html',
      '/api/v2/cpamp/v0/resource/plugins/demo/index.html',
      'https://elsewhere.test/v0/resource/plugins/demo/index.html',
      '//elsewhere.test/v0/resource/plugins/demo/index.html',
      'data:text/html,<p>plugin</p>',
      'blob:https://admin.example.test/1234',
      'javascript:alert(1)',
      '/v0/resource/plugins/../management.html',
      '/v0/resource/plugins/demo/../../management.html',
      '/v0/resource/plugins/%2e%2e/management.html',
      '/v0/resource/plugins%2Fdemo/index.html',
      '/v0/resource/plugins//demo/index.html',
      '/v0/resource/plugins/demo\\index.html',
      '/v0/resource/plugins/demo/a b.html',
      '/v0/resource/plugins/demo/http://elsewhere.test/a.html',
    ]) {
      expect(isSupportedPluginResourcePath(rejected), JSON.stringify(rejected)).toBe(false);
    }
  });

  it('normalizes surrounding whitespace instead of passing it into the URL', () => {
    expect(
      resolvePluginAssetURL('  /v0/resource/plugins/demo/index.html  ', API_BASE)
    ).toBe(`${ORIGIN}/v0/resource/plugins/demo/index.html`);
  });

  it('resolves supported resources against the document origin, never the API prefix', () => {
    // The Manager proxy answers the namespace at the origin root, so the
    // console's `/api/v2/cpamp` namespace must not appear in the URL.
    expect(resolvePluginAssetURL('/v0/resource/plugins/demo/index.html', API_BASE)).toBe(
      `${ORIGIN}/v0/resource/plugins/demo/index.html`
    );
    expect(resolvePluginAssetURL('/v0/resource/plugins/demo/logo.png', '')).toBe(
      `${ORIGIN}/v0/resource/plugins/demo/logo.png`
    );
    expect(
      resolvePluginAssetURL('/v0/resource/plugins/demo/index.html', '/api/v2/cpamp')
    ).toBe(`${ORIGIN}/v0/resource/plugins/demo/index.html`);
    expect(
      resolvePluginAssetURL('/v0/resource/plugins/demo/index.html', '/console/api/v2/cpamp')
    ).toBe(`${ORIGIN}/v0/resource/plugins/demo/index.html`);
    expect(
      resolvePluginAssetURL('/v0/resource/plugins/demo/index.html', '/v0/management')
    ).toBe(`${ORIGIN}/v0/resource/plugins/demo/index.html`);
  });

  it('reports unsupported targets instead of producing a loadable URL', () => {
    for (const rejected of [
      'https://cdn.example.test/logo.png',
      'data:image/png;base64,AAAA',
      'blob:https://admin.example.test/logo',
      '/assets/logo.png',
      'demo/logo.png',
    ]) {
      expect(resolvePluginAssetURL(rejected, API_BASE), rejected).toBe('');
    }
  });

  it('refuses a configured API base on another origin', () => {
    // A cross-origin Manager cannot host a plugin document this admin
    // document may frame (frame-src 'self'), so it is unsupported outright.
    expect(
      resolvePluginAssetURL(
        '/v0/resource/plugins/demo/index.html',
        'https://manager.elsewhere.test/api/v2/cpamp'
      )
    ).toBe('');
    expect(resolvePluginAssetURL('/v0/resource/plugins/demo/index.html', 'not a url')).toBe('');
    expect(
      resolvePluginAssetURL(
        '/v0/resource/plugins/demo/index.html',
        '//manager.elsewhere.test/api/v2/cpamp'
      )
    ).toBe('');
    expect(
      resolvePluginAssetURL(
        '/v0/resource/plugins/demo/index.html',
        '//admin.example.test/api/v2/cpamp'
      )
    ).toBe('');
  });

  it('refuses to resolve anything without a browser origin', () => {
    vi.unstubAllGlobals();
    expect(resolvePluginAssetURL('/v0/resource/plugins/demo/index.html', API_BASE)).toBe('');
  });
});
