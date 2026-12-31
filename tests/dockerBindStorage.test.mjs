import { spawnSync } from 'node:child_process';
import {
  chmodSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  realpathSync,
  rmSync,
  statSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterEach, describe, expect, it } from 'vitest';
import { parse as parseYaml } from 'yaml';

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const defaultComposePath = path.join(repoRoot, 'docker-compose.yml');
const bindComposePath = path.join(repoRoot, 'docker-compose.bind.yml');
const storageHelperPath = path.join(repoRoot, 'bin', 'cpamp-docker-storage.sh');
const architectureDocPath = path.join(repoRoot, 'docs', 'architecture', 'v2-host-bind-storage.md');

const tempRoots = [];
afterEach(() => {
  while (tempRoots.length > 0) {
    rmSync(tempRoots.pop(), { recursive: true, force: true });
  }
});

function expectBindStorageNotes(stdout) {
  expect(stdout).toContain('mounts at /data and holds usage.sqlite and data.key');
  expect(stdout).toContain('runtime/supervisor/destination/{config.yaml,auth/}');
  expect(stdout).toContain('runtime/gateway/{plugins/,data/}');
  expect(stdout).toMatch(/Host ls .*sudo\/root.*numeric container ownership.*0710\/0700/);
  expect(stdout).toContain('same -f files and --env-file (if used)');
  expect(stdout).toContain('original ports, networks, and project name');
}

const hasDockerComposeCli = () => {
  const probe = spawnSync('docker', ['compose', 'version'], {
    cwd: repoRoot,
    encoding: 'utf8',
  });
  return probe.status === 0;
};

