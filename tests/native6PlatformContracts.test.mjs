import { execFileSync } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';
import {
  assertV2AssetSet,
  expectedV2AssetNames,
  resolveV2NativePlatformSet,
  v2DockerPlatforms,
  v2NativeArchiveName,
  v2NativeArchiveNames,
  v2NativePlatforms,
  v2Platforms,
  v2SlotPlatforms,
} from '../bin/release/update-contract.mjs';
import { generateReleaseInfo } from '../bin/release/generate-release-info.mjs';

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');

describe('v2 6-platform native release contracts & CPA v8 pins', () => {
  it('keeps bin/release/cpa-v8-pins.json Linux pins in exact parity with Dockerfile', () => {
    const pinsPath = path.join(repoRoot, 'bin/release/cpa-v8-pins.json');
    const pins = JSON.parse(readFileSync(pinsPath, 'utf8'));
    expect(pins.schemaVersion).toBe(1);
    expect(pins.engine).toBe('cpa');
    expect(pins.version).toBe('8.1.29');
    expect(pins.repository).toBe('router-for-me/CLIProxyAPI');
    expect(Object.keys(pins.platforms)).toEqual(v2NativePlatforms);

    const dockerfile = readFileSync(path.join(repoRoot, 'Dockerfile'), 'utf8');
    expect(dockerfile).toContain(`CLIProxyAPI_${pins.version}_linux_`);

    for (const arch of ['amd64', 'arm64']) {
      const pin = pins.platforms[`linux/${arch}`];
      expect(dockerfile).toContain(`archive_sha256="${pin.archiveSha256}"`);
      expect(dockerfile).toContain(`executable_sha256="${pin.executableSha256}"`);
      expect(dockerfile).toContain(`asset_arch="${pin.assetArch}"`);
    }

    for (const platform of v2NativePlatforms) {
      const pin = pins.platforms[platform];
      const [os, arch] = platform.split('/');
      expect(pin.os).toBe(os);
      expect(pin.arch).toBe(arch);
      expect(pin.archiveFormat).toBe(os === 'windows' ? 'zip' : 'tar.gz');
      expect(pin.executableName).toBe(os === 'windows' ? 'cli-proxy-api.exe' : 'cli-proxy-api');
      expect(pin.archiveSha256).toMatch(/^[0-9a-f]{64}$/);
      expect(pin.executableSha256).toMatch(/^[0-9a-f]{64}$/);
      expect(pin.licenseSha256).toMatch(/^[0-9a-f]{64}$/);
    }
  });

  it('decouples v2DockerPlatforms/v2SlotPlatforms (linux 2-arch) from v2NativePlatforms (6-platform)', () => {
    expect(v2DockerPlatforms).toEqual(['linux/amd64', 'linux/arm64']);
    expect(v2SlotPlatforms).toEqual(['linux/amd64', 'linux/arm64']);
    expect(v2NativePlatforms).toEqual([
      'linux/amd64',
      'linux/arm64',
      'darwin/amd64',
      'darwin/arm64',
      'windows/amd64',
      'windows/arm64',
    ]);

    const tag = 'v2.0.0-beta.2';
    expect(v2NativeArchiveName(tag, 'amd64')).toBe(`cpamp-native-v2_${tag}_linux_amd64.tar.gz`);
    expect(v2NativeArchiveName(tag, 'darwin/arm64')).toBe(
      `cpamp-native-v2_${tag}_darwin_arm64.tar.gz`
    );
    expect(v2NativeArchiveName(tag, 'windows', 'amd64')).toBe(
      `cpamp-native-v2_${tag}_windows_amd64.zip`
    );
    expect(v2NativeArchiveNames(tag, v2NativePlatforms)).toEqual([
      `cpamp-native-v2_${tag}_linux_amd64.tar.gz`,
      `cpamp-native-v2_${tag}_linux_arm64.tar.gz`,
      `cpamp-native-v2_${tag}_darwin_amd64.tar.gz`,
      `cpamp-native-v2_${tag}_darwin_arm64.tar.gz`,
      `cpamp-native-v2_${tag}_windows_amd64.zip`,
      `cpamp-native-v2_${tag}_windows_arm64.zip`,
    ]);

    expect(resolveV2NativePlatformSet(v2NativePlatforms)).toEqual(v2NativePlatforms);
    expect(() => resolveV2NativePlatformSet(['darwin/arm64'])).toThrow(
      /Unsupported v2 native platform set/
    );
    expect(resolveV2NativePlatformSet(['linux/amd64', 'linux/arm64'])).toEqual([
      'linux/amd64',
      'linux/arm64',
    ]);
    expect(() =>
      resolveV2NativePlatformSet(['linux/amd64', 'linux/arm64', 'darwin/amd64'])
    ).toThrow(/Unsupported v2 native platform set/);

    const expected6 = expectedV2AssetNames(tag, {
      nativePlatforms: v2NativePlatforms,
      slotPlatforms: v2SlotPlatforms,
    });
    expect(assertV2AssetSet(expected6, tag)).toEqual(expected6);
    expect(
      assertV2AssetSet(expected6, tag, {
        nativePlatforms: v2NativePlatforms,
        slotPlatforms: v2SlotPlatforms,
      })
    ).toEqual(expected6);
    expect(() =>
      assertV2AssetSet([...expected6, `cpamp-slot_${tag}_darwin_arm64.tar.gz`], tag, {
        nativePlatforms: v2NativePlatforms,
        slotPlatforms: v2SlotPlatforms,
      })
    ).toThrow(/asset set mismatch/);
  });

  it('infers 6-platform native distribution with .tar.gz and .zip magic checks in generateReleaseInfo', () => {
    const tag = 'v2.0.0-beta.1';
    const sha = 'a'.repeat(40);
    const workdir = mkdtempSync(path.join(tmpdir(), 'cpamp-6plat-relinfo-'));
    try {
      const archives = v2NativePlatforms.map((platform) => {
        const name = v2NativeArchiveName(tag, platform);
        const filePath = path.join(workdir, name);
        const magic = name.endsWith('.zip')
          ? Buffer.from([0x50, 0x4b, 0x03, 0x04, 0x00, 0x00])
          : Buffer.from([0x1f, 0x8b, 0x08, 0x00, 0x00, 0x00]);
        writeFileSync(filePath, magic);
        return filePath;
      });
      const pairing = {
        schema_version: 2,
        version: tag,
        source_commit: sha,
        platforms: [...v2Platforms],
        cpa: {
          version: '8.1.29',
          artifacts: {
            'linux/amd64': { artifact_id: `sha256:${'8'.repeat(64)}` },
            'linux/arm64': { artifact_id: `sha256:${'9'.repeat(64)}` },
          },
        },
        compose: {
          filename: 'docker-compose.v2-embedded.yml',
          sha256: `sha256:${'1'.repeat(64)}`,
        },
        fullweb: { manifest_sha256: `sha256:${'2'.repeat(64)}` },
        api_contract: { sha256: `sha256:${'3'.repeat(64)}` },
        images: {
          slim: {
            repository: 'seakee/cpamp',
            tag: '2.0.0-beta.1',
            manifest_digest: `sha256:${'4'.repeat(64)}`,
            image_ref: `seakee/cpamp:2.0.0-beta.1@sha256:${'4'.repeat(64)}`,
            platforms: {
              'linux/amd64': {
                manifest_digest: `sha256:${'a'.repeat(64)}`,
                image_config_digest: `sha256:${'b'.repeat(64)}`,
                release_provenance_sha256: `sha256:${'5'.repeat(64)}`,
              },
              'linux/arm64': {
                manifest_digest: `sha256:${'c'.repeat(64)}`,
                image_config_digest: `sha256:${'d'.repeat(64)}`,
                release_provenance_sha256: `sha256:${'e'.repeat(64)}`,
              },
            },
          },
          full: {
            repository: 'seakee/cpamp',
            tag: '2.0.0-beta.1-full',
            manifest_digest: `sha256:${'6'.repeat(64)}`,
            image_ref: `seakee/cpamp:2.0.0-beta.1-full@sha256:${'6'.repeat(64)}`,
            platforms: {
              'linux/amd64': {
                manifest_digest: `sha256:${'1'.repeat(64)}`,
                image_config_digest: `sha256:${'2'.repeat(64)}`,
                release_provenance_sha256: `sha256:${'7'.repeat(64)}`,
              },
              'linux/arm64': {
                manifest_digest: `sha256:${'3'.repeat(64)}`,
                image_config_digest: `sha256:${'4'.repeat(64)}`,
                release_provenance_sha256: `sha256:${'5'.repeat(64)}`,
              },
            },
          },
        },
      };
      const notes = [
        `<!-- cpamp-update\n${JSON.stringify({
          summary: { zh: '6 平台原生测试版', en: '6-platform native beta', ja: '6プラットフォームベータ' },
          update: {
            breaking: false,
            migration_required: false,
            minimum_direct_upgrade_version: 'v1.14.10',
            upgrade_guide_url: 'https://cpamp-docs.seakee.dev/next/upgrade',
          },
          compatibility: { minimum_cpa_version: 'v8.1.29' },
        })}\n-->`,
        `# ${tag}`,
      ].join('\n');

      const info = generateReleaseInfo(tag, sha, notes, {
        allowV2Beta: true,
        pairing,
        nativeArchives: archives,
      });
      expect(info.supported_platforms.docker).toEqual(v2Platforms);
      expect(info.supported_platforms.native).toEqual(v2NativePlatforms);
      expect(info.distribution.native.assets).toEqual(
        v2NativeArchiveNames(tag, v2NativePlatforms)
      );

      // Corrupt zip magic must fail closed
      const badZip = path.join(workdir, v2NativeArchiveName(tag, 'windows/amd64'));
      writeFileSync(badZip, Buffer.from('not-a-zip'));
      expect(() =>
        generateReleaseInfo(tag, sha, notes, {
          allowV2Beta: true,
          pairing,
          nativeArchives: archives,
        })
      ).toThrow(/non-empty zip archive/);
    } finally {
      rmSync(workdir, { recursive: true, force: true });
    }
  });

  it('verifies Mach-O, PE32+, and native archives in verify-embedded-candidate.py', () => {
    const script = `
import hashlib, importlib.util, io, json, struct, sys, tarfile, tempfile, zipfile
from pathlib import Path

spec = importlib.util.spec_from_file_location("vec", "bin/release/verify-embedded-candidate.py")
vec = importlib.util.module_from_spec(spec)
spec.loader.exec_module(vec)
sys.path.insert(0, "tests")
import image_evidence_fixtures as fixtures

ROOT_LICENSE = Path("LICENSE").read_bytes()

def make_macho(cputype):
    return struct.pack("<IIIIIIII", 0xFEEDFACF, cputype, 0, 2, 1, 16, 0, 0) + b"\\x00" * 32

def make_pe(machine):
    dos = bytearray(0x80)
    dos[0:2] = b"MZ"
    struct.pack_into("<I", dos, 0x3C, 0x80)
    pe = b"PE\\x00\\x00" + struct.pack("<HHIIIHH", machine, 1, 0, 0, 0, 0x10, 0) + struct.pack("<H", 0x20B) + b"\\x00" * 32
    return bytes(dos) + pe

vec.check_binary_format(make_macho(0x01000007), "cpamp", "darwin/amd64")
vec.check_binary_format(make_macho(0x0100000C), "cpamp", "darwin/arm64")
vec.check_binary_format(make_pe(0x8664), "cpamp.exe", "windows/amd64")
vec.check_binary_format(make_pe(0xAA64), "cpamp.exe", "windows/arm64")

with tempfile.TemporaryDirectory() as td:
    td = Path(td)
    cpa_darwin = make_macho(0x0100000C)
    cpa_win = make_pe(0x8664)
    lic = b"MIT License\\n"
    lic_win = b"MIT License\\r\\n"
    pins = {
        "schemaVersion": 1,
        "engine": "cpa",
        "version": "8.1.29",
        "repository": "router-for-me/CLIProxyAPI",
        "platforms": {
            "darwin/arm64": {
                "os": "darwin", "arch": "arm64", "assetArch": "aarch64",
                "archiveFormat": "tar.gz", "assetName": "cpa.tar.gz",
                "archiveSha256": "0" * 64, "executableName": "cli-proxy-api",
                "executableSha256": hashlib.sha256(cpa_darwin).hexdigest(),
                "licenseSha256": hashlib.sha256(lic).hexdigest(),
            },
            "windows/amd64": {
                "os": "windows", "arch": "amd64", "assetArch": "amd64",
                "archiveFormat": "zip", "assetName": "cpa.zip",
                "archiveSha256": "0" * 64, "executableName": "cli-proxy-api.exe",
                "executableSha256": hashlib.sha256(cpa_win).hexdigest(),
                "licenseSha256": hashlib.sha256(lic_win).hexdigest(),
            },
        },
    }
    pins_path = td / "pins.json"
    pins_path.write_text(json.dumps(pins), encoding="utf-8")

    def native_entries(platform, cpa_bytes, cpa_license, cpamp_license=ROOT_LICENSE):
        is_windows = platform.startswith("windows/")
        ext = ".exe" if is_windows else ""
        if platform.startswith("darwin/"):
            cputype = 0x01000007 if platform.endswith("/amd64") else 0x0100000C
            make_binary = lambda: make_macho(cputype)
        else:
            machine = 0x8664 if platform.endswith("/amd64") else 0xAA64
            make_binary = lambda: make_pe(machine)
        files = {}
        for name in vec.NATIVE_BINARIES:
            payload = cpa_bytes if name == "cli-proxy-api" else make_binary()
            files[f"bin/{name}{ext}"] = payload
        files["share/cpamp/runtime/cpa-artifact.json"] = json.dumps({
            "schemaVersion": 1,
            "engine": "cpa",
            "version": "8.1.29",
            "artifactId": "sha256:" + hashlib.sha256(cpa_bytes).hexdigest(),
        }).encode()
        files["LICENSE"] = cpamp_license
        files["share/licenses/cli-proxy-api/LICENSE"] = cpa_license
        files["share/licenses/cpamp/LICENSE"] = cpamp_license
        files["share/cpamp/release/fullweb-manifest.json"] = b'{"schemaVersion":1,"files":[]}'
        entries = fixtures.make_evidence("native", files, platform=platform)
        control = "cpampctl.ps1" if is_windows else "cpampctl"
        entries[control] = b"# ps1\\n" if is_windows else b"#!/bin/sh\\n"
        return entries

    def write_tar(path, entries):
        with tarfile.open(path, "w:gz") as tf:
            for rel, payload in entries.items():
                ti = tarfile.TarInfo(rel)
                ti.size = len(payload)
                tf.addfile(ti, io.BytesIO(payload))

    def write_zip(path, entries):
        with zipfile.ZipFile(path, "w") as zf:
            for rel, payload in entries.items():
                zf.writestr(rel, payload)

    darwin_tgz = td / "darwin.tar.gz"
    write_tar(darwin_tgz, native_entries("darwin/arm64", cpa_darwin, lic))
    res = vec.verify_native_archive(darwin_tgz, "darwin/arm64", pins_path, expected_source=fixtures.SOURCE_BYTES)
    assert res["controlScript"] == "cpampctl"
    assert res["cpampLicenseSha256"] == hashlib.sha256(ROOT_LICENSE).hexdigest()
    assert res["cpaLicenseSha256"] == hashlib.sha256(lic).hexdigest()

    win_zip = td / "win.zip"
    write_zip(win_zip, native_entries("windows/amd64", cpa_win, lic_win))
    res_win = vec.verify_native_archive(win_zip, "windows/amd64", pins_path, expected_source=fixtures.SOURCE_BYTES)
    assert res_win["controlScript"] == "cpampctl.ps1"
    assert res_win["cpampLicenseSha256"] == hashlib.sha256(ROOT_LICENSE).hexdigest()
    assert res_win["cpaLicenseSha256"] == hashlib.sha256(lic_win).hexdigest()

    # Unix LF CPA license must NOT pass Windows CRLF pin verification.
    bad_win_cpa = native_entries("windows/amd64", cpa_win, lic)
    bad_win_cpa_path = td / "win-lf-cpa-license.zip"
    write_zip(bad_win_cpa_path, bad_win_cpa)

    def expect_raises(fn, needle):
        try:
            fn()
        except ValueError as exc:
            assert needle in str(exc), f"expected {needle!r} in {exc!r}"
            return
        raise AssertionError(f"expected ValueError containing {needle!r}")

    expect_raises(lambda: vec.verify_native_archive(darwin_tgz, "darwin/arm64", pins_path),
                  "source dependency inventory differs from checked source")

    expect_raises(lambda: vec.verify_native_archive(bad_win_cpa_path, "windows/amd64", pins_path, expected_source=fixtures.SOURCE_BYTES),
                  "CPA LICENSE sha256 mismatch")

    bad_missing_root_license = native_entries("darwin/arm64", cpa_darwin, lic)
    del bad_missing_root_license["LICENSE"]
    bad_missing_root_license_path = td / "missing-root-license.tar.gz"
    write_tar(bad_missing_root_license_path, bad_missing_root_license)
    expect_raises(lambda: vec.verify_native_archive(bad_missing_root_license_path, "darwin/arm64", pins_path, expected_source=fixtures.SOURCE_BYTES),
                  "missing LICENSE")

    bad_root_license = native_entries("darwin/arm64", cpa_darwin, lic)
    bad_root_license["LICENSE"] = b"MIT License\\n"
    bad_root_license_path = td / "mismatched-root-license.tar.gz"
    write_tar(bad_root_license_path, bad_root_license)
    expect_raises(lambda: vec.verify_native_archive(bad_root_license_path, "darwin/arm64", pins_path, expected_source=fixtures.SOURCE_BYTES),
                  "CPAMP LICENSE sha256 mismatch at LICENSE")

    bad_missing_cpamp = native_entries("darwin/arm64", cpa_darwin, lic)
    del bad_missing_cpamp["share/licenses/cpamp/LICENSE"]
    bad_missing_cpamp_path = td / "missing-cpamp-license.tar.gz"
    write_tar(bad_missing_cpamp_path, bad_missing_cpamp)
    expect_raises(lambda: vec.verify_native_archive(bad_missing_cpamp_path, "darwin/arm64", pins_path, expected_source=fixtures.SOURCE_BYTES),
                  "missing share/licenses/cpamp/LICENSE")

    bad_cpamp = native_entries("darwin/arm64", cpa_darwin, lic, cpamp_license=b"MIT License\\n")
    bad_cpamp_path = td / "mismatched-cpamp-license.tar.gz"
    write_tar(bad_cpamp_path, bad_cpamp)
    expect_raises(lambda: vec.verify_native_archive(bad_cpamp_path, "darwin/arm64", pins_path, expected_source=fixtures.SOURCE_BYTES),
                  "CPAMP LICENSE sha256 mismatch")

    bad_cpa_license = native_entries("darwin/arm64", cpa_darwin, ROOT_LICENSE)
    bad_cpa_license_path = td / "mismatched-cpa-license.tar.gz"
    write_tar(bad_cpa_license_path, bad_cpa_license)
    expect_raises(lambda: vec.verify_native_archive(bad_cpa_license_path, "darwin/arm64", pins_path, expected_source=fixtures.SOURCE_BYTES),
                  "CPA LICENSE sha256 mismatch")
    bad_missing_notice = native_entries("darwin/arm64", cpa_darwin, lic)
    del bad_missing_notice["share/cpamp/release/third-party-inventory.txt"]
    bad_missing_notice_path = td / "missing-third-party-inventory.tar.gz"
    write_tar(bad_missing_notice_path, bad_missing_notice)
    expect_raises(lambda: vec.verify_native_archive(bad_missing_notice_path, "darwin/arm64", pins_path, expected_source=fixtures.SOURCE_BYTES),
                  "missing share/cpamp/release/third-party-inventory.txt")

    bad_notice = native_entries("darwin/arm64", cpa_darwin, lic)
    bad_notice["share/licenses/manager/fixture/LICENSE"] += b"tampered"
    bad_notice_path = td / "tampered-notice.tar.gz"
    write_tar(bad_notice_path, bad_notice)
    expect_raises(lambda: vec.verify_native_archive(bad_notice_path, "darwin/arm64", pins_path, expected_source=fixtures.SOURCE_BYTES),
                  "license text hash mismatch")
    bad_rel = td / "bad_rel.tar.gz"
    with tarfile.open(bad_rel, "w:gz") as tf:
        ti = tarfile.TarInfo("../bin/cpamp")
        ti.size = 4
        tf.addfile(ti, io.BytesIO(b"1234"))
    expect_raises(lambda: vec._read_native_archive_entries(bad_rel, "tar.gz"), "unsafe archive member path")

    bad_abs = td / "bad_abs.tar.gz"
    with tarfile.open(bad_abs, "w:gz") as tf:
        ti = tarfile.TarInfo("/bin/cpamp")
        ti.size = 4
        tf.addfile(ti, io.BytesIO(b"1234"))
    expect_raises(lambda: vec._read_native_archive_entries(bad_abs, "tar.gz"), "unsafe archive member path")

    bad_dup = td / "bad_dup.tar.gz"
    with tarfile.open(bad_dup, "w:gz") as tf:
        for member_name in ("bin/cpamp", "./bin/cpamp"):
            ti = tarfile.TarInfo(member_name)
            ti.size = 4
            tf.addfile(ti, io.BytesIO(b"1234"))
    expect_raises(lambda: vec._read_native_archive_entries(bad_dup, "tar.gz"), "duplicate archive member path")

    bad_sym = td / "bad_sym.tar.gz"
    with tarfile.open(bad_sym, "w:gz") as tf:
        ti = tarfile.TarInfo("bin/cpamp")
        ti.type = tarfile.SYMTYPE
        ti.linkname = "/etc/passwd"
        tf.addfile(ti)
    expect_raises(lambda: vec._read_native_archive_entries(bad_sym, "tar.gz"), "unsupported non-regular archive member")

    bad_zip_ci = td / "bad_ci.zip"
    with zipfile.ZipFile(bad_zip_ci, "w") as zf:
        zf.writestr("bin/cpamp.exe", b"1234")
        zf.writestr("bin/CPAMP.EXE", b"5678")
    expect_raises(lambda: vec._read_native_archive_entries(bad_zip_ci, "zip"), "case-insensitive duplicate archive member path")

    bad_zip_sym = td / "bad_sym.zip"
    with zipfile.ZipFile(bad_zip_sym, "w") as zf:
        zi = zipfile.ZipInfo("bin/cpamp.exe")
        zi.create_system = 3
        zi.external_attr = (0o120777 << 16)
        zf.writestr(zi, "/etc/passwd")
    expect_raises(lambda: vec._read_native_archive_entries(bad_zip_sym, "zip"), "unsupported symlink archive member")

    bad_tar_ci = td / "bad_ci.tar.gz"
    with tarfile.open(bad_tar_ci, "w:gz") as tf:
        for member_name in ("bin/cpamp", "bin/CPAMP"):
            ti = tarfile.TarInfo(member_name)
            ti.size = 4
            tf.addfile(ti, io.BytesIO(b"1234"))
    expect_raises(lambda: vec._read_native_archive_entries(bad_tar_ci, "tar.gz"), "case-insensitive duplicate archive member path")

    bad_tar_conflict = td / "bad_conflict.tar.gz"
    with tarfile.open(bad_tar_conflict, "w:gz") as tf:
        for member_name in ("bin/cpamp", "bin/cpamp/foo"):
            ti = tarfile.TarInfo(member_name)
            ti.size = 4
            tf.addfile(ti, io.BytesIO(b"1234"))
    expect_raises(lambda: vec._read_native_archive_entries(bad_tar_conflict, "tar.gz"), "archive file/directory path conflict")

    bad_zip_conflict = td / "bad_conflict.zip"
    with zipfile.ZipFile(bad_zip_conflict, "w") as zf:
        zf.writestr("bin/cpamp", b"1234")
        zf.writestr("bin/cpamp/foo", b"5678")
    expect_raises(lambda: vec._read_native_archive_entries(bad_zip_conflict, "zip"), "archive file/directory path conflict")
print("PY_NATIVE_VERIFY_OK")
`;
    const out = execFileSync('python3', ['-c', script], {
      cwd: repoRoot,
      encoding: 'utf8',
    });
    expect(out.trim()).toBe('PY_NATIVE_VERIFY_OK');
  });
});
