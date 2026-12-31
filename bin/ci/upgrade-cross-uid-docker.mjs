#!/usr/bin/env node
// Real-Docker cross-UID fs.protected_regular=2, Named Volume, and Host Bind Mount
// acceptance harness for CPAMP Manager processlock + SQLite WAL + CLI lock codes.
//
// Usage:
//   node bin/ci/upgrade-cross-uid-docker.mjs [--help]
//
// Environment:
//   UPGRADE_CROSS_UID_BASE_IMAGE   Linux container image (default: alpine:3.20)

import { spawnSync } from 'node:child_process';
import crypto from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..');
const MANAGER_SERVER = path.join(ROOT, 'apps', 'manager-server');
const DEFAULT_BASE_IMAGE = 'alpine:3.20';

function printHelp() {
  console.log(`Usage: node bin/ci/upgrade-cross-uid-docker.mjs [--help]

Cross-compiles lock.test, sqlite.test, and cpamp for the Docker daemon's Linux
architecture (CGO_ENABLED=0 GOOS=linux) and verifies inside real Linux containers:
  a) processlock and sqlite Linux protected_regular Go tests as UID 0
     (asserts non-skip PASS when /proc/sys/fs/protected_regular >= 2, or
     reports an explicit notice when < 2 and verifies O_CREAT-free VFS open);
  b) Named Volume (/data 0:10002 01771) and Host Bind Mount (/data 0:10002
     01771 and 01770) with pre-existing 10002:10002 0600 usage.sqlite, -wal,
     -shm, and .manager.lock under UID 0, followed by UID 10002 access;
  c) Real flock lock contention vs stale lock, symlink lock, read-only mount
     (:ro), and EACCES permission-denied error classification in cpamp.

Environment:
  UPGRADE_CROSS_UID_BASE_IMAGE  Container base image (default: ${DEFAULT_BASE_IMAGE})
`);
}

function parseArgs(argv) {
  for (const arg of argv) {
    if (arg === '--help' || arg === '-h') {
      return { help: true };
    }
    throw new Error(`unknown argument: ${arg} (pass --help for usage)`);
  }
  return { help: false };
}

function runCommand(cmd, args, { cwd = ROOT, env = process.env, timeout = 300_000 } = {}) {
  const result = spawnSync(cmd, args, {
    cwd,
    env,
    encoding: 'utf8',
    timeout,
    maxBuffer: 32 * 1024 * 1024,
  });
  if (result.error) {
    throw new Error(`failed to execute ${cmd} ${args.join(' ')}: ${result.error.message}`);
  }
  return {
    code: result.status ?? 1,
    stdout: result.stdout ?? '',
    stderr: result.stderr ?? '',
  };
}

function assert(condition, message) {
  if (!condition) {
    throw new Error(message);
  }
}

function mapDockerArch(rawArch) {
  const normalized = rawArch.trim().toLowerCase();
  if (normalized === 'x86_64' || normalized === 'amd64') return 'amd64';
  if (normalized === 'aarch64' || normalized === 'arm64') return 'arm64';
  throw new Error(`unsupported Docker daemon Linux architecture: ${JSON.stringify(rawArch.trim())}`);
}

function assertGoTestPassed(output, testName) {
  const passPattern = new RegExp(`^--- PASS: ${testName}(?:\\s|\\()`, 'm');
  const skipPattern = new RegExp(`^--- SKIP: ${testName}(?:\\s|\\()`, 'm');
  const failPattern = new RegExp(`^--- FAIL: ${testName}(?:\\s|\\()`, 'm');
  assert(!failPattern.test(output), `Go test ${testName} FAILED:\n${output}`);
  assert(!skipPattern.test(output), `Go test ${testName} was SKIPPED unexpectedly:\n${output}`);
  assert(passPattern.test(output), `Go test ${testName} did not report PASS:\n${output}`);
}

function parseKeyValues(stdout) {
  const values = {};
  for (const line of stdout.split(/\r?\n/)) {
    const idx = line.indexOf('=');
    if (idx <= 0) continue;
    const key = line.slice(0, idx).trim();
    const val = line.slice(idx + 1).trim();
    values[key] = val;
  }
  return values;
}

function parseJsonStdout(stdout, label) {
  const trimmed = stdout.trim();
  if (!trimmed) return null;
  try {
    return JSON.parse(trimmed);
  } catch (error) {
    throw new Error(`${label}: expected JSON stdout, got ${JSON.stringify(trimmed)}: ${error.message}`);
  }
}

