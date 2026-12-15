import { execFileSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { generateReleaseInfo } from '../bin/release/generate-release-info.mjs';
import { afterEach, describe, expect, it } from 'vitest';
import {
  assertNoPublishedV2StableRelease,
  assertNoV2GaEvidence,
  buildExpectedReleaseAssets,
  evaluateV2GaFence,
  expectedReleaseAssetNames,
  findPublishedV2StableRelease,
  isV2StableTag,
  validateLatestReleasePayload,
  verifyDraftRelease,
  verifyPublishedRelease,
  verifyPublishedReleaseMetadata,
} from '../bin/release/verify-published-release.mjs';
const tag = 'v1.2.3-beta.1';
const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const temporaryDirectories = [];

const makeReleaseFixture = (fixtureTag = tag) => {
  const directory = mkdtempSync(path.join(tmpdir(), 'cpamp-published-release-'));
  temporaryDirectories.push(directory);
  const nativeDirectory = path.join(directory, 'native');
  mkdirSync(nativeDirectory);

  for (const assetName of expectedReleaseAssetNames(fixtureTag)) {
    const assetPath = ['management.html', 'release-info.json'].includes(assetName)
      ? path.join(directory, assetName)
      : path.join(nativeDirectory, assetName);
    const info =
      assetName === 'release-info.json'
        ? generateReleaseInfo(
            fixtureTag,
            'a'.repeat(40),
            '<!-- cpamp-update\n' +
              JSON.stringify({
                summary: { zh: '更新', en: 'Update' },
                update: {
                  breaking: false,
                  migration_required: false,
                  minimum_direct_upgrade_version: null,
                  upgrade_guide_url:
                    'https://github.com/seakee/CPA-Manager-Plus/releases/tag/' + fixtureTag,
                },
                compatibility: { minimum_cpa_version: null },
              }) +
              '\n-->'
          )
        : null;
    writeFileSync(assetPath, info ? JSON.stringify(info) : `${assetName}\n`);
  }
  return directory;
};

const publishedAsset = ({ name, size, digest }) => ({
  name,
  size,
  digest,
  state: 'uploaded',
});

const makePublishedRelease = ({ assets, overrides = {} }) => ({
  tag_name: tag,
  draft: false,
  prerelease: true,
  immutable: true,
  published_at: '2026-08-12T00:00:00Z',
  body: '# Release\n',
  assets: assets.map(publishedAsset),
  ...overrides,
});

const makeDraftRelease = ({ assets, overrides = {} }) => ({
  tag_name: tag,
  draft: true,
  prerelease: true,
  immutable: false,
  published_at: null,
  body: '# Release\n',
  assets: assets.map(publishedAsset),
  ...overrides,
});

afterEach(() => {
  for (const directory of temporaryDirectories.splice(0)) {
    rmSync(directory, { recursive: true, force: true });
  }
});

describe('published release verification', () => {
  it('builds the complete deterministic asset manifest and accepts an exact Release', () => {
    const assets = buildExpectedReleaseAssets(makeReleaseFixture(), tag);
    expect(assets.map((asset) => asset.name)).toEqual(expectedReleaseAssetNames(tag));

    expect(
      verifyPublishedRelease({
        release: makePublishedRelease({ assets }),
        tag,
        prerelease: true,
        body: '# Release\n',
        assets,
      })
    ).toEqual({
      expectedAssets: 9,
      publishedAssets: 9,
      missingAssets: [],
      complete: true,
      immutable: true,
    });
  });

  it('accepts a complete draft Release before final publication', () => {
    const assets = buildExpectedReleaseAssets(makeReleaseFixture(), tag);

    expect(
      verifyDraftRelease({
        release: makeDraftRelease({ assets }),
        tag,
        prerelease: true,
        body: '# Release\n',
        assets,
      })
    ).toEqual({
      expectedAssets: 9,
      publishedAssets: 9,
      missingAssets: [],
      complete: true,
      immutable: false,
    });
  });

  it('allows a draft with matching missing assets to be completed', () => {
    const assets = buildExpectedReleaseAssets(makeReleaseFixture(), tag);
    const release = makeDraftRelease({ assets: assets.slice(1) });

    expect(() =>
      verifyDraftRelease({
        release,
        tag,
        prerelease: true,
        body: '# Release\n',
        assets,
      })
    ).toThrow('asset count mismatch');

    expect(
      verifyDraftRelease({
        release,
        tag,
        prerelease: true,
        body: '# Release\n',
        assets,
        allowMissingAssets: true,
      })
    ).toMatchObject({
      expectedAssets: 9,
      publishedAssets: 8,
      missingAssets: [{ name: assets[0].name, filePath: assets[0].filePath }],
      complete: false,
      immutable: false,
    });
  });

  it('allows only a matching missing-asset subset during an approved rerun', () => {
    const assets = buildExpectedReleaseAssets(makeReleaseFixture(), tag);
    const release = makePublishedRelease({
      assets: assets.slice(1),
      overrides: { immutable: false },
    });

    expect(() =>
      verifyPublishedRelease({
        release,
        tag,
        prerelease: true,
        body: '# Release',
        assets,
      })
    ).toThrow('asset count mismatch');

    expect(
      verifyPublishedRelease({
        release,
        tag,
        prerelease: true,
        body: '# Release',
        assets,
        allowMissingAssets: true,
      })
    ).toMatchObject({
      expectedAssets: 9,
      publishedAssets: 8,
      missingAssets: [{ name: assets[0].name, filePath: assets[0].filePath }],
      complete: false,
    });

    expect(() =>
      verifyPublishedRelease({
        release: makePublishedRelease({ assets: assets.slice(1) }),
        tag,
        prerelease: true,
        body: '# Release',
        assets,
        allowMissingAssets: true,
      })
    ).toThrow('is immutable and cannot resume');
  });

  it('rejects unexpected, digest-mismatched, or size-mismatched existing assets', () => {
    const assets = buildExpectedReleaseAssets(makeReleaseFixture(), tag);
    const assertRejected = (release, message) =>
      expect(() =>
        verifyPublishedRelease({
          release,
          tag,
          prerelease: true,
          body: '# Release',
          assets,
          allowMissingAssets: true,
        })
      ).toThrow(message);

    assertRejected(
      makePublishedRelease({
        assets: [...assets.slice(1), { ...assets[0], name: 'unexpected.tar.gz' }],
      }),
      'unexpected asset'
    );
    assertRejected(
      makePublishedRelease({
        assets: assets.map((asset, index) =>
          index === 0 ? { ...asset, digest: `sha256:${'0'.repeat(64)}` } : asset
        ),
      }),
      'digest mismatch'
    );
    assertRejected(
      makePublishedRelease({
        assets: assets.map((asset, index) =>
          index === 0 ? { ...asset, size: asset.size + 1 } : asset
        ),
      }),
      'size mismatch'
    );
  });

  it('rejects body and published-state drift', () => {
    const assets = buildExpectedReleaseAssets(makeReleaseFixture(), tag);
    const assertRejected = (release, message) =>
      expect(() =>
        verifyPublishedRelease({
          release,
          tag,
          prerelease: true,
          body: '# Release',
          assets,
        })
      ).toThrow(message);

    assertRejected(
      makePublishedRelease({ assets, overrides: { body: '# Other' } }),
      'body differs'
    );
    assertRejected(makePublishedRelease({ assets, overrides: { draft: true } }), 'draft mismatch');
    assertRejected(
      makePublishedRelease({ assets, overrides: { prerelease: false } }),
      'prerelease mismatch'
    );
    assertRejected(
      makePublishedRelease({ assets, overrides: { published_at: null } }),
      'is not published'
    );

    expect(() =>
      verifyDraftRelease({
        release: makeDraftRelease({ assets, overrides: { published_at: '2026-08-12T00:00:00Z' } }),
        tag,
        prerelease: true,
        body: '# Release',
        assets,
      })
    ).toThrow('draft has an unexpected published_at value');
  });

  it('requires a complete healthy asset set for Telegram recovery', () => {
    const assets = buildExpectedReleaseAssets(makeReleaseFixture(), tag);
    expect(
      verifyPublishedReleaseMetadata({
        release: makePublishedRelease({ assets }),
        tag,
        prerelease: true,
        body: '# Release',
      })
    ).toMatchObject({ complete: true, expectedAssets: 9, publishedAssets: 9 });

    expect(() =>
      verifyPublishedReleaseMetadata({
        release: makePublishedRelease({ assets: assets.slice(1) }),
        tag,
        prerelease: true,
        body: '# Release',
      })
    ).toThrow('asset count mismatch');

    const invalidAssets = assets.map(publishedAsset);
    invalidAssets[0] = { ...invalidAssets[0], state: 'new' };
    expect(() =>
      verifyPublishedReleaseMetadata({
        release: makePublishedRelease({ assets, overrides: { assets: invalidAssets } }),
        tag,
        prerelease: true,
        body: '# Release',
      })
    ).toThrow('is not uploaded');
  });

  it('verifies canonical v1.14.z maintenance releases without expecting GitHub Latest', () => {
    const maintTag = 'v1.14.13';
    const fixtureDir = makeReleaseFixture(maintTag);
    const assets = buildExpectedReleaseAssets(fixtureDir, maintTag);
    const maintPublished = makePublishedRelease({
      assets,
      overrides: { id: 11413, tag_name: maintTag, prerelease: false },
    });
    const maintDraft = makeDraftRelease({
      assets,
      overrides: { id: 11413, tag_name: maintTag, prerelease: false },
    });
    const v2Latest = { id: 20000, tag_name: 'v2.0.0' };

    expect(
      verifyPublishedRelease({
        release: maintPublished,
        tag: maintTag,
        prerelease: false,
        body: '# Release\n',
        assets,
        maintenance: true,
        latestRelease: v2Latest,
        expectedLatestState: 'present',
        expectedLatestTag: v2Latest.tag_name,
        expectedLatestId: v2Latest.id,
      })
    ).toMatchObject({ complete: true, expectedAssets: 9, publishedAssets: 9 });

    expect(
      verifyDraftRelease({
        release: maintDraft,
        tag: maintTag,
        prerelease: false,
        body: '# Release\n',
        assets,
        maintenance: true,
      })
    ).toMatchObject({ complete: true, expectedAssets: 9, publishedAssets: 9 });

    expect(
      verifyPublishedReleaseMetadata({
        release: maintPublished,
        tag: maintTag,
        prerelease: false,
        body: '# Release\n',
        maintenance: true,
        latestRelease: v2Latest,
        expectedLatestState: 'present',
        expectedLatestTag: v2Latest.tag_name,
        expectedLatestId: v2Latest.id,
      })
    ).toMatchObject({ complete: true, expectedAssets: 9, publishedAssets: 9 });

    expect(() =>
      verifyPublishedRelease({
        release: { ...maintPublished, make_latest: 'true' },
        tag: maintTag,
        prerelease: false,
        body: '# Release\n',
        assets,
        maintenance: true,
      })
    ).toThrow('must not be marked as GitHub Latest');

    expect(() =>
      verifyPublishedReleaseMetadata({
        release: maintPublished,
        tag: maintTag,
        prerelease: false,
        body: '# Release\n',
        maintenance: true,
        latestRelease: { id: 11413, tag_name: maintTag },
        expectedLatestState: 'present',
        expectedLatestTag: v2Latest.tag_name,
        expectedLatestId: v2Latest.id,
      })
    ).toThrow('must not become GitHub Latest');

    for (const [badTag, isPrerelease, expectedError] of [
      ['v1.15.0', false, 'canonical stable v1.14.z tag'],
      ['v2.0.0', false, 'canonical stable v1.14.z tag'],
      ['v1.14.13-rc.1', true, 'canonical stable v1.14.z tag'],
      [maintTag, true, 'cannot be a prerelease'],
    ]) {
      expect(() =>
        verifyPublishedReleaseMetadata({
          release: { ...maintPublished, tag_name: badTag, prerelease: isPrerelease },
          tag: badTag,
          prerelease: isPrerelease,
          body: '# Release\n',
          maintenance: true,
        })
      ).toThrow(expectedError);
    }

    const cliTempDir = mkdtempSync(path.join(tmpdir(), 'cpamp-verify-cli-'));
    temporaryDirectories.push(cliTempDir);
    const bodyPath = path.join(cliTempDir, 'body.md');
    const releaseJsonPath = path.join(cliTempDir, 'release.json');
    const latestJsonPath = path.join(cliTempDir, 'latest.json');
    writeFileSync(bodyPath, '# Release\n');
    writeFileSync(releaseJsonPath, JSON.stringify(maintPublished));
    writeFileSync(latestJsonPath, JSON.stringify(v2Latest));

    const cliOutput = execFileSync(
      'node',
      [
        path.join(repoRoot, 'bin/release/verify-published-release.mjs'),
        '--tag',
        maintTag,
        '--assets-dir',
        fixtureDir,
        '--body-path',
        bodyPath,
        '--release-json',
        releaseJsonPath,
        '--latest-release-json',
        latestJsonPath,
        '--expected-latest-state',
        'present',
        '--expected-latest-tag',
        v2Latest.tag_name,
        '--expected-latest-id',
        String(v2Latest.id),
        '--prerelease',
        'false',
        '--maintenance',
        '--allow-missing-assets',
        'false',
      ],
      { encoding: 'utf8' }
    );
    expect(cliOutput).toContain('v1.14.13 has 9/9 checked assets');
    writeFileSync(releaseJsonPath, JSON.stringify({ ...maintPublished, make_latest: 'true' }));
    expect(() =>
      execFileSync(
        'node',
        [
          path.join(repoRoot, 'bin/release/verify-published-release.mjs'),
          '--mode',
          'metadata',
          '--tag',
          maintTag,
          '--body-path',
          bodyPath,
          '--release-json',
          releaseJsonPath,
          '--prerelease',
          'false',
          '--maintenance',
          'true',
        ],
        { encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] }
      )
    ).toThrow();
  });

  // This matrix starts 22 Node processes; allow for startup cost on shared CI workers.
  it('fails closed when published maintenance latest-release state is missing or malformed', () => {
    const maintTag = 'v1.14.13';
    const fixtureDir = makeReleaseFixture(maintTag);
    const assets = buildExpectedReleaseAssets(fixtureDir, maintTag);
    const maintPublished = makePublishedRelease({
      assets,
      overrides: { id: 11413, tag_name: maintTag, prerelease: false },
    });
    const maintDraft = makeDraftRelease({
      assets,
      overrides: { id: 11413, tag_name: maintTag, prerelease: false },
    });
    const v2Latest = { id: 20000, tag_name: 'v2.0.0' };

    for (const omittedLatest of [null, undefined, v2Latest]) {
      expect(() =>
        verifyPublishedRelease({
          release: maintPublished,
          tag: maintTag,
          prerelease: false,
          body: '# Release\n',
          assets,
          maintenance: true,
          latestRelease: omittedLatest,
        })
      ).toThrow(
        'Published maintenance release verification requires --expected-latest-state (present or absent)'
      );

      expect(() =>
        verifyPublishedReleaseMetadata({
          release: maintPublished,
          tag: maintTag,
          prerelease: false,
          body: '# Release\n',
          maintenance: true,
          latestRelease: omittedLatest,
        })
      ).toThrow(
        'Published maintenance release verification requires --expected-latest-state (present or absent)'
      );
    }

    for (const omittedLatest of [null, undefined]) {
      expect(
        verifyPublishedRelease({
          release: maintPublished,
          tag: maintTag,
          prerelease: false,
          body: '# Release\n',
          assets,
          maintenance: true,
          latestRelease: omittedLatest,
          allowNoLatestRelease: true,
        })
      ).toMatchObject({ complete: true, expectedAssets: 9, publishedAssets: 9 });

      expect(
        verifyPublishedReleaseMetadata({
          release: maintPublished,
          tag: maintTag,
          prerelease: false,
          body: '# Release\n',
          maintenance: true,
          latestRelease: omittedLatest,
          allowNoLatestRelease: true,
        })
      ).toMatchObject({ complete: true, expectedAssets: 9, publishedAssets: 9 });
    }

    expect(
      verifyDraftRelease({
        release: maintDraft,
        tag: maintTag,
        prerelease: false,
        body: '# Release\n',
        assets,
        maintenance: true,
        latestRelease: null,
        allowNoLatestRelease: false,
      })
    ).toMatchObject({ complete: true, expectedAssets: 9, publishedAssets: 9 });

    expect(
      verifyPublishedRelease({
        release: makePublishedRelease({
          assets,
          overrides: { tag_name: maintTag, prerelease: false },
        }),
        tag: maintTag,
        prerelease: false,
        body: '# Release\n',
        assets,
        maintenance: true,
        latestRelease: v2Latest,
        expectedLatestState: 'present',
        expectedLatestTag: v2Latest.tag_name,
        expectedLatestId: v2Latest.id,
      })
    ).toMatchObject({ complete: true, expectedAssets: 9, publishedAssets: 9 });

    for (const [matchingLatest, label] of [
      [{ id: 20000, tag_name: maintTag }, 'matching tag_name'],
      [{ id: 11413, tag_name: 'v2.0.0' }, 'matching id'],
    ]) {
      expect(() =>
        verifyPublishedRelease({
          release: maintPublished,
          tag: maintTag,
          prerelease: false,
          body: '# Release\n',
          assets,
          maintenance: true,
          latestRelease: matchingLatest,
          expectedLatestState: 'present',
          expectedLatestTag: v2Latest.tag_name,
          expectedLatestId: v2Latest.id,
        })
      ).toThrow('must not become GitHub Latest');

      expect(
        () =>
          verifyPublishedReleaseMetadata({
            release: maintPublished,
            tag: maintTag,
            prerelease: false,
            body: '# Release\n',
            maintenance: true,
            latestRelease: matchingLatest,
            expectedLatestState: 'present',
            expectedLatestTag: v2Latest.tag_name,
            expectedLatestId: v2Latest.id,
          }),
        label
      ).toThrow('must not become GitHub Latest');
    }

    const malformedPayloads = [
      {},
      [],
      'error',
      42,
      true,
      { message: 'API rate limit exceeded' },
      { tag_name: '' },
      { tag_name: '   ', id: 20000 },
      { tag_name: 'v2.0.0' },
      { tag_name: 'v2.0.0', id: '20000' },
      { tag_name: 'v2.0.0', id: 20000.5 },
      { id: 20000 },
    ];
    for (const badLatest of malformedPayloads) {
      expect(() =>
        verifyPublishedRelease({
          release: maintPublished,
          tag: maintTag,
          prerelease: false,
          body: '# Release\n',
          assets,
          maintenance: true,
          latestRelease: badLatest,
          allowNoLatestRelease: true,
        })
      ).toThrow('GitHub Latest Release response must');

      expect(() =>
        verifyPublishedReleaseMetadata({
          release: maintPublished,
          tag: maintTag,
          prerelease: false,
          body: '# Release\n',
          maintenance: true,
          latestRelease: badLatest,
          expectedLatestState: 'present',
          expectedLatestTag: v2Latest.tag_name,
          expectedLatestId: v2Latest.id,
        })
      ).toThrow('GitHub Latest Release response must');

      expect(() =>
        verifyDraftRelease({
          release: maintDraft,
          tag: maintTag,
          prerelease: false,
          body: '# Release\n',
          assets,
          maintenance: true,
          latestRelease: badLatest,
        })
      ).toThrow('GitHub Latest Release response must');
    }

    const cliTempDir = mkdtempSync(path.join(tmpdir(), 'cpamp-verify-latest-cli-'));
    temporaryDirectories.push(cliTempDir);
    const bodyPath = path.join(cliTempDir, 'body.md');
    const releaseJsonPath = path.join(cliTempDir, 'release.json');
    const draftJsonPath = path.join(cliTempDir, 'draft.json');
    const latestJsonPath = path.join(cliTempDir, 'latest.json');
    writeFileSync(bodyPath, '# Release\n');
    writeFileSync(releaseJsonPath, JSON.stringify(maintPublished));
    writeFileSync(draftJsonPath, JSON.stringify(maintDraft));

    const runCli = (args) =>
      execFileSync('node', [path.join(repoRoot, 'bin/release/verify-published-release.mjs'), ...args], {
        encoding: 'utf8',
        stdio: ['ignore', 'pipe', 'pipe'],
      });

    expect(() =>
      runCli([
        '--tag',
        maintTag,
        '--assets-dir',
        fixtureDir,
        '--body-path',
        bodyPath,
        '--release-json',
        releaseJsonPath,
        '--prerelease',
        'false',
        '--maintenance',
        'true',
        '--allow-missing-assets',
        'false',
      ])
    ).toThrow();

    expect(() =>
      runCli([
        '--mode',
        'metadata',
        '--tag',
        maintTag,
        '--body-path',
        bodyPath,
        '--release-json',
        releaseJsonPath,
        '--prerelease',
        'false',
        '--maintenance',
        'true',
      ])
    ).toThrow();

    expect(
      runCli([
        '--tag',
        maintTag,
        '--assets-dir',
        fixtureDir,
        '--body-path',
        bodyPath,
        '--release-json',
        releaseJsonPath,
        '--prerelease',
        'false',
        '--maintenance',
        '--allow-no-latest-release',
        '--allow-missing-assets',
        'false',
      ])
    ).toContain('v1.14.13 has 9/9 checked assets');

    expect(
      runCli([
        '--mode',
        'metadata',
        '--tag',
        maintTag,
        '--body-path',
        bodyPath,
        '--release-json',
        releaseJsonPath,
        '--prerelease',
        'false',
        '--maintenance',
        'true',
        '--allow-no-latest-release',
        'true',
      ])
    ).toContain('v1.14.13 has 9/9 checked assets');

    expect(
      runCli([
        '--mode',
        'draft',
        '--tag',
        maintTag,
        '--assets-dir',
        fixtureDir,
        '--body-path',
        bodyPath,
        '--release-json',
        draftJsonPath,
        '--prerelease',
        'false',
        '--maintenance',
        'true',
        '--allow-missing-assets',
        'false',
      ])
    ).toContain('v1.14.13 has 9/9 checked assets');

    for (const badPayload of [...malformedPayloads, null, { id: 20000, tag_name: maintTag }, { id: 11413, tag_name: 'v2.0.0' }]) {
      writeFileSync(latestJsonPath, JSON.stringify(badPayload));
      expect(() =>
        runCli([
          '--tag',
          maintTag,
          '--assets-dir',
          fixtureDir,
          '--body-path',
          bodyPath,
          '--release-json',
          releaseJsonPath,
          '--latest-release-json',
          latestJsonPath,
          '--prerelease',
          'false',
          '--maintenance',
          'true',
          '--allow-no-latest-release',
          'true',
          '--allow-missing-assets',
          'false',
        ])
      ).toThrow();
    }

    for (const badFlagArgs of [
      ['--allow-no-latest-release', 'false'],
      ['--allow-no-latest-release', 'invalid'],
    ]) {
      expect(() =>
        runCli([
          '--tag',
          maintTag,
          '--assets-dir',
          fixtureDir,
          '--body-path',
          bodyPath,
          '--release-json',
          releaseJsonPath,
          '--prerelease',
          'false',
          '--maintenance',
          'true',
          ...badFlagArgs,
          '--allow-missing-assets',
          'false',
        ])
      ).toThrow();
    }
  }, 15_000);

  it('preserves frozen GitHub Latest identity and fails closed on disappearance or drift (T03, T04)', () => {
    const maintTag = 'v1.14.13';
    const fixtureDir = makeReleaseFixture(maintTag);
    const assets = buildExpectedReleaseAssets(fixtureDir, maintTag);
    const maintPublished = makePublishedRelease({
      assets,
      overrides: { id: 11413, tag_name: maintTag, prerelease: false },
    });
    const maintDraft = makeDraftRelease({
      assets,
      overrides: { id: 11413, tag_name: maintTag, prerelease: false },
    });
    const frozenLatest = { id: 100, tag_name: 'v2.0.0' };

    // Exact frozen Latest preservation passes across artifact and metadata modes.
    expect(
      verifyPublishedRelease({
        release: maintPublished,
        tag: maintTag,
        prerelease: false,
        body: '# Release\n',
        assets,
        maintenance: true,
        latestRelease: frozenLatest,
        expectedLatestTag: 'v2.0.0',
        expectedLatestId: 100,
      })
    ).toMatchObject({ complete: true, expectedAssets: 9, publishedAssets: 9 });

    expect(
      verifyPublishedReleaseMetadata({
        release: maintPublished,
        tag: maintTag,
        prerelease: false,
        body: '# Release\n',
        maintenance: true,
        latestRelease: frozenLatest,
        expectedLatestTag: 'v2.0.0',
        expectedLatestId: 100,
      })
    ).toMatchObject({ complete: true, expectedAssets: 9, publishedAssets: 9 });

    // Draft release still validates expectedLatest option integrity without requiring live Latest.
    expect(
      verifyDraftRelease({
        release: maintDraft,
        tag: maintTag,
        prerelease: false,
        body: '# Release\n',
        assets,
        maintenance: true,
        latestRelease: null,
        expectedLatestTag: 'v2.0.0',
        expectedLatestId: 100,
      })
    ).toMatchObject({ complete: true, expectedAssets: 9, publishedAssets: 9 });

    // T03: Pre-run Latest existed -> Latest disappears (null/undefined) -> fail closed.
    for (const missingLatest of [null, undefined]) {
      expect(() =>
        verifyPublishedRelease({
          release: maintPublished,
          tag: maintTag,
          prerelease: false,
          body: '# Release\n',
          assets,
          maintenance: true,
          latestRelease: missingLatest,
          expectedLatestTag: 'v2.0.0',
          expectedLatestId: 100,
        })
      ).toThrow('GitHub Latest Release disappeared during maintenance release v1.14.13');

      expect(() =>
        verifyPublishedReleaseMetadata({
          release: maintPublished,
          tag: maintTag,
          prerelease: false,
          body: '# Release\n',
          maintenance: true,
          latestRelease: missingLatest,
          expectedLatestTag: 'v2.0.0',
          expectedLatestId: 100,
        })
      ).toThrow('GitHub Latest Release disappeared during maintenance release v1.14.13');
    }

    // T04: Pre-run Latest existed (v2.0.0, id=100) -> Latest drifts to another release -> fail closed.
    for (const driftedLatest of [
      { id: 90, tag_name: 'v1.14.12' },
      { id: 101, tag_name: 'v2.0.0' },
      { id: 100, tag_name: 'v2.0.1' },
    ]) {
      expect(() =>
        verifyPublishedRelease({
          release: maintPublished,
          tag: maintTag,
          prerelease: false,
          body: '# Release\n',
          assets,
          maintenance: true,
          latestRelease: driftedLatest,
          expectedLatestTag: 'v2.0.0',
          expectedLatestId: 100,
        })
      ).toThrow('GitHub Latest Release drifted during maintenance release v1.14.13');

      expect(() =>
        verifyPublishedReleaseMetadata({
          release: maintPublished,
          tag: maintTag,
          prerelease: false,
          body: '# Release\n',
          maintenance: true,
          latestRelease: driftedLatest,
          expectedLatestTag: 'v2.0.0',
          expectedLatestId: 100,
        })
      ).toThrow('GitHub Latest Release drifted during maintenance release v1.14.13');
    }

    // Non-promotion invariant always applies even if expectedLatestTag/Id were misconfigured.
    expect(() =>
      verifyPublishedRelease({
        release: maintPublished,
        tag: maintTag,
        prerelease: false,
        body: '# Release\n',
        assets,
        maintenance: true,
        latestRelease: { id: 11413, tag_name: maintTag },
        expectedLatestTag: maintTag,
        expectedLatestId: 11413,
      })
    ).toThrow('Expected GitHub Latest must not match maintenance release');

    expect(() =>
      verifyPublishedRelease({
        release: maintPublished,
        tag: maintTag,
        prerelease: false,
        body: '# Release\n',
        assets,
        maintenance: true,
        latestRelease: { id: 11413, tag_name: maintTag },
        expectedLatestTag: 'v2.0.0',
        expectedLatestId: 100,
      })
    ).toThrow('must not become GitHub Latest');

    // Option pairing, type validation, and mutual exclusion with allowNoLatestRelease.
    for (const [badOptions, expectedMessage] of [
      [{ expectedLatestTag: 'v2.0.0' }, 'must be provided together'],
      [{ expectedLatestId: 100 }, 'must be provided together'],
      [{ expectedLatestTag: '', expectedLatestId: 100 }, 'must be a non-empty string'],
      [{ expectedLatestTag: '   ', expectedLatestId: 100 }, 'must be a non-empty string'],
      [{ expectedLatestTag: 'v2.0.0\nfoo', expectedLatestId: 100 }, 'must not contain newlines'],
      [{ expectedLatestTag: 'v2.0.0', expectedLatestId: 0 }, 'must be a positive integer'],
      [{ expectedLatestTag: 'v2.0.0', expectedLatestId: -1 }, 'must be a positive integer'],
      [{ expectedLatestTag: 'v2.0.0', expectedLatestId: 100.5 }, 'must be a positive integer'],
      [{ expectedLatestTag: 'v2.0.0', expectedLatestId: '100' }, 'must be a positive integer'],
      [
        { expectedLatestTag: 'v2.0.0', expectedLatestId: 100, allowNoLatestRelease: true },
        'cannot be combined with --allow-no-latest-release',
      ],
    ]) {
      expect(() =>
        verifyPublishedRelease({
          release: maintPublished,
          tag: maintTag,
          prerelease: false,
          body: '# Release\n',
          assets,
          maintenance: true,
          latestRelease: frozenLatest,
          ...badOptions,
        })
      ).toThrow(expectedMessage);
    }

    // validateLatestReleasePayload enforces positive integer id and non-empty tag_name.
    expect(validateLatestReleasePayload({ id: 100, tag_name: 'v2.0.0' })).toEqual({
      id: 100,
      tag: 'v2.0.0',
    });
    for (const badLatest of [
      null,
      [],
      { id: 0, tag_name: 'v2.0.0' },
      { id: -10, tag_name: 'v2.0.0' },
      { id: '100', tag_name: 'v2.0.0' },
      { id: 100, tag_name: '' },
    ]) {
      expect(() => validateLatestReleasePayload(badLatest)).toThrow(
        'GitHub Latest Release response must'
      );
    }

    // CLI verification for --expected-latest-tag and --expected-latest-id.
    const cliTempDir = mkdtempSync(path.join(tmpdir(), 'cpamp-expected-latest-cli-'));
    temporaryDirectories.push(cliTempDir);
    const bodyPath = path.join(cliTempDir, 'body.md');
    const releaseJsonPath = path.join(cliTempDir, 'release.json');
    const latestJsonPath = path.join(cliTempDir, 'latest.json');
    writeFileSync(bodyPath, '# Release\n');
    writeFileSync(releaseJsonPath, JSON.stringify(maintPublished));
    writeFileSync(latestJsonPath, JSON.stringify(frozenLatest));

    const runCli = (args) =>
      execFileSync(
        'node',
        [path.join(repoRoot, 'bin/release/verify-published-release.mjs'), ...args],
        {
          encoding: 'utf8',
          stdio: ['ignore', 'pipe', 'pipe'],
        }
      );

    expect(
      runCli([
        '--tag',
        maintTag,
        '--assets-dir',
        fixtureDir,
        '--body-path',
        bodyPath,
        '--release-json',
        releaseJsonPath,
        '--latest-release-json',
        latestJsonPath,
        '--expected-latest-tag',
        'v2.0.0',
        '--expected-latest-id',
        '100',
        '--prerelease',
        'false',
        '--maintenance',
        'true',
        '--allow-missing-assets',
        'false',
      ])
    ).toContain('v1.14.13 has 9/9 checked assets');

    // CLI T03: missing latest JSON with expected latest fails closed.
    expect(() =>
      runCli([
        '--mode',
        'metadata',
        '--tag',
        maintTag,
        '--body-path',
        bodyPath,
        '--release-json',
        releaseJsonPath,
        '--expected-latest-tag',
        'v2.0.0',
        '--expected-latest-id',
        '100',
        '--prerelease',
        'false',
        '--maintenance',
        'true',
      ])
    ).toThrow();

    // CLI T04: drifted latest JSON fails closed.
    writeFileSync(latestJsonPath, JSON.stringify({ id: 90, tag_name: 'v1.14.12' }));
    expect(() =>
      runCli([
        '--mode',
        'metadata',
        '--tag',
        maintTag,
        '--body-path',
        bodyPath,
        '--release-json',
        releaseJsonPath,
        '--latest-release-json',
        latestJsonPath,
        '--expected-latest-tag',
        'v2.0.0',
        '--expected-latest-id',
        '100',
        '--prerelease',
        'false',
        '--maintenance',
        'true',
      ])
    ).toThrow();

    // CLI rejects unpaired, malformed, or conflicting expected-latest flags.
    writeFileSync(latestJsonPath, JSON.stringify(frozenLatest));
    for (const badCliArgs of [
      ['--expected-latest-tag', 'v2.0.0'],
      ['--expected-latest-id', '100'],
      ['--expected-latest-tag', '', '--expected-latest-id', '100'],
      ['--expected-latest-tag', 'v2.0.0', '--expected-latest-id', '0'],
      ['--expected-latest-tag', 'v2.0.0', '--expected-latest-id', '-5'],
      ['--expected-latest-tag', 'v2.0.0', '--expected-latest-id', '0100'],
      ['--expected-latest-tag', 'v2.0.0', '--expected-latest-id', 'abc'],
      [
        '--expected-latest-tag',
        'v2.0.0',
        '--expected-latest-id',
        '100',
        '--allow-no-latest-release',
      ],
    ]) {
      expect(() =>
        runCli([
          '--mode',
          'metadata',
          '--tag',
          maintTag,
          '--body-path',
          bodyPath,
          '--release-json',
          releaseJsonPath,
          '--latest-release-json',
          latestJsonPath,
          '--prerelease',
          'false',
          '--maintenance',
          'true',
          ...badCliArgs,
        ])
      ).toThrow();
    }
  });

  it('detects published v2 stable releases for the post-GA fence (T01, T08)', () => {
    expect(isV2StableTag('v2.0.0')).toBe(true);
    expect(isV2StableTag('v2.1.3')).toBe(true);
    expect(isV2StableTag('v2.0.0-beta.5')).toBe(false);
    expect(isV2StableTag('v2.0.0-rc.1')).toBe(false);
    expect(isV2StableTag('v1.14.12')).toBe(false);
    expect(isV2StableTag('v2.00.0')).toBe(false);

    // T08: Pre-GA releases (v1 stable, v2 prereleases, v2 draft, untagged draft) pass cleanly.
    const preGaReleases = [
      { id: 1, tag_name: 'v1.14.12', draft: false, prerelease: false },
      { id: 2, tag_name: 'v2.0.0-beta.5', draft: false, prerelease: true },
      { id: 3, tag_name: 'v2.0.0-rc.1', draft: false, prerelease: false },
      { id: 4, tag_name: 'v2.0.0', draft: true, prerelease: false },
      { id: 5, tag_name: 'v2.0.0', draft: false, prerelease: true },
      { id: 6, tag_name: '', draft: true, prerelease: false },
    ];
    expect(findPublishedV2StableRelease(preGaReleases)).toBeNull();
    expect(assertNoPublishedV2StableRelease(preGaReleases, { context: 'main-recovery' })).toEqual({
      publishedV2StableFound: false,
      inspectedReleases: 6,
    });
    expect(assertNoPublishedV2StableRelease(preGaReleases, { context: 'missing-latest' })).toEqual({
      publishedV2StableFound: false,
      inspectedReleases: 6,
    });

    // T01: Published non-draft non-prerelease v2.x.y blocks main recovery and missing-latest.
    const postGaReleases = [
      ...preGaReleases,
      { id: 200, tag_name: 'v2.0.0', draft: false, prerelease: false },
    ];
    expect(findPublishedV2StableRelease(postGaReleases)).toMatchObject({
      id: 200,
      tag_name: 'v2.0.0',
    });
    expect(() =>
      assertNoPublishedV2StableRelease(postGaReleases, { context: 'main-recovery' })
    ).toThrow(
      'Post-GA v1 recovery on refs/heads/main is blocked once a v2 stable release is published; use refs/heads/maint/1.14 for v1.14.z maintenance recovery.'
    );
    expect(() =>
      assertNoPublishedV2StableRelease(postGaReleases, { context: 'missing-latest' })
    ).toThrow(
      'GitHub /releases/latest returned 404 while published v2 stable release v2.0.0 exists'
    );

    // Fail closed on malformed releases payloads and invalid context.
    for (const badPayload of [
      null,
      {},
      'invalid',
      [null],
      [{ tag_name: 'v2.0.0', draft: 'false', prerelease: false }],
      [{ tag_name: 'v2.0.0', draft: false }],
      [{ tag_name: '', draft: false, prerelease: false }],
      [{ tag_name: 123, draft: false, prerelease: false }],
    ]) {
      expect(() => findPublishedV2StableRelease(badPayload)).toThrow();
    }
    expect(() =>
      assertNoPublishedV2StableRelease(preGaReleases, { context: 'unknown' })
    ).toThrow('--context must be main-recovery or missing-latest');

    // CLI --mode check-no-v2-stable verification.
    const cliTempDir = mkdtempSync(path.join(tmpdir(), 'cpamp-v2-fence-cli-'));
    temporaryDirectories.push(cliTempDir);
    const releasesJsonPath = path.join(cliTempDir, 'releases.json');
    const runCli = (args) =>
      execFileSync(
        'node',
        [path.join(repoRoot, 'bin/release/verify-published-release.mjs'), ...args],
        {
          encoding: 'utf8',
          stdio: ['ignore', 'pipe', 'pipe'],
        }
      );

    writeFileSync(releasesJsonPath, JSON.stringify(preGaReleases));
    expect(
      runCli([
        '--mode',
        'check-no-v2-stable',
        '--releases-json',
        releasesJsonPath,
        '--stable-version-absent',
        '--release-catalog-absent',
        '--withdrawn-absent',
        '--context',
        'main-recovery',
      ])
    ).toContain('No v2 GA evidence found');

    writeFileSync(releasesJsonPath, JSON.stringify(postGaReleases));
    expect(() =>
      runCli([
        '--mode',
        'check-no-v2-stable',
        '--releases-json',
        releasesJsonPath,
        '--stable-version-absent',
        '--release-catalog-absent',
        '--withdrawn-absent',
        '--context',
        'main-recovery',
      ])
    ).toThrow();
    expect(() =>
      runCli([
        '--mode',
        'check-no-v2-stable',
        '--releases-json',
        releasesJsonPath,
        '--stable-version-absent',
        '--release-catalog-absent',
        '--withdrawn-absent',
        '--context',
        'missing-latest',
      ])
    ).toThrow();
  });

  it('enforces explicit expectedLatestState (present | absent) and fails closed on absent -> present (P2-01)', () => {
    const maintTag = 'v1.14.13';
    const fixtureDir = makeReleaseFixture(maintTag);
    const assets = buildExpectedReleaseAssets(fixtureDir, maintTag);
    const maintPublished = makePublishedRelease({
      assets,
      overrides: { id: 11413, tag_name: maintTag, prerelease: false },
    });

    for (const omittedLatest of [null, undefined]) {
      expect(
        verifyPublishedRelease({
          release: maintPublished,
          tag: maintTag,
          prerelease: false,
          body: '# Release\n',
          assets,
          maintenance: true,
          latestRelease: omittedLatest,
          expectedLatestState: 'absent',
        })
      ).toMatchObject({ complete: true, expectedAssets: 9, publishedAssets: 9 });

      expect(
        verifyPublishedReleaseMetadata({
          release: maintPublished,
          tag: maintTag,
          prerelease: false,
          body: '# Release\n',
          maintenance: true,
          latestRelease: omittedLatest,
          expectedLatestState: 'absent',
        })
      ).toMatchObject({ complete: true, expectedAssets: 9, publishedAssets: 9 });
    }

    // Absent -> present (including another non-maintenance release!) must fail closed.
    for (const unexpectedLatest of [
      { id: 200, tag_name: 'v2.0.0' },
      { id: 90, tag_name: 'v1.14.12' },
      { id: 11413, tag_name: maintTag },
    ]) {
      expect(() =>
        verifyPublishedRelease({
          release: maintPublished,
          tag: maintTag,
          prerelease: false,
          body: '# Release\n',
          assets,
          maintenance: true,
          latestRelease: unexpectedLatest,
          expectedLatestState: 'absent',
        })
      ).toThrow('GitHub Latest release transitioned from absent to present');

      expect(() =>
        verifyPublishedReleaseMetadata({
          release: maintPublished,
          tag: maintTag,
          prerelease: false,
          body: '# Release\n',
          maintenance: true,
          latestRelease: unexpectedLatest,
          expectedLatestState: 'absent',
        })
      ).toThrow('GitHub Latest release transitioned from absent to present');

      expect(() =>
        verifyPublishedRelease({
          release: maintPublished,
          tag: maintTag,
          prerelease: false,
          body: '# Release\n',
          assets,
          maintenance: true,
          latestRelease: unexpectedLatest,
          allowNoLatestRelease: true,
        })
      ).toThrow('GitHub Latest release transitioned from absent to present');
    }

    // Option validation for expectedLatestState.
    for (const [badOptions, expectedMessage] of [
      [{ expectedLatestState: '' }, '--expected-latest-state must be present or absent'],
      [{ expectedLatestState: 'unknown' }, '--expected-latest-state must be present or absent'],
      [
        { expectedLatestState: 'present' },
        '--expected-latest-state present requires --expected-latest-tag and --expected-latest-id',
      ],
      [
        {
          expectedLatestState: 'present',
          expectedLatestTag: 'v2.0.0',
          expectedLatestId: 100,
          allowNoLatestRelease: true,
        },
        'cannot be combined with --allow-no-latest-release',
      ],
      [
        {
          expectedLatestState: 'absent',
          expectedLatestTag: 'v2.0.0',
          expectedLatestId: 100,
        },
        '--expected-latest-state absent cannot be combined with --expected-latest-tag or --expected-latest-id',
      ],
    ]) {
      expect(() =>
        verifyPublishedRelease({
          release: maintPublished,
          tag: maintTag,
          prerelease: false,
          body: '# Release\n',
          assets,
          maintenance: true,
          latestRelease: null,
          ...badOptions,
        })
      ).toThrow(expectedMessage);
    }

    // CLI verification for --expected-latest-state absent & absent -> present rejection.
    const cliTempDir = mkdtempSync(path.join(tmpdir(), 'cpamp-expected-state-cli-'));
    temporaryDirectories.push(cliTempDir);
    const bodyPath = path.join(cliTempDir, 'body.md');
    const releaseJsonPath = path.join(cliTempDir, 'release.json');
    const latestJsonPath = path.join(cliTempDir, 'latest.json');
    writeFileSync(bodyPath, '# Release\n');
    writeFileSync(releaseJsonPath, JSON.stringify(maintPublished));

    const runCli = (args) =>
      execFileSync(
        'node',
        [path.join(repoRoot, 'bin/release/verify-published-release.mjs'), ...args],
        {
          encoding: 'utf8',
          stdio: ['ignore', 'pipe', 'pipe'],
        }
      );

    expect(
      runCli([
        '--tag',
        maintTag,
        '--assets-dir',
        fixtureDir,
        '--body-path',
        bodyPath,
        '--release-json',
        releaseJsonPath,
        '--expected-latest-state',
        'absent',
        '--prerelease',
        'false',
        '--maintenance',
        'true',
        '--allow-missing-assets',
        'false',
      ])
    ).toContain('v1.14.13 has 9/9 checked assets');

    writeFileSync(latestJsonPath, JSON.stringify({ id: 200, tag_name: 'v2.0.0' }));
    expect(() =>
      runCli([
        '--mode',
        'metadata',
        '--tag',
        maintTag,
        '--body-path',
        bodyPath,
        '--release-json',
        releaseJsonPath,
        '--latest-release-json',
        latestJsonPath,
        '--expected-latest-state',
        'absent',
        '--prerelease',
        'false',
        '--maintenance',
        'true',
      ])
    ).toThrow('GitHub Latest release transitioned from absent to present');

    // Omitting --expected-latest-state fails closed even when --latest-release-json is supplied.
    expect(() =>
      runCli([
        '--mode',
        'metadata',
        '--tag',
        maintTag,
        '--body-path',
        bodyPath,
        '--release-json',
        releaseJsonPath,
        '--latest-release-json',
        latestJsonPath,
        '--prerelease',
        'false',
        '--maintenance',
        'true',
      ])
    ).toThrow('Published maintenance release verification requires --expected-latest-state');

    for (const badStateArgs of [
      ['--expected-latest-state', ''],
      ['--expected-latest-state', 'other'],
      ['--expected-latest-state', 'present'],
      [
        '--expected-latest-state',
        'absent',
        '--expected-latest-tag',
        'v2.0.0',
        '--expected-latest-id',
        '200',
      ],
    ]) {
      expect(() =>
        runCli([
          '--mode',
          'metadata',
          '--tag',
          maintTag,
          '--body-path',
          bodyPath,
          '--release-json',
          releaseJsonPath,
          '--prerelease',
          'false',
          '--maintenance',
          'true',
          ...badStateArgs,
        ])
      ).toThrow();
    }
  });

  it('evaluates the unified 4-source GA fence and fails closed on omitted or malformed inputs (P1-01)', () => {
    const preGaReleases = [
      { id: 1, tag_name: 'v1.14.12', draft: false, prerelease: false },
      { id: 2, tag_name: 'v2.0.0-beta.5', draft: false, prerelease: true },
      { id: 3, tag_name: 'v2.0.0', draft: true, prerelease: false },
    ];

    // Clean pre-GA state with prerelease / draft v2 entries passes across all 4 sources.
    expect(
      evaluateV2GaFence({
        releases: preGaReleases,
        stableVersion: 'v1.14.12\n',
        releaseCatalog: {
          'v1.14.12': { info: { release: { version: 'v1.14.12' } } },
          'v2.0.0-beta.5': { info: { release: { version: 'v2.0.0-beta.5' } } },
        },
        withdrawn: ['v1.14.11', 'v2.0.0-beta.4'],
      })
    ).toEqual({
      gaDetected: false,
      evidences: [],
      inspectedReleases: 3,
    });

    // Each of the 4 durable GA evidences independently blocks both contexts.
    const cases = [
      {
        label: 'published v2.0.0 release',
        input: {
          releases: [...preGaReleases, { id: 200, tag_name: 'v2.0.0', draft: false, prerelease: false }],
          stableVersion: null,
          releaseCatalog: null,
          withdrawn: null,
        },
        source: 'github-release',
      },
      {
        label: 'update-channel stable-version.txt=v2.0.0',
        input: {
          releases: preGaReleases,
          stableVersion: 'v2.0.0\n',
          releaseCatalog: null,
          withdrawn: null,
        },
        source: 'update-channel:stable-version.txt',
      },
      {
        label: 'update-channel release-catalog.json v2.0.0',
        input: {
          releases: preGaReleases,
          stableVersion: null,
          releaseCatalog: { 'v2.0.0': {} },
          withdrawn: null,
        },
        source: 'update-channel:release-catalog.json',
      },
      {
        label: 'update-channel withdrawn.json v2.0.0',
        input: {
          releases: preGaReleases,
          stableVersion: null,
          releaseCatalog: null,
          withdrawn: ['v2.0.0'],
        },
        source: 'update-channel:withdrawn.json',
      },
    ];
    for (const testCase of cases) {
      const evaluation = evaluateV2GaFence(testCase.input);
      expect(evaluation.gaDetected, testCase.label).toBe(true);
      expect(evaluation.evidences, testCase.label).toEqual([
        { source: testCase.source, tag: 'v2.0.0' },
      ]);
      for (const context of ['main-recovery', 'missing-latest']) {
        expect(() => assertNoV2GaEvidence({ ...testCase.input, context }), testCase.label).toThrow();
      }
    }

    // Omitted (undefined) or malformed inputs fail closed.
    for (const badInput of [
      { releases: preGaReleases, stableVersion: undefined, releaseCatalog: null, withdrawn: null },
      { releases: preGaReleases, stableVersion: null, releaseCatalog: undefined, withdrawn: null },
      { releases: preGaReleases, stableVersion: null, releaseCatalog: null, withdrawn: undefined },
      { releases: preGaReleases, stableVersion: 'invalid\n', releaseCatalog: null, withdrawn: null },
      { releases: preGaReleases, stableVersion: '', releaseCatalog: null, withdrawn: null },
      { releases: preGaReleases, stableVersion: 'v2.0.0-beta.1\n', releaseCatalog: null, withdrawn: null },
      { releases: preGaReleases, stableVersion: null, releaseCatalog: [], withdrawn: null },
      { releases: preGaReleases, stableVersion: null, releaseCatalog: { 'v2.0.0': 'bad' }, withdrawn: null },
      { releases: preGaReleases, stableVersion: null, releaseCatalog: null, withdrawn: {} },
      { releases: preGaReleases, stableVersion: null, releaseCatalog: null, withdrawn: [123] },
      { releases: preGaReleases, stableVersion: null, releaseCatalog: null, withdrawn: [''] },
    ]) {
      expect(() => evaluateV2GaFence(badInput)).toThrow();
    }

    // CLI --mode check-no-v2-stable: all 4 sources, missing-flag rejection, JSON null rejection.
    const cliTempDir = mkdtempSync(path.join(tmpdir(), 'cpamp-4source-cli-'));
    temporaryDirectories.push(cliTempDir);
    const releasesPath = path.join(cliTempDir, 'releases.json');
    const stablePath = path.join(cliTempDir, 'stable-version.txt');
    const catalogPath = path.join(cliTempDir, 'release-catalog.json');
    const withdrawnPath = path.join(cliTempDir, 'withdrawn.json');
    writeFileSync(releasesPath, JSON.stringify(preGaReleases));
    writeFileSync(stablePath, 'v1.14.12\n');
    writeFileSync(catalogPath, JSON.stringify({ 'v2.0.0-beta.5': {} }));
    writeFileSync(withdrawnPath, JSON.stringify(['v2.0.0-beta.4']));

    const runCli = (args) =>
      execFileSync(
        'node',
        [path.join(repoRoot, 'bin/release/verify-published-release.mjs'), ...args],
        {
          encoding: 'utf8',
          stdio: ['ignore', 'pipe', 'pipe'],
        }
      );

    expect(
      runCli([
        '--mode',
        'check-no-v2-stable',
        '--releases-json',
        releasesPath,
        '--stable-version-file',
        stablePath,
        '--release-catalog-json',
        catalogPath,
        '--withdrawn-json',
        withdrawnPath,
      ])
    ).toContain('No v2 GA evidence found');

    // Omitting any of the 3 channel inputs without -absent, or combining -file and -absent, fails closed.
    for (const badCliArgs of [
      ['--releases-json', releasesPath, '--release-catalog-absent', '--withdrawn-absent'],
      ['--releases-json', releasesPath, '--stable-version-absent', '--withdrawn-absent'],
      ['--releases-json', releasesPath, '--stable-version-absent', '--release-catalog-absent'],
      [
        '--releases-json',
        releasesPath,
        '--stable-version-file',
        stablePath,
        '--stable-version-absent',
        '--release-catalog-absent',
        '--withdrawn-absent',
      ],
      [
        '--releases-json',
        releasesPath,
        '--stable-version-absent',
        'false',
        '--release-catalog-absent',
        '--withdrawn-absent',
      ],
    ]) {
      expect(() => runCli(['--mode', 'check-no-v2-stable', ...badCliArgs])).toThrow();
    }

    // Literal JSON null or malformed files fail closed in CLI.
    writeFileSync(catalogPath, 'null');
    expect(() =>
      runCli([
        '--mode',
        'check-no-v2-stable',
        '--releases-json',
        releasesPath,
        '--stable-version-absent',
        '--release-catalog-json',
        catalogPath,
        '--withdrawn-absent',
      ])
    ).toThrow();
    writeFileSync(catalogPath, '{invalid');
    expect(() =>
      runCli([
        '--mode',
        'check-no-v2-stable',
        '--releases-json',
        releasesPath,
        '--stable-version-absent',
        '--release-catalog-json',
        catalogPath,
        '--withdrawn-absent',
      ])
    ).toThrow();
    writeFileSync(catalogPath, JSON.stringify({ 'v2.0.0': {} }));
    expect(() =>
      runCli([
        '--mode',
        'check-no-v2-stable',
        '--releases-json',
        releasesPath,
        '--stable-version-absent',
        '--release-catalog-json',
        catalogPath,
        '--withdrawn-absent',
      ])
    ).toThrow();

    writeFileSync(withdrawnPath, 'null');
    expect(() =>
      runCli([
        '--mode',
        'check-no-v2-stable',
        '--releases-json',
        releasesPath,
        '--stable-version-absent',
        '--release-catalog-absent',
        '--withdrawn-json',
        withdrawnPath,
      ])
    ).toThrow();
    writeFileSync(withdrawnPath, JSON.stringify(['v2.0.0']));
    expect(() =>
      runCli([
        '--mode',
        'check-no-v2-stable',
        '--releases-json',
        releasesPath,
        '--stable-version-absent',
        '--release-catalog-absent',
        '--withdrawn-json',
        withdrawnPath,
      ])
    ).toThrow();

    writeFileSync(stablePath, 'v2.0.0\n');
    expect(() =>
      runCli([
        '--mode',
        'check-no-v2-stable',
        '--releases-json',
        releasesPath,
        '--stable-version-file',
        stablePath,
        '--release-catalog-absent',
        '--withdrawn-absent',
      ])
    ).toThrow();
  });
});
