import { describe, expect, it } from 'vitest';
import type { PluginCPAMPAdaptation, PluginListEntry, PluginStoreEntry } from '@/types';
import { CPAMP_PLUGIN_STORE_SOURCE_URL } from './pluginResources';
import { classifyPluginStoreOrigin, isCpampRepository } from './pluginResources';
import {
  CPAMP_NATIVE_CAPABILITY_CHIPS,
  STORE_SHELF_ORDER,
  buildInstalledPluginsMap,
  buildPluginProvenanceMap,
  computeStorePluginStats,
  countStoreShelves,
  createLocalPluginDeleteSnapshot,
  createPluginOperationSnapshot,
  filterStorePlugins,
  getPluginConfirmTokenForEntry,
  getPluginRepositoryDisplayPath,
  getStoreEntryKey,
  getStorePluginShelf,
  groupStorePluginsByShelf,
  isPinnedPluginVersionTag,
  isStoreEntryEffectiveInstalled,
  isTerminalCpaInstallRejection,
  isStoreEntryEffectiveUpdate,
  matchesStoreAdaptationFilter,
  matchesStoreQuery,
  matchesStoreSourceFilter,
  matchesStoreStatusFilter,
  normalizePluginRepositoryIdentity,
  resolvePluginInstallProvenance,
  resolveStoreEntryInstallConflict,
  resolveStoreEntryProvenance,
  sortStorePluginsByShelf,
  validateLocalPluginDeleteSnapshot,
  validatePluginOperationSnapshot,
  validatePostDeleteReinstallTarget,
  type StoreShelf,
} from './pluginStoreLogic';