function createFakeDockerHarness(initialState = {}) {
  const root = mkdtempSync(path.join(tmpdir(), 'cpamp-bind-storage-test-'));
  tempRoots.push(root);
  const binDir = path.join(root, 'bin');
  mkdirSync(binDir, { mode: 0o700 });
  const statePath = path.join(root, 'docker-state.json');
  const state = {
    images: {
      'seakee/cpamp:latest': { id: 'sha256:' + 'a'.repeat(64) },
    },
    volumes: {
      'cpamp-data': { exists: true },
    },
    containers: {},
    holdersByVolume: {},
    calls: [],
    failStorageCheck: '',
    unsupportedStorageCheckImages: [],
    failTar: false,
    execRealShTar: false,
    volumeTrees: {},
    failVolumePsOnCall: 0,
    volumePsCallCount: 0,
    injectHolderOnVolumePsCall: 0,
    ...initialState,
  };
  writeFileSync(statePath, JSON.stringify(state));

  const fakeDockerScript = `#!/usr/bin/env node
const fs = require('node:fs');
const args = process.argv.slice(2);
const statePath = process.env.CPAMP_FAKE_DOCKER_STATE;
const s = JSON.parse(fs.readFileSync(statePath, 'utf8'));
s.calls.push(args);
const save = () => fs.writeFileSync(statePath, JSON.stringify(s));
const out = (text = '') => { save(); process.stdout.write(text); process.exit(0); };
const fail = (msg = '', code = 1) => { save(); if (msg) process.stderr.write(msg + '\\n'); process.exit(code); };

function resolveContainer(ref) {
  return s.containers[ref] || Object.values(s.containers).find(c => c.id === ref || c.name === ref) || null;
}

if (args[0] === 'pull') {
  const img = args.at(-1);
  if (s.pullable && s.pullable[img]) {
    s.images[img] = s.pullable[img];
    out('Pulled ' + img + '\\n');
  }
  fail('Unknown image: ' + img);
}
if (args[0] === 'image' && args[1] === 'inspect') {
  const img = args.at(-1);
  if (!s.images[img]) fail('No such image: ' + img);
  out(s.images[img].id + '\\n');
}
if (args[0] === 'volume' && args[1] === 'inspect') {
  const vol = args.at(-1);
  if (!s.volumes[vol]) fail('No such volume: ' + vol);
  out(vol + '\\n');
}
if (args[0] === 'ps') {
  if (args.includes('--filter')) {
    const f = args[args.indexOf('--filter') + 1];
    if (f.startsWith('volume=')) {
      s.volumePsCallCount = (s.volumePsCallCount || 0) + 1;
      if (s.failVolumePsOnCall && s.volumePsCallCount === s.failVolumePsOnCall) {
        fail('Synthetic docker ps daemon failure on volume holder check');
      }
      if (s.injectHolderOnVolumePsCall && s.volumePsCallCount === s.injectHolderOnVolumePsCall) {
        out('f'.repeat(64) + '\\n');
      }
      const vol = f.slice('volume='.length);
      const holders = s.holdersByVolume[vol] || Object.values(s.containers)
        .filter(c => c.running && c.mounts.some(m => m.type === 'volume' && (m.name === vol || m.src === vol)))
        .map(c => c.id);
      out(holders.join('\\n') + (holders.length ? '\\n' : ''));
    }
    if (f === 'label=com.docker.compose.service=cpamp') {
      const ids = Object.values(s.containers)
        .filter(c => c.labels && c.labels['com.docker.compose.service'] === 'cpamp')
        .map(c => c.id);
      out(ids.join('\\n') + (ids.length ? '\\n' : ''));
    }
  }
  out('');
}
if (args[0] === 'inspect') {
  const fmt = args[args.indexOf('--format') + 1];
  const ref = args.at(-1);
  const c = resolveContainer(ref);
  if (!c) fail('No such container: ' + ref);
  if (fmt === '{{.Id}}') out(c.id + '\\n');
  if (fmt === '{{.State.Running}}') out(String(c.running) + '\\n');
  if (fmt === '{{.HostConfig.RestartPolicy.Name}}') out((c.restartPolicy || 'no') + '\\n');
  if (fmt === '{{.Image}}') out(c.image + '\\n');
  if (fmt.includes('.Mounts')) {
    const lines = c.mounts.map(m => [m.type, m.name || '', m.dst, String(m.rw !== false), m.src || ''].join('|'));
    out(lines.join('\\n') + (lines.length ? '\\n' : ''));
  }
  fail('Unsupported inspect format: ' + fmt);
}
if (args[0] === 'update') {
  const ref = args.at(-1);
  const c = resolveContainer(ref);
  if (!c) fail('No such container: ' + ref);
  const ri = args.indexOf('--restart');
  if (ri >= 0) c.restartPolicy = args[ri + 1];
  out(c.id + '\\n');
}
if (args[0] === 'stop') {
  const ref = args.at(-1);
  const c = resolveContainer(ref);
  if (!c) fail('No such container: ' + ref);
  c.running = false;
  if (s.foreignOnStop) {
    fs.writeFileSync(s.foreignOnStop + '/.foreign', 'keep-hidden');
    fs.mkdirSync(s.foreignOnStop + '/unrelated');
    fs.writeFileSync(s.foreignOnStop + '/unrelated/config', 'keep-nested');
  }
  out(c.id + '\\n');
}
if (args[0] === 'start') {
  const ref = args.at(-1);
  const c = resolveContainer(ref);
  if (!c) fail('No such container: ' + ref);
  c.running = true;
  out(c.id + '\\n');
}
if (args[0] === 'exec') {
  const userIdx = args.indexOf('--user');
  if (userIdx < 0 || args[userIdx + 1] !== '10002:10002') throw new Error('Expected --user 10002:10002 on docker exec');
  const ref = args[userIdx + 2];
  const c = resolveContainer(ref);
  if (!c || !c.running) fail('No running container for exec: ' + ref);
  const cmdArgs = args.slice(userIdx + 3);
  if (
    cmdArgs[0] !== '/bin/sh' ||
    cmdArgs[1] !== '-ceu' ||
    cmdArgs.length !== 3 ||
    !cmdArgs[2].includes('[ ! -e /data/usage.sqlite ] && [ ! -L /data/usage.sqlite ]') ||
    !cmdArgs[2].includes('exec /usr/local/bin/cpamp upgrade status --json --db-path /data/usage.sqlite')
  ) {
    throw new Error('Unexpected docker exec command: ' + cmdArgs.join(' '));
  }
  if (s.missingUsageDatabase) {
    out(JSON.stringify({ recorded: false }) + '\\n');
  }
  if (s.failUpgradeStatus) fail(s.failUpgradeStatus);
  if (typeof s.rawUpgradeStatusJson === 'string') {
    out(s.rawUpgradeStatusJson + '\\n');
  }
  if (s.historicalBackfill !== undefined) {
    const statusBody = { recorded: true, ...(s.upgradeStatusExtra || {}), historicalBackfill: s.historicalBackfill };
    out(JSON.stringify(statusBody) + '\\n');
  }
  out(JSON.stringify({ recorded: false, ...(s.upgradeStatusExtra || {}) }) + '\\n');
}
if (args[0] === 'run') {
  if (!args.includes('--rm')) throw new Error('Expected --rm on docker run');
  if (!args.includes('--no-healthcheck')) throw new Error('Expected --no-healthcheck on helper docker run');
  const netIdx = args.indexOf('--network');
  if (netIdx < 0 || args[netIdx + 1] !== 'none') throw new Error('Expected --network none on helper docker run');
  const userIdx = args.indexOf('--user');
  if (userIdx < 0 || args[userIdx + 1] !== '0:0') throw new Error('Expected --user 0:0 on helper docker run');
  const entryIdx = args.indexOf('--entrypoint');
  const entry = entryIdx >= 0 ? args[entryIdx + 1] : '';
  const mounts = [];
  for (let i = 0; i < args.length; i++) {
    if (args[i] === '--mount') {
      const m = {};
      for (const part of args[i + 1].split(',')) {
        const eq = part.indexOf('=');
        if (eq > 0) m[part.slice(0, eq)] = part.slice(eq + 1);
        else if (part === 'readonly') m.readonly = true;
      }
      mounts.push(m);
    }
  }
  const runImg = args[entryIdx + 2];
  if (entry === '/usr/local/bin/cpamp-launcher') {
    if ((s.unsupportedStorageCheckImages || []).includes(runImg)) {
      fail('cpamp-launcher: unsupported launcher argument "storage-check"');
    }
    const dataMount = mounts.find(m => m.dst === '/data');
    if (!dataMount || dataMount.type !== 'bind' || dataMount.readonly) {
      throw new Error('storage-check requires RW /data bind mount');
    }
    const scArgs = args.slice(args.indexOf('storage-check') + 1);
    const promotion = scArgs.find(a => a.startsWith('--promote-migration-stage='));
    if (promotion) {
      const stage = dataMount.src + '/' + promotion.split('=')[1];
      if (fs.readdirSync(dataMount.src).length !== 1) fail('Unexpected foreign entry');
      for (const name of fs.readdirSync(stage + '/tree')) fs.renameSync(stage + '/tree/' + name, dataMount.src + '/' + name);
      fs.rmdirSync(stage + '/tree'); fs.rmdirSync(stage);
      if (s.failAfterPromote) fail('Post-promote check failed');
    }
    if (s.failStorageCheck) {
      const report = { ok: false, dataDir: '/data', error: s.failStorageCheck };
      save();
      process.stdout.write(JSON.stringify(report) + '\\n');
      process.stderr.write('Error: ' + s.failStorageCheck + '\\n');
      process.exit(1);
    }
    if (scArgs.includes('--require-empty') && fs.readdirSync(dataMount.src).length > 0) {
      fail('data directory /data is not empty');
    }
    const idFile = dataMount.src + '/.cpamp-storage-id';
    const expectIdx = scArgs.indexOf('--expect-storage-id');
    const expectId = expectIdx >= 0 ? scArgs[expectIdx + 1] : '';
    let id = fs.existsSync(idFile) ? fs.readFileSync(idFile, 'utf8').trim() : '';
    let initialized = false;
    if (scArgs.includes('--init-storage-id')) {
      if (id) {
        if (expectId && id !== expectId) fail('storage identity mismatch');
      } else {
        id = expectId || 'cpamp-storage-' + 'b'.repeat(32);
        fs.writeFileSync(idFile, id + '\\n', { mode: 0o644 });
        initialized = true;
      }
    } else if (expectId && id !== expectId) {
      fail('storage identity mismatch');
    }
    out(JSON.stringify({ ok: true, dataDir: '/data', storageId: id, storageIdInitialized: initialized }) + '\\n');
  }
  if (entry === '/bin/sh') {
    const cmd = args[args.indexOf('-ceu') + 1];
    const target = mounts.find(m => m.dst === '/dst');
    if (target && cmd.includes('mktemp -d .cpamp-migrate-staging-')) {
      if (fs.readdirSync(target.src).length) fail('Target no longer empty');
      const stage = fs.mkdtempSync(target.src + '/.cpamp-migrate-staging-');
      fs.mkdirSync(stage + '/tree');
      const st = fs.statSync(stage);
      out(stage.split('/').pop() + '|' + st.dev + ':' + st.ino);
    }
    if (target && cmd.includes('rm -rf -- "$1"')) {
      const stage = target.src + '/' + args.at(-2);
      const st = fs.statSync(stage);
      if (st.dev + ':' + st.ino !== args.at(-1)) fail('Stage identity changed');
      fs.rmSync(stage, {recursive: true});
      out('');
    }
    const dstMount = mounts.find(m => m.dst === '/dst-data');
    const srcData = mounts.find(m => m.dst === '/src-data');
    const splitRuntime = args.at(-1) === 'runtime';
    if (!dstMount && srcData && cmd.includes('/src-data/runtime')) {
      out('');
    }
    if (!dstMount && srcData && cmd.includes('/src-data/usage.sqlite')) {
      if (!srcData.readonly || srcData.type !== 'volume') {
        throw new Error('/src-data must be RO volume for backfill gate probe');
      }
      if (
        !cmd.includes('[ ! -e /src-data/usage.sqlite ] && [ ! -L /src-data/usage.sqlite ]') ||
        !cmd.includes('exec /usr/local/bin/cpamp upgrade status --json --db-path /src-data/usage.sqlite')
      ) {
        throw new Error('Unexpected /src-data/usage.sqlite probe script: ' + cmd);
      }
      if (s.missingUsageDatabase) {
        out(JSON.stringify({ recorded: false }) + '\\n');
      }
      if (s.failUpgradeStatus) fail(s.failUpgradeStatus);
      if (typeof s.rawUpgradeStatusJson === 'string') {
        out(s.rawUpgradeStatusJson + '\\n');
      }
      if (s.historicalBackfill !== undefined) {
        const statusBody = { recorded: true, ...(s.upgradeStatusExtra || {}), historicalBackfill: s.historicalBackfill };
        out(JSON.stringify(statusBody) + '\\n');
      }
      out(JSON.stringify({ recorded: false, ...(s.upgradeStatusExtra || {}) }) + '\\n');
    }
    if (!cmd.includes('--numeric-owner') || cmd.includes('-xpf')) {
      throw new Error('BusyBox tar must use --numeric-owner without -p: ' + cmd);
    }
    if (s.foreignDuringCopy) fs.writeFileSync(require('node:path').resolve(dstMount.src, '../..', '.foreign'), 'keep-copy');
    if (s.execRealShTar && srcData) {
      const { spawnSync: sp } = require('node:child_process');
      const srcDir = s.volumeTrees[srcData.src];
      const rewritten = cmd
        .replaceAll('/src-data', srcDir)
        .replaceAll('/dst-data', dstMount.src);
      const shEnv = { ...process.env };
      if (s.tarShimDir) shEnv.PATH = s.tarShimDir + ':' + shEnv.PATH;
      const shRes = sp('/bin/sh', ['-ceu', rewritten, 'sh', args.at(-1)], { encoding: 'utf8', env: shEnv });
      if (shRes.status !== 0) fail(shRes.stderr || 'tar pipeline exited ' + shRes.status, shRes.status || 1);
      out(shRes.stdout || '');
    }
    if (s.failTar) fail('Synthetic tar failure');
    if (srcData && !splitRuntime) {
      if (!srcData.readonly || srcData.type !== 'volume') throw new Error('/src-data must be RO volume');
      fs.writeFileSync(dstMount.src + '/usage.sqlite', 'copied-from-' + srcData.src);
    }
    if (splitRuntime) {
      if (!srcData.readonly || srcData.type !== 'volume') throw new Error('/src-data must be RO volume');
      fs.mkdirSync(dstMount.src + '/runtime', { recursive: true, mode: 0o711 });
      fs.writeFileSync(dstMount.src + '/runtime/slot.json', 'copied-from-' + srcData.src);
    }
    out('');
  }
  fail('Unexpected entrypoint: ' + entry);
}
fail('Unexpected docker call: ' + JSON.stringify(args));
`;

  const dockerBin = path.join(binDir, 'docker');
  writeFileSync(dockerBin, fakeDockerScript, { mode: 0o755 });
  chmodSync(dockerBin, 0o755);

  const run = (args, options = {}) =>
    spawnSync('/bin/bash', [storageHelperPath, ...args], {
      cwd: options.cwd ?? root,
      encoding: 'utf8',
      env: {
        ...process.env,
        PATH: `${binDir}:${path.dirname(process.execPath)}:${process.env.PATH}`,
        CPAMP_FAKE_DOCKER_STATE: statePath,
        ...(options.env || {}),
      },
    });

  const getState = () => JSON.parse(readFileSync(statePath, 'utf8'));
  return { root, binDir, run, getState };
}

