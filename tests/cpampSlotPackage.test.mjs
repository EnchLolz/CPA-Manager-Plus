import { execFileSync } from 'node:child_process';
import { createHash, sign as cryptoSign } from 'node:crypto';
import {
  chmodSync,
  existsSync,
  lstatSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  statSync,
  symlinkSync,
  utimesSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { gunzipSync, gzipSync } from 'node:zlib';
import { afterEach, describe, expect, it } from 'vitest';
import {
  DEFAULT_SLOT_KEY_ID,
  DEFAULT_TRUSTED_SLOT_KEYS,
  TRUSTED_SLOT_PUBLIC_KEYS,
  generateSlotKeypair,
  resolveSlotPublicKeyHex,
  signSlotManifestBytes,
  verifySlotManifestBytes,
} from '../bin/release/cpamp-slot-sign.mjs';
import { packageCpampSlot, packageSlotArchive } from '../bin/release/package-cpamp-slot.mjs';
import {
  extractSlotMetadataFromArchive,
  generateReleaseInfo,
} from '../bin/release/generate-release-info.mjs';
import {
  SLOT_INVENTORY_COMPONENTS,
  buildCompliantSlotLicenseFixture,
  sha256Prefixed,
  writeCompliantSlotLicenses,
} from './helpers/slotLicenseFixture.mjs';

const SIGN_SCRIPT = fileURLToPath(new URL('../bin/release/cpamp-slot-sign.mjs', import.meta.url));
const PACKAGE_SCRIPT = fileURLToPath(new URL('../bin/release/package-cpamp-slot.mjs', import.meta.url));
const LAUNCHER_SLOT_VERIFY_GO = fileURLToPath(
  new URL('../apps/runtime-supervisor/cmd/cpamp-launcher/slot_verify.go', import.meta.url)
);
const SOURCE_COMMIT = 'a'.repeat(40);
const REPO_LICENSE = readFileSync(new URL('../LICENSE', import.meta.url));
const DEFAULT_SLOT_LICENSE_FIXTURE = buildCompliantSlotLicenseFixture();
const SLOT_SOURCE_DEPENDENCY_INVENTORY = DEFAULT_SLOT_LICENSE_FIXTURE.sourceBytes;
const buildSlotThirdPartyInventory = (components = {}, status = 'VERIFIED_LICENSE_COLLECTION') => {
  const base = buildCompliantSlotLicenseFixture({ status });
  const merged = {
    ...base.thirdPartyInventory,
    components: {
      ...base.thirdPartyInventory.components,
      ...components,
    },
  };
  return Buffer.from(JSON.stringify(merged, null, 2) + '\n');
};
const SLOT_THIRD_PARTY_INVENTORY = DEFAULT_SLOT_LICENSE_FIXTURE.thirdPartyInventoryBytes;
const TEMP_DIRS = [];

const makeTempDir = (prefix = 'cpamp-slot-test-') => {
  const dir = mkdtempSync(path.join(tmpdir(), prefix));
  TEMP_DIRS.push(dir);
  return dir;
};

afterEach(() => {
  while (TEMP_DIRS.length > 0) {
    const dir = TEMP_DIRS.pop();
    if (!existsSync(dir)) continue;
    const makeWritable = (target) => {
      const lst = lstatSync(target);
      if (lst.isSymbolicLink() || !lst.isDirectory()) return;
      chmodSync(target, 0o755);
      for (const child of readdirSafe(target)) {
        makeWritable(path.join(target, child));
      }
    };
    makeWritable(dir);
    rmSync(dir, { recursive: true, force: true });
  }
});

import { readdirSync } from 'node:fs';
function readdirSafe(dir) {
  try {
    return readdirSync(dir);
  } catch {
    return [];
  }
}

function parseTarArchive(gzipBytes) {
  expect(gzipBytes[0]).toBe(0x1f);
  expect(gzipBytes[1]).toBe(0x8b);
  // gzip -n sets mtime=0 in bytes 4..7 and clears FNAME flag (0x08) in byte 3.
  expect(gzipBytes.readUInt32LE(4)).toBe(0);
  expect(gzipBytes[3] & 0x08).toBe(0);

  const tarBytes = gunzipSync(gzipBytes);
  const entries = [];
  let offset = 0;
  let paxOverrides = {};

  while (offset + 512 <= tarBytes.length) {
    const header = tarBytes.subarray(offset, offset + 512);
    if (header.every((b) => b === 0)) break;
    const name = header.subarray(0, 100).toString('utf8').replace(/\0.*$/, '');
    const mode = Number.parseInt(header.subarray(100, 108).toString('utf8').replace(/\0.*$/, '').trim(), 8);
    const uid = Number.parseInt(header.subarray(108, 116).toString('utf8').replace(/\0.*$/, '').trim(), 8);
    const gid = Number.parseInt(header.subarray(116, 124).toString('utf8').replace(/\0.*$/, '').trim(), 8);
    const size = Number.parseInt(header.subarray(124, 136).toString('utf8').replace(/\0.*$/, '').trim() || '0', 8);
    const mtime = Number.parseInt(header.subarray(136, 148).toString('utf8').replace(/\0.*$/, '').trim() || '0', 8);
    const typeflag = header.subarray(156, 157).toString('utf8') || '0';
    const uname = header.subarray(265, 297).toString('utf8').replace(/\0.*$/, '');
    const gname = header.subarray(297, 329).toString('utf8').replace(/\0.*$/, '');
    const prefix = header.subarray(345, 500).toString('utf8').replace(/\0.*$/, '');

    const dataStart = offset + 512;
    const dataEnd = dataStart + size;
    const body = Buffer.from(tarBytes.subarray(dataStart, dataEnd));
    offset = dataStart + Math.ceil(size / 512) * 512;

    if (typeflag === 'x') {
      const text = body.toString('utf8');
      for (const line of text.split('\n')) {
        const m = /^\d+ ([^=]+)=(.*)$/.exec(line);
        if (m) paxOverrides[m[1]] = m[2];
      }
      continue;
    }

    const fullName = paxOverrides.path ?? (prefix ? `${prefix}/${name}` : name);
    const resolvedUid = paxOverrides.uid !== undefined ? Number(paxOverrides.uid) : uid;
    const resolvedGid = paxOverrides.gid !== undefined ? Number(paxOverrides.gid) : gid;
    const resolvedMtime = paxOverrides.mtime !== undefined ? Number(paxOverrides.mtime) : mtime;
    paxOverrides = {};

    entries.push({
      name: fullName,
      mode: mode & 0o7777,
      uid: resolvedUid,
      gid: resolvedGid,
      uname,
      gname,
      size,
      mtime: resolvedMtime,
      typeflag,
      body,
    });
  }
  return entries;
}

function stageSlotRoot({ layout = 'docker', version = 'v2.0.0-beta.2', platform = 'linux/amd64', baseEpoch = 1 } = {}) {
  const root = makeTempDir(`cpamp-slot-root-${layout}-`);
  const prefix = layout === 'docker' ? 'usr/local/' : '';

  const writeMember = (rel, content, mode = 0o644) => {
    const abs = path.join(root, prefix + rel);
    mkdirSync(path.dirname(abs), { recursive: true });
    writeFileSync(abs, content);
    chmodSync(abs, mode);
    // Deliberately stamp non-zero mtimes to prove deterministic @0 normalization.
    utimesSync(abs, 1700000000, 1700000000);
    return abs;
  };

  writeMember('bin/cpamp-launcher', '#!/bin/sh\necho launcher\n', 0o755);
  writeMember('bin/cpamp-runtime-supervisor', '#!/bin/sh\necho supervisor\n', 0o755);
  writeMember('bin/cpamp', '#!/bin/sh\necho manager\n', 0o755);
  writeMember('bin/cpamp-ingress', '#!/bin/sh\necho ingress\n', 0o755);
  // Extra CPA binary in full image root must NOT be packaged into control-plane slot.
  writeMember('bin/cli-proxy-api', '#!/bin/sh\necho cpa\n', 0o755);

  writeMember(
    'share/cpamp/provenance.json',
    JSON.stringify(
      {
        schemaVersion: 1,
        role: 'cpamp',
        version,
        sourceCommit: SOURCE_COMMIT,
        platform,
      },
      null,
      2
    ) + '\n',
    0o444
  );
  writeMember(
    'share/cpamp/release/base-abi.json',
    JSON.stringify(
      {
        base_epoch: baseEpoch,
        platform,
        schema_version: 1,
      },
      null,
      2
    ) + '\n',
    0o444
  );
  writeMember('share/cpamp/release/fullweb-manifest.json', '{"schemaVersion":1,"files":[]}\n', 0o444);
  writeMember(
    'share/cpamp/release/public-api-transport-contract.json',
    '{"schemaVersion":1}\n',
    0o444
  );
  writeMember(
    'share/cpamp/runtime/cpa-artifact.json',
    '{"schemaVersion":1,"engine":"cpa","version":"8.1.29"}\n',
    0o444
  );
  writeMember('share/cpamp/runtime/config.seed.yaml', 'port: 8317\n', 0o644);
  writeMember('share/cpamp/runtime/seed-lineage.json', '{"schema_version":1}\n', 0o644);
  writeCompliantSlotLicenses(writeMember);
  return { root, prefix };
}

describe('cpamp-slot-sign and package-cpamp-slot', () => {
  it('exposes the default contract root keyring in lockstep with cpamp-launcher', () => {
    expect(DEFAULT_SLOT_KEY_ID).toBe('cpamp-root-2026-01');
    expect(TRUSTED_SLOT_PUBLIC_KEYS).toBe(DEFAULT_TRUSTED_SLOT_KEYS);
    expect(DEFAULT_TRUSTED_SLOT_KEYS).toEqual({
      'cpamp-root-2026-01': 'c98047b948d5d3d266739effb3f531ee17d9d1c8ea6e6555589d3e0fab7409cc',
    });

    const goSource = readFileSync(LAUNCHER_SLOT_VERIFY_GO, 'utf8');
    const goKeyId = goSource.match(/DefaultTrustedSlotKeyID\s*=\s*"([^"]+)"/)?.[1];
    const goPubHex = goSource.match(/DefaultTrustedSlotPublicKeyHex\s*=\s*"([^"]+)"/)?.[1];
    expect(goKeyId).toBe(DEFAULT_SLOT_KEY_ID);
    expect(goPubHex).toBe(DEFAULT_TRUSTED_SLOT_KEYS[DEFAULT_SLOT_KEY_ID]);
  });

  it('generates Ed25519 keypairs via API and CLI with 0600 private key', () => {
    const dir = makeTempDir('cpamp-keygen-');
    const pair = generateSlotKeypair('release-slot-2026');
    expect(pair.key_id).toBe('release-slot-2026');
    expect(pair.algorithm).toBe('ed25519');
    expect(pair.publicKeyHex).toMatch(/^[0-9a-f]{64}$/);
    expect(pair.privateKeyPem).toContain('BEGIN PRIVATE KEY');

    const cliOut = JSON.parse(
      execFileSync(process.execPath, [SIGN_SCRIPT, 'keygen', '--key-id', 'cli-key-1', '--out-dir', dir], {
        encoding: 'utf8',
      })
    );
    expect(cliOut.key_id).toBe('cli-key-1');
    expect(statSync(path.join(dir, 'cli-key-1.priv.pem')).mode & 0o777).toBe(0o600);
    const pubJson = JSON.parse(readFileSync(path.join(dir, 'cli-key-1.pub.json'), 'utf8'));
    expect(pubJson).toEqual({
      key_id: 'cli-key-1',
      algorithm: 'ed25519',
      public_key_hex: cliOut.public_key_hex,
    });
    expect(pubJson.public_key_hex).toMatch(/^[0-9a-f]{64}$/);

    expect(() => generateSlotKeypair('../bad')).toThrow(/Invalid slot signing key_id/);
    expect(() => generateSlotKeypair('')).toThrow(/Invalid slot signing key_id/);
  });

  it('signs with domain separation and rejects tampered bytes, wrong key_id, and bad keys', () => {
    const dir = makeTempDir('cpamp-sign-');
    const pair = generateSlotKeypair('slot-sign-test');
    const otherPair = generateSlotKeypair('slot-sign-other');
    const manifestPath = path.join(dir, 'slot-manifest.json');
    const sigPath = path.join(dir, 'slot-manifest.json.sig');
    const manifestBytes = Buffer.from('{\n  "schema_version": 1,\n  "version": "v2.0.0-beta.2"\n}\n', 'utf8');
    writeFileSync(manifestPath, manifestBytes);

    const privPath = path.join(dir, 'slot-sign-test.priv.pem');
    writeFileSync(privPath, pair.privateKeyPem, { mode: 0o600 });

    const sig = signSlotManifestBytes(manifestBytes, pair.privateKeyPem, 'slot-sign-test');
    expect(sig.schema_version).toBe(1);
    expect(sig.algorithm).toBe('ed25519');
    expect(sig.key_id).toBe('slot-sign-test');
    expect(verifySlotManifestBytes(manifestBytes, sig, {
      publicKeyHex: pair.publicKeyHex,
      keyId: 'slot-sign-test',
    })).toBe(true);

    // CLI sign + verify roundtrip
    execFileSync(process.execPath, [
      SIGN_SCRIPT,
      'sign',
      '--manifest',
      manifestPath,
      '--private-key',
      privPath,
      '--key-id',
      'slot-sign-test',
      '--out',
      sigPath,
    ]);
    const verifyStdout = execFileSync(
      process.execPath,
      [
        SIGN_SCRIPT,
        'verify',
        '--manifest',
        manifestPath,
        '--signature',
        sigPath,
        '--public-key-hex',
        pair.publicKeyHex,
        '--key-id',
        'slot-sign-test',
      ],
      { encoding: 'utf8' }
    );
    expect(JSON.parse(verifyStdout)).toEqual({ ok: true, key_id: 'slot-sign-test' });

    // Supports 64-hex seed and 128-hex Go-style private key
    const pkcs8Der = Buffer.from(
      pair.privateKeyPem
        .replace(/-----BEGIN PRIVATE KEY-----|-----END PRIVATE KEY-----|\s+/g, ''),
      'base64'
    );
    const seedHex = pkcs8Der.subarray(pkcs8Der.length - 32).toString('hex');
    const goHex128 = seedHex + pair.publicKeyHex;
    expect(
      verifySlotManifestBytes(
        manifestBytes,
        signSlotManifestBytes(manifestBytes, seedHex, 'slot-sign-test'),
        { publicKeyHex: pair.publicKeyHex, keyId: 'slot-sign-test' }
      )
    ).toBe(true);
    expect(
      verifySlotManifestBytes(
        manifestBytes,
        signSlotManifestBytes(manifestBytes, goHex128, 'slot-sign-test'),
        { publicKeyHex: pair.publicKeyHex, keyId: 'slot-sign-test' }
      )
    ).toBe(true);

    // Signing WITHOUT domain prefix fails verification
    const rawSig = cryptoSign(null, manifestBytes, pair.privateKeyPem).toString('base64');
    expect(() =>
      verifySlotManifestBytes(
        manifestBytes,
        { schema_version: 1, algorithm: 'ed25519', key_id: 'slot-sign-test', signature: rawSig },
        { publicKeyHex: pair.publicKeyHex, keyId: 'slot-sign-test' }
      )
    ).toThrow(/signature verification failed/);

    // Tampered manifest bytes fail both API and CLI verify
    const tamperedBytes = Buffer.from(manifestBytes);
    tamperedBytes[tamperedBytes.length - 4] ^= 0x01;
    expect(() =>
      verifySlotManifestBytes(tamperedBytes, sig, {
        publicKeyHex: pair.publicKeyHex,
        keyId: 'slot-sign-test',
      })
    ).toThrow(/signature verification failed/);
    writeFileSync(manifestPath, tamperedBytes);
    expect(() =>
      execFileSync(process.execPath, [
        SIGN_SCRIPT,
        'verify',
        '--manifest',
        manifestPath,
        '--signature',
        sigPath,
        '--public-key-hex',
        pair.publicKeyHex,
        '--key-id',
        'slot-sign-test',
      ])
    ).toThrow();
    writeFileSync(manifestPath, manifestBytes);

    // Wrong key_id fails even when public key matches signer
    expect(() =>
      verifySlotManifestBytes(manifestBytes, sig, {
        publicKeyHex: pair.publicKeyHex,
        keyId: 'wrong-key-id',
      })
    ).toThrow(/key_id mismatch/);
    expect(() =>
      execFileSync(process.execPath, [
        SIGN_SCRIPT,
        'verify',
        '--manifest',
        manifestPath,
        '--signature',
        sigPath,
        '--public-key-hex',
        pair.publicKeyHex,
        '--key-id',
        'wrong-key-id',
      ])
    ).toThrow();

    // Wrong public key fails
    expect(() =>
      verifySlotManifestBytes(manifestBytes, sig, {
        publicKeyHex: otherPair.publicKeyHex,
        keyId: 'slot-sign-test',
      })
    ).toThrow(/signature verification failed/);
  });

  it('packages deterministic 0:0 @0 gzip -n slot tarballs from both docker and flat layouts', () => {
    const pair = generateSlotKeypair('cpamp-root-test');
    const keyDir = makeTempDir('cpamp-slot-key-');
    const privPath = path.join(keyDir, 'cpamp-root-test.priv.pem');
    writeFileSync(privPath, pair.privateKeyPem, { mode: 0o600 });

    for (const layout of ['docker', 'flat']) {
      for (const platform of ['linux/amd64', 'linux/arm64']) {
        const arch = platform.split('/')[1];
        const { root } = stageSlotRoot({ layout, version: 'v2.0.0-beta.2', platform });
        const outDir1 = makeTempDir(`cpamp-slot-out1-${layout}-${arch}-`);
        const outDir2 = makeTempDir(`cpamp-slot-out2-${layout}-${arch}-`);

        const pkg1 = packageCpampSlot({
          root,
          version: 'v2.0.0-beta.2',
          sourceCommit: SOURCE_COMMIT,
          platform,
          minBaseEpoch: 1,
          schemaGeneration: 1,
          keyId: 'cpamp-root-test',
          privateKey: privPath,
          publicKeyHex: pair.publicKeyHex,
          out: outDir1,
        });
        const pkg2 = packageCpampSlot({
          root,
          version: 'v2.0.0-beta.2',
          sourceCommit: SOURCE_COMMIT,
          platform,
          minBaseEpoch: 1,
          schemaGeneration: 1,
          keyId: 'cpamp-root-test',
          privateKey: pair.privateKeyPem,
          publicKeyHex: pair.publicKeyHex,
          out: outDir2,
        });

        expect(pkg1.archiveName).toBe(`cpamp-slot_v2.0.0-beta.2_linux_${arch}.tar.gz`);
        const bytes1 = readFileSync(pkg1.archivePath);
        const bytes2 = readFileSync(pkg2.archivePath);
        expect(bytes1.equals(bytes2)).toBe(true);

        const entries = parseTarArchive(bytes1);
        const names = entries.map((e) => e.name);
        expect(names).toEqual([...names].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0)));
        expect(names.some((n) => n.startsWith('/') || n.startsWith('./') || n.includes('..'))).toBe(false);
        expect(names).not.toContain('bin/cli-proxy-api');
        expect(names).not.toContain('share/cpamp/provenance.json');
        for (const entry of entries) {
          expect(entry.uid).toBe(0);
          expect(entry.gid).toBe(0);
          expect(entry.mtime).toBe(0);
          if (entry.typeflag === '5') {
            if (entry.name === 'share/licenses' || entry.name.startsWith('share/licenses/')) {
              expect(entry.mode).toBe(0o555);
            }
          } else {
            expect(entry.mode).toBe(entry.name.startsWith('bin/') ? 0o555 : 0o444);
          }
        }

        const manifestEntry = entries.find((e) => e.name === 'slot-manifest.json');
        const sigEntry = entries.find((e) => e.name === 'slot-manifest.json.sig');
        expect(manifestEntry).toBeDefined();
        expect(sigEntry).toBeDefined();

        expect(
          verifySlotManifestBytes(manifestEntry.body, sigEntry.body, {
            publicKeyHex: pair.publicKeyHex,
            keyId: 'cpamp-root-test',
          })
        ).toBe(true);

        const manifest = JSON.parse(manifestEntry.body.toString('utf8'));
        expect(manifest.schema_version).toBe(1);
        expect(manifest.version).toBe('v2.0.0-beta.2');
        expect(manifest.source_commit).toBe(SOURCE_COMMIT);
        expect(manifest.platform).toBe(platform);
        expect(manifest.min_base_epoch).toBe(1);
        expect(manifest.schema_generation).toBe(1);
        expect(manifest.key_id).toBe('cpamp-root-test');

        const regularEntries = entries.filter(
          (e) => e.typeflag === '0' && e.name !== 'slot-manifest.json' && e.name !== 'slot-manifest.json.sig'
        );
        expect(Object.keys(manifest.files)).toEqual(regularEntries.map((e) => e.name));
        for (const entry of regularEntries) {
          const meta = manifest.files[entry.name];
          expect(meta.size).toBe(entry.body.length);
          expect(meta.sha256).toBe(
            `sha256:${createHash('sha256').update(entry.body).digest('hex')}`
          );
          expect(meta.mode).toBe(entry.name.startsWith('bin/') ? '0555' : '0444');
        }
      }
    }

    // Verify CLI invocation with env private key + generate-release-info --slot-archive integration
    const { root } = stageSlotRoot({ layout: 'docker', version: 'v2.0.0-beta.2', platform: 'linux/amd64' });
    const cliOutDir = makeTempDir('cpamp-slot-cli-');
    const cliStdout = execFileSync(
      process.execPath,
      [
        PACKAGE_SCRIPT,
        '--root',
        root,
        '--version',
        'v2.0.0-beta.2',
        '--source-commit',
        SOURCE_COMMIT,
        '--platform',
        'linux/amd64',
        '--min-base-epoch',
        '1',
        '--schema-generation',
        '1',
        '--key-id',
        'cpamp-root-test',
        '--private-key',
        'env:CPAMP_TEST_SLOT_PRIV_KEY',
        '--public-key-hex',
        pair.publicKeyHex,
        '--out',
        cliOutDir,
      ],
      {
        encoding: 'utf8',
        env: { ...process.env, CPAMP_TEST_SLOT_PRIV_KEY: pair.privateKeyPem },
      }
    );
    const summary = JSON.parse(cliStdout);
    expect(summary.archive_name).toBe('cpamp-slot_v2.0.0-beta.2_linux_amd64.tar.gz');
    expect(existsSync(summary.archive_path)).toBe(true);

    // Check BSD tar determinism explicitly if /usr/bin/tar exists alongside PATH tar
    if (existsSync('/usr/bin/tar')) {
      const bsdOut1 = makeTempDir('cpamp-bsd-1-');
      const bsdOut2 = makeTempDir('cpamp-bsd-2-');
      const r1 = packageCpampSlot({
        root,
        version: 'v2.0.0-beta.2',
        sourceCommit: SOURCE_COMMIT,
        platform: 'linux/amd64',
        keyId: 'cpamp-root-test',
        privateKey: pair.privateKeyPem,
        publicKeyHex: pair.publicKeyHex,
        out: bsdOut1,
        tarBinary: '/usr/bin/tar',
      });
      const r2 = packageCpampSlot({
        root,
        version: 'v2.0.0-beta.2',
        sourceCommit: SOURCE_COMMIT,
        platform: 'linux/amd64',
        keyId: 'cpamp-root-test',
        privateKey: pair.privateKeyPem,
        publicKeyHex: pair.publicKeyHex,
        out: bsdOut2,
        tarBinary: '/usr/bin/tar',
      });
      expect(readFileSync(r1.archivePath).equals(readFileSync(r2.archivePath))).toBe(true);
      for (const entry of parseTarArchive(readFileSync(r1.archivePath))) {
        expect(entry.uid).toBe(0);
        expect(entry.gid).toBe(0);
        expect(entry.mtime).toBe(0);
      }
    }

    // Also package a linux/arm64 slot archive and feed BOTH into generateReleaseInfo with Schema v2 pairing
    const { root: arm64Root } = stageSlotRoot({
      layout: 'flat',
      version: 'v2.0.0-beta.2',
      platform: 'linux/arm64',
    });
    const arm64Out = makeTempDir('cpamp-slot-arm64-');
    const arm64Result = packageCpampSlot({
      root: arm64Root,
      version: 'v2.0.0-beta.2',
      sourceCommit: SOURCE_COMMIT,
      platform: 'linux/arm64',
      keyId: 'cpamp-root-test',
      privateKey: pair.privateKeyPem,
      publicKeyHex: pair.publicKeyHex,
      out: arm64Out,
    });
    expect(path.basename(arm64Result.archivePath)).toBe('cpamp-slot_v2.0.0-beta.2_linux_arm64.tar.gz');
    expect(() =>
      packageCpampSlot({
        root,
        version: 'v2.0.0-beta.2',
        sourceCommit: SOURCE_COMMIT,
        platform: 'linux/arm64',
        keyId: 'cpamp-root-test',
        privateKey: pair.privateKeyPem,
        publicKeyHex: pair.publicKeyHex,
        out: makeTempDir('cpamp-slot-arm64-mismatch-'),
      })
    ).toThrow(/Invalid base-abi\.json in slot root.*platform=linux\/arm64/);

    const v2Sha = (v) => `sha256:${createHash('sha256').update(v).digest('hex')}`;
    const pairing = {
      schema_version: 2,
      version: 'v2.0.0-beta.2',
      source_commit: SOURCE_COMMIT,
      platforms: ['linux/amd64', 'linux/arm64'],
      cpa: {
        version: '8.1.29',
        artifacts: {
          'linux/amd64': { artifact_id: v2Sha('cpa-amd64') },
          'linux/arm64': { artifact_id: v2Sha('cpa-arm64') },
        },
      },
      fullweb: { manifest_sha256: v2Sha('web') },
      api_contract: { sha256: v2Sha('api') },
      compose: { filename: 'docker-compose.v2-embedded.yml', sha256: v2Sha('compose'), size: 120 },
      images: {
        slim: {
          repository: 'seakee/cpamp',
          tag: '2.0.0-beta.2',
          manifest_digest: v2Sha('slim-index'),
          image_ref: `seakee/cpamp:2.0.0-beta.2@${v2Sha('slim-index')}`,
          platforms: {
            'linux/amd64': {
              manifest_digest: v2Sha('slim-amd64'),
              image_config_digest: v2Sha('slim-amd64-cfg'),
              release_provenance_sha256: v2Sha('slim-amd64-prov'),
            },
            'linux/arm64': {
              manifest_digest: v2Sha('slim-arm64'),
              image_config_digest: v2Sha('slim-arm64-cfg'),
              release_provenance_sha256: v2Sha('slim-arm64-prov'),
            },
          },
        },
        full: {
          repository: 'seakee/cpamp',
          tag: '2.0.0-beta.2-full',
          manifest_digest: v2Sha('full-index'),
          image_ref: `seakee/cpamp:2.0.0-beta.2-full@${v2Sha('full-index')}`,
          platforms: {
            'linux/amd64': {
              manifest_digest: v2Sha('full-amd64'),
              image_config_digest: v2Sha('full-amd64-cfg'),
              release_provenance_sha256: v2Sha('full-amd64-prov'),
            },
            'linux/arm64': {
              manifest_digest: v2Sha('full-arm64'),
              image_config_digest: v2Sha('full-arm64-cfg'),
              release_provenance_sha256: v2Sha('full-arm64-prov'),
            },
          },
        },
      },
    };
    const notes = `<!-- cpamp-update\n${JSON.stringify({
      summary: { zh: 'Beta 2', en: 'Beta 2', ja: 'Beta 2' },
      update: {
        breaking: false,
        migration_required: false,
        minimum_direct_upgrade_version: 'v2.0.0-beta.1',
        upgrade_guide_url: 'https://cpamp-docs.seakee.dev/next/operations/update.html',
      },
      compatibility: { minimum_cpa_version: 'v8.1.29' },
    })}\n-->`;
    const info = generateReleaseInfo('v2.0.0-beta.2', SOURCE_COMMIT, notes, {
      allowV2Beta: true,
      pairing,
      slotArchives: [summary.archive_path, arm64Result.archivePath],
      slotPublicKeyHex: pair.publicKeyHex,
    });
    expect(info.supported_platforms).toEqual({
      docker: ['linux/amd64', 'linux/arm64'],
      native: ['linux/amd64', 'linux/arm64'],
    });
    expect(info.distribution.slot).toEqual({
      assets: [
        {
          name: 'cpamp-slot_v2.0.0-beta.2_linux_amd64.tar.gz',
          platform: 'linux/amd64',
          sha256: summary.sha256,
          size: summary.size,
          min_base_epoch: 1,
          schema_generation: 1,
        },
        {
          name: 'cpamp-slot_v2.0.0-beta.2_linux_arm64.tar.gz',
          platform: 'linux/arm64',
          sha256: arm64Result.sha256,
          size: arm64Result.size,
          min_base_epoch: 1,
          schema_generation: 1,
        },
      ],
    });
  });

  it('rejects missing members, symlinks, and base-abi incompatibility', () => {
    const pair = generateSlotKeypair('cpamp-root-test');
    const { root } = stageSlotRoot({ layout: 'flat', version: 'v2.0.0-beta.2', platform: 'linux/amd64' });
    const outDir = makeTempDir('cpamp-slot-err-');

    // min_base_epoch > base_epoch
    expect(() =>
      packageCpampSlot({
        root,
        version: 'v2.0.0-beta.2',
        sourceCommit: SOURCE_COMMIT,
        platform: 'linux/amd64',
        minBaseEpoch: 2,
        keyId: 'cpamp-root-test',
        privateKey: pair.privateKeyPem,
        out: outDir,
      })
    ).toThrow(/min_base_epoch/);

    // Symlink rejection
    const { root: symRoot } = stageSlotRoot({ layout: 'flat' });
    rmSync(path.join(symRoot, 'bin/cpamp-ingress'));
    symlinkSync(path.join(symRoot, 'bin/cpamp-launcher'), path.join(symRoot, 'bin/cpamp-ingress'));
    expect(() =>
      packageCpampSlot({
        root: symRoot,
        version: 'v2.0.0-beta.2',
        sourceCommit: SOURCE_COMMIT,
        platform: 'linux/amd64',
        keyId: 'cpamp-root-test',
        privateKey: pair.privateKeyPem,
        out: outDir,
      })
    ).toThrow(/symlinks/);

    // Missing required member
    const { root: missRoot } = stageSlotRoot({ layout: 'flat' });
    rmSync(path.join(missRoot, 'share/cpamp/runtime/seed-lineage.json'));
    expect(() =>
      packageCpampSlot({
        root: missRoot,
        version: 'v2.0.0-beta.2',
        sourceCommit: SOURCE_COMMIT,
        platform: 'linux/amd64',
        keyId: 'cpamp-root-test',
        privateKey: pair.privateKeyPem,
        out: outDir,
      })
    ).toThrow(/Missing required path/);

    // Required MIT license: other notices present but share/licenses/cpamp/LICENSE absent
    const { root: noCpampLicenseRoot } = stageSlotRoot({ layout: 'flat' });
    rmSync(path.join(noCpampLicenseRoot, 'share/licenses/cpamp/LICENSE'));
    const firstManagerNoticeRel = buildCompliantSlotLicenseFixture().components.manager.inventory.dependencies[0].notices[0].path;
    expect(existsSync(path.join(noCpampLicenseRoot, `share/licenses/manager/${firstManagerNoticeRel}`))).toBe(true);
    expect(() =>
      packageCpampSlot({
        root: noCpampLicenseRoot,
        version: 'v2.0.0-beta.2',
        sourceCommit: SOURCE_COMMIT,
        platform: 'linux/amd64',
        keyId: 'cpamp-root-test',
        privateKey: pair.privateKeyPem,
        out: outDir,
      })
    ).toThrow(/Missing required path in slot root: share\/licenses\/cpamp\/LICENSE/);

    // Required MIT license: empty file is rejected too
    const { root: emptyCpampLicenseRoot } = stageSlotRoot({ layout: 'flat' });
    chmodSync(path.join(emptyCpampLicenseRoot, 'share/licenses/cpamp/LICENSE'), 0o644);
    writeFileSync(path.join(emptyCpampLicenseRoot, 'share/licenses/cpamp/LICENSE'), '');
    chmodSync(path.join(emptyCpampLicenseRoot, 'share/licenses/cpamp/LICENSE'), 0o444);
    expect(() =>
      packageCpampSlot({
        root: emptyCpampLicenseRoot,
        version: 'v2.0.0-beta.2',
        sourceCommit: SOURCE_COMMIT,
        platform: 'linux/amd64',
        keyId: 'cpamp-root-test',
        privateKey: pair.privateKeyPem,
        out: outDir,
      })
    ).toThrow(/Required slot MIT license must be a non-empty regular file: share\/licenses\/cpamp\/LICENSE/);

    // Mismatched CPAMP license (valid file, wrong text) is rejected.
    const { root: mismatchLicenseRoot } = stageSlotRoot({ layout: 'flat' });
    chmodSync(path.join(mismatchLicenseRoot, 'share/licenses/cpamp/LICENSE'), 0o644);
    writeFileSync(path.join(mismatchLicenseRoot, 'share/licenses/cpamp/LICENSE'), 'MIT License\n');
    chmodSync(path.join(mismatchLicenseRoot, 'share/licenses/cpamp/LICENSE'), 0o444);
    expect(() =>
      packageCpampSlot({
        root: mismatchLicenseRoot,
        version: 'v2.0.0-beta.2',
        sourceCommit: SOURCE_COMMIT,
        platform: 'linux/amd64',
        keyId: 'cpamp-root-test',
        privateKey: pair.privateKeyPem,
        out: outDir,
      })
    ).toThrow(/Required slot MIT license must match repository LICENSE/);

    // Missing third-party inventory notices are rejected.
    for (const rel of [
      'share/cpamp/release/third-party-inventory.txt',
      'share/cpamp/release/source-dependency-inventory.json',
    ]) {
      const { root: missingNoticeRoot } = stageSlotRoot({ layout: 'flat' });
      rmSync(path.join(missingNoticeRoot, rel));
      expect(() =>
        packageCpampSlot({
          root: missingNoticeRoot,
          version: 'v2.0.0-beta.2',
          sourceCommit: SOURCE_COMMIT,
          platform: 'linux/amd64',
          keyId: 'cpamp-root-test',
          privateKey: pair.privateKeyPem,
          out: outDir,
        })
      ).toThrow(/Missing required path/);
    }

    // CPAMP license present but every third-party notice file under share/licenses missing is rejected.
    const { root: noThirdPartyNoticesRoot } = stageSlotRoot({ layout: 'flat' });
    for (const component of SLOT_INVENTORY_COMPONENTS) {
      rmSync(path.join(noThirdPartyNoticesRoot, `share/licenses/${component}`), {
        recursive: true,
        force: true,
      });
    }
    expect(() =>
      packageCpampSlot({
        root: noThirdPartyNoticesRoot,
        version: 'v2.0.0-beta.2',
        sourceCommit: SOURCE_COMMIT,
        platform: 'linux/amd64',
        keyId: 'cpamp-root-test',
        privateKey: pair.privateKeyPem,
        out: outDir,
      })
    ).toThrow(/Required slot third-party notices are missing under share\/licenses/);

    // Tampered component notice hash referenced by third-party-inventory.txt is rejected.
    const { root: tamperedNoticeRoot } = stageSlotRoot({ layout: 'flat' });
    const managerNoticeBody = Buffer.from('Original manager notice\n');
    const managerNoticeSha = `sha256:${createHash('sha256').update(managerNoticeBody).digest('hex')}`;
    const managerCompInvBody = Buffer.from(
      JSON.stringify({
        schemaVersion: 1,
        component: 'manager',
        dependencies: [
          {
            name: 'example.com/pkg',
            version: 'v1.0.0',
            notices: [{ path: 'example/LICENSE', sha256: managerNoticeSha }],
          },
        ],
      }) + '\n'
    );
    const managerCompInvSha = sha256Prefixed(managerCompInvBody);
    mkdirSync(path.join(tamperedNoticeRoot, 'share/licenses/manager/example'), { recursive: true });
    writeFileSync(path.join(tamperedNoticeRoot, 'share/licenses/manager/example/LICENSE'), 'Tampered notice\n');
    chmodSync(path.join(tamperedNoticeRoot, 'share/licenses/manager/example/LICENSE'), 0o444);
    chmodSync(path.join(tamperedNoticeRoot, 'share/licenses/manager/inventory.json'), 0o644);
    writeFileSync(path.join(tamperedNoticeRoot, 'share/licenses/manager/inventory.json'), managerCompInvBody);
    chmodSync(path.join(tamperedNoticeRoot, 'share/licenses/manager/inventory.json'), 0o444);
    const tamperedAggInv = buildSlotThirdPartyInventory({
      manager: { inventorySHA256: managerCompInvSha },
    });
    chmodSync(path.join(tamperedNoticeRoot, 'share/cpamp/release/third-party-inventory.txt'), 0o644);
    writeFileSync(path.join(tamperedNoticeRoot, 'share/cpamp/release/third-party-inventory.txt'), tamperedAggInv);
    chmodSync(path.join(tamperedNoticeRoot, 'share/cpamp/release/third-party-inventory.txt'), 0o444);
    expect(() =>
      packageCpampSlot({
        root: tamperedNoticeRoot,
        version: 'v2.0.0-beta.2',
        sourceCommit: SOURCE_COMMIT,
        platform: 'linux/amd64',
        keyId: 'cpamp-root-test',
        privateKey: pair.privateKeyPem,
        out: outDir,
      })
    ).toThrow(/Slot third-party notice hash mismatch: share\/licenses\/manager\/example\/LICENSE/);

    // A component inventory that omits inventorySHA256 is rejected (no fail-open skip).
    {
      const { root: omittedDigestRoot } = stageSlotRoot({ layout: 'flat' });
      const base = buildCompliantSlotLicenseFixture();
      const omittedAggInv = Buffer.from(
        JSON.stringify({
          ...base.thirdPartyInventory,
          components: {
            ...base.thirdPartyInventory.components,
            manager: {},
          },
        }) + '\n'
      );
      chmodSync(path.join(omittedDigestRoot, 'share/cpamp/release/third-party-inventory.txt'), 0o644);
      writeFileSync(
        path.join(omittedDigestRoot, 'share/cpamp/release/third-party-inventory.txt'),
        omittedAggInv
      );
      chmodSync(path.join(omittedDigestRoot, 'share/cpamp/release/third-party-inventory.txt'), 0o444);
      expect(() =>
        packageCpampSlot({
          root: omittedDigestRoot,
          version: 'v2.0.0-beta.2',
          sourceCommit: SOURCE_COMMIT,
          platform: 'linux/amd64',
          keyId: 'cpamp-root-test',
          privateKey: pair.privateKeyPem,
          out: outDir,
        })
      ).toThrow(/missing a valid inventorySHA256/);
    }

    // Empty dependencies and empty notices fail closed instead of being skipped.
    for (const [label, componentInventory, pattern] of [
      ['empty-dependencies', { schemaVersion: 1, component: 'manager', dependencies: [] }, /non-empty dependencies/],
      [
        'empty-notices',
        {
          schemaVersion: 1,
          component: 'manager',
          dependencies: [{ name: 'example.com/pkg', version: 'v1.0.0', notices: [] }],
        },
        /non-empty notices/,
      ],
      [
        'malformed-notice',
        {
          schemaVersion: 1,
          component: 'manager',
          dependencies: [{ name: 'example.com/pkg', version: 'v1.0.0', notices: [{ path: 7 }] }],
        },
        /notice is missing path/,
      ],
    ]) {
      const { root: invalidCompRoot } = stageSlotRoot({ layout: 'flat' });
      const compInvBytes = Buffer.from(JSON.stringify(componentInventory) + '\n');
      chmodSync(path.join(invalidCompRoot, 'share/licenses/manager/inventory.json'), 0o644);
      writeFileSync(path.join(invalidCompRoot, 'share/licenses/manager/inventory.json'), compInvBytes);
      chmodSync(path.join(invalidCompRoot, 'share/licenses/manager/inventory.json'), 0o444);
      chmodSync(path.join(invalidCompRoot, 'share/cpamp/release/third-party-inventory.txt'), 0o644);
      writeFileSync(
        path.join(invalidCompRoot, 'share/cpamp/release/third-party-inventory.txt'),
        buildSlotThirdPartyInventory({ manager: { inventorySHA256: sha256Prefixed(compInvBytes) } })
      );
      chmodSync(path.join(invalidCompRoot, 'share/cpamp/release/third-party-inventory.txt'), 0o444);
      expect(() =>
        packageCpampSlot({
          root: invalidCompRoot,
          version: 'v2.0.0-beta.2',
          sourceCommit: SOURCE_COMMIT,
          platform: 'linux/amd64',
          keyId: 'cpamp-root-test',
          privateKey: pair.privateKeyPem,
          out: outDir,
        }),
        label
      ).toThrow(pattern);
    }

    // Notice path traversal out of the component license directory is rejected before any join.
    {
      const { root: traversalRoot } = stageSlotRoot({ layout: 'flat' });
      const traversalInv = Buffer.from(
        JSON.stringify({
          schemaVersion: 1,
          component: 'manager',
          dependencies: [
            {
              name: 'example.com/pkg',
              version: 'v1.0.0',
              notices: [{ path: '../cpamp/LICENSE', sha256: sha256Prefixed(REPO_LICENSE) }],
            },
          ],
        }) + '\n'
      );
      chmodSync(path.join(traversalRoot, 'share/licenses/manager/inventory.json'), 0o644);
      writeFileSync(path.join(traversalRoot, 'share/licenses/manager/inventory.json'), traversalInv);
      chmodSync(path.join(traversalRoot, 'share/licenses/manager/inventory.json'), 0o444);
      chmodSync(path.join(traversalRoot, 'share/cpamp/release/third-party-inventory.txt'), 0o644);
      writeFileSync(
        path.join(traversalRoot, 'share/cpamp/release/third-party-inventory.txt'),
        buildSlotThirdPartyInventory({ manager: { inventorySHA256: sha256Prefixed(traversalInv) } })
      );
      chmodSync(path.join(traversalRoot, 'share/cpamp/release/third-party-inventory.txt'), 0o444);
      expect(() =>
        packageCpampSlot({
          root: traversalRoot,
          version: 'v2.0.0-beta.2',
          sourceCommit: SOURCE_COMMIT,
          platform: 'linux/amd64',
          keyId: 'cpamp-root-test',
          privateKey: pair.privateKeyPem,
          out: outDir,
        })
      ).toThrow(/Invalid relative slot member path/);
    }

    // A 0-byte notice file with matching sha256 (empty content) must fail closed via image-evidence.py.
    {
      const { root: zeroByteNoticeRoot } = stageSlotRoot({ layout: 'flat' });
      const base = buildCompliantSlotLicenseFixture();
      const managerInv = structuredClone(base.components.manager.inventory);
      const firstNoticeRel = managerInv.dependencies[0].notices[0].path;
      const zeroBytes = Buffer.alloc(0);
      const zeroNoticeAbs = path.join(zeroByteNoticeRoot, `share/licenses/manager/${firstNoticeRel}`);
      chmodSync(zeroNoticeAbs, 0o644);
      writeFileSync(zeroNoticeAbs, zeroBytes);
      chmodSync(zeroNoticeAbs, 0o444);
      managerInv.dependencies[0].notices[0].sha256 = sha256Prefixed(zeroBytes);
      const managerInvBytes = Buffer.from(JSON.stringify(managerInv, null, 2) + '\n');
      chmodSync(path.join(zeroByteNoticeRoot, 'share/licenses/manager/inventory.json'), 0o644);
      writeFileSync(path.join(zeroByteNoticeRoot, 'share/licenses/manager/inventory.json'), managerInvBytes);
      chmodSync(path.join(zeroByteNoticeRoot, 'share/licenses/manager/inventory.json'), 0o444);
      const aggInv = buildSlotThirdPartyInventory({
        manager: { inventorySHA256: sha256Prefixed(managerInvBytes), inventory: managerInv },
      });
      chmodSync(path.join(zeroByteNoticeRoot, 'share/cpamp/release/third-party-inventory.txt'), 0o644);
      writeFileSync(path.join(zeroByteNoticeRoot, 'share/cpamp/release/third-party-inventory.txt'), aggInv);
      chmodSync(path.join(zeroByteNoticeRoot, 'share/cpamp/release/third-party-inventory.txt'), 0o444);
      expect(() =>
        packageCpampSlot({
          root: zeroByteNoticeRoot,
          version: 'v2.0.0-beta.2',
          sourceCommit: SOURCE_COMMIT,
          platform: 'linux/amd64',
          keyId: 'cpamp-root-test',
          privateKey: pair.privateKeyPem,
          out: outDir,
        })
      ).toThrow(/empty license text/);
    }

    // R1399-01: Empty source ledger ({}) with matching sourceInventorySHA256 fails closed.
    {
      const { root: emptySourceRoot } = stageSlotRoot({ layout: 'flat' });
      const emptySrc = Buffer.from('{}\n');
      chmodSync(path.join(emptySourceRoot, 'share/cpamp/release/source-dependency-inventory.json'), 0o644);
      writeFileSync(path.join(emptySourceRoot, 'share/cpamp/release/source-dependency-inventory.json'), emptySrc);
      chmodSync(path.join(emptySourceRoot, 'share/cpamp/release/source-dependency-inventory.json'), 0o444);
      const base = buildCompliantSlotLicenseFixture();
      const agg = { ...base.thirdPartyInventory, sourceInventorySHA256: sha256Prefixed(emptySrc) };
      chmodSync(path.join(emptySourceRoot, 'share/cpamp/release/third-party-inventory.txt'), 0o644);
      writeFileSync(
        path.join(emptySourceRoot, 'share/cpamp/release/third-party-inventory.txt'),
        Buffer.from(JSON.stringify(agg, null, 2) + '\n')
      );
      chmodSync(path.join(emptySourceRoot, 'share/cpamp/release/third-party-inventory.txt'), 0o444);
      expect(() =>
        packageCpampSlot({
          root: emptySourceRoot,
          version: 'v2.0.0-beta.2',
          sourceCommit: SOURCE_COMMIT,
          platform: 'linux/amd64',
          keyId: 'cpamp-root-test',
          privateKey: pair.privateKeyPem,
          out: outDir,
        })
      ).toThrow(/source dependency inventory differs from checked source/);
    }

    // R1399-01: Dropping a bundled Web source (lucide-icons/lucide) and recomputing all hashes fails closed.
    {
      const { root: strippedBundledRoot } = stageSlotRoot({ layout: 'flat' });
      const base = buildCompliantSlotLicenseFixture();
      const webInv = structuredClone(base.components.web.inventory);
      webInv.dependencies = webInv.dependencies.filter((d) => d.name !== 'lucide-icons/lucide');
      const webInvBytes = Buffer.from(JSON.stringify(webInv, null, 2) + '\n');
      chmodSync(path.join(strippedBundledRoot, 'share/licenses/web/inventory.json'), 0o644);
      writeFileSync(path.join(strippedBundledRoot, 'share/licenses/web/inventory.json'), webInvBytes);
      chmodSync(path.join(strippedBundledRoot, 'share/licenses/web/inventory.json'), 0o444);
      const agg = structuredClone(base.thirdPartyInventory);
      agg.components.web = { inventorySHA256: sha256Prefixed(webInvBytes), inventory: webInv };
      agg.licenseCoverage.web.packages = webInv.dependencies.length;
      chmodSync(path.join(strippedBundledRoot, 'share/cpamp/release/third-party-inventory.txt'), 0o644);
      writeFileSync(
        path.join(strippedBundledRoot, 'share/cpamp/release/third-party-inventory.txt'),
        Buffer.from(JSON.stringify(agg, null, 2) + '\n')
      );
      chmodSync(path.join(strippedBundledRoot, 'share/cpamp/release/third-party-inventory.txt'), 0o444);
      expect(() =>
        packageCpampSlot({
          root: strippedBundledRoot,
          version: 'v2.0.0-beta.2',
          sourceCommit: SOURCE_COMMIT,
          platform: 'linux/amd64',
          keyId: 'cpamp-root-test',
          privateKey: pair.privateKeyPem,
          out: outDir,
        })
      ).toThrow(/incomplete bundled Web source notice coverage/);
    }

    // R1399-01: Wrong component schemaVersion or mismatched component name with recomputed hashes fails closed.
    for (const [label, mutateInv] of [
      ['wrong-schemaVersion', (inv) => { inv.schemaVersion = 99; }],
      ['wrong-component-name', (inv) => { inv.component = 'web'; }],
    ]) {
      const { root: badCompRoot } = stageSlotRoot({ layout: 'flat' });
      const base = buildCompliantSlotLicenseFixture();
      const managerInv = structuredClone(base.components.manager.inventory);
      mutateInv(managerInv);
      const managerInvBytes = Buffer.from(JSON.stringify(managerInv, null, 2) + '\n');
      chmodSync(path.join(badCompRoot, 'share/licenses/manager/inventory.json'), 0o644);
      writeFileSync(path.join(badCompRoot, 'share/licenses/manager/inventory.json'), managerInvBytes);
      chmodSync(path.join(badCompRoot, 'share/licenses/manager/inventory.json'), 0o444);
      const agg = structuredClone(base.thirdPartyInventory);
      agg.components.manager = { inventorySHA256: sha256Prefixed(managerInvBytes), inventory: managerInv };
      chmodSync(path.join(badCompRoot, 'share/cpamp/release/third-party-inventory.txt'), 0o644);
      writeFileSync(
        path.join(badCompRoot, 'share/cpamp/release/third-party-inventory.txt'),
        Buffer.from(JSON.stringify(agg, null, 2) + '\n')
      );
      chmodSync(path.join(badCompRoot, 'share/cpamp/release/third-party-inventory.txt'), 0o444);
      expect(() =>
        packageCpampSlot({
          root: badCompRoot,
          version: 'v2.0.0-beta.2',
          sourceCommit: SOURCE_COMMIT,
          platform: 'linux/amd64',
          keyId: 'cpamp-root-test',
          privateKey: pair.privateKeyPem,
          out: outDir,
        })
      ).toThrow(new RegExp(`empty or invalid license component: manager|${label}`));
    }

    // R1399-01: Fabricated single-dependency component inventories (for each component) with recomputed hashes fail closed.
    for (const [component, expectedError] of [
      ['manager', /incomplete declared Go module coverage: manager/],
      ['web', /incomplete direct Web dependency coverage/],
      ['ingress', /missing Go standard-library license/],
      ['runtime-supervisor', /incomplete declared Go module coverage: runtime-supervisor/],
    ]) {
      const { root: dummyDepsRoot } = stageSlotRoot({ layout: 'flat' });
      const base = buildCompliantSlotLicenseFixture();
      const dummyNotice = Buffer.from(`dummy notice for ${component}\n`);
      const compInv = {
        schemaVersion: 1,
        component,
        ecosystem: component === 'web' ? 'npm' : 'go',
        inputs: base.components[component].inventory.inputs,
        dependencies: [
          {
            name: component === 'web' ? 'fake-only-pkg' : 'example.test/fake-only',
            version: 'v0.0.1',
            notices: [{ path: 'FAKE.txt', sha256: sha256Prefixed(dummyNotice) }],
          },
        ],
      };
      writeFileSync(path.join(dummyDepsRoot, `share/licenses/${component}/FAKE.txt`), dummyNotice);
      chmodSync(path.join(dummyDepsRoot, `share/licenses/${component}/FAKE.txt`), 0o444);
      const compInvBytes = Buffer.from(JSON.stringify(compInv, null, 2) + '\n');
      chmodSync(path.join(dummyDepsRoot, `share/licenses/${component}/inventory.json`), 0o644);
      writeFileSync(path.join(dummyDepsRoot, `share/licenses/${component}/inventory.json`), compInvBytes);
      chmodSync(path.join(dummyDepsRoot, `share/licenses/${component}/inventory.json`), 0o444);
      const agg = structuredClone(base.thirdPartyInventory);
      agg.components[component] = { inventorySHA256: sha256Prefixed(compInvBytes), inventory: compInv };
      agg.licenseCoverage[component].packages = 1;
      chmodSync(path.join(dummyDepsRoot, 'share/cpamp/release/third-party-inventory.txt'), 0o644);
      writeFileSync(
        path.join(dummyDepsRoot, 'share/cpamp/release/third-party-inventory.txt'),
        Buffer.from(JSON.stringify(agg, null, 2) + '\n')
      );
      chmodSync(path.join(dummyDepsRoot, 'share/cpamp/release/third-party-inventory.txt'), 0o444);
      expect(() =>
        packageCpampSlot({
          root: dummyDepsRoot,
          version: 'v2.0.0-beta.2',
          sourceCommit: SOURCE_COMMIT,
          platform: 'linux/amd64',
          keyId: 'cpamp-root-test',
          privateKey: pair.privateKeyPem,
          out: outDir,
        })
      ).toThrow(expectedError);
    }
    // UNPINNED_LOCAL_CPA is rejected by default and only allowed with explicit opt-in.
    {
      const { root: unpinnedRoot } = stageSlotRoot({ layout: 'flat' });
      chmodSync(path.join(unpinnedRoot, 'share/cpamp/release/third-party-inventory.txt'), 0o644);
      writeFileSync(
        path.join(unpinnedRoot, 'share/cpamp/release/third-party-inventory.txt'),
        buildSlotThirdPartyInventory({}, 'UNPINNED_LOCAL_CPA')
      );
      chmodSync(path.join(unpinnedRoot, 'share/cpamp/release/third-party-inventory.txt'), 0o444);
      expect(() =>
        packageCpampSlot({
          root: unpinnedRoot,
          version: 'v2.0.0-beta.2',
          sourceCommit: SOURCE_COMMIT,
          platform: 'linux/amd64',
          keyId: 'cpamp-root-test',
          privateKey: pair.privateKeyPem,
          out: outDir,
        })
      ).toThrow(/UNPINNED_LOCAL_CPA requires --allow-unpinned-local-cpa/);
      const allowedPkg = packageCpampSlot({
        root: unpinnedRoot,
        version: 'v2.0.0-beta.2',
        sourceCommit: SOURCE_COMMIT,
        platform: 'linux/amd64',
        keyId: 'cpamp-root-test',
        privateKey: pair.privateKeyPem,
        publicKeyHex: pair.publicKeyHex,
        allowUnpinnedLocalCpa: true,
        out: outDir,
      });
      expect(allowedPkg.manifest.version).toBe('v2.0.0-beta.2');
      // The same archive is still accepted only in dryRun by extractSlotMetadataFromArchive.
      expect(
        extractSlotMetadataFromArchive(allowedPkg.archivePath, 'v2.0.0-beta.2', {
          dryRun: true,
          publicKeyHex: pair.publicKeyHex,
        }).platform
      ).toBe('linux/amd64');
    }

    // A slot carries no CPA binary, so it does not require the CPA license or binary.
    const { root: noCpaRoot } = stageSlotRoot({ layout: 'flat' });
    rmSync(path.join(noCpaRoot, 'bin/cli-proxy-api'));
    expect(existsSync(path.join(noCpaRoot, 'share/licenses/cli-proxy-api/LICENSE'))).toBe(false);
    const pkgNoCpa = packageCpampSlot({
      root: noCpaRoot,
      version: 'v2.0.0-beta.2',
      sourceCommit: SOURCE_COMMIT,
      platform: 'linux/amd64',
      keyId: 'cpamp-root-test',
      privateKey: pair.privateKeyPem,
      publicKeyHex: pair.publicKeyHex,
      out: outDir,
    });
    expect(pkgNoCpa.manifest.files['bin/cli-proxy-api']).toBeUndefined();
    expect(pkgNoCpa.manifest.files['share/licenses/cli-proxy-api/LICENSE']).toBeUndefined();
    const extractedNoCpa = extractSlotMetadataFromArchive(pkgNoCpa.archivePath, 'v2.0.0-beta.2', {
      dryRun: true,
      allowEphemeralSlotKey: true,
      publicKeyHex: pair.publicKeyHex,
      expectedSourceCommit: SOURCE_COMMIT,
    });
    expect(extractedNoCpa.platform).toBe('linux/amd64');
  });

  it('packages bundled Web source notices from share/licenses/web with 0444 mode and verifies them', () => {
    const pair = generateSlotKeypair('cpamp-root-web-notices');
    const { root } = stageSlotRoot({ layout: 'flat', version: 'v2.0.0-beta.2', platform: 'linux/amd64' });
    const bundledFiles = [
      'share/licenses/web/lucide-icons_lucide@e715245d-000000000000/LICENSE',
      'share/licenses/web/lobehub_lobe-icons@c8ae5438-000000000000/LICENSE',
      'share/licenses/web/lobehub_lobe-icons@c8ae5438-000000000000/TRADEMARKS.txt',
      'share/licenses/web/router-for-me_Cli-Proxy-API-Management-Center@3b886e47-000000000000/LICENSE',
    ];
    for (const rel of bundledFiles) {
      const abs = path.join(root, rel);
      mkdirSync(path.dirname(abs), { recursive: true });
      writeFileSync(abs, `bundled notice fixture for ${rel}\n`);
      chmodSync(abs, 0o444);
      utimesSync(abs, 1700000000, 1700000000);
    }
    const outDir = makeTempDir('cpamp-slot-web-notices-');
    const pkg = packageCpampSlot({
      root,
      version: 'v2.0.0-beta.2',
      sourceCommit: SOURCE_COMMIT,
      platform: 'linux/amd64',
      keyId: 'cpamp-root-web-notices',
      privateKey: pair.privateKeyPem,
      publicKeyHex: pair.publicKeyHex,
      out: outDir,
    });
    for (const rel of bundledFiles) {
      expect(pkg.manifest.files[rel]).toBeDefined();
      expect(pkg.manifest.files[rel].mode).toBe('0444');
    }
    const entries = parseTarArchive(readFileSync(pkg.archivePath));
    for (const rel of bundledFiles) {
      const entry = entries.find((e) => e.name === rel);
      expect(entry).toBeDefined();
      expect(entry.mode).toBe(0o444);
    }
    const extracted = extractSlotMetadataFromArchive(pkg.archivePath, 'v2.0.0-beta.2', {
      dryRun: true,
      allowEphemeralSlotKey: true,
      publicKeyHex: pair.publicKeyHex,
      expectedSourceCommit: SOURCE_COMMIT,
    });
    expect(extracted.platform).toBe('linux/amd64');
  });

  it('excludes share/cpamp/provenance.json and fails closed when cpamp-root-2026-01 is signed with an unrelated key', () => {
    const { root: rootWithProv, prefix } = stageSlotRoot({
      layout: 'docker',
      version: 'v2.0.0-beta.2',
      platform: 'linux/amd64',
    });
    const { root: rootWithoutProv } = stageSlotRoot({
      layout: 'flat',
      version: 'v2.0.0-beta.2',
      platform: 'linux/amd64',
    });
    rmSync(path.join(rootWithoutProv, 'share/cpamp/provenance.json'));

    const dryPair = generateSlotKeypair('cpamp-dry-run-2026');
    const outWithProv = makeTempDir('cpamp-slot-with-prov-');
    const outWithoutProv = makeTempDir('cpamp-slot-without-prov-');

    const pkgWithProv = packageSlotArchive({
      root: rootWithProv,
      version: 'v2.0.0-beta.2',
      sourceCommit: SOURCE_COMMIT,
      platform: 'linux/amd64',
      keyId: 'cpamp-dry-run-2026',
      privateKey: dryPair.privateKeyPem,
      publicKeyHex: dryPair.publicKeyHex,
      out: outWithProv,
    });
    const pkgWithoutProv = packageSlotArchive({
      root: rootWithoutProv,
      version: 'v2.0.0-beta.2',
      sourceCommit: SOURCE_COMMIT,
      platform: 'linux/amd64',
      keyId: 'cpamp-dry-run-2026',
      privateKey: dryPair.privateKeyPem,
      publicKeyHex: dryPair.publicKeyHex,
      out: outWithoutProv,
    });

    for (const pkg of [pkgWithProv, pkgWithoutProv]) {
      const entries = parseTarArchive(readFileSync(pkg.archivePath));
      const names = entries.map((e) => e.name);
      expect(names).not.toContain('share/cpamp/provenance.json');
      expect(pkg.manifest.files['share/cpamp/provenance.json']).toBeUndefined();
      expect(existsSync(path.join(rootWithProv, prefix + 'share/cpamp/provenance.json'))).toBe(true);
    }

    // Dry-run ephemeral archive is rejected unless both dryRun and allowEphemeralSlotKey are set
    expect(() => extractSlotMetadataFromArchive(pkgWithProv.archivePath, 'v2.0.0-beta.2')).toThrow(
      /Unknown untrusted slot key_id/
    );
    expect(() =>
      extractSlotMetadataFromArchive(pkgWithProv.archivePath, 'v2.0.0-beta.2', { dryRun: true })
    ).toThrow(/Unknown untrusted slot key_id/);
    expect(() =>
      extractSlotMetadataFromArchive(pkgWithProv.archivePath, 'v2.0.0-beta.2', {
        dryRun: true,
        allowEphemeralSlotKey: true,
      })
    ).toThrow(/Ephemeral slot key verification requires --slot-public-key/);
    expect(
      extractSlotMetadataFromArchive(pkgWithProv.archivePath, 'v2.0.0-beta.2', {
        dryRun: true,
        allowEphemeralSlotKey: true,
        publicKeyHex: dryPair.publicKeyHex,
      })
    ).toMatchObject({
      name: 'cpamp-slot_v2.0.0-beta.2_linux_amd64.tar.gz',
      platform: 'linux/amd64',
    });
    const pubJsonPath = path.join(makeTempDir('cpamp-slot-pubjson-'), 'cpamp-dry-run-2026.pub.json');
    writeFileSync(pubJsonPath, JSON.stringify(dryPair.publicRecord, null, 2) + '\n');
    expect(resolveSlotPublicKeyHex(pubJsonPath)).toBe(dryPair.publicKeyHex);
    expect(resolveSlotPublicKeyHex(dryPair.publicKeyHex.toUpperCase())).toBe(dryPair.publicKeyHex);

    // Flipping a bit in the 64-byte Ed25519 signature of an ephemeral cpamp-dry-run-2026 archive must fail cryptographic verification
    const bitFlipExtractDir = makeTempDir('cpamp-slot-bitflip-extract-');
    const bitFlipOutDir = makeTempDir('cpamp-slot-bitflip-out-');
    execFileSync('tar', ['-xzf', pkgWithoutProv.archivePath, '-C', bitFlipExtractDir]);
    const bitFlipSigPath = path.join(bitFlipExtractDir, 'slot-manifest.json.sig');
    chmodSync(bitFlipSigPath, 0o644);
    const bitFlipSigObj = JSON.parse(readFileSync(bitFlipSigPath, 'utf8'));
    const bitFlipSigBytes = Buffer.from(bitFlipSigObj.signature, 'base64');
    bitFlipSigBytes[0] ^= 0x01;
    bitFlipSigObj.signature = bitFlipSigBytes.toString('base64');
    writeFileSync(bitFlipSigPath, JSON.stringify(bitFlipSigObj, null, 2) + '\n');
    chmodSync(bitFlipSigPath, 0o444);
    const bitFlipArchivePath = path.join(bitFlipOutDir, 'cpamp-slot_v2.0.0-beta.2_linux_amd64.tar.gz');
    execFileSync('tar', ['-czf', bitFlipArchivePath, '-C', bitFlipExtractDir, '.']);
    execFileSync('chmod', ['-R', 'u+rwX', bitFlipExtractDir]);
    expect(() =>
      extractSlotMetadataFromArchive(bitFlipArchivePath, 'v2.0.0-beta.2', {
        dryRun: true,
        allowEphemeralSlotKey: true,
        publicKeyHex: dryPair.publicKeyHex,
      })
    ).toThrow(/signature verification failed/);

    // Unknown non-dry-run key_id is rejected without explicit publicKeyHex even with allowEphemeralSlotKey
    const nonDryPair = generateSlotKeypair('cpamp-root-test');
    expect(() =>
      packageSlotArchive({
        root: rootWithoutProv,
        version: 'v2.0.0-beta.2',
        sourceCommit: SOURCE_COMMIT,
        platform: 'linux/amd64',
        keyId: 'cpamp-root-test',
        privateKey: nonDryPair.privateKeyPem,
        out: makeTempDir('cpamp-slot-untrusted-'),
      })
    ).toThrow(/Unknown untrusted slot key_id/);

    // Production key_id signed with an unrelated Ed25519 private key must fail closed everywhere
    const unrelatedPair = generateSlotKeypair('cpamp-root-2026-01');
    expect(() =>
      packageSlotArchive({
        root: rootWithoutProv,
        version: 'v2.0.0-beta.2',
        sourceCommit: SOURCE_COMMIT,
        platform: 'linux/amd64',
        keyId: 'cpamp-root-2026-01',
        privateKey: unrelatedPair.privateKeyPem,
        out: makeTempDir('cpamp-slot-bad-root-1-'),
      })
    ).toThrow(/signature verification failed/);
    expect(() =>
      packageSlotArchive({
        root: rootWithoutProv,
        version: 'v2.0.0-beta.2',
        sourceCommit: SOURCE_COMMIT,
        platform: 'linux/amd64',
        keyId: 'cpamp-root-2026-01',
        privateKey: unrelatedPair.privateKeyPem,
        publicKeyHex: unrelatedPair.publicKeyHex,
        out: makeTempDir('cpamp-slot-bad-root-2-'),
      })
    ).toThrow(/does not match trusted slot keyring/);

    // Craft an archive claiming cpamp-root-2026-01 signed with an unrelated key and verify extractSlotMetadataFromArchive rejects it even in dryRun + allowEphemeralSlotKey
    const forgedDir = makeTempDir('cpamp-slot-forged-');
    const extractDir = makeTempDir('cpamp-slot-extract-');
    execFileSync('tar', ['-xzf', pkgWithoutProv.archivePath, '-C', extractDir]);
    const manifestPath = path.join(extractDir, 'slot-manifest.json');
    const sigPath = path.join(extractDir, 'slot-manifest.json.sig');
    chmodSync(manifestPath, 0o644);
    chmodSync(sigPath, 0o644);
    const manifestObj = JSON.parse(readFileSync(manifestPath, 'utf8'));
    manifestObj.key_id = 'cpamp-root-2026-01';
    const forgedManifestText = JSON.stringify(manifestObj, null, 2) + '\n';
    writeFileSync(manifestPath, forgedManifestText);
    const forgedSig = signSlotManifestBytes(
      Buffer.from(forgedManifestText, 'utf8'),
      unrelatedPair.privateKeyPem,
      'cpamp-root-2026-01'
    );
    writeFileSync(sigPath, JSON.stringify(forgedSig, null, 2) + '\n');
    chmodSync(manifestPath, 0o444);
    chmodSync(sigPath, 0o444);
    const forgedArchivePath = path.join(forgedDir, 'cpamp-slot_v2.0.0-beta.2_linux_amd64.tar.gz');
    execFileSync('tar', ['-czf', forgedArchivePath, '-C', extractDir, '.']);

    expect(() => extractSlotMetadataFromArchive(forgedArchivePath, 'v2.0.0-beta.2')).toThrow(
      /signature verification failed/
    );
    expect(() =>
      extractSlotMetadataFromArchive(forgedArchivePath, 'v2.0.0-beta.2', {
        dryRun: true,
        allowEphemeralSlotKey: true,
      })
    ).toThrow(/signature verification failed/);
  });

  it('verifies tar member paths, modes, sizes, hashes, and required entries against signed slot-manifest.json', () => {
    const buildUstarHeader = ({ name, typeflag = '0', mode = 0o444, size = 0, linkname = '' }) => {
      const hdr = Buffer.alloc(512, 0);
      Buffer.from(name, 'utf8').copy(hdr, 0, 0, Math.min(Buffer.byteLength(name, 'utf8'), 100));
      Buffer.from(`${mode.toString(8).padStart(7, '0')}\0`, 'ascii').copy(hdr, 100);
      Buffer.from('0000000\0', 'ascii').copy(hdr, 108);
      Buffer.from('0000000\0', 'ascii').copy(hdr, 116);
      Buffer.from(`${size.toString(8).padStart(11, '0')}\0`, 'ascii').copy(hdr, 124);
      Buffer.from('00000000000\0', 'ascii').copy(hdr, 136);
      hdr.fill(0x20, 148, 156);
      hdr.write(typeflag, 156, 1, 'ascii');
      if (linkname) {
        Buffer.from(linkname, 'utf8').copy(
          hdr,
          157,
          0,
          Math.min(Buffer.byteLength(linkname, 'utf8'), 100)
        );
      }
      Buffer.from('ustar\0', 'ascii').copy(hdr, 257);
      Buffer.from('00', 'ascii').copy(hdr, 263);
      let sum = 0;
      for (const byte of hdr) sum += byte;
      Buffer.from(`${sum.toString(8).padStart(6, '0')}\0 `, 'ascii').copy(hdr, 148);
      return hdr;
    };

    const packUstarRecords = (records) => {
      const chunks = [];
      for (const rec of records) {
        const body = rec.body ? Buffer.from(rec.body) : Buffer.alloc(0);
        chunks.push(
          buildUstarHeader({
            name: rec.name,
            typeflag: rec.typeflag ?? '0',
            mode: rec.mode ?? (rec.typeflag === '5' ? 0o755 : 0o444),
            size: rec.typeflag === '5' ? 0 : body.length,
            linkname: rec.linkname ?? '',
          })
        );
        if (body.length > 0) {
          chunks.push(body);
          const rem = body.length % 512;
          if (rem !== 0) chunks.push(Buffer.alloc(512 - rem, 0));
        }
      }
      chunks.push(Buffer.alloc(1024, 0));
      return gzipSync(Buffer.concat(chunks));
    };

    const { root } = stageSlotRoot({
      layout: 'flat',
      version: 'v2.0.0-beta.2',
      platform: 'linux/amd64',
    });
    rmSync(path.join(root, 'share/cpamp/provenance.json'));
    const dryPair = generateSlotKeypair('cpamp-dry-run-2026');
    const pkg = packageSlotArchive({
      root,
      version: 'v2.0.0-beta.2',
      sourceCommit: SOURCE_COMMIT,
      platform: 'linux/amd64',
      keyId: 'cpamp-dry-run-2026',
      privateKey: dryPair.privateKeyPem,
      publicKeyHex: dryPair.publicKeyHex,
      out: makeTempDir('cpamp-slot-member-base-'),
    });
    const verifyOpts = {
      dryRun: true,
      allowEphemeralSlotKey: true,
      publicKeyHex: dryPair.publicKeyHex,
    };
    const baseEntries = parseTarArchive(readFileSync(pkg.archivePath));
    const baseRecords = baseEntries.map((entry) => ({
      name: entry.typeflag === '5' ? `${entry.name.replace(/\/$/, '')}/` : entry.name,
      typeflag: entry.typeflag,
      mode: entry.mode,
      body: entry.typeflag === '5' ? Buffer.alloc(0) : entry.body,
    }));

    const writeArchive = (suffix, gzBytes) => {
      const dir = makeTempDir(`cpamp-slot-member-${suffix}-`);
      const p = path.join(dir, 'cpamp-slot_v2.0.0-beta.2_linux_amd64.tar.gz');
      writeFileSync(p, gzBytes);
      return p;
    };

    // 1. 1-byte modification inside bin/cpamp without re-signing fails closed
    const rawTar = Buffer.from(gunzipSync(readFileSync(pkg.archivePath)));
    let offset = 0;
    let flipped = false;
    while (offset + 512 <= rawTar.length) {
      const hdr = rawTar.subarray(offset, offset + 512);
      if (hdr.every((b) => b === 0)) break;
      const name = hdr.subarray(0, 100).toString('utf8').replace(/\0.*$/, '');
      const size = Number.parseInt(hdr.subarray(124, 136).toString('utf8').replace(/\0.*$/, '').trim() || '0', 8);
      const dataStart = offset + 512;
      if (name === 'bin/cpamp') {
        rawTar[dataStart] ^= 0x01;
        flipped = true;
        break;
      }
      offset = dataStart + Math.ceil(size / 512) * 512;
    }
    expect(flipped).toBe(true);
    expect(() =>
      extractSlotMetadataFromArchive(writeArchive('one-byte', gzipSync(rawTar)), 'v2.0.0-beta.2', verifyOpts)
    ).toThrow(/sha256 mismatch/);

    // 2. Size mismatch on manifested member fails closed
    const sizeMutated = baseRecords.map((r) =>
      r.name === 'bin/cpamp' ? { ...r, body: Buffer.concat([r.body, Buffer.from('x')]) } : r
    );
    expect(() =>
      extractSlotMetadataFromArchive(writeArchive('size', packUstarRecords(sizeMutated)), 'v2.0.0-beta.2', verifyOpts)
    ).toThrow(/size mismatch/);

    // 3. Mode mismatch on manifested member fails closed
    const modeMutated = baseRecords.map((r) =>
      r.name === 'bin/cpamp' ? { ...r, mode: 0o644 } : r
    );
    expect(() =>
      extractSlotMetadataFromArchive(writeArchive('mode', packUstarRecords(modeMutated)), 'v2.0.0-beta.2', verifyOpts)
    ).toThrow(/mode mismatch/);

    // 4. Unmanifested extra file fails closed
    const extraFile = [
      ...baseRecords,
      { name: 'bin/unlisted-tool', typeflag: '0', mode: 0o555, body: Buffer.from('extra\n') },
    ];
    expect(() =>
      extractSlotMetadataFromArchive(writeArchive('extra', packUstarRecords(extraFile)), 'v2.0.0-beta.2', verifyOpts)
    ).toThrow(/unmanifested file bin\/unlisted-tool/);

    // 5. Missing manifested file fails closed
    const missingFile = baseRecords.filter((r) => r.name !== 'share/licenses/cpamp/LICENSE');
    expect(() =>
      extractSlotMetadataFromArchive(writeArchive('missing', packUstarRecords(missingFile)), 'v2.0.0-beta.2', verifyOpts)
    ).toThrow(/missing manifested file share\/licenses\/cpamp\/LICENSE/);

    // 6. Duplicate path fails closed
    const duplicateFile = [
      ...baseRecords,
      baseRecords.find((r) => r.name === 'bin/cpamp'),
    ];
    expect(() =>
      extractSlotMetadataFromArchive(writeArchive('dup', packUstarRecords(duplicateFile)), 'v2.0.0-beta.2', verifyOpts)
    ).toThrow(/Duplicate tar entry path/);

    // 7. Non-regular entry (symlink) fails closed
    const symlinkArchive = [
      ...baseRecords,
      { name: 'bin/evil-link', typeflag: '2', mode: 0o777, linkname: '/etc/passwd' },
    ];
    expect(() =>
      extractSlotMetadataFromArchive(writeArchive('symlink', packUstarRecords(symlinkArchive)), 'v2.0.0-beta.2', verifyOpts)
    ).toThrow(/forbidden non-regular tar entry/);

    // 8. Traversal, leading slash, ./ prefix, and unmanifested directory fail closed
    for (const [label, badName] of [
      ['traversal', 'share/../evil'],
      ['leading-slash', '/etc/passwd'],
    ]) {
      const badPathArchive = [
        ...baseRecords,
        { name: badName, typeflag: '0', mode: 0o444, body: Buffer.from('x') },
      ];
      expect(() =>
        extractSlotMetadataFromArchive(
          writeArchive(label, packUstarRecords(badPathArchive)),
          'v2.0.0-beta.2',
          verifyOpts
        )
      ).toThrow(/Unsafe tar entry path|must not start with \//);
    }

    const dotSlashRenamed = baseRecords.map((r) =>
      r.name === 'bin/cpamp' ? { ...r, name: './bin/cpamp' } : r
    );
    expect(() =>
      extractSlotMetadataFromArchive(
        writeArchive('dot-slash', packUstarRecords(dotSlashRenamed)),
        'v2.0.0-beta.2',
        verifyOpts
      )
    ).toThrow(/forbidden \.\/ entry prefix/);

    const unlistedDir = [
      ...baseRecords,
      { name: 'extra/', typeflag: '5', mode: 0o755 },
    ];
    expect(() =>
      extractSlotMetadataFromArchive(
        writeArchive('unlisted-dir', packUstarRecords(unlistedDir)),
        'v2.0.0-beta.2',
        verifyOpts
      )
    ).toThrow(/unmanifested directory extra/);

    // 9. Signed manifest omitting one of the 8 required slot entries fails closed
    const incompleteManifest = JSON.parse(
      baseRecords.find((r) => r.name === 'slot-manifest.json').body.toString('utf8')
    );
    delete incompleteManifest.files['share/cpamp/runtime/config.seed.yaml'];
    const incompleteManifestText = JSON.stringify(incompleteManifest, null, 2) + '\n';
    const incompleteManifestBytes = Buffer.from(incompleteManifestText, 'utf8');
    const incompleteSigBytes = Buffer.from(
      JSON.stringify(
        signSlotManifestBytes(incompleteManifestBytes, dryPair.privateKeyPem, 'cpamp-dry-run-2026'),
        null,
        2
      ) + '\n',
      'utf8'
    );
    const incompleteRecords = baseRecords
      .filter((r) => r.name !== 'share/cpamp/runtime/config.seed.yaml')
      .map((r) =>
        r.name === 'slot-manifest.json'
          ? { ...r, body: incompleteManifestBytes }
          : r.name === 'slot-manifest.json.sig'
            ? { ...r, body: incompleteSigBytes }
            : r
      );
    expect(() =>
      extractSlotMetadataFromArchive(
        writeArchive('missing-required', packUstarRecords(incompleteRecords)),
        'v2.0.0-beta.2',
        verifyOpts
      )
    ).toThrow(/missing required entry share\/cpamp\/runtime\/config\.seed\.yaml/);

    // 10. Validly signed manifest omitting the MIT license while other notices remain fails closed.
    const omitLicense = (records) => {
      const manifest = JSON.parse(records.find((r) => r.name === 'slot-manifest.json').body.toString('utf8'));
      delete manifest.files['share/licenses/cpamp/LICENSE'];
      const manifestBytes = Buffer.from(JSON.stringify(manifest, null, 2) + '\n', 'utf8');
      const sigBytes = Buffer.from(
        JSON.stringify(
          signSlotManifestBytes(manifestBytes, dryPair.privateKeyPem, 'cpamp-dry-run-2026'),
          null,
          2
        ) + '\n',
        'utf8'
      );
      return records
        .filter((r) => r.name !== 'share/licenses/cpamp/LICENSE')
        .map((r) => {
          return r.name === 'slot-manifest.json'
            ? { ...r, body: manifestBytes }
            : r.name === 'slot-manifest.json.sig'
              ? { ...r, body: sigBytes }
              : r;
        });
    };
    const firstManagerNoticePath = `share/licenses/manager/${buildCompliantSlotLicenseFixture().components.manager.inventory.dependencies[0].notices[0].path}`;
    const managerNotice = baseRecords.find((r) => r.name === firstManagerNoticePath);
    expect(managerNotice).toBeDefined();
    expect(managerNotice.body.length).toBeGreaterThan(0);
    expect(() =>
      extractSlotMetadataFromArchive(
        writeArchive('license-omitted', packUstarRecords(omitLicense(baseRecords))),
        'v2.0.0-beta.2',
        verifyOpts
      )
    ).toThrow(/missing required entry share\/licenses\/cpamp\/LICENSE/);

    // 11. Validly signed manifest declaring a zero-byte MIT license fails closed.
    const emptyLicenseManifest = JSON.parse(
      baseRecords.find((r) => r.name === 'slot-manifest.json').body.toString('utf8')
    );
    const emptyLicenseBody = Buffer.alloc(0);
    emptyLicenseManifest.files['share/licenses/cpamp/LICENSE'] = {
      ...emptyLicenseManifest.files['share/licenses/cpamp/LICENSE'],
      size: 0,
      sha256: `sha256:${createHash('sha256').update(emptyLicenseBody).digest('hex')}`,
    };
    const emptyLicenseManifestBytes = Buffer.from(JSON.stringify(emptyLicenseManifest, null, 2) + '\n', 'utf8');
    const emptyLicenseSigBytes = Buffer.from(
      JSON.stringify(
        signSlotManifestBytes(emptyLicenseManifestBytes, dryPair.privateKeyPem, 'cpamp-dry-run-2026'),
        null,
        2
      ) + '\n',
      'utf8'
    );
    const emptyLicenseRecords = baseRecords.map((r) => {
      if (r.name === 'share/licenses/cpamp/LICENSE') return { ...r, body: emptyLicenseBody };
      if (r.name === 'slot-manifest.json') return { ...r, body: emptyLicenseManifestBytes };
      if (r.name === 'slot-manifest.json.sig') return { ...r, body: emptyLicenseSigBytes };
      return r;
    });
    expect(() =>
      extractSlotMetadataFromArchive(
        writeArchive('license-empty', packUstarRecords(emptyLicenseRecords)),
        'v2.0.0-beta.2',
        verifyOpts
      )
    ).toThrow(/manifest\.files\[share\/licenses\/cpamp\/LICENSE\] has invalid size/);

    // 12. Signed archive with an unsafe notice path traversal in a component inventory fails closed.
    const resignRecords = (records, manifestOverride, extraRecordOverrides = {}) => {
      const manifest = JSON.parse(records.find((r) => r.name === 'slot-manifest.json').body.toString('utf8'));
      manifestOverride(manifest);
      const manifestBytes = Buffer.from(JSON.stringify(manifest, null, 2) + '\n', 'utf8');
      const sigBytes = Buffer.from(
        JSON.stringify(
          signSlotManifestBytes(manifestBytes, dryPair.privateKeyPem, 'cpamp-dry-run-2026'),
          null,
          2
        ) + '\n',
        'utf8'
      );
      return records.map((r) => {
        if (r.name === 'slot-manifest.json') return { ...r, body: manifestBytes };
        if (r.name === 'slot-manifest.json.sig') return { ...r, body: sigBytes };
        if (Object.hasOwn(extraRecordOverrides, r.name)) {
          return { ...r, body: extraRecordOverrides[r.name] };
        }
        return r;
      });
    };
    const signedArchiveWithComponentInventory = (suffix, componentInventory) => {
      const inventoryBytes = Buffer.from(JSON.stringify(componentInventory) + '\n');
      const inventorySha = `sha256:${createHash('sha256').update(inventoryBytes).digest('hex')}`;
      const aggregate = JSON.parse(
        baseRecords.find((r) => r.name === 'share/cpamp/release/third-party-inventory.txt').body.toString('utf8')
      );
      aggregate.components.manager = { inventorySHA256: inventorySha };
      const aggregateBytes = Buffer.from(JSON.stringify(aggregate) + '\n');
      const records = resignRecords(
        baseRecords,
        (manifest) => {
          manifest.files['share/licenses/manager/inventory.json'] = {
            mode: '0444',
            size: inventoryBytes.length,
            sha256: inventorySha,
          };
          manifest.files['share/cpamp/release/third-party-inventory.txt'] = {
            ...manifest.files['share/cpamp/release/third-party-inventory.txt'],
            size: aggregateBytes.length,
            sha256: `sha256:${createHash('sha256').update(aggregateBytes).digest('hex')}`,
          };
        },
        {
          'share/licenses/manager/inventory.json': inventoryBytes,
          'share/cpamp/release/third-party-inventory.txt': aggregateBytes,
        }
      );
      return writeArchive(suffix, packUstarRecords(records));
    };

    expect(() =>
      extractSlotMetadataFromArchive(
        signedArchiveWithComponentInventory('notice-traversal', {
          schemaVersion: 1,
          component: 'manager',
          dependencies: [
            {
              name: 'example.test/manager',
              version: 'v1.0.0',
              notices: [
                {
                  path: '../cpamp/LICENSE',
                  sha256: `sha256:${createHash('sha256').update(REPO_LICENSE).digest('hex')}`,
                },
              ],
            },
          ],
        }),
        'v2.0.0-beta.2',
        verifyOpts
      )
    ).toThrow(/unsafe notice path/);

    // 13. Signed archive whose component inventory has empty dependencies or empty notices fails closed.
    for (const [label, dependencies, pattern] of [
      ['empty-deps', [], /non-empty dependencies/],
      [
        'empty-notices',
        [{ name: 'example.test/manager', version: 'v1.0.0', notices: [] }],
        /non-empty notices/,
      ],
    ]) {
      expect(() =>
        extractSlotMetadataFromArchive(
          signedArchiveWithComponentInventory(label, {
            schemaVersion: 1,
            component: 'manager',
            dependencies,
          }),
          'v2.0.0-beta.2',
          verifyOpts
        )
      ).toThrow(pattern);
    }

    // 14. Signed archive with an aggregate component entry missing inventorySHA256 fails closed.
    const omittedComponentManifest = JSON.parse(
      baseRecords.find((r) => r.name === 'slot-manifest.json').body.toString('utf8')
    );
    const aggregateWithoutDigest = JSON.parse(
      baseRecords.find((r) => r.name === 'share/cpamp/release/third-party-inventory.txt').body.toString('utf8')
    );
    delete aggregateWithoutDigest.components.manager.inventorySHA256;
    const aggregateWithoutDigestBytes = Buffer.from(
      JSON.stringify(aggregateWithoutDigest) + '\n',
      'utf8'
    );
    omittedComponentManifest.files['share/cpamp/release/third-party-inventory.txt'] = {
      ...omittedComponentManifest.files['share/cpamp/release/third-party-inventory.txt'],
      size: aggregateWithoutDigestBytes.length,
      sha256: `sha256:${createHash('sha256').update(aggregateWithoutDigestBytes).digest('hex')}`,
    };
    const omittedDigestRecords = resignRecords(
      baseRecords,
      (manifest) => {
        Object.assign(manifest, omittedComponentManifest);
      },
      {
        'share/cpamp/release/third-party-inventory.txt': aggregateWithoutDigestBytes,
      }
    );
    expect(() =>
      extractSlotMetadataFromArchive(
        writeArchive('omitted-component-digest', packUstarRecords(omittedDigestRecords)),
        'v2.0.0-beta.2',
        verifyOpts
      )
    ).toThrow(/missing a valid inventorySHA256/);

    // 15. R1399-01: Empty source inventory ({}) with matching sourceInventorySHA256 fails closed in release verifier.
    {
      const emptySourceBytes = Buffer.from('{}\n');
      const emptySourceSha = sha256Prefixed(emptySourceBytes);
      const aggregate = JSON.parse(
        baseRecords.find((r) => r.name === 'share/cpamp/release/third-party-inventory.txt').body.toString('utf8')
      );
      aggregate.sourceInventorySHA256 = emptySourceSha;
      const aggregateBytes = Buffer.from(JSON.stringify(aggregate, null, 2) + '\n');
      const emptySourceRecords = resignRecords(
        baseRecords,
        (manifest) => {
          manifest.files['share/cpamp/release/source-dependency-inventory.json'] = {
            mode: '0444',
            size: emptySourceBytes.length,
            sha256: emptySourceSha,
          };
          manifest.files['share/cpamp/release/third-party-inventory.txt'] = {
            mode: '0444',
            size: aggregateBytes.length,
            sha256: sha256Prefixed(aggregateBytes),
          };
        },
        {
          'share/cpamp/release/source-dependency-inventory.json': emptySourceBytes,
          'share/cpamp/release/third-party-inventory.txt': aggregateBytes,
        }
      );
      expect(() =>
        extractSlotMetadataFromArchive(
          writeArchive('r1399-empty-source-inventory', packUstarRecords(emptySourceRecords)),
          'v2.0.0-beta.2',
          verifyOpts
        )
      ).toThrow(/source dependency inventory differs from checked source/);
    }

    // 16. R1399-01: Fabricated single-dependency component inventory per component with recomputed hashes fails closed.
    for (const [component, expectedError] of [
      ['manager', /incomplete declared Go module coverage: manager/],
      ['web', /incomplete direct Web dependency coverage/],
      ['ingress', /missing Go standard-library license/],
      ['runtime-supervisor', /incomplete declared Go module coverage: runtime-supervisor/],
    ]) {
      const baseFixture = buildCompliantSlotLicenseFixture();
      const fakeNoticeRel = 'FAKE.txt';
      const fakeNoticePath = `share/licenses/${component}/${fakeNoticeRel}`;
      const fakeNoticeBytes = Buffer.from(`dummy notice for ${component}\n`);
      const compInv = {
        schemaVersion: 1,
        component,
        ecosystem: component === 'web' ? 'npm' : 'go',
        inputs: baseFixture.components[component].inventory.inputs,
        dependencies: [
          {
            name: component === 'web' ? 'fake-only-pkg' : 'example.test/fake-only',
            version: 'v0.0.1',
            notices: [{ path: fakeNoticeRel, sha256: sha256Prefixed(fakeNoticeBytes) }],
          },
        ],
      };
      const compInvBytes = Buffer.from(JSON.stringify(compInv, null, 2) + '\n');
      const compInvSha = sha256Prefixed(compInvBytes);
      const aggregate = JSON.parse(
        baseRecords.find((r) => r.name === 'share/cpamp/release/third-party-inventory.txt').body.toString('utf8')
      );
      aggregate.components[component] = { inventorySHA256: compInvSha, inventory: compInv };
      aggregate.licenseCoverage[component].packages = 1;
      const aggregateBytes = Buffer.from(JSON.stringify(aggregate, null, 2) + '\n');
      const recordsWithFake = [
        ...baseRecords,
        { name: fakeNoticePath, typeflag: '0', mode: 0o444, body: fakeNoticeBytes },
      ];
      const fabricatedRecords = resignRecords(
        recordsWithFake,
        (manifest) => {
          manifest.files[fakeNoticePath] = {
            mode: '0444',
            size: fakeNoticeBytes.length,
            sha256: sha256Prefixed(fakeNoticeBytes),
          };
          manifest.files[`share/licenses/${component}/inventory.json`] = {
            mode: '0444',
            size: compInvBytes.length,
            sha256: compInvSha,
          };
          manifest.files['share/cpamp/release/third-party-inventory.txt'] = {
            mode: '0444',
            size: aggregateBytes.length,
            sha256: sha256Prefixed(aggregateBytes),
          };
        },
        {
          [`share/licenses/${component}/inventory.json`]: compInvBytes,
          'share/cpamp/release/third-party-inventory.txt': aggregateBytes,
        }
      );
      expect(() =>
        extractSlotMetadataFromArchive(
          writeArchive(`r1399-fabricated-${component}`, packUstarRecords(fabricatedRecords)),
          'v2.0.0-beta.2',
          verifyOpts
        )
      ).toThrow(expectedError);
    }

    // 17. R1399-01: Empty-byte notice file with matching sha256 fails closed in release verifier.
    {
      const baseFixture = buildCompliantSlotLicenseFixture();
      const managerInv = structuredClone(baseFixture.components.manager.inventory);
      const firstNoticeRel = managerInv.dependencies[0].notices[0].path;
      const noticeFullPath = `share/licenses/manager/${firstNoticeRel}`;
      const zeroBytes = Buffer.alloc(0);
      const zeroSha = sha256Prefixed(zeroBytes);
      managerInv.dependencies[0].notices[0].sha256 = zeroSha;
      const managerInvBytes = Buffer.from(JSON.stringify(managerInv, null, 2) + '\n');
      const managerInvSha = sha256Prefixed(managerInvBytes);
      const aggregate = JSON.parse(
        baseRecords.find((r) => r.name === 'share/cpamp/release/third-party-inventory.txt').body.toString('utf8')
      );
      aggregate.components.manager = { inventorySHA256: managerInvSha, inventory: managerInv };
      const aggregateBytes = Buffer.from(JSON.stringify(aggregate, null, 2) + '\n');
      const zeroNoticeRecords = resignRecords(
        baseRecords,
        (manifest) => {
          manifest.files[noticeFullPath] = { mode: '0444', size: 0, sha256: zeroSha };
          manifest.files['share/licenses/manager/inventory.json'] = {
            mode: '0444',
            size: managerInvBytes.length,
            sha256: managerInvSha,
          };
          manifest.files['share/cpamp/release/third-party-inventory.txt'] = {
            mode: '0444',
            size: aggregateBytes.length,
            sha256: sha256Prefixed(aggregateBytes),
          };
        },
        {
          [noticeFullPath]: zeroBytes,
          'share/licenses/manager/inventory.json': managerInvBytes,
          'share/cpamp/release/third-party-inventory.txt': aggregateBytes,
        }
      );
      expect(() =>
        extractSlotMetadataFromArchive(
          writeArchive('r1399-empty-notice', packUstarRecords(zeroNoticeRecords)),
          'v2.0.0-beta.2',
          verifyOpts
        )
      ).toThrow(/empty license text/);
    }

    // 18. R1399-01: Missing bundled Web source (lucide-icons/lucide) with recomputed hashes fails closed in release verifier.
    {
      const baseFixture = buildCompliantSlotLicenseFixture();
      const webInv = structuredClone(baseFixture.components.web.inventory);
      webInv.dependencies = webInv.dependencies.filter((d) => d.name !== 'lucide-icons/lucide');
      const webInvBytes = Buffer.from(JSON.stringify(webInv, null, 2) + '\n');
      const webInvSha = sha256Prefixed(webInvBytes);
      const aggregate = JSON.parse(
        baseRecords.find((r) => r.name === 'share/cpamp/release/third-party-inventory.txt').body.toString('utf8')
      );
      aggregate.components.web = { inventorySHA256: webInvSha, inventory: webInv };
      aggregate.licenseCoverage.web.packages = webInv.dependencies.length;
      const aggregateBytes = Buffer.from(JSON.stringify(aggregate, null, 2) + '\n');
      const missingBundledRecords = resignRecords(
        baseRecords,
        (manifest) => {
          manifest.files['share/licenses/web/inventory.json'] = {
            mode: '0444',
            size: webInvBytes.length,
            sha256: webInvSha,
          };
          manifest.files['share/cpamp/release/third-party-inventory.txt'] = {
            mode: '0444',
            size: aggregateBytes.length,
            sha256: sha256Prefixed(aggregateBytes),
          };
        },
        {
          'share/licenses/web/inventory.json': webInvBytes,
          'share/cpamp/release/third-party-inventory.txt': aggregateBytes,
        }
      );
      expect(() =>
        extractSlotMetadataFromArchive(
          writeArchive('r1399-missing-bundled-web', packUstarRecords(missingBundledRecords)),
          'v2.0.0-beta.2',
          verifyOpts
        )
      ).toThrow(/incomplete bundled Web source notice coverage/);
    }

    // 19. R1399-01: Wrong component schemaVersion or mismatched component name with recomputed hashes fails closed in release verifier.
    for (const [label, mutateInv] of [
      ['wrong-schemaVersion', (inv) => { inv.schemaVersion = 99; }],
      ['wrong-component-name', (inv) => { inv.component = 'web'; }],
    ]) {
      const baseFixture = buildCompliantSlotLicenseFixture();
      const managerInv = structuredClone(baseFixture.components.manager.inventory);
      mutateInv(managerInv);
      const managerInvBytes = Buffer.from(JSON.stringify(managerInv, null, 2) + '\n');
      const managerInvSha = sha256Prefixed(managerInvBytes);
      const aggregate = JSON.parse(
        baseRecords.find((r) => r.name === 'share/cpamp/release/third-party-inventory.txt').body.toString('utf8')
      );
      aggregate.components.manager = { inventorySHA256: managerInvSha, inventory: managerInv };
      const aggregateBytes = Buffer.from(JSON.stringify(aggregate, null, 2) + '\n');
      const badSchemaRecords = resignRecords(
        baseRecords,
        (manifest) => {
          manifest.files['share/licenses/manager/inventory.json'] = {
            mode: '0444',
            size: managerInvBytes.length,
            sha256: managerInvSha,
          };
          manifest.files['share/cpamp/release/third-party-inventory.txt'] = {
            mode: '0444',
            size: aggregateBytes.length,
            sha256: sha256Prefixed(aggregateBytes),
          };
        },
        {
          'share/licenses/manager/inventory.json': managerInvBytes,
          'share/cpamp/release/third-party-inventory.txt': aggregateBytes,
        }
      );
      expect(() =>
        extractSlotMetadataFromArchive(
          writeArchive(`r1399-${label}`, packUstarRecords(badSchemaRecords)),
          'v2.0.0-beta.2',
          verifyOpts
        )
      ).toThrow(/empty or invalid license component: manager/);
    }
  });

  it('validates tar header checksums (octal, signed, base-256) and fails closed on corrupted header blocks', () => {
    const { root } = stageSlotRoot({
      layout: 'flat',
      version: 'v2.0.0-beta.2',
      platform: 'linux/amd64',
    });
    rmSync(path.join(root, 'share/cpamp/provenance.json'));
    const dryPair = generateSlotKeypair('cpamp-dry-run-2026');
    const pkg = packageSlotArchive({
      root,
      version: 'v2.0.0-beta.2',
      sourceCommit: SOURCE_COMMIT,
      platform: 'linux/amd64',
      keyId: 'cpamp-dry-run-2026',
      privateKey: dryPair.privateKeyPem,
      publicKeyHex: dryPair.publicKeyHex,
      out: makeTempDir('cpamp-slot-chksum-base-'),
    });
    const verifyOpts = {
      dryRun: true,
      allowEphemeralSlotKey: true,
      publicKeyHex: dryPair.publicKeyHex,
    };
    const writeArchive = (suffix, gzBytes) => {
      const dir = makeTempDir(`cpamp-slot-chksum-${suffix}-`);
      const archivePath = path.join(dir, 'cpamp-slot_v2.0.0-beta.2_linux_amd64.tar.gz');
      writeFileSync(archivePath, gzBytes);
      return archivePath;
    };
    const findEntryHeaderOffset = (tarBuf, targetName) => {
      let off = 0;
      let paxPath;
      while (off + 512 <= tarBuf.length) {
        const hdr = tarBuf.subarray(off, off + 512);
        if (hdr.every((b) => b === 0)) break;
        const name = hdr.subarray(0, 100).toString('utf8').replace(/\0.*$/, '');
        const prefix = hdr.subarray(345, 500).toString('utf8').replace(/\0.*$/, '');
        const typeflag = hdr.subarray(156, 157).toString('utf8') || '0';
        const size = Number.parseInt(
          hdr.subarray(124, 136).toString('utf8').replace(/\0.*$/, '').trim() || '0',
          8
        );
        const dataStart = off + 512;
        if (typeflag === 'x') {
          const text = tarBuf.subarray(dataStart, dataStart + size).toString('utf8');
          for (const line of text.split('\n')) {
            const match = /^\d+ path=(.*)$/.exec(line);
            if (match) paxPath = match[1];
          }
          off = dataStart + Math.ceil(size / 512) * 512;
          continue;
        }
        const resolvedName = paxPath ?? (prefix ? `${prefix}/${name}` : name);
        paxPath = undefined;
        if (resolvedName === targetName) return off;
        off = dataStart + Math.ceil(size / 512) * 512;
      }
      return -1;
    };
    const computeBlockChecksums = (block) => {
      let unsignedSum = 0;
      let signedSum = 0;
      for (let i = 0; i < 512; i += 1) {
        const byte = i >= 148 && i < 156 ? 0x20 : block[i];
        unsignedSum += byte;
        signedSum += byte >= 0x80 ? byte - 0x100 : byte;
      }
      return { unsignedSum, signedSum };
    };
    const buildRawHeader = ({ name, typeflag = '0', mode = 0o444, size = 0 }) => {
      const hdr = Buffer.alloc(512, 0);
      Buffer.from(name, 'utf8').copy(hdr, 0, 0, Math.min(Buffer.byteLength(name, 'utf8'), 100));
      Buffer.from(`${mode.toString(8).padStart(7, '0')}\0`, 'ascii').copy(hdr, 100);
      Buffer.from('0000000\0', 'ascii').copy(hdr, 108);
      Buffer.from('0000000\0', 'ascii').copy(hdr, 116);
      Buffer.from(`${size.toString(8).padStart(11, '0')}\0`, 'ascii').copy(hdr, 124);
      Buffer.from('00000000000\0', 'ascii').copy(hdr, 136);
      hdr.fill(0x20, 148, 156);
      hdr.write(typeflag, 156, 1, 'ascii');
      Buffer.from('ustar\0', 'ascii').copy(hdr, 257);
      Buffer.from('00', 'ascii').copy(hdr, 263);
      const { unsignedSum } = computeBlockChecksums(hdr);
      Buffer.from(`${unsignedSum.toString(8).padStart(6, '0')}\0 `, 'ascii').copy(hdr, 148);
      return hdr;
    };

    const baseTar = gunzipSync(readFileSync(pkg.archivePath));
    const targetOffset = findEntryHeaderOffset(baseTar, 'bin/cpamp');
    expect(targetOffset).toBeGreaterThanOrEqual(0);

    // 1. Altering 1 octal digit in checksum field (offset 148..154) without touching payload or manifest(.sig) fails closed
    const singleDigitTar = Buffer.from(baseTar);
    let octalIdx = -1;
    for (let i = 154; i >= 148; i -= 1) {
      if (singleDigitTar[targetOffset + i] >= 0x30 && singleDigitTar[targetOffset + i] <= 0x37) {
        octalIdx = i;
        break;
      }
    }
    expect(octalIdx).toBeGreaterThanOrEqual(148);
    expect(octalIdx).toBeLessThanOrEqual(154);
    singleDigitTar[targetOffset + octalIdx] ^= 0x01;
    expect(() =>
      extractSlotMetadataFromArchive(
        writeArchive('single-octal', gzipSync(singleDigitTar)),
        'v2.0.0-beta.2',
        verifyOpts
      )
    ).toThrow(/invalid tar header checksum/);

    // 2. Altering a header field without updating checksum fails closed
    const mutatedHeaderTar = Buffer.from(baseTar);
    mutatedHeaderTar[targetOffset + 108] = 0x31; // uid '0' -> '1'
    expect(() =>
      extractSlotMetadataFromArchive(
        writeArchive('mutated-uid', gzipSync(mutatedHeaderTar)),
        'v2.0.0-beta.2',
        verifyOpts
      )
    ).toThrow(/invalid tar header checksum/);

    // 3. Empty or malformed checksum fields (non-octal, embedded space, sign, trailing garbage, bit-7 set) fail closed
    for (const [label, chksumBytes] of [
      ['spaces', Buffer.from('        ', 'ascii')],
      ['nuls', Buffer.alloc(8, 0)],
      ['digit-8', Buffer.from('012348\0 ', 'ascii')],
      ['inner-space', Buffer.from('012 45\0 ', 'ascii')],
      ['plus-sign', Buffer.from('+01234\0 ', 'ascii')],
      ['garbage-after-nul', Buffer.from('012345\0X', 'ascii')],
    ]) {
      const badFieldTar = Buffer.from(baseTar);
      chksumBytes.copy(badFieldTar, targetOffset + 148);
      expect(() =>
        extractSlotMetadataFromArchive(
          writeArchive(label, gzipSync(badFieldTar)),
          'v2.0.0-beta.2',
          verifyOpts
        )
      ).toThrow(/invalid tar header checksum/);
    }

    const bit7Tar = Buffer.from(baseTar);
    bit7Tar[targetOffset + 148] |= 0x80;
    expect(() =>
      extractSlotMetadataFromArchive(
        writeArchive('bit7-corrupt', gzipSync(bit7Tar)),
        'v2.0.0-beta.2',
        verifyOpts
      )
    ).toThrow(/invalid tar header checksum/);

    // 4. Signed (Sun int8) octal header checksums match Go archive/tar, while base-256 checksum fields are rejected
    const signedTar = Buffer.from(baseTar);
    signedTar[targetOffset + 265] = 0x80; // non-ASCII byte in ignored uname field
    const { signedSum } = computeBlockChecksums(signedTar.subarray(targetOffset, targetOffset + 512));
    expect(signedSum).toBeGreaterThan(0);
    Buffer.from(`${signedSum.toString(8).padStart(6, '0')}\0 `, 'ascii').copy(signedTar, targetOffset + 148);
    expect(
      extractSlotMetadataFromArchive(
        writeArchive('signed-sum', gzipSync(signedTar)),
        'v2.0.0-beta.2',
        verifyOpts
      ).name
    ).toBe('cpamp-slot_v2.0.0-beta.2_linux_amd64.tar.gz');

    const base256Tar = Buffer.from(baseTar);
    const { unsignedSum: b256Sum } = computeBlockChecksums(
      base256Tar.subarray(targetOffset, targetOffset + 512)
    );
    const b256Field = Buffer.alloc(8, 0);
    b256Field[0] = 0x80;
    b256Field.writeUIntBE(b256Sum, 2, 6);
    b256Field.copy(base256Tar, targetOffset + 148);
    expect(() =>
      extractSlotMetadataFromArchive(
        writeArchive('base256-checksum-rejected', gzipSync(base256Tar)),
        'v2.0.0-beta.2',
        verifyOpts
      )
    ).toThrow(/invalid tar header checksum/);
    // 5. PAX extended header ('x') and global PAX header ('g') must pass checksum before PAX/typeflag handling
    const paxKv = 'path=share/licenses/cpamp/LICENSE\n';
    let paxLen = Buffer.byteLength(paxKv, 'utf8') + 2;
    while (`${paxLen} ${paxKv}`.length !== paxLen) {
      paxLen = Buffer.byteLength(`${paxLen} ${paxKv}`, 'utf8');
    }
    const paxRecordBody = Buffer.from(`${paxLen} ${paxKv}`, 'utf8');
    const paxHeader = buildRawHeader({
      name: 'PaxHeaders.0/license',
      typeflag: 'x',
      mode: 0o644,
      size: paxRecordBody.length,
    });
    const paxPadLen = (512 - (paxRecordBody.length % 512)) % 512;
    const paxPadded = Buffer.concat([paxHeader, paxRecordBody, Buffer.alloc(paxPadLen, 0)]);
    const licenseOffset = findEntryHeaderOffset(baseTar, 'share/licenses/cpamp/LICENSE');
    expect(licenseOffset).toBeGreaterThanOrEqual(0);
    const paxValidTar = Buffer.concat([
      baseTar.subarray(0, licenseOffset),
      paxPadded,
      baseTar.subarray(licenseOffset),
    ]);
    expect(
      extractSlotMetadataFromArchive(
        writeArchive('pax-valid', gzipSync(paxValidTar)),
        'v2.0.0-beta.2',
        verifyOpts
      ).name
    ).toBe('cpamp-slot_v2.0.0-beta.2_linux_amd64.tar.gz');

    // Corrupt the 'x' header checksum AND its PAX body: checksum failure must trigger first
    const paxBadChecksumTar = Buffer.from(paxValidTar);
    Buffer.from('malformed', 'ascii').copy(paxBadChecksumTar, licenseOffset + 512);
    paxBadChecksumTar[licenseOffset + 153] ^= 0x01;
    expect(() =>
      extractSlotMetadataFromArchive(
        writeArchive('pax-bad-chksum', gzipSync(paxBadChecksumTar)),
        'v2.0.0-beta.2',
        verifyOpts
      )
    ).toThrow(/invalid tar header checksum/);
    const globalPaxHeader = buildRawHeader({
      name: 'pax_global_header',
      typeflag: 'g',
      mode: 0o644,
      size: 0,
    });
    const globalPaxValidTar = Buffer.concat([globalPaxHeader, baseTar]);
    expect(() =>
      extractSlotMetadataFromArchive(
        writeArchive('pax-global-valid-chksum', gzipSync(globalPaxValidTar)),
        'v2.0.0-beta.2',
        verifyOpts
      )
    ).toThrow(/forbidden non-regular tar entry \("g"\)/);

    const globalPaxBadTar = Buffer.from(globalPaxValidTar);
    globalPaxBadTar[153] ^= 0x01;
    expect(() =>
      extractSlotMetadataFromArchive(
        writeArchive('pax-global-bad-chksum', gzipSync(globalPaxBadTar)),
        'v2.0.0-beta.2',
        verifyOpts
      )
    ).toThrow(/invalid tar header checksum/);
  });

  it('stages public-api-transport-contract.json in package-native.sh so extracted Native roots package directly into signed slots', () => {
    const nativeScriptPath = fileURLToPath(
      new URL('../bin/release/package-native.sh', import.meta.url)
    );
    const nativeScript = readFileSync(nativeScriptPath, 'utf8');
    expect(nativeScript).toContain('tests/fixtures/r1-embedded-api-transport.json');
    expect(nativeScript).toContain(
      '"${package_dir}/share/cpamp/release/public-api-transport-contract.json"'
    );
    expect(nativeScript).toContain(
      'chmod 0444 "${package_dir}/share/cpamp/release/public-api-transport-contract.json"'
    );

    // Verify parse_dockerfile_cpa_v8_pin resolves both amd64 and arm64 CPA 8.1.29 pins
    const repoRootPath = fileURLToPath(new URL('..', import.meta.url));
    const runPinHelper = (args) =>
      execFileSync(
        'bash',
        [
          '-c',
          `runtime_dockerfile="${path.join(repoRootPath, 'Dockerfile')}"; ` +
            `eval "$(sed -n '/^parse_dockerfile_cpa_v8_pin()/,/^}/p' "${nativeScriptPath}")"; ` +
            `parse_dockerfile_cpa_v8_pin ${args}`,
        ],
        { encoding: 'utf8' }
      ).trim();
    expect(runPinHelper('version amd64')).toBe('8.1.29');
    expect(runPinHelper('version arm64')).toBe('8.1.29');
    expect(runPinHelper('asset_arch amd64')).toBe('amd64');
    expect(runPinHelper('asset_arch arm64')).toBe('aarch64');
    expect(runPinHelper('archive_sha256 amd64')).toBe(
      'bcc6d6e4a47312ff8cdee2e269419f80210c84b88422f53a44f6591cb7176a77'
    );
    expect(runPinHelper('executable_sha256 amd64')).toBe(
      '1f1c625f3628f093e4a2a8a9dcb3aca784646eefbd79cfa0299114a09ce0011c'
    );
    expect(runPinHelper('archive_sha256 arm64')).toBe(
      '2b2923083189a753878780e6aa58108e5436a37af9386fc0e59296f58fc603d9'
    );
    expect(runPinHelper('executable_sha256 arm64')).toBe(
      '27d3fc8772440fa0661dafcc445025ecd2c7fb8aebec75db4f94f1fcb849cd0f'
    );
    expect(() => runPinHelper('executable_sha256 riscv64')).toThrow();
    expect(nativeScript).toContain('V2_NATIVE_PLATFORMS');
    expect(nativeScript).toContain('V2_NATIVE_ARCHES');
    expect(nativeScript).toContain('package_v2_platform');

    // Simulate the exact layout emitted by package_v2_linux_arch for BOTH amd64 and arm64
    // and confirm packageSlotArchive succeeds end-to-end with zero hand-injected contract files.
    const workdir = mkdtempSync(path.join(tmpdir(), 'cpamp-native-to-slot-'));
    try {
      for (const arch of ['amd64', 'arm64']) {
        const platform = `linux/${arch}`;
        const nativeRoot = path.join(workdir, `extracted-native-${arch}`);
        for (const dir of [
          'bin',
          'share/cpamp/release',
          'share/cpamp/runtime',
          'share/licenses/cpamp',
          'share/licenses/cli-proxy-api',
          ...SLOT_INVENTORY_COMPONENTS.map((component) => `share/licenses/${component}`),
        ]) {
          mkdirSync(path.join(nativeRoot, dir), { recursive: true });
        }
        const writeFile = (rel, content, mode = 0o644) => {
          const full = path.join(nativeRoot, rel);
          writeFileSync(full, content);
          chmodSync(full, mode);
        };
        writeFile('bin/cpamp', Buffer.from(`manager-bin-${arch}`), 0o755);
        writeFile('bin/cpamp-ingress', Buffer.from(`ingress-bin-${arch}`), 0o755);
        writeFile('bin/cpamp-runtime-supervisor', Buffer.from(`supervisor-bin-${arch}`), 0o755);
        writeFile('bin/cpamp-launcher', Buffer.from(`launcher-bin-${arch}`), 0o755);
        writeFile('bin/cpamp-native-launcher', Buffer.from('#!/bin/sh\n'), 0o755);
        writeFile('cpamp-native-launcher', Buffer.from('#!/bin/sh\n'), 0o755);
        writeFile('cpampctl', Buffer.from('#!/bin/sh\n'), 0o755);
        writeFile('cpamp.service', Buffer.from('[Unit]\n'), 0o644);
        writeFile('share/cpamp/release/fullweb-manifest.json', Buffer.from('{"assets":{}}\n'), 0o444);
        const contractBytes = readFileSync(
          new URL('./fixtures/r1-embedded-api-transport.json', import.meta.url)
        );
        writeFile('share/cpamp/release/public-api-transport-contract.json', contractBytes, 0o444);
        writeFile(
          'share/cpamp/release/base-abi.json',
          Buffer.from(`{"schema_version":1,"base_epoch":1,"platform":"${platform}"}\n`),
          0o444
        );
        writeFile(
          'share/cpamp/runtime/cpa-artifact.json',
          Buffer.from('{"schemaVersion":1,"engine":"cpa","version":"8.1.29"}\n'),
          0o444
        );
        writeFile('share/cpamp/runtime/config.seed.yaml', Buffer.from('port: 8317\n'), 0o644);
        writeFile('share/cpamp/runtime/seed-lineage.json', Buffer.from('{"schema_version":1}\n'), 0o644);
        writeCompliantSlotLicenses((rel, body, mode) => {
          const full = path.join(nativeRoot, rel);
          mkdirSync(path.dirname(full), { recursive: true });
          writeFileSync(full, body);
          chmodSync(full, mode);
        });
        writeFile('share/licenses/cli-proxy-api/LICENSE', Buffer.from('MIT\n'), 0o444);
        const keypair = generateSlotKeypair('cpamp-dry-run-2026');
        const outArchive = path.join(workdir, `cpamp-slot_v2.0.0-beta.2_linux_${arch}.tar.gz`);
        const packaged = packageSlotArchive({
          root: nativeRoot,
          version: 'v2.0.0-beta.2',
          sourceCommit: 'a'.repeat(40),
          platform,
          minBaseEpoch: 1,
          schemaGeneration: 1,
          privateKey: keypair.privateKeyPem,
          publicKeyHex: keypair.publicKeyHex,
          keyId: 'cpamp-dry-run-2026',
          allowEphemeralSlotKey: true,
          out: outArchive,
        });
        expect(existsSync(outArchive)).toBe(true);
        expect(packaged.manifest.version).toBe('v2.0.0-beta.2');
        const meta = extractSlotMetadataFromArchive(outArchive, 'v2.0.0-beta.2', {
          dryRun: true,
          allowEphemeralSlotKey: true,
          publicKeyHex: keypair.publicKeyHex,
        });
        expect(meta.name).toBe(`cpamp-slot_v2.0.0-beta.2_linux_${arch}.tar.gz`);
        expect(meta.platform).toBe(platform);
      }
    } finally {
      rmSync(workdir, { recursive: true, force: true });
    }
  });
});
