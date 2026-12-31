import { describe, expect, it } from 'vitest';
import type { PluginCPAMPAdaptation, PluginListEntry, PluginStoreEntry } from '@/types';
import { CPAMP_PLUGIN_STORE_SOURCE_URL } from './pluginResources';
import {
  CPAMP_NATIVE_CAPABILITY_CHIPS,
  STORE_SHELF_ORDER,
  buildInstalledPluginsMap,
  countStoreShelves,
  filterStorePlugins,
  getStorePluginShelf,
  groupStorePluginsByShelf,
  isStoreEntryEffectiveInstalled,
  isStoreEntryEffectiveUpdate,
  matchesStoreAdaptationFilter,
  matchesStoreQuery,
  matchesStoreSourceFilter,
  matchesStoreStatusFilter,
  resolveStoreEntryInstallConflict,
  sortStorePluginsByShelf,
  type StoreShelf,
} from './pluginStoreLogic';

const createEntry = (patch: Partial<PluginStoreEntry> = {}): PluginStoreEntry => ({
  storeId: 'official/demo',
  sourceId: 'official',
  sourceName: 'official',
  sourceUrl: '',
  id: 'demo',
  name: 'Demo Plugin',
  description: 'Demo description',
  author: 'tester',
  version: '1.0.0',
  repository: 'https://github.com/router-for-me/demo',
  installType: 'local',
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

const nativeAdaptation: PluginCPAMPAdaptation = {
  tier: 'native',
  capabilities: ['native-kit', 'host-bridge-v1', 'drawer-tabs', 'oauth-grid'],
  verifiedVersion: '1.2.0',
  minCpampVersion: '2.0.0-rc.1',
  minCpaVersion: '8.1.29',
  verifiedAt: '2026-12-21',
};

const compatibleAdaptation: PluginCPAMPAdaptation = {
  tier: 'compatible',
  capabilities: ['manifest-v1'],
  verifiedVersion: '1.0.0',
  minCpampVersion: '2.0.0-rc.1',
  minCpaVersion: '8.1.29',
  verifiedAt: '2026-12-21',
};

describe('pluginStoreLogic shelves', () => {
  it('declares the fixed shelf display order', () => {
    expect(STORE_SHELF_ORDER).toEqual([
      'cpamp-official',
      'cpa-official',
      'cpamp-community',
      'custom',
    ]);
  });

  it('maps each trust tier to its shelf', () => {
    expect(
      getStorePluginShelf(
        createEntry({
          sourceId: 'cpamp',
          sourceUrl: CPAMP_PLUGIN_STORE_SOURCE_URL,
          repository: 'https://github.com/cpamp-hq/demo',
        })
      )
    ).toBe('cpamp-official');
    expect(getStorePluginShelf(createEntry())).toBe('cpa-official');
    expect(
      getStorePluginShelf(
        createEntry({
          sourceId: 'official',
          repository: 'https://github.com/third-party/demo',
        })
      )
    ).toBe('cpa-official');
    expect(
      getStorePluginShelf(
        createEntry({
          sourceId: 'cpamp',
          sourceUrl: CPAMP_PLUGIN_STORE_SOURCE_URL,
          repository: 'https://github.com/third-party/demo',
        })
      )
    ).toBe('cpamp-community');
    expect(
      getStorePluginShelf(
        createEntry({
          sourceId: 'custom',
          sourceName: 'Custom',
          sourceUrl: 'https://example.test/registry.json',
        })
      )
    ).toBe('custom');
  });

  it('sorts entries into shelf order while preserving input order inside each shelf', () => {
    const entries: PluginStoreEntry[] = [
      createEntry({ id: 'custom-a', sourceId: 'custom', sourceName: 'Custom' }),
      createEntry({ id: 'cpa-a' }),
      createEntry({
        id: 'cpamp-community-a',
        sourceId: 'cpamp',
        sourceUrl: CPAMP_PLUGIN_STORE_SOURCE_URL,
        repository: 'https://github.com/another/demo',
      }),
      createEntry({
        id: 'cpamp-official-a',
        sourceId: 'cpamp',
        sourceUrl: CPAMP_PLUGIN_STORE_SOURCE_URL,
        repository: 'https://github.com/cpamp-hq/demo',
      }),
      createEntry({ id: 'cpa-b' }),
    ];

    expect(sortStorePluginsByShelf(entries).map((entry) => entry.id)).toEqual([
      'cpamp-official-a',
      'cpa-a',
      'cpa-b',
      'cpamp-community-a',
      'custom-a',
    ]);
    // The input array is never mutated.
    expect(entries[0]?.id).toBe('custom-a');
  });

  it('groups only non-empty shelves and keeps shelf order', () => {
    const grouped = groupStorePluginsByShelf([
      createEntry({ id: 'cpa-a' }),
      createEntry({
        id: 'cpamp-official-a',
        sourceId: 'cpamp',
        sourceUrl: CPAMP_PLUGIN_STORE_SOURCE_URL,
        repository: 'https://github.com/cpamp-hq/demo',
      }),
    ]);

    expect(grouped.map((group) => group.shelf)).toEqual(['cpamp-official', 'cpa-official']);
    expect(grouped.map((group) => group.plugins.map((entry) => entry.id))).toEqual([
      ['cpamp-official-a'],
      ['cpa-a'],
    ]);
    expect(groupStorePluginsByShelf([])).toEqual([]);
  });

  it('counts how many distinct shelves entries span', () => {
    expect(countStoreShelves([])).toBe(0);
    expect(countStoreShelves([createEntry({ id: 'a' })])).toBe(1);
    expect(
      countStoreShelves([
        createEntry({ id: 'a' }),
        createEntry({ id: 'b', sourceId: 'custom', sourceName: 'Custom' }),
      ])
    ).toBe(2);
  });
});

describe('pluginStoreLogic filters', () => {
  const cpampOfficial = createEntry({
    id: 'cpamp-official',
    sourceId: 'cpamp',
    sourceUrl: CPAMP_PLUGIN_STORE_SOURCE_URL,
    repository: 'https://github.com/cpamp-hq/demo',
    cpampAdaptation: nativeAdaptation,
    installed: true,
    updateAvailable: true,
  });
  const cpampCommunity = createEntry({
    id: 'cpamp-community',
    sourceId: 'cpamp',
    sourceUrl: CPAMP_PLUGIN_STORE_SOURCE_URL,
    repository: 'https://github.com/another/demo',
    cpampAdaptation: compatibleAdaptation,
    installed: true,
  });
  const cpaOfficial = createEntry({
    id: 'cpa-official',
    tags: ['searchable'],
  });
  const custom = createEntry({
    id: 'custom',
    sourceId: 'custom',
    sourceName: 'Custom',
    sourceUrl: 'https://example.test/registry.json',
  });

  it('filters by status', () => {
    expect(matchesStoreStatusFilter(cpampOfficial, 'all')).toBe(true);
    expect(matchesStoreStatusFilter(cpampOfficial, 'installed')).toBe(true);
    expect(matchesStoreStatusFilter(cpampOfficial, 'notInstalled')).toBe(false);
    expect(matchesStoreStatusFilter(cpampOfficial, 'updates')).toBe(true);
    expect(matchesStoreStatusFilter(cpaOfficial, 'notInstalled')).toBe(true);
  });

  it('filters by source', () => {
    expect(matchesStoreSourceFilter(cpampOfficial, 'all')).toBe(true);
    expect(matchesStoreSourceFilter(cpampOfficial, 'cpamp')).toBe(true);
    expect(matchesStoreSourceFilter(cpampCommunity, 'cpamp')).toBe(true);
    expect(matchesStoreSourceFilter(cpaOfficial, 'cpamp')).toBe(false);
    expect(matchesStoreSourceFilter(cpampOfficial, 'official')).toBe(false);
    expect(matchesStoreSourceFilter(cpaOfficial, 'official')).toBe(true);
    expect(matchesStoreSourceFilter(custom, 'official')).toBe(false);
    expect(matchesStoreSourceFilter(custom, 'custom')).toBe(true);
    expect(matchesStoreSourceFilter(cpampOfficial, 'custom')).toBe(false);
  });

  it('filters by adaptation tier', () => {
    expect(matchesStoreAdaptationFilter(cpampOfficial, 'all')).toBe(true);
    expect(matchesStoreAdaptationFilter(cpampOfficial, 'adapted')).toBe(true);
    expect(matchesStoreAdaptationFilter(cpampCommunity, 'adapted')).toBe(true);
    expect(matchesStoreAdaptationFilter(cpampOfficial, 'native')).toBe(true);
    expect(matchesStoreAdaptationFilter(cpampCommunity, 'native')).toBe(false);
    expect(matchesStoreAdaptationFilter(cpaOfficial, 'adapted')).toBe(false);
    expect(matchesStoreAdaptationFilter(cpaOfficial, 'native')).toBe(false);
  });

  it('matches search queries case-insensitively across metadata and tags', () => {
    expect(matchesStoreQuery(cpaOfficial, '')).toBe(true);
    expect(matchesStoreQuery(cpaOfficial, '  ')).toBe(true);
    expect(matchesStoreQuery(cpaOfficial, 'SEARCHABLE')).toBe(true);
    expect(matchesStoreQuery(cpaOfficial, 'router-for-me')).toBe(true);
    expect(matchesStoreQuery(cpaOfficial, 'no-match')).toBe(false);
  });

  it('combines all filters in filterStorePlugins', () => {
    const all = [cpampOfficial, cpampCommunity, cpaOfficial, custom];
    expect(filterStorePlugins(all).map((entry) => entry.id)).toEqual([
      'cpamp-official',
      'cpamp-community',
      'cpa-official',
      'custom',
    ]);
    expect(filterStorePlugins(all, { sourceFilter: 'cpamp' }).map((entry) => entry.id)).toEqual([
      'cpamp-official',
      'cpamp-community',
    ]);
    expect(filterStorePlugins(all, { adaptationFilter: 'native' }).map((entry) => entry.id)).toEqual([
      'cpamp-official',
    ]);
    expect(filterStorePlugins(all, { adaptationFilter: 'adapted' }).map((entry) => entry.id)).toEqual([
      'cpamp-official',
      'cpamp-community',
    ]);
    expect(
      filterStorePlugins(all, { sourceFilter: 'cpamp', adaptationFilter: 'native' }).map(
        (entry) => entry.id
      )
    ).toEqual(['cpamp-official']);
    expect(
      filterStorePlugins(all, { query: 'searchable', statusFilter: 'notInstalled' }).map(
        (entry) => entry.id
      )
    ).toEqual(['cpa-official']);
    expect(filterStorePlugins(all, { statusFilter: 'updates' }).map((entry) => entry.id)).toEqual([
      'cpamp-official',
    ]);
  });
});

describe('pluginStoreLogic adaptation capability chips', () => {
  it('keeps the compact native capability chip order and drops unknown identifiers', () => {
    expect(CPAMP_NATIVE_CAPABILITY_CHIPS).toEqual([
      'native-kit',
      'host-bridge-v1',
      'drawer-tabs',
      'oauth-grid',
    ]);
    const visible = CPAMP_NATIVE_CAPABILITY_CHIPS.filter((capability) =>
      [...nativeAdaptation.capabilities, 'unknown-capability'].includes(capability)
    );
    expect(visible).toEqual(['native-kit', 'host-bridge-v1', 'drawer-tabs', 'oauth-grid']);
  });
});

// Type-level guard: the shelf union stays in sync with the order tuple.
const shelfCheck: StoreShelf[] = [...STORE_SHELF_ORDER];
void shelfCheck;

const createInstalledPlugin = (patch: Partial<PluginListEntry> = {}): PluginListEntry => ({
  id: 'workbuddy',
  path: '/data/runtime/gateway/plugins/linux/amd64/workbuddy.so',
  configured: true,
  registered: true,
  enabled: true,
  effectiveEnabled: true,
  supportsOAuth: true,
  logo: '',
  configFields: [],
  menus: [],
  metadata: {
    name: 'workbuddy',
    version: '0.1.0',
    author: 'raven-van',
    githubRepository: '',
    logo: '',
    configFields: [],
  },
  ...patch,
});

describe('pluginStoreLogic install conflict resolution', () => {
  it('flags cross-author collision for assumed/manual local installs sharing the same id', () => {
    const storeEntry = createEntry({
      id: 'workbuddy',
      name: 'CodeBuddy Intl CPA',
      author: 'zidanefaqih',
      repository: 'https://github.com/zidanefaqih/codebuddy-intl-cpa',
      version: '0.10.0',
      installed: true,
      installedVersion: '0.1.0',
      installSourceStatus: 'assumed',
      updateAvailable: true,
    });
    const installedMap = buildInstalledPluginsMap([createInstalledPlugin()]);

    const conflict = resolveStoreEntryInstallConflict(storeEntry, installedMap);
    expect(conflict).toEqual({
      kind: 'different-plugin',
      installedAuthor: 'raven-van',
      installedName: 'workbuddy',
      installedRepository: '',
    });
    expect(isStoreEntryEffectiveInstalled(storeEntry, conflict)).toBe(false);
    expect(isStoreEntryEffectiveUpdate(storeEntry, conflict)).toBe(false);
    expect(
      filterStorePlugins([storeEntry], {
        statusFilter: 'installed',
        installedPluginsById: installedMap,
      })
    ).toHaveLength(0);
    expect(
      filterStorePlugins([storeEntry], {
        statusFilter: 'updates',
        installedPluginsById: installedMap,
      })
    ).toHaveLength(0);
    expect(
      filterStorePlugins([storeEntry], {
        statusFilter: 'notInstalled',
        installedPluginsById: installedMap,
      })
    ).toEqual([storeEntry]);
  });

  it('flags cross-repository collision when authors differ or local author is blank, but allows same-author repo transfers', () => {
    const storeEntry = createEntry({
      id: 'demo',
      author: 'bob',
      repository: 'https://github.com/bob/demo-store',
      installed: true,
      installSourceStatus: 'assumed',
    });
    const differentRepoNoAuthorMap = buildInstalledPluginsMap([
      createInstalledPlugin({
        id: 'demo',
        metadata: {
          name: 'Demo',
          version: '1.0.0',
          author: '',
          githubRepository: 'https://github.com/alice/demo-other',
          logo: '',
          configFields: [],
        },
      }),
    ]);
    expect(resolveStoreEntryInstallConflict(storeEntry, differentRepoNoAuthorMap)).toEqual({
      kind: 'different-plugin',
      installedAuthor: '',
      installedName: 'Demo',
      installedRepository: 'alice/demo-other',
    });

    const transferredRepoEntry = createEntry({
      id: 'jshandler',
      author: 'easyatm',
      repository: 'https://github.com/router-for-me/cpa-plugin-jshandler',
      installed: true,
      installSourceStatus: 'assumed',
    });
    const transferredLocalMap = buildInstalledPluginsMap([
      createInstalledPlugin({
        id: 'jshandler',
        metadata: {
          name: 'JS Handler',
          version: '1.0.0',
          author: 'easyatm',
          githubRepository: 'https://github.com/easyatm/cpa-plugin-jshandler',
          logo: '',
          configFields: [],
        },
      }),
    ]);
    expect(resolveStoreEntryInstallConflict(transferredRepoEntry, transferredLocalMap)).toBeNull();
  });

  it('matches when repository matches even if display author differs, and matches compact author/owner', () => {
    const repoMatchedEntry = createEntry({
      id: 'priority-auto-router',
      author: 'Amin',
      repository: 'https://github.com/Apparux/cpa-plugin-priority-auto-router',
      installed: true,
      installSourceStatus: 'assumed',
    });
    const repoMatchedMap = buildInstalledPluginsMap([
      createInstalledPlugin({
        id: 'priority-auto-router',
        metadata: {
          name: 'Priority Auto Router',
          version: '1.0.0',
          author: 'Apparux Team',
          githubRepository: 'apparux/cpa-plugin-priority-auto-router.git',
          logo: '',
          configFields: [],
        },
      }),
    ]);
    expect(resolveStoreEntryInstallConflict(repoMatchedEntry, repoMatchedMap)).toBeNull();

    const compactAuthorEntry = createEntry({
      id: 'gemini-cli',
      author: 'Luis Pater',
      repository: 'https://github.com/router-for-me/cpa-plugin-gemini-cli',
      installed: true,
      installSourceStatus: 'assumed',
    });
    const compactAuthorMap = buildInstalledPluginsMap([
      createInstalledPlugin({
        id: 'gemini-cli',
        metadata: {
          name: 'Gemini CLI',
          version: '1.0.0',
          author: 'luispater',
          githubRepository: '',
          logo: '',
          configFields: [],
        },
      }),
    ]);
    expect(resolveStoreEntryInstallConflict(compactAuthorEntry, compactAuthorMap)).toBeNull();
  });

  it('flags different-source conflicts from CPA provenance and trusts matched provenance', () => {
    const differentSourceEntry = createEntry({
      id: 'shared',
      sourceId: 'community',
      installed: true,
      installedSourceId: 'official',
      installSourceStatus: 'different',
    });
    expect(resolveStoreEntryInstallConflict(differentSourceEntry)).toEqual({
      kind: 'different-source',
      installedSourceId: 'official',
    });

    const matchedEntry = createEntry({
      id: 'workbuddy',
      author: 'zidanefaqih',
      repository: 'https://github.com/zidanefaqih/codebuddy-intl-cpa',
      installed: true,
      installedSourceId: 'official',
      installSourceStatus: 'matched',
    });
    const mismatchedLocalMap = buildInstalledPluginsMap([createInstalledPlugin()]);
    expect(resolveStoreEntryInstallConflict(matchedEntry, mismatchedLocalMap)).toBeNull();
  });

  it('does not flag conflict when local plugin metadata is unavailable', () => {
    const storeEntry = createEntry({
      id: 'workbuddy',
      author: 'zidanefaqih',
      installed: true,
      installSourceStatus: 'assumed',
    });
    const noMetaMap = buildInstalledPluginsMap([
      createInstalledPlugin({ registered: false, metadata: null }),
    ]);
    expect(resolveStoreEntryInstallConflict(storeEntry, noMetaMap)).toBeNull();
  });
});