describe('docker-compose.bind.yml contract and Compose config validation', () => {
  it('mirrors docker-compose.yml service contract with opt-in single /data bind mount and no /runtime volume', () => {
    const defaultDoc = parseYaml(readFileSync(defaultComposePath, 'utf8'));
    const bindDoc = parseYaml(readFileSync(bindComposePath, 'utf8'));

    expect(Object.keys(bindDoc.services)).toEqual(['cpamp']);
    expect(bindDoc.volumes).toBeUndefined();

    const defaultSvc = defaultDoc.services['cpamp'];
    const bindSvc = bindDoc.services['cpamp'];

    expect(bindSvc.build).toEqual(defaultSvc.build);
    expect(bindSvc.restart).toBe(defaultSvc.restart);
    expect(bindSvc.stop_grace_period).toBe(defaultSvc.stop_grace_period);
    expect(bindSvc.ports).toEqual(defaultSvc.ports);
    expect(bindSvc.healthcheck).toEqual(defaultSvc.healthcheck);
    expect(bindSvc.image).toBe('${CPAMP_IMAGE:-seakee/cpamp:latest}');

    for (const [k, v] of Object.entries(defaultSvc.environment)) {
      expect(bindSvc.environment[k], `missing env key ${k}`).toBe(v);
    }
    expect(bindSvc.environment.CPAMP_STORAGE_ID).toBe('${CPAMP_STORAGE_ID:-}');
    expect(Object.hasOwn(bindSvc.environment, 'CPAMP_RUNTIME_CPA_LISTEN_LOOPBACK')).toBe(false);

    expect(bindSvc.volumes).toEqual([
      {
        type: 'bind',
        source: '${CPAMP_DATA_DIR:?Set CPAMP_DATA_DIR to a prepared host data directory}',
        target: '/data',
        bind: {
          create_host_path: false,
        },
      },
    ]);
  });

  it.skipIf(!hasDockerComposeCli())('docker compose config fails closed when CPAMP_DATA_DIR is unset and renders cleanly when provided', () => {
    const missing = spawnSync('docker', ['compose', '-f', bindComposePath, 'config'], {
      cwd: repoRoot,
      encoding: 'utf8',
      env: { ...process.env, CPAMP_DATA_DIR: '', CPAMP_STORAGE_ID: '' },
    });
    expect(missing.status).not.toBe(0);
    expect(missing.stderr).toMatch(/CPAMP_DATA_DIR/);

    const hostDir = mkdtempSync(path.join(tmpdir(), 'cpamp-compose-bind-config-'));
    tempRoots.push(hostDir);
    const ok = spawnSync('docker', ['compose', '-f', bindComposePath, 'config'], {
      cwd: repoRoot,
      encoding: 'utf8',
      env: {
        ...process.env,
        CPAMP_DATA_DIR: hostDir,
        CPAMP_STORAGE_ID: 'cpamp-storage-0123456789abcdef0123456789abcdef',
      },
    });
    expect(ok.status, ok.stderr).toBe(0);
    const rendered = parseYaml(ok.stdout);
    const svc = rendered.services['cpamp'];
    expect(svc.volumes).toHaveLength(1);
    expect(svc.volumes[0].type).toBe('bind');
    expect(svc.volumes[0].source).toBe(hostDir);
    expect(svc.volumes[0].target).toBe('/data');
    expect(svc.volumes[0].bind).toBeDefined();
    expect(svc.volumes[0].bind.create_host_path).not.toBe(true);
    expect(svc.environment.CPAMP_STORAGE_ID).toBe('cpamp-storage-0123456789abcdef0123456789abcdef');
    expect(rendered.volumes).toBeUndefined();
  });
});

