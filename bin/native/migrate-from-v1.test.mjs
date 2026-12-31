import { describe, it, afterEach } from 'node:test';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { spawnSync, execFileSync } from 'node:child_process';
import {
  chmodSync,
  copyFileSync,
  existsSync,
  lstatSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  realpathSync,
  rmSync,
  statSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const repoRoot = path.resolve(__dirname, '../..');
const ctlScript = path.join(repoRoot, 'bin/native/cpampctl.sh');
const launcherScript = path.join(repoRoot, 'bin/native/cpamp-native-launcher');
const systemdUnitTemplate = path.join(repoRoot, 'bin/native/cpamp.service');

const cleanupDirs = [];

function makeTempDir(prefix) {
  const dir = realpathSync(mkdtempSync(path.join(os.tmpdir(), prefix)));
  cleanupDirs.push(dir);
  return dir;
}

afterEach(() => {
  while (cleanupDirs.length > 0) {
    const dir = cleanupDirs.pop();
    try {
      rmSync(dir, { recursive: true, force: true });
    } catch {
      // ignore cleanup errors
    }
  }
});

function snapshotTreeHashes(rootDir) {
  const out = {};
  const walk = (dir) => {
    const entries = readdirSync(dir, { withFileTypes: true }).sort((a, b) =>
      a.name.localeCompare(b.name)
    );
    for (const entry of entries) {
      const full = path.join(dir, entry.name);
      const rel = path.relative(rootDir, full);
      const st = lstatSync(full);
      if (st.isSymbolicLink()) {
        out[rel] = `symlink`;
      } else if (st.isDirectory()) {
        out[rel] = `dir`;
        walk(full);
      } else {
        const hash = createHash('sha256').update(readFileSync(full)).digest('hex');
        out[rel] = `file:${st.size}:${hash}`;
      }
    }
  };
  walk(rootDir);
  return out;
}

function createMockSystemctl(baseDir, initialUnits = {}) {
  mkdirSync(baseDir, { recursive: true });
  const statePath = path.join(baseDir, 'systemctl-state.json');
  const logPath = path.join(baseDir, 'systemctl.log');
  const binPath = path.join(baseDir, 'mock-systemctl');
  writeFileSync(statePath, JSON.stringify(initialUnits, null, 2));
  writeFileSync(logPath, '');

  const script = `#!/usr/bin/env node
const fs = require("node:fs");
const statePath = ${JSON.stringify(statePath)};
const logPath = ${JSON.stringify(logPath)};
const args = process.argv.slice(2);
fs.appendFileSync(logPath, args.join(" ") + "\\n");

const load = () => JSON.parse(fs.readFileSync(statePath, "utf8"));
const save = (s) => fs.writeFileSync(statePath, JSON.stringify(s, null, 2));

const cmd = args[0];
const unit = args[1] || "";

if (cmd === "daemon-reload") {
  process.exit(0);
}

const state = load();
const ensureUnit = (name) => {
  if (!state[name]) {
    state[name] = { loaded: false, active: false, substate: "dead", enabled: false };
  }
  return state[name];
};

if (cmd === "show") {
  const target = args[args.length - 1];
  const u = state[target] || { loaded: false, active: false, substate: "dead", enabled: false };
  const loadState = u.loaded ? "loaded" : "not-found";
  const activeState = u.active ? "active" : "inactive";
  const subState = u.active ? (u.substate || "running") : "dead";
  if (args.includes("--value")) {
    process.stdout.write(loadState + "\\n" + activeState + "\\n" + subState + "\\n");
  } else {
    process.stdout.write("LoadState=" + loadState + "\\nActiveState=" + activeState + "\\nSubState=" + subState + "\\n");
  }
  process.exit(0);
}

if (cmd === "is-enabled") {
  const u = state[unit];
  if (u && u.enabled) {
    process.stdout.write("enabled\\n");
    process.exit(0);
  }
  process.stdout.write("disabled\\n");
  process.exit(1);
}

if (cmd === "enable") {
  const u = ensureUnit(unit);
  u.loaded = true;
  u.enabled = true;
  save(state);
  process.exit(0);
}

if (cmd === "disable") {
  const u = ensureUnit(unit);
  u.enabled = false;
  save(state);
  process.exit(0);
}

if (cmd === "start") {
  const u = ensureUnit(unit);
  u.loaded = true;
  u.active = true;
  u.substate = "running";
  save(state);
  process.exit(0);
}

if (cmd === "stop") {
  const u = ensureUnit(unit);
  u.active = false;
  u.substate = "dead";
  save(state);
  process.exit(0);
}

if (cmd === "is-active") {
  const target = args[args.length - 1];
  const quiet = args.includes("--quiet");
  const u = state[target];
  if (u && u.active) {
    if (!quiet) process.stdout.write("active\\n");
    process.exit(0);
  }
  if (!quiet) process.stdout.write("inactive\\n");
  process.exit(3);
}

process.stderr.write("Unsupported mock systemctl command: " + args.join(" ") + "\\n");
process.exit(2);
`;

  writeFileSync(binPath, script, { mode: 0o755 });
  chmodSync(binPath, 0o755);
  return {
    binPath,
    logPath,
    statePath,
    readLog: () =>
      readFileSync(logPath, 'utf8')
        .trim()
        .split('\n')
        .filter(Boolean),
    readState: () => JSON.parse(readFileSync(statePath, 'utf8')),
  };
}

function createV1Home(baseDir, options = {}) {
  const fromHome = options.fromHome || path.join(baseDir, 'opt-cpa-manager-plus');
  const fromDataDir = options.fromDataDir || path.join(fromHome, 'data');
  const archivesDir = path.join(fromDataDir, 'usage-archives');
  mkdirSync(fromHome, { recursive: true });
  mkdirSync(archivesDir, { recursive: true });
  writeFileSync(path.join(fromDataDir, 'usage.sqlite'), options.sqliteBytes || 'sqlite-v1-data-bytes\n');
  writeFileSync(path.join(fromDataDir, 'data.key'), options.keyBytes || '0123456789abcdef0123456789abcdef');
  writeFileSync(path.join(archivesDir, '2026-01.jsonl'), '{"id":1}\n');

  if (options.withCpa) {
    const cpaDir = options.cpaDir || path.join(fromHome, 'cpa');
    mkdirSync(path.join(cpaDir, 'auths'), { recursive: true });
    writeFileSync(
      path.join(cpaDir, 'config.yaml'),
      options.cpaConfigYaml !== undefined
        ? options.cpaConfigYaml
        : 'config-version: 8\nport: 8317\nauth-dir: ./auths\napi-keys:\n  - key-1\n'
    );
    writeFileSync(path.join(cpaDir, 'auths', 'cred.json'), '{"provider":"codex"}\n');
  }

  if (options.withRunSh) {
    writeFileSync(
      path.join(fromHome, 'run.sh'),
      [
        '#!/usr/bin/env bash',
        `export USAGE_DATA_DIR="${fromDataDir}"`,
        `export USAGE_DB_PATH="${path.join(fromDataDir, 'usage.sqlite')}"`,
        `export CPA_MANAGER_DATA_KEY_PATH="${path.join(fromDataDir, 'data.key')}"`,
        'exec ./cpa-manager-plus',
        '',
      ].join('\n'),
      { mode: 0o755 }
    );
  }

  return { fromHome, fromDataDir };
}

function createStubCpampBinary(binPath, behavior = {}) {
  const logPath = behavior.logPath;
  const script = `#!/usr/bin/env node
const fs = require("node:fs");
const path = require("node:path");

const args = process.argv.slice(2);
const logPath = ${JSON.stringify(logPath)};
if (logPath) {
  fs.appendFileSync(logPath, "cpamp " + args.join(" ") + "\\n");
}

const flagValue = (name) => {
  const idx = args.indexOf(name);
  return idx >= 0 && idx + 1 < args.length ? args[idx + 1] : "";
};

if (args[0] === "upgrade" && args[1] === "preflight") {
  const mode = process.env.STUB_PREFLIGHT_MODE || "ok";
  if (mode === "block") {
    process.stdout.write(JSON.stringify({ ready: false, blocker: "legacy_db_corrupt" }) + "\\n");
    process.exit(1);
  }
  process.stdout.write(JSON.stringify({ ready: true, cpaDir: flagValue("--cpa-dir") || null }) + "\\n");
  process.exit(0);
}

if (args[0] === "upgrade" && args[1] === "run") {
  const legacy = flagValue("--legacy");
  const target = flagValue("--target");
  const bundle = flagValue("--bundle");
  if (process.env.STUB_RUN_FAIL === "1") {
    process.stderr.write("stub upgrade run failed\\n");
    process.exit(1);
  }
  fs.mkdirSync(target, { recursive: true });
  fs.copyFileSync(path.join(legacy, "usage.sqlite"), path.join(target, "usage.sqlite"));
  if (fs.existsSync(path.join(legacy, "data.key"))) {
    fs.copyFileSync(path.join(legacy, "data.key"), path.join(target, "data.key"));
  }
  fs.mkdirSync(bundle, { recursive: true });
  fs.writeFileSync(path.join(bundle, "manifest.json"), JSON.stringify({ legacy, target }) + "\\n");
  process.exit(0);
}

if (args[0] === "upgrade" && args[1] === "reconcile") {
  const mode = process.env.STUB_RECONCILE_MODE || "ok";
  if (mode === "mismatch") {
    process.stdout.write(JSON.stringify({
      ready: true,
      recorded: false,
      errorCode: "upgrade_reconcile_mismatch"
    }) + "\\n");
    process.exit(1);
  }
  if (mode === "error") {
    process.stdout.write(JSON.stringify({
      ready: false,
      recorded: false,
      errorCode: "upgrade_reconcile_failed"
    }) + "\\n");
    process.exit(2);
  }
  process.stdout.write(JSON.stringify({
    ready: true,
    recorded: true,
    cpaDir: flagValue("--cpa-dir") || null
  }) + "\\n");
  process.exit(0);
}

process.stderr.write("Unexpected cpamp invocation: " + args.join(" ") + "\\n");
process.exit(2);
`;
  writeFileSync(binPath, script, { mode: 0o755 });
  chmodSync(binPath, 0o755);
}

function createV2TargetOrBundle(dir, options = {}) {
  const binDir = path.join(dir, 'bin');
  const shareDir = path.join(dir, 'share/cpamp/runtime');
  mkdirSync(binDir, { recursive: true });
  mkdirSync(shareDir, { recursive: true });

  const cpampLog = options.cpampLog || path.join(dir, 'cpamp.log');
  if (!existsSync(cpampLog)) {
    writeFileSync(cpampLog, '');
  }
  createStubCpampBinary(path.join(binDir, 'cpamp'), { logPath: cpampLog });

  for (const name of ['cpamp-ingress', 'cpamp-runtime-supervisor', 'cli-proxy-api']) {
    const p = path.join(binDir, name);
    writeFileSync(p, '#!/usr/bin/env bash\nexit 0\n', { mode: 0o755 });
    chmodSync(p, 0o755);
  }
  copyFileSync(launcherScript, path.join(binDir, 'cpamp-native-launcher'));
  chmodSync(path.join(binDir, 'cpamp-native-launcher'), 0o755);
  copyFileSync(launcherScript, path.join(dir, 'cpamp-native-launcher'));
  chmodSync(path.join(dir, 'cpamp-native-launcher'), 0o755);
  copyFileSync(ctlScript, path.join(dir, 'cpampctl'));
  chmodSync(path.join(dir, 'cpampctl'), 0o755);
  copyFileSync(systemdUnitTemplate, path.join(dir, 'cpamp.service'));
  chmodSync(path.join(dir, 'cpamp.service'), 0o644);
  writeFileSync(path.join(dir, 'share/cpamp/provenance.json'), '{"schemaVersion":1}\n');
  writeFileSync(path.join(shareDir, 'seed-lineage.json'), '{"schemaVersion":1}\n');

  return { binDir, cpampLog };
}

describe('cpampctl migrate-from-v1', () => {
  it('prints a read-only migration plan on dry-run without touching 1.x service or files', () => {
    const baseDir = makeTempDir('cpamp-mig-dry-');
    const customData = path.join(baseDir, 'custom-v1-data');
    const { fromHome } = createV1Home(baseDir, {
      fromDataDir: customData,
      withRunSh: true,
      withCpa: true,
    });
    const beforeHashes = snapshotTreeHashes(fromHome);
    const beforeDataHashes = snapshotTreeHashes(customData);

    const v2Home = path.join(baseDir, 'v2-home');
    const { cpampLog } = createV2TargetOrBundle(v2Home, {
      cpampLog: path.join(baseDir, 'cpamp.log'),
    });
    const stateDir = path.join(baseDir, 'upgrade-state');
    const systemdDir = path.join(baseDir, 'systemd');
    mkdirSync(systemdDir, { recursive: true });

    const systemctl = createMockSystemctl(baseDir, {
      'cpa-manager-plus.service': {
        loaded: true,
        active: true,
        substate: 'running',
        enabled: true,
      },
    });

    const res = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
        '--unit-dir',
        systemdDir,
        '--public-origin',
        'https://proxy.example.com/',
      ],
      {
        env: {
          ...process.env,
          CPAMP_SYSTEMCTL_BIN: systemctl.binPath,
        },
        encoding: 'utf8',
      }
    );

    assert.equal(res.status, 0, `stderr: ${res.stderr}`);
    assert.match(res.stdout, /Dry-run migration plan/);
    assert.match(res.stdout, new RegExp(`1\\.x home:\\s+${fromHome}`));
    assert.match(res.stdout, new RegExp(`1\\.x data dir:\\s+${customData}`));
    assert.match(res.stdout, new RegExp(`1\\.x CPA dir:\\s+${path.join(fromHome, 'cpa')}`));
    assert.match(res.stdout, /Public origin:\s+https:\/\/proxy\.example\.com/);
    assert.match(res.stdout, /--cpa-dir/);

    // Must not mutate 1.x service or disk or state dir or run cpamp upgrade.
    assert.equal(existsSync(stateDir), false);
    assert.equal(existsSync(path.join(v2Home, 'data')), false);
    assert.equal(existsSync(path.join(v2Home, 'cpamp.env')), false);
    assert.equal(readFileSync(cpampLog, 'utf8'), '');
    assert.equal(systemctl.readState()['cpa-manager-plus.service'].active, true);
    assert.deepEqual(
      systemctl
        .readLog()
        .filter(
          (line) =>
            !line.startsWith('show ') &&
            !line.startsWith('is-enabled ') &&
            !line.startsWith('is-active ')
        ),
      []
    );
    assert.deepEqual(snapshotTreeHashes(fromHome), beforeHashes);
    assert.deepEqual(snapshotTreeHashes(customData), beforeDataHashes);
  });

  it('executes full --confirm migration, passes --cpa-dir, writes 0600 manifest & cpamp.env, installs v2, and preserves 1.x byte-for-byte', () => {
    const baseDir = makeTempDir('cpamp-mig-full-');
    const { fromHome, fromDataDir } = createV1Home(baseDir, {
      withCpa: true,
      withRunSh: true,
    });
    const beforeHashes = snapshotTreeHashes(fromHome);

    const v2Home = path.join(baseDir, 'v2-home');
    const { cpampLog } = createV2TargetOrBundle(v2Home, {
      cpampLog: path.join(baseDir, 'cpamp.log'),
    });
    const stateDir = path.join(baseDir, 'upgrade-state');
    const systemdDir = path.join(baseDir, 'systemd');
    mkdirSync(systemdDir, { recursive: true });

    const systemctl = createMockSystemctl(baseDir, {
      'cpa-manager-plus.service': {
        loaded: true,
        active: true,
        substate: 'running',
        enabled: true,
      },
    });

    const res = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
        '--unit-dir',
        systemdDir,
        '--public-origin',
        'https://cpamp.example.com:8443/',
        '--confirm',
      ],
      {
        env: {
          ...process.env,
          CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE: '1',
          CPAMP_SYSTEMCTL_BIN: systemctl.binPath,
        },
        encoding: 'utf8',
      }
    );

    assert.equal(res.status, 0, `stdout:\n${res.stdout}\nstderr:\n${res.stderr}`);
    assert.match(
      res.stdout,
      /Upgrade UI: https:\/\/cpamp\.example\.com:8443\/\.well-known\/cpamp-bootstrap\/ui/
    );
    assert.match(res.stdout, /migrate-from-v1 --state-dir .* --rollback/);
    assert.match(res.stdout, new RegExp(`Target install home: ${v2Home}`));
    assert.match(res.stdout, new RegExp(`Target data directory: ${path.join(v2Home, 'data')}`));
    assert.match(res.stdout, new RegExp(`Environment file: ${path.join(v2Home, 'cpamp.env')}`));
    assert.match(
      res.stdout,
      new RegExp(
        `Managed CPA config/auth \\(after Managed activation\\): ${path.join(v2Home, 'data', 'runtime')}/supervisor/destination/\\{config\\.yaml,auth/\\}`
      )
    );
    assert.match(
      res.stdout,
      new RegExp(
        `Managed CPA plugins/data: ${path.join(v2Home, 'data', 'runtime')}/gateway/\\{plugins/,data/\\}`
      )
    );
    assert.match(res.stdout, new RegExp(`Backup bundle: ${path.join(v2Home, 'data', 'upgrade-backup')}`));
    assert.match(res.stdout, new RegExp(`Migration state: ${stateDir}`));
    assert.match(res.stdout, /journalctl -u cpamp\.service/);
    assert.match(res.stdout, /logging-to-file: false/);
    assert.match(res.stdout, /require sudo to inspect/);
    assert.match(res.stdout, /sudo systemctl status\/restart\/stop\/start cpamp\.service/);
    assert.match(res.stdout, /do not start another launcher via .* start alongside systemd/);
    assert.equal(existsSync(path.join(v2Home, 'OPERATIONS.txt')), false);
    assert.equal(existsSync(path.join(stateDir, 'OPERATIONS.txt')), false);

    // Verify cpamp upgrade sequence & --cpa-dir forwarding (with omitted --source-version).
    const cpampCalls = readFileSync(cpampLog, 'utf8')
      .trim()
      .split('\n')
      .filter(Boolean);
    assert.equal(cpampCalls.length, 3);
    const v2DataDir = path.join(v2Home, 'data');
    const cpaDir = path.join(fromHome, 'cpa');
    const bundleDir = path.join(v2DataDir, 'upgrade-backup');
    for (const call of cpampCalls) {
      assert.doesNotMatch(call, /--source-version/);
    }
    assert.match(
      cpampCalls[0],
      new RegExp(
        `^cpamp upgrade preflight --legacy ${fromDataDir} --target-dir ${v2DataDir} --bundle ${bundleDir} --cpa-dir ${cpaDir} --json$`
      )
    );
    assert.match(
      cpampCalls[1],
      new RegExp(
        `^cpamp upgrade run --legacy ${fromDataDir} --target ${v2DataDir} --bundle ${bundleDir} --cpa-dir ${cpaDir}$`
      )
    );
    assert.match(
      cpampCalls[2],
      new RegExp(
        `^cpamp upgrade reconcile --legacy ${fromDataDir} --target ${v2DataDir} --bundle ${bundleDir} --cpa-dir ${cpaDir} --json$`
      )
    );
    // Verify 1.x files untouched byte-for-byte.
    assert.deepEqual(snapshotTreeHashes(fromHome), beforeHashes);

    // Verify migrated data files survived cpampctl install.
    assert.equal(
      readFileSync(path.join(v2DataDir, 'usage.sqlite'), 'utf8'),
      readFileSync(path.join(fromDataDir, 'usage.sqlite'), 'utf8')
    );
    assert.equal(
      readFileSync(path.join(v2DataDir, 'data.key'), 'utf8'),
      readFileSync(path.join(fromDataDir, 'data.key'), 'utf8')
    );

    // Verify 0600 manifest.
    const manifestPath = path.join(stateDir, 'manifest');
    assert.equal(existsSync(manifestPath), true);
    assert.equal(statSync(manifestPath).mode & 0o777, 0o600);
    const manifestText = readFileSync(manifestPath, 'utf8');
    assert.match(manifestText, /^phase\tdeployed$/m);
    assert.match(manifestText, /^from_service_was_active\ttrue$/m);
    assert.match(manifestText, /^from_service_was_enabled\ttrue$/m);
    assert.match(manifestText, new RegExp(`^from_cpa_dir\\t${cpaDir}$`, 'm'));

    assert.match(manifestText, /^source_version\t$/m);
    // Verify 0600 cpamp.env.
    const envPath = path.join(v2Home, 'cpamp.env');
    assert.equal(existsSync(envPath), true);
    assert.equal(statSync(envPath).mode & 0o777, 0o600);
    const envText = readFileSync(envPath, 'utf8');
    assert.match(
      envText,
      new RegExp(`^CPAMP_UPGRADE_WORKER_SOCKET=${path.join(v2Home, 'run/cpamp-upgrade/worker.sock')}$`, 'm')
    );
    assert.match(envText, new RegExp(`^CPAMP_UPGRADE_SOURCE_ROOT=${fromDataDir}$`, 'm'));
    assert.match(envText, new RegExp(`^CPAMP_UPGRADE_BUNDLE_DIR=${bundleDir}$`, 'm'));
    assert.match(envText, new RegExp(`^CPAMP_UPGRADE_CPA_ROOT=${cpaDir}$`, 'm'));
    assert.match(envText, /^CPAMP_UPGRADE_MANAGER_UID=0$/m);
    assert.match(envText, /^CPAMP_UPGRADE_MANAGER_GID=0$/m);
    assert.match(envText, /^CPAMP_PUBLIC_ORIGIN=https:\/\/cpamp\.example\.com:8443$/m);
    assert.doesNotMatch(envText, /^CPAMP_LEGACY_ROOT=/m);

    // Verify systemd states: 1.x stopped & disabled, v2 enabled & active, lock removed.
    const svcState = systemctl.readState();
    assert.equal(svcState['cpa-manager-plus.service'].active, false);
    assert.equal(svcState['cpa-manager-plus.service'].enabled, false);
    assert.equal(svcState['cpamp.service'].enabled, true);
    assert.equal(svcState['cpamp.service'].active, true);
    assert.equal(existsSync(path.join(systemdDir, 'cpamp.service')), true);
    assert.equal(existsSync(path.join(stateDir, '.lock')), false);
  });

  it('installs from an external unpacked v2 bundle and proceeds on upgrade_reconcile_mismatch', () => {
    const baseDir = makeTempDir('cpamp-mig-bundle-');
    const { fromHome } = createV1Home(baseDir, { withCpa: false });
    const bundleSrc = path.join(baseDir, 'release-bundle');
    const cpampLog = path.join(baseDir, 'cpamp.log');
    createV2TargetOrBundle(bundleSrc, { cpampLog });

    const v2Home = path.join(baseDir, 'fresh-opt-cpamp');
    const stateDir = path.join(baseDir, 'upgrade-state');
    const systemdDir = path.join(baseDir, 'systemd');
    mkdirSync(systemdDir, { recursive: true });
    const systemctl = createMockSystemctl(baseDir, {});

    const res = spawnSync(
      'bash',
      [
        path.join(bundleSrc, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
        '--unit-dir',
        systemdDir,
        '--confirm',
      ],
      {
        env: {
          ...process.env,
          CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE: '1',
          CPAMP_SYSTEMCTL_BIN: systemctl.binPath,
          STUB_RECONCILE_MODE: 'mismatch',
        },
        encoding: 'utf8',
      }
    );

    assert.equal(res.status, 0, `stdout:\n${res.stdout}\nstderr:\n${res.stderr}`);
    assert.match(res.stdout, /upgrade_reconcile_mismatch/);
    assert.equal(existsSync(path.join(v2Home, 'bin/cpamp')), true);
    assert.equal(existsSync(path.join(v2Home, 'cpampctl')), true);
    assert.equal(existsSync(path.join(v2Home, 'data/usage.sqlite')), true);
    assert.equal(systemctl.readState()['cpamp.service'].active, true);

    const envText = readFileSync(path.join(v2Home, 'cpamp.env'), 'utf8');
    assert.doesNotMatch(envText, /^CPAMP_UPGRADE_CPA_ROOT=/m);
  });

  it('restarts stopped 1.x service and exits non-zero when preflight blocks', () => {
    const baseDir = makeTempDir('cpamp-mig-preflight-block-');
    const { fromHome } = createV1Home(baseDir);
    const beforeHashes = snapshotTreeHashes(fromHome);

    const v2Home = path.join(baseDir, 'v2-home');
    const { cpampLog } = createV2TargetOrBundle(v2Home, {
      cpampLog: path.join(baseDir, 'cpamp.log'),
    });
    const stateDir = path.join(baseDir, 'upgrade-state');
    const systemdDir = path.join(baseDir, 'systemd');
    mkdirSync(systemdDir, { recursive: true });

    const systemctl = createMockSystemctl(baseDir, {
      'cpa-manager-plus.service': {
        loaded: true,
        active: true,
        substate: 'running',
        enabled: true,
      },
    });

    const res = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
        '--unit-dir',
        systemdDir,
        '--confirm',
      ],
      {
        env: {
          ...process.env,
          CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE: '1',
          CPAMP_SYSTEMCTL_BIN: systemctl.binPath,
          STUB_PREFLIGHT_MODE: 'block',
        },
        encoding: 'utf8',
      }
    );

    assert.notEqual(res.status, 0);
    assert.match(res.stderr, /Upgrade preflight failed or blocked migration/);
    assert.match(res.stderr, /Restarting previously active 1\.x service/);

    // Verify stop -> preflight -> start order and restored active 1.x unit.
    const systemctlLog = systemctl.readLog();
    assert.equal(systemctlLog.includes('stop cpa-manager-plus.service'), true);
    assert.equal(systemctlLog.includes('start cpa-manager-plus.service'), true);
    assert.ok(
      systemctlLog.indexOf('stop cpa-manager-plus.service') <
        systemctlLog.indexOf('start cpa-manager-plus.service')
    );
    assert.equal(systemctl.readState()['cpa-manager-plus.service'].active, true);
    assert.equal(existsSync(path.join(v2Home, 'data')), false);
    assert.equal(existsSync(path.join(stateDir, 'manifest')), false);
    assert.deepEqual(snapshotTreeHashes(fromHome), beforeHashes);
    assert.match(readFileSync(cpampLog, 'utf8'), /^cpamp upgrade preflight /);
    assert.doesNotMatch(readFileSync(cpampLog, 'utf8'), /upgrade run/);
  });

  it('fails closed on overlapping paths, symlinks, non-root --user, and active lock contention', () => {
    const baseDir = makeTempDir('cpamp-mig-guards-');
    const { fromHome, fromDataDir } = createV1Home(baseDir, { withCpa: true });
    const v2Home = path.join(baseDir, 'v2-home');
    createV2TargetOrBundle(v2Home, { cpampLog: path.join(baseDir, 'cpamp.log') });
    const stateDir = path.join(baseDir, 'upgrade-state');
    const systemdDir = path.join(baseDir, 'systemd');
    mkdirSync(systemdDir, { recursive: true });
    const systemctl = createMockSystemctl(baseDir, {
      'cpa-manager-plus.service': {
        loaded: true,
        active: true,
        substate: 'running',
        enabled: true,
      },
    });
    const env = {
      ...process.env,
      CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE: '1',
      CPAMP_SYSTEMCTL_BIN: systemctl.binPath,
    };

    // 1. Overlapping --home inside --from-home
    const overlap1 = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        path.join(fromHome, 'v2'),
        '--state-dir',
        stateDir,
      ],
      { env, encoding: 'utf8' }
    );
    assert.notEqual(overlap1.status, 0);
    assert.match(overlap1.stderr, /Refusing overlapping/);

    // 2. Overlapping --state-dir inside --home
    const overlap2 = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        v2Home,
        '--state-dir',
        path.join(v2Home, 'state'),
      ],
      { env, encoding: 'utf8' }
    );
    assert.notEqual(overlap2.status, 0);
    assert.match(overlap2.stderr, /Refusing overlapping/);

    // 3. Symlinked --from-cpa-dir
    const symCpa = path.join(baseDir, 'sym-cpa');
    symlinkSync(path.join(fromHome, 'cpa'), symCpa);
    const symlinkRes = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--from-data-dir',
        fromDataDir,
        '--from-cpa-dir',
        symCpa,
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
      ],
      { env, encoding: 'utf8' }
    );
    assert.notEqual(symlinkRes.status, 0);
    assert.match(symlinkRes.stderr, /Refusing symlinked/);

    // 4. Non-root --user rejected
    const badUserRes = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
        '--user',
        'nobody',
      ],
      { env, encoding: 'utf8' }
    );
    assert.notEqual(badUserRes.status, 0);
    assert.match(badUserRes.stderr, /migrate-from-v1 --user nobody is not supported/);

    // 5. Active lock contention fails closed without stopping 1.x service
    const lockDir = path.join(stateDir, '.lock');
    mkdirSync(lockDir, { recursive: true });
    writeFileSync(path.join(lockDir, 'pid'), `${process.pid}\n`);
    const lockRes = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
        '--unit-dir',
        systemdDir,
        '--confirm',
      ],
      { env, encoding: 'utf8' }
    );
    assert.notEqual(lockRes.status, 0);
    assert.match(lockRes.stderr, /another migration is active/);
    assert.equal(systemctl.readState()['cpa-manager-plus.service'].active, true);
  });

  it('supports --rollback cleanly and fails closed on missing or corrupt manifest', () => {
    const baseDir = makeTempDir('cpamp-mig-rollback-');
    const { fromHome } = createV1Home(baseDir);
    const beforeHashes = snapshotTreeHashes(fromHome);
    const v2Home = path.join(baseDir, 'v2-home');
    createV2TargetOrBundle(v2Home, { cpampLog: path.join(baseDir, 'cpamp.log') });
    const stateDir = path.join(baseDir, 'upgrade-state');
    const systemdDir = path.join(baseDir, 'systemd');
    mkdirSync(systemdDir, { recursive: true });
    const systemctl = createMockSystemctl(baseDir, {
      'cpa-manager-plus.service': {
        loaded: true,
        active: true,
        substate: 'running',
        enabled: true,
      },
    });
    const env = {
      ...process.env,
      CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE: '1',
      CPAMP_SYSTEMCTL_BIN: systemctl.binPath,
    };

    // Missing state dir -> fail closed
    const missingRollback = spawnSync(
      'bash',
      [path.join(v2Home, 'cpampctl'), 'migrate-from-v1', '--state-dir', stateDir, '--rollback'],
      { env, encoding: 'utf8' }
    );
    assert.notEqual(missingRollback.status, 0);
    assert.match(missingRollback.stderr, /Rollback refused: state directory does not exist/);

    // Complete forward migration first
    execFileSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
        '--unit-dir',
        systemdDir,
        '--confirm',
      ],
      { env, encoding: 'utf8' }
    );
    assert.equal(systemctl.readState()['cpamp.service'].active, true);
    assert.equal(systemctl.readState()['cpa-manager-plus.service'].active, false);

    // Corrupt manifest check (test in separate state dir)
    const corruptStateDir = path.join(baseDir, 'corrupt-state');
    mkdirSync(corruptStateDir, { recursive: true });
    writeFileSync(path.join(corruptStateDir, 'manifest'), 'not-a-valid-tab-line\n', { mode: 0o600 });
    const corruptRollback = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--state-dir',
        corruptStateDir,
        '--rollback',
      ],
      { env, encoding: 'utf8' }
    );
    assert.notEqual(corruptRollback.status, 0);
    assert.match(corruptRollback.stderr, /Corrupt migration manifest/);

    // Run real --rollback
    const rollbackRes = spawnSync(
      'bash',
      [path.join(v2Home, 'cpampctl'), 'migrate-from-v1', '--state-dir', stateDir, '--rollback'],
      { env, encoding: 'utf8' }
    );
    assert.equal(rollbackRes.status, 0, `stderr:\n${rollbackRes.stderr}`);
    assert.match(rollbackRes.stdout, /Rollback complete:/);
    assert.match(rollbackRes.stdout, /v2 service \(cpamp\.service\): stopped and disabled/);
    assert.match(rollbackRes.stdout, /1\.x service \(cpa-manager-plus\.service\): restored and started/);

    const afterState = systemctl.readState();
    assert.equal(afterState['cpamp.service'].active, false);
    assert.equal(afterState['cpamp.service'].enabled, false);
    assert.equal(afterState['cpa-manager-plus.service'].active, true);
    assert.equal(afterState['cpa-manager-plus.service'].enabled, true);
    assert.match(readFileSync(path.join(stateDir, 'manifest'), 'utf8'), /^phase\trolled-back$/m);
    assert.deepEqual(snapshotTreeHashes(fromHome), beforeHashes);
  });

  it('auto-detects 1.x data dir from systemd unit, preserves existing CPAMP_PUBLIC_ORIGIN, and rejects non-empty target data or conflicting flags', () => {
    const baseDir = makeTempDir('cpamp-mig-unit-detect-');
    const externalV1Data = path.join(baseDir, 'ext-v1-data');
    const { fromHome } = createV1Home(baseDir, {
      fromDataDir: externalV1Data,
      withRunSh: false,
      withCpa: false,
    });
    const v2Home = path.join(baseDir, 'v2-home');
    createV2TargetOrBundle(v2Home, { cpampLog: path.join(baseDir, 'cpamp.log') });
    writeFileSync(
      path.join(v2Home, 'cpamp.env'),
      'CUSTOM_KEEP=yes\nCPAMP_PUBLIC_ORIGIN=https://preserved.example.com\n',
      { mode: 0o600 }
    );
    const stateDir = path.join(baseDir, 'upgrade-state');
    const systemdDir = path.join(baseDir, 'systemd');
    mkdirSync(systemdDir, { recursive: true });
    writeFileSync(
      path.join(systemdDir, 'cpa-manager-plus.service'),
      [
        '[Unit]',
        'Description=1.x CPAMP',
        '[Service]',
        `Environment="USAGE_DATA_DIR=${externalV1Data}"`,
        'ExecStart=/opt/cpa-manager-plus/cpa-manager-plus',
        '',
      ].join('\n')
    );
    const systemctl = createMockSystemctl(baseDir, {});
    const env = {
      ...process.env,
      CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE: '1',
      CPAMP_SYSTEMCTL_BIN: systemctl.binPath,
    };

    // Reject --confirm + --rollback combined
    const conflictRes = spawnSync(
      'bash',
      [path.join(v2Home, 'cpampctl'), 'migrate-from-v1', '--confirm', '--rollback'],
      { env, encoding: 'utf8' }
    );
    assert.notEqual(conflictRes.status, 0);
    assert.match(conflictRes.stderr, /cannot be combined/);

    // Reject --home /
    const rootHomeRes = spawnSync(
      'bash',
      [path.join(v2Home, 'cpampctl'), 'migrate-from-v1', '--from-home', fromHome, '--home', '/'],
      { env, encoding: 'utf8' }
    );
    assert.notEqual(rootHomeRes.status, 0);

    // Successful migration auto-detecting externalV1Data from systemd unit & preserving CPAMP_PUBLIC_ORIGIN
    const okRes = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
        '--unit-dir',
        systemdDir,
        '--confirm',
      ],
      { env, encoding: 'utf8' }
    );
    assert.equal(okRes.status, 0, `stderr:\n${okRes.stderr}`);
    assert.match(okRes.stdout, /https:\/\/preserved\.example\.com\/\.well-known\/cpamp-bootstrap\/ui/);
    const envText = readFileSync(path.join(v2Home, 'cpamp.env'), 'utf8');
    assert.match(envText, /^CUSTOM_KEEP=yes$/m);
    assert.match(envText, /^CPAMP_PUBLIC_ORIGIN=https:\/\/preserved\.example\.com$/m);
    assert.match(envText, new RegExp(`^CPAMP_UPGRADE_SOURCE_ROOT=${externalV1Data}$`, 'm'));

    // Second migration into now-non-empty v2 data directory fails closed
    const stateDir2 = path.join(baseDir, 'upgrade-state-2');
    const nonEmptyRes = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        v2Home,
        '--state-dir',
        stateDir2,
        '--unit-dir',
        systemdDir,
        '--confirm',
      ],
      { env, encoding: 'utf8' }
    );
    assert.notEqual(nonEmptyRes.status, 0);
    assert.match(nonEmptyRes.stderr, /target v2 data directory is not empty/);
  });

  it('falls back to in-process install_service when target_home/cpampctl is absent and pins USAGE_DB_PATH', () => {
    const baseDir = makeTempDir('cpamp-mig-fallback-install-');
    const { fromHome } = createV1Home(baseDir, { withCpa: false });
    const v2Home = path.join(baseDir, 'v2-home');
    createV2TargetOrBundle(v2Home, { cpampLog: path.join(baseDir, 'cpamp.log') });
    rmSync(path.join(v2Home, 'cpampctl'), { force: true });
    rmSync(path.join(v2Home, 'cpamp-native-launcher'), { force: true });

    const stateDir = path.join(baseDir, 'upgrade-state');
    const systemdDir = path.join(baseDir, 'systemd');
    mkdirSync(systemdDir, { recursive: true });
    const systemctl = createMockSystemctl(baseDir, {
      'cpa-manager-plus.service': {
        loaded: true,
        active: true,
        substate: 'running',
        enabled: true,
      },
    });

    const res = spawnSync(
      'bash',
      [
        ctlScript,
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
        '--unit-dir',
        systemdDir,
        '--confirm',
      ],
      {
        env: {
          ...process.env,
          CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE: '1',
          CPAMP_SYSTEMCTL_BIN: systemctl.binPath,
          USAGE_DB_PATH: '/tmp/stale-caller/usage.sqlite',
        },
        encoding: 'utf8',
      }
    );

    assert.equal(res.status, 0, `stdout:\n${res.stdout}\nstderr:\n${res.stderr}`);
    assert.doesNotMatch(res.stderr, /Unknown install option/);
    assert.equal(existsSync(path.join(v2Home, 'cpampctl')), false);
    assert.equal(systemctl.readState()['cpa-manager-plus.service'].active, false);
    assert.equal(systemctl.readState()['cpamp.service'].active, true);

    const unitPath = path.join(systemdDir, 'cpamp.service');
    assert.equal(existsSync(unitPath), true);
    const unitText = readFileSync(unitPath, 'utf8');
    assert.match(
      unitText,
      new RegExp(`^Environment="USAGE_DB_PATH=${path.join(v2Home, 'data/usage.sqlite')}"$`, 'm')
    );
    assert.match(
      unitText,
      new RegExp(`^Environment="CPAMP_RUN_DIR=${path.join(v2Home, 'run')}"$`, 'm')
    );
  });

  it('rejects data or run directories under /home, /root, or /run/user for ProtectHome before stopping 1.x service', () => {
    const baseDir = makeTempDir('cpamp-mig-protect-home-');
    const { fromHome } = createV1Home(baseDir, { withCpa: false });
    const v2Home = path.join(baseDir, 'v2-home');
    createV2TargetOrBundle(v2Home, { cpampLog: path.join(baseDir, 'cpamp.log') });
    const stateDir = path.join(baseDir, 'upgrade-state');
    const systemdDir = path.join(baseDir, 'systemd');
    mkdirSync(systemdDir, { recursive: true });
    const systemctl = createMockSystemctl(baseDir, {
      'cpa-manager-plus.service': {
        loaded: true,
        active: true,
        substate: 'running',
        enabled: true,
      },
    });

    const badDataRes = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
        '--unit-dir',
        systemdDir,
        '--confirm',
      ],
      {
        env: {
          ...process.env,
          CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE: '1',
          CPAMP_SYSTEMCTL_BIN: systemctl.binPath,
          USAGE_DATA_DIR: '/root/cpamp-v2-data',
        },
        encoding: 'utf8',
      }
    );
    assert.notEqual(badDataRes.status, 0);
    assert.match(badDataRes.stderr, /ProtectHome=true/);
    assert.match(badDataRes.stderr, /relocate .* outside \/home, \/root, and \/run\/user/);
    assert.equal(systemctl.readState()['cpa-manager-plus.service'].active, true);
    assert.equal(systemctl.readLog().includes('stop cpa-manager-plus.service'), false);

    const badRunRes = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
        '--unit-dir',
        systemdDir,
        '--confirm',
      ],
      {
        env: {
          ...process.env,
          CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE: '1',
          CPAMP_SYSTEMCTL_BIN: systemctl.binPath,
          CPAMP_RUN_DIR: '/run/user/1000/cpamp-v2-run',
        },
        encoding: 'utf8',
      }
    );
    assert.notEqual(badRunRes.status, 0);
    assert.match(badRunRes.stderr, /ProtectHome=true/);
    assert.equal(systemctl.readState()['cpa-manager-plus.service'].active, true);
    assert.equal(systemctl.readLog().includes('stop cpa-manager-plus.service'), false);

    const noSystemctlDryRes = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
        '--unit-dir',
        systemdDir,
        '--no-systemctl',
      ],
      {
        env: {
          ...process.env,
          USAGE_DATA_DIR: '/root/cpamp-v2-data',
        },
        encoding: 'utf8',
      }
    );
    assert.equal(noSystemctlDryRes.status, 0, `stderr:\n${noSystemctlDryRes.stderr}`);
  });

  it('canonicalizes trailing-slash CPAMP_RUN_DIR for worker socket and pins USAGE_DB_PATH over stale caller env', () => {
    const baseDir = makeTempDir('cpamp-mig-run-dir-pin-');
    const { fromHome } = createV1Home(baseDir, { withCpa: true });
    const v2Home = path.join(baseDir, 'v2-home');
    createV2TargetOrBundle(v2Home, { cpampLog: path.join(baseDir, 'cpamp.log') });
    const customRunDir = path.join(baseDir, 'custom-v2-run');
    const stateDir = path.join(baseDir, 'upgrade-state');
    const systemdDir = path.join(baseDir, 'systemd');
    mkdirSync(systemdDir, { recursive: true });
    const systemctl = createMockSystemctl(baseDir, {});

    // Symlinked CPAMP_RUN_DIR and overlapping CPAMP_RUN_DIR inside 1.x home must fail closed.
    const symRunDir = path.join(baseDir, 'sym-run');
    mkdirSync(customRunDir, { recursive: true });
    symlinkSync(customRunDir, symRunDir);
    const symRunRes = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
      ],
      {
        env: { ...process.env, CPAMP_RUN_DIR: symRunDir },
        encoding: 'utf8',
      }
    );
    assert.notEqual(symRunRes.status, 0);
    assert.match(symRunRes.stderr, /Refusing symlinked/);

    const overlapRunRes = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
      ],
      {
        env: { ...process.env, CPAMP_RUN_DIR: path.join(fromHome, 'run') },
        encoding: 'utf8',
      }
    );
    assert.notEqual(overlapRunRes.status, 0);
    assert.match(overlapRunRes.stderr, /Refusing overlapping/);

    const res = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
        '--unit-dir',
        systemdDir,
        '--confirm',
      ],
      {
        env: {
          ...process.env,
          CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE: '1',
          CPAMP_SYSTEMCTL_BIN: systemctl.binPath,
          CPAMP_RUN_DIR: `${customRunDir}/`,
          USAGE_DB_PATH: '/tmp/stale-caller/usage.sqlite',
        },
        encoding: 'utf8',
      }
    );
    assert.equal(res.status, 0, `stdout:\n${res.stdout}\nstderr:\n${res.stderr}`);

    const envText = readFileSync(path.join(v2Home, 'cpamp.env'), 'utf8');
    const socketMatch = envText.match(/^CPAMP_UPGRADE_WORKER_SOCKET=(.+)$/m);
    assert.ok(socketMatch, `missing CPAMP_UPGRADE_WORKER_SOCKET in:\n${envText}`);
    assert.equal(socketMatch[1], `${customRunDir}/cpamp-upgrade/worker.sock`);
    assert.equal(socketMatch[1].includes('//'), false);

    const unitText = readFileSync(path.join(systemdDir, 'cpamp.service'), 'utf8');
    assert.match(unitText, new RegExp(`^Environment="CPAMP_RUN_DIR=${customRunDir}"$`, 'm'));
    assert.match(
      unitText,
      new RegExp(`^Environment="USAGE_DB_PATH=${path.join(v2Home, 'data/usage.sqlite')}"$`, 'm')
    );
  });

  it('runs dry-run without 1.x cpa/ dir cleanly on /bin/bash and fails closed on unreadable target data dir', () => {
    const baseDir = makeTempDir('cpamp-mig-bash32-empty-cpa-');
    const { fromHome } = createV1Home(baseDir, { withCpa: false });
    const v2Home = path.join(baseDir, 'v2-home');
    createV2TargetOrBundle(v2Home, { cpampLog: path.join(baseDir, 'cpamp.log') });
    const stateDir = path.join(baseDir, 'upgrade-state');
    const systemdDir = path.join(baseDir, 'systemd');
    mkdirSync(systemdDir, { recursive: true });
    const shellBin = existsSync('/bin/bash') ? '/bin/bash' : 'bash';

    const dryRes = spawnSync(
      shellBin,
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
        '--unit-dir',
        systemdDir,
      ],
      { env: process.env, encoding: 'utf8' }
    );
    assert.equal(dryRes.status, 0, `stderr:\n${dryRes.stderr}`);
    assert.match(dryRes.stdout, /Dry-run migration plan/);
    assert.match(dryRes.stdout, /1\.x CPA dir:\s+none/);

    if (typeof process.getuid === 'function' && process.getuid() !== 0) {
      const unreadableDataDir = path.join(v2Home, 'data');
      mkdirSync(unreadableDataDir, { recursive: true });
      chmodSync(unreadableDataDir, 0o000);
      try {
        const unreadableRes = spawnSync(
          shellBin,
          [
            path.join(v2Home, 'cpampctl'),
            'migrate-from-v1',
            '--from-home',
            fromHome,
            '--home',
            v2Home,
            '--state-dir',
            stateDir,
            '--unit-dir',
            systemdDir,
            '--no-systemctl',
            '--confirm',
          ],
          {
            env: {
              ...process.env,
              CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE: '1',
            },
            encoding: 'utf8',
          }
        );
        assert.notEqual(unreadableRes.status, 0);
        assert.match(unreadableRes.stderr, /target v2 data directory is not empty/);
      } finally {
        chmodSync(unreadableDataDir, 0o700);
      }
    }
  });

  it('passes --scratch-dir to preflight/run/reconcile and prints human-readable blocked summary with unexpectedTables', () => {
    const work = makeTempDir('cpamp-migrate-scratch-');
    const fromHome = path.join(work, 'legacy');
    const v2Home = path.join(work, 'v2');
    const stateDir = path.join(work, 'state');
    const scratchDir = path.join(work, 'scratch-staging');
    const systemdDir = path.join(work, 'systemd');
    const binDir = path.join(work, 'bin');
    const cpampLog = path.join(work, 'cpamp.log');
    const fromDataDir = path.join(fromHome, 'data');
    mkdirSync(fromDataDir, { recursive: true });
    mkdirSync(path.join(v2Home, 'bin'), { recursive: true });
    mkdirSync(systemdDir, { recursive: true });
    mkdirSync(binDir, { recursive: true });

    writeFileSync(path.join(fromDataDir, 'usage.sqlite'), 'sqlite-source', { mode: 0o600 });
    writeFileSync(path.join(fromDataDir, 'data.key'), '0123456789abcdef0123456789abcdef', { mode: 0o600 });
    writeFileSync(path.join(fromHome, '.env'), 'CPAMP_DATA_DIR=' + fromDataDir + '\n');
    writeFileSync(path.join(v2Home, 'cpampctl'), readFileSync(ctlScript, 'utf8'), { mode: 0o755 });
    writeFileSync(
      path.join(v2Home, 'bin', 'cpamp'),
      `#!/usr/bin/env bash
set -euo pipefail
echo "cpamp $*" >> "${cpampLog}"
if [[ "$1" == "upgrade" && "$2" == "preflight" ]]; then
  if [[ "\${FAKE_BLOCK_UNEXPECTED:-0}" == "1" ]]; then
    echo '{"ready":false,"blocked":["upgrade_source_version_unsupported"],"unexpectedTables":["custom_fork_tbl","ext_audit"],"checks":[{"name":"source_version","status":"blocked","code":"upgrade_source_version_unsupported","detail":"source carries unproven schema or format markers outside v1.14.x: unexpectedTable=custom_fork_tbl, unexpectedTable=ext_audit"}]}'
    exit 1
  fi
  echo '{"ready":true,"blocked":[],"checks":[]}'
  exit 0
fi
if [[ "$1" == "upgrade" && "$2" == "run" ]]; then
  exit 0
fi
if [[ "$1" == "upgrade" && "$2" == "reconcile" ]]; then
  echo '{"preflight":{"ready":true},"report":{"recorded":true,"stage":"reconcile","unacknowledgedDays":[]}}'
  exit 0
fi
exit 0
`,
      { mode: 0o755 }
    );

    // 1. Blocked preflight prints human-readable summary including unexpectedTables and passes --scratch-dir.
    const blockedRes = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
        '--scratch-dir',
        scratchDir,
        '--unit-dir',
        systemdDir,
        '--no-systemctl',
        '--confirm',
      ],
      {
        env: {
          ...process.env,
          CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE: '1',
          FAKE_BLOCK_UNEXPECTED: '1',
        },
        encoding: 'utf8',
      }
    );
    assert.notEqual(blockedRes.status, 0);
    assert.match(blockedRes.stderr, /Preflight blocked codes:.*upgrade_source_version_unsupported/);
    assert.match(blockedRes.stderr, /Unexpected tables \(outside verified v1\.14\.x\):.*custom_fork_tbl.*ext_audit/);

    const calls = readFileSync(cpampLog, 'utf8').trim().split('\n').filter(Boolean);
    assert.equal(calls.length, 1);
    assert.match(calls[0], new RegExp(`--scratch-dir ${scratchDir}`));

    // 2. Overlapping --scratch-dir inside source fails closed before invoking cpamp.
    const overlapRes = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
        '--scratch-dir',
        path.join(fromDataDir, 'nested-scratch'),
        '--unit-dir',
        systemdDir,
        '--no-systemctl',
        '--confirm',
      ],
      {
        env: {
          ...process.env,
          CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE: '1',
        },
        encoding: 'utf8',
      }
    );
    assert.notEqual(overlapRes.status, 0);
    assert.match(overlapRes.stderr, /Refusing overlapping --scratch-dir/);
    // 2b. Overlapping --scratch-dir with --state-dir, --from-cpa-dir, or existing non-directory fails before stopping 1.x service.
    const fromCpaDir = path.join(work, 'external-cpa');
    mkdirSync(fromCpaDir, { recursive: true });
    writeFileSync(path.join(fromCpaDir, 'config.yaml'), 'config-version: 8\nport: 8317\n', { mode: 0o600 });
    const notADirScratch = path.join(work, 'scratch-is-a-file');
    writeFileSync(notADirScratch, 'not-a-dir', { mode: 0o600 });
    const stopLog = path.join(work, 'systemctl-stop.log');
    const fakeSystemctl = path.join(binDir, 'systemctl');
    writeFileSync(
      fakeSystemctl,
      `#!/usr/bin/env bash
set -euo pipefail
echo "systemctl $*" >> "${stopLog}"
if [[ "$1" == "is-active" ]]; then echo "active"; exit 0; fi
if [[ "$1" == "is-enabled" ]]; then echo "enabled"; exit 0; fi
exit 0
`,
      { mode: 0o755 }
    );
    for (const [label, badScratch, pattern] of [
      ['state-dir overlap', path.join(stateDir, 'nested'), /Refusing overlapping --scratch-dir/],
      ['from-cpa-dir overlap', path.join(fromCpaDir, 'nested'), /Refusing overlapping --scratch-dir/],
      ['non-directory file', notADirScratch, /--scratch-dir must be a directory/],
    ]) {
      const badRes = spawnSync(
        'bash',
        [
          path.join(v2Home, 'cpampctl'),
          'migrate-from-v1',
          '--from-home',
          fromHome,
          '--from-cpa-dir',
          fromCpaDir,
          '--home',
          v2Home,
          '--state-dir',
          stateDir,
          '--scratch-dir',
          badScratch,
          '--unit-dir',
          systemdDir,
          '--confirm',
        ],
        {
          env: {
            ...process.env,
            PATH: `${binDir}:${process.env.PATH}`,
            CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE: '1',
          },
          encoding: 'utf8',
        }
      );
      assert.notEqual(badRes.status, 0, `${label} should fail`);
      assert.match(badRes.stderr, pattern, `${label} stderr mismatch: ${badRes.stderr}`);
      assert.equal(existsSync(stopLog) && readFileSync(stopLog, 'utf8').includes('stop'), false, `${label} must fail before stopping 1.x service`);
    }

    // 3. Dry-run prints --scratch-dir for preflight, run, and reconcile.
    const dryRes = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
        '--scratch-dir',
        scratchDir,
        '--unit-dir',
        systemdDir,
        '--no-systemctl',
      ],
      {
        env: {
          ...process.env,
          CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE: '1',
        },
        encoding: 'utf8',
      }
    );
    assert.equal(dryRes.status, 0, dryRes.stderr);
    assert.match(dryRes.stdout, new RegExp(`upgrade preflight .*--bundle .*--scratch-dir ${scratchDir}`));
    assert.match(dryRes.stdout, new RegExp(`upgrade run .*--scratch-dir ${scratchDir}`));
    assert.match(dryRes.stdout, new RegExp(`upgrade reconcile .*--scratch-dir ${scratchDir}`));
    rmSync(work, { recursive: true, force: true });
  });

  it('fails closed before stopping 1.x service when destination v2 unit is 0-byte masked or static (H13)', () => {
    const work = makeTempDir('cpamp-migrate-h13-');
    const fromHome = path.join(work, 'legacy');
    const fromDataDir = path.join(fromHome, 'data');
    const v2Home = path.join(work, 'v2');
    const stateDir = path.join(work, 'state');
    const systemdDir = path.join(work, 'systemd');
    mkdirSync(fromDataDir, { recursive: true });
    mkdirSync(path.join(v2Home, 'bin'), { recursive: true });
    mkdirSync(systemdDir, { recursive: true });
    writeFileSync(path.join(fromDataDir, 'usage.sqlite'), 'sqlite-source', { mode: 0o600 });
    writeFileSync(path.join(fromDataDir, 'data.key'), '0123456789abcdef0123456789abcdef', { mode: 0o600 });
    writeFileSync(path.join(fromHome, '.env'), `CPAMP_DATA_DIR=${fromDataDir}\n`);
    writeFileSync(path.join(v2Home, 'cpampctl'), readFileSync(ctlScript, 'utf8'), { mode: 0o755 });
    writeFileSync(path.join(v2Home, 'bin', 'cpamp'), '#!/usr/bin/env bash\nexit 0\n', { mode: 0o755 });
    const v2UnitPath = path.join(systemdDir, 'cpamp.service');
    const systemctlLog = path.join(work, 'systemctl.log');
    const mockSystemctl = path.join(work, 'mock-systemctl');
    writeFileSync(
      mockSystemctl,
      [
        '#!/usr/bin/env bash',
        `printf '%s\\n' "$*" >> "${systemctlLog}"`,
        `unit_file="${v2UnitPath}"`,
        'case "${1:-}" in',
        '  show)',
        '    if [ "${2:-}" = "-p" ] && [ "${3:-}" = "FragmentPath" ]; then',
        '      printf "\\n"; exit 0',
        '    fi',
        '    if [ "${*: -1}" = "cpamp-v1.service" ]; then',
        '      printf "loaded\\nactive\\nrunning\\n"; exit 0',
        '    fi',
        '    printf "loaded\\ninactive\\ndead\\n"; exit 0',
        '    ;;',
        '  is-active)',
        '    if [ "${*: -1}" = "cpamp-v1.service" ]; then exit 0; fi',
        '    exit 3',
        '    ;;',
        '  is-enabled)',
        '    if [ "${*: -1}" = "cpamp.service" ]; then',
        '      if [ -f "${unit_file}" ] && [ ! -s "${unit_file}" ]; then',
        '        printf "masked\\n"; exit 1',
        '      fi',
        '      if [ -f "${unit_file}" ] && ! grep -q "^\\[Install\\]" "${unit_file}" 2>/dev/null; then',
        '        printf "static\\n"; exit 0',
        '      fi',
        '      printf "disabled\\n"; exit 1',
        '    fi',
        '    printf "enabled\\n"; exit 0',
        '    ;;',
        '  *) exit 0 ;;',
        'esac',
        '',
      ].join('\n'),
      { mode: 0o755 }
    );
    chmodSync(mockSystemctl, 0o755);

    const baseArgs = [
      path.join(v2Home, 'cpampctl'),
      'migrate-from-v1',
      '--from-home',
      fromHome,
      '--from-service',
      'cpamp-v1.service',
      '--home',
      v2Home,
      '--state-dir',
      stateDir,
      '--unit-dir',
      systemdDir,
      '--confirm',
    ];
    const env = {
      ...process.env,
      CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE: '1',
      CPAMP_SYSTEMCTL_BIN: mockSystemctl,
    };

    // Case 1: 0-byte masked v2 destination unit fails closed BEFORE stopping 1.x service
    writeFileSync(v2UnitPath, '');
    writeFileSync(systemctlLog, '');
    const maskedRes = spawnSync('bash', baseArgs, { env, encoding: 'utf8' });
    assert.notEqual(maskedRes.status, 0);
    assert.match(maskedRes.stderr, /Refusing migrate-from-v1: target v2 unit cpamp\.service is masked/);
    assert.doesNotMatch(readFileSync(systemctlLog, 'utf8'), /^stop /m);

    // Case 2: static v2 destination unit (no [Install]) fails closed BEFORE stopping 1.x service
    writeFileSync(v2UnitPath, '[Unit]\nDescription=Static v2\n\n[Service]\nExecStart=/bin/true\n');
    writeFileSync(systemctlLog, '');
    const staticRes = spawnSync('bash', baseArgs, { env, encoding: 'utf8' });
    assert.notEqual(staticRes.status, 0);
    assert.match(staticRes.stderr, /Refusing migrate-from-v1: target v2 unit cpamp\.service has protected enablement state \(static\)/);
    assert.doesNotMatch(readFileSync(systemctlLog, 'utf8'), /^stop /m);

    rmSync(work, { recursive: true, force: true });
  });

  it('normalizes trailing-slash --unit-dir and refuses absent-on-disk LoadState=loaded masked destination or symlinked unit-dir before stopping 1.x service', () => {
    const work = makeTempDir('cpamp-migrate-h3-');
    const fromHome = path.join(work, 'legacy');
    const fromDataDir = path.join(fromHome, 'data');
    const v2Home = path.join(work, 'v2');
    const stateDir = path.join(work, 'state');
    const systemdDir = path.join(work, 'systemd');
    const symlinkSystemdDir = path.join(work, 'systemd-link');
    mkdirSync(fromDataDir, { recursive: true });
    mkdirSync(path.join(v2Home, 'bin'), { recursive: true });
    mkdirSync(systemdDir, { recursive: true });
    symlinkSync(systemdDir, symlinkSystemdDir);
    writeFileSync(path.join(fromDataDir, 'usage.sqlite'), 'sqlite-source', { mode: 0o600 });
    writeFileSync(path.join(fromDataDir, 'data.key'), '0123456789abcdef0123456789abcdef', { mode: 0o600 });
    writeFileSync(path.join(fromHome, '.env'), `CPAMP_DATA_DIR=${fromDataDir}\n`);
    writeFileSync(path.join(v2Home, 'cpampctl'), readFileSync(ctlScript, 'utf8'), { mode: 0o755 });
    writeFileSync(path.join(v2Home, 'bin', 'cpamp'), '#!/usr/bin/env bash\nexit 0\n', { mode: 0o755 });
    const systemctlLog = path.join(work, 'systemctl.log');
    const mockSystemctl = path.join(work, 'mock-systemctl');
    writeFileSync(
      mockSystemctl,
      [
        '#!/usr/bin/env bash',
        `printf '%s\\n' "$*" >> "${systemctlLog}"`,
        'case "${1:-}" in',
        '  show)',
        '    if [ "${2:-}" = "-p" ] && [ "${3:-}" = "FragmentPath" ]; then',
        '      printf "\\n"; exit 0',
        '    fi',
        '    if [ "${*: -1}" = "cpamp-v1.service" ]; then',
        '      printf "loaded\\nactive\\nrunning\\n"; exit 0',
        '    fi',
        '    printf "loaded\\ninactive\\ndead\\n"; exit 0',
        '    ;;',
        '  is-active)',
        '    if [ "${*: -1}" = "cpamp-v1.service" ]; then exit 0; fi',
        '    exit 3',
        '    ;;',
        '  is-enabled)',
        '    if [ "${*: -1}" = "cpamp.service" ]; then',
        '      printf "masked\\n"; exit 1',
        '    fi',
        '    printf "enabled\\n"; exit 0',
        '    ;;',
        '  *) exit 0 ;;',
        'esac',
        '',
      ].join('\n'),
      { mode: 0o755 }
    );
    chmodSync(mockSystemctl, 0o755);

    const env = {
      ...process.env,
      CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE: '1',
      CPAMP_SYSTEMCTL_BIN: mockSystemctl,
    };

    // Case 1: trailing-slash --unit-dir with destination unit absent on disk but LoadState=loaded + is-enabled=masked
    assert.equal(existsSync(path.join(systemdDir, 'cpamp.service')), false);
    writeFileSync(systemctlLog, '');
    const maskedRes = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--from-service',
        'cpamp-v1.service',
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
        '--unit-dir',
        `${systemdDir}/`,
        '--confirm',
      ],
      { env, encoding: 'utf8' }
    );
    assert.notEqual(maskedRes.status, 0);
    assert.match(maskedRes.stderr, /Refusing migrate-from-v1: target v2 unit cpamp\.service has protected enablement state \(masked\)/);
    assert.doesNotMatch(readFileSync(systemctlLog, 'utf8'), /^stop /m);

    // Case 2: trailing-slash symlinked --unit-dir refused before stopping 1.x service
    writeFileSync(systemctlLog, '');
    const symlinkRes = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--from-service',
        'cpamp-v1.service',
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
        '--unit-dir',
        `${symlinkSystemdDir}/`,
        '--confirm',
      ],
      { env, encoding: 'utf8' }
    );
    assert.notEqual(symlinkRes.status, 0);
    assert.match(symlinkRes.stderr, /Refusing symlinked unit directory/);
    assert.doesNotMatch(readFileSync(systemctlLog, 'utf8'), /^stop /m);

    rmSync(work, { recursive: true, force: true });
  });

  it('enforces config-version: 8 and --from-cpa-version / --cpa-version validation rules', () => {
    const baseDir = makeTempDir('cpamp-mig-cpa-ver-');
    const v2Home = path.join(baseDir, 'v2-home');
    createV2TargetOrBundle(v2Home, { cpampLog: path.join(baseDir, 'cpamp.log') });
    const systemdDir = path.join(baseDir, 'systemd');
    mkdirSync(systemdDir, { recursive: true });
    const systemctl = createMockSystemctl(baseDir, {
      'cpa-manager-plus.service': {
        loaded: true,
        active: true,
        substate: 'running',
        enabled: true,
      },
    });
    const baseEnv = {
      ...process.env,
      CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE: '1',
      CPAMP_SYSTEMCTL_BIN: systemctl.binPath,
    };

    // 1. v7-layout config.yaml without --from-cpa-version is blocked on both dry-run and --confirm.
    const v7Case = createV1Home(path.join(baseDir, 'v7'), {
      withCpa: true,
      cpaConfigYaml: 'port: 8317\nauth-dir: ./auths\n',
    });
    const v7State = path.join(baseDir, 'state-v7');
    const v7Dry = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        v7Case.fromHome,
        '--home',
        v2Home,
        '--state-dir',
        v7State,
        '--unit-dir',
        systemdDir,
      ],
      { env: baseEnv, encoding: 'utf8' }
    );
    assert.notEqual(v7Dry.status, 0);
    assert.match(v7Dry.stderr, /config-version: 8/);
    assert.match(v7Dry.stderr, /--from-cpa-version/);

    const v7Confirm = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        v7Case.fromHome,
        '--home',
        v2Home,
        '--state-dir',
        v7State,
        '--unit-dir',
        systemdDir,
        '--confirm',
      ],
      { env: baseEnv, encoding: 'utf8' }
    );
    assert.notEqual(v7Confirm.status, 0);
    assert.match(v7Confirm.stderr, /--from-cpa-version/);
    assert.equal(systemctl.readState()['cpa-manager-plus.service'].active, true);

    // 2. Reject invalid CPA versions and non-v8 config-version even when --from-cpa-version is set.
    for (const badVer of ['7.2.0', '8.0.0-alpha.1', '9.0.0', 'latest']) {
      const badVerRes = spawnSync(
        'bash',
        [
          path.join(v2Home, 'cpampctl'),
          'migrate-from-v1',
          '--from-home',
          v7Case.fromHome,
          '--from-cpa-version',
          badVer,
          '--home',
          v2Home,
          '--state-dir',
          v7State,
          '--unit-dir',
          systemdDir,
        ],
        { env: baseEnv, encoding: 'utf8' }
      );
      assert.notEqual(badVerRes.status, 0, `expected rejection for version ${badVer}`);
    }

    for (const [label, yamlText] of [
      ['int-7', 'config-version: 7\nport: 8317\n'],
      ['quoted-8', 'config-version: "8"\nport: 8317\n'],
      ['float-8', 'config-version: 8.0\nport: 8317\n'],
    ]) {
      const badCfg = createV1Home(path.join(baseDir, `bad-${label}`), {
        withCpa: true,
        cpaConfigYaml: yamlText,
      });
      const badCfgRes = spawnSync(
        'bash',
        [
          path.join(v2Home, 'cpampctl'),
          'migrate-from-v1',
          '--from-home',
          badCfg.fromHome,
          '--from-cpa-version',
          '8.0.63',
          '--home',
          v2Home,
          '--state-dir',
          path.join(baseDir, `state-${label}`),
          '--unit-dir',
          systemdDir,
        ],
        { env: baseEnv, encoding: 'utf8' }
      );
      assert.notEqual(badCfgRes.status, 0, `expected rejection for ${label}`);
      assert.match(badCfgRes.stderr, /unsupported config-version/);
    }
    for (const [label, yamlText, expectedRe] of [
      ['no-space-after-colon', 'config-version:8\nport: 8317\n', /--from-cpa-version/],
      ['hash-without-space', 'config-version: 8#comment\nport: 8317\n', /unsupported config-version.*8#comment/],
      ['duplicate-key', 'config-version: 8\nport: 8317\nconfig-version: 8\n', /unsupported config-version.*duplicate config-version/],
      ['second-yaml-doc', 'port: 8317\n---\nconfig-version: 8\n', /--from-cpa-version/],
    ]) {
      const edgeCfg = createV1Home(path.join(baseDir, `edge-${label}`), {
        withCpa: true,
        cpaConfigYaml: yamlText,
      });
      const edgeRes = spawnSync(
        'bash',
        [
          path.join(v2Home, 'cpampctl'),
          'migrate-from-v1',
          '--from-home',
          edgeCfg.fromHome,
          '--home',
          v2Home,
          '--state-dir',
          path.join(baseDir, `state-edge-${label}`),
          '--unit-dir',
          systemdDir,
        ],
        { env: baseEnv, encoding: 'utf8' }
      );
      assert.notEqual(edgeRes.status, 0, `expected rejection for ${label}`);
      assert.match(edgeRes.stderr, expectedRe, `unexpected stderr for ${label}: ${edgeRes.stderr}`);
    }

    // 3. Reject --from-cpa-version when no CPA dir is present.
    const noCpaCase = createV1Home(path.join(baseDir, 'no-cpa'), { withCpa: false });
    const noCpaRes = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        noCpaCase.fromHome,
        '--from-cpa-version',
        '8.0.63',
        '--home',
        v2Home,
        '--state-dir',
        path.join(baseDir, 'state-no-cpa'),
        '--unit-dir',
        systemdDir,
      ],
      { env: baseEnv, encoding: 'utf8' }
    );
    assert.notEqual(noCpaRes.status, 0);
    assert.match(noCpaRes.stderr, /--from-cpa-version requires a 1\.x CPA directory/);

    // 4. UTF-8 BOM + CRLF + trailing comment parses as explicit v8.
    const bomCase = createV1Home(path.join(baseDir, 'bom'), {
      withCpa: true,
      cpaConfigYaml: '\uFEFFconfig-version: 8 # current\r\nport: 8317\r\n',
    });
    const bomDry = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        bomCase.fromHome,
        '--home',
        v2Home,
        '--state-dir',
        path.join(baseDir, 'state-bom'),
        '--unit-dir',
        systemdDir,
      ],
      { env: baseEnv, encoding: 'utf8' }
    );
    assert.equal(bomDry.status, 0, `BOM dry-run stderr: ${bomDry.stderr}`);

    // 5. Passing --from-cpa-version 8.0.63 and alias --cpa-version v8.0.63 persists CPAMP_UPGRADE_CPA_VERSION.
    for (const [label, flagName, verVal] of [
      ['canonical-flag', '--from-cpa-version', '8.0.63'],
      ['alias-flag', '--cpa-version', 'v8.0.63'],
    ]) {
      const okTarget = path.join(baseDir, `v2-${label}`);
      createV2TargetOrBundle(okTarget, { cpampLog: path.join(baseDir, `cpamp-${label}.log`) });
      const okState = path.join(baseDir, `state-${label}`);
      const okUnitDir = path.join(baseDir, `systemd-${label}`);
      mkdirSync(okUnitDir, { recursive: true });
      const okCtl = createMockSystemctl(path.join(baseDir, `ctl-${label}`), {
        'cpa-manager-plus.service': {
          loaded: true,
          active: true,
          substate: 'running',
          enabled: true,
        },
      });
      const okRes = spawnSync(
        'bash',
        [
          path.join(okTarget, 'cpampctl'),
          'migrate-from-v1',
          '--from-home',
          v7Case.fromHome,
          flagName,
          verVal,
          '--home',
          okTarget,
          '--state-dir',
          okState,
          '--unit-dir',
          okUnitDir,
          '--confirm',
        ],
        {
          env: {
            ...baseEnv,
            CPAMP_SYSTEMCTL_BIN: okCtl.binPath,
          },
          encoding: 'utf8',
        }
      );
      assert.equal(okRes.status, 0, `${label} stderr: ${okRes.stderr}`);
      const envText = readFileSync(path.join(okTarget, 'cpamp.env'), 'utf8');
      assert.match(envText, new RegExp(`^CPAMP_UPGRADE_CPA_VERSION=${verVal.replace(/\./g, '\\.')}$`, 'm'));
      const manifestText = readFileSync(path.join(okState, 'manifest'), 'utf8');
      assert.match(manifestText, new RegExp(`^from_cpa_version\\t${verVal.replace(/\./g, '\\.')}$`, 'm'));
    }

    if (process.platform === 'darwin') {
      for (const [flagName, flagVal] of [
        ['--from-cpa-version', '8.0.63'],
        ['--cpa-version', 'v8.0.63'],
        ['--from-cpa-service', 'cli-proxy-api.service'],
        ['--http-addr', '127.0.0.1:19317'],
      ]) {
        const macRes = spawnSync(
          'bash',
          [
            path.join(v2Home, 'cpampctl'),
            'migrate-from-v1',
            '--from-home',
            noCpaCase.fromHome,
            '--home',
            v2Home,
            flagName,
            flagVal,
            '--dry-run',
          ],
          { env: { PATH: process.env.PATH || '', HOME: process.env.HOME || '' }, encoding: 'utf8' }
        );
        assert.notEqual(macRes.status, 0);
        assert.match(macRes.stderr, /is not supported by macOS migrate-from-v1/);
        assert.doesNotMatch(macRes.stderr, /Unknown macOS migrate-from-v1 option/);
      }
    }
  });

  it('persists --http-addr and prints listen address, Nginx snippet, access show, and Accept header hints', () => {
    const baseDir = makeTempDir('cpamp-mig-http-addr-');
    const { fromHome } = createV1Home(baseDir, { withCpa: false });
    const envClean = { ...process.env, CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE: '1' };
    delete envClean.HTTP_ADDR;
    delete envClean.CPAMP_INGRESS_ADDR;

    // 1. Invalid --http-addr fails closed.
    const badHome = path.join(baseDir, 'v2-bad');
    createV2TargetOrBundle(badHome, { cpampLog: path.join(baseDir, 'cpamp-bad.log') });
    for (const badAddr of ['bad-addr', '127.0.0.1:0']) {
      const badRes = spawnSync(
        'bash',
        [
          path.join(badHome, 'cpampctl'),
          'migrate-from-v1',
          '--from-home',
          fromHome,
          '--home',
          badHome,
          '--state-dir',
          path.join(baseDir, 'state-bad'),
          '--http-addr',
          badAddr,
        ],
        { env: envClean, encoding: 'utf8' }
      );
      assert.notEqual(badRes.status, 0, `expected rejection for ${badAddr}`);
    }

    // 2. Wildcard default kept even when --public-origin is set; summary maps upstream to 127.0.0.1:18317.
    const wildHome = path.join(baseDir, 'v2-wild');
    createV2TargetOrBundle(wildHome, { cpampLog: path.join(baseDir, 'cpamp-wild.log') });
    const wildUnitDir = path.join(baseDir, 'systemd-wild');
    mkdirSync(wildUnitDir, { recursive: true });
    const wildCtl = createMockSystemctl(path.join(baseDir, 'ctl-wild'), {});
    const wildRes = spawnSync(
      'bash',
      [
        path.join(wildHome, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        wildHome,
        '--state-dir',
        path.join(baseDir, 'state-wild'),
        '--unit-dir',
        wildUnitDir,
        '--public-origin',
        'https://proxy.example.com:8443/',
        '--confirm',
      ],
      { env: { ...envClean, CPAMP_SYSTEMCTL_BIN: wildCtl.binPath }, encoding: 'utf8' }
    );
    assert.equal(wildRes.status, 0, `wild stderr: ${wildRes.stderr}`);
    assert.match(wildRes.stdout, /Listen address: 0\.0\.0\.0:18317/);
    assert.match(wildRes.stdout, /--http-addr 127\.0\.0\.1:18317/);
    assert.match(wildRes.stdout, /access show/);
    assert.match(wildRes.stdout, /Accept: text\/html/);
    assert.match(wildRes.stdout, /server_name proxy\.example\.com;/);
    assert.match(wildRes.stdout, /merge_slashes off;/);
    assert.match(wildRes.stdout, /proxy_pass http:\/\/127\.0\.0\.1:18317;/);
    assert.doesNotMatch(readFileSync(path.join(wildHome, 'cpamp.env'), 'utf8'), /^HTTP_ADDR=/m);
    assert.match(
      readFileSync(path.join(wildUnitDir, 'cpamp.service'), 'utf8'),
      /^Environment="HTTP_ADDR=0\.0\.0\.0:18317"$/m
    );

    // 3. Explicit --http-addr persists to both cpamp.env and cpamp.service and manifest.
    const customHome = path.join(baseDir, 'v2-custom');
    createV2TargetOrBundle(customHome, { cpampLog: path.join(baseDir, 'cpamp-custom.log') });
    const customUnitDir = path.join(baseDir, 'systemd-custom');
    const customStateDir = path.join(baseDir, 'state-custom');
    mkdirSync(customUnitDir, { recursive: true });
    const customCtl = createMockSystemctl(path.join(baseDir, 'ctl-custom'), {});
    const customRes = spawnSync(
      'bash',
      [
        path.join(customHome, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        customHome,
        '--state-dir',
        customStateDir,
        '--unit-dir',
        customUnitDir,
        '--public-origin',
        'https://proxy.example.com/',
        '--http-addr',
        '10.0.0.5:19317',
        '--confirm',
      ],
      { env: { ...envClean, CPAMP_SYSTEMCTL_BIN: customCtl.binPath }, encoding: 'utf8' }
    );
    assert.equal(customRes.status, 0, `custom stderr: ${customRes.stderr}`);
    assert.match(customRes.stdout, /Listen address: 10\.0\.0\.5:19317/);
    assert.doesNotMatch(customRes.stdout, /can bind loopback via --http-addr/);
    assert.match(customRes.stdout, /proxy_pass http:\/\/10\.0\.0\.5:19317;/);
    assert.match(
      readFileSync(path.join(customHome, 'cpamp.env'), 'utf8'),
      /^HTTP_ADDR=10\.0\.0\.5:19317$/m
    );
    assert.match(
      readFileSync(path.join(customUnitDir, 'cpamp.service'), 'utf8'),
      /^Environment="HTTP_ADDR=10\.0\.0\.5:19317"$/m
    );
    assert.match(
      readFileSync(path.join(customStateDir, 'manifest'), 'utf8'),
      /^http_addr\t10\.0\.0\.5:19317$/m
    );

    // 4. Existing cpamp.env HTTP_ADDR is respected when --http-addr and caller env vars are unset.
    const envHome = path.join(baseDir, 'v2-env-http');
    createV2TargetOrBundle(envHome, { cpampLog: path.join(baseDir, 'cpamp-env-http.log') });
    writeFileSync(
      path.join(envHome, 'cpamp.env'),
      'CPAMP_PUBLIC_ORIGIN=HTTPS://proxy.example.com:8443/\nHTTP_ADDR=127.0.0.1:19444\n',
      { mode: 0o600 }
    );
    const envUnitDir = path.join(baseDir, 'systemd-env-http');
    mkdirSync(envUnitDir, { recursive: true });
    const envCtl = createMockSystemctl(path.join(baseDir, 'ctl-env-http'), {});
    const envDryRes = spawnSync(
      'bash',
      [
        path.join(envHome, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        envHome,
        '--state-dir',
        path.join(baseDir, 'state-env-http'),
        '--unit-dir',
        envUnitDir,
      ],
      { env: { ...envClean, CPAMP_SYSTEMCTL_BIN: envCtl.binPath }, encoding: 'utf8' }
    );
    assert.equal(envDryRes.status, 0, `env dry stderr: ${envDryRes.stderr}`);
    assert.match(envDryRes.stdout, /Listen addr:\s+127\.0\.0\.1:19444/);
    const envConfirmRes = spawnSync(
      'bash',
      [
        path.join(envHome, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        envHome,
        '--state-dir',
        path.join(baseDir, 'state-env-http'),
        '--unit-dir',
        envUnitDir,
        '--confirm',
      ],
      { env: { ...envClean, CPAMP_SYSTEMCTL_BIN: envCtl.binPath }, encoding: 'utf8' }
    );
    assert.equal(envConfirmRes.status, 0, `env confirm stderr: ${envConfirmRes.stderr}`);
    assert.match(envConfirmRes.stdout, /Listen address: 127\.0\.0\.1:19444/);
    assert.match(envConfirmRes.stdout, /server_name proxy\.example\.com;/);
    assert.match(envConfirmRes.stdout, /proxy_pass http:\/\/127\.0\.0\.1:19444;/);

    // 4b. Existing cpamp.env HTTP_ADDR wins in summary/Nginx even when caller env sets HTTP_ADDR or CPAMP_INGRESS_ADDR.
    const envOverrideDryRes = spawnSync(
      'bash',
      [
        path.join(envHome, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        envHome,
        '--state-dir',
        path.join(baseDir, 'state-env-http-override'),
        '--unit-dir',
        envUnitDir,
      ],
      {
        env: {
          ...envClean,
          CPAMP_SYSTEMCTL_BIN: envCtl.binPath,
          HTTP_ADDR: '0.0.0.0:19999',
          CPAMP_INGRESS_ADDR: '0.0.0.0:19998',
        },
        encoding: 'utf8',
      }
    );
    assert.equal(envOverrideDryRes.status, 0, `env override dry stderr: ${envOverrideDryRes.stderr}`);
    assert.match(envOverrideDryRes.stdout, /Listen addr:\s+127\.0\.0\.1:19444/);

    const envOverrideHome = path.join(baseDir, 'v2-env-http-override');
    createV2TargetOrBundle(envOverrideHome, { cpampLog: path.join(baseDir, 'cpamp-env-http-ov.log') });
    writeFileSync(
      path.join(envOverrideHome, 'cpamp.env'),
      'CPAMP_PUBLIC_ORIGIN=HTTPS://proxy.example.com:8443/\nHTTP_ADDR=127.0.0.1:19444\n',
      { mode: 0o600 }
    );
    const envOverrideUnitDir = path.join(baseDir, 'systemd-env-http-ov');
    mkdirSync(envOverrideUnitDir, { recursive: true });
    const envOverrideCtl = createMockSystemctl(path.join(baseDir, 'ctl-env-http-ov'), {});
    const envOverrideConfirmRes = spawnSync(
      'bash',
      [
        path.join(envOverrideHome, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        envOverrideHome,
        '--state-dir',
        path.join(baseDir, 'state-env-http-ov'),
        '--unit-dir',
        envOverrideUnitDir,
        '--confirm',
      ],
      {
        env: {
          ...envClean,
          CPAMP_SYSTEMCTL_BIN: envOverrideCtl.binPath,
          HTTP_ADDR: '0.0.0.0:19999',
        },
        encoding: 'utf8',
      }
    );
    assert.equal(envOverrideConfirmRes.status, 0, `env override confirm stderr: ${envOverrideConfirmRes.stderr}`);
    assert.match(envOverrideConfirmRes.stdout, /Listen address: 127\.0\.0\.1:19444/);
    assert.match(envOverrideConfirmRes.stdout, /proxy_pass http:\/\/127\.0\.0\.1:19444;/);

    // 4c. Symlinked target cpamp.env fails closed before stopping 1.x Manager.
    const symEnvHome = path.join(baseDir, 'v2-sym-env');
    createV2TargetOrBundle(symEnvHome, { cpampLog: path.join(baseDir, 'cpamp-sym-env.log') });
    const symTargetFile = path.join(baseDir, 'sym-env-target');
    writeFileSync(symTargetFile, 'HTTP_ADDR=127.0.0.1:19555\n', { mode: 0o600 });
    symlinkSync(symTargetFile, path.join(symEnvHome, 'cpamp.env'));
    const symCtl = createMockSystemctl(path.join(baseDir, 'ctl-sym-env'), {
      'cpa-manager-plus.service': { loaded: true, active: true, substate: 'running', enabled: true },
    });
    const symUnitDir = path.join(baseDir, 'systemd-sym-env');
    mkdirSync(symUnitDir, { recursive: true });
    const symDryRes = spawnSync(
      'bash',
      [
        path.join(symEnvHome, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        symEnvHome,
        '--state-dir',
        path.join(baseDir, 'state-sym-env'),
        '--unit-dir',
        symUnitDir,
      ],
      { env: { ...envClean, CPAMP_SYSTEMCTL_BIN: symCtl.binPath }, encoding: 'utf8' }
    );
    assert.notEqual(symDryRes.status, 0);
    assert.match(symDryRes.stderr, /Refusing symlinked cpamp\.env/);
    const symConfirmRes = spawnSync(
      'bash',
      [
        path.join(symEnvHome, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        symEnvHome,
        '--state-dir',
        path.join(baseDir, 'state-sym-env'),
        '--unit-dir',
        symUnitDir,
        '--http-addr',
        '127.0.0.1:19555',
        '--confirm',
      ],
      { env: { ...envClean, CPAMP_SYSTEMCTL_BIN: symCtl.binPath }, encoding: 'utf8' }
    );
    assert.notEqual(symConfirmRes.status, 0);
    assert.match(symConfirmRes.stderr, /Refusing symlinked cpamp\.env/);
    assert.equal(symCtl.readState()['cpa-manager-plus.service'].active, true);
    assert.equal(symCtl.readLog().filter((line) => line.startsWith('stop ')).length, 0);

    // 5. IPv6 literal origin emits server_name _; and listen [::] note in Nginx snippet.
    const ipv6Home = path.join(baseDir, 'v2-ipv6');
    createV2TargetOrBundle(ipv6Home, { cpampLog: path.join(baseDir, 'cpamp-ipv6.log') });
    const ipv6UnitDir = path.join(baseDir, 'systemd-ipv6');
    mkdirSync(ipv6UnitDir, { recursive: true });
    const ipv6Ctl = createMockSystemctl(path.join(baseDir, 'ctl-ipv6'), {});
    const ipv6Res = spawnSync(
      'bash',
      [
        path.join(ipv6Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        ipv6Home,
        '--state-dir',
        path.join(baseDir, 'state-ipv6'),
        '--unit-dir',
        ipv6UnitDir,
        '--public-origin',
        'http://[::1]:8443',
        '--confirm',
      ],
      { env: { ...envClean, CPAMP_SYSTEMCTL_BIN: ipv6Ctl.binPath }, encoding: 'utf8' }
    );
    assert.equal(ipv6Res.status, 0, `ipv6 stderr: ${ipv6Res.stderr}`);
    assert.match(ipv6Res.stdout, /# IPv6 literal origin: add listen \[::\]:80; \/ listen \[::\]:443 ssl;/);
    assert.match(ipv6Res.stdout, /server_name _;/);
  });

  it('manages --from-cpa-service lifecycle, live CPA process hook, and legacy manifest rollback', () => {
    const baseDir = makeTempDir('cpamp-mig-cpa-svc-');
    const { fromHome, fromDataDir } = createV1Home(baseDir, { withCpa: true });
    const noCpa = createV1Home(path.join(baseDir, 'no-cpa'), { withCpa: false });
    const v2Home = path.join(baseDir, 'v2-home');
    createV2TargetOrBundle(v2Home, { cpampLog: path.join(baseDir, 'cpamp.log') });
    const systemdDir = path.join(baseDir, 'systemd');
    const stateDir = path.join(baseDir, 'state');
    mkdirSync(systemdDir, { recursive: true });

    const makeCtl = (label) =>
      createMockSystemctl(path.join(baseDir, `ctl-${label}`), {
        'cpa-manager-plus.service': {
          loaded: true,
          active: true,
          substate: 'running',
          enabled: true,
        },
        'cli-proxy-api.service': {
          loaded: true,
          active: true,
          substate: 'running',
          enabled: true,
        },
      });

    const baseEnv = {
      ...process.env,
      CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE: '1',
    };

    // 1. Reject --from-cpa-service without CPA dir or colliding with from-service/v2 service.
    const noCpaRes = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        noCpa.fromHome,
        '--from-cpa-service',
        'cli-proxy-api',
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
        '--unit-dir',
        systemdDir,
      ],
      { env: baseEnv, encoding: 'utf8' }
    );
    assert.notEqual(noCpaRes.status, 0);
    assert.match(noCpaRes.stderr, /--from-cpa-service requires a 1\.x CPA directory/);

    const dupSvcRes = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--from-cpa-service',
        'cpa-manager-plus',
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
        '--unit-dir',
        systemdDir,
      ],
      { env: baseEnv, encoding: 'utf8' }
    );
    assert.notEqual(dupSvcRes.status, 0);
    assert.match(dupSvcRes.stderr, /must be distinct/);

    // 2. Dry-run displays auto-appended .service state and live CPA PID warning.
    const dryCtl = makeCtl('dry');
    const dryRes = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--from-cpa-service',
        'cli-proxy-api',
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
        '--unit-dir',
        systemdDir,
      ],
      {
        env: {
          ...baseEnv,
          CPAMP_SYSTEMCTL_BIN: dryCtl.binPath,
          CPAMP_TEST_CPA_LIVE_PIDS: '4242,4343',
        },
        encoding: 'utf8',
      }
    );
    assert.equal(dryRes.status, 0, `dry stderr: ${dryRes.stderr}`);
    assert.match(dryRes.stdout, /1\.x CPA service:\s+cli-proxy-api\.service \(active=true, enabled=true\)/);
    assert.match(dryRes.stdout, /WARNING:.*4242.*4343.*--from-cpa-service/);

    // 3. --confirm fails closed on live CPA PID hook, removes manifest, and restarts CPA then Manager.
    const liveCtl = makeCtl('live');
    const liveRes = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--from-cpa-service',
        'cli-proxy-api',
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
        '--unit-dir',
        systemdDir,
        '--confirm',
      ],
      {
        env: {
          ...baseEnv,
          CPAMP_SYSTEMCTL_BIN: liveCtl.binPath,
          CPAMP_TEST_CPA_LIVE_PIDS: '4242',
        },
        encoding: 'utf8',
      }
    );
    assert.notEqual(liveRes.status, 0);
    assert.match(liveRes.stderr, /4242/);
    assert.equal(existsSync(path.join(stateDir, 'manifest')), false);
    const liveOps = liveCtl
      .readLog()
      .filter((line) => line.startsWith('stop ') || line.startsWith('start '));
    assert.deepEqual(liveOps, [
      'stop cpa-manager-plus.service',
      'stop cli-proxy-api.service',
      'start cli-proxy-api.service',
      'start cpa-manager-plus.service',
    ]);

    // 4. Preflight block restarts CPA first, then Manager.
    const pfCtl = makeCtl('pf');
    const pfRes = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--from-cpa-service',
        'cli-proxy-api.service',
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
        '--unit-dir',
        systemdDir,
        '--confirm',
      ],
      {
        env: {
          ...baseEnv,
          CPAMP_SYSTEMCTL_BIN: pfCtl.binPath,
          STUB_PREFLIGHT_MODE: 'block',
        },
        encoding: 'utf8',
      }
    );
    assert.notEqual(pfRes.status, 0);
    const pfOps = pfCtl
      .readLog()
      .filter((line) => line.startsWith('stop ') || line.startsWith('start '));
    assert.deepEqual(pfOps, [
      'stop cpa-manager-plus.service',
      'stop cli-proxy-api.service',
      'start cli-proxy-api.service',
      'start cpa-manager-plus.service',
    ]);

    // 5. Full --confirm disables both services; --rollback restores CPA first, then Manager.
    const fullCtl = makeCtl('full');
    const fullRes = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--from-cpa-service',
        'cli-proxy-api',
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
        '--unit-dir',
        systemdDir,
        '--confirm',
      ],
      {
        env: {
          ...baseEnv,
          CPAMP_SYSTEMCTL_BIN: fullCtl.binPath,
        },
        encoding: 'utf8',
      }
    );
    assert.equal(fullRes.status, 0, `full stderr: ${fullRes.stderr}`);
    const fullState = fullCtl.readState();
    assert.equal(fullState['cpa-manager-plus.service'].active, false);
    assert.equal(fullState['cpa-manager-plus.service'].enabled, false);
    assert.equal(fullState['cli-proxy-api.service'].active, false);
    assert.equal(fullState['cli-proxy-api.service'].enabled, false);
    assert.equal(fullState['cpamp.service'].active, true);
    const fullManifest = readFileSync(path.join(stateDir, 'manifest'), 'utf8');
    assert.match(fullManifest, /^from_cpa_service\tcli-proxy-api\.service$/m);
    assert.match(fullManifest, /^from_cpa_service_was_active\ttrue$/m);
    assert.match(fullManifest, /^from_cpa_service_was_enabled\ttrue$/m);

    const rbLogStart = fullCtl.readLog().length;
    const rbRes = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--state-dir',
        stateDir,
        '--rollback',
      ],
      {
        env: {
          ...baseEnv,
          CPAMP_SYSTEMCTL_BIN: fullCtl.binPath,
        },
        encoding: 'utf8',
      }
    );
    assert.equal(rbRes.status, 0, `rb stderr: ${rbRes.stderr}`);
    assert.match(rbRes.stdout, /1\.x CPA service \(cli-proxy-api\.service\): restored and started/);
    const rbOps = fullCtl
      .readLog()
      .slice(rbLogStart)
      .filter(
        (line) =>
          line.startsWith('stop ') ||
          line.startsWith('disable ') ||
          line.startsWith('enable ') ||
          line.startsWith('start ')
      );
    assert.deepEqual(rbOps, [
      'stop cpamp.service',
      'disable cpamp.service',
      'enable cli-proxy-api.service',
      'start cli-proxy-api.service',
      'enable cpa-manager-plus.service',
      'start cpa-manager-plus.service',
    ]);

    // 6. Legacy manifest lacking optional keys still rolls back cleanly.
    const legacyStateDir = path.join(baseDir, 'legacy-state');
    mkdirSync(legacyStateDir, { recursive: true });
    writeFileSync(
      path.join(legacyStateDir, 'manifest'),
      [
        'manifest_version\t1',
        `from_home\t${fromHome}`,
        'from_service\tcpa-manager-plus.service',
        `from_data_dir\t${fromDataDir}`,
        `from_cpa_dir\t${path.join(fromHome, 'cpa')}`,
        'source_version\tv1.14.10',
        'from_service_was_active\ttrue',
        'from_service_was_enabled\ttrue',
        `target_home\t${v2Home}`,
        `target_data_dir\t${path.join(v2Home, 'data')}`,
        `bundle_dir\t${path.join(v2Home, 'data/upgrade-backup')}`,
        'v2_service\tcpamp.service',
        `unit_dir\t${systemdDir}`,
        'public_origin\t',
        'phase\tdeployed',
        '',
      ].join('\n'),
      { mode: 0o600 }
    );
    const legacyCtl = createMockSystemctl(path.join(baseDir, 'ctl-legacy'), {
      'cpamp.service': { loaded: true, active: true, substate: 'running', enabled: true },
      'cpa-manager-plus.service': { loaded: true, active: false, substate: 'dead', enabled: false },
    });
    const legacyRbRes = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--state-dir',
        legacyStateDir,
        '--rollback',
      ],
      {
        env: {
          ...baseEnv,
          CPAMP_SYSTEMCTL_BIN: legacyCtl.binPath,
        },
        encoding: 'utf8',
      }
    );
    assert.equal(legacyRbRes.status, 0, `legacy rollback stderr: ${legacyRbRes.stderr}`);
    assert.equal(legacyCtl.readState()['cpa-manager-plus.service'].active, true);
    assert.equal(legacyCtl.readState()['cpamp.service'].active, false);
    assert.match(readFileSync(path.join(legacyStateDir, 'manifest'), 'utf8'), /^phase\trolled-back$/m);

    // 7. Missing (LoadState=not-found) --from-cpa-service fails closed before stopping Manager.
    const freshV2Home = path.join(baseDir, 'v2-home-cpa-checks');
    createV2TargetOrBundle(freshV2Home, { cpampLog: path.join(baseDir, 'cpamp-cpa-checks.log') });
    const freshUnitDir = path.join(baseDir, 'systemd-cpa-checks');
    mkdirSync(freshUnitDir, { recursive: true });
    const notFoundCtl = makeCtl('not-found');
    const notFoundRes = spawnSync(
      'bash',
      [
        path.join(freshV2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--from-cpa-service',
        'missing-cpa.service',
        '--home',
        freshV2Home,
        '--state-dir',
        path.join(baseDir, 'state-not-found'),
        '--unit-dir',
        freshUnitDir,
        '--confirm',
      ],
      { env: { ...baseEnv, CPAMP_SYSTEMCTL_BIN: notFoundCtl.binPath }, encoding: 'utf8' }
    );
    assert.notEqual(notFoundRes.status, 0);
    assert.match(notFoundRes.stderr, /not found.*LoadState=not-found/);
    assert.equal(notFoundCtl.readState()['cpa-manager-plus.service'].active, true);
    assert.equal(notFoundCtl.readLog().filter((line) => line.startsWith('stop ')).length, 0);

    // 8. systemctl stop failure for --from-cpa-service restarts active Manager and exits cleanly.
    const stopFailCtl = makeCtl('stop-fail');
    const stopFailBin = path.join(baseDir, 'ctl-stop-fail-wrapper');
    writeFileSync(
      stopFailBin,
      [
        '#!/usr/bin/env bash',
        'if [ "${1:-}" = "stop" ] && [ "${2:-}" = "cli-proxy-api.service" ]; then',
        '  echo "simulated stop failure" >&2',
        '  exit 1',
        'fi',
        `exec ${JSON.stringify(stopFailCtl.binPath)} "$@"`,
        '',
      ].join('\n'),
      { mode: 0o755 }
    );
    chmodSync(stopFailBin, 0o755);
    const stopFailStateDir = path.join(baseDir, 'state-stop-fail');
    const stopFailRes = spawnSync(
      'bash',
      [
        path.join(freshV2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--from-cpa-service',
        'cli-proxy-api.service',
        '--home',
        freshV2Home,
        '--state-dir',
        stopFailStateDir,
        '--unit-dir',
        freshUnitDir,
        '--confirm',
      ],
      { env: { ...baseEnv, CPAMP_SYSTEMCTL_BIN: stopFailBin }, encoding: 'utf8' }
    );
    assert.notEqual(stopFailRes.status, 0);
    assert.match(stopFailRes.stderr, /failed to stop 1\.x CPA service cli-proxy-api\.service/);
    assert.equal(stopFailCtl.readState()['cpa-manager-plus.service'].active, true);
    assert.equal(existsSync(path.join(stopFailStateDir, 'manifest')), false);
    const stopFailOps = stopFailCtl
      .readLog()
      .filter((line) => line.startsWith('stop ') || line.startsWith('start '));
    assert.deepEqual(stopFailOps, [
      'stop cpa-manager-plus.service',
      'start cpa-manager-plus.service',
    ]);

    // 9. Corrupt manifest with invalid from_cpa_version fails closed on --rollback.
    const badVerStateDir = path.join(baseDir, 'bad-ver-state');
    mkdirSync(badVerStateDir, { recursive: true });
    writeFileSync(
      path.join(badVerStateDir, 'manifest'),
      [
        'manifest_version\t1',
        `from_home\t${fromHome}`,
        'from_service\tcpa-manager-plus.service',
        `from_data_dir\t${fromDataDir}`,
        `from_cpa_dir\t${path.join(fromHome, 'cpa')}`,
        'from_cpa_version\t7.2.0',
        'source_version\tv1.14.10',
        'from_service_was_active\ttrue',
        'from_service_was_enabled\ttrue',
        `target_home\t${v2Home}`,
        `target_data_dir\t${path.join(v2Home, 'data')}`,
        `bundle_dir\t${path.join(v2Home, 'data/upgrade-backup')}`,
        'v2_service\tcpamp.service',
        `unit_dir\t${systemdDir}`,
        'public_origin\t',
        'phase\tdeployed',
        '',
      ].join('\n'),
      { mode: 0o600 }
    );
    const badVerRbRes = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--state-dir',
        badVerStateDir,
        '--rollback',
      ],
      { env: { ...baseEnv, CPAMP_SYSTEMCTL_BIN: legacyCtl.binPath }, encoding: 'utf8' }
    );
    assert.notEqual(badVerRbRes.status, 0);
    assert.match(badVerRbRes.stderr, /Unsupported 1\.x CPA release|Invalid 1\.x CPA release/);
  });

  it('handles non-boolean --from-cpa-service enablement, masked units, and partial rollback failures', () => {
    const baseDir = makeTempDir('cpamp-mig-cpa-states-');
    const { fromHome } = createV1Home(baseDir, { withCpa: true });
    const baseEnv = {
      ...process.env,
      CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE: '1',
    };

    const createCustomCtl = (label, stateMode) => {
      const mock = createMockSystemctl(path.join(baseDir, `ctl-${label}`), {
        'cpa-manager-plus.service': { loaded: true, active: true, substate: 'running', enabled: true },
        'cli-proxy-api.service': { loaded: true, active: true, substate: 'running', enabled: false },
      });
      const wrapper = path.join(baseDir, `ctl-wrap-${label}`);
      writeFileSync(
        wrapper,
        [
          '#!/usr/bin/env bash',
          'cmd="${1:-}"',
          'unit="${2:-}"',
          `if [ "${stateMode}" = "masked" ] && [ "\${cmd}" = "show" ] && [ "\${@: -1}" = "cli-proxy-api.service" ]; then`,
          '  if printf "%s\\n" "$@" | grep -qx -- "--value"; then',
          '    printf "masked\\ninactive\\ndead\\n"',
          '  else',
          '    printf "LoadState=masked\\nActiveState=inactive\\nSubState=dead\\n"',
          '  fi',
          '  exit 0',
          'fi',
          `if { [ "${stateMode}" = "static" ] || [ "${stateMode}" = "generated" ]; } && [ "\${cmd}" = "is-enabled" ] && [ "\${unit}" = "cli-proxy-api.service" ]; then`,
          `  printf "%s\\n" "${stateMode}"`,
          '  exit 0',
          'fi',
          `if [ "${stateMode}" = "cpa-start-fail" ] && [ "\${cmd}" = "start" ] && [ "\${unit}" = "cli-proxy-api.service" ]; then`,
          '  echo "simulated cpa start failure" >&2',
          '  exit 1',
          'fi',
          `exec ${JSON.stringify(mock.binPath)} "$@"`,
          '',
        ].join('\n'),
        { mode: 0o755 }
      );
      chmodSync(wrapper, 0o755);
      return { mock, binPath: wrapper };
    };

    // 1. LoadState=masked rejects before stopping 1.x Manager.
    const maskedV2 = path.join(baseDir, 'v2-masked');
    createV2TargetOrBundle(maskedV2, { cpampLog: path.join(baseDir, 'cpamp-masked.log') });
    const maskedUnitDir = path.join(baseDir, 'systemd-masked');
    mkdirSync(maskedUnitDir, { recursive: true });
    const maskedCtl = createCustomCtl('masked', 'masked');
    const maskedRes = spawnSync(
      'bash',
      [
        path.join(maskedV2, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--from-cpa-service',
        'cli-proxy-api.service',
        '--home',
        maskedV2,
        '--state-dir',
        path.join(baseDir, 'state-masked'),
        '--unit-dir',
        maskedUnitDir,
        '--confirm',
      ],
      { env: { ...baseEnv, CPAMP_SYSTEMCTL_BIN: maskedCtl.binPath }, encoding: 'utf8' }
    );
    assert.notEqual(maskedRes.status, 0);
    assert.match(maskedRes.stderr, /masked.*LoadState=masked/);
    assert.equal(maskedCtl.mock.readState()['cpa-manager-plus.service'].active, true);
    assert.equal(maskedCtl.mock.readLog().filter((line) => line.startsWith('stop ')).length, 0);

    // 2. static / generated enablement records enabled=false and skips systemctl enable on rollback.
    for (const mode of ['static', 'generated']) {
      const v2Home = path.join(baseDir, `v2-${mode}`);
      createV2TargetOrBundle(v2Home, { cpampLog: path.join(baseDir, `cpamp-${mode}.log`) });
      const unitDir = path.join(baseDir, `systemd-${mode}`);
      const stateDir = path.join(baseDir, `state-${mode}`);
      mkdirSync(unitDir, { recursive: true });
      const ctl = createCustomCtl(mode, mode);

      const dryRes = spawnSync(
        'bash',
        [
          path.join(v2Home, 'cpampctl'),
          'migrate-from-v1',
          '--from-home',
          fromHome,
          '--from-cpa-service',
          'cli-proxy-api.service',
          '--home',
          v2Home,
          '--state-dir',
          stateDir,
          '--unit-dir',
          unitDir,
        ],
        { env: { ...baseEnv, CPAMP_SYSTEMCTL_BIN: ctl.binPath }, encoding: 'utf8' }
      );
      assert.equal(dryRes.status, 0, `${mode} dry stderr: ${dryRes.stderr}`);
      assert.match(
        dryRes.stdout,
        /1\.x CPA service:\s+cli-proxy-api\.service \(active=true, enabled=false\)/
      );

      const confirmRes = spawnSync(
        'bash',
        [
          path.join(v2Home, 'cpampctl'),
          'migrate-from-v1',
          '--from-home',
          fromHome,
          '--from-cpa-service',
          'cli-proxy-api.service',
          '--home',
          v2Home,
          '--state-dir',
          stateDir,
          '--unit-dir',
          unitDir,
          '--confirm',
        ],
        { env: { ...baseEnv, CPAMP_SYSTEMCTL_BIN: ctl.binPath }, encoding: 'utf8' }
      );
      assert.equal(confirmRes.status, 0, `${mode} confirm stderr: ${confirmRes.stderr}`);
      assert.match(
        readFileSync(path.join(stateDir, 'manifest'), 'utf8'),
        /^from_cpa_service_was_enabled\tfalse$/m
      );

      const rbStart = ctl.mock.readLog().length;
      const rbRes = spawnSync(
        'bash',
        [path.join(v2Home, 'cpampctl'), 'migrate-from-v1', '--state-dir', stateDir, '--rollback'],
        { env: { ...baseEnv, CPAMP_SYSTEMCTL_BIN: ctl.binPath }, encoding: 'utf8' }
      );
      assert.equal(rbRes.status, 0, `${mode} rb stderr: ${rbRes.stderr}`);
      const rbOps = ctl.mock
        .readLog()
        .slice(rbStart)
        .filter((line) => line.startsWith('enable ') || line.startsWith('start '));
      assert.deepEqual(rbOps, [
        'start cli-proxy-api.service',
        'enable cpa-manager-plus.service',
        'start cpa-manager-plus.service',
      ]);
    }

    // 3. Failure restoring --from-cpa-service still restores --from-service before exiting non-zero.
    const rbFailV2 = path.join(baseDir, 'v2-rb-fail');
    createV2TargetOrBundle(rbFailV2, { cpampLog: path.join(baseDir, 'cpamp-rb-fail.log') });
    const rbFailUnitDir = path.join(baseDir, 'systemd-rb-fail');
    const rbFailStateDir = path.join(baseDir, 'state-rb-fail');
    mkdirSync(rbFailUnitDir, { recursive: true });
    const rbFailCtl = createCustomCtl('cpa-start-fail', 'cpa-start-fail');
    const fullRes = spawnSync(
      'bash',
      [
        path.join(rbFailV2, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--from-cpa-service',
        'cli-proxy-api.service',
        '--home',
        rbFailV2,
        '--state-dir',
        rbFailStateDir,
        '--unit-dir',
        rbFailUnitDir,
        '--confirm',
      ],
      { env: { ...baseEnv, CPAMP_SYSTEMCTL_BIN: rbFailCtl.binPath }, encoding: 'utf8' }
    );
    assert.equal(fullRes.status, 0, `rb-fail setup stderr: ${fullRes.stderr}`);

    const rbFailRes = spawnSync(
      'bash',
      [path.join(rbFailV2, 'cpampctl'), 'migrate-from-v1', '--state-dir', rbFailStateDir, '--rollback'],
      { env: { ...baseEnv, CPAMP_SYSTEMCTL_BIN: rbFailCtl.binPath }, encoding: 'utf8' }
    );
    assert.notEqual(rbFailRes.status, 0);
    assert.match(rbFailRes.stderr, /failed to start cli-proxy-api\.service/);
    assert.match(rbFailRes.stderr, /Rollback incomplete/);
    assert.equal(rbFailCtl.mock.readState()['cpa-manager-plus.service'].active, true);
    assert.equal(rbFailCtl.mock.readState()['cpa-manager-plus.service'].enabled, true);
    assert.equal(rbFailCtl.mock.readState()['cpamp.service'].active, false);
    assert.match(readFileSync(path.join(rbFailStateDir, 'manifest'), 'utf8'), /^phase\tdeployed$/m);
  });

  it('handles --source-version omission, explicit value, empty rejection, and legacy manifest compatibility', () => {
    const baseDir = makeTempDir('cpamp-mig-srcver-');
    const { fromHome, fromDataDir } = createV1Home(baseDir, { withCpa: true });
    const baseEnv = {
      ...process.env,
      CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE: '1',
    };

    // 1. Omitted --source-version on /bin/bash dry-run reports schema qualification and omits --source-version flags.
    const dryV2 = path.join(baseDir, 'v2-dry');
    createV2TargetOrBundle(dryV2, { cpampLog: path.join(baseDir, 'cpamp-dry.log') });
    const dryUnitDir = path.join(baseDir, 'systemd-dry');
    mkdirSync(dryUnitDir, { recursive: true });
    const dryRes = spawnSync(
      '/bin/bash',
      [
        path.join(dryV2, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        dryV2,
        '--state-dir',
        path.join(baseDir, 'state-dry'),
        '--unit-dir',
        dryUnitDir,
      ],
      { env: baseEnv, encoding: 'utf8' }
    );
    assert.equal(dryRes.status, 0, `dry stderr: ${dryRes.stderr}`);
    assert.match(dryRes.stdout, /Source version:\s+not supplied \(source schema will be qualified\)/);
    assert.doesNotMatch(dryRes.stdout, /v1\.14\.10|auto-detected|--source-version/);

    // 2. Explicit --source-version v1.14.14 appears in dry-run, passes to preflight/run/reconcile, and records in manifest.
    const expV2 = path.join(baseDir, 'v2-explicit');
    const expCpampLog = path.join(baseDir, 'cpamp-explicit.log');
    createV2TargetOrBundle(expV2, { cpampLog: expCpampLog });
    const expUnitDir = path.join(baseDir, 'systemd-explicit');
    const expStateDir = path.join(baseDir, 'state-explicit');
    mkdirSync(expUnitDir, { recursive: true });
    const expCtl = createMockSystemctl(path.join(baseDir, 'ctl-explicit'), {
      'cpa-manager-plus.service': { loaded: true, active: true, substate: 'running', enabled: true },
    });
    const expDryRes = spawnSync(
      '/bin/bash',
      [
        path.join(expV2, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--source-version',
        'v1.14.14',
        '--home',
        expV2,
        '--state-dir',
        expStateDir,
        '--unit-dir',
        expUnitDir,
      ],
      { env: { ...baseEnv, CPAMP_SYSTEMCTL_BIN: expCtl.binPath }, encoding: 'utf8' }
    );
    assert.equal(expDryRes.status, 0, `explicit dry stderr: ${expDryRes.stderr}`);
    assert.match(expDryRes.stdout, /Source version:\s+v1\.14\.14/);
    assert.match(expDryRes.stdout, /upgrade preflight .*--source-version v1\.14\.14/);
    assert.match(expDryRes.stdout, /upgrade run .*--source-version v1\.14\.14/);
    assert.match(expDryRes.stdout, /upgrade reconcile .*--source-version v1\.14\.14/);

    const expConfirmRes = spawnSync(
      '/bin/bash',
      [
        path.join(expV2, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--source-version',
        'v1.14.14',
        '--home',
        expV2,
        '--state-dir',
        expStateDir,
        '--unit-dir',
        expUnitDir,
        '--confirm',
      ],
      { env: { ...baseEnv, CPAMP_SYSTEMCTL_BIN: expCtl.binPath }, encoding: 'utf8' }
    );
    assert.equal(expConfirmRes.status, 0, `explicit confirm stderr: ${expConfirmRes.stderr}`);
    const expCalls = readFileSync(expCpampLog, 'utf8').trim().split('\n').filter(Boolean);
    assert.equal(expCalls.length, 3);
    for (const call of expCalls) {
      assert.match(call, /--source-version v1\.14\.14/);
      assert.doesNotMatch(call, /v1\.14\.10/);
    }
    assert.match(readFileSync(path.join(expStateDir, 'manifest'), 'utf8'), /^source_version\tv1\.14\.14$/m);

    // 3. Explicit empty --source-version "" is rejected before stopping 1.x service.
    const emptyCtl = createMockSystemctl(path.join(baseDir, 'ctl-empty'), {
      'cpa-manager-plus.service': { loaded: true, active: true, substate: 'running', enabled: true },
    });
    const emptyRes = spawnSync(
      '/bin/bash',
      [
        path.join(dryV2, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--source-version',
        '',
        '--home',
        dryV2,
        '--state-dir',
        path.join(baseDir, 'state-empty'),
        '--unit-dir',
        dryUnitDir,
        '--confirm',
      ],
      { env: { ...baseEnv, CPAMP_SYSTEMCTL_BIN: emptyCtl.binPath }, encoding: 'utf8' }
    );
    assert.notEqual(emptyRes.status, 0);
    assert.match(emptyRes.stderr, /Refusing empty --source-version/);
    assert.equal(emptyCtl.readState()['cpa-manager-plus.service'].active, true);

    // 4. Rollback succeeds with both empty source_version and omitted source_version manifest fixtures.
    for (const [label, versionLine] of [
      ['empty-sv', 'source_version\t'],
      ['omitted-sv', null],
    ]) {
      const rbHome = path.join(baseDir, `v2-${label}`);
      createV2TargetOrBundle(rbHome, { cpampLog: path.join(baseDir, `cpamp-${label}.log`) });
      const rbStateDir = path.join(baseDir, `state-${label}`);
      const rbUnitDir = path.join(baseDir, `unit-${label}`);
      mkdirSync(rbStateDir, { recursive: true });
      mkdirSync(rbUnitDir, { recursive: true });
      const lines = [
        'manifest_version\t1',
        `from_home\t${fromHome}`,
        'from_service\tcpa-manager-plus.service',
        `from_data_dir\t${fromDataDir}`,
        `from_cpa_dir\t${path.join(fromHome, 'cpa')}`,
      ];
      if (versionLine !== null) lines.push(versionLine);
      lines.push(
        'from_service_was_active\ttrue',
        'from_service_was_enabled\ttrue',
        `target_home\t${rbHome}`,
        `target_data_dir\t${path.join(rbHome, 'data')}`,
        `bundle_dir\t${path.join(rbHome, 'data/upgrade-backup')}`,
        'v2_service\tcpamp.service',
        `unit_dir\t${rbUnitDir}`,
        'public_origin\t',
        'phase\tdeployed',
        ''
      );
      writeFileSync(path.join(rbStateDir, 'manifest'), lines.join('\n'), { mode: 0o600 });
      const rbCtl = createMockSystemctl(path.join(baseDir, `ctl-${label}`), {
        'cpamp.service': { loaded: true, active: true, substate: 'running', enabled: true },
        'cpa-manager-plus.service': { loaded: true, active: false, substate: 'dead', enabled: false },
      });
      const rbRes = spawnSync(
        '/bin/bash',
        [path.join(rbHome, 'cpampctl'), 'migrate-from-v1', '--state-dir', rbStateDir, '--rollback'],
        { env: { ...baseEnv, CPAMP_SYSTEMCTL_BIN: rbCtl.binPath }, encoding: 'utf8' }
      );
      assert.equal(rbRes.status, 0, `${label} rollback stderr: ${rbRes.stderr}`);
      assert.equal(rbCtl.readState()['cpa-manager-plus.service'].active, true);
      assert.equal(rbCtl.readState()['cpamp.service'].active, false);
    }
  });

  it('prints custom resolved paths without /opt/cpamp hardcoding and distinguishes --no-systemctl across dry-run, confirm, mismatch, error, and rollback', () => {
    const baseDir = makeTempDir('cpamp-mig-ops-');
    const { fromHome } = createV1Home(baseDir, { withCpa: true });
    const baseEnv = {
      ...process.env,
      CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE: '1',
    };

    // 1. Custom --home, USAGE_DATA_DIR, CPAMP_RUN_DIR, --service-name, and --unit-dir in systemd-managed mode.
    const customHome = path.join(baseDir, 'srv-cpamp-custom');
    const customData = path.join(baseDir, 'var-lib-cpamp-custom');
    const customRun = path.join(baseDir, 'run-cpamp-custom');
    const customState = path.join(baseDir, 'state-custom');
    const customUnitDir = path.join(baseDir, 'systemd-custom');
    const customService = 'cpamp-custom.service';
    mkdirSync(customUnitDir, { recursive: true });
    createV2TargetOrBundle(customHome, { cpampLog: path.join(baseDir, 'cpamp-custom.log') });
    const customCtl = createMockSystemctl(path.join(baseDir, 'ctl-custom'), {
      'cpa-manager-plus.service': { loaded: true, active: true, substate: 'running', enabled: true },
    });

    const customConfirmRes = spawnSync(
      '/bin/bash',
      [
        path.join(customHome, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        customHome,
        '--service-name',
        customService,
        '--state-dir',
        customState,
        '--unit-dir',
        customUnitDir,
        '--confirm',
      ],
      {
        env: {
          ...baseEnv,
          USAGE_DATA_DIR: customData,
          CPAMP_RUN_DIR: customRun,
          CPAMP_SYSTEMCTL_BIN: customCtl.binPath,
        },
        encoding: 'utf8',
      }
    );
    assert.equal(customConfirmRes.status, 0, `custom confirm stderr: ${customConfirmRes.stderr}`);
    assert.doesNotMatch(customConfirmRes.stdout, /\/opt\/cpamp/);
    assert.match(customConfirmRes.stdout, new RegExp(`Target install home: ${customHome}`));
    assert.match(customConfirmRes.stdout, new RegExp(`Target data directory: ${customData}`));
    assert.match(customConfirmRes.stdout, new RegExp(`Target run directory: ${customRun}`));
    assert.match(customConfirmRes.stdout, new RegExp(`Environment file: ${path.join(customHome, 'cpamp.env')}`));
    assert.match(customConfirmRes.stdout, new RegExp(`Unit file: ${path.join(customUnitDir, customService)}`));
    assert.match(
      customConfirmRes.stdout,
      new RegExp(
        `Managed CPA config/auth \\(after Managed activation\\): ${path.join(customData, 'runtime')}/supervisor/destination/\\{config\\.yaml,auth/\\}`
      )
    );
    assert.match(
      customConfirmRes.stdout,
      new RegExp(
        `Managed CPA plugins/data: ${path.join(customData, 'runtime')}/gateway/\\{plugins/,data/\\}`
      )
    );
    assert.match(customConfirmRes.stdout, new RegExp(`Backup bundle: ${path.join(customData, 'upgrade-backup')}`));
    assert.match(customConfirmRes.stdout, new RegExp(`Migration state: ${customState}`));
    assert.match(customConfirmRes.stdout, new RegExp(`journalctl -u ${customService}`));
    assert.match(customConfirmRes.stdout, /logging-to-file: false/);
    assert.match(customConfirmRes.stdout, /require sudo to inspect/);
    assert.match(customConfirmRes.stdout, new RegExp(`sudo systemctl status/restart/stop/start ${customService}`));
    assert.match(customConfirmRes.stdout, /do not start another launcher via .* start alongside systemd/);
    assert.match(
      customConfirmRes.stdout,
      new RegExp(
        `access show --home '${customHome}' --service-name '${customService}' --unit-dir '${customUnitDir}'`
      )
    );
    assert.match(
      customConfirmRes.stdout,
      new RegExp(
        `Explicit rollback: sudo '${path.join(customHome, 'cpampctl')}' migrate-from-v1 --state-dir '${customState}' --home '${customHome}' --rollback`
      )
    );
    assert.equal(existsSync(path.join(customHome, 'OPERATIONS.txt')), false);
    assert.equal(existsSync(path.join(customData, 'OPERATIONS.txt')), false);

    // 2. --no-systemctl dry-run, --confirm, mismatch, run failure, and --rollback.
    const noSysHome = path.join(baseDir, 'v2-no-sys');
    const noSysData = path.join(baseDir, 'data-no-sys');
    const noSysState = path.join(baseDir, 'state-no-sys');
    const noSysUnitDir = path.join(baseDir, 'systemd-no-sys');
    mkdirSync(noSysUnitDir, { recursive: true });
    createV2TargetOrBundle(noSysHome, { cpampLog: path.join(baseDir, 'cpamp-no-sys.log') });
    const noSysCtl = createMockSystemctl(path.join(baseDir, 'ctl-no-sys'), {
      'cpa-manager-plus.service': { loaded: true, active: true, substate: 'running', enabled: true },
    });

    const noSysDry = spawnSync(
      '/bin/bash',
      [
        path.join(noSysHome, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        noSysHome,
        '--state-dir',
        noSysState,
        '--unit-dir',
        noSysUnitDir,
        '--no-systemctl',
      ],
      {
        env: { ...baseEnv, USAGE_DATA_DIR: noSysData, CPAMP_SYSTEMCTL_BIN: noSysCtl.binPath },
        encoding: 'utf8',
      }
    );
    assert.equal(noSysDry.status, 0, `no-sys dry stderr: ${noSysDry.stderr}`);
    assert.match(noSysDry.stdout, /Lifecycle mode:\s+--no-systemctl/);
    assert.match(noSysDry.stdout, /Skip stopping .*--no-systemctl/);
    assert.match(noSysDry.stdout, /Stage v2 Native home\/env\/systemd unit .* without systemctl daemon-reload\/enable\/start/);
    assert.equal(noSysCtl.readLog().length, 0);
    assert.equal(existsSync(noSysState), false);
    assert.equal(existsSync(path.join(noSysHome, 'OPERATIONS.txt')), false);

    // Run failure in --no-systemctl mode prints mode-aware recovery + full rollback command.
    const noSysRunFail = spawnSync(
      '/bin/bash',
      [
        path.join(noSysHome, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        noSysHome,
        '--state-dir',
        path.join(baseDir, 'state-no-sys-runfail'),
        '--unit-dir',
        noSysUnitDir,
        '--no-systemctl',
        '--confirm',
      ],
      {
        env: {
          ...baseEnv,
          USAGE_DATA_DIR: path.join(baseDir, 'data-no-sys-runfail'),
          CPAMP_SYSTEMCTL_BIN: noSysCtl.binPath,
          STUB_RUN_FAIL: '1',
        },
        encoding: 'utf8',
      }
    );
    assert.notEqual(noSysRunFail.status, 0);
    assert.match(noSysRunFail.stderr, /service lifecycle skipped: --no-systemctl/);
    assert.match(
      noSysRunFail.stderr,
      new RegExp(`sudo '${path.join(noSysHome, 'cpampctl')}' migrate-from-v1 --state-dir '.*state-no-sys-runfail' --home '${noSysHome}' --no-systemctl --rollback`)
    );

    // Confirmed --no-systemctl migration stages unit/files and never claims v2 started or Upgrade UI reachable.
    const noSysConfirm = spawnSync(
      '/bin/bash',
      [
        path.join(noSysHome, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        noSysHome,
        '--state-dir',
        noSysState,
        '--unit-dir',
        noSysUnitDir,
        '--no-systemctl',
        '--confirm',
      ],
      {
        env: { ...baseEnv, USAGE_DATA_DIR: noSysData, CPAMP_SYSTEMCTL_BIN: noSysCtl.binPath },
        encoding: 'utf8',
      }
    );
    assert.equal(noSysConfirm.status, 0, `no-sys confirm stderr: ${noSysConfirm.stderr}`);
    assert.equal(noSysCtl.readLog().length, 0);
    assert.doesNotMatch(noSysConfirm.stdout, /Migration staged and v2 service started/);
    assert.doesNotMatch(noSysConfirm.stdout, /^Upgrade UI:/m);
    assert.match(noSysConfirm.stdout, /Migration files and systemd unit staged/);
    assert.match(
      noSysConfirm.stdout,
      /service lifecycle \(stopping 1\.x services, starting cpamp\.service, and verifying Upgrade UI reachability\) was NOT executed/
    );
    assert.match(noSysConfirm.stdout, /Next steps \(required before opening the Upgrade UI\):/);
    assert.match(noSysConfirm.stdout, /systemctl daemon-reload && sudo systemctl enable --now cpamp\.service/);
    assert.doesNotMatch(noSysConfirm.stdout, /manage the staged v2 stack manually with/);
    assert.match(noSysConfirm.stdout, /Once cpamp\.service is running and reachable, open the Upgrade UI at/);
    assert.match(
      noSysConfirm.stdout,
      new RegExp(
        `Explicit rollback: sudo '${path.join(noSysHome, 'cpampctl')}' migrate-from-v1 --state-dir '${noSysState}' --home '${noSysHome}' --no-systemctl --rollback`
      )
    );
    assert.equal(existsSync(path.join(noSysUnitDir, 'cpamp.service')), true);
    assert.equal(existsSync(path.join(noSysHome, 'OPERATIONS.txt')), false);
    const noSysManifestText = readFileSync(path.join(noSysState, 'manifest'), 'utf8');
    assert.match(noSysManifestText, /^from_service_was_active\tunknown$/m);
    assert.match(noSysManifestText, /^from_service_was_enabled\tunknown$/m);

    // Reconcile mismatch in --no-systemctl mode does not claim Opening Upgrade-only UI.
    const noSysMismatchHome = path.join(baseDir, 'v2-no-sys-mismatch');
    const noSysMismatchUnitDir = path.join(baseDir, 'systemd-no-sys-mismatch');
    mkdirSync(noSysMismatchUnitDir, { recursive: true });
    createV2TargetOrBundle(noSysMismatchHome, { cpampLog: path.join(baseDir, 'cpamp-no-sys-mm.log') });
    const noSysMismatchRes = spawnSync(
      '/bin/bash',
      [
        path.join(noSysMismatchHome, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        noSysMismatchHome,
        '--state-dir',
        path.join(baseDir, 'state-no-sys-mm'),
        '--unit-dir',
        noSysMismatchUnitDir,
        '--no-systemctl',
        '--confirm',
      ],
      {
        env: {
          ...baseEnv,
          CPAMP_SYSTEMCTL_BIN: noSysCtl.binPath,
          STUB_RECONCILE_MODE: 'mismatch',
        },
        encoding: 'utf8',
      }
    );
    assert.equal(noSysMismatchRes.status, 0, `no-sys mismatch stderr: ${noSysMismatchRes.stderr}`);
    assert.doesNotMatch(noSysMismatchRes.stdout, /Opening Upgrade-only UI/);
    assert.match(noSysMismatchRes.stdout, /Service start was skipped \(--no-systemctl\); start cpamp\.service before opening the Upgrade UI/);

    // Rollback in --no-systemctl mode skips systemctl and reports skipped state truthfully.
    const noSysRb = spawnSync(
      '/bin/bash',
      [
        path.join(noSysHome, 'cpampctl'),
        'migrate-from-v1',
        '--state-dir',
        noSysState,
        '--home',
        noSysHome,
        '--no-systemctl',
        '--rollback',
      ],
      {
        env: { ...baseEnv, CPAMP_SYSTEMCTL_BIN: noSysCtl.binPath },
        encoding: 'utf8',
      }
    );
    assert.equal(noSysRb.status, 0, `no-sys rb stderr: ${noSysRb.stderr}`);
    assert.equal(noSysCtl.readLog().length, 0);
    assert.doesNotMatch(noSysRb.stdout, /v2 service \(cpamp\.service\): stopped and disabled/);
    assert.doesNotMatch(noSysRb.stdout, /1\.x service \(cpa-manager-plus\.service\): restored and started/);
    assert.match(noSysRb.stdout, /Rollback state recorded \(--no-systemctl; systemd lifecycle calls skipped\)/);
    assert.match(noSysRb.stdout, /NOT stopped or disabled via systemctl/);
    assert.match(noSysRb.stdout, /prior state not observed during migration/);
    assert.doesNotMatch(noSysRb.stdout, /originally recorded inactive/);
    assert.match(readFileSync(path.join(noSysState, 'manifest'), 'utf8'), /^phase\trolled-back$/m);
    assert.equal(existsSync(path.join(noSysState, '.lock')), false, 'rollback must release .lock before clearing trap');

    // Also verify --no-systemctl --rollback on an active-recorded manifest reports manual start instruction
    // and a legacy false-recorded manifest still reports originally recorded inactive.
    const activeManifestState = path.join(baseDir, 'state-no-sys-active');
    mkdirSync(activeManifestState, { recursive: true });
    writeFileSync(
      path.join(activeManifestState, 'manifest'),
      readFileSync(path.join(noSysState, 'manifest'), 'utf8')
        .replace(/^phase\trolled-back$/m, 'phase\tdeployed')
        .replace(/^from_service_was_active\tunknown$/m, 'from_service_was_active\ttrue')
        .replace(/^from_service_was_enabled\tunknown$/m, 'from_service_was_enabled\ttrue'),
      { mode: 0o600 }
    );
    const noSysActiveRb = spawnSync(
      '/bin/bash',
      [
        path.join(noSysHome, 'cpampctl'),
        'migrate-from-v1',
        '--state-dir',
        activeManifestState,
        '--home',
        noSysHome,
        '--no-systemctl',
        '--rollback',
      ],
      {
        env: { ...baseEnv, CPAMP_SYSTEMCTL_BIN: noSysCtl.binPath },
        encoding: 'utf8',
      }
    );
    assert.equal(noSysActiveRb.status, 0, `no-sys active rb stderr: ${noSysActiveRb.stderr}`);
    assert.equal(noSysCtl.readLog().length, 0);
    assert.match(noSysActiveRb.stdout, /NOT restored or started via systemctl/);
    assert.equal(existsSync(path.join(activeManifestState, '.lock')), false);

    // End-to-end custom CPAMP_RUN_DIR migration -> rollback WITHOUT manually editing cpamp.env:
    // manifest records target_run_dir; rollback passes that exact CPAMP_RUN_DIR to direct stop and fails closed on stop failure.
    const customRunHome = path.join(baseDir, 'v2-custom-run-e2e');
    const customRunData = path.join(baseDir, 'data-custom-run-e2e');
    const customRunDir = path.join(baseDir, 'run-custom-run-e2e');
    const customRunState = path.join(baseDir, 'state-custom-run-e2e');
    const customRunUnitDir = path.join(baseDir, 'systemd-custom-run-e2e');
    mkdirSync(customRunUnitDir, { recursive: true });
    createV2TargetOrBundle(customRunHome, { cpampLog: path.join(baseDir, 'cpamp-custom-run-e2e.log') });
    const customRunMig = spawnSync(
      '/bin/bash',
      [
        path.join(customRunHome, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        customRunHome,
        '--state-dir',
        customRunState,
        '--unit-dir',
        customRunUnitDir,
        '--no-systemctl',
        '--confirm',
      ],
      {
        env: {
          ...baseEnv,
          CPAMP_SYSTEMCTL_BIN: noSysCtl.binPath,
          USAGE_DATA_DIR: customRunData,
          CPAMP_RUN_DIR: customRunDir,
        },
        encoding: 'utf8',
      }
    );
    assert.equal(customRunMig.status, 0, `custom-run migration stderr: ${customRunMig.stderr}`);
    const customRunManifest = readFileSync(path.join(customRunState, 'manifest'), 'utf8');
    assert.match(customRunManifest, new RegExp(`^target_run_dir\\t${customRunDir}$`, 'm'));
    assert.doesNotMatch(readFileSync(path.join(customRunHome, 'cpamp.env'), 'utf8'), /^CPAMP_RUN_DIR=/m);
    mkdirSync(customRunDir, { recursive: true });
    const customStopLog = path.join(baseDir, 'custom-run-stop.log');
    const origCtlCopy = path.join(baseDir, 'custom-run-orig-cpampctl');
    writeFileSync(origCtlCopy, readFileSync(path.join(customRunHome, 'cpampctl')), { mode: 0o755 });
    writeFileSync(
      path.join(customRunHome, 'cpampctl'),
      `#!/bin/sh\nprintf '%s|%s|%s\\n' "$CPAMP_HOME" "$USAGE_DATA_DIR" "$CPAMP_RUN_DIR" >> "${customStopLog}"\nexit 1\n`,
      { mode: 0o755 }
    );
    const customRunRbFail = spawnSync(
      '/bin/bash',
      [
        origCtlCopy,
        'migrate-from-v1',
        '--state-dir',
        customRunState,
        '--home',
        customRunHome,
        '--no-systemctl',
        '--rollback',
      ],
      {
        env: { ...baseEnv, CPAMP_SYSTEMCTL_BIN: noSysCtl.binPath },
        encoding: 'utf8',
      }
    );
    assert.notEqual(customRunRbFail.status, 0);
    assert.match(customRunRbFail.stderr, /Rollback failed: could not stop direct v2 launcher/);
    assert.match(readFileSync(customStopLog, 'utf8'), new RegExp(`${customRunHome}\\|${customRunData}\\|${customRunDir}`));
    assert.match(readFileSync(path.join(customRunState, 'manifest'), 'utf8'), /^phase\tdeployed$/m);
    assert.equal(existsSync(path.join(customRunState, '.lock')), false);
    // Once stop succeeds, rollback marks rolled-back cleanly and removes .lock.
    writeFileSync(
      path.join(customRunHome, 'cpampctl'),
      `#!/bin/sh\nprintf 'ok:%s\\n' "$CPAMP_RUN_DIR" >> "${customStopLog}"\nexit 0\n`,
      { mode: 0o755 }
    );
    const customRunRbOk = spawnSync(
      '/bin/bash',
      [
        origCtlCopy,
        'migrate-from-v1',
        '--state-dir',
        customRunState,
        '--home',
        customRunHome,
        '--no-systemctl',
        '--rollback',
      ],
      {
        env: { ...baseEnv, CPAMP_SYSTEMCTL_BIN: noSysCtl.binPath },
        encoding: 'utf8',
      }
    );
    assert.equal(customRunRbOk.status, 0, `custom-run rb ok stderr: ${customRunRbOk.stderr}`);
    assert.match(readFileSync(customStopLog, 'utf8'), new RegExp(`ok:${customRunDir}`));
    assert.match(readFileSync(path.join(customRunState, 'manifest'), 'utf8'), /^phase\trolled-back$/m);
    assert.equal(existsSync(path.join(customRunState, '.lock')), false);
    // 3. Pre-staging failure from external unpacked bundle uses the invoked bundle script path in rollback command.
    const extBundle = path.join(baseDir, 'ext-bundle');
    const extEmptyTarget = path.join(baseDir, 'ext-empty-target');
    createV2TargetOrBundle(extBundle, { cpampLog: path.join(baseDir, 'cpamp-ext-fail.log') });
    const extFailRes = spawnSync(
      '/bin/bash',
      [
        path.join(extBundle, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        extEmptyTarget,
        '--state-dir',
        path.join(baseDir, 'state-ext-fail'),
        '--unit-dir',
        noSysUnitDir,
        '--confirm',
      ],
      {
        env: {
          ...baseEnv,
          CPAMP_SYSTEMCTL_BIN: customCtl.binPath,
          STUB_RUN_FAIL: '1',
        },
        encoding: 'utf8',
      }
    );
    assert.notEqual(extFailRes.status, 0);
    assert.match(
      extFailRes.stderr,
      new RegExp(
        `Restore via: sudo '${path.join(extBundle, 'cpampctl')}' migrate-from-v1 --state-dir '.*state-ext-fail' --home '${extEmptyTarget}' --rollback`
      )
    );
  });

  it('keeps preflight --json parsing intact when cpamp emits progress lines to stderr', () => {
    const work = makeTempDir('cpamp-migrate-stderr-progress-');
    const fromHome = path.join(work, 'legacy');
    const v2Home = path.join(work, 'v2');
    const stateDir = path.join(work, 'state');
    const systemdDir = path.join(work, 'systemd');
    const fromDataDir = path.join(fromHome, 'data');
    mkdirSync(fromDataDir, { recursive: true });
    mkdirSync(path.join(v2Home, 'bin'), { recursive: true });
    mkdirSync(systemdDir, { recursive: true });

    writeFileSync(path.join(fromDataDir, 'usage.sqlite'), 'sqlite-source', { mode: 0o600 });
    writeFileSync(path.join(fromDataDir, 'data.key'), '0123456789abcdef0123456789abcdef', { mode: 0o600 });
    writeFileSync(path.join(fromHome, '.env'), 'CPAMP_DATA_DIR=' + fromDataDir + '\n');
    writeFileSync(path.join(v2Home, 'cpampctl'), readFileSync(ctlScript, 'utf8'), { mode: 0o755 });
    writeFileSync(path.join(v2Home, 'bin', 'cpamp-native-launcher'), '#!/usr/bin/env bash\nexit 0\n', { mode: 0o755 });
    writeFileSync(path.join(v2Home, 'bin', 'cpamp-runtime-supervisor'), '#!/usr/bin/env bash\nexit 0\n', { mode: 0o755 });
    writeFileSync(path.join(v2Home, 'bin', 'cpamp-ingress'), '#!/usr/bin/env bash\nexit 0\n', { mode: 0o755 });
    writeFileSync(path.join(v2Home, 'bin', 'cli-proxy-api'), '#!/usr/bin/env bash\nexit 0\n', { mode: 0o755 });
    writeFileSync(
      path.join(v2Home, 'bin', 'cpamp'),
      `#!/usr/bin/env bash
set -euo pipefail
if [[ "$1" == "upgrade" && "$2" == "preflight" ]]; then
  echo "[Upgrade] Preflight: fingerprinting source data..." >&2
  echo "[Upgrade] Preflight: fingerprinting source data: 1.00 GiB processed · stage 10s · total 10s" >&2
  if [[ "\${FAKE_BLOCK_PREFLIGHT:-0}" == "1" ]]; then
    echo '{"ready":false,"blocked":["upgrade_source_version_unsupported"],"unexpectedTables":["custom_tbl"],"checks":[{"name":"source_version","status":"blocked","code":"upgrade_source_version_unsupported","detail":"unsupported custom table"}]}'
    exit 1
  fi
  echo '{"ready":true,"blocked":[],"checks":[]}'
  exit 0
fi
if [[ "$1" == "upgrade" && "$2" == "run" ]]; then
  echo "[Upgrade] Backup: copying source files into bundle..." >&2
  exit 0
fi
if [[ "$1" == "upgrade" && "$2" == "reconcile" ]]; then
  echo "[Upgrade] Reconcile: comparing source and v2 databases..." >&2
  echo '{"preflight":{"ready":true},"report":{"recorded":true,"stage":"reconcile","unacknowledgedDays":[]}}'
  exit 0
fi
exit 0
`,
      { mode: 0o755 }
    );

    const blockedRes = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
        '--unit-dir',
        systemdDir,
        '--no-systemctl',
        '--confirm',
      ],
      {
        env: {
          ...process.env,
          CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE: '1',
          FAKE_BLOCK_PREFLIGHT: '1',
        },
        encoding: 'utf8',
      }
    );
    assert.notEqual(blockedRes.status, 0);
    assert.match(blockedRes.stderr, /\[Upgrade\] Preflight: fingerprinting source data/);
    assert.match(blockedRes.stderr, /Preflight blocked codes:.*upgrade_source_version_unsupported/);
    assert.match(blockedRes.stderr, /Unexpected tables \(outside verified v1\.14\.x\):.*custom_tbl/);

    const okRes = spawnSync(
      'bash',
      [
        path.join(v2Home, 'cpampctl'),
        'migrate-from-v1',
        '--from-home',
        fromHome,
        '--home',
        v2Home,
        '--state-dir',
        stateDir,
        '--unit-dir',
        systemdDir,
        '--no-systemctl',
        '--confirm',
      ],
      {
        env: {
          ...process.env,
          CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE: '1',
        },
        encoding: 'utf8',
      }
    );
    assert.equal(okRes.status, 0, `expected ok migration with stderr progress, got stderr:\n${okRes.stderr}`);
    assert.match(okRes.stderr, /\[Upgrade\] Preflight: fingerprinting source data/);
    assert.match(okRes.stderr, /\[Upgrade\] Reconcile: comparing source and v2 databases/);
  });
});