async function seedBeta1DatabaseBundle(seedWorkDir, seedBundleDir) {
  const { DatabaseSync } = await import('node:sqlite');
  fs.mkdirSync(seedWorkDir, { recursive: true });
  fs.mkdirSync(seedBundleDir, { recursive: true });
  const dbPath = path.join(seedWorkDir, 'usage.sqlite');
  const db = new DatabaseSync(dbPath);
  try {
    db.exec('PRAGMA journal_mode = WAL;');
    db.exec('PRAGMA wal_autocheckpoint = 0;');
    db.exec(`
      CREATE TABLE settings (
        key TEXT PRIMARY KEY,
        value TEXT NOT NULL,
        updated_at_ms INTEGER NOT NULL
      );
      CREATE TABLE usage_events (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        event_hash TEXT NOT NULL UNIQUE,
        timestamp_ms INTEGER NOT NULL
      );
      INSERT INTO settings (key, value, updated_at_ms)
      VALUES ('seed_marker', 'beta1', 1700000000000);
    `);

    for (const suffix of ['', '-wal', '-shm']) {
      const src = `${dbPath}${suffix}`;
      const dst = path.join(seedBundleDir, `usage.sqlite${suffix}`);
      assert(fs.existsSync(src), `expected SQLite file ${src} to exist while WAL is open`);
      fs.copyFileSync(src, dst);
      fs.chmodSync(dst, 0o600);
    }
  } finally {
    db.close();
  }

  const walSize = fs.statSync(path.join(seedBundleDir, 'usage.sqlite-wal')).size;
  assert(walSize > 0, `expected seeded usage.sqlite-wal to have non-zero size, got ${walSize}`);

  const lockFile = path.join(seedBundleDir, 'usage.sqlite.manager.lock');
  fs.writeFileSync(lockFile, '');
  fs.chmodSync(lockFile, 0o600);
}

