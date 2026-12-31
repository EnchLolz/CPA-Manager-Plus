import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { execFileSync, spawnSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const REPO_ROOT = path.resolve(__dirname, '..', '..');
const CPAMPCTL_SRC = path.join(REPO_ROOT, 'bin', 'native', 'cpampctl.sh');
const USER_MODE_SRC = path.join(REPO_ROOT, 'bin', 'native', 'cpamp-user-mode.sh');
const LAUNCHER_SRC = path.join(REPO_ROOT, 'bin', 'native', 'cpamp-native-launcher');

function makeTempDir(prefix) {
  return fs.mkdtempSync(path.join(os.tmpdir(), prefix));
}

function writeExecutable(filePath, content) {
  fs.mkdirSync(path.dirname(filePath), { recursive: true });
  fs.writeFileSync(filePath, content, { mode: 0o755 });
  fs.chmodSync(filePath, 0o755);
}

function setupMockUserBundle(dir, opts = {}) {
  fs.mkdirSync(path.join(dir, 'bin'), { recursive: true });
  fs.copyFileSync(CPAMPCTL_SRC, path.join(dir, 'cpampctl'));
  fs.chmodSync(path.join(dir, 'cpampctl'), 0o755);
  fs.copyFileSync(USER_MODE_SRC, path.join(dir, 'bin', 'cpamp-user-mode.sh'));
  fs.chmodSync(path.join(dir, 'bin', 'cpamp-user-mode.sh'), 0o755);
  fs.copyFileSync(LAUNCHER_SRC, path.join(dir, 'bin', 'cpamp-native-launcher'));
  fs.chmodSync(path.join(dir, 'bin', 'cpamp-native-launcher'), 0o755);
  fs.writeFileSync(path.join(dir, 'VERSION'), (opts.version || '2.0.1') + '\n', { mode: 0o644 });

  // Stub manager binary
  writeExecutable(
    path.join(dir, 'bin', 'cpamp'),
    opts.managerScript ||
      `#!/usr/bin/env bash
case "$1" in
  --version|version|--help)
    echo "cpamp ${opts.version || '2.0.1'}"
    exit 0
    ;;
  initialize)
    mkdir -p "$(dirname "$USAGE_DB_PATH")"
    echo "seeded-db" > "$USAGE_DB_PATH"
    echo "seeded-key" > "$CPA_MANAGER_DATA_KEY_PATH"
    echo "Bootstrap URL: \${CPAMP_PUBLIC_ORIGIN}/.well-known/cpamp-bootstrap#claim=test-claim-123"
    exit 0
    ;;
  access)
    echo "ACCESS_OK profile=\${CPAMP_DEPLOYMENT_PROFILE} req=\${CPAMP_INGRESS_CONTROL_REQUIRE_TOKEN} token_file=\${CPAMP_INGRESS_CONTROL_TOKEN_FILE} env_token=\${CPAMP_INGRESS_CONTROL_TOKEN:-EMPTY} args=$*"
    exit 0
    ;;
  upgrade)
    sub="$2"; shift 2
    case "$sub" in
      preflight)
        echo "preflight: ready=true"
        exit 0
        ;;
      rollback-check)
        echo '{"stage":"complete","v1_events":3,"v1_tokens":360,"v2_events":4,"v2_tokens":377,"new_v2_events":1,"new_v2_tokens":17,"has_new_v2_usage":true}'
        exit 0
        ;;
      rollback)
        echo "rollback plan prepared"
        exit 0
        ;;
    esac
    ;;
esac
exit 0
`
  );

  // Stub ingress binary
  writeExecutable(
    path.join(dir, 'bin', 'cpamp-ingress'),
    opts.ingressScript ||
      `#!/usr/bin/env bash
if [ "$1" = "--version" ] || [ "$1" = "version" ] || [ "$1" = "--help" ] || [ "$1" = "-h" ]; then
  echo "cpamp-ingress"
  exit 0
fi
sleep 30
`
  );

  // Stub Go launcher binary that exercises user-config-check and native-user lifecycle
  writeExecutable(
    path.join(dir, 'bin', 'cpamp-launcher'),
    opts.launcherScript ||
      `#!/usr/bin/env bash
if [ "$1" = "user-config-check" ]; then
  exit 0
fi
if [ "$1" = "--mode=native-user" ]; then
  home="\${2#--home=}"
  run_dir="\${home}/run"
  mkdir -p "\${run_dir}"
  start_marker() {
    if [ -r "/proc/$1/stat" ]; then
      awk '{ idx=match($0, /\\)[^)]*$/); rest=substr($0, idx+2); split(rest,f,/[[:space:]]+/); print f[20]; exit }' "/proc/$1/stat"
    else
      ps -o lstart= -p "$1" | sed 's/^[[:space:]]*//;s/[[:space:]]*$//'
    fi
  }
  sleep 60 &
  m_pid=$!
  sleep 60 &
  i_pid=$!
  printf 'pid=%s\\nstart=%s\\nbinary=cpamp-launcher\\ncommand=cpamp-launcher --mode=native-user --home=%s\\n' "$$" "$(start_marker $$)" "\${home}" > "\${run_dir}/cpamp.pid"
  printf 'pid=%s\\nstart=%s\\nbinary=cpamp\\ncommand=cpamp\\n' "\${m_pid}" "$(start_marker \${m_pid})" > "\${run_dir}/manager.pid"
  printf 'pid=%s\\nstart=%s\\nbinary=cpamp-ingress\\ncommand=cpamp-ingress\\n' "\${i_pid}" "$(start_marker \${i_pid})" > "\${run_dir}/ingress.pid"
  printf 'test-instance-token\\n' > "\${run_dir}/ingress-control.token"
  chmod 0600 "\${run_dir}/ingress-control.token"
  printf 'mode=user-external\\n' > "\${run_dir}/launcher.ready"
  trap 'rm -f "\${run_dir}/launcher.ready" "\${run_dir}/cpamp.pid" "\${run_dir}/manager.pid" "\${run_dir}/ingress.pid" "\${run_dir}/ingress-control.token"; kill "\${m_pid}" "\${i_pid}" 2>/dev/null || true; exit 0' TERM INT
  while true; do sleep 1; done
fi
exit 1
`
  );
}

function runCtl(homeDir, args, extraEnv = {}) {
  return spawnSync(path.join(homeDir, 'cpampctl'), args, {
    cwd: homeDir,
    encoding: 'utf8',
    env: {
      ...process.env,
      CPAMP_USER_MODE_ALLOW_NON_LINUX_TEST: '1',
      ...extraEnv,
    },
  });
}

test('cpamp-native-launcher refuses to run on a user-mode instance', () => {
  const dir = makeTempDir('cpamp-um-guard-');
  try {
    setupMockUserBundle(dir);
    fs.writeFileSync(path.join(dir, '.cpamp-user-mode-instance'), 'deployment_mode=user-external\n', { mode: 0o600 });
    const res = spawnSync(path.join(dir, 'bin', 'cpamp-native-launcher'), [], {
      cwd: dir,
      encoding: 'utf8',
      env: { ...process.env, CPAMP_HOME: dir },
    });
    assert.notEqual(res.status, 0);
    assert.match(res.stderr, /Refusing to start system 3-process launcher for user-mode instance/);
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

test('missing .cpamp-user-mode.json with marker fails closed and never falls back to system mode', () => {
  const dir = makeTempDir('cpamp-um-corrupt-');
  try {
    setupMockUserBundle(dir);
    fs.writeFileSync(path.join(dir, '.cpamp-user-mode-instance'), 'deployment_mode=user-external\n', { mode: 0o600 });
    const res = runCtl(dir, ['status']);
    assert.notEqual(res.status, 0);
    assert.match(res.stderr, /Refusing to fall back to system mode/);
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

test('install --user-mode rejects existing system slot state or runtime-supervisor conflict', () => {
  const dir = makeTempDir('cpamp-um-sysconflict-');
  try {
    setupMockUserBundle(dir);
    fs.mkdirSync(path.join(dir, 'data', 'runtime', 'cpamp'), { recursive: true });
    fs.writeFileSync(path.join(dir, 'data', 'runtime', 'cpamp', 'slot-state.json'), '{"state":"trial"}');
    const res = runCtl(dir, ['install', '--user-mode', '--no-start']);
    assert.notEqual(res.status, 0);
    assert.match(res.stderr, /contains system\/3-process runtime or slot state/);
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

test('install --user-mode rejects conflicting CPAMP_RUNTIME_URL environment variable', () => {
  const dir = makeTempDir('cpamp-um-envconflict-');
  try {
    setupMockUserBundle(dir);
    const res = runCtl(dir, ['install', '--user-mode', '--no-start'], {
      CPAMP_RUNTIME_URL: 'http://127.0.0.1:18318',
    });
    assert.notEqual(res.status, 0);
    assert.match(res.stderr, /conflicting embedded\/slot variable CPAMP_RUNTIME_URL/);
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

test('install --user-mode --no-start persists 0600 config, initializes store, and refuses overwrite', () => {
  const dir = makeTempDir('cpamp-um-install-');
  try {
    setupMockUserBundle(dir);
    const res = runCtl(dir, [
      'install',
      '--user-mode',
      '--no-start',
      '--http-addr', '127.0.0.1:28317',
      '--manager-addr', '127.0.0.1:28319',
      '--ingress-control-addr', '127.0.0.1:28320',
    ]);
    assert.equal(res.status, 0, res.stderr);
    assert.match(res.stdout, /Bootstrap URL: http:\/\/127\.0\.0\.1:28317\/\.well-known\/cpamp-bootstrap#claim=/);

    const cfgPath = path.join(dir, '.cpamp-user-mode.json');
    const st = fs.statSync(cfgPath);
    assert.equal(st.mode & 0o077, 0, 'config file must be 0600');
    const cfg = JSON.parse(fs.readFileSync(cfgPath, 'utf8'));
    assert.equal(cfg.deployment_mode, 'user-external');
    assert.equal(cfg.owner_uid, process.getuid());
    assert.equal(cfg.http_addr, '127.0.0.1:28317');

    // Second install must refuse to overwrite existing instance.
    const res2 = runCtl(dir, ['install', '--user-mode', '--no-start']);
    assert.notEqual(res2.status, 0);
    assert.match(res2.stderr, /already configured as a user-mode instance/);
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

test('access show unsets ambient CPAMP_INGRESS_CONTROL_TOKEN and rejects target override flags', () => {
  const dir = makeTempDir('cpamp-um-access-');
  try {
    setupMockUserBundle(dir);
    const inst = runCtl(dir, ['install', '--user-mode', '--no-start']);
    assert.equal(inst.status, 0, inst.stderr);

    // Without active token file, access show fails closed.
    const noTok = runCtl(dir, ['access', 'show']);
    assert.notEqual(noTok.status, 0);
    assert.match(noTok.stderr, /control token is missing/);

    // With token file present, ambient CPAMP_INGRESS_CONTROL_TOKEN is stripped.
    fs.writeFileSync(path.join(dir, 'run', 'ingress-control.token'), 'inst-tok\n', { mode: 0o600 });
    const ok = runCtl(dir, ['access', 'show'], { CPAMP_INGRESS_CONTROL_TOKEN: 'wrong-ambient-token' });
    assert.equal(ok.status, 0, ok.stderr);
    assert.match(ok.stdout, /env_token=EMPTY/);
    assert.match(ok.stdout, /profile=linux-user-external/);

    // Overriding --ingress-control-url must be refused.
    const badOverride = runCtl(dir, ['access', 'show', '--ingress-control-url', 'http://127.0.0.1:9999']);
    assert.notEqual(badOverride.status, 0);
    assert.match(badOverride.stderr, /Refusing override flag/);
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

test('migrate-from-v1 --user-mode --dry-run is strictly read-only and --rollback gates new v2 usage', () => {
  const legacyDir = makeTempDir('cpamp-um-v1src-');
  const v2Dir = makeTempDir('cpamp-um-v2dst-');
  try {
    setupMockUserBundle(v2Dir);
    fs.writeFileSync(path.join(legacyDir, 'usage.sqlite'), 'v1-db');
    fs.writeFileSync(path.join(legacyDir, 'data.key'), 'v1-key');

    // Dry-run must NOT create .cpamp-user-mode.json or data/usage.sqlite.
    const dry = runCtl(v2Dir, ['migrate-from-v1', '--user-mode', '--dry-run', '--legacy', legacyDir]);
    assert.equal(dry.status, 0, dry.stderr);
    assert.match(dry.stdout, /Dry-Run \(read-only\)/);
    assert.equal(fs.existsSync(path.join(v2Dir, '.cpamp-user-mode.json')), false);

    // Install user-mode instance so rollback check can inspect v2 usage delta.
    const inst = runCtl(v2Dir, ['install', '--user-mode', '--no-start']);
    assert.equal(inst.status, 0, inst.stderr);

    // Missing migration backup bundle manifest must be refused before rollback.
    const rbNoManifest = runCtl(v2Dir, ['migrate-from-v1', '--user-mode', '--rollback', '--dry-run', '--legacy', legacyDir]);
    assert.notEqual(rbNoManifest.status, 0);
    assert.match(rbNoManifest.stderr, /manifest\.json.*missing/i);

    // Seed verified backup bundle manifest and verify rollback dry-run warns about +1 event / +17 tokens.
    fs.mkdirSync(path.join(v2Dir, 'backups', 'v1-migration'), { recursive: true, mode: 0o700 });
    fs.writeFileSync(path.join(v2Dir, 'backups', 'v1-migration', 'manifest.json'), '{"version":1}\n');

    const rbDry = runCtl(v2Dir, ['migrate-from-v1', '--user-mode', '--dry-run', '--rollback', '--legacy', legacyDir]);
    assert.equal(rbDry.status, 0, rbDry.stderr);
    assert.match(rbDry.stdout, /\+1 new usage events \(\+17 tokens\)/);

    // Rollback without --acknowledge-v2-usage refuses.
    const rbBlocked = runCtl(v2Dir, ['migrate-from-v1', '--user-mode', '--rollback', '--legacy', legacyDir]);
    assert.notEqual(rbBlocked.status, 0);
    assert.match(rbBlocked.stderr, /--acknowledge-v2-usage/);

    // Rollback with --acknowledge-v2-usage preserves full v2 pre-rollback backup.
    const rbOk = runCtl(v2Dir, ['migrate-from-v1', '--user-mode', '--rollback', '--acknowledge-v2-usage', '--legacy', legacyDir]);
    assert.equal(rbOk.status, 0, rbOk.stderr);
    assert.match(rbOk.stdout, /v2 pre-rollback backup preserved at:/);
    const backupEntries = fs.readdirSync(path.join(v2Dir, 'backups')).filter((n) => n.startsWith('v2-pre-rollback-'));
    assert.equal(backupEntries.length, 1);
  } finally {
    fs.rmSync(legacyDir, { recursive: true, force: true });
    fs.rmSync(v2Dir, { recursive: true, force: true });
  }
});

test('upgrade --user-mode replaces programs while preserving stopped state, config, data, and blocks downgrade after WAL mutation', () => {
  const homeDir = makeTempDir('cpamp-um-upg-');
  const pkgDir = makeTempDir('cpamp-um-pkg-');
  const badPkgDir = makeTempDir('cpamp-um-badpkg-');
  try {
    setupMockUserBundle(homeDir, { version: '2.0.1' });
    const inst = runCtl(homeDir, ['install', '--user-mode', '--no-start']);
    assert.equal(inst.status, 0, inst.stderr);

    // Build candidate package v2.0.2 as tar.gz archive.
    setupMockUserBundle(pkgDir, { version: '2.0.2' });
    const archivePath = path.join(os.tmpdir(), `cpamp-upg-${Date.now()}.tar.gz`);
    execFileSync('tar', ['-czf', archivePath, '-C', pkgDir, '.']);

    // Dry-run does not modify VERSION.
    const dry = runCtl(homeDir, ['upgrade', '--user-mode', '--dry-run', '--package', archivePath]);
    assert.equal(dry.status, 0, dry.stderr);
    assert.equal(fs.readFileSync(path.join(homeDir, 'VERSION'), 'utf8').trim(), '2.0.1');

    // Real upgrade on stopped instance upgrades VERSION, keeps stopped state, preserves data and config.
    const upg = runCtl(homeDir, ['upgrade', '--user-mode', '--package', archivePath]);
    assert.equal(upg.status, 0, upg.stderr);
    assert.equal(fs.readFileSync(path.join(homeDir, 'VERSION'), 'utf8').trim(), '2.0.2');
    assert.equal(fs.readFileSync(path.join(homeDir, 'data', 'usage.sqlite'), 'utf8').trim(), 'seeded-db');
    assert.match(upg.stdout, /State preserved:\s+stopped/);

    // Verify failure recovery forbids binary-only downgrade if WAL was mutated by failed new binary.
    setupMockUserBundle(badPkgDir, {
      version: '2.1.0',
      launcherScript: `#!/usr/bin/env bash
if [ "$1" = "user-config-check" ]; then exit 0; fi
if [ "$1" = "--mode=native-user" ]; then
  home="\${2#--home=}"
  echo "migrated-wal-bytes" > "\${home}/data/usage.sqlite-wal"
  exit 1
fi
exit 1
`,
    });

    // Test upgrade without --user-mode is refused on a user-mode instance.
    const missingFlag = runCtl(homeDir, ['upgrade', '--package', badPkgDir]);
    assert.notEqual(missingFlag.status, 0);
    assert.match(missingFlag.stderr, /Refusing system upgrade; pass --user-mode explicitly/);

    // Downgrade package (older semver) must be refused before stopping or mutating files.
    const oldPkgDir = fs.mkdtempSync(path.join(os.tmpdir(), 'cpamp-um-old-'));
    try {
      setupMockUserBundle(oldPkgDir, { version: '2.0.1' });
      const downgrade = runCtl(homeDir, ['upgrade', '--user-mode', '--package', oldPkgDir]);
      assert.notEqual(downgrade.status, 0);
      assert.match(downgrade.stderr, /Cannot replace 2\.0\.2 with 2\.0\.1/);
    } finally {
      fs.rmSync(oldPkgDir, { recursive: true, force: true });
    }

    // Verify single-dash flag overrides are rejected in access show.
    const singleDash = runCtl(homeDir, ['access', 'show', '-db-path=/tmp/other.sqlite']);
    assert.notEqual(singleDash.status, 0);
    assert.match(singleDash.stderr, /Refusing override flag|control token is missing/);

    // Verify conflicting migrate-from-v1 flags (--dry-run --confirm / --confirm --rollback) are rejected.
    const conflict1 = runCtl(homeDir, ['migrate-from-v1', '--user-mode', '--dry-run', '--confirm', '--legacy', pkgDir]);
    assert.notEqual(conflict1.status, 0);
    assert.match(conflict1.stderr, /Conflicting flags/);
    const conflict2 = runCtl(homeDir, ['migrate-from-v1', '--user-mode', '--confirm', '--rollback', '--legacy', pkgDir]);
    assert.notEqual(conflict2.status, 0);
    assert.match(conflict2.stderr, /Conflicting flags/);

    // Actually start a controllable v2.0.2 stub launcher + real manager/ingress child scripts,
    // then upgrade to badPkgDir which mutates WAL and fails startup.
    fs.writeFileSync(
      path.join(homeDir, 'bin', 'cpamp'),
      `#!/usr/bin/env bash
if [ "$1" = "--version" ]; then echo "2.0.2"; exit 0; fi
if [ "$1" = "serve-stub" ]; then trap 'exit 0' TERM INT; while true; do sleep 0.2; done; fi
exit 0
`,
      { mode: 0o755 },
    );
    fs.writeFileSync(
      path.join(homeDir, 'bin', 'cpamp-ingress'),
      `#!/usr/bin/env bash
if [ "$1" = "--version" ] || [ "$1" = "--help" ]; then echo "cpamp-ingress"; exit 0; fi
if [ "$1" = "serve-stub" ]; then trap 'exit 0' TERM INT; while true; do sleep 0.2; done; fi
exit 0
`,
      { mode: 0o755 },
    );
    const runningLauncher = `#!/usr/bin/env bash
if [ "$1" = "user-config-check" ]; then exit 0; fi
start_marker() {
  local p="$1"
  if [ -r "/proc/\${p}/stat" ]; then
    awk '{ idx=match($0,/\\)[^)]*$/); if (idx>0) { split(substr($0,idx+2),f,/[[:space:]]+/); print f[20]; exit } }' "/proc/\${p}/stat"
  else
    ps -o lstart= -p "\${p}" 2>/dev/null | sed 's/^[[:space:]]*//;s/[[:space:]]*$//'
  fi
}
home="\${2#--home=}"
if [ -n "$home" ] && [ -d "$home/run" ]; then
  "$home/bin/cpamp" serve-stub &
  mgr_pid=$!
  "$home/bin/cpamp-ingress" serve-stub &
  ing_pid=$!
  l_start="$(start_marker $$)"
  m_start="$(start_marker "$mgr_pid")"
  i_start="$(start_marker "$ing_pid")"
  printf 'pid=%s\nstart=%s\nbinary=%s\ncommand=%s\n' "$$" "$l_start" "$0" "$0 $*" > "$home/run/cpamp.pid"
  printf 'pid=%s\nstart=%s\nbinary=%s\ncommand=%s\n' "$mgr_pid" "$m_start" "$home/bin/cpamp" "$home/bin/cpamp serve-stub" > "$home/run/manager.pid"
  printf 'pid=%s\nstart=%s\nbinary=%s\ncommand=%s\n' "$ing_pid" "$i_start" "$home/bin/cpamp-ingress" "$home/bin/cpamp-ingress serve-stub" > "$home/run/ingress.pid"
  printf 'mode=user-external\n' > "$home/run/launcher.ready"
  trap 'kill "$mgr_pid" "$ing_pid" 2>/dev/null || true; wait "$mgr_pid" "$ing_pid" 2>/dev/null || true; rm -f "$home/run/cpamp.pid" "$home/run/manager.pid" "$home/run/ingress.pid" "$home/run/launcher.ready"; exit 0' TERM INT
  while true; do sleep 0.2; done
fi
`;
    fs.writeFileSync(path.join(homeDir, 'bin', 'cpamp-launcher'), runningLauncher, { mode: 0o755 });
    const started = runCtl(homeDir, ['start'], { CPAMP_STARTUP_TIMEOUT_SEC: '5' });
    assert.equal(started.status, 0, started.stderr);

    const badUpg = runCtl(homeDir, ['upgrade', '--user-mode', '--package', badPkgDir], {
      CPAMP_STARTUP_TIMEOUT_SEC: '3',
    });
    assert.notEqual(badUpg.status, 0, 'expected failed upgrade to exit non-zero');
    assert.match(badUpg.stderr, /Direct binary-only downgrade is FORBIDDEN/);
    // Must NOT have downgraded VERSION back to 2.0.2 because WAL was mutated.
    assert.equal(fs.readFileSync(path.join(homeDir, 'VERSION'), 'utf8').trim(), '2.1.0');

    fs.rmSync(archivePath, { force: true });
  } finally {
    fs.rmSync(homeDir, { recursive: true, force: true });
    fs.rmSync(pkgDir, { recursive: true, force: true });
    fs.rmSync(badPkgDir, { recursive: true, force: true });
  }
});
