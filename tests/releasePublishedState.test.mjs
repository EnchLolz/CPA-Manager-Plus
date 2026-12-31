import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { chmodSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { gunzipSync, gzipSync } from 'node:zlib';
import { generateSlotKeypair } from '../bin/release/cpamp-slot-sign.mjs';
import { packageSlotArchive } from '../bin/release/package-cpamp-slot.mjs';
import { generateReleaseInfo } from '../bin/release/generate-release-info.mjs';
import { v2DockerRoleTag, v2NativePlatforms, v2SlotArchiveName } from '../bin/release/update-contract.mjs';
import { afterEach, describe, expect, it } from 'vitest';
import {
  buildExpectedReleaseAssets,
  expectedReleaseAssetNames,
  verifyDraftRelease,
  verifyPublishedRelease,
  verifyPublishedReleaseMetadata,
  verifyLocalReleaseAssets,
} from '../bin/release/verify-published-release.mjs';
import { writeCompliantSlotLicenses } from './helpers/slotLicenseFixture.mjs';
const tag = 'v1.2.3-beta.1';
const temporaryDirectories = [];

const makeReleaseFixture = () => {
  const directory = mkdtempSync(path.join(tmpdir(), 'cpamp-published-release-'));
  temporaryDirectories.push(directory);
  const nativeDirectory = path.join(directory, 'native');
  mkdirSync(nativeDirectory);

  for (const assetName of expectedReleaseAssetNames(tag)) {
    const assetPath = ['management.html', 'release-info.json'].includes(assetName)
      ? path.join(directory, assetName)
      : path.join(nativeDirectory, assetName);
    const info =
      assetName === 'release-info.json'
        ? generateReleaseInfo(
            tag,
            'a'.repeat(40),
            '<!-- cpamp-update\n' +
              JSON.stringify({
                summary: { zh: '更新', en: 'Update' },
                update: {
                  breaking: false,
                  migration_required: false,
                  minimum_direct_upgrade_version: null,
                  upgrade_guide_url:
                    'https://github.com/seakee/CPA-Manager-Plus/releases/tag/' + tag,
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
});

const v2Tag = 'v2.0.0-beta.1';
const v2SourceCommit = '8935bce5ea7ce994185ee97acb8a4fdbd9cdd6cc';
const v2ComposeContent = [
  'name: cpamp',
  'services:',
  '  cpamp:',
  `    image: seakee/cpamp:2.0.0-beta.1-full@sha256:${'6'.repeat(64)}`,
  '',
].join('\n');
const v2ComposeDigest = `sha256:${createHash('sha256').update(v2ComposeContent).digest('hex')}`;
const v2PairingRecord = () => ({
  schema_version: 2,
  version: v2Tag,
  source_commit: v2SourceCommit,
  platforms: ['linux/amd64', 'linux/arm64'],
  cpa: {
    version: '8.1.29',
    artifacts: {
      'linux/amd64': {
        artifact_id: 'sha256:1f1c625f3628f093e4a2a8a9dcb3aca784646eefbd79cfa0299114a09ce0011c',
      },
      'linux/arm64': {
        artifact_id: 'sha256:27d3fc8772440fa0661dafcc445025ecd2c7fb8aebec75db4f94f1fcb849cd0f',
      },
    },
  },
  fullweb: {
    manifest_sha256: `sha256:${'3'.repeat(64)}`,
    index_html_sha256: `sha256:${'4'.repeat(64)}`,
    asset_count: 12,
  },
  api_contract: { sha256: `sha256:${'c'.repeat(64)}` },
  compose: {
    filename: 'docker-compose.v2-embedded.yml',
    sha256: v2ComposeDigest,
    size: Buffer.byteLength(v2ComposeContent, 'utf8'),
  },
  images: {
    slim: {
      repository: 'seakee/cpamp',
      tag: v2DockerRoleTag(v2Tag, 'slim'),
      image_ref: `seakee/cpamp:2.0.0-beta.1@sha256:${'5'.repeat(64)}`,
      manifest_digest: `sha256:${'5'.repeat(64)}`,
      platforms: {
        'linux/amd64': {
          manifest_digest: `sha256:${'5'.repeat(63)}1`,
          image_config_digest: `sha256:${'7'.repeat(64)}`,
          binary_sha256: `sha256:${'8'.repeat(64)}`,
          release_provenance_sha256: `sha256:${'9'.repeat(64)}`,
        },
        'linux/arm64': {
          manifest_digest: `sha256:${'5'.repeat(63)}2`,
          image_config_digest: `sha256:${'7'.repeat(63)}2`,
          binary_sha256: `sha256:${'8'.repeat(63)}2`,
          release_provenance_sha256: `sha256:${'9'.repeat(63)}2`,
        },
      },
    },
    full: {
      repository: 'seakee/cpamp',
      tag: v2DockerRoleTag(v2Tag, 'full'),
      image_ref: `seakee/cpamp:2.0.0-beta.1-full@sha256:${'6'.repeat(64)}`,
      manifest_digest: `sha256:${'6'.repeat(64)}`,
      platforms: {
        'linux/amd64': {
          manifest_digest: `sha256:${'6'.repeat(63)}1`,
          image_config_digest: `sha256:${'a'.repeat(64)}`,
          binary_sha256: `sha256:${'8'.repeat(63)}3`,
          release_provenance_sha256: `sha256:${'b'.repeat(64)}`,
        },
        'linux/arm64': {
          manifest_digest: `sha256:${'6'.repeat(63)}2`,
          image_config_digest: `sha256:${'a'.repeat(63)}2`,
          binary_sha256: `sha256:${'8'.repeat(63)}4`,
          release_provenance_sha256: `sha256:${'b'.repeat(63)}2`,
        },
      },
    },
  },
});
const v2Notes = () =>
  '<!-- cpamp-update\n' +
  JSON.stringify({
    summary: { zh: '更新', en: 'Update', ja: 'アップデート' },
    update: {
      breaking: true,
      migration_required: true,
      minimum_direct_upgrade_version: 'v1.14.10',
      upgrade_guide_url: `https://github.com/cpamp-hq/cpamp/releases/tag/${v2Tag}`,
    },
    compatibility: { minimum_cpa_version: 'v8.1.29' },
  }) +
  '\n-->';
const makeV2ReleaseFixture = () => {
  const directory = mkdtempSync(path.join(tmpdir(), 'cpamp-v2-published-release-'));
  temporaryDirectories.push(directory);
  const nativeDirectory = path.join(directory, 'native');
  mkdirSync(nativeDirectory);
  const info = generateReleaseInfo(v2Tag, v2SourceCommit, v2Notes(), {
    dryRun: true,
    allowV2Beta: true,
    pairing: v2PairingRecord(),
  });
  writeFileSync(path.join(directory, 'release-info.json'), JSON.stringify(info, null, 2));
  for (const name of expectedReleaseAssetNames(v2Tag, { dryRun: true, allowV2Beta: true })) {
    if (name === 'release-info.json') continue;
    const assetPath = [
      'management.html',
      'checksums.txt',
      'docker-compose.v2-embedded.yml',
      'embedded-release-pairing.json',
    ].includes(name)
      ? path.join(directory, name)
      : path.join(nativeDirectory, name);
    writeFileSync(
      assetPath,
      name === 'embedded-release-pairing.json'
        ? JSON.stringify(v2PairingRecord())
        : name === 'docker-compose.v2-embedded.yml'
          ? v2ComposeContent
          : `${name}\n`
    );
  }
  return directory;
};
const v2Release = ({ assets, overrides = {} }) => ({
  tag_name: v2Tag,
  draft: false,
  prerelease: true,
  immutable: true,
  published_at: '2026-11-06T00:00:00Z',
  body: '# v2 Beta\n',
  assets: assets.map(publishedAsset),
  ...overrides,
});

describe('v2 beta published release verification', () => {
  const checksummedFixture = () => {
    const assetsDir = makeV2ReleaseFixture();
    const assets = buildExpectedReleaseAssets(assetsDir, v2Tag, { dryRun: true, allowV2Beta: true });
    writeFileSync(
      path.join(assetsDir, 'checksums.txt'),
      assets
        .filter(({ name }) => name !== 'checksums.txt')
        .map(
          ({ filePath, digest }) =>
            `${digest.slice(7)}  ${path.relative(assetsDir, filePath).replaceAll('\\', '/')}\n`
        )
        .join('')
    );
    return assetsDir;
  };

  it('verifies seven local assets and all six checksums in both dry-run and real-publish modes', () => {
    const assetsDir = checksummedFixture();
    expect(verifyLocalReleaseAssets({ tag: v2Tag, assetsDir, dryRun: true, allowV2Beta: true }))
      .toMatchObject({ mode: 'assets', expectedAssets: 7, complete: true });
    expect(verifyLocalReleaseAssets({ tag: v2Tag, assetsDir, dryRun: false, allowV2Beta: true }))
      .toMatchObject({ mode: 'assets', expectedAssets: 7, complete: true });
    expect(() => verifyLocalReleaseAssets({ tag: v2Tag, assetsDir })).toThrow(/fail-closed/);
    expect(() =>
      verifyLocalReleaseAssets({
        tag: v2Tag,
        assetsDir,
        dryRun: false,
        allowV2Beta: true,
        allowEphemeralSlotKey: true,
      })
    ).toThrow(/requires dryRun === true/);
    writeFileSync(path.join(assetsDir, 'management.html'), 'changed panel bytes');
    expect(() => verifyLocalReleaseAssets({ tag: v2Tag, assetsDir, dryRun: true, allowV2Beta: true })).toThrow(/checksums/);
  });

  it.each(['duplicate', 'missing', 'extra', 'invalid'])('requires an exact checksum list: %s', (change) => {
    const assetsDir = checksummedFixture();
    const checksumPath = path.join(assetsDir, 'checksums.txt');
    const lines = readFileSync(checksumPath, 'utf8').trimEnd().split('\n');
    if (change === 'duplicate') lines.push(lines[0]);
    if (change === 'missing') lines.pop();
    if (change === 'extra') lines.push(`${'a'.repeat(64)}  stable-version.txt`);
    if (change === 'invalid') lines[0] = `${'a'.repeat(64)}  ../management.html`;
    writeFileSync(checksumPath, lines.join('\n') + '\n');
    expect(() => verifyLocalReleaseAssets({ tag: v2Tag, assetsDir, dryRun: true, allowV2Beta: true })).toThrow(/checksums/);
  });

  it('rejects checksum entries whose relative path disagrees with the discovered asset path', () => {
    // (a) Root asset management.html erroneously given a native/ prefix.
    const rootWithNativePrefix = checksummedFixture();
    const checksumPathA = path.join(rootWithNativePrefix, 'checksums.txt');
    writeFileSync(
      checksumPathA,
      readFileSync(checksumPathA, 'utf8').replace('  management.html\n', '  native/management.html\n')
    );
    expect(() =>
      verifyLocalReleaseAssets({
        tag: v2Tag,
        assetsDir: rootWithNativePrefix,
        dryRun: true,
        allowV2Beta: true,
      })
    ).toThrow(/checksums/);

    // (b1) Native asset in native/ subdirectory missing the native/ prefix in checksums.txt.
    const nativeMissingPrefix = checksummedFixture();
    const nativeFilename = `cpamp-native-v2_${v2Tag}_linux_amd64.tar.gz`;
    const checksumPathB1 = path.join(nativeMissingPrefix, 'checksums.txt');
    writeFileSync(
      checksumPathB1,
      readFileSync(checksumPathB1, 'utf8').replace(
        `  native/${nativeFilename}\n`,
        `  ${nativeFilename}\n`
      )
    );
    expect(() =>
      verifyLocalReleaseAssets({
        tag: v2Tag,
        assetsDir: nativeMissingPrefix,
        dryRun: true,
        allowV2Beta: true,
      })
    ).toThrow(/checksums/);

    // (b2) Native asset placed at root directory but listed with native/ prefix in checksums.txt.
    const nativeAtRootWithPrefix = checksummedFixture();
    const stagedNativePath = path.join(nativeAtRootWithPrefix, 'native', nativeFilename);
    writeFileSync(
      path.join(nativeAtRootWithPrefix, nativeFilename),
      readFileSync(stagedNativePath)
    );
    rmSync(stagedNativePath);
    expect(() =>
      verifyLocalReleaseAssets({
        tag: v2Tag,
        assetsDir: nativeAtRootWithPrefix,
        dryRun: true,
        allowV2Beta: true,
      })
    ).toThrow(/checksums/);
  });

  it.each([['--dry-run', '--allow-v2-beta'], ['--dry-run', 'true', '--allow-v2-beta', 'true']])(
    'accepts bare and valued boolean flags for local assets: %j', (...flags) => {
      const result = execFileSync(process.execPath, [
        fileURLToPath(new URL('../bin/release/verify-published-release.mjs', import.meta.url)),
        '--tag', v2Tag, '--mode', 'assets', '--assets-dir', checksummedFixture(), ...flags,
      ], { encoding: 'utf8' });
      expect(JSON.parse(result)).toMatchObject({ mode: 'assets', complete: true, expectedAssets: 7 });
    }
  );

  it('writes --result-path in --mode assets and validates flat downloaded release bundles', () => {
    const flatDir = mkdtempSync(path.join(tmpdir(), 'cpamp-flat-v2-bundle-'));
    temporaryDirectories.push(flatDir);
    const sourceDir = makeV2ReleaseFixture();
    const nativeNames = [
      `cpamp-native-v2_${v2Tag}_linux_amd64.tar.gz`,
      `cpamp-native-v2_${v2Tag}_linux_arm64.tar.gz`,
    ];
    const assetNames = [
      ...nativeNames,
      'management.html',
      'docker-compose.v2-embedded.yml',
      'embedded-release-pairing.json',
      'release-info.json',
    ];
    const checksumLines = [];
    for (const name of assetNames) {
      const src = nativeNames.includes(name)
        ? path.join(sourceDir, 'native', name)
        : path.join(sourceDir, name);
      const bytes = readFileSync(src);
      writeFileSync(path.join(flatDir, name), bytes);
      checksumLines.push(`${createHash('sha256').update(bytes).digest('hex')}  ${name}\n`);
    }
    writeFileSync(path.join(flatDir, 'checksums.txt'), checksumLines.join(''));
    const reportPath = path.join(flatDir, '..', `report-${Date.now()}.json`);
    try {
      const stdout = execFileSync(
        process.execPath,
        [
          fileURLToPath(new URL('../bin/release/verify-published-release.mjs', import.meta.url)),
          '--tag',
          v2Tag,
          '--mode',
          'assets',
          '--assets-dir',
          flatDir,
          '--dry-run',
          '--allow-v2-beta',
          '--result-path',
          reportPath,
        ],
        { encoding: 'utf8' }
      );
      const parsedStdout = JSON.parse(stdout);
      const parsedReport = JSON.parse(readFileSync(reportPath, 'utf8'));
      expect(parsedReport).toEqual(parsedStdout);
      expect(parsedReport).toMatchObject({ mode: 'assets', complete: true, expectedAssets: 7 });
      // Every checksum line uses flat published basename (no native/ prefix)
      for (const line of readFileSync(path.join(flatDir, 'checksums.txt'), 'utf8').trimEnd().split('\n')) {
        expect(line).not.toContain('native/');
      }
    } finally {
      rmSync(reportPath, { force: true });
    }
  });

  it('accepts the exact v2 asset set published as a GitHub Prerelease', () => {
    const assets = buildExpectedReleaseAssets(makeV2ReleaseFixture(), v2Tag, {
      dryRun: true,
      allowV2Beta: true,
    });
    expect(assets.map(({ name }) => name)).toEqual(
      expectedReleaseAssetNames(v2Tag, { dryRun: true, allowV2Beta: true })
    );
    expect(assets).toHaveLength(7);
    expect(assets.map(({ name }) => name)).toContain('docker-compose.v2-embedded.yml');
    expect(assets.map(({ name }) => name)).toContain(
      `cpamp-native-v2_${v2Tag}_linux_amd64.tar.gz`
    );
    expect(assets.map(({ name }) => name)).toContain(
      `cpamp-native-v2_${v2Tag}_linux_arm64.tar.gz`
    );
    expect(() =>
      verifyPublishedRelease({
        release: v2Release({ assets }),
        tag: v2Tag,
        prerelease: true,
        body: '# v2 Beta\n',
        assets,
      })
    ).toThrow(/fail-closed/);
    expect(
      verifyPublishedRelease({
        release: v2Release({ assets }),
        tag: v2Tag,
        prerelease: true,
        body: '# v2 Beta\n',
        assets,
        dryRun: true,
        allowV2Beta: true,
      })
    ).toEqual({
      expectedAssets: 7,
      publishedAssets: 7,
      missingAssets: [],
      complete: true,
      immutable: true,
    });
  });

  it('requires a Prerelease that never becomes GitHub Latest', () => {
    const assets = buildExpectedReleaseAssets(makeV2ReleaseFixture(), v2Tag, {
      dryRun: true,
      allowV2Beta: true,
    });
    const verify = (release, prerelease) =>
      verifyPublishedRelease({
        release,
        tag: v2Tag,
        prerelease,
        body: '# v2 Beta\n',
        assets,
        dryRun: true,
        allowV2Beta: true,
      });
    expect(() => verify(v2Release({ assets, overrides: { prerelease: false } }), false)).toThrow(
      /GitHub Prerelease/
    );
    expect(() => verify(v2Release({ assets, overrides: { make_latest: 'true' } }), true)).toThrow(
      /must not be made Latest/
    );
  });

  it('rejects stable-version.txt and 1.x or cross-platform native packages', () => {
    const directory = makeV2ReleaseFixture();
    writeFileSync(path.join(directory, 'stable-version.txt'), 'v1.14.10\n');
    expect(() =>
      buildExpectedReleaseAssets(directory, v2Tag, { dryRun: true, allowV2Beta: true })
    ).toThrow(/unexpected assets: stable-version.txt/);

    const legacy = makeV2ReleaseFixture();
    writeFileSync(
      path.join(legacy, 'native', `cpa-manager-plus_${v2Tag}_darwin_arm64.tar.gz`),
      'x\n'
    );
    expect(() =>
      buildExpectedReleaseAssets(legacy, v2Tag, { dryRun: true, allowV2Beta: true })
    ).toThrow(/unexpected assets/);

    const crossPlatform = makeV2ReleaseFixture();
    writeFileSync(
      path.join(crossPlatform, 'native', `cpamp-native-v2_${v2Tag}_linux_386.tar.gz`),
      'x\n'
    );
    expect(() =>
      buildExpectedReleaseAssets(crossPlatform, v2Tag, { dryRun: true, allowV2Beta: true })
    ).toThrow(/unexpected assets/);
  });

  it('rejects a schema_version 1 release-info.json inside the v2 asset set', () => {
    const directory = makeV2ReleaseFixture();
    writeFileSync(
      path.join(directory, 'release-info.json'),
      JSON.stringify(
        generateReleaseInfo(
          'v1.14.10',
          'a'.repeat(40),
          '<!-- cpamp-update\n' +
            JSON.stringify({
              summary: { zh: '更新', en: 'Update' },
              update: {
                breaking: false,
                migration_required: false,
                minimum_direct_upgrade_version: null,
                upgrade_guide_url:
                  'https://github.com/seakee/CPA-Manager-Plus/releases/tag/v1.14.10',
              },
              compatibility: { minimum_cpa_version: null },
            }) +
            '\n-->'
        )
      )
    );
    expect(() =>
      buildExpectedReleaseAssets(directory, v2Tag, { dryRun: true, allowV2Beta: true })
    ).toThrow(/schema_version 2/);
  });

  it('requires management.html and the embedded compose asset', () => {
    for (const missing of [
      'management.html',
      'docker-compose.v2-embedded.yml',
      'embedded-release-pairing.json',
    ]) {
      const directory = makeV2ReleaseFixture();
      rmSync(path.join(directory, missing));
      expect(() =>
        buildExpectedReleaseAssets(directory, v2Tag, { dryRun: true, allowV2Beta: true })
      ).toThrow(new RegExp(`Missing expected v2 release asset: ${missing.replaceAll('.', '\\.')}`));
    }
  });

  it('rejects a tampered compose file or pairing record', () => {
    const composeDir = makeV2ReleaseFixture();
    writeFileSync(path.join(composeDir, 'docker-compose.v2-embedded.yml'), 'services: {}\n');
    expect(() =>
      buildExpectedReleaseAssets(composeDir, v2Tag, { dryRun: true, allowV2Beta: true })
    ).toThrow(/compose asset digest does not match release info/);

    const pairingDir = makeV2ReleaseFixture();
    const tamperedPairing = v2PairingRecord();
    tamperedPairing.fullweb.manifest_sha256 = `sha256:${'9'.repeat(64)}`;
    writeFileSync(
      path.join(pairingDir, 'embedded-release-pairing.json'),
      JSON.stringify(tamperedPairing)
    );
    expect(() =>
      buildExpectedReleaseAssets(pairingDir, v2Tag, { dryRun: true, allowV2Beta: true })
    ).toThrow(/Full Web digest does not match release info/);

    const imageDir = makeV2ReleaseFixture();
    const renamedImage = v2PairingRecord();
    renamedImage.images.slim.manifest_digest = `sha256:${'c'.repeat(64)}`;
    renamedImage.images.slim.image_ref = `seakee/cpamp:2.0.0-beta.1@${renamedImage.images.slim.manifest_digest}`;
    writeFileSync(
      path.join(imageDir, 'embedded-release-pairing.json'),
      JSON.stringify(renamedImage)
    );
    expect(() =>
      buildExpectedReleaseAssets(imageDir, v2Tag, { dryRun: true, allowV2Beta: true })
    ).toThrow(/slim digest does not match release info/);
  });

  it('ignores release-notes.md like 1.x but rejects unexpected subdirectories', () => {
    const directory = makeV2ReleaseFixture();
    writeFileSync(path.join(directory, 'release-notes.md'), '# reviewed notes\n');
    expect(
      buildExpectedReleaseAssets(directory, v2Tag, { dryRun: true, allowV2Beta: true }).map(
        ({ name }) => name
      )
    ).toEqual(expectedReleaseAssetNames(v2Tag, { dryRun: true, allowV2Beta: true }));

    const nested = makeV2ReleaseFixture();
    mkdirSync(path.join(nested, 'extra'));
    expect(() =>
      buildExpectedReleaseAssets(nested, v2Tag, { dryRun: true, allowV2Beta: true })
    ).toThrow(/Unexpected v2 release asset directory: extra/);
  });

  it('requires --allow-v2-beta on the verification CLI and supports both dry-run and real v2 Beta modes', () => {
    const assetsDir = makeV2ReleaseFixture();
    const assets = buildExpectedReleaseAssets(assetsDir, v2Tag, {
      dryRun: false,
      allowV2Beta: true,
    });
    const directory = mkdtempSync(path.join(tmpdir(), 'cpamp-v2-cli-'));
    temporaryDirectories.push(directory);
    const releaseJson = path.join(directory, 'release.json');
    writeFileSync(releaseJson, JSON.stringify(v2Release({ assets })));
    const bodyPath = path.join(directory, 'body.md');
    writeFileSync(bodyPath, '# v2 Beta\n');
    const script = fileURLToPath(
      new URL('../bin/release/verify-published-release.mjs', import.meta.url)
    );
    const baseArgs = [
      script,
      '--tag',
      v2Tag,
      '--release-json',
      releaseJson,
      '--body-path',
      bodyPath,
      '--prerelease',
      'true',
      '--mode',
      'metadata',
    ];
    const env = { ...process.env };
    delete env.DRY_RUN;

    expect(() =>
      execFileSync(process.execPath, baseArgs, {
        env,
        stdio: 'pipe',
      })
    ).toThrow(/v2 release verification is fail-closed/);

    // Live v2 Stable CLI verification requires --allow-v2-beta and supports two-phase make_latest checks.
    const stableRelease = v2Release({
      assets: expectedReleaseAssetNames('v2.0.0', { allowV2Beta: true, dryRun: false }).map(
        (name) => ({
          name,
          state: 'uploaded',
          size: 16,
          digest: `sha256:${'a'.repeat(64)}`,
        })
      ),
      overrides: { id: 200, tag_name: 'v2.0.0', prerelease: false, body: '# v2 Stable\n' },
    });
    const stableReleaseJson = path.join(directory, 'stable-release.json');
    writeFileSync(stableReleaseJson, JSON.stringify(stableRelease));
    const stableBodyPath = path.join(directory, 'stable-body.md');
    writeFileSync(stableBodyPath, '# v2 Stable\n');
    const v1LatestJson = path.join(directory, 'v1-latest.json');
    writeFileSync(
      v1LatestJson,
      JSON.stringify({ id: 114, tag_name: 'v1.14.10', draft: false, prerelease: false })
    );
    const v2LatestJson = path.join(directory, 'v2-latest.json');
    writeFileSync(
      v2LatestJson,
      JSON.stringify({ id: 200, tag_name: 'v2.0.0', draft: false, prerelease: false })
    );
    // Unqualified v2 Stable stays fail-closed.
    expect(() =>
      execFileSync(
        process.execPath,
        [script, '--tag', 'v2.0.0', '--release-json', stableReleaseJson, '--body-path', stableBodyPath, '--prerelease', 'false', '--mode', 'metadata'],
        { env, stdio: 'pipe' }
      )
    ).toThrow(/--allow-v2-beta is required/);
    // Phase 1 (--expected-make-latest false): succeeds while Latest is still v1.14.10, fails if Latest already moved.
    const stablePhase1 = execFileSync(
      process.execPath,
      [
        script,
        '--tag',
        'v2.0.0',
        '--release-json',
        stableReleaseJson,
        '--latest-release-json',
        v1LatestJson,
        '--body-path',
        stableBodyPath,
        '--prerelease',
        'false',
        '--expected-make-latest',
        'false',
        '--mode',
        'metadata',
        '--allow-v2-beta',
        'true',
      ],
      { env, stdio: 'pipe' }
    ).toString();
    expect(stablePhase1).toContain('9/9');
    expect(() =>
      execFileSync(
        process.execPath,
        [
          script,
          '--tag',
          'v2.0.0',
          '--release-json',
          stableReleaseJson,
          '--latest-release-json',
          v2LatestJson,
          '--body-path',
          stableBodyPath,
          '--prerelease',
          'false',
          '--expected-make-latest',
          'false',
          '--mode',
          'metadata',
          '--allow-v2-beta',
          'true',
        ],
        { env, stdio: 'pipe' }
      )
    ).toThrow(/must not be GitHub Latest before Phase 2 promotion/);
    // Phase 2 (--expected-make-latest true): succeeds when Latest matches v2.0.0, fails when Latest is still v1.14.10.
    const stablePhase2 = execFileSync(
      process.execPath,
      [
        script,
        '--tag',
        'v2.0.0',
        '--release-json',
        stableReleaseJson,
        '--latest-release-json',
        v2LatestJson,
        '--body-path',
        stableBodyPath,
        '--prerelease',
        'false',
        '--expected-make-latest',
        'true',
        '--mode',
        'metadata',
        '--allow-v2-beta',
        'true',
      ],
      { env, stdio: 'pipe' }
    ).toString();
    expect(stablePhase2).toContain('9/9');
    expect(() =>
      execFileSync(
        process.execPath,
        [
          script,
          '--tag',
          'v2.0.0',
          '--release-json',
          stableReleaseJson,
          '--latest-release-json',
          v1LatestJson,
          '--body-path',
          stableBodyPath,
          '--prerelease',
          'false',
          '--expected-make-latest',
          'true',
          '--mode',
          'metadata',
          '--allow-v2-beta',
          'true',
        ],
        { env, stdio: 'pipe' }
      )
    ).toThrow(/GitHub Latest did not advance to v2 Stable v2\.0\.0/);

    // Live RC verification passes with --allow-v2-beta for metadata and draft modes.
    const rcRelease = v2Release({
      assets: expectedReleaseAssetNames('v2.0.0-rc.1', { allowV2Beta: true, dryRun: false }).map(
        (name) => ({
          name,
          state: 'uploaded',
          size: 16,
          digest: `sha256:${'a'.repeat(64)}`,
        })
      ),
      overrides: { tag_name: 'v2.0.0-rc.1', body: '# v2 RC\n' },
    });
    const rcReleaseJson = path.join(directory, 'rc-release.json');
    writeFileSync(rcReleaseJson, JSON.stringify(rcRelease));
    const rcBodyPath = path.join(directory, 'rc-body.md');
    writeFileSync(rcBodyPath, '# v2 RC\n');
    const rcMetadata = execFileSync(
      process.execPath,
      [
        script,
        '--tag',
        'v2.0.0-rc.1',
        '--release-json',
        rcReleaseJson,
        '--body-path',
        rcBodyPath,
        '--prerelease',
        'true',
        '--mode',
        'metadata',
        '--allow-v2-beta',
        'true',
      ],
      { env, stdio: 'pipe' }
    ).toString();
    expect(rcMetadata).toContain('9/9');
    // Live RC verification without --allow-v2-beta stays fail-closed.
    expect(() =>
      execFileSync(
        process.execPath,
        [
          script,
          '--tag',
          'v2.0.0-rc.1',
          '--release-json',
          rcReleaseJson,
          '--body-path',
          rcBodyPath,
          '--prerelease',
          'true',
          '--mode',
          'metadata',
        ],
        { env, stdio: 'pipe' }
      )
    ).toThrow(/--allow-v2-beta is required/);

    expect(() =>
      execFileSync(
        process.execPath,
        [...baseArgs, '--allow-v2-beta', 'true', '--allow-ephemeral-slot-key'],
        { env, stdio: 'pipe' }
      )
    ).toThrow(/--allow-ephemeral-slot-key requires --dry-run/);


    // Inherited DRY_RUN=true in env must never authorize --allow-ephemeral-slot-key without explicit CLI --dry-run.
    expect(() =>
      execFileSync(
        process.execPath,
        [...baseArgs, '--allow-v2-beta', 'true', '--allow-ephemeral-slot-key'],
        { env: { ...env, DRY_RUN: 'true' }, stdio: 'pipe' }
      )
    ).toThrow(/--allow-ephemeral-slot-key requires --dry-run/);
    const liveMetadataStdout = execFileSync(
      process.execPath,
      [...baseArgs, '--allow-v2-beta', 'true'],
      { env, stdio: 'pipe' }
    ).toString();
    expect(liveMetadataStdout).toContain('7/7');

    const livePublishedStdout = execFileSync(
      process.execPath,
      [
        script,
        '--tag',
        v2Tag,
        '--assets-dir',
        assetsDir,
        '--release-json',
        releaseJson,
        '--body-path',
        bodyPath,
        '--prerelease',
        'true',
        '--mode',
        'published',
        '--allow-v2-beta',
        'true',
      ],
      { env, stdio: 'pipe' }
    ).toString();
    expect(livePublishedStdout).toContain('7/7');

    const dryRunStdout = execFileSync(
      process.execPath,
      [...baseArgs, '--allow-v2-beta', 'true', '--dry-run', 'true'],
      { env, stdio: 'pipe' }
    ).toString();
    expect(dryRunStdout).toContain('7/7');
  });

  it('never reports an incomplete or mutated v2 asset set as complete', () => {
    const assets = buildExpectedReleaseAssets(makeV2ReleaseFixture(), v2Tag, {
      dryRun: true,
      allowV2Beta: true,
    });
    const base = {
      tag: v2Tag,
      prerelease: true,
      body: '# v2 Beta\n',
      dryRun: true,
      allowV2Beta: true,
    };
    expect(verifyPublishedRelease({ ...base, release: v2Release({ assets }), assets })).toEqual({
      expectedAssets: 7,
      publishedAssets: 7,
      missingAssets: [],
      complete: true,
      immutable: true,
    });
    const native = assets.find(({ name }) => name.includes('_linux_amd64'));
    const extra = { name: 'stable-version.txt', size: 3, digest: `sha256:${'a'.repeat(64)}` };
    const cases = [
      { expected: [], published: [], error: /asset set mismatch/ },
      {
        expected: assets.filter(({ name }) => name !== 'docker-compose.v2-embedded.yml'),
        published: assets.filter(({ name }) => name !== 'docker-compose.v2-embedded.yml'),
        error: /asset set mismatch/,
      },
      {
        expected: assets,
        published: assets.filter(({ name }) => name !== 'management.html'),
        error: /asset set mismatch/,
      },
      { expected: [...assets, native], published: [...assets, native], error: /duplicate/i },
      { expected: [...assets, extra], published: [...assets, extra], error: /stable-version\.txt/ },
    ];
    for (const { expected, published, error } of cases)
      expect(() =>
        verifyPublishedRelease({
          ...base,
          release: v2Release({ assets: published }),
          assets: expected,
        })
      ).toThrow(error);
  });

  it('rejects the missing-asset relaxation for v2 releases and drafts', () => {
    const assets = buildExpectedReleaseAssets(makeV2ReleaseFixture(), v2Tag, {
      dryRun: true,
      allowV2Beta: true,
    });
    const partial = assets.filter(({ name }) => name !== 'management.html');
    const common = {
      tag: v2Tag,
      prerelease: true,
      body: '# v2 Beta\n',
      assets,
      allowMissingAssets: true,
      allowV2Beta: true,
      dryRun: true,
    };
    expect(() =>
      verifyPublishedRelease({
        ...common,
        release: v2Release({ assets: partial, overrides: { immutable: false } }),
      })
    ).toThrow(/does not allow missing assets/);
    expect(() =>
      verifyDraftRelease({
        ...common,
        release: v2Release({
          assets: partial,
          overrides: { draft: true, published_at: null, immutable: false },
        }),
      })
    ).toThrow(/does not allow missing assets/);
  });

  it('limits the v2 dry-run side effect to the local --result-path report', () => {
    const assetsDir = makeV2ReleaseFixture();
    const metadataDir = mkdtempSync(path.join(tmpdir(), 'cpamp-v2-cli-'));
    temporaryDirectories.push(metadataDir);
    const assets = buildExpectedReleaseAssets(assetsDir, v2Tag, {
      dryRun: true,
      allowV2Beta: true,
    });
    const releaseJson = path.join(metadataDir, 'github-release.json');
    writeFileSync(releaseJson, JSON.stringify(v2Release({ assets })));
    const bodyPath = path.join(metadataDir, 'body.md');
    writeFileSync(bodyPath, '# v2 Beta\n');
    const resultPath = path.join(metadataDir, 'result.json');
    const script = fileURLToPath(
      new URL('../bin/release/verify-published-release.mjs', import.meta.url)
    );
    const env = { ...process.env };
    delete env.DRY_RUN;
    const args = [
      script,
      '--tag',
      v2Tag,
      '--release-json',
      releaseJson,
      '--body-path',
      bodyPath,
      '--prerelease',
      'true',
      '--mode',
      'artifact',
      '--assets-dir',
      assetsDir,
      '--allow-v2-beta',
      'true',
      '--dry-run',
      'true',
    ];

    // The only write is the local diagnostic report; no remote call exists in
    // this verifier, and the report is explicitly part of the dry-run contract.
    const stdout = execFileSync(process.execPath, [...args, '--result-path', resultPath], {
      env,
      stdio: 'pipe',
    }).toString();
    expect(stdout).toContain('7/7');
    expect(JSON.parse(readFileSync(resultPath, 'utf8'))).toMatchObject({
      expectedAssets: 7,
      publishedAssets: 7,
      complete: true,
    });

    // The 1.x resume relaxation is never a v2 authorization.
    expect(() =>
      execFileSync(process.execPath, [...args, '--allow-missing-assets', 'true'], {
        env,
        stdio: 'pipe',
      })
    ).toThrow(/does not allow missing assets/);
  });

  const buildSignedSlotBytes = (
    targetTag,
    platform = 'linux/amd64',
    keyPair = generateSlotKeypair('cpamp-dry-run-2026')
  ) => {
    const stageRoot = mkdtempSync(path.join(tmpdir(), 'cpamp-pubstate-stage-'));
    temporaryDirectories.push(stageRoot);
    const writeMember = (rel, body, mode = 0o644) => {
      const full = path.join(stageRoot, rel);
      mkdirSync(path.dirname(full), { recursive: true });
      writeFileSync(full, body);
      chmodSync(full, mode);
    };
    writeMember('bin/cpamp-launcher', '#!/bin/sh\necho launcher\n', 0o755);
    writeMember('bin/cpamp-runtime-supervisor', '#!/bin/sh\necho supervisor\n', 0o755);
    writeMember('bin/cpamp', '#!/bin/sh\necho manager\n', 0o755);
    writeMember('bin/cpamp-ingress', '#!/bin/sh\necho ingress\n', 0o755);
    writeMember(
      'share/cpamp/release/base-abi.json',
      JSON.stringify({ schema_version: 1, base_epoch: 1, platform }) + '\n',
      0o444
    );
    writeMember('share/cpamp/release/fullweb-manifest.json', '{"schemaVersion":1}\n', 0o444);
    writeMember('share/cpamp/release/public-api-transport-contract.json', '{"schemaVersion":1}\n', 0o444);
    writeMember('share/cpamp/runtime/cpa-artifact.json', '{"schemaVersion":1}\n', 0o444);
    writeMember('share/cpamp/runtime/config.seed.yaml', 'port: 8317\n', 0o644);
    writeMember('share/cpamp/runtime/seed-lineage.json', '{"schema_version":1}\n', 0o644);
    writeCompliantSlotLicenses(writeMember);
    const outDir = mkdtempSync(path.join(tmpdir(), `cpamp-slot-out-${targetTag}-`));
    temporaryDirectories.push(outDir);
    const pkg = packageSlotArchive({
      root: stageRoot,
      version: targetTag,
      sourceCommit: v2SourceCommit,
      platform,
      keyId: 'cpamp-dry-run-2026',
      privateKey: keyPair.privateKeyPem,
      publicKeyHex: keyPair.publicKeyHex,
      out: outDir,
    });
    return { bytes: readFileSync(pkg.archivePath), publicKeyHex: keyPair.publicKeyHex, archivePath: pkg.archivePath };
  };

  const makeV2TagFixture = (targetTag, { includeSlot = true, tamperSlotInInfo = false } = {}) => {
    const directory = mkdtempSync(path.join(tmpdir(), `cpamp-${targetTag}-`));
    temporaryDirectories.push(directory);
    const nativeDirectory = path.join(directory, 'native');
    mkdirSync(nativeDirectory);
    const pairing = v2PairingRecord();
    pairing.version = targetTag;
    for (const role of ['slim', 'full']) {
      pairing.images[role].tag = v2DockerRoleTag(targetTag, role);
      pairing.images[role].image_ref =
        `${pairing.images[role].repository}:${pairing.images[role].tag}@${pairing.images[role].manifest_digest}`;
    }
    const slotKeyPair = generateSlotKeypair('cpamp-dry-run-2026');
    const slotFixtures = includeSlot
      ? {
          amd64: {
            name: v2SlotArchiveName(targetTag, 'amd64'),
            platform: 'linux/amd64',
            ...buildSignedSlotBytes(targetTag, 'linux/amd64', slotKeyPair),
          },
          arm64: {
            name: v2SlotArchiveName(targetTag, 'arm64'),
            platform: 'linux/arm64',
            ...buildSignedSlotBytes(targetTag, 'linux/arm64', slotKeyPair),
          },
        }
      : null;
    const slotName = v2SlotArchiveName(targetTag, 'amd64');
    const slotInfo = slotFixtures
      ? {
          assets: ['amd64', 'arm64'].map((arch, index) => ({
            name: slotFixtures[arch].name,
            platform: slotFixtures[arch].platform,
            sha256:
              tamperSlotInInfo && index === 0
                ? `sha256:${'f'.repeat(64)}`
                : `sha256:${createHash('sha256').update(slotFixtures[arch].bytes).digest('hex')}`,
            size: slotFixtures[arch].bytes.length,
            min_base_epoch: 1,
            schema_generation: 1,
          })),
        }
      : undefined;
    const info = generateReleaseInfo(targetTag, v2SourceCommit, v2Notes(), {
      dryRun: true,
      allowV2Beta: true,
      pairing,
      ...(slotInfo ? { slot: slotInfo } : {}),
    });
    const writtenFiles = [];
    const recordAsset = (filePath, contents) => {
      writeFileSync(filePath, contents);
      writtenFiles.push({ filePath, contents });
    };
    recordAsset(path.join(directory, 'release-info.json'), JSON.stringify(info, null, 2));
    for (const name of expectedReleaseAssetNames(targetTag, { dryRun: true, allowV2Beta: true })) {
      if (name === 'release-info.json' || name === 'checksums.txt') continue;
      const assetPath = [
        'management.html',
        'docker-compose.v2-embedded.yml',
        'embedded-release-pairing.json',
      ].includes(name)
        ? path.join(directory, name)
        : path.join(nativeDirectory, name);
      const slotMatch = slotFixtures
        ? Object.values(slotFixtures).find((entry) => entry.name === name)
        : null;
      const body =
        name === 'embedded-release-pairing.json'
          ? JSON.stringify(pairing)
          : name === 'docker-compose.v2-embedded.yml'
            ? v2ComposeContent
            : slotMatch
              ? slotMatch.bytes
              : `${name}\n`;
      recordAsset(assetPath, body);
    }
    if (slotFixtures && targetTag === v2Tag) {
      for (const entry of Object.values(slotFixtures)) {
        recordAsset(path.join(nativeDirectory, entry.name), entry.bytes);
      }
    }
    writeFileSync(
      path.join(directory, 'checksums.txt'),
      writtenFiles
        .map(
          ({ filePath, contents }) =>
            `${createHash('sha256').update(contents).digest('hex')}  ${path
              .relative(directory, filePath)
              .replaceAll('\\', '/')}\n`
        )
        .join('')
    );
    return {
      directory,
      slotName,
      slotPublicKeyHex: slotFixtures ? slotKeyPair.publicKeyHex : undefined,
      slotArchivePath: slotFixtures?.amd64.archivePath,
    };
  };

  it('verifies v2.0.0-beta.2 nine-asset dual-arch releases including distribution.slot binding', () => {
    const beta2Tag = 'v2.0.0-beta.2';
    const { directory, slotName, slotPublicKeyHex, slotArchivePath } = makeV2TagFixture(beta2Tag, { includeSlot: true });
    expect(() =>
      verifyLocalReleaseAssets({
        tag: beta2Tag,
        assetsDir: directory,
        dryRun: true,
        allowV2Beta: true,
        allowEphemeralSlotKey: true,
      })
    ).toThrow(/Ephemeral slot key verification requires --slot-public-key/);
    expect(
      verifyLocalReleaseAssets({
        tag: beta2Tag,
        assetsDir: directory,
        dryRun: true,
        allowV2Beta: true,
        allowEphemeralSlotKey: true,
        slotPublicKeyHex,
      })
    ).toMatchObject({ mode: 'assets', expectedAssets: 9, complete: true });

    const assets = buildExpectedReleaseAssets(directory, beta2Tag, {
      dryRun: true,
      allowV2Beta: true,
      allowEphemeralSlotKey: true,
      slotPublicKeyHex,
    });
    const release = v2Release({
      assets,
      overrides: { tag_name: beta2Tag },
    });
    expect(
      verifyPublishedRelease({
        release,
        tag: beta2Tag,
        prerelease: true,
        body: '# v2 Beta\n',
        assets,
        allowV2Beta: true,
        dryRun: true,
      })
    ).toMatchObject({ expectedAssets: 9, publishedAssets: 9, complete: true });
    expect(
      verifyPublishedReleaseMetadata({
        release,
        tag: beta2Tag,
        prerelease: true,
        body: '# v2 Beta\n',
        allowV2Beta: true,
        dryRun: true,
      })
    ).toMatchObject({ expectedAssets: 9, publishedAssets: 9, complete: true });

    // Reject tampered slot digest in release-info.json
    const { directory: badDigestDir, slotPublicKeyHex: badDigestPubKey } = makeV2TagFixture(beta2Tag, {
      includeSlot: true,
      tamperSlotInInfo: true,
    });
    expect(() =>
      buildExpectedReleaseAssets(badDigestDir, beta2Tag, {
        dryRun: true,
        allowV2Beta: true,
        allowEphemeralSlotKey: true,
        slotPublicKeyHex: badDigestPubKey,
      })
    ).toThrow(/slot asset digest does not match/);
    // Reject bit-flipped Ed25519 signature in ephemeral cpamp-dry-run-2026 slot archive
    const bitFlipExtractDir = mkdtempSync(path.join(tmpdir(), 'cpamp-pubstate-bitflip-'));
    temporaryDirectories.push(bitFlipExtractDir);
    execFileSync('tar', ['-xzf', slotArchivePath, '-C', bitFlipExtractDir]);
    const bitFlipSigPath = path.join(bitFlipExtractDir, 'slot-manifest.json.sig');
    chmodSync(bitFlipSigPath, 0o644);
    const bitFlipSigObj = JSON.parse(readFileSync(bitFlipSigPath, 'utf8'));
    const bitFlipSigBytes = Buffer.from(bitFlipSigObj.signature, 'base64');
    bitFlipSigBytes[0] ^= 0x01;
    bitFlipSigObj.signature = bitFlipSigBytes.toString('base64');
    writeFileSync(bitFlipSigPath, JSON.stringify(bitFlipSigObj, null, 2) + '\n');
    chmodSync(bitFlipSigPath, 0o444);
    const bitFlipArchiveDir = mkdtempSync(path.join(tmpdir(), 'cpamp-pubstate-bitflip-out-'));
    temporaryDirectories.push(bitFlipArchiveDir);
    const bitFlipArchivePath = path.join(bitFlipArchiveDir, slotName);
    execFileSync('tar', ['-czf', bitFlipArchivePath, '-C', bitFlipExtractDir, '.']);
    execFileSync('chmod', ['-R', 'u+rwX', bitFlipExtractDir]);
    const bitFlipBytes = readFileSync(bitFlipArchivePath);
    const bitFlipInfo = JSON.parse(readFileSync(path.join(directory, 'release-info.json'), 'utf8'));
    bitFlipInfo.distribution.slot.assets[0].sha256 = `sha256:${createHash('sha256').update(bitFlipBytes).digest('hex')}`;
    bitFlipInfo.distribution.slot.assets[0].size = bitFlipBytes.length;
    const bitFlipDir = mkdtempSync(path.join(tmpdir(), 'cpamp-pubstate-bitflip-dir-'));
    temporaryDirectories.push(bitFlipDir);
    execFileSync('cp', ['-R', `${directory}/.`, bitFlipDir]);
    writeFileSync(path.join(bitFlipDir, 'release-info.json'), JSON.stringify(bitFlipInfo, null, 2));
    writeFileSync(path.join(bitFlipDir, 'native', slotName), bitFlipBytes);
    const bitFlipChecksums = readFileSync(path.join(bitFlipDir, 'checksums.txt'), 'utf8')
      .trimEnd()
      .split('\n')
      .map((line) => {
        const rel = line.slice(66);
        const abs = path.join(bitFlipDir, rel);
        return `${createHash('sha256').update(readFileSync(abs)).digest('hex')}  ${rel}\n`;
      })
      .join('');
    writeFileSync(path.join(bitFlipDir, 'checksums.txt'), bitFlipChecksums);
    expect(() =>
      verifyLocalReleaseAssets({
        tag: beta2Tag,
        assetsDir: bitFlipDir,
        dryRun: true,
        allowV2Beta: true,
        allowEphemeralSlotKey: true,
        slotPublicKeyHex,
      })
    ).toThrow(/signature verification failed/);

    // Reject missing slot asset on disk in beta.2
    rmSync(path.join(directory, 'native', slotName));
    expect(() =>
      buildExpectedReleaseAssets(directory, beta2Tag, {
        dryRun: true,
        allowV2Beta: true,
        allowEphemeralSlotKey: true,
        slotPublicKeyHex,
      })
    ).toThrow(/Missing expected v2 release asset/);

    // Modifying 1 byte inside bin/cpamp without re-signing slot-manifest.json
    // must fail verifyLocalReleaseAssets even when release-info.json & checksums.txt match the re-gzipped archive
    const modTar = Buffer.from(gunzipSync(readFileSync(slotArchivePath)));
    let offset = 0;
    let flipped = false;
    while (offset + 512 <= modTar.length) {
      const hdr = modTar.subarray(offset, offset + 512);
      if (hdr.every((b) => b === 0)) break;
      const name = hdr.subarray(0, 100).toString('utf8').replace(/\0.*$/, '');
      const size = Number.parseInt(hdr.subarray(124, 136).toString('utf8').replace(/\0.*$/, '').trim() || '0', 8);
      const dataStart = offset + 512;
      if (name === 'bin/cpamp') {
        modTar[dataStart] ^= 0x01;
        flipped = true;
        break;
      }
      offset = dataStart + Math.ceil(size / 512) * 512;
    }
    expect(flipped).toBe(true);
    const modBytes = gzipSync(modTar);
    const modDir = mkdtempSync(path.join(tmpdir(), 'cpamp-pubstate-modbyte-dir-'));
    temporaryDirectories.push(modDir);
    execFileSync('cp', ['-R', `${directory}/.`, modDir]);
    const modInfo = JSON.parse(readFileSync(path.join(modDir, 'release-info.json'), 'utf8'));
    modInfo.distribution.slot.assets[0].sha256 = `sha256:${createHash('sha256').update(modBytes).digest('hex')}`;
    modInfo.distribution.slot.assets[0].size = modBytes.length;
    writeFileSync(path.join(modDir, 'release-info.json'), JSON.stringify(modInfo, null, 2));
    writeFileSync(path.join(modDir, 'native', slotName), modBytes);
    const modChecksums = readFileSync(path.join(modDir, 'checksums.txt'), 'utf8')
      .trimEnd()
      .split('\n')
      .map((line) => {
        const rel = line.slice(66);
        const abs = path.join(modDir, rel);
        return `${createHash('sha256').update(readFileSync(abs)).digest('hex')}  ${rel}\n`;
      })
      .join('');
    writeFileSync(path.join(modDir, 'checksums.txt'), modChecksums);
    expect(() =>
      verifyLocalReleaseAssets({
        tag: beta2Tag,
        assetsDir: modDir,
        dryRun: true,
        allowV2Beta: true,
        allowEphemeralSlotKey: true,
        slotPublicKeyHex,
      })
    ).toThrow(/sha256 mismatch/);
  });

  it('accepts optional 9-asset dual-arch slot publication for v2.0.0-beta.1 and rejects half-wired slot state', () => {
    const { directory, slotName, slotPublicKeyHex } = makeV2TagFixture(v2Tag, { includeSlot: true });
    expect(
      verifyLocalReleaseAssets({
        tag: v2Tag,
        assetsDir: directory,
        dryRun: true,
        allowV2Beta: true,
        allowEphemeralSlotKey: true,
        slotPublicKeyHex,
      })
    ).toMatchObject({ mode: 'assets', expectedAssets: 9, complete: true });
    const assets = buildExpectedReleaseAssets(directory, v2Tag, {
      dryRun: true,
      allowV2Beta: true,
      allowEphemeralSlotKey: true,
      slotPublicKeyHex,
    });
    expect(
      verifyPublishedReleaseMetadata({
        release: v2Release({ assets }),
        tag: v2Tag,
        prerelease: true,
        body: '# v2 Beta\n',
        allowV2Beta: true,
        dryRun: true,
      })
    ).toMatchObject({ expectedAssets: 9, publishedAssets: 9, complete: true });

    // Half-wired: single slot file or both slot files on disk when release-info.json omits distribution.slot
    const sevenFileDir = makeV2ReleaseFixture();
    writeFileSync(path.join(sevenFileDir, 'native', slotName), 'extra-slot\n');
    expect(() =>
      buildExpectedReleaseAssets(sevenFileDir, v2Tag, { dryRun: true, allowV2Beta: true })
    ).toThrow(/Missing expected v2 release asset/);
    writeFileSync(
      path.join(sevenFileDir, 'native', v2SlotArchiveName(v2Tag, 'arm64')),
      'extra-slot-arm64\n'
    );
    expect(() =>
      buildExpectedReleaseAssets(sevenFileDir, v2Tag, { dryRun: true, allowV2Beta: true })
    ).toThrow(/lacks distribution\.slot/);
  });

  it('enforces RC prerelease/non-Latest and Stable non-prerelease + two-phase make_latest contracts across live and dry-run modes', () => {
    // Live RC and Stable asset naming are unlocked through explicit allowV2Beta;
    // allowV2ChannelDryRun without dryRun and non-canonical alpha stay fail-closed.
    for (const tag of ['v2.0.0-rc.1', 'v2.0.0']) {
      expect(
        expectedReleaseAssetNames(tag, {
          allowV2Beta: true,
          dryRun: false,
          nativePlatforms: v2NativePlatforms,
        })
      ).toHaveLength(13);
    }
    expect(() =>
      expectedReleaseAssetNames('v2.0.0-alpha.1', {
        allowV2Beta: true,
        dryRun: false,
      })
    ).toThrow(/only v2\.x\.y-beta\.N, v2\.x\.y-rc\.N, and v2\.x\.y are enabled/);
    expect(() =>
      expectedReleaseAssetNames('v2.0.0', {
        allowV2Beta: true,
        allowV2ChannelDryRun: true,
        dryRun: false,
      })
    ).toThrow(/allowV2ChannelDryRun requires dryRun === true/);
    for (const tag of ['v2.0.0-rc.1', 'v2.0.0']) {
      const names = expectedReleaseAssetNames(tag, {
        allowV2Beta: true,
        allowV2ChannelDryRun: true,
        dryRun: true,
        nativePlatforms: v2NativePlatforms,
      });
      expect(names).toHaveLength(13); // 6 MWN native + 2 slot + management.html + compose + pairing + release-info + checksums
    }

    const makeMinimalRelease = (tag, prerelease, makeLatest = false) => ({
      tag_name: tag,
      draft: false,
      published_at: '2026-12-14T00:00:00Z',
      prerelease,
      make_latest: makeLatest,
      body: `# ${tag}\n`,
      assets: expectedReleaseAssetNames(tag, {
        allowV2Beta: true,
        allowV2ChannelDryRun: true,
        dryRun: true,
        nativePlatforms: v2NativePlatforms,
      }).map((name) => ({
        name,
        state: 'uploaded',
        size: 16,
        digest: `sha256:${'a'.repeat(64)}`,
      })),
    });

    // RC dry-run: must be prerelease and never Latest.
    expect(
      verifyPublishedReleaseMetadata({
        release: makeMinimalRelease('v2.0.0-rc.1', true, false),
        tag: 'v2.0.0-rc.1',
        prerelease: true,
        body: '# v2.0.0-rc.1\n',
        allowV2Beta: true,
        allowV2ChannelDryRun: true,
        dryRun: true,
      })
    ).toMatchObject({ expectedAssets: 13, complete: true });
    expect(() =>
      verifyPublishedReleaseMetadata({
        release: makeMinimalRelease('v2.0.0-rc.1', true, 'true'),
        tag: 'v2.0.0-rc.1',
        prerelease: true,
        body: '# v2.0.0-rc.1\n',
        allowV2Beta: true,
        allowV2ChannelDryRun: true,
        dryRun: true,
      })
    ).toThrow(/must not be made Latest/);
    // GA-02 negative: RC live verification also enforces prerelease/non-Latest in both
    // the draft and publish metadata phases.
    expect(
      verifyPublishedReleaseMetadata({
        release: makeMinimalRelease('v2.0.0-rc.1', true, false),
        tag: 'v2.0.0-rc.1',
        prerelease: true,
        body: '# v2.0.0-rc.1\n',
        allowV2Beta: true,
        dryRun: false,
      })
    ).toMatchObject({ expectedAssets: 13, complete: true });
    expect(() =>
      verifyPublishedReleaseMetadata({
        release: makeMinimalRelease('v2.0.0-rc.1', true, 'true'),
        tag: 'v2.0.0-rc.1',
        prerelease: true,
        body: '# v2.0.0-rc.1\n',
        allowV2Beta: true,
        dryRun: false,
      })
    ).toThrow(/must not be made Latest/);
    expect(() =>
      verifyPublishedReleaseMetadata({
        release: makeMinimalRelease('v2.0.0-rc.1', false, false),
        tag: 'v2.0.0-rc.1',
        prerelease: false,
        body: '# v2.0.0-rc.1\n',
        allowV2Beta: true,
        dryRun: false,
      })
    ).toThrow(/must be published as a GitHub Prerelease/);
    // Draft phase: must be a draft, prerelease, and never Latest.
    const rcAssets = expectedReleaseAssetNames('v2.0.0-rc.1', {
      allowV2Beta: true,
      nativePlatforms: v2NativePlatforms,
    }).map((name) => ({
      name,
      state: 'uploaded',
      size: 16,
      digest: `sha256:${'a'.repeat(64)}`,
    }));
    expect(() =>
      verifyDraftRelease({
        release: makeMinimalRelease('v2.0.0-rc.1', true, false),
        tag: 'v2.0.0-rc.1',
        prerelease: true,
        body: '# v2.0.0-rc.1\n',
        assets: rcAssets,
        allowV2Beta: true,
        dryRun: false,
      })
    ).toThrow(/draft mismatch/);
    expect(() =>
      verifyDraftRelease({
        release: {
          ...makeDraftRelease({ assets: rcAssets }),
          tag_name: 'v2.0.0-rc.1',
          body: '# v2.0.0-rc.1\n',
          make_latest: 'true',
        },
        tag: 'v2.0.0-rc.1',
        prerelease: true,
        body: '# v2.0.0-rc.1\n',
        assets: rcAssets,
        allowV2Beta: true,
        dryRun: false,
      })
    ).toThrow(/must not be made Latest/);
    expect(
      verifyDraftRelease({
        release: {
          ...makeDraftRelease({ assets: rcAssets }),
          tag_name: 'v2.0.0-rc.1',
          body: '# v2.0.0-rc.1\n',
        },
        tag: 'v2.0.0-rc.1',
        prerelease: true,
        body: '# v2.0.0-rc.1\n',
        assets: rcAssets,
        allowV2Beta: true,
        dryRun: false,
      })
    ).toMatchObject({ expectedAssets: 13, complete: true });

    // Stable live + dry-run: must NOT be prerelease, enforces two-phase make_latest,
    // and rejects allowV2ChannelDryRun without dryRun.
    expect(
      verifyPublishedReleaseMetadata({
        release: makeMinimalRelease('v2.0.0', false, 'false'),
        tag: 'v2.0.0',
        prerelease: false,
        body: '# v2.0.0\n',
        expectedMakeLatest: false,
        latestRelease: { id: 114, tag_name: 'v1.14.10', draft: false, prerelease: false },
        allowV2Beta: true,
        dryRun: false,
      })
    ).toMatchObject({ expectedAssets: 13, complete: true });
    expect(() =>
      verifyPublishedReleaseMetadata({
        release: makeMinimalRelease('v2.0.0', false, 'true'),
        tag: 'v2.0.0',
        prerelease: false,
        body: '# v2.0.0\n',
        expectedMakeLatest: false,
        allowV2Beta: true,
        dryRun: false,
      })
    ).toThrow(/must not be made Latest during Phase 1/);
    const promotedRelease = { ...makeMinimalRelease('v2.0.0', false, null), id: 200 };
    delete promotedRelease.make_latest;
    expect(
      verifyPublishedReleaseMetadata({
        release: promotedRelease,
        tag: 'v2.0.0',
        prerelease: false,
        body: '# v2.0.0\n',
        expectedMakeLatest: true,
        latestRelease: { id: 200, tag_name: 'v2.0.0', draft: false, prerelease: false },
        allowV2Beta: true,
        dryRun: false,
      })
    ).toMatchObject({ expectedAssets: 13, complete: true });
    expect(() =>
      verifyPublishedReleaseMetadata({
        release: promotedRelease,
        tag: 'v2.0.0',
        prerelease: false,
        body: '# v2.0.0\n',
        expectedMakeLatest: true,
        allowV2Beta: true,
        dryRun: false,
      })
    ).toThrow(/requires latestRelease or release\.make_latest=true/);
    expect(() =>
      verifyPublishedReleaseMetadata({
        release: { ...makeMinimalRelease('v2.0.0', false, false), id: 200 },
        tag: 'v2.0.0',
        prerelease: false,
        body: '# v2.0.0\n',
        expectedMakeLatest: true,
        latestRelease: { id: 200, tag_name: 'v2.0.0', draft: false, prerelease: false },
        allowV2Beta: true,
        dryRun: false,
      })
    ).toThrow(/was not promoted to GitHub Latest/);
    expect(() =>
      verifyPublishedReleaseMetadata({
        release: makeMinimalRelease('v2.0.0', true, false),
        tag: 'v2.0.0',
        prerelease: true,
        body: '# v2.0.0\n',
        allowV2Beta: true,
        dryRun: false,
      })
    ).toThrow(/must not be published as a GitHub Prerelease/);
    // Draft v2 Stable must have prerelease: false and never make_latest: true.
    const stableAssets = expectedReleaseAssetNames('v2.0.0', {
      allowV2Beta: true,
      nativePlatforms: v2NativePlatforms,
    }).map((name) => ({
      name,
      state: 'uploaded',
      size: 16,
      digest: `sha256:${'a'.repeat(64)}`,
    }));
    expect(
      verifyDraftRelease({
        release: {
          ...makeDraftRelease({ assets: stableAssets }),
          tag_name: 'v2.0.0',
          prerelease: false,
          body: '# v2.0.0\n',
        },
        tag: 'v2.0.0',
        prerelease: false,
        body: '# v2.0.0\n',
        assets: stableAssets,
        allowV2Beta: true,
        dryRun: false,
      })
    ).toMatchObject({ expectedAssets: 13, complete: true });
    expect(() =>
      verifyDraftRelease({
        release: {
          ...makeDraftRelease({ assets: stableAssets }),
          tag_name: 'v2.0.0',
          prerelease: false,
          make_latest: 'true',
          body: '# v2.0.0\n',
        },
        tag: 'v2.0.0',
        prerelease: false,
        body: '# v2.0.0\n',
        assets: stableAssets,
        allowV2Beta: true,
        dryRun: false,
      })
    ).toThrow(/Draft GitHub Release v2\.0\.0 must not be made Latest/);
    // allowV2ChannelDryRun without dryRun stays fail-closed.
    expect(() =>
      verifyPublishedReleaseMetadata({
        release: makeMinimalRelease('v2.0.0', false, 'false'),
        tag: 'v2.0.0',
        prerelease: false,
        body: '# v2.0.0\n',
        allowV2Beta: true,
        allowV2ChannelDryRun: true,
        dryRun: false,
      })
    ).toThrow(/allowV2ChannelDryRun requires dryRun === true/);
    // Unqualified live v2 Stable stays fail-closed through the M3 gate.
    expect(() =>
      verifyPublishedReleaseMetadata({
        release: makeMinimalRelease('v2.0.0', false, 'false'),
        tag: 'v2.0.0',
        prerelease: false,
        body: '# v2.0.0\n',
        allowV2Beta: false,
        dryRun: false,
      })
    ).toThrow(/Gate M3|fail-closed/);
  });
});