async function main() {
  let parsed;
  try {
    parsed = parseArgs(process.argv.slice(2));
  } catch (error) {
    console.error(`upgrade-cross-uid-docker: ${error.message}`);
    return 2;
  }
  if (parsed.help) {
    printHelp();
    return 0;
  }

  const baseImage = (process.env.UPGRADE_CROSS_UID_BASE_IMAGE || DEFAULT_BASE_IMAGE).trim();
  const runId = `${Date.now().toString(36)}-${crypto.randomBytes(4).toString('hex')}`;
  const prefix = `cpamp-xuid-${runId}`;
  const tmpRoot = fs.mkdtempSync(path.join(os.tmpdir(), `${prefix}-`));

  const trackedContainers = new Set();
  const trackedVolumes = new Set();
  const trackedBindDirs = new Set();

  const runTrackedContainer = (suffix, dockerArgs, { timeout = 120_000 } = {}) => {
    const containerName = `${prefix}-${suffix}`;
    trackedContainers.add(containerName);
    try {
      return runCommand('docker', ['run', '--rm', '--name', containerName, ...dockerArgs], { timeout });
    } finally {
      // If `--rm` already removed the container, rm -f in cleanup is a safe no-op;
      // keeping the name only if still present avoids needless noise while ensuring cleanup on abort.
      const check = runCommand('docker', ['container', 'inspect', containerName], { timeout: 15_000 });
      if (check.code !== 0) {
        trackedContainers.delete(containerName);
      }
    }
  };

  const cleanup = () => {
    const cleanupErrors = [];

    for (const containerName of [...trackedContainers]) {
      const res = runCommand('docker', ['rm', '-f', containerName], { timeout: 30_000 });
      if (res.code === 0 || /No such container/i.test(res.stderr)) {
        trackedContainers.delete(containerName);
      } else {
        cleanupErrors.push(`remove container ${containerName}: ${res.stderr.trim()}`);
      }
    }

    for (const volumeName of [...trackedVolumes]) {
      const res = runCommand('docker', ['volume', 'rm', '-f', volumeName], { timeout: 30_000 });
      if (res.code === 0 || /no such volume/i.test(res.stderr)) {
        trackedVolumes.delete(volumeName);
      } else {
        cleanupErrors.push(`remove volume ${volumeName}: ${res.stderr.trim()}`);
      }
    }

    if (
      trackedBindDirs.size > 0 &&
      typeof process.getuid === 'function' &&
      typeof process.getgid === 'function'
    ) {
      const uid = process.getuid();
      const gid = process.getgid();
      let idx = 0;
      for (const dirPath of trackedBindDirs) {
        if (!fs.existsSync(dirPath)) continue;
        idx += 1;
        const cleanerName = `${prefix}-own-${idx}`;
        const res = runCommand(
          'docker',
          [
            'run',
            '--rm',
            '--name',
            cleanerName,
            '--user',
            '0:0',
            '-v',
            `${dirPath}:/cleanup`,
            baseImage,
            'sh',
            '-eu',
            '-c',
            [
              'for p in /cleanup/* /cleanup/.[!.]* /cleanup/?*; do',
              '  if [ -e "$p" ] || [ -L "$p" ]; then rm -rf "$p"; fi',
              'done',
              `chown ${uid}:${gid} /cleanup`,
              'chmod 0755 /cleanup',
            ].join('\n'),
          ],
          { timeout: 30_000 },
        );
        if (res.code !== 0) {
          runCommand('docker', ['rm', '-f', cleanerName], { timeout: 15_000 });
          cleanupErrors.push(`reclaim bind dir ${dirPath}: ${res.stderr.trim()}`);
        }
      }
    }

    try {
      fs.rmSync(tmpRoot, { recursive: true, force: true });
    } catch (error) {
      cleanupErrors.push(`remove temp root ${tmpRoot}: ${error.message}`);
    }

    if (cleanupErrors.length > 0) {
      console.error(`cleanup errors:\n  - ${cleanupErrors.join('\n  - ')}`);
      return false;
    }
    return true;
  };

  let signalHandled = false;
  const onSignal = (signal) => {
    if (signalHandled) return;
    signalHandled = true;
    console.error(`\nreceived ${signal}, cleaning up Docker and temporary resources...`);
    cleanup();
    process.exit(130);
  };
  process.on('SIGINT', onSignal);
  process.on('SIGTERM', onSignal);

  try {
    const dockerVer = runCommand('docker', ['version', '--format', '{{.Server.Version}}']);
    assert(dockerVer.code === 0, `Docker daemon is unavailable: ${dockerVer.stderr.trim()}`);

    const dockerArchRes = runCommand('docker', ['info', '--format', '{{.Architecture}}']);
    assert(dockerArchRes.code === 0, `failed to inspect Docker daemon architecture: ${dockerArchRes.stderr.trim()}`);
    const goArch = mapDockerArch(dockerArchRes.stdout);
    console.log(`[env] docker=${dockerVer.stdout.trim()} arch=${dockerArchRes.stdout.trim()} (GOARCH=${goArch}) baseImage=${baseImage}`);

    const imgInspect = runCommand('docker', ['image', 'inspect', baseImage]);
    if (imgInspect.code !== 0) {
      console.log(`[env] pulling ${baseImage}...`);
      const pullRes = runCommand('docker', ['pull', baseImage], { timeout: 180_000 });
      assert(pullRes.code === 0, `failed to pull ${baseImage}: ${pullRes.stderr.trim()}`);
    }

    // -----------------------------------------------------------------------
    // Cross-compile Linux test binaries and cpamp
    // -----------------------------------------------------------------------
    const binDir = path.join(tmpRoot, 'bin');
    fs.mkdirSync(binDir, { recursive: true });
    const goEnv = {
      ...process.env,
      CGO_ENABLED: '0',
      GOOS: 'linux',
      GOARCH: goArch,
    };

    const buildTargets = [
      { label: 'lock.test', args: ['test', '-c', '-o', path.join(binDir, 'lock.test'), './internal/processlock'] },
      { label: 'sqlite.test', args: ['test', '-c', '-o', path.join(binDir, 'sqlite.test'), './internal/repository/sqlite'] },
      { label: 'cpamp', args: ['build', '-o', path.join(binDir, 'cpamp'), './cmd/cpa-manager-plus'] },
    ];
    for (const target of buildTargets) {
      console.log(`[build] compiling ${target.label} (linux/${goArch}, CGO_ENABLED=0)...`);
      const res = runCommand('go', target.args, { cwd: MANAGER_SERVER, env: goEnv, timeout: 300_000 });
      assert(res.code === 0, `failed to compile ${target.label}:\n${res.stdout}\n${res.stderr}`);
      fs.chmodSync(path.join(binDir, target.label), 0o755);
    }

    // -----------------------------------------------------------------------
    // Part (a): Run processlock & sqlite Go tests inside Linux container as UID 0
    // -----------------------------------------------------------------------
    console.log('[step a] running processlock & sqlite Linux tests as UID 0...');
    const lockRun = runTrackedContainer('part-a-lock', [
      '--user',
      '0:0',
      '-v',
      `${binDir}:/opt/bin:ro`,
      baseImage,
      'sh',
      '-eu',
      '-c',
      [
        'PROTECTED_REGULAR="$(cat /proc/sys/fs/protected_regular)"',
        'echo "PROTECTED_REGULAR=${PROTECTED_REGULAR}"',
        '/opt/bin/lock.test -test.v -test.run "^(TestClassifyErrorLinuxErrnos|TestAcquireAndExistingRejectFIFOLockWithoutBlocking|TestAcquireProtectedRegularCrossUIDStickyDir)$"',
      ].join('\n'),
    ]);
    assert(lockRun.code === 0, `lock.test failed (exit=${lockRun.code}):\n${lockRun.stdout}\n${lockRun.stderr}`);

    const kvA = parseKeyValues(lockRun.stdout);
    assert(/^-?\d+$/.test(kvA.PROTECTED_REGULAR || ''), `unexpected /proc/sys/fs/protected_regular output:\n${lockRun.stdout}`);
    const protectedRegular = Number.parseInt(kvA.PROTECTED_REGULAR, 10);

    const sqliteRun = runTrackedContainer('part-a-sqlite', [
      '--user',
      '0:0',
      '-v',
      `${binDir}:/opt/bin:ro`,
      baseImage,
      'sh',
      '-eu',
      '-c',
      '/opt/bin/sqlite.test -test.v -test.run "^(TestProtectedRegularSafeOpenHookInstalled|TestOpenAndWriteWALAndRollbackJournalThroughSafeOpenHook|TestProtectedRegularCrossUIDStickyDirLockAndSQLiteWAL)$"',
    ]);
    assert(sqliteRun.code === 0, `sqlite.test failed (exit=${sqliteRun.code}):\n${sqliteRun.stdout}\n${sqliteRun.stderr}`);

    assertGoTestPassed(lockRun.stdout, 'TestClassifyErrorLinuxErrnos');
    assertGoTestPassed(lockRun.stdout, 'TestAcquireAndExistingRejectFIFOLockWithoutBlocking');
    assertGoTestPassed(sqliteRun.stdout, 'TestProtectedRegularSafeOpenHookInstalled');
    assertGoTestPassed(sqliteRun.stdout, 'TestOpenAndWriteWALAndRollbackJournalThroughSafeOpenHook');

    if (protectedRegular >= 2) {
      assertGoTestPassed(lockRun.stdout, 'TestAcquireProtectedRegularCrossUIDStickyDir');
      assertGoTestPassed(sqliteRun.stdout, 'TestProtectedRegularCrossUIDStickyDirLockAndSQLiteWAL');
      console.log(
        `[PASS] container kernel fs.protected_regular=${protectedRegular} (>=2); ` +
          'TestAcquireProtectedRegularCrossUIDStickyDir and TestProtectedRegularCrossUIDStickyDirLockAndSQLiteWAL executed and PASSED (not skipped)',
      );
    } else {
      // The kernel-gated tests are the point of this job. A runner kernel without
      // fs.protected_regular=2 has not exercised them, so on CI (where the runner
      // image, not the operator, chooses the kernel) a skip is a failure: the job
      // must not report PASS for a check it never ran. A local run keeps the
      // explicit notice and verifies the O_CREAT-free open paths instead.
      const strictKernel = process.env.CI === 'true' || process.env.GITHUB_ACTIONS === 'true';
      assert(
        !strictKernel,
        `container kernel fs.protected_regular=${protectedRegular} (<2) on CI: ` +
          'TestAcquireProtectedRegularCrossUIDStickyDir and TestProtectedRegularCrossUIDStickyDirLockAndSQLiteWAL were never executed (they skip below 2); use a runner kernel with fs.protected_regular=2',
      );
      console.log(
        `[NOTICE] container kernel fs.protected_regular=${protectedRegular} (<2); ` +
          'kernel EACCES tests skipped; verifying O_CREAT-free openat/open syscalls + cross-UID sticky-dir operations',
      );
    }

    // -----------------------------------------------------------------------
    // Part (b): Named Volume (01771) + Host Bind Mount (01771 & 01770)
    // -----------------------------------------------------------------------
    const seedWorkDir = path.join(tmpRoot, 'seed-work');
    const seedBundleDir = path.join(tmpRoot, 'seed-bundle');
    await seedBeta1DatabaseBundle(seedWorkDir, seedBundleDir);

    const storageScenarios = [
      { label: 'named-volume-01771', kind: 'volume', dirMode: '01771', expectedMode: '1771' },
      { label: 'bind-mount-01771', kind: 'bind', dirMode: '01771', expectedMode: '1771' },
      { label: 'bind-mount-01770', kind: 'bind', dirMode: '01770', expectedMode: '1770' },
    ];

    for (const scenario of storageScenarios) {
      console.log(`[step b] verifying ${scenario.label} (0:10002 ${scenario.dirMode}, pre-existing 10002:10002 0600 files)...`);
      let mountSpec;
      if (scenario.kind === 'volume') {
        const volName = `${prefix}-${scenario.label}`;
        trackedVolumes.add(volName);
        const volCreate = runCommand('docker', ['volume', 'create', volName]);
        assert(volCreate.code === 0, `failed to create volume ${volName}: ${volCreate.stderr}`);
        mountSpec = `${volName}:/data`;
      } else {
        const bindDir = path.join(tmpRoot, scenario.label);
        fs.mkdirSync(bindDir, { recursive: true });
        trackedBindDirs.add(bindDir);
        mountSpec = `${bindDir}:/data`;
      }

      const rootScriptLines = [
        'cp /seed/usage.sqlite /seed/usage.sqlite-wal /seed/usage.sqlite-shm /seed/usage.sqlite.manager.lock /data/',
        'chown 10002:10002 /data/usage.sqlite /data/usage.sqlite-wal /data/usage.sqlite-shm /data/usage.sqlite.manager.lock',
        'chmod 0600 /data/usage.sqlite /data/usage.sqlite-wal /data/usage.sqlite-shm /data/usage.sqlite.manager.lock',
        'chown 0:10002 /data',
        `chmod ${scenario.dirMode} /data`,
        'echo "BEFORE_DIR=$(stat -c \'%u:%g:%a\' /data)"',
        'echo "BEFORE_LOCK=$(stat -c \'%u:%g:%a:%i\' /data/usage.sqlite.manager.lock)"',
        'echo "BEFORE_DB=$(stat -c \'%u:%g:%a:%i\' /data/usage.sqlite)"',
        'echo "BEFORE_WAL=$(stat -c \'%u:%g:%a:%s\' /data/usage.sqlite-wal)"',
        'echo "BEFORE_SHM=$(stat -c \'%u:%g:%a\' /data/usage.sqlite-shm)"',
        '/opt/bin/cpamp reset-admin-key --db-path /data/usage.sqlite --admin-key cpamp_cross_uid_root_verify_0001',
        'echo "AFTER_ROOT_DIR=$(stat -c \'%u:%g:%a\' /data)"',
        'echo "AFTER_ROOT_LOCK=$(stat -c \'%u:%g:%a:%i\' /data/usage.sqlite.manager.lock)"',
        'echo "AFTER_ROOT_DB=$(stat -c \'%u:%g:%a:%i\' /data/usage.sqlite)"',
      ];
      if (protectedRegular >= 2) {
        rootScriptLines.push(
          'mkdir -p /data/gotmp',
          'trap \'rm -rf /data/gotmp\' EXIT',
          'TMPDIR=/data/gotmp /opt/bin/sqlite.test -test.v -test.run "^TestProtectedRegularCrossUIDStickyDirLockAndSQLiteWAL$"',
        );
      }

      const rootRun = runTrackedContainer(`${scenario.label}-root`, [
        '--user',
        '0:0',
        '-v',
        mountSpec,
        '-v',
        `${seedBundleDir}:/seed:ro`,
        '-v',
        `${binDir}:/opt/bin:ro`,
        baseImage,
        'sh',
        '-eu',
        '-c',
        rootScriptLines.join('\n'),
      ]);
      assert(rootRun.code === 0, `${scenario.label} UID 0 run failed (exit=${rootRun.code}):\n${rootRun.stdout}\n${rootRun.stderr}`);
      assert(
        rootRun.stdout.includes('CPAMP admin key reset.'),
        `${scenario.label} UID 0 cpamp reset-admin-key did not report success:\n${rootRun.stdout}`,
      );
      if (protectedRegular >= 2) {
        assertGoTestPassed(rootRun.stdout, 'TestProtectedRegularCrossUIDStickyDirLockAndSQLiteWAL');
      }

      const rootKV = parseKeyValues(rootRun.stdout);
      assert(
        rootKV.BEFORE_DIR === `0:10002:${scenario.expectedMode}`,
        `${scenario.label}: unexpected BEFORE_DIR=${rootKV.BEFORE_DIR}`,
      );
      assert(
        /^10002:10002:600:\d+$/.test(rootKV.BEFORE_LOCK || ''),
        `${scenario.label}: unexpected BEFORE_LOCK=${rootKV.BEFORE_LOCK}`,
      );
      assert(
        /^10002:10002:600:[1-9]\d*$/.test(rootKV.BEFORE_WAL || ''),
        `${scenario.label}: unexpected BEFORE_WAL=${rootKV.BEFORE_WAL}`,
      );
      assert(
        rootKV.BEFORE_SHM === '10002:10002:600',
        `${scenario.label}: unexpected BEFORE_SHM=${rootKV.BEFORE_SHM}`,
      );
      assert(
        rootKV.AFTER_ROOT_DIR === `0:10002:${scenario.expectedMode}`,
        `${scenario.label}: directory ownership/mode changed to ${rootKV.AFTER_ROOT_DIR}`,
      );
      assert(
        rootKV.AFTER_ROOT_LOCK === rootKV.BEFORE_LOCK,
        `${scenario.label}: lock inode/owner/mode changed across UID 0 acquire: before=${rootKV.BEFORE_LOCK}, after=${rootKV.AFTER_ROOT_LOCK}`,
      );
      assert(
        /^10002:10002:600:\d+$/.test(rootKV.AFTER_ROOT_DB || ''),
        `${scenario.label}: usage.sqlite owner/mode changed to ${rootKV.AFTER_ROOT_DB}`,
      );

      // Now verify UID 10002 can still lock and write usage.sqlite after UID 0 touched it.
      const userRun = runTrackedContainer(`${scenario.label}-u10002`, [
        '--user',
        '10002:10002',
        '-v',
        mountSpec,
        '-v',
        `${binDir}:/opt/bin:ro`,
        baseImage,
        'sh',
        '-eu',
        '-c',
        [
          '/opt/bin/cpamp reset-admin-key --db-path /data/usage.sqlite --admin-key cpamp_cross_uid_user_verify_0002',
          'echo "AFTER_USER_LOCK=$(stat -c \'%u:%g:%a:%i\' /data/usage.sqlite.manager.lock)"',
          'echo "AFTER_USER_DB=$(stat -c \'%u:%g:%a\' /data/usage.sqlite)"',
        ].join('\n'),
      ]);
      assert(
        userRun.code === 0,
        `${scenario.label} UID 10002 run failed (exit=${userRun.code}):\n${userRun.stdout}\n${userRun.stderr}`,
      );
      assert(
        userRun.stdout.includes('CPAMP admin key reset.'),
        `${scenario.label} UID 10002 cpamp reset-admin-key did not report success:\n${userRun.stdout}`,
      );
      const userKV = parseKeyValues(userRun.stdout);
      assert(
        userKV.AFTER_USER_LOCK === rootKV.BEFORE_LOCK,
        `${scenario.label}: lock inode/owner/mode changed after UID 10002 run: before=${rootKV.BEFORE_LOCK}, after=${userKV.AFTER_USER_LOCK}`,
      );
      assert(
        userKV.AFTER_USER_DB === '10002:10002:600',
        `${scenario.label}: usage.sqlite owner/mode changed after UID 10002 run: ${userKV.AFTER_USER_DB}`,
      );
      console.log(`[PASS] ${scenario.label}: UID 0 acquire+WAL write preserved inode/owner/mode and UID 10002 remained writable`);
    }

    // -----------------------------------------------------------------------
    // Part (c): Real lock contention vs non-lock errors via compiled cpamp
    // -----------------------------------------------------------------------
    console.log('[step c] verifying cpamp lock contention vs non-lock error classification inside Linux container...');
    const legacyDummyDir = path.join(tmpRoot, 'legacy-empty');
    fs.mkdirSync(legacyDummyDir, { recursive: true });
    trackedBindDirs.add(legacyDummyDir);

    const lockRwDir = path.join(tmpRoot, 'lock-rw');
    fs.mkdirSync(lockRwDir, { recursive: true });
    trackedBindDirs.add(lockRwDir);

    // c1: Real lock held by a background flock process -> upgrade_store_locked (exit 1)
    const c1 = runTrackedContainer('part-c-locked', [
      '--user',
      '0:0',
      '-v',
      `${lockRwDir}:/data`,
      '-v',
      `${seedBundleDir}:/seed:ro`,
      '-v',
      `${legacyDummyDir}:/legacy:ro`,
      '-v',
      `${binDir}:/opt/bin:ro`,
      baseImage,
      'sh',
      '-eu',
      '-c',
      [
        'cp /seed/usage.sqlite /seed/usage.sqlite-wal /seed/usage.sqlite-shm /seed/usage.sqlite.manager.lock /data/',
        'chown 10002:10002 /data/usage.sqlite /data/usage.sqlite-wal /data/usage.sqlite-shm /data/usage.sqlite.manager.lock',
        'chmod 0600 /data/usage.sqlite /data/usage.sqlite-wal /data/usage.sqlite-shm /data/usage.sqlite.manager.lock',
        'chown 0:10002 /data && chmod 01771 /data',
        // Open the existing lock file without O_CREAT (shell '<' uses O_RDONLY without O_CREAT)
        // and lock FD 9 so BusyBox flock itself does not fail with EACCES under fs.protected_regular=2.
        '(exec 9</data/usage.sqlite.manager.lock && flock -x 9 && echo LOCKED >/tmp/c1-locked && sleep 30) &',
        'FLOCK_PID=$!',
        'trap \'kill "$FLOCK_PID" 2>/dev/null || true; wait "$FLOCK_PID" 2>/dev/null || true\' EXIT',
        'i=0',
        'while [ "$i" -lt 60 ]; do',
        '  if [ -f /tmp/c1-locked ] && kill -0 "$FLOCK_PID" 2>/dev/null; then break; fi',
        '  i=$((i + 1))',
        '  sleep 0.05',
        'done',
        'if [ ! -f /tmp/c1-locked ] || ! kill -0 "$FLOCK_PID" 2>/dev/null; then echo "c1 lock holder died" >&2; exit 98; fi',
        'if (exec 8</data/usage.sqlite.manager.lock && flock -n -x 8); then echo "c1 lock holder did not hold exclusive flock" >&2; exit 97; fi',
        'set +e',
        '/opt/bin/cpamp upgrade cpa-import --legacy /legacy --target /data --plugins false --json',
        'RC=$?',
        'exit "$RC"',
      ].join('\n'),
    ]);
    assert(c1.code === 1, `c1 (active flock): expected exit 1, got ${c1.code}\nstdout=${c1.stdout}\nstderr=${c1.stderr}`);
    const c1Json = parseJsonStdout(c1.stdout, 'c1 (active flock)');
    assert(
      c1Json?.errorCode === 'upgrade_store_locked' || c1Json?.errorCode === 'upgrade_target_locked',
      `c1 (active flock): expected errorCode upgrade_store_locked/upgrade_target_locked, got ${JSON.stringify(c1Json)}\nstderr=${c1.stderr}`,
    );
    assert(
      c1.stderr.includes('upgrade_store_locked') || c1.stderr.includes('upgrade_target_locked'),
      `c1 (active flock): expected stderr to name locked error code, got:\n${c1.stderr}`,
    );
    console.log(`[PASS] c1 (real flock held): reported ${c1Json.errorCode} (exit 1)`);

    // c2: Stale lock file present with NO holder -> NOT misclassified as locked
    const c2 = runTrackedContainer('part-c-stale', [
      '--user',
      '0:0',
      '-v',
      `${lockRwDir}:/data`,
      '-v',
      `${legacyDummyDir}:/legacy:ro`,
      '-v',
      `${binDir}:/opt/bin:ro`,
      baseImage,
      'sh',
      '-eu',
      '-c',
      [
        'set +e',
        '/opt/bin/cpamp upgrade cpa-import --legacy /legacy --target /data --plugins false --json',
        'RC=$?',
        'set -e',
        'echo "CPA_IMPORT_RC=$RC" >&2',
        'if [ "$RC" -eq 0 ]; then exit 99; fi',
        '/opt/bin/cpamp reset-admin-key --db-path /data/usage.sqlite --admin-key cpamp_stale_lock_verify_0003 >/dev/null',
      ].join('\n'),
    ]);
    assert(
      c2.code === 0,
      `c2 (stale lock file): expected cpa-import to pass probeLock and reset-admin-key to succeed, got exit=${c2.code}\nstdout=${c2.stdout}\nstderr=${c2.stderr}`,
    );
    const c2Json = parseJsonStdout(c2.stdout, 'c2 (stale lock)');
    // An empty /legacy makes cpa-import fail at the source marker. That exact
    // refusal — not merely "some non-lock error" — proves the stale lock file was
    // read as a live lock and passed: a lock misclassification would have been
    // upgrade_store_locked before the source was ever opened.
    assert(
      c2Json?.errorCode === 'upgrade_cpa_source_locked',
      `c2 (stale lock): expected errorCode upgrade_cpa_source_locked at the source marker, got ${JSON.stringify(c2Json)}\nstderr=${c2.stderr}`,
    );
    assert(
      !c2.stderr.includes('upgrade_store_locked') && !c2.stderr.includes('upgrade_target_locked'),
      `c2 (stale lock): stderr misclassified stale lock as locked:\n${c2.stderr}`,
    );
    console.log(`[PASS] c2 (stale lock with no holder): not misclassified as locked (cpa-import errorCode=${c2Json?.errorCode ?? 'non-lock'}, reset-admin-key succeeded)`);

    // c3: Symlink at usage.sqlite.manager.lock -> upgrade_store_lock_invalid (NOT locked)
    const c3 = runTrackedContainer('part-c-symlink', [
      '--user',
      '0:0',
      '-v',
      `${lockRwDir}:/data`,
      '-v',
      `${legacyDummyDir}:/legacy:ro`,
      '-v',
      `${binDir}:/opt/bin:ro`,
      baseImage,
      'sh',
      '-eu',
      '-c',
      [
        'rm -f /data/usage.sqlite.manager.lock',
        'ln -s /data/usage.sqlite /data/usage.sqlite.manager.lock',
        '/opt/bin/cpamp upgrade cpa-import --legacy /legacy --target /data --plugins false --json',
      ].join('\n'),
    ]);
    assert(c3.code === 1, `c3 (symlink lock): expected exit 1, got ${c3.code}\nstdout=${c3.stdout}\nstderr=${c3.stderr}`);
    const c3Json = parseJsonStdout(c3.stdout, 'c3 (symlink lock)');
    assert(
      c3Json?.errorCode === 'upgrade_store_lock_invalid',
      `c3 (symlink lock): expected errorCode upgrade_store_lock_invalid, got ${JSON.stringify(c3Json)}\nstderr=${c3.stderr}`,
    );
    assert(
      c3.stderr.includes('upgrade_store_lock_invalid'),
      `c3 (symlink lock): expected stderr to include upgrade_store_lock_invalid, got:\n${c3.stderr}`,
    );
    console.log('[PASS] c3 (symlink lock file): rejected as upgrade_store_lock_invalid (exit 1)');

    // c4: Read-only mounted target root (:ro) -> upgrade_store_lock_failed (NOT locked)
    const lockRoDir = path.join(tmpRoot, 'lock-ro');
    fs.mkdirSync(lockRoDir, { recursive: true });
    trackedBindDirs.add(lockRoDir);
    fs.copyFileSync(path.join(seedBundleDir, 'usage.sqlite'), path.join(lockRoDir, 'usage.sqlite'));
    fs.copyFileSync(path.join(seedBundleDir, 'usage.sqlite.manager.lock'), path.join(lockRoDir, 'usage.sqlite.manager.lock'));
    fs.chmodSync(path.join(lockRoDir, 'usage.sqlite'), 0o600);
    fs.chmodSync(path.join(lockRoDir, 'usage.sqlite.manager.lock'), 0o600);

    const c4 = runTrackedContainer('part-c-ro', [
      '--user',
      '0:0',
      '-v',
      `${lockRoDir}:/data:ro`,
      '-v',
      `${legacyDummyDir}:/legacy:ro`,
      '-v',
      `${binDir}:/opt/bin:ro`,
      baseImage,
      '/opt/bin/cpamp',
      'upgrade',
      'cpa-import',
      '--legacy',
      '/legacy',
      '--target',
      '/data',
      '--plugins',
      'false',
      '--json',
    ]);
    assert(c4.code === 2, `c4 (read-only mount): expected exit 2, got ${c4.code}\nstdout=${c4.stdout}\nstderr=${c4.stderr}`);
    const c4Json = parseJsonStdout(c4.stdout, 'c4 (read-only mount)');
    assert(
      c4Json?.errorCode === 'upgrade_store_lock_failed',
      `c4 (read-only mount): expected errorCode upgrade_store_lock_failed, got ${JSON.stringify(c4Json)}\nstderr=${c4.stderr}`,
    );
    assert(
      c4.stderr.includes('upgrade_store_lock_failed'),
      `c4 (read-only mount): expected stderr to include upgrade_store_lock_failed, got:\n${c4.stderr}`,
    );
    console.log('[PASS] c4 (read-only target mount): rejected as upgrade_store_lock_failed (exit 2)');

    // c5: EACCES permission denied -> upgrade_store_permission_denied (NOT locked)
    // Use a Linux-backed Docker Named Volume so POSIX UID/mode EACCES is enforced
    // identically on macOS Docker Desktop (VirtioFS bypasses DAC on bind mounts) and Linux CI.
    const lockPermVol = `${prefix}-lock-perm`;
    trackedVolumes.add(lockPermVol);
    const lockPermVolCreate = runCommand('docker', ['volume', 'create', lockPermVol]);
    assert(lockPermVolCreate.code === 0, `failed to create volume ${lockPermVol}: ${lockPermVolCreate.stderr}`);

    const c5Prep = runTrackedContainer('part-c-perm-prep', [
      '--user',
      '0:0',
      '-v',
      `${lockPermVol}:/data`,
      '-v',
      `${seedBundleDir}:/seed:ro`,
      baseImage,
      'sh',
      '-eu',
      '-c',
      [
        'cp /seed/usage.sqlite /seed/usage.sqlite.manager.lock /data/',
        'chown 10002:10002 /data/usage.sqlite && chmod 0600 /data/usage.sqlite',
        'chown 0:0 /data/usage.sqlite.manager.lock && chmod 0600 /data/usage.sqlite.manager.lock',
        'chown 0:10002 /data && chmod 0755 /data',
      ].join('\n'),
    ]);
    assert(c5Prep.code === 0, `c5 prep failed:\n${c5Prep.stdout}\n${c5Prep.stderr}`);

    const c5 = runTrackedContainer('part-c-perm', [
      '--user',
      '10002:10002',
      '-v',
      `${lockPermVol}:/data`,
      '-v',
      `${legacyDummyDir}:/legacy:ro`,
      '-v',
      `${binDir}:/opt/bin:ro`,
      baseImage,
      '/opt/bin/cpamp',
      'upgrade',
      'cpa-import',
      '--legacy',
      '/legacy',
      '--target',
      '/data',
      '--plugins',
      'false',
      '--json',
    ]);
    assert(c5.code === 1, `c5 (permission denied): expected exit 1, got ${c5.code}\nstdout=${c5.stdout}\nstderr=${c5.stderr}`);
    const c5Json = parseJsonStdout(c5.stdout, 'c5 (permission denied)');
    assert(
      c5Json?.errorCode === 'upgrade_store_permission_denied',
      `c5 (permission denied): expected errorCode upgrade_store_permission_denied, got ${JSON.stringify(c5Json)}\nstderr=${c5.stderr}`,
    );
    assert(
      c5.stderr.includes('upgrade_store_permission_denied'),
      `c5 (permission denied): expected stderr to include upgrade_store_permission_denied, got:\n${c5.stderr}`,
    );
    console.log('[PASS] c5 (permission denied on lock): rejected as upgrade_store_permission_denied (exit 1)');

    console.log('[OK] all cross-UID fs.protected_regular, Named Volume, Bind Mount, and lock classification checks passed.');
    return 0;
  } finally {
    process.removeListener('SIGINT', onSignal);
    process.removeListener('SIGTERM', onSignal);
    const cleaned = cleanup();
    if (!cleaned) {
      process.exitCode = 1;
    }
  }
}

main()
  .then((code) => {
    if (typeof code === 'number' && code !== 0) {
      process.exitCode = code;
    }
  })
  .catch((error) => {
    console.error(`upgrade-cross-uid-docker FAILED: ${error?.stack || error?.message || error}`);
    process.exitCode = 1;
  });