describe('bin/cpamp-docker-storage.sh prepare and migrate', () => {
  it('bash syntax passes and --help documents prepare and migrate', () => {
    const syntax = spawnSync('bash', ['-n', storageHelperPath], { encoding: 'utf8' });
    expect(syntax.status, syntax.stderr).toBe(0);
    const fx = createFakeDockerHarness();
    const help = fx.run(['--help']);
    expect(help.status, help.stderr).toBe(0);
    expect(help.stdout).toMatch(/prepare.*--data-dir/s);
    expect(help.stdout).toMatch(/migrate.*--target-data-dir/s);
  });

  it('prepare refuses relative paths, symlinks, missing dirs without --create, non-empty dirs without --allow-existing, and bad env files before invoking Docker', () => {
    const fx = createFakeDockerHarness();

    const rel = fx.run(['prepare', '--data-dir', 'relative/dir']);
    expect(rel.status).not.toBe(0);
    expect(rel.stderr).toMatch(/must be an absolute host directory path/);
    const realDir = path.join(fx.root, 'real-dir');
    mkdirSync(realDir, { mode: 0o755 });
    const symDir = path.join(fx.root, 'sym-dir');
    symlinkSync(realDir, symDir);
    const symRes = fx.run(['prepare', '--data-dir', symDir]);
    expect(symRes.status).not.toBe(0);
    expect(symRes.stderr).toMatch(/must not be a symbolic link/);

    const missingDir = path.join(fx.root, 'missing-dir');
    const missRes = fx.run(['prepare', '--data-dir', missingDir]);
    expect(missRes.status).not.toBe(0);
    expect(missRes.stderr).toMatch(/does not exist/);

    writeFileSync(path.join(realDir, 'keep.txt'), 'occupied');
    const nonEmpty = fx.run(['prepare', '--data-dir', realDir]);
    expect(nonEmpty.status).not.toBe(0);
    expect(nonEmpty.stderr).toMatch(/not empty/);

    // None of the preflight refusals should invoke `docker run`.
    expect(fx.getState().calls.some(c => c[0] === 'run')).toBe(false);
  });

  it('prepare checks empty, dotfile-only, non-empty, large, and unreadable dirs without GNU find -quit', () => {
    expect(readFileSync(storageHelperPath, 'utf8')).not.toContain('-quit');
    const fx = createFakeDockerHarness();
    const shimDir = mkdtempSync(path.join(tmpdir(), 'cpamp-busybox-find-shim-'));
    tempRoots.push(shimDir);
    const realFind = ['/usr/bin/find', '/bin/find'].find((candidate) => existsSync(candidate));
    const findShimPath = path.join(shimDir, 'find');
    writeFileSync(
      findShimPath,
      `#!/bin/sh
for arg in "$@"; do
  if [ "$arg" = "-quit" ]; then
    echo "find: unrecognized: -quit" >&2
    exit 1
  fi
done
${realFind ? `exec ${JSON.stringify(realFind)} "$@"` : 'exit 1'}
`,
      { mode: 0o755 }
    );
    chmodSync(findShimPath, 0o755);

    const shimEnv = {
      PATH: `${shimDir}:${fx.binDir}:${path.dirname(process.execPath)}:${process.env.PATH || ''}`,
    };

    const emptyDir = path.join(fx.root, 'empty-dir');
    mkdirSync(emptyDir, { mode: 0o755 });
    const emptyRes = fx.run(['prepare', '--data-dir', emptyDir], { env: shimEnv });
    expect(emptyRes.status, emptyRes.stderr).toBe(0);
    expect(emptyRes.stderr).not.toContain('unrecognized: -quit');
    expect(readFileSync(path.join(emptyDir, '.cpamp-storage-id'), 'utf8').trim()).toBe(
      'cpamp-storage-' + 'b'.repeat(32)
    );

    const hiddenOnlyDir = path.join(fx.root, 'hidden-only-dir');
    mkdirSync(hiddenOnlyDir, { mode: 0o755 });
    writeFileSync(path.join(hiddenOnlyDir, '.hidden'), 'secret');
    const hiddenRes = fx.run(['prepare', '--data-dir', hiddenOnlyDir], { env: shimEnv });
    expect(hiddenRes.status).not.toBe(0);
    expect(hiddenRes.stderr).toMatch(/not empty/);
    expect(hiddenRes.stderr).toContain('.hidden');
    expect(hiddenRes.stderr).not.toContain('unrecognized: -quit');

    const nonEmptyDir = path.join(fx.root, 'non-empty-dir');
    mkdirSync(nonEmptyDir, { mode: 0o755 });
    writeFileSync(path.join(nonEmptyDir, 'keep.txt'), 'occupied');
    const nonEmptyRes = fx.run(['prepare', '--data-dir', nonEmptyDir], { env: shimEnv });
    expect(nonEmptyRes.status).not.toBe(0);
    expect(nonEmptyRes.stderr).toMatch(/not empty/);
    expect(nonEmptyRes.stderr).toContain('keep.txt');
    expect(nonEmptyRes.stderr).not.toContain('unrecognized: -quit');

    const manyEntriesDir = path.join(fx.root, 'many-entries-dir');
    mkdirSync(manyEntriesDir, { mode: 0o755 });
    for (let i = 0; i < 300; i += 1) {
      writeFileSync(path.join(manyEntriesDir, `entry-${String(i).padStart(3, '0')}`), 'x');
    }
    const manyRes = fx.run(['prepare', '--data-dir', manyEntriesDir], { env: shimEnv });
    expect(manyRes.status).toBe(1);
    expect(manyRes.stderr).toMatch(/not empty/);
    expect(manyRes.stderr).not.toContain('unrecognized: -quit');

    if (typeof process.getuid !== 'function' || process.getuid() !== 0) {
      const unreadableDir = path.join(fx.root, 'unreadable-dir');
      mkdirSync(unreadableDir, { mode: 0o755 });
      chmodSync(unreadableDir, 0o111);
      try {
        const unreadableRes = fx.run(['prepare', '--data-dir', unreadableDir], { env: shimEnv });
        expect(unreadableRes.status).not.toBe(0);
        expect(unreadableRes.stderr).toContain('Failed to inspect --data-dir entries');
      } finally {
        chmodSync(unreadableDir, 0o755);
      }
    }

    expect(fx.getState().calls.filter(c => c[0] === 'run')).toHaveLength(1);
  });

  it('prepare creates directory, runs storage-check, initializes .cpamp-storage-id, and writes lossless env file verified by real Compose', () => {
    const fx = createFakeDockerHarness({
      pullable: {
        'ghcr.io/cpamp-hq/cpamp:2.2.0': { id: 'sha256:' + 'e'.repeat(64) },
      },
    });
    const targetDir = path.join(fx.root, 'fresh', "cpamp data $dir #1 'q' \\back");
    mkdirSync(path.dirname(targetDir), { recursive: true, mode: 0o755 });
    const envPath = path.join(fx.root, 'compose.bind.env');

    // P1-5: Refuse symlinked, trailing-slash, reserved, or pre-existing unmanaged --env-file before touching Docker.
    const keepSecret = path.join(fx.root, 'keep.env');
    writeFileSync(keepSecret, 'SECRET=1\n', { mode: 0o600 });
    const symEnv = path.join(fx.root, 'sym.env');
    symlinkSync(keepSecret, symEnv);
    expect(fx.run(['prepare', '--data-dir', targetDir, '--create', '--env-file', symEnv]).status).not.toBe(0);
    expect(fx.run(['prepare', '--data-dir', targetDir, '--create', '--env-file', `${symEnv}/`]).status).not.toBe(0);
    expect(fx.run(['prepare', '--data-dir', targetDir, '--create', '--env-file', keepSecret]).status).not.toBe(0);
    expect(fx.run(['prepare', '--data-dir', targetDir, '--create', '--env-file', path.join(fx.root, 'manifest')]).status).not.toBe(0);
    expect(fx.run(['prepare', '--data-dir', targetDir, '--create', '--env-file', path.join(fx.root, 'config.yml')]).status).not.toBe(0);
    expect(readFileSync(keepSecret, 'utf8')).toBe('SECRET=1\n');

    const res = fx.run([
      'prepare',
      '--target-image',
      'ghcr.io/cpamp-hq/cpamp:2.2.0',
      '--pull',
      '--data-dir',
      targetDir,
      '--create',
      '--env-file',
      envPath,
    ]);
    expect(res.status, res.stderr).toBe(0);
    expect(res.stdout).toMatch(/^Start Compose: docker compose -f docker-compose\.bind\.yml --env-file .+ up -d$/m);
    expectBindStorageNotes(res.stdout);
    expect(existsSync(targetDir)).toBe(true);
    expect(readFileSync(path.join(targetDir, '.cpamp-storage-id'), 'utf8').trim()).toBe(
      'cpamp-storage-' + 'b'.repeat(32)
    );
    const envText = readFileSync(envPath, 'utf8');
    expect(envText).toMatch(/^# Managed by CPAMP \(v2-host-bind-storage\)\n/);
    expect(envText).toContain(`CPAMP_STORAGE_ID="cpamp-storage-${'b'.repeat(32)}"`);
    expect(envText).toContain('CPAMP_IMAGE="ghcr.io/cpamp-hq/cpamp:2.2.0"');
    expect(statSync(envPath).mode & 0o777).toBe(0o644);

    if (hasDockerComposeCli()) {
      const cfg = spawnSync(
        'docker',
        ['compose', '-f', bindComposePath, '--env-file', envPath, 'config', '--format', 'json'],
        {
          cwd: repoRoot,
          encoding: 'utf8',
          env: { PATH: process.env.PATH, HOME: process.env.HOME || '/tmp' },
        }
      );
      expect(cfg.status, cfg.stderr).toBe(0);
      const parsed = JSON.parse(cfg.stdout);
      const svc = parsed.services['cpamp'];
      expect(svc.image).toBe('ghcr.io/cpamp-hq/cpamp:2.2.0');
      expect(svc.volumes[0].source.replace(/\$\$/g, '$')).toBe(realpathSync(targetDir));
      expect(svc.environment.CPAMP_STORAGE_ID).toBe('cpamp-storage-' + 'b'.repeat(32));
    }

    // Re-running with --allow-existing --storage-id updates managed env file idempotently,
    // including legacy '# Managed by CPA Manager Plus' headers.
    writeFileSync(
      envPath,
      `# Managed by CPA Manager Plus (v2-host-bind-storage)\nCPAMP_DATA_DIR="${targetDir}"\n`,
      { mode: 0o644 }
    );
    const repeat = fx.run([
      'prepare',
      '--target-image',
      'ghcr.io/cpamp-hq/cpamp:2.2.0',
      '--data-dir',
      targetDir,
      '--allow-existing',
      '--storage-id',
      'cpamp-storage-' + 'b'.repeat(32),
      '--env-file',
      envPath,
    ]);
    expect(repeat.status, repeat.stderr).toBe(0);
    expect(readFileSync(envPath, 'utf8')).toMatch(/^# Managed by CPAMP \(v2-host-bind-storage\)\n/);
  });

  it('migrate aborts pre-stop on storage-check failure or external running holders without touching source container or volumes', () => {
    const cid = 'a'.repeat(64);
    const fxFailProbe = createFakeDockerHarness({
      failStorageCheck: 'NTFS/CIFS mount does not preserve POSIX ownership',
      containers: {
        mgr: {
          id: cid,
          name: 'cpamp-mgr',
          image: 'seakee/cpamp:latest',
          running: true,
          restartPolicy: 'always',
          labels: { 'com.docker.compose.service': 'cpamp' },
          mounts: [{ type: 'volume', name: 'cpamp-data', src: '/var/lib/docker/volumes/cpamp-data/_data', dst: '/data', rw: true }],
        },
      },
    });
    const hostDir = path.join(fxFailProbe.root, 'target-fail');
    const probeFailRes = fxFailProbe.run(['migrate', '--target-data-dir', hostDir, '--create', '--confirm']);
    expect(probeFailRes.status).not.toBe(0);
    expect(probeFailRes.stderr).toMatch(/NTFS\/CIFS/);
    expect(fxFailProbe.getState().containers.mgr.running).toBe(true);
    expect(fxFailProbe.getState().containers.mgr.restartPolicy).toBe('always');
    expect(fxFailProbe.getState().calls.some(c => c[0] === 'stop')).toBe(false);

    const otherHolderId = 'c'.repeat(64);
    const fxOtherHolder = createFakeDockerHarness({
      containers: {
        mgr: {
          id: cid,
          name: 'cpamp-mgr',
          image: 'seakee/cpamp:latest',
          running: true,
          restartPolicy: 'always',
          labels: { 'com.docker.compose.service': 'cpamp' },
          mounts: [{ type: 'volume', name: 'cpamp-data', src: 'cpamp-data', dst: '/data', rw: true }],
        },
        sidecar: {
          id: otherHolderId,
          name: 'other-holder',
          image: 'alpine:3.21',
          running: true,
          mounts: [{ type: 'volume', name: 'cpamp-data', src: 'cpamp-data', dst: '/inspect', rw: false }],
        },
      },
    });
    const holderRes = fxOtherHolder.run([
      'migrate',
      '--container',
      'cpamp-mgr',
      '--target-data-dir',
      path.join(fxOtherHolder.root, 'host-holder'),
      '--create',
      '--confirm',
    ]);
    expect(holderRes.status).not.toBe(0);
    expect(holderRes.stderr).toMatch(/currently mounted by running container/);
    expect(fxOtherHolder.getState().containers.mgr.running).toBe(true);
  });

  it('migrate rejects containers already using a bind mount on /data and preserves split /data + /runtime volumes cleanly', () => {
    const bindCid = 'b'.repeat(64);
    const fxAlreadyBind = createFakeDockerHarness({
      containers: {
        mgr: {
          id: bindCid,
          name: 'cpamp-bind',
          image: 'seakee/cpamp:latest',
          running: false,
          labels: { 'com.docker.compose.service': 'cpamp' },
          mounts: [{ type: 'bind', name: '', src: '/srv/already-bind', dst: '/data', rw: true }],
        },
      },
    });
    const alreadyBindRes = fxAlreadyBind.run([
      'migrate',
      '--container',
      'cpamp-bind',
      '--target-data-dir',
      path.join(fxAlreadyBind.root, 'dest'),
      '--create',
      '--confirm',
    ]);
    expect(alreadyBindRes.status).not.toBe(0);
    expect(alreadyBindRes.stderr).toMatch(/found type=bind/);

    // Full split-volume migration: stops running container safely, copies /data and /runtime RO via tar --numeric-owner, initializes storage ID, writes env file, and preserves source volumes.
    const splitCid = 'd'.repeat(64);
    const fxSplit = createFakeDockerHarness({
      volumes: {
        'cpamp-v2-data': { exists: true },
        'cpamp-v2-runtime': { exists: true },
      },
      containers: {
        mgr: {
          id: splitCid,
          name: 'cpamp-split',
          image: 'seakee/cpamp:latest',
          running: true,
          restartPolicy: 'always',
          labels: { 'com.docker.compose.service': 'cpamp' },
          mounts: [
            { type: 'volume', name: 'cpamp-v2-data', src: '/var/lib/docker/volumes/cpamp-v2-data/_data', dst: '/data', rw: true },
            { type: 'volume', name: 'cpamp-v2-runtime', src: '/var/lib/docker/volumes/cpamp-v2-runtime/_data', dst: '/runtime', rw: true },
          ],
        },
      },
    });
    const destDir = path.join(fxSplit.root, 'migrated-split');
    const envOut = path.join(fxSplit.root, 'split.bind.env');
    const splitRes = fxSplit.run([
      'migrate',
      '--target-data-dir',
      destDir,
      '--create',
      '--env-file',
      envOut,
      '--confirm',
    ]);
    expect(splitRes.status, splitRes.stderr).toBe(0);
    expect(splitRes.stdout).toContain('Preserved backup volume(s): cpamp-v2-data, cpamp-v2-runtime');
    expect(splitRes.stdout).toMatch(/^Start Compose: docker compose -f docker-compose\.bind\.yml --env-file .+ up -d$/m);
    expectBindStorageNotes(splitRes.stdout);

    const post = fxSplit.getState();
    expect(post.containers.mgr.running).toBe(false);
    expect(post.containers.mgr.restartPolicy).toBe('no');
    expect(post.volumes['cpamp-v2-data']).toBeDefined();
    expect(post.volumes['cpamp-v2-runtime']).toBeDefined();
    expect(post.calls.some(c => c[0] === 'volume' && c[1] === 'rm')).toBe(false);
    expect(readFileSync(path.join(destDir, 'usage.sqlite'), 'utf8')).toBe('copied-from-cpamp-v2-data');
    expect(readFileSync(path.join(destDir, 'runtime', 'slot.json'), 'utf8')).toBe('copied-from-cpamp-v2-runtime');
    expect(readFileSync(path.join(destDir, '.cpamp-storage-id'), 'utf8').trim()).toBe('cpamp-storage-' + 'b'.repeat(32));
    expect(readFileSync(envOut, 'utf8')).toContain(`CPAMP_STORAGE_ID="cpamp-storage-${'b'.repeat(32)}"`);
    expect(readFileSync(envOut, 'utf8')).toContain('CPAMP_IMAGE="seakee/cpamp:latest"');
  });

  it('selects the target image independently and restores the source on holder-check failures', () => {
    const oldImgDigest = 'sha256:' + '1'.repeat(64);
    const newImgRef = 'ghcr.io/cpamp-hq/cpamp:2.2.0';
    const mgrCid = 'e'.repeat(64);

    // 1. P1-8: Old container .Image lacks storage-check; --target-image + --pull uses new image and writes CPAMP_IMAGE to .env.
    const fxTargetImg = createFakeDockerHarness({
      images: { [oldImgDigest]: { id: oldImgDigest } },
      pullable: { [newImgRef]: { id: 'sha256:' + '2'.repeat(64) } },
      unsupportedStorageCheckImages: [oldImgDigest],
      containers: {
        mgr: {
          id: mgrCid,
          name: 'cpamp-old-v2',
          image: oldImgDigest,
          running: true,
          restartPolicy: 'always',
          labels: { 'com.docker.compose.service': 'cpamp' },
          mounts: [{ type: 'volume', name: 'cpamp-data', src: '/var/lib/docker/volumes/cpamp-data/_data', dst: '/data', rw: true }],
        },
      },
    });
    const badOldImgRes = fxTargetImg.run([
      'migrate',
      '--container', 'cpamp-old-v2',
      '--target-image', oldImgDigest,
      '--target-data-dir', path.join(fxTargetImg.root, 'fail-old-img'),
      '--create',
      '--confirm',
    ]);
    expect(badOldImgRes.status).not.toBe(0);
    expect(badOldImgRes.stderr).toMatch(/--target-image/);
    expect(fxTargetImg.getState().containers.mgr.running).toBe(true);

    const okDir = path.join(fxTargetImg.root, 'migrated-new-img');
    const okEnv = path.join(fxTargetImg.root, 'new-img.env');
    const okRes = fxTargetImg.run([
      'migrate',
      '--container', 'cpamp-old-v2',
      '--target-image', newImgRef,
      '--pull',
      '--target-data-dir', okDir,
      '--create',
      '--env-file', okEnv,
      '--confirm',
    ]);
    expect(okRes.status, okRes.stderr).toBe(0);
    expect(readFileSync(okEnv, 'utf8')).toContain(`CPAMP_IMAGE="${newImgRef}"`);

    // 2. P1-7: docker ps volume-holder failure BEFORE stop (call #1) aborts pre-stop; failure AFTER copy (call #3) rolls back and restarts source container.
    for (const failCall of [1, 3]) {
      const fxPsErr = createFakeDockerHarness({
        failVolumePsOnCall: failCall,
        containers: {
          mgr: {
            id: mgrCid,
            name: 'cpamp-ps',
            image: 'seakee/cpamp:latest',
            running: true,
            restartPolicy: 'always',
            labels: { 'com.docker.compose.service': 'cpamp' },
            mounts: [{ type: 'volume', name: 'cpamp-data', src: 'cpamp-data', dst: '/data', rw: true }],
          },
        },
      });
      const psDir = path.join(fxPsErr.root, `ps-fail-${failCall}`);
      const psRes = fxPsErr.run(['migrate', '--container', 'cpamp-ps', '--target-data-dir', psDir, '--create', '--confirm']);
      expect(psRes.status).not.toBe(0);
      expect(fxPsErr.getState().containers.mgr.running).toBe(true);
      expect(fxPsErr.getState().containers.mgr.restartPolicy).toBe('always');
      if (failCall === 3) {
        expect(readdirSync(psDir)).toEqual([]);
      }
    }

  });

  for (const mode of ['producer-exit-2', 'missing-entry', 'find-failure', 'sort-failure']) {
    it('removes only its staging directory and restores the source: ' + mode, () => {
      const mgrCid = 'e'.repeat(64);
      const srcVolDir = mkdtempSync(path.join(tmpdir(), 'cpamp-src-vol-'));
      tempRoots.push(srcVolDir);
      writeFileSync(path.join(srcVolDir, 'usage.sqlite'), 'db-bytes');
      writeFileSync(path.join(srcVolDir, 'data.key'), 'secret-key');

      const shimDir = mkdtempSync(path.join(tmpdir(), 'cpamp-tar-shim-'));
      tempRoots.push(shimDir);
      const tarShimPath = path.join(shimDir, 'tar');
      const tarShimBody = mode === 'producer-exit-2'
        ? `#!/bin/sh
if printf '%s ' "$@" | grep -q -- '-cf'; then
  /usr/bin/tar -C "${srcVolDir}" -cf - usage.sqlite
  exit 2
fi
exec /usr/bin/tar "$@"
`
        : `#!/bin/sh
if printf '%s ' "$@" | grep -q -- '-cf'; then
  exec /usr/bin/tar -C "${srcVolDir}" -cf - usage.sqlite
fi
exec /usr/bin/tar "$@"
`;
      writeFileSync(tarShimPath, tarShimBody, { mode: 0o755 });
      chmodSync(tarShimPath, 0o755);
      if (mode.endsWith('-failure')) {
        // The archive is complete; only the inventory tool fails, identically on both trees.
        rmSync(tarShimPath);
        writeFileSync(path.join(shimDir, mode.split('-')[0]), '#!/bin/sh\nexit 23\n', { mode: 0o755 });
      }

      const fxTar = createFakeDockerHarness({
        execRealShTar: true,
        foreignDuringCopy: true,
        tarShimDir: shimDir,
        volumeTrees: { 'cpamp-data': srcVolDir },
        containers: {
          mgr: {
            id: mgrCid,
            name: 'cpamp-tar',
            image: 'seakee/cpamp:latest',
            running: true,
            restartPolicy: 'always',
            labels: { 'com.docker.compose.service': 'cpamp' },
            mounts: [{ type: 'volume', name: 'cpamp-data', src: 'cpamp-data', dst: '/data', rw: true }],
          },
        },
      });
      const preCreatedTarget = path.join(fxTar.root, `tar-${mode}`);
      mkdirSync(preCreatedTarget, { mode: 0o755 });
      const tarRes = fxTar.run(['migrate', '--container', 'cpamp-tar', '--target-data-dir', preCreatedTarget, '--confirm']);
      expect(tarRes.status).not.toBe(0);
      if (mode.endsWith('-failure')) expect(tarRes.stderr).toContain(mode.split('-')[0] + ' failed');
      expect(readdirSync(preCreatedTarget)).toEqual(['.foreign']);
      expect(readFileSync(path.join(preCreatedTarget, '.foreign'), 'utf8')).toBe('keep-copy');
      expect(fxTar.getState().containers.mgr.running).toBe(true);
      expect(fxTar.getState().containers.mgr.restartPolicy).toBe('always');
      expect(readFileSync(path.join(srcVolDir, 'data.key'), 'utf8')).toBe('secret-key');
      // Partial usage.sqlite extracted before producer failed must be cleaned up on rollback.
      expect(existsSync(path.join(preCreatedTarget, 'usage.sqlite'))).toBe(false);
    });
  }
  for (const phase of ['pre-copy', 'post-promote']) {
    it('retains target contents after a ' + phase + ' refusal', () => {
      const mgrCid = 'e'.repeat(64);
      const dest = mkdtempSync(path.join(tmpdir(), 'cpamp-migration-boundary-'));
      tempRoots.push(dest);
      const fx = createFakeDockerHarness({
        foreignOnStop: phase === 'pre-copy' ? dest : '', failAfterPromote: phase === 'post-promote',
        containers: { mgr: { id: mgrCid, name: 'offline', running: true, restartPolicy: 'always',
          mounts: [{type: 'volume', name: 'cpamp-data', dst: '/data'}] } },
      });
      const res = fx.run(['migrate', '--container', 'offline', '--target-data-dir', dest, '--confirm']);
      expect(res.status).not.toBe(0);
      expect(fx.getState().containers.mgr.running).toBe(true);
      if (phase === 'pre-copy') {
        expect(readdirSync(dest).sort()).toEqual(['.foreign', 'unrelated']);
        expect(readFileSync(path.join(dest, '.foreign'), 'utf8')).toBe('keep-hidden');
        expect(readFileSync(path.join(dest, 'unrelated/config'), 'utf8')).toBe('keep-nested');
      } else {
        expect(readFileSync(path.join(dest, 'usage.sqlite'), 'utf8')).toBe('copied-from-cpamp-data');
      }
    });
  }

  for (const status of ['pending', 'running', 'paused', 'verifying', 'failed']) {
    it(`refuses migrate on running container when historicalBackfill status is ${status}`, () => {
      const mgrCid = 'f'.repeat(64);
      const targetDir = path.join(mkdtempSync(path.join(tmpdir(), 'cpamp-bf-block-run-')), 'target');
      tempRoots.push(path.dirname(targetDir));
      const fx = createFakeDockerHarness({
        historicalBackfill: {
          status,
          canRemoveSourceMount: false,
          lastError: status === 'failed' ? '{"status":"completed","canRemoveSourceMount":true}' : '',
        },
        upgradeStatusExtra: {
          operation: { stage: 'complete', errorDetail: '{"status":"completed","canRemoveSourceMount":true}' },
        },
        containers: {
          mgr: {
            id: mgrCid,
            name: 'cpamp-bf-running',
            running: true,
            restartPolicy: 'always',
            mounts: [{ type: 'volume', name: 'cpamp-data', dst: '/data' }],
          },
        },
      });
      const res = fx.run(['migrate', '--container', 'cpamp-bf-running', '--target-data-dir', targetDir, '--create', '--confirm']);
      expect(res.status).not.toBe(0);
      expect(res.stderr).toContain(`status=${status}`);
      expect(fx.getState().containers.mgr.running).toBe(true);
      expect(fx.getState().containers.mgr.restartPolicy).toBe('always');
      expect(fx.getState().calls.some(c => c[0] === 'stop' || c[0] === 'update')).toBe(false);
      expect(readdirSync(targetDir)).toEqual([]);
    });
  }

  it('refuses migrate when status is completed without canRemoveSourceMount=true', () => {
    const mgrCid = 'f'.repeat(64);
    const targetDir = path.join(mkdtempSync(path.join(tmpdir(), 'cpamp-bf-block-unverified-')), 'target');
    tempRoots.push(path.dirname(targetDir));
    const fx = createFakeDockerHarness({
      historicalBackfill: { status: 'completed', canRemoveSourceMount: false },
      containers: {
        mgr: {
          id: mgrCid,
          name: 'cpamp-bf-unverified',
          running: true,
          restartPolicy: 'always',
          mounts: [{ type: 'volume', name: 'cpamp-data', dst: '/data' }],
        },
      },
    });
    const res = fx.run(['migrate', '--container', 'cpamp-bf-unverified', '--target-data-dir', targetDir, '--create', '--confirm']);
    expect(res.status).not.toBe(0);
    expect(res.stderr).toContain('canRemoveSourceMount=0');
    expect(fx.getState().containers.mgr.running).toBe(true);
  });

  it('refuses migrate on stopped container and --data-volume via read-only probe when historicalBackfill is incomplete', () => {
    const targetStopped = path.join(mkdtempSync(path.join(tmpdir(), 'cpamp-bf-block-stopped-')), 'target');
    tempRoots.push(path.dirname(targetStopped));
    const fxStopped = createFakeDockerHarness({
      historicalBackfill: {
        status: 'running',
        canRemoveSourceMount: false,
        lastError: '"status":"completed","canRemoveSourceMount":true',
      },
      containers: {
        mgr: {
          id: '1'.repeat(64),
          name: 'cpamp-bf-stopped',
          running: false,
          mounts: [{ type: 'volume', name: 'cpamp-data', dst: '/data' }],
        },
      },
    });
    const resStopped = fxStopped.run(['migrate', '--container', 'cpamp-bf-stopped', '--target-data-dir', targetStopped, '--create', '--confirm']);
    expect(resStopped.status).not.toBe(0);
    expect(resStopped.stderr).toContain('status=running');
    expect(fxStopped.getState().calls.some(c =>
      c[0] === 'run' &&
      c.includes('--entrypoint') &&
      c.includes('/bin/sh') &&
      c.some(a => a.includes('dst=/src-data,readonly')) &&
      c.some(a => a.includes('/usr/local/bin/cpamp upgrade status --json --db-path /src-data/usage.sqlite'))
    )).toBe(true);

    const targetVol = path.join(mkdtempSync(path.join(tmpdir(), 'cpamp-bf-block-vol-')), 'target');
    tempRoots.push(path.dirname(targetVol));
    const fxVol = createFakeDockerHarness({
      historicalBackfill: { status: 'failed', canRemoveSourceMount: false },
    });
    const resVol = fxVol.run(['migrate', '--data-volume', 'cpamp-data', '--target-data-dir', targetVol, '--create', '--confirm']);
    expect(resVol.status).not.toBe(0);
    expect(resVol.stderr).toContain('status=failed');
  }, 30000);

  it('fails closed on unexpected upgrade status probe errors and allows missing database or completed backfill', () => {
    const targetErr = path.join(mkdtempSync(path.join(tmpdir(), 'cpamp-bf-probe-err-')), 'target');
    tempRoots.push(path.dirname(targetErr));
    const fxErr = createFakeDockerHarness({ failUpgradeStatus: 'permission denied reading sqlite' });
    const resErr = fxErr.run(['migrate', '--data-volume', 'cpamp-data', '--target-data-dir', targetErr, '--create', '--confirm']);
    expect(resErr.status).not.toBe(0);
    expect(resErr.stderr).toContain('permission denied');

    const targetMissingDb = path.join(mkdtempSync(path.join(tmpdir(), 'cpamp-bf-missing-db-')), 'target');
    tempRoots.push(path.dirname(targetMissingDb));
    const fxMissingDb = createFakeDockerHarness({ missingUsageDatabase: true });
    const resMissingDb = fxMissingDb.run(['migrate', '--data-volume', 'cpamp-data', '--target-data-dir', targetMissingDb, '--create', '--confirm']);
    expect(resMissingDb.status, resMissingDb.stderr).toBe(0);

    const mgrCid = '2'.repeat(64);
    const targetCompleted = path.join(mkdtempSync(path.join(tmpdir(), 'cpamp-bf-completed-')), 'target');
    tempRoots.push(path.dirname(targetCompleted));
    const fxCompleted = createFakeDockerHarness({
      historicalBackfill: { status: 'completed', canRemoveSourceMount: true },
      containers: {
        mgr: {
          id: mgrCid,
          name: 'cpamp-bf-done',
          running: true,
          mounts: [{ type: 'volume', name: 'cpamp-data', dst: '/data' }],
        },
      },
    });
    const resCompleted = fxCompleted.run(['migrate', '--container', 'cpamp-bf-done', '--target-data-dir', targetCompleted, '--create', '--confirm']);
    expect(resCompleted.status, resCompleted.stderr).toBe(0);
    expect(readFileSync(path.join(targetCompleted, 'usage.sqlite'), 'utf8')).toBe('copied-from-cpamp-data');

    const targetVolCompleted = path.join(mkdtempSync(path.join(tmpdir(), 'cpamp-bf-vol-done-')), 'target');
    tempRoots.push(path.dirname(targetVolCompleted));
    const fxVolCompleted = createFakeDockerHarness({
      historicalBackfill: { status: 'completed', canRemoveSourceMount: true },
    });
    const resVolCompleted = fxVolCompleted.run(['migrate', '--data-volume', 'cpamp-data', '--target-data-dir', targetVolCompleted, '--create', '--confirm']);
    expect(resVolCompleted.status, resVolCompleted.stderr).toBe(0);
    expect(readFileSync(path.join(targetVolCompleted, 'usage.sqlite'), 'utf8')).toBe('copied-from-cpamp-data');
  }, 30000);

  it('allows missing database on running containers and fails closed on misleading missing-DB stderr when database exists', () => {
    const targetMissingRunning = path.join(mkdtempSync(path.join(tmpdir(), 'cpamp-bf-missing-run-')), 'target');
    tempRoots.push(path.dirname(targetMissingRunning));
    const fxMissingRun = createFakeDockerHarness({
      missingUsageDatabase: true,
      containers: {
        mgr: {
          id: '3'.repeat(64),
          name: 'cpamp-bf-missing-run',
          running: true,
          mounts: [{ type: 'volume', name: 'cpamp-data', dst: '/data' }],
        },
      },
    });
    const resMissingRun = fxMissingRun.run(['migrate', '--container', 'cpamp-bf-missing-run', '--target-data-dir', targetMissingRunning, '--create', '--confirm']);
    expect(resMissingRun.status, resMissingRun.stderr).toBe(0);

    for (const [modeLabel, extraOpts, args] of [
      ['data-volume', {}, ['migrate', '--data-volume', 'cpamp-data']],
      [
        'running-container',
        {
          containers: {
            mgr: {
              id: '4'.repeat(64),
              name: 'cpamp-bf-err-run',
              running: true,
              restartPolicy: 'always',
              mounts: [{ type: 'volume', name: 'cpamp-data', dst: '/data' }],
            },
          },
        },
        ['migrate', '--container', 'cpamp-bf-err-run'],
      ],
    ]) {
      const targetFail = path.join(mkdtempSync(path.join(tmpdir(), `cpamp-bf-mislead-${modeLabel}-`)), 'target');
      tempRoots.push(path.dirname(targetFail));
      const fxFail = createFakeDockerHarness({
        ...extraOpts,
        missingUsageDatabase: false,
        failUpgradeStatus: 'database file is missing',
      });
      const resFail = fxFail.run([...args, '--target-data-dir', targetFail, '--create', '--confirm']);
      expect(resFail.status, `${modeLabel} must fail closed`).not.toBe(0);
      expect(resFail.stderr).toContain('database file is missing');
      expect(readdirSync(targetFail)).toEqual([]);
    }
  }, 30000);

  for (const [label, rawJson] of [
    ['duplicate historicalBackfill', '{"recorded":true,"historicalBackfill":{"status":"running"},"historicalBackfill":{"status":"completed","canRemoveSourceMount":true}}'],
    ['duplicate status', '{"recorded":true,"historicalBackfill":{"status":"running","status":"completed","canRemoveSourceMount":true}}'],
    ['duplicate canRemoveSourceMount', '{"recorded":true,"historicalBackfill":{"status":"completed","canRemoveSourceMount":false,"canRemoveSourceMount":true}}'],
    ['unicode-escaped duplicate status', '{"recorded":true,"historicalBackfill":{"status":"completed","\\u0073tatus":"running","canRemoveSourceMount":true}}'],
    ['invalid \\x escape', '{"recorded":true,"historicalBackfill":{"status":"completed","canRemoveSourceMount":true,"lastError":"bad\\x41"}}'],
    ['invalid \\a escape', '{"recorded":true,"historicalBackfill":{"status":"completed","canRemoveSourceMount":true,"lastError":"bad\\a"}}'],
    ['invalid \\\' escape', '{"recorded":true,"historicalBackfill":{"status":"completed","canRemoveSourceMount":true,"lastError":"bad\\\'quote"}}'],
    ['short \\u escape', '{"recorded":true,"historicalBackfill":{"status":"completed","canRemoveSourceMount":true,"lastError":"bad\\u12G4"}}'],
    ['invalid escape inside nested object', '{"recorded":true,"operation":{"note":"bad\\x41"},"historicalBackfill":{"status":"completed","canRemoveSourceMount":true}}'],
    ['invalid ignored primitive', '{"recorded":true,"extra":bogus,"historicalBackfill":{"status":"completed","canRemoveSourceMount":true}}'],
    ['mismatched delimiters', '{"recorded":true,"extra":[}}'],
    ['trailing comma', '{"recorded":true,}'],
    ['unescaped control char', '{"recorded":true,"note":"bad\nnewline","historicalBackfill":{"status":"completed","canRemoveSourceMount":true}}'],
    ['invalid leading zero number', '{"recorded":true,"count":01,"historicalBackfill":{"status":"completed","canRemoveSourceMount":true}}'],
    ['trailing tokens after root object', '{"recorded":true,"historicalBackfill":{"status":"completed","canRemoveSourceMount":true}} trailing'],
  ]) {
    it(`rejects malformed upgrade status JSON (${label})`, () => {
      const targetBadJson = path.join(mkdtempSync(path.join(tmpdir(), 'cpamp-bf-badjson-')), 'target');
      tempRoots.push(path.dirname(targetBadJson));
      const fxBadJson = createFakeDockerHarness({ rawUpgradeStatusJson: rawJson });
      const resBadJson = fxBadJson.run(['migrate', '--data-volume', 'cpamp-data', '--target-data-dir', targetBadJson, '--create', '--confirm']);
      expect(resBadJson.status, `${label} must fail closed`).not.toBe(0);
      expect(resBadJson.stderr).toContain('Failed to parse upgrade status JSON');
    });
  }

  it('accepts valid RFC 8259 escapes and pretty-printed spaced historicalBackfill JSON', () => {
    for (const rawJson of [
      '{"recorded":true,"note":"\\"\\\\\\/\\b\\f\\n\\r\\t\\u0026","historicalBackfill":{"status":"completed","canRemoveSourceMount":true,"lastError":"ok\\u0026done"}}',
      '{\n  "recorded": true ,\n  "historicalBackfill": {\n    "status": "completed" ,\n    "canRemoveSourceMount": true\n  }\n}\n',
    ]) {
      const targetValid = path.join(mkdtempSync(path.join(tmpdir(), 'cpamp-bf-valid-json-')), 'target');
      tempRoots.push(path.dirname(targetValid));
      const fxValid = createFakeDockerHarness({ rawUpgradeStatusJson: rawJson });
      const resValid = fxValid.run(['migrate', '--data-volume', 'cpamp-data', '--target-data-dir', targetValid, '--create', '--confirm']);
      expect(resValid.status, resValid.stderr).toBe(0);
      expect(readFileSync(path.join(targetValid, 'usage.sqlite'), 'utf8')).toBe('copied-from-cpamp-data');
    }
  }, 30000);
});

// Set CPAMP_LINUX_SMOKE_IMAGE to a local CPAMP image (no pull or service startup).
// On Docker Desktop the volume mountpoint lives in the VM, not on the client.
it.skipIf(!process.env.CPAMP_LINUX_SMOKE_IMAGE)('preserves split ext4 volume metadata and passes the real launcher check', () => {
  const image = process.env.CPAMP_LINUX_SMOKE_IMAGE;
  const root = realpathSync(mkdtempSync(path.join(tmpdir(), 'cpamp-ext4-')));
  tempRoots.push(root);
  const run = (cmd, args, env = {}) => {
    const r = spawnSync(cmd, args, {cwd: repoRoot, encoding: 'utf8', env: {...process.env, ...env}});
    expect(r.status, r.stderr || r.stdout).toBe(0);
    return r.stdout.trim();
  };
  const docker = (...args) => run('docker', args);
  const launcher = path.join(root, 'cpamp-launcher');
  const arch = docker('image', 'inspect', '--format', '{{.Architecture}}', image);
  run('go', ['-C', 'apps/runtime-supervisor', 'build', '-o', launcher, './cmd/cpamp-launcher'], {GOOS: 'linux', GOARCH: arch, CGO_ENABLED: '0'});
  const volumes = [];
  try {
    for (let i = 0; i < 3; i++) volumes.push(docker('volume', 'create'));
    const [data, runtime, dest] = volumes;
    const container = (mounts, script) => docker('run', '--rm', '--network', 'none', '--user', '0:0', ...mounts,
      '--mount', 'type=bind,src=' + launcher + ',dst=/usr/local/bin/cpamp-launcher,readonly', '--entrypoint', '/bin/sh', image, '-ceu', script);
    container(['-v', data + ':/d', '-v', runtime + ':/r'], [
      'chown 0:10002 /d; chmod 1771 /d; printf abc >/d/usage.sqlite; chown 0:10002 /d/usage.sqlite; chmod 640 /d/usage.sqlite',
      'mkdir /r/gateway; printf xyz >/r/gateway/slot; chown -R 10001:10001 /r/gateway; chmod 700 /r/gateway; chmod 711 /r',
    ].join('\n'));
    const daemonDir = docker('volume', 'inspect', '--format', '{{.Mountpoint}}', dest);
    const hostDir = path.join(root, 'bind');
    mkdirSync(hostDir);
    const realDocker = run('sh', ['-c', 'command -v docker']);
    // Translate only the client path and the launcher executable. All Docker
    // operations, archive commands, promotion and checks run unmodified on Linux.
    writeFileSync(path.join(root, 'docker'), [
      '#!/usr/bin/env node',
      "const args = process.argv.slice(2).map(s => s.replace('src=' + process.env.CLIENT_BIND, 'src=' + process.env.VM_BIND));",
      "if (args[0] === 'run') args.splice(1, 0, '--mount', 'type=bind,src=' + process.env.TEST_LAUNCHER + ',dst=/usr/local/bin/cpamp-launcher,readonly');",
      "process.exit(require('node:child_process').spawnSync(process.env.REAL_DOCKER, args, {stdio: 'inherit'}).status ?? 1);",
    ].join('\n'), {mode: 0o700});
    run('bash', [storageHelperPath, 'migrate', '--target-image', image, '--target-data-dir', hostDir,
      '--data-volume', data, '--runtime-volume', runtime, '--confirm'], {
      PATH: root + ':' + process.env.PATH, CLIENT_BIND: hostDir, VM_BIND: daemonDir, REAL_DOCKER: realDocker, TEST_LAUNCHER: launcher,
    });
    const report = container(['-v', dest + ':/data'], [
      'test "$(stat -f -c %t /data)" = ef53',
      'grep -q " /data ext4 " /proc/mounts',
      'test "$(stat -c %u:%g:%a /data)" = 0:10002:1771',
      'test "$(stat -c %u:%g:%a /data/usage.sqlite)" = 0:10002:640',
      'test "$(stat -c %u:%g:%a /data/runtime/gateway)" = 10001:10001:700',
      'test "$(stat -c %u:%g /data/runtime/gateway/slot)" = 10001:10001',
      'test "$(cat /data/usage.sqlite):$(cat /data/runtime/gateway/slot)" = abc:xyz',
      'test -z "$(find /data -name .cpamp-migrate-staging-\\*)"',
      'cpamp-launcher storage-check --expect-storage-id "$(cat /data/.cpamp-storage-id)" --json',
    ].join('\n'));
    expect(JSON.parse(report)).toMatchObject({ok: true, filesystemType: 'ext2/ext3/ext4'});
  } finally {
    if (volumes.length) docker('volume', 'rm', ...volumes);
  }
}, 120000);


describe('docs/architecture/v2-host-bind-storage.md coverage', () => {
  it('documents single-directory bind mount invariants and all three opt-in workflows', () => {
    const doc = readFileSync(architectureDocPath, 'utf8');
    expect(doc).toContain('docker-compose.bind.yml');
    expect(doc).toContain('create_host_path: false');
    expect(doc).toContain('CPAMP_STORAGE_ID');
    expect(doc).toContain('cpamp-launcher');
    expect(doc).toContain('storage-check');
    expect(doc).toContain('bin/upgrade-cpamp-v2.sh');
    expect(doc).toContain('--target-data-dir');
    expect(doc).toContain('--handoff-compose');
    expect(doc).toContain('bin/cpamp-docker-storage.sh');
    expect(doc).toContain('tar --numeric-owner');
  });
});