const createEntry = (patch: Partial<PluginStoreEntry> = {}): PluginStoreEntry => ({
  storeId: `${patch.sourceId ?? 'official'}/${patch.id ?? 'demo'}`,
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
    installedSourceId: 'cpamp',
    installSourceStatus: 'matched',
    enabled: true,
    updateAvailable: true,
  });
  const cpampCommunity = createEntry({
    id: 'cpamp-community',
    sourceId: 'cpamp',
    sourceUrl: CPAMP_PLUGIN_STORE_SOURCE_URL,
    repository: 'https://github.com/another/demo',
    cpampAdaptation: compatibleAdaptation,
    installed: true,
    installedSourceId: 'cpamp',
    installSourceStatus: 'matched',
    enabled: true,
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
    ).toEqual([]);
  });

  it('flags cross-repository collision even when authors match (regression #10)', () => {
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
      kind: 'repository-mismatch',
      installedRepository: 'alice/demo-other',
      entryRepository: 'bob/demo-store',
      subpathOnly: false,
    });

    const sameAuthorDifferentRepoEntry = createEntry({
      id: 'jshandler',
      author: 'easyatm',
      repository: 'https://github.com/router-for-me/cpa-plugin-jshandler',
      installed: true,
      installSourceStatus: 'assumed',
    });
    const sameAuthorDifferentRepoMap = buildInstalledPluginsMap([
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
    expect(
      resolveStoreEntryInstallConflict(sameAuthorDifferentRepoEntry, sameAuthorDifferentRepoMap)
    ).toEqual({
      kind: 'repository-mismatch',
      installedRepository: 'easyatm/cpa-plugin-jshandler',
      entryRepository: 'router-for-me/cpa-plugin-jshandler',
      subpathOnly: false,
    });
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

describe('G11-01 unified plugin provenance resolution and snapshot validation', () => {
  const createLocal = (patch: Partial<PluginListEntry> = {}): PluginListEntry => ({
    id: 'shared-plugin',
    path: '/plugins/shared-plugin.so',
    configured: true,
    registered: true,
    enabled: true,
    effectiveEnabled: true,
    supportsOAuth: false,
    logo: '',
    configFields: [],
    menus: [],
    metadata: {
      name: 'Shared Plugin',
      version: '1.0.0',
      author: 'author-a',
      githubRepository: 'https://github.com/author-a/shared-plugin',
      logo: '',
      configFields: [],
    },
    runtimeGeneration: 3,
    artifactSha256: 'abc123',
    ...patch,
  });

  const entryA = createEntry({
    storeId: 'source-a/shared-plugin',
    sourceId: 'source-a',
    sourceName: 'Source A',
    id: 'shared-plugin',
    name: 'Shared Plugin A',
    author: 'author-a',
    version: '1.2.0',
    repository: 'https://github.com/author-a/shared-plugin',
    installType: 'github-release',
    installed: true,
    installedVersion: '1.0.0',
    installedSourceId: 'source-a',
    installSourceStatus: 'matched',
    enabled: true,
    updateAvailable: true,
  });

  const entryB = createEntry({
    storeId: 'source-b/shared-plugin',
    sourceId: 'source-b',
    sourceName: 'Source B',
    id: 'shared-plugin',
    name: 'Shared Plugin B',
    author: 'author-b',
    version: '2.0.0',
    repository: 'https://github.com/author-b/shared-plugin',
    installType: 'github-release',
    installed: true,
    installedVersion: '1.0.0',
    installedSourceId: 'source-a',
    installSourceStatus: 'different',
    enabled: true,
    updateAvailable: true,
  });

  it('01/02/03: selects unique matched entry regardless of [A, B] vs [B, A] order and multiple installed entries', () => {
    const local = createLocal();
    const entryC = createEntry({
      ...entryB,
      storeId: 'source-c/shared-plugin',
      sourceId: 'source-c',
      sourceName: 'Source C',
    });

    const ab = resolvePluginInstallProvenance({
      pluginId: 'shared-plugin',
      installedPlugin: local,
      storeEntries: [entryA, entryB, entryC],
    });
    const ba = resolvePluginInstallProvenance({
      pluginId: 'shared-plugin',
      installedPlugin: local,
      storeEntries: [entryB, entryC, entryA],
    });

    for (const res of [ab, ba]) {
      expect(res.status).toBe('matched');
      expect(res.selectedEntry?.storeId).toBe('source-a/shared-plugin');
      expect(res.allowedActions).toEqual({
        install: false,
        update: true,
        reinstall: true,
        uninstall: true,
        manage: true,
      });
    }

    const cardB = resolveStoreEntryProvenance(entryB, [entryB, entryA], {
      installedPluginsById: buildInstalledPluginsMap([local]),
    });
    expect(cardB.status).toBe('conflict');
    expect(cardB.allowedActions).toEqual({
      install: false,
      update: false,
      reinstall: false,
      uninstall: false,
      manage: true,
    });
  });

  it('04: blocks ambiguous replacement when multiple sources report matched', () => {
    const secondMatched = createEntry({
      ...entryB,
      installSourceStatus: 'matched',
      installedSourceId: 'source-b',
    });
    const res = resolvePluginInstallProvenance({
      pluginId: 'shared-plugin',
      installedPlugin: createLocal(),
      storeEntries: [entryA, secondMatched],
    });
    expect(res.status).toBe('conflict');
    expect(res.selectedEntry).toBeNull();
    expect(res.reasons).toContain('multiple_matched_sources');
    expect(res.allowedActions.reinstall).toBe(false);
    expect(res.allowedActions.update).toBe(false);
    expect(res.allowedActions.uninstall).toBe(true);
  });

  it('05: never selects a different-source entry when only [B] remains', () => {
    const res = resolvePluginInstallProvenance({
      pluginId: 'shared-plugin',
      installedPlugin: createLocal(),
      storeEntries: [entryB],
    });
    expect(res.status).toBe('conflict');
    expect(res.selectedEntry).toBeNull();
    expect(res.allowedActions.reinstall).toBe(false);
    expect(res.allowedActions.update).toBe(false);
    expect(res.allowedActions.uninstall).toBe(true);
  });

  it('06/07: keeps unknown, assumed, manual local, and legacy CPA missing fields unverified while preserving management and uninstall', () => {
    const local = createLocal();
    const unknownOnly = createEntry({
      ...entryA,
      installedSourceId: '',
      installSourceStatus: 'unknown',
    });
    const assumedOnly = createEntry({
      ...entryA,
      installedSourceId: '',
      installSourceStatus: 'assumed',
    });
    const legacyOnly = createEntry({
      ...entryA,
      installedSourceId: undefined,
      installSourceStatus: undefined,
    });

    const unknownRes = resolvePluginInstallProvenance({
      pluginId: 'shared-plugin',
      installedPlugin: local,
      storeEntries: [unknownOnly],
    });
    expect(unknownRes.status).toBe('unknown');
    expect(unknownRes.selectedEntry).toBeNull();
    expect(unknownRes.allowedActions).toEqual({
      install: false,
      update: false,
      reinstall: false,
      uninstall: true,
      manage: true,
    });

    const assumedRes = resolvePluginInstallProvenance({
      pluginId: 'shared-plugin',
      installedPlugin: local,
      storeEntries: [assumedOnly],
    });
    expect(assumedRes.status).toBe('assumed');
    expect(assumedRes.selectedEntry).toBeNull();
    expect(assumedRes.assumedEntry?.storeId).toBe(assumedOnly.storeId);
    expect(assumedRes.allowedActions.manage).toBe(true);
    expect(assumedRes.allowedActions.uninstall).toBe(true);
    expect(assumedRes.allowedActions.reinstall).toBe(false);

    const legacyRes = resolvePluginInstallProvenance({
      pluginId: 'shared-plugin',
      installedPlugin: local,
      storeEntries: [legacyOnly],
    });
    expect(legacyRes.status).toBe('unknown');
    expect(legacyRes.reasons).toContain('legacy_cpa_missing_provenance');
    expect(legacyRes.allowedActions.manage).toBe(true);
    expect(legacyRes.allowedActions.uninstall).toBe(true);

    const manualRes = resolvePluginInstallProvenance({
      pluginId: 'shared-plugin',
      installedPlugin: local,
      storeEntries: [],
    });
    expect(manualRes.status).toBe('unknown');
    expect(manualRes.reasons).toContain('manual_local_install');
    expect(manualRes.allowedActions.manage).toBe(true);
    expect(manualRes.allowedActions.uninstall).toBe(true);

    // Must never downgrade unverified installed entries to fresh notInstalled.
    const unknownCard = resolveStoreEntryProvenance(unknownOnly, [unknownOnly], {
      installedPluginsById: buildInstalledPluginsMap([local]),
    });
    expect(unknownCard.status).toBe('unknown');
    expect(matchesStoreStatusFilter(unknownOnly, 'notInstalled', unknownCard)).toBe(false);
    expect(matchesStoreStatusFilter(unknownOnly, 'installed', unknownCard)).toBe(false);
    expect(matchesStoreStatusFilter(unknownOnly, 'all', unknownCard)).toBe(true);
  });

  it('08/09: handles original source unreachable without switching sources, while unrelated source outage never blocks matched target', () => {
    const local = createLocal();
    const origOutage = resolvePluginInstallProvenance({
      pluginId: 'shared-plugin',
      installedPlugin: local,
      storeEntries: [entryB],
      sourceErrors: [
        { sourceId: 'source-a', sourceName: 'Source A', sourceUrl: '', message: '502 Bad Gateway' },
      ],
    });
    expect(origOutage.selectedEntry).toBeNull();
    expect(origOutage.reasons).toContain('original_source_unreachable');
    expect(origOutage.allowedActions.reinstall).toBe(false);
    expect(origOutage.allowedActions.uninstall).toBe(true);

    const unrelatedOutage = resolvePluginInstallProvenance({
      pluginId: 'shared-plugin',
      installedPlugin: local,
      storeEntries: [entryA, entryB],
      sourceErrors: [
        { sourceId: 'source-z', sourceName: 'Source Z', sourceUrl: '', message: 'timeout' },
      ],
    });
    expect(unrelatedOutage.status).toBe('matched');
    expect(unrelatedOutage.selectedEntry?.storeId).toBe(entryA.storeId);
    expect(unrelatedOutage.allowedActions.update).toBe(true);
    expect(unrelatedOutage.allowedActions.reinstall).toBe(true);
  });

  it('11: preserves direct subproject paths and never collapses them or marks third-party subprojects as CPAMP official', () => {
    const subpathA =
      'https://github.com/xinghaix/CLIProxyAPI-Plugins-Store/tree/main/plugins/cpa-manager-plus';
    const subpathAVariant =
      'xinghaix/CLIProxyAPI-Plugins-Store/tree/main/plugins/cpa-manager-plus/';
    const subpathB =
      'https://github.com/xinghaix/CLIProxyAPI-Plugins-Store/tree/main/plugins/other-plugin';
    const repoRoot = 'https://github.com/xinghaix/CLIProxyAPI-Plugins-Store.git';

    expect(normalizePluginRepositoryIdentity(subpathA)).toBe(
      normalizePluginRepositoryIdentity(subpathAVariant)
    );
    expect(normalizePluginRepositoryIdentity(subpathA)).not.toBe(
      normalizePluginRepositoryIdentity(subpathB)
    );
    expect(normalizePluginRepositoryIdentity(subpathA)).not.toBe(
      normalizePluginRepositoryIdentity(repoRoot)
    );
    expect(
      normalizePluginRepositoryIdentity('https://www.github.com/Author-A/Shared-Plugin.git/')
    ).toBe(normalizePluginRepositoryIdentity('author-a/shared-plugin'));

    expect(getPluginRepositoryDisplayPath(subpathA)).toBe(
      'xinghaix/CLIProxyAPI-Plugins-Store/tree/main/plugins/cpa-manager-plus'
    );
    expect(isCpampRepository(subpathA)).toBe(false);

    const directEntry = createEntry({
      id: 'sub-plugin',
      sourceId: 'community-sub',
      repository: subpathB,
      installType: 'direct',
      installed: true,
      installedSourceId: 'community-sub',
      installSourceStatus: 'matched',
      enabled: true,
    });
    expect(classifyPluginStoreOrigin(directEntry)).toBe('third-party');
    expect(getPluginConfirmTokenForEntry(directEntry)).toBe(
      'xinghaix/CLIProxyAPI-Plugins-Store/tree/main/plugins/other-plugin'
    );

    const localSubA = createLocal({
      id: 'sub-plugin',
      metadata: {
        name: 'Sub Plugin',
        version: '1.0.0',
        author: 'xinghaix',
        githubRepository: subpathA,
        logo: '',
        configFields: [],
      },
    });
    const res = resolvePluginInstallProvenance({
      pluginId: 'sub-plugin',
      installedPlugin: localSubA,
      storeEntries: [directEntry],
    });
    expect(res.status).toBe('conflict');
    expect(res.reasons).toContain('subpath_mismatch');
    expect(res.selectedEntry).toBeNull();
  });

  it('12: blocks contradictory provenance fields before any write', () => {
    const contradictory = createEntry({
      ...entryA,
      sourceId: 'source-a',
      installedSourceId: 'source-b',
      installSourceStatus: 'matched',
    });
    const res = resolvePluginInstallProvenance({
      pluginId: 'shared-plugin',
      installedPlugin: createLocal(),
      storeEntries: [contradictory],
    });
    expect(res.status).toBe('conflict');
    expect(res.reasons).toContain('source_fields_contradictory');
    expect(res.selectedEntry).toBeNull();
  });

  it('21: blocks update and reinstall for disabled matched plugins without silent enablement', () => {
    const disabledLocal = createLocal({ enabled: false, effectiveEnabled: false });
    const res = resolvePluginInstallProvenance({
      pluginId: 'shared-plugin',
      installedPlugin: disabledLocal,
      storeEntries: [{ ...entryA, enabled: false }],
    });
    expect(res.status).toBe('matched');
    expect(res.allowedActions.update).toBe(false);
    expect(res.allowedActions.reinstall).toBe(false);
    expect(res.allowedActions.uninstall).toBe(true);
    expect(res.allowedActions.manage).toBe(true);
    expect(res.actionBlockReasons.update).toBe('disabled_cannot_preserve_state');
    expect(res.actionBlockReasons.reinstall).toBe('disabled_cannot_preserve_state');
  });

  it('23: keeps store stats aligned with status filters across matched, conflict, unverified, and fresh entries', () => {
    const freshEntry = createEntry({
      storeId: 'source-a/fresh-plugin',
      sourceId: 'source-a',
      id: 'fresh-plugin',
      installed: false,
    });
    const unknownEntry = createEntry({
      storeId: 'source-a/unknown-plugin',
      sourceId: 'source-a',
      id: 'unknown-plugin',
      installed: true,
      installSourceStatus: 'unknown',
    });
    const entries = [entryA, entryB, freshEntry, unknownEntry];
    const provenanceMap = buildPluginProvenanceMap(entries, {
      installedPluginsById: buildInstalledPluginsMap([createLocal()]),
    });
    const stats = computeStorePluginStats(entries, provenanceMap);

    expect(stats).toEqual({
      total: 4,
      installed: 1,
      notInstalled: 1,
      updates: 1,
    });
    expect(
      filterStorePlugins(entries, { statusFilter: 'installed', provenanceByEntryKey: provenanceMap })
        .map(getStoreEntryKey)
    ).toEqual([entryA.storeId]);
    expect(
      filterStorePlugins(entries, {
        statusFilter: 'notInstalled',
        provenanceByEntryKey: provenanceMap,
      }).map(getStoreEntryKey)
    ).toEqual([freshEntry.storeId]);
    expect(
      filterStorePlugins(entries, { statusFilter: 'updates', provenanceByEntryKey: provenanceMap })
        .map(getStoreEntryKey)
    ).toEqual([entryA.storeId]);
  });

  it('16/17/20: invalidates operation snapshots on scope, provenance, repository, version, disabled, or post-delete leftover drift', () => {
    const local = createLocal();
    const snapshot = createPluginOperationSnapshot({
      action: 'reinstall',
      scopeKey: 'scope-1',
      entry: entryA,
      installedPlugin: local,
      targetVersion: '1.2.0',
      pinTargetVersion: true,
      provenanceStatus: 'matched',
    });

    const baseStore = {
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      sources: [],
      sourceErrors: [],
      plugins: [entryA, entryB],
    };
    const basePlugins = {
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      plugins: [local],
    };

    expect(validatePluginOperationSnapshot(snapshot, basePlugins, baseStore, 'scope-1').valid).toBe(
      true
    );
    expect(validatePluginOperationSnapshot(snapshot, basePlugins, baseStore, 'scope-2')).toEqual({
      valid: false,
      reason: 'scope_changed',
    });
    expect(
      validatePluginOperationSnapshot(
        snapshot,
        basePlugins,
        { ...baseStore, plugins: [{ ...entryA, installSourceStatus: 'different' }, entryB] },
        'scope-1'
      )
    ).toEqual({ valid: false, reason: 'provenance_changed' });
    expect(
      validatePluginOperationSnapshot(
        snapshot,
        basePlugins,
        { ...baseStore, plugins: [{ ...entryA, version: '1.3.0' }, entryB] },
        'scope-1'
      )
    ).toEqual({ valid: false, reason: 'target_version_changed' });
    expect(
      validatePluginOperationSnapshot(
        snapshot,
        { ...basePlugins, plugins: [{ ...local, enabled: false }] },
        baseStore,
        'scope-1'
      )
    ).toEqual({ valid: false, reason: 'disabled_cannot_preserve_state' });

    expect(
      validatePostDeleteReinstallTarget(
        snapshot,
        basePlugins,
        {
          ...baseStore,
          plugins: [{ ...entryA, installed: false, configured: false, registered: false }],
        },
        'scope-1'
      )
    ).toEqual({ valid: false, reason: 'delete_incomplete' });

    expect(
      validatePostDeleteReinstallTarget(
        snapshot,
        { ...basePlugins, plugins: [] },
        {
          ...baseStore,
          plugins: [
            { ...entryA, installed: false, configured: false, registered: false, enabled: false, effectiveEnabled: false, installedVersion: '', installedSourceId: '', installSourceStatus: '' },
            { ...entryB, installed: false, configured: false, registered: false, enabled: false, effectiveEnabled: false, installedVersion: '', installedSourceId: '', installSourceStatus: '' },
          ],
        },
        'scope-1'
      ).valid
    ).toBe(true);

    expect(
      validatePostDeleteReinstallTarget(
        snapshot,
        { ...basePlugins, plugins: [] },
        {
          ...baseStore,
          plugins: [{ ...entryB, installed: false, configured: false, registered: false, enabled: false, effectiveEnabled: false, installedVersion: '', installedSourceId: '', installSourceStatus: '' }],
        },
        'scope-1'
      )
    ).toEqual({ valid: false, reason: 'target_missing' });
  });

  it('hardens pinned tag, trust/auth/url drift, local slot drift, multi-assumed, and unrelated source attribution', () => {
    // Bare 'v'/'V' collapses to empty in CPA plugin_store.go -> must not be accepted as pinned.
    expect(isPinnedPluginVersionTag('')).toBe(false);
    expect(isPinnedPluginVersionTag('v')).toBe(false);
    expect(isPinnedPluginVersionTag('V')).toBe(false);
    expect(isPinnedPluginVersionTag('v1.2.0')).toBe(true);

    // Direct subproject paths are case-sensitive.
    expect(
      normalizePluginRepositoryIdentity(
        'https://github.com/xinghaix/CLIProxyAPI-Plugins-Store/tree/main/plugins/CPA-Manager-Plus'
      )
    ).not.toBe(
      normalizePluginRepositoryIdentity(
        'https://github.com/xinghaix/CLIProxyAPI-Plugins-Store/tree/main/plugins/cpa-manager-plus'
      )
    );

    const local = createLocal();
    const officialEntry = createEntry({
      ...entryA,
      sourceId: 'official',
      sourceName: 'official',
      sourceUrl: '',
      repository: 'https://github.com/router-for-me/shared-plugin',
      installedSourceId: 'official',
      installSourceStatus: 'matched',
      enabled: true,
    });
    const officialLocal = createLocal({
      metadata: {
        ...local.metadata!,
        githubRepository: 'https://github.com/router-for-me/shared-plugin',
      },
    });
    const officialSnapshot = createPluginOperationSnapshot({
      action: 'reinstall',
      scopeKey: 'scope-1',
      entry: officialEntry,
      installedPlugin: officialLocal,
      targetVersion: '1.2.0',
      pinTargetVersion: true,
      provenanceStatus: 'matched',
    });

    // Official URL gaining trailing slash downgrades Web trust classification -> must fail closed.
    expect(
      validatePluginOperationSnapshot(
        officialSnapshot,
        { pluginsEnabled: true, pluginsDir: 'plugins', plugins: [officialLocal] },
        {
          pluginsEnabled: true,
          pluginsDir: 'plugins',
          sources: [],
          sourceErrors: [],
          plugins: [
            { ...officialEntry, repository: 'https://github.com/router-for-me/shared-plugin/' },
          ],
        },
        'scope-1'
      )
    ).toEqual({ valid: false, reason: 'trust_changed' });

    // Unconfigured auth drift blocks update/reinstall before DELETE.
    expect(
      validatePluginOperationSnapshot(
        officialSnapshot,
        { pluginsEnabled: true, pluginsDir: 'plugins', plugins: [officialLocal] },
        {
          pluginsEnabled: true,
          pluginsDir: 'plugins',
          sources: [],
          sourceErrors: [],
          plugins: [{ ...officialEntry, authRequired: true, authConfigured: false }],
        },
        'scope-1'
      )
    ).toEqual({ valid: false, reason: 'auth_required_unconfigured' });

    // Unparseable URL changing to a different unparseable URL must fail repository_changed.
    const unparseableEntry = createEntry({
      ...entryA,
      repository: 'https://git.example.com:8443/org/repo-a',
    });
    const unparseableSnapshot = createPluginOperationSnapshot({
      action: 'update',
      scopeKey: 'scope-1',
      entry: unparseableEntry,
      installedPlugin: local,
      targetVersion: '1.2.0',
      pinTargetVersion: true,
      provenanceStatus: 'matched',
    });
    expect(
      validatePluginOperationSnapshot(
        unparseableSnapshot,
        { pluginsEnabled: true, pluginsDir: 'plugins', plugins: [local] },
        {
          pluginsEnabled: true,
          pluginsDir: 'plugins',
          sources: [],
          sourceErrors: [],
          plugins: [{ ...unparseableEntry, repository: 'https://git.example.com:8443/org/repo-b' }],
        },
        'scope-1'
      )
    ).toEqual({ valid: false, reason: 'repository_changed' });

    // Store-card delete must detect disabled plugin changing v1 -> v2 even without runtimeGeneration.
    const disabledV1 = createLocal({
      enabled: false,
      effectiveEnabled: false,
      runtimeGeneration: undefined,
      artifactSha256: undefined,
    });
    const deleteSnap = createPluginOperationSnapshot({
      action: 'delete',
      scopeKey: 'scope-1',
      entry: { ...entryA, enabled: false, installedVersion: '1.0.0' },
      installedPlugin: disabledV1,
      targetVersion: '',
      pinTargetVersion: false,
      provenanceStatus: 'matched',
    });
    const disabledV2 = {
      ...disabledV1,
      metadata: { ...disabledV1.metadata!, version: '2.0.0' },
    };
    expect(
      validatePluginOperationSnapshot(
        deleteSnap,
        { pluginsEnabled: true, pluginsDir: 'plugins', plugins: [disabledV2] },
        {
          pluginsEnabled: true,
          pluginsDir: 'plugins',
          sources: [],
          sourceErrors: [],
          plugins: [{ ...entryA, enabled: false, installedVersion: '2.0.0' }],
        },
        'scope-1'
      )
    ).toEqual({ valid: false, reason: 'install_state_changed' });

    // Standalone local delete snapshot rejects drifted local version AND config-only -> populated file path.
    const localDeleteSnap = createLocalPluginDeleteSnapshot('scope-1', disabledV1);
    expect(
      validateLocalPluginDeleteSnapshot(
        localDeleteSnap,
        { pluginsEnabled: true, pluginsDir: 'plugins', plugins: [disabledV2] },
        'scope-1'
      )
    ).toEqual({ valid: false, reason: 'install_state_changed' });

    const configOnlyLocal = createLocal({
      path: '',
      registered: false,
      metadata: undefined,
      runtimeGeneration: undefined,
      artifactSha256: undefined,
    });
    const configOnlyDeleteSnap = createLocalPluginDeleteSnapshot('scope-1', configOnlyLocal);
    expect(
      validateLocalPluginDeleteSnapshot(
        configOnlyDeleteSnap,
        {
          pluginsEnabled: true,
          pluginsDir: 'plugins',
          plugins: [{ ...configOnlyLocal, path: '/plugins/newly-appeared.so' }],
        },
        'scope-1'
      )
    ).toEqual({ valid: false, reason: 'install_state_changed' });

    const configOnlyStoreSnap = createPluginOperationSnapshot({
      action: 'delete',
      scopeKey: 'scope-1',
      entry: { ...entryA, path: '', installedVersion: '' },
      installedPlugin: configOnlyLocal,
      targetVersion: '',
      pinTargetVersion: false,
      provenanceStatus: 'matched',
    });
    expect(
      validatePluginOperationSnapshot(
        configOnlyStoreSnap,
        {
          pluginsEnabled: true,
          pluginsDir: 'plugins',
          plugins: [{ ...configOnlyLocal, path: '/plugins/newly-appeared.so' }],
        },
        {
          pluginsEnabled: true,
          pluginsDir: 'plugins',
          sources: [],
          sourceErrors: [],
          plugins: [{ ...entryA, path: '/plugins/newly-appeared.so', installedVersion: '' }],
        },
        'scope-1'
      )
    ).toEqual({ valid: false, reason: 'install_state_changed' });

    // Contradictory enabled reads (local enabled=true, store enabled=false) reject writes.
    const contradicted = resolvePluginInstallProvenance({
      pluginId: 'shared-plugin',
      installedPlugin: local,
      storeEntries: [{ ...entryA, enabled: false }],
    });
    expect(contradicted.allowedActions.update).toBe(false);
    expect(contradicted.allowedActions.reinstall).toBe(false);

    // Manual local install with unrelated sourceErrors must NOT blame the unrelated source.
    const manualWithOutage = resolvePluginInstallProvenance({
      pluginId: 'manual-only',
      installedPlugin: createLocal({ id: 'manual-only' }),
      storeEntries: [],
      sourceErrors: [
        { sourceId: 'other-src', sourceName: 'Other', sourceUrl: '', message: 'timeout' },
      ],
    });
    expect(manualWithOutage.reasons).toEqual(['manual_local_install']);
    expect(manualWithOutage.originalSourceError).toBeNull();

    // Multiple assumed candidates stay unknown with assumed_source_only (not manual_local_install).
    const multiAssumed = resolvePluginInstallProvenance({
      pluginId: 'shared-plugin',
      installedPlugin: local,
      storeEntries: [
        { ...entryA, installedSourceId: '', installSourceStatus: 'assumed' },
        { ...entryB, installedSourceId: '', installSourceStatus: 'assumed' },
      ],
    });
    expect(multiAssumed.status).toBe('unknown');
    expect(multiAssumed.reasons).toEqual(['assumed_source_only']);

    // Disabled matched entry does not count toward actionable Updates filter/stats.
    const disabledMap = buildPluginProvenanceMap([{ ...entryA, enabled: false }], {
      installedPluginsById: buildInstalledPluginsMap([disabledV1]),
    });
    expect(computeStorePluginStats([{ ...entryA, enabled: false }], disabledMap).updates).toBe(0);

    // Terminal CPA rejection classification vs gateway 502/504, post-write 500s, and timeouts.
    expect(
      isTerminalCpaInstallRejection(
        Object.assign(new Error('install failed'), {
          status: 502,
          data: { error: 'plugin_install_failed', message: 'asset missing' },
        })
      )
    ).toBe(false);
    expect(
      isTerminalCpaInstallRejection(
        Object.assign(new Error('not found'), {
          status: 404,
          data: { error: 'plugin_not_found' },
        })
      )
    ).toBe(true);
    expect(
      isTerminalCpaInstallRejection(
        Object.assign(new Error('rate limited'), {
          status: 429,
          details: { error: 'plugin_store_rate_limited' },
        })
      )
    ).toBe(true);
    expect(isTerminalCpaInstallRejection(new Error('network timeout'))).toBe(false);
    expect(
      isTerminalCpaInstallRejection(Object.assign(new Error('bad gateway'), { status: 502 }))
    ).toBe(false);
    expect(
      isTerminalCpaInstallRejection(
        Object.assign(new Error('upstream failed'), {
          status: 502,
          data: { error: 'upstream management request failed' },
        })
      )
    ).toBe(false);
    expect(
      isTerminalCpaInstallRejection(Object.assign(new Error('gateway timeout'), { status: 504 }))
    ).toBe(false);
    expect(
      isTerminalCpaInstallRejection(
        Object.assign(new Error('save failed'), {
          status: 500,
          data: { error: 'config_save_failed', path: '/plugins/demo.so' },
        })
      )
    ).toBe(false);
    expect(
      isTerminalCpaInstallRejection(
        Object.assign(new Error('manifest failed'), {
          status: 500,
          data: { error: 'plugin_manifest_failed', path: '/plugins/demo.so' },
        })
      )
    ).toBe(false);
    expect(
      isTerminalCpaInstallRejection(
        Object.assign(new Error('inherited key'), {
          status: 500,
          data: { error: 'constructor' },
        })
      )
    ).toBe(false);
  });
});
